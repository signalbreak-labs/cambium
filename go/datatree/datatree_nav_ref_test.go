// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree_test

import (
	"slices"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
	"github.com/signalbreak-labs/cambium/go/datatree"
)

const sameTextRefModule = `module m {
  yang-version 1.1;
  namespace "urn:m";
  prefix m;
  container c {
    leaf first { type string; }
    list row {
      key k;
      ordered-by user;
      leaf k { type union { type uint8; type string; } }
      leaf v { type string; }
      leaf d { type string; default "x"; }
      list sub {
        key s;
        leaf s { type string; }
      }
    }
    list sys-row {
      key k;
      leaf k { type string; }
    }
    leaf-list tag {
      type union { type uint8; type string; }
      ordered-by user;
    }
    leaf last { type string; }
  }
}`

func buildModuleSet(t *testing.T, sources ...string) []cambium.Module {
	t.Helper()
	b, err := cambium.NewContextBuilder(cambium.ContextFlags{})
	if err != nil {
		t.Fatalf("NewContextBuilder: %v", err)
	}
	for i := 0; i < len(sources); i += 2 {
		if err := b.LoadModuleStr(sources[i+1]); err != nil {
			t.Fatalf("LoadModuleStr(%s): %v", sources[i], err)
		}
	}
	ctx, err := b.Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	return ctx.Modules()
}

func selectRefs(t *testing.T, tree *datatree.Tree, xpath string) []datatree.NodeRef {
	t.Helper()
	set, err := tree.Select(xpath)
	if err != nil {
		t.Fatalf("Select(%q): %v", xpath, err)
	}
	return set.Iter()
}

func refValues(t *testing.T, refs []datatree.NodeRef) []string {
	t.Helper()
	var out []string
	for _, r := range refs {
		v, ok, err := r.ValueStr()
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			out = append(out, v)
		}
	}
	return out
}

func TestNodeRefReadsItsOwnNode(t *testing.T) {
	mods := buildModuleSet(t, "m", sameTextRefModule)
	for _, tc := range []struct {
		name, doc string
		want      []string
	}{
		{"number first", `{"m:c":{"row":[{"k":1,"v":"number","sub":[{"s":"of number"}]},{"k":"1","v":"string","d":"x","sub":[{"s":"of string"}]}]}}`, []string{"number", "string"}},
		{"string first", `{"m:c":{"row":[{"k":"1","v":"string","sub":[{"s":"of string"}]},{"k":1,"v":"number","d":"x","sub":[{"s":"of number"}]}]}}`, []string{"string", "number"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree, err := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(tc.doc))
			if err != nil {
				t.Fatal(err)
			}
			if err := tree.ApplyDefaults(); err != nil {
				t.Fatal(err)
			}
			if got := refValues(t, selectRefs(t, tree, "//m:v")); !slices.Equal(got, tc.want) {
				t.Errorf("ValueStr: got %q, want %q", got, tc.want)
			}
			rows := selectRefs(t, tree, "//m:row")
			for i, row := range rows {
				children, err := row.Children()
				if err != nil {
					t.Fatal(err)
				}
				if got := refValues(t, children.Iter()); len(got) != 3 || got[1] != tc.want[i] {
					t.Errorf("Children of entry %d: got %q, want %q in the middle", i, got, tc.want[i])
				}
				subs, _ := children.Get(children.Len() - 1)
				keys, err := subs.Children()
				if err != nil {
					t.Fatal(err)
				}
				if got := refValues(t, keys.Iter()); !slices.Equal(got, []string{"of " + tc.want[i]}) {
					t.Errorf("Children of sub in entry %d: got %q", i, got)
				}
			}
			for i, v := range selectRefs(t, tree, "//m:v") {
				val, ok, err := v.Value()
				if s, isStr := val.Str(); err != nil || !ok || !isStr || s != tc.want[i] {
					t.Errorf("Value %d: got (%q, %v, %v), want %q", i, s, ok, err, tc.want[i])
				}
				siblings, err := v.Siblings()
				if err != nil {
					t.Fatal(err)
				}
				if got := refValues(t, siblings.Iter()); len(got) != 3 || got[1] != tc.want[i] {
					t.Errorf("Siblings of %d: got %q, want %q in the middle", i, got, tc.want[i])
				}
				schema, err := v.Schema()
				if err != nil || schema.Name() != "v" {
					t.Errorf("Schema of %d: got (%q, %v)", i, schema.Name(), err)
				}
			}
			for i, d := range selectRefs(t, tree, "//m:d") {
				isDef, err := d.IsDefault()
				if err != nil || isDef != (i == 0) {
					t.Errorf("IsDefault of %d: got (%v, %v), want %v", i, isDef, err, i == 0)
				}
			}
		})
	}
}

