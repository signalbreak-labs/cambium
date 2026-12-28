// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
	"github.com/signalbreak-labs/cambium/go/datatree"
)

const orderedDemoYANG = `module ordered-demo {
  yang-version 1.1;
  namespace "urn:ordered-demo";
  prefix od;
  import ietf-yang-metadata { prefix md; }
  md:annotation note { type string; }
  container config {
    leaf marker { type string; }
    list entry {
      key name;
      ordered-by user;
      leaf name { type string; }
      leaf value { type uint32; }
    }
    list sys-entry {
      key name;
      leaf name { type string; }
    }
    leaf-list tag {
      type string;
      ordered-by user;
    }
    leaf-list sys-tag {
      type string;
    }
  }
}`

func loadOrderedMods(t *testing.T) []cambium.Module {
	t.Helper()
	return buildModuleSet(t, "ietf-yang-metadata", ietfYangMetadataYANG, "ordered-demo", orderedDemoYANG)
}

func unlinkEntry(t *testing.T, mods []cambium.Module, name, val string) *datatree.Tree {
	t.Helper()
	doc := `{"ordered-demo:config":{"entry":[{"name":"` + name + `","value":` + val + `}]}}`
	tr, err := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	entry, err := tr.UnlinkPath("/ordered-demo:config/entry[name='" + name + "']")
	if err != nil {
		t.Fatal(err)
	}
	return entry
}

func listNames(t *testing.T, view interface {
	Iter() ([]datatree.NodeRef, error)
}) []string {
	t.Helper()
	refs, err := view.Iter()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range refs {
		ch, err := r.Children()
		if err != nil {
			t.Fatal(err)
		}
		k, _ := ch.Get(0)
		s, _, err := k.ValueStr()
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, s)
	}
	return names
}

func TestUserOrderedListMoveAndInsert(t *testing.T) {
	mods := loadOrderedMods(t)
	tree, err := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(
		`{"ordered-demo:config":{"entry":[{"name":"c","value":1},{"name":"a","value":2},{"name":"b","value":3}]}}`,
	))
	if err != nil {
		t.Fatal(err)
	}

	// Acquire via entry path and bare list path.
	list, err := tree.UserOrderedListAt("/ordered-demo:config/entry[name='c']")
	if err != nil {
		t.Fatalf("UserOrderedListAt(entry): %v", err)
	}
	if empty, err := list.IsEmpty(); err != nil || empty {
		t.Fatalf("IsEmpty = (%v, %v), want (false, nil)", empty, err)
	}
	if n, err := list.Len(); err != nil || n != 3 {
		t.Fatalf("Len = (%d, %v), want (3, nil)", n, err)
	}
	if idx, ok, err := list.FindByKey([][2]string{{"name", "a"}}); err != nil || !ok || idx != 1 {
		t.Fatalf("FindByKey(a) = (%d, %v, %v), want (1, true, nil)", idx, ok, err)
	}

	// Move b (2) before c (0) -> b, c, a.
	if err := list.MoveBefore(2, 0); err != nil {
		t.Fatalf("MoveBefore: %v", err)
	}
	// Move b (0) after c (1) -> c, b, a.
	if err := list.MoveAfter(0, 1); err != nil {
		t.Fatalf("MoveAfter: %v", err)
	}
	// Insert d first -> d, c, b, a.
	entryD := unlinkEntry(t, mods, "d", "4")
	if err := list.InsertFirst(entryD); err != nil {
		t.Fatalf("InsertFirst: %v", err)
	}
	// Insert e last -> d, c, b, a, e.
	if err := list.InsertLast(unlinkEntry(t, mods, "e", "5")); err != nil {
		t.Fatalf("InsertLast: %v", err)
	}
	// Insert f before index 2 (b) -> d, c, f, b, a, e.
	if err := list.InsertBefore(2, unlinkEntry(t, mods, "f", "6")); err != nil {
		t.Fatalf("InsertBefore: %v", err)
	}
	// Insert g after index 3 (b) -> d, c, f, b, g, a, e.
	if err := list.InsertAfter(3, unlinkEntry(t, mods, "g", "7")); err != nil {
		t.Fatalf("InsertAfter: %v", err)
	}
	// Remove index 1 (c) -> d, f, b, g, a, e.
	if err := list.Remove(1); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	want := []string{"d", "f", "b", "g", "a", "e"}
	if got := listNames(t, list); !slices.Equal(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	if _, ok, err := list.Get(2); err != nil || !ok {
		t.Fatalf("Get(2) = (%v, %v)", ok, err)
	}

	bare, err := tree.UserOrderedListAt("/ordered-demo:config/entry")
	if err != nil {
		t.Fatalf("UserOrderedListAt(bare): %v", err)
	}
	if got := listNames(t, bare); !slices.Equal(got, want) {
		t.Fatalf("bare order = %v, want %v", got, want)
	}

	xmlBytes, err := tree.Serialize(datatree.FormatXML)
	if err != nil {
		t.Fatal(err)
	}
	xs := string(xmlBytes)
	prev := -1
	for _, name := range want {
		idx := strings.Index(xs, "<name>"+name+"</name>")
		if idx <= prev {
			t.Fatalf("XML out of order for %q:\n%s", name, xs)
		}
		prev = idx
	}
	jsonBytes, err := tree.Serialize(datatree.FormatJSONIETF)
	if err != nil {
		t.Fatal(err)
	}
	js := string(jsonBytes)
	prev = -1
	for _, name := range want {
		idx := strings.Index(js, `"name":"`+name+`"`)
		if idx <= prev {
			t.Fatalf("JSON out of order for %q:\n%s", name, js)
		}
		prev = idx
	}
}

