// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend_test

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	b "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

// The module name sorts before those of the internal modules, so its nodes are
// the first ones of a validated tree.
const rootModule = `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 leaf first {type string;}
 leaf-list num {type uint8;}
 list sys {key k; leaf k {type uint8;} leaf v {type string; default "x";}}
 list row {key k; ordered-by user; leaf k {type string;} leaf v {type string; default "x";}}
 leaf-list tag {type string; ordered-by user;}
 leaf last {type string;}
 leaf-list lst {type string; ordered-by user; default x; default y;}
 container c {
  presence "c";
  anydata any;
  list row {key k; ordered-by user; leaf k {type string;} leaf v {type string; default "x";}}
  leaf last {type string;}
  action act {input {leaf x {type string;}} output {leaf x {type uint8;}
   list row {key k; ordered-by user; leaf k {type string;}}}}
 }
 container dflt {leaf d {type string; default "d";}}
 rpc r {input {leaf x {type string;}} output {leaf x {type uint8;} leaf only {type string;}
  list row {key k; ordered-by user; leaf k {type string;}}}}
}`

func rootTree(t *testing.T, ctx *b.Context, doc string) *b.DataTree {
	t.Helper()
	tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tree.Close)
	return tree
}

func rootJSON(t *testing.T, tree *b.DataTree) string {
	t.Helper()
	out, err := tree.Serialize(b.FormatJSONIETF, b.SerializeFlags{Siblings: true, Shrink: true})
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// A new value can move the first entry of a sorted list behind the others.
func TestSetValueOfFirstNode(t *testing.T) {
	ctx := constraintContext(t, "a", rootModule)
	for _, tc := range []struct{ name, doc, path, want string }{
		{"leaf-list", `{"a:num":[1,2,3]}`, "/a:num[.='1']", `{"a:num":[2,3,9]}`},
		{"key", `{"a:sys":[{"k":1},{"k":2}]}`, "/a:sys[k='1']/k", `{"a:sys":[{"k":2},{"k":9}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := rootTree(t, ctx, tc.doc)
			if _, err := tree.SetValue(tc.path, "9"); err != nil {
				t.Fatal(err)
			}
			if got := rootJSON(t, tree); got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
			value := "f"
			if _, err := tree.NewPath("/a:first", &value, b.NewPathOpts{}); err != nil {
				t.Fatal(err)
			}
			if got, want := rootJSON(t, tree), `{"a:first":"f",`+tc.want[1:]; got != want {
				t.Errorf("with another leaf: got %s, want %s", got, want)
			}
		})
	}
}

// A list at the top level has no parent, and the parent can be anydata.
func TestUserOrderedListWithoutContainer(t *testing.T) {
	ctx := constraintContext(t, "a", rootModule)
	const list, tag = `"a:row":[{"k":"a"},{"k":"b"},{"k":"c"}]`, `"a:tag":["a","b","c"]`
	for _, tc := range []struct{ name, doc, path, all, entry string }{
		{"list", `{"a:first":"f",` + list + `,"a:last":"l"}`, "/a:row[k='a']", "//a:row/a:k", `{"a:row":[{"k":"%"}]}`},
		{"list at the start", `{` + list + `}`, "/a:row[k='a']", "//a:row/a:k", `{"a:row":[{"k":"%"}]}`},
		{"leaf-list", `{"a:first":"f",` + tag + `,"a:last":"l"}`, "/a:tag[.='a']", "//a:tag", `{"a:tag":["%"]}`},
		{"leaf-list at the start", `{` + tag + `}`, "/a:tag[.='a']", "//a:tag", `{"a:tag":["%"]}`},
		{"anydata", `{"a:c":{"any":{` + list + `}}}`, "/a:c/any/a:row[k='a']", "//a:row/a:k", `{"a:row":[{"k":"%"}]}`},
		{"container", `{"a:c":{` + list + `,"last":"l"}}`, "/a:c/row[k='a']", "//a:row/a:k", `{"a:c":{"row":[{"k":"%"}]}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := rootTree(t, ctx, tc.doc)
			list, err := tree.UserOrderedListAt(tc.path)
			if err != nil {
				t.Fatal(err)
			}
			entry := func(key string) *b.DataTree {
				source := rootTree(t, ctx, strings.ReplaceAll(tc.entry, "%", key))
				path, _ := selectNodes(t, source, "//a:row | //a:tag")[0].Path()
				entry, err := source.UnlinkPath(path)
				if err != nil {
					t.Fatal(err)
				}
				return entry
			}
			for _, step := range []struct {
				name string
				do   func() error
				want string
			}{
				{"move last to first", func() error { return list.MoveBefore(2, 0) }, "cab"},
				{"move first to last", func() error { return list.MoveAfter(0, 2) }, "abc"},
				{"insert first", func() error { return list.InsertFirst(entry("d")) }, "dabc"},
				{"insert last", func() error { return list.InsertLast(entry("e")) }, "dabce"},
				{"insert before", func() error { return list.InsertBefore(0, entry("f")) }, "fdabce"},
				{"insert after", func() error { return list.InsertAfter(5, entry("g")) }, "fdabceg"},
			} {
				if err := step.do(); err != nil {
					t.Fatalf("%s: %v", step.name, err)
				}
				if got := strings.Join(nodeValues(t, selectNodes(t, tree, tc.all)), ""); got != step.want {
					t.Fatalf("%s: got %s, want %s", step.name, got, step.want)
				}
				// the output starts at the first node of the tree
				out := rootJSON(t, tree)
				if got := strings.Count(out, `"k"`) + strings.Count(out, `"`+step.want[:1]+`","`); got == 0 {
					t.Fatalf("%s: got %s", step.name, out)
				}
				for _, other := range []string{"first", "last"} {
					if strings.Contains(tc.doc, other) != strings.Contains(out, other) {
						t.Fatalf("%s: got %s", step.name, out)
					}
				}
			}
			if err := list.MoveBefore(7, 0); err == nil {
				t.Error("moved an entry that does not exist")
			}
		})
	}
}

// AddDefaults on an entry also adds the defaults at the top level beside it,
// before the entry or after it.
func TestInsertEntryWithDefaults(t *testing.T) {
	ctx := constraintContext(t, "a", rootModule)
	inserts := map[string]func(*b.UserOrderedList, *b.DataTree) error{
		"first":  func(l *b.UserOrderedList, e *b.DataTree) error { return l.InsertFirst(e) },
		"last":   func(l *b.UserOrderedList, e *b.DataTree) error { return l.InsertLast(e) },
		"before": func(l *b.UserOrderedList, e *b.DataTree) error { return l.InsertBefore(0, e) },
		"after":  func(l *b.UserOrderedList, e *b.DataTree) error { return l.InsertAfter(0, e) },
	}
	for name, insert := range inserts {
		for _, list := range []struct{ parent, before, after string }{
			{"/a:c/", `{"a:c":{"row":[`, `],"last":"l"}}`},
			{"/", `{"a:row":[`, `],"a:last":"l"}`},
		} {
			t.Run(name+" in "+list.parent, func(t *testing.T) {
				tree := rootTree(t, ctx, list.before+`{"k":"a"}`+list.after)
				handle, err := tree.UserOrderedListAt(list.parent + "a:row[k='a']")
				if err != nil {
					t.Fatal(err)
				}
				entry, err := rootTree(t, ctx, list.before+`{"k":"n"}`+list.after).UnlinkPath(list.parent + "a:row[k='n']")
				if err != nil {
					t.Fatal(err)
				}
				if err := entry.AddDefaults(b.ImplicitOpts{}); err != nil {
					t.Fatal(err)
				}
				if err := insert(handle, entry); err != nil {
					t.Fatal(err)
				}
				want := `{"k":"a"},{"k":"n"}`
				if name == "first" || name == "before" {
					want = `{"k":"n"},{"k":"a"}`
				}
				if got := rootJSON(t, tree); got != list.before+want+list.after {
					t.Errorf("got %s, want %s", got, list.before+want+list.after)
				}
				if got := nodeValues(t, selectNodes(t, tree, "//a:v")); !slices.Equal(got, []string{"x"}) {
					t.Errorf("defaults of the entry: got %q", got)
				}
				if got := len(selectNodes(t, tree, list.parent+"*")); got != 3 {
					t.Errorf("got %d nodes, want two entries and a leaf", got)
				}
			})
		}
	}
	t.Run("own tree", func(t *testing.T) {
		for name, insert := range inserts {
			tree := rootTree(t, ctx, `{"a:row":[{"k":"a"}]}`)
			list, err := tree.UserOrderedListAt("/a:row[k='a']")
			if err != nil {
				t.Fatal(err)
			}
			if err := insert(list, tree); err == nil {
				t.Errorf("%s: no error", name)
			}
			if got := rootJSON(t, tree); got != `{"a:row":[{"k":"a"}]}` {
				t.Errorf("%s: got %s", name, got)
			}
		}
	})
	t.Run("among defaults of the leaf-list", func(t *testing.T) {
		value := "new"
		for name, entry := range map[string]func(*b.DataTree) error{
			"new":     func(e *b.DataTree) error { _, err := e.NewPath("/a:lst[.='new']", &value, b.NewPathOpts{}); return err },
			"changed": func(e *b.DataTree) error { _, err := e.SetValue("/a:lst[.='y']", "new"); return err },
			"none":    func(*b.DataTree) error { return nil },
		} {
			tree, source := rootTree(t, ctx, `{"a:lst":["a"]}`), ctx.NewData()
			t.Cleanup(source.Close)
			list, err := tree.UserOrderedListAt("/a:lst[.='a']")
			if err != nil {
				t.Fatal(err)
			}
			if err := source.AddDefaults(b.ImplicitOpts{}); err != nil {
				t.Fatal(err)
			}
			if err := entry(source); err != nil {
				t.Fatal(err)
			}
			want := `{"a:lst":["a","new"]}`
			if name == "none" {
				want = `{"a:lst":["a"]}`
			}
			if err := list.InsertLast(source); (err == nil) != (name != "none") {
				t.Errorf("%s: %v", name, err)
			}
			if got := rootJSON(t, tree); got != want {
				t.Errorf("%s: got %s, want %s", name, got, want)
			}
		}
	})
	t.Run("other data", func(t *testing.T) {
		tree := rootTree(t, ctx, `{"a:row":[{"k":"a"}]}`)
		list, err := tree.UserOrderedListAt("/a:row[k='a']")
		if err != nil {
			t.Fatal(err)
		}
		for _, doc := range []string{`{"a:row":[{"k":"n"}],"a:last":"l"}`, `{"a:row":[{"k":"n"},{"k":"o"}]}`} {
			entry := rootTree(t, ctx, doc)
			if err := list.InsertLast(entry); err == nil {
				t.Errorf("inserted %s", doc)
			}
			if got := rootJSON(t, entry); got != doc {
				t.Errorf("entry: got %s, want %s", got, doc)
			}
		}
	})
}

func TestValueOfUnionMember(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 identity base; identity red {base base;}
 typedef inner {type union {type int8 {range "-9..-1";} type decimal64 {fraction-digits 2;}}}
 typedef u {type union {type uint8; type inner; type boolean; type enumeration {enum up;} type identityref {base base;}
  type bits {bit x; bit y;} type empty; type string;}}
 leaf-list v {type u;}
 leaf target {type u;}
 leaf ref {type leafref {path "/a:target";}}
 leaf-list same {type union {type uint8; type string;} ordered-by user;}
}`)
	tree := rootTree(t, ctx, `{"a:v":[7,-3,"1.50",true,"up","a:red","x y",[null],"text"],"a:target":7,"a:ref":7,"a:same":["1",1]}`)
	kinds := map[string]b.ValueKind{}
	for _, node := range selectNodes(t, tree, "//a:v") {
		text, _, err := node.ValueStr()
		if err != nil {
			t.Fatal(err)
		}
		value, ok, err := node.Value()
		if err != nil || !ok {
			t.Fatalf("%q: %v, %v", text, ok, err)
		}
		if n, ok := value.Uint8(); ok {
			text = "number " + text
			if n != 7 {
				t.Errorf("got %d", n)
			}
		}
		if d, ok := value.Decimal64(); ok && d.String() != "1.5" {
			t.Errorf("got %s", d)
		}
		kinds[text] = value.Kind()
	}
	for text, want := range map[string]b.ValueKind{
		"number 7": b.ValueUint8, "-3": b.ValueInt8, "1.5": b.ValueDecimal64, "true": b.ValueBool,
		"up": b.ValueEnum, "a:red": b.ValueIdentityref, "x y": b.ValueBits, "": b.ValueEmpty, "text": b.ValueStr,
	} {
		if kinds[text] != want {
			t.Errorf("%q: got kind %v, want %v", text, kinds[text], want)
		}
	}
	for i, node := range selectNodes(t, tree, "//a:same") {
		if value, _, err := node.Value(); err != nil || value.Kind() != []b.ValueKind{b.ValueStr, b.ValueUint8}[i] {
			t.Errorf("same text %d: got kind %v, %v", i, value.Kind(), err)
		}
	}
	for _, node := range selectNodes(t, tree, "//a:target | //a:ref") {
		if value, _, err := node.Value(); err != nil || value.Kind() != b.ValueUint8 {
			t.Errorf("got kind %v, %v", value.Kind(), err)
		}
	}
}

// The input and the output of an operation can have nodes with the same path.
func TestPathsInOutput(t *testing.T) {
	ctx := constraintContext(t, "a", rootModule)
	parse := func(op b.OpType, doc string) *b.DataTree {
		tree, err := ctx.ParseOp(b.FormatJSONIETF, op, []byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tree.Close)
		return tree
	}
	created := ctx.NewData()
	defer created.Close()
	two := "2"
	if _, err := created.NewPath("/a:r/x", &two, b.NewPathOpts{Output: true}); err != nil {
		t.Fatal(err)
	}
	copied, err := parse(b.OpTypeReply, `{"a:r":{"x":2}}`).Duplicate()
	if err != nil {
		t.Fatal(err)
	}
	defer copied.Close()
	for _, tc := range []struct {
		name, path string
		tree       *b.DataTree
		kind       b.ValueKind
	}{
		{"rpc", "/a:r/x", parse(b.OpTypeRPC, `{"a:r":{"x":"2"}}`), b.ValueStr},
		{"rpc reply", "/a:r/x", parse(b.OpTypeReply, `{"a:r":{"x":2}}`), b.ValueUint8},
		{"only in output", "/a:r/only", parse(b.OpTypeReply, `{"a:r":{"only":"2"}}`), b.ValueStr},
		{"action", "/a:c/act/x", parse(b.OpTypeRPC, `{"a:c":{"act":{"x":"2"}}}`), b.ValueStr},
		{"action reply", "/a:c/act/x", parse(b.OpTypeReply, `{"a:c":{"act":{"x":2}}}`), b.ValueUint8},
		{"created", "/a:r/x", created, b.ValueUint8},
		{"copied", "/a:r/x", copied, b.ValueUint8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node, err := tc.tree.Get(tc.path)
			if err != nil {
				t.Fatal(err)
			}
			if value, _, err := node.Value(); err != nil || value.Kind() != tc.kind {
				t.Errorf("got kind %v, %v", value.Kind(), err)
			}
			if _, ok := tc.tree.TryGet(tc.path); !ok || !tc.tree.Exists(tc.path) {
				t.Error("TryGet or Exists: not found")
			}
			if _, err := tc.tree.Get("/a:r/none"); err == nil || !strings.Contains(err.Error(), `"none"`) {
				t.Errorf("node that does not exist: got %v", err)
			}
			tc.tree.Exists("/a:r/only")
			if err := tc.tree.RemovePath("/a:r/none"); err == nil || strings.Contains(err.Error(), "only") {
				t.Errorf("error of an earlier lookup: got %v", err)
			}
			if changed, err := tc.tree.SetValue(tc.path, "3"); err != nil || !changed {
				t.Errorf("SetValue: %v, %v", changed, err)
			}
			if err := tc.tree.RemovePath(tc.path); err != nil || tc.tree.Exists(tc.path) {
				t.Errorf("RemovePath: %v", err)
			}
		})
	}
	for _, tc := range []struct {
		op              b.OpType
		doc, path, want string
	}{
		{b.OpTypeRPC, `{"a:r":{"x":"2"}}`, "/a:r/x", `{"a:r":{"x":"2"}}`},
		{b.OpTypeReply, `{"a:r":{"x":2,"only":"o"}}`, "/a:r/x", `{"a:r":{"x":2}}`},
		{b.OpTypeReply, `{"a:r":{"x":2,"only":"o"}}`, "/a:r/only", `{"a:r":{"only":"o"}}`},
		{b.OpTypeReply, `{"a:r":{"x":2,"row":[{"k":"a"},{"k":"b"}]}}`, "/a:r/row[k='b']", `{"a:r":{"row":[{"k":"b"}]}}`},
	} {
		part, err := parse(tc.op, tc.doc).Slice([]string{tc.path})
		if err != nil {
			t.Errorf("slice %s of %s: %v", tc.path, tc.doc, err)
			continue
		}
		t.Cleanup(part.Close)
		if got := rootJSON(t, part); got != tc.want {
			t.Errorf("slice %s of %s: got %s, want %s", tc.path, tc.doc, got, tc.want)
		}
	}
	reply := parse(b.OpTypeReply, `{"a:r":{"row":[{"k":"a"},{"k":"b"}]}}`)
	list, err := reply.UserOrderedListAt("/a:r/row[k='a']")
	if err != nil {
		t.Fatal(err)
	}
	if err := list.MoveBefore(1, 0); err != nil {
		t.Fatal(err)
	}
	if got := nodeValues(t, selectNodes(t, reply, "//a:k")); !slices.Equal(got, []string{"b", "a"}) {
		t.Errorf("got %q", got)
	}
}

// A request has only the input nodes and a reply only the output nodes (RFC 7950
// section 6.4.1), so the path must be valid for the side that the tree has.
func TestPathsOfOperation(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 leaf other {type string;}
 container cfg {leaf note {type string;} leaf x {type string;}}
 rpc r {
  input {
   leaf in {type string;}
   anydata body;
   container args {leaf x {type string;}}
   container box {leaf note {type string;} leaf x {type string;}}
   list item {key k; leaf k {type uint8;}}
   list entry {key k; leaf k {type uint8;}}
   list num {key k; leaf k {type string;}}
  }
  output {
   leaf out {type string;}
   anydata body;
   list only {key k; leaf k {type string;}}
   container res {leaf x {type string;}}
   container box {leaf x {type uint8;}}
   list item {key k; leaf k {type string;}}
   container entry {leaf k {type string;}}
   list num {key k; leaf k {type uint8;}}
  }
 }
 list l {
  key id; leaf id {type string;}
  action r {
   input {list item {key k; leaf k {type uint8;}}}
   output {list item {key k; leaf k {type string;}}}
  }
 }
}`)
	parse := func(op b.OpType, doc string) *b.DataTree {
		tree, err := ctx.ParseOp(b.FormatJSONIETF, op, []byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tree.Close)
		return tree
	}
	request := parse(b.OpTypeRPC, `{"a:r":{"in":"i","args":{"x":"a"},"item":[{"k":1}],"entry":[{"k":1}]}}`)
	empty := parse(b.OpTypeRPC, `{"a:r":{"args":{"x":"a"}}}`)
	reply := parse(b.OpTypeReply, `{"a:r":{"out":"o","res":{"x":"r"},"item":[{"k":"a"}],"entry":{"k":"e"},"num":[{"k":1}]}}`)
	unknown := rootTree(t, ctx, `{"a:other":"o"}`)
	blank := parse(b.OpTypeReply, `{"a:r":{}}`)
	defaults := parse(b.OpTypeReply, `{"a:r":{}}`)
	if err := defaults.AddDefaults(b.ImplicitOpts{Output: true}); err != nil {
		t.Fatal(err)
	}
	action := parse(b.OpTypeRPC, `{"a:l":[{"id":"a/r[]","r":{"item":[{"k":1}]}}]}`)
	for _, tc := range []struct {
		name  string
		tree  *b.DataTree
		path  string
		value string // of the node, if it exists
		err   string // of Get
		slice string // or an error
	}{
		{"request", request, "/a:r/in", "i", "", `{"a:r":{"in":"i"}}`},
		{"request, only in output", request, "/a:r/out", "", `"out"`, `"out"`},
		{"request, list only in output", request, "/a:r/only[k='a']", "", `"only"`, `"only"`},
		{"request, missing", empty, "/a:r/in", "", "path not found", `{}`},
		{"request, no such node", request, "/a:r/args/none", "", `"none"`, `"none"`},
		{"request, invalid key", request, "/a:r/item[k='bad']", "", "bad", "bad"},
		{"request, other key", request, "/a:r/item[k='2']", "", "path not found", `{}`},
		{"request, no key", request, "/a:r/entry/k", "", "", "requires an instance predicate"},
		{"reply", reply, "/a:r/res/x", "r", "", `{"a:r":{"res":{"x":"r"}}}`},
		{"reply, only in input", reply, "/a:r/in", "", `"in"`, `"in"`},
		{"reply, missing", reply, "/a:r/only[k='a']", "", "path not found", `{}`},
		{"reply, no such node", reply, "/a:r/res/none", "", `"none"`, `"none"`},
		{"reply, same name", reply, "/a:r/item[k='a']/k", "a", "", `{"a:r":{"item":[{"k":"a"}]}}`},
		{"reply, other key", reply, "/a:r/item[k='b']", "", "path not found", `{}`},
		{"reply, invalid key", reply, "/a:r/num[k='bad']", "", "bad", "bad"},
		{"no operation, key of the input", unknown, "/a:r/num[k='bad']", "", "path not found", `{}`},
		{"no operation, key of the output", unknown, "/a:r/item[k='bad']", "", "path not found", `{}`},
		{"no operation, container of the output", unknown, "/a:r/entry/k", "", "path not found", `{}`},
		{"no operation, invalid key", unknown, "/a:r/entry[k='bad']", "", "bad", "bad"},
		{"reply, container", reply, "/a:r/entry/k", "e", "", `{"a:r":{"entry":{"k":"e"}}}`},
		{"only defaults, invalid key", defaults, "/a:r/num[k='bad']", "", "bad", "bad"},
		{"empty operation, key of the input", blank, "/a:r/num[k='bad']", "", "path not found", `{}`},
		{"empty operation, key of the output", blank, "/a:r/item[k='bad']", "", "path not found", `{}`},
		{"empty operation, invalid key", blank, "/a:r/entry[k='bad']", "", "bad", "bad"},
		{"action", action, "/a:l[id='a/r[]']/r/item[k='1']/k", "1", "", `{"a:l":[{"id":"a/r[]","r":{"item":[{"k":1}]}}]}`},
		{"action, invalid key", action, "/a:l[id='a/r[]']/r/item[k='bad']", "", "bad", "bad"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node, err := tc.tree.Get(tc.path)
			if (err != nil) != (tc.value == "") && tc.name != "request, no key" || err != nil && !strings.Contains(err.Error(), tc.err) {
				t.Errorf("Get: got %v, want %q", err, tc.err)
			}
			if err == nil {
				if value, _, _ := node.ValueStr(); value != tc.value {
					t.Errorf("Get: got %q, want %q", value, tc.value)
				}
			}
			part, err := tc.tree.Slice([]string{tc.path})
			all, allErr := tc.tree.Slice([]string{"/", tc.path})
			if fmt.Sprint(allErr) != fmt.Sprint(err) {
				t.Errorf("Slice with /: got %v, want %v", allErr, err)
			}
			if allErr == nil {
				defer all.Close()
			}
			if err != nil {
				if !strings.Contains(err.Error(), tc.slice) {
					t.Errorf("Slice: got %v, want %s", err, tc.slice)
				}
				return
			}
			defer part.Close()
			if got := rootJSON(t, part); got != tc.slice {
				t.Errorf("Slice: got %s, want %s", got, tc.slice)
			}
		})
	}
}