func TestNodeRefLeafListAndSpecialKeyCharacters(t *testing.T) {
	mods := buildModuleSet(t, "m", sameTextRefModule)
	tree, err := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(
		`{"m:c":{"row":[{"k":"ge-0/0/1"},{"k":"a/m:b"},{"k":"a[b]'c"}],"tag":["1","b/c"]}}`,
	))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range selectRefs(t, tree, "//m:tag") {
		if name, err := r.Name(); err != nil || name != "tag" {
			t.Errorf("tag Name = (%q, %v)", name, err)
		}
	}
	if got := refValues(t, selectRefs(t, tree, "//m:tag")); !slices.Equal(got, []string{"1", "b/c"}) {
		t.Errorf("tag values = %q", got)
	}
	for _, r := range selectRefs(t, tree, "//m:row") {
		path, err := r.Path()
		if err != nil {
			t.Fatal(err)
		}
		if name, err := r.Name(); err != nil || name != "row" {
			t.Errorf("%s Name = (%q, %v)", path, name, err)
		}
	}
}

func TestUserOrderedViewBehavior(t *testing.T) {
	mods := buildModuleSet(t, "m", sameTextRefModule)
	tree, err := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(
		`{"m:c":{"first":"f","row":[{"k":1,"v":"number"},{"k":"1","v":"string"},{"k":"b","v":"b"}],"sys-row":[{"k":"s"}],"tag":["x","y"],"last":"l"}}`,
	))
	if err != nil {
		t.Fatal(err)
	}

	sysNode, err := tree.Get("/m:c/sys-row[k='s']")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := sysNode.AsUserOrdered(); err != nil || ok {
		t.Fatalf("system list AsUserOrdered = (%v, %v), want (false, nil)", ok, err)
	}

	row := selectRefs(t, tree, "//m:row")[1]
	view, ok, err := row.AsUserOrdered()
	if err != nil || !ok {
		t.Fatalf("AsUserOrdered = (%v, %v), want (true, nil)", ok, err)
	}
	if n, err := view.Len(); err != nil || n != 3 {
		t.Fatalf("Len = (%d, %v), want 3", n, err)
	}
	entry, ok, err := view.Get(1)
	if err != nil || !ok {
		t.Fatalf("Get(1) = (%v, %v)", ok, err)
	}
	children, err := entry.Children()
	if err != nil {
		t.Fatal(err)
	}
	if got := refValues(t, children.Iter()); !slices.Contains(got, "string") {
		t.Errorf("Get(1) children = %q, want string", got)
	}
	for _, tc := range []struct {
		query [][2]string
		idx   int
		ok    bool
	}{
		{[][2]string{{"k", "b"}}, 2, true},
		{[][2]string{{"v", "string"}}, 0, false},
		{[][2]string{{"k", "b"}, {"k", "b"}}, 0, false},
		{[][2]string{{"k", "b"}, {"v", "b"}}, 0, false},
	} {
		idx, ok, err := view.FindByKey(tc.query)
		if err != nil || idx != tc.idx || ok != tc.ok {
			t.Errorf("FindByKey(%v) = (%d, %v, %v), want (%d, %v, nil)", tc.query, idx, ok, err, tc.idx, tc.ok)
		}
	}

	tagView, ok, err := selectRefs(t, tree, "//m:tag")[0].AsUserOrdered()
	if err != nil || !ok {
		t.Fatalf("tag AsUserOrdered = (%v, %v)", ok, err)
	}
	if n, err := tagView.Len(); err != nil || n != 2 {
		t.Errorf("tag Len = (%d, %v), want 2", n, err)
	}
}

func TestUserOrderedViewSameLocalNameTwoModules(t *testing.T) {
	mods := buildModuleSet(t,
		"m", `module m { yang-version 1.1; namespace "urn:m"; prefix m; container c { list row { key k; ordered-by user; leaf k { type string; } } } }`,
		"n", `module n { yang-version 1.1; namespace "urn:n"; prefix n; import m { prefix m; } augment "/m:c" { list row { key k; ordered-by user; leaf k { type string; } } } }`,
	)
	tree, err := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(
		`{"m:c":{"row":[{"k":"m1"},{"k":"m2"}],"n:row":[{"k":"n1"},{"k":"n2"},{"k":"n3"}]}}`,
	))
	if err != nil {
		t.Fatal(err)
	}
	view, ok, err := selectRefs(t, tree, "//n:row")[0].AsUserOrdered()
	if err != nil || !ok {
		t.Fatalf("AsUserOrdered = (%v, %v)", ok, err)
	}
	idx, ok, err := view.FindByKey([][2]string{{"k", "n2"}})
	if err != nil || !ok || idx != 1 {
		t.Fatalf("FindByKey(n2) = (%d, %v, %v), want (1, true, nil)", idx, ok, err)
	}
}

