// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	b "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

// Register both modules before loading either, so callers control which one
// the engine implements first.
func conditionalModels(t *testing.T, consumer string) string {
	t.Helper()
	dir := t.TempDir()
	for name, model := range map[string]string{
		"provider": `module provider {
 yang-version 1.1; namespace "urn:provider"; prefix p;
 leaf enabled {type boolean;}
 leaf gate {type string; when "/p:enabled = 'true'";}
 }`,
		"consumer": `module consumer {
 yang-version 1.1; namespace "urn:consumer"; prefix c;
 import provider {prefix p;}
 import ietf-yang-metadata {prefix md;}
 md:annotation watch {type instance-identifier;}
 container top {
 ` + consumer + `
 }
 }`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name+".yang"), []byte(model), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// Conditions in earlier modules can read a node whose own condition has
// not yet been evaluated. Present changes traversal to data sibling order.
func TestValidateCrossModuleWhen(t *testing.T) {
	dir := conditionalModels(t, `
   leaf x {type string; when "/p:gate = 'open'";}
   leaf y {type string; must "../x";}`)
	for _, order := range [][]string{{"consumer", "provider"}, {"provider", "consumer"}} {
		ctx, err := b.LoadModules([]string{dir}, order, b.LoadOptions{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(ctx.Close)
		for _, present := range []bool{false, true} {
			for _, test := range []struct {
				name, extra string
				multi       bool
			}{
				{"when", "", false},
				{"must", `,"y":"must see x"`, false},
				{"multiple", `,"y":"must see x"`, true},
			} {
				for _, gate := range []string{"shut", "open"} {
					t.Run(fmt.Sprintf("%s-first/present-%t/%s/%s", order[0], present, test.name, gate), func(t *testing.T) {
						doc := fmt.Sprintf(`{"consumer:top":{"x":"value"%s},"provider:enabled":true,"provider:gate":%q}`, test.extra, gate)
						tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true, NoState: true}, []byte(doc))
						if err != nil {
							t.Fatal(err)
						}
						defer tree.Close()
						node, err := tree.Get("/consumer:top/x")
						if err != nil {
							t.Fatal(err)
						}
						err = tree.Validate(b.ValidateMode{NoState: true, Present: present, MultiError: test.multi})
						assertStale(t, node)
						if gate == "open" {
							if err != nil {
								t.Fatalf("valid dependency rejected: %v", err)
							}
							if _, err := tree.Get("/consumer:top/x"); err != nil {
								t.Fatalf("valid node missing: %v", err)
							}
							return
						}
						var diagnostics *b.ValidationErrors
						if !errors.As(err, &diagnostics) {
							t.Fatalf("expected failed when condition, got %v", err)
						}
						primary, ok := diagnostics.Primary()
						if !ok || primary.DataPath != "/consumer:top/x" || primary.ValidationCode != b.ValidationWhen {
							t.Fatalf("unexpected diagnostic: %+v", primary)
						}
					})
				}
			}
		}
	}
}

func TestValidateWhenChain(t *testing.T) {
	dir := t.TempDir()
	for name, model := range map[string]string{
		"alpha": `module alpha {
 yang-version 1.1; namespace "urn:alpha"; prefix a;
 import beta {prefix b;}
 leaf derived {type string; default "auto"; when "/b:guard = 'open'";}
 leaf explicit {type string; when "/b:guard = 'open'";}
 }`,
		"beta": `module beta {
 yang-version 1.1; namespace "urn:beta"; prefix b;
 import gamma {prefix g;}
 leaf guard {type string; when "/g:enabled = 'yes'";}
 }`,
		"gamma": `module gamma {
 yang-version 1.1; namespace "urn:gamma"; prefix g;
 leaf enabled {type string; when "/g:mode = 'set'";}
 leaf mode {type string;}
 }`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name+".yang"), []byte(model), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, err := b.LoadModules([]string{dir}, []string{"alpha", "beta", "gamma"}, b.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer ctx.Close()
	for _, tc := range []struct {
		name, gate, extra    string
		wantDefault, invalid bool
	}{
		{"resolve", "open", `"alpha:explicit":"x",`, true, false},
		{"reject", "shut", `"alpha:explicit":"x",`, false, true},
		{"remove-first-default", "shut", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := fmt.Sprintf(`{%s"beta:guard":%q,"gamma:enabled":"yes","gamma:mode":"set"}`, tc.extra, tc.gate)
			tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(doc))
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Close()
			err = tree.Validate(b.ValidateMode{NoState: true, MultiError: true})
			if tc.invalid {
				var ve *b.ValidationErrors
				if !errors.As(err, &ve) {
					t.Fatalf("expected failed condition, got %v", err)
				}
				if d, ok := ve.Primary(); !ok || d.ValidationCode != b.ValidationWhen || d.DataPath != "/alpha:explicit" {
					t.Fatalf("diagnostic: %+v", d)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, found := tree.TryGet("/alpha:derived"); found != tc.wantDefault {
				t.Fatalf("default present = %t", found)
			}
			for _, path := range []string{"/beta:guard", "/gamma:enabled", "/gamma:mode"} {
				if _, err := tree.Get(path); err != nil {
					t.Fatalf("lost sibling %s: %v", path, err)
				}
			}
		})
	}
}

func TestValidateDeferredDefaultBeforeDependentWhen(t *testing.T) {
	dir := conditionalModels(t, `
   leaf d {type string; default "v"; when "/p:gate = 'shut'";}
   leaf x {type string; when "/p:gate = 'open' and not(../d)";}
   leaf needs-d {type string; when "../d";}
   leaf ref {type leafref {path "../d";}}`)
	for _, order := range [][]string{{"consumer", "provider"}, {"provider", "consumer"}} {
		ctx, err := b.LoadModules([]string{dir}, order, b.LoadOptions{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(ctx.Close)
		for _, tc := range []struct {
			leaf, gate string
			want       b.ValidationCode
		}{
			{"x", "open", b.ValidationNone},
			{"needs-d", "open", b.ValidationWhen},
			{"ref", "open", b.ValidationLeafref},
			{"needs-d", "shut", b.ValidationNone},
			{"ref", "shut", b.ValidationNone},
		} {
			t.Run(order[0]+"/"+tc.leaf+"/"+tc.gate, func(t *testing.T) {
				doc := fmt.Sprintf(`{"consumer:top":{%q:"v"},"provider:enabled":true,"provider:gate":%q}`, tc.leaf, tc.gate)
				tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(doc))
				if err != nil {
					t.Fatal(err)
				}
				defer tree.Close()
				err = tree.Validate(b.ValidateMode{})
				if tc.want != b.ValidationNone {
					var ve *b.ValidationErrors
					if !errors.As(err, &ve) {
						t.Fatalf("expected validation failure for %s, got %v", tc.leaf, err)
					}
					if d, ok := ve.Primary(); !ok || d.ValidationCode != tc.want || d.DataPath != "/consumer:top/"+tc.leaf {
						t.Fatalf("wrong diagnostic: %+v", d)
					}
					return
				}
				if err != nil {
					t.Fatalf("default should resolve before %s: %v", tc.leaf, err)
				}
				if _, found := tree.TryGet("/consumer:top/d"); found != (tc.gate == "shut") {
					t.Fatalf("conditional default present = %t", found)
				}
				if _, err := tree.Get("/consumer:top/" + tc.leaf); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestValidateRemoveConditionalRoot(t *testing.T) {
	dir := conditionalModels(t, `
   presence "configured"; when "/p:enabled = 'true'";
   leaf x {type string; when "/p:gate = 'open'";}
   leaf ref {type leafref {path "/p:gate";}}`)
	ctx, err := b.LoadModules([]string{dir}, []string{"consumer", "provider"}, b.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer ctx.Close()
	for _, present := range []bool{false, true} {
		t.Run(fmt.Sprintf("present-%t", present), func(t *testing.T) {
			mode := b.ValidateMode{Present: present}
			tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(`{"consumer:top":{"ref":"open","@ref":{"consumer:watch":"/provider:gate"}},"provider:enabled":true,"provider:gate":"open"}`))
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Close()
			if err := tree.Validate(mode); err != nil {
				t.Fatal(err)
			}
			value := "value"
			if _, err := tree.NewPath("/consumer:top/x", &value, b.NewPathOpts{}); err != nil {
				t.Fatal(err)
			}
			if _, err := tree.SetValue("/provider:enabled", "false"); err != nil {
				t.Fatal(err)
			}
			if err := tree.Validate(mode); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{"/consumer:top", "/provider:gate"} {
				if _, found := tree.TryGet(path); found {
					t.Fatalf("disabled %s survived", path)
				}
			}
			if _, err := tree.Get("/provider:enabled"); err != nil {
				t.Fatal(err)
			}
			if err := tree.Validate(mode); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A rejected new node must not stop a later pass from removing data that was
// valid before its condition became false.
func TestValidateRetryAfterWhenError(t *testing.T) {
	ctx := constraintContext(t, "retry", `module retry {
 yang-version 1.1; namespace "urn:retry"; prefix r;
 leaf on {type boolean;}
 leaf previous {type string; when "/r:on = 'true'";}
 leaf invalid {type string; when "/r:on = 'true'";}
 }`)
	tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(`{"retry:on":true,"retry:previous":"previous"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	if err := tree.Validate(b.ValidateMode{}); err != nil {
		t.Fatal(err)
	}
	if _, err := tree.SetValue("/retry:on", "false"); err != nil {
		t.Fatal(err)
	}
	v := "new"
	if _, err := tree.NewPath("/retry:invalid", &v, b.NewPathOpts{}); err != nil {
		t.Fatal(err)
	}
	var ve *b.ValidationErrors
	if err := tree.Validate(b.ValidateMode{}); !errors.As(err, &ve) {
		t.Fatalf("expected invalid new node: %v", err)
	}
	if d, ok := ve.Primary(); !ok || d.DataPath != "/retry:invalid" || d.ValidationCode != b.ValidationWhen {
		t.Fatalf("unexpected failure: %+v", d)
	}
	if err := tree.RemovePath("/retry:invalid"); err != nil {
		t.Fatal(err)
	}
	if err := tree.Validate(b.ValidateMode{}); err != nil {
		t.Fatal(err)
	}
	if _, found := tree.TryGet("/retry:previous"); found {
		t.Fatal("disabled node survived retry")
	}
}

func TestValidateOnlyConditionalDefault(t *testing.T) {
	ctx := constraintContext(t, "sole", `module sole {
 yang-version 1.1; namespace "urn:sole"; prefix s;
 leaf on {type boolean;}
 leaf implicit {type string; default "v"; when "/s:on = 'true'";}
 }`)
	tree := ctx.NewData()
	defer tree.Close()
	for range 2 {
		if err := tree.Validate(b.ValidateMode{NoState: true}); err != nil {
			t.Fatal(err)
		}
		if roots, err := tree.RootNodes(); err != nil || !roots.IsEmpty() {
			t.Fatalf("expected empty tree after validation, got %+v, %v", roots, err)
		}
	}
}

func TestValidatePendingDefaultMultiError(t *testing.T) {
	ctx := constraintContext(t, "pending", `module pending {
 yang-version 1.1; namespace "urn:pending"; prefix p;
 leaf enabled {type boolean;}
 leaf gate {type string; when "/p:enabled = 'true'";}
 leaf d {type string; default "v"; when "/p:gate = 'open'";}
 leaf y {type string; must "../d";}
 leaf required {type string; mandatory true;}
 }`)
	doc := []byte(`{"pending:enabled":false,"pending:gate":"open","pending:y":"a"}`)
	tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, doc)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	var ve *b.ValidationErrors
	if err := tree.Validate(b.ValidateMode{MultiError: true}); !errors.As(err, &ve) {
		t.Fatalf("expected validation diagnostics: %v", err)
	}
	var gate, required bool
	for _, d := range ve.Diagnostics() {
		if d.DataPath == "/pending:gate" && d.ValidationCode == b.ValidationWhen {
			gate = true
		}
		if d.ValidationCode == b.ValidationMandatory {
			required = true
		}
	}
	if !gate || !required {
		t.Fatalf("missing when or mandatory diagnostic: %+v", ve.Diagnostics())
	}
}

func TestValidateConditionalMandatoryMultiError(t *testing.T) {
	ctx := constraintContext(t, "pending", `module pending {
 yang-version 1.1; namespace "urn:pending"; prefix p;
 leaf enabled {type boolean;}
 leaf gate {type string; when "/p:enabled = 'true'";}
 leaf req {type string; mandatory true; when "/p:gate = 'open'";}
 }`)
	doc := []byte(`{"pending:enabled":false,"pending:gate":"open"}`)
	check := func(err error, code b.RuleCode) {
		t.Helper()
		var ve *b.ValidationErrors
		if !errors.As(err, &ve) {
			t.Fatalf("expected structured %s diagnostics: %v", code, err)
		}
		if d, ok := ve.Primary(); !ok || d.Code != code || d.DataPath != "/pending:gate" || d.ValidationCode != b.ValidationWhen {
			t.Fatalf("missing when diagnostic: %+v", ve.Diagnostics())
		}
	}
	mode := b.ValidateMode{MultiError: true}
	parsed, err := ctx.ParseWithValidation(b.FormatJSONIETF, b.ParseMode{Strict: true}, mode, doc)
	if parsed != nil {
		parsed.Close()
		t.Fatal("invalid data returned a tree")
	}
	check(err, b.RuleCodeParse)

	tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, doc)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	check(tree.Validate(mode), b.RuleCodeValidate)
}

func TestValidateDescendantDefaults(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf mode {type string;}
 leaf a {type string; default "1"; when "//m:mode = 'on'";}
 leaf b {type string; default "2"; when "//m:mode = 'on'";}
 }`)
	for _, doc := range []string{`{"m:mode":"on"}`, `{"m:mode":"on","m:a":"v","m:b":"w"}`} {
		tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tree.Close)
		for range 2 {
			if err := tree.Validate(b.ValidateMode{}); err != nil {
				t.Errorf("failed %s: %v", doc, err)
				break
			}
			for _, p := range []string{"/m:a", "/m:b"} {
				if _, err := tree.Get(p); err != nil {
					t.Errorf("missing %s: %v", p, err)
				}
			}
		}
	}
}

// A named axis can reach x without ever selecting its conditional parent.
func TestValidateDescendantPendingParent(t *testing.T) {
	for _, selector := range []string{
		"//m:x", "/descendant::m:x", "/descendant-or-self::m:x",
		"preceding::m:x", "/m:mode/following::m:x",
	} {
		t.Run(selector, func(t *testing.T) {
			ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf mode {type string;}
 container top {
  container p {when "/m:mode = 'on'"; leaf x {type string; default "v";}}
  leaf y {type string; when "`+selector+`";}
 }
 }`)
			for _, mode := range []string{"on", "off"} {
				doc := fmt.Sprintf(`{"m:mode":%q,"m:top":{"y":"1"}}`, mode)
				tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(doc))
				if err != nil {
					t.Fatal(err)
				}
				err = tree.Validate(b.ValidateMode{})
				tree.Close()
				if mode == "on" {
					if err != nil {
						t.Fatalf("enabled parent rejected: %v", err)
					}
					continue
				}
				var ve *b.ValidationErrors
				if !errors.As(err, &ve) {
					t.Fatalf("want rejected y: %v", err)
				}
				if d, ok := ve.Primary(); !ok || d.DataPath != "/m:top/y" || d.ValidationCode != b.ValidationWhen {
					t.Fatalf("wrong error: %+v", ve.Diagnostics())
				}
			}
		})
	}
}

// RFC 7950 section 7.21.5 hides the nodes added by a uses, augment, choice or
// case while its own when is evaluated. A match below one of them must be
// skipped. Waiting for it would make the condition depend on itself.
func TestDescendantWhenIgnoresOwnNodes(t *testing.T) {
	const added = `container a {container r {leaf x {type string;}}} container e {container r {leaf x {type string;}}}`
	const outside = `container c {leaf x {type string;}}`
	for _, tc := range []struct{ name, body string }{
		{"uses", `grouping g {` + added + `} container p {` + outside + ` uses g {when "%s";}}`},
		{"augment", `container p {` + outside + `} augment "/m:p" {when "%s"; ` + added + `}`},
		{"choice", `container p {` + outside + ` choice h {when "%s"; case k {` + added + `}}}`},
		{"case", `container p {` + outside + ` choice h {case k {when "%s"; ` + added + `}}}`},
	} {
		for _, selector := range []string{"descendant::m:x", ".//m:x", "//m:x", "/descendant::m:x"} {
			t.Run(tc.name+"/"+selector, func(t *testing.T) {
				ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m; `+fmt.Sprintf(tc.body, selector+" = 'on'")+`}`)
				for _, mode := range []string{"on", "off"} {
					// The added leaves always hold "on". Only c/x may satisfy the condition.
					checkCondition(t, ctx, fmt.Sprintf(`{"m:p":{"c":{"x":%q},"a":{"r":{"x":"on"}},"e":{"r":{"x":"on"}}}}`, mode), mode == "on")
				}
			})
		}
	}
}

// Named child steps use a hash lookup, which needs the same rule. The outside
// leaf decides the result, so the condition is evaluated and not skipped.
func TestChildWhenIgnoresOwnNodes(t *testing.T) {
	const added = `container a {container r {leaf x {type string;}}}`
	for _, tc := range []struct {
		name, body string
		local      bool // the compiler accepts a relative path to the added node
	}{
		{"uses", `grouping g {` + added + `} container p {leaf o {type string;} uses g {when "%s";}}`, false},
		{"augment", `container p {leaf o {type string;}} augment "/m:p" {when "%s"; ` + added + `}`, false},
		{"choice", `container p {leaf o {type string;} choice h {when "%s"; case k {` + added + `}}}`, true},
		{"case", `container p {leaf o {type string;} choice h {case k {when "%s"; ` + added + `}}}`, true},
		{"node", `container p {leaf o {type string;} container a {when "%s"; container r {leaf x {type string;}}}}`, false},
	} {
		selectors := []string{"not(//m:p/m:a)", "not(/m:p/m:a)", "not(//m:p/m:a/m:r/m:x)"}
		if tc.local {
			selectors = append(selectors, "not(m:a)", "not(m:a/m:r/m:x)")
		}
		if tc.name == "node" {
			// RFC 7950 leaves the context node in place without its children.
			selectors = []string{
				"//m:p/m:a", "/m:p/m:a", "not(//m:p/m:a/m:r/m:x)",
				"not(/m:p/m:a//m:x)", "not(descendant::m:x)", "not(.//m:x)",
			}
		}
		for _, selector := range selectors {
			t.Run(tc.name+"/"+selector, func(t *testing.T) {
				ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m; `+fmt.Sprintf(tc.body, selector+" and /m:p/m:o = 'on'")+`}`)
				for _, mode := range []string{"on", "off"} {
					checkCondition(t, ctx, fmt.Sprintf(`{"m:p":{"o":%q,"a":{"r":{"x":"v"}}}}`, mode), mode == "on")
				}
			})
		}
	}
}

// Two entries hold the same conditional container. Neither condition may
// see, or wait for, the other instance.
func TestWhenIgnoresOtherInstances(t *testing.T) {
	for _, when := range []string{
		"//m:enabled = 'true'", "/descendant::m:enabled = 'true'", "preceding::m:enabled = 'true'",
		"/m:global/m:enabled = 'true' and count(//m:enabled) = 1",
	} {
		t.Run(when, func(t *testing.T) {
			ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container global {leaf enabled {type boolean;}}
 list port {
  key name; leaf name {type string;}
  container ospf {when "`+when+`"; container timers {leaf enabled {type boolean;}}}
 }}`)
			for _, enabled := range []bool{true, false} {
				checkCondition(t, ctx, fmt.Sprintf(`{"m:global":{"enabled":%t},"m:port":[
 {"name":"1","ospf":{"timers":{"enabled":true}}},{"name":"2","ospf":{"timers":{"enabled":true}}}]}`, enabled), enabled)
			}
		})
	}
	t.Run("list", func(t *testing.T) {
		ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container p {leaf o {type string;} list l {key k; when "count(//m:p/m:l) = 1 and ../m:o = 'on'"; leaf k {type string;}}}}`)
		for _, mode := range []string{"on", "off"} {
			checkCondition(t, ctx, fmt.Sprintf(`{"m:p":{"o":%q,"l":[{"k":"1"},{"k":"2"}]}}`, mode), mode == "on")
		}
	})
}

// The schema compiler rejects only some conditions that read the value of
// their own node. For the rest, RFC 7950 leaves a node without a value.
func TestWhenIgnoresOwnValue(t *testing.T) {
	const reads = `not(contains(/m:p/m:a, 'x')) and not(contains(., 'x')) and string-length(/m:p/m:a) = 0
 and not(/m:p/m:a[. = 'x']) and not(text() = 'x') and not(contains(/m:p, 'x'))`
	for _, tc := range []struct{ name, body, value, when string }{
		{"leaf", "leaf a {type string; when %q;}", `"x"`, reads},
		{"leaf-list", "leaf-list a {type string; when %q;}", `["x"]`, reads},
		{"list", "list a {key x; when %q; leaf x {type string;}}", `[{"x":"x"}]`, reads},
		{"container", "container a {when %q; leaf x {type string;}}", `{"x":"x"}`, reads},
		{"anydata", "anydata a {when %q;}", `{"x":"x"}`, reads},
		{"uses", "uses g {when %q;}", `"x"`, "not(contains(/m:p, 'x')) and not(contains(., 'x'))"},
		{"enum", "leaf a {type enumeration {enum x {value 7;}} when %q;}", `"x"`, "not(enum-value(/m:p/m:a) = 7)"},
		{"identity", "leaf a {type identityref {base m:i;} when %q;}", `"x"`, "not(derived-from(/m:p/m:a, 'm:i')) and not(derived-from-or-self(., 'm:x'))"},
		{"bits", "leaf a {type bits {bit x;} when %q;}", `"x"`, "not(bit-is-set(/m:p/m:a, 'x'))"},
		{"leafref", "leaf a {type leafref {path '/m:target';} when %q;}", `"x"`, "not(deref(/m:p/m:a))"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 identity i; identity x {base i;} leaf target {type string;}
 grouping g {leaf a {type string;}}
 container p {leaf o {type string;} `+fmt.Sprintf(tc.body, tc.when+" and /m:p/m:o = 'on'")+`}}`)
			for _, mode := range []string{"on", "off"} {
				checkCondition(t, ctx, fmt.Sprintf(`{"m:target":"x","m:p":{"o":%q,"a":%s}}`, mode, tc.value), mode == "on")
			}
		})
	}
}

// The engine checks whether a mandatory node is required by evaluating its
// condition against a placeholder. The placeholder has no value either.
func TestWhenIgnoresMissingMandatoryNode(t *testing.T) {
	for _, tc := range []struct{ name, body, when string }{
		{"uses", "uses g {when %q;}", "not(/m:p/m:a)"},
		{"leaf", "leaf a {type string; mandatory true; when %q;}", "/m:p/m:a and not(contains(/m:p/m:a, 'x')) and not(text())"},
		{"enum", "leaf a {type enumeration {enum x {value 7;}} mandatory true; when %q;}", "not(enum-value(/m:p/m:a) = 7)"},
		{"identity", "leaf a {type identityref {base m:i;} mandatory true; when %q;}", "not(derived-from(/m:p/m:a, 'm:i'))"},
		{"bits", "leaf a {type bits {bit x;} mandatory true; when %q;}", "not(bit-is-set(/m:p/m:a, 'x'))"},
		{"leafref", "leaf a {type leafref {path '/m:target';} mandatory true; when %q;}", "not(deref(/m:p/m:a))"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 identity i; identity x {base i;} leaf target {type string;}
 grouping g {leaf a {type string; mandatory true;}}
 container p {leaf o {type string;} `+fmt.Sprintf(tc.body, tc.when+" and /m:p/m:o = 'on'")+`}}`)
			checkCondition(t, ctx, `{"m:p":{"o":"off"}}`, true)
			doc := []byte(`{"m:p":{"o":"on"}}`)
			_, parseErr := ctx.ParseWithValidation(b.FormatJSONIETF, b.ParseMode{Strict: true}, b.ValidateMode{}, doc)
			tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, doc)
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Close()
			for _, err := range []error{parseErr, tree.Validate(b.ValidateMode{})} {
				var ve *b.ValidationErrors
				if !errors.As(err, &ve) {
					t.Fatalf("want a missing mandatory node, got %v", err)
				}
				if d, ok := ve.Primary(); !ok || d.ValidationCode != b.ValidationMandatory {
					t.Errorf("wrong error: %+v", ve.Diagnostics())
				}
			}
		})
	}
}

// Opaque parsing keeps an invalid value as a node without a schema. Functions
// that read the stored value directly must not dereference that schema.
func TestValidateReadsOpaqueNode(t *testing.T) {
	for _, tc := range []struct{ name, leaf, expr string }{
		{"enum", "enumeration {enum x;}", "enum-value(/m:p/m:a) = 0"},
		{"bits", "bits {bit x;}", "bit-is-set(/m:p/m:a, 'x')"},
		{"leafref", "leafref {path '/m:n';}", "deref(/m:p/m:a)"},
	} {
		for _, kind := range []string{"must", "when"} {
			t.Run(tc.name+"/"+kind, func(t *testing.T) {
				ctx := constraintContext(t, "m", fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix m; leaf n {type uint8;}
 container p {leaf a {type %s} leaf z {%s %q; type string;}}}`, tc.leaf, kind, tc.expr))
				tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Opaque: true, ParseOnly: true}, []byte(`{"m:p":{"a":"zz","z":"v"}}`))
				if err != nil {
					t.Fatal(err)
				}
				defer tree.Close()
				var ve *b.ValidationErrors
				if err := tree.Validate(b.ValidateMode{}); !errors.As(err, &ve) {
					t.Fatalf("want validation errors, got %v", err)
				}
			})
		}
	}
}

