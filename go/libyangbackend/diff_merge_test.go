// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	b "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

const diffMergeModule = `module m {yang-version 1.1; namespace "urn:m"; prefix m;
 identity base; identity ia {base base;}
 typedef mixed {type union {type uint8; type string;}}
 typedef many {type union {type leafref {path "/m:c/m:v";} type identityref {base m:base;}
  type decimal64 {fraction-digits 2;} type bits {bit b0; bit b1;} type string;}}
 container c {
  leaf-list v {type string;}
  leaf n {type mixed;}
  leaf r {type union {type leafref {path "/m:c/m:v";} type string;}}
  leaf rn {type union {type leafref {path "/m:c/m:v";} type uint8; type string;}}
  list row {key k; ordered-by user; leaf k {type mixed;} leaf v {type string;}
   list sub {key "a b"; ordered-by user; leaf a {type string;} leaf b {type leafref {path "/m:c/m:n";}}}}
  list text {key k; ordered-by user; leaf k {type string;} leaf v {type string;}}
  leaf-list tag {type mixed; ordered-by user;}
  leaf-list word {type string; ordered-by user;}
  list lk {key k; ordered-by user; leaf v {type string;} leaf w {type string;}
   leaf k {type union {type leafref {path "/m:c/m:v";} type string;}}}
  list sk {key k; leaf v {type string;}
   leaf k {type union {type leafref {path "/m:c/m:v";} type uint8; type string;}}}
  leaf-list lr {ordered-by user; type union {type leafref {path "/m:c/m:v";} type uint8; type string;}}
  leaf-list sr {type union {type leafref {path "/m:c/m:v";} type string;}}
  leaf f {type many;}
  list fk {key k; ordered-by user; leaf k {type many;} leaf v {type string;}}
  leaf-list fl {type many;}
  anydata any;
  anyxml ax;
 }
 container d {
  leaf-list u {type string; ordered-by user; default "x"; default "y";}
  leaf-list s {type string; default "x"; default "y";}
  list e {key k; leaf k {type string;} leaf-list u {type string; ordered-by user; default "x"; default "y";}}
 }
 container st {presence "state"; config false;
  leaf-list u {type string; ordered-by user; default "x"; default "y"; default "x";}
  leaf-list s {type string; default "x"; default "y"; default "x";}
 }
 container sd {config false;
  leaf-list r {type union {type leafref {path "/m:c/m:v";} type string;}}
  leaf-list f {ordered-by user; type many;}
  list p {leaf k {type string;} leaf d {type string; default "x";} container c {leaf z {type string;}}}
 }
 container o {choice ch {default p; leaf p {type string; default "p";} leaf q {type string;}}}
 list item {key k; ordered-by user; leaf k {type string;} leaf v {type string;}}
 leaf-list top {type string; ordered-by user; default "x"; default "y";}
}`

func parseWith(t *testing.T, ctx *b.Context, mode b.ParseMode, doc string) *b.DataTree {
	t.Helper()
	format := b.FormatJSONIETF
	if strings.HasPrefix(doc, "<") {
		format = b.FormatXML
	}
	tree, err := ctx.Parse(format, mode, []byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tree.Close)
	return tree
}

// The JSON text tells the number 1 from the string "1".
func treeText(t *testing.T, tree *b.DataTree) string {
	t.Helper()
	out, err := tree.Serialize(b.FormatJSON, b.SerializeFlags{Siblings: true, Shrink: true})
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func copyTree(t *testing.T, tree *b.DataTree) *b.DataTree {
	t.Helper()
	dup, err := tree.Duplicate()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dup.Close)
	return dup
}

// checkDiffApply applies the diff of two trees to a copy of the first one.
func checkDiffApply(t *testing.T, from, to *b.DataTree) []b.DiffEdit {
	t.Helper()
	diff, err := from.Diff(to, b.DiffOpts{})
	if err != nil {
		t.Errorf("Diff: %v", err)
		return nil
	}
	defer diff.Close()
	got := copyTree(t, from)
	if err := got.DiffApply(diff); err != nil {
		t.Errorf("DiffApply: %v", err)
	} else if text, want := treeText(t, got), treeText(t, to); text != want {
		out, err := diff.Serialize(b.FormatXML)
		t.Errorf("DiffApply: got %s, want %s, diff %s %v", text, want, out, err)
	}
	return diff.Edits()
}

