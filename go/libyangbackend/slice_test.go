// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend_test

import (
	"errors"
	"strings"
	"testing"

	b "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

const sliceModule = `module inventory {
    yang-version 1.1; namespace "urn:inv"; prefix i;
    import ietf-yang-metadata {prefix md;}
    md:annotation origin {type string;}
    container device {
        list port {
            key "site name"; ordered-by user;
            leaf name { type string; }
            leaf site { type string; }
            leaf label { type string; }
            list unit {
                key "id"; ordered-by user;
                leaf id { type uint16; }
                leaf vlan { type uint16; }
                leaf enabled { type boolean; default true; }
            }
        }
        leaf-list tag { type string; ordered-by user; }
        leaf active { type boolean; default true; }
        leaf-list reading { config false; type string; }
    }
    leaf revision { type string; }
}`

const sliceInput = `{"inventory:device":{"port":[{"site":"a","name":"et-0/0/0","label":"first","unit":[{"id":7,"vlan":70},{"id":1,"vlan":10}]},{"site":"z","name":"other","label":"second"},{"site":"a","name":"last","label":"third"}],"tag":["z","a"]},"inventory:revision":"current"}`
const slicePort = `/inventory:device/port[site='a'][name="et-0/0/0"]`

func sliceTree(t *testing.T, ctx *b.Context, input string) *b.DataTree {
	t.Helper()
	tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(input))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tree.Close)
	return tree
}

func mustSlice(t *testing.T, source *b.DataTree, paths ...string) *b.DataTree {
	t.Helper()
	tree, err := source.Slice(paths)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tree.Close)
	return tree
}

func sliceJSON(t *testing.T, tree *b.DataTree, defaults b.WithDefaults) string {
	t.Helper()
	data, err := tree.Serialize(b.FormatJSONIETF, b.SerializeFlags{Shrink: true, Siblings: true, WithDefaults: defaults})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSliceKeyedSubtrees(t *testing.T) {
	ctx := constraintContext(t, "inventory", sliceModule)
	source := sliceTree(t, ctx, sliceInput)
	for _, tc := range []struct {
		name  string
		paths []string
		want  string
	}{
		{"whole entry after a descendant", []string{slicePort + "/label", slicePort}, `{"inventory:device":{"port":[{"site":"a","name":"et-0/0/0","label":"first","unit":[{"id":7,"vlan":70},{"id":1,"vlan":10}]}]}}`},
		{"descendant with ancestor keys", []string{slicePort + "/unit[id='1']/vlan"}, `{"inventory:device":{"port":[{"site":"a","name":"et-0/0/0","unit":[{"id":1,"vlan":10}]}]}}`},
		{"overlapping reverse order", []string{"/inventory:revision", "/inventory:device/port[site='a'][name='last']", slicePort + "/unit[id='1']/id", slicePort + "/unit[id='7']", slicePort + "/unit[id='1']/vlan", slicePort + "/unit[id='7']"}, `{"inventory:device":{"port":[{"site":"a","name":"et-0/0/0","unit":[{"id":7,"vlan":70},{"id":1,"vlan":10}]},{"site":"a","name":"last","label":"third"}]},"inventory:revision":"current"}`},
		{"qualified keys and reordered predicates", []string{`/inventory:device/inventory:port[inventory:name="et-0/0/0"][inventory:site='a']/label`}, `{"inventory:device":{"port":[{"site":"a","name":"et-0/0/0","label":"first"}]}}`},
		{"leaf-list order", []string{"/inventory:device/tag[.='a']", "/inventory:device/tag[.='z']"}, `{"inventory:device":{"tag":["z","a"]}}`},
		{"missing", []string{slicePort + "/unit[id='8']/vlan", "/inventory:device/port[site='missing'][name='other']"}, "{}"},
		{"root", []string{slicePort, "/"}, sliceInput},
		{"no selections", nil, "{}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := mustSlice(t, source, tc.paths...)
			if got := sliceJSON(t, tree, b.WithDefaultsExplicit); got != tc.want {
				t.Fatalf("Slice(%q) = %s, want %s", tc.paths, got, tc.want)
			}
		})
	}
}