// Defaults are added module by module, and a conditional default is
// provisional until its own condition is checked. No condition may read
// either too early.
func TestParseConditionsWaitForDefaults(t *testing.T) {
	const mode = `
 leaf mode {type string; default "on";}
 leaf a {type string; when "%s = 'on'";}
 leaf b {type string; when "%[1]s = 'on'";}
 leaf c {type string; when "not(%[1]s = 'on')";}`
	const provisional = `
 leaf on {type boolean;}
 leaf gate {type string; when "/m:on = 'true'";}
 container p {leaf d {type string; default "v"; when "/m:on = 'false'";}}
 leaf x {type string; when "%s";}`
	for _, tc := range []struct {
		name, schema, doc string
		valid             bool
	}{
		{"descendant-default", fmt.Sprintf(mode, "//m:mode"), `{"m:a":"1","m:b":"2"}`, true},
		{"descendant-default-off", fmt.Sprintf(mode, "//m:mode"), `{"m:c":"1"}`, false},
		{"path-default", fmt.Sprintf(mode, "/m:mode"), `{"m:a":"1","m:b":"2"}`, true},
		{"path-default-off", fmt.Sprintf(mode, "/m:mode"), `{"m:c":"1"}`, false},
		{"descendant-provisional", fmt.Sprintf(provisional, "//m:d"), `{"m:on":true,"m:gate":"g","m:p":{},"m:x":"1"}`, false},
		{"descendant-confirmed", fmt.Sprintf(provisional, "//m:d"), `{"m:on":false,"m:p":{},"m:x":"1"}`, true},
		{"path-provisional", fmt.Sprintf(provisional, "/m:p/m:d"), `{"m:on":true,"m:gate":"g","m:p":{},"m:x":"1"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;`+tc.schema+`}`)
			checkCondition(t, ctx, tc.doc, tc.valid)
		})
	}
}