// A request has only the input nodes of an operation and a reply only the output
// nodes (RFC 7950 section 6.4.1).
func TestOperationHasOneSide(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 leaf other {type string;}
 grouping g {leaf x {type string;} leaf num {type uint8;} leaf-list tag {type string;} container box {leaf y {type string;}}}
 grouping in {uses g; leaf in {type string; default i;} choice c {leaf i1 {type string;}}}
 grouping out {uses g; leaf out {type string; default o;} choice c {leaf o1 {type string;}}}
 rpc r {input {uses in;} output {uses out;}}
 container c {list l {key id; leaf id {type string;} action r {input {uses in;} output {uses out;}}}}
}`)
	all := func(tree *b.DataTree) string {
		out, err := tree.Serialize(b.FormatJSONIETF, b.SerializeFlags{Siblings: true, Shrink: true, WithDefaults: b.WithDefaultsAll})
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	const op = "/a:r"
	const action = "/a:c/l[id='1']/r"
	parse := func(typ b.OpType, path, doc string) *b.DataTree {
		doc = `{"a:r":` + doc + `}`
		if path == action {
			doc = `{"a:c":{"l":[{"id":"1","r":` + doc[len(`{"a:r":`):len(doc)-1] + `}]}}`
		}
		tree, err := ctx.ParseOp(b.FormatJSONIETF, typ, []byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tree.Close)
		return tree
	}
	code := func(err error) b.RuleCode {
		var detail *b.Error
		errors.As(err, &detail)
		if detail == nil || !strings.Contains(err.Error(), "RFC 7950 section 6.4.1") {
			t.Errorf("got %v", err)
			return ""
		}
		return detail.Code
	}
	value := "v"
	for _, reply := range []bool{false, true} {
		typ, otherTyp := b.OpTypeRPC, b.OpTypeReply
		if reply {
			typ, otherTyp = otherTyp, typ
		}
		for _, path := range []string{op, action} {
			for name, tree := range map[string]*b.DataTree{
				"leaf":      parse(typ, path, `{"x":"x"}`),
				"container": parse(typ, path, `{"box":{}}`),
				"choice":    parse(typ, path, map[bool]string{false: `{"i1":"1"}`, true: `{"o1":"1"}`}[reply]),
				"defaults":  parse(typ, path, `{}`),
			} {
				t.Run(fmt.Sprintf("reply %v, %s, %s", reply, path, name), func(t *testing.T) {
					if name == "defaults" {
						if err := tree.AddDefaults(b.ImplicitOpts{Output: reply}); err != nil {
							t.Fatal(err)
						}
					}
					before := all(tree)
					handle, err := tree.Get(path)
					if err != nil {
						t.Fatal(err)
					}
					// new nodes
					for _, add := range []string{"/x", "/tag", "/box", "/box/y", map[bool]string{false: "/o1", true: "/i1"}[reply]} {
						text := &value
						if add == "/box" {
							text = nil
						}
						for _, update := range []bool{false, true} {
							_, err := tree.NewPath(path+add, text, b.NewPathOpts{Output: !reply, Update: update})
							if got := code(err); got != b.RuleCodeDataPath {
								t.Errorf("NewPath %s: got %q", add, got)
							}
						}
					}
					// nodes of another tree
					other, blank := parse(otherTyp, path, `{"x":"x","box":{"y":"y"}}`), parse(otherTyp, path, `{}`)
					source := all(other)
					if got := code(tree.Merge(other, b.MergeOpts{})); got != b.RuleCodeValidate {
						t.Errorf("Merge: got %q", got)
					}
					diff, err := blank.Diff(other, b.DiffOpts{})
					if err != nil {
						t.Fatal(err)
					}
					defer diff.Close()
					if got := code(tree.DiffApply(diff)); got != b.RuleCodeDataPath {
						t.Errorf("DiffApply: got %q", got)
					}
					if got := all(tree); got != before || all(other) != source {
						t.Errorf("the tree changed: got %s, want %s", got, before)
					}
					if _, err := handle.Path(); err != nil {
						t.Errorf("the handle is stale: %v", err)
					}
					// the own side
					if _, err := tree.NewPath(path+"/tag", &value, b.NewPathOpts{Output: reply}); err != nil {
						t.Error(err)
					}
					if err := tree.Merge(parse(typ, path, `{"box":{"y":"y"}}`), b.MergeOpts{}); err != nil {
						t.Error(err)
					}
					if !tree.Exists(path+"/box/y") || len(selectNodes(t, tree, "//a:tag")) != 1 {
						t.Errorf("got %s", all(tree))
					}
				})
			}
		}
	}
	// a diff can lead from a request to its reply
	request, reply := parse(b.OpTypeRPC, op, `{"x":"x","in":"1"}`), parse(b.OpTypeReply, op, `{"x":"y","out":"2"}`)
	diff, err := request.Diff(reply, b.DiffOpts{})
	if err != nil {
		t.Fatal(err)
	}
	defer diff.Close()
	if err := request.DiffApply(diff); err != nil {
		t.Fatal(err)
	}
	if got := all(request); got != all(reply) {
		t.Errorf("got %s, want %s", got, all(reply))
	}
	// a node with an invalid value has no schema node, but the path has a side
	if _, err := reply.NewPath("/a:r/num", &value, b.NewPathOpts{Opaque: true}); code(err) != b.RuleCodeDataPath {
		t.Errorf("opaque node: got %v", err)
	}
	if _, err := reply.NewPath("/a:r/num", &value, b.NewPathOpts{Opaque: true, Output: true}); err != nil {
		t.Error(err)
	}
	if _, err := reply.NewPath("/a:r/box/y", &value, b.NewPathOpts{Output: true}); err != nil {
		t.Errorf("beside an opaque node: %v", err)
	}
	if err := reply.Merge(parse(b.OpTypeReply, op, `{"tag":["t"]}`), b.MergeOpts{}); err != nil || !reply.Exists("/a:r/tag[1]") {
		t.Errorf("merge beside an opaque node: %v", err)
	}
}

// The defaults of the input belong to a request and those of the output to a reply
// (RFC 7950 sections 7.14.2 and 7.14.3).
func TestAddDefaultsOfOperation(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 grouping g {leaf x {type string;}}
 grouping in {uses g; leaf in {type string; default i;}}
 grouping out {uses g; leaf out {type string; default o;}}
 rpc r {input {uses in;} output {uses out;}}
 list l {key id; leaf id {type string;} leaf d {type string; default d;}
  action r {input {uses in;} output {uses out;}}}
}`)
	for _, tc := range []struct {
		name string
		op   b.OpType
		doc  string
		opts b.ImplicitOpts
		want string // the nodes with defaults
	}{
		{"request", b.OpTypeRPC, `{"a:r":{"x":"x"}}`, b.ImplicitOpts{}, "i"},
		{"request with Output", b.OpTypeRPC, `{"a:r":{"x":"x"}}`, b.ImplicitOpts{Output: true}, "i"},
		{"reply", b.OpTypeReply, `{"a:r":{"x":"x"}}`, b.ImplicitOpts{}, "o"},
		{"reply with Output", b.OpTypeReply, `{"a:r":{"x":"x"}}`, b.ImplicitOpts{Output: true}, "o"},
		{"no nodes", b.OpTypeReply, `{"a:r":{}}`, b.ImplicitOpts{}, "i"},
		{"no nodes with Output", b.OpTypeReply, `{"a:r":{}}`, b.ImplicitOpts{Output: true}, "o"},
		{"action", b.OpTypeRPC, `{"a:l":[{"id":"1","r":{"x":"x"}}]}`, b.ImplicitOpts{Output: true}, "d i"},
		{"reply of an action", b.OpTypeReply, `{"a:l":[{"id":"1","r":{"x":"x"}}]}`, b.ImplicitOpts{}, "d o"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree, err := ctx.ParseOp(b.FormatJSONIETF, tc.op, []byte(tc.doc))
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Close()
			for range 2 { // the defaults do not change the side
				if err := tree.AddDefaults(tc.opts); err != nil {
					t.Fatal(err)
				}
			}
			if got := strings.Join(nodeValues(t, selectNodes(t, tree, "//a:d | //a:in | //a:out")), " "); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// Each operation in a tree has its own side.
func TestAddDefaultsOfActions(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 list l {key id; leaf id {type string;}
  action r {
   input {leaf arg {type string;} leaf in {type string; default i;}}
   output {leaf res {type string;} choice c {default d; leaf d {type string; default o;}}}
  }}
}`)
	value := "v"
	for _, tc := range []struct {
		output bool
		want   string
	}{{false, "i o i"}, {true, "i o o"}} {
		tree := ctx.NewData()
		t.Cleanup(tree.Close)
		for _, node := range []struct {
			path   string
			value  *string
			output bool
		}{{"/a:l[id='1']/r/arg", &value, false}, {"/a:l[id='2']/r/res", &value, true}, {"/a:l[id='3']/r", nil, false}} {
			if _, err := tree.NewPath(node.path, node.value, b.NewPathOpts{Output: node.output}); err != nil {
				t.Fatal(err)
			}
		}
		if err := tree.AddDefaults(b.ImplicitOpts{Output: tc.output}); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(nodeValues(t, selectNodes(t, tree, "//a:in | //a:d")), " "); got != tc.want {
			t.Errorf("Output %v: got %q, want %q", tc.output, got, tc.want)
		}
	}
}

// AddDefaults also removes defaults that are not in use any more, so the result
// is that of the same data without defaults (RFC 7950 sections 7.6.1, 7.7.2 and
// 7.9.3).
func TestAddDefaultsAfterChange(t *testing.T) {
	const group = `
  leaf mode {type string; default off;}
  leaf old {when "../mode='off'"; type string; default O;}
  leaf next {when "../mode='on' and not(../old)"; type string; default N;}
  container box {when "../mode='off'"; leaf in {type string; default I;}}
  leaf-list tag {type string; ordered-by user; default A; default B;}
  choice h {
   default a;
   case a {leaf ca {type string; default a;} choice j {default p; case p {leaf jp {type string; default p;}} case q {leaf jq {type string;}}}}
   case b {
    leaf start {type string;}
    leaf cb {type string; default b;}
    choice i {default x; case x {leaf ix {type string; default x;}} case y {leaf iy {type string;} leaf iz {type string; default z;}}}
   }
   case d {container args {leaf v {type string;} leaf w {type string; default w;}}}
  }
  leaf num {type uint8; default 1;}`
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 grouping g {`+group+`}
 container c {uses g;}
 list l {key id; leaf id {type string;} uses g; action r {input {uses g;} output {uses g;}}}
 rpc r {input {uses g;} output {uses g;}}
}`)
	top := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;`+strings.ReplaceAll(group, "../", "/a:")+`}`)
	type step struct{ path, value string } // without a value, the node is removed
	for name, tc := range map[string]struct {
		steps []step
		want  string
	}{
		"nothing":            {nil, "off O I A B a p 1"},
		"condition":          {[]step{{"mode", "on"}}, "on N A B a p 1"},
		"condition and back": {[]step{{"mode", "on"}, {"mode", "off"}}, "off O I A B a p 1"},
		"leaf-list":          {[]step{{"tag", "C"}}, "off O I C a p 1"},
		"leaf-list and back": {[]step{{"tag", "C"}, {"tag[.='C']", ""}}, "off O I A B a p 1"},
		"same leaf-list":     {[]step{{"tag", "B"}}, "off O I B a p 1"},
		"default removed":    {[]step{{"tag", ""}}, "off O I A B a p 1"},
		"case":               {[]step{{"start", "s"}}, "off O I A B s b x 1"},
		"case and back":      {[]step{{"start", "s"}, {"start", ""}}, "off O I A B a p 1"},
		"inner case":         {[]step{{"iy", "y"}}, "off O I A B b y z 1"},
		"both cases":         {[]step{{"start", "s"}, {"iy", "y"}, {"iy", ""}}, "off O I A B s b x 1"},
		"container of case":  {[]step{{"args/v", "v"}}, "off O I A B v w 1"},
		"container and back": {[]step{{"args/v", "v"}, {"args/v", ""}}, "off O I A B a p 1"},
		"default as value":   {[]step{{"ca", "a"}, {"mode", "off"}}, "off O I A B a p 1"},
		"several":            {[]step{{"tag", "C"}, {"iy", "y"}, {"mode", "on"}}, "on N C b y z 1"},
	} {
		for _, place := range []struct {
			ctx                 *b.Context
			parent, doc, prefix string
			op                  b.OpType
			output              bool
		}{
			{ctx, "/a:c", `{"a:c":{}}`, "/", 0, false},
			{ctx, "/a:l[id='1']", `{"a:l":[{"id":"1"}]}`, "/", 0, false},
			{ctx, "/a:r", `{"a:r":{}}`, "/", b.OpTypeRPC, false},
			{ctx, "/a:r", `{"a:r":{}}`, "/", b.OpTypeReply, true},
			{ctx, "/a:l[id='1']/r", `{"a:l":[{"id":"1","r":{}}]}`, "/", b.OpTypeReply, true},
			{top, "", `{"a:num":1}`, "/a:", 0, false},
		} {
			t.Run(fmt.Sprintf("%s, %s, output %v", name, place.parent, place.output), func(t *testing.T) {
				var tree *b.DataTree
				if strings.HasSuffix(place.parent, "r") {
					var err error
					tree, err = place.ctx.ParseOp(b.FormatJSONIETF, place.op, []byte(place.doc))
					if err != nil {
						t.Fatal(err)
					}
					defer tree.Close()
				} else {
					tree = rootTree(t, place.ctx, place.doc)
				}
				values := func() string {
					if place.parent == "" {
						return strings.Join(nodeValues(t, selectNodes(t, tree, "/a:*[not(*)] | /a:*/a:*")), " ")
					}
					parent := strings.NewReplacer("/r", "/a:r", "id=", "a:id=").Replace(place.parent)
					return strings.Join(nodeValues(t, selectNodes(t, tree, parent+"/a:*[not(*) and local-name() != 'id' and local-name() != 'r'] | "+
						parent+"/a:box/a:* | "+parent+"/a:args/a:*")), " ")
				}
				add := func() {
					t.Helper()
					if err := tree.AddDefaults(b.ImplicitOpts{Output: place.output}); err != nil {
						t.Fatal(err)
					}
				}
				add()
				for _, step := range tc.steps {
					path := place.parent + place.prefix + step.path
					if step.path == "tag" && step.value == "" { // the first default
						path += "[1]"
						if place.op == 0 {
							path = place.parent + place.prefix + "tag[.='A']"
						}
					}
					if step.value == "" {
						if err := tree.RemovePath(path); err != nil {
							t.Fatal(err)
						}
					} else if _, err := tree.NewPath(path, &step.value, b.NewPathOpts{Output: place.output, Update: true}); err != nil {
						t.Fatal(err)
					}
				}
				for range 2 {
					add()
					if got := values(); got != tc.want {
						t.Errorf("got %q, want %q", got, tc.want)
					}
				}
			})
		}
	}
}

// Defaults can also come from another tree.
func TestAddDefaultsAfterMergeOrDiff(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 container c {leaf mode {type string;} leaf old {when "not(../mode)"; type string; default O;} leaf next {when "../mode"; type string; default N;}}
}`)
	source, on := rootTree(t, ctx, `{"a:c":{}}`), "on"
	if err := source.AddDefaults(b.ImplicitOpts{}); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*b.DataTree) error{
		"merge": func(tree *b.DataTree) error { return tree.Merge(source, b.MergeOpts{}) },
		"diff": func(tree *b.DataTree) error {
			diff, err := tree.Diff(source, b.DiffOpts{Defaults: true})
			if err != nil {
				return err
			}
			defer diff.Close()
			return tree.DiffApply(diff)
		},
	} {
		tree := rootTree(t, ctx, `{"a:c":{}}`)
		if err := change(tree); err != nil {
			t.Fatal(err)
		}
		if got := nodeValues(t, selectNodes(t, tree, "/a:c/a:*")); !slices.Equal(got, []string{"O"}) {
			t.Fatalf("%s: got %q", name, got)
		}
		if _, err := tree.NewPath("/a:c/mode", &on, b.NewPathOpts{}); err != nil {
			t.Fatal(err)
		}
		if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if got := nodeValues(t, selectNodes(t, tree, "/a:c/a:*")); !slices.Equal(got, []string{"on", "N"}) {
			t.Errorf("%s: got %q", name, got)
		}
	}
}

