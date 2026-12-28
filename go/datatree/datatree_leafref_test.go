// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
	"github.com/signalbreak-labs/cambium/go/datatree"
)

const lrAbsSchema = `module lr {
    namespace "urn:lr"; prefix lr;
    list user { key name; leaf name { type string; } }
    leaf admin { type leafref { path "/lr:user/lr:name"; } }
}`

func TestLeafRefAbsoluteInstance(t *testing.T) {
	mod := loadModSrc(t, lrAbsSchema, "lr")
	if err := validateOne(t, mod, `{"lr:user":[{"name":"alice"},{"name":"bob"}],"lr:admin":"alice"}`); err != nil {
		t.Fatalf("admin=alice exists, should be valid: %v", err)
	}
	err := validateOne(t, mod, `{"lr:user":[{"name":"alice"}],"lr:admin":"carol"}`)
	if err == nil || !strings.Contains(err.Error(), "no matching instance") {
		t.Fatalf("admin=carol absent, expected leafref violation, got %v", err)
	}
}

const lrRelSchema = `module lr2 {
    namespace "urn:lr2"; prefix lr2;
    container c {
        list user { key name; leaf name { type string; } }
        leaf admin { type leafref { path "../user/name"; } }
    }
}`

func TestLeafRefRelativeInstance(t *testing.T) {
	mod := loadModSrc(t, lrRelSchema, "lr2")
	if err := validateOne(t, mod, `{"lr2:c":{"user":[{"name":"x"}],"admin":"x"}}`); err != nil {
		t.Fatalf("relative leafref admin=x exists, should be valid: %v", err)
	}
	err := validateOne(t, mod, `{"lr2:c":{"user":[{"name":"x"}],"admin":"y"}}`)
	if err == nil || !strings.Contains(err.Error(), "no matching instance") {
		t.Fatalf("relative leafref admin=y absent, expected violation, got %v", err)
	}
}

// TestLeafRefPredicateEnforcedByDefault verifies that Validate enforces
// predicated leafref paths without requiring ValidationOptions.LeafRefPredicates.
func TestLeafRefPredicateEnforcedByDefault(t *testing.T) {
	mod := loadModSrc(t, `module lr3 {
        namespace "urn:lr3"; prefix lr3;
        list user { key name; leaf name { type string; } }
        leaf sel { type string; }
        leaf admin { type leafref { path "/lr3:user[lr3:name=current()/../lr3:sel]/lr3:name"; } }
    }`, "lr3")
	err := validateOne(t, mod, `{"lr3:user":[{"name":"a"}],"lr3:sel":"a","lr3:admin":"zzz"}`)
	if err == nil || !strings.Contains(err.Error(), "no matching instance") {
		t.Fatalf("expected missing-target violation for predicated leafref, got %v", err)
	}
}

// TestLeafRefUnprefixedPathInForeignGroupingUsesCurrentModule: RFC 7950
// section 6.4.1 puts unprefixed names in a leafref path in the module of the
// current node, which is where the grouping is used or the typedef referenced,
// not the module that wrote the path.
func TestLeafRefUnprefixedPathInForeignGroupingUsesCurrentModule(t *testing.T) {
	defs := `module lr-defs {
        namespace "urn:lr-defs"; prefix defs;
        typedef inst-ref {
            type leafref { path "/instances/instance/name"; }
        }
        grouping overlay {
            leaf absolute-ref { type leafref { path "/instances/instance/name"; } }
            leaf typed-ref { type inst-ref; }
            leaf parent-ref { type leafref { path "../../name"; } }
        }
    }`
	user := `module lr-user {
        namespace "urn:lr-user"; prefix user;
        import lr-defs { prefix defs; }
        container instances {
            list instance {
                key name;
                leaf name { type string; }
                container overlay { uses defs:overlay; }
            }
        }
    }`
	mod := loadMultiModSrc(t, "lr-user", defs, user)
	valid := `{"lr-user:instances":{"instance":[{"name":"blue","overlay":` +
		`{"absolute-ref":"blue","typed-ref":"blue","parent-ref":"blue"}}]}}`
	if err := validateOne(t, mod, valid); err != nil {
		t.Fatalf("leafrefs to existing instances should be valid: %v", err)
	}
	for _, leaf := range []string{"absolute-ref", "typed-ref", "parent-ref"} {
		in := `{"lr-user:instances":{"instance":[{"name":"blue","overlay":{"` + leaf + `":"red"}}]}}`
		err := validateOne(t, mod, in)
		if err == nil || !strings.Contains(err.Error(), "no matching instance") {
			t.Fatalf("%s=red has no instance, expected violation, got %v", leaf, err)
		}
	}
}

