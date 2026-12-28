// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
	"github.com/signalbreak-labs/cambium/go/datatree"
)

const crudYANG = `module cambium-data-crud-demo {
  namespace "urn:cambium:data-crud";
  prefix cdc;
  yang-version 1.1;
  revision 2026-06-14;

  container top {
    leaf enabled {
      type boolean;
      default "true";
    }
    leaf counter {
      type uint64;
    }
    container nested {
      leaf name {
        type string;
      }
      leaf flag {
        type boolean;
        default "false";
      }
      leaf ro-default {
        config false;
        type string;
        default "state-default";
      }
    }
    container empty-np {
      leaf auto {
        type string;
        default "yes";
      }
    }
    list item {
      key "id";
      leaf id {
        type string;
      }
      leaf value {
        type uint64;
      }
    }
    list pair {
      key "site name";
      leaf name {
        type string;
      }
      leaf site {
        type string;
      }
      leaf port {
        type uint16;
      }
    }
    list ordered-entry {
      key "name";
      ordered-by user;
      leaf name {
        type string;
      }
    }
    leaf-list tags {
      type string;
    }
    leaf-list utags {
      type string;
      ordered-by user;
    }
    choice mode {
      case alpha {
        leaf a { type string; }
      }
      case beta {
        leaf b { type string; }
      }
    }
    anydata opaque;
  }
}
`

func loadCRUDModule(t *testing.T) cambium.Module {
	t.Helper()
	b, err := cambium.NewContextBuilder(cambium.ContextFlags{})
	if err != nil {
		t.Fatalf("NewContextBuilder: %v", err)
	}
	if err := b.LoadModuleStr(crudYANG); err != nil {
		t.Fatalf("LoadModuleStr: %v", err)
	}
	ctx, err := b.Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	mod, err := ctx.Schema("cambium-data-crud-demo")
	if err != nil {
		t.Fatalf("Schema: %v", err)
	}
	return mod
}

func strPtr(s string) *string { return &s }

func TestNewAndNewModules(t *testing.T) {
	mod := loadCRUDModule(t)

	tree, err := datatree.New(mod)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	roots, err := tree.RootRefs()
	if err != nil || !roots.IsEmpty() {
		t.Fatalf("empty New RootRefs = (%d, %v), want empty", roots.Len(), err)
	}

	if _, err := datatree.New(cambium.Module{}); !hasRuleCode(err, cambium.RuleCodeContext) {
		t.Fatalf("New(zero) error = %v, want RuleCodeContext", err)
	}
	if _, err := datatree.NewModules(nil); !hasRuleCode(err, cambium.RuleCodeContext) {
		t.Fatalf("NewModules(nil) error = %v, want RuleCodeContext", err)
	}
	if _, err := datatree.NewModules([]cambium.Module{mod, mod}); !hasRuleCode(err, cambium.RuleCodeContext) {
		t.Fatalf("NewModules(dup) error = %v, want RuleCodeContext", err)
	}
}

func TestNewPathCreatesDeclarationOrderAndKeysFirst(t *testing.T) {
	mod := loadCRUDModule(t)
	tree, err := datatree.New(mod)
	if err != nil {
		t.Fatal(err)
	}

	// Insert in reverse declaration order: nested, counter, enabled.
	if _, err := tree.NewPath("/cambium-data-crud-demo:top/nested/name", strPtr("n"), datatree.NewPathOpts{}); err != nil {
		t.Fatalf("NewPath nested/name: %v", err)
	}
	addr, err := tree.NewPath("/cambium-data-crud-demo:top/counter", strPtr("7"), datatree.NewPathOpts{})
	if err != nil {
		t.Fatalf("NewPath counter: %v", err)
	}
	if addr.Path() != "/cambium-data-crud-demo:top/counter" {
		t.Fatalf("NodeAddr.Path() = %q", addr.Path())
	}
	if _, err := tree.NewPath("/cambium-data-crud-demo:top/enabled", strPtr("false"), datatree.NewPathOpts{}); err != nil {
		t.Fatalf("NewPath enabled: %v", err)
	}

	xmlBytes, err := tree.Serialize(datatree.FormatXML)
	if err != nil {
		t.Fatalf("Serialize XML: %v", err)
	}
	xs := string(xmlBytes)
	xe, xc, xn := strings.Index(xs, "<enabled"), strings.Index(xs, "<counter"), strings.Index(xs, "<nested")
	if xe < 0 || xc < 0 || xn < 0 || xe >= xc || xc >= xn {
		t.Fatalf("XML order must be enabled<counter<nested, got:\n%s", xs)
	}

	jsonBytes, err := tree.Serialize(datatree.FormatJSONIETF)
	if err != nil {
		t.Fatalf("Serialize JSON_IETF: %v", err)
	}
	js := string(jsonBytes)
	je, jc, jn := strings.Index(js, `"enabled"`), strings.Index(js, `"counter"`), strings.Index(js, `"nested"`)
	if je < 0 || jc < 0 || jn < 0 || je >= jc || jc >= jn {
		t.Fatalf("JSON order must be enabled<counter<nested, got:\n%s", js)
	}

	// Composite-key list: predicates given reversed relative to key statement ("site name").
	if _, err := tree.NewPath("/cambium-data-crud-demo:top/pair[name='eth0'][site='nyc']/port", strPtr("443"), datatree.NewPathOpts{}); err != nil {
		t.Fatalf("NewPath composite list: %v", err)
	}
	pair, err := tree.Get("/cambium-data-crud-demo:top/pair[site='nyc'][name='eth0']")
	if err != nil {
		t.Fatalf("Get pair: %v", err)
	}
	children, err := pair.Children()
	if err != nil {
		t.Fatalf("Children: %v", err)
	}
	gotNames := make([]string, children.Len())
	for i := range children.Len() {
		ch, _ := children.Get(i)
		gotNames[i], _ = ch.Name()
	}
	if strings.Join(gotNames, ",") != "site,name,port" {
		t.Fatalf("list entry child order = %v, want [site name port]", gotNames)
	}
}