func TestSliceDefaultFlagsDependOnSelectedChildren(t *testing.T) {
	ctx := constraintContext(t, "inventory", sliceModule)
	source := sliceTree(t, ctx, sliceInput)
	if err := source.AddDefaults(b.ImplicitOpts{}); err != nil {
		t.Fatal(err)
	}
	projected := mustSlice(t, source, "/inventory:device/active")
	for _, tc := range []struct {
		tree     *b.DataTree
		implicit bool
	}{
		{source, false},
		{mustSlice(t, source, "/"), false},
		{mustSlice(t, source, "/inventory:device"), false},
		{mustSlice(t, source, "/inventory:device/active", slicePort), false},
		{projected, true},
		{mustSlice(t, projected, "/"), true},
		{mustSlice(t, projected, "/inventory:device"), true},
	} {
		tree := tc.tree
		for path, want := range map[string]bool{"/inventory:device": tc.implicit, "/inventory:device/active": true} {
			ref, err := tree.Get(path)
			if err != nil {
				t.Fatal(err)
			}
			got, err := ref.IsDefault()
			if err != nil || got != want {
				t.Fatalf("%s IsDefault = %v, %v; want %v", path, got, err, want)
			}
		}
	}
}

func TestSliceRejectsInvalidInstancePaths(t *testing.T) {
	ctx := constraintContext(t, "inventory", sliceModule)
	full := sliceTree(t, ctx, sliceInput)
	empty := ctx.NewData()
	t.Cleanup(empty.Close)
	for _, path := range []string{
		"", "device", "/device", "/i:device", "/inventory:missing", "/inventory:device//port",
		"/inventory:device/*", "/inventory:device | /inventory:revision", "/inventory:device/", "/inventory:device\x00",
		"/inventory:device/port", "/inventory:device/port/unit[id='1']", "/inventory:device/port[site='a']",
		"/inventory:device/port[name='x'][inventory:name='x']", "/inventory:device/tag[.='z'][.='a']",
		"/inventory:device/port[name='x'][name='x']", "/inventory:device/port[site='a'][label='first']",
		"/inventory:device/port[site!='a'][name='x']", "/inventory:device/port[site=$site][name='x']",
		"/inventory:device/port[site='a'][name='x]", "/inventory:device/port[1]", slicePort + "/unit[id='bad']",
		"/inventory:device/port[site='missing'][name='missing']/unit[id='bad']", slicePort + "/unit[id=1]",
		"/inventory:device/tag", "/inventory:device/reading[.='twice']", "/inventory:revision[.='current']",
	} {
		for _, source := range []*b.DataTree{full, empty} {
			for _, paths := range [][]string{{path}, {"/", path}} {
				tree, err := source.Slice(paths)
				var issue *b.Error
				if tree != nil || !errors.As(err, &issue) || issue.Code != b.RuleCodeDataPath {
					t.Fatalf("Slice(%q) = (%v, %v), want data path error", paths, tree, err)
				}
			}
		}
	}
}

func TestSliceEmptyContextAndLifetime(t *testing.T) {
	ctx := constraintContext(t, "inventory", sliceModule)
	source := ctx.NewData()
	t.Cleanup(source.Close)
	for _, paths := range [][]string{nil, {"/"}, {slicePort + "/unit[id='1']"}} {
		tree := mustSlice(t, source, paths...)
		roots, err := tree.RootNodes()
		if err != nil || roots.Len() != 0 {
			t.Fatalf("empty Slice(%q) roots = %v, %v", paths, roots, err)
		}
	}
	closed := ctx.NewData()
	closed.Close()
	if tree, err := closed.Slice(nil); tree != nil || !errors.Is(err, b.ErrContextClosed) {
		t.Fatalf("Slice after tree Close = (%v, %v)", tree, err)
	}
	full := sliceTree(t, ctx, sliceInput)
	ctx.Close()
	for _, source := range []*b.DataTree{source, full} {
		tree, err := source.Slice([]string{"/"})
		if tree != nil || !errors.Is(err, b.ErrContextClosed) {
			t.Fatalf("Slice after context Close = (%v, %v)", tree, err)
		}
		source.Close()
		tree, err = source.Slice(nil)
		if tree != nil || !errors.Is(err, b.ErrContextClosed) {
			t.Fatalf("Slice after tree Close = (%v, %v)", tree, err)
		}
	}
}