func TestValidateLeafRefPredicates(t *testing.T) {
	const src = `module refs {
        yang-version 1.1; namespace "urn:refs"; prefix r;
        list account { key name; leaf name { type string; } leaf alias { type string; } }
        leaf pick { type string; }
        leaf ref { type leafref { path "/r:account[r:name=current()/../r:pick]/r:alias"; } }
        leaf optional { type leafref {
            path "/r:account[r:name=current()/../r:pick]/r:alias"; require-instance false;
        } }
    }`
	mods := loadModules(t, []string{src}, "refs")
	for _, tc := range []struct {
		name, data string
		missing    bool
	}{
		{"selected", `"refs:pick":"a","refs:ref":"A"`, false},
		{"wrong row", `"refs:pick":"a","refs:ref":"B"`, true},
		{"absent target", `"refs:pick":"unknown","refs:ref":"A"`, true},
		{"absent selector", `"refs:ref":"A"`, true},
		{"optional", `"refs:pick":"a","refs:optional":"B"`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := `{"refs:account":[{"name":"a","alias":"A"},{"name":"b","alias":"B"}],` + tc.data + `}`
			tree := parseModules(t, mods, datatree.FormatJSONIETF, in)
			err := tree.Validate()
			if !tc.missing {
				if err != nil {
					t.Fatal(err)
				}
				if err := tree.ValidateWithOptions(datatree.ValidationOptions{LeafRefPredicates: true}); err != nil {
					t.Fatal(err)
				}
				return
			}
			v, ok := errors.AsType[*datatree.ValidationError](err)
			if !ok || len(v.Violations) != 1 || !strings.Contains(v.Violations[0], "/ref: leafref value") || !strings.Contains(v.Violations[0], "no matching instance") {
				t.Fatalf("expected one missing target violation for /ref from Validate(), got %v", err)
			}
			err = tree.ValidateWithOptions(datatree.ValidationOptions{})
			v, ok = errors.AsType[*datatree.ValidationError](err)
			if !ok || len(v.Violations) != 1 || !strings.Contains(v.Violations[0], "/ref: leafref value") || !strings.Contains(v.Violations[0], "no matching instance") {
				t.Fatalf("expected one missing target violation for /ref from zero ValidationOptions, got %v", err)
			}
		})
	}
}

func TestValidateLeafRefPredicatesRelativeLeafList(t *testing.T) {
	const src = `module rows {
        namespace "urn:rows"; prefix r;
        list request {
            key id;
            leaf id { type string; }
            list candidate {
                key "name zone";
                leaf name { type string; }
                leaf zone { type int64; }
                leaf-list alias { type string; }
            }
            leaf pick { type string; }
            leaf zone { type int64; }
            leaf-list refs { ordered-by user; type leafref { path "../candidate[name=current()/../pick][zone=current()/../zone]/alias"; } }
        }
    }`
	mods := loadModules(t, []string{src}, "rows")
	const in = `{"rows:request":[
        {"id":"1","candidate":[{"name":"a","zone":"1","alias":["ok","x"]},{"name":"a","zone":"2","alias":["foreign"]}],
         "pick":"a","zone":"+01","refs":["ok","x","foreign"]},
        {"id":"2","candidate":[{"name":"a","zone":"1","alias":["ok"]}],"pick":"a","zone":"1","refs":["ok","x"]}
    ]}`
	tree := parseModules(t, mods, datatree.FormatJSONIETF, in)
	err := tree.ValidateWithOptions(datatree.ValidationOptions{LeafRefPredicates: true})
	v, ok := errors.AsType[*datatree.ValidationError](err)
	if !ok || len(v.Violations) != 2 ||
		!strings.Contains(v.Violations[0], `/request[0]/refs[2]: leafref value "foreign" has no matching instance`) ||
		!strings.Contains(v.Violations[1], `/request[1]/refs[1]: leafref value "x" has no matching instance`) {
		t.Fatalf("expected one mismatched zone and one mismatched request, got %v", err)
	}
}