func TestDiffApplyBothWays(t *testing.T) {
	ctx := constraintContext(t, "m", diffMergeModule)
	for _, tc := range []struct{ name, from, to string }{
		{"entry after one of two with the same text", `{"m:c":{"row":[{"k":1},{"k":"1"}]}}`, `{"m:c":{"row":[{"k":1},{"k":"1"},{"k":"b"}]}}`},
		{"entry after the first with the same text", `{"m:c":{"row":[{"k":1},{"k":"1"}]}}`, `{"m:c":{"row":[{"k":1},{"k":"b"},{"k":"1"}]}}`},
		{"entry after a string like a number", `{"m:c":{"row":[{"k":"1"}]}}`, `{"m:c":{"row":[{"k":"1"},{"k":"b"}]}}`},
		{"entries with the same text change places", `{"m:c":{"row":[{"k":1,"v":"n"},{"k":"b"},{"k":"1","v":"s"}]}}`, `{"m:c":{"row":[{"k":"1","v":"s"},{"k":"b"},{"k":1,"v":"n"}]}}`},
		{"entry of another type", `{"m:c":{"row":[{"k":"1"},{"k":"b"}]}}`, `{"m:c":{"row":[{"k":1},{"k":"b"}]}}`},
		{"many entries", `{"m:c":{"row":[{"k":1},{"k":"1"},{"k":2},{"k":"2"},{"k":"b"}]}}`, `{"m:c":{"row":[{"k":"2"},{"k":"c"},{"k":"1"},{"k":"a"},{"k":1},{"k":"d"},{"k":2}]}}`},
		{"value after one of two with the same text", `{"m:c":{"tag":[1,"1"]}}`, `{"m:c":{"tag":[1,"1","x"]}}`},
		{"value after the first with the same text", `{"m:c":{"tag":[1,"1"]}}`, `{"m:c":{"tag":[1,"x","1"]}}`},
		{"value after a string like a number", `{"m:c":{"tag":["1"]}}`, `{"m:c":{"tag":["1","x"]}}`},
		{"values with the same text change places", `{"m:c":{"tag":[1,"x","1",2]}}`, `{"m:c":{"tag":["1",2,"x",1]}}`},
		{"value after an empty one", `{"m:c":{"word":["a","","b"]}}`, `{"m:c":{"word":["","b","a","c"]}}`},
		{"new list with the same text twice", `{"m:c":{"v":["q"]}}`, `{"m:c":{"v":["q"],"row":[{"k":1},{"k":"1"},{"k":"b"}],"tag":[1,"1","x"]}}`},
		{"new container with the same text twice", `{}`, `{"m:c":{"row":[{"k":1},{"k":"1"},{"k":"b"}],"tag":[1,"1","x"]}}`},
		{"key through a reference to a union", `{"m:c":{"n":1,"row":[{"k":2,"sub":[{"a":"a","b":1}]}]}}`, `{"m:c":{"n":1,"row":[{"k":2,"sub":[{"a":"a","b":1},{"a":"b","b":1},{"a":"c","b":1}]}]}}`},

		{"key with both quotes", `{"m:c":{"row":[{"k":"'\""}]}}`, `{"m:c":{"row":[{"k":"'\""},{"k":"b"}]}}`},
		{"string key with both quotes", `{"m:c":{"text":[{"k":"'\""},{"k":"\"'"},{"k":"c"}]}}`, `{"m:c":{"text":[{"k":"a"},{"k":"\"'"},{"k":"c"},{"k":"'\""},{"k":"b"}]}}`},
		{"nested key with both quotes", `{"m:c":{"n":1}}`, `{"m:c":{"n":1,"row":[{"k":"a","sub":[{"a":"'\"","b":1},{"a":"b","b":1}]}]}}`},
		{"new container with both quotes", `{}`, `{"m:c":{"text":[{"k":"'\""},{"k":"b"}],"word":["'\"","b"]}}`},

		{"first changed entry moves", `{"m:item":[{"k":"c"},{"k":"a"},{"k":"b","v":"1"}]}`, `{"m:item":[{"k":"a","v":"n"},{"k":"c"},{"k":"b","v":"2"}]}`},
		{"equal state entries move", `{"m:st":{"u":["2","1","3","2"]}}`, `{"m:st":{"u":["3","2","2","1"]}}`},
		{"text that depends on other data", `{"m:c":{"v":["1.50"],"f":"1.50","fk":[{"k":"1.50"},{"k":"b"}],"fl":["1.50"]}}`, `{"m:c":{"f":"1.50","fk":[{"k":"b"},{"k":"1.50"}],"fl":["1.50"]}}`},
		{"equal state entries with a reference", `{"m:c":{"v":["a"]},"m:sd":{"r":["a","b","a"]}}`, `{"m:c":{"v":["a"]},"m:sd":{"r":["b","a","c"]}}`},
		{"state entries with implicit nodes", `{"m:sd":{"p":[{"k":"a"},{"k":"b"},{"k":"a"}]}}`, `{"m:sd":{"p":[{"k":"b"},{"k":"a","d":"y"},{"k":"a"}]}}`},
		{"equal state entries", `{"m:st":{"u":["a","b","a","c","a"]}}`, `{"m:st":{"u":["c","a","b"]}}`},
		{"values of default entries", `{"m:d":{"s":["a","b","c"]}}`, `{"m:d":{"s":["a","b","c"],"u":["y","x","z"]}}`},

		{"number and string", `{"m:c":{"n":1}}`, `{"m:c":{"n":"1"}}`},
		{"list and leaf", `{"m:c":{"n":1,"row":[{"k":"1","v":"a"}]}}`, `{"m:c":{"n":"1","row":[{"k":"1","v":"b"}]}}`},

		{"empty anydata", `{"m:c":{"any":{}}}`, `{"m:c":{"any":{"m:d":{"u":["z"]}}}}`},
		{"empty anydata and unknown content", `{"m:c":{"any":{}}}`, `{"m:c":{"any":{"x":1}}}`},
		{"empty anyxml", `{"m:c":{"ax":{}}}`, `{"m:c":{"ax":{"x":1}}}`},
		{"anyxml without a value", `{"m:c":{"ax":null}}`, `{"m:c":{"ax":"text"}}`},
		{"anyxml with a value and with nodes", `{"m:c":{"ax":"text"}}`, `{"m:c":{"ax":{"x":1}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			from, to := sameTextTree(t, ctx, tc.from), sameTextTree(t, ctx, tc.to)
			for _, trees := range [][2]*b.DataTree{{from, to}, {to, from}} {
				if edits := checkDiffApply(t, trees[0], trees[1]); len(edits) == 0 {
					t.Errorf("no edits from %s to %s", treeText(t, trees[0]), treeText(t, trees[1]))
				}
				if edits := checkDiffApply(t, trees[0], copyTree(t, trees[0])); len(edits) != 0 {
					t.Errorf("edits between equal trees: %v", edits)
				}
			}
		})
	}
}

// A moved default entry that is given in the other tree is not a default after it.
func TestDiffDefaultsMovedEntry(t *testing.T) {
	ctx := constraintContext(t, "m", diffMergeModule)
	from, to := sameTextTree(t, ctx, `{"m:d":{"s":["z"]}}`), sameTextTree(t, ctx, `{"m:d":{"s":["z"],"u":["w","y","x"]}}`)
	for _, trees := range [][2]*b.DataTree{{from, to}, {to, from}} {
		diff, err := trees[0].Diff(trees[1], b.DiffOpts{Defaults: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(diff.Close)
		got := copyTree(t, trees[0])
		if err := got.DiffApply(diff); err != nil {
			t.Fatal(err)
		}
		if text, want := treeText(t, got), treeText(t, trees[1]); text != want {
			t.Errorf("got %s, want %s", text, want)
		}
	}
}

func TestDiffOfOneValue(t *testing.T) {
	ctx := constraintContext(t, "m", diffMergeModule)
	for _, tc := range []struct{ name, from, to, path string }{
		{"number and string", `{"m:c":{"n":1}}`, `{"m:c":{"n":"1"}}`, "/m:c/n"},
		{"empty anydata", `{"m:c":{"any":{}}}`, `{"m:c":{"any":{"x":1}}}`, "/m:c/any"},
		{"empty anyxml", `{"m:c":{"ax":{}}}`, `{"m:c":{"ax":"text"}}`, "/m:c/ax"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			from, to := sameTextTree(t, ctx, tc.from), sameTextTree(t, ctx, tc.to)
			for _, trees := range [][2]*b.DataTree{{from, to}, {to, from}} {
				edits := checkDiffApply(t, trees[0], trees[1])
				if len(edits) != 1 || edits[0].Op() != b.DiffOpReplace || edits[0].Path() != tc.path {
					t.Errorf("got %v, want one replace edit of %s", edits, tc.path)
				}
			}
		})
	}
}

func TestNewPathFillsAnydata(t *testing.T) {
	ctx := constraintContext(t, "m", diffMergeModule)
	docs := []string{`{}`, `{"d":{"u":["z"]}}`}
	for i, from := range docs {
		tree := sameTextTree(t, ctx, `{"m:c":{"any":`+from+`}}`)
		if _, err := tree.NewPath("/m:c/any", &docs[1-i], b.NewPathOpts{Update: true}); err != nil {
			t.Fatal(err)
		}
		if got, want := treeText(t, tree), `{"m:c":{"any":`+docs[1-i]+`}}`; got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}

func TestDiffApplyOpaqueNodes(t *testing.T) {
	ctx := constraintContext(t, "m", diffMergeModule)
	for _, tc := range []struct{ name, from, to string }{
		{"container", `{"m:top":["a"]}`, `{"m:top":["a"],"m:c":{"n":1,"zz":"bad","any":{"y":{"z":[1,2]}}}}`},
		{"list entry", `{"m:c":{"n":1}}`, `{"m:c":{"n":1,"sk":[{"k":"a","zz":{"y":["a","b"]}}]}}`},
		{"ordered list entries", `{"m:c":{"row":[{"k":"1"}]}}`, `{"m:c":{"row":[{"k":"1"},{"k":1,"zz":"bad"},{"k":"b","sub":[{"a":"a","b":1,"zz":"bad"},{"a":"b","b":1}]}]}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode := b.ParseMode{Opaque: true, ParseOnly: true}
			from, to := parseWith(t, ctx, mode, tc.from), parseWith(t, ctx, mode, tc.to)
			checkDiffApply(t, from, to)
			checkDiffApply(t, to, from)
		})
	}
}