// LYB carries no record of an unevaluated condition when it is shrunk or
// comes from a tree that was only parsed.
func TestParseLYBConditions(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container interface {
  leaf type {type string;}
  container ethernet {when "../type = 'eth'"; presence p; leaf speed {type string;}}
  leaf mtu {type uint16; default 1500; when "../ethernet/speed";}
 }}`)
	for _, tc := range []struct {
		name              string
		kind              string
		parseOnly, shrink bool
		valid             bool
	}{
		{"validated", "eth", false, false, true},
		{"validated-shrunk", "eth", false, true, true},
		{"parsed", "eth", true, false, true},
		{"parsed-shrunk", "eth", true, true, true},
		{"parsed-invalid", "ppp", true, false, false},
		{"parsed-invalid-shrunk", "ppp", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := fmt.Sprintf(`{"m:interface":{"type":%q,"ethernet":{"speed":"1g"}}}`, tc.kind)
			source, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: tc.parseOnly}, []byte(doc))
			if err != nil {
				t.Fatal(err)
			}
			defer source.Close()
			lyb, err := source.Serialize(b.FormatLYB, b.SerializeFlags{Siblings: true, Shrink: tc.shrink})
			if err != nil {
				t.Fatal(err)
			}
			tree, err := ctx.ParseWithValidation(b.FormatLYB, b.ParseMode{Strict: true}, b.ValidateMode{}, lyb)
			if tree != nil {
				defer tree.Close()
			}
			if !tc.valid {
				var ve *b.ValidationErrors
				if !errors.As(err, &ve) {
					t.Fatalf("want a failed when condition, got %v", err)
				}
				if d, ok := ve.Primary(); !ok || d.ValidationCode != b.ValidationWhen || d.DataPath != "/m:interface/ethernet" {
					t.Fatalf("wrong error: %+v", ve.Diagnostics())
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, found := tree.TryGet("/m:interface/mtu"); !found {
				t.Error("conditional default is missing")
			}
		})
	}
}

// checkCondition runs doc through parse-time and standalone validation. An
// invalid document must fail on a false when, never on an unresolved one.
func checkCondition(t *testing.T, ctx *b.Context, doc string, valid bool) {
	t.Helper()
	parsed, parseErr := ctx.ParseWithValidation(b.FormatJSONIETF, b.ParseMode{Strict: true}, b.ValidateMode{}, []byte(doc))
	if parsed != nil {
		parsed.Close()
	}
	tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	for _, check := range []struct {
		op  string
		err error
	}{{"parse", parseErr}, {"validate", tree.Validate(b.ValidateMode{})}} {
		if valid {
			if check.err != nil {
				t.Errorf("%s rejected valid data %s: %v", check.op, doc, check.err)
			}
			continue
		}
		var ve *b.ValidationErrors
		if !errors.As(check.err, &ve) {
			t.Errorf("%s of %s: want a failed when condition, got %v", check.op, doc, check.err)
		} else if d, ok := ve.Primary(); !ok || d.ValidationCode != b.ValidationWhen {
			t.Errorf("%s of %s: wrong error: %+v", check.op, doc, ve.Diagnostics())
		}
	}
}

// A failed parent shared by the match and the context cannot remove one
// without the other. In MultiError mode both independent must checks can run.
func TestValidateDescendantLocalMustMultiError(t *testing.T) {
	for _, must := range []string{".//m:x != 'bad'", "not(preceding::m:w = 'bad')", "not(//m:x = 'bad')"} {
		t.Run(must, func(t *testing.T) {
			ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf on {type boolean;}
 container p {
  when "/m:on = 'true'";
  container v {leaf w {type string;}}
  container q {
   must "`+must+`";
   container r {leaf x {type string;}}
  }
  leaf z {type string; must ". != 'bad'";}
 }
 }`)
			doc := []byte(`{"m:on":false,"m:p":{"v":{"w":"bad"},"q":{"r":{"x":"bad"}},"z":"bad"}}`)
			tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, doc)
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Close()
			var ve *b.ValidationErrors
			if err := tree.Validate(b.ValidateMode{MultiError: true}); !errors.As(err, &ve) {
				t.Fatalf("expected validation diagnostics: %v", err)
			}
			var parent, q, z bool
			for _, d := range ve.Diagnostics() {
				parent = parent || d.DataPath == "/m:p" && d.ValidationCode == b.ValidationWhen
				q = q || d.DataPath == "/m:p/q" && d.ValidationCode == b.ValidationMust
				z = z || d.DataPath == "/m:p/z" && d.ValidationCode == b.ValidationMust
			}
			if !parent || !q || !z {
				t.Fatalf("want the parent condition and both must diagnostics, got %+v", ve.Diagnostics())
			}
		})
	}
}

