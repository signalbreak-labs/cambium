// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend_test

import (
	"errors"
	"slices"
	"testing"

	b "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

// The entries with the number 1 and the string "1" print the same path.
const sameTextModule = `module m {yang-version 1.1; namespace "urn:m"; prefix m;
 container c {
  leaf first {type string;}
  list row {key k; ordered-by user; leaf k {type union {type uint8; type string;}} leaf v {type string;}
   leaf d {type string; default "x";} list sub {key s; leaf s {type string;}}}
  leaf-list tag {type union {type uint8; type string;} ordered-by user;}
  leaf last {type string;}
 }
 container st {config false; list e {leaf a {type string;}} leaf-list d {type string;}}
}`

func sameTextTree(t *testing.T, ctx *b.Context, doc string) *b.DataTree {
	t.Helper()
	tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tree.Close)
	return tree
}

func selectNodes(t *testing.T, tree *b.DataTree, xpath string) []b.NodeRef {
	t.Helper()
	set, err := tree.Select(xpath)
	if err != nil {
		t.Fatal(err)
	}
	return set.Iter()
}

func nodeValues(t *testing.T, nodes []b.NodeRef) []string {
	t.Helper()
	var out []string
	for _, node := range nodes {
		value, ok, err := node.ValueStr()
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			out = append(out, value)
		}
	}
	return out
}

func TestNodeRefReadsItsOwnNode(t *testing.T) {
	ctx := constraintContext(t, "m", sameTextModule)
	for _, tc := range []struct {
		name, doc string
		want      []string
	}{
		{"number", `{"m:c":{"row":[{"k":1,"v":"number","d":"x","sub":[{"s":"of number"}]}]}}`, []string{"number"}},
		{"string", `{"m:c":{"row":[{"k":"1","v":"string","d":"x","sub":[{"s":"of string"}]}]}}`, []string{"string"}},
		{"number first", `{"m:c":{"row":[{"k":1,"v":"number","sub":[{"s":"of number"}]},{"k":"1","v":"string","d":"x","sub":[{"s":"of string"}]}]}}`, []string{"number", "string"}},
		{"string first", `{"m:c":{"row":[{"k":"1","v":"string","sub":[{"s":"of string"}]},{"k":1,"v":"number","d":"x","sub":[{"s":"of number"}]}]}}`, []string{"string", "number"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := sameTextTree(t, ctx, tc.doc)
			if got := nodeValues(t, selectNodes(t, tree, "//m:v")); !slices.Equal(got, tc.want) {
				t.Errorf("ValueStr: got %q, want %q", got, tc.want)
			}
			rows := selectNodes(t, tree, "//m:row")
			for i, row := range rows {
				children, err := row.Children()
				if err != nil {
					t.Fatal(err)
				}
				if got := nodeValues(t, children.Iter()); len(got) != 3 || got[1] != tc.want[i] {
					t.Errorf("Children of entry %d: got %q, want %q in the middle", i, got, tc.want[i])
				}
				subs, _ := children.Get(children.Len() - 1)
				keys, err := subs.Children()
				if err != nil {
					t.Fatal(err)
				}
				if got := nodeValues(t, keys.Iter()); !slices.Equal(got, []string{"of " + tc.want[i]}) {
					t.Errorf("Children of the list in entry %d: got %q", i, got)
				}
			}
			for i, v := range selectNodes(t, tree, "//m:v") {
				value, ok, err := v.Value()
				if s, isStr := value.Str(); err != nil || !ok || !isStr || s != tc.want[i] {
					t.Errorf("Value %d: got %q, %v, %v, want %q", i, s, ok, err, tc.want[i])
				}
				siblings, err := v.Siblings()
				if err != nil {
					t.Fatal(err)
				}
				if got := nodeValues(t, siblings.Iter()); len(got) != 3 || got[1] != tc.want[i] {
					t.Errorf("Siblings of %d: got %q, want %q in the middle", i, got, tc.want[i])
				}
				if schema, err := v.Schema(); err != nil || schema.Name() != "v" {
					t.Errorf("Schema of %d: got %q, %v", i, schema.Name(), err)
				}
			}
			for i, d := range selectNodes(t, tree, "//m:d") {
				// only the last entry has an explicit value
				if isDefault, err := d.IsDefault(); err != nil || isDefault != (i < len(rows)-1) {
					t.Errorf("IsDefault of %d: got %v, %v", i, isDefault, err)
				}
			}
		})
	}
}

