// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend_test

import (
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
	for name, insert := range map[string]func(*b.UserOrderedList, *b.DataTree) error{
		"first":  func(l *b.UserOrderedList, e *b.DataTree) error { return l.InsertFirst(e) },
		"last":   func(l *b.UserOrderedList, e *b.DataTree) error { return l.InsertLast(e) },
		"before": func(l *b.UserOrderedList, e *b.DataTree) error { return l.InsertBefore(0, e) },
		"after":  func(l *b.UserOrderedList, e *b.DataTree) error { return l.InsertAfter(0, e) },
	} {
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
		{b.OpTypeRPC, `{"a:r":{"x":"2"}}`, "/a:r/only", `{}`},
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
