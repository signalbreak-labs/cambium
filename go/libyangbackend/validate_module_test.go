// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	b "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

func moduleValidationContext(t *testing.T) *b.Context {
	t.Helper()
	return constraintContext(t,
		"ports", `module ports {
 yang-version 1.1; namespace "urn:ports"; prefix i;
 leaf target { type string; }
 leaf fallback { type string; default "auto"; }
 leaf broken { type string; must ". != 'bad'"; }
 }`,
		"request", `module request {
 yang-version 1.1; namespace "urn:request"; prefix r;
 import ports { prefix i; }
 container top {
 action reset {input {leaf amount {type uint16;}}}
 leaf ref { type leafref { path "/i:target"; } }
 leaf implicit { type leafref { path "/i:fallback"; } }
 leaf local { type string; default "ok"; }
 leaf flag { type string; must ". != 'drop' or /*[local-name()='fading']"; }
 leaf other { type string; must ". != 'bad'"; }
 leaf state { config false; type string; }
 }
 }`,
		"extra", `module extra {
 yang-version 1.1; namespace "urn:extra"; prefix x;
 import request { prefix r; }
 augment "/r:top" { leaf extension { type string; must ". != 'bad'"; } }
 }`,
		"watch", `module watch {
 yang-version 1.1; namespace "urn:watch"; prefix w;
 import request { prefix r; }
 leaf guard { type string; must "not(/r:top/r:flag = 'bad')"; }
 leaf fading { type string; when "not(/r:top/r:flag = 'drop')"; }
 }`)
}

func moduleData(t *testing.T, ctx *b.Context, doc string) *b.DataTree {
	t.Helper()
	tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{ParseOnly: true, Strict: true}, []byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tree.Close)
	return tree
}

func moduleDiagnostics(t *testing.T, err error) []b.Diagnostic {
	t.Helper()
	var diagnostics *b.ValidationErrors
	var failure *b.Error
	if !errors.As(err, &failure) || failure.RuleCode() != b.RuleCodeValidate || !errors.As(err, &diagnostics) || diagnostics.IsEmpty() {
		t.Fatalf("want structured validation failure, got %v", err)
	}
	return diagnostics.Diagnostics()
}