func TestValidateRemoveOpaqueDescendant(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf enabled {type boolean;}
 container p {presence "configured"; when "/m:enabled = 'true'"; leaf known {type string;}}
 leaf ref {type leafref {path "/m:enabled";}}
 }`)
	tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Opaque: true, ParseOnly: true}, []byte(`{"m:enabled":true,"m:p":{"unknown":"v"},"m:ref":true}`))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	var ve *b.ValidationErrors
	if err := tree.Validate(b.ValidateMode{}); !errors.As(err, &ve) {
		t.Fatalf("want rejected opaque: %v", err)
	}
	if _, err := tree.SetValue("/m:enabled", "false"); err != nil {
		t.Fatal(err)
	}
	if _, err := tree.SetValue("/m:ref", "false"); err != nil {
		t.Fatal(err)
	}
	if err := tree.Validate(b.ValidateMode{}); err != nil {
		t.Fatal(err)
	}
	if _, ok := tree.TryGet("/m:p"); ok {
		t.Fatal("disabled parent survived")
	}
}

// The pinned compiler can miss a cycle through a descendant selector.
// Validating during parse must not discard conditions that cannot resolve.
func TestParseDescendantConditions(t *testing.T) {
	const cycle = `
 container top {
  container p {when "not(../y)"; leaf x {type string;}}
  leaf y {type string; when "//m:x";}
 }`
	const siblings = `
 leaf mode {type string;}
 leaf a {type string; when "//m:mode = 'on'";}
 leaf b {type string; when "//m:mode = 'on'";}`
	for _, tc := range []struct {
		name, schema, doc string
		valid             bool
	}{
		{"active", siblings, `{"m:mode":"on","m:a":"a","m:b":"b"}`, true},
		{"inactive", siblings, `{"m:mode":"off","m:a":"a","m:b":"b"}`, false},
		{"cycle", cycle, `{"m:top":{"p":{"x":"1"},"y":"1"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;`+tc.schema+`}`)
			for _, multi := range []bool{false, true} {
				mode := b.ParseMode{Strict: true}
				var tree *b.DataTree
				var err error
				if multi {
					tree, err = ctx.ParseWithValidation(b.FormatJSONIETF, mode, b.ValidateMode{MultiError: true}, []byte(tc.doc))
				} else {
					tree, err = ctx.Parse(b.FormatJSONIETF, mode, []byte(tc.doc))
				}
				if tree != nil {
					tree.Close()
				}
				if (err == nil) != tc.valid || (tree != nil) != tc.valid {
					t.Errorf("multi=%t: tree returned=%t, err=%v", multi, tree != nil, err)
				}
				if tc.name == "cycle" && err != nil && !strings.Contains(err.Error(), "Unresolved when condition") {
					t.Errorf("multi=%t: expected unresolved condition, got %v", multi, err)
				}
				if tc.name != "cycle" {
					continue
				}
				standalone, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(tc.doc))
				if err != nil {
					t.Fatal(err)
				}
				err = standalone.Validate(b.ValidateMode{MultiError: multi})
				standalone.Close()
				if err == nil || !strings.Contains(err.Error(), "Unresolved when condition") {
					t.Errorf("standalone multi=%t: expected unresolved condition, got %v", multi, err)
				}
			}
			if tc.name != "cycle" {
				checkCondition(t, ctx, tc.doc, tc.valid)
			}
		})
	}
	// A later cycle must not hide a value error recorded during parsing.
	t.Run("cycle-with-invalid-value", func(t *testing.T) {
		ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf n {type uint8;}`+cycle+`}`)
		doc := []byte(`{"m:n":290,"m:top":{"p":{"x":"1"},"y":"1"}}`)
		tree, err := ctx.ParseWithValidation(b.FormatJSONIETF, b.ParseMode{Strict: true}, b.ValidateMode{MultiError: true}, doc)
		if tree != nil {
			tree.Close()
			t.Fatal("invalid data returned a tree")
		}
		var ve *b.ValidationErrors
		if !errors.As(err, &ve) {
			t.Fatalf("expected structured parse diagnostics, got %v", err)
		}
		if d, ok := ve.Primary(); !ok || d.Code != b.RuleCodeParse || d.SchemaPath != "/m:n" {
			t.Fatalf("missing original value error: %+v", ve.Diagnostics())
		}
		for _, d := range ve.Diagnostics() {
			if strings.Contains(d.Message, "Unresolved when condition") {
				return
			}
		}
		t.Fatalf("missing unresolved condition: %+v", ve.Diagnostics())
	})
}