func TestNewPathUpdateLeafListOrderChoiceAndAtomicity(t *testing.T) {
	mod := loadCRUDModule(t)
	tree, err := datatree.New(mod)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := tree.NewPath("/cambium-data-crud-demo:top/counter", strPtr("5"), datatree.NewPathOpts{}); err != nil {
		t.Fatal(err)
	}
	ref, err := tree.Get("/cambium-data-crud-demo:top/counter")
	if err != nil {
		t.Fatal(err)
	}

	// Existing explicit leaf without Update fails without bumping gen.
	if _, err := tree.NewPath("/cambium-data-crud-demo:top/counter", strPtr("7"), datatree.NewPathOpts{}); !hasRuleCode(err, cambium.RuleCodeDataPath) {
		t.Fatalf("duplicate leaf without Update error = %v, want RuleCodeDataPath", err)
	}
	if s, ok, err := ref.ValueStr(); err != nil || !ok || s != "5" {
		t.Fatalf("ref after failed NewPath = (%q, %v, %v), want fresh 5", s, ok, err)
	}

	// Update: true replaces the leaf and invalidates ref.
	if _, err := tree.NewPath("/cambium-data-crud-demo:top/counter", strPtr("7"), datatree.NewPathOpts{Update: true}); err != nil {
		t.Fatalf("NewPath Update: %v", err)
	}
	if _, _, err := ref.ValueStr(); !hasRuleCode(err, cambium.RuleCodeStale) {
		t.Fatalf("ref after Update error = %v, want RuleCodeStale", err)
	}

	// Leaf-list via value and predicate; system-ordered sorts canonically, user-ordered keeps insertion order.
	for _, tag := range []string{"zeta", "alpha"} {
		if _, err := tree.NewPath("/cambium-data-crud-demo:top/tags", strPtr(tag), datatree.NewPathOpts{}); err != nil {
			t.Fatal(err)
		}
		if _, err := tree.NewPath("/cambium-data-crud-demo:top/utags", strPtr(tag), datatree.NewPathOpts{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tree.NewPath("/cambium-data-crud-demo:top/tags[.='mid']", nil, datatree.NewPathOpts{}); err != nil {
		t.Fatalf("NewPath leaf-list predicate: %v", err)
	}
	tagsNode, _ := tree.Find("/top/tags")
	if got := strings.Join(tagsNode.LeafListValues(), ","); got != `"alpha","mid","zeta"` {
		t.Fatalf("system leaf-list order = %s, want alpha,mid,zeta", got)
	}
	utagsNode, _ := tree.Find("/top/utags")
	if got := strings.Join(utagsNode.LeafListValues(), ","); got != `"zeta","alpha"` {
		t.Fatalf("user leaf-list order = %s, want zeta,alpha", got)
	}

	// Ordered-by user list keeps insertion order.
	for _, name := range []string{"c", "a", "b"} {
		if _, err := tree.NewPath("/cambium-data-crud-demo:top/ordered-entry[name='"+name+"']", nil, datatree.NewPathOpts{}); err != nil {
			t.Fatal(err)
		}
	}
	oe, _ := tree.Find("/top/ordered-entry")
	var order []string
	for _, e := range oe.Entries() {
		s, _ := e[0].Value()
		order = append(order, s.CanonicalString())
	}
	if strings.Join(order, ",") != "c,a,b" {
		t.Fatalf("user list order = %v, want [c a b]", order)
	}

	// Choice case replacement drops previous case sibling.
	if _, err := tree.NewPath("/cambium-data-crud-demo:top/a", strPtr("one"), datatree.NewPathOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := tree.NewPath("/cambium-data-crud-demo:top/b", strPtr("two"), datatree.NewPathOpts{}); err != nil {
		t.Fatal(err)
	}
	if tree.Exists("/cambium-data-crud-demo:top/a") || !tree.Exists("/cambium-data-crud-demo:top/b") {
		t.Fatalf("choice replacement failed: a=%v b=%v", tree.Exists("/cambium-data-crud-demo:top/a"), tree.Exists("/cambium-data-crud-demo:top/b"))
	}

	// Invalid value on new nested path leaves tree unchanged and handle fresh.
	live, err := tree.Get("/cambium-data-crud-demo:top/counter")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tree.NewPath("/cambium-data-crud-demo:top/item[id='bad']/value", strPtr("not-a-uint"), datatree.NewPathOpts{}); !hasRuleCode(err, cambium.RuleCodeDataPath) {
		t.Fatalf("invalid NewPath value error = %v, want RuleCodeDataPath", err)
	}
	if tree.Exists("/cambium-data-crud-demo:top/item[id='bad']") {
		t.Fatal("failed NewPath created partial list entry")
	}
	if _, _, err := live.ValueStr(); err != nil {
		t.Fatalf("failed NewPath invalidated live handle: %v", err)
	}
}

func TestSetValueChangedNoOpAndErrors(t *testing.T) {
	mod := loadCRUDModule(t)
	tree, err := datatree.New(mod)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tree.NewPath("/cambium-data-crud-demo:top/counter", strPtr("3"), datatree.NewPathOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := tree.NewPath("/cambium-data-crud-demo:top/item[id='a']/value", strPtr("10"), datatree.NewPathOpts{}); err != nil {
		t.Fatal(err)
	}

	ref, err := tree.Get("/cambium-data-crud-demo:top/counter")
	if err != nil {
		t.Fatal(err)
	}
	changed, err := tree.SetValue("/cambium-data-crud-demo:top/counter", "3")
	if err != nil || changed {
		t.Fatalf("no-op SetValue = (%v, %v), want (false, nil)", changed, err)
	}
	if _, _, err := ref.ValueStr(); err != nil {
		t.Fatalf("no-op SetValue invalidated handle: %v", err)
	}

	if _, err := tree.SetValue("/cambium-data-crud-demo:top/counter", "bad"); !hasRuleCode(err, cambium.RuleCodeDataPath) {
		t.Fatalf("invalid SetValue error = %v, want RuleCodeDataPath", err)
	}
	if _, err := tree.SetValue("/cambium-data-crud-demo:top/item[id='a']/id", "b"); !hasRuleCode(err, cambium.RuleCodeDataPath) {
		t.Fatalf("SetValue on key error = %v, want RuleCodeDataPath", err)
	}
	if _, _, err := ref.ValueStr(); err != nil {
		t.Fatalf("failed SetValue invalidated handle: %v", err)
	}

	changed, err = tree.SetValue("/cambium-data-crud-demo:top/counter", "4")
	if err != nil || !changed {
		t.Fatalf("SetValue 4 = (%v, %v), want (true, nil)", changed, err)
	}
	if _, _, err := ref.ValueStr(); !hasRuleCode(err, cambium.RuleCodeStale) {
		t.Fatalf("SetValue 4 did not invalidate handle: %v", err)
	}
	got, err := tree.Get("/cambium-data-crud-demo:top/counter")
	if err != nil {
		t.Fatal(err)
	}
	v, ok, err := got.Value()
	if err != nil || !ok {
		t.Fatalf("Value: ok=%v err=%v", ok, err)
	}
	if u, ok := v.Uint64(); !ok || u != 4 {
		t.Fatalf("counter = %v, want 4", u)
	}
}

func TestRemovePathAndUnlinkPath(t *testing.T) {
	mod := loadCRUDModule(t)
	tree, err := datatree.New(mod)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tree.NewPath("/cambium-data-crud-demo:top/counter", strPtr("9"), datatree.NewPathOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := tree.NewPath("/cambium-data-crud-demo:top/nested/name", strPtr("detached"), datatree.NewPathOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := tree.NewPath("/cambium-data-crud-demo:top/item[id='a']/value", strPtr("1"), datatree.NewPathOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := tree.NewPath("/cambium-data-crud-demo:top/tags", strPtr("one"), datatree.NewPathOpts{}); err != nil {
		t.Fatal(err)
	}

	keyPath := "/cambium-data-crud-demo:top/item[id='a']/id"
	ref, _ := tree.Get("/cambium-data-crud-demo:top/counter")
	if err := tree.RemovePath(keyPath); !hasRuleCode(err, cambium.RuleCodeDataPath) {
		t.Fatalf("RemovePath key error = %v, want RuleCodeDataPath", err)
	}
	if _, err := tree.UnlinkPath(keyPath); !hasRuleCode(err, cambium.RuleCodeDataPath) {
		t.Fatalf("UnlinkPath key error = %v, want RuleCodeDataPath", err)
	}
	if !tree.Exists(keyPath) {
		t.Fatal("list key removed despite error")
	}
	if _, _, err := ref.ValueStr(); err != nil {
		t.Fatalf("failed RemovePath/UnlinkPath invalidated handle: %v", err)
	}

	// Unlink container.
	detached, err := tree.UnlinkPath("/cambium-data-crud-demo:top/nested")
	if err != nil {
		t.Fatalf("UnlinkPath nested: %v", err)
	}
	if tree.Exists("/cambium-data-crud-demo:top/nested") {
		t.Fatal("nested still exists after UnlinkPath")
	}
	if _, _, err := ref.ValueStr(); !hasRuleCode(err, cambium.RuleCodeStale) {
		t.Fatalf("UnlinkPath did not invalidate handle: %v", err)
	}
	xmlBytes, err := detached.Serialize(datatree.FormatXML)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(xmlBytes), "<name>detached</name>") {
		t.Fatalf("detached XML = %s, want name detached", xmlBytes)
	}

	// Remove last list entry and leaf-list element drops wrapper nodes cleanly.
	if err := tree.RemovePath("/cambium-data-crud-demo:top/item[id='a']"); err != nil {
		t.Fatal(err)
	}
	if tree.Exists("/cambium-data-crud-demo:top/item[id='a']") {
		t.Fatal("item[id='a'] survived RemovePath")
	}
	if err := tree.RemovePath("/cambium-data-crud-demo:top/tags[.='one']"); err != nil {
		t.Fatal(err)
	}
	if tree.Exists("/cambium-data-crud-demo:top/tags[.='one']") {
		t.Fatal("tags[.='one'] survived RemovePath")
	}
}

func TestAddDefaultsAndNoStateAndNewPathUpgradesDefault(t *testing.T) {
	mod := loadCRUDModule(t)
	tree, err := datatree.New(mod)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tree.NewPath("/cambium-data-crud-demo:top/nested/name", strPtr("n"), datatree.NewPathOpts{}); err != nil {
		t.Fatal(err)
	}
	ref, _ := tree.Get("/cambium-data-crud-demo:top/nested/name")

	if err := tree.AddDefaults(datatree.ImplicitOpts{NoState: true}); err != nil {
		t.Fatalf("AddDefaults NoState: %v", err)
	}
	if _, _, err := ref.ValueStr(); !hasRuleCode(err, cambium.RuleCodeStale) {
		t.Fatalf("AddDefaults did not invalidate handle: %v", err)
	}
	enabled, err := tree.Get("/cambium-data-crud-demo:top/enabled")
	if err != nil {
		t.Fatalf("Get enabled: %v", err)
	}
	if def, err := enabled.IsDefault(); err != nil || !def {
		t.Fatalf("enabled IsDefault = (%v, %v), want (true, nil)", def, err)
	}
	if tree.Exists("/cambium-data-crud-demo:top/nested/ro-default") {
		t.Fatal("NoState AddDefaults materialized config false leaf")
	}
	emptyNP, err := tree.Get("/cambium-data-crud-demo:top/empty-np")
	if err != nil {
		t.Fatalf("Get empty-np: %v", err)
	}
	if def, err := emptyNP.IsDefault(); err != nil || !def {
		t.Fatalf("empty-np IsDefault = (%v, %v), want (true, nil)", def, err)
	}

	// Implicit default can be replaced without Update: true.
	if _, err := tree.NewPath("/cambium-data-crud-demo:top/enabled", strPtr("false"), datatree.NewPathOpts{}); err != nil {
		t.Fatalf("NewPath over implicit default: %v", err)
	}
	enabled, _ = tree.Get("/cambium-data-crud-demo:top/enabled")
	if def, err := enabled.IsDefault(); err != nil || def {
		t.Fatalf("enabled after NewPath IsDefault = (%v, %v), want (false, nil)", def, err)
	}

	if err := tree.AddDefaults(datatree.ImplicitOpts{}); err != nil {
		t.Fatalf("AddDefaults with state: %v", err)
	}
	if !tree.Exists("/cambium-data-crud-demo:top/nested/ro-default") {
		t.Fatal("AddDefaults missing config false default")
	}
}

func TestDuplicateDeepClonesOpaqueAndIsolatesSchemaCaches(t *testing.T) {
	mod := loadCRUDModule(t)
	orig, err := datatree.Parse(mod, datatree.FormatJSONIETF, []byte(`{"cambium-data-crud-demo:top":{"counter":"1","opaque":{"k":"v"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	dup, err := orig.Duplicate()
	if err != nil {
		t.Fatalf("Duplicate: %v", err)
	}
	if _, err := dup.SetValue("/cambium-data-crud-demo:top/counter", "99"); err != nil {
		t.Fatal(err)
	}
	if err := dup.RemovePath("/cambium-data-crud-demo:top/opaque"); err != nil {
		t.Fatal(err)
	}

	origCounter, _ := orig.Get("/cambium-data-crud-demo:top/counter")
	if s, ok, err := origCounter.ValueStr(); err != nil || !ok || s != "1" {
		t.Fatalf("original counter mutated to (%q, %v, %v)", s, ok, err)
	}
	if !orig.Exists("/cambium-data-crud-demo:top/opaque") {
		t.Fatal("original opaque removed by duplicate mutation")
	}

	// Independent trees remain safe when read/serialized concurrently under -race.
	done := make(chan error, 2)
	go func() {
		_, err := orig.Serialize(datatree.FormatJSONIETF)
		done <- err
	}()
	go func() {
		_, err := dup.Serialize(datatree.FormatXML)
		done <- err
	}()
	for range 2 {
		if err := <-done; err != nil {
			t.Fatalf("concurrent serialize: %v", err)
		}
	}
}

func TestNewPathPreservesAnnotationsOnSystemOrderedSort(t *testing.T) {
	mods := buildModuleSet(t, "ietf-yang-metadata", ietfYangMetadataYANG, "annsort", `module annsort {
		yang-version 1.1;
		namespace "urn:annsort";
		prefix as;
		import ietf-yang-metadata { prefix md; }
		md:annotation note { type string; }
		container top {
			list item {
				key "id";
				leaf id { type string; }
			}
			leaf-list tag {
				type string;
			}
		}
	}`)
	tree, err := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(
		`{"annsort:top":{"item":[{"@":{"annsort:note":"z-entry"},"id":"z"}],"tag":["z"],"@tag":[{"annsort:note":"z-tag"}]}}`,
	))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tree.NewPath("/annsort:top/item[id='a']", nil, datatree.NewPathOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := tree.NewPath("/annsort:top/tag", strPtr("a"), datatree.NewPathOpts{}); err != nil {
		t.Fatal(err)
	}

	itemA, err := tree.Get("/annsort:top/item[id='a']")
	if err != nil {
		t.Fatal(err)
	}
	if anns, err := itemA.Annotations(); err != nil || len(anns) != 0 {
		t.Fatalf("item[a] annotations = (%v, %v), want empty", anns, err)
	}
	itemZ, err := tree.Get("/annsort:top/item[id='z']")
	if err != nil {
		t.Fatal(err)
	}
	if anns, err := itemZ.Annotations(); err != nil || len(anns) != 1 || anns[0].Value().CanonicalString() != "z-entry" {
		t.Fatalf("item[z] annotations = (%v, %v), want [z-entry]", anns, err)
	}

	tagA, err := tree.Get("/annsort:top/tag[.='a']")
	if err != nil {
		t.Fatal(err)
	}
	if anns, err := tagA.Annotations(); err != nil || len(anns) != 0 {
		t.Fatalf("tag[a] annotations = (%v, %v), want empty", anns, err)
	}
	tagZ, err := tree.Get("/annsort:top/tag[.='z']")
	if err != nil {
		t.Fatal(err)
	}
	if anns, err := tagZ.Annotations(); err != nil || len(anns) != 1 || anns[0].Value().CanonicalString() != "z-tag" {
		t.Fatalf("tag[z] annotations = (%v, %v), want [z-tag]", anns, err)
	}
}

func hasRuleCode(err error, want cambium.RuleCode) bool {
	var ce *cambium.Error
	return errors.As(err, &ce) && ce.RuleCode() == want
}