// A node with an invalid value has no schema node, but the leaf has a value, so
// it gets no default. JSON would have the name twice (RFC 7951 section 7).
func TestAddDefaultsWithInvalidValue(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 leaf top {type uint8; default 1;}
 container c {leaf num {type uint8; default 1;} leaf-list nums {type uint8; default 1;} leaf other {type uint8; default 1;}
  container box {leaf in {type uint8; default 1;}}}
}`)
	tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Opaque: true, ParseOnly: true}, []byte(`{"a:c":{"box":5}}`))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	bad := "bad"
	for _, path := range []string{"/a:top", "/a:c/num", "/a:c/nums"} {
		if _, err := tree.NewPath(path, &bad, b.NewPathOpts{Opaque: true}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
		t.Fatal(err)
	}
	part, err := tree.Slice([]string{"/a:c"})
	if err != nil {
		t.Fatal(err)
	}
	defer part.Close()
	out, err := part.Serialize(b.FormatJSONIETF, b.SerializeFlags{Siblings: true, Shrink: true, WithDefaults: b.WithDefaultsAll})
	if want := `{"a:c":{"other":1,"box":5,"num":"bad","nums":["bad"]}}`; err != nil || string(out) != want {
		t.Errorf("got %s, %v, want %s", out, err, want)
	}
	out, err = tree.Serialize(b.FormatJSONIETF, b.SerializeFlags{Siblings: true, Shrink: true, WithDefaults: b.WithDefaultsAll})
	if err != nil || strings.Count(string(out), `"a:top"`) != 1 {
		t.Errorf("top level: got %s, %v", out, err)
	}
}

// An entry with the value of a default is a given one, as for a leaf.
func TestNewPathWithDefaultEntry(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 container c {leaf-list tag {type string; ordered-by user; default A; default B;} leaf-list num {type uint8; default 1; default 2;}}
}`)
	for _, update := range []bool{false, true} {
		tree := ctx.NewData()
		t.Cleanup(tree.Close)
		if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
			t.Fatal(err)
		}
		for path, value := range map[string]string{"/a:c/tag": "B", "/a:c/num": "2"} {
			if _, err := tree.NewPath(path, &value, b.NewPathOpts{Update: update}); err != nil {
				t.Fatal(err)
			}
		}
		part, err := tree.Slice([]string{"/a:c"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(part.Close)
		if got, want := rootJSON(t, part), `{"a:c":{"tag":["B"],"num":[2]}}`; got != want {
			t.Errorf("Update %v: got %s, want %s", update, got, want)
		}
	}
}