// A default added in a later module may wait on an explicit node whose
// condition already failed. Independent final checks must still run.
func TestParseCrossModuleWhenMultiError(t *testing.T) {
	dir := conditionalModels(t, `
   leaf d {type string; default "v"; when "/p:gate = 'open'";}
   leaf required {type string; mandatory true;}`)
	ctx, err := b.LoadModules([]string{dir}, []string{"provider", "consumer"}, b.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer ctx.Close()
	doc := []byte(`{"provider:enabled":false,"provider:gate":"open"}`)
	tree, err := ctx.ParseWithValidation(b.FormatJSONIETF, b.ParseMode{Strict: true}, b.ValidateMode{MultiError: true}, doc)
	if tree != nil {
		tree.Close()
		t.Fatal("invalid data returned a tree")
	}
	var ve *b.ValidationErrors
	if !errors.As(err, &ve) {
		t.Fatalf("expected structured parse diagnostics, got %v", err)
	}
	var gate, required bool
	for _, d := range ve.Diagnostics() {
		if d.Code != b.RuleCodeParse {
			t.Fatalf("unexpected diagnostic code: %+v", d)
		}
		gate = gate || d.ValidationCode == b.ValidationWhen && d.DataPath == "/provider:gate"
		required = required || d.ValidationCode == b.ValidationMandatory && d.DataPath == "/consumer:top"
	}
	if ve.Len() != 2 || !gate || !required {
		t.Fatalf("want the failed gate and missing mandatory leaf, got %+v", ve.Diagnostics())
	}
}