func TestNodeRefReadsItsOwnLeafListEntry(t *testing.T) {
	ctx := constraintContext(t, "m", sameTextModule)
	tree := sameTextTree(t, ctx, `{"m:c":{"tag":["1","b/c"]}}`)
	nodes := selectNodes(t, tree, "//m:tag")
	if got := nodeValues(t, nodes); !slices.Equal(got, []string{"1", "b/c"}) {
		t.Errorf("got %q", got)
	}
	for _, node := range nodes {
		if name, err := node.Name(); err != nil || name != "tag" {
			t.Errorf("name: got %q, %v", name, err)
		}
	}
}

func TestNodeRefNameWithSlashInKey(t *testing.T) {
	ctx := constraintContext(t, "m", sameTextModule)
	tree := sameTextTree(t, ctx, `{"m:c":{"row":[{"k":"ge-0/0/1"},{"k":"a/m:b"},{"k":"a[b"}]}}`)
	for _, node := range selectNodes(t, tree, "//m:row") {
		path, _ := node.Path()
		if name, err := node.Name(); err != nil || name != "row" {
			t.Errorf("%s: got %q, %v, want row", path, name, err)
		}
	}
}

// The position in the view is the one that UserOrderedList takes.
func TestUserOrderedViewHasOnlyItsList(t *testing.T) {
	ctx := constraintContext(t, "m", sameTextModule)
	tree := sameTextTree(t, ctx, `{"m:c":{"first":"f","row":[{"k":1,"v":"number"},{"k":"1","v":"string"},{"k":"b","v":"b"}],"tag":["x","y"],"last":"l"}}`)
	for _, tc := range []struct {
		xpath string
		want  int
	}{{"//m:row", 3}, {"//m:tag", 2}} {
		for _, node := range selectNodes(t, tree, tc.xpath) {
			view, ok, err := node.AsUserOrdered()
			if err != nil || !ok {
				t.Fatalf("%s: %v, %v", tc.xpath, ok, err)
			}
			if n, err := view.Len(); err != nil || n != tc.want {
				t.Errorf("%s: Len is %d, %v, want %d", tc.xpath, n, err, tc.want)
			}
		}
	}
	view, _, err := selectNodes(t, tree, "//m:row")[1].AsUserOrdered()
	if err != nil {
		t.Fatal(err)
	}
	entry, ok, err := view.Get(1)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	children, err := entry.Children()
	if err != nil {
		t.Fatal(err)
	}
	if got := nodeValues(t, children.Iter()); !slices.Contains(got, "string") {
		t.Errorf("Get(1): got %q", got)
	}
	from, ok, err := view.FindByKey([][2]string{{"k", "b"}})
	if err != nil || !ok || from != 2 {
		t.Fatalf("FindByKey: got %d, %v, %v, want 2", from, ok, err)
	}
	list, err := tree.UserOrderedListAt("/m:c/row[k='b']")
	if err != nil {
		t.Fatal(err)
	}
	if err := list.MoveBefore(from, 0); err != nil {
		t.Fatal(err)
	}
	if got := nodeValues(t, selectNodes(t, tree, "//m:v")); !slices.Equal(got, []string{"b", "number", "string"}) {
		t.Errorf("after the move: got %q", got)
	}
}