func TestValidateLeafRefPredicatesForeignTypedef(t *testing.T) {
	const catalog = `module catalog {
        namespace "urn:catalog"; prefix c;
        identity role; identity red { base role; } identity blue { base role; }
        list row {
            key id;
            leaf id { type identityref { base role; } }
            leaf label { type identityref { base role; } }
        }
    }`
	const defs = `module defs {
        namespace "urn:defs"; prefix d;
        import catalog { prefix src; }
        typedef selected { type leafref { path "/src:row[src:id=current()/../pick]/src:label"; } }
    }`
	const consumer = `module consumer {
        namespace "urn:consumer"; prefix u;
        import defs { prefix d; }
        import catalog { prefix cat; }
        leaf pick { type identityref { base cat:role; } }
        leaf selected { type d:selected; }
    }`
	mods := loadModules(t, []string{catalog, defs, consumer}, "catalog", "consumer")
	const rows = `{"catalog:row":[{"id":"red","label":"blue"},{"id":"blue","label":"red"}],"consumer:pick":"catalog:red","consumer:selected":`
	opts := datatree.ValidationOptions{LeafRefPredicates: true}
	if err := parseModules(t, mods, datatree.FormatJSONIETF, rows+`"catalog:blue"}`).ValidateWithOptions(opts); err != nil {
		t.Fatalf("qualified identity must match the selected catalog row: %v", err)
	}
	err := parseModules(t, mods, datatree.FormatJSONIETF, rows+`"catalog:red"}`).ValidateWithOptions(opts)
	if err == nil || !strings.Contains(err.Error(), "no matching instance") {
		t.Fatalf("matched identity from another row: %v", err)
	}
}

func TestValidateLeafRefPredicatesUnsupported(t *testing.T) {
	const src = `module refs {
        yang-version 1.1; namespace "urn:refs"; prefix r;
        list account { key name;
            leaf name { type string; }
            list alias { key slot; leaf slot { type string; } leaf label { type string; } }
        }
        leaf login { type leafref { path "/account/name"; } }
        leaf pick { type string; }
        leaf ref { type leafref { path "deref(../login)/../alias[unknown-fn()]/label"; } }
    }`
	mods := loadModules(t, []string{src}, "refs")
	tree := parseModules(t, mods, datatree.FormatJSONIETF, `{"refs:account":[{"name":"u","alias":[{"slot":"s","label":"L"}]}],"refs:login":"u","refs:ref":"a"}`)
	err := tree.Validate()
	if _, ordinary := errors.AsType[*datatree.ValidationError](err); ordinary || err == nil || !strings.Contains(err.Error(), "cannot evaluate leafref path") || !strings.Contains(err.Error(), `unsupported function "unknown-fn"`) {
		t.Fatalf("unsupported predicated path should return an evaluation error, got %v", err)
	}

	// A prior ordinary violation must still be recoverable. The failing
	// must is evaluated in a later pass, which a path error prevents.
	withChecks := strings.Replace(src, "leaf pick { type string; }", `
        leaf required { type string; mandatory true; }
        leaf pick { type string; must ". = 'allowed'"; }`, 1)
	mods = loadModules(t, []string{withChecks}, "refs")
	tree = parseModules(t, mods, datatree.FormatJSONIETF, `{"refs:account":[{"name":"u","alias":[{"slot":"s","label":"L"}]}],"refs:login":"u","refs:pick":"denied","refs:ref":"a"}`)
	err = tree.ValidateWithOptions(datatree.ValidationOptions{LeafRefPredicates: true})
	v, ok := errors.AsType[*datatree.ValidationError](err)
	if !ok || len(v.Violations) != 1 || !strings.Contains(v.Violations[0], "required") || !strings.Contains(err.Error(), `unsupported function "unknown-fn"`) {
		t.Fatalf("expected the mandatory violation joined to the path error, got %v", err)
	}
}