func TestValidateModuleScope(t *testing.T) {
	ctx := moduleValidationContext(t)
	for _, tc := range []struct {
		name, target string
		valid        bool
	}{
		{"resolved", `"ports:target":"a",`, true},
		{"unresolved", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := moduleData(t, ctx, `{`+tc.target+`"ports:broken":"bad","request:top":{"ref":"a"}}`)
			ref, err := tree.Get("/request:top/ref")
			if err != nil {
				t.Fatal(err)
			}
			err = tree.ValidateModule("request", b.ValidateMode{NoState: true})
			assertStale(t, ref)
			if !tc.valid {
				d := moduleDiagnostics(t, err)
				if len(d) != 1 || d[0].ValidationCode != b.ValidationLeafref || d[0].DataPath != "/request:top/ref" {
					t.Fatalf("wrong leafref error: %+v", d)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tree.Get("/request:top/local"); err != nil {
				t.Fatalf("target default missing: %v", err)
			}
			if _, found := tree.TryGet("/ports:fallback"); found {
				t.Fatal("added a default in another module")
			}
			if d := moduleDiagnostics(t, tree.ValidateModule("ports", b.ValidateMode{})); d[0].DataPath != "/ports:broken" {
				t.Fatalf("wrong base error: %+v", d)
			}
		})
	}
}

func TestValidateModuleAugmentAndModes(t *testing.T) {
	ctx := moduleValidationContext(t)
	tree := moduleData(t, ctx, `{"request:top":{"other":"bad","extra:extension":"bad"}}`)
	d := moduleDiagnostics(t, tree.ValidateModule("request", b.ValidateMode{MultiError: true}))
	if len(d) != 2 || d[0].DataPath != "/request:top/other" || d[1].DataPath != "/request:top/extra:extension" {
		t.Fatalf("owner must include augments: %+v", d)
	}
	state := moduleData(t, ctx, `{"request:top":{"state":"x"}}`)
	if d := moduleDiagnostics(t, state.ValidateModule("request", b.ValidateMode{NoState: true})); d[0].DataPath != "/request:top/state" {
		t.Fatalf("wrong state error: %+v", d)
	}
	required := constraintContext(t, "elsewhere", `module elsewhere { namespace "urn:elsewhere"; prefix e; leaf present {type string;} }`, "required", `module required {namespace "urn:required"; prefix r; leaf item {type string;mandatory true;} }`)
	empty := required.NewData()
	defer empty.Close()
	moduleDiagnostics(t, empty.ValidateModule("required", b.ValidateMode{}))
	peer := moduleData(t, required, `{"elsewhere:present":"yes"}`)
	moduleDiagnostics(t, peer.ValidateModule("required", b.ValidateMode{}))
}

// A preflight result can disagree with a full check in either direction.
func TestValidateModuleDependencies(t *testing.T) {
	ctx := moduleValidationContext(t)
	const implicit = `{"ports:target":"a","request:top":{"implicit":"auto"}}`
	scoped := moduleData(t, ctx, implicit)
	if d := moduleDiagnostics(t, scoped.ValidateModule("request", b.ValidateMode{})); d[0].ValidationCode != b.ValidationLeafref {
		t.Fatalf("unexpected error: %+v", d)
	}
	if err := moduleData(t, ctx, implicit).Validate(b.ValidateMode{}); err != nil {
		t.Fatalf("full validation supplies foreign default: %v", err)
	}
	for _, tc := range []struct{ name, base, flag, path string }{
		{"reverse must", `{"watch:guard":"ok"}`, "bad", "/watch:guard"},
		{"stale when", `{"watch:fading":"here"}`, "drop", "/request:top/flag"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := moduleData(t, ctx, tc.base)
			if err := base.Validate(b.ValidateMode{}); err != nil {
				t.Fatal(err)
			}
			source := moduleData(t, ctx, fmt.Sprintf(`{"request:top":{"flag":%q}}`, tc.flag))
			candidate := func() *b.DataTree {
				tree, err := base.Duplicate()
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(tree.Close)
				if err := tree.Merge(source, b.MergeOpts{}); err != nil {
					t.Fatal(err)
				}
				return tree
			}
			if err := candidate().ValidateModule("request", b.ValidateMode{}); err != nil {
				t.Fatalf("scoped check: %v", err)
			}
			d := moduleDiagnostics(t, candidate().Validate(b.ValidateMode{}))
			if d[0].ValidationCode != b.ValidationMust || d[0].DataPath != tc.path {
				t.Fatalf("wrong full validation error: %+v", d)
			}
		})
	}
}