func TestMergeConflictInEntryWithSamePath(t *testing.T) {
	ctx := constraintContext(t, "m", sameTextModule)
	for _, tc := range []struct {
		name, base, source string
		conflict           bool
	}{
		{"number", `{"m:c":{"row":[{"k":1,"v":"a"}]}}`, `{"m:c":{"row":[{"k":1,"v":"b"}]}}`, true},
		{"string", `{"m:c":{"row":[{"k":"1","v":"a"}]}}`, `{"m:c":{"row":[{"k":"1","v":"b"}]}}`, true},
		{"string, number has new value", `{"m:c":{"row":[{"k":1,"v":"b"},{"k":"1","v":"a"}]}}`, `{"m:c":{"row":[{"k":"1","v":"b"}]}}`, true},
		{"equal", `{"m:c":{"row":[{"k":1,"v":"a"},{"k":"1","v":"b"}]}}`, `{"m:c":{"row":[{"k":"1","v":"b"}]}}`, false},
		{"other entry", `{"m:c":{"row":[{"k":1,"v":"a"}]}}`, `{"m:c":{"row":[{"k":"1","v":"b"}]}}`, false},
		{"over a default", `{"m:c":{"row":[{"k":"1"}]}}`, `{"m:c":{"row":[{"k":"1","d":"y"}]}}`, false},
		{"moved", `{"m:c":{"row":[{"k":1},{"k":"1"}],"tag":["a","b","c"]}}`, `{"m:c":{"row":[{"k":"1"},{"k":1}],"tag":["c","b","a"]}}`, false},
		{"state data in another order", `{"m:st":{"e":[{"a":"1"},{"a":"2"}],"d":["1","2"]}}`, `{"m:st":{"e":[{"a":"2"},{"a":"1"}],"d":["2","1"]}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := sameTextTree(t, ctx, tc.base)
			err := tree.Merge(sameTextTree(t, ctx, tc.source), b.MergeOpts{})
			var e *b.Error
			if tc.conflict != (errors.As(err, &e) && e.RuleCode() == b.RuleCodeValidate) || !tc.conflict && err != nil {
				t.Errorf("got %v, want a conflict: %v", err, tc.conflict)
			}
		})
	}
}

func TestMergeConflictInReply(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m; rpc r {output {leaf a {type string;}}}}`)
	reply := func(value string) *b.DataTree {
		tree, err := ctx.ParseOp(b.FormatJSONIETF, b.OpTypeReply, []byte(`{"m:r":{"a":"`+value+`"}}`))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tree.Close)
		return tree
	}
	if err := reply("1").Merge(reply("1"), b.MergeOpts{}); err != nil {
		t.Error(err)
	}
	if err := reply("1").Merge(reply("2"), b.MergeOpts{}); err == nil {
		t.Error("got no conflict")
	}
}

