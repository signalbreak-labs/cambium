// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
	"github.com/signalbreak-labs/cambium/go/datatree"
)

func buildDiffBase(t *testing.T, tree *datatree.Tree) {
	t.Helper()
	for _, kv := range [][2]string{
		{"/cambium-data-crud-demo:top/counter", "1"},
		{"/cambium-data-crud-demo:top/nested/name", "x"},
		{"/cambium-data-crud-demo:top/item[id='a']/value", "10"},
		{"/cambium-data-crud-demo:top/tags", "red"},
	} {
		if _, err := tree.NewPath(kv[0], strPtr(kv[1]), datatree.NewPathOpts{}); err != nil {
			t.Fatalf("NewPath(%s): %v", kv[0], err)
		}
	}
}

func buildDiffAfter(t *testing.T, tree *datatree.Tree) {
	t.Helper()
	for _, kv := range [][2]string{
		{"/cambium-data-crud-demo:top/counter", "2"},
		{"/cambium-data-crud-demo:top/item[id='b']/value", "20"},
	} {
		if _, err := tree.NewPath(kv[0], strPtr(kv[1]), datatree.NewPathOpts{}); err != nil {
			t.Fatalf("NewPath(%s): %v", kv[0], err)
		}
	}
}

func TestDiffEmptyWhenEqual(t *testing.T) {
	mods := loadOrderedMods(t)
	orig, err := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(
		`{"ordered-demo:config":{"entry":[{"name":"c","value":1},{"name":"a","value":2}]}}`,
	))
	if err != nil {
		t.Fatal(err)
	}
	dup, err := orig.Duplicate()
	if err != nil {
		t.Fatal(err)
	}
	diff, err := orig.Diff(dup, datatree.DiffOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if !diff.IsEmpty() || len(diff.Edits()) != 0 || diff.IsOrderedByUser() {
		t.Fatalf("expected empty diff, got edits=%+v userOrdered=%v", diff.Edits(), diff.IsOrderedByUser())
	}
	if b, err := diff.Serialize(datatree.FormatJSONIETF); err != nil || len(b) != 0 {
		t.Fatalf("empty Serialize = (%q, %v), want empty", b, err)
	}
}

func TestDiffCreateDeleteReplaceAndApplyRoundTrip(t *testing.T) {
	mod := loadCRUDModule(t)
	base, err := datatree.New(mod)
	if err != nil {
		t.Fatal(err)
	}
	buildDiffBase(t, base)
	after, err := datatree.New(mod)
	if err != nil {
		t.Fatal(err)
	}
	buildDiffAfter(t, after)

	diff, err := base.Diff(after, datatree.DiffOpts{})
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if diff.IsEmpty() {
		t.Fatal("expected non-empty diff")
	}
	find := func(path string) (datatree.DiffEdit, bool) {
		for _, e := range diff.Edits() {
			if e.Path() == path {
				return e, true
			}
		}
		return datatree.DiffEdit{}, false
	}
	if e, ok := find("/cambium-data-crud-demo:top/counter"); !ok || e.Op() != datatree.DiffOpReplace {
		t.Fatalf("counter edit = (%+v, %v), want Replace", e, ok)
	} else if v, vok := e.Value(); !vok || v != "2" {
		t.Fatalf("counter value = (%q, %v), want (2, true)", v, vok)
	}
	if e, ok := find("/cambium-data-crud-demo:top/item[id='b']"); !ok || e.Op() != datatree.DiffOpCreate {
		t.Fatalf("item b edit = (%+v, %v), want Create", e, ok)
	}
	if e, ok := find("/cambium-data-crud-demo:top/tags[.='red']"); !ok || e.Op() != datatree.DiffOpDelete {
		t.Fatalf("tag red edit = (%+v, %v), want Delete", e, ok)
	}
	if e, ok := find("/cambium-data-crud-demo:top/nested"); !ok || e.Op() != datatree.DiffOpDelete {
		t.Fatalf("nested edit = (%+v, %v), want Delete", e, ok)
	}
	for _, e := range diff.Edits() {
		if e.Op() == datatree.DiffOpNone {
			t.Fatalf("unexpected DiffOpNone at %s", e.Path())
		}
	}

	ref, err := base.Get("/cambium-data-crud-demo:top/counter")
	if err != nil {
		t.Fatal(err)
	}
	if err := base.DiffApply(diff); err != nil {
		t.Fatalf("DiffApply: %v", err)
	}
	if _, err := ref.Name(); !hasRuleCode(err, cambium.RuleCodeStale) {
		t.Fatalf("DiffApply did not stale handle: %v", err)
	}

	for _, f := range []datatree.Format{datatree.FormatXML, datatree.FormatJSONIETF} {
		want, err := after.Serialize(f)
		if err != nil {
			t.Fatal(err)
		}
		got, err := base.Serialize(f)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("format %d mismatch after DiffApply:\ngot:  %s\nwant: %s", f, got, want)
		}
	}
}