func TestValidateModulePreconditions(t *testing.T) {
	ctx := moduleValidationContext(t)
	tree := moduleData(t, ctx, `{"request:top":{"ref":"a"}}`)
	ref, err := tree.Get("/request:top/ref")
	if err != nil {
		t.Fatal(err)
	}
	reject := func(tree *b.DataTree, name string, mode b.ValidateMode) {
		t.Helper()
		err := tree.ValidateModule(name, mode)
		var failure *b.Error
		var diagnostics *b.ValidationErrors
		if !errors.As(err, &failure) || failure.RuleCode() != b.RuleCodeValidate || errors.As(err, &diagnostics) {
			t.Fatalf("want operational error for %q, got %v", name, err)
		}
	}
	for _, name := range []string{"", "request\x00suffix", "absent", "extra"} {
		reject(tree, name, b.ValidateMode{})
	}
	reject(tree, "request", b.ValidateMode{Present: true})
	imported, err := b.LoadModules([]string{batchModelDir(t)}, []string{"batch-rule"}, b.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer imported.Close()
	gate, err := imported.Schema("batch-gate")
	if err != nil || gate.IsImplemented() {
		t.Fatalf("expected imported-only gate module: %v", err)
	}
	empty := imported.NewData()
	defer empty.Close()
	reject(empty, "batch-gate", b.ValidateMode{})
	if v, _, err := ref.ValueStr(); err != nil || v != "a" {
		t.Fatalf("precondition changed handle: %q %v", v, err)
	}
	child, err := tree.UnlinkPath("/request:top/ref")
	if err != nil {
		t.Fatal(err)
	}
	defer child.Close()
	reject(child, "request", b.ValidateMode{})
	opaque, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{ParseOnly: true, Opaque: true}, []byte(`{"request:top":{},"request:unknown":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer opaque.Close()
	reject(opaque, "request", b.ValidateMode{})
	nested, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{ParseOnly: true, Opaque: true}, []byte(`{"request:top":{"unknown":"x"}}`))
	if err != nil {
		t.Fatal(err)
	}
	defer nested.Close()
	reject(nested, "request", b.ValidateMode{})
	action, err := ctx.ParseOp(b.FormatXML, b.OpTypeRPC, []byte(`<top xmlns="urn:request"><reset><amount>1</amount></reset></top>`))
	if err != nil {
		t.Fatal(err)
	}
	defer action.Close()
	reject(action, "request", b.ValidateMode{})
	tree.Close()
	for _, closed := range []*b.DataTree{tree, nil, {}} {
		if err := closed.ValidateModule("request", b.ValidateMode{}); !errors.Is(err, b.ErrContextClosed) {
			t.Fatalf("closed tree: %v", err)
		}
	}
}

// The native validator cannot resolve an XPath dependency on an unevaluated
// foreign when. Reject it before validation can change any data or handles.
func TestValidateModuleForeignWhen(t *testing.T) {
	ctx := constraintContext(t,
		"cond", `module cond {
 yang-version 1.1; namespace "urn:cond"; prefix c;
 leaf on {type boolean;}
 leaf gate {type string; when "/c:on = 'true'";}
 }`,
		"target", `module target {
 yang-version 1.1; namespace "urn:target"; prefix t; import cond {prefix c;}
 container top {
 leaf x {type string; when "/c:gate = 'open'";}
 leaf y {type string; must "/c:gate = 'open'";}
 }
 }`)
	for _, tc := range []struct{ name, leaf string }{{"must", "y"}, {"when", "x"}} {
		t.Run(tc.name, func(t *testing.T) {
			doc := fmt.Sprintf(`{"cond:on":true,"cond:gate":"shut","target:top":{%q:"v"}}`, tc.leaf)
			tree := moduleData(t, ctx, doc)
			gate, err := tree.Get("/cond:gate")
			if err != nil {
				t.Fatal(err)
			}
			err = tree.ValidateModule("target", b.ValidateMode{MultiError: true})
			var failure *b.Error
			var diagnostics *b.ValidationErrors
			if !errors.As(err, &failure) || failure.RuleCode() != b.RuleCodeValidate || errors.As(err, &diagnostics) {
				t.Errorf("expected operational error, got %v", err)
			}
			if value, _, err := gate.ValueStr(); err != nil || value != "shut" {
				t.Errorf("changed foreign handle: %q %v", value, err)
			}
			moduleDiagnostics(t, moduleData(t, ctx, doc).Validate(b.ValidateMode{}))
		})
	}
}

func TestValidateModuleParallel(t *testing.T) {
	ctx := moduleValidationContext(t)
	ctx.NewData().Close()
	for i := range 12 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			target := fmt.Sprint(i % 2)
			tree := moduleData(t, ctx, fmt.Sprintf(`{"ports:target":%q,"request:top":{"ref":"0"}}`, target))
			err := tree.ValidateModule("request", b.ValidateMode{})
			if target == "0" {
				if err != nil {
					t.Fatal(err)
				}
			} else if d := moduleDiagnostics(t, err); len(d) != 1 || d[0].ValidationCode != b.ValidationLeafref {
				t.Fatalf("wrong diagnostics: %+v", d)
			}
		})
	}
}

func TestValidateModuleConditionalDefault(t *testing.T) {
	ctx := constraintContext(t,
		"outside", `module outside {namespace "urn:outside"; prefix o; leaf keep {type string;}}`,
		"selected", `module selected {
 yang-version 1.1; namespace "urn:selected"; prefix s;
 leaf enabled {type boolean;}
 leaf gate {type string; when "/s:enabled = 'true'";}
 leaf d {type string; default "v"; when "/s:gate = 'open'";}
 leaf needs {type string; when "../d";}
 leaf absent {type string; when "not(../d)";}
 leaf check {type string; must "../gate";}
 }`)
	for _, tc := range []struct {
		name, input, path string
	}{
		{"removed", `"selected:absent":"v"`, ""},
		{"required", `"selected:needs":"v"`, "/selected:needs"},
		{"multi", `"selected:enabled":false,"selected:gate":"open","selected:check":"v"`, "/selected:gate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := moduleData(t, ctx, `{"outside:keep":"v",`+tc.input+`}`)
			err := tree.ValidateModule("selected", b.ValidateMode{MultiError: true})
			if tc.path == "" {
				if err != nil {
					t.Fatal(err)
				}
				if _, ok := tree.TryGet("/selected:d"); ok {
					t.Fatal("disabled default survived")
				}
			} else if d := moduleDiagnostics(t, err); d[0].DataPath != tc.path || d[0].ValidationCode != b.ValidationWhen {
				t.Fatalf("wrong conditional diagnostic: %+v", d)
			}
			if _, err := tree.Get("/outside:keep"); err != nil {
				t.Fatalf("lost foreign data: %v", err)
			}
		})
	}
}

func TestValidateModuleNestedForeignWhen(t *testing.T) {
	ctx := constraintContext(t,
		"peer", `module peer {
 yang-version 1.1; namespace "urn:peer"; prefix p;
 container top {
   leaf enabled {type boolean;}
   choice mode {
     case visible {
       when "enabled = 'true'";
       leaf nested {type string;}
     }
   }
 }
 }`,
		"local", `module local {
 yang-version 1.1; namespace "urn:local"; prefix l;
 import peer {prefix p;}
 leaf value {type string;}
 augment "/p:top" {
   when "p:enabled = 'true'";
   leaf added {type string;}
 }
 }`)
	for _, name := range []string{"nested", "local:added"} {
		t.Run(name, func(t *testing.T) {
			tree := moduleData(t, ctx, fmt.Sprintf(`{"local:value":"v","peer:top":{"enabled":true,%q:"x"}}`, name))
			value, err := tree.Get("/local:value")
			if err != nil {
				t.Fatal(err)
			}
			err = tree.ValidateModule("local", b.ValidateMode{})
			var failure *b.Error
			var diagnostics *b.ValidationErrors
			if !errors.As(err, &failure) || failure.RuleCode() != b.RuleCodeValidate || errors.As(err, &diagnostics) {
				t.Fatalf("want operational error, got %v", err)
			}
			if v, _, err := value.ValueStr(); err != nil || v != "v" {
				t.Fatalf("precondition changed handle: %q %v", v, err)
			}
			if err := tree.Validate(b.ValidateMode{}); err != nil {
				t.Fatal(err)
			}
			if err := tree.ValidateModule("local", b.ValidateMode{}); err != nil {
				t.Fatalf("evaluated foreign when: %v", err)
			}
		})
	}
}

// A query that skips over parents must agree with full validation while the
// conditions it reads in the other module are current. A query that reads a
// stale one may differ, so that is not tested. In the selected module, gate
// comes first so that its condition is still pending when near is evaluated.
func TestValidateModuleDescendantWhen(t *testing.T) {
	ctx := constraintContext(t,
		"peer", `module peer {
 yang-version 1.1; namespace "urn:peer"; prefix p;
 container top {
   leaf on {type boolean;}
   container box {when "../on = 'true'"; leaf mode {type string;}}
 }
 }`,
		"local", `module local {
 yang-version 1.1; namespace "urn:local"; prefix l; import peer {prefix p;}
 container own {
   container gate {when "/p:top/p:on = 'true'"; leaf deep {type string;}}
   leaf near {type string; when "//l:deep = 'v'";}
   leaf far {type string; when "//p:mode = 'v'";}
 }
 }`)
	for _, tc := range []struct {
		name, value, leaf string
		disable, valid    bool
	}{
		{"near-match", "v", "near", false, true},
		{"near-other-value", "w", "near", false, false},
		{"near-stale-parent", "v", "near", true, false},
		{"far-match", "v", "far", false, true},
		{"far-other-value", "w", "far", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := moduleData(t, ctx, fmt.Sprintf(
				`{"local:own":{"gate":{"deep":%q}},"peer:top":{"on":true,"box":{"mode":%q}}}`, tc.value, tc.value))
			if err := tree.Validate(b.ValidateMode{}); err != nil {
				t.Fatal(err)
			}
			if tc.disable {
				if _, err := tree.SetValue("/peer:top/on", "false"); err != nil {
					t.Fatal(err)
				}
			}
			if err := tree.Merge(moduleData(t, ctx, fmt.Sprintf(`{"local:own":{%q:"x"}}`, tc.leaf)), b.MergeOpts{}); err != nil {
				t.Fatal(err)
			}
			full, err := tree.Duplicate()
			if err != nil {
				t.Fatal(err)
			}
			defer full.Close()
			for _, check := range []struct {
				name string
				err  error
			}{
				{"module", tree.ValidateModule("local", b.ValidateMode{})},
				{"full", full.Validate(b.ValidateMode{})},
			} {
				t.Run(check.name, func(t *testing.T) {
					if tc.valid {
						if check.err != nil {
							t.Error(check.err)
						}
						return
					}
					d := moduleDiagnostics(t, check.err)
					if d[0].ValidationCode != b.ValidationWhen || d[0].DataPath != "/local:own/"+tc.leaf {
						t.Errorf("wrong error %+v", d)
					}
				})
			}
		})
	}
}

// The selected root can be first or last in the tree. Removing the first one
// must also move the tree's own pointer.
func TestValidateModuleRemoveOnlyRoot(t *testing.T) {
	for _, name := range []string{"alpha", "tail"} {
		t.Run(name, func(t *testing.T) {
			ctx := constraintContext(t,
				"base", `module base {namespace "urn:base"; prefix b; leaf enabled {type boolean;}}`,
				name, fmt.Sprintf(`module %s {namespace "urn:target"; prefix t;
 import base {prefix b;}
 leaf conditional {type string; when "/b:enabled = 'true'"; default "v";}
 }`, name))
			tree := moduleData(t, ctx, `{"base:enabled":true}`)
			for _, state := range []string{"true", "false", "true"} {
				if _, err := tree.SetValue("/base:enabled", state); err != nil {
					t.Fatal(err)
				}
				if err := tree.ValidateModule(name, b.ValidateMode{}); err != nil {
					t.Fatal(err)
				}
				if _, err := tree.Get("/base:enabled"); err != nil {
					t.Fatal(err)
				}
				if _, ok := tree.TryGet("/" + name + ":conditional"); ok != (state == "true") {
					t.Fatalf("default present = %t when enabled = %s", ok, state)
				}
			}
		})
	}
}

// The conditions inside anydata of another module are not evaluated, and nothing waits for them.
func TestValidateModuleReadsAnydata(t *testing.T) {
	for _, kind := range []string{"must", "when"} {
		ctx := constraintContext(t, "payload", `module payload {yang-version 1.1; namespace "urn:payload"; prefix p;
 anydata a; leaf mode {type string;} leaf x {type string; when "/p:mode = 'on'";}
}`, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m; import payload {prefix p;}
 leaf y {type string; `+kind+` "/p:a/p:x = 'in'";}
}`)
		for text, valid := range map[string]bool{"in": true, "out": false} {
			tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(`{"m:y":"ok","payload:a":{"payload:x":"`+text+`"}}`))
			if err != nil {
				t.Fatal(err)
			}
			err = tree.ValidateModule("m", b.ValidateMode{})
			tree.Close()
			if diagnostics := diagnosticsOf(err); valid && err != nil || !valid && (len(diagnostics) != 1 || diagnostics[0].DataPath != "/m:y") {
				t.Errorf("%s, text %q: got %v %+v", kind, text, err, diagnostics)
			}
		}
	}
}

// An invalid value is found and reported, also by a step that reads all nodes below.
func TestValidateReportsInvalidConditionalValue(t *testing.T) {
	for _, path := range []string{"/m:x", "//m:x", "../*[local-name() = 'x']"} {
		ctx := constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m;
 leaf mode {type string;} leaf x {type uint8; when "/m:mode = 'on'";} leaf y {type string; must "`+path+` = 'bad'";}
}`)
		tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Opaque: true, ParseOnly: true}, []byte(`{"m:mode":"on","m:x":"bad","m:y":"ok"}`))
		if err != nil {
			t.Fatal(err)
		}
		err = tree.Validate(b.ValidateMode{MultiError: true})
		tree.Close()
		if diagnostics := diagnosticsOf(err); len(diagnostics) != 1 || !strings.Contains(diagnostics[0].Message, `Invalid non-number-encoded uint8 value "bad"`) {
			t.Errorf("%s: got %v %+v", path, err, diagnostics)
		}
	}
}