// The engine writes its errors to the standard error output.
func TestSuccessfulLookupIsQuiet(t *testing.T) {
	const child = "CAMBIUM_TEST_QUIET_LOOKUP"
	if os.Getenv(child) == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$")
		cmd.Env = append(os.Environ(), child+"=1")
		out, err := cmd.CombinedOutput()
		if err != nil || strings.Contains(string(out), "libyang[") {
			t.Errorf("got %v and the output:\n%s", err, out)
		}
		return
	}
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 rpc r {input {leaf in {type string;} leaf x {type string;}} output {leaf out {type string;} leaf x {type string;}}}
}`)
	for path, op := range map[string]b.OpType{"/a:r/in": b.OpTypeRPC, "/a:r/out": b.OpTypeReply} {
		tree, err := ctx.ParseOp(b.FormatJSONIETF, op, []byte(`{"a:r":{"x":"x"}}`))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tree.Close)
		if _, err := tree.Get("/a:r/x"); err != nil {
			t.Error(err)
		}
		if tree.Exists(path) {
			t.Errorf("%s exists", path)
		}
		part, err := tree.Slice([]string{path, "/a:r/x"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(part.Close)
	}
	reply, err := ctx.ParseOp(b.FormatJSONIETF, b.OpTypeReply, []byte(`{"a:r":{"out":"o"}}`))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(reply.Close)
	node, err := reply.Get("/a:r/a:out")
	if err != nil {
		t.Fatal(err)
	}
	if path, err := node.Path(); err != nil || path != "/a:r/out" {
		t.Errorf("got the path %s, %v", path, err)
	}
	// without data of the operation, the path can belong to both sides
	part, err := ctx.NewData().Slice([]string{"/a:r/in", "/a:r/out"})
	if err != nil {
		t.Fatal(err)
	}
	part.Close()
}

func TestPathOfHandleIsCanonical(t *testing.T) {
	ctx := constraintContext(t, "a", rootModule)
	tree := rootTree(t, ctx, `{"a:sys":[{"k":1}],"a:c":{"row":[{"k":"a"}]}}`)
	for path, want := range map[string]string{
		"/a:sys[k='+01']":       "/a:sys[k='1']",
		"/a:sys[k='01']/k":      "/a:sys[k='1']/k",
		"/a:sys[ k = \"1\" ]":   "/a:sys[k='1']",
		"/a:c/a:row[k=\"a\"]/k": "/a:c/row[k='a']/k",
		"/a:c/row[a:k='a']/a:k": "/a:c/row[k='a']/k",
	} {
		node, err := tree.Get(path)
		if err != nil {
			t.Errorf("%s: %v", path, err)
			continue
		}
		if got, err := node.Path(); err != nil || got != want {
			t.Errorf("%s: got %s, %v, want %s", path, got, err, want)
		}
		node, _ = tree.TryGet(path)
		if got, err := node.Path(); err != nil || got != want {
			t.Errorf("TryGet %s: got %s, %v, want %s", path, got, err, want)
		}
	}
}

// The quoted strings in a path have no escapes (RFC 7950 section 14), so there is
// no canonical path if a key has both kinds of quotes.
func TestPathOfHandleWithQuotes(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {namespace "urn:a"; prefix a;
 container s {config false;
  list row {key k; leaf k {type string;} container in {leaf v {type string;}}}
  leaf-list tag {type string;}
 }}`)
	tree := rootTree(t, ctx, `{"a:s":{"row":[{"k":"x'y"},{"k":"x\"y"},{"k":"x'\"y","in":{"v":"v"}}],"tag":["x'\"y"]}}`)
	for path, want := range map[string]string{
		"/a:s/a:row[1]/a:k":      `/a:s/row[k="x'y"]/k`,
		"/a:s/a:row[2]/a:k":      `/a:s/row[k='x"y']/k`,
		"/a:s/a:row[3]/a:in/a:v": "/a:s/a:row[3]/a:in/a:v",
		"/a:s/a:row[3]":          "/a:s/a:row[3]",
		"/a:s/a:tag[1]":          "/a:s/tag[1]",
	} {
		node, err := tree.Get(path)
		if err != nil {
			t.Errorf("%s: %v", path, err)
			continue
		}
		got, err := node.Path()
		if err != nil || got != want {
			t.Errorf("%s: got %s, %v, want %s", path, got, err, want)
		}
		if !tree.Exists(got) {
			t.Errorf("%s does not find the node", got)
		}
	}
}