func TestUserOrderedListStaleAndOwnOpsStayFresh(t *testing.T) {
	mods := loadOrderedMods(t)
	tree, err := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(
		`{"ordered-demo:config":{"entry":[{"name":"c","value":1},{"name":"a","value":2}]}}`,
	))
	if err != nil {
		t.Fatal(err)
	}
	list, err := tree.UserOrderedListAt("/ordered-demo:config/entry[name='c']")
	if err != nil {
		t.Fatal(err)
	}
	beforeRef, err := tree.Get("/ordered-demo:config/entry[name='c']")
	if err != nil {
		t.Fatal(err)
	}
	movedTree := unlinkEntry(t, mods, "n", "9")
	movedRoots, err := movedTree.RootRefs()
	if err != nil {
		t.Fatal(err)
	}
	movedRef, _ := movedRoots.Get(0)

	if err := list.InsertFirst(movedTree); err != nil {
		t.Fatal(err)
	}
	if _, err := beforeRef.Name(); !hasRuleCode(err, cambium.RuleCodeStale) {
		t.Fatalf("InsertFirst did not stale target ref: %v", err)
	}
	if _, err := movedRef.Name(); !hasRuleCode(err, cambium.RuleCodeStale) {
		t.Fatalf("InsertFirst did not stale moved source ref: %v", err)
	}
	// Handle itself stays fresh across its own ops.
	if err := list.MoveBefore(2, 0); err != nil {
		t.Fatalf("own MoveBefore failed: %v", err)
	}

	// External mutation invalidates the list handle.
	if _, err := tree.SetValue("/ordered-demo:config/entry[name='a']/value", "99"); err != nil {
		t.Fatal(err)
	}
	if err := list.MoveBefore(0, 1); !hasRuleCode(err, cambium.RuleCodeStale) {
		t.Fatalf("MoveBefore after SetValue = %v, want RuleCodeStale", err)
	}
}