func TestSliceDiffAndOwnership(t *testing.T) {
	ctx := constraintContext(t, "inventory", sliceModule)
	source := sliceTree(t, ctx, sliceInput)
	changed, err := source.Duplicate()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(changed.Close)
	if err := changed.RemovePath("/inventory:device/port[site='z'][name='other']"); err != nil {
		t.Fatal(err)
	}
	left, right := mustSlice(t, source, slicePort), mustSlice(t, changed, slicePort)
	diff, err := left.Diff(right, b.DiffOpts{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(diff.Close)
	if !diff.IsEmpty() {
		t.Fatalf("diff included unselected entry: %v", diff.Edits())
	}
	if err := left.RemovePath(slicePort + "/label"); err != nil {
		t.Fatal(err)
	}
	if !source.Exists(slicePort + "/label") {
		t.Fatal("slice mutation affected source")
	}
	source.Close()
	if !left.Exists(slicePort + "/unit[id='7']/vlan") {
		t.Fatal("source close affected slice")
	}
}

func TestSliceMetadataAndDefaultFlags(t *testing.T) {
	ctx := constraintContext(t, "inventory", sliceModule)
	source := sliceTree(t, ctx, `{"inventory:device":{"@":{"inventory:origin":"device"},"port":[{"@":{"inventory:origin":"port"},"site":"a","name":"et-0/0/0","@name":{"inventory:origin":"key"},"unit":[{"id":1,"vlan":10,"@vlan":{"inventory:origin":"leaf"}}]}]}}`)
	if err := source.AddDefaults(b.ImplicitOpts{}); err != nil {
		t.Fatal(err)
	}
	tree := mustSlice(t, source, slicePort+"/unit[id='1']")
	want := `{"inventory:device":{"@":{"inventory:origin":"device"},"port":[{"@":{"inventory:origin":"port"},"site":"a","name":"et-0/0/0","@name":{"inventory:origin":"key"},"unit":[{"id":1,"vlan":10,"@vlan":{"inventory:origin":"leaf"}}]}]}}`
	if got := sliceJSON(t, tree, b.WithDefaultsExplicit); got != want {
		t.Fatalf("explicit = %s, want %s", got, want)
	}
	if !tree.Exists(slicePort + "/unit[id='1']/enabled") {
		t.Fatal("missing implicit default in selected subtree")
	}
}

func TestSliceSystemOrderAfterMutation(t *testing.T) {
	ctx, source := loadFixture(t, "system-list-canonical")
	defer ctx.Close()
	defer source.Close()
	const server = "/system-list-demo:config/server"
	sliced := mustSlice(t, source, server+"[name='c']", server+"[name='a']")
	value := "2"
	if _, err := sliced.NewPath(server+"[name='b']/value", &value, b.NewPathOpts{}); err != nil {
		t.Fatal(err)
	}
	if got, want := sliceJSON(t, sliced, b.WithDefaultsExplicit), sliceJSON(t, source, b.WithDefaultsExplicit); got != want {
		t.Fatalf("new server in slice = %s, want %s", got, want)
	}
}

func TestSliceUnselectedSiblingDoesNotChangeDefaultDiff(t *testing.T) {
	ctx := constraintContext(t, "inventory", sliceModule)
	a := sliceTree(t, ctx, `{"inventory:device":{"tag":["x"]}}`)
	z := ctx.NewData()
	t.Cleanup(z.Close)
	for _, tree := range []*b.DataTree{a, z} {
		if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
			t.Fatal(err)
		}
	}
	left, right := mustSlice(t, a, "/inventory:device/active"), mustSlice(t, z, "/inventory:device/active")
	assertSliceDiff(t, left, right, true)
	assertSliceDiff(t, mustSlice(t, a, "/inventory:device/tag[.='x']"), mustSlice(t, z, "/inventory:device/tag[.='x']"), false)
	assertSliceDiff(t, mustSlice(t, a), mustSlice(t, z), true)
}

func TestSliceNestedDefaultAncestors(t *testing.T) {
	ctx := constraintContext(t, "nested", `module nested {
        namespace "urn:nested"; prefix n;
        grouping subtree { container a {container b {
            leaf d {type boolean; default true;} leaf extra {type string;}
        }}}
        uses subtree;
        list row {key "id";leaf id {type string;} uses subtree;}
    }`)
	left := sliceTree(t, ctx, `{"nested:a":{"b":{"extra":"x"}},"nested:row":[{"id":"y","a":{"b":{"extra":"z"}}}]}`)
	right := sliceTree(t, ctx, `{"nested:row":[{"id":"y"}]}`)
	for _, tree := range []*b.DataTree{left, right} {
		if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"/nested:a/b/d", "/nested:row[id='y']/a/b/d"} {
		a, z := mustSlice(t, left, path), mustSlice(t, right, path)
		if tree := sliceJSON(t, a, b.WithDefaultsAll); !strings.Contains(tree, `"d":true`) {
			t.Fatalf("missing selected default in %s", tree)
		}
		assertSliceDiff(t, a, z, true)
	}
}

func assertSliceDiff(t *testing.T, left, right *b.DataTree, empty bool) {
	t.Helper()
	for _, pair := range [][2]*b.DataTree{{left, right}, {right, left}} {
		diff, err := pair[0].Diff(pair[1], b.DiffOpts{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(diff.Close)
		if diff.IsEmpty() != empty {
			t.Errorf("expected empty=%t, got edits %+v", empty, diff.Edits())
		}
	}
}
func TestSliceAnydata(t *testing.T) {
	ctx := constraintContext(t, "blob", `module blob {yang-version 1.1;namespace "urn:blob";prefix b; container top {anydata content;}}`)
	const input = `{"blob:top":{"content":{"nested":{"val":"1"}}}}`
	tree := sliceTree(t, ctx, input)
	for _, path := range []string{"/blob:top/content", "/blob:top", "/"} {
		if got := sliceJSON(t, mustSlice(t, tree, path), b.WithDefaultsExplicit); got != input {
			t.Errorf("slice %q: %s", path, got)
		}
	}
}

func TestSliceAnydataBoundary(t *testing.T) {
	ctx := constraintContext(t, "blob", `module blob {yang-version 1.1;namespace "urn:blob";prefix b;
        container top {anydata content; anyxml raw;}
        container nested {leaf val {type string;}} container other {leaf name {type string;}}}`)
	tree := sliceTree(t, ctx, `{"blob:top":{"content":{"blob:nested":{"val":"1"},"blob:other":{"name":"n"}}}}`)
	const content = "/blob:top/content"
	if got, want := sliceJSON(t, mustSlice(t, tree, content), b.WithDefaultsExplicit), sliceJSON(t, tree, b.WithDefaultsExplicit); got != want {
		t.Fatalf("content changed from %s to %s", want, got)
	}
	empty := ctx.NewData()
	t.Cleanup(empty.Close)
	for _, p := range []string{content + "/blob:nested", "/blob:top/raw/blob:nested"} {
		for _, source := range []*b.DataTree{tree, empty} {
			selected, err := source.Slice([]string{p})
			if selected != nil {
				selected.Close()
			}
			var issue *b.Error
			if selected != nil || !errors.As(err, &issue) || issue.Code != b.RuleCodeDataPath {
				t.Errorf("accepted path through opaque content %s: %v", p, err)
			}
		}
	}
}

func TestSliceRootInstances(t *testing.T) {
	ctx := constraintContext(t, "toplist", `module toplist {yang-version 1.1;namespace "urn:toplist";prefix t;
 list row {key "name";ordered-by user;leaf name {type string;}} leaf-list id {type uint16;}}`)
	const input = `{"toplist:row":[{"name":"z]'/["},{"name":"b"},{"name":"a"}],"toplist:id":[1,2,7]}`
	tree := sliceTree(t, ctx, input)
	selection := mustSlice(t, tree, "/toplist:row[name='a']", `/toplist:row[name="z]'/["]`, "/toplist:id[.='007']", "/toplist:id[.='1']")
	const want = `{"toplist:row":[{"name":"z]'/["},{"name":"a"}],"toplist:id":[1,7]}`
	if got := sliceJSON(t, selection, b.WithDefaultsExplicit); got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestSliceTypedUnionPredicates(t *testing.T) {
	ctx := constraintContext(t, "mixed", `module mixed {yang-version 1.1;namespace "urn:mixed"; prefix m;
        typedef identifier {type union {type uint16; type string;}}
        list row {key "id";leaf id {type identifier;} leaf label {type string;}}
        leaf-list tag {type identifier;}
    }`)
	for _, tc := range []struct{ name, input, want string }{
		{"number", `{"mixed:row":[{"id":1,"label":"number"}],"mixed:tag":[1]}`, `{"mixed:row":[{"id":1,"label":"number"}],"mixed:tag":[1]}`},
		{"string", `{"mixed:row":[{"id":"1","label":"string"}],"mixed:tag":["1"]}`, `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, NoState: true}, []byte(tc.input))
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Close()
			selected := mustSlice(t, tree, "/mixed:row[id='1']", "/mixed:tag[.='1']")
			if got := sliceJSON(t, selected, b.WithDefaultsExplicit); got != tc.want {
				t.Fatalf("union predicate selected %s, want %s", got, tc.want)
			}
		})
	}
}
