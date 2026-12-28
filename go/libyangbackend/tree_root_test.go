// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"reflect"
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

// An opaque node can also come from another tree.
func TestAddDefaultsAfterMergeOfOpaqueNode(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 container c {leaf num {type uint8; default 1;} leaf-list nums {type uint8; default 1; default 2;} leaf last {type uint8; default 1;}}
}`)
	tree := rootTree(t, ctx, `{"a:c":{}}`)
	if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
		t.Fatal(err)
	}
	source, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Opaque: true, ParseOnly: true}, []byte(`{"a:c":{"num":"bad","nums":["bad"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	if err := tree.Merge(source, b.MergeOpts{}); err != nil {
		t.Fatal(err)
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
	if want := `{"a:c":{"last":1,"num":"bad","nums":["bad"]}}`; err != nil || string(out) != want {
		t.Errorf("got %s, %v, want %s", out, err, want)
	}
}

// Only an invalid value makes an opaque node.
func TestOpaqueNodeNeedsInvalidValue(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a; identity base; identity red {base base;}
 container c {leaf num {type uint8;} leaf flag {type empty;} leaf color {type identityref {base base;}} leaf text {type string;}
  leaf-list nums {type uint8;} leaf-list state {config false; type uint8;}}
}`)
	for value, want := range map[string]string{
		"5":     `{"a:c":{"num":5,"text":"5","nums":[5],"state":[5],"flag":"5","color":"5"}}`,
		"a:red": `{"a:c":{"color":"red","text":"a:red","num":"a:red","flag":"a:red","nums":["a:red"],"state":["a:red"]}}`,
		"":      `{"a:c":{"flag":[null],"text":"","num":"","color":"","nums":[""],"state":[""]}}`,
	} {
		tree := ctx.NewData()
		t.Cleanup(tree.Close)
		for _, leaf := range []string{"num", "flag", "color", "text", "nums", "state"} {
			if _, err := tree.NewPath("/a:c/"+leaf, &value, b.NewPathOpts{Opaque: true}); err != nil {
				t.Fatal(err)
			}
		}
		if got := rootJSON(t, tree); got != want {
			t.Errorf("%q: got %s, want %s", value, got, want)
		}
	}
}

// Defaults do not prevent an opaque node, because they are no data. It replaces
// them at once.
func TestOpaqueNodeReplacesDefaults(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 leaf top {type uint8; default 1;} leaf-list tops {type uint8; default 1; default 2;}
 container c {presence "yes"; leaf num {type uint8; default 1;} leaf-list nums {type uint8; default 1; default 2;}
  leaf-list state {config false; type uint8; default 1;} leaf last {type uint8; default 1;}}
}`)
	bad, two := "bad", "2"
	for _, update := range []bool{false, true} {
		opts := b.NewPathOpts{Opaque: true, Update: update}
		tree := rootTree(t, ctx, `{"a:c":{}}`)
		if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{"/a:top", "/a:tops", "/a:c/num", "/a:c/nums", "/a:c/state"} {
			if _, err := tree.NewPath(path, &bad, opts); err != nil {
				t.Errorf("%s: %v", path, err)
			}
		}
		out, err := tree.Serialize(b.FormatJSONIETF, b.SerializeFlags{Siblings: true, Shrink: true, WithDefaults: b.WithDefaultsAll})
		out = bytes.Replace(out, []byte(`"ietf-yang-schema-mount:schema-mounts":{},`), nil, 1)
		if want := `{"a:c":{"last":1,"num":"bad","nums":["bad"],"state":["bad"]},"a:top":"bad","a:tops":["bad"]}`; err != nil || string(out) != want {
			t.Errorf("update %v: got %s, %v, want %s", update, out, err, want)
		}

		// Given entries stay, and no default becomes a given entry.
		tree = rootTree(t, ctx, `{"a:c":{"nums":[1],"state":[5]}}`)
		if _, err := tree.NewPath("/a:c/state", &bad, opts); err != nil {
			t.Fatal(err)
		}
		if got := nodeValues(t, selectNodes(t, tree, "/a:c/state[1]")); !slices.Equal(got, []string{"5"}) {
			t.Errorf("update %v: got %q", update, got)
		}
		tree = rootTree(t, ctx, `{"a:c":{"nums":[1]}}`)
		if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{"/a:tops", "/a:c/last"} { // a valid value is no opaque node
			if _, err := tree.NewPath(path, &two, opts); err != nil {
				t.Fatal(err)
			}
		}
		for _, path := range []string{"/a:tops", "/a:c/nums"} {
			if _, err := tree.NewPath(path, &bad, opts); (err == nil) != update {
				t.Errorf("%s, update %v: %v", path, update, err)
			}
		}
		// The output of explicit nodes has the defaults of state data.
		if got, want := rootJSON(t, tree), `{"a:tops":[2],"a:c":{"nums":[1],"state":[1],"last":2},"ietf-yang-schema-mount:schema-mounts":{}}`; got != want {
			t.Errorf("update %v: got %s, want %s", update, got, want)
		}
		if got := nodeValues(t, selectNodes(t, tree, "/a:c/last")); !slices.Equal(got, []string{"2"}) {
			t.Errorf("update %v: got %q", update, got)
		}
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
		for _, node := range selectNodes(t, tree, "/a:c") {
			if implicit, err := node.IsDefault(); err != nil || implicit {
				t.Errorf("Update %v: the container is still a default, %v", update, err)
			}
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

const noOperation b.OpType = -1

// operationTree parses ordinary data if op is noOperation.
func operationTree(t *testing.T, ctx *b.Context, op b.OpType, doc string) *b.DataTree {
	t.Helper()
	if op == noOperation {
		return rootTree(t, ctx, doc)
	}
	tree, err := ctx.ParseOp(b.FormatJSONIETF, op, []byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tree.Close)
	return tree
}

// Implicit nodes are no data. So an edit of a tree with defaults gives the same
// data as an edit of a tree without them, and AddDefaults and Validate then add
// the same defaults (RFC 7950 sections 7.6.1, 7.7.2 and 7.9.3).
func TestEditWithDefaults(t *testing.T) {
	const group = `
  leaf-list tag {type string; ordered-by user; default A; default B;}
  leaf-list num {type uint8; default 1; default 2;}
  choice h {default a; case a {leaf ca {type string; default a;}} case b {leaf cb {type string;} leaf cd {type string; default d;}}}`
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 grouping g {`+group+`}
 container c {presence "yes"; uses g;}
 rpc r {input {uses g;} output {uses g;}}
}`)
	newPath := func(path, value string) func(*b.DataTree, string, bool) error {
		return func(tree *b.DataTree, parent string, output bool) error {
			_, err := tree.NewPath(parent+path, &value, b.NewPathOpts{Output: output, Opaque: value == "bad"})
			return err
		}
	}
	// The entries of an operation have no unique values, so their path has a position.
	entry := func(tree *b.DataTree, path string) string {
		if tree.Exists("/a:r") {
			return strings.NewReplacer("[.='A']", "[1]", "[.='B']", "[2]", "[.='1']", "[1]", "[.='2']", "[1]").Replace(path)
		}
		return path
	}
	remove := func(path string) func(*b.DataTree, string, bool) error {
		return func(tree *b.DataTree, parent string, _ bool) error {
			return tree.RemovePath(parent + entry(tree, path))
		}
	}
	set := func(path, value string) func(*b.DataTree, string, bool) error {
		return func(tree *b.DataTree, parent string, _ bool) error {
			_, err := tree.SetValue(parent+entry(tree, path), value)
			return err
		}
	}
	type edits []func(*b.DataTree, string, bool) error
	for name, test := range map[string]struct {
		edits edits
		want  string
	}{
		"order of entries":     {edits{newPath("/tag", "C"), newPath("/tag", "B")}, `"tag":["C","B"],"num":[1,2],"ca":"a"`},
		"order of defaults":    {edits{newPath("/tag", "B"), newPath("/tag", "A")}, `"tag":["B","A"],"num":[1,2],"ca":"a"`},
		"last default":         {edits{newPath("/tag", "B")}, `"tag":["B"],"num":[1,2],"ca":"a"`},
		"first of sorted":      {edits{newPath("/num", "1")}, `"tag":["A","B"],"num":[1],"ca":"a"`},
		"other type":           {edits{newPath("/num", "2")}, `"tag":["A","B"],"num":[2],"ca":"a"`},
		"value in the path":    {edits{newPath("/tag[.='B']", "C")}, `"tag":["B"],"num":[1,2],"ca":"a"`},
		"set to the same":      {edits{set("/tag[.='B']", "B")}, `"tag":["B"],"num":[1,2],"ca":"a"`},
		"set to another":       {edits{set("/tag[.='B']", "C")}, `"tag":["C"],"num":[1,2],"ca":"a"`},
		"first default gone":   {edits{remove("/tag[.='A']")}, `"tag":["A","B"],"num":[1,2],"ca":"a"`},
		"last default gone":    {edits{remove("/tag[.='B']")}, `"tag":["A","B"],"num":[1,2],"ca":"a"`},
		"case and back":        {edits{newPath("/cb", "b"), remove("/cb")}, `"tag":["A","B"],"num":[1,2],"ca":"a"`},
		"all defaults removed": {edits{remove("/tag[.='B']"), remove("/tag[.='A']"), remove("/num[.='1']"), remove("/num[.='2']"), remove("/ca")}, `"tag":["A","B"],"num":[1,2],"ca":"a"`},
		"one default left":     {edits{remove("/tag[.='A']"), remove("/num[.='1']"), remove("/num[.='2']"), remove("/ca")}, `"tag":["A","B"],"num":[1,2],"ca":"a"`},
		"invalid entry":        {edits{newPath("/num", "bad")}, `"tag":["A","B"],"ca":"a","num":["bad"]`},
	} {
		for _, place := range []struct {
			parent, member string
			op             b.OpType
			output, final  bool
		}{
			{"/a:c", "a:c", noOperation, false, false},
			{"/a:c", "a:c", noOperation, false, true},
			{"/a:r", "a:r", b.OpTypeRPC, false, false},
			{"/a:r", "a:r", b.OpTypeReply, true, false},
		} {
			t.Run(fmt.Sprintf("%s, %s, output %v, validate %v", name, place.parent, place.output, place.final), func(t *testing.T) {
				tree := operationTree(t, ctx, place.op, `{"`+place.member+`":{}}`)
				if err := tree.AddDefaults(b.ImplicitOpts{Output: place.output}); err != nil {
					t.Fatal(err)
				}
				for _, edit := range test.edits {
					if err := edit(tree, place.parent, place.output); err != nil {
						t.Fatal(err)
					}
				}
				var err error
				if place.final {
					err = tree.Validate(b.ValidateMode{})
				} else { // the nodes tell the side, not the option
					err = tree.AddDefaults(b.ImplicitOpts{Output: place.output != (name != "all defaults removed" && place.op != noOperation)})
				}
				if err != nil && name != "invalid entry" {
					t.Fatal(err)
				}
				part, err := tree.Slice([]string{place.parent})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(part.Close)
				out, err := part.Serialize(b.FormatJSONIETF, b.SerializeFlags{Siblings: true, Shrink: true, WithDefaults: b.WithDefaultsAll})
				if want := `{"` + place.member + `":{` + test.want + `}}`; err != nil || string(out) != want {
					t.Errorf("got %s, %v, want %s", out, err, want)
				}
			})
		}
	}
}

// The side of an operation stays if AddDefaults replaces its last nodes.
func TestAddDefaultsKeepsSide(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 rpc r {input {leaf-list in {type string; default A; default B;}} output {leaf-list out {type string; default C; default D;}}}
}`)
	for op, name := range map[b.OpType]string{b.OpTypeRPC: "in", b.OpTypeReply: "out"} {
		tree := operationTree(t, ctx, op, `{"a:r":{}}`)
		if err := tree.AddDefaults(b.ImplicitOpts{Output: op == b.OpTypeReply}); err != nil {
			t.Fatal(err)
		}
		want := nodeValues(t, selectNodes(t, tree, "/a:r/a:*"))
		if err := tree.RemovePath("/a:r/" + name + "[1]"); err != nil {
			t.Fatal(err)
		}
		if err := tree.AddDefaults(b.ImplicitOpts{Output: op != b.OpTypeReply}); err != nil {
			t.Fatal(err)
		}
		if got := nodeValues(t, selectNodes(t, tree, "/a:r/a:"+name)); len(want) != 2 || !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", name, got, want)
		}
	}
}

// Validate checks the data without defaults that are not in use any more.
func TestValidateEditWithDefaults(t *testing.T) {
	for count, valid := range map[string]bool{"1": true, "2": false} {
		ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 leaf-list top {type string; ordered-by user; default A; default B;}
 container c {presence "yes"; must "count(tag) = `+count+` and count(/a:top) = `+count+`"; leaf-list tag {type string; ordered-by user; default A; default B;}}
}`)
		for name, edit := range map[string]func(*b.DataTree, string) error{
			"new path": func(tree *b.DataTree, path string) error {
				value := "B"
				_, err := tree.NewPath(path, &value, b.NewPathOpts{})
				return err
			},
			"set value": func(tree *b.DataTree, path string) error {
				_, err := tree.SetValue(path+"[.='B']", "B")
				return err
			},
		} {
			tree := rootTree(t, ctx, `{"a:c":{}}`)
			if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{"/a:top", "/a:c/tag"} {
				if err := edit(tree, path); err != nil {
					t.Fatal(err)
				}
			}
			if err := tree.Validate(b.ValidateMode{}); (err == nil) != valid {
				t.Errorf("%s, count %s: %v", name, count, err)
			}
			if got := nodeValues(t, selectNodes(t, tree, "/a:top | /a:c/tag")); !slices.Equal(got, []string{"B", "B"}) {
				t.Errorf("%s, count %s: got %q", name, count, got)
			}
		}
	}
}

// The defaults can be the only nodes of their container or of the tree.
func TestRenewOnlyDefaults(t *testing.T) {
	for module, order := range map[string][]string{ // before and behind the other modules
		"a": {"tag", "schema-mounts", "m1", "m2"},
		"z": {"schema-mounts", "m1", "m2", "tag"},
	} {
		ctx := constraintContext(t, "m", `module m {namespace "urn:m"; prefix m; container m1 {} container m2 {}}`, module, `module `+module+` {yang-version 1.1; namespace "urn:`+module+`"; prefix `+module+`;
 leaf-list tag {type string; ordered-by user; default A; default B;}
 container c {presence "yes"; leaf-list tag {type string; ordered-by user; default A; default B;}}
}`)
		for name, renew := range map[string]func(*b.DataTree) error{
			"add defaults": func(tree *b.DataTree) error { return tree.AddDefaults(b.ImplicitOpts{}) },
			"validate":     func(tree *b.DataTree) error { return tree.Validate(b.ValidateMode{}) },
		} {
			for removed, left := range map[string]string{"A": "B", "B": "A"} {
				tag, inner := "/"+module+":tag", "/"+module+":c/tag"
				full := rootTree(t, ctx, `{"`+module+`:c":{}}`)
				if err := full.AddDefaults(b.ImplicitOpts{}); err != nil {
					t.Fatal(err)
				}
				for _, path := range []string{tag, inner} {
					if err := full.RemovePath(path + "[.='" + removed + "']"); err != nil {
						t.Fatal(err)
					}
				}
				only, err := full.Slice([]string{tag + "[.='" + left + "']"})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(only.Close)
				last := rootTree(t, ctx, `{"`+module+`:c":{}}`)
				if err := last.AddDefaults(b.ImplicitOpts{}); err != nil {
					t.Fatal(err)
				}
				for _, path := range []string{tag + "[.='" + removed + "']", "/" + module + ":c"} {
					if err := last.RemovePath(path); err != nil {
						t.Fatal(err)
					}
				}
				for tree, paths := range map[*b.DataTree][]string{full: {tag, inner}, only: {tag}, last: {tag}} {
					if err := renew(tree); err != nil {
						t.Fatal(err)
					}
					for _, path := range paths {
						if got := nodeValues(t, selectNodes(t, tree, path)); !slices.Equal(got, []string{"A", "B"}) {
							t.Errorf("%s, %s removed, %s: got %q", name, removed, path, got)
						}
					}
					var got []string
					for _, node := range selectNodes(t, tree, "/*") {
						if name, err := node.Name(); err != nil {
							t.Fatal(err)
						} else if name != "c" {
							got = append(got, name)
						}
					}
					if got = slices.Compact(got); !slices.Equal(got, order) {
						t.Errorf("%s, %s removed: got nodes %q, want %q", name, removed, got, order)
					}
				}
			}
		}
	}
}

// An empty container with an annotation selects no case (RFC 7950 section
// 7.5.1), but the annotation is data of the caller.
func TestDefaultsKeepAnnotations(t *testing.T) {
	const group = `
  leaf mode {type string;}
  choice h {default one; case one {leaf old {type string; default A;}} case two {container box {container in {leaf x {type string;}}}}}
  container when {when "../mode"; leaf y {type string;}}`
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;} md:annotation note {type string;}
 grouping g {`+group+`}
 container c {presence "yes"; uses g;}
 rpc r {input {uses g;} output {uses g;}}
 leaf-list tag {type string; ordered-by user;}
 container top {container in {leaf x {type string;}}}
}`)
	for _, note := range []string{`{"@":{"a:note":"m"},"in":{"x":"v"}}`, `{"in":{"@":{"a:note":"m"},"x":"v"}}`} {
		kept := strings.NewReplacer(`,"in":{"x":"v"}`, "", `,"x":"v"`, "").Replace(note)
		for _, op := range []b.OpType{noOperation, b.OpTypeRPC, b.OpTypeReply} {
			member, opts := "a:r", b.ImplicitOpts{Output: op == b.OpTypeReply}
			doc := func(member string) string {
				return `{"` + member + `":{"mode":"on","box":` + note + `,"when":{"@":{"a:note":"w"},"y":"v"}}}`
			}
			if op == noOperation {
				member = "a:c"
			}
			tree := operationTree(t, ctx, op, doc(member))
			if err := tree.AddDefaults(opts); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{"/box/in/x", "/when/y", "/mode"} {
				if err := tree.RemovePath("/" + member + path); err != nil {
					t.Fatal(err)
				}
			}
			for range 2 {
				if err := tree.AddDefaults(opts); err != nil {
					t.Fatal(err)
				}
				part, err := tree.Slice([]string{"/" + member})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(part.Close)
				out, err := part.Serialize(b.FormatJSONIETF, b.SerializeFlags{Siblings: true, Shrink: true, WithDefaults: b.WithDefaultsExplicit})
				if want := `{"` + member + `":{"box":` + kept + `,"when":{"@":{"a:note":"w"}}}}`; err != nil || string(out) != want {
					t.Errorf("got %s, %v, want %s", out, err, want)
				}
				if got := nodeValues(t, selectNodes(t, tree, "/"+member+"/a:old")); !slices.Equal(got, []string{"A"}) {
					t.Errorf("default case: got %q", got)
				}
			}
		}
	}
	// So the source of an insert has more than the entry.
	const from, to = `{"a:tag":["z"],"a:top":{"in":{"@":{"a:note":"m"}}}}`, `{"a:tag":["x","y"]}`
	for name, insert := range map[string]func(*b.UserOrderedList, *b.DataTree) error{
		"first":  func(l *b.UserOrderedList, e *b.DataTree) error { return l.InsertFirst(e) },
		"last":   func(l *b.UserOrderedList, e *b.DataTree) error { return l.InsertLast(e) },
		"before": func(l *b.UserOrderedList, e *b.DataTree) error { return l.InsertBefore(1, e) },
		"after":  func(l *b.UserOrderedList, e *b.DataTree) error { return l.InsertAfter(0, e) },
	} {
		tree, source := rootTree(t, ctx, to), rootTree(t, ctx, from)
		list, err := tree.UserOrderedListAt("/a:tag[.='x']")
		if err != nil {
			t.Fatal(err)
		}
		var refused *b.Error
		if err := insert(list, source); !errors.As(err, &refused) || refused.RuleCode() != b.RuleCodeOrderedList {
			t.Errorf("%s: got %v", name, err)
		}
		if got := rootJSON(t, tree); got != to {
			t.Errorf("%s: tree changed to %s", name, got)
		}
		if got := rootJSON(t, source); got != from {
			t.Errorf("%s: source changed to %s", name, got)
		}
	}
}

// NoState adds no defaults of state data, and does not remove any.
func TestAddDefaultsWithoutState(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 container c {leaf conf {type string; default C;} leaf state {config false; type string; default S;}}
}`)
	tree := rootTree(t, ctx, `{"a:c":{}}`)
	for _, step := range []struct {
		opts b.ImplicitOpts
		want []string
	}{{b.ImplicitOpts{NoState: true}, []string{"C"}}, {b.ImplicitOpts{}, []string{"C", "S"}}, {b.ImplicitOpts{NoState: true}, []string{"C", "S"}}} {
		if err := tree.AddDefaults(step.opts); err != nil {
			t.Fatal(err)
		}
		if got := nodeValues(t, selectNodes(t, tree, "/a:c/a:*")); !slices.Equal(got, step.want) {
			t.Errorf("%+v: got %q, want %q", step.opts, got, step.want)
		}
	}
}

// allJSON is the document with all defaults, without the container that each
// context has.
func allJSON(t *testing.T, tree *b.DataTree) string {
	t.Helper()
	out, err := tree.Serialize(b.FormatJSONIETF, b.SerializeFlags{Siblings: true, Shrink: true, WithDefaults: b.WithDefaultsAll})
	if err != nil {
		t.Fatal(err)
	}
	const mounts = `"ietf-yang-schema-mount:schema-mounts":{}`
	out = bytes.Replace(out, []byte(","+mounts), nil, 1)
	return string(bytes.Replace(out, []byte(mounts+","), nil, 1))
}

func wantCode(t *testing.T, name string, err error, code b.RuleCode) {
	t.Helper()
	var detail *b.Error
	if !errors.As(err, &detail) || detail.RuleCode() != code {
		t.Errorf("%s: got %v, want %v", name, err, code)
	}
}

// A default is no data, so the metadata of the merged node has nothing to give way to.
func TestMergeKeepsMetadata(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;} md:annotation note {type string;}
 container c {presence "yes"; leaf keep {type string;} container box {leaf x {type string;}} leaf n {type uint8; default 1;}}
}`)
	for _, tc := range []struct{ name, target, source, want string }{
		{"defaults", `"keep":"z"`, `"box":{"@":{"a:note":"m"},"x":"v"},"n":5,"@n":{"a:note":"k"}`, `"keep":"z","box":{"@":{"a:note":"m"},"x":"v"},"n":5,"@n":{"a:note":"k"}`},
		{"annotated in both", `"box":{"@":{"a:note":"t"}}`, `"box":{"@":{"a:note":"m"},"x":"v"}`, `"box":{"@":{"a:note":"t"},"x":"v"},"n":1`},
	} {
		for _, defaults := range []bool{false, true} {
			tree, source := rootTree(t, ctx, `{"a:c":{`+tc.target+`}}`), rootTree(t, ctx, `{"a:c":{`+tc.source+`}}`)
			if defaults {
				if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
					t.Fatal(err)
				}
			}
			if err := tree.Merge(source, b.MergeOpts{}); err != nil {
				t.Fatal(err)
			}
			if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
				t.Fatal(err)
			}
			if got, want := allJSON(t, tree), `{"a:c":{`+tc.want+`}}`; got != want {
				t.Errorf("%s, defaults %v: got %s, want %s", tc.name, defaults, got, want)
			}
		}
	}
}

// Validate finds an entry that an edit made the same as another one, also if the
// data was valid before.
func TestValidateFindsNewDuplicates(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 list row {key k; ordered-by user; leaf k {type string;} leaf v {type string;}} leaf-list tag {type string; ordered-by user;}
 list sorted {key "k l"; leaf k {type string;} leaf l {type string;}}
}`)
	valid := func(doc string) *b.DataTree {
		tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tree.Close)
		return tree
	}
	for _, tc := range []struct{ target, source, first, second string }{
		{`{"a:row":[{"k":"A"},{"k":"B","v":"old"}]}`, `{"a:row":[{"k":"B","v":"new"}]}`, "/a:row[k='A']", "/a:row[k='B']"},
		{`{"a:tag":["A","B"]}`, `{"a:tag":["B"]}`, "/a:tag[.='A']", "/a:tag[.='B']"},
	} {
		for name, insert := range map[string]func(*b.UserOrderedList, *b.DataTree) error{
			"first":  func(l *b.UserOrderedList, entry *b.DataTree) error { return l.InsertFirst(entry) },
			"last":   func(l *b.UserOrderedList, entry *b.DataTree) error { return l.InsertLast(entry) },
			"before": func(l *b.UserOrderedList, entry *b.DataTree) error { return l.InsertBefore(1, entry) },
			"after":  func(l *b.UserOrderedList, entry *b.DataTree) error { return l.InsertAfter(0, entry) },
		} {
			tree := valid(tc.target)
			entry, err := valid(tc.source).UnlinkPath(tc.second)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(entry.Close)
			list, err := tree.UserOrderedListAt(tc.first)
			if err != nil {
				t.Fatal(err)
			}
			if err = insert(list, entry); err != nil {
				t.Fatal(err)
			}
			wantCode(t, name+" "+tc.second, tree.Validate(b.ValidateMode{}), b.RuleCodeValidate)
		}
	}
	for _, tc := range []struct{ doc, path string }{
		{`{"a:row":[{"k":"A"},{"k":"B"}]}`, "/a:row[k='A']/k"},
		{`{"a:sorted":[{"k":"A","l":"x"},{"k":"B","l":"x"}]}`, "/a:sorted[k='A'][l='x']/k"},
		{`{"a:tag":["A","B"]}`, "/a:tag[.='A']"},
	} {
		tree := valid(tc.doc)
		if _, err := tree.SetValue(tc.path, "B"); err != nil {
			t.Fatal(err)
		}
		wantCode(t, "set "+tc.path, tree.Validate(b.ValidateMode{}), b.RuleCodeValidate)
	}
}

// Positions count the entries of the data, and defaults are none.
func TestNewPathPositionWithDefaults(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 grouping g {leaf-list t {type uint8; ordered-by user; default 1; default 2;}}
 rpc r {input {uses g;} output {uses g;}} container c {presence "yes"; config false; uses g;}
}`)
	seven, eight := "7", "8"
	for op, name := range map[b.OpType]string{noOperation: "a:c", b.OpTypeRPC: "a:r", b.OpTypeReply: "a:r"} {
		output := op == b.OpTypeReply
		for _, given := range []int{0, 1, 2} {
			for position := 1; position <= given+2; position++ {
				for _, update := range []bool{false, true} {
					var results [2]string
					for i := range results {
						tree := operationTree(t, ctx, op, `{"`+name+`":{}}`)
						if i == 1 {
							if err := tree.AddDefaults(b.ImplicitOpts{Output: output}); err != nil {
								t.Fatal(err)
							}
						}
						for range given {
							if _, err := tree.NewPath("/"+name+"/t", &seven, b.NewPathOpts{Output: output}); err != nil {
								t.Fatal(err)
							}
						}
						_, err := tree.NewPath(fmt.Sprintf("/%s/t[%d]", name, position), &eight, b.NewPathOpts{Output: output, Update: update})
						results[i] = fmt.Sprint(err != nil)
						if err == nil {
							results[i] += allJSON(t, tree)
						}
						if err := tree.AddDefaults(b.ImplicitOpts{Output: output}); err != nil {
							t.Fatal(err)
						}
						results[i] += allJSON(t, tree)
					}
					if results[0] != results[1] {
						t.Errorf("%s, %d given, position %d, update %v: got %s, want %s", name, given, position, update, results[1], results[0])
					}
				}
			}
		}
	}

	// The first given entry replaces the defaults, so all paths agree.
	tree := rootTree(t, ctx, `{"a:c":{}}`)
	if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := tree.NewPath("/a:c/t", &seven, b.NewPathOpts{}); err != nil {
		t.Fatal(err)
	}
	if got := nodeValues(t, selectNodes(t, tree, "/a:c/t")); !slices.Equal(got, []string{"7"}) {
		t.Errorf("got %q", got)
	}
}

// A default entry that SetValue changes is a given one, and the others are gone. So
// NewPath has the same result as in a tree without defaults.
func TestNewPathBesideDefaults(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 container c {presence "yes"; leaf-list tag {type string; ordered-by user; default A; default B;} leaf-list num {type uint8; default 1; default 2;}
  leaf-list t {config false; type uint8; ordered-by user; default 1; default 2;}}
}`)
	for _, tc := range []struct {
		name, given, set, to, path, value string
		opts                              b.NewPathOpts
	}{
		{"a default", `"tag":["C"]`, "tag[.='B']", "C", "tag[.='A']", "A", b.NewPathOpts{}},
		{"invalid value", `"num":[5]`, "num[.='1']", "5", "num", "bad", b.NewPathOpts{Opaque: true}},
		{"update with an invalid value", `"num":[5]`, "num[.='1']", "5", "num", "bad", b.NewPathOpts{Opaque: true, Update: true}},
		{"a default as an opaque node", `"num":[5]`, "num[.='1']", "5", "num", "2", b.NewPathOpts{Opaque: true}},
		{"position", `"t":[9]`, "t[2]", "9", "t[1]", "8", b.NewPathOpts{Update: true}},
		{"new position", `"t":[9]`, "t[2]", "9", "t[2]", "8", b.NewPathOpts{Update: true}},
		{"no such position", `"t":[9]`, "t[2]", "9", "t[3]", "8", b.NewPathOpts{Update: true}},
	} {
		beside := rootTree(t, ctx, `{"a:c":{}}`)
		if err := beside.AddDefaults(b.ImplicitOpts{}); err != nil {
			t.Fatal(err)
		}
		if _, err := beside.SetValue("/a:c/"+tc.set, tc.to); err != nil {
			t.Fatal(err)
		}
		var results []string
		for _, tree := range []*b.DataTree{beside, rootTree(t, ctx, `{"a:c":{`+tc.given+`}}`)} {
			_, err := tree.NewPath("/a:c/"+tc.path, &tc.value, tc.opts)
			if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
				t.Fatal(err)
			}
			results = append(results, fmt.Sprint(err != nil, allJSON(t, tree)))
		}
		if results[0] != results[1] {
			t.Errorf("%s: got %s, want %s", tc.name, results[0], results[1])
		}
	}
}

// A leaf has one value, valid or not.
func TestNewPathReplacesOpaqueLeaf(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 leaf top {type uint8;} container c {presence "yes"; leaf n {type uint8; default 1;} leaf-list l {config false; type uint8;}}
}`)
	bad, worse, two := "bad", "worse", "2"
	for path, format := range map[string]string{"/a:c/n": `{"a:c":{"n":%s}}`, "/a:top": `{"a:top":%s,"a:c":{"n":1}}`} {
		for _, defaults := range []bool{false, true} {
			tree := rootTree(t, ctx, `{"a:c":{}}`)
			if defaults {
				if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
					t.Fatal(err)
				}
			}
			opaque := b.NewPathOpts{Opaque: true}
			if _, err := tree.NewPath(path, &bad, opaque); err != nil {
				t.Fatal(err)
			}
			for _, value := range []*string{&two, &worse} { // the leaf exists
				before := allJSON(t, tree)
				_, err := tree.NewPath(path, value, opaque)
				wantCode(t, path+" without update", err, b.RuleCodeDataPath)
				if got := allJSON(t, tree); got != before {
					t.Errorf("%s: changed from %s to %s", path, before, got)
				}
			}
			opaque.Update = true
			for _, step := range []struct{ value, want string }{{worse, `"worse"`}, {two, "2"}} {
				if _, err := tree.NewPath(path, &step.value, opaque); err != nil {
					t.Fatal(err)
				}
				if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
					t.Fatal(err)
				}
				got, want := []byte(allJSON(t, tree)), fmt.Sprintf(format, step.want)
				if step.want != "2" && path == "/a:top" { // opaque nodes are last
					want = `{"a:c":{"n":1},"a:top":"worse"}`
				}
				if string(got) != want {
					t.Errorf("%s, defaults %v: got %s, want %s", path, defaults, got, want)
				}
			}
		}
	}

	// A leaf-list can have entries of both kinds.
	tree := rootTree(t, ctx, `{"a:c":{"l":[1]}}`)
	for _, value := range []*string{&bad, &worse, &two} {
		if _, err := tree.NewPath("/a:c/l", value, b.NewPathOpts{Opaque: true}); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := allJSON(t, tree), `{"a:c":{"l":[1,2],"l":["bad","worse"]}}`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// The name of an opaque node tells the side of an operation, if only one side has it.
func TestOpaqueNodeHasSide(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 rpc r {
  input {leaf both {type uint8;} choice ch {leaf i {type uint8;}} leaf req {type string; default R;}}
  output {leaf both {type uint8;} choice ch {leaf o {type uint8;}} leaf ans {type string; default A;}}}
}`)
	bad, two := "bad", "2"
	for _, tc := range []struct {
		op                      b.OpType
		own, other, dflt, wrong string
	}{{b.OpTypeRPC, "i", "o", `"req":"R"`, "ans"}, {b.OpTypeReply, "o", "i", `"ans":"A"`, "req"}} {
		output := tc.op == b.OpTypeReply
		tree := operationTree(t, ctx, tc.op, `{"a:r":{}}`)
		for _, name := range []string{"both", tc.own} {
			if _, err := tree.NewPath("/a:r/"+name, &bad, b.NewPathOpts{Opaque: true, Output: output}); err != nil {
				t.Fatal(err)
			}
		}
		before := allJSON(t, tree)
		_, err := tree.Slice([]string{"/a:r/" + tc.wrong})
		wantCode(t, "slice", err, b.RuleCodeDataPath)
		for _, value := range []*string{&bad, &two} {
			_, err = tree.NewPath("/a:r/"+tc.other, value, b.NewPathOpts{Opaque: true, Output: !output})
			wantCode(t, "new path", err, b.RuleCodeDataPath)
		}
		other := operationTree(t, ctx, b.OpTypeRPC+b.OpTypeReply-tc.op, `{"a:r":{"`+tc.other+`":2}}`)
		wantCode(t, "merge", tree.Merge(other, b.MergeOpts{}), b.RuleCodeValidate)
		if got := allJSON(t, tree); got != before {
			t.Errorf("changed from %s to %s", before, got)
		}
		if err = tree.AddDefaults(b.ImplicitOpts{Output: !output}); err != nil {
			t.Fatal(err)
		}
		if got, want := allJSON(t, tree), `{"a:r":{`+tc.dflt+`,"both":"bad","`+tc.own+`":"bad"}}`; got != want {
			t.Errorf("got %s, want %s", got, want)
		}

		// NewPath explicitly selects the side even when both sides share the node name and type.
		tree = operationTree(t, ctx, tc.op, `{"a:r":{}}`)
		if _, err = tree.NewPath("/a:r/both", &bad, b.NewPathOpts{Opaque: true, Output: output}); err != nil {
			t.Fatal(err)
		}
		_, err = tree.NewPath("/a:r/"+tc.other, &two, b.NewPathOpts{Output: !output})
		wantCode(t, "explicit opaque side", err, b.RuleCodeDataPath)
	}
}

// An empty container with an annotation stays, but it is no data. So it has no
// defaults if its case or its condition does not permit it.
func TestDefaultsOfAnnotatedContainer(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;} md:annotation note {type string;}
 grouping box {container box {leaf x {type string;} leaf d {type string; default D;} container in {leaf e {type string; default E;}}}}
 grouping g {
  container one {presence "yes"; choice ch {default first; case first {leaf old {type string; default A;}} case second {uses box;}}}
  container two {presence "yes"; leaf on {type string;} uses box {when "on";} leaf next {when "not(../box/d)"; type string; default N;}}
  container three {presence "yes"; choice ch {default second; case first {leaf old {type string; default A;}} case second {uses box;}}}}
 container c {presence "yes"; uses g;} rpc r {input {uses g;} output {uses g;}}
}`)
	const note, all = `"@":{"a:note":"m"}`, `"d":"D","in":{"e":"E"}`
	for op, root := range map[b.OpType]string{noOperation: "a:c", b.OpTypeRPC: "a:r", b.OpTypeReply: "a:r"} {
		for _, tc := range []struct{ name, doc, edited, remove, want string }{
			{"one", `"box":{` + note + `}`, `"box":{` + note + `,"x":"X"}`, "box/x", `"old":"A","box":{` + note + `}`},
			{"one", `"box":{"in":{` + note + `}}`, `"box":{"x":"X","in":{` + note + `}}`, "box/x", `"old":"A","box":{"in":{` + note + `}}`},
			{"two", `"box":{` + note + `}`, `"on":"y","box":{` + note + `}`, "on", `"box":{` + note + `},"next":"N"`},
			{"two", `"on":"y","box":{` + note + `}`, `"on":"y","box":{` + note + `,"x":"X"}`, "box/x", `"on":"y","box":{` + note + `,` + all + `}`},
			{"three", `"box":{` + note + `}`, `"box":{` + note + `,"x":"X"}`, "box/x", `"box":{` + note + `,` + all + `}`},
		} {
			opts := b.ImplicitOpts{Output: op == b.OpTypeReply}
			want := `"` + tc.name + `":{` + tc.want + `}`
			for _, edited := range []bool{false, true} {
				doc := tc.doc
				if edited {
					doc = tc.edited
				}
				tree := operationTree(t, ctx, op, `{"`+root+`":{"`+tc.name+`":{`+doc+`}}}`)
				if edited {
					if err := tree.AddDefaults(opts); err != nil {
						t.Fatal(err)
					}
					if err := tree.RemovePath("/" + root + "/" + tc.name + "/" + tc.remove); err != nil {
						t.Fatal(err)
					}
				}
				for range 2 {
					if err := tree.AddDefaults(opts); err != nil {
						t.Fatal(err)
					}
					if got := allJSON(t, tree); got != `{"`+root+`":{`+want+`}}` {
						t.Errorf("%s, edited %v: got %s, want %s", doc, edited, got, want)
					}
				}
			}
		}
	}
}

// With NoState, AddDefaults leaves the defaults of state data alone.
func TestNoStateKeepsStateDefaults(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 container c {presence "yes"; leaf-list t {config false; type string; default A; default B;} leaf-list u {type string; ordered-by user; default A; default B;}}
}`)
	tree := rootTree(t, ctx, `{"a:c":{}}`)
	if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/a:c/t[1]", "/a:c/u[.='A']"} {
		if err := tree.RemovePath(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := tree.AddDefaults(b.ImplicitOpts{NoState: true}); err != nil {
		t.Fatal(err)
	}
	if got, want := allJSON(t, tree), `{"a:c":{"t":["B"],"u":["A","B"]}}`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// Defaults apply once each, in the order of the schema.
func TestDefaultsHaveSchemaOrder(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 identity base; identity one {base base;} identity two {base base;}
 container c {presence "yes"; leaf-list tag {type string; ordered-by user; default A; default B; default C;}
  leaf-list id {type identityref {base base;} ordered-by user; default a:two; default a:one;}}
}`)
	insert := func(list *b.UserOrderedList, path string, last bool) error {
		source := rootTree(t, ctx, `{"a:c":{}}`)
		if err := source.AddDefaults(b.ImplicitOpts{}); err != nil {
			return err
		}
		entry, err := source.UnlinkPath(path)
		if err != nil {
			return err
		}
		if last {
			return list.InsertLast(entry)
		}
		return list.InsertFirst(entry)
	}
	const want = `{"a:c":{"tag":["A","B","C"],"id":["two","one"]}}`
	for name, edit := range map[string]func(tag, id *b.UserOrderedList) error{
		"none":         func(_, _ *b.UserOrderedList) error { return nil },
		"move":         func(tag, _ *b.UserOrderedList) error { return tag.MoveBefore(2, 1) },
		"move other":   func(_, id *b.UserOrderedList) error { return id.MoveAfter(0, 1) },
		"insert first": func(tag, _ *b.UserOrderedList) error { return insert(tag, "/a:c/tag[.='B']", false) },
		"insert last":  func(tag, _ *b.UserOrderedList) error { return insert(tag, "/a:c/tag[.='B']", true) },
	} {
		for _, validate := range []bool{false, true} {
			tree := rootTree(t, ctx, `{"a:c":{}}`)
			if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
				t.Fatal(err)
			}
			tag, err := tree.UserOrderedListAt("/a:c/tag[.='A']")
			if err != nil {
				t.Fatal(err)
			}
			id, err := tree.UserOrderedListAt("/a:c/id[.='two']")
			if err != nil {
				t.Fatal(err)
			}
			if err = edit(tag, id); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if validate {
				err = tree.Validate(b.ValidateMode{})
			} else {
				err = tree.AddDefaults(b.ImplicitOpts{})
			}
			if got := allJSON(t, tree); err != nil || got != want {
				t.Errorf("%s, validate %v: got %s, %v, want %s", name, validate, got, err, want)
			}
		}
	}
}

// An opaque node is in the case of the node that it names.
func TestOpaqueNodeSelectsCase(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;} md:annotation note {type string;}
 container c {presence "yes"; leaf other {type uint8;} choice ch {default first;
  case first {leaf old {type string; default O;}}
  case second {leaf n {type uint8;} leaf hit {type string; default H;} container box {leaf d {type string; default D;}}
   choice in {default x; case x {leaf x {type string; default X;}} case y {leaf y {type uint8;} leaf z {type string; default Z;}}}}}}
}`)
	bad := "bad"
	for _, tc := range []struct{ name, want string }{
		{"n", `"hit":"H","box":{"@":{"a:note":"m"},"d":"D"},"x":"X","n":"bad","other":"bad"`},
		{"y", `"hit":"H","box":{"@":{"a:note":"m"},"d":"D"},"z":"Z","y":"bad","other":"bad"`},
	} {
		for _, defaults := range []bool{false, true} {
			tree := rootTree(t, ctx, `{"a:c":{"box":{"@":{"a:note":"m"}}}}`)
			if defaults {
				if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range []string{tc.name, "other"} {
				if _, err := tree.NewPath("/a:c/"+name, &bad, b.NewPathOpts{Opaque: true}); err != nil {
					t.Fatal(err)
				}
			}
			for range 2 {
				if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
					t.Fatal(err)
				}
				if got, want := allJSON(t, tree), `{"a:c":{`+tc.want+`}}`; got != want {
					t.Errorf("%s, defaults %v: got %s, want %s", tc.name, defaults, got, want)
				}
			}
		}
	}
}

// Validate removes a node if its condition was true in the last validation, and reports
// it otherwise. AddDefaults validates nothing, so it changes neither.
func TestDefaultsKeepConditionState(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;} md:annotation note {type string;}
 container c {presence "yes"; leaf on {type string;} container box {when "../on"; leaf x {type string;} leaf d {type string; default D;}}}
}`)
	for _, validated := range []bool{false, true} {
		for _, defaults := range []string{"", "before", "after", "both"} {
			tree := rootTree(t, ctx, `{"a:c":{"on":"y","box":{"@":{"a:note":"m"}}}}`)
			add := func(place string) {
				if defaults == place || defaults == "both" {
					if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
						t.Fatal(err)
					}
				}
			}
			if validated {
				if err := tree.Validate(b.ValidateMode{}); err != nil {
					t.Fatal(err)
				}
			}
			add("before")
			if err := tree.RemovePath("/a:c/on"); err != nil {
				t.Fatal(err)
			}
			add("after")
			err := tree.Validate(b.ValidateMode{})
			if !validated {
				wantCode(t, "defaults "+defaults, err, b.RuleCodeValidate)
			} else if got := allJSON(t, tree); err != nil || got != `{"a:c":{}}` {
				t.Errorf("defaults %s: got %s, %v", defaults, got, err)
			}
		}
	}
}

// A default that becomes given data is new data, which no validation has accepted. So a
// false condition is an error, as for a tree without defaults (RFC 7950 section 8.3.1).
func TestValidateReportsNewDataBesideFalseCondition(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 container c {presence "yes"; leaf on {type string;} container box {when "../on"; container in {leaf x {type string;}}}
  leaf l {when "../on"; type string; default D;} leaf-list t {when "../on"; type string; default D; default E; ordered-by user;}}
}`)
	given := func(tree *b.DataTree) (values []string) {
		for _, node := range selectNodes(t, tree, "/a:c/a:l | /a:c/a:t | /a:c/a:box/a:in/a:x") {
			if implicit, err := node.IsDefault(); err != nil {
				t.Fatal(err)
			} else if !implicit {
				values = append(values, nodeValues(t, []b.NodeRef{node})...)
			}
		}
		return values
	}
	path := func(path, value string) func(*b.DataTree) error {
		return func(tree *b.DataTree) error {
			_, err := tree.NewPath("/a:c/"+path, &value, b.NewPathOpts{Update: true})
			return err
		}
	}
	for name, edit := range map[string]func(*b.DataTree) error{
		"container":              path("box/in/x", "v"),
		"leaf":                   path("l", "v"),
		"leaf with its default":  path("l", "D"),
		"new entry":              path("t", "v"),
		"entry with the default": path("t", "D"),
		"merged container and a leaf": func(tree *b.DataTree) error {
			return tree.Merge(rootTree(t, ctx, `{"a:c":{"l":"v","box":{"in":{"x":"v"}}}}`), b.MergeOpts{})
		},
	} {
		for _, defaults := range []bool{false, true} {
			tree := rootTree(t, ctx, `{"a:c":{"on":"y"}}`)
			if defaults {
				if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
					t.Fatal(err)
				}
			}
			if err := edit(tree); err != nil {
				t.Fatal(err)
			}
			if err := tree.RemovePath("/a:c/on"); err != nil {
				t.Fatal(err)
			}
			want := given(tree)
			wantCode(t, fmt.Sprintf("%s, defaults %v", name, defaults), tree.Validate(b.ValidateMode{}), b.RuleCodeValidate)
			if got := given(tree); len(want) == 0 || !slices.Equal(got, want) {
				t.Errorf("%s, defaults %v: changed from %q to %q", name, defaults, want, got)
			}
		}
	}

	// Data that a validation has accepted goes with its condition (section 8.2).
	tree := rootTree(t, ctx, `{"a:c":{"on":"y","l":"v","box":{"in":{"x":"v"}},"t":["v"]}}`)
	if err := tree.Validate(b.ValidateMode{}); err != nil {
		t.Fatal(err)
	}
	if err := tree.RemovePath("/a:c/on"); err != nil {
		t.Fatal(err)
	}
	if err := tree.Validate(b.ValidateMode{}); err != nil {
		t.Fatal(err)
	}
	if got := allJSON(t, tree); got != `{"a:c":{}}` {
		t.Errorf("got %s", got)
	}
}

// Data in two cases is an error, also if it is in what was a default before (RFC 7950
// section 8.1).
func TestValidateReportsNewDataInTwoCases(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 container c {presence "yes"; choice ch {default first; case first {container box {container in {leaf x {type string;}}} leaf l {type string; default D;}
   leaf-list t {type string; default D; default E; ordered-by user;}} case second {leaf y {type string;}}}}
}`)
	for _, tc := range []struct{ path, value string }{{"box/in/x", "v"}, {"l", "v"}, {"l", "D"}, {"t", "v"}, {"t", "D"}, {"t[.='E']", "E"}} {
		for _, defaults := range []bool{false, true} {
			tree := rootTree(t, ctx, `{"a:c":{}}`)
			if defaults {
				if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
					t.Fatal(err)
				}
			}
			for _, edit := range []struct{ path, value string }{tc, {"y", "v"}} {
				if _, err := tree.NewPath("/a:c/"+edit.path, &edit.value, b.NewPathOpts{}); err != nil {
					t.Fatal(err)
				}
			}
			wantCode(t, fmt.Sprintf("%s %s, defaults %v", tc.path, tc.value, defaults), tree.Validate(b.ValidateMode{}), b.RuleCodeValidate)
		}
	}
}

// An entry gets the position in its path or there is an error, also if the node around it
// is new.
func TestNewPathPositionInNewNode(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 container c {config false; container in {leaf-list t {type uint8;} list l {leaf x {type uint8;} leaf-list u {type uint8;}}}}
}`)
	five := "5"
	next := rootTree(t, ctx, `{"a:c":{"in":{"t":[1]}}}`)
	if _, err := next.NewPath("/a:c/in/t[2]", &five, b.NewPathOpts{}); err != nil {
		t.Fatal(err)
	}
	if got := allJSON(t, next); got != `{"a:c":{"in":{"t":[1,5]}}}` {
		t.Errorf("got %s", got)
	}
	for _, tc := range []struct{ path, want string }{
		{"/a:c/in/t[1]", `{"a:c":{"in":{"t":[5]}}}`},
		{"/a:c/in/l[1]/x", `{"a:c":{"in":{"l":[{"x":5}]}}}`},
		{"/a:c/in/l[1]/u[1]", `{"a:c":{"in":{"l":[{"u":[5]}]}}}`},
		{"/a:c/in/t[2]", ""},
		{"/a:c/in/l[2]/x", ""},
		{"/a:c/in/l[1]/u[2]", ""},
	} {
		for _, defaults := range []bool{false, true} { // they include the containers
			tree := ctx.NewData()
			t.Cleanup(tree.Close)
			if defaults {
				if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
					t.Fatal(err)
				}
			}
			before := allJSON(t, tree)
			_, err := tree.NewPath(tc.path, &five, b.NewPathOpts{})
			if tc.want == "" {
				wantCode(t, tc.path, err, b.RuleCodeDataPath)
				if got := allJSON(t, tree); got != before {
					t.Errorf("changed from %s to %s", before, got)
				}
			} else if got := allJSON(t, tree); err != nil || got != tc.want {
				t.Errorf("%s, defaults %v: got %s, %v", tc.path, defaults, got, err)
			}
		}
	}
}

// An empty container without a presence statement is the same as none (RFC 7950 section
// 7.5.1), so it is no data of its case.
func TestValidateIgnoresEmptyContainerInOtherCase(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;} md:annotation note {type string;}
 container c {presence "yes"; choice ch {
  case one {container box {container in {leaf x {type string;}}}} case two {leaf y {type string;}} case three {container real {presence "yes";}}}}
}`)
	for _, tc := range []struct{ doc, remove, want string }{
		{`"box":{},"y":"v"`, "", `"y":"v"`},
		{`"y":"v","box":{"in":{}}`, "", `"y":"v"`},
		{`"box":{"in":{"x":"v"}},"y":"v"`, "/a:c/box/in/x", `"y":"v"`},
		{`"box":{"in":{"x":"v"}},"y":"v"`, "", ""},
		{`"box":{"in":{"@":{"a:note":"m"}}},"y":"v"`, "", ""}, // the annotation would be lost
		{`"real":{},"y":"v"`, "", ""},
	} {
		tree := rootTree(t, ctx, `{"a:c":{`+tc.doc+`}}`)
		if tc.remove != "" {
			if err := tree.RemovePath(tc.remove); err != nil {
				t.Fatal(err)
			}
		}
		err := tree.Validate(b.ValidateMode{})
		if tc.want == "" {
			wantCode(t, tc.doc, err, b.RuleCodeValidate)
		} else if got := allJSON(t, tree); err != nil || got != `{"a:c":{`+tc.want+`}}` {
			t.Errorf("%s: got %s, %v", tc.doc, got, err)
		}
	}

	// It does not replace the data of another case either.
	tree := rootTree(t, ctx, `{"a:c":{"y":"v"}}`)
	if err := tree.Validate(b.ValidateMode{}); err != nil {
		t.Fatal(err)
	}
	if err := tree.Merge(rootTree(t, ctx, `{"a:c":{"box":{}}}`), b.MergeOpts{}); err != nil {
		t.Fatal(err)
	}
	if err := tree.Validate(b.ValidateMode{}); err != nil {
		t.Fatal(err)
	}
	if got := allJSON(t, tree); got != `{"a:c":{"y":"v"}}` {
		t.Errorf("got %s", got)
	}
}

// An annotated container is no data of its case. Data that were valid before stay, and
// the annotation is not lost.
func TestValidateKeepsAnnotatedContainer(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;} md:annotation note {type string;}
 container c {presence "yes"; choice ch {
  case one {leaf y {type string;}}
  case two {container box {leaf x {type string;} leaf d {type string; default D;}}}
  case three {container other {leaf z {type string;}}}}}
}`)
	const note = `"box":{"@":{"a:note":"m"}}`
	for _, tc := range []struct{ name, first, second, want string }{
		{"beside older data", `"y":"Y"`, note, ""},
		{"alone", note, "", note},
		{"beside another one", note, `"other":{"@":{"a:note":"n"}}`, ""},
		{"older than the data", note, `"y":"Y"`, `"y":"Y"`}, // RFC 7950 sections 7.9 and 8.2
	} {
		tree := rootTree(t, ctx, `{"a:c":{`+tc.first+`}}`)
		if err := tree.Validate(b.ValidateMode{}); err != nil {
			t.Fatal(err)
		}
		if err := tree.Merge(rootTree(t, ctx, `{"a:c":{`+tc.second+`}}`), b.MergeOpts{}); err != nil {
			t.Fatal(err)
		}
		before := allJSON(t, tree)
		err := tree.Validate(b.ValidateMode{})
		if tc.want == "" {
			wantCode(t, tc.name, err, b.RuleCodeValidate)
			if got := allJSON(t, tree); got != before {
				t.Errorf("%s: got %s, want %s", tc.name, got, before)
			}
		} else if got := allJSON(t, tree); err != nil || got != `{"a:c":{`+tc.want+`}}` {
			t.Errorf("%s: got %s, %v", tc.name, got, err)
		}
	}
}

// The last given node in an annotated container was removed. Its case ends, so it has no
// defaults, but the annotation stays.
func TestValidateRemovesDefaultsOfAnnotatedContainer(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;} md:annotation note {type string;}
 container c {presence "yes"; choice ch {leaf y {type string;} container box {leaf x {type string;} leaf d {type string; default D;}}}}
}`)
	tree := rootTree(t, ctx, `{"a:c":{"box":{"@":{"a:note":"m"},"x":"X"}}}`)
	if err := tree.Validate(b.ValidateMode{}); err != nil {
		t.Fatal(err)
	}
	if got := allJSON(t, tree); got != `{"a:c":{"box":{"@":{"a:note":"m"},"x":"X","d":"D"}}}` {
		t.Fatalf("got %s", got)
	}
	if err := tree.RemovePath("/a:c/box/x"); err != nil {
		t.Fatal(err)
	}
	if err := tree.Validate(b.ValidateMode{}); err != nil {
		t.Fatal(err)
	}
	if got := allJSON(t, tree); got != `{"a:c":{"box":{"@":{"a:note":"m"}}}}` {
		t.Errorf("got %s", got)
	}
}

// A given entry replaces the defaults of its leaf-list at once (RFC 7950 section 7.7.2).
func TestGivenEntryReplacesDefaults(t *testing.T) {
	for _, order := range []string{"user", "system"} {
		ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 container c {presence "yes"; leaf-list t {type string; ordered-by `+order+`; default A; default B;}}
 leaf-list top {type string; ordered-by `+order+`; default A; default B;}
}`)
		for _, path := range []string{"/a:c/t", "/a:top"} {
			edits := map[string]func(*b.DataTree) error{
				"set": func(tree *b.DataTree) error {
					_, err := tree.SetValue(path+"[.='B']", "A")
					return err
				},
				"set the same": func(tree *b.DataTree) error {
					_, err := tree.SetValue(path+"[.='A']", "A")
					return err
				},
			}
			if order == "user" {
				edits["insert"] = func(tree *b.DataTree) error {
					list, err := tree.UserOrderedListAt(path + "[.='B']")
					if err != nil {
						return err
					}
					source := ctx.NewData()
					defer source.Close()
					value := "A"
					if _, err := source.NewPath(path, &value, b.NewPathOpts{}); err != nil {
						return err
					}
					entry, err := source.UnlinkPath(path + "[.='A']")
					if err != nil {
						return err
					}
					return list.InsertAfter(1, entry)
				}
			}
			for name, edit := range edits {
				tree := rootTree(t, ctx, `{"a:c":{}}`)
				if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
					t.Fatal(err)
				}
				if err := edit(tree); err != nil {
					t.Fatalf("%s %s %s: %v", order, path, name, err)
				}
				if set := selectNodes(t, tree, path); len(set) != 1 {
					t.Errorf("%s %s %s: got %d entries: %s", order, path, name, len(set), allJSON(t, tree))
				}
				value := "A"
				_, err := tree.NewPath(path, &value, b.NewPathOpts{})
				wantCode(t, name, err, b.RuleCodeDataPath)
				if err := tree.Validate(b.ValidateMode{}); err != nil {
					t.Errorf("%s %s %s: %v", order, path, name, err)
				}
				if set := selectNodes(t, tree, path); len(set) != 1 {
					t.Errorf("%s %s %s: got %d entries after Validate", order, path, name, len(set))
				}
			}
		}
	}
}

// A new value of an invalid leaf keeps its annotations, as that of a valid one.
func TestUpdateOfOpaqueLeafKeepsAnnotations(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;} md:annotation note {type string;} md:annotation size {type uint8;}
 container c {presence "yes"; leaf n {type uint8; default 1;}}
}`)
	for _, tc := range []struct{ doc, value, want string }{
		{`{"a:c":{"n":"bad","@n":{"a:note":"m","a:size":3}}}`, "2", `{"a:c":{"n":2,"@n":{"a:note":"m","a:size":3}}}`},
		{`{"a:c":{"n":"bad","@n":{"a:note":"m","a:size":3}}}`, "bad2", `{"a:c":{"n":"bad2","@n":{"a:note":"m","a:size":3}}}`},
		{`<c xmlns="urn:a" xmlns:a="urn:a"><n a:note="m">bad</n></c>`, "2", `{"a:c":{"n":2,"@n":{"a:note":"m"}}}`},
		{`{"a:c":{"n":"bad","@n":{"a:size":"x"}}}`, "2", ""}, // not valid for the leaf
		{`{"a:c":{"n":"bad","@n":{"a:other":"x"}}}`, "2", ""},
	} {
		format := b.FormatJSONIETF
		if tc.doc[0] == '<' {
			format = b.FormatXML
		}
		tree, err := ctx.Parse(format, b.ParseMode{ParseOnly: true, Opaque: true}, []byte(tc.doc))
		if err != nil {
			t.Fatal(tc.doc, err)
		}
		t.Cleanup(tree.Close)
		before := allJSON(t, tree)
		_, err = tree.NewPath("/a:c/n", &tc.value, b.NewPathOpts{Opaque: tc.value == "bad2", Update: true})
		if tc.want == "" {
			wantCode(t, tc.doc, err, b.RuleCodeDataPath)
			tc.want = before
		} else if err != nil {
			t.Error(tc.doc, err)
		}
		if got := allJSON(t, tree); got != tc.want {
			t.Errorf("%s: got %s, want %s", tc.doc, got, tc.want)
		}
	}
}

// Data of another tree are new, even if they were valid there. So validation reports
// a false condition and does not remove them (RFC 7950 sections 8.2 and 8.3.1).
func TestDataOfAnotherTreeAreNew(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;} md:annotation note {type string;}
 container c {presence "yes"; leaf blocked {type string;}
  leaf l {when "not(../blocked)"; type string; default L;}
  anydata any {when "not(../blocked)";}
  container box {when "not(../blocked)"; leaf x {type string;}}
  list row {key k; ordered-by user; leaf k {type string;}
   container in {leaf v {when "not(../../../blocked)"; type string;}}}}
}`)
	valid := func(doc string) *b.DataTree {
		tree := rootTree(t, ctx, doc)
		if err := tree.Validate(b.ValidateMode{}); err != nil {
			t.Fatal(err)
		}
		return tree
	}
	check := func(name string, tree *b.DataTree) {
		before := strings.Replace(rootJSON(t, tree), `,"box":{}`, "", 1) // implicit, with a false condition
		wantCode(t, name, tree.Validate(b.ValidateMode{}), b.RuleCodeValidate)
		if got := rootJSON(t, tree); got != before {
			t.Errorf("%s: got %s, want %s", name, got, before)
		}
	}
	for _, doc := range []string{
		`"l":"V"`, `"l":"L"`, `"any":{"a:z":1}`, `"box":{"x":"X"}`, `"box":{"@":{"a:note":"m"}}`, `"row":[{"k":"B","in":{"v":"V"}}]`,
	} {
		for _, target := range []string{`"blocked":"yes"`, `"blocked":"yes","row":[{"k":"A"}]`} {
			tree := valid(`{"a:c":{` + target + `}}`)
			if err := tree.Merge(valid(`{"a:c":{`+doc+`}}`), b.MergeOpts{}); err != nil {
				t.Fatal(err)
			}
			check("merge "+doc, tree)
		}
	}
	for name, insert := range map[string]func(*b.UserOrderedList, *b.DataTree) error{
		"first":  func(l *b.UserOrderedList, e *b.DataTree) error { return l.InsertFirst(e) },
		"last":   func(l *b.UserOrderedList, e *b.DataTree) error { return l.InsertLast(e) },
		"before": func(l *b.UserOrderedList, e *b.DataTree) error { return l.InsertBefore(0, e) },
		"after":  func(l *b.UserOrderedList, e *b.DataTree) error { return l.InsertAfter(0, e) },
	} {
		tree := valid(`{"a:c":{"blocked":"yes","row":[{"k":"A"}]}}`)
		entry, err := valid(`{"a:c":{"row":[{"k":"B","in":{"v":"V"}}]}}`).UnlinkPath("/a:c/row[k='B']")
		if err != nil {
			t.Fatal(err)
		}
		list, err := tree.UserOrderedListAt("/a:c/row[k='A']")
		if err != nil {
			t.Fatal(err)
		}
		if err := insert(list, entry); err != nil {
			t.Fatal(err)
		}
		check("insert "+name, tree)
	}
}

// The data that a condition refers to can be missing in a slice.
func TestSliceIsNewData(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 container c {presence "yes"; leaf on {type string;} leaf l {when "../on"; type string;}}
}`)
	tree := rootTree(t, ctx, `{"a:c":{"on":"1","l":"V"}}`)
	if err := tree.Validate(b.ValidateMode{}); err != nil {
		t.Fatal(err)
	}
	slice, err := tree.Slice([]string{"/a:c/l"})
	if err != nil {
		t.Fatal(err)
	}
	defer slice.Close()
	wantCode(t, "slice", slice.Validate(b.ValidateMode{}), b.RuleCodeValidate)
	if got := allJSON(t, slice); got != `{"a:c":{"l":"V"}}` {
		t.Errorf("got %s", got)
	}
}

// State defaults that stay keep the containers around them, and select no case.
func TestNoStateKeepsParentsOfStateDefaults(t *testing.T) {
	const s, d = `leaf s {config false; type string; default S;}`, `leaf d {type string; default D;}`
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 container c {presence "yes"; leaf on {type string;}
  container box {when "../on"; container in {`+s+d+`} `+d+`}
  choice ch {default one;
   case one {`+s+` container deep {container in {`+s+d+`} `+d+`}}
   case two {leaf q {type string;} leaf newer {type string; default N;}}}}
}`)
	const kept = `"in":{"s":"S"}`
	for _, tc := range []struct {
		name, doc, state, all string
		edit                  func(*b.DataTree) error
	}{
		{"condition", `"on":"1"`, `"box":{` + kept + `},"s":"S","deep":{"in":{"s":"S","d":"D"},"d":"D"}`, `"s":"S","deep":{"in":{"s":"S","d":"D"},"d":"D"}`,
			func(tree *b.DataTree) error { return tree.RemovePath("/a:c/on") }},
		{"case", ``, `"s":"S","deep":{` + kept + `},"q":"Q","newer":"N"`, `"q":"Q","newer":"N"`, func(tree *b.DataTree) error {
			value := "Q"
			_, err := tree.NewPath("/a:c/q", &value, b.NewPathOpts{})
			return err
		}},
	} {
		tree := rootTree(t, ctx, `{"a:c":{`+tc.doc+`}}`)
		if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
			t.Fatal(err)
		}
		if err := tc.edit(tree); err != nil {
			t.Fatal(err)
		}
		for _, step := range []struct {
			noState bool
			want    string
		}{{true, tc.state}, {true, tc.state}, {false, tc.all}} {
			if err := tree.AddDefaults(b.ImplicitOpts{NoState: step.noState}); err != nil {
				t.Fatal(err)
			}
			if got := allJSON(t, tree); got != `{"a:c":{`+step.want+`}}` {
				t.Errorf("%s, NoState %v: got %s, want %s", tc.name, step.noState, got, step.want)
			}
		}
	}
}

// A default is in use only if no ancestor has a false condition (RFC 7950 sections 7.6.1
// and 7.7.2). The given data stay for the validation.
func TestNoDefaultsBelowFalseCondition(t *testing.T) {
	const box = `leaf x {type string;} leaf d {type string; default D;} leaf-list t {type string; default A; default B;}
  container in {leaf y {type string;} leaf e {type string; default E;}}`
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 container c {presence "yes"; leaf on {type string;}
  container box {when "../on"; `+box+`}
  container real {when "../on"; presence "yes"; `+box+`}
  list row {when "../on"; key k; leaf k {type string;} `+box+`}
  leaf see {when "../box/d"; type string; default V;}}
 container top {when "/a:c/on"; `+box+`}
}`)
	const in = `"x":"X","in":{"y":"Y"}`
	const with = `"x":"X","d":"D","t":["A","B"],"in":{"y":"Y","e":"E"}`
	document := func(on, body, see string) string {
		return `{"a:c":{` + on + `"box":{` + body + `},"real":{` + body + `},"row":[{"k":"K",` + body + `}]` + see + `},"a:top":{` + body + `}}`
	}
	for _, validated := range []bool{false, true} {
		for _, defaults := range []bool{false, true} {
			tree := rootTree(t, ctx, document(`"on":"1",`, in, ``))
			if validated {
				if err := tree.Validate(b.ValidateMode{}); err != nil {
					t.Fatal(err)
				}
			}
			if defaults {
				if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
					t.Fatal(err)
				}
				if got := allJSON(t, tree); got != document(`"on":"1",`, with, `,"see":"V"`) {
					t.Fatalf("got %s", got)
				}
			}
			if err := tree.RemovePath("/a:c/on"); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
					t.Fatal(err)
				}
				if got := allJSON(t, tree); got != document(``, in, ``) {
					t.Errorf("validated %v, defaults %v: got %s", validated, defaults, got)
				}
			}
			err := tree.Validate(b.ValidateMode{})
			if !validated {
				wantCode(t, "validate", err, b.RuleCodeValidate)
			} else if got := allJSON(t, tree); err != nil || got != `{"a:c":{}}` {
				t.Errorf("got %s, %v", got, err)
			}
			value := "1"
			if validated {
				continue
			}
			if _, err := tree.NewPath("/a:c/on", &value, b.NewPathOpts{}); err != nil {
				t.Fatal(err)
			}
			if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
				t.Fatal(err)
			}
			if got := allJSON(t, tree); got != document(`"on":"1",`, with, `,"see":"V"`) {
				t.Errorf("got %s", got)
			}
		}
	}
}

func TestAnnotatedContainerIsNoMandatoryData(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;} md:annotation note {type string;}
 container c {presence "yes"; choice ch {mandatory true; container box {leaf x {type string;}} leaf y {type string;}}}
}`)
	for doc, valid := range map[string]bool{
		`{"a:c":{"box":{"@":{"a:note":"m"}}}}`: false, `{"a:c":{"box":{"@":{"a:note":"m"},"x":"X"}}}`: true, `{"a:c":{"y":"Y"}}`: true,
	} {
		err := rootTree(t, ctx, doc).Validate(b.ValidateMode{})
		if valid && err != nil {
			t.Error(doc, err)
		} else if !valid {
			wantCode(t, doc, err, b.RuleCodeValidate)
		}
	}
}

// A new value is new data, whether the node had one before or not.
func TestValidateReportsNewValueBesideFalseCondition(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 container c {presence "yes"; leaf blocked {type string;} leaf l {when "not(../blocked)"; type string;} anydata any {when "not(../blocked)";}}
}`)
	for path, edit := range map[string]func(*b.DataTree) error{
		"unchanged": func(*b.DataTree) error { return nil },
		"set":       func(tree *b.DataTree) error { _, err := tree.SetValue("/a:c/l", "new"); return err },
		"new": func(tree *b.DataTree) error {
			value := "new"
			_, err := tree.NewPath("/a:c/l", &value, b.NewPathOpts{Update: true})
			return err
		},
		"new any": func(tree *b.DataTree) error {
			value := `{"a:z":2}`
			_, err := tree.NewPath("/a:c/any", &value, b.NewPathOpts{Update: true})
			return err
		},
		"merge any": func(tree *b.DataTree) error {
			return tree.Merge(rootTree(t, ctx, `{"a:c":{"any":{"a:z":2}}}`), b.MergeOpts{})
		},
	} {
		tree := rootTree(t, ctx, `{"a:c":{"l":"old","any":{"a:z":1}}}`)
		if err := tree.Validate(b.ValidateMode{}); err != nil {
			t.Fatal(err)
		}
		value := "yes"
		if _, err := tree.NewPath("/a:c/blocked", &value, b.NewPathOpts{}); err != nil {
			t.Fatal(err)
		}
		if err := edit(tree); err != nil {
			t.Fatal(path, err)
		}
		err := tree.Validate(b.ValidateMode{})
		if path != "unchanged" {
			wantCode(t, path, err, b.RuleCodeValidate)
		} else if got := allJSON(t, tree); err != nil || got != `{"a:c":{"blocked":"yes"}}` {
			t.Errorf("got %s, %v", got, err)
		}
	}
}

// An annotated container has no defaults if a node around it is in a case that is not in use.
func TestNoDefaultsInUnusedCase(t *testing.T) {
	const doc = `{"a:c":{"box":{"in":{"@":{"a:note":"m"}}}}}`
	for must, valid := range map[string]bool{"box/in/d": false, "not(box/in/d)": true} {
		ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;} md:annotation note {type string;}
 container c {presence "yes"; must "`+must+`"; choice ch {default a; case a {leaf y {type string; default Y;}}
  case b {container box {container in {leaf d {type string; default D;}}}}}}
}`)
		tree := rootTree(t, ctx, doc)
		if err := tree.Validate(b.ValidateMode{}); (err == nil) != valid {
			t.Errorf("must %s: Validate returns %v", must, err)
		}
		if got, want := allJSON(t, tree), `{"a:c":{"y":"Y","box":{"in":{"@":{"a:note":"m"}}}}}`; got != want {
			t.Errorf("must %s: got %s, want %s", must, got, want)
		}
		parsed, err := ctx.ParseWithValidation(b.FormatJSONIETF, b.ParseMode{Strict: true}, b.ValidateMode{}, []byte(doc))
		if (err == nil) != valid {
			t.Errorf("must %s: ParseWithValidation returns %v", must, err)
		}
		if parsed != nil {
			parsed.Close()
		}
	}
}

// An annotation belongs to its node (RFC 7952 section 5.2.1), not to the next opaque one.
func TestOpaqueNodeKeepsItsAnnotation(t *testing.T) {
	for kind, want := range map[string]string{
		"leaf":      `{"a:c":{"m":"bad","@m":{"a:note":"m"},"n":"worse"}}`,
		"leaf-list": `{"a:c":{"m":"bad","@m":{"a:note":"m"},"n":["worse"]}}`,
	} {
		ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;} md:annotation note {type string;}
 container c {presence "yes"; leaf m {type uint8;} `+kind+` n {type uint8; default 1;}}
}`)
		tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Opaque: true, ParseOnly: true}, []byte(`{"a:c":{"m":"bad","@m":{"a:note":"m"}}}`))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tree.Close)
		if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
			t.Fatal(err)
		}
		value := "worse"
		if _, err := tree.NewPath("/a:c/n", &value, b.NewPathOpts{Opaque: true}); err != nil {
			t.Fatal(err)
		}
		if got := allJSON(t, tree); got != want {
			t.Errorf("%s: got %s, want %s", kind, got, want)
		}
	}
}

// Merge adds the annotations that a node does not have, and keeps those that it has.
func TestMergeAnnotations(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;} md:annotation note {type string;} md:annotation other {type string;}
 container c {presence "yes"; container box {leaf v {type string;} leaf z {type string;}}
  leaf l {type uint8;} leaf-list n {type uint8; default 7;} list e {key k; leaf k {type string;}}}
}`)
	for _, tc := range []struct{ name, target, source, want string }{
		{"empty container", `{"a:c":{"box":{}}}`, `{"a:c":{"box":{"@":{"a:note":"s"}}}}`, `{"a:c":{"box":{"@":{"a:note":"s"}}}}`},
		{"container with data", `{"a:c":{"box":{"v":"V"}}}`, `{"a:c":{"box":{"@":{"a:note":"s"},"z":"Z"}}}`, `{"a:c":{"box":{"@":{"a:note":"s"},"v":"V","z":"Z"}}}`},
		{"other annotation", `{"a:c":{"box":{"@":{"a:other":"t"}}}}`, `{"a:c":{"box":{"@":{"a:note":"s"}}}}`, `{"a:c":{"box":{"@":{"a:other":"t","a:note":"s"}}}}`},
		{"same annotation", `{"a:c":{"box":{"@":{"a:note":"t"}}}}`, `{"a:c":{"box":{"@":{"a:note":"s"}}}}`, `{"a:c":{"box":{"@":{"a:note":"t"}}}}`},
		{"leaf", `{"a:c":{"l":1}}`, `{"a:c":{"l":1,"@l":{"a:note":"s"}}}`, `{"a:c":{"l":1,"@l":{"a:note":"s"}}}`},
		{"entry of a leaf-list", `{"a:c":{"n":[1,2]}}`, `{"a:c":{"n":[2],"@n":[{"a:note":"s"}]}}`, `{"a:c":{"n":[1,2],"@n":[null,{"a:note":"s"}]}}`},
		{"list entry", `{"a:c":{"e":[{"k":"x"}]}}`, `{"a:c":{"e":[{"@":{"a:note":"s"},"k":"x"}]}}`, `{"a:c":{"e":[{"@":{"a:note":"s"},"k":"x"}]}}`},
		{"list key", `{"a:c":{"e":[{"k":"x"}]}}`, `{"a:c":{"e":[{"k":"x","@k":{"a:note":"s"}}]}}`, `{"a:c":{"e":[{"k":"x","@k":{"a:note":"s"}}]}}`},
		{"opaque leaf", `{"a:c":{"l":"bad"}}`, `{"a:c":{"l":"bad","@l":{"a:note":"s"}}}`, `{"a:c":{"l":"bad","@l":{"a:note":"s"}}}`},
		{"annotated opaque leaf", `{"a:c":{"l":"bad","@l":{"a:note":"t"}}}`, `{"a:c":{"l":"bad","@l":{"a:note":"s","a:other":"s"}}}`, `{"a:c":{"l":"bad","@l":{"a:note":"t","a:other":"s"}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parse := func(doc string) *b.DataTree {
				tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Opaque: true, ParseOnly: true}, []byte(doc))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(tree.Close)
				return tree
			}
			tree, source := parse(tc.target), parse(tc.source)
			before := allJSON(t, source)
			if err := tree.Merge(source, b.MergeOpts{}); err != nil {
				t.Fatal(err)
			}
			if got := allJSON(t, tree); got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
			if got := allJSON(t, source); got != before {
				t.Errorf("the source is now %s, it was %s", got, before)
			}
		})
	}
}

// A merged annotation is new data, also on a container that was there before.
func TestValidateReportsMergedAnnotation(t *testing.T) {
	for name, tc := range map[string]struct{ body, doc, remove, add string }{
		"condition": {`leaf on {type string;} container box {when "../on"; leaf d {type string; default D;}}`, `{"a:c":{"on":"1"}}`, "/a:c/on", ""},
		"case":      {`choice ch {default a; case a {container box {leaf d {type string; default D;}}} case b {leaf y {type string;}}}`, `{"a:c":{}}`, "", "/a:c/y"},
	} {
		ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;} md:annotation note {type string;}
 container c {presence "yes"; `+tc.body+`}
}`)
		for _, validated := range []bool{false, true} {
			tree := rootTree(t, ctx, tc.doc)
			if validated {
				if err := tree.Validate(b.ValidateMode{}); err != nil {
					t.Fatal(err)
				}
			}
			if tc.remove != "" {
				if err := tree.RemovePath(tc.remove); err != nil {
					t.Fatal(err)
				}
			}
			if tc.add != "" {
				value := "v"
				if _, err := tree.NewPath(tc.add, &value, b.NewPathOpts{}); err != nil {
					t.Fatal(err)
				}
			}
			if err := tree.Merge(rootTree(t, ctx, `{"a:c":{"box":{"@":{"a:note":"m"}}}}`), b.MergeOpts{}); err != nil {
				t.Fatal(err)
			}
			wantCode(t, fmt.Sprintf("%s, validated %t", name, validated), tree.Validate(b.ValidateMode{}), b.RuleCodeValidate)
			if got := allJSON(t, tree); !strings.Contains(got, `"a:note":"m"`) {
				t.Errorf("%s, validated %t: got %s without the annotation", name, validated, got)
			}
		}
	}
}

// New data in two cases are an error, also if one of them is in a node that was there before
// (RFC 7950 section 8.3.1).
func TestValidateReportsNewDataInOldCase(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 container c {presence "yes"; choice ch {
  case a {container box {leaf p {type string;} container in {leaf x {type string;}}} list e {key k; leaf k {type string;} leaf x {type string;}}}
  case b {leaf y {type string;}}}}
}`)
	for _, tc := range []struct{ name, doc, path, want string }{
		{"container", `{"a:c":{"box":{"p":"P"}}}`, "/a:c/box/in/x", ""},
		{"list entry", `{"a:c":{"e":[{"k":"1"},{"k":"2"}]}}`, "/a:c/e[k='2']/x", ""},
		{"changed value", `{"a:c":{"box":{"p":"P"}}}`, "/a:c/box/p", ""},
		{"only old data", `{"a:c":{"box":{"p":"P"}}}`, "", `{"a:c":{"y":"v"}}`},
	} {
		tree := rootTree(t, ctx, tc.doc)
		if err := tree.Validate(b.ValidateMode{}); err != nil {
			t.Fatal(err)
		}
		value := "v"
		for _, path := range []string{"/a:c/y", tc.path} {
			if path == "" {
				continue
			}
			if _, err := tree.NewPath(path, &value, b.NewPathOpts{Update: true}); err != nil {
				t.Fatal(err)
			}
		}
		before := allJSON(t, tree)
		err := tree.Validate(b.ValidateMode{})
		if tc.want != "" {
			if got := allJSON(t, tree); err != nil || got != tc.want {
				t.Errorf("%s: got %s and %v, want %s", tc.name, got, err, tc.want)
			}
			continue
		}
		wantCode(t, tc.name, err, b.RuleCodeValidate)
		if got := allJSON(t, tree); got != before {
			t.Errorf("%s: got %s, want %s", tc.name, got, before)
		}
	}
}

// Implicit nodes are no data, so given entries replace them, and they do not replace given ones.
func TestMergeImplicitNodes(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 grouping g {leaf-list t {type string; ordered-by user; default A; default B;}
  choice ch {default a; case a {leaf d {type string; default D;}} case b {leaf y {type string;}}}}
 container c {presence "yes"; uses g;} container s {config false; presence "yes"; uses g;}
}`)
	for _, node := range []string{"c", "s"} {
		doc := func(body string) string { return `{"a:` + node + `":{` + body + `}}` }
		for _, tc := range []struct {
			name, target, source  string
			implicit, implicitSrc bool
			want                  string
		}{
			{"given entry", "", `"t":["X"]`, true, false, `"t":["X"],"d":"D"`},
			{"entry like a default", "", `"t":["B"]`, true, false, `"t":["B"],"d":"D"`},
			{"implicit entries", `"t":["X"]`, "", false, true, `"t":["X"],"d":"D"`},
			{"implicit case", `"y":"Y"`, "", false, true, `"t":["A","B"],"y":"Y"`},
			{"both implicit", "", "", true, true, `"t":["A","B"],"d":"D"`},
		} {
			tree, source := rootTree(t, ctx, doc(tc.target)), rootTree(t, ctx, doc(tc.source))
			for tree, add := range map[*b.DataTree]bool{tree: tc.implicit, source: tc.implicitSrc} {
				if add {
					if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := tree.Merge(source, b.MergeOpts{}); err != nil {
				t.Fatal(err)
			}
			if got, want := allJSON(t, tree), doc(tc.want); got != want {
				t.Errorf("%s in %s: got %s, want %s", tc.name, node, got, want)
			}
		}
	}
}

// An empty container is no data (RFC 7950 section 7.5.1), so a false condition is no error.
func TestValidateRemovesEmptyContainer(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 container c {presence "yes"; leaf on {type string;} container box {when "../on"; leaf d {type string; default D;}}}
}`)
	for _, validated := range []bool{false, true} {
		tree := rootTree(t, ctx, `{"a:c":{"on":"1","box":{}}}`)
		if validated {
			if err := tree.Validate(b.ValidateMode{}); err != nil {
				t.Fatal(err)
			}
		}
		if err := tree.RemovePath("/a:c/on"); err != nil {
			t.Fatal(err)
		}
		if err := tree.Validate(b.ValidateMode{}); err != nil {
			t.Fatal(err)
		}
		if got := allJSON(t, tree); got != `{"a:c":{}}` {
			t.Errorf("got %s", got)
		}
	}
}

// Opaque nodes are the same only with the same module, and an opaque entry of a leaf-list only with
// the same value. They replace defaults like the nodes that they name.
func TestMergeOpaqueNodes(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;} md:annotation note {type string;}
 container c {presence "yes"; leaf n {type uint8;} leaf z {type uint8; default 3;}
  leaf-list l {type uint8; ordered-by user;} leaf-list t {type uint8; default 1; default 2;}
  choice ch {default a; case a {leaf d {type string; default D;}} case b {leaf y {type uint8;}}}}
}`, "b", `module b {yang-version 1.1; namespace "urn:b"; prefix b; import a {prefix a;}
 augment "/a:c" {leaf n {type uint8;}}
}`)
	for _, tc := range []struct {
		name, target, source  string
		implicit, implicitSrc bool
		want                  string
	}{
		{"same leaf", `"n":"bad"`, `"n":"other"`, false, false, `"n":"other"`},
		{"leaf of another module", `"n":"bad"`, `"b:n":"other","@b:n":{"a:note":"s"}`, false, false, `"n":"bad","b:n":"other","@b:n":{"a:note":"s"}`},
		{"entries", `"l":["x"]`, `"l":["y","x","z"]`, false, false, `"l":["x","y","z"]`},
		{"repeated entry", `"l":["x"]`, `"l":["x","x"]`, false, false, `"l":["x","x"]`},
		{"default of the leaf", "", `"z":"bad"`, true, false, `"t":[1,2],"d":"D","z":"bad"`},
		{"default entries", "", `"t":["bad"]`, true, false, `"z":3,"d":"D","t":["bad"]`},
		{"implicit leaf", `"z":"bad"`, "", false, true, `"t":[1,2],"d":"D","z":"bad"`},
		{"implicit entries", `"t":["bad"]`, "", false, true, `"z":3,"d":"D","t":["bad"]`},
		{"implicit case", `"y":"bad"`, "", false, true, `"z":3,"t":[1,2],"y":"bad"`},
	} {
		parse := func(body string, implicit bool) *b.DataTree {
			tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Opaque: true, ParseOnly: true}, []byte(`{"a:c":{`+body+`}}`))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(tree.Close)
			if implicit {
				if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
					t.Fatal(err)
				}
			}
			return tree
		}
		tree := parse(tc.target, tc.implicit)
		if err := tree.Merge(parse(tc.source, tc.implicitSrc), b.MergeOpts{}); err != nil {
			t.Fatal(err)
		}
		if got, want := allJSON(t, tree), `{"a:c":{`+tc.want+`}}`; got != want {
			t.Errorf("%s: got %s, want %s", tc.name, got, want)
		}
	}
}

// An opaque input node and an output node of another module can have the same name.
func TestMergeRefusesOpaqueNodeOfOtherSide(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 rpc r {input {leaf n {type uint8;}} output {leaf o {type string;}}}
}`, "b", `module b {yang-version 1.1; namespace "urn:b"; prefix b; import a {prefix a;}
 augment "/a:r/a:output" {leaf n {type uint8;}}
}`)
	trees := map[bool]*b.DataTree{}
	for output, op := range map[bool]b.OpType{false: b.OpTypeRPC, true: b.OpTypeReply} {
		tree, value := operationTree(t, ctx, op, `{"a:r":{}}`), "bad"
		if _, err := tree.NewPath(map[bool]string{false: "/a:r/n", true: "/a:r/b:n"}[output], &value, b.NewPathOpts{Opaque: true, Output: output}); err != nil {
			t.Fatal(err)
		}
		trees[output] = tree
	}
	for output, tree := range trees {
		before := allJSON(t, tree)
		wantCode(t, "merge", tree.Merge(trees[!output], b.MergeOpts{}), b.RuleCodeValidate)
		if got := allJSON(t, tree); got != before {
			t.Errorf("got %s, want %s", got, before)
		}
	}
}

// An implicit container is new when it gets an annotation, also if it is from another tree where
// its condition was true.
func TestAnnotationOnImplicitContainerIsNew(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;} md:annotation note {type string;}
 container c {presence "yes"; leaf no {type string;}
  container box {when "not(../no)"; container in {leaf d {type string; default D;}}}}
}`)
	for _, implicit := range []bool{false, true} {
		tree, empty := rootTree(t, ctx, `{"a:c":{"no":"1"}}`), rootTree(t, ctx, `{"a:c":{}}`)
		if implicit {
			if err := empty.AddDefaults(b.ImplicitOpts{}); err != nil {
				t.Fatal(err)
			}
		}
		for _, source := range []*b.DataTree{empty, rootTree(t, ctx, `{"a:c":{"box":{"in":{"@":{"a:note":"M"}}}}}`)} {
			if err := tree.Merge(source, b.MergeOpts{}); err != nil {
				t.Fatal(err)
			}
		}
		wantCode(t, "validate", tree.Validate(b.ValidateMode{}), b.RuleCodeValidate)
		if got, want := allJSON(t, tree), `{"a:c":{"no":"1","box":{"in":{"@":{"a:note":"M"}}}}}`; got != want {
			t.Errorf("implicit %t: got %s, want %s", implicit, got, want)
		}
	}
}

// A child that was added and removed leaves no new data, so an annotated container is as old as before.
func TestRemovedChildIsNoNewData(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;} md:annotation note {type string;}
 container c {presence "yes"; choice ch {default a;
  case a {container box {container in {leaf x {type string;}} leaf d {type string; default D;}}} case b {leaf y {type string;}}}}
}`)
	for _, note := range []string{`"box":{"@":{"a:note":"M"}}`, `"box":{"in":{"@":{"a:note":"M"}}}`} {
		for _, keep := range []bool{false, true} {
			tree, value := rootTree(t, ctx, `{"a:c":{`+note+`}}`), "v"
			if err := tree.Validate(b.ValidateMode{}); err != nil {
				t.Fatal(err)
			}
			if _, err := tree.NewPath("/a:c/box/in/x", &value, b.NewPathOpts{}); err != nil {
				t.Fatal(err)
			}
			if !keep {
				if err := tree.RemovePath("/a:c/box/in/x"); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := tree.NewPath("/a:c/y", &value, b.NewPathOpts{}); err != nil {
				t.Fatal(err)
			}
			err := tree.Validate(b.ValidateMode{})
			if keep {
				wantCode(t, "validate", err, b.RuleCodeValidate)
			} else if got := allJSON(t, tree); err != nil || got != `{"a:c":{"y":"v"}}` {
				t.Errorf("%s: got %s and %v", note, got, err)
			}
		}
	}
}

// Merged data are new also if the target had the same.
func TestMergedEqualDataAreNew(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 container c {presence "yes"; leaf on {type string;} leaf w {type string; when "../on";}
  choice ch {case a {leaf x {type string;} leaf-list l {type string;} list e {key k; leaf k {type string;}}
    container p {presence "yes";}} case b {leaf y {type string;}} case d {container box {leaf v {type string;}}}}}
}`)
	for _, tc := range []struct{ name, valid, remove, source, want string }{
		{"leaf", `"x":"1"`, "", `"x":"1","y":"2"`, `"x":"1","y":"2"`},
		{"leaf-list", `"l":["1"]`, "", `"l":["1"],"y":"2"`, `"l":["1"],"y":"2"`},
		{"list", `"e":[{"k":"1"}]`, "", `"e":[{"k":"1"}],"y":"2"`, `"e":[{"k":"1"}],"y":"2"`},
		{"presence", `"p":{}`, "", `"p":{},"y":"2"`, `"p":{},"y":"2"`},
		{"container", `"box":{"v":"1"}`, "", `"box":{"v":"1"},"y":"2"`, `"y":"2","box":{"v":"1"}`},
		{"condition", `"on":"1","w":"1"`, "/a:c/on", `"w":"1"`, `"w":"1"`},
	} {
		tree := rootTree(t, ctx, `{"a:c":{`+tc.valid+`}}`)
		if err := tree.Validate(b.ValidateMode{}); err != nil {
			t.Fatal(err)
		}
		if tc.remove != "" {
			if err := tree.RemovePath(tc.remove); err != nil {
				t.Fatal(err)
			}
		}
		if err := tree.Merge(rootTree(t, ctx, `{"a:c":{`+tc.source+`}}`), b.MergeOpts{}); err != nil {
			t.Fatal(err)
		}
		wantCode(t, tc.name, tree.Validate(b.ValidateMode{}), b.RuleCodeValidate)
		if got, want := allJSON(t, tree), `{"a:c":{`+tc.want+`}}`; got != want {
			t.Errorf("%s: got %s, want %s", tc.name, got, want)
		}
	}
}

// An error does not make data valid, and the next validation reports it again. The defaults are
// those of AddDefaults. What was checked is older than what follows.
func TestValidateAfterError(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 container c {presence "yes"; leaf on {type string;}
  container box {when "../on"; leaf v {type string;} leaf d {type string; default D;} leaf-list t {type string; default A; default B;}}
  leaf-list l {type string;} list e {key k; leaf k {type string;}} choice ch {leaf x {type string;} leaf y {type string;}}}
}`)
	for _, multi := range []bool{false, true} {
		mode := b.ValidateMode{MultiError: multi}
		for _, doc := range []string{
			`{"a:c":{"box":{"v":"1"}}}`,
			`{"a:c":{"l":["1","1"]}}`,
			`{"a:c":{"e":[{"k":"1"},{"k":"1"}]}}`,
			`{"a:c":{"x":"1","y":"1"}}`,
		} {
			tree := rootTree(t, ctx, doc)
			for i := range 3 {
				wantCode(t, fmt.Sprint(doc, multi, i), tree.Validate(mode), b.RuleCodeValidate)
				if got := allJSON(t, tree); got != doc {
					t.Errorf("multi %t: got %s, want %s", multi, got, doc)
				}
			}
		}

		tree, value := rootTree(t, ctx, `{"a:c":{"x":"1","y":"1"}}`), "2"
		wantCode(t, "two cases", tree.Validate(mode), b.RuleCodeValidate)
		if err := tree.RemovePath("/a:c/y"); err != nil {
			t.Fatal(err)
		}
		if _, err := tree.NewPath("/a:c/y", &value, b.NewPathOpts{}); err != nil {
			t.Fatal(err)
		}
		if err := tree.Validate(mode); err != nil {
			t.Errorf("multi %t: %v", multi, err)
		}
		if got, want := allJSON(t, tree), `{"a:c":{"y":"2"}}`; got != want {
			t.Errorf("multi %t: got %s, want %s", multi, got, want)
		}
	}
}

// Checking the condition of a missing mandatory node uses a temporary node that must not clear
// the recorded true condition of an implicit container around it.
func TestDummyWhenPreservesImplicitContainer(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 leaf a {type string;}
 container box {when "../a"; leaf m {when "../../a='2'"; type string; mandatory true;}}
}`)
	parsed, err := ctx.ParseWithValidation(b.FormatJSONIETF, b.ParseMode{Strict: true}, b.ValidateMode{}, []byte(`{"a:a":"1"}`))
	if err != nil {
		t.Fatalf("ParseWithValidation valid doc: %v", err)
	}
	parsed.Close()

	tree := rootTree(t, ctx, `{"a:a":"1"}`)
	if err := tree.Validate(b.ValidateMode{}); err != nil {
		t.Errorf("Validate valid doc: %v", err)
	}

	missing := rootTree(t, ctx, `{"a:a":"2"}`)
	err = missing.Validate(b.ValidateMode{})
	wantCode(t, "missing mandatory", err, b.RuleCodeValidate)
	var ve *b.ValidationErrors
	if !errors.As(err, &ve) || len(ve.Diagnostics()) == 0 ||
		ve.Diagnostics()[0].ValidationCode != b.ValidationMandatory ||
		!strings.Contains(ve.Diagnostics()[0].Message, `Mandatory node "m"`) {
		t.Errorf("missing mandatory: got %v (ve=%+v), want Mandatory node \"m\" diagnostic", err, ve)
	}
}

// Merging a temporary child into an older annotated container leaves the container old once the
// child is removed, whereas re-merging the annotation itself marks it new.
func TestMergedChildRemovedLeavesOldContainer(t *testing.T) {
	choiceCtx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;} md:annotation note {type string;}
 container c {presence "yes"; choice ch {default a;
  case a {container box {container sub {leaf x {type string;} leaf d {type string; default D;}}}}
  case b {leaf y {type string;}}}}
}`)
	for _, init := range []string{`"@":{"a:note":"M"}`, `"sub":{"@":{"a:note":"M"}}`} {
		tree := rootTree(t, choiceCtx, `{"a:c":{"box":{`+init+`}}}`)
		if err := tree.Validate(b.ValidateMode{}); err != nil {
			t.Fatal(err)
		}
		if err := tree.Merge(rootTree(t, choiceCtx, `{"a:c":{"box":{"sub":{"x":"X"}}}}`), b.MergeOpts{}); err != nil {
			t.Fatal(err)
		}
		if err := tree.RemovePath("/a:c/box/sub/x"); err != nil {
			t.Fatal(err)
		}
		val := "Y"
		if _, err := tree.NewPath("/a:c/y", &val, b.NewPathOpts{}); err != nil {
			t.Fatal(err)
		}
		if err := tree.Validate(b.ValidateMode{}); err != nil {
			t.Errorf("choice %s: Validate failed: %v", init, err)
		} else if got, want := allJSON(t, tree), `{"a:c":{"y":"Y"}}`; got != want {
			t.Errorf("choice %s: got %s, want %s", init, got, want)
		}

		// Control: re-merging the annotation itself marks it new.
		ctrl := rootTree(t, choiceCtx, `{"a:c":{"box":{`+init+`}}}`)
		if err := ctrl.Validate(b.ValidateMode{}); err != nil {
			t.Fatal(err)
		}
		if err := ctrl.Merge(rootTree(t, choiceCtx, `{"a:c":{"box":{`+init+`}}}`), b.MergeOpts{}); err != nil {
			t.Fatal(err)
		}
		if _, err := ctrl.NewPath("/a:c/y", &val, b.NewPathOpts{}); err != nil {
			t.Fatal(err)
		}
		wantCode(t, "reassert "+init, ctrl.Validate(b.ValidateMode{}), b.RuleCodeValidate)
	}

	whenCtx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;} md:annotation note {type string;}
 container c {presence "yes"; leaf on {type string;}
  container box {when "../on"; leaf x {type string;} leaf d {type string; default D;}}}
}`)
	tree := rootTree(t, whenCtx, `{"a:c":{"on":"1","box":{"@":{"a:note":"M"}}}}`)
	if err := tree.Validate(b.ValidateMode{}); err != nil {
		t.Fatal(err)
	}
	if err := tree.Merge(rootTree(t, whenCtx, `{"a:c":{"on":"1","box":{"x":"X"}}}`), b.MergeOpts{}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/a:c/box/x", "/a:c/on"} {
		if err := tree.RemovePath(p); err != nil {
			t.Fatal(err)
		}
	}
	if err := tree.Validate(b.ValidateMode{}); err != nil {
		t.Errorf("when: Validate failed: %v", err)
	} else if got, want := allJSON(t, tree), `{"a:c":{}}`; got != want {
		t.Errorf("when: got %s, want %s", got, want)
	}
}

// After a failed validation leaves two cases checked, new case-selecting data inside an older
// container/list entry or in a third case removes all older cases.
func TestValidateChoiceAfterFailedValidate(t *testing.T) {
	variants := []struct {
		name, sch, part, childPath string
	}{
		{"box", `case a {container box {leaf k {type string;} leaf x {type string;}}}`, `"box":{"k":"K"}`, "/a:c/box/x"},
		{"annotated", `case a {container box {leaf k {type string;} leaf x {type string;}}}`, `"box":{"@":{"a:note":"M"}}`, "/a:c/box/x"},
		{"row", `case a {list row {key k; leaf k {type string;} leaf x {type string;}}}`, `"row":[{"k":"K"}]`, "/a:c/row[k='K']/x"},
	}
	for _, v := range variants {
		ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;} md:annotation note {type string;}
 container c {presence "yes"; choice ch {`+v.sch+` case b {leaf y {type string;}} case d {leaf z {type string;}}}}
}`)
		for _, multi := range []bool{false, true} {
			mode := b.ValidateMode{MultiError: multi}
			val := "new"

			t1 := rootTree(t, ctx, `{"a:c":{`+v.part+`,"y":"Y"}}`)
			wantCode(t, v.name+"/child/first", t1.Validate(mode), b.RuleCodeValidate)
			if _, err := t1.NewPath(v.childPath, &val, b.NewPathOpts{}); err != nil {
				t.Fatal(err)
			}
			if err := t1.Validate(mode); err != nil {
				t.Errorf("%s/child/multi=%t: Validate failed: %v (doc=%s)", v.name, multi, err, allJSON(t, t1))
			} else if got := allJSON(t, t1); strings.Contains(got, `"y":`) || !strings.Contains(got, `"x":"new"`) {
				t.Errorf("%s/child/multi=%t: unexpected doc %s", v.name, multi, got)
			}

			t2 := rootTree(t, ctx, `{"a:c":{`+v.part+`,"y":"Y"}}`)
			wantCode(t, v.name+"/third/first", t2.Validate(mode), b.RuleCodeValidate)
			if _, err := t2.NewPath("/a:c/z", &val, b.NewPathOpts{}); err != nil {
				t.Fatal(err)
			}
			if err := t2.Validate(mode); err != nil {
				t.Errorf("%s/third/multi=%t: Validate failed: %v (doc=%s)", v.name, multi, err, allJSON(t, t2))
			} else if got, want := allJSON(t, t2), `{"a:c":{"z":"new"}}`; got != want {
				t.Errorf("%s/third/multi=%t: got %s, want %s", v.name, multi, got, want)
			}
		}
	}
}

// Merging an annotated default container from a source with defaults into a target with another
// active case does not import inactive defaults.
func TestMergeAnnotatedSourceDropsInactiveDefaults(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;} md:annotation note {type string;}
 container c {presence "yes"; choice ch {default a;
  case a {container box {container inner {leaf d {type string; default D;}}}}
  case b {leaf y {type string;}}}}
}`)
	for _, body := range []string{`"@":{"a:note":"M"}`, `"inner":{"@":{"a:note":"M"}}`} {
		dst := rootTree(t, ctx, `{"a:c":{"y":"Y"}}`)
		src := rootTree(t, ctx, `{"a:c":{"box":{`+body+`}}}`)
		if err := src.AddDefaults(b.ImplicitOpts{}); err != nil {
			t.Fatal(err)
		}
		if err := dst.Merge(src, b.MergeOpts{}); err != nil {
			t.Fatal(err)
		}
		changed, err := dst.SetValue("/a:c/box/inner/d", "wrong")
		wantCode(t, body+"/set", err, b.RuleCodeDataPath)
		if changed {
			t.Errorf("%s: SetValue unexpectedly changed inactive default", body)
		}
		if err := dst.AddDefaults(b.ImplicitOpts{}); err != nil {
			t.Fatal(err)
		}
		if got := allJSON(t, dst); strings.Contains(got, `"d"`) {
			t.Errorf("%s: inactive default present in %s", body, got)
		}
	}
}

// Opaque leaf-list and list entries stay separate by module, remain grouped into one JSON array
// even when another opaque sibling exists, and serialize XML opaque entries and annotations cleanly.
func TestOpaqueLeafListsByModuleAndOrder(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;} md:annotation note {type string;}
 container c {presence "yes";
  leaf-list t {type uint8; ordered-by user;}
  leaf n {type uint8;}
  list row {key k; ordered-by user; leaf k {type uint8;} leaf x {type string;}}}
}`, "b", `module b {yang-version 1.1; namespace "urn:b"; prefix b;
 import a {prefix a;}
 augment "/a:c" {leaf-list t {type uint8; ordered-by user;}}
}`)
	parseOpaque := func(format b.Format, doc string) *b.DataTree {
		tr, err := ctx.Parse(format, b.ParseMode{ParseOnly: true, Opaque: true}, []byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tr.Close)
		return tr
	}

	// 1. Two modules' opaque leaf-lists produce separate JSON arrays (NewPath and Merge).
	tNew := rootTree(t, ctx, `{"a:c":{}}`)
	vx, vy := "X", "Y"
	if _, err := tNew.NewPath("/a:c/t", &vx, b.NewPathOpts{Opaque: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := tNew.NewPath("/a:c/b:t", &vy, b.NewPathOpts{Opaque: true}); err != nil {
		t.Fatal(err)
	}
	if got, want := allJSON(t, tNew), `{"a:c":{"t":["X"],"b:t":["Y"]}}`; got != want {
		t.Errorf("two modules NewPath: got %s, want %s", got, want)
	}
	tDst, tSrc := rootTree(t, ctx, `{"a:c":{}}`), rootTree(t, ctx, `{"a:c":{}}`)
	if _, err := tDst.NewPath("/a:c/t", &vx, b.NewPathOpts{Opaque: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := tSrc.NewPath("/a:c/b:t", &vy, b.NewPathOpts{Opaque: true}); err != nil {
		t.Fatal(err)
	}
	if err := tDst.Merge(tSrc, b.MergeOpts{}); err != nil {
		t.Fatal(err)
	}
	if got, want := allJSON(t, tDst), `{"a:c":{"t":["X"],"b:t":["Y"]}}`; got != want {
		t.Errorf("two modules Merge: got %s, want %s", got, want)
	}

	// 2. Another opaque sibling does not split a leaf-list or list into duplicate JSON members.
	llDst := parseOpaque(b.FormatJSONIETF, `{"a:c":{"t":["X"],"n":"bad"}}`)
	if err := llDst.Merge(parseOpaque(b.FormatJSONIETF, `{"a:c":{"t":["Y"]}}`), b.MergeOpts{}); err != nil {
		t.Fatal(err)
	}
	if got, want := allJSON(t, llDst), `{"a:c":{"t":["X","Y"],"n":"bad"}}`; got != want {
		t.Errorf("grouped leaf-list Merge: got %s, want %s", got, want)
	}
	llNew := parseOpaque(b.FormatJSONIETF, `{"a:c":{"t":["X"],"n":"bad"}}`)
	if _, err := llNew.NewPath("/a:c/t", &vy, b.NewPathOpts{Opaque: true}); err != nil {
		t.Fatal(err)
	}
	if got, want := allJSON(t, llNew), `{"a:c":{"t":["X","Y"],"n":"bad"}}`; got != want {
		t.Errorf("grouped leaf-list NewPath: got %s, want %s", got, want)
	}
	rowDst := parseOpaque(b.FormatJSONIETF, `{"a:c":{"row":[{"k":"X","x":"A"}],"n":"bad"}}`)
	if err := rowDst.Merge(parseOpaque(b.FormatJSONIETF, `{"a:c":{"row":[{"k":"Y","x":"B"}]}}`), b.MergeOpts{}); err != nil {
		t.Fatal(err)
	}
	if got, want := allJSON(t, rowDst), `{"a:c":{"row":[{"k":"X","x":"A"},{"k":"Y","x":"B"}],"n":"bad"}}`; got != want {
		t.Errorf("grouped list Merge: got %s, want %s", got, want)
	}

	// 3. XML opaque leaf-list annotations (first entry unannotated) and mixed XML+NewPath array.
	xmlNotes := parseOpaque(b.FormatXML, `<c xmlns="urn:a"><t>bad</t><t xmlns:a="urn:a" a:note="W">worse</t></c>`)
	if got, want := allJSON(t, xmlNotes), `{"a:c":{"t":["bad","worse"],"@t":[null,{"a:note":"W"}]}}`; got != want {
		t.Errorf("XML opaque notes: got %s, want %s", got, want)
	}
	xmlMix := parseOpaque(b.FormatXML, `<c xmlns="urn:a"><t>bad</t></c>`)
	worse := "worse"
	if _, err := xmlMix.NewPath("/a:c/t", &worse, b.NewPathOpts{Opaque: true}); err != nil {
		t.Fatal(err)
	}
	if got, want := allJSON(t, xmlMix), `{"a:c":{"t":["bad","worse"]}}`; got != want {
		t.Errorf("XML+NewPath opaque array: got %s, want %s", got, want)
	}
}

// A new opaque node created with NewPath inside an older container of another choice case is new
// data and conflicts with new data in a second case.
func TestNewOpaqueNodeInOldCaseConflicts(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 container c {presence "yes"; choice ch {
  case a {container box {leaf p {type uint8;} leaf x {type uint8;}}}
  case b {leaf y {type uint8;}}}}
}`)
	tree := rootTree(t, ctx, `{"a:c":{"box":{"p":1}}}`)
	if err := tree.Validate(b.ValidateMode{}); err != nil {
		t.Fatal(err)
	}
	v1, bad := "1", "bad"
	if _, err := tree.NewPath("/a:c/y", &v1, b.NewPathOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := tree.NewPath("/a:c/box/x", &bad, b.NewPathOpts{Opaque: true}); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "opaque conflict", tree.Validate(b.ValidateMode{}), b.RuleCodeValidate)
	if got := allJSON(t, tree); !strings.Contains(got, `"x":"bad"`) || !strings.Contains(got, `"y":1`) {
		t.Errorf("want both cases retained, got %s", got)
	}
}

// Merge rejects distinct settled union member types that share canonical text (such as 1 vs "1")
// before mutating the target, across data, RPC requests, replies and notifications.
func TestMergeUnionMemberTypeConflict(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;} md:annotation note {type string;}
 grouping g {leaf x {type union {type uint8; type string;}}}
 container c {presence "yes"; uses g;}
 rpc r {input {uses g;} output {uses g;}}
 notification n {uses g;}
}`)
	type kind struct {
		name string
		op   *b.OpType
		open string
	}
	opReq, opRep, opNot := b.OpTypeRPC, b.OpTypeReply, b.OpTypeNotification
	for _, k := range []kind{
		{"data", nil, `{"a:c":{`},
		{"req", &opReq, `{"a:r":{`},
		{"rep", &opRep, `{"a:r":{`},
		{"not", &opNot, `{"a:n":{`},
	} {
		parse := func(body string) *b.DataTree {
			doc := k.open + body + `}}`
			if k.op != nil {
				return operationTree(t, ctx, *k.op, doc)
			}
			tr := rootTree(t, ctx, doc)
			if err := tr.Validate(b.ValidateMode{}); err != nil {
				t.Fatal(err)
			}
			return tr
		}
		for _, pair := range [][2]string{{"1", `"1"`}, {`"1"`, "1"}, {"1", "1"}} {
			dst := parse(`"x":` + pair[0])
			src := parse(`"x":` + pair[1] + `,"@x":{"a:note":"N"}`)
			before := allJSON(t, dst)
			err := dst.Merge(src, b.MergeOpts{})
			got := allJSON(t, dst)
			if pair[0] != pair[1] {
				wantCode(t, k.name+pair[0]+pair[1], err, b.RuleCodeValidate)
				if got != before {
					t.Errorf("%s %v mutated target: got %s, want %s", k.name, pair, got, before)
				}
			} else if err != nil || got != allJSON(t, src) {
				t.Errorf("%s equal union merge: err=%v got=%s want=%s", k.name, err, got, allJSON(t, src))
			}
		}
	}
}

// Changing a list entry's key marks the entry as new data so validation reports a false when
// condition instead of silently removing the rekeyed entry.
func TestSetValueListKeyMarksEntryNew(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;} md:annotation note {type string;}
 container c {presence "yes";
  leaf on {type string;}
  list e {key k; ordered-by user; when "../on";
   leaf k {type string;} leaf v {type string;}}}
}`)
	tree := rootTree(t, ctx, `{"a:c":{"on":"1","e":[{"k":"A","v":"V","@v":{"a:note":"M"}}]}}`)
	if err := tree.Validate(b.ValidateMode{}); err != nil {
		t.Fatal(err)
	}
	if changed, err := tree.SetValue("/a:c/e[k='A']/k", "B"); err != nil || !changed {
		t.Fatalf("SetValue key: changed=%v err=%v", changed, err)
	}
	if err := tree.RemovePath("/a:c/on"); err != nil {
		t.Fatal(err)
	}
	mid := allJSON(t, tree)
	wantCode(t, "rekeyed entry false when", tree.Validate(b.ValidateMode{}), b.RuleCodeValidate)
	if got := allJSON(t, tree); got != mid {
		t.Errorf("rekeyed entry dropped: got %s, want %s", got, mid)
	}
}

// An opaque direct child of a choice case counts as new data of that case, preventing
// auto-deletion of annotated siblings when another case also gets new data; after a failed
// validation, newer edits in the other case can replace the older case including its opaque node.
func TestOpaqueDirectChoiceChildPreventsCaseAutodelete(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;} md:annotation note {type string;}
 container c {presence "yes"; choice ch {
  case a {leaf z {type string;} leaf x {type uint8;}}
  case b {leaf y {type string;}}}}
}`)
	for _, how := range []string{"new", "merge"} {
		tree := rootTree(t, ctx, `{"a:c":{"z":"Z","@z":{"a:note":"M"}}}`)
		if err := tree.Validate(b.ValidateMode{}); err != nil {
			t.Fatal(err)
		}
		vy, bad := "Y", "bad"
		if _, err := tree.NewPath("/a:c/y", &vy, b.NewPathOpts{}); err != nil {
			t.Fatal(err)
		}
		if how == "new" {
			if _, err := tree.NewPath("/a:c/x", &bad, b.NewPathOpts{Opaque: true}); err != nil {
				t.Fatal(err)
			}
		} else {
			src, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{ParseOnly: true, Opaque: true}, []byte(`{"a:c":{"x":"bad"}}`))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(src.Close)
			if err := tree.Merge(src, b.MergeOpts{}); err != nil {
				t.Fatal(err)
			}
		}
		mid := allJSON(t, tree)
		wantCode(t, how+"/conflict", tree.Validate(b.ValidateMode{}), b.RuleCodeValidate)
		if got := allJSON(t, tree); got != mid {
			t.Errorf("%s: lost data on choice conflict: got %s, want %s", how, got, mid)
		}
		// After the failed validation, updating case b replaces old case a including opaque x.
		if changed, err := tree.SetValue("/a:c/y", "Y2"); err != nil || !changed {
			t.Fatalf("%s: SetValue y: changed=%v err=%v", how, changed, err)
		}
		if err := tree.Validate(b.ValidateMode{}); err != nil {
			t.Errorf("%s: second Validate failed: %v (tree=%s)", how, err, allJSON(t, tree))
		}
		if got, want := allJSON(t, tree), `{"a:c":{"y":"Y2"}}`; got != want {
			t.Errorf("%s: after retry got %s, want %s", how, got, want)
		}
	}
}

// Merge and UserOrderedList inserts drop source defaults whose when condition (or an ancestor's
// when condition) is false in the target, across data, operations and annotated containers.
func TestMergeDropsFalseConditionalDefaults(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;} md:annotation note {type string;}
 grouping g {
  leaf block {type string;}
  leaf f {type string; default "F"; when "not(../block)";}
  container box {
   when "not(../block)";
   leaf d {type string; default "D";}
   leaf-list t {type string; default "X"; default "Y";}
  }
 }
 container c {
  presence "yes";
  uses g;
  list e {
   key k; ordered-by user;
   leaf k {type string;}
   leaf cf {type string; default "CF"; when "not(../../block)";}
  }
 }
 rpc r {input {uses g;} output {uses g;}}
 notification n {uses g;}
}`)
	type kind struct {
		name   string
		op     *b.OpType
		open   string
		prefix string
		output bool
	}
	opReq, opRep, opNot := b.OpTypeRPC, b.OpTypeReply, b.OpTypeNotification
	for _, k := range []kind{
		{"data", nil, `{"a:c":{`, "/a:c/", false},
		{"req", &opReq, `{"a:r":{`, "/a:r/", false},
		{"rep", &opRep, `{"a:r":{`, "/a:r/", true},
		{"not", &opNot, `{"a:n":{`, "/a:n/", false},
	} {
		parse := func(body string) *b.DataTree {
			doc := k.open + body + `}}`
			if k.op != nil {
				return operationTree(t, ctx, *k.op, doc)
			}
			return rootTree(t, ctx, doc)
		}
		for _, srcBody := range []string{"", `"box":{"@":{"a:note":"M"}}`} {
			dst := parse(`"block":"B"`)
			src := parse(srcBody)
			if err := src.AddDefaults(b.ImplicitOpts{Output: k.output}); err != nil {
				t.Fatal(err)
			}
			if err := dst.Merge(src, b.MergeOpts{}); err != nil {
				t.Fatal(err)
			}
			for _, rel := range []string{"f", "box/d", "box/t[.='X']"} {
				changed, err := dst.SetValue(k.prefix+rel, "W")
				wantCode(t, k.name+"/"+srcBody+"/"+rel, err, b.RuleCodeDataPath)
				if changed {
					t.Errorf("%s %s %s: unexpectedly edited inactive default", k.name, srcBody, rel)
				}
			}
			got := allJSON(t, dst)
			if strings.Contains(got, `"f":`) || strings.Contains(got, `"d":`) || strings.Contains(got, `"t":`) {
				t.Errorf("%s %s: inactive default remained in %s", k.name, srcBody, got)
			}
		}
	}

	// UserOrderedList.InsertLast must likewise drop false conditional defaults from an entry.
	dst := rootTree(t, ctx, `{"a:c":{"block":"B","e":[{"k":"A"}]}}`)
	donor := rootTree(t, ctx, `{"a:c":{"e":[{"k":"B"}]}}`)
	if err := donor.AddDefaults(b.ImplicitOpts{}); err != nil {
		t.Fatal(err)
	}
	entry, err := donor.UnlinkPath("/a:c/e[k='B']")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(entry.Close)
	h, err := dst.UserOrderedListAt("/a:c/e[k='A']")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.InsertLast(entry); err != nil {
		t.Fatal(err)
	}
	changed, err := dst.SetValue("/a:c/e[k='B']/cf", "W")
	wantCode(t, "insert false conditional default", err, b.RuleCodeDataPath)
	if changed || strings.Contains(allJSON(t, dst), `"cf":`) {
		t.Errorf("insert kept false conditional default: changed=%v doc=%s", changed, allJSON(t, dst))
	}
}

// Nested XML elements inside an opaque list resolve their schema through the opaque parent
// so singleton leaf-lists/lists serialize as JSON arrays and merge by entry value.
func TestOpaqueParentNestedXMLArraysAndMerge(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;} md:annotation note {type string;}
 container c {presence "yes";
  list row {key k; ordered-by user;
   leaf k {type uint8;}
   leaf-list t {type string; ordered-by user;}
   list sub {key id; ordered-by user; leaf id {type string;}}}}
}`)
	parseXML := func(body string) *b.DataTree {
		tr, err := ctx.Parse(b.FormatXML, b.ParseMode{ParseOnly: true, Opaque: true}, []byte(`<c xmlns="urn:a" xmlns:a="urn:a">`+body+`</c>`))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tr.Close)
		return tr
	}

	single := parseXML(`<row><k>bad</k><t a:note="N">X</t><sub><id>x</id></sub></row>`)
	got := allJSON(t, single)
	if !strings.Contains(got, `"t":["X"],"@t":[{"a:note":"N"}]`) || !strings.Contains(got, `"sub":[{"id":"x"}]`) {
		t.Errorf("nested XML arrays: got %s", got)
	}

	dst := parseXML(`<row><k>bad</k><t>X</t><t>Y</t></row>`)
	src := parseXML(`<row><k>bad</k><t>X</t><t a:note="N">Y</t></row>`)
	if err := dst.Merge(src, b.MergeOpts{}); err != nil {
		t.Fatal(err)
	}
	if got, want := allJSON(t, dst), allJSON(t, src); got != want {
		t.Errorf("nested XML merge: got %s, want %s", got, want)
	}
}

// Valid XML annotations on opaque nodes serialize in JSON using their declared md:annotation type.
func TestOpaqueXMLAnnotationJSONTypes(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;}
 md:annotation level {type uint8;}
 md:annotation enabled {type boolean;}
 container c {presence "yes";
  leaf n {type uint8;}
  leaf-list t {type uint8; ordered-by user;}}
}`)
	tr, err := ctx.Parse(b.FormatXML, b.ParseMode{ParseOnly: true, Opaque: true},
		[]byte(`<c xmlns="urn:a" xmlns:a="urn:a"><n a:level="3" a:enabled="true">bad</n><t a:level="3" a:enabled="true">bad</t></c>`))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tr.Close)
	got := allJSON(t, tr)
	wantN := `"@n":{"a:level":3,"a:enabled":true}`
	wantT := `"@t":[{"a:level":3,"a:enabled":true}]`
	if !strings.Contains(got, wantN) || !strings.Contains(got, wantT) {
		t.Errorf("typed XML annotations: got %s, want %s and %s", got, wantN, wantT)
	}
}

// Opaque leaf-list entries on an RPC reply identify the output side even when the
// input defines a scalar leaf with the same name.
func TestOpaqueReplySideDetectionAndProtection(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 rpc r {
  input  { leaf x { type string; } leaf in { type string; default I; } }
  output { leaf-list x { type uint8; ordered-by user; } leaf out { type string; default O; } }
 }
}`)
	checkCode := func(err error, code b.RuleCode) bool {
		var detail *b.Error
		return errors.As(err, &detail) && detail.RuleCode() == code
	}
	newReply := func(t *testing.T) *b.DataTree {
		t.Helper()
		tr, err := ctx.ParseOp(b.FormatJSONIETF, b.OpTypeReply, []byte(`{"a:r":{}}`))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tr.Close)
		for _, val := range []string{"bad", "bad2"} {
			v := val
			if _, err := tr.NewPath("/a:r/x", &v, b.NewPathOpts{Output: true, Opaque: true}); err != nil {
				t.Fatal(err)
			}
		}
		return tr
	}

	const base = `{"a:r":{"x":["bad","bad2"]}}`
	valA := "A"

	t.Run("update input leaf refused", func(t *testing.T) {
		tr := newReply(t)
		_, err := tr.NewPath("/a:r/x", &valA, b.NewPathOpts{Update: true})
		if !checkCode(err, b.RuleCodeDataPath) || allJSON(t, tr) != base {
			t.Errorf("got err=%v doc=%s, want %s and %s", err, allJSON(t, tr), b.RuleCodeDataPath, base)
		}
	})
	t.Run("new input leaf refused", func(t *testing.T) {
		tr := newReply(t)
		_, err := tr.NewPath("/a:r/in", &valA, b.NewPathOpts{})
		if !checkCode(err, b.RuleCodeDataPath) || allJSON(t, tr) != base {
			t.Errorf("got err=%v doc=%s, want %s and %s", err, allJSON(t, tr), b.RuleCodeDataPath, base)
		}
	})
	t.Run("merge request refused", func(t *testing.T) {
		tr := newReply(t)
		req, err := ctx.ParseOp(b.FormatJSONIETF, b.OpTypeRPC, []byte(`{"a:r":{"in":"A"}}`))
		if err != nil {
			t.Fatal(err)
		}
		defer req.Close()
		err = tr.Merge(req, b.MergeOpts{})
		if !checkCode(err, b.RuleCodeValidate) || allJSON(t, tr) != base {
			t.Errorf("got err=%v doc=%s, want %s and %s", err, allJSON(t, tr), b.RuleCodeValidate, base)
		}
	})
	t.Run("slice input path refused", func(t *testing.T) {
		tr := newReply(t)
		sl, err := tr.Slice([]string{"/a:r/in"})
		if sl != nil {
			sl.Close()
		}
		if !checkCode(err, b.RuleCodeDataPath) {
			t.Errorf("got err=%v, want %s", err, b.RuleCodeDataPath)
		}
	})
	t.Run("add defaults picks output side", func(t *testing.T) {
		tr := newReply(t)
		if err := tr.AddDefaults(b.ImplicitOpts{}); err != nil {
			t.Fatal(err)
		}
		want := `{"a:r":{"out":"O","x":["bad","bad2"]}}`
		if got := allJSON(t, tr); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	})
}

// Inserting into a UserOrderedList must not drop unrelated pre-existing target defaults.
func TestUserOrderedInsertPreservesUnrelatedTargetDefaults(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 container c {presence "yes";
  leaf block {type string;}
  leaf d {type string; when "not(../block)"; default D;}
  list e {key k; ordered-by user; leaf k {type string;}}
 }
}`)
	for _, op := range []string{"first", "last", "before", "after"} {
		t.Run(op, func(t *testing.T) {
			dst, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{ParseOnly: true, Strict: true}, []byte(`{"a:c":{"e":[{"k":"A"}]}}`))
			if err != nil {
				t.Fatal(err)
			}
			defer dst.Close()
			if err := dst.AddDefaults(b.ImplicitOpts{}); err != nil {
				t.Fatal(err)
			}
			yes := "yes"
			if _, err := dst.NewPath("/a:c/block", &yes, b.NewPathOpts{}); err != nil {
				t.Fatal(err)
			}
			donor, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{ParseOnly: true, Strict: true}, []byte(`{"a:c":{"e":[{"k":"B"}]}}`))
			if err != nil {
				t.Fatal(err)
			}
			defer donor.Close()
			item, err := donor.UnlinkPath("/a:c/e[k='B']")
			if err != nil {
				t.Fatal(err)
			}
			defer item.Close()
			list, err := dst.UserOrderedListAt("/a:c/e[k='A']")
			if err != nil {
				t.Fatal(err)
			}
			switch op {
			case "first":
				err = list.InsertFirst(item)
			case "last":
				err = list.InsertLast(item)
			case "before":
				err = list.InsertBefore(0, item)
			case "after":
				err = list.InsertAfter(0, item)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := dst.RemovePath("/a:c/block"); err != nil {
				t.Fatal(err)
			}
			changed, err := dst.SetValue("/a:c/d", "W")
			if !changed || err != nil {
				t.Fatalf("SetValue(/a:c/d) = %v, %v; doc=%s", changed, err, allJSON(t, dst))
			}
			if err := dst.AddDefaults(b.ImplicitOpts{}); err != nil {
				t.Fatal(err)
			}
			if err := dst.Validate(b.ValidateMode{}); err != nil {
				t.Fatal(err)
			}
			if got := allJSON(t, dst); !strings.Contains(got, `"d":"W"`) {
				t.Errorf("got %s, want d=W", got)
			}
		})
	}
}

// Rekeying a validated list entry marks its descendants new so false when conditions
// on children are rejected by Validate rather than silently auto-deleted.
func TestSetValueListKeyMarksDescendantsNew(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;}
 md:annotation note {type string;}
 container c {presence "yes";
  list row {key k; ordered-by user;
   leaf k {type string;}
   leaf x {type string; when "../k='A'";}
  }
 }
}`)
	tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(`{"a:c":{"row":[{"k":"A","x":"V","@x":{"a:note":"M"}}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	if _, err := tr.SetValue("/a:c/row[k='A']/k", "B"); err != nil {
		t.Fatal(err)
	}
	want := `{"a:c":{"row":[{"k":"B","x":"V","@x":{"a:note":"M"}}]}}`
	err = tr.Validate(b.ValidateMode{})
	var detail *b.Error
	if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeValidate || allJSON(t, tr) != want {
		t.Errorf("Validate after rekey: err=%v doc=%s, want %s and %s", err, allJSON(t, tr), b.RuleCodeValidate, want)
	}
}

// Valid XML children inside an opaque list entry serialize in JSON_IETF according to
// their schema types and RFC 7952 container metadata placement.
func TestOpaqueParentXMLChildJSONEncoding(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;}
 md:annotation note {type string;}
 container c {presence "yes";
  list row {key k;
   leaf k {type uint8;}
   leaf s {type string;}
   leaf-list t {type string; ordered-by user;}
   container box {presence "yes"; leaf v {type string;}}
  }
 }
}`)
	cases := []struct {
		xml  string
		want string
	}{
		{`<s>0123</s>`, `"s":"0123"`},
		{`<s/>`, `"s":""`},
		{`<t>true</t>`, `"t":["true"]`},
		{`<box a:note="B"/>`, `"box":{"@":{"a:note":"B"}}`},
	}
	for _, tc := range cases {
		tr, err := ctx.Parse(b.FormatXML, b.ParseMode{ParseOnly: true, Opaque: true},
			[]byte(`<c xmlns="urn:a" xmlns:a="urn:a"><row><k>bad</k>`+tc.xml+`</row></c>`))
		if err != nil {
			t.Fatal(err)
		}
		got := allJSON(t, tr)
		tr.Close()
		if !strings.Contains(got, tc.want) {
			t.Errorf("xml=%s got=%s, want substring %s", tc.xml, got, tc.want)
		}
	}
}

// Inserting an unannotated implicit default leaf-list entry beside an existing given
// entry drops the unused default per RFC 7950 section 7.7.2.
func TestUserOrderedInsertDropsUnusedImplicitEntry(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;}
 md:annotation note {type string;}
 container c {presence "yes";
  leaf-list t {type string; ordered-by user; default A; default B;}
 }
}`)
	const want = `{"a:c":{"t":["X"],"@t":[{"a:note":"N"}]}}`
	for _, op := range []string{"first", "last", "before", "after"} {
		t.Run(op, func(t *testing.T) {
			dst, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{ParseOnly: true, Strict: true}, []byte(want))
			if err != nil {
				t.Fatal(err)
			}
			defer dst.Close()
			donor, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{ParseOnly: true, Strict: true}, []byte(`{"a:c":{}}`))
			if err != nil {
				t.Fatal(err)
			}
			defer donor.Close()
			if err := donor.AddDefaults(b.ImplicitOpts{}); err != nil {
				t.Fatal(err)
			}
			item, err := donor.UnlinkPath("/a:c/t[.='A']")
			if err != nil {
				t.Fatal(err)
			}
			defer item.Close()
			list, err := dst.UserOrderedListAt("/a:c/t[.='X']")
			if err != nil {
				t.Fatal(err)
			}
			switch op {
			case "first":
				err = list.InsertFirst(item)
			case "last":
				err = list.InsertLast(item)
			case "before":
				err = list.InsertBefore(0, item)
			case "after":
				err = list.InsertAfter(0, item)
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := allJSON(t, dst); got != want {
				t.Errorf("after insert: got %s, want %s", got, want)
			}
			changed, err := dst.SetValue("/a:c/t[.='A']", "W")
			var detail *b.Error
			if changed || !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeDataPath {
				t.Errorf("SetValue(/a:c/t[.='A']) = %v, %v; want false, %s", changed, err, b.RuleCodeDataPath)
			}
		})
	}
}

// An opaque reply scalar distinguishes output leaf from input list in both side checks and JSON output.
func TestOpaqueScalarReplySideAndJSON(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 rpc r {
  input  { list x { key k; leaf k { type string; } } leaf in { type string; default I; } }
  output { leaf x { type uint8; } leaf out { type string; default O; } }
 }
}`)
	checkCode := func(err error, code b.RuleCode) bool {
		var detail *b.Error
		return errors.As(err, &detail) && detail.RuleCode() == code
	}
	newReply := func(t *testing.T) *b.DataTree {
		t.Helper()
		tr, err := ctx.ParseOp(b.FormatJSONIETF, b.OpTypeReply, []byte(`{"a:r":{}}`))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tr.Close)
		bad := "bad"
		if _, err := tr.NewPath("/a:r/x", &bad, b.NewPathOpts{Output: true, Opaque: true}); err != nil {
			t.Fatal(err)
		}
		return tr
	}

	const base = `{"a:r":{"x":"bad"}}`
	valA := "A"

	t.Run("serialize", func(t *testing.T) {
		tr := newReply(t)
		if got := allJSON(t, tr); got != base {
			t.Errorf("got %s, want %s", got, base)
		}
	})
	t.Run("add defaults picks output side", func(t *testing.T) {
		tr := newReply(t)
		if err := tr.AddDefaults(b.ImplicitOpts{}); err != nil {
			t.Fatal(err)
		}
		want := `{"a:r":{"out":"O","x":"bad"}}`
		if got := allJSON(t, tr); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	})
	t.Run("new input leaf refused", func(t *testing.T) {
		tr := newReply(t)
		_, err := tr.NewPath("/a:r/in", &valA, b.NewPathOpts{})
		if !checkCode(err, b.RuleCodeDataPath) || allJSON(t, tr) != base {
			t.Errorf("got err=%v doc=%s, want %s and %s", err, allJSON(t, tr), b.RuleCodeDataPath, base)
		}
	})
	t.Run("slice input path refused", func(t *testing.T) {
		tr := newReply(t)
		sl, err := tr.Slice([]string{"/a:r/in"})
		if sl != nil {
			sl.Close()
		}
		if !checkCode(err, b.RuleCodeDataPath) {
			t.Errorf("got err=%v, want %s", err, b.RuleCodeDataPath)
		}
	})
	t.Run("merge request refused", func(t *testing.T) {
		tr := newReply(t)
		req, err := ctx.ParseOp(b.FormatJSONIETF, b.OpTypeRPC, []byte(`{"a:r":{"in":"A"}}`))
		if err != nil {
			t.Fatal(err)
		}
		defer req.Close()
		err = tr.Merge(req, b.MergeOpts{})
		if !checkCode(err, b.RuleCodeValidate) || allJSON(t, tr) != base {
			t.Errorf("got err=%v doc=%s, want %s and %s", err, allJSON(t, tr), b.RuleCodeValidate, base)
		}
	})
}

// Validate preserves an annotated non-presence container in a choice case when its conditional
// child is auto-deleted, while stripping defaults of the ended case.
func TestValidateKeepsAnnotatedParentWhenChildWhenBecomesFalse(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;}
 md:annotation note {type string;}
 container c {presence "yes";
  leaf on {type string;}
  choice pick {
   case a {
    container box {
     leaf n {type uint8; when "../../on";}
     leaf d {type string; default D;}
    }
   }
   case b {leaf z {type string;}}
  }
 }
}`)
	const want = `{"a:c":{"box":{"@":{"a:note":"M"}}}}`
	for _, refresh := range []bool{false, true} {
		tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true},
			[]byte(`{"a:c":{"on":"Y","box":{"@":{"a:note":"M"},"n":2}}}`))
		if err != nil {
			t.Fatal(err)
		}
		if err := tr.RemovePath("/a:c/on"); err != nil {
			tr.Close()
			t.Fatal(err)
		}
		if refresh {
			if err := tr.AddDefaults(b.ImplicitOpts{}); err != nil {
				tr.Close()
				t.Fatal(err)
			}
		}
		err = tr.Validate(b.ValidateMode{})
		got := allJSON(t, tr)
		tr.Close()
		if err != nil || got != want {
			t.Errorf("refresh=%v: err=%v doc=%s, want nil and %s", refresh, err, got, want)
		}
	}
}

// Rekeying an entry must not mark its existing target default as newly imported for later transfers.
func TestRekeyedEntryPreservesDefaultAcrossSubsequentTransfer(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 container c {presence "yes";
  leaf block {type string;}
  list e {key k; ordered-by user;
   leaf k {type string;}
   leaf v {type string; default V; when "not(../../block)";}
  }
 }
}`)
	for _, how := range []string{"first", "last", "before", "after", "merge"} {
		t.Run(how, func(t *testing.T) {
			dst, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{ParseOnly: true, Strict: true},
				[]byte(`{"a:c":{"e":[{"k":"A"}]}}`))
			if err != nil {
				t.Fatal(err)
			}
			defer dst.Close()
			if err := dst.AddDefaults(b.ImplicitOpts{}); err != nil {
				t.Fatal(err)
			}
			if ok, err := dst.SetValue("/a:c/e[k='A']/k", "K"); !ok || err != nil {
				t.Fatal(ok, err)
			}
			yes := "yes"
			if _, err := dst.NewPath("/a:c/block", &yes, b.NewPathOpts{}); err != nil {
				t.Fatal(err)
			}
			donor, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{ParseOnly: true, Strict: true},
				[]byte(`{"a:c":{"e":[{"k":"B"}]}}`))
			if err != nil {
				t.Fatal(err)
			}
			defer donor.Close()
			if how == "merge" {
				if err := dst.Merge(donor, b.MergeOpts{}); err != nil {
					t.Fatal(err)
				}
			} else {
				item, err := donor.UnlinkPath("/a:c/e[k='B']")
				if err != nil {
					t.Fatal(err)
				}
				defer item.Close()
				list, err := dst.UserOrderedListAt("/a:c/e[k='K']")
				if err != nil {
					t.Fatal(err)
				}
				switch how {
				case "first":
					err = list.InsertFirst(item)
				case "last":
					err = list.InsertLast(item)
				case "before":
					err = list.InsertBefore(0, item)
				case "after":
					err = list.InsertAfter(0, item)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := dst.RemovePath("/a:c/block"); err != nil {
				t.Fatal(err)
			}
			changed, err := dst.SetValue("/a:c/e[k='K']/v", "W")
			if !changed || err != nil {
				t.Fatalf("SetValue(/a:c/e[k='K']/v) = %v, %v; doc=%s", changed, err, allJSON(t, dst))
			}
			if err := dst.AddDefaults(b.ImplicitOpts{}); err != nil {
				t.Fatal(err)
			}
			if err := dst.Validate(b.ValidateMode{}); err != nil {
				t.Fatal(err)
			}
			if got := allJSON(t, dst); !strings.Contains(got, `"k":"K","v":"W"`) {
				t.Errorf("got %s, want k=K v=W", got)
			}
		})
	}
}

// Opaque JSON scalars inside an opaque list entry round-trip verbatim without turning into empty list objects.
func TestOpaqueParentJSONScalarsPreserved(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 container c {presence "yes";
  list row {key k;
   leaf k {type uint8;}
   list e {key id; leaf id {type uint8;}}
   leaf-list vals {type string; ordered-by user;}
   container box {presence "yes";}
  }
 }
}`)
	for _, frag := range []string{`"e":5`, `"e":"hi"`, `"vals":"hi"`, `"box":5`, `"e":[{"id":1}]`} {
		doc := `{"a:c":{"row":[{"k":"bad",` + frag + `}]}}`
		tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{ParseOnly: true, Opaque: true}, []byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		got := allJSON(t, tr)
		tr.Close()
		if got != doc {
			t.Errorf("got %s, want %s", got, doc)
		}
	}
}

// Empty XML string leaf-list entries and whitespace-only XML containers inside an opaque list serialize as valid JSON.
func TestOpaqueXMLStringLeafListAndWhitespaceContainerJSON(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;}
 md:annotation note {type string;}
 container c {presence "yes";
  list row {key k;
   leaf k {type uint8;}
   leaf-list s {type string; ordered-by user;}
   container box {presence "yes"; leaf v {type string;}}
  }
 }
}`)
	cases := []struct {
		xml  string
		want string
	}{
		{`<s>A</s><s/><s>B</s>`, `"s":["A","","B"]`},
		{`<s/><s a:note="M">ok</s>`, `"s":["","ok"],"@s":[null,{"a:note":"M"}]`},
		{`<box a:note="M">  </box>`, `"box":{"@":{"a:note":"M"}}`},
	}
	for _, tc := range cases {
		tr, err := ctx.Parse(b.FormatXML, b.ParseMode{ParseOnly: true, Opaque: true},
			[]byte(`<c xmlns="urn:a" xmlns:a="urn:a"><row><k>bad</k>`+tc.xml+`</row></c>`))
		if err != nil {
			t.Fatal(err)
		}
		got := allJSON(t, tr)
		tr.Close()
		if !json.Valid([]byte(got)) || !strings.Contains(got, tc.want) {
			t.Errorf("xml=%s got=%s valid=%v, want substring %s", tc.xml, got, json.Valid([]byte(got)), tc.want)
		}
	}
}

// Invalid XML numeric/boolean-like values and annotations are quoted as strings so JSON output stays RFC 8259 valid.
func TestOpaqueXMLInvalidTokensQuotedInJSON(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;}
 md:annotation u8 {type uint8;}
 container c {presence "yes";
  leaf u {type uint8;}
 }
}`)
	for _, val := range []string{"+300", "-01", "t", "fals", "+22"} {
		attr := ` a:u8="+300"`
		if val == "+22" {
			attr = ""
		}
		tr, err := ctx.Parse(b.FormatXML, b.ParseMode{ParseOnly: true, Opaque: true},
			[]byte(`<c xmlns="urn:a" xmlns:a="urn:a"><u`+attr+`>`+val+`</u></c>`))
		if err != nil {
			t.Fatal(err)
		}
		got := allJSON(t, tr)
		tr.Close()
		wantVal := `"u":"` + val + `"`
		if val == "+22" {
			wantVal = `"u":22`
		}
		if !json.Valid([]byte(got)) || !strings.Contains(got, wantVal) || (attr != "" && !strings.Contains(got, `"@u":{"a:u8":"+300"}`)) {
			t.Errorf("val=%s got=%s valid=%v, want %s", val, got, json.Valid([]byte(got)), wantVal)
		}
	}
}

// Newly imported conditional defaults must be evaluated against the target's effective defaults
// so transfers behave identically whether or not AddDefaults was called on the target first.
func TestTransferImportedConditionalDefaultsMatchEffectiveTarget(t *testing.T) {
	for _, neg := range []bool{false, true} {
		cond := "../../on='yes'"
		donorExtra := ""
		if neg {
			cond = "not(" + cond + ")"
			donorExtra = `"on":"no",`
		}
		ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 container c {presence "yes";
  leaf on {type string; default yes;}
  list e {key k; ordered-by user;
   leaf k {type string;}
   leaf v {type string; default V; when "`+cond+`";}
  }
 }
}`)
		for _, how := range []string{"first", "last", "before", "after", "merge"} {
			for _, pre := range []bool{false, true} {
				dst, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{ParseOnly: true, Strict: true},
					[]byte(`{"a:c":{"e":[{"k":"A"}]}}`))
				if err != nil {
					t.Fatal(err)
				}
				if pre {
					if err := dst.AddDefaults(b.ImplicitOpts{}); err != nil {
						dst.Close()
						t.Fatal(err)
					}
				}
				donor, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{ParseOnly: true, Strict: true},
					[]byte(`{"a:c":{`+donorExtra+`"e":[{"k":"B"}]}}`))
				if err != nil {
					dst.Close()
					t.Fatal(err)
				}
				if err := donor.AddDefaults(b.ImplicitOpts{}); err != nil {
					donor.Close()
					dst.Close()
					t.Fatal(err)
				}
				if how == "merge" {
					if err := donor.RemovePath("/a:c/on"); err != nil {
						donor.Close()
						dst.Close()
						t.Fatal(err)
					}
					err = dst.Merge(donor, b.MergeOpts{})
				} else {
					item, uerr := donor.UnlinkPath("/a:c/e[k='B']")
					if uerr != nil {
						donor.Close()
						dst.Close()
						t.Fatal(uerr)
					}
					list, lerr := dst.UserOrderedListAt("/a:c/e[k='A']")
					if lerr != nil {
						item.Close()
						donor.Close()
						dst.Close()
						t.Fatal(lerr)
					}
					switch how {
					case "first":
						err = list.InsertFirst(item)
					case "last":
						err = list.InsertLast(item)
					case "before":
						err = list.InsertBefore(0, item)
					case "after":
						err = list.InsertAfter(0, item)
					}
					item.Close()
				}
				donor.Close()
				if err != nil {
					dst.Close()
					t.Fatalf("neg=%v how=%s pre=%v transfer err=%v", neg, how, pre, err)
				}
				mid := allJSON(t, dst)
				if !pre && strings.Contains(mid, `"k":"A","v":`) {
					t.Errorf("neg=%v how=%s pre=false leaked default onto A: %s", neg, how, mid)
				}
				changed, se := dst.SetValue("/a:c/e[k='B']/v", "W")
				if err := dst.AddDefaults(b.ImplicitOpts{}); err != nil {
					dst.Close()
					t.Fatal(err)
				}
				ve := dst.Validate(b.ValidateMode{})
				end := allJSON(t, dst)
				dst.Close()
				if neg {
					var detail *b.Error
					if changed || !errors.As(se, &detail) || detail.RuleCode() != b.RuleCodeDataPath || ve != nil || strings.Contains(end, `"v":"W"`) {
						t.Errorf("neg=true how=%s pre=%v: edit=%v,%v val=%v end=%s", how, pre, changed, se, ve, end)
					}
				} else if !changed || se != nil || ve != nil || !strings.Contains(end, `"v":"W"`) {
					t.Errorf("neg=false how=%s pre=%v: edit=%v,%v val=%v end=%s", how, pre, changed, se, ve, end)
				}
			}
		}
	}
}

// Opposite-side opaque RPC children must be rejected on NewPath and Merge in both directions.
func TestOpaqueOppositeSideCollisionRefused(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 rpc r {
  input  { leaf-list x { type uint8; ordered-by user; } leaf i { type string; default I; } }
  output { leaf x { type uint8; } leaf o { type string; default O; } }
 }
}`)
	checkCode := func(err error, code b.RuleCode) bool {
		var detail *b.Error
		return errors.As(err, &detail) && detail.RuleCode() == code
	}
	newPair := func(t *testing.T) (*b.DataTree, *b.DataTree) {
		t.Helper()
		reply, err := ctx.ParseOp(b.FormatJSONIETF, b.OpTypeReply, []byte(`{"a:r":{}}`))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(reply.Close)
		req, err := ctx.ParseOp(b.FormatJSONIETF, b.OpTypeRPC, []byte(`{"a:r":{}}`))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(req.Close)
		bad, other := "bad", "other"
		if _, err := reply.NewPath("/a:r/x", &bad, b.NewPathOpts{Output: true, Opaque: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := req.NewPath("/a:r/x", &other, b.NewPathOpts{Opaque: true}); err != nil {
			t.Fatal(err)
		}
		return reply, req
	}

	const wantReply = `{"a:r":{"x":"bad"}}`
	const wantReq = `{"a:r":{"x":["other"]}}`

	t.Run("write input opaque into reply", func(t *testing.T) {
		reply, _ := newPair(t)
		other := "other"
		_, err := reply.NewPath("/a:r/x", &other, b.NewPathOpts{Opaque: true})
		if !checkCode(err, b.RuleCodeDataPath) || allJSON(t, reply) != wantReply {
			t.Errorf("err=%v doc=%s, want %s and %s", err, allJSON(t, reply), b.RuleCodeDataPath, wantReply)
		}
	})
	t.Run("write output opaque into request", func(t *testing.T) {
		_, req := newPair(t)
		bad := "bad"
		_, err := req.NewPath("/a:r/x", &bad, b.NewPathOpts{Output: true, Opaque: true})
		if !checkCode(err, b.RuleCodeDataPath) || allJSON(t, req) != wantReq {
			t.Errorf("err=%v doc=%s, want %s and %s", err, allJSON(t, req), b.RuleCodeDataPath, wantReq)
		}
	})
	t.Run("merge request into reply", func(t *testing.T) {
		reply, req := newPair(t)
		err := reply.Merge(req, b.MergeOpts{})
		if !checkCode(err, b.RuleCodeValidate) || allJSON(t, reply) != wantReply || allJSON(t, req) != wantReq {
			t.Errorf("err=%v reply=%s req=%s", err, allJSON(t, reply), allJSON(t, req))
		}
	})
	t.Run("merge reply into request", func(t *testing.T) {
		reply, req := newPair(t)
		err := req.Merge(reply, b.MergeOpts{})
		if !checkCode(err, b.RuleCodeValidate) || allJSON(t, reply) != wantReply || allJSON(t, req) != wantReq {
			t.Errorf("err=%v reply=%s req=%s", err, allJSON(t, reply), allJSON(t, req))
		}
	})
}

// An input anydata node cannot match an opaque scalar leaf, so an opaque reply leaf selects output.
func TestOpaqueReplyLeafVersusInputAnydataSide(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 rpc r {
  input  { anydata x; leaf i { type string; default I; } }
  output { leaf x { type uint8; } leaf o { type string; default O; } }
 }
}`)
	checkCode := func(err error, code b.RuleCode) bool {
		var detail *b.Error
		return errors.As(err, &detail) && detail.RuleCode() == code
	}
	newReply := func(t *testing.T) *b.DataTree {
		t.Helper()
		tr, err := ctx.ParseOp(b.FormatJSONIETF, b.OpTypeReply, []byte(`{"a:r":{}}`))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tr.Close)
		bad := "bad"
		if _, err := tr.NewPath("/a:r/x", &bad, b.NewPathOpts{Output: true, Opaque: true}); err != nil {
			t.Fatal(err)
		}
		return tr
	}
	const base = `{"a:r":{"x":"bad"}}`
	valA := "A"

	t.Run("add defaults picks output", func(t *testing.T) {
		tr := newReply(t)
		if err := tr.AddDefaults(b.ImplicitOpts{}); err != nil {
			t.Fatal(err)
		}
		want := `{"a:r":{"o":"O","x":"bad"}}`
		if got := allJSON(t, tr); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	})
	t.Run("new input leaf refused", func(t *testing.T) {
		tr := newReply(t)
		_, err := tr.NewPath("/a:r/i", &valA, b.NewPathOpts{})
		if !checkCode(err, b.RuleCodeDataPath) || allJSON(t, tr) != base {
			t.Errorf("err=%v doc=%s", err, allJSON(t, tr))
		}
	})
	t.Run("slice input path refused", func(t *testing.T) {
		tr := newReply(t)
		sl, err := tr.Slice([]string{"/a:r/i"})
		if sl != nil {
			sl.Close()
		}
		if !checkCode(err, b.RuleCodeDataPath) {
			t.Errorf("err=%v, want %s", err, b.RuleCodeDataPath)
		}
	})
	t.Run("merge request refused", func(t *testing.T) {
		tr := newReply(t)
		req, err := ctx.ParseOp(b.FormatJSONIETF, b.OpTypeRPC, []byte(`{"a:r":{"i":"A"}}`))
		if err != nil {
			t.Fatal(err)
		}
		defer req.Close()
		err = tr.Merge(req, b.MergeOpts{})
		if !checkCode(err, b.RuleCodeValidate) || allJSON(t, tr) != base {
			t.Errorf("err=%v doc=%s", err, allJSON(t, tr))
		}
	})
}

// Valid anydata annotations serialize inside the anydata JSON object under "@" per RFC 7952 section 5.2.2.
func TestAnydataAnnotationPlacedInsideObject(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;}
 md:annotation note {type string;}
 container c {presence "yes"; anydata data;}
 leaf extra {type string;}
}`)
	cases := []struct {
		name   string
		format b.Format
		input  string
		want   string
	}{
		{"empty json", b.FormatJSONIETF, `{"a:c":{"data":{"@":{"a:note":"M"}}}}`, `{"a:c":{"data":{"@":{"a:note":"M"}}}}`},
		{"empty xml", b.FormatXML, `<c xmlns="urn:a" xmlns:a="urn:a"><data a:note="M"/></c>`, `{"a:c":{"data":{"@":{"a:note":"M"}}}}`},
		{"non-empty json", b.FormatJSONIETF, `{"a:c":{"data":{"@":{"a:note":"M"},"a:extra":"V"}}}`, `{"a:c":{"data":{"@":{"a:note":"M"},"extra":"V"}}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr, err := ctx.Parse(tc.format, b.ParseMode{Strict: true}, []byte(tc.input))
			if err != nil {
				t.Fatal(err)
			}
			defer tr.Close()
			got := allJSON(t, tr)
			sl, err := tr.Slice([]string{"/a:c/data"})
			if err != nil {
				t.Fatal(err)
			}
			defer sl.Close()
			sliced := allJSON(t, sl)
			if got != tc.want || sliced != tc.want {
				t.Errorf("got=%s sliced=%s, want %s", got, sliced, tc.want)
			}
		})
	}
}

// Inside an opaque list entry, JSON empty leaf-lists keep their outer array, XML empty/whitespace
// anydata nodes serialize as objects with "@" metadata, and anyxml annotations stay sibling "@doc".
func TestOpaqueListEntryEmptyLeafListAnydataAndAnyxmlJSON(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;}
 md:annotation note {type string;}
 container c {presence "yes";
  list row {key k;
   leaf k {type uint8;}
   leaf-list z {type empty; ordered-by user;}
   anydata data;
   anyxml doc;
  }
 }
}`)
	cases := []struct {
		name   string
		format b.Format
		input  string
		want   string
	}{
		{"json empty leaf-list", b.FormatJSONIETF, `{"a:c":{"row":[{"k":"bad","z":[[null]]}]}}`, `"z":[[null]]`},
		{"xml empty anydata", b.FormatXML, `<c xmlns="urn:a" xmlns:a="urn:a"><row><k>bad</k><data a:note="M"/></row></c>`, `"data":{"@":{"a:note":"M"}}`},
		{"xml whitespace anydata", b.FormatXML, `<c xmlns="urn:a" xmlns:a="urn:a"><row><k>bad</k><data a:note="M">  </data></row></c>`, `"data":{"@":{"a:note":"M"}}`},
		{"json anyxml sibling meta", b.FormatJSONIETF, `{"a:c":{"row":[{"k":"bad","doc":{},"@doc":{"a:note":"M"}}]}}`, `"doc":{},"@doc":{"a:note":"M"}`},
		{"xml anyxml sibling meta", b.FormatXML, `<c xmlns="urn:a" xmlns:a="urn:a"><row><k>bad</k><doc a:note="M"><x>foo</x></doc></row></c>`, `"doc":{"x":"foo"},"@doc":{"a:note":"M"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr, err := ctx.Parse(tc.format, b.ParseMode{ParseOnly: true, Opaque: true}, []byte(tc.input))
			if err != nil {
				t.Fatal(err)
			}
			defer tr.Close()
			got := allJSON(t, tr)
			sl, err := tr.Slice([]string{"/"})
			if err != nil {
				t.Fatal(err)
			}
			defer sl.Close()
			sliced := allJSON(t, sl)
			want := `{"a:c":{"row":[{"k":"bad",` + tc.want + `}]}}`
			if got != want || sliced != want {
				t.Errorf("got=%s sliced=%s, want %s", got, sliced, want)
			}
		})
	}
}

// Explicit side on opaque scalar leaves in an RPC must be preserved across NewPath, Merge,
// Slice, and AddDefaults even when both input and output define scalar leaves of the same name.
func TestOpaqueExplicitSideScalarLeaves(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 rpc r {
  input  { leaf x { type boolean; } leaf i { type string; default I; } }
  output { leaf x { type uint8; }   leaf o { type string; default O; } }
 }
}`)
	makePair := func(t *testing.T) (reply, req *b.DataTree) {
		t.Helper()
		var err error
		reply, err = ctx.ParseOp(b.FormatJSONIETF, b.OpTypeReply, []byte(`{"a:r":{}}`))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(reply.Close)
		req, err = ctx.ParseOp(b.FormatJSONIETF, b.OpTypeRPC, []byte(`{"a:r":{}}`))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(req.Close)
		badOut, badIn := "true", "7"
		if _, err = reply.NewPath("/a:r/x", &badOut, b.NewPathOpts{Output: true, Opaque: true}); err != nil {
			t.Fatal(err)
		}
		if _, err = req.NewPath("/a:r/x", &badIn, b.NewPathOpts{Opaque: true}); err != nil {
			t.Fatal(err)
		}
		return reply, req
	}

	t.Run("input update refused on opaque reply", func(t *testing.T) {
		reply, _ := makePair(t)
		before := allJSON(t, reply)
		v := "false"
		_, err := reply.NewPath("/a:r/x", &v, b.NewPathOpts{Update: true})
		var detail *b.Error
		if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeDataPath {
			t.Fatalf("got %v, want CAMBIUM_E0006", err)
		}
		if got := allJSON(t, reply); got != before {
			t.Fatalf("reply mutated: got %s, want %s", got, before)
		}
	})

	t.Run("output update refused on opaque request", func(t *testing.T) {
		_, req := makePair(t)
		before := allJSON(t, req)
		v := "8"
		_, err := req.NewPath("/a:r/x", &v, b.NewPathOpts{Output: true, Update: true})
		var detail *b.Error
		if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeDataPath {
			t.Fatalf("got %v, want CAMBIUM_E0006", err)
		}
		if got := allJSON(t, req); got != before {
			t.Fatalf("req mutated: got %s, want %s", got, before)
		}
	})

	t.Run("merge refused both ways", func(t *testing.T) {
		for _, reverse := range []bool{false, true} {
			reply, req := makePair(t)
			beforeR, beforeQ := allJSON(t, reply), allJSON(t, req)
			var err error
			if reverse {
				err = req.Merge(reply, b.MergeOpts{})
			} else {
				err = reply.Merge(req, b.MergeOpts{})
			}
			var detail *b.Error
			if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeValidate {
				t.Fatalf("reverse=%v: got %v, want CAMBIUM_E0003", reverse, err)
			}
			if allJSON(t, reply) != beforeR || allJSON(t, req) != beforeQ {
				t.Fatalf("reverse=%v: trees mutated: reply=%s req=%s", reverse, allJSON(t, reply), allJSON(t, req))
			}
		}
	})

	t.Run("opposite side NewPath Slice and AddDefaults", func(t *testing.T) {
		reply, req := makePair(t)
		v := "V"
		_, err := reply.NewPath("/a:r/i", &v, b.NewPathOpts{})
		var detail *b.Error
		if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeDataPath {
			t.Fatalf("reply NewPath input: got %v, want CAMBIUM_E0006", err)
		}
		if sub, err := reply.Slice([]string{"/a:r/i"}); !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeDataPath {
			if sub != nil {
				sub.Close()
			}
			t.Fatalf("reply Slice input: got %v, want CAMBIUM_E0006", err)
		}
		if err := reply.AddDefaults(b.ImplicitOpts{}); err != nil {
			t.Fatal(err)
		}
		if got := allJSON(t, reply); got != `{"a:r":{"o":"O","x":"true"}}` {
			t.Fatalf("reply AddDefaults = %s, want output default", got)
		}
		if sub, err := req.Slice([]string{"/a:r/o"}); !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeDataPath {
			if sub != nil {
				sub.Close()
			}
			t.Fatalf("req Slice output: got %v, want CAMBIUM_E0006", err)
		}
		if err := req.AddDefaults(b.ImplicitOpts{}); err != nil {
			t.Fatal(err)
		}
		if got := allJSON(t, req); got != `{"a:r":{"i":"I","x":"7"}}` {
			t.Fatalf("req AddDefaults = %s, want input default", got)
		}
	})
}

// Transferring conditional defaults into a target with stale deselected choice defaults or partial
// implicit leaf-lists must match transferring into a target without prior AddDefaults.
func TestTransferImportedDefaultsWithDeselectedChoiceAndPartialLeafList(t *testing.T) {
	for _, kind := range []string{"deselected-active", "deselected-inactive", "partial-leaflist"} {
		control := `choice pick { default a; case a { leaf on { type string; default yes; } } case b { leaf off { type string; } } }`
		cond := `../../on='yes'`
		extra := ""
		switch kind {
		case "deselected-active":
			cond = `not(` + cond + `)`
			extra = `"off":"F",`
		case "partial-leaflist":
			control = `leaf-list t { type string; ordered-by user; default A; default B; }`
			cond = `../../t='A'`
		}
		ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 container c { presence "yes"; `+control+`
  list e { key k; ordered-by user;
   leaf k { type string; }
   leaf x { type string; default X; when "`+cond+`"; }
  }
 }
}`)
		wantEditable := kind != "deselected-inactive"
		for _, how := range []string{"first", "last", "before", "after", "merge"} {
			for _, pre := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/pre=%t", kind, how, pre), func(t *testing.T) {
					dst, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(`{"a:c":{"e":[{"k":"A"}]}}`))
					if err != nil {
						t.Fatal(err)
					}
					defer dst.Close()
					if pre {
						if err := dst.AddDefaults(b.ImplicitOpts{}); err != nil {
							t.Fatal(err)
						}
					}
					if kind == "partial-leaflist" {
						if pre {
							if err := dst.RemovePath("/a:c/t[.='A']"); err != nil {
								t.Fatal(err)
							}
						}
					} else {
						f := "F"
						if _, err := dst.NewPath("/a:c/off", &f, b.NewPathOpts{}); err != nil {
							t.Fatal(err)
						}
					}
					src, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(`{"a:c":{`+extra+`"e":[{"k":"B"}]}}`))
					if err != nil {
						t.Fatal(err)
					}
					defer src.Close()
					if err := src.AddDefaults(b.ImplicitOpts{}); err != nil {
						t.Fatal(err)
					}
					if how == "merge" {
						sub, err := src.Slice([]string{"/a:c/e[k='B']"})
						if err != nil {
							t.Fatal(err)
						}
						defer sub.Close()
						if err := dst.Merge(sub, b.MergeOpts{}); err != nil {
							t.Fatal(err)
						}
					} else {
						entry, err := src.UnlinkPath("/a:c/e[k='B']")
						if err != nil {
							t.Fatal(err)
						}
						defer entry.Close()
						list, err := dst.UserOrderedListAt("/a:c/e[k='A']")
						if err != nil {
							t.Fatal(err)
						}
						switch how {
						case "first":
							err = list.InsertFirst(entry)
						case "last":
							err = list.InsertLast(entry)
						case "before":
							err = list.InsertBefore(0, entry)
						case "after":
							err = list.InsertAfter(0, entry)
						}
						if err != nil {
							t.Fatal(err)
						}
					}
					changed, se := dst.SetValue("/a:c/e[k='B']/x", "W")
					if err := dst.AddDefaults(b.ImplicitOpts{}); err != nil {
						t.Fatal(err)
					}
					ve := dst.Validate(b.ValidateMode{})
					end := allJSON(t, dst)
					var detail *b.Error
					if wantEditable {
						if !changed || se != nil || ve != nil || !strings.Contains(end, `"k":"B","x":"W"`) {
							t.Errorf("want editable=true: edit=%v,%v val=%v end=%s", changed, se, ve, end)
						}
					} else if changed || !errors.As(se, &detail) || detail.RuleCode() != b.RuleCodeDataPath || ve != nil || strings.Contains(end, `"x":"W"`) {
						t.Errorf("want editable=false: edit=%v,%v val=%v end=%s", changed, se, ve, end)
					}
				})
			}
		}
	}
}

// Annotated opaque anyxml arrays keep valid JSON with a single sibling "@doc" object,
// and opaque anyxml JSON null values round-trip as null rather than empty strings.
func TestOpaqueAnyxmlArrayAnnotationsAndNullJSON(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;}
 md:annotation note {type string;}
 container c { presence "yes";
  list row { key k;
   leaf k { type uint8; }
   anyxml doc;
  }
 }
}`)
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{"object array", `"doc":[{"x":"X"}],"@doc":{"a:note":"M"}`, `"doc":[{"x":"X"}],"@doc":{"a:note":"M"}`},
		{"multi object array", `"doc":[{"x":"X"},{"y":"Y"}],"@doc":{"a:note":"M"}`, `"doc":[{"x":"X"},{"y":"Y"}],"@doc":{"a:note":"M"}`},
		{"meta before object array", `"@doc":{"a:note":"M"},"doc":[{"x":"X"}]`, `"doc":[{"x":"X"}],"@doc":{"a:note":"M"}`},
		{"string array", `"doc":["A","B"],"@doc":{"a:note":"M"}`, `"doc":["A","B"],"@doc":{"a:note":"M"}`},
		{"standalone null", `"doc":null`, `"doc":null`},
		{"array with middle null", `"doc":[true,null,true]`, `"doc":[true,null,true]`},
		{"array with leading null", `"doc":[null,true]`, `"doc":[null,true]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := `{"a:c":{"row":[{"k":"bad",` + tc.input + `}]}}`
			want := `{"a:c":{"row":[{"k":"bad",` + tc.want + `}]}}`
			tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{ParseOnly: true, Opaque: true}, []byte(doc))
			if err != nil {
				t.Fatal(err)
			}
			defer tr.Close()
			got := allJSON(t, tr)
			sl, err := tr.Slice([]string{"/"})
			if err != nil {
				t.Fatal(err)
			}
			defer sl.Close()
			sliced := allJSON(t, sl)
			if !json.Valid([]byte(got)) || got != want || sliced != want {
				t.Errorf("valid=%t got=%s sliced=%s, want %s", json.Valid([]byte(got)), got, sliced, want)
			}
		})
	}
}

// Merging identical opaque/typed anyxml arrays and scalars must preserve whole values,
// and diffing distinct typed anyxml values (including JSON null vs "" and [1,2] vs "[1,2]")
// must compare both sides safely and distinguish JSON types.
func TestMergeOpaqueAnyxmlArrays(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;}
 md:annotation note {type string;}
 container c { presence "yes";
  anyxml doc;
  list row { key k;
   leaf k { type uint8; }
   anyxml doc;
  }
 }
}`)
	for _, tc := range []struct {
		name, body string
	}{
		{"same object array", `[{"x":1},{"x":2}]`},
		{"same disjoint object array", `[{"x":1},{"y":2}]`},
		{"same scalar array", `[1,2,3]`},
		{"same leading null array", `[null,true]`},
		{"same null", `null`},
		{"same empty object", `{}`},
	} {
		for _, k := range []string{`"bad"`, "1"} {
			t.Run("merge/"+tc.name+"/"+k, func(t *testing.T) {
				doc := `{"a:c":{"row":[{"k":` + k + `,"doc":` + tc.body + `}]}}`
				dst, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{ParseOnly: true, Opaque: true}, []byte(doc))
				if err != nil {
					t.Fatal(err)
				}
				defer dst.Close()
				src, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{ParseOnly: true, Opaque: true}, []byte(doc))
				if err != nil {
					t.Fatal(err)
				}
				defer src.Close()
				if err := dst.Merge(src, b.MergeOpts{}); err != nil {
					t.Fatal(err)
				}
				gotDst, gotSrc := allJSON(t, dst), allJSON(t, src)
				if gotDst != doc || gotSrc != doc {
					t.Errorf("dst=%s, src=%s, want both %s", gotDst, gotSrc, doc)
				}
				if k == "1" {
					diff, err := dst.Diff(src, b.DiffOpts{})
					if err != nil {
						t.Fatal(err)
					}
					defer diff.Close()
					if edits := diff.Edits(); len(edits) != 0 {
						t.Errorf("identical anyxml diff got %d edits, want 0", len(edits))
					}
				}
			})
		}
	}
	for _, tc := range []struct {
		name, dstBody, srcBody string
	}{
		{"replace array", `[{"x":1},{"x":2}]`, `[{"z":9}]`},
		{"array vs string same text", `[1,2]`, `"[1,2]"`},
		{"null vs empty string", `null`, `""`},
		{"empty string vs null", `""`, `null`},
		{"null vs empty object", `null`, `{}`},
		{"number vs string", `1`, `"1"`},
		{"bool vs string", `true`, `"true"`},
	} {
		t.Run("diff/"+tc.name, func(t *testing.T) {
			dstDoc := `{"a:c":{"row":[{"k":1,"doc":` + tc.dstBody + `}]}}`
			srcDoc := `{"a:c":{"row":[{"k":1,"doc":` + tc.srcBody + `}]}}`
			dst, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(dstDoc))
			if err != nil {
				t.Fatal(err)
			}
			defer dst.Close()
			src, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(srcDoc))
			if err != nil {
				t.Fatal(err)
			}
			defer src.Close()
			diff, err := dst.Diff(src, b.DiffOpts{})
			if err != nil {
				t.Fatal(err)
			}
			defer diff.Close()
			edits := diff.Edits()
			if len(edits) != 1 || edits[0].Op() != b.DiffOpReplace || edits[0].Path() != "/a:c/row[k='1']/doc" {
				t.Errorf("got %d edits (%+v), want 1 replace at /a:c/row[k='1']/doc", len(edits), edits)
			}
		})
	}
}

// Arbitrary I-JSON anyxml payloads keep literal "@" members, escaped member names, distinct
// prefixed/unprefixed keys, and arbitrary nested/empty/mixed arrays across direct and sliced prints.
func TestAnyxmlJSONPayloadsAndEscapedMemberNames(t *testing.T) {
	ctx := constraintContext(t, "a", `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 import ietf-yang-metadata {prefix md;}
 md:annotation note {type string;}
 leaf n { type uint8; }
 container c { presence "yes";
  anyxml doc;
  list row { key k;
   leaf k { type uint8; }
   anyxml doc;
  }
 }
}`)
	for _, tc := range []struct {
		name, body, want string
		opaque           bool
	}{
		{"opaque array with literal @", `"doc":[{"@":{"a:note":"one"},"x":1},{"@":{"a:note":"two"},"x":2}]`, `"doc":[{"@":{"a:note":"one"},"x":1},{"@":{"a:note":"two"},"x":2}]`, true},
		{"strict inner @ and outer @doc", `"doc":{"@":{"a:note":"inside"}},"@doc":{"a:note":"outside"}`, `"doc":{"@":{"a:note":"inside"}},"@doc":{"a:note":"outside"}`, false},
		{"opaque inner @ and outer @doc", `"doc":{"@":{"a:note":"inside"}},"@doc":{"a:note":"outside"}`, `"doc":{"@":{"a:note":"inside"}},"@doc":{"a:note":"outside"}`, true},
		{"escaped quote in member name", `"doc":{"one\"two":"q"}`, `"doc":{"one\"two":"q"}`, false},
		{"distinct prefixed arrays", `"doc":{"a:n":[1],"n":[2]}`, `"doc":{"a:n":[1],"n":[2]}`, false},
		{"distinct prefixed scalars", `"doc":{"a:n":1,"n":2}`, `"doc":{"a:n":1,"n":2}`, false},
		{"schema leaf invalid fallback", `"doc":{"a:n":"bad","n":2}`, `"doc":{"a:n":"bad","n":2}`, false},
		{"schema leaf null fallback", `"doc":{"a:n":null,"n":2}`, `"doc":{"a:n":null,"n":2}`, false},
		{"nested leading null array", `"doc":{"x":[null,"X"]}`, `"doc":{"x":[null,"X"]}`, false},
		{"nested empty array", `"doc":{"x":[]}`, `"doc":{"x":[]}`, false},
		{"nested array of arrays", `"doc":{"x":[[1]]}`, `"doc":{"x":[[1]]}`, false},
		{"opaque empty array", `"doc":[]`, `"doc":[]`, true},
		{"opaque nested array", `"doc":[[1,2],[3]]`, `"doc":[[1,2],[3]]`, true},
		{"opaque mixed array with trailing @doc", `"doc":[{"x":"X"},"S"],"@doc":{"a:note":"M"}`, `"doc":[{"x":"X"},"S"],"@doc":{"a:note":"M"}`, true},
		{"opaque mixed array with leading @doc", `"@doc":{"a:note":"M"},"doc":[{"x":"X"},"S"]`, `"doc":[{"x":"X"},"S"],"@doc":{"a:note":"M"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inBody, wantBody := tc.body, tc.want
			if tc.opaque {
				inBody = `"row":[{"k":"bad",` + inBody + `}]`
				wantBody = `"row":[{"k":"bad",` + wantBody + `}]`
			}
			doc := `{"a:c":{` + inBody + `}}`
			want := `{"a:c":{` + wantBody + `}}`
			mode := b.ParseMode{Strict: !tc.opaque, Opaque: tc.opaque, ParseOnly: tc.opaque}
			tr, err := ctx.Parse(b.FormatJSONIETF, mode, []byte(doc))
			if err != nil {
				t.Fatalf("Parse(%s) = %v", doc, err)
			}
			defer tr.Close()
			got := allJSON(t, tr)
			sl, err := tr.Slice([]string{"/"})
			if err != nil {
				t.Fatal(err)
			}
			defer sl.Close()
			sliced := allJSON(t, sl)
			if !json.Valid([]byte(got)) || got != want || sliced != want {
				t.Errorf("valid=%t got=%s sliced=%s, want %s", json.Valid([]byte(got)), got, sliced, want)
			}
		})
	}
}

// Modeled containers/lists/leaf-lists inside JSON anyxml preserve XPath, when, XML
// round-trips, and diff/apply replacement, while non-XML names fail XML serialization
// cleanly and literal numeric strings, empty keys, and UTF-16 surrogate pairs round-trip.
func TestAnyxmlModeledSubtreesDiffXMLAndEscapes(t *testing.T) {
	const modB = `module b {
 yang-version 1.1; namespace "urn:b"; prefix b;
 container left { presence yes; leaf v { type uint8; } leaf p { type instance-identifier; } }
 container right { presence yes; leaf v { type uint8; } }
 list item { key k; leaf k { type uint8; } }
 leaf-list ps { type instance-identifier; ordered-by user; }
 leaf num { type int64; }
 leaf dec { type decimal64 { fraction-digits 3; } }
}`
	makeCtx := func(t *testing.T, body string) *b.Context {
		t.Helper()
		return constraintContext(t, "b", modB, "a", `module a {
 yang-version 1.1; namespace "urn:a"; prefix a;
 import b { prefix b; }
 import ietf-yang-metadata { prefix md; }
 md:annotation note { type string; }
 anyxml x;
 `+body+`}`)
	}

	t.Run("when_merge_and_ops", func(t *testing.T) {
		ctx := makeCtx(t, `
 grouping g {
  anyxml x;
  leaf yes { type string; default Y; when "../x/b:left/b:v=1"; }
  leaf no { type string; default N; when "not(../x/b:left/b:v=1)"; }
  leaf extra { type string; when "../x/b:left/b:v=1"; }
 }
 leaf yes { type string; default Y; when "../x/b:left/b:v=1"; }
 leaf no { type string; default N; when "not(../x/b:left/b:v=1)"; }
 leaf extra { type string; when "../x/b:left/b:v=1"; }
 rpc r { input { uses g; } output { uses g; } }
 notification n { uses g; }`)
		const xmlDoc = `<x xmlns="urn:a"><left xmlns="urn:b"><v>1</v></left></x><extra xmlns="urn:a" xmlns:a="urn:a" a:note="M">V</extra>`
		const want = `{"a:x":{"b:left":{"v":1}},"a:yes":"Y","a:extra":"V","@a:extra":{"a:note":"M"}}`
		dst, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(xmlDoc))
		if err != nil {
			t.Fatal(err)
		}
		defer dst.Close()
		src, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(`{"a:x":{"b:left":{"v":1}}}`))
		if err != nil {
			t.Fatal(err)
		}
		defer src.Close()
		if err := dst.Merge(src, b.MergeOpts{}); err != nil {
			t.Fatal(err)
		}
		if err := dst.AddDefaults(b.ImplicitOpts{}); err != nil {
			t.Fatal(err)
		}
		if err := dst.Validate(b.ValidateMode{}); err != nil {
			t.Fatal(err)
		}
		if got := allJSON(t, dst); got != want {
			t.Errorf("got %s, want %s", got, want)
		}

		opCtx := makeCtx(t, `
 grouping g {
  anyxml x;
  leaf yes { type string; default Y; when "../x/b:left/b:v=1"; }
  leaf no { type string; default N; when "not(../x/b:left/b:v=1)"; }
  leaf extra { type string; when "../x/b:left/b:v=1"; }
 }
 rpc r { input { uses g; } output { uses g; } }
 notification n { uses g; }`)
		for _, op := range []struct {
			name string
			kind b.OpType
			doc  string
			out  bool
			want string
		}{
			{"rpc-in", b.OpTypeRPC, `{"a:r":{"x":{"b:left":{"v":1}}}}`, false, `{"a:r":{"x":{"b:left":{"v":1}},"yes":"Y"}}`},
			{"rpc-out", b.OpTypeReply, `{"a:r":{"x":{"b:left":{"v":1}}}}`, true, `{"a:r":{"x":{"b:left":{"v":1}},"yes":"Y"}}`},
			{"notif", b.OpTypeNotification, `{"a:n":{"x":{"b:left":{"v":1}}}}`, false, `{"a:n":{"x":{"b:left":{"v":1}},"yes":"Y"}}`},
		} {
			t.Run(op.name, func(t *testing.T) {
				tr, err := opCtx.ParseOp(b.FormatJSONIETF, op.kind, []byte(op.doc))
				if err != nil {
					t.Fatal(err)
				}
				defer tr.Close()
				if err := tr.AddDefaults(b.ImplicitOpts{Output: op.out}); err != nil {
					t.Fatal(err)
				}
				if got := allJSON(t, tr); got != op.want {
					t.Errorf("got %s, want %s", got, op.want)
				}
			})
		}
	})

	t.Run("diff_and_apply_replace", func(t *testing.T) {
		ctx := makeCtx(t, "")
		for _, tc := range []struct{ name, from, to string }{
			{"rename", `{"b:left":{"v":1}}`, `{"b:right":{"v":1}}`},
			{"nested-type", `{"b:left":{"v":1}}`, `{"b:left":{"v":"1"}}`},
			{"nested-name", `{"b:left":{"v":1}}`, `{"b:left":{"w":1}}`},
			{"value-control", `{"b:left":{"v":1}}`, `{"b:left":{"v":2}}`},
			{"plain-name", `{"k":1}`, `{"q":1}`},
			{"plain-number", `{"k":1}`, `{"k":"1"}`},
			{"plain-bool", `{"k":true}`, `{"k":"true"}`},
			{"plain-object", `{"k":{}}`, `{"k":""}`},
			{"plain-array", `{"k":[1]}`, `{"q":[1]}`},
			{"redundant-prefix-in-container", `{"b:left":{"v":1}}`, `{"b:left":{"b:v":1}}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				oldDoc, newDoc := `{"a:x":`+tc.from+`}`, `{"a:x":`+tc.to+`}`
				dst, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(oldDoc))
				if err != nil {
					t.Fatal(err)
				}
				defer dst.Close()
				src, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(newDoc))
				if err != nil {
					t.Fatal(err)
				}
				defer src.Close()
				diff, err := dst.Diff(src, b.DiffOpts{})
				if err != nil {
					t.Fatal(err)
				}
				defer diff.Close()
				edits := diff.Edits()
				if len(edits) != 1 || edits[0].Path() != "/a:x" || edits[0].Op() != b.DiffOpReplace {
					t.Fatalf("got %d edits (%+v), want 1 replace at /a:x", len(edits), edits)
				}
				if err := dst.DiffApply(diff); err != nil {
					t.Fatal(err)
				}
				if got := allJSON(t, dst); got != newDoc {
					t.Errorf("applied = %s, want %s", got, newDoc)
				}
			})
		}
	})

	t.Run("xpath_modeled_descendants", func(t *testing.T) {
		ctx := makeCtx(t, `leaf z { type string; } anydata d; notification n { anyxml x; } rpc r { input { anyxml x; } output { anyxml x; } }`)
		for _, tc := range []struct {
			name string
			op   b.OpType
			isOp bool
			doc  string
			expr string
			want string
		}{
			{"container", 0, false, `{"a:x":{"b:left":{"v":1}}}`, "/a:x/b:left/v", "1"},
			{"deref-leaf", 0, false, `{"a:z":"target","a:x":{"b:left":{"p":"/a:z"}}}`, "deref(/a:x/b:left/p)", "target"},
			{"deref-leaflist", 0, false, `{"a:z":"target","a:x":{"b:ps":["/a:z"]}}`, "deref(/a:x/b:ps)", "target"},
			{"list", 0, false, `{"a:x":{"b:item":[{"k":1}]}}`, "/a:x/b:item[k='1']/k", "1"},
			{"in-anydata", 0, false, `{"a:d":{"a:x":{"b:left":{"v":1}}}}`, "/a:d/a:x/b:left/v", "1"},
			{"notif", b.OpTypeNotification, true, `{"a:n":{"x":{"b:left":{"v":1}}}}`, "/a:n/x/b:left/v", "1"},
			{"rpc-in", b.OpTypeRPC, true, `{"a:r":{"x":{"b:left":{"v":1}}}}`, "/a:r/x/b:left/v", "1"},
			{"rpc-out", b.OpTypeReply, true, `{"a:r":{"x":{"b:left":{"v":1}}}}`, "/a:r/x/b:left/v", "1"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var tr *b.DataTree
				var err error
				if tc.isOp {
					tr, err = ctx.ParseOp(b.FormatJSONIETF, tc.op, []byte(tc.doc))
				} else {
					tr, err = ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(tc.doc))
				}
				if err != nil {
					t.Fatal(err)
				}
				defer tr.Close()
				set, err := tr.Select(tc.expr)
				if err != nil {
					t.Fatal(err)
				}
				nodes := set.Iter()
				if len(nodes) != 1 {
					t.Fatalf("Select(%q) got %d nodes, want 1", tc.expr, len(nodes))
				}
				got, _, err := nodes[0].ValueStr()
				if err != nil || got != tc.want {
					t.Errorf("Select(%q) = %q (%v), want %q", tc.expr, got, err, tc.want)
				}
			})
		}
	})

	t.Run("xml_roundtrip_and_non_xml_error", func(t *testing.T) {
		ctx := makeCtx(t, "")
		for _, doc := range []string{`{"a:x":{"b:left":{"v":1}}}`, `{"a:x":{"b:item":[{"k":1}]}}`} {
			tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(doc))
			if err != nil {
				t.Fatal(err)
			}
			out, err := tr.Serialize(b.FormatXML, b.SerializeFlags{Shrink: true})
			tr.Close()
			if err != nil {
				t.Fatalf("Serialize XML(%s) = %v", doc, err)
			}
			again, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, out)
			if err != nil {
				t.Fatalf("Parse XML(%s) = %v", out, err)
			}
			got := allJSON(t, again)
			again.Close()
			if got != doc {
				t.Errorf("%s -> %s -> %s, want %s", doc, out, got, doc)
			}
		}
		for _, badXML := range []string{
			`{"a:x":{"b:left":{"v":1},"@":{"a:note":"X"}}}`,
			`{"a:x":{"":0}}`,
			`{"a:x":{"one\"two":"q"}}`,
			`{"a:x":{"k":[1,2]}}`,
		} {
			tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(badXML))
			if err != nil {
				t.Fatalf("Parse(%s) = %v", badXML, err)
			}
			out, err := tr.Serialize(b.FormatXML, b.SerializeFlags{Shrink: true})
			tr.Close()
			if err == nil {
				t.Errorf("Serialize XML(%s) succeeded with %q, want error", badXML, out)
			}
		}
	})

	t.Run("literal_strings_empty_key_and_surrogates", func(t *testing.T) {
		ctx := makeCtx(t, "")
		for _, tc := range []struct{ name, body string }{
			{"int64", `{"b:num":"00012"}`},
			{"decimal", `{"b:dec":"3.000"}`},
			{"empty-key", `{"":0}`},
			{"empty-list", `{"b:item":[]}`},
			{"empty-leaflist", `{"b:ps":[]}`},
			{"surrogate-pair", `{"k":"\ud834\udd1e"}`},
			{"unicode-direct", `{"k":"𝄞"}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				doc := `{"a:x":` + tc.body + `}`
				tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(doc))
				if err != nil {
					t.Fatalf("Parse(%s) = %v", doc, err)
				}
				defer tr.Close()
				sl, err := tr.Slice([]string{"/a:x"})
				if err != nil {
					t.Fatal(err)
				}
				defer sl.Close()
				for _, x := range []*b.DataTree{tr, sl} {
					got := allJSON(t, x)
					var wantVal, gotVal any
					if json.Unmarshal([]byte(doc), &wantVal) != nil || json.Unmarshal([]byte(got), &gotVal) != nil || !reflect.DeepEqual(wantVal, gotVal) {
						t.Errorf("got %s, want %s", got, doc)
					}
				}
			})
		}
	})
}

func TestAnyxmlEmptyLeavesLeafListNotesLYBAndUnion(t *testing.T) {
	const modB = `module b {
 yang-version 1.1; namespace "urn:b"; prefix b;
 leaf e { type empty; }
 leaf-list ee { type empty; }
 container box { presence yes; leaf e { type empty; } }
 list item { key k; leaf k { type uint8; } leaf v { type string; } }
 leaf-list ns { type uint8; }
 list s { key k; leaf k { type int64; } }
 list d { key k; leaf k { type decimal64 { fraction-digits 3; } } }
 leaf ux { type union { type uint8; type string; } }
 anydata data;
 identity base;
 identity local { base base; }
 leaf id { type identityref { base base; } }
 leaf path { type instance-identifier { require-instance false; } }
}`
	makeCtx := func(t *testing.T, body string) *b.Context {
		t.Helper()
		return constraintContext(t, "b", modB, "a", `module a {
 yang-version 1.1; namespace "urn:a"; prefix a;
 import b { prefix b; }
 import ietf-yang-metadata { prefix md; }
 md:annotation note { type string; }
 `+body+`}`)
	}
	jsonNoMount := func(t *testing.T, tr *b.DataTree, wd b.WithDefaults) string {
		t.Helper()
		raw, err := tr.Serialize(b.FormatJSONIETF, b.SerializeFlags{Siblings: true, Shrink: true, WithDefaults: wd})
		if err != nil {
			t.Fatalf("Serialize JSON = %v", err)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err == nil {
			delete(m, "ietf-yang-schema-mount:schema-mounts")
			if out, err := json.Marshal(m); err == nil {
				return string(out)
			}
		}
		return string(raw)
	}
	shrinkJSON := func(t *testing.T, tr *b.DataTree) string {
		t.Helper()
		raw, err := tr.Serialize(b.FormatJSONIETF, b.SerializeFlags{Siblings: true, Shrink: true})
		if err != nil {
			t.Fatalf("Serialize JSON = %v", err)
		}
		s := string(raw)
		s = strings.ReplaceAll(s, `,"ietf-yang-schema-mount:schema-mounts":{}`, "")
		s = strings.ReplaceAll(s, `"ietf-yang-schema-mount:schema-mounts":{},`, "")
		s = strings.ReplaceAll(s, `"ietf-yang-schema-mount:schema-mounts":{}`, "")
		return s
	}

	t.Run("empty_leaves_in_anyxml", func(t *testing.T) {
		for _, tc := range []struct{ step, xml, member string }{
			{"b:e", `<e xmlns="urn:b"/>`, `"b:e":[null]`},
			{"b:ee", `<ee xmlns="urn:b"/>`, `"b:ee":[[null]]`},
			{"b:box/b:e", `<box xmlns="urn:b"><e/></box>`, `"b:box":{"e":[null]}`},
		} {
			t.Run(tc.step, func(t *testing.T) {
				ctx := makeCtx(t, `
 grouping g {
  anyxml x;
  leaf yes { type string; default Y; when "../x/`+tc.step+`"; }
  leaf extra { type string; when "../x/`+tc.step+`"; }
 }
 uses g;
 rpc r { input { uses g; } output { uses g; } }
 notification n { uses g; }`)
				for _, mode := range []string{"parse", "request", "reply", "nt"} {
					t.Run(mode, func(t *testing.T) {
						doc := `{"a:x":{` + tc.member + `}}`
						path := "/a:x/" + strings.ReplaceAll(tc.step, "/b:", "/")
						var (
							tr  *b.DataTree
							err error
						)
						switch mode {
						case "parse":
							tr, err = ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(doc))
						case "request":
							doc = `{"a:r":{"x":{` + tc.member + `}}}`
							path = "/a:r/x/" + strings.ReplaceAll(tc.step, "/b:", "/")
							tr, err = ctx.ParseOp(b.FormatJSONIETF, b.OpTypeRPC, []byte(doc))
						case "reply":
							doc = `{"a:r":{"x":{` + tc.member + `}}}`
							path = "/a:r/x/" + strings.ReplaceAll(tc.step, "/b:", "/")
							tr, err = ctx.ParseOp(b.FormatJSONIETF, b.OpTypeReply, []byte(doc))
						case "nt":
							doc = `{"a:n":{"x":{` + tc.member + `}}}`
							path = "/a:n/x/" + strings.ReplaceAll(tc.step, "/b:", "/")
							tr, err = ctx.ParseOp(b.FormatJSONIETF, b.OpTypeNotification, []byte(doc))
						}
						if err != nil {
							t.Fatalf("parse(%s) = %v", mode, err)
						}
						defer tr.Close()
						sel, err := tr.Select(path)
						if err != nil || sel.Len() != 1 {
							t.Errorf("Select(%s) = %d, %v; want 1, nil", path, sel.Len(), err)
						}
						if _, err := tr.Serialize(b.FormatXML, b.SerializeFlags{Shrink: true}); err != nil {
							t.Errorf("Serialize XML = %v; want nil", err)
						}
						if err := tr.AddDefaults(b.ImplicitOpts{Output: mode == "reply"}); err != nil {
							t.Fatalf("AddDefaults = %v", err)
						}
						got := jsonNoMount(t, tr, b.WithDefaultsAll)
						if !strings.Contains(got, `"yes":"Y"`) && !strings.Contains(got, `"a:yes":"Y"`) {
							t.Errorf("AddDefaults = %s; want default Y", got)
						}
					})
				}

				t.Run("merge_equivalent_xml_and_json", func(t *testing.T) {
					xmlDoc := `<x xmlns="urn:a">` + tc.xml + `</x><extra xmlns="urn:a" xmlns:a="urn:a" a:note="M">V</extra>`
					dst, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(xmlDoc))
					if err != nil {
						t.Fatal(err)
					}
					defer dst.Close()
					before := jsonNoMount(t, dst, b.WithDefaultsAll)
					src, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(`{"a:x":{`+tc.member+`}}`))
					if err != nil {
						t.Fatal(err)
					}
					defer src.Close()
					if err := dst.Merge(src, b.MergeOpts{}); err != nil {
						t.Fatal(err)
					}
					if err := dst.AddDefaults(b.ImplicitOpts{}); err != nil {
						t.Fatal(err)
					}
					afterAdd := jsonNoMount(t, dst, b.WithDefaultsAll)
					if err := dst.Validate(b.ValidateMode{}); err != nil {
						t.Fatalf("Validate = %v", err)
					}
					afterVal := jsonNoMount(t, dst, b.WithDefaultsAll)
					if !strings.Contains(before, `"a:note":"M"`) || !strings.Contains(before, `"a:yes":"Y"`) || afterAdd != before || afterVal != before {
						t.Errorf("before=%s afterAdd=%s afterVal=%s", before, afterAdd, afterVal)
					}
				})
			})
		}
	})

	t.Run("leaflist_positional_annotations", func(t *testing.T) {
		ctx := makeCtx(t, `container c { presence yes; leaf-list ns { type uint8; default 8; default 9; } }`)
		const wantTop = `{"b:ns":[1,2],"@b:ns":[{"a:note":"one"},{"a:note":"two"}]}`
		for _, tc := range []struct{ name, format, doc, want string }{
			{"json", "json", `{"b:ns":[2,1],"@b:ns":[{"a:note":"two"},{"a:note":"one"}]}`, wantTop},
			{"meta_first", "json", `{"@b:ns":[{"a:note":"two"},{"a:note":"one"}],"b:ns":[2,1]}`, wantTop},
			{"xml", "xml", `<ns xmlns="urn:b" xmlns:a="urn:a" a:note="two">2</ns><ns xmlns="urn:b" xmlns:a="urn:a" a:note="one">1</ns>`, wantTop},
			{"trailing_null", "json", `{"a:c":{"ns":[2,1],"@ns":[{"a:note":"two"},null]}}`, `{"a:c":{"ns":[1,2],"@ns":[null,{"a:note":"two"}]}}`},
			{"leading_null", "json", `{"a:c":{"ns":[2,1],"@ns":[null,{"a:note":"one"}]}}`, `{"a:c":{"ns":[1,2],"@ns":[{"a:note":"one"},null]}}`},
			{"meta_first_leading_null", "json", `{"a:c":{"@ns":[null,{"a:note":"one"}],"ns":[2,1]}}`, `{"a:c":{"ns":[1,2],"@ns":[{"a:note":"one"},null]}}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				fmtIn := b.FormatJSONIETF
				if tc.format == "xml" {
					fmtIn = b.FormatXML
				}
				tr, err := ctx.Parse(fmtIn, b.ParseMode{Strict: true, ParseOnly: true}, []byte(tc.doc))
				if err != nil {
					t.Fatalf("Parse = %v", err)
				}
				defer tr.Close()
				before := shrinkJSON(t, tr)
				if err := tr.AddDefaults(b.ImplicitOpts{}); err != nil {
					t.Fatalf("AddDefaults = %v", err)
				}
				if err := tr.Validate(b.ValidateMode{}); err != nil {
					t.Fatalf("Validate = %v", err)
				}
				after := shrinkJSON(t, tr)
				if _, err := tr.Serialize(b.FormatXML, b.SerializeFlags{Siblings: true, Shrink: true}); err != nil {
					t.Fatalf("Serialize XML = %v", err)
				}
				if before != tc.want || after != tc.want {
					t.Errorf("before=%s after=%s want=%s", before, after, tc.want)
				}
			})
		}
	})

	t.Run("settled_union_and_anyxml_diff_replace", func(t *testing.T) {
		ctx := makeCtx(t, "anyxml x;")
		for _, tc := range []struct{ name, from, to, path string }{
			{"anyxml_union_num_to_str", `{"a:x":{"b:ux":1}}`, `{"a:x":{"b:ux":"1"}}`, "/a:x"},
			{"anyxml_union_str_to_num", `{"a:x":{"b:ux":"1"}}`, `{"a:x":{"b:ux":1}}`, "/a:x"},
			{"anyxml_array_order", `{"a:x":{"b:item":[{"k":2,"v":false},{"k":1,"v":true}]}}`, `{"a:x":{"b:item":[{"k":1,"v":true},{"k":2,"v":false}]}}`, "/a:x"},
			{"anyxml_ident_prefix", `{"a:x":{"b:id":"b:local"}}`, `{"a:x":{"b:id":"local"}}`, "/a:x"},
			{"anyxml_path_quotes", `{"a:x":{"b:path":"/b:item[k=\"1\"]"}}`, `{"a:x":{"b:path":"/b:item[k='1']"}}`, "/a:x"},
			{"direct_union_num_to_str", `{"b:ux":1}`, `{"b:ux":"1"}`, "/b:ux"},
			{"direct_union_str_to_num", `{"b:ux":"1"}`, `{"b:ux":1}`, "/b:ux"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				x, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(tc.from))
				if err != nil {
					t.Fatal(err)
				}
				defer x.Close()
				y, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(tc.to))
				if err != nil {
					t.Fatal(err)
				}
				defer y.Close()
				if got := shrinkJSON(t, x); got != tc.from {
					t.Fatalf("from parsed as %s, want %s", got, tc.from)
				}
				if got := shrinkJSON(t, y); got != tc.to {
					t.Fatalf("to parsed as %s, want %s", got, tc.to)
				}
				d, err := x.Diff(y, b.DiffOpts{})
				if err != nil {
					t.Fatal(err)
				}
				defer d.Close()
				edits := d.Edits()
				if len(edits) != 1 || edits[0].Path() != tc.path || edits[0].Op() != b.DiffOpReplace {
					t.Fatalf("edits = %d (want 1 replace at %s)", len(edits), tc.path)
				}
				if tc.path == "/b:ux" {
					if err := x.Merge(y, b.MergeOpts{}); err == nil {
						t.Fatalf("Merge(%s, %s) = nil, want conflict error", tc.from, tc.to)
					}
					if got := shrinkJSON(t, x); got != tc.from {
						t.Errorf("failed Merge mutated target: got %s, want %s", got, tc.from)
					}
					return
				}
				cp, err := x.Duplicate()
				if err != nil {
					t.Fatal(err)
				}
				defer cp.Close()
				if err := cp.DiffApply(d); err != nil {
					t.Fatal(err)
				}
				if got := shrinkJSON(t, cp); got != tc.to {
					t.Errorf("DiffApply = %s, want %s", got, tc.to)
				}
			})
		}
	})

	t.Run("anyxml_literal_fallback", func(t *testing.T) {
		ctx := makeCtx(t, "anyxml x;")
		for _, tc := range []struct{ name, body string }{
			{"int-key", `{"b:s":[{"k":"00012"}]}`},
			{"second-key", `{"b:s":[{"k":"3"},{"k":"00012"}]}`},
			{"decimal-key", `{"b:d":[{"k":"3.000"}]}`},
			{"decimal-control", `{"b:d":[{"k":"3.0"}]}`},
			{"invalid-value", `{"b:item":[{"k":2,"v":false},{"k":1,"v":true}]}`},
			{"unknown", `{"b:item":[{"k":2,"other":"A"},{"k":1,"other":"B"}]}`},
			{"unsorted-valid-list", `{"b:item":[{"k":2,"v":"B"},{"k":1,"v":"A"}]}`},
			{"parallel-arrays", `{"b:ns":[2,1],"@b:ns":[{"a:note":"two"},{"a:note":"one"}]}`},
			{"anydata-at", `{"b:data":{"@":true}}`},
			{"anydata-empty-name", `{"b:data":{"":true}}`},
			{"anydata-empty-array", `{"b:data":{"bad":[]}}`},
			{"anydata-mixed-array", `{"b:data":{"x":[null,1]}}`},
			{"anydata-modeled-empty", `{"b:data":{"b:e":[null]}}`},
			{"identity", `{"b:id":"b:local"}`},
			{"quotes", `{"b:path":"/b:item[k=\"1\"]"}`},
			{"key-lexical", `{"b:path":"/b:item[k='01']"}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				doc := `{"a:x":` + tc.body + `}`
				tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(doc))
				if err != nil {
					t.Fatalf("Parse(%s) = %v", doc, err)
				}
				defer tr.Close()
				sl, err := tr.Slice([]string{"/a:x"})
				if err != nil {
					t.Fatal(err)
				}
				defer sl.Close()
				for _, x := range []*b.DataTree{tr, sl} {
					got := shrinkJSON(t, x)
					var wantVal, gotVal any
					if json.Unmarshal([]byte(doc), &wantVal) != nil || json.Unmarshal([]byte(got), &gotVal) != nil || !reflect.DeepEqual(wantVal, gotVal) {
						t.Errorf("got %s, want %s", got, doc)
					}
				}
			})
		}
	})

	t.Run("lyb_anyxml_round_trip", func(t *testing.T) {
		ctx := makeCtx(t, "anyxml x;")
		for _, v := range []string{
			`{"b:e":[null]}`,
			`{"b:ee":[[null]]}`,
			`{"q":[1]}`,
			`[true,null,1]`,
			`{"x":true}`,
			`{"x":null}`,
			`{"x":{}}`,
			`{"x":1}`,
			`null`,
			`0`,
			`false`,
			`{"b:item":[{"k":1}]}`,
		} {
			t.Run(v, func(t *testing.T) {
				doc := `{"a:x":` + v + `}`
				tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(doc))
				if err != nil {
					t.Fatalf("Parse = %v", err)
				}
				defer tr.Close()
				before := shrinkJSON(t, tr)
				lyb, err := tr.Serialize(b.FormatLYB, b.DefaultSerializeFlags())
				if err != nil {
					t.Fatalf("Serialize LYB = %v", err)
				}
				other, err := ctx.Parse(b.FormatLYB, b.ParseMode{Strict: true}, lyb)
				if err != nil {
					t.Fatalf("Parse LYB = %v", err)
				}
				defer other.Close()
				got := shrinkJSON(t, other)
				if before != doc || got != doc {
					t.Errorf("before=%s after=%s want=%s", before, got, doc)
				}
			})
		}
	})
}

func TestAnyxmlAnnotationsUnionDiffAndRecursiveLists(t *testing.T) {
	const modB = `module b {
 yang-version 1.1; namespace "urn:b"; prefix b;
 leaf u { type union { type empty; type string; } }
 leaf-list us { type union { type empty; type string; } }
 leaf n { type uint8; }
 leaf-list ns { type uint8; }
 list item {
  key k;
  leaf k { type uint8; }
  leaf-list ns { type uint8; }
  container z { leaf s { type string; } }
 }
 list row { key k; leaf k { type empty; } }
 container box {
  presence yes;
  leaf num { type int64; }
  leaf dec { type decimal64 { fraction-digits 3; } }
  leaf path { type instance-identifier { require-instance false; } }
  leaf bits { type bits { bit x; bit y; } }
 }
}`
	makeCtx := func(t *testing.T, body string) *b.Context {
		t.Helper()
		return constraintContext(t, "b", modB, "a", `module a {
 yang-version 1.1; namespace "urn:a"; prefix a;
 import b { prefix b; }
 import ietf-yang-metadata { prefix md; }
 md:annotation note { type string; }
 `+body+`
}`)
	}
	stripMount := func(s string) string {
		s = strings.ReplaceAll(s, `,"ietf-yang-schema-mount:schema-mounts":{}`, "")
		s = strings.ReplaceAll(s, `"ietf-yang-schema-mount:schema-mounts":{},`, "")
		s = strings.ReplaceAll(s, `"ietf-yang-schema-mount:schema-mounts":{}`, "")
		return s
	}
	shrinkJSON := func(t *testing.T, tr *b.DataTree) string {
		t.Helper()
		raw, err := tr.Serialize(b.FormatJSONIETF, b.SerializeFlags{Siblings: true, Shrink: true})
		if err != nil {
			t.Fatalf("Serialize JSON = %v", err)
		}
		return stripMount(string(raw))
	}
	allJSONNoMount := func(t *testing.T, tr *b.DataTree) string {
		t.Helper()
		raw, err := tr.Serialize(b.FormatJSONIETF, b.SerializeFlags{
			Siblings:     true,
			Shrink:       true,
			WithDefaults: b.WithDefaultsAll,
		})
		if err != nil {
			t.Fatalf("Serialize JSON all = %v", err)
		}
		return stripMount(string(raw))
	}

	t.Run("annotations_and_empty_values_in_anyxml", func(t *testing.T) {
		for _, tc := range []struct{ name, step, xml, member, wantJSON string }{
			{
				"row_note", "b:item/b:k",
				`<item xmlns="urn:b" xmlns:a="urn:a" a:note="row"><k>1</k></item>`,
				`"b:item":[{"@":{"a:note":"row"},"k":1}]`,
				`{"a:x":{"b:item":[{"@":{"a:note":"row"},"k":1}]}}`,
			},
			{
				"key_note_after", "b:item/b:k",
				`<item xmlns="urn:b" xmlns:a="urn:a"><k a:note="key">1</k></item>`,
				`"b:item":[{"k":1,"@k":{"a:note":"key"}}]`,
				`{"a:x":{"b:item":[{"k":1,"@k":{"a:note":"key"}}]}}`,
			},
			{
				"key_note_before", "b:item/b:k",
				`<item xmlns="urn:b" xmlns:a="urn:a"><k a:note="key">1</k></item>`,
				`"b:item":[{"@k":{"a:note":"key"},"k":1}]`,
				`{"a:x":{"b:item":[{"k":1,"@k":{"a:note":"key"}}]}}`,
			},
			{
				"leaf_note_after", "b:n",
				`<n xmlns="urn:b" xmlns:a="urn:a" a:note="num">1</n>`,
				`"b:n":1,"@b:n":{"a:note":"num"}`,
				`{"a:x":{"b:n":1,"@b:n":{"a:note":"num"}}}`,
			},
			{
				"leaf_note_before", "b:n",
				`<n xmlns="urn:b" xmlns:a="urn:a" a:note="num">1</n>`,
				`"@b:n":{"a:note":"num"},"b:n":1`,
				`{"a:x":{"b:n":1,"@b:n":{"a:note":"num"}}}`,
			},
			{
				"leaflist_note_after", "b:ns",
				`<ns xmlns="urn:b">1</ns><ns xmlns="urn:b" xmlns:a="urn:a" a:note="two">2</ns>`,
				`"b:ns":[1,2],"@b:ns":[null,{"a:note":"two"}]`,
				`{"a:x":{"b:ns":[1,2],"@b:ns":[null,{"a:note":"two"}]}}`,
			},
			{
				"leaflist_note_before", "b:ns",
				`<ns xmlns="urn:b">1</ns><ns xmlns="urn:b" xmlns:a="urn:a" a:note="two">2</ns>`,
				`"@b:ns":[null,{"a:note":"two"}],"b:ns":[1,2]`,
				`{"a:x":{"b:ns":[1,2],"@b:ns":[null,{"a:note":"two"}]}}`,
			},
			{
				"container_note", "b:box/b:num",
				`<box xmlns="urn:b" xmlns:a="urn:a" a:note="box"><num>1</num></box>`,
				`"b:box":{"@":{"a:note":"box"},"num":"1"}`,
				`{"a:x":{"b:box":{"@":{"a:note":"box"},"num":"1"}}}`,
			},
			{
				"empty_union", "b:u",
				`<u xmlns="urn:b"/>`,
				`"b:u":[null]`,
				`{"a:x":{"b:u":[null]}}`,
			},
			{
				"empty_union_leaflist", "b:us",
				`<us xmlns="urn:b"/>`,
				`"b:us":[[null]]`,
				`{"a:x":{"b:us":[[null]]}}`,
			},
			{
				"empty_list_key", "b:row/b:k",
				`<row xmlns="urn:b"><k/></row>`,
				`"b:row":[{"k":[null]}]`,
				`{"a:x":{"b:row":[{"k":[null]}]}}`,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ctx := makeCtx(t, `
 grouping g {
  anyxml x;
  leaf yes { type string; default Y; when "../x/`+tc.step+`"; }
  leaf extra { type string; when "../x/`+tc.step+`"; }
 }
 uses g;
 rpc r { input { uses g; } output { uses g; } }
 notification n { uses g; }`)
				xmlDoc := `<x xmlns="urn:a">` + tc.xml + `</x><extra xmlns="urn:a" xmlns:a="urn:a" a:note="M">V</extra>`
				jsonDoc := `{"a:x":{` + tc.member + `}}`
				dst, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(xmlDoc))
				if err != nil {
					t.Fatalf("Parse XML = %v", err)
				}
				defer dst.Close()
				before := allJSONNoMount(t, dst)
				wire := shrinkJSON(t, dst)
				reparsed, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(wire))
				if err != nil {
					t.Fatalf("reparse own output %s = %v", wire, err)
				}
				defer reparsed.Close()
				if got := allJSONNoMount(t, reparsed); got != before {
					t.Errorf("reparsed = %s, want %s", got, before)
				}
				src, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(jsonDoc))
				if err != nil {
					t.Fatalf("Parse JSON = %v", err)
				}
				defer src.Close()
				if got := shrinkJSON(t, src); got != tc.wantJSON {
					t.Errorf("src JSON = %s, want %s", got, tc.wantJSON)
				}
				path := "/a:x/" + strings.ReplaceAll(tc.step, "/b:", "/")
				sel, err := src.Select(path)
				if err != nil || sel.Len() != 1 && tc.step != "b:ns" {
					t.Errorf("Select(%s) = %d, %v", path, sel.Len(), err)
				}
				if tc.step == "b:ns" && (err != nil || sel.Len() != 2) {
					t.Errorf("Select(%s) = %d, %v; want 2", path, sel.Len(), err)
				}
				if _, err := src.Serialize(b.FormatXML, b.SerializeFlags{Shrink: true}); err != nil {
					t.Errorf("Serialize XML = %v", err)
				}
				if err := dst.Merge(src, b.MergeOpts{}); err != nil {
					t.Fatalf("Merge = %v", err)
				}
				if err := dst.AddDefaults(b.ImplicitOpts{}); err != nil {
					t.Fatalf("AddDefaults = %v", err)
				}
				afterAdd := allJSONNoMount(t, dst)
				if err := dst.Validate(b.ValidateMode{}); err != nil {
					t.Fatalf("Validate = %v", err)
				}
				afterVal := allJSONNoMount(t, dst)
				if !strings.Contains(before, `"a:note":"M"`) || !strings.Contains(before, `"a:yes":"Y"`) || afterAdd != before || afterVal != before {
					t.Errorf("before=%s afterAdd=%s afterVal=%s", before, afterAdd, afterVal)
				}
				for _, op := range []struct {
					name   string
					opType b.OpType
					root   string
					output bool
				}{
					{"request", b.OpTypeRPC, "r", false},
					{"reply", b.OpTypeReply, "r", true},
					{"nt", b.OpTypeNotification, "n", false},
				} {
					opDoc := `{"a:` + op.root + `":{"x":{` + tc.member + `}}}`
					ot, err := ctx.ParseOp(b.FormatJSONIETF, op.opType, []byte(opDoc))
					if err != nil {
						t.Fatalf("%s ParseOp = %v", op.name, err)
					}
					t.Cleanup(ot.Close)
					opPath := "/a:" + op.root + "/x/" + strings.ReplaceAll(tc.step, "/b:", "/")
					osel, err := ot.Select(opPath)
					wantLen := 1
					if tc.step == "b:ns" {
						wantLen = 2
					}
					if err != nil || osel.Len() != wantLen {
						t.Errorf("%s Select(%s) = %d, %v; want %d", op.name, opPath, osel.Len(), err, wantLen)
					}
					if err := ot.AddDefaults(b.ImplicitOpts{Output: op.output}); err != nil {
						t.Fatalf("%s AddDefaults = %v", op.name, err)
					}
					if got := allJSONNoMount(t, ot); !strings.Contains(got, `"yes":"Y"`) {
						t.Errorf("%s AddDefaults = %s; want default Y", op.name, got)
					}
				}
			})
		}
	})

	t.Run("diff_apply_settled_union_with_neighbors", func(t *testing.T) {
		ctx := constraintContext(t, "a", `module a {
 yang-version 1.1; namespace "urn:a"; prefix a;
 grouping g {
  leaf first { type uint8; }
  leaf u { type union { type uint8; type boolean; type string; } }
  leaf last { type uint8; }
 }
 uses g;
 rpc r { input { uses g; } output { uses g; } }
 notification n { uses g; }
}`)
		for _, mode := range []string{"valid", "request", "reply", "nt"} {
			for _, pair := range [][2]string{
				{"1", `"1"`}, {"true", `"true"`}, {`"two"`, `"1"`}, {`"1"`, `"2"`}, {`"1"`, "1"}, {"1", "2"},
			} {
				t.Run(mode+"/"+pair[0]+"_to_"+pair[1], func(t *testing.T) {
					makeDoc := func(v string, n int) string {
						if mode == "valid" {
							return fmt.Sprintf(`{"a:first":%d,"a:u":%s,"a:last":%d}`, n, v, n)
						}
						root := "r"
						if mode == "nt" {
							root = "n"
						}
						return fmt.Sprintf(`{"a:%s":{"first":%d,"u":%s,"last":%d}}`, root, n, v, n)
					}
					parse := func(doc string) *b.DataTree {
						switch mode {
						case "valid":
							tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(doc))
							if err != nil {
								t.Fatalf("Parse = %v", err)
							}
							return tr
						case "request":
							tr, err := ctx.ParseOp(b.FormatJSONIETF, b.OpTypeRPC, []byte(doc))
							if err != nil {
								t.Fatalf("ParseOp RPC = %v", err)
							}
							return tr
						case "reply":
							tr, err := ctx.ParseOp(b.FormatJSONIETF, b.OpTypeReply, []byte(doc))
							if err != nil {
								t.Fatalf("ParseOp Reply = %v", err)
							}
							return tr
						default:
							tr, err := ctx.ParseOp(b.FormatJSONIETF, b.OpTypeNotification, []byte(doc))
							if err != nil {
								t.Fatalf("ParseOp Notification = %v", err)
							}
							return tr
						}
					}
					fromDoc, toDoc := makeDoc(pair[0], 2), makeDoc(pair[1], 3)
					x, y := parse(fromDoc), parse(toDoc)
					defer x.Close()
					defer y.Close()
					d, err := x.Diff(y, b.DiffOpts{})
					if err != nil {
						t.Fatalf("Diff = %v", err)
					}
					defer d.Close()
					if err := x.DiffApply(d); err != nil {
						t.Fatalf("DiffApply = %v (after=%s)", err, shrinkJSON(t, x))
					}
					if got := shrinkJSON(t, x); len(d.Edits()) != 3 || got != toDoc {
						t.Errorf("edits=%d got=%s want=%s", len(d.Edits()), got, toDoc)
					}
				})
			}
		}
	})

	t.Run("recursive_list_in_anyxml_and_anydata", func(t *testing.T) {
		ctx := constraintContext(t, "a", `module a {
 yang-version 1.1; namespace "urn:a"; prefix a;
 list row { key k; leaf k { type uint8; } anyxml x; anydata d; }
 list other { key k; leaf k { type uint8; } }
}`)
		for _, tc := range []struct{ doc, want string }{
			{`{"a:row":[{"k":1,"x":{"a:row":[{"k":2}]}}]}`, `{"a:row":[{"k":1,"x":{"a:row":[{"k":2}]}}]}`},
			{`{"a:row":[{"k":1,"d":{"a:row":[{"k":2}]}}]}`, `{"a:row":[{"k":1,"d":{"row":[{"k":2}]}}]}`},
			{`{"a:row":[{"k":1,"x":{"a:row":[{"k":2},{"k":3}]}},{"k":4}]}`, `{"a:row":[{"k":1,"x":{"a:row":[{"k":2},{"k":3}]}},{"k":4}]}`},
			{`{"a:row":[{"k":1,"x":{"a:other":[{"k":2}]}}]}`, `{"a:row":[{"k":1,"x":{"a:other":[{"k":2}]}}]}`},
		} {
			tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(tc.doc))
			if err != nil {
				t.Fatalf("Parse(%s) = %v", tc.doc, err)
			}
			t.Cleanup(tr.Close)
			got := shrinkJSON(t, tr)
			if !json.Valid([]byte(got)) || got != tc.want {
				t.Errorf("Serialize = %s (valid=%v), want %s", got, json.Valid([]byte(got)), tc.want)
			}
			sl, err := tr.Slice([]string{"/a:row[k='1']"})
			if err != nil {
				t.Fatalf("Slice = %v", err)
			}
			t.Cleanup(sl.Close)
			slGot := shrinkJSON(t, sl)
			if !json.Valid([]byte(slGot)) {
				t.Errorf("Slice Serialize = %s, want valid JSON", slGot)
			}
		}
	})

	t.Run("settled_union_behind_leafref", func(t *testing.T) {
		ctx := constraintContext(t, "a", `module a {
 yang-version 1.1; namespace "urn:a"; prefix a;
 anyxml x;
 leaf u { type union { type uint8; type string; } }
 leaf ref { type leafref { path "../u"; require-instance false; } }
}`)
		for _, tc := range []struct {
			wrap     string
			path     string
			ordinary bool
		}{
			{`{"a:ref":%s}`, "/a:ref", true},
			{`{"a:x":{"a:ref":%s}}`, "/a:x", false},
			{`{"a:x":{"a:u":%s}}`, "/a:x", false},
		} {
			for _, pair := range [][2]string{{"1", `"1"`}, {`"1"`, "1"}} {
				fromDoc := fmt.Sprintf(tc.wrap, pair[0])
				toDoc := fmt.Sprintf(tc.wrap, pair[1])
				x, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(fromDoc))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(x.Close)
				y, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(toDoc))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(y.Close)
				d, err := x.Diff(y, b.DiffOpts{})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(d.Close)
				if len(d.Edits()) != 1 || d.Edits()[0].Path() != tc.path || d.Edits()[0].Op() != b.DiffOpReplace {
					t.Errorf("%s -> %s: edits=%d, want 1 replace at %s", fromDoc, toDoc, len(d.Edits()), tc.path)
				}
				cp, err := x.Duplicate()
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(cp.Close)
				if err := cp.DiffApply(d); err != nil {
					t.Errorf("%s -> %s: DiffApply = %v", fromDoc, toDoc, err)
				}
				if got := shrinkJSON(t, cp); got != toDoc {
					t.Errorf("%s -> %s: DiffApply got %s, want %s", fromDoc, toDoc, got, toDoc)
				}
				if tc.ordinary {
					if err := x.Merge(y, b.MergeOpts{}); err == nil {
						t.Errorf("%s -> %s: Merge = nil, want conflict", fromDoc, toDoc)
					}
					if got := shrinkJSON(t, x); got != fromDoc {
						t.Errorf("%s -> %s: failed Merge mutated target to %s", fromDoc, toDoc, got)
					}
				}
			}
		}
	})

	t.Run("anyxml_empty_collision_key_order_and_nested_literals", func(t *testing.T) {
		ctx := makeCtx(t, "anyxml x;")
		for _, tc := range []struct {
			name, member, want string
			checkItem          bool
		}{
			{"empty_union_collision", `"b:u":[null],"u":"other"`, `{"a:x":{"b:u":[null],"u":"other"}}`, false},
			{"empty_key", `"b:row":[{"k":[null]}]`, `{"a:x":{"b:row":[{"k":[null]}]}}`, false},
			{"list_before_key", `"b:item":[{"ns":[1,2],"k":1}]`, `{"a:x":{"b:item":[{"k":1,"ns":[1,2]}]}}`, true},
			{"container_before_key", `"b:item":[{"z":{"s":"v"},"k":1}]`, `{"a:x":{"b:item":[{"k":1,"z":{"s":"v"}}]}}`, true},
			{"nested_num_literal", `"b:box":{"num":"00012"}`, `{"a:x":{"b:box":{"num":"00012"}}}`, false},
			{"nested_dec_literal", `"b:box":{"dec":"3.000"}`, `{"a:x":{"b:box":{"dec":"3.000"}}}`, false},
			{"nested_path_literal", `"b:box":{"path":"/b:item[k='01']"}`, `{"a:x":{"b:box":{"path":"/b:item[k='01']"}}}`, false},
			{"nested_bits_literal", `"b:box":{"bits":"y x"}`, `{"a:x":{"b:box":{"bits":"y x"}}}`, false},
			{"anyxml_self_at_literal", `"@":{"a:note":"x"}`, `{"a:x":{"@":{"a:note":"x"}}}`, false},
			{"invalid_meta_val_literal", `"b:n":1,"@b:n":true`, `{"a:x":{"b:n":1,"@b:n":true}}`, false},
			{"empty_meta_obj_literal", `"b:n":1,"@b:n":{}`, `{"a:x":{"b:n":1,"@b:n":{}}}`, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				doc := `{"a:x":{` + tc.member + `}}`
				tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(doc))
				if err != nil {
					t.Fatalf("Parse(%s) = %v", doc, err)
				}
				defer tr.Close()
				sl, err := tr.Slice([]string{"/a:x"})
				if err != nil {
					t.Fatal(err)
				}
				defer sl.Close()
				for _, v := range []*b.DataTree{tr, sl} {
					if got := shrinkJSON(t, v); got != tc.want {
						t.Errorf("got %s, want %s", got, tc.want)
					}
				}
				if tc.checkItem {
					sel, err := tr.Select("/a:x/b:item/k")
					if err != nil || sel.Len() != 1 {
						t.Errorf("Select(/a:x/b:item/k) = %d, %v; want 1", sel.Len(), err)
					}
					if _, err := tr.Serialize(b.FormatXML, b.SerializeFlags{Shrink: true}); err != nil {
						t.Errorf("Serialize XML = %v", err)
					}
				}
			})
		}
		t.Run("dup_meta_rejected", func(t *testing.T) {
			doc := `{"a:x":{"b:n":1,"@b:n":{"a:note":"1"},"@b:n":{"a:note":"2"}}}`
			tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(doc))
			if tr != nil {
				tr.Close()
			}
			var detail *b.Error
			if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeParse {
				t.Errorf("Parse(%s) = %v, want CAMBIUM_E0002", doc, err)
			}
		})
	})
}

func TestAnyxmlAnnotationSpellingsArrayOrderValuesAndMetaDiff(t *testing.T) {
	const modB = `module b {
 yang-version 1.1; namespace "urn:b"; prefix b;
 import ietf-yang-metadata { prefix md; }
 identity base;
 identity red { base base; }
 identity local { base base; }
 md:annotation id { type identityref { base base; } }
 md:annotation bits { type bits { bit x; bit y; } }
 md:annotation money { type decimal64 { fraction-digits 2; } }
 leaf n { type uint8; }
 leaf-list ns { type uint8; }
 leaf id { type identityref { base base; } }
 leaf path { type instance-identifier { require-instance false; } }
 list item { key k; leaf k { type uint8; } leaf-list ns { type uint8; } }
 list s { key k; leaf k { type int64; } }
 list d { key k; leaf k { type decimal64 { fraction-digits 3; } } }
 container box { presence yes; leaf num { type int64; } }
}`
	makeCtx := func(t *testing.T, body string) *b.Context {
		t.Helper()
		return constraintContext(t, "b", modB, "a", `module a {
 yang-version 1.1; namespace "urn:a"; prefix a;
 import b { prefix b; }
 import ietf-yang-metadata { prefix md; }
 md:annotation note { type string; }
 `+body+`
}`)
	}
	stripMount := func(s string) string {
		s = strings.ReplaceAll(s, `,"ietf-yang-schema-mount:schema-mounts":{}`, "")
		s = strings.ReplaceAll(s, `"ietf-yang-schema-mount:schema-mounts":{},`, "")
		s = strings.ReplaceAll(s, `"ietf-yang-schema-mount:schema-mounts":{}`, "")
		return s
	}
	shrinkJSON := func(t *testing.T, tr *b.DataTree) string {
		t.Helper()
		raw, err := tr.Serialize(b.FormatJSONIETF, b.SerializeFlags{Siblings: true, Shrink: true})
		if err != nil {
			t.Fatalf("Serialize JSON = %v", err)
		}
		return stripMount(string(raw))
	}
	allJSONNoMount := func(t *testing.T, tr *b.DataTree) string {
		t.Helper()
		raw, err := tr.Serialize(b.FormatJSONIETF, b.SerializeFlags{
			Siblings:     true,
			Shrink:       true,
			WithDefaults: b.WithDefaultsAll,
		})
		if err != nil {
			t.Fatalf("Serialize JSON all = %v", err)
		}
		return stripMount(string(raw))
	}

	t.Run("annotation_spellings_in_anyxml", func(t *testing.T) {
		for _, tc := range []struct{ name, step, member, xml string }{
			{"identity", "b:n", `"b:n":1,"@b:n":{"b:id":"red"}`, `<n xmlns="urn:b" xmlns:b="urn:b" b:id="b:red">1</n>`},
			{"identity_before", "b:n", `"@b:n":{"b:id":"red"},"b:n":1`, `<n xmlns="urn:b" xmlns:b="urn:b" b:id="b:red">1</n>`},
			{"row", "b:item/b:k", `"b:item":[{"@":{"b:id":"red"},"k":1}]`, `<item xmlns="urn:b" xmlns:b="urn:b" b:id="b:red"><k>1</k></item>`},
			{"key", "b:item/b:k", `"b:item":[{"k":1,"@k":{"b:id":"red"}}]`, `<item xmlns="urn:b" xmlns:b="urn:b"><k b:id="b:red">1</k></item>`},
			{"leaflist", "b:ns", `"b:ns":[1],"@b:ns":[{"b:id":"red"}]`, `<ns xmlns="urn:b" xmlns:b="urn:b" b:id="b:red">1</ns>`},
			{"bits", "b:n", `"b:n":1,"@b:n":{"b:bits":"y x"}`, `<n xmlns="urn:b" xmlns:b="urn:b" b:bits="x y">1</n>`},
			{"decimal", "b:n", `"b:n":1,"@b:n":{"b:money":"1.00"}`, `<n xmlns="urn:b" xmlns:b="urn:b" b:money="1.0">1</n>`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ctx := makeCtx(t, `
 grouping g {
  anyxml x;
  leaf yes { type string; default Y; when "../x/`+tc.step+`"; }
  leaf extra { type string; when "../x/`+tc.step+`"; }
 }
 uses g;
 rpc r { input { uses g; } output { uses g; } }
 notification n { uses g; }`)
				doc := `{"a:x":{` + tc.member + `}}`
				path := "/a:x/" + strings.ReplaceAll(tc.step, "/b:", "/")
				src, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(doc))
				if err != nil {
					t.Fatalf("Parse JSON = %v", err)
				}
				defer src.Close()
				sel, err := src.Select(path)
				if err != nil || sel.Len() != 1 {
					t.Errorf("Select(%s) = %d, %v; want 1", path, sel.Len(), err)
				}
				if _, err := src.Serialize(b.FormatXML, b.SerializeFlags{Shrink: true}); err != nil {
					t.Errorf("Serialize XML = %v", err)
				}
				fullDoc := `{"a:x":{` + tc.member + `},"a:extra":"V","@a:extra":{"a:note":"M"}}`
				fresh, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(fullDoc))
				if err != nil {
					t.Errorf("fresh strict Parse = %v", err)
				} else {
					fresh.Close()
				}
				xmlDoc := `<x xmlns="urn:a">` + tc.xml + `</x><extra xmlns="urn:a" xmlns:a="urn:a" a:note="M">V</extra>`
				dst, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(xmlDoc))
				if err != nil {
					t.Fatalf("Parse XML = %v", err)
				}
				defer dst.Close()
				before := allJSONNoMount(t, dst)
				if err := dst.Merge(src, b.MergeOpts{}); err != nil {
					t.Fatalf("Merge = %v", err)
				}
				if err := dst.AddDefaults(b.ImplicitOpts{}); err != nil {
					t.Fatalf("AddDefaults = %v", err)
				}
				afterAdd := allJSONNoMount(t, dst)
				if err := dst.Validate(b.ValidateMode{}); err != nil {
					t.Fatalf("Validate = %v", err)
				}
				afterVal := allJSONNoMount(t, dst)
				if afterAdd != before || afterVal != before {
					t.Errorf("before=%s afterAdd=%s afterVal=%s", before, afterAdd, afterVal)
				}
				for _, op := range []struct {
					name   string
					opType b.OpType
					root   string
					output bool
				}{
					{"request", b.OpTypeRPC, "r", false},
					{"reply", b.OpTypeReply, "r", true},
					{"nt", b.OpTypeNotification, "n", false},
				} {
					ot, err := ctx.ParseOp(b.FormatJSONIETF, op.opType, []byte(`{"a:`+op.root+`":{"x":{`+tc.member+`}}}`))
					if err != nil {
						t.Fatalf("%s ParseOp = %v", op.name, err)
					}
					t.Cleanup(ot.Close)
					osel, err := ot.Select("/a:" + op.root + "/x/" + strings.ReplaceAll(tc.step, "/b:", "/"))
					if err != nil || osel.Len() != 1 {
						t.Errorf("%s Select = %d, %v; want 1", op.name, osel.Len(), err)
					}
					if err := ot.AddDefaults(b.ImplicitOpts{Output: op.output}); err != nil {
						t.Fatalf("%s AddDefaults = %v", op.name, err)
					}
					if got := allJSONNoMount(t, ot); !strings.Contains(got, `"yes":"Y"`) {
						t.Errorf("%s AddDefaults = %s; want default Y", op.name, got)
					}
				}
			})
		}
	})

	t.Run("non_canonical_values_and_unsorted_arrays_keep_xpath_xml_json_lyb", func(t *testing.T) {
		for _, tc := range []struct {
			name, step, member, wantJSON string
			wantCount                    int
		}{
			{"identity_prefixed", "b:id", `"b:id":"b:local"`, `{"a:x":{"b:id":"b:local"}}`, 1},
			{"path_dquotes", "b:path", `"b:path":"/b:item[k=\"1\"]"`, `{"a:x":{"b:path":"/b:item[k=\"1\"]"}}`, 1},
			{"path_key_zero", "b:path", `"b:path":"/b:item[k='01']"`, `{"a:x":{"b:path":"/b:item[k='01']"}}`, 1},
			{"decimal_key", "b:d/b:k", `"b:d":[{"k":"1.00"}]`, `{"a:x":{"b:d":[{"k":"1.00"}]}}`, 1},
			{"int_key", "b:s/b:k", `"b:s":[{"k":"0012"}]`, `{"a:x":{"b:s":[{"k":"0012"}]}}`, 1},
			{"leaflist_desc", "b:ns", `"b:ns":[2,1]`, `{"a:x":{"b:ns":[2,1]}}`, 2},
			{"list_desc", "b:item/b:k", `"b:item":[{"k":2},{"k":1}]`, `{"a:x":{"b:item":[{"k":2},{"k":1}]}}`, 2},
			{"nested_leaflist_desc", "b:item/b:k", `"b:item":[{"k":1,"ns":[2,1]}]`, `{"a:x":{"b:item":[{"k":1,"ns":[2,1]}]}}`, 1},
			{"nested_leaflist_desc_before_key", "b:item/b:k", `"b:item":[{"ns":[2,1],"k":1}]`, `{"a:x":{"b:item":[{"k":1,"ns":[2,1]}]}}`, 1},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ctx := makeCtx(t, `
 anyxml x;
 leaf yes { type string; default Y; when "../x/`+tc.step+`"; }
 leaf extra { type string; when "../x/`+tc.step+`"; }`)
				doc := `{"a:x":{` + tc.member + `}}`
				tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(doc))
				if err != nil {
					t.Fatalf("Parse = %v", err)
				}
				defer tr.Close()
				if got := shrinkJSON(t, tr); got != tc.wantJSON {
					t.Errorf("JSON = %s, want %s", got, tc.wantJSON)
				}
				path := "/a:x/" + strings.ReplaceAll(tc.step, "/b:", "/")
				sel, err := tr.Select(path)
				if err != nil || sel.Len() != tc.wantCount {
					t.Errorf("Select(%s) = %d, %v; want %d", path, sel.Len(), err, tc.wantCount)
				}
				if _, err := tr.Serialize(b.FormatXML, b.SerializeFlags{Shrink: true}); err != nil {
					t.Errorf("Serialize XML = %v", err)
				}
				lyb, err := tr.Serialize(b.FormatLYB, b.DefaultSerializeFlags())
				if err != nil {
					t.Fatalf("Serialize LYB = %v", err)
				}
				fromLYB, err := ctx.Parse(b.FormatLYB, b.ParseMode{Strict: true}, lyb)
				if err != nil {
					t.Fatalf("Parse LYB = %v", err)
				}
				defer fromLYB.Close()
				if got := shrinkJSON(t, fromLYB); got != tc.wantJSON {
					t.Errorf("LYB round-trip = %s, want %s", got, tc.wantJSON)
				}
				fullDoc := `{"a:x":{` + tc.member + `},"a:extra":"V","@a:extra":{"a:note":"M"}}`
				fresh, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(fullDoc))
				if err != nil {
					t.Fatalf("fresh strict Parse = %v", err)
				}
				defer fresh.Close()
				gotAll := allJSONNoMount(t, fresh)
				if !strings.Contains(gotAll, `"a:yes":"Y"`) || !strings.Contains(gotAll, `"a:extra":"V"`) || !strings.Contains(gotAll, `"a:note":"M"`) {
					t.Errorf("fresh all = %s, want yes=Y and annotated extra=V", gotAll)
				}
			})
		}
	})

	t.Run("metadata_only_diff_and_apply_inside_anyxml", func(t *testing.T) {
		ctx := makeCtx(t, `
 grouping g { anyxml x; }
 uses g;
 rpc r { input { uses g; } output { uses g; } }
 notification n { uses g; }`)
		for _, tc := range []struct{ name, from, to string }{
			{"leaf", `"b:n":1`, `"b:n":1,"@b:n":{"a:note":"ok"}`},
			{"row", `"b:item":[{"k":1}]`, `"b:item":[{"@":{"a:note":"ok"},"k":1}]`},
			{"key", `"b:item":[{"k":1}]`, `"b:item":[{"k":1,"@k":{"a:note":"ok"}}]`},
			{"leaflist", `"b:ns":[1]`, `"b:ns":[1],"@b:ns":[{"a:note":"ok"}]`},
			{"box", `"b:box":{"num":"1"}`, `"b:box":{"@":{"a:note":"ok"},"num":"1"}`},
			{"order", `"b:ns":[2,1]`, `"b:ns":[1,2]`},
		} {
			for _, op := range []struct {
				name   string
				wrap   string
				parse  func(string) (*b.DataTree, error)
				wantEd string
			}{
				{
					"valid", `{"a:x":{%s}}`,
					func(doc string) (*b.DataTree, error) {
						return ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(doc))
					},
					"/a:x",
				},
				{
					"request", `{"a:r":{"x":{%s}}}`,
					func(doc string) (*b.DataTree, error) {
						return ctx.ParseOp(b.FormatJSONIETF, b.OpTypeRPC, []byte(doc))
					},
					"/a:r/x",
				},
				{
					"reply", `{"a:r":{"x":{%s}}}`,
					func(doc string) (*b.DataTree, error) {
						return ctx.ParseOp(b.FormatJSONIETF, b.OpTypeReply, []byte(doc))
					},
					"/a:r/x",
				},
				{
					"nt", `{"a:n":{"x":{%s}}}`,
					func(doc string) (*b.DataTree, error) {
						return ctx.ParseOp(b.FormatJSONIETF, b.OpTypeNotification, []byte(doc))
					},
					"/a:n/x",
				},
			} {
				t.Run(tc.name+"/"+op.name, func(t *testing.T) {
					fromDoc := fmt.Sprintf(op.wrap, tc.from)
					toDoc := fmt.Sprintf(op.wrap, tc.to)
					x, err := op.parse(fromDoc)
					if err != nil {
						t.Fatalf("parse from = %v", err)
					}
					defer x.Close()
					y, err := op.parse(toDoc)
					if err != nil {
						t.Fatalf("parse to = %v", err)
					}
					defer y.Close()
					d, err := x.Diff(y, b.DiffOpts{})
					if err != nil {
						t.Fatalf("Diff = %v", err)
					}
					defer d.Close()
					edits := d.Edits()
					if len(edits) != 1 || edits[0].Path() != op.wantEd || edits[0].Op() != b.DiffOpReplace {
						t.Errorf("Diff(%s, %s) = %d edits, want 1 replace at %s", fromDoc, toDoc, len(edits), op.wantEd)
					}
					if err := x.DiffApply(d); err != nil {
						t.Fatalf("DiffApply = %v", err)
					}
					if got := shrinkJSON(t, x); got != toDoc {
						t.Errorf("after DiffApply = %s, want %s", got, toDoc)
					}
				})
			}
		}
	})
}

func TestAnyxmlMergeEditsTransferInt64LYBAndMetaRaw(t *testing.T) {
	makeCtx := func(t *testing.T, aBody string) *b.Context {
		t.Helper()
		return constraintContext(t,
			"b", `module b {
 yang-version 1.1;
 namespace "urn:b";
 prefix b;
 import ietf-yang-metadata { prefix md; }
 identity base;
 identity red { base base; }
 identity blue { base base; }
 md:annotation id { type identityref { base base; } }
 md:annotation money { type decimal64 { fraction-digits 2; } }
 md:annotation bits { type bits { bit x; bit y; } }
 leaf id { type identityref { base base; } }
 leaf n { type uint8; }
 leaf m { type decimal64 { fraction-digits 2; } }
 leaf s { type int64; }
 list item {
  key k;
  leaf k { type int64; }
  leaf v { type decimal64 { fraction-digits 2; } }
  leaf-list ns { type uint8; }
 }
 list row {
  key k;
  ordered-by user;
  leaf k { type string; }
  leaf-list ns { type uint8; }
  list items { key id; leaf id { type uint8; } }
 }
 leaf-list ns { type uint8; }
 leaf-list ms { type decimal64 { fraction-digits 2; } }
 container box {
  presence yes;
  list row {
   key k;
   ordered-by user;
   leaf k { type string; }
   leaf-list ns { type uint8; }
  }
 }
 anydata data;
}`,
			"a", `module a {
 yang-version 1.1;
 namespace "urn:a";
 prefix a;
 import b { prefix b; }
 import ietf-yang-metadata { prefix md; }
 md:annotation note { type string; }
`+aBody+`
}`)
	}

	stripMount := func(s string) string {
		s = strings.ReplaceAll(s, `,"ietf-yang-schema-mount:schema-mounts":{}`, "")
		s = strings.ReplaceAll(s, `"ietf-yang-schema-mount:schema-mounts":{},`, "")
		s = strings.ReplaceAll(s, `"ietf-yang-schema-mount:schema-mounts":{}`, "")
		return s
	}
	shrinkJSON := func(t *testing.T, tr *b.DataTree) string {
		t.Helper()
		raw, err := tr.Serialize(b.FormatJSONIETF, b.SerializeFlags{Siblings: true, Shrink: true})
		if err != nil {
			t.Fatalf("Serialize JSON = %v", err)
		}
		return stripMount(string(raw))
	}
	allJSONNoMount := func(t *testing.T, tr *b.DataTree) string {
		t.Helper()
		raw, err := tr.Serialize(b.FormatJSONIETF, b.SerializeFlags{
			Siblings:     true,
			Shrink:       true,
			WithDefaults: b.WithDefaultsAll,
		})
		if err != nil {
			t.Fatalf("Serialize JSON all = %v", err)
		}
		return stripMount(string(raw))
	}

	t.Run("merge_preserves_target_annotations_and_adds_missing", func(t *testing.T) {
		ctx := makeCtx(t, `
 anyxml x;
 leaf yes { type string; default Y; when "../x/b:n/@a:note='M'"; }
 leaf extra { type string; when "../x/b:n/@a:note='M'"; }`)
		dst, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true},
			[]byte(`{"a:x":{"b:n":1,"@b:n":{"a:note":"M"}},"a:extra":"V","@a:extra":{"a:note":"K"}}`))
		if err != nil {
			t.Fatalf("Parse dst = %v", err)
		}
		defer dst.Close()
		src, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(`{"a:x":{"b:n":1}}`))
		if err != nil {
			t.Fatalf("Parse src = %v", err)
		}
		defer src.Close()
		before := allJSONNoMount(t, dst)
		if err := dst.Merge(src, b.MergeOpts{}); err != nil {
			t.Fatalf("Merge = %v", err)
		}
		if err := dst.AddDefaults(b.ImplicitOpts{}); err != nil {
			t.Fatalf("AddDefaults = %v", err)
		}
		if err := dst.Validate(b.ValidateMode{}); err != nil {
			t.Fatalf("Validate = %v", err)
		}
		if after := allJSONNoMount(t, dst); after != before {
			t.Errorf("after Merge+AddDefaults+Validate = %s, want %s", after, before)
		}

		ctxOps := makeCtx(t, `
 grouping g { anyxml x; }
 uses g;
 rpc r { input { uses g; } output { uses g; } }
 notification n { uses g; }`)
		for _, tc := range []struct{ name, from, to, want string }{
			{"omit", `"b:n":1,"@b:n":{"a:note":"M"}`, `"b:n":1`, `"b:n":1,"@b:n":{"a:note":"M"}`},
			{"conflict", `"b:n":1,"@b:n":{"a:note":"M"}`, `"b:n":1,"@b:n":{"a:note":"X"}`, `"b:n":1,"@b:n":{"a:note":"M"}`},
			{"both", `"b:n":1,"@b:n":{"a:note":"M"}`, `"b:n":1,"@b:n":{"b:money":"2.0"}`, `"b:n":1,"@b:n":{"a:note":"M","b:money":"2.0"}`},
			{"key", `"b:item":[{"k":"1","@k":{"a:note":"M"}}]`, `"b:item":[{"k":"1"}]`, `"b:item":[{"k":"1","@k":{"a:note":"M"}}]`},
			{"row", `"b:item":[{"@":{"a:note":"M"},"k":"1"}]`, `"b:item":[{"k":"1"}]`, `"b:item":[{"@":{"a:note":"M"},"k":"1"}]`},
			{"ll", `"b:ns":[1],"@b:ns":[{"a:note":"M"}]`, `"b:ns":[1]`, `"b:ns":[1],"@b:ns":[{"a:note":"M"}]`},
			{"lex_meta", `"b:n":1,"@b:n":{"b:money":"1.0"}`, `"b:n":1,"@b:n":{"b:money":"1.00"}`, `"b:n":1,"@b:n":{"b:money":"1.0"}`},
		} {
			for _, op := range []struct {
				name  string
				wrap  string
				parse func(string) (*b.DataTree, error)
			}{
				{"valid", `{"a:x":{%s}}`, func(doc string) (*b.DataTree, error) {
					return ctxOps.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(doc))
				}},
				{"request", `{"a:r":{"x":{%s}}}`, func(doc string) (*b.DataTree, error) {
					return ctxOps.ParseOp(b.FormatJSONIETF, b.OpTypeRPC, []byte(doc))
				}},
				{"reply", `{"a:r":{"x":{%s}}}`, func(doc string) (*b.DataTree, error) {
					return ctxOps.ParseOp(b.FormatJSONIETF, b.OpTypeReply, []byte(doc))
				}},
				{"nt", `{"a:n":{"x":{%s}}}`, func(doc string) (*b.DataTree, error) {
					return ctxOps.ParseOp(b.FormatJSONIETF, b.OpTypeNotification, []byte(doc))
				}},
			} {
				t.Run(tc.name+"/"+op.name, func(t *testing.T) {
					x, err := op.parse(fmt.Sprintf(op.wrap, tc.from))
					if err != nil {
						t.Fatalf("parse from = %v", err)
					}
					defer x.Close()
					y, err := op.parse(fmt.Sprintf(op.wrap, tc.to))
					if err != nil {
						t.Fatalf("parse to = %v", err)
					}
					defer y.Close()
					if err := x.Merge(y, b.MergeOpts{}); err != nil {
						t.Fatalf("Merge = %v", err)
					}
					want := fmt.Sprintf(op.wrap, tc.want)
					if got := shrinkJSON(t, x); got != want {
						t.Errorf("Merge = %s, want %s", got, want)
					}
				})
			}
		}
	})

	t.Run("setvalue_and_newpath_update_clear_stale_raw", func(t *testing.T) {
		ctx := makeCtx(t, `
 grouping g { anyxml x; leaf yes { type string; default Y; when "../x/b:m=2.5"; } }
 uses g;
 rpc r { input { uses g; } output { uses g; } }
 notification n { uses g; }`)
		for _, op := range []struct {
			name   string
			wrap   string
			base   string
			output bool
			parse  func(string) (*b.DataTree, error)
		}{
			{"parse", `{"a:x":{%s}}`, "/a:", false, func(doc string) (*b.DataTree, error) {
				return ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(doc))
			}},
			{"request", `{"a:r":{"x":{%s}}}`, "/a:r/", false, func(doc string) (*b.DataTree, error) {
				return ctx.ParseOp(b.FormatJSONIETF, b.OpTypeRPC, []byte(doc))
			}},
			{"reply", `{"a:r":{"x":{%s}}}`, "/a:r/", true, func(doc string) (*b.DataTree, error) {
				return ctx.ParseOp(b.FormatJSONIETF, b.OpTypeReply, []byte(doc))
			}},
			{"nt", `{"a:n":{"x":{%s}}}`, "/a:n/", false, func(doc string) (*b.DataTree, error) {
				return ctx.ParseOp(b.FormatJSONIETF, b.OpTypeNotification, []byte(doc))
			}},
		} {
			for _, how := range []string{"set", "newpath"} {
				t.Run(op.name+"/"+how, func(t *testing.T) {
					doc := fmt.Sprintf(op.wrap, `"b:m":"1.00","@b:m":{"a:note":"N"}`)
					tr, err := op.parse(doc)
					if err != nil {
						t.Fatalf("parse = %v", err)
					}
					defer tr.Close()
					p := op.base + "x/b:m"
					if how == "set" {
						changed, serr := tr.SetValue(p, "2.5")
						if serr != nil || !changed {
							t.Fatalf("SetValue = %v, %v; want true, nil", changed, serr)
						}
					} else {
						v := "2.5"
						if _, nerr := tr.NewPath(p, &v, b.NewPathOpts{Update: true, Output: op.output}); nerr != nil {
							t.Fatalf("NewPath = %v", nerr)
						}
					}
					want := fmt.Sprintf(op.wrap, `"b:m":"2.5","@b:m":{"a:note":"N"}`)
					got := shrinkJSON(t, tr)
					if got != want {
						t.Errorf("JSON = %s, want %s", got, want)
					}
					if err := tr.AddDefaults(b.ImplicitOpts{Output: op.output}); err != nil {
						t.Fatalf("AddDefaults = %v", err)
					}
					afterAdd := allJSONNoMount(t, tr)
					if !strings.Contains(afterAdd, `"Y"`) {
						t.Errorf("AddDefaults = %s, want default Y", afterAdd)
					}
					reparsed, err := op.parse(got)
					if err != nil {
						t.Fatalf("reparse JSON = %v", err)
					}
					defer reparsed.Close()
					if err := reparsed.AddDefaults(b.ImplicitOpts{Output: op.output}); err != nil {
						t.Fatalf("reparsed AddDefaults = %v", err)
					}
					if gotReparsed := allJSONNoMount(t, reparsed); gotReparsed != afterAdd {
						t.Errorf("reparsed AddDefaults = %s, want %s", gotReparsed, afterAdd)
					}
					if op.name == "parse" {
						lyb, err := tr.Serialize(b.FormatLYB, b.DefaultSerializeFlags())
						if err != nil {
							t.Fatalf("Serialize LYB = %v", err)
						}
						fromLYB, err := ctx.Parse(b.FormatLYB, b.ParseMode{Strict: true, ParseOnly: true}, lyb)
						if err != nil {
							t.Fatalf("Parse LYB = %v", err)
						}
						defer fromLYB.Close()
						if gotLYB := shrinkJSON(t, fromLYB); gotLYB != want {
							t.Errorf("LYB JSON = %s, want %s", gotLYB, want)
						}
					}
				})
			}
		}
	})

	t.Run("unlink_from_anyxml_canonicalizes_ordinary_data", func(t *testing.T) {
		ctx := makeCtx(t, `anyxml x;`)
		for _, tc := range []struct{ name, frag, want string }{
			{"leaflist_with_notes", `"ns":[2,1],"@ns":[{"a:note":"two"},{"a:note":"one"}]`, `"ns":[1,2],"@ns":[{"a:note":"one"},{"a:note":"two"}]`},
			{"system_list", `"items":[{"id":2},{"id":1}]`, `"items":[{"id":1},{"id":2}]`},
		} {
			for _, how := range []string{"unlink", "first", "last", "before", "after", "merge"} {
				t.Run(tc.name+"/"+how, func(t *testing.T) {
					donorDoc := `{"a:x":{"b:row":[{"k":"a",` + tc.frag + `}]}}`
					donor, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(donorDoc))
					if err != nil {
						t.Fatalf("Parse donor = %v", err)
					}
					defer donor.Close()
					row, err := donor.UnlinkPath("/a:x/b:row[k='a']")
					if err != nil {
						t.Fatalf("UnlinkPath = %v", err)
					}
					defer row.Close()
					var target *b.DataTree
					if how == "unlink" {
						target = row
					} else {
						target, err = ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(`{"b:row":[{"k":"z"}]}`))
						if err != nil {
							t.Fatalf("Parse target = %v", err)
						}
						defer target.Close()
						if how == "merge" {
							err = target.Merge(row, b.MergeOpts{})
						} else {
							list, lerr := target.UserOrderedListAt("/b:row[k='z']")
							if lerr != nil {
								t.Fatalf("UserOrderedListAt = %v", lerr)
							}
							switch how {
							case "first":
								err = list.InsertFirst(row)
							case "last":
								err = list.InsertLast(row)
							case "before":
								err = list.InsertBefore(0, row)
							case "after":
								err = list.InsertAfter(0, row)
							}
						}
						if err != nil {
							t.Fatalf("%s = %v", how, err)
						}
					}
					got := shrinkJSON(t, target)
					if !strings.Contains(got, tc.want) {
						t.Errorf("JSON = %s, want %s", got, tc.want)
					}
					if err := target.Validate(b.ValidateMode{}); err != nil {
						t.Fatalf("Validate = %v", err)
					}
					if end := shrinkJSON(t, target); !strings.Contains(end, tc.want) {
						t.Errorf("after Validate = %s, want %s", end, tc.want)
					}
				})
			}
		}
	})

	t.Run("quoted_int64_leading_zeros_decimal", func(t *testing.T) {
		ctx := makeCtx(t, `
 anyxml x;
 leaf yes { type string; default Y; when "../x/b:s=12"; }`)
		tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(`{"a:x":{"b:s":"0012"}}`))
		if err != nil {
			t.Fatalf("Parse = %v", err)
		}
		defer tr.Close()
		sel, err := tr.Select("/a:x/b:s[.=12]")
		if err != nil || sel.Len() != 1 {
			t.Errorf("Select = %d, %v; want 1", sel.Len(), err)
		}
		xmlBytes, err := tr.Serialize(b.FormatXML, b.SerializeFlags{Shrink: true, Siblings: true})
		if err != nil {
			t.Fatalf("Serialize XML = %v", err)
		}
		if !strings.Contains(string(xmlBytes), `<s xmlns="urn:b">12</s>`) {
			t.Errorf("XML = %s, want 12 (not octal 10)", string(xmlBytes))
		}
		if got := shrinkJSON(t, tr); got != `{"a:x":{"b:s":"0012"}}` {
			t.Errorf("JSON = %s, want raw 0012", got)
		}
		if gotAll := allJSONNoMount(t, tr); !strings.Contains(gotAll, `"a:yes":"Y"`) {
			t.Errorf("all = %s, want a:yes=Y", gotAll)
		}
		ord, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(`{"b:s":"0012"}`))
		if err != nil {
			t.Fatalf("Parse ordinary = %v", err)
		}
		defer ord.Close()
		if got := shrinkJSON(t, ord); got != `{"b:s":"12"}` {
			t.Errorf("ordinary JSON = %s, want 12", got)
		}
	})

	t.Run("nested_anydata_inside_anyxml_lyb_order", func(t *testing.T) {
		ctx := makeCtx(t, `anyxml x; anydata payload;`)
		doc := `{"a:x":{"a:payload":{"b:ns":[2,1],"@b:ns":[{"a:note":"two"},{"a:note":"one"}]}}}`
		tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(doc))
		if err != nil {
			t.Fatalf("Parse = %v", err)
		}
		defer tr.Close()
		lyb, err := tr.Serialize(b.FormatLYB, b.DefaultSerializeFlags())
		if err != nil {
			t.Fatalf("Serialize LYB = %v", err)
		}
		fromLYB, err := ctx.Parse(b.FormatLYB, b.ParseMode{Strict: true}, lyb)
		if err != nil {
			t.Fatalf("Parse LYB = %v", err)
		}
		defer fromLYB.Close()
		if got := shrinkJSON(t, fromLYB); got != doc {
			t.Errorf("LYB JSON = %s, want %s", got, doc)
		}
	})

	t.Run("annotation_raw_spellings_inside_anyxml", func(t *testing.T) {
		ctx := makeCtx(t, `anyxml x;`)
		for _, tc := range []struct{ name, frag, want string }{
			{"decimal_after", `"b:n":1,"@b:n":{"b:money":"1.00"}`, `{"a:x":{"b:n":1,"@b:n":{"b:money":"1.00"}}}`},
			{"decimal_before", `"@b:n":{"b:money":"1.00"},"b:n":1`, `{"a:x":{"b:n":1,"@b:n":{"b:money":"1.00"}}}`},
			{"bits", `"b:n":1,"@b:n":{"b:bits":"y x"}`, `{"a:x":{"b:n":1,"@b:n":{"b:bits":"y x"}}}`},
			{"identity_local", `"b:n":1,"@b:n":{"b:id":"red"}`, `{"a:x":{"b:n":1,"@b:n":{"b:id":"red"}}}`},
			{"row", `"b:item":[{"@":{"b:money":"1.00"},"k":"1"}]`, `{"a:x":{"b:item":[{"@":{"b:money":"1.00"},"k":"1"}]}}`},
			{"leaflist", `"b:ns":[3,1,2],"@b:ns":[{"b:money":"1.00"},null,{"b:money":"2.00"}]`, `{"a:x":{"b:ns":[3,1,2],"@b:ns":[{"b:money":"1.00"},null,{"b:money":"2.00"}]}}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				doc := `{"a:x":{` + tc.frag + `}}`
				tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(doc))
				if err != nil {
					t.Fatalf("Parse = %v", err)
				}
				defer tr.Close()
				if got := shrinkJSON(t, tr); got != tc.want {
					t.Errorf("JSON = %s, want %s", got, tc.want)
				}
				dup, err := tr.Duplicate()
				if err != nil {
					t.Fatalf("Duplicate = %v", err)
				}
				defer dup.Close()
				if got := shrinkJSON(t, dup); got != tc.want {
					t.Errorf("Duplicate = %s, want %s", got, tc.want)
				}
				sl, err := tr.Slice([]string{"/a:x"})
				if err != nil {
					t.Fatalf("Slice = %v", err)
				}
				defer sl.Close()
				if got := shrinkJSON(t, sl); got != tc.want {
					t.Errorf("Slice = %s, want %s", got, tc.want)
				}
				lyb, err := tr.Serialize(b.FormatLYB, b.DefaultSerializeFlags())
				if err != nil {
					t.Fatalf("Serialize LYB = %v", err)
				}
				fromLYB, err := ctx.Parse(b.FormatLYB, b.ParseMode{Strict: true, ParseOnly: true}, lyb)
				if err != nil {
					t.Fatalf("Parse LYB = %v", err)
				}
				defer fromLYB.Close()
				if got := shrinkJSON(t, fromLYB); got != tc.want {
					t.Errorf("LYB = %s, want %s", got, tc.want)
				}
			})
		}

		// Diff detects lexical-only annotation spelling difference inside anyxml.
		a, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(`{"a:x":{"b:n":1,"@b:n":{"b:money":"1.0"}}}`))
		if err != nil {
			t.Fatalf("Parse a = %v", err)
		}
		defer a.Close()
		z, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(`{"a:x":{"b:n":1,"@b:n":{"b:money":"1.00"}}}`))
		if err != nil {
			t.Fatalf("Parse z = %v", err)
		}
		defer z.Close()
		d, err := a.Diff(z, b.DiffOpts{})
		if err != nil {
			t.Fatalf("Diff = %v", err)
		}
		defer d.Close()
		if len(d.Edits()) != 1 {
			t.Errorf("Diff edits = %d, want 1", len(d.Edits()))
		}
		if err := a.DiffApply(d); err != nil {
			t.Fatalf("DiffApply = %v", err)
		}
		if got := shrinkJSON(t, a); got != `{"a:x":{"b:n":1,"@b:n":{"b:money":"1.00"}}}` {
			t.Errorf("after DiffApply = %s, want 1.00", got)
		}
	})
}

func TestAnyxmlSetValueInPlaceEmptyArraysLiteralMergeEditAndShortMeta(t *testing.T) {
	makeCtx := func(t *testing.T, aBody string) *b.Context {
		t.Helper()
		return constraintContext(t,
			"b", `module b {
 yang-version 1.1;
 namespace "urn:b";
 prefix b;
 import ietf-yang-metadata { prefix md; }
 md:annotation money { type decimal64 { fraction-digits 2; } }
 leaf n { type uint8; }
 list item {
  key k;
  leaf k { type int64; }
  leaf v { type decimal64 { fraction-digits 2; } }
  leaf-list ns { type uint8; }
 }
 leaf-list ns { type uint8; }
 container box {
  presence yes;
  leaf req { type uint8; mandatory true; }
  leaf-list ns { type uint8; }
 }
 anydata data;
}`,
			"a", `module a {
 yang-version 1.1;
 namespace "urn:a";
 prefix a;
 import b { prefix b; }
 import ietf-yang-metadata { prefix md; }
 md:annotation note { type string; }
`+aBody+`
}`)
	}

	stripMount := func(s string) string {
		s = strings.ReplaceAll(s, `,"ietf-yang-schema-mount:schema-mounts":{}`, "")
		s = strings.ReplaceAll(s, `"ietf-yang-schema-mount:schema-mounts":{},`, "")
		s = strings.ReplaceAll(s, `"ietf-yang-schema-mount:schema-mounts":{}`, "")
		return s
	}
	shrinkJSON := func(t *testing.T, tr *b.DataTree) string {
		t.Helper()
		raw, err := tr.Serialize(b.FormatJSONIETF, b.SerializeFlags{Siblings: true, Shrink: true})
		if err != nil {
			t.Fatalf("Serialize JSON = %v", err)
		}
		return stripMount(string(raw))
	}
	allJSONNoMount := func(t *testing.T, tr *b.DataTree) string {
		t.Helper()
		raw, err := tr.Serialize(b.FormatJSONIETF, b.SerializeFlags{
			Siblings:     true,
			Shrink:       true,
			WithDefaults: b.WithDefaultsAll,
		})
		if err != nil {
			t.Fatalf("Serialize JSON all = %v", err)
		}
		return stripMount(string(raw))
	}
	roundTripLYB := func(t *testing.T, ctx *b.Context, tr *b.DataTree) string {
		t.Helper()
		lyb, err := tr.Serialize(b.FormatLYB, b.DefaultSerializeFlags())
		if err != nil {
			t.Fatalf("Serialize LYB = %v", err)
		}
		fromLYB, err := ctx.Parse(b.FormatLYB, b.ParseMode{Strict: true, ParseOnly: true}, lyb)
		if err != nil {
			t.Fatalf("Parse LYB = %v", err)
		}
		t.Cleanup(func() { fromLYB.Close() })
		return shrinkJSON(t, fromLYB)
	}

	t.Run("setvalue_keeps_array_order_and_untouched_descendants", func(t *testing.T) {
		ctx := makeCtx(t, `
 anyxml x;
 leaf yes { type string; default Y; when "../x/b:ns[2]=2"; }
 leaf extra { type string; when "../x/b:ns[2]=2"; }`)
		for _, tc := range []struct {
			name string
			doc  string
			path string
			val  string
			want string
		}{
			{
				name: "ll_first",
				doc:  `{"a:x":{"b:ns":[1,2,3],"@b:ns":[{"a:note":"A"},{"a:note":"B"},{"a:note":"C"}]},"a:extra":"V"}`,
				path: "/a:x/b:ns[.='1']",
				val:  "0",
				want: `{"a:x":{"b:ns":[0,2,3],"@b:ns":[{"a:note":"A"},{"a:note":"B"},{"a:note":"C"}]},"a:extra":"V"}`,
			},
			{
				name: "ll_middle",
				doc:  `{"a:x":{"b:ns":[3,2,1],"@b:ns":[{"a:note":"A"},{"a:note":"B"},{"a:note":"C"}]}}`,
				path: "/a:x/b:ns[.='2']",
				val:  "4",
				want: `{"a:x":{"b:ns":[3,4,1],"@b:ns":[{"a:note":"A"},{"a:note":"B"},{"a:note":"C"}]}}`,
			},
			{
				name: "ll_last",
				doc:  `{"a:x":{"b:ns":[1,2,3],"@b:ns":[{"a:note":"A"},{"a:note":"B"},{"b:money":"3.00"}]}}`,
				path: "/a:x/b:ns[.='3']",
				val:  "4",
				want: `{"a:x":{"b:ns":[1,2,4],"@b:ns":[{"a:note":"A"},{"a:note":"B"},{"b:money":"3.00"}]}}`,
			},
			{
				name: "key_first_preserves_descendants",
				doc:  `{"a:x":{"b:item":[{"k":"1","v":"1.00","@v":{"b:money":"3.00"},"ns":[2,1]},{"k":"2"}]}}`,
				path: "/a:x/b:item[k='1']/k",
				val:  "0",
				want: `{"a:x":{"b:item":[{"k":"0","v":"1.00","@v":{"b:money":"3.00"},"ns":[2,1]},{"k":"2"}]}}`,
			},
			{
				name: "key_last_preserves_descendants",
				doc:  `{"a:x":{"b:item":[{"k":"1"},{"k":"2","v":"1.00","@v":{"b:money":"3.00"},"ns":[2,1]}]}}`,
				path: "/a:x/b:item[k='2']/k",
				val:  "3",
				want: `{"a:x":{"b:item":[{"k":"1"},{"k":"3","v":"1.00","@v":{"b:money":"3.00"},"ns":[2,1]}]}}`,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(tc.doc))
				if err != nil {
					t.Fatalf("Parse = %v", err)
				}
				t.Cleanup(func() { tr.Close() })
				ch, err := tr.SetValue(tc.path, tc.val)
				if err != nil || !ch {
					t.Fatalf("SetValue = %v, %v; want true, nil", ch, err)
				}
				if got := shrinkJSON(t, tr); got != tc.want {
					t.Errorf("JSON = %s, want %s", got, tc.want)
				}
				if gotLYB := roundTripLYB(t, ctx, tr); gotLYB != tc.want {
					t.Errorf("LYB = %s, want %s", gotLYB, tc.want)
				}
				if tc.name == "ll_first" {
					if err := tr.AddDefaults(b.ImplicitOpts{}); err != nil {
						t.Fatalf("AddDefaults = %v", err)
					}
					if err := tr.Validate(b.ValidateMode{}); err != nil {
						t.Fatalf("Validate = %v", err)
					}
					all := allJSONNoMount(t, tr)
					if !strings.Contains(all, `"a:yes":"Y"`) || !strings.Contains(all, `"a:extra":"V"`) {
						t.Errorf("dependent nodes lost after SetValue: %s", all)
					}
				}
			})
		}
	})

	t.Run("empty_child_arrays_and_null_leaflist_notes", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			step     string
			path     string
			frag     string
			wantFrag string
		}{
			{"empty_ll_after_key", "b:item/b:k", "/a:x/b:item/k", `"b:item":[{"k":"1","ns":[]}]`, ""},
			{"empty_ll_before_key", "b:item/b:k", "/a:x/b:item/k", `"b:item":[{"ns":[],"k":"1"}]`, `"b:item":[{"k":"1","ns":[]}]`},
			{"all_null_ll_notes", "b:item/b:k", "/a:x/b:item/k", `"b:item":[{"k":"1","ns":[1,2],"@ns":[null,null]}]`, ""},
			{"empty_ll_notes", "b:item/b:k", "/a:x/b:item/k", `"b:item":[{"k":"1","ns":[1,2],"@ns":[]}]`, ""},
			{"top_all_null_ll_notes", "b:ns", "/a:x/b:ns", `"b:ns":[1,2],"@b:ns":[null,null]`, ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ctx := makeCtx(t, `
 anyxml x;
 leaf yes { type string; default Y; when "../x/`+tc.step+`=1"; }`)
				doc := `{"a:x":{` + tc.frag + `}}`
				wantFrag := tc.wantFrag
				if wantFrag == "" {
					wantFrag = tc.frag
				}
				want := `{"a:x":{` + wantFrag + `}}`
				tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(doc))
				if err != nil {
					t.Fatalf("Parse = %v", err)
				}
				t.Cleanup(func() { tr.Close() })
				sel, err := tr.Select(tc.path)
				if err != nil || sel.Len() == 0 {
					t.Errorf("Select(%s) = %d, %v; want >0", tc.path, sel.Len(), err)
				}
				if got := shrinkJSON(t, tr); got != want {
					t.Errorf("JSON = %s, want %s", got, want)
				}
				if gotLYB := roundTripLYB(t, ctx, tr); gotLYB != want {
					t.Errorf("LYB = %s, want %s", gotLYB, want)
				}
				if _, err := tr.Serialize(b.FormatXML, b.SerializeFlags{Siblings: true, Shrink: true}); err != nil {
					t.Errorf("Serialize XML = %v, want nil", err)
				}
				if err := tr.AddDefaults(b.ImplicitOpts{}); err != nil {
					t.Fatalf("AddDefaults = %v", err)
				}
				if all := allJSONNoMount(t, tr); !strings.Contains(all, `"a:yes":"Y"`) {
					t.Errorf("AddDefaults = %s, want a:yes=Y", all)
				}
			})
		}
	})

	t.Run("merge_refuses_duplicate_at_member", func(t *testing.T) {
		ctx := makeCtx(t, `anyxml x;`)
		for _, tc := range []struct {
			name string
			dst  string
			src  string
		}{
			{
				name: "container_literal_at",
				dst:  `{"a:x":{"b:box":{"@":{"a:note":"M"},"req":1}}}`,
				src:  `{"a:x":{"b:box":{"@":12,"req":1}}}`,
			},
			{
				name: "anydata_literal_at",
				dst:  `{"a:x":{"b:data":{"@":{"a:note":"M"},"b:n":1}}}`,
				src:  `{"a:x":{"b:data":{"@":{"other":"x"},"b:n":1}}}`,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dst, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(tc.dst))
				if err != nil {
					t.Fatalf("Parse dst = %v", err)
				}
				t.Cleanup(func() { dst.Close() })
				src, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(tc.src))
				if err != nil {
					t.Fatalf("Parse src = %v", err)
				}
				t.Cleanup(func() { src.Close() })
				before := shrinkJSON(t, dst)
				err = dst.Merge(src, b.MergeOpts{})
				var detail *b.Error
				if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeValidate {
					t.Fatalf("Merge = %v, want CAMBIUM_E0003", err)
				}
				if after := shrinkJSON(t, dst); after != before || strings.Count(after, `"@":`) > 1 {
					t.Errorf("dst mutated or has duplicate @: got %s, want %s", after, before)
				}
			})
		}
	})

	t.Run("newpath_replaces_or_refuses_literal_members", func(t *testing.T) {
		ctx := makeCtx(t, `anyxml x;`)
		for _, tc := range []struct {
			name      string
			doc       string
			path      string
			val       string
			key       string
			updOK     bool
			wantAfter string
		}{
			{
				name:      "scalar_leaf",
				doc:       `{"a:x":{"b:n":"hi"}}`,
				path:      "/a:x/b:n",
				val:       "2",
				key:       "b:n",
				updOK:     true,
				wantAfter: `{"a:x":{"b:n":2}}`,
			},
			{
				name:      "leaf_with_literal_meta",
				doc:       `{"a:x":{"b:n":1,"@b:n":{"weird":"M"}}}`,
				path:      "/a:x/b:n",
				val:       "2",
				key:       "b:n",
				updOK:     true,
				wantAfter: `{"a:x":{"b:n":2,"@b:n":{"weird":"M"}}}`,
			},
			{
				name:  "literal_leaflist",
				doc:   `{"a:x":{"b:ns":[1,"two"]}}`,
				path:  "/a:x/b:ns",
				val:   "3",
				key:   "b:ns",
				updOK: false,
			},
			{
				name:  "literal_list_bad_key",
				doc:   `{"a:x":{"b:item":[{"k":"bad"}]}}`,
				path:  "/a:x/b:item[k='2']/v",
				val:   "3.0",
				key:   "b:item",
				updOK: false,
			},
		} {
			for _, update := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/update_%t", tc.name, update), func(t *testing.T) {
					tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(tc.doc))
					if err != nil {
						t.Fatalf("Parse = %v", err)
					}
					t.Cleanup(func() { tr.Close() })
					before := shrinkJSON(t, tr)
					v := tc.val
					_, err = tr.NewPath(tc.path, &v, b.NewPathOpts{Update: update})
					got := shrinkJSON(t, tr)
					if update && tc.updOK {
						if err != nil {
							t.Fatalf("NewPath(Update: true) = %v, want nil", err)
						}
						if got != tc.wantAfter {
							t.Errorf("JSON = %s, want %s", got, tc.wantAfter)
						}
					} else {
						var detail *b.Error
						if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeDataPath {
							t.Fatalf("NewPath(Update: %t) = %v, want CAMBIUM_E0006", update, err)
						}
						if got != before {
							t.Errorf("mutated on error: got %s, want %s", got, before)
						}
					}
					if strings.Count(got, `"`+tc.key+`":`) > 1 {
						t.Errorf("duplicate JSON member %q in %s", tc.key, got)
					}
				})
			}
		}
		t.Run("modeled_list_with_opaque_child", func(t *testing.T) {
			tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
				[]byte(`{"a:x":{"b:item":[{"k":"1","other":"x"}]}}`))
			if err != nil {
				t.Fatalf("Parse = %v", err)
			}
			defer tr.Close()
			v := "3.0"
			if _, err := tr.NewPath("/a:x/b:item[k='2']/v", &v, b.NewPathOpts{}); err != nil {
				t.Fatalf("NewPath = %v", err)
			}
			got := shrinkJSON(t, tr)
			if strings.Count(got, `"b:item":`) != 1 || got != `{"a:x":{"b:item":[{"k":"1","other":"x"},{"k":"2","v":"3.0"}]}}` {
				t.Errorf("JSON = %s", got)
			}
		})
	})

	t.Run("short_leaflist_meta_array_length_and_diff", func(t *testing.T) {
		ctx := makeCtx(t, `anyxml x;`)
		const shortDoc = `{"a:x":{"b:ns":[1,2],"@b:ns":[{"a:note":"M"}]}}`
		const beforeDoc = `{"a:x":{"@b:ns":[{"a:note":"M"}],"b:ns":[1,2]}}`
		const paddedDoc = `{"a:x":{"b:ns":[1,2],"@b:ns":[{"a:note":"M"},null]}}`
		for _, tc := range []struct{ name, doc string }{
			{"meta_after", shortDoc},
			{"meta_before", beforeDoc},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(tc.doc))
				if err != nil {
					t.Fatalf("Parse = %v", err)
				}
				t.Cleanup(func() { tr.Close() })
				if got := shrinkJSON(t, tr); got != shortDoc {
					t.Errorf("JSON = %s, want %s", got, shortDoc)
				}
				if gotLYB := roundTripLYB(t, ctx, tr); gotLYB != shortDoc {
					t.Errorf("LYB = %s, want %s", gotLYB, shortDoc)
				}
			})
		}

		shortTree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(shortDoc))
		if err != nil {
			t.Fatalf("Parse short = %v", err)
		}
		defer shortTree.Close()
		paddedTree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(paddedDoc))
		if err != nil {
			t.Fatalf("Parse padded = %v", err)
		}
		defer paddedTree.Close()

		d, err := paddedTree.Diff(shortTree, b.DiffOpts{})
		if err != nil {
			t.Fatalf("Diff = %v", err)
		}
		defer d.Close()
		if len(d.Edits()) != 1 {
			t.Fatalf("Diff edits = %d, want 1", len(d.Edits()))
		}
		if err := paddedTree.DiffApply(d); err != nil {
			t.Fatalf("DiffApply = %v", err)
		}
		if got := shrinkJSON(t, paddedTree); got != shortDoc {
			t.Errorf("after DiffApply = %s, want %s", got, shortDoc)
		}
	})
}

func TestAnyxmlEmptyChildXPathOpaqueNewPathLiteralMetaCollisionsAndLLMetaMove(t *testing.T) {
	makeCtx := func(t *testing.T, aBody string) *b.Context {
		t.Helper()
		return constraintContext(t,
			"b", `module b {
 yang-version 1.1;
 namespace "urn:b";
 prefix b;
 import ietf-yang-metadata { prefix md; }
 leaf n { type uint8; }
 list item {
  key k;
  leaf k { type int64; }
  leaf-list ns { type uint8; }
 }
 leaf-list ns { type uint8; }
}`,
			"a", `module a {
 yang-version 1.1;
 namespace "urn:a";
 prefix a;
 import b { prefix b; }
 import ietf-yang-metadata { prefix md; }
 md:annotation note { type string; }
`+aBody+`
}`)
	}

	stripMount := func(s string) string {
		s = strings.ReplaceAll(s, `,"ietf-yang-schema-mount:schema-mounts":{}`, "")
		s = strings.ReplaceAll(s, `"ietf-yang-schema-mount:schema-mounts":{},`, "")
		s = strings.ReplaceAll(s, `"ietf-yang-schema-mount:schema-mounts":{}`, "")
		return s
	}
	shrinkJSON := func(t *testing.T, tr *b.DataTree) string {
		t.Helper()
		raw, err := tr.Serialize(b.FormatJSONIETF, b.SerializeFlags{Siblings: true, Shrink: true})
		if err != nil {
			t.Fatalf("Serialize JSON = %v", err)
		}
		return stripMount(string(raw))
	}
	allJSONNoMount := func(t *testing.T, tr *b.DataTree) string {
		t.Helper()
		raw, err := tr.Serialize(b.FormatJSONIETF, b.SerializeFlags{
			Siblings:     true,
			Shrink:       true,
			WithDefaults: b.WithDefaultsAll,
		})
		if err != nil {
			t.Fatalf("Serialize JSON all = %v", err)
		}
		return stripMount(string(raw))
	}

	t.Run("empty_child_array_invisible_to_xpath_and_paired_empty_meta_detach", func(t *testing.T) {
		ctx := makeCtx(t, `
 anyxml x;
 leaf yes { type string; default Y; when "../x/b:item/b:k=1 and not(../x/b:item/b:ns)"; }
 leaf extra { type string; when "../x/b:item/b:k=1 and not(../x/b:item/b:ns)"; }`)
		for _, tc := range []struct{ name, frag string }{
			{"pair", `"b:item":[{"k":"1","ns":[],"@ns":[]}]`},
			{"back", `"b:item":[{"k":"1","@ns":[],"ns":[]}]`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				doc := `{"a:x":{` + tc.frag + `}}`
				src, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(doc))
				if err != nil {
					t.Fatalf("Parse src = %v", err)
				}
				t.Cleanup(func() { src.Close() })
				nsSel, err := src.Select("/a:x/b:item/b:ns")
				if err != nil || nsSel.Len() != 0 {
					t.Errorf("Select(/a:x/b:item/b:ns) = %d, %v; want 0, nil", nsSel.Len(), err)
				}
				if _, err := src.Serialize(b.FormatXML, b.SerializeFlags{Siblings: true, Shrink: true}); err != nil {
					t.Errorf("Serialize XML = %v, want nil", err)
				}

				dst, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true},
					[]byte(`{"a:x":{"b:item":[{"k":"1"}]},"a:extra":"V","@a:extra":{"a:note":"M"}}`))
				if err != nil {
					t.Fatalf("Parse dst = %v", err)
				}
				t.Cleanup(func() { dst.Close() })
				if err := dst.Merge(src, b.MergeOpts{}); err != nil {
					t.Fatalf("Merge = %v", err)
				}
				if err := dst.AddDefaults(b.ImplicitOpts{}); err != nil {
					t.Fatalf("AddDefaults = %v", err)
				}
				if err := dst.Validate(b.ValidateMode{}); err != nil {
					t.Fatalf("Validate = %v", err)
				}
				all := allJSONNoMount(t, dst)
				if !strings.Contains(all, `"a:yes":"Y"`) || !strings.Contains(all, `"a:note":"M"`) {
					t.Errorf("after Merge+Validate = %s, want a:yes=Y and a:note=M", all)
				}

				row, err := src.UnlinkPath("/a:x/b:item[k='1']")
				if err != nil {
					t.Fatalf("UnlinkPath = %v", err)
				}
				t.Cleanup(func() { row.Close() })
				if got := shrinkJSON(t, row); got != `{"b:item":[{"k":"1"}]}` {
					t.Errorf("detached JSON = %s, want {\"b:item\":[{\"k\":\"1\"}]}", got)
				}
				if err := row.Validate(b.ValidateMode{}); err != nil {
					t.Errorf("detached Validate = %v", err)
				}
			})
		}
	})

	t.Run("opaque_newpath_preserves_unprefixed_and_replaces_matching_member", func(t *testing.T) {
		ctx := makeCtx(t, `anyxml x; leaf n { type uint8; }`)
		const doc = `{"a:x":{"n":"keep","a:n":"old","b:n":[1,2]}}`

		tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(doc))
		if err != nil {
			t.Fatalf("Parse = %v", err)
		}
		defer tr.Close()
		v := "new"
		_, err = tr.NewPath("/a:x/a:n", &v, b.NewPathOpts{Opaque: true, Update: false})
		var detail *b.Error
		if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeDataPath {
			t.Fatalf("NewPath(Update: false) = %v, want CAMBIUM_E0006", err)
		}
		if got := shrinkJSON(t, tr); got != doc {
			t.Errorf("mutated on error: got %s, want %s", got, doc)
		}

		if _, err := tr.NewPath("/a:x/a:n", &v, b.NewPathOpts{Opaque: true, Update: true}); err != nil {
			t.Fatalf("NewPath(/a:x/a:n, Update: true) = %v", err)
		}
		got := shrinkJSON(t, tr)
		if !strings.Contains(got, `"n":"keep"`) || !strings.Contains(got, `"a:n":"new"`) ||
			strings.Contains(got, `"old"`) || strings.Count(got, `"a:n":`) != 1 {
			t.Errorf("after updating a:n = %s, want n=keep and single a:n=new", got)
		}

		bad := "bad"
		if _, err := tr.NewPath("/a:x/b:n", &bad, b.NewPathOpts{Opaque: true, Update: true}); err != nil {
			t.Fatalf("NewPath(/a:x/b:n, Update: true) = %v", err)
		}
		got = shrinkJSON(t, tr)
		if !strings.Contains(got, `"b:n":"bad"`) || strings.Count(got, `"b:n":`) != 1 {
			t.Errorf("after updating b:n = %s, want single b:n=bad", got)
		}
	})

	t.Run("modeled_leaf_beside_literal_at_name_roundtrips_and_refuses_merge_collision", func(t *testing.T) {
		ctx := makeCtx(t, `
 anyxml x;
 leaf yes { type string; default Y; when "../x/b:n=2"; }
 leaf extra { type string; when "../x/b:n=2"; }`)
		tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
			[]byte(`{"a:x":{"b:n":1,"@b:n":{"other":42}}}`))
		if err != nil {
			t.Fatalf("Parse = %v", err)
		}
		defer tr.Close()

		bad := "bad"
		beforeBad := shrinkJSON(t, tr)
		if _, err := tr.NewPath("/a:x/b:n", &bad, b.NewPathOpts{Opaque: true, Update: true}); err == nil {
			t.Fatalf("NewPath(bad on modeled b:n) = nil, want error")
		}
		if got := shrinkJSON(t, tr); got != beforeBad {
			t.Errorf("mutated on invalid update: got %s, want %s", got, beforeBad)
		}

		two := "2"
		if _, err := tr.NewPath("/a:x/b:n", &two, b.NewPathOpts{Update: true}); err != nil {
			t.Fatalf("NewPath(2) = %v", err)
		}
		extra := "V"
		if _, err := tr.NewPath("/a:extra", &extra, b.NewPathOpts{}); err != nil {
			t.Fatalf("NewPath(extra) = %v", err)
		}
		if err := tr.Validate(b.ValidateMode{}); err != nil {
			t.Fatalf("Validate = %v", err)
		}
		out := shrinkJSON(t, tr)
		reparsed, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(out))
		if err != nil {
			t.Fatalf("reparse = %v", err)
		}
		defer reparsed.Close()
		sel, err := reparsed.Select("/a:x/b:n")
		if err != nil || sel.Len() != 1 {
			t.Errorf("reparsed Select(/a:x/b:n) = %d, %v; want 1", sel.Len(), err)
		}
		if err := reparsed.AddDefaults(b.ImplicitOpts{}); err != nil {
			t.Fatalf("reparsed AddDefaults = %v", err)
		}
		if err := reparsed.Validate(b.ValidateMode{}); err != nil {
			t.Errorf("reparsed Validate = %v", err)
		}
		if all := allJSONNoMount(t, reparsed); !strings.Contains(all, `"a:yes":"Y"`) {
			t.Errorf("reparsed all = %s, want a:yes=Y", all)
		}

		for _, tc := range []struct{ name, dstDoc, srcDoc string }{
			{"leaf_meta_collision", `{"a:x":{"b:n":1,"@b:n":{"a:note":"M"}}}`, `{"a:x":{"b:n":1,"@b:n":{"other":42}}}`},
			{"list_row_literal_at", `{"a:x":{"b:item":[{"k":"1","@":{"a:note":"M"}}]}}`, `{"a:x":{"b:item":[{"k":"1","@":12}]}}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dst, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(tc.dstDoc))
				if err != nil {
					t.Fatalf("Parse dst = %v", err)
				}
				t.Cleanup(func() { dst.Close() })
				src, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(tc.srcDoc))
				if err != nil {
					t.Fatalf("Parse src = %v", err)
				}
				t.Cleanup(func() { src.Close() })
				before := shrinkJSON(t, dst)
				err = dst.Merge(src, b.MergeOpts{})
				var detail *b.Error
				if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeValidate {
					t.Fatalf("Merge = %v, want CAMBIUM_E0003", err)
				}
				if after := shrinkJSON(t, dst); after != before {
					t.Errorf("dst mutated: got %s, want %s", after, before)
				}
			})
		}
	})

	t.Run("leaflist_meta_len_tracks_first_entry_across_move_insert_and_remove", func(t *testing.T) {
		ctx := makeCtx(t, `anyxml x; leaf-list u { type uint8; ordered-by user; }`)
		for _, meta := range []string{`[]`, `[null]`} {
			t.Run(meta, func(t *testing.T) {
				doc := `{"a:x":{"a:u":[1,2,3],"@a:u":` + meta + `}}`
				tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(doc))
				if err != nil {
					t.Fatalf("Parse = %v", err)
				}
				t.Cleanup(func() { tr.Close() })
				list, err := tr.UserOrderedListAt("/a:x/a:u[.='1']")
				if err != nil {
					t.Fatalf("UserOrderedListAt = %v", err)
				}
				if err := list.MoveBefore(2, 0); err != nil {
					t.Fatalf("MoveBefore = %v", err)
				}
				wantMoved := `{"a:x":{"a:u":[3,1,2],"@a:u":` + meta + `}}`
				got := shrinkJSON(t, tr)
				if got != wantMoved {
					t.Errorf("after MoveBefore = %s, want %s", got, wantMoved)
				}
				self, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(got))
				if err != nil {
					t.Fatalf("Parse self = %v", err)
				}
				t.Cleanup(func() { self.Close() })
				dSelf, err := tr.Diff(self, b.DiffOpts{})
				if err != nil {
					t.Fatalf("Diff(self) = %v", err)
				}
				t.Cleanup(func() { dSelf.Close() })
				if len(dSelf.Edits()) != 0 {
					t.Errorf("Diff(self) edits = %d, want 0", len(dSelf.Edits()))
				}

				noMeta, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
					[]byte(`{"a:x":{"a:u":[3,1,2]}}`))
				if err != nil {
					t.Fatalf("Parse noMeta = %v", err)
				}
				t.Cleanup(func() { noMeta.Close() })
				dNoMeta, err := tr.Diff(noMeta, b.DiffOpts{})
				if err != nil {
					t.Fatalf("Diff(noMeta) = %v", err)
				}
				t.Cleanup(func() { dNoMeta.Close() })
				if len(dNoMeta.Edits()) != 1 {
					t.Errorf("Diff(noMeta) edits = %d, want 1", len(dNoMeta.Edits()))
				}

				// InsertFirst and RemovePath on first entry preserve @a:u.
				entry, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(`{"a:u":[4]}`))
				if err != nil {
					t.Fatalf("Parse entry = %v", err)
				}
				t.Cleanup(func() { entry.Close() })
				list2, err := tr.UserOrderedListAt("/a:x/a:u[.='3']")
				if err != nil {
					t.Fatalf("UserOrderedListAt(3) = %v", err)
				}
				if err := list2.InsertFirst(entry); err != nil {
					t.Fatalf("InsertFirst = %v", err)
				}
				if err := tr.RemovePath("/a:x/a:u[.='4']"); err != nil {
					t.Fatalf("RemovePath(4) = %v", err)
				}
				if gotAfter := shrinkJSON(t, tr); gotAfter != wantMoved {
					t.Errorf("after InsertFirst+RemovePath = %s, want %s", gotAfter, wantMoved)
				}
			})
		}
	})
}

func TestAnyxmlTransferredDefaultsEmptyArraysListOpaqueAndMetaPromotion(t *testing.T) {
	makeCtx := func(t *testing.T, aBody string) *b.Context {
		t.Helper()
		return constraintContext(t,
			"b", `module b {
 yang-version 1.1;
 namespace "urn:b";
 prefix b;
 import ietf-yang-metadata { prefix md; }
 leaf n { type uint8; }
 list item {
  key k;
  leaf k { type int64; }
  leaf v { type decimal64 { fraction-digits 2; } }
  leaf-list ns { type uint8; }
 }
 leaf-list ns { type uint8; }
 container box {
  presence yes;
  leaf req { type uint8; mandatory true; }
  leaf-list ns { type uint8; }
 }
}`,
			"a", `module a {
 yang-version 1.1;
 namespace "urn:a";
 prefix a;
 import b { prefix b; }
 import ietf-yang-metadata { prefix md; }
 md:annotation note { type string; }
`+aBody+`
}`)
	}

	stripMount := func(s string) string {
		s = strings.ReplaceAll(s, `,"ietf-yang-schema-mount:schema-mounts":{}`, "")
		s = strings.ReplaceAll(s, `"ietf-yang-schema-mount:schema-mounts":{},`, "")
		s = strings.ReplaceAll(s, `"ietf-yang-schema-mount:schema-mounts":{}`, "")
		return s
	}
	shrinkJSON := func(t *testing.T, tr *b.DataTree) string {
		t.Helper()
		raw, err := tr.Serialize(b.FormatJSONIETF, b.SerializeFlags{Siblings: true, Shrink: true})
		if err != nil {
			t.Fatalf("Serialize JSON = %v", err)
		}
		return stripMount(string(raw))
	}
	allJSONNoMount := func(t *testing.T, tr *b.DataTree) string {
		t.Helper()
		raw, err := tr.Serialize(b.FormatJSONIETF, b.SerializeFlags{
			Siblings:     true,
			Shrink:       true,
			WithDefaults: b.WithDefaultsAll,
		})
		if err != nil {
			t.Fatalf("Serialize all JSON = %v", err)
		}
		return stripMount(string(raw))
	}

	t.Run("transferred_row_defaults_in_any", func(t *testing.T) {
		ctx := makeCtx(t, `
 anyxml x;
 anydata y;
 list row {
  key k;
  ordered-by user;
  leaf k { type uint8; }
  leaf d { type string; default D; }
  leaf-list nums { type uint8; default 4; default 2; }
  container held { leaf st { type string; config false; default S; } }
 }
 leaf extra { type string; when "not(../x/a:row[a:k=2]/a:d) and not(../y/a:row[a:k=2]/a:d)"; }
 leaf yes { type string; default Y; when "not(../x/a:row[a:k=2]/a:d) and not(../y/a:row[a:k=2]/a:d)"; }
`)
		for _, root := range []string{"x", "y"} {
			t.Run(root, func(t *testing.T) {
				target, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true},
					[]byte(`{"a:`+root+`":{"a:row":[{"k":1}]},"a:extra":"V","@a:extra":{"a:note":"X"}}`))
				if err != nil {
					t.Fatalf("Parse target = %v", err)
				}
				t.Cleanup(func() { target.Close() })
				source, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
					[]byte(`{"a:row":[{"k":2,"@":{"a:note":"M"}}]}`))
				if err != nil {
					t.Fatalf("Parse source = %v", err)
				}
				t.Cleanup(func() { source.Close() })
				if err := source.AddDefaults(b.ImplicitOpts{}); err != nil {
					t.Fatalf("source.AddDefaults = %v", err)
				}
				row, err := source.UnlinkPath("/a:row[k='2']")
				if err != nil {
					t.Fatalf("UnlinkPath = %v", err)
				}
				t.Cleanup(func() { row.Close() })
				list, err := target.UserOrderedListAt("/a:" + root + "/a:row[k='1']")
				if err != nil {
					t.Fatalf("UserOrderedListAt = %v", err)
				}
				if err := list.InsertFirst(row); err != nil {
					t.Fatalf("InsertFirst = %v", err)
				}
				if err := target.AddDefaults(b.ImplicitOpts{}); err != nil {
					t.Fatalf("target.AddDefaults = %v", err)
				}
				if err := target.Validate(b.ValidateMode{}); err != nil {
					t.Fatalf("target.Validate = %v", err)
				}
				end := allJSONNoMount(t, target)
				if !strings.Contains(end, `"a:note":"X"`) || !strings.Contains(end, `"a:note":"M"`) || !strings.Contains(end, `"a:yes":"Y"`) {
					t.Errorf("lost guarded data or default: %s", end)
				}
			})
		}
	})

	t.Run("prepend_default_to_annotated_leaflist", func(t *testing.T) {
		ctx := makeCtx(t, `
 anyxml x;
 leaf-list u { type uint8; ordered-by user; default 4; }
 leaf extra { type string; when "not(../x/a:u=4)"; }
 leaf yes { type string; default Y; when "not(../x/a:u=4)"; }
`)
		for _, meta := range []string{`,"@a:u":[{"a:note":"M"}]`, `,"@a:u":[]`} {
			t.Run(meta, func(t *testing.T) {
				target, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true},
					[]byte(`{"a:x":{"a:u":[1]`+meta+`},"a:extra":"V","@a:extra":{"a:note":"X"}}`))
				if err != nil {
					t.Fatalf("Parse target = %v", err)
				}
				t.Cleanup(func() { target.Close() })
				source, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(`{"a:x":{}}`))
				if err != nil {
					t.Fatalf("Parse source = %v", err)
				}
				t.Cleanup(func() { source.Close() })
				if err := source.AddDefaults(b.ImplicitOpts{}); err != nil {
					t.Fatalf("source.AddDefaults = %v", err)
				}
				entry, err := source.UnlinkPath("/a:u[.='4']")
				if err != nil {
					t.Fatalf("UnlinkPath = %v", err)
				}
				t.Cleanup(func() { entry.Close() })
				before := allJSONNoMount(t, target)
				list, err := target.UserOrderedListAt("/a:x/a:u[.='1']")
				if err != nil {
					t.Fatalf("UserOrderedListAt = %v", err)
				}
				if err := list.InsertFirst(entry); err != nil {
					t.Fatalf("InsertFirst = %v", err)
				}
				if err := target.AddDefaults(b.ImplicitOpts{}); err != nil {
					t.Fatalf("target.AddDefaults = %v", err)
				}
				if err := target.Validate(b.ValidateMode{}); err != nil {
					t.Fatalf("target.Validate = %v", err)
				}
				if after := allJSONNoMount(t, target); after != before {
					t.Errorf("default survived prepend: got %s, want %s", after, before)
				}
			})
		}
	})

	t.Run("merge_empty_array_onto_annotated_container_and_rollback", func(t *testing.T) {
		ctx := makeCtx(t, `
 leaf pre { type string; }
 anyxml x;
 leaf extra { type string; when "../x/b:box/@a:note='M'"; }
 leaf yes { type string; default Y; when "../x/b:box/@a:note='M'"; }
`)
		target, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true},
			[]byte(`{"a:x":{"b:box":{"req":1,"@":{"a:note":"M"}}},"a:extra":"V","@a:extra":{"a:note":"X"}}`))
		if err != nil {
			t.Fatalf("Parse target = %v", err)
		}
		defer target.Close()
		source, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
			[]byte(`{"a:pre":"added","a:x":{"b:box":[]}}`))
		if err != nil {
			t.Fatalf("Parse source = %v", err)
		}
		defer source.Close()
		before := allJSONNoMount(t, target)
		err = target.Merge(source, b.MergeOpts{})
		var detail *b.Error
		if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeValidate {
			t.Fatalf("Merge = %v, want CAMBIUM_E0003", err)
		}
		if after := allJSONNoMount(t, target); after != before {
			t.Errorf("target mutated on failed merge: got %s, want %s", after, before)
		}
	})

	t.Run("nested_opaque_in_list_row_reparse", func(t *testing.T) {
		ctx := makeCtx(t, `
 anyxml x;
 leaf yes { type string; default Y; when "../x/b:item[b:k=1]"; }
 leaf extra { type string; when "../x/b:item[b:k=1]"; }
`)
		tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true},
			[]byte(`{"a:x":{"b:item":[{"k":"1","@":{"a:note":"M"}}]},"a:extra":"V","@a:extra":{"a:note":"X"}}`))
		if err != nil {
			t.Fatalf("Parse = %v", err)
		}
		defer tr.Close()
		bad := "bad"
		if _, err := tr.NewPath("/a:x/b:item[k='2']/v", &bad, b.NewPathOpts{Opaque: true}); err != nil {
			t.Fatalf("NewPath opaque = %v", err)
		}
		out := shrinkJSON(t, tr)
		reparsed, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(out))
		if err != nil {
			t.Fatalf("reparse = %v", err)
		}
		defer reparsed.Close()
		sel, err := reparsed.Select("/a:x/b:item/b:k")
		if err != nil || sel.Len() != 2 {
			t.Errorf("reparsed Select(/a:x/b:item/b:k) = %d, %v; want 2", sel.Len(), err)
		}
		if err := reparsed.Validate(b.ValidateMode{}); err != nil {
			t.Errorf("reparsed Validate = %v", err)
		}
	})

	t.Run("promote_newly_applicable_meta_and_empty_array_newpath", func(t *testing.T) {
		// Finding 5: leaf and leaf-list metadata promotion without reparse.
		ctxLeaf := makeCtx(t, `
 anyxml x;
 leaf yes { type string; default Y; when "../x/b:n/@a:note='M'"; }
 leaf extra { type string; when "not(../x/b:n/@a:note='M')"; }
`)
		trLeaf, err := ctxLeaf.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
			[]byte(`{"a:x":{"b:n":"old","@b:n":{"a:note":"M"}}}`))
		if err != nil {
			t.Fatalf("Parse leaf = %v", err)
		}
		defer trLeaf.Close()
		two := "2"
		if _, err := trLeaf.NewPath("/a:x/b:n", &two, b.NewPathOpts{Update: true}); err != nil {
			t.Fatalf("NewPath b:n = %v", err)
		}
		v := "V"
		if _, err := trLeaf.NewPath("/a:extra", &v, b.NewPathOpts{}); err != nil {
			t.Fatalf("NewPath extra = %v", err)
		}
		if err := trLeaf.AddDefaults(b.ImplicitOpts{}); err != nil {
			t.Fatalf("AddDefaults = %v", err)
		}
		if got := allJSONNoMount(t, trLeaf); !strings.Contains(got, `"a:yes":"Y"`) {
			t.Errorf("promoted leaf annotation missing a:yes: %s", got)
		}
		if _, err := trLeaf.Serialize(b.FormatXML, b.SerializeFlags{Siblings: true, Shrink: true}); err != nil {
			t.Errorf("Serialize XML after promotion = %v", err)
		}
		if err := trLeaf.Validate(b.ValidateMode{}); err == nil {
			t.Errorf("Validate unexpectedly succeeded; want error on extra")
		}

		ctxLL := makeCtx(t, `
 anyxml x;
 leaf-list u { type uint8; ordered-by user; }
 leaf yes { type string; default Y; when "../x/b:ns/@a:note='M'"; }
`)
		trLL, err := ctxLL.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
			[]byte(`{"a:x":{"b:ns":[1],"@b:ns":[null,{"a:note":"M"}]}}`))
		if err != nil {
			t.Fatalf("Parse ll = %v", err)
		}
		defer trLL.Close()
		if _, err := trLL.NewPath("/a:x/b:ns", &two, b.NewPathOpts{}); err != nil {
			t.Fatalf("NewPath b:ns = %v", err)
		}
		if err := trLL.AddDefaults(b.ImplicitOpts{}); err != nil {
			t.Fatalf("ll AddDefaults = %v", err)
		}
		if got := allJSONNoMount(t, trLL); !strings.Contains(got, `"a:yes":"Y"`) {
			t.Errorf("promoted leaflist annotation missing a:yes: %s", got)
		}

		// Finding 6: UserOrderedList insert refuses duplicate literal @a:u without mutation.
		dstLit, err := ctxLL.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
			[]byte(`{"a:x":{"a:u":[1],"@a:u":12}}`))
		if err != nil {
			t.Fatalf("Parse dstLit = %v", err)
		}
		defer dstLit.Close()
		srcAnn, err := ctxLL.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
			[]byte(`{"a:u":[2],"@a:u":[{"a:note":"M"}]}`))
		if err != nil {
			t.Fatalf("Parse srcAnn = %v", err)
		}
		defer srcAnn.Close()
		oldDst, oldSrc := shrinkJSON(t, dstLit), shrinkJSON(t, srcAnn)
		list, err := dstLit.UserOrderedListAt("/a:x/a:u[.='1']")
		if err != nil {
			t.Fatalf("UserOrderedListAt = %v", err)
		}
		err = list.InsertFirst(srcAnn)
		var detail *b.Error
		if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeOrderedList {
			t.Fatalf("InsertFirst = %v, want CAMBIUM_E0005", err)
		}
		if shrinkJSON(t, dstLit) != oldDst || shrinkJSON(t, srcAnn) != oldSrc {
			t.Errorf("refused insert mutated trees: dst=%s src=%s", shrinkJSON(t, dstLit), shrinkJSON(t, srcAnn))
		}

		// Finding 8: NewPath creates first entry in empty arrays without duplicate JSON names.
		four := "4"
		for _, tc := range []struct{ doc, path, want string }{
			{`{"a:x":{"b:item":[{"k":"1","ns":[]}]}}`, "/a:x/b:item[k='1']/ns", `{"a:x":{"b:item":[{"k":"1","ns":[4]}]}}`},
			{`{"a:x":{"b:item":[]}}`, "/a:x/b:item[k='3']/v", `{"a:x":{"b:item":[{"k":"3","v":"4.0"}]}}`},
			{`{"a:x":{"a:u":[],"@a:u":[]}}`, "/a:x/a:u", `{"a:x":{"a:u":[4],"@a:u":[]}}`},
		} {
			trEmpty, err := ctxLL.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(tc.doc))
			if err != nil {
				t.Fatalf("Parse %s = %v", tc.doc, err)
			}
			t.Cleanup(func() { trEmpty.Close() })
			if _, err := trEmpty.NewPath(tc.path, &four, b.NewPathOpts{}); err != nil {
				t.Fatalf("NewPath(%s) = %v", tc.path, err)
			}
			if got := shrinkJSON(t, trEmpty); got != tc.want {
				t.Errorf("after NewPath(%s) = %s, want %s", tc.path, got, tc.want)
			}
		}
	})

	t.Run("explicit_empty_np_container_preserved_while_implicit_stripped", func(t *testing.T) {
		ctx := makeCtx(t, `
 anyxml x;
 anydata y;
 container box {
  leaf num { type int64; default 5; }
  container sub { leaf v { type string; } }
 }
 list row {
  key k;
  ordered-by user;
  leaf k { type uint8; }
  leaf d { type string; default D; }
  leaf-list nums { type uint8; default 4; }
  container box { leaf v { type string; } }
  container held { leaf st { type string; config false; default S; } }
 }
`)
		// 1. Explicitly parsed empty NP containers inside anyxml and anydata survive Parse(Strict), AddDefaults, Validate.
		tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true},
			[]byte(`{"a:x":{"a:box":{"sub":{}}},"a:y":{"a:box":{}}}`))
		if err != nil {
			t.Fatalf("Parse = %v", err)
		}
		defer tr.Close()
		if err := tr.AddDefaults(b.ImplicitOpts{}); err != nil {
			t.Fatalf("AddDefaults = %v", err)
		}
		if err := tr.Validate(b.ValidateMode{}); err != nil {
			t.Fatalf("Validate = %v", err)
		}
		for _, selPath := range []string{"/a:x/a:box", "/a:x/a:box/sub", "/a:y/a:box"} {
			s, err := tr.Select(selPath)
			if err != nil || s.Len() != 1 {
				t.Errorf("Select(%s) = %d, %v; want 1", selPath, s.Len(), err)
			}
		}
		got := shrinkJSON(t, tr)
		if !strings.Contains(got, `"a:x":{"a:box":{"sub":{}}}`) || !strings.Contains(got, `"a:y":{"box":{}}`) {
			t.Errorf("explicit empty NP container lost: %s", got)
		}

		// 2. Transferred row keeps explicit empty NP container box while stripping AddDefaults-created held/d/nums.
		target, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true},
			[]byte(`{"a:x":{"a:row":[{"k":1}]}}`))
		if err != nil {
			t.Fatalf("Parse target = %v", err)
		}
		defer target.Close()
		source, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
			[]byte(`{"a:row":[{"k":2,"box":{}}]}`))
		if err != nil {
			t.Fatalf("Parse source = %v", err)
		}
		defer source.Close()
		if err := source.AddDefaults(b.ImplicitOpts{NoState: true}); err != nil {
			t.Fatalf("source.AddDefaults = %v", err)
		}
		row, err := source.UnlinkPath("/a:row[k='2']")
		if err != nil {
			t.Fatalf("UnlinkPath = %v", err)
		}
		defer row.Close()
		list, err := target.UserOrderedListAt("/a:x/a:row[k='1']")
		if err != nil {
			t.Fatalf("UserOrderedListAt = %v", err)
		}
		if err := list.InsertLast(row); err != nil {
			t.Fatalf("InsertLast = %v", err)
		}
		if err := target.AddDefaults(b.ImplicitOpts{NoState: true}); err != nil {
			t.Fatalf("target.AddDefaults = %v", err)
		}
		if err := target.Validate(b.ValidateMode{}); err != nil {
			t.Fatalf("target.Validate = %v", err)
		}
		end := allJSONNoMount(t, target)
		if !strings.Contains(end, `{"k":2,"box":{}}`) {
			t.Errorf("transferred row did not preserve explicit box and strip implicit defaults: %s", end)
		}
	})
}

func TestAnyxmlExplicitContainerEditAfterDefaultsAndDuplicateRefusal(t *testing.T) {
	makeCtx := func(t *testing.T, bodyA string) *b.Context {
		t.Helper()
		const modB = `module b {
 yang-version 1.1;
 namespace "urn:b";
 prefix b;
 import ietf-yang-metadata { prefix md; }
 list item { key k; leaf k { type int64; } leaf v { type string; } }
 leaf-list ns { type uint8; }
}`
		modA := `module a {
 yang-version 1.1;
 namespace "urn:a";
 prefix a;
 import b { prefix b; }
 import ietf-yang-metadata { prefix md; }
 md:annotation note { type string; }
` + bodyA + "\n}"
		return constraintContext(t, "b", modB, "a", modA)
	}
	shrinkJSON := func(t *testing.T, tr *b.DataTree) string {
		t.Helper()
		raw, err := tr.Serialize(b.FormatJSONIETF, b.SerializeFlags{Siblings: true, Shrink: true})
		if err != nil {
			t.Fatalf("Serialize = %v", err)
		}
		return strings.ReplaceAll(string(raw), `,"ietf-yang-schema-mount:schema-mounts":{}`, "")
	}
	allJSONNoMount := func(t *testing.T, tr *b.DataTree) string {
		t.Helper()
		raw, err := tr.Serialize(b.FormatJSONIETF, b.SerializeFlags{Siblings: true, Shrink: true, WithDefaults: b.WithDefaultsAll})
		if err != nil {
			t.Fatalf("Serialize(All) = %v", err)
		}
		return strings.ReplaceAll(string(raw), `,"ietf-yang-schema-mount:schema-mounts":{}`, "")
	}

	t.Run("explicit_container_newpath_and_merge_survive_any_strip", func(t *testing.T) {
		const cond = `not(../x/a:row[a:k=2]) or ../x/a:row[a:k=2]/a:hold`
		for _, kind := range []string{"anyxml", "anydata"} {
			ctx := makeCtx(t, kind+` x;
 list row {
  key k;
  ordered-by user;
  leaf k { type uint8; }
  container hold { leaf d { type string; default D; } }
 }
 leaf extra { type string; when "`+cond+`"; }
 leaf yes { type string; default Y; when "`+cond+`"; }`)
			for _, how := range []string{"new", "update", "merge"} {
				t.Run(kind+"_"+how, func(t *testing.T) {
					var want string
					for warm := 0; warm < 2; warm++ {
						target, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true},
							[]byte(`{"a:x":{"a:row":[{"k":1}]},"a:extra":"V","@a:extra":{"a:note":"X"}}`))
						if err != nil {
							t.Fatalf("Parse target = %v", err)
						}
						t.Cleanup(func() { target.Close() })
						source, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
							[]byte(`{"a:row":[{"k":2}]}`))
						if err != nil {
							t.Fatalf("Parse source = %v", err)
						}
						t.Cleanup(func() { source.Close() })
						if warm == 1 {
							if err := source.AddDefaults(b.ImplicitOpts{}); err != nil {
								t.Fatalf("source.AddDefaults = %v", err)
							}
						}
						if how == "merge" {
							patch, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
								[]byte(`{"a:row":[{"k":2,"hold":{}}]}`))
							if err != nil {
								t.Fatalf("Parse patch = %v", err)
							}
							t.Cleanup(func() { patch.Close() })
							if err := source.Merge(patch, b.MergeOpts{}); err != nil {
								t.Fatalf("source.Merge = %v", err)
							}
						}
						row, err := source.UnlinkPath("/a:row[k='2']")
						if err != nil {
							t.Fatalf("UnlinkPath = %v", err)
						}
						t.Cleanup(func() { row.Close() })
						list, err := target.UserOrderedListAt("/a:x/a:row[k='1']")
						if err != nil {
							t.Fatalf("UserOrderedListAt = %v", err)
						}
						if err := list.InsertLast(row); err != nil {
							t.Fatalf("InsertLast = %v", err)
						}
						if how != "merge" {
							if _, err := target.NewPath("/a:x/a:row[k='2']/hold", nil, b.NewPathOpts{Update: how == "update"}); err != nil {
								t.Fatalf("NewPath hold = %v", err)
							}
						}
						if err := target.AddDefaults(b.ImplicitOpts{}); err != nil {
							t.Fatalf("target.AddDefaults = %v", err)
						}
						if err := target.Validate(b.ValidateMode{}); err != nil {
							t.Fatalf("target.Validate = %v", err)
						}
						got := allJSONNoMount(t, target)
						if warm == 0 {
							want = got
						}
						if got != want || !strings.Contains(got, `"hold":{}`) || !strings.Contains(got, `"a:note":"X"`) || !strings.Contains(got, `"a:yes":"Y"`) {
							t.Errorf("warm=%d got=%s want=%s", warm, got, want)
						}
					}
				})
			}
		}
	})

	t.Run("duplicate_setvalue_and_insert_refused_in_anyxml", func(t *testing.T) {
		ctx := makeCtx(t, `
 anyxml x;
 list row { key k; ordered-by user; leaf k { type uint8; } }
 leaf-list u { type uint8; ordered-by user; }
`)
		for _, tc := range []struct{ name, doc, path string }{
			{"leaflist_setvalue", `{"a:x":{"b:ns":[1,2]}}`, "/a:x/b:ns[.='2']"},
			{"list_key_setvalue", `{"a:x":{"b:item":[{"k":"1","@":{"a:note":"M"}},{"k":"2"}]}}`, "/a:x/b:item[k='2']/k"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(tc.doc))
				if err != nil {
					t.Fatalf("Parse = %v", err)
				}
				defer tr.Close()
				before := shrinkJSON(t, tr)
				ch, err := tr.SetValue(tc.path, "1")
				var detail *b.Error
				if ch || !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeDataPath {
					t.Fatalf("SetValue = (%v, %v), want (false, CAMBIUM_E0006)", ch, err)
				}
				if after := shrinkJSON(t, tr); after != before {
					t.Errorf("tree mutated on refused SetValue: got %s, want %s", after, before)
				}
			})
		}

		for _, kind := range []string{"list", "leaflist"} {
			for _, how := range []string{"first", "last", "before", "after"} {
				t.Run(kind+"_"+how, func(t *testing.T) {
					dstDoc := `{"a:x":{"a:row":[{"k":1,"@":{"a:note":"M"}}]}}`
					srcDoc := `{"a:row":[{"k":1}]}`
					listPath := "/a:x/a:row[k='1']"
					if kind == "leaflist" {
						dstDoc = `{"a:x":{"a:u":[1],"@a:u":[{"a:note":"M"}]}}`
						srcDoc = `{"a:u":[1]}`
						listPath = "/a:x/a:u[.='1']"
					}
					dst, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(dstDoc))
					if err != nil {
						t.Fatalf("Parse dst = %v", err)
					}
					defer dst.Close()
					src, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(srcDoc))
					if err != nil {
						t.Fatalf("Parse src = %v", err)
					}
					defer src.Close()
					oldDst, oldSrc := shrinkJSON(t, dst), shrinkJSON(t, src)
					list, err := dst.UserOrderedListAt(listPath)
					if err != nil {
						t.Fatalf("UserOrderedListAt = %v", err)
					}
					switch how {
					case "first":
						err = list.InsertFirst(src)
					case "last":
						err = list.InsertLast(src)
					case "before":
						err = list.InsertBefore(0, src)
					case "after":
						err = list.InsertAfter(0, src)
					}
					var detail *b.Error
					if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeOrderedList {
						t.Fatalf("Insert(%s) = %v, want CAMBIUM_E0005", how, err)
					}
					if shrinkJSON(t, dst) != oldDst || shrinkJSON(t, src) != oldSrc {
						t.Errorf("refused insert mutated trees: dst=%s src=%s", shrinkJSON(t, dst), shrinkJSON(t, src))
					}
				})
			}
		}
	})
}

func TestAnyxmlDetachRefusesMemberCollisions(t *testing.T) {
	const modA = `module a {
 yang-version 1.1;
 namespace "urn:a";
 prefix a;
 import ietf-yang-metadata { prefix md; }
 md:annotation note { type string; }
 anyxml x;
 anydata y;
 leaf n { type uint8; }
 leaf-list u { type uint8; ordered-by user; }
 container c { presence on; }
 list row {
  key k;
  ordered-by user;
  leaf k { type uint8; }
  leaf v { type uint8; }
  anydata y;
  anyxml z;
 }
}`
	const modB = `module b {
 yang-version 1.1;
 namespace "urn:b";
 prefix b;
 import a { prefix a; }
 leaf n { type uint8; default 5; }
 augment "/a:c" {
  leaf d { type uint8; default 5; }
 }
}`
	ctx := constraintContext(t, "a", modA, "b", modB)
	shrinkJSON := func(t *testing.T, tr *b.DataTree) string {
		t.Helper()
		raw, err := tr.Serialize(b.FormatJSONIETF, b.SerializeFlags{Siblings: true, Shrink: true})
		if err != nil {
			t.Fatalf("Serialize = %v", err)
		}
		return strings.ReplaceAll(string(raw), `,"ietf-yang-schema-mount:schema-mounts":{}`, "")
	}

	t.Run("refuses_colliding_detach_unchanged", func(t *testing.T) {
		for _, tc := range []struct{ name, doc, path string }{
			{"anydata_leaf_string", `{"a:x":{"a:y":{"a:n":1,"n":"L"}}}`, "/a:x/a:y"},
			{"anydata_leaf_reversed", `{"a:x":{"a:y":{"n":"L","a:n":1}}}`, "/a:x/a:y"},
			{"anydata_leaf_number", `{"a:x":{"a:y":{"n":2,"a:n":1}}}`, "/a:x/a:y"},
			{"anydata_leaflist", `{"a:x":{"a:y":{"a:u":[2,1],"u":[3]}}}`, "/a:x/a:y"},
			{"anydata_meta_dup", `{"a:x":{"a:y":{"a:n":1,"@a:n":{"a:note":"M"},"@n":{"a:note":"L"}}}}`, "/a:x/a:y"},
			{"anydata_unannotated_leaf_and_literal_meta", `{"a:x":{"a:y":{"a:n":1,"@n":{"a:note":"L"}}}}`, "/a:x/a:y"},
			{"row_nested_anydata", `{"a:x":{"a:row":[{"k":1,"y":{"a:n":1,"n":"L"}}]}}`, "/a:x/a:row[k='1']"},
			{"row_double_nested_anydata", `{"a:x":{"a:row":[{"k":1,"y":{"a:y":{"a:n":1,"n":"L"}}}]}}`, "/a:x/a:row[k='1']"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(tc.doc))
				if err != nil {
					t.Fatalf("Parse = %v", err)
				}
				defer tr.Close()
				before := shrinkJSON(t, tr)
				detached, err := tr.UnlinkPath(tc.path)
				if detached != nil {
					detached.Close()
				}
				var detail *b.Error
				if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeDataPath {
					t.Fatalf("UnlinkPath(%s) = (%v, %v), want CAMBIUM_E0006", tc.path, detached, err)
				}
				if after := shrinkJSON(t, tr); after != before {
					t.Errorf("source tree mutated on refused UnlinkPath: got %s, want %s", after, before)
				}
			})
		}
	})

	t.Run("allows_distinct_detach_and_protects_post_detach_edits", func(t *testing.T) {
		t.Run("annotated_modeled_leaf", func(t *testing.T) {
			tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
				[]byte(`{"a:x":{"a:y":{"a:n":1,"@a:n":{"a:note":"M"}}}}`))
			if err != nil {
				t.Fatalf("Parse = %v", err)
			}
			defer tr.Close()
			z, err := tr.UnlinkPath("/a:x/a:y")
			if err != nil {
				t.Fatalf("UnlinkPath = %v", err)
			}
			defer z.Close()
			if err := z.AddDefaults(b.ImplicitOpts{}); err != nil {
				t.Fatalf("AddDefaults = %v", err)
			}
			if err := z.Validate(b.ValidateMode{}); err != nil {
				t.Fatalf("Validate = %v", err)
			}
			if got, want := shrinkJSON(t, z), `{"a:y":{"n":1,"@n":{"a:note":"M"}}}`; got != want {
				t.Errorf("got %s, want %s", got, want)
			}
		})

		t.Run("foreign_module_distinct", func(t *testing.T) {
			tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
				[]byte(`{"a:x":{"a:y":{"b:n":1,"n":"L"}}}`))
			if err != nil {
				t.Fatalf("Parse = %v", err)
			}
			defer tr.Close()
			z, err := tr.UnlinkPath("/a:x/a:y")
			if err != nil {
				t.Fatalf("UnlinkPath = %v", err)
			}
			defer z.Close()
			if got, want := shrinkJSON(t, z), `{"a:y":{"b:n":1,"n":"L"}}`; got != want {
				t.Errorf("got %s, want %s", got, want)
			}
		})

		t.Run("nested_anyxml_preserved", func(t *testing.T) {
			tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
				[]byte(`{"a:x":{"a:row":[{"k":1,"z":{"a:n":1,"n":"L"}}]}}`))
			if err != nil {
				t.Fatalf("Parse = %v", err)
			}
			defer tr.Close()
			z, err := tr.UnlinkPath("/a:x/a:row[k='1']")
			if err != nil {
				t.Fatalf("UnlinkPath = %v", err)
			}
			defer z.Close()
			if got, want := shrinkJSON(t, z), `{"a:row":[{"k":1,"z":{"a:n":1,"n":"L"}}]}`; got != want {
				t.Errorf("got %s, want %s", got, want)
			}
		})

		t.Run("post_detach_foreign_opaque_newpath", func(t *testing.T) {
			tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
				[]byte(`{"a:x":{"a:y":{"b:n":"L"}}}`))
			if err != nil {
				t.Fatalf("Parse = %v", err)
			}
			defer tr.Close()
			z, err := tr.UnlinkPath("/a:x/a:y")
			if err != nil {
				t.Fatalf("UnlinkPath = %v", err)
			}
			defer z.Close()
			v := "1"
			_, err = z.NewPath("/a:y/b:n", &v, b.NewPathOpts{})
			var detail *b.Error
			if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeDataPath {
				t.Fatalf("NewPath without Update = %v, want CAMBIUM_E0006", err)
			}
			if got := shrinkJSON(t, z); strings.Count(got, `"b:n":`) != 1 {
				t.Fatalf("unexpected duplicate b:n after refused NewPath: %s", got)
			}
			if _, err := z.NewPath("/a:y/b:n", &v, b.NewPathOpts{Update: true}); err != nil {
				t.Fatalf("NewPath with Update = %v", err)
			}
			if got, want := shrinkJSON(t, z), `{"a:y":{"b:n":1}}`; got != want {
				t.Errorf("got %s, want %s", got, want)
			}
		})

		t.Run("post_detach_augmented_opaque_adddefaults", func(t *testing.T) {
			tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
				[]byte(`{"a:x":{"a:c":{"b:d":"L"}}}`))
			if err != nil {
				t.Fatalf("Parse = %v", err)
			}
			defer tr.Close()
			z, err := tr.UnlinkPath("/a:x/a:c")
			if err != nil {
				t.Fatalf("UnlinkPath = %v", err)
			}
			defer z.Close()
			if err := z.AddDefaults(b.ImplicitOpts{}); err != nil {
				t.Fatalf("AddDefaults = %v", err)
			}
			rawAll, err := z.Serialize(b.FormatJSONIETF, b.SerializeFlags{Siblings: true, Shrink: true, WithDefaults: b.WithDefaultsAll})
			if err != nil {
				t.Fatalf("Serialize(All) = %v", err)
			}
			if got := string(rawAll); strings.Count(got, `"b:d":`) != 1 {
				t.Errorf("AddDefaults duplicated augmented opaque member b:d: %s", got)
			}
		})
	})
}

func TestDetachedAnyxmlMetadataContainersChoicesAndAnydataShape(t *testing.T) {
	shrinkJSON := func(t *testing.T, tr *b.DataTree) string {
		t.Helper()
		raw, err := tr.Serialize(b.FormatJSONIETF, b.SerializeFlags{Siblings: true, Shrink: true})
		if err != nil {
			t.Fatalf("Serialize = %v", err)
		}
		return strings.ReplaceAll(string(raw), `,"ietf-yang-schema-mount:schema-mounts":{}`, "")
	}
	allJSON := func(t *testing.T, tr *b.DataTree) string {
		t.Helper()
		raw, err := tr.Serialize(b.FormatJSONIETF, b.SerializeFlags{Siblings: true, Shrink: true, WithDefaults: b.WithDefaultsAll})
		if err != nil {
			t.Fatalf("Serialize(All) = %v", err)
		}
		return strings.ReplaceAll(string(raw), `,"ietf-yang-schema-mount:schema-mounts":{}`, "")
	}

	t.Run("promoted_meta_survives_validation_and_unlink", func(t *testing.T) {
		ctx := constraintContext(t,
			"b", `module b {
 yang-version 1.1;
 namespace "urn:b";
 prefix b;
 leaf n { type uint8; }
}`,
			"a", `module a {
 yang-version 1.1;
 namespace "urn:a";
 prefix a;
 import b { prefix b; }
 import ietf-yang-metadata { prefix md; }
 md:annotation note { type string; }
 anyxml x;
 anydata y;
 leaf extra { type string; when "not(../y/b:n) or ../y/b:n/@a:note='M'"; }
 leaf yes { type string; default Y; when "not(../y/b:n) or ../y/b:n/@a:note='M'"; }
}`)
		first, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
			[]byte(`{"a:x":{"a:y":{"b:n":"L","@b:n":{"a:note":"M"}}}}`))
		if err != nil {
			t.Fatalf("Parse first = %v", err)
		}
		defer first.Close()
		second, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
			[]byte(`{"a:extra":"V","@a:extra":{"a:note":"X"}}`))
		if err != nil {
			t.Fatalf("Parse second = %v", err)
		}
		defer second.Close()

		z, err := first.UnlinkPath("/a:x/a:y")
		if err != nil {
			t.Fatalf("UnlinkPath = %v", err)
		}
		defer z.Close()
		if err := z.Merge(second, b.MergeOpts{}); err != nil {
			t.Fatalf("Merge = %v", err)
		}
		if err := z.Validate(b.ValidateMode{}); err != nil {
			t.Fatalf("initial Validate = %v", err)
		}
		v := "2"
		if _, err := z.NewPath("/a:y/b:n", &v, b.NewPathOpts{Update: true}); err != nil {
			t.Fatalf("NewPath Update = %v", err)
		}
		sel, err := z.Select("/a:y/b:n[@a:note='M']")
		if err != nil || sel.Len() != 1 {
			t.Fatalf("Select(@a:note='M') = (%d, %v), want (1, nil)", sel.Len(), err)
		}
		if err := z.AddDefaults(b.ImplicitOpts{}); err != nil {
			t.Fatalf("AddDefaults = %v", err)
		}
		if err := z.Validate(b.ValidateMode{}); err != nil {
			t.Fatalf("Validate after update = %v", err)
		}
		end := allJSON(t, z)
		if !strings.Contains(end, `"a:extra":"V"`) || !strings.Contains(end, `"a:note":"X"`) || !strings.Contains(end, `"a:yes":"Y"`) {
			t.Errorf("validation dropped dependent data: %s", end)
		}
		detachedLeaf, err := z.UnlinkPath("/a:y/b:n")
		if err != nil {
			t.Fatalf("UnlinkPath(/a:y/b:n) = %v", err)
		}
		defer detachedLeaf.Close()
		if got := shrinkJSON(t, detachedLeaf); !strings.Contains(got, `"@b:n":{"a:note":"M"}`) {
			t.Errorf("detached leaf lost annotation: %s", got)
		}
		if got := shrinkJSON(t, z); strings.Contains(got, `"@b:n"`) {
			t.Errorf("orphan annotation remained in y: %s", got)
		}
	})

	t.Run("detached_opaque_container_and_object_leaf", func(t *testing.T) {
		ctx := constraintContext(t, "a", `module a {
 yang-version 1.1;
 namespace "urn:a";
 prefix a;
 anyxml x;
 anydata y;
 leaf n { type uint8; }
 container h { presence on; leaf v { type uint8; } }
}`)
		for _, upd := range []bool{false, true} {
			t.Run(fmt.Sprintf("upd_%v", upd), func(t *testing.T) {
				tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
					[]byte(`{"a:x":{"a:y":{"h":{"v":9}}}}`))
				if err != nil {
					t.Fatalf("Parse = %v", err)
				}
				defer tr.Close()
				z, err := tr.UnlinkPath("/a:x/a:y")
				if err != nil {
					t.Fatalf("UnlinkPath = %v", err)
				}
				defer z.Close()
				before := shrinkJSON(t, z)
				v := "1"
				_, err = z.NewPath("/a:y/a:h/v", &v, b.NewPathOpts{Update: upd})
				var detail *b.Error
				if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeDataPath {
					t.Fatalf("upd=%v NewPath(/a:y/a:h/v) = %v, want CAMBIUM_E0006", upd, err)
				}
				if got := shrinkJSON(t, z); got != before {
					t.Errorf("upd=%v tree mutated on refusal: got %s, want %s", upd, got, before)
				}
			})
		}

		tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
			[]byte(`{"a:x":{"a:y":{"n":{"v":1}}}}`))
		if err != nil {
			t.Fatalf("Parse = %v", err)
		}
		defer tr.Close()
		z, err := tr.UnlinkPath("/a:x/a:y")
		if err != nil {
			t.Fatalf("UnlinkPath = %v", err)
		}
		defer z.Close()
		v := "1"
		if _, err := z.NewPath("/a:y/a:n", &v, b.NewPathOpts{Update: true}); err != nil {
			t.Fatalf("NewPath Update leaf over opaque object = %v", err)
		}
		if got, want := shrinkJSON(t, z), `{"a:y":{"n":1}}`; got != want {
			t.Errorf("leaf update over opaque object = %s, want %s", got, want)
		}
	})

	t.Run("detached_row_same_module_anydata_reinsert", func(t *testing.T) {
		ctx := constraintContext(t, "a", `module a {
 yang-version 1.1;
 namespace "urn:a";
 prefix a;
 import ietf-yang-metadata { prefix md; }
 md:annotation note { type string; }
 anyxml x;
 leaf n { type uint8; }
 list row {
  key k;
  ordered-by user;
  leaf k { type uint8; }
  anydata y;
 }
}`)
		for _, pos := range []string{"first", "last", "before", "after"} {
			t.Run(pos, func(t *testing.T) {
				first, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
					[]byte(`{"a:x":{"a:row":[{"k":1,"y":{"a:n":"L","@a:n":{"a:note":"M"}}}]}}`))
				if err != nil {
					t.Fatalf("Parse first = %v", err)
				}
				defer first.Close()
				row, err := first.UnlinkPath("/a:x/a:row[k='1']")
				if err != nil {
					t.Fatalf("UnlinkPath = %v", err)
				}
				defer row.Close()
				v := "2"
				if _, err := row.NewPath("/a:row[k='1']/y/a:n", &v, b.NewPathOpts{Update: true}); err != nil {
					t.Fatalf("NewPath = %v", err)
				}
				second, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
					[]byte(`{"a:x":{"a:row":[{"k":2},{"k":3}]}}`))
				if err != nil {
					t.Fatalf("Parse second = %v", err)
				}
				defer second.Close()
				list, err := second.UserOrderedListAt("/a:x/a:row[k='2']")
				if err != nil {
					t.Fatalf("UserOrderedListAt = %v", err)
				}
				switch pos {
				case "first":
					err = list.InsertFirst(row)
				case "last":
					err = list.InsertLast(row)
				case "before":
					err = list.InsertBefore(1, row)
				case "after":
					err = list.InsertAfter(0, row)
				}
				if err != nil {
					t.Fatalf("Insert(%s) = %v", pos, err)
				}
				got := shrinkJSON(t, second)
				if strings.Count(got, `"a:n":`) != 1 || !strings.Contains(got, `"@a:n":{"a:note":"M"}`) {
					t.Errorf("pos=%s bad reinserted JSON: %s", pos, got)
				}
			})
		}

		tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
			[]byte(`{"a:x":{"a:row":[{"k":1,"y":{"a:n":"L","n":1}}]}}`))
		if err != nil {
			t.Fatalf("Parse colliding = %v", err)
		}
		defer tr.Close()
		before := shrinkJSON(t, tr)
		row, err := tr.UnlinkPath("/a:x/a:row[k='1']")
		if row != nil {
			row.Close()
		}
		var detail *b.Error
		if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeDataPath || shrinkJSON(t, tr) != before {
			t.Fatalf("colliding same-module opaque detach = (%v, %v), want CAMBIUM_E0006 unchanged", row, err)
		}
	})

	t.Run("detached_augmented_choice_opaque_defaults", func(t *testing.T) {
		ctx := constraintContext(t,
			"a", `module a {
 yang-version 1.1;
 namespace "urn:a";
 prefix a;
 anyxml x;
 container box { presence yes; }
}`,
			"b", `module b {
 yang-version 1.1;
 namespace "urn:b";
 prefix b;
 import a { prefix a; }
 augment "/a:box" {
  choice outer {
   default first;
   case first { leaf d { type string; default D; } }
   case alt {
    leaf n { type uint8; }
    leaf summer { type string; default S; }
   }
  }
 }
}`)
		for _, tc := range []struct{ name, val string }{
			{"string", `"bad"`},
			{"object", `{"q":2}`},
			{"array", `[]`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
					[]byte(`{"a:x":{"a:box":{"b:n":`+tc.val+`}}}`))
				if err != nil {
					t.Fatalf("Parse = %v", err)
				}
				defer tr.Close()
				z, err := tr.UnlinkPath("/a:x/a:box")
				if err != nil {
					t.Fatalf("UnlinkPath = %v", err)
				}
				defer z.Close()
				if err := z.AddDefaults(b.ImplicitOpts{}); err != nil {
					t.Fatalf("AddDefaults = %v", err)
				}
				got := allJSON(t, z)
				if !strings.Contains(got, `"b:summer":"S"`) || strings.Contains(got, `"b:d":"D"`) {
					t.Errorf("wrong choice defaults: %s", got)
				}
				err = z.Validate(b.ValidateMode{})
				var detail *b.Error
				if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeValidate {
					t.Errorf("Validate = %v, want CAMBIUM_E0003", err)
				}
			})
		}
	})

	t.Run("anydata_rfc7951_shape", func(t *testing.T) {
		ctx := constraintContext(t, "a", `module a {
 yang-version 1.1;
 namespace "urn:a";
 prefix a;
 anyxml x;
 anydata y;
}`)
		for _, frag := range []string{
			`"v":null`,
			`"v":[false,null]`,
			`"v":{"w":null}`,
			`"v":[1,true,{"a":3}]`,
			`"v":[[1,2]]`,
			`"not a yang name":1`,
			`"v":[1,1]`,
		} {
			docY := `{"a:y":{` + frag + `}}`
			trY, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(docY))
			if trY != nil {
				trY.Close()
			}
			var detail *b.Error
			if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeParse {
				t.Errorf("Parse(%s) = %v, want CAMBIUM_E0002", docY, err)
			}

			docX := `{"a:x":{` + frag + `}}`
			trX, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(docX))
			if err != nil {
				t.Errorf("Parse(%s) in anyxml failed: %v", docX, err)
			} else {
				trX.Close()
			}
		}

		for _, frag := range []string{`"v":[null]`, `"v":[1,2]`, `"v":[{"k":1},{"k":2}]`} {
			docY := `{"a:y":{` + frag + `}}`
			trY, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(docY))
			if err != nil {
				t.Errorf("valid Parse(%s) failed: %v", docY, err)
				continue
			}
			trY.Close()
		}

		for _, frag := range []string{`"v":[[1,2]]`, `"v":null`} {
			doc := `{"a:x":{"a:y":{` + frag + `}}}`
			tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(doc))
			if err != nil {
				t.Fatalf("Parse(%s) = %v", doc, err)
			}
			before := shrinkJSON(t, tr)
			z, err := tr.UnlinkPath("/a:x/a:y")
			if z != nil {
				z.Close()
			}
			var detail *b.Error
			if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeDataPath || shrinkJSON(t, tr) != before {
				t.Errorf("UnlinkPath(%s) = (%v, %v), want CAMBIUM_E0006 unchanged", doc, z, err)
			}
			tr.Close()
		}
	})
}

func TestAnydataReinsertUniquenessEmptyArrayAndMergeMeta(t *testing.T) {
	shrinkJSON := func(t *testing.T, tr *b.DataTree) string {
		t.Helper()
		raw, err := tr.Serialize(b.FormatJSONIETF, b.SerializeFlags{Siblings: true, Shrink: true})
		if err != nil {
			t.Fatalf("Serialize = %v", err)
		}
		return strings.ReplaceAll(string(raw), `,"ietf-yang-schema-mount:schema-mounts":{}`, "")
	}
	allJSON := func(t *testing.T, tr *b.DataTree) string {
		t.Helper()
		raw, err := tr.Serialize(b.FormatJSONIETF, b.SerializeFlags{Siblings: true, Shrink: true, WithDefaults: b.WithDefaultsAll})
		if err != nil {
			t.Fatalf("Serialize(All) = %v", err)
		}
		return strings.ReplaceAll(string(raw), `,"ietf-yang-schema-mount:schema-mounts":{}`, "")
	}

	t.Run("reinsert_anyxml_anydata_opaque_meta_roundtrip", func(t *testing.T) {
		ctx := constraintContext(t, "a", `module a {
 yang-version 1.1;
 namespace "urn:a";
 prefix a;
 import ietf-yang-metadata { prefix md; }
 md:annotation note { type string; }
 anyxml x;
 leaf n { type uint8; }
 list r { key k; ordered-by user; leaf k { type uint8; } anydata y; }
 leaf extra {
  type string;
  when "not(../x/a:r[a:k=2]/a:y/a:n[.='4']) or ../x/a:r[a:k=2]/a:y/a:n/@a:note='M'";
 }
 leaf yes {
  type string;
  default Y;
  when "not(../x/a:r[a:k=2]/a:y/a:n[.='4']) or ../x/a:r[a:k=2]/a:y/a:n/@a:note='M'";
 }
}`)
		for _, tc := range []struct{ name, frag string }{
			{"scalar_opaque", `"a:n":"L","@a:n":{"a:note":"M"}`},
			{"array_opaque", `"a:n":[1,2],"@a:n":{"a:note":"M"}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				doc := `{"a:x":{"a:r":[{"k":1},{"k":2,"y":{` + tc.frag + `}},{"k":3}]},"a:extra":"V","@a:extra":{"a:note":"X"}}`
				tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(doc))
				if err != nil {
					t.Fatalf("Parse = %v", err)
				}
				defer tr.Close()
				row, err := tr.UnlinkPath("/a:x/a:r[k='2']")
				if err != nil {
					t.Fatalf("UnlinkPath = %v", err)
				}
				defer row.Close()
				list, err := tr.UserOrderedListAt("/a:x/a:r[k='1']")
				if err != nil {
					t.Fatalf("UserOrderedListAt = %v", err)
				}
				if err := list.InsertBefore(1, row); err != nil {
					t.Fatalf("InsertBefore = %v", err)
				}
				v := "4"
				if _, err := tr.NewPath("/a:x/a:r[k='2']/y/a:n", &v, b.NewPathOpts{Update: true}); err != nil {
					t.Fatalf("NewPath = %v", err)
				}
				sel, err := tr.Select("/a:x/a:r[k='2']/y/a:n[@a:note='M']")
				if err != nil || sel.Len() != 1 {
					t.Fatalf("Select(@a:note='M') = (%d, %v), want (1, nil); json=%s", sel.Len(), err, shrinkJSON(t, tr))
				}
				if err := tr.AddDefaults(b.ImplicitOpts{}); err != nil {
					t.Fatalf("AddDefaults = %v", err)
				}
				if err := tr.Validate(b.ValidateMode{}); err != nil {
					t.Fatalf("Validate = %v", err)
				}
				end := allJSON(t, tr)
				if !strings.Contains(end, `"a:extra":"V"`) || !strings.Contains(end, `"a:note":"X"`) || !strings.Contains(end, `"a:yes":"Y"`) {
					t.Errorf("lost annotated dependent data: %s", end)
				}
			})
		}
	})

	t.Run("anydata_modeled_leaflist_and_list_duplicates", func(t *testing.T) {
		ctx := constraintContext(t,
			"b", `module b {
 yang-version 1.1;
 namespace "urn:b";
 prefix b;
 leaf-list u { type uint8; ordered-by user; }
 list row { key k; ordered-by user; leaf k { type uint8; } leaf v { type string; } }
}`,
			"a", `module a {
 yang-version 1.1;
 namespace "urn:a";
 prefix a;
 import b { prefix b; }
 anydata y;
}`)
		t.Run("leaflist_insert", func(t *testing.T) {
			dst, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(`{"a:y":{"b:u":[1,2]}}`))
			if err != nil {
				t.Fatalf("Parse dst = %v", err)
			}
			defer dst.Close()
			src, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(`{"b:u":[1]}`))
			if err != nil {
				t.Fatalf("Parse src = %v", err)
			}
			defer src.Close()
			list, err := dst.UserOrderedListAt("/a:y/b:u[.='2']")
			if err != nil {
				t.Fatalf("UserOrderedListAt = %v", err)
			}
			if err := list.InsertLast(src); err == nil {
				err = dst.Validate(b.ValidateMode{})
				var detail *b.Error
				if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeValidate {
					t.Fatalf("Validate after duplicate b:u insert = %v, want CAMBIUM_E0003; json=%s", err, shrinkJSON(t, dst))
				}
			}
		})
		t.Run("leaflist_setvalue", func(t *testing.T) {
			dst, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(`{"a:y":{"b:u":[1,2]}}`))
			if err != nil {
				t.Fatalf("Parse = %v", err)
			}
			defer dst.Close()
			if _, err := dst.SetValue("/a:y/b:u[.='2']", "1"); err != nil {
				t.Fatalf("SetValue = %v", err)
			}
			err = dst.Validate(b.ValidateMode{})
			var detail *b.Error
			if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeValidate {
				t.Fatalf("Validate after duplicate b:u SetValue = %v, want CAMBIUM_E0003; json=%s", err, shrinkJSON(t, dst))
			}
		})
		t.Run("list_insert", func(t *testing.T) {
			dst, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(`{"a:y":{"b:row":[{"k":1,"v":"A"},{"k":2,"v":"B"}]}}`))
			if err != nil {
				t.Fatalf("Parse dst = %v", err)
			}
			defer dst.Close()
			src, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(`{"b:row":[{"k":1,"v":"C"}]}`))
			if err != nil {
				t.Fatalf("Parse src = %v", err)
			}
			defer src.Close()
			list, err := dst.UserOrderedListAt("/a:y/b:row[k='2']")
			if err != nil {
				t.Fatalf("UserOrderedListAt = %v", err)
			}
			if err := list.InsertLast(src); err == nil {
				err = dst.Validate(b.ValidateMode{})
				var detail *b.Error
				if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeValidate {
					t.Fatalf("Validate after duplicate b:row insert = %v, want CAMBIUM_E0003; json=%s", err, shrinkJSON(t, dst))
				}
			}
		})
		t.Run("direct_parse", func(t *testing.T) {
			tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(`{"a:y":{"b:u":[1,1]}}`))
			if tr != nil {
				tr.Close()
			}
			var detail *b.Error
			if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeParse {
				t.Fatalf("Parse duplicate b:u = %v, want CAMBIUM_E0002", err)
			}
		})
	})

	t.Run("anydata_duplicate_json_member_names", func(t *testing.T) {
		ctx := constraintContext(t,
			"b", `module b {
 yang-version 1.1;
 namespace "urn:b";
 prefix b;
 leaf n { type uint8; }
 container box { presence yes; leaf req { type uint8; mandatory true; } }
}`,
			"a", `module a {
 yang-version 1.1;
 namespace "urn:a";
 prefix a;
 import b { prefix b; }
 anydata y;
 leaf n { type uint8; }
}`)
		for _, tc := range []struct{ name, doc string }{
			{"dup_b_n", `{"a:y":{"b:n":1,"b:n":2}}`},
			{"escaped_b_n", `{"a:y":{"b:n":1,"b:\u006e":2}}`},
			{"same_mod_prefixed_first", `{"a:y":{"a:n":1,"n":2}}`},
			{"same_mod_bare_first", `{"a:y":{"n":2,"a:n":1}}`},
			{"nested_dup_req", `{"a:y":{"b:box":{"req":2,"req":3}}}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(tc.doc))
				if tr != nil {
					tr.Close()
				}
				var detail *b.Error
				if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeParse {
					t.Errorf("strict Parse(%s) = %v, want CAMBIUM_E0002", tc.doc, err)
				}
				po, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(tc.doc))
				if err != nil {
					return
				}
				defer po.Close()
				err = po.Validate(b.ValidateMode{})
				detail = nil
				if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeValidate {
					t.Errorf("standalone Validate(%s) = %v, want CAMBIUM_E0003; json=%s", tc.doc, err, shrinkJSON(t, po))
				}
			})
		}
	})

	t.Run("anydata_empty_leaflist_nested_null_array", func(t *testing.T) {
		ctx := constraintContext(t,
			"b", `module b {
 yang-version 1.1;
 namespace "urn:b";
 prefix b;
 container c { presence yes; }
}`,
			"a", `module a {
 yang-version 1.1;
 namespace "urn:a";
 prefix a;
 import b { prefix b; }
 anyxml x;
 anydata y;
}`)
		for _, tc := range []struct{ name, frag string }{
			{"only_empty", `"v":[[null]]`},
			{"empty_then_str", `"v":[[null],"s"]`},
			{"str_then_empty", `"v":["s",[null]]`},
			{"nested_obj", `"v":[{"k":[[null]]}]`},
			{"in_modeled_cont", `"b:c":{"z":[[null]]}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				want := `{"a:y":{` + tc.frag + `}}`
				tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(want))
				if err != nil {
					t.Fatalf("Parse(%s) = %v", want, err)
				}
				if got := shrinkJSON(t, tr); got != want {
					t.Errorf("Parse(%s) got %s", want, got)
				}
				tr.Close()

				wrap, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(`{"a:x":`+want+`}`))
				if err != nil {
					t.Fatalf("Parse wrapped = %v", err)
				}
				defer wrap.Close()
				z, err := wrap.UnlinkPath("/a:x/a:y")
				if err != nil {
					t.Fatalf("UnlinkPath(%s) = %v", tc.frag, err)
				}
				defer z.Close()
				if err := z.Validate(b.ValidateMode{}); err != nil {
					t.Fatalf("Validate detached = %v", err)
				}
				if got := shrinkJSON(t, z); got != want {
					t.Errorf("detached got %s, want %s", got, want)
				}
			})
		}
		for _, tc := range []struct{ name, frag string }{
			{"dup_empty", `"v":[[null],[null]]`},
			{"nested_int", `"v":[[1]]`},
		} {
			t.Run("reject_"+tc.name, func(t *testing.T) {
				doc := `{"a:y":{` + tc.frag + `}}`
				tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(doc))
				if tr != nil {
					tr.Close()
				}
				var detail *b.Error
				if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeParse {
					t.Errorf("Parse(%s) = %v, want CAMBIUM_E0002", doc, err)
				}
			})
		}
	})

	t.Run("anydata_modeled_container_mixed_array", func(t *testing.T) {
		ctx := constraintContext(t,
			"b", `module b {
 yang-version 1.1;
 namespace "urn:b";
 prefix b;
 container c { presence yes; }
}`,
			"a", `module a {
 yang-version 1.1;
 namespace "urn:a";
 prefix a;
 import b { prefix b; }
 anydata y;
}`)
		for _, tc := range []struct{ name, doc string }{
			{"scalar_then_obj", `{"a:y":{"b:c":{"z":[1,{}]}}}`},
			{"obj_then_scalar", `{"a:y":{"b:c":{"z":[{},1]}}}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(tc.doc))
				if tr != nil {
					tr.Close()
				}
				var detail *b.Error
				if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeParse {
					t.Errorf("strict Parse(%s) = %v, want CAMBIUM_E0002", tc.doc, err)
				}
			})
		}
	})

	t.Run("detached_anydata_invalid_annotations", func(t *testing.T) {
		ctx := constraintContext(t, "a", `module a {
 yang-version 1.1;
 namespace "urn:a";
 prefix a;
 import ietf-yang-metadata { prefix md; }
 md:annotation note { type string; }
 anyxml x;
 anydata y;
}`)
		for _, tc := range []struct {
			name, frag string
			valid      bool
		}{
			{"orphan", `"@v":{"a:note":"M"}`, false},
			{"string_meta", `"v":1,"@v":"a"`, false},
			{"null_meta", `"v":1,"@v":null`, false},
			{"nested_null_self_meta", `"v":[{"@":null}]`, false},
			{"self_null_meta", `"@":null`, false},
			{"null_ann_value", `"v":1,"@v":{"a:note":null}`, false},
			{"valid_meta", `"v":1,"@v":{"a:note":"M"}`, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(`{"a:x":{"a:y":{`+tc.frag+`}}}`))
				if err != nil {
					t.Fatalf("Parse = %v", err)
				}
				defer tr.Close()
				z, err := tr.UnlinkPath("/a:x/a:y")
				if err != nil {
					if tc.valid {
						t.Fatalf("valid UnlinkPath failed: %v", err)
					}
					return
				}
				defer z.Close()
				err = z.Validate(b.ValidateMode{})
				if tc.valid {
					if err != nil {
						t.Fatalf("valid Validate failed: %v", err)
					}
					return
				}
				var detail *b.Error
				if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeValidate {
					t.Errorf("Validate({%s}) = %v, want CAMBIUM_E0003; json=%s", tc.frag, err, shrinkJSON(t, z))
				}
			})
		}
	})

	t.Run("merge_promotes_detached_opaque_annotations", func(t *testing.T) {
		ctx := constraintContext(t, "a", `module a {
 yang-version 1.1;
 namespace "urn:a";
 prefix a;
 import ietf-yang-metadata { prefix md; }
 md:annotation note { type string; }
 anyxml x;
 container c {
  presence yes;
  leaf n { type uint8; }
  leaf-list u { type uint8; ordered-by user; }
 }
 leaf yes {
  type string;
  default Y;
  when "not(../c/n) or ../c/n/@a:note='M'";
 }
}`)
		first, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
			[]byte(`{"a:x":{"a:c":{"@n":{"a:note":"M"},"@u":[{"a:note":"M"}]}}}`))
		if err != nil {
			t.Fatalf("Parse first = %v", err)
		}
		defer first.Close()
		second, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
			[]byte(`{"a:c":{"n":1,"u":[4]}}`))
		if err != nil {
			t.Fatalf("Parse second = %v", err)
		}
		defer second.Close()
		z, err := first.UnlinkPath("/a:x/a:c")
		if err != nil {
			t.Fatalf("UnlinkPath = %v", err)
		}
		defer z.Close()
		if err := z.Merge(second, b.MergeOpts{}); err != nil {
			t.Fatalf("Merge = %v", err)
		}
		sn, err := z.Select("/a:c/n[@a:note='M']")
		if err != nil || sn.Len() != 1 {
			t.Fatalf("Select(n @a:note='M') = (%d, %v), want (1, nil); json=%s", sn.Len(), err, shrinkJSON(t, z))
		}
		su, err := z.Select("/a:c/u[@a:note='M']")
		if err != nil || su.Len() != 1 {
			t.Fatalf("Select(u @a:note='M') = (%d, %v), want (1, nil); json=%s", su.Len(), err, shrinkJSON(t, z))
		}
		if err := z.Validate(b.ValidateMode{}); err != nil {
			t.Fatalf("Validate = %v", err)
		}
		if got := allJSON(t, z); !strings.Contains(got, `"a:yes":"Y"`) {
			t.Errorf("lost when-dependent default yes: %s", got)
		}
	})
}

func TestMergeDefaultMetaDuplicateJSONNamesAndAnydataChecks(t *testing.T) {
	shrinkJSON := func(t *testing.T, tr *b.DataTree) string {
		t.Helper()
		raw, err := tr.Serialize(b.FormatJSONIETF, b.SerializeFlags{Siblings: true, Shrink: true})
		if err != nil {
			t.Fatalf("Serialize = %v", err)
		}
		return strings.ReplaceAll(string(raw), `,"ietf-yang-schema-mount:schema-mounts":{}`, "")
	}
	allJSON := func(t *testing.T, tr *b.DataTree) string {
		t.Helper()
		raw, err := tr.Serialize(b.FormatJSONIETF, b.SerializeFlags{Siblings: true, Shrink: true, WithDefaults: b.WithDefaultsAll})
		if err != nil {
			t.Fatalf("Serialize(All) = %v", err)
		}
		return strings.ReplaceAll(string(raw), `,"ietf-yang-schema-mount:schema-mounts":{}`, "")
	}

	t.Run("merge_skips_implicit_defaults", func(t *testing.T) {
		ctx := constraintContext(t, "a", `module a {
 yang-version 1.1;
 namespace "urn:a";
 prefix a;
 import ietf-yang-metadata { prefix md; }
 md:annotation note { type string; }
 anyxml x;
 container c {
  presence yes;
  leaf a { type string; }
  leaf n { type uint8; default 4; }
  leaf-list u { type uint8; ordered-by user; default 4; default 5; }
 }
 leaf extra {
  type string;
  when "not(../c/u[.='3']) or ../c/u/@a:note='M'";
 }
 leaf yes {
  type string;
  default Y;
  when "not(../c/u[.='3']) or ../c/u/@a:note='M'";
 }
}`)
		for _, addSrcDefaults := range []bool{false, true} {
			name := "raw_src"
			if addSrcDefaults {
				name = "src_with_defaults"
			}
			t.Run(name, func(t *testing.T) {
				target, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true},
					[]byte(`{"a:c":{"a":"A"},"a:extra":"V","@a:extra":{"a:note":"X"}}`))
				if err != nil {
					t.Fatalf("Parse target = %v", err)
				}
				defer target.Close()
				wrap, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
					[]byte(`{"a:x":{"a:c":{"@u":[{"a:note":"M"}]}}}`))
				if err != nil {
					t.Fatalf("Parse wrap = %v", err)
				}
				defer wrap.Close()
				src, err := wrap.UnlinkPath("/a:x/a:c")
				if err != nil {
					t.Fatalf("UnlinkPath = %v", err)
				}
				defer src.Close()
				if addSrcDefaults {
					if err := src.AddDefaults(b.ImplicitOpts{}); err != nil {
						t.Fatalf("src.AddDefaults = %v", err)
					}
				}
				if err := target.Merge(src, b.MergeOpts{}); err != nil {
					t.Fatalf("Merge = %v", err)
				}
				v := "3"
				if _, err := target.NewPath("/a:c/u", &v, b.NewPathOpts{Update: true}); err != nil {
					t.Fatalf("NewPath = %v", err)
				}
				sel, err := target.Select("/a:c/u[.='3'][@a:note='M']")
				if err != nil || sel.Len() != 1 {
					t.Fatalf("Select(u=3 @a:note='M') = (%d, %v), want (1, nil); json=%s", sel.Len(), err, shrinkJSON(t, target))
				}
				if err := target.AddDefaults(b.ImplicitOpts{}); err != nil {
					t.Fatalf("AddDefaults = %v", err)
				}
				if err := target.Validate(b.ValidateMode{}); err != nil {
					t.Fatalf("Validate = %v", err)
				}
				got := allJSON(t, target)
				if !strings.Contains(got, `"a:note":"X"`) || !strings.Contains(got, `"a:yes":"Y"`) || !strings.Contains(got, `"a:note":"M"`) {
					t.Errorf("lost annotations or defaults: %s", got)
				}
			})
		}

		for _, warm := range []bool{false, true} {
			name := "scalar_no_defaults"
			if warm {
				name = "scalar_with_defaults"
			}
			t.Run(name, func(t *testing.T) {
				wrap, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
					[]byte(`{"a:x":{"a:c":{"@n":{"a:note":"M"}}}}`))
				if err != nil {
					t.Fatalf("Parse wrap = %v", err)
				}
				defer wrap.Close()
				dst, err := wrap.UnlinkPath("/a:x/a:c")
				if err != nil {
					t.Fatalf("UnlinkPath = %v", err)
				}
				defer dst.Close()
				src, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
					[]byte(`{"a:c":{"a":"A"}}`))
				if err != nil {
					t.Fatalf("Parse src = %v", err)
				}
				defer src.Close()
				if warm {
					if err := dst.AddDefaults(b.ImplicitOpts{}); err != nil {
						t.Fatalf("dst.AddDefaults = %v", err)
					}
					if err := src.AddDefaults(b.ImplicitOpts{}); err != nil {
						t.Fatalf("src.AddDefaults = %v", err)
					}
				}
				if err := dst.Merge(src, b.MergeOpts{}); err != nil {
					t.Fatalf("Merge = %v", err)
				}
				if err := dst.AddDefaults(b.ImplicitOpts{}); err != nil {
					t.Fatalf("AddDefaults = %v", err)
				}
				err = dst.Validate(b.ValidateMode{})
				var detail *b.Error
				if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeValidate {
					t.Errorf("Validate with only implicit n = %v, want CAMBIUM_E0003; json=%s", err, allJSON(t, dst))
				}
			})
		}
	})

	t.Run("merge_combines_second_annotation", func(t *testing.T) {
		ctx := constraintContext(t, "a", `module a {
 yang-version 1.1;
 namespace "urn:a";
 prefix a;
 import ietf-yang-metadata { prefix md; }
 md:annotation note { type string; }
 md:annotation tag { type string; }
 anyxml x;
 container c {
  presence yes;
  leaf n { type uint8; }
  leaf-list u { type uint8; ordered-by user; }
  anyxml blob;
 }
 leaf yes {
  type string;
  default Y;
  when "../c/n/@a:note='M' or ../c/u/@a:note='M'";
 }
}`)
		for _, tc := range []struct {
			name, field, opaqMeta, srcVal, srcMeta, wantNote string
			rev                                              bool
		}{
			{"leaf_second_tag", "n", `{"a:note":"M"}`, `2`, `{"a:tag":"B"}`, "M", false},
			{"leaf_conflict_opaq_target", "n", `{"a:note":"M"}`, `2`, `{"a:note":"B"}`, "M", false},
			{"leaf_conflict_node_target", "n", `{"a:note":"M"}`, `2`, `{"a:note":"B"}`, "B", true},
			{"leaflist_second_tag", "u", `[{"a:note":"M"}]`, `[2]`, `[{"a:tag":"B"}]`, "M", false},
			{"leaflist_conflict_opaq_target", "u", `[{"a:note":"M"}]`, `[2]`, `[{"a:note":"B"}]`, "M", false},
			{"anyxml_second_tag", "blob", `{"a:note":"M"}`, `2`, `{"a:tag":"B"}`, "M", false},
			{"anyxml_conflict_opaq_target", "blob", `{"a:note":"M"}`, `2`, `{"a:note":"B"}`, "M", false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				wrap, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
					[]byte(`{"a:x":{"a:c":{"@`+tc.field+`":`+tc.opaqMeta+`}}}`))
				if err != nil {
					t.Fatalf("Parse wrap = %v", err)
				}
				defer wrap.Close()
				det, err := wrap.UnlinkPath("/a:x/a:c")
				if err != nil {
					t.Fatalf("UnlinkPath = %v", err)
				}
				defer det.Close()
				mod, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true},
					[]byte(`{"a:c":{"`+tc.field+`":`+tc.srcVal+`,"@`+tc.field+`":`+tc.srcMeta+`}}`))
				if err != nil {
					t.Fatalf("Parse mod = %v", err)
				}
				defer mod.Close()
				dst, src := det, mod
				if tc.rev {
					dst, src = mod, det
				}
				if err := dst.Merge(src, b.MergeOpts{}); err != nil {
					t.Fatalf("Merge = %v", err)
				}
				got := shrinkJSON(t, dst)
				if strings.Count(got, `"@`+tc.field+`"`) != 1 {
					t.Errorf("expected single @%s member, got %s", tc.field, got)
				}
				sel, err := dst.Select("/a:c/" + tc.field + "[@a:note='" + tc.wantNote + "']")
				if err != nil || sel.Len() != 1 {
					t.Errorf("Select(@a:note=%q) = (%d, %v), want (1, nil); json=%s", tc.wantNote, sel.Len(), err, got)
				}
				if strings.Contains(tc.srcMeta, `"a:tag":"B"`) && !strings.Contains(got, `"a:tag":"B"`) {
					t.Errorf("missing combined a:tag in %s", got)
				}
				if err := dst.Validate(b.ValidateMode{}); err != nil {
					t.Errorf("Validate = %v; json=%s", err, got)
				}
			})
		}
	})

	t.Run("duplicate_ijson_names_and_metadata", func(t *testing.T) {
		ctx := constraintContext(t,
			"b", `module b {
 yang-version 1.1;
 namespace "urn:b";
 prefix b;
 leaf n { type uint8; }
 leaf-list ns { type uint8; }
 container box {
  presence yes;
  leaf req { type uint8; }
  leaf-list ns { type uint8; }
 }
}`,
			"a", `module a {
 yang-version 1.1;
 namespace "urn:a";
 prefix a;
 import b { prefix b; }
 import ietf-yang-metadata { prefix md; }
 md:annotation note { type string; }
 md:annotation tag { type string; }
 anyxml x;
 anydata y;
}`)
		for _, tc := range []struct{ name, doc string }{
			{"anyxml_dup_array", `{"a:x":{"b:ns":[1],"b:ns":[2]}}`},
			{"anyxml_escaped_array", `{"a:x":{"b:ns":[1],"b:\u006es":[2]}}`},
			{"anyxml_dup_leaf", `{"a:x":{"b:n":1,"b:n":2}}`},
			{"anydata_dup_meta_leaf", `{"a:y":{"b:n":1,"@b:n":{"a:note":"A"},"@b:n":{"a:note":"B"}}}`},
			{"anydata_dup_meta_leaflist", `{"a:y":{"b:ns":[1,2],"@b:ns":[{"a:note":"A"}],"@b:ns":[{"a:note":"B"}]}}`},
			{"anydata_dup_ann_in_meta", `{"a:y":{"b:n":1,"@b:n":{"a:note":"A","a:note":"B"}}}`},
			{"anydata_dup_modeled_array", `{"a:y":{"b:ns":[1],"b:ns":[2]}}`},
			{"anydata_dup_opaq_array", `{"a:y":{"v":[1],"v":[2]}}`},
			{"anydata_dup_opaq_list", `{"a:y":{"v":[{"k":1}],"v":[{"k":2}]}}`},
			{"anydata_alias_modeled_array", `{"a:y":{"b:box":{"req":1,"ns":[5],"b:ns":[6]}}}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(tc.doc))
				if tr != nil {
					tr.Close()
				}
				var detail *b.Error
				if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeParse {
					t.Errorf("strict Parse(%s) = %v, want CAMBIUM_E0002", tc.doc, err)
				}
			})
		}
	})

	t.Run("detached_list_meta_known_ann_and_numeric_equality", func(t *testing.T) {
		ctx := constraintContext(t, "a", `module a {
 yang-version 1.1;
 namespace "urn:a";
 prefix a;
 import ietf-yang-metadata { prefix md; }
 md:annotation note { type string; }
 md:annotation flag { type empty; }
 anyxml x;
 anydata y;
}`)
		for _, tc := range []struct {
			name, frag string
			valid      bool
		}{
			{"list_meta_oob", `"v":[{"f":[1],"@f":[null,{"a:note":"M"}]}]`, false},
			{"list_meta_array_for_scalar", `"v":[{"f":1,"@f":[{"a:note":"M"}]}]`, false},
			{"list_meta_obj_for_array", `"v":[{"f":[1],"@f":{"a:note":"M"}}]`, false},
			{"list_meta_for_container", `"v":[{"f":{},"@f":{"a:note":"M"}}]`, false},
			{"known_ann_num_on_opaq", `"v":1,"@v":{"a:note":1}`, false},
			{"known_ann_num_in_list", `"v":[{"@":{"a:note":1}}]`, false},
			{"known_ann_empty_valid", `"v":1,"@v":{"a:flag":[null]}`, true},
			{"empty_and_empty_str_valid", `"v":["",[null]]`, true},
			{"num_zero_neg_zero", `"v":[0,-0]`, false},
			{"num_neg_zero_point_zero", `"v":[-0.0,0]`, false},
			{"num_one_and_one_point_zero_zero", `"v":[1,1.00]`, false},
			{"num_and_str_valid", `"v":[1,"1"]`, true},
		} {
			for _, mode := range []string{"direct", "detach"} {
				t.Run(tc.name+"_"+mode, func(t *testing.T) {
					doc := `{"a:y":{` + tc.frag + `}}`
					if mode == "detach" {
						doc = `{"a:x":` + doc + `}`
					}
					tr, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: mode == "detach"}, []byte(doc))
					if err != nil {
						if tc.valid {
							t.Fatalf("Parse(%s) = %v, want nil", doc, err)
						}
						var detail *b.Error
						if !errors.As(err, &detail) || detail.RuleCode() != b.RuleCodeParse {
							t.Errorf("Parse(%s) = %v, want CAMBIUM_E0002", doc, err)
						}
						return
					}
					defer tr.Close()
					target := tr
					if mode == "detach" {
						unlinked, uerr := tr.UnlinkPath("/a:x/a:y")
						if uerr != nil {
							if tc.valid {
								t.Fatalf("UnlinkPath = %v, want nil", uerr)
							}
							return
						}
						defer unlinked.Close()
						target = unlinked
					}
					verr := target.Validate(b.ValidateMode{})
					if tc.valid {
						if verr != nil {
							t.Errorf("Validate(%s) = %v, want nil", doc, verr)
						}
					} else {
						var detail *b.Error
						if !errors.As(verr, &detail) || detail.RuleCode() != b.RuleCodeValidate {
							t.Errorf("Validate(%s) = %v, want CAMBIUM_E0003; json=%s", doc, verr, shrinkJSON(t, target))
						}
					}
				})
			}
		}
	})
}