// The text of the entry before stays in the diff. If it gives another entry, or no text
// can be written, there is its position too.
func TestDiffNamesTheEntryBefore(t *testing.T) {
	ctx := constraintContext(t, "m", diffMergeModule)
	for _, tc := range []struct {
		name, from, to string
		want           []string
	}{
		{"string key", `{"m:c":{"text":[{"k":"a"}]}}`, `{"m:c":{"text":[{"k":"a"},{"k":"b"}]}}`, []string{`yang:key="[k='a']"`}},
		{"string", `{"m:c":{"word":["a"]}}`, `{"m:c":{"word":["a","b"]}}`, []string{`yang:value="a"`}},
		{"union key", `{"m:c":{"row":[{"k":1},{"k":"1"}]}}`, `{"m:c":{"row":[{"k":1},{"k":"1"},{"k":"b"}]}}`, []string{`yang:key="[k='1']"`, `yang:position="2"`}},
		{"union", `{"m:c":{"tag":[1,"1"]}}`, `{"m:c":{"tag":[1,"1","b"]}}`, []string{`yang:value="1"`, `yang:position="2"`}},
		{"number key", `{"m:c":{"row":[{"k":1}]}}`, `{"m:c":{"row":[{"k":1},{"k":"b"}]}}`, []string{`yang:key="[k='1']"`}},
		{"number", `{"m:c":{"tag":["1",1]}}`, `{"m:c":{"tag":["1",1,"b"]}}`, []string{`yang:value="1"`}},
		{"new entries", `{"m:c":{"tag":["a"]}}`, `{"m:c":{"tag":["a",1,"1","b"]}}`, []string{`yang:value="a"`, `yang:value="1"`, `yang:value="1"`, `yang:position="3"`}},
		{"empty", `{"m:c":{"word":["a",""]}}`, `{"m:c":{"word":["a","","b"]}}`, []string{`yang:value=""`, `yang:position="2"`}},
		{"first", `{"m:c":{"tag":[1]}}`, `{"m:c":{"tag":["b",1]}}`, []string{`yang:value=""`}},
		{"both quotes", `{"m:c":{"text":[{"k":"'\""}]}}`, `{"m:c":{"text":[{"k":"'\""},{"k":"b"}]}}`, []string{`yang:position="1"`}},
		{"deleted entry", `{"m:c":{"row":[{"k":1},{"k":"1"},{"k":"b"}]}}`, `{"m:c":{"row":[{"k":1},{"k":"1"}]}}`, []string{`yang:orig-key="[k='1']"`, `yang:orig-position="2"`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			diff, err := sameTextTree(t, ctx, tc.from).Diff(sameTextTree(t, ctx, tc.to), b.DiffOpts{})
			if err != nil {
				t.Fatal(err)
			}
			defer diff.Close()
			out, err := diff.Serialize(b.FormatXML)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, field := range strings.Fields(strings.NewReplacer(">", " ", "/", " ", "&apos;", "'").Replace(string(out))) {
				if strings.HasPrefix(field, "yang:") && !strings.HasPrefix(field, "yang:operation=") {
					got = append(got, field)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("got %q, want %q, diff %s", got, tc.want, out)
			}
		})
	}
}

func TestMergeValues(t *testing.T) {
	const conflict = "conflict"
	ctx := constraintContext(t, "m", diffMergeModule)
	strict, parseOnly := b.ParseMode{Strict: true}, b.ParseMode{Strict: true, ParseOnly: true}
	for _, tc := range []struct {
		name         string
		target       b.ParseMode
		into         string
		source       b.ParseMode
		merged, want string
	}{
		// An explicit entry replaces the defaults of the leaf-list.
		{"defaults", strict, `{}`, strict, `{"m:d":{"u":["z","x"]}}`, `{"m:d":{"u":["z","x"]}}`},
		{"one default", strict, `{}`, strict, `{"m:d":{"u":["y"]}}`, `{"m:d":{"u":["y"]}}`},
		{"the defaults", strict, `{}`, strict, `{"m:d":{"u":["y","x"]}}`, `{"m:d":{"u":["y","x"]}}`},
		{"parsed defaults", strict, `{}`, parseOnly, `{"m:d":{"u":["z","x"]}}`, `{"m:d":{"u":["z","x"]}}`},
		{"defaults and explicit entries", strict, `{"m:d":{"u":["z"]}}`, strict, `{}`, `{"m:d":{"u":["z"]}}`},
		{"explicit entries", strict, `{"m:d":{"u":["x"]}}`, strict, `{"m:d":{"u":["z","x"]}}`, `{"m:d":{"u":["x","z"]}}`},
		{"system-ordered defaults", strict, `{}`, strict, `{"m:d":{"s":["z","x"]}}`, `{"m:d":{"s":["x","z"]}}`},
		{"defaults in an entry", strict, `{"m:d":{"e":[{"k":"a"}]}}`, strict, `{"m:d":{"e":[{"k":"a","u":["z","x"]}]}}`, `{"m:d":{"e":[{"k":"a","u":["z","x"]}]}}`},
		{"ordered state defaults", strict, `{"m:st":{}}`, strict, `{"m:st":{"u":["z","x","x"]}}`, `{"m:st":{"u":["z","x","x"],"s":["x","y","x"]}}`},
		{"state defaults", strict, `{"m:st":{}}`, strict, `{"m:st":{"s":["z","x"]}}`, `{"m:st":{"u":["x","y","x"],"s":["z","x"]}}`},
		{"top-level defaults", strict, `{}`, strict, `{"m:top":["z","x"]}`, `{"m:top":["z","x"]}`},
		{"top-level default", strict, `{"m:c":{"n":1}}`, strict, `{"m:top":["x"]}`, `{"m:c":{"n":1},"m:top":["x"]}`},

		// Neither does a default case replace a given one.
		{"default case", strict, `{"m:o":{"q":"1"}}`, strict, `{"m:c":{"n":1}}`, `{"m:c":{"n":1},"m:o":{"q":"1"}}`},
		{"given case", strict, `{}`, strict, `{"m:o":{"q":"1"}}`, `{"m:o":{"q":"1"}}`},

		{"conflict before a moved entry", strict, `{"m:item":[{"k":"c"},{"k":"a"},{"k":"b","v":"1"}]}`, strict, `{"m:item":[{"k":"a","v":"n"},{"k":"c"},{"k":"b","v":"2"}]}`, conflict},

		// Anydata and anyxml are one value.
		{"anydata", strict, `{"m:c":{"any":{"x":1}}}`, strict, `{"m:c":{"any":{"x":2}}}`, conflict},
		{"empty anydata", strict, `{"m:c":{"any":{}}}`, strict, `{"m:c":{"any":{"x":2}}}`, conflict},
		{"empty source anydata", strict, `{"m:c":{"any":{"x":2}}}`, strict, `{"m:c":{"any":{}}}`, conflict},
		{"new anydata", strict, `{"m:c":{"n":1}}`, strict, `{"m:c":{"any":{"x":2}}}`, `{"m:c":{"n":1,"any":{"x":2}}}`},
		{"equal anydata", strict, `{"m:c":{"any":{"m:d":{"e":[{"k":"a"},{"k":"b"}]},"x":[1,2]}}}`, strict, `{"m:c":{"any":{"m:d":{"e":[{"k":"b"},{"k":"a"}]},"x":[1,2]}}}`, `{"m:c":{"any":{"d":{"e":[{"k":"a"},{"k":"b"}]},"x":[1,2]}}}`},
		{"equal anydata from XML", strict, `{"m:c":{"any":{"m:c":{"n":"a","v":["v"]}}}}`, strict, `<c xmlns="urn:m"><any><c><v>v</v><n>a</n></c></any></c>`, `{"m:c":{"any":{"c":{"v":["v"],"n":"a"}}}}`},
		{"equal unknown anydata", strict, `{"m:c":{"any":{"x":"10:30","y":[1,2]}}}`, strict, `{"m:c":{"any":{"y":[1,2],"x":"10:30"}}}`, `{"m:c":{"any":{"x":"10:30","y":[1,2]}}}`},
		{"equal unknown anydata from XML", strict, `{"m:c":{"any":{"x":"10:30","y":1}}}`, strict, `<c xmlns="urn:m"><any><y>1</y><x>10:30</x></any></c>`, `{"m:c":{"any":{"x":"10:30","y":1}}}`},
		{"unknown anydata name", strict, `{"m:c":{"any":{"x":1}}}`, strict, `{"m:c":{"any":{"y":1}}}`, conflict},
		{"unknown anydata type", strict, `{"m:c":{"any":{"x":1}}}`, strict, `{"m:c":{"any":{"x":"1"}}}`, conflict},
		{"unknown anydata order", strict, `{"m:c":{"any":{"x":[1,2]}}}`, strict, `{"m:c":{"any":{"x":[2,1]}}}`, conflict},
		{"unknown anydata count", strict, `{"m:c":{"any":{"x":[1,2]}}}`, strict, `{"m:c":{"any":{"x":[1,2,2]}}}`, conflict},
		{"anyxml type", strict, `{"m:c":{"ax":1}}`, strict, `{"m:c":{"ax":"1"}}`, conflict},
		{"anyxml", strict, `{"m:c":{"ax":"a"}}`, strict, `{"m:c":{"ax":"b"}}`, conflict},
		{"anyxml value and nodes", strict, `{"m:c":{"ax":"a"}}`, strict, `{"m:c":{"ax":{"x":1}}}`, conflict},
		{"empty anyxml", strict, `{"m:c":{"ax":null}}`, strict, `{"m:c":{"ax":"b"}}`, conflict},
		{"unknown anydata members", strict, `{"m:c":{"any":{"x":1,"y":[1,{"z":2}],"m:q":3,"z":4}}}`, strict, `{"m:c":{"any":{"z":4,"m:q":3,"y":[1,{"z":2}],"x":1}}}`, `{"m:c":{"any":{"x":1,"y":[1,{"z":2}],"q":3,"z":4}}}`},
		{"another unknown anydata member", strict, `{"m:c":{"any":{"x":1,"y":2}}}`, strict, `{"m:c":{"any":{"y":2,"x":1,"z":3}}}`, conflict},
		{"union keys in anydata", strict, `{"m:c":{"any":{"m:c":{"sk":[{"k":2},{"k":"x"}]}}}}`, strict, `<c xmlns="urn:m"><any><c><sk><k>x</k></sk><sk><k>2</k></sk></c></any></c>`, `{"m:c":{"any":{"c":{"sk":[{"k":2},{"k":"x"}]}}}}`},
		{"unknown anydata member twice", strict, `<c xmlns="urn:m"><any><a xmlns="urn:a">1</a><b xmlns="urn:a">2</b><a xmlns="urn:b">3</a></any></c>`, strict, `<c xmlns="urn:m"><any><a xmlns="urn:b">3</a><a xmlns="urn:a">1</a><b xmlns="urn:a">2</b></any></c>`, `{"m:c":{"any":{"a":1,"b":2,"a":3}}}`},
		{"unknown anydata member of another module", strict, `<c xmlns="urn:m"><any><a xmlns="urn:a">1</a><b xmlns="urn:a">2</b></any></c>`, strict, `<c xmlns="urn:m"><any><b xmlns="urn:a">2</b><a xmlns="urn:b">1</a></any></c>`, conflict},
		{"null and empty anyxml", strict, `{"m:c":{"ax":null}}`, strict, `{"m:c":{"ax":{}}}`, `{"m:c":{"ax":null}}`},
		{"equal anyxml", strict, `{"m:c":{"ax":[1,2]}}`, strict, `{"m:c":{"ax":[1,2]}}`, `{"m:c":{"ax":[1,2]}}`},

		// A union value has a type.
		{"number and string", strict, `{"m:c":{"n":1}}`, strict, `{"m:c":{"n":"1"}}`, conflict},
		{"string and number", strict, `{"m:c":{"n":"1"}}`, strict, `{"m:c":{"n":1}}`, conflict},
		{"equal number", strict, `{"m:c":{"n":1}}`, strict, `{"m:c":{"n":1}}`, `{"m:c":{"n":1}}`},
		{"unsettled reference", strict, `{"m:c":{"v":["q"],"r":"q"}}`, parseOnly, `{"m:c":{"r":"q"}}`, `{"m:c":{"v":["q"],"r":"q"}}`},
		{"unsettled string", strict, `{"m:c":{"r":"q"}}`, parseOnly, `{"m:c":{"r":"q"}}`, `{"m:c":{"r":"q"}}`},
		{"unsettled identity", strict, `{"m:c":{"f":"ia"}}`, parseOnly, `{"m:c":{"f":"ia"}}`, `{"m:c":{"f":"ia"}}`},
		{"unsettled target identity", parseOnly, `{"m:c":{"f":"ia"}}`, strict, `{"m:c":{"f":"ia"}}`, `{"m:c":{"f":"ia"}}`},
		{"type in other data", strict, `{"m:c":{"v":["2"],"rn":"2"}}`, strict, `<c xmlns="urn:m"><rn>2</rn></c>`, `{"m:c":{"v":["2"],"rn":"2"}}`},
		{"identity and text", strict, `{"m:c":{"f":"m:ia"}}`, strict, `<c xmlns="urn:m"><f>m:ia</f></c>`, conflict},
		{"identity and text as keys", parseOnly, `{"m:c":{"fk":[{"k":"m:ia"}]}}`, strict, `<c xmlns="urn:m"><fk><k>m:ia</k></fk></c>`, `{"m:c":{"fk":[{"k":"ia"},{"k":"m:ia"}]}}`},
		{"unsettled decimal", strict, `{"m:c":{"f":"1.50"}}`, parseOnly, `{"m:c":{"f":"1.50"}}`, `{"m:c":{"f":"1.5"}}`},
		{"unsettled bits", strict, `{"m:c":{"f":"b1 b0"}}`, parseOnly, `{"m:c":{"f":"b1 b0"}}`, `{"m:c":{"f":"b0 b1"}}`},
		{"other decimal", strict, `{"m:c":{"f":"1.50"}}`, parseOnly, `{"m:c":{"f":"1.51"}}`, conflict},
		{"decimal and reference", strict, `{"m:c":{"f":"1.5"}}`, strict, `{"m:c":{"v":["1.50"],"f":"1.50"}}`, conflict},
		{"validated string", strict, `{"m:c":{"v":["q"],"r":"q"}}`, strict, `{"m:c":{"r":"q"}}`, `{"m:c":{"v":["q"],"r":"q"}}`},

		// So does a key, which may not be settled yet.
		{"unsettled key", strict, `{"m:c":{"lk":[{"k":"q","v":"1"}]}}`, parseOnly, `{"m:c":{"lk":[{"k":"q","v":"2"}]}}`, conflict},
		{"unsettled equal key", strict, `{"m:c":{"lk":[{"k":"q","v":"1"}]}}`, parseOnly, `{"m:c":{"lk":[{"k":"q","v":"1"}]}}`, `{"m:c":{"lk":[{"k":"q","v":"1"}]}}`},
		{"unsettled reference key", strict, `{"m:c":{"v":["q"],"lk":[{"k":"q","v":"1"}]}}`, parseOnly, `{"m:c":{"lk":[{"k":"q","v":"2"}]}}`, conflict},
		{"unsettled target key", parseOnly, `{"m:c":{"lk":[{"k":"q","v":"1"}]}}`, strict, `{"m:c":{"lk":[{"k":"q","v":"2"}]}}`, conflict},
		{"unsettled system-ordered key", strict, `{"m:c":{"sk":[{"k":"q","v":"1"}]}}`, parseOnly, `{"m:c":{"sk":[{"k":"q","v":"2"}]}}`, conflict},
		{"unsettled number key", strict, `{"m:c":{"sk":[{"k":1,"v":"1"},{"k":"1","v":"2"}]}}`, parseOnly, `{"m:c":{"sk":[{"k":"1","v":"2"}]}}`, `{"m:c":{"sk":[{"k":"1","v":"2"},{"k":1,"v":"1"}]}}`},
		{"unsettled entry", strict, `{"m:c":{"lr":["q"]}}`, parseOnly, `{"m:c":{"lr":["p","q"]}}`, `{"m:c":{"lr":["q","p"]}}`},
		{"unsettled number entry", strict, `{"m:c":{"lr":[1]}}`, parseOnly, `{"m:c":{"lr":["1"]}}`, `{"m:c":{"lr":[1,"1"]}}`},
		{"unsettled system-ordered entry", strict, `{"m:c":{"sr":["q"]}}`, parseOnly, `{"m:c":{"sr":["q"]}}`, `{"m:c":{"sr":["q"]}}`},
		{"unsettled identity key", strict, `{"m:c":{"fk":[{"k":"ia","v":"1"}]}}`, parseOnly, `{"m:c":{"fk":[{"k":"ia","v":"1"}]}}`, `{"m:c":{"fk":[{"k":"ia","v":"1"}]}}`},
		{"unsettled identity key and other value", strict, `{"m:c":{"fk":[{"k":"ia","v":"1"}]}}`, parseOnly, `{"m:c":{"fk":[{"k":"ia","v":"2"}]}}`, conflict},
		{"unsettled target decimal key", parseOnly, `{"m:c":{"fk":[{"k":"1.50","v":"1"}]}}`, strict, `{"m:c":{"fk":[{"k":"1.50","v":"2"}]}}`, conflict},
		{"unsettled entries with other text", strict, `{"m:c":{"fl":["1.50","b1 b0"]}}`, parseOnly, `{"m:c":{"fl":["1.50","b1 b0"]}}`, `{"m:c":{"fl":["b0 b1","1.5"]}}`},

		// State data can have equal entries.
		{"unsettled state entries", strict, `{"m:sd":{"r":["q","p","q"]}}`, parseOnly, `{"m:sd":{"r":["q","p","q"]}}`, `{"m:sd":{"r":["q","p","q"]}}`},
		{"unsettled target state entries", parseOnly, `{"m:sd":{"r":["q","p","q"]}}`, strict, `{"m:sd":{"r":["q","p","q"]}}`, `{"m:sd":{"r":["q","p","q"]}}`},
		{"another unsettled state entry", strict, `{"m:c":{"v":["q"]},"m:sd":{"r":["q"]}}`, parseOnly, `{"m:sd":{"r":["q","q"]}}`, `{"m:c":{"v":["q"]},"m:sd":{"r":["q","q"]}}`},
		{"unsettled state entries with other text", strict, `{"m:sd":{"f":["1.50","ia"]}}`, parseOnly, `{"m:sd":{"f":["1.50","ia"]}}`, `{"m:sd":{"f":["1.5","ia"]}}`},
		{"state entries with implicit nodes", strict, `{"m:sd":{"p":[{"k":"q"},{"k":"p"},{"k":"q"}]}}`, parseOnly, `{"m:sd":{"p":[{"k":"q"},{"k":"p"},{"k":"q"}]}}`, `{"m:sd":{"p":[{"k":"q","d":"x"},{"k":"p","d":"x"},{"k":"q","d":"x"}]}}`},
		{"state entries without implicit nodes", parseOnly, `{"m:sd":{"p":[{"k":"q"}]}}`, strict, `{"m:sd":{"p":[{"k":"q"},{"k":"q"}]}}`, `{"m:sd":{"p":[{"k":"q","d":"x"},{"k":"q","d":"x"}]}}`},
		{"state entry with another default", strict, `{"m:sd":{"p":[{"k":"q"}]}}`, parseOnly, `{"m:sd":{"p":[{"k":"q","d":"y"}]}}`, `{"m:sd":{"p":[{"k":"q","d":"x"},{"k":"q","d":"y"}]}}`},

		{"number and string keys", strict, `{"m:c":{"row":[{"k":1,"v":"1"}]}}`, strict, `{"m:c":{"row":[{"k":"1","v":"2"}]}}`, `{"m:c":{"row":[{"k":1,"v":"1"},{"k":"1","v":"2"}]}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target, source := parseWith(t, ctx, tc.target, tc.into), parseWith(t, ctx, tc.source, tc.merged)
			before, other := treeText(t, target), treeText(t, source)
			err := target.Merge(source, b.MergeOpts{})
			if got := treeText(t, source); got != other {
				t.Errorf("source is %s after Merge, was %s", got, other)
			}
			if tc.want == conflict {
				var failure *b.Error
				if !errors.As(err, &failure) || failure.RuleCode() != b.RuleCodeValidate {
					t.Errorf("got error %v, want %s", err, b.RuleCodeValidate)
				}
				if got := treeText(t, target); got != before {
					t.Errorf("target is %s after the conflict, was %s", got, before)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err = target.Validate(b.ValidateMode{}); err != nil {
				t.Fatal(err)
			}
			if got := treeText(t, target); got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}
}

// Diffs of trees of which only one is validated.
func TestDiffUnsettledKeys(t *testing.T) {
	ctx := constraintContext(t, "m", diffMergeModule)
	for _, tc := range []struct {
		name, from, to, path string
	}{
		{"same", `{"m:c":{"lk":[{"k":"q","v":"1"}],"sk":[{"k":"q"}],"lr":["q"],"r":"q"}}`, `{"m:c":{"lk":[{"k":"q","v":"1"}],"sk":[{"k":"q"}],"lr":["q"],"r":"q"}}`, ""},
		{"same state entries", `{"m:sd":{"r":["q","p","q"]}}`, `{"m:sd":{"r":["q","p","q"]}}`, ""},
		{"moved state entry", `{"m:c":{"v":["b"]},"m:sd":{"r":["a","b","c"]}}`, `{"m:c":{"v":["b"]},"m:sd":{"r":["b","a","c"]}}`, "/m:sd/r[1]"},
		{"other text", `{"m:c":{"f":"1.50"},"m:sd":{"f":["a","1.50"]}}`, `{"m:c":{"f":"1.50"},"m:sd":{"f":["a","1.50"]}}`, "/m:c/f /m:sd/f[1] /m:sd/f[2]"},
		{"deleted and new node", `{"m:c":{"lk":[{"k":"b","v":"1"}]}}`, `{"m:c":{"lk":[{"k":"b","w":"1"}]}}`, "/m:c/lk[k='b']/v /m:c/lk[k='b']/w"},
		{"moved entry with other value", `{"m:c":{"v":["b"],"lk":[{"k":"a"},{"k":"b","v":"1"}]}}`, `{"m:c":{"v":["b"],"lk":[{"k":"b","v":"2"},{"k":"a"}]}}`, "/m:c/lk[k='b'] /m:c/lk[k='b']/v"},
		{"another equal state entry", `{"m:sd":{"r":["c"]}}`, `{"m:sd":{"r":["c","c"]}}`, "/m:sd/r[1]"},
		{"other value", `{"m:c":{"lk":[{"k":"p"},{"k":"q","v":"1"}]}}`, `{"m:c":{"lk":[{"k":"p"},{"k":"q","v":"2"}]}}`, "/m:c/lk[k='q']/v"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			from, to := sameTextTree(t, ctx, tc.from), parseWith(t, ctx, b.ParseMode{Strict: true, ParseOnly: true}, tc.to)
			edits := checkDiffApply(t, from, to)
			var paths []string
			for _, edit := range edits {
				paths = append(paths, edit.Path())
			}
			if got := strings.Join(paths, " "); got != tc.path {
				t.Errorf("got edits %s, want %s", fmt.Sprint(paths), tc.path)
			}
			for _, opts := range []b.DiffOpts{{}, {Defaults: true}} {
				again := copyTree(t, from)
				for range 2 {
					diff, err := again.Diff(to, opts)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(diff.Close)
					if err = again.DiffApply(diff); err != nil {
						t.Fatal(err)
					}
					edits = diff.Edits()
				}
				if len(edits) != 0 {
					t.Errorf("%+v: edits after DiffApply: %v", opts, edits)
				}
			}
		})
	}
}

// Implicit nodes do not make state entries different, unless the diff has them.
func TestDiffImplicitNodes(t *testing.T) {
	ctx := constraintContext(t, "m", diffMergeModule)
	const doc, moved = `{"m:sd":{"p":[{"k":"a"},{"k":"b"},{"k":"a"}]}}`, `{"m:sd":{"p":[{"k":"b"},{"k":"a"},{"k":"a"}]}}`
	mode := b.ParseMode{Strict: true, ParseOnly: true}
	valid, parsed := sameTextTree(t, ctx, doc), parseWith(t, ctx, mode, doc)
	for _, trees := range [][2]*b.DataTree{
		{valid, parsed},
		{parsed, valid},
		{valid, parseWith(t, ctx, mode, moved)},
		{parsed, sameTextTree(t, ctx, moved)},
	} {
		diff, err := trees[0].Diff(trees[1], b.DiffOpts{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(diff.Close)
		got, want := copyTree(t, trees[0]), copyTree(t, trees[1])
		if err = got.DiffApply(diff); err != nil {
			t.Fatal(err)
		}
		for _, tree := range []*b.DataTree{got, want} {
			if err = tree.Validate(b.ValidateMode{}); err != nil {
				t.Fatal(err)
			}
		}
		if text, want := treeText(t, got), treeText(t, want); text != want {
			t.Errorf("got %s, want %s", text, want)
		}
		for _, edit := range diff.Edits() {
			if edit.Op() != b.DiffOpReplace {
				t.Errorf("got %v, want at most a move", edit)
			}
		}
		if diff, err = trees[0].Diff(trees[1], b.DiffOpts{Defaults: true}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(diff.Close)
		got = copyTree(t, trees[0])
		if err = got.DiffApply(diff); err != nil {
			t.Fatal(err)
		}
		if text, want := treeText(t, got), treeText(t, trees[1]); text != want {
			t.Errorf("got %s, want %s", text, want)
		}
	}
}

// State data can have equal entries, given and implicit ones, and ones that validation has not
// changed yet. The diff of any two such trees gives the second one.
func TestDiffStateEntries(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m;
 leaf-list v {type string;}
 container c {presence "state"; config false;
  leaf-list u {type union {type leafref {path "/m:v";} type uint8; type string;} default "x"; default "1";}
  leaf-list s {ordered-by user; type string; default "x"; default "1";}
 }
}`)
	parseOnly := b.ParseMode{Strict: true, ParseOnly: true}
	for _, name := range []string{"u", "s"} {
		var trees []*b.DataTree
		for _, entries := range [][]string{
			{},
			{`"x"`},
			{`"1"`},
			{`1`},
			{`"x"`, `"x"`},
			{`"x"`, `"1"`},
			{`"1"`, `"x"`},
			{`"1"`, `"1"`},
			{`1`, `"1"`},
			{`"1"`, `1`},
			{`"x"`, `"x"`, `"1"`},
			{`"1"`, `"x"`, `"x"`},
			{`1`, `"1"`, `1`},
			{`"1"`, `1`, `1`},
		} {
			if name == "s" && slices.Contains(entries, `1`) {
				continue
			}
			doc := `{"m:c":{"` + name + `":[` + strings.Join(entries, ",") + `]}}`
			trees = append(trees, sameTextTree(t, ctx, doc), parseWith(t, ctx, parseOnly, doc))
			// New entries beside implicit ones, and beside a given one that is validated.
			for _, start := range []string{`{"m:c":{}}`, `{"m:c":{"` + name + `":["1"]}}`} {
				tree := sameTextTree(t, ctx, start)
				for _, entry := range entries {
					value := strings.Trim(entry, `"`)
					if _, err := tree.NewPath("/m:c/"+name, &value, b.NewPathOpts{}); err != nil {
						t.Fatal(err)
					}
				}
				trees = append(trees, tree)
			}
		}
		given := func(tree *b.DataTree, defaults bool) string {
			var texts []string
			for text := range strings.FieldsSeq(entryTexts(t, tree, "/m:c/m:"+name)) {
				if defaults || !strings.HasSuffix(text, "*") {
					texts = append(texts, text)
				}
			}
			return strings.Join(texts, " ")
		}
		for _, from := range trees {
			for _, to := range trees {
				for _, defaults := range []bool{false, true} {
					got := copyTree(t, from)
					for i := range 2 {
						diff, err := got.Diff(to, b.DiffOpts{Defaults: defaults})
						if err != nil {
							t.Fatal(err)
						}
						edits := diff.Edits()
						err = got.DiffApply(diff)
						diff.Close()
						if text, want := given(got, defaults), given(to, defaults); err != nil || text != want || i > 0 && len(edits) > 0 {
							t.Errorf("%s from %q to %q, defaults %v: got %q and then %v, %v",
								name, given(from, true), given(to, true), defaults, text, edits, err)
							break
						}
					}
				}
			}
		}
	}
}

// A state entry belongs to one with the same type if there is one, and not to an implicit one
// or to one that already belongs to another.
func TestStateEntryPairs(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m;
 leaf-list v {type string;}
 container c {presence "state"; config false;
  leaf-list u {type union {type leafref {path "/m:v";} type uint8; type string;} default "x"; default "y";}
  list e {leaf-list d {type string; default "x"; default "y";}}
 }
}`)
	parseOnly := b.ParseMode{Strict: true, ParseOnly: true}
	add := func(tree *b.DataTree, value string) *b.DataTree {
		if _, err := tree.NewPath("/m:c/u", &value, b.NewPathOpts{}); err != nil {
			t.Fatal(err)
		}
		return tree
	}
	for _, tc := range []struct {
		name     string
		from, to *b.DataTree
		want     string
	}{
		{"implicit entry", sameTextTree(t, ctx, `{"m:c":{"u":["x"]}}`), add(add(sameTextTree(t, ctx, `{"m:c":{}}`), "x"), "a"), "+/m:c/u[1]"},
		{"entry of the same type", sameTextTree(t, ctx, `{"m:v":["1"],"m:c":{"u":[1,"1"]}}`),
			parseWith(t, ctx, parseOnly, `<v xmlns="urn:m">1</v><c xmlns="urn:m"><u>1</u></c>`), "-/m:c/u[1]"},
		{"new entry of another type", parseWith(t, ctx, parseOnly, `<v xmlns="urn:m">1</v><c xmlns="urn:m"><u>1</u></c>`),
			sameTextTree(t, ctx, `{"m:v":["1"],"m:c":{"u":[1,"1"]}}`), "+/m:c/u[1]"},
		{"some of the default entries", sameTextTree(t, ctx, `{"m:c":{"e":[{}]}}`),
			parseWith(t, ctx, parseOnly, `{"m:c":{"e":[{"d":["x"]}]}}`), "-/m:c/e[1] -/m:c/e[1]/d[1] -/m:c/e[1]/d[2] +/m:c/e[2] +/m:c/e[2]/d[1]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			diff, err := tc.from.Diff(tc.to, b.DiffOpts{})
			if err != nil {
				t.Fatal(err)
			}
			defer diff.Close()
			var edits []string
			for _, edit := range diff.Edits() {
				edits = append(edits, map[b.DiffOp]string{b.DiffOpCreate: "+", b.DiffOpDelete: "-"}[edit.Op()]+edit.Path())
			}
			if got := strings.Join(edits, " "); got != tc.want {
				t.Errorf("got edits %s, want %s", got, tc.want)
			}
			if err := tc.from.DiffApply(diff); err != nil {
				t.Fatal(err)
			}
			for _, tree := range []*b.DataTree{tc.from, tc.to} {
				if err := tree.Validate(b.ValidateMode{}); err != nil {
					t.Fatal(err)
				}
			}
			if got, want := treeText(t, tc.from), treeText(t, tc.to); got != want {
				t.Errorf("got %s, want %s", got, want)
			}
		})
	}

	target := add(sameTextTree(t, ctx, `{"m:c":{"u":["a","b"]}}`), "a")
	if err := target.Merge(sameTextTree(t, ctx, `{"m:c":{"u":["b","a","a"]}}`), b.MergeOpts{}); err != nil {
		t.Fatal(err)
	}
	if got := entryTexts(t, target, "/m:c/u"); got != "a b a" {
		t.Errorf("got entries %q, want %q", got, "a b a")
	}
}

// Before validation, the text 1 can get the type of either value of the other tree.
func TestDiffTwoPossibleTypes(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m;
 leaf-list v {type string;}
 leaf-list w {type uint8;}
 leaf-list u {type union {type leafref {path "/m:v";} type leafref {path "/m:w";} type string;}}
}`)
	got := sameTextTree(t, ctx, `{"m:w":[1],"m:u":["1",1]}`)
	to := parseWith(t, ctx, b.ParseMode{Strict: true, ParseOnly: true}, `<w xmlns="urn:m">1</w><u xmlns="urn:m">1</u>`)
	diff, err := got.Diff(to, b.DiffOpts{})
	if err != nil {
		t.Fatal(err)
	}
	defer diff.Close()
	if err := got.DiffApply(diff); err != nil {
		t.Fatal(err)
	}
	if err := got.Validate(b.ValidateMode{}); err != nil {
		t.Fatal(err)
	}
	if text, want := treeText(t, got), `{"m:w":[1],"m:u":[1]}`; text != want {
		t.Errorf("got %s, want %s", text, want)
	}
}