func TestUserOrderedListRejectsSystemOrderedAndForeignEntries(t *testing.T) {
	mods := loadOrderedMods(t)
	otherCtxMods := loadOrderedMods(t)
	augMods := buildModuleSet(t,
		"ietf-yang-metadata", ietfYangMetadataYANG,
		"ordered-demo", orderedDemoYANG,
		"aug", `module aug {
			yang-version 1.1; namespace "urn:aug"; prefix ag;
			import ordered-demo { prefix od; }
			augment "/od:config" {
				list entry {
					key name;
					ordered-by user;
					leaf name { type string; }
				}
			}
		}`,
	)

	tree, err := datatree.ParseModules(augMods, datatree.FormatJSONIETF, []byte(
		`{"ordered-demo:config":{"entry":[{"name":"a"}],"aug:entry":[{"name":"b"}],"sys-entry":[{"name":"s"}]}}`,
	))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tree.UserOrderedListAt("/ordered-demo:config/sys-entry[name='s']"); !hasRuleCode(err, cambium.RuleCodeOrderedList) {
		t.Fatalf("system list error = %v, want RuleCodeOrderedList", err)
	}
	list, err := tree.UserOrderedListAt("/ordered-demo:config/entry[name='a']")
	if err != nil {
		t.Fatal(err)
	}

	foreignAug, err := datatree.ParseModules(augMods, datatree.FormatJSONIETF, []byte(`{"ordered-demo:config":{"aug:entry":[{"name":"x"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	foreignAugEntry, err := foreignAug.UnlinkPath("/ordered-demo:config/aug:entry[name='x']")
	if err != nil {
		t.Fatal(err)
	}
	otherCtxEntry := unlinkEntry(t, otherCtxMods, "x", "1")
	containerTree, err := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(`{"ordered-demo:config":{"marker":"m"}}`))
	if err != nil {
		t.Fatal(err)
	}
	dupEntry := unlinkEntry(t, augMods, "a", "2")

	for _, tc := range []struct {
		name  string
		entry *datatree.Tree
	}{
		{"nil entry", nil},
		{"other module same name", foreignAugEntry},
		{"other context schema", otherCtxEntry},
		{"container tree", containerTree},
		{"duplicate key", dupEntry},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := list.InsertFirst(tc.entry); !hasRuleCode(err, cambium.RuleCodeOrderedList) {
				t.Fatalf("InsertFirst(%s) = %v, want RuleCodeOrderedList", tc.name, err)
			}
			if tc.entry != nil {
				if _, err := tc.entry.Serialize(datatree.FormatJSONIETF); err != nil {
					t.Fatalf("rejected entry corrupted: %v", err)
				}
			}
			if err := list.MoveBefore(0, 0); err != nil {
				t.Fatalf("no-op MoveBefore(0,0) after rejection failed: %v", err)
			}
		})
	}
	if err := list.InsertBefore(5, unlinkEntry(t, augMods, "z", "1")); !hasRuleCode(err, cambium.RuleCodeOrderedList) {
		t.Fatalf("out-of-range InsertBefore = %v, want RuleCodeOrderedList", err)
	}
	if err := list.MoveAfter(0, 5); !hasRuleCode(err, cambium.RuleCodeOrderedList) {
		t.Fatalf("out-of-range MoveAfter = %v, want RuleCodeOrderedList", err)
	}
}

func TestUserOrderedListHeterogeneousParentAndAnnotations(t *testing.T) {
	mods := loadOrderedMods(t)
	tree, err := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(
		`{"ordered-demo:config":{"marker":"M","entry":[{"@":{"ordered-demo:note":"na"},"name":"a"},{"name":"b"},{"@":{"ordered-demo:note":"nc"},"name":"c"}]}}`,
	))
	if err != nil {
		t.Fatal(err)
	}
	list, err := tree.UserOrderedListAt("/ordered-demo:config/entry[name='a']")
	if err != nil {
		t.Fatal(err)
	}
	if err := list.MoveBefore(2, 0); err != nil {
		t.Fatal(err)
	}
	if got := listNames(t, list); !slices.Equal(got, []string{"c", "a", "b"}) {
		t.Fatalf("order = %v, want [c a b]", got)
	}
	entryC, err := tree.Get("/ordered-demo:config/entry[name='c']")
	if err != nil {
		t.Fatal(err)
	}
	if anns, err := entryC.Annotations(); err != nil || len(anns) != 1 || anns[0].Value().CanonicalString() != "nc" {
		t.Fatalf("entry c annotations = (%v, %v), want [nc]", anns, err)
	}
	entryB, err := tree.Get("/ordered-demo:config/entry[name='b']")
	if err != nil {
		t.Fatal(err)
	}
	if anns, err := entryB.Annotations(); err != nil || len(anns) != 0 {
		t.Fatalf("entry b annotations = (%v, %v), want empty", anns, err)
	}

	// Empty list via Remove, confirm wrapper gone, then re-attach via InsertFirst.
	for range 3 {
		if err := list.Remove(0); err != nil {
			t.Fatal(err)
		}
	}
	jsEmpty, err := tree.Serialize(datatree.FormatJSONIETF)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(jsEmpty), `"entry"`) {
		t.Fatalf("empty list wrapper remained in JSON: %s", jsEmpty)
	}
	if err := list.InsertFirst(unlinkEntry(t, mods, "reborn", "1")); err != nil {
		t.Fatalf("InsertFirst after emptying: %v", err)
	}
	if !tree.Exists("/ordered-demo:config/entry[name='reborn']") {
		t.Fatal("re-attached entry missing")
	}
	if !tree.Exists("/ordered-demo:config/marker") {
		t.Fatal("foreign marker sibling lost")
	}
}

func TestUserOrderedLeafListPositionalOps(t *testing.T) {
	mods := loadOrderedMods(t)
	tree, err := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(
		`{"ordered-demo:config":{"tag":["z","a"],"@tag":[{"ordered-demo:note":"nz"},null],"sys-tag":["x"]}}`,
	))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tree.UserOrderedLeafListAt("/ordered-demo:config/sys-tag"); !hasRuleCode(err, cambium.RuleCodeOrderedList) {
		t.Fatalf("system leaf-list error = %v, want RuleCodeOrderedList", err)
	}
	ll, err := tree.UserOrderedLeafListAt("/ordered-demo:config/tag[.='z']")
	if err != nil {
		t.Fatalf("UserOrderedLeafListAt: %v", err)
	}
	if err := ll.InsertFirst("first"); err != nil {
		t.Fatal(err)
	}
	if err := ll.InsertLast("last"); err != nil {
		t.Fatal(err)
	}
	if err := ll.InsertBefore(2, "mid"); err != nil {
		t.Fatal(err)
	}
	if err := ll.InsertAfter(0, "second"); err != nil {
		t.Fatal(err)
	}
	// Now: first, second, z, mid, a, last.
	if err := ll.MoveBefore(4, 1); err != nil {
		t.Fatal(err)
	}
	// Now: first, a, second, z, mid, last.
	if err := ll.MoveAfter(3, 5); err != nil {
		t.Fatal(err)
	}
	// Now: first, a, second, mid, last, z.
	if err := ll.Remove(2); err != nil {
		t.Fatal(err)
	}
	// Duplicate config value rejected without invalidating handle.
	if err := ll.InsertFirst("z"); !hasRuleCode(err, cambium.RuleCodeOrderedList) {
		t.Fatalf("duplicate leaf-list value error = %v, want RuleCodeOrderedList", err)
	}
	refs, err := ll.Iter()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range refs {
		s, _, err := r.ValueStr()
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, s)
	}
	want := []string{"first", "a", "mid", "last", "z"}
	if !slices.Equal(got, want) {
		t.Fatalf("leaf-list order = %v, want %v", got, want)
	}
	// Annotation followed "z" to the end.
	tagZ, err := tree.Get("/ordered-demo:config/tag[.='z']")
	if err != nil {
		t.Fatal(err)
	}
	if anns, err := tagZ.Annotations(); err != nil || len(anns) != 1 || anns[0].Value().CanonicalString() != "nz" {
		t.Fatalf("tag z annotations = (%v, %v), want [nz]", anns, err)
	}
	// External mutation stales the handle.
	if err := tree.RemovePath("/ordered-demo:config/sys-tag[.='x']"); err != nil {
		t.Fatal(err)
	}
	if _, err := ll.Len(); !hasRuleCode(err, cambium.RuleCodeStale) {
		t.Fatalf("Len after external mutation = %v, want RuleCodeStale", err)
	}
}