func TestNodeRefZeroAndStaleAfterMutations(t *testing.T) {
	var zero datatree.NodeRef
	if _, err := zero.Name(); !hasRuleCode(err, cambium.RuleCodeStale) {
		t.Fatalf("zero NodeRef error = %v, want RuleCodeStale", err)
	}

	mods := buildModuleSet(t, "m", sameTextRefModule)
	tree, err := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(`{"m:c":{"first":"a","last":"z"}}`))
	if err != nil {
		t.Fatal(err)
	}
	ref, err := tree.Get("/m:c/first")
	if err != nil {
		t.Fatal(err)
	}
	if err := tree.ApplyDefaults(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ref.ValueStr(); !hasRuleCode(err, cambium.RuleCodeStale) {
		t.Fatalf("ApplyDefaults did not stale ref: %v", err)
	}

	ref, _ = tree.Get("/m:c/first")
	if err := tree.RemovePath("/m:c/last"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ref.ValueStr(); !hasRuleCode(err, cambium.RuleCodeStale) {
		t.Fatalf("RemovePath did not stale ref: %v", err)
	}
}

func TestSelectAxesDocumentOrderAndEmptyTreeValidation(t *testing.T) {
	mods := buildModuleSet(t, "ietf-yang-metadata", ietfYangMetadataYANG, "m", `module m {
		yang-version 1.1;
		namespace "urn:m";
		prefix m;
		import ietf-yang-metadata { prefix md; }
		md:annotation note { type string; }
		container a {
			leaf x { type string; }
			container b {
				container c { leaf x { type string; } }
				leaf y { type string; }
			}
			container d { leaf x { type string; } }
		}
		container e { leaf x { type string; } }
	}`)
	tree, err := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(
		`{"m:a":{"x":"1","b":{"@":{"m:note":"n"},"c":{"x":"2"},"y":"3"},"d":{"x":"4"}},"m:e":{"x":"5"}}`,
	))
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		xpath string
		want  []string
	}{
		{"/m:a/b/c/x/ancestor-or-self::*", []string{"/m:a", "/m:a/b", "/m:a/b/c", "/m:a/b/c/x"}},
		{"/m:a/d/preceding-sibling::*", []string{"/m:a/x", "/m:a/b"}},
		{"/m:a/b/c/x/following::*", []string{"/m:a/b/y", "/m:a/d", "/m:a/d/x", "/m:e", "/m:e/x"}},
		{"/m:a/d/x/preceding::*", []string{"/m:a/x", "/m:a/b", "/m:a/b/c", "/m:a/b/c/x", "/m:a/b/y"}},
		{"/m:e/x | /m:a/b/y", []string{"/m:a/b/y", "/m:e/x"}},
		{"//m:x/..", []string{"/m:a", "/m:a/b/c", "/m:a/d", "/m:e"}},
		{"(//m:x)[2]", []string{"/m:a/b/c/x"}},
		{"//m:x/text() | /m:a/b/@m:note | /m:e/x", []string{"/m:e/x"}},
	} {
		t.Run(tc.xpath, func(t *testing.T) {
			refs := selectRefs(t, tree, tc.xpath)
			var got []string
			for _, r := range refs {
				p, err := r.Path()
				if err != nil {
					t.Fatal(err)
				}
				got = append(got, p)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("Select(%q) = %q, want %q", tc.xpath, got, tc.want)
			}
		})
	}

	// Non-nodeset result errors with RuleCodeDataPath.
	if _, err := tree.Select("count(//m:x)"); !hasRuleCode(err, cambium.RuleCodeDataPath) {
		t.Fatalf("Select non-nodeset error = %v, want RuleCodeDataPath", err)
	}
	if _, err := tree.Select("/unknown:a"); !hasRuleCode(err, cambium.RuleCodeDataPath) {
		t.Fatalf("Select unknown module error = %v, want RuleCodeDataPath", err)
	}

	// Empty tree validates syntax and module names.
	empty, err := datatree.NewModules(mods)
	if err != nil {
		t.Fatal(err)
	}
	if set, err := empty.Select("/m:a/b"); err != nil || !set.IsEmpty() {
		t.Fatalf("empty Select valid = (%d, %v), want empty nil", set.Len(), err)
	}
	for _, bad := range []string{"", "///", "/missing:a", "/m:a["} {
		if _, err := empty.Select(bad); !hasRuleCode(err, cambium.RuleCodeDataPath) {
			t.Errorf("empty Select(%q) error = %v, want RuleCodeDataPath", bad, err)
		}
	}
}