// A handle refers to a node, so it must not outlive a change that can free the node.
func TestNodeRefStaleAfterFailedChange(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m;
 container c {leaf a {type uint8;} leaf b {type uint8;}
  list row {key k; ordered-by user; leaf k {type string;} leaf v {type uint8;}}
  leaf q {type uint8; default 3;} leaf x {when "count('text') = 1"; type uint8; default 1;}}
}`)
	const doc = `{"m:c":{"a":2,"b":2,"row":[{"k":"x","v":1},{"k":"y","v":2}]}}`
	// the condition of x is an error, so nothing here can be validated
	parse := func(doc string) *b.DataTree {
		tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tree.Close)
		return tree
	}
	diffFor := func(from, to string) *b.DataDiff {
		diff, err := parse(from).Diff(parse(to), b.DiffOpts{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(diff.Close)
		return diff
	}
	str := func(s string) *string { return &s }
	for _, tc := range []struct {
		name   string
		change func(*b.DataTree) error
		stale  bool
	}{
		{"diff", func(tree *b.DataTree) error {
			// it deletes the leaf a before it misses the entry z
			return tree.DiffApply(diffFor(`{"m:c":{"a":2,"b":2,"row":[{"k":"z","v":1}]}}`, `{"m:c":{"b":2}}`))
		}, true},
		{"add defaults", func(tree *b.DataTree) error {
			// it adds q before the condition of x fails
			return tree.AddDefaults(b.ImplicitOpts{})
		}, true},
		{"new path, bad value", func(tree *b.DataTree) error {
			_, err := tree.NewPath("/m:c/row[k='n']/v", str("bad"), b.NewPathOpts{})
			return err
		}, true},
		{"new path, exists", func(tree *b.DataTree) error {
			_, err := tree.NewPath("/m:c/a", str("3"), b.NewPathOpts{})
			return err
		}, false},
		{"set value", func(tree *b.DataTree) error {
			_, err := tree.SetValue("/m:c/a", "bad")
			return err
		}, false},
		{"remove key", func(tree *b.DataTree) error { return tree.RemovePath("/m:c/row[k='x']/k") }, false},
		{"unlink key", func(tree *b.DataTree) error {
			_, err := tree.UnlinkPath("/m:c/row[k='x']/k")
			return err
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := parse(doc)
			nodes := selectNodes(t, tree, "//*")
			err := tc.change(tree)
			if err == nil {
				t.Fatal("the change has to fail")
			}
			for _, node := range nodes {
				if tc.stale {
					assertStale(t, node)
				} else if _, _, err := node.ValueStr(); err != nil {
					t.Errorf("a change that did nothing made a handle stale: %v", err)
				}
			}
			if _, err := tree.Serialize(b.FormatJSONIETF, b.SerializeFlags{}); err != nil {
				t.Error(err)
			}
		})
	}
}

// Inserting a tree moves its nodes to the other tree.
func TestNodeRefStaleAfterInsert(t *testing.T) {
	ctx := constraintContext(t, "m", sameTextModule)
	tree := sameTextTree(t, ctx, `{"m:c":{"row":[{"k":"a"},{"k":"b"}]}}`)
	source := sameTextTree(t, ctx, `{"m:c":{"row":[{"k":"n"}]}}`)
	entry, err := source.UnlinkPath("/m:c/row[k='n']")
	if err != nil {
		t.Fatal(err)
	}
	roots, err := entry.RootNodes()
	if err != nil {
		t.Fatal(err)
	}
	moved, _ := roots.Get(0)
	before := selectNodes(t, tree, "//m:k")
	list, err := tree.UserOrderedListAt("/m:c/row[k='a']")
	if err != nil {
		t.Fatal(err)
	}
	if err := list.InsertFirst(entry); err != nil {
		t.Fatal(err)
	}
	assertStale(t, moved)
	assertStale(t, before[0])
	if got := nodeValues(t, selectNodes(t, tree, "//m:k")); !slices.Equal(got, []string{"n", "a", "b"}) {
		t.Errorf("got %q", got)
	}
}

// Two modules can add lists with the same name to one container.
func TestUserOrderedListOfOneModule(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m;
 container c {list row {key k; ordered-by user; leaf k {type string;}}}
}`, "n", `module n {yang-version 1.1; namespace "urn:n"; prefix n; import m {prefix m;}
 augment "/m:c" {list row {key k; ordered-by user; leaf k {type string;}}}
}`)
	tree := sameTextTree(t, ctx, `{"m:c":{"row":[{"k":"m1"},{"k":"m2"}],"n:row":[{"k":"n1"},{"k":"n2"},{"k":"n3"}]}}`)
	view, _, err := selectNodes(t, tree, "//n:row")[0].AsUserOrdered()
	if err != nil {
		t.Fatal(err)
	}
	from, _, _ := view.FindByKey([][2]string{{"k", "n2"}})
	list, err := tree.UserOrderedListAt("/m:c/n:row[k='n1']")
	if err != nil {
		t.Fatal(err)
	}
	if err := list.MoveBefore(from, 0); err != nil {
		t.Fatal(err)
	}
	entry, err := sameTextTree(t, ctx, `{"m:c":{"n:row":[{"k":"n0"}]}}`).UnlinkPath("/m:c/n:row[k='n0']")
	if err != nil {
		t.Fatal(err)
	}
	if err := list.InsertFirst(entry); err != nil {
		t.Fatal(err)
	}
	if got := nodeValues(t, selectNodes(t, tree, "//m:k")); !slices.Equal(got, []string{"m1", "m2"}) {
		t.Errorf("list of m: got %q", got)
	}
	if got := nodeValues(t, selectNodes(t, tree, "//n:k")); !slices.Equal(got, []string{"n0", "n2", "n1", "n3"}) {
		t.Errorf("list of n: got %q", got)
	}
}