func TestValidateLeafRefPredicatesSubmodulePrefix(t *testing.T) {
	const rows = `list row { key id; leaf id { type string; } leaf label { type string; } }`
	dir := t.TempDir()
	for name, src := range map[string]string{
		"inventory": `module inventory { namespace "urn:inventory"; prefix i; ` + rows + `}`,
		"legacy":    `module legacy { namespace "urn:legacy"; prefix l; ` + rows + `}`,
		"client":    `module client { namespace "urn:client"; prefix c; import legacy { prefix rows; } include refs; }`,
		"refs": `submodule refs { belongs-to client { prefix own; } import inventory { prefix rows; }
        leaf pick { type string; }
        leaf ref { type leafref { path "/rows:row[rows:id=current()/../own:pick]/rows:label"; } }
        }`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name+".yang"), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	b, err := cambium.NewContextBuilder(cambium.ContextFlags{})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.SearchPath(dir); err != nil {
		t.Fatal(err)
	}
	if err := b.LoadModule("client", nil, nil); err != nil {
		t.Fatal(err)
	}
	ctx, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ctx.Close)
	tree := parseModules(t, ctx.Modules(), datatree.FormatJSONIETF, `{"inventory:row":[{"id":"use","label":"alias"}],"client:pick":"use","client:ref":"alias"}`)
	if err := tree.ValidateWithOptions(datatree.ValidationOptions{LeafRefPredicates: true}); err != nil {
		t.Fatalf("leafref declared in submodule resolves rows to inventory and own to client: %v", err)
	}
}

func TestValidateLeafRefPredicatesVendorCycle(t *testing.T) {
	const src = `module cycle { namespace "urn:cycle"; prefix c;
      list row { key id; leaf id { type string; }
        leaf ref { type leafref { path "/row[id=current()/../id]/ref"; } }
      }
    }`
	b, err := cambium.NewContextBuilder(cambium.ContextFlags{})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.SetValidationMode(cambium.ValidationVendorCompatible); err != nil {
		t.Fatal(err)
	}
	if err := b.LoadModuleStr(src); err != nil {
		t.Fatal(err)
	}
	ctx, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ctx.Close)
	tree := parseModules(t, ctx.Modules(), datatree.FormatJSONIETF, `{"cycle:row":[{"id":"a","ref":"x"}]}`)
	err = tree.ValidateWithOptions(datatree.ValidationOptions{LeafRefPredicates: true})
	e, ok := errors.AsType[*cambium.LeafrefResolutionError](err)
	if !ok || e.Reason != cambium.LeafrefFailureCycle {
		t.Fatalf("expected a cycle error for a predicated target with no terminal type, got %v", err)
	}
}

// A leafref in a union that refers to its own leaf-list, so each value depends on all
// others. To compare each pair of them would not end in the time that a test has.
func TestUnionLeafRefVendorCycle(t *testing.T) {
	mods := vendorModules(t, `module cycle { yang-version 1.1; namespace "urn:cycle"; prefix c;
      leaf-list x { ordered-by user; type union { type leafref { path "../x"; } type string; } }
    }`)
	doc := fmt.Sprintf(`{"cycle:x":[%s]}`, repeated(`"v%05d"`, 40000))
	tree := parseModules(t, mods, datatree.FormatJSONIETF, doc)
	if err := tree.Validate(); err != nil {
		t.Fatal(err)
	}
	if got, _ := serializeTree(t, tree); got != doc {
		t.Fatalf("got %.200s", got)
	}
}