// The type of a value in a union can depend on other data, on the format and on validation.
func TestDiffUnionTypes(t *testing.T) {
	ctx := constraintContext(t, "m", diffMergeModule)
	for _, v := range []string{"", "2"} {
		type parsed struct {
			*b.DataTree
			exact bool
		}
		var trees []parsed
		for _, entries := range []string{"2", `"2"`, `2,"2"`, `"2",2`, "xml"} {
			doc := `{"m:c":{"v":["1` + v + `"],"lr":[` + entries + `],"sk":[{"k":` + strings.ReplaceAll(entries, ",", `},{"k":`) + `}]}}`
			if entries == "xml" {
				doc = `<c xmlns="urn:m"><v>1` + v + `</v><lr>2</lr><sk><k>2</k></sk></c>`
			}
			doc = strings.Replace(doc, "12", "2", 1)
			// Without validation, or in other data, a value from XML can have another type.
			for _, parseOnly := range []bool{false, true} {
				trees = append(trees, parsed{
					parseWith(t, ctx, b.ParseMode{Strict: true, ParseOnly: parseOnly}, doc),
					entries != "xml" && !parseOnly,
				})
			}
		}
		for _, from := range trees {
			for _, to := range trees {
				got := copyTree(t, from.DataTree)
				for n := range 2 {
					diff, err := got.Diff(to.DataTree, b.DiffOpts{})
					if err != nil {
						t.Fatal(err)
					}
					edits := diff.Edits()
					err = got.DiffApply(diff)
					diff.Close()
					if err != nil || n > 0 && len(edits) > 0 {
						t.Fatalf("from %s to %s: %v, edits after DiffApply: %v", treeText(t, from.DataTree), treeText(t, to.DataTree), err, edits)
					}
				}
				if text, want := entryTexts(t, got, "//m:lr|//m:k"), entryTexts(t, to.DataTree, "//m:lr|//m:k"); text != want {
					t.Errorf("from %s to %s: got %s, want %s", treeText(t, from.DataTree), treeText(t, to.DataTree), text, want)
				}
				if text, want := treeText(t, got), treeText(t, to.DataTree); from.exact && to.exact && text != want {
					t.Errorf("from %s to %s: got %s, want %s", treeText(t, from.DataTree), treeText(t, to.DataTree), text, want)
				}
			}
		}
	}
}