func TestDiffOrderedByUserAtomicI6(t *testing.T) {
	mods := loadOrderedMods(t)
	base, err := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(
		`{"ordered-demo:config":{"entry":[{"name":"c","value":1},{"name":"a","value":2},{"name":"b","value":3}]}}`,
	))
	if err != nil {
		t.Fatal(err)
	}
	after, err := base.Duplicate()
	if err != nil {
		t.Fatal(err)
	}
	list, err := after.UserOrderedListAt("/ordered-demo:config/entry[name='c']")
	if err != nil {
		t.Fatal(err)
	}
	if err := list.MoveBefore(1, 0); err != nil {
		t.Fatal(err)
	}

	diff, err := base.Diff(after, datatree.DiffOpts{})
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	edits := diff.Edits()
	if len(edits) != 1 {
		t.Fatalf("expected 1 atomic move edit, got %d: %+v", len(edits), edits)
	}
	if !diff.IsOrderedByUser() || !edits[0].IsUserOrdered() || edits[0].Op() != datatree.DiffOpReplace {
		t.Fatalf("unexpected edit: %+v (diff userOrdered=%v)", edits[0], diff.IsOrderedByUser())
	}
	if strings.Contains(edits[0].Path(), "/value") {
		t.Fatalf("unexpected scalar replace path: %s", edits[0].Path())
	}

	if err := base.DiffApply(diff); err != nil {
		t.Fatalf("DiffApply move: %v", err)
	}
	got, err := base.Serialize(datatree.FormatJSONIETF)
	if err != nil {
		t.Fatal(err)
	}
	want, err := after.Serialize(datatree.FormatJSONIETF)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("after DiffApply move = %s, want %s", got, want)
	}

	// Non-collection replace is NOT flagged user-ordered; user leaf-list create IS flagged.
	flagMods := buildModuleSet(t, "flag", `module flag {
		yang-version 1.1; namespace "urn:flag"; prefix f;
		leaf optional { type string; }
		leaf-list tag { type string; ordered-by user; }
	}`)
	fBefore, _ := datatree.ParseModules(flagMods, datatree.FormatJSONIETF, []byte(`{"flag:optional":"old"}`))
	fAfter, _ := datatree.ParseModules(flagMods, datatree.FormatJSONIETF, []byte(`{"flag:optional":"new"}`))
	fDiff, err := fBefore.Diff(fAfter, datatree.DiffOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if fDiff.IsOrderedByUser() || len(fDiff.Edits()) != 1 || fDiff.Edits()[0].IsUserOrdered() {
		t.Fatalf("optional leaf replace flagged user-ordered: %+v", fDiff.Edits())
	}
	fAdded, _ := datatree.ParseModules(flagMods, datatree.FormatJSONIETF, []byte(`{"flag:optional":"old","flag:tag":["z"]}`))
	aDiff, err := fBefore.Diff(fAdded, datatree.DiffOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if !aDiff.IsOrderedByUser() || len(aDiff.Edits()) != 1 || aDiff.Edits()[0].Op() != datatree.DiffOpCreate || !aDiff.Edits()[0].IsUserOrdered() {
		t.Fatalf("user leaf-list create = %+v", aDiff.Edits())
	}
}

func TestDiffEditsComparableSerializeAndDefaults(t *testing.T) {
	mods := buildModuleSet(t, "m", `module m {
		yang-version 1.1; namespace "urn:m"; prefix m;
		container c {
			leaf first { type string; }
			leaf def { type string; default "auto"; }
		}
	}`)
	var edits []datatree.DiffEdit
	for _, old := range []string{"a", "b"} {
		before, _ := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(`{"m:c":{"first":"`+old+`"}}`))
		after, _ := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(`{"m:c":{"first":"new"}}`))
		diff, err := before.Diff(after, datatree.DiffOpts{})
		if err != nil {
			t.Fatal(err)
		}
		edits = append(edits, diff.Edits()...)
		if _, err := diff.Serialize(datatree.FormatXML); err != nil {
			t.Fatalf("Serialize XML: %v", err)
		}
		if _, err := diff.Serialize(datatree.FormatJSONIETF); err != nil {
			t.Fatalf("Serialize JSON_IETF: %v", err)
		}
	}
	if len(edits) != 2 || edits[0] != edits[1] {
		t.Fatalf("edits not comparable/equal: %+v", edits)
	}

	// Defaults: false ignores implicit-only default; Defaults: true reports it.
	noDef, _ := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(`{"m:c":{"first":"x"}}`))
	withDef, _ := noDef.Duplicate()
	if err := withDef.AddDefaults(datatree.ImplicitOpts{}); err != nil {
		t.Fatal(err)
	}
	dIgnore, err := noDef.Diff(withDef, datatree.DiffOpts{Defaults: false})
	if err != nil {
		t.Fatal(err)
	}
	if !dIgnore.IsEmpty() {
		t.Fatalf("Diff(Defaults:false) reported implicit default: %+v", dIgnore.Edits())
	}
	dInclude, err := noDef.Diff(withDef, datatree.DiffOpts{Defaults: true})
	if err != nil {
		t.Fatal(err)
	}
	if dInclude.IsEmpty() {
		t.Fatal("Diff(Defaults:true) missed implicit default")
	}

	// Cross-context rejected.
	otherMods := buildModuleSet(t, "m", `module m { yang-version 1.1; namespace "urn:m"; prefix m; container c { leaf first { type string; } } }`)
	otherTree, _ := datatree.NewModules(otherMods)
	if _, err := noDef.Diff(otherTree, datatree.DiffOpts{}); !hasRuleCode(err, cambium.RuleCodeDataPath) {
		t.Fatalf("cross-context Diff = %v, want RuleCodeDataPath", err)
	}
}