// Two leaf-lists that refer to each other. To skip the references would accept all values.
func TestUnionLeafRefVendorCycleMembers(t *testing.T) {
	mods := vendorModules(t, `module m { yang-version 1.1; namespace "urn:m"; prefix m;
      leaf-list x { ordered-by user; type union { type leafref { path "../y"; } type uint8; } }
      leaf-list y { ordered-by user; type union { type leafref { path "../x"; } type uint8; } }
    }`)
	for doc, want := range map[string]string{
		`{"m:x":["a"],"m:y":["a"]}`: "",
		`{"m:x":["a"],"m:y":[7]}`:   "matches no union member type",
		`{"m:x":["a"]}`:             "matches no union member type",
		`{"m:x":[7]}`:               "",
	} {
		checkStable(t, mods, datatree.FormatJSONIETF, doc, doc, want)
	}
}

func TestValidateLeafRefPredicatesDefaults(t *testing.T) {
	const src = `module refs {
        namespace "urn:refs"; prefix r;
        list row { key id; leaf id { type string; } leaf alias { type string; default automatic; } }
        leaf pick { type string; default alpha; }
        leaf ref { type leafref { path "/row[id=current()/../pick]/alias"; } }
    }`
	mods := loadModules(t, []string{src}, "refs")
	opts := datatree.ValidationOptions{LeafRefPredicates: true}
	for _, tc := range []struct{ name, data string }{
		{"default selector", `{"refs:row":[{"id":"alpha","alias":"present"}],"refs:ref":"present"}`},
		{"default target", `{"refs:row":[{"id":"alpha"}],"refs:pick":"alpha","refs:ref":"automatic"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := parseModules(t, mods, datatree.FormatJSONIETF, tc.data)
			before, err := tree.Serialize(datatree.FormatJSONIETF)
			if err != nil {
				t.Fatal(err)
			}
			if err := tree.ValidateWithOptions(opts); err != nil {
				t.Fatalf("validation before applying defaults: %v", err)
			}
			after, err := tree.Serialize(datatree.FormatJSONIETF)
			if err != nil {
				t.Fatal(err)
			}
			if string(before) != string(after) {
				t.Fatalf("ValidateWithOptions mutated tree: before=%s after=%s", before, after)
			}
			if err := tree.ApplyDefaults(); err != nil {
				t.Fatal(err)
			}
			if err := tree.ValidateWithOptions(opts); err != nil {
				t.Fatalf("validation after applying defaults: %v", err)
			}
		})
	}
}

func TestValidateLeafRefPredicatesReusedGrouping(t *testing.T) {
	const src = `module reuse {
        namespace "urn:reuse"; prefix r;
        grouping choices {
            list row { key id; leaf id { type string; } leaf label { type string; } }
            leaf pick { type string; }
            leaf ref { type leafref { path "../row[id=current()/../pick]/label"; } }
        }
        container left { uses choices; }
        container right { uses choices; }
    }`
	mods := loadModules(t, []string{src}, "reuse")
	const data = `{"reuse:left":{"row":[{"id":"a","label":"A"}],"pick":"a","ref":"A"},
       "reuse:right":{"row":[{"id":"b","label":"B"}],"pick":"b","ref":`
	opts := datatree.ValidationOptions{LeafRefPredicates: true}
	if err := parseModules(t, mods, datatree.FormatJSONIETF, data+`"B"}}`).ValidateWithOptions(opts); err != nil {
		t.Fatal(err)
	}
	err := parseModules(t, mods, datatree.FormatJSONIETF, data+`"A"}}`).ValidateWithOptions(opts)
	v, ok := errors.AsType[*datatree.ValidationError](err)
	if !ok || len(v.Violations) != 1 || !strings.Contains(v.Violations[0], `/right/ref: leafref value "A" has no matching instance`) {
		t.Fatalf("right/ref must select in its own use of the grouping: %v", err)
	}
}

// vendorModules loads a module that breaks a rule of YANG which the vendor mode allows.
func vendorModules(t *testing.T, src string) []cambium.Module {
	t.Helper()
	b, err := cambium.NewContextBuilder(cambium.ContextFlags{})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.SetValidationMode(cambium.ValidationVendorCompatible); err != nil {
		t.Fatal(err)
	}
	if err := b.LoadModuleStr(src); err != nil {
		t.Fatal(err)
	}
	ctx, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ctx.Close)
	return ctx.Modules()
}