// A diff names the entry before by its text, so it also fits another tree.
func TestDiffApplyOtherTree(t *testing.T) {
	const notFound = "not found"
	ctx := constraintContext(t, "m", diffMergeModule)
	for _, tc := range []struct{ name, from, to, other, want string }{
		{"number", `{"m:c":{"tag":[1]}}`, `{"m:c":{"tag":[1,2]}}`, `{"m:c":{"tag":["1",1]}}`, `{"m:c":{"tag":["1",1,2]}}`},
		{"number key", `{"m:c":{"row":[{"k":1}]}}`, `{"m:c":{"row":[{"k":1},{"k":2}]}}`, `{"m:c":{"row":[{"k":"1"},{"k":1}]}}`, `{"m:c":{"row":[{"k":"1"},{"k":1},{"k":2}]}}`},
		{"no number", `{"m:c":{"tag":[1]}}`, `{"m:c":{"tag":[1,2]}}`, `{"m:c":{"tag":["1","z"]}}`, notFound},
		{"no number key", `{"m:c":{"row":[{"k":1}]}}`, `{"m:c":{"row":[{"k":1},{"k":2}]}}`, `{"m:c":{"row":[{"k":"1"},{"k":"z"}]}}`, notFound},
		{"string", `{"m:c":{"tag":["1"]}}`, `{"m:c":{"tag":["1",2]}}`, `{"m:c":{"tag":[1,"z","1"]}}`, `{"m:c":{"tag":[1,"z","1",2]}}`},
		{"string at the position of a number", `{"m:c":{"tag":["a","1"]}}`, `{"m:c":{"tag":["a","1",2]}}`, `{"m:c":{"tag":["1",1,"a"]}}`, `{"m:c":{"tag":["1",2,1,"a"]}}`},
		{"string key", `{"m:c":{"row":[{"k":"1"}]}}`, `{"m:c":{"row":[{"k":"1"},{"k":2}]}}`, `{"m:c":{"row":[{"k":1},{"k":"z"},{"k":"1"}]}}`, `{"m:c":{"row":[{"k":1},{"k":"z"},{"k":"1"},{"k":2}]}}`},
		{"moved after a string", `{"m:c":{"tag":[1,"1","c","b"]}}`, `{"m:c":{"tag":[1,"1","b","c"]}}`, `{"m:c":{"tag":["1",1,"c","b"]}}`, `{"m:c":{"tag":["1","b",1,"c"]}}`},
		{"moved after a number", `{"m:c":{"tag":[1,"c","b"]}}`, `{"m:c":{"tag":[1,"b","c"]}}`, `{"m:c":{"tag":["1",1,"c","b"]}}`, `{"m:c":{"tag":["1",1,"b","c"]}}`},
		{"only a number", `{"m:c":{"tag":["1"]}}`, `{"m:c":{"tag":["1",2]}}`, `{"m:c":{"tag":[1,"z"]}}`, notFound},
		{"only a number key", `{"m:c":{"row":[{"k":"1"}]}}`, `{"m:c":{"row":[{"k":"1"},{"k":2}]}}`, `{"m:c":{"row":[{"k":1},{"k":"z"}]}}`, notFound},
		{"string that is a reference", `{"m:c":{"lr":["1"]}}`, `{"m:c":{"lr":["1","b"]}}`, `{"m:c":{"v":["1"],"lr":["1"]}}`, `{"m:c":{"v":["1"],"lr":["1","b"]}}`},
		{"no string", `{"m:c":{"tag":["1"]}}`, `{"m:c":{"tag":["1",2]}}`, `{"m:c":{"tag":["z"]}}`, notFound},
		{"both quotes", `{"m:c":{"text":[{"k":"'\""}]}}`, `{"m:c":{"text":[{"k":"'\""},{"k":"b"}]}}`, `{"m:c":{"text":[{"k":"'\""},{"k":"z"}]}}`, `{"m:c":{"text":[{"k":"'\""},{"k":"b"},{"k":"z"}]}}`},
		{"deleted", `{"m:c":{"tag":["a",1,"1","b"]}}`, `{"m:c":{"tag":["a",1,"1"]}}`, `{"m:c":{"tag":["b","1","a"]}}`, `{"m:c":{"tag":["1","a"]}}`},
		{"other entries before", `{"m:item":[{"k":"a"}]}`, `{"m:item":[{"k":"a"},{"k":"b"}]}`, `{"m:item":[{"k":"y"},{"k":"z"},{"k":"a"}]}`, `{"m:item":[{"k":"y"},{"k":"z"},{"k":"a"},{"k":"b"}]}`},
		{"deleted state entry", `{"m:st":{"u":["a","b"]}}`, `{"m:st":{"u":["a"]}}`, `{"m:st":{"u":["b","c"]}}`, `{"m:st":{"u":["c"],"s":["x","y","x"]}}`},
		{"moved state entry", `{"m:st":{"u":["a","b","c"]}}`, `{"m:st":{"u":["c","a","b"]}}`, `{"m:st":{"u":["x","c","y"]}}`, `{"m:st":{"u":["c","x","y"],"s":["x","y","x"]}}`},
		{"state entry", `{"m:st":{"u":["a"]}}`, `{"m:st":{"u":["a","b"]}}`, `{"m:st":{"u":["c","a"]}}`, `{"m:st":{"u":["c","b","a"],"s":["x","y","x"]}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			diff, err := sameTextTree(t, ctx, tc.from).Diff(sameTextTree(t, ctx, tc.to), b.DiffOpts{})
			if err != nil {
				t.Fatal(err)
			}
			defer diff.Close()
			other := sameTextTree(t, ctx, tc.other)
			err = other.DiffApply(diff)
			if tc.want == notFound {
				var failure *b.Error
				if !errors.As(err, &failure) || failure.RuleCode() != b.RuleCodeDataPath {
					t.Errorf("got error %v and %s, want %s", err, treeText(t, other), b.RuleCodeDataPath)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := treeText(t, other); got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}
}

// Unknown nodes get the content of the source. Whether they are an array stays the same as
// long as there are other nodes of the array.
func TestMergeOpaqueNodes(t *testing.T) {
	ctx := constraintContext(t, "m", diffMergeModule)
	mode := b.ParseMode{Opaque: true, ParseOnly: true}
	for _, tc := range []struct{ name, into, merged, want string }{
		{"object into an array", `{"m:c":{"zz":[{"n":"1"},{"n":"2"}]}}`, `{"m:c":{"zz":{"q":"9"}}}`, `{"m:c":{"zz":[{"n":"1","q":"9"},{"n":"2"}]}}`},
		{"string into an array", `{"m:c":{"zz":["1","2"]}}`, `{"m:c":{"zz":"3"}}`, `{"m:c":{"zz":["3","2"]}}`},
		{"number into an array", `{"m:c":{"zz":["1","2"]}}`, `{"m:c":{"zz":3}}`, `{"m:c":{"zz":[3,"2"]}}`},
		{"top-level object into an array", `{"m:zz":[{"n":"1"},{"n":"2"}]}`, `{"m:zz":{"q":"9"}}`, `{"m:zz":[{"n":"1","q":"9"},{"n":"2"}]}`},
		{"other type", `{"m:c":{"zz":1}}`, `{"m:c":{"zz":"1"}}`, `{"m:c":{"zz":"1"}}`},
		{"other value", `{"m:c":{"zz":"1"}}`, `{"m:c":{"zz":true}}`, `{"m:c":{"zz":true}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target, source := parseWith(t, ctx, mode, tc.into), parseWith(t, ctx, mode, tc.merged)
			if err := target.Merge(source, b.MergeOpts{}); err != nil {
				t.Fatal(err)
			}
			if got := treeText(t, target); got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}
}

// Merging the same data again changes nothing.
func TestMergeAgain(t *testing.T) {
	ctx := constraintContext(t, "m", diffMergeModule)
	const doc = `{"m:c":{"v":["q"],"r":"q","f":"1.50","lk":[{"k":"q"}],"fk":[{"k":"ia"}],"sr":["q"],"fl":["b1 b0"]},` +
		`"m:sd":{"r":["q","q"],"f":["ia","1.50"],"p":[{"k":"q"},{"k":"q"}]}}`
	target, source := sameTextTree(t, ctx, doc), parseWith(t, ctx, b.ParseMode{Strict: true, ParseOnly: true}, doc)
	want := treeText(t, target)
	for range 3 {
		if err := target.Merge(source, b.MergeOpts{}); err != nil {
			t.Fatal(err)
		}
		if got := treeText(t, target); got != want {
			t.Errorf("got %s after Merge, want %s", got, want)
		}
		if err := target.Validate(b.ValidateMode{}); err != nil {
			t.Fatal(err)
		}
		if got := treeText(t, target); got != want {
			t.Errorf("got %s after Validate, want %s", got, want)
		}
	}
}

// DiffApply without defaults adds a given entry beside the implicit ones.
func givenEntry(t *testing.T, ctx *b.Context) *b.DataTree {
	t.Helper()
	const doc = `{"m:c":{"n":1},"m:d":{"u":["q"]}}`
	tree := sameTextTree(t, ctx, doc)
	diff, err := tree.Diff(sameTextTree(t, ctx, `{"m:c":{"n":1},"m:d":{"u":["q"],"s":["z"]}}`), b.DiffOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if err := tree.DiffApply(diff); err != nil {
		t.Fatal(err)
	}
	if got := entryTexts(t, tree, "/m:d/s"); got != "x* y* z" {
		t.Fatalf("got entries %q", got)
	}
	return tree
}

// entryTexts returns the entries that a path selects, with a star after an implicit one.
func entryTexts(t *testing.T, tree *b.DataTree, path string) string {
	t.Helper()
	var texts []string
	for _, node := range selectNodes(t, tree, path) {
		text, _, err := node.ValueStr()
		if err != nil {
			t.Fatal(err)
		}
		implicit, err := node.IsDefault()
		if err != nil {
			t.Fatal(err)
		}
		if implicit {
			text += "*"
		}
		texts = append(texts, text)
	}
	return strings.Join(texts, " ")
}

func TestMergeImplicitEntries(t *testing.T) {
	ctx := constraintContext(t, "m", diffMergeModule)
	parsed := func(doc string) func(t *testing.T) *b.DataTree {
		return func(t *testing.T) *b.DataTree { return sameTextTree(t, ctx, doc) }
	}
	given := func(t *testing.T) *b.DataTree { return givenEntry(t, ctx) }
	slice := func(t *testing.T) *b.DataTree {
		slice, err := sameTextTree(t, ctx, `{}`).Slice([]string{"/m:top[.='x']"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(slice.Close)
		return slice
	}
	for _, tc := range []struct {
		name       string
		into, from func(t *testing.T) *b.DataTree
		top, s     string
		want       string
	}{
		{"into one implicit entry", slice, parsed(`{"m:top":["z","x"]}`), "z x", "x* y*", `{"m:top":["z","x"]}`},
		{"in place of the first node", slice, func(t *testing.T) *b.DataTree {
			return parseWith(t, ctx, b.ParseMode{Strict: true, ParseOnly: true}, `{"m:top":["z","x"]}`)
		}, "z x", "", `{"m:top":["z","x"]}`},
		{"given and implicit entries", parsed(`{}`), given, "x* y*", "x* y* z", `{"m:c":{"n":1},"m:d":{"u":["q"],"s":["z"]}}`},
		{"given and implicit entries into given ones", parsed(`{"m:d":{"s":["a"]}}`), given, "x* y*", "a z", `{"m:c":{"n":1},"m:d":{"u":["q"],"s":["a","z"]}}`},
		{"implicit entries into given ones", parsed(`{"m:d":{"s":["a"]}}`), parsed(`{"m:c":{"n":1}}`), "x* y*", "a", `{"m:c":{"n":1},"m:d":{"s":["a"]}}`},
		{"implicit entries into given and implicit ones", given, parsed(`{}`), "x* y*", "x* y* z", `{"m:c":{"n":1},"m:d":{"u":["q"],"s":["z"]}}`},
		{"one implicit entry", parsed(`{}`), slice, "x* y*", "x* y*", `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := tc.into(t)
			if err := target.Merge(tc.from(t), b.MergeOpts{}); err != nil {
				t.Fatal(err)
			}
			// Validation would remove wrong implicit entries.
			if top, s := entryTexts(t, target, "/m:top"), entryTexts(t, target, "/m:d/s"); top != tc.top || s != tc.s {
				t.Errorf("got entries %q and %q, want %q and %q", top, s, tc.top, tc.s)
			}
			if err := target.Validate(b.ValidateMode{}); err != nil {
				t.Fatal(err)
			}
			if got := treeText(t, target); got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestMergeIntoItself(t *testing.T) {
	ctx := constraintContext(t, "m", diffMergeModule)
	tree := sameTextTree(t, ctx, `{}`)
	// The new entry comes before the implicit ones.
	if _, err := tree.NewPath("/m:d/s[.='a']", nil, b.NewPathOpts{}); err != nil {
		t.Fatal(err)
	}
	want := treeText(t, tree)
	if err := tree.Merge(tree, b.MergeOpts{}); err != nil {
		t.Fatal(err)
	}
	if got := treeText(t, tree); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// Several entries of the source have the text of one in the target.
func TestMergeSameTextTwice(t *testing.T) {
	ctx := constraintContext(t, "m", diffMergeModule)
	parseOnly := b.ParseMode{Strict: true, ParseOnly: true}
	for _, tc := range []struct{ name, into, merged, want string }{
		{"values", `{"m:c":{"lr":[2]}}`, `{"m:c":{"lr":[2,"2"]}}`, `{"m:c":{"lr":[2,"2"]}}`},
		{"string", `{"m:c":{"lr":["2"]}}`, `{"m:c":{"lr":[2,"2"]}}`, `{"m:c":{"lr":["2",2]}}`},
		{"both", `{"m:c":{"lr":["2",2]}}`, `{"m:c":{"lr":[2,"2"]}}`, `{"m:c":{"lr":["2",2]}}`},
		{"keys", `{"m:c":{"sk":[{"k":2,"v":"n"}]}}`, `{"m:c":{"sk":[{"k":2,"v":"n"},{"k":"2","v":"s"}]}}`, `{"m:c":{"sk":[{"k":"2","v":"s"},{"k":2,"v":"n"}]}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := sameTextTree(t, ctx, tc.into)
			if err := target.Merge(parseWith(t, ctx, parseOnly, tc.merged), b.MergeOpts{}); err != nil {
				t.Fatal(err)
			}
			if err := target.Validate(b.ValidateMode{}); err != nil {
				t.Fatal(err)
			}
			if got := treeText(t, target); got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}
}

// Anydata and anyxml are equal to a copy of them in every format.
func TestAnydataCopies(t *testing.T) {
	ctx := constraintContext(t, "m", diffMergeModule)
	for _, doc := range []string{
		`{"m:c":{"any":{"x":"a"}}}`,
		`{"m:c":{"any":{"x":[1,2],"y":{"z":true}}}}`,
		`{"m:c":{"any":{"m:c":{"v":["a"],"n":1}}}}`,
		`{"m:c":{"any":{"m:c":{"n":1},"m:top":["a","b"],"m:x":1,"y":2}}}`,
		`{"m:c":{"any":{"m:c":{"any":{"m:c":{"n":1}}}}}}`,
		`{"m:c":{"ax":{"m:d":{"s":["z"]}}}}`,
		`{"m:c":{"ax":[1,"a"]}}`,
		`{"m:c":{"ax":1}}`,
	} {
		tree := sameTextTree(t, ctx, doc)
		for _, format := range []b.Format{b.FormatXML, b.FormatJSON, b.FormatJSONIETF, b.FormatLYB} {
			out, err := tree.Serialize(format, b.SerializeFlags{Siblings: true})
			if err != nil {
				t.Fatal(err)
			}
			again, err := ctx.Parse(format, b.ParseMode{Strict: true}, out)
			if err != nil {
				t.Fatalf("%v of %s: %v", format, doc, err)
			}
			t.Cleanup(again.Close)
			for _, trees := range [][2]*b.DataTree{{tree, again}, {again, tree}} {
				diff, err := trees[0].Diff(trees[1], b.DiffOpts{})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(diff.Close)
				if edits := diff.Edits(); len(edits) != 0 {
					t.Errorf("%v copy of %s: edits %v", format, doc, edits)
				}
				if err := copyTree(t, trees[0]).Merge(trees[1], b.MergeOpts{}); err != nil {
					t.Errorf("%v copy of %s: %v", format, doc, err)
				}
			}
		}
	}
}