func TestDiffApplyAnnotationsOpaqueAndTransactionalFailure(t *testing.T) {
	mods := buildModuleSet(t,
		"ietf-yang-metadata", ietfYangMetadataYANG,
		"d", `module d {
			yang-version 1.1; namespace "urn:d"; prefix d;
			import ietf-yang-metadata { prefix md; }
			md:annotation origin { type string; }
			container top {
				leaf a { type string; }
				anydata payload;
			}
		}`,
	)
	base, err := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(
		`{"d:top":{"a":"1","@a":{"d:origin":"cli"},"payload":{"k":"old"}}}`,
	))
	if err != nil {
		t.Fatal(err)
	}
	target, err := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(
		`{"d:top":{"a":"1","@a":{"d:origin":"netconf"},"payload":{"k":"new"}}}`,
	))
	if err != nil {
		t.Fatal(err)
	}
	diff, err := base.Diff(target, datatree.DiffOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if err := base.DiffApply(diff); err != nil {
		t.Fatalf("DiffApply annotations/opaque: %v", err)
	}
	got, _ := base.Serialize(datatree.FormatJSONIETF)
	want, _ := target.Serialize(datatree.FormatJSONIETF)
	if !bytes.Equal(got, want) {
		t.Fatalf("annotations/opaque mismatch:\ngot:  %s\nwant: %s", got, want)
	}

	// Transactional failure: missing delete target leaves tree untouched.
	empty, _ := datatree.NewModules(mods)
	delDiff, err := target.Diff(empty, datatree.DiffOpts{})
	if err != nil {
		t.Fatal(err)
	}
	beforeFail, _ := empty.Serialize(datatree.FormatJSONIETF)
	ref, _ := base.Get("/d:top/a")
	if err := empty.DiffApply(delDiff); !hasRuleCode(err, cambium.RuleCodeDataPath) {
		t.Fatalf("DiffApply missing delete = %v, want RuleCodeDataPath", err)
	}
	afterFail, _ := empty.Serialize(datatree.FormatJSONIETF)
	if !bytes.Equal(beforeFail, afterFail) {
		t.Fatalf("failed DiffApply mutated tree: %s -> %s", beforeFail, afterFail)
	}
	if _, err := ref.Name(); err != nil {
		t.Fatalf("base handle unexpectedly affected: %v", err)
	}
}