// A refused entry is still usable, because it was not taken.
func TestUserOrderedListRefusesOtherEntries(t *testing.T) {
	texts := []string{"m", `module m {yang-version 1.1; namespace "urn:m"; prefix m;
 container c {list row {key k; ordered-by user; leaf k {type string;}}}
}`, "n", `module n {yang-version 1.1; namespace "urn:n"; prefix n; import m {prefix m;}
 augment "/m:c" {list row {key k; ordered-by user; leaf k {type string;}}}
}`}
	ctx, other := constraintContext(t, texts...), constraintContext(t, texts...)
	const doc = `{"m:c":{"row":[{"k":"a"}],"n:row":[{"k":"b"}]}}`
	for _, tc := range []struct {
		name, doc, path string
		ctx             *b.Context
	}{
		{"list of another module", `{"m:c":{"n:row":[{"k":"x"}]}}`, "/m:c/n:row[k='x']", ctx},
		{"another context", `{"m:c":{"row":[{"k":"x"}]}}`, "/m:c/row[k='x']", other},
		{"container", `{"m:c":{"row":[{"k":"x"}]}}`, "/m:c", ctx},
	} {
		for name, insert := range map[string]func(*b.UserOrderedList, *b.DataTree) error{
			"first":  func(l *b.UserOrderedList, e *b.DataTree) error { return l.InsertFirst(e) },
			"last":   func(l *b.UserOrderedList, e *b.DataTree) error { return l.InsertLast(e) },
			"before": func(l *b.UserOrderedList, e *b.DataTree) error { return l.InsertBefore(0, e) },
			"after":  func(l *b.UserOrderedList, e *b.DataTree) error { return l.InsertAfter(0, e) },
		} {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				tree := sameTextTree(t, ctx, doc)
				list, err := tree.UserOrderedListAt("/m:c/row[k='a']")
				if err != nil {
					t.Fatal(err)
				}
				entry, err := sameTextTree(t, tc.ctx, tc.doc).UnlinkPath(tc.path)
				if err != nil {
					t.Fatal(err)
				}
				defer entry.Close()
				var e *b.Error
				if err := insert(list, entry); !errors.As(err, &e) || e.Code != b.RuleCodeOrderedList {
					t.Errorf("got %v, want %s", err, b.RuleCodeOrderedList)
				}
				if got := nodeValues(t, selectNodes(t, tree, "//*[local-name() = 'k']")); !slices.Equal(got, []string{"a", "b"}) {
					t.Errorf("got entries %q", got)
				}
				if _, err := entry.Serialize(b.FormatJSONIETF, b.SerializeFlags{}); err != nil {
					t.Errorf("entry: %v", err)
				}
				if err := list.MoveBefore(0, 0); errors.As(err, &e) && e.Code == b.RuleCodeStale {
					t.Errorf("list handle: %v", err)
				}
			})
		}
	}
}

func TestFindByKeyOnlyMatchesKeys(t *testing.T) {
	ctx := constraintContext(t, "m", sameTextModule)
	tree := sameTextTree(t, ctx, `{"m:c":{"row":[{"k":1,"v":"number"},{"k":"b","v":"text"}]}}`)
	view, _, err := selectNodes(t, tree, "//m:row")[0].AsUserOrdered()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query [][2]string
		index int
		ok    bool
	}{
		{[][2]string{{"k", "b"}}, 1, true},
		{[][2]string{{"v", "text"}}, 0, false},
		{[][2]string{{"k", "b"}, {"v", "text"}}, 0, false},
	} {
		if index, ok, err := view.FindByKey(tc.query); index != tc.index || ok != tc.ok || err != nil {
			t.Errorf("%v: got %d, %v, %v", tc.query, index, ok, err)
		}
	}
}

// An opaque node has no value or children of the schema, so reads have to fail.
func TestNodeRefToOpaqueNode(t *testing.T) {
	ctx := constraintContext(t, "m", sameTextModule)
	tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Opaque: true, ParseOnly: true},
		[]byte(`{"m:c":{"first":"f","row":[{"v":"no key"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	nodes := selectNodes(t, tree, "//m:row")
	if len(nodes) != 1 {
		t.Fatalf("got %d nodes", len(nodes))
	}
	node := nodes[0]
	if name, err := node.Name(); err != nil || name != "row" {
		t.Errorf("Name: got %q, %v", name, err)
	}
	for name, read := range map[string]func() error{
		"ValueStr":  func() error { _, _, err := node.ValueStr(); return err },
		"Value":     func() error { _, _, err := node.Value(); return err },
		"IsDefault": func() error { _, err := node.IsDefault(); return err },
		"Schema":    func() error { _, err := node.Schema(); return err },
		"Children":  func() error { _, err := node.Children(); return err },
		"Siblings":  func() error { _, err := node.Siblings(); return err },
	} {
		if read() == nil {
			t.Errorf("%s: got no error", name)
		}
	}
}

func TestDiffEditsAreComparable(t *testing.T) {
	ctx := constraintContext(t, "m", sameTextModule)
	var edits []b.DiffEdit
	for _, old := range []string{"a", "b"} {
		diff, err := sameTextTree(t, ctx, `{"m:c":{"first":"`+old+`"}}`).Diff(sameTextTree(t, ctx, `{"m:c":{"first":"new"}}`), b.DiffOpts{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(diff.Close)
		edits = append(edits, diff.Edits()...)
	}
	if len(edits) != 2 || edits[0] != edits[1] {
		t.Errorf("got different edits: %+v", edits)
	}
}
