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
	"strconv"
	"strings"
	"testing"

	b "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

// Most kinds of nodes that an XPath function can receive. The last top-level
// node has no children, and "any" holds a node that is also in the schema.
const (
	xpathModel = `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 import ietf-yang-metadata {prefix md;}
 md:annotation note {type string;}
 md:annotation num {type uint8;}
 md:annotation id {type identityref {base base;}}
 md:annotation at {type instance-identifier;}
 md:annotation either {type union {type uint8; type string;}}
 identity base; identity one {base base;}
 container p {
  container v {leaf w {type string;} leaf x {type string;}}
  anydata empty; anydata any; anydata bare;
  leaf z {type string; %s %q;}
 }
 container q {leaf x {type string;}}
 leaf x {type string;}
}`
	xpathLast = `<x xmlns="urn:m">x4</x>`
	xpathDoc  = `<p xmlns="urn:m" xmlns:m="urn:m"><v><w>w1</w>` +
		`<x m:note="n" m:num="7" m:id="m:one" m:at="/m:q/m:x" m:either="8">x1</x></v>` +
		`<empty/><any><q><x>x2</x></q></any><bare><q/></bare><z>z1</z></p><q xmlns="urn:m"><x>x3</x></q>` + xpathLast
)

func checkSelect(t *testing.T, tree *b.DataTree, expr string, want []string) {
	t.Helper()
	if got := selectPaths(t, tree, expr); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func selectPaths(t *testing.T, tree *b.DataTree, expr string) []string {
	t.Helper()
	set, err := tree.Select(expr)
	if err != nil {
		t.Fatalf("%s: %v", expr, err)
	}
	var paths []string
	for _, n := range set.Iter() {
		path, err := n.Path()
		if err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	return paths
}

// A set that is not in document order used to be sorted with a search that
// started over. That crashed when the last top-level node had no children, and
// never ended for a node inside anydata when it had some.
func TestSelectSortsNodes(t *testing.T) {
	ctx := constraintContext(t, "m", fmt.Sprintf(xpathModel, "must", "true()"))
	const v, inAny = "/m:p/v", "/m:p/any/q"
	below := []string{v, v + "/w", v + "/x", "/m:p/empty", "/m:p/any", inAny, inAny + "/x", "/m:p/bare", "/m:p/bare/q", "/m:p/z"}
	for name, doc := range map[string]string{"leaf last": xpathDoc, "container last": strings.TrimSuffix(xpathDoc, xpathLast)} {
		t.Run(name, func(t *testing.T) {
			tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(doc))
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Close()
			for _, tc := range []struct {
				expr string
				want []string
			}{
				{"/m:p/m:v/m:x/ancestor-or-self::*", []string{"/m:p", v, v + "/x"}},
				{"/m:p/m:z/preceding-sibling::*", []string{v, "/m:p/empty", "/m:p/any", "/m:p/bare"}},
				{"/m:q | /m:p/m:v/m:w", []string{v + "/w", "/m:q"}},
				{"//m:x/..", []string{v, inAny, "/m:q"}},
				{"/m:p/m:any//m:x/ancestor::*", []string{"/m:p", "/m:p/any", inAny}},
				{"/m:q/m:x | /m:p/m:any/m:q/m:x", []string{inAny + "/x", "/m:q/x"}},
				{"/m:p/m:any/m:q/m:x | /m:p/m:v/m:w", []string{v + "/w", inAny + "/x"}},
				{"//../m:q", []string{inAny, "/m:p/bare/q", "/m:q"}},
				{"/m:p/descendant-or-self::*/*", below},
				{"/m:p/descendant-or-self::*/* | /m:p/m:v/m:w", below},
				{"(/m:p/descendant-or-self::*/*)[2]", below[1:2]},
				{"/m:p/m:v/m:x/ancestor::m:*/*", append(slices.Clone(below[:5]), "/m:p/bare", "/m:p/z")},
			} {
				t.Run(tc.expr, func(t *testing.T) { checkSelect(t, tree, tc.expr, tc.want) })
			}
		})
	}
}

// The search by hash goes through the parents one by one. The children of an
// inner parent can come before those of an outer one.
func TestSelectSortsChildrenOfNestedNodes(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container p {anydata any; leaf x {type string;} list l {key k; leaf k {type union {type uint8; type string;}} leaf v {type string;}}}
}`)
	tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(
		`<p xmlns="urn:m"><any><p><x>inner</x><l><k>1</k><v>inner</v></l></p></any><x>outer</x><l><k>1</k><v>outer</v></l></p>`))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	checkSelect(t, tree, "(//m:p/m:x)[1]", []string{"/m:p/any/p/x"})
	checkSelect(t, tree, "(//m:p/m:l[m:k = '1'])[1]/m:v", []string{"/m:p/any/p/l[k='1']/v"})
}

// The expected nodes are those that XPath 1.0 selects, in document order.
func TestSelectSteps(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 import ietf-yang-metadata {prefix md;}
 md:annotation note {type string;}
 container a {
  leaf x {type string;}
  container b {container c {leaf x {type string;}} leaf y {type string;}}
  container d {leaf x {type string;}}
 }
 container e {leaf x {type string;}}
}`)
	tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true, ParseOnly: true}, []byte(
		`<a xmlns="urn:m"><x>1</x><b xmlns:m="urn:m" m:note="n"><c><x>2</x></c><y>3</y></b><d><x>4</x></d></a><e xmlns="urn:m"><x>5</x></e>`))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	const a, ab, abc, ad, e = "/m:a", "/m:a/b", "/m:a/b/c", "/m:a/d", "/m:e"
	for _, tc := range []struct {
		expr string
		want []string
	}{
		{"/m:a/m:b/m:c/m:x/following::*", []string{ab + "/y", ad, ad + "/x", e, e + "/x"}},
		{"/m:a/m:b/m:c/m:x/text()/following::m:x", []string{ad + "/x", e + "/x"}},
		{"/m:a/m:b/@m:note/following::*", []string{abc, abc + "/x", ab + "/y", ad, ad + "/x", e, e + "/x"}},
		{"/m:e/following::*", nil},
		{"/following::* | /preceding::*", nil},
		{"/m:a/m:d/m:x/preceding::*", []string{a + "/x", ab, abc, abc + "/x", ab + "/y"}},
		{"/m:a/m:d/m:x/text()/preceding::m:x", []string{a + "/x", abc + "/x"}},
		{"/m:a/m:b/@m:note/preceding::*", []string{a + "/x"}},
		{"/m:e/preceding::m:x", []string{a + "/x", abc + "/x", ad + "/x"}},
		{"/m:a/m:b/m:c/preceding::*[1]", []string{a + "/x"}},
		{"/m:a/m:x/preceding::*", nil},
		{"//*/*", []string{a + "/x", ab, abc, abc + "/x", ab + "/y", ad, ad + "/x", e + "/x"}},
		{"(/ | //*)/*", []string{a, a + "/x", ab, abc, abc + "/x", ab + "/y", ad, ad + "/x", e, e + "/x"}},
		{"(/m:a | /m:a/m:b | /m:a/m:b/@* | /m:e)/m:x", []string{a + "/x", e + "/x"}},
		{"(//*/*)[3]", []string{abc}},
		{"(//*/@* | /m:a | /m:a/m:d)/*", []string{a + "/x", ab, ad, ad + "/x"}},
		{"//*//m:x", []string{a + "/x", abc + "/x", ad + "/x", e + "/x"}},
		{"//.//m:y", []string{ab + "/y"}},
		{"/m:a/m:b//node()", []string{abc, abc + "/x", ab + "/y"}},
		{"/m:a//text()/..", []string{a + "/x", abc + "/x", ab + "/y", ad + "/x"}},
		{"/m:a/m:x/text()//parent::node()", []string{a + "/x"}},
		{"/m:a/m:b/@m:note//parent::node()", []string{ab}},
		{"(/m:a/m:x/text() | /m:a/m:b/@m:note | /m:e)//parent::node()", []string{a + "/x", ab, e, e + "/x"}},
		{"/m:a/m:b//self::m:x", []string{abc + "/x"}},
		{"/m:a/m:b//descendant::m:x", []string{abc + "/x"}},
		{"/m:a/m:b//descendant-or-self::*", []string{ab, abc, abc + "/x", ab + "/y"}},
		{"/m:a/m:d/m:x/preceding::text()/..", []string{a + "/x", abc + "/x", ab + "/y"}},
		{"/m:a/m:b/@m:note/following::text()/..", []string{abc + "/x", ab + "/y", ad + "/x", e + "/x"}},
		{"//m:x/ancestor::*[1]", []string{a, abc, ad, e}},
		{"//m:x/following::*[1]", []string{ab, ab + "/y", e}},
		{"//m:x/following::*", []string{ab, abc, abc + "/x", ab + "/y", ad, ad + "/x", e, e + "/x"}},
		{"/m:a/*/preceding::*", []string{a + "/x", ab, abc, abc + "/x", ab + "/y"}},
		{"/m:a/*/following-sibling::*", []string{ab, ad}},
		{"/m:a/*/preceding-sibling::*", []string{a + "/x", ab}},
	} {
		t.Run(tc.expr, func(t *testing.T) { checkSelect(t, tree, tc.expr, tc.want) })
	}
}

// Counts show nodes that Select cannot return, such as the document root,
// metadata and text.
func TestCountSteps(t *testing.T) {
	for _, tc := range []string{
		"count(ancestor::*) = 1",
		"count(ancestor::node()) = 2",
		"count(/self::*) = 0",
		"count(/self::node()) = 1",
		"count(//ancestor-or-self::*) = count(//*)",
		"count(//*//m:k) = 2",
		"count(//@*) = 2",
		"count(//@node()) = 2",
		"count(//@*/.) = 2",
		"count(//@*[1]) = 2",
		"count(//@text()) = 0",
		"count(../m:l/@*) = 1",
		// The leaves e and n have no characters, so they have no text node.
		"count(//text()) = 3",
		"count(//text()/self::node()) = 3",
		"count(../node()) = 5",
		"count(../m:l/m:k/node()) = 2",
		"count(..//node()) = 10",
		"count(../descendant-or-self::node()) = 11",
		"count(../m:l/m:k/following::text()) = 2",
		"count(../m:l/m:k/preceding::m:k[1]) = 1",
		"count(../m:l/m:k/following::node()[1]) = 2",
		"count(//m:k[1]) = 2",
		"count(..//@*[1]) = 2",
		// The schema has nothing to match here, so the rest is skipped.
		"not(/*[starts-with(m:none//*, 'a')])",
	} {
		t.Run(tc, func(t *testing.T) {
			ctx := constraintContext(t, "m", fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 import ietf-yang-metadata {prefix md;}
 md:annotation note {type string;}
 container p {
  list l {key k; leaf k {type string;}}
  leaf e {type string;}
  leaf n {type empty;}
  leaf z {type string; must %q;}
 }
}`, tc))
			tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(
				`<p xmlns="urn:m" xmlns:m="urn:m"><l><k>1</k></l><l m:note="n"><k m:note="k">2</k></l><e/><n/><z>z</z></p>`))
			if err != nil {
				t.Fatal(err)
			}
			tree.Close()
		})
	}
}

// A predicate counts the nodes of one context node, a filter counts them all.
func TestSelectPositions(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container p {list l {key k; leaf k {type string;}}}
}`)
	tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(
		`<p xmlns="urn:m"><l><k>1</k></l><l><k>2</k></l><l><k>3</k></l></p>`))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	for _, tc := range []struct {
		expr string
		keys string
	}{
		{"/m:p/m:l/m:k/following::m:k[1]", "23"},
		{"/m:p/m:l/m:k/preceding::m:k[1]", "12"},
		{"/m:p/m:l/m:k/preceding::m:k[position() = 2]", "1"},
		{"/m:p/m:l/m:k/preceding::m:k[1][. > 1]", "2"},
		{"/m:p/m:l/m:k/preceding::text()[1]/..", "12"},
		{"/m:p/m:l/m:k/preceding::node()[1]/..", "12"},
		{"/m:p/m:l/m:k/following::node()[1]/m:k", "23"},
		{"/m:p/m:l[1]/following-sibling::m:l[following::m:k]/m:k", "2"},
		{"/m:p/m:l/m:k/following::m:k[last()]", "3"},
		{"/m:p/m:l//text()[1]/..", "123"},
		{"/m:p/m:l//text()[2]/..", ""},
		{"/m:p/m:l/m:k[1]", "123"},
		{"/m:p/m:l/m:k[2]", ""},
		{"//m:k[1]", "123"},
		{"//m:k[-1 + 2]", "123"},
		{"//m:k[(1)]", "123"},
		{"//m:k[((2 - 1))]", "123"},
		{"//m:l[(m:k)]/m:k", "123"},
		{"//m:l[(m:k)[1]]/m:k", "123"},
		{"//m:l[m:k[position() = 1]]/m:k", "123"},
		{"//m:l[(position() = 2)]/m:k", "2"},
		{"//m:l[(m:k)[. = 3] or position() = 1]/m:k", "13"},
		{"//m:k[. > 1][1]", "23"},
		{"//m:k[count(../preceding-sibling::m:l)]", "2"},
		{"//m:k[not(position() > 1)]", "123"},
		{"//m:l[2]/m:k", "2"},
		{"//m:l[last()]/m:k", "3"},
		{"//m:l[last() - 1]/m:k", "2"},
		{"//m:l/preceding-sibling::m:l[1]/m:k", "12"},
		{"(//m:k)[2]", "2"},
		{"(/m:p/m:l/m:k/following::m:k)[1]", "2"},
		{"(//m:l/m:k)[last()]", "3"},
	} {
		var want []string
		for _, k := range tc.keys {
			want = append(want, fmt.Sprintf("/m:p/l[k='%c']/k", k))
		}
		t.Run(tc.expr, func(t *testing.T) { checkSelect(t, tree, tc.expr, want) })
	}
}

// The engine finds an entry with a hash if a predicate gives its key, which must
// not change the result.
func TestSelectKeys(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container p {
  leaf x {type string;}
  leaf y {type uint8;}
  list l {key k; ordered-by user; leaf k {type string;}}
  list n {key k; leaf k {type uint8;}}
  list d {key k; leaf k {type decimal64 {fraction-digits 2;}}}
  leaf-list e {type string; ordered-by user;}
 }
 list g {
  key k; leaf k {type string;}
  leaf-list e {type string; ordered-by user;}
  container c {leaf y {type uint8;} list n {key k; leaf k {type uint8;}}}
 }
}`)
	tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(`{
 "m:p":{"x":"1","y":2,"l":[{"k":"1"},{"k":"01"},{"k":"2"},{"k":""},{"k":"true"},{"k":"NaN"}],"n":[{"k":1},{"k":2},{"k":3}],"d":[{"k":"1.0"},{"k":"2.0"}],"e":["b","a","1"]},
 "m:g":[{"k":"a","c":{"y":1}},{"k":"b","e":["1","2"],"c":{"y":1,"n":[{"k":1},{"k":2}]}},{"k":"c","e":["1","2"],"c":{"y":2,"n":[{"k":1},{"k":2}]}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	const l, n, d, e, gb, gc = "/m:p/l", "/m:p/n", "/m:p/d", "/m:p/e", "/m:g[k='b']/c/n", "/m:g[k='c']/c/n"
	for _, tc := range []struct {
		expr string
		list string
		keys []string
	}{
		{"/m:p/m:l[m:k = '1']", l, []string{"1"}},
		{"/m:p/m:l[m:k = 1]", l, []string{"1", "01"}},
		{"/m:p/m:l[m:k = true()]", l, []string{"1", "01", "2", "", "true", "NaN"}},
		{"/m:p/m:l[m:k = number('x')]", l, nil},
		{"/m:p/m:l[m:k = ../m:x]", l, []string{"1"}},
		{"/m:p/m:l[m:k = (../m:x | ../m:y)]", l, []string{"1", "2"}},
		{"/m:p/m:l[m:k = number(../m:x) + number(false())]", l, []string{"1", "01"}},
		{"/m:p/m:l[m:k = ../m:none]", l, nil},
		{"/m:p/m:l[m:k = normalize-space()]", l, []string{"1", "01", "2", "", "true", "NaN"}},
		{"/m:p/m:n[m:k = 2]", n, []string{"2"}},
		{"/m:p/m:n[m:k = 1.5]", n, nil},
		{"/m:p/m:n[m:k = last()]", n, []string{"3"}},
		{"/m:p/m:n[m:k = position()]", n, []string{"1", "2", "3"}},
		{"/m:p/m:n[m:k = string(last())]", n, []string{"3"}},
		{"/m:p/m:n[m:k = /m:p/m:y]", n, []string{"2"}},
		{"/m:p/m:n[m:k = string-length(/m:p/m:l[3]/m:k)]", n, []string{"1"}},
		{"/m:p/m:d[m:k = '2']", d, []string{"2.0"}},
		{"/m:p/m:d[m:k = /m:p/m:y]", d, nil},
		{"/m:p/m:d[m:k = string(/m:p/m:y)]", d, nil},
		{"/m:p/m:d[m:k = number(/m:p/m:y)]", d, []string{"2.0"}},
		{"/m:p/m:e[. = 'a']", e, []string{"a"}},
		{"/m:p/m:e[. = .]", e, []string{"b", "a", "1"}},
		{"/m:p/m:e[. = string()]", e, []string{"b", "a", "1"}},
		{"/m:p/m:e[. = string-length(.)]", e, []string{"1"}},
		// The second operator compares the result of the first one.
		{"/m:p/m:n[m:k = 1 != 1]", n, []string{"2", "3"}},
		{"/m:p/m:e[. = 'a' != 1]", e, []string{"b", "1"}},
		{"/m:p/m:n[m:k = 2 and m:k = ../m:y]", n, []string{"2"}},
		{"/m:p/m:l[m:k != string(/m:p/m:x)][m:k = number(/m:p/m:x)]", l, []string{"01"}},
		{"/m:g[m:k = 'b']/m:c/m:n[m:k = position()]", gb, []string{"1", "2"}},
		{"/m:g[m:c/m:y = 2]/m:c/m:n[m:k = ../m:y]", gc, []string{"2"}},
	} {
		var want []string
		for _, k := range tc.keys {
			key := "k"
			if tc.list == e {
				key = "."
			}
			want = append(want, fmt.Sprintf("%s[%s='%s']", tc.list, key, k))
		}
		t.Run(tc.expr, func(t *testing.T) { checkSelect(t, tree, tc.expr, want) })
	}
	for expr, want := range map[string][]string{
		"/m:g/m:c/m:n[m:k = ../m:y]":         {gb + "[k='1']", gc + "[k='2']"},
		"/m:g/m:c/m:n[m:k = number(../m:y)]": {gb + "[k='1']", gc + "[k='2']"},
		"/m:g/m:c/m:n[m:k = last()]":         {gb + "[k='2']", gc + "[k='2']"},
		"/m:g/m:c/m:n[m:k = 1 != 2][1]":      {gb + "[k='2']", gc + "[k='2']"},
		"/m:g/m:e[. = position()]":           {"/m:g[k='b']/e[.='1']", "/m:g[k='b']/e[.='2']", "/m:g[k='c']/e[.='1']", "/m:g[k='c']/e[.='2']"},
		"/m:g/m:e[. = last()]":               {"/m:g[k='b']/e[.='2']", "/m:g[k='c']/e[.='2']"},
		"/m:g/m:c/m:n[m:k = ../m:y and 1]":   {gb + "[k='1']", gc + "[k='2']"},
	} {
		t.Run(expr, func(t *testing.T) { checkSelect(t, tree, expr, want) })
	}
}

// The language is the one of the entry, not of the first one.
func TestSelectKeyLanguage(t *testing.T) {
	ctx := constraintContext(t, "xml", `module xml {
 yang-version 1.1; namespace "http://www.w3.org/XML/1998/namespace"; prefix xml;
 import ietf-yang-metadata {prefix md;}
 md:annotation lang {type string;}
}`, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 list g {key id; leaf id {type string;} list l {key k; ordered-by user; leaf k {type string;}}}
}`)
	tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(`{"m:g":[{"id":"a"},{"id":"b","l":[
 {"@":{"xml:lang":"fr"},"k":"true"},{"@":{"xml:lang":"en"},"k":"false"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	checkSelect(t, tree, "/m:g/m:l[m:k = string(lang('en'))][1]", nil)
	checkSelect(t, tree, "/m:g/m:l[m:k != string(lang('en'))]", []string{"/m:g[id='b']/l[k='true']", "/m:g[id='b']/l[k='false']"})
}

// A search for a key sees the same nodes as any other predicate, and compares
// the text of another node as it is.
func TestConstraintKeyLookup(t *testing.T) {
	for _, tc := range []struct{ name, key, value, first, second string }{
		{"state", "type string;", "config false; type string;", "2", "1"},
		{"state first", "type string;", "config false; type string;", "1", "2"},
		{"text", "type uint8;", "type string;", "2", "01"},
		{"text first", "type uint8;", "type string;", "01", "2"},
	} {
		for _, step := range []string{"m:l[m:k = ../m:y]", "m:l[m:k = ../m:y][1]", "m:l[m:k = ../m:y and true()]"} {
			t.Run(tc.name+" "+step, func(t *testing.T) {
				ctx := constraintContext(t, "m", fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 list g {key id; ordered-by user; leaf id {type string;}
  container c {leaf y {%s} list l {key k; leaf k {%s}}}}
 leaf z {type string; must "not(/m:g/m:c/%[3]s)"; when "not(/m:g/m:c/%[3]s)";}
}`, tc.value, tc.key, step))
				tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(fmt.Sprintf(
					`<g xmlns="urn:m"><id>a</id><c><y>%s</y><l><k>1</k></l></c></g>`+
						`<g xmlns="urn:m"><id>b</id><c><y>%s</y><l><k>1</k></l></c></g><z xmlns="urn:m">z</z>`, tc.first, tc.second)))
				if err != nil {
					t.Fatal(err)
				}
				tree.Close()
			})
		}
	}
}

// A step waits only for the conditions of the nodes it selects.
func TestValidateWhenBelowRoot(t *testing.T) {
	mode := []string{
		"text()", "self::text()", "self::text()[1]", "self::m:mode", "self::m:mode[1]", "descendant::m:mode", "descendant-or-self::m:mode[1]",
		"ancestor-or-self::text()", "ancestor-or-self::text()[1]", "@node()", "@node()[1]", "@*", "@m:n", "@m:n[1]",
	}
	nothing := []string{
		"@text()", "@text()[1]", "parent::text()", "ancestor::text()[1]", "following-sibling::text()", "preceding-sibling::text()",
	}
	for _, step := range slices.Concat(mode, nothing) {
		t.Run(step, func(t *testing.T) {
			ctx := constraintContext(t, "m", fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix m; import ietf-yang-metadata {prefix md;}
 md:annotation n {type string;}
 leaf mode {type string;}
 leaf a {type empty; when %[1]q;}
 leaf b {type empty; when %[1]q;}
 container c {when %[1]q; leaf x {type string;}}
}`, "not(//"+step+" = 'off')"))
			for mode, valid := range map[string]bool{"on": true, "off": slices.Contains(nothing, step)} {
				tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(fmt.Sprintf(
					`{"m:mode":%[1]q,"@m:mode":{"m:n":%[1]q},"m:a":[null],"m:b":[null],"m:c":{"x":"x"}}`, mode)))
				if tree != nil {
					tree.Close()
				}
				if valid && err != nil {
					t.Errorf("%s: %v", mode, err)
				} else if !valid && (err == nil || !strings.Contains(err.Error(), "not satisfied")) {
					t.Errorf("%s: want an unsatisfied condition, got %v", mode, err)
				}
			}
		})
	}
}

// A search below a container does not reach a leaf of the same name next to it.
func TestWhenDescendantOfContainer(t *testing.T) {
	for _, path := range []string{"//m:b", "//self::m:b", "//self::m:b[1]", "/descendant::m:b", "/descendant-or-self::m:b"} {
		t.Run(path, func(t *testing.T) {
			ctx := constraintContext(t, "m", fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container p {container q {leaf b {type string;}} leaf c {type string;}}
 leaf b {type string; when "/m:p%s = 'on'";}
}`, path))
			for value, valid := range map[string]bool{"on": true, "off": false} {
				tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(fmt.Sprintf(
					`{"m:p":{"q":{"b":%q}},"m:b":"on"}`, value)))
				if tree != nil {
					tree.Close()
				}
				if (err == nil) != valid {
					t.Errorf("%s: %v", value, err)
				}
			}
		})
	}
}

// The text of the element comes right after its annotations.
func TestWhenTextAfterMetadata(t *testing.T) {
	for _, step := range []string{"text()[1]", "node()[1]"} {
		t.Run(step, func(t *testing.T) {
			ctx := constraintContext(t, "m", fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix m; import ietf-yang-metadata {prefix md;}
 md:annotation n {type string;}
 leaf v {type string;}
 leaf a {type string; when "/m:b = 'ok'";}
 leaf b {type string; when "/m:v/@m:n/following::%s = 'on'";}
}`, step))
			tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(
				`<v xmlns="urn:m" xmlns:m="urn:m" m:n="x">on</v><a xmlns="urn:m">a</a><b xmlns="urn:m">ok</b>`))
			if err != nil {
				t.Fatal(err)
			}
			tree.Close()
		})
	}
}

// Conditions with a position wait for the nodes they select, not for each other.
func TestValidatePositionWhen(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf a {type string; default a; when "count(//m:x[1]) = 2";}
 leaf b {type string; default b; when "count(//m:x[1]) = 2";}
 leaf c {type string; default c; when "count(//m:x/text()[1]) = 2";}
 leaf d {type string; default d; when "count(//self::m:x[1]) = 2";}
 leaf mode {type string;}
 grouping g {leaf x {type string; default x;}}
 container box {when "/m:mode = 'on'"; container in {uses g;} container out {uses g;}}
}`)
	for mode, want := range map[string][]string{"on": {"/m:a", "/m:b", "/m:c", "/m:d"}, "off": nil} {
		tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(fmt.Sprintf(`{"m:mode":%q}`, mode)))
		if err != nil {
			t.Fatal(err)
		}
		checkSelect(t, tree, "/m:a | /m:b | /m:c | /m:d", want)
		tree.Close()
	}
}

// Expected strings follow the rules of XPath 1.0 for numbers and strings.
func TestXPathValues(t *testing.T) {
	for _, tc := range []struct{ expr, want string }{
		{"string(0.25)", "0.25"},
		{"string(-0.05)", "-0.05"},
		{"string(1.5)", "1.5"},
		{"string(0.1 + 0.2)", "0.30000000000000004"},
		{"0.1 + 0.2 = 0.3", "false"},
		{"9007199254740993 = 9007199254740992", "true"},
		{"string(1 div 3)", "0.3333333333333333"},
		{"string(1 div 16777216)", "0.00000005960464477539063"},
		{"string(1 div 1024)", "0.0009765625"},
		{"string(100000000000000000000)", "100000000000000000000"},
		{"string(-3)", "-3"},
		{"string(-0)", "0"},
		{"string(-1 div 0)", "-Infinity"},
		{"number(' 5 ')", "5"},
		{"number('-.5')", "-0.5"},
		{"number('5.')", "5"},
		{"number('')", "NaN"},
		{"number('.')", "NaN"},
		{"number('- 5')", "NaN"},
		{"number('+5')", "NaN"},
		{"number('1e3')", "NaN"},
		{"number('0x10')", "NaN"},
		{"number('inf')", "NaN"},
		{"floor(1.5)", "1"},
		{"floor(-1.5)", "-2"},
		{"floor('x')", "NaN"},
		{"floor(1 div 0)", "Infinity"},
		{"floor(100000000000000000000)", "100000000000000000000"},
		{"ceiling(1.2)", "2"},
		{"ceiling(-1.5)", "-1"},
		{"ceiling('x')", "NaN"},
		{"round(2.5)", "3"},
		{"round(-2.5)", "-2"},
		{"round(-2.6)", "-3"},
		{"round(0.49999999999999994)", "0"},
		{"round(-0.50000000000000001)", "0"},
		{"1 div round(-0.2)", "-Infinity"},
		{"round('x')", "NaN"},
		{"sum(../m:l)", "3"},
		{"count(../m:l[1.5])", "0"},
		{"count(../m:l[1.00000000000000001])", "1"},
		{"count(../m:l[2])", "1"},
		{"count(../m:l[0 div 0])", "0"},
		{"../m:l = true()", "true"},
		{"../m:l = false()", "false"},
		{"../m:none = false()", "true"},
		{"false() = ../m:none", "true"},
		{"../m:none != true()", "true"},
		{"../m:none = true()", "false"},
		{"../m:none < true()", "true"},
		{"../m:l > false()", "true"},
		{"count(../m:n[m:k = 9007199254740993])", "2"},
		{"count(../m:n[9007199254740993 = m:k])", "2"},
		{"count(../m:n[m:k = 3])", "1"},
		{"count(../m:n[m:k = '9007199254740993'])", "1"},
		{"substring('12345', 2, 3)", "234"},
		{"substring('12345', 2)", "2345"},
		{"substring('12345', 1.5, 2.6)", "234"},
		{"substring('12345', 0, 3)", "12"},
		{"substring('12345', 0 div 0, 3)", ""},
		{"substring('12345', 1, 0 div 0)", ""},
		{"substring('12345', -42, 1 div 0)", "12345"},
		{"substring('12345', -1 div 0, 1 div 0)", ""},
		{"substring('12345', -4294967295)", "12345"},
		{"substring('12345', 1, 4294967297)", "12345"},
		{"string-length('žluť')", "4"},
		{"substring('žluť', 2, 3)", "luť"},
		{"translate('žluť', 'žť', 'zt')", "zlut"},
		{"translate('zlut', 'zt', 'žť')", "žluť"},
		{"translate('bar', 'abc', 'AB')", "BAr"},
		{"translate('--aaa--', 'abc-', 'ABC')", "AAA"},
		{"translate('aaa', 'aa', 'xy')", "xxx"},
		{"normalize-space(' a\t b\n')", "a b"},
		{"normalize-space('a\nb')", "a b"},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			ctx := constraintContext(t, "m", fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container p {
  leaf-list l {type string;} list n {key k; leaf k {type uint64;}} leaf none {type boolean;}
  leaf z {type string; must %q;}
 }
}`, "concat("+tc.expr+", '') = '"+tc.want+"'"))
			tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(
				`<p xmlns="urn:m"><l>1</l><l>2</l><n><k>3</k></n><n><k>9007199254740992</k></n><n><k>9007199254740993</k></n><z>z</z></p>`))
			if err != nil {
				t.Fatal(err)
			}
			tree.Close()
		})
	}
}

// The text of a container includes defaults that a condition can still remove.
func TestValidatePendingText(t *testing.T) {
	for _, expr := range []string{
		"contains(/m:p, '2')",
		"contains(string(/m:p), '2')",
		"translate(/m:p, ' \n', '') = '2'",
		"string-length(normalize-space(/m:p)) > 0",
		"sum(/m:p) = 2",
		"substring('abc', /m:p) = 'bc'",
		"substring('abc', 1, /m:p) = 'ab'",
	} {
		t.Run(expr, func(t *testing.T) {
			ctx := constraintContext(t, "m", fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf mode {type string;}
 container p {leaf x {type string; default 2; when "/m:mode = 'on'";}}
 container q {leaf y {type string; default "v"; when %q;}}
}`, expr))
			for mode, want := range map[string][]string{"on": {"/m:q/y"}, "off": nil} {
				tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(fmt.Sprintf(`{"m:mode":%q}`, mode)))
				if err != nil {
					t.Fatal(err)
				}
				checkSelect(t, tree, "/m:q/m:y", want)
				tree.Close()
			}
		})
	}
}

// A comparison needs one pair of nodes. It does not wait for the text of others
// if there is such a pair, or if there cannot be one.
func TestValidatePendingComparison(t *testing.T) {
	for _, expr := range []string{
		"not(/m:p = /m:missing)",
		"not(/m:missing = /m:p)",
		"not(/m:p != /m:missing)",
		"not(/m:p < /m:missing)",
		"(/m:p | /m:fixed) = 'yes'",
		"'yes' = (/m:p | /m:fixed)",
		"(/m:p | /m:fixed) != 'no'",
		"(/m:p | /m:fixed) = /m:fixed",
		"/m:fixed = (/m:p | /m:fixed)",
		"(/m:p | /m:number) > 1",
		// Nothing compares to NaN.
		"not(/m:p = number(/m:missing))",
		"number(/m:missing) != /m:p",
		"not(/m:p > number(/m:missing))",
		"not('text' < /m:p)",
		"not(/m:p > /m:fixed)",
		"not(/m:fixed < /m:p)",
		"not((/m:p | /m:fixed) >= /m:fixed)",
	} {
		t.Run(expr, func(t *testing.T) {
			ctx := constraintContext(t, "m", fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container p {leaf x {type string; when "/m:q/m:y = 'yes'";}}
 container q {leaf y {type string; when %q;}}
 leaf missing {type string;}
 leaf fixed {type string;}
 leaf number {type uint8;}
}`, expr))
			tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(
				`{"m:p":{"x":"yes"},"m:q":{"y":"yes"},"m:fixed":"yes","m:number":2}`))
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Close()
			checkSelect(t, tree, "/m:p/m:x | /m:q/m:y", []string{"/m:p/x", "/m:q/y"})
		})
	}
}

// A comparison with a pending node waits only if the other values, which have
// their final types by then, do not decide it.
func TestCompareWithPendingText(t *testing.T) {
	for _, tc := range []struct {
		expr  string
		waits bool
	}{
		{"not(/m:p > /m:fixed)", true},
		{"not(/m:fixed < /m:p)", true},
		{"not(/m:p > /m:c)", true},
		{"not(/m:p > string(/m:fixed))", true},
		{"not(/m:p > concat(/m:fixed, ''))", true},
		{"not(normalize-space(/m:fixed) < /m:p)", true},
		{"not(/m:p > number(/m:fixed))", true},
		{"not(/m:p > number(/m:copy))", true},
		{"/m:p != number(/m:fixed)", true},
		{"not(/m:p > /m:fixed/text())", true},
		{"not(/m:p > /m:text/@m:either)", true},
		{"not(/m:p > /m:number[. = /m:fixed + 1])", true},
		{"(/m:p | /m:text/@m:path) = '/m:missing'", true},
		{"not(/m:p > /m:number[. = /m:fixed])", false},
		{"not(/m:number[. = /m:fixed] < /m:p)", false},
		{"not(/m:p > /m:number[. = 3])", false},
		{"(/m:p | /m:fixed) = '1'", false},
		{"(/m:p | /m:fixed) = /m:c/m:fixed", false},
		{"not(/m:p > /m:text)", false},
		{"not(/m:p > /m:text/@m:note)", false},
		{"not(/m:p > /m:text/text())", false},
		{"not(/m:p > string(/m:text))", false},
		{"not(/m:p > concat(/m:text, /m:fixed/@m:note))", false},
		{"not(/m:p > /m:ref)", false},
		{"not(/m:p > string(/m:ref))", false},
		{"not(/m:p > /m:path)", false},
		{"not(/m:p > /m:either)", false},
		{"not(/m:p > /m:hidden)", false},
		{"(/m:p | /m:text) = 'abc'", false},
		{"not(/m:p > /m:l[m:k = '7']/m:n)", false},
		{"not(/m:p > /m:changing[m:k = '7']/m:n)", false},
		{"not(/m:p > /m:many[m:k = '87']/m:n)", false},
		{"not(/m:p > /m:keys[m:a = '7'][m:b = /m:fixed]/m:n)", false},
		{"not(/m:p > /m:state/descendant::text())", false},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			ctx := constraintContext(t, "m", fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 import ietf-yang-metadata {prefix md;}
 typedef either {type union {type leafref {path "/m:target";} type uint8;}}
 md:annotation note {type string;}
 md:annotation either {type union {type instance-identifier; type uint8; type string;}}
 md:annotation path {type union {type instance-identifier; type string;}}
 container p {leaf x {type string; when "/m:q/m:y = 'yes'";}}
 container q {leaf y {type string; when %q;}}
 leaf fixed {type either;}
 container c {leaf fixed {type either;}}
 leaf target {type string;}
 leaf-list number {type uint8;}
 leaf text {type string;}
 leaf ref {type leafref {path "/m:text";}}
 leaf path {type instance-identifier;}
 leaf either {type either;}
 container hidden {leaf text {type string;} leaf state {config false; type either;}}
 list l {key k; leaf k {type either;} leaf n {type uint8;}}
 list changing {key k; leaf k {type either;} leaf n {type uint8;}}
 list many {key k; leaf k {type either;} leaf n {type uint8;}}
 list keys {key "a b c"; leaf a {type string;} leaf b {type string;} leaf c {type string;} leaf n {type uint8;}}
 leaf copy {type leafref {path "/m:fixed"; require-instance false;}}
 container state {leaf s {config false; type either;}}
 leaf missing {type string;}
}`, tc.expr))
			var many strings.Builder
			for i := range 100 {
				if i != 87 {
					fmt.Fprintf(&many, `<many xmlns="urn:m"><k>%d</k></many>`, i)
				}
			}
			tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(`<p xmlns="urn:m"><x>2</x></p>
<q xmlns="urn:m"><y>yes</y></q>
<fixed xmlns="urn:m" xmlns:m="urn:m" m:note="abc">+1</fixed>
<c xmlns="urn:m"><fixed>+1</fixed></c>
<target xmlns="urn:m">abc</target>
<number xmlns="urn:m">2</number>
<text xmlns="urn:m" xmlns:m="urn:m" xmlns:n="urn:m" m:note="abc" m:either="+1" m:path="/n:missing">abc</text>
<ref xmlns="urn:m">abc</ref>
<path xmlns="urn:m" xmlns:m="urn:m">/m:text</path>
<either xmlns="urn:m">abc</either>
<hidden xmlns="urn:m"><text>abc</text><state>+1</state></hidden>
<l xmlns="urn:m"><k>abc</k></l><l xmlns="urn:m"><k>8</k></l>
<changing xmlns="urn:m"><k>+7</k></changing>
<keys xmlns="urn:m"><a>3</a><b>1</b><c>X</c><n>1</n></keys>
<copy xmlns="urn:m">+1</copy>
<state xmlns="urn:m"><s>+1</s></state>`+many.String()))
			if err == nil {
				defer tree.Close()
			}
			if tc.waits {
				if err == nil || !strings.Contains(err.Error(), "Unresolved when") {
					t.Errorf("got %v, want an unresolved condition", err)
				}
			} else if err != nil {
				t.Error(err)
			}
		})
	}
}

// A pending node without text does not matter for the text of its parent.
func TestValidatePendingEmptyText(t *testing.T) {
	for _, expr := range []string{
		"normalize-space(/m:p) = '2'", "contains(/m:p, '2')", "/m:empty = ''", "string-length(/m:empty) = 0",
	} {
		t.Run(expr, func(t *testing.T) {
			ctx := constraintContext(t, "m", fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 grouping conditional {
  leaf x {type empty; when "/m:q/m:y = 'yes'";}
  leaf s {type string; when "/m:q/m:y = 'yes'";}
  container c {when "/m:q/m:y = 'yes'"; presence "c"; container d {leaf x {type empty;}}}
 }
 container p {uses conditional; leaf fixed {type string;}}
 container empty {uses conditional;}
 container q {leaf y {type string; when %q;}}
}`, expr))
			const nodes = `"x":[null],"s":"","c":{"d":{"x":[null]}}`
			tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(
				`{"m:p":{`+nodes+`,"fixed":"2"},"m:empty":{`+nodes+`},"m:q":{"y":"yes"}}`))
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Close()
			checkSelect(t, tree, "/m:p/m:x | /m:q/m:y", []string{"/m:p/x", "/m:q/y"})
		})
	}
}

// A node that a condition cannot see does not change the text of its parent.
func TestTextOfHiddenNodes(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container p {presence "p"; leaf state {config false; type string;} anydata any; container c {leaf state {config false; type string;}}}
 container q {leaf x {type string; when "string-length(..) = 0 and string(..) = ''";}}
 leaf y {type string; when "string-length(/m:p) = 0";}
}`)
	for data, want := range map[string][]string{
		`"m:p":{},"m:y":"ok"`:                                {"/m:p", "/m:y"},
		`"m:p":{"state":"up","c":{"state":"up"}},"m:y":"ok"`: {"/m:p", "/m:y"},
		`"m:p":{"any":{}},"m:y":"ok"`:                        {"/m:p", "/m:y"},
		`"m:q":{"x":""}`:                                     {"/m:q/x"},
		`"m:q":{"x":"up"}`:                                   {"/m:q/x"},
	} {
		tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte("{"+data+"}"))
		if err != nil {
			t.Errorf("%s: %v", data, err)
			continue
		}
		checkSelect(t, tree, "/m:p | /m:q/m:x | /m:y", want)
		tree.Close()
	}
}

// A comparison waits if the text of a pending node can decide it.
func TestValidateUndecidedComparison(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf mode {type string;} leaf zero {type string;}
 container p {leaf x {type string; default 2; when "/m:mode = 'on'";}}
 container q {leaf y {type string; default "v"; when "(/m:p | /m:zero) > /m:zero";}}
}`)
	for mode, want := range map[string][]string{"on": {"/m:q/y"}, "off": nil} {
		tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(fmt.Sprintf(`{"m:mode":%q,"m:zero":"0"}`, mode)))
		if err != nil {
			t.Fatal(err)
		}
		checkSelect(t, tree, "/m:q/m:y", want)
		tree.Close()
	}
}

// The context of a condition on a top-level "uses" is the document root.
func TestValidatePendingTextFromRoot(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf mode {type string;}
 container p {leaf x {type string; default yes; when "/m:mode = 'on'";}}
 grouping g {leaf y {type string;}}
 uses g {when "contains(/m:p, 'yes')";}
}`)
	for mode, valid := range map[string]bool{"on": true, "off": false} {
		tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(fmt.Sprintf(`{"m:mode":%q,"m:y":"y"}`, mode)))
		if tree != nil {
			tree.Close()
		}
		if valid != (err == nil) || (err != nil && !strings.Contains(err.Error(), "not satisfied")) {
			t.Errorf("%s: valid: %v, got %v", mode, valid, err)
		}
	}
}

// Validation does not resolve conditions inside anydata, so a condition that
// reads the text or the nodes of anydata has nothing to wait for.
func TestValidateAnydataText(t *testing.T) {
	for _, tc := range []struct{ expr, text, err string }{
		{"contains(/m:any, 'x1')", "x1", ""},
		{"contains(/m:any, 'x1')", "x2", "not satisfied"},
		{"contains(/m:any/m:p, 'x1')", "x1", ""},
		{"contains(/m:any/m:p, 'x1')", "x2", "not satisfied"},
		// Data inside anydata does not belong to the node with the condition.
		{"contains(/m:any, 'y1')", "x1</x></p><y>y1</y><p><x>", ""},
		{"contains(/m:any/m:y, 'y1')", "x1</x></p><y>y1</y><p><x>", ""},
		{"/m:any/m:y = 'y1'", "x1</x></p><y>y1</y><p><x>", ""},
		{"not(/m:any/m:y)", "x1</x></p><y>y1</y><p><x>", "not satisfied"},
		// The conditions of such data are not evaluated.
		{"/m:any/m:p/m:x = 'x1'", "x1", ""},
		{"/m:any/m:p/m:x = 'x1'", "x2", "not satisfied"},
		{"/m:any//m:x = 'x1' and count(//m:x) = 1", "x1", ""},
	} {
		t.Run(tc.expr+" "+tc.text, func(t *testing.T) {
			ctx := constraintContext(t, "m", fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf mode {type string;}
 anydata any;
 container p {leaf x {type string; when "/m:mode = 'on'";}}
 leaf y {type string; when %q;}
}`, tc.expr))
			tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true},
				[]byte(`<any xmlns="urn:m"><p><x>`+tc.text+`</x></p></any><y xmlns="urn:m">y</y>`))
			if tree != nil {
				tree.Close()
			}
			if (tc.err == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tc.err)) {
				t.Errorf("want error %q, got %v", tc.err, err)
			}
		})
	}
}

// The content of anydata is data of its own (RFC 7950 section 7.10), so an absolute path in
// it starts there, also that of an instance-identifier that an outer expression follows.
func TestDerefInAnydata(t *testing.T) {
	const doc = `{"m:z":"out","m:ref":"out","m:ptr":"/m:z","m:u":"/m:z","m:a":{"m:z":"in","m:ref":"in","m:ptr":"/m:z","m:u":"/m:z","m:a":{"m:z":"deep","m:ref":"deep","m:ptr":"/m:z","m:u":"/m:z"}}}`
	const module = `module m {yang-version 1.1; namespace "urn:m"; prefix m;
 leaf z {type string;} leaf ref {type leafref {path "/m:z";}} leaf ptr {type instance-identifier;}
 leaf u {type union {type uint8; type instance-identifier;}} anydata a;
 leaf gate {type string; must "%s";}
}`
	ctx := constraintContext(t, "m", fmt.Sprintf(module, "true()"))
	tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	for _, leaf := range []string{"ref", "ptr", "u"} {
		for in, want := range map[string]string{"": "/m:z", "/m:a": "/m:a/z", "/m:a/a": "/m:a/a/z"} {
			expr := "deref(" + in + "/m:" + leaf + ")"
			set, err := tree.Select(expr)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, node := range set.Iter() {
				path, err := node.Path()
				if err != nil {
					t.Fatal(err)
				}
				got = append(got, path)
			}
			if len(got) != 1 || got[0] != want {
				t.Errorf("%s: got %v, want %s", expr, got, want)
			}
		}
		for value, valid := range map[string]bool{"in": true, "out": false} {
			ctx := constraintContext(t, "m", fmt.Sprintf(module, "deref(/m:a/m:"+leaf+") = '"+value+"' and /m:z = 'out'"))
			tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(strings.TrimSuffix(doc, "}")+`,"m:gate":"go"}`))
			if (err == nil) != valid {
				t.Errorf("%s = %s: got %v, want valid %v", leaf, value, err, valid)
			}
			if err == nil {
				tree.Close()
			}
		}
	}
}

// Validation does not settle the values inside anydata, so the key of an entry there can
// still have the type of a leafref that has no target in the content.
func TestDerefKeyInAnydata(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m;
 leaf z {type enumeration {enum alpha;}} leaf n {type uint8;}
 list row {key k; leaf k {type union {type leafref {path "/m:z";} type leafref {path "/m:n";} type string;}} leaf v {type string;}}
 leaf p {type instance-identifier;} anydata a;
}`)
	for _, tc := range []struct{ outer, inner, want string }{
		{`"m:z":"alpha",`, ``, "/m:a/row[k='alpha']/v"},
		{``, `"m:z":"alpha",`, "/m:a/row[k='alpha']/v"},
		{`"m:z":"alpha",`, `"m:z":"alpha",`, "/m:a/row[k='alpha']/v"},
		{``, ``, "/m:a/row[k='alpha']/v"},
	} {
		doc := `{` + tc.outer + `"m:row":[{"k":"alpha","v":"out"}],"m:a":{` + tc.inner + `"m:row":[{"k":"beta","v":"no"},{"k":"alpha","v":"in"}],"m:p":"/m:row[k='alpha']/v"}}`
		tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		set, err := tree.Select("deref(/m:a/m:p)")
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, node := range set.Iter() {
			path, err := node.Path()
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, path)
		}
		if len(got) != 1 || got[0] != tc.want {
			t.Errorf("%s: got %v, want %s", doc, got, tc.want)
		}
		tree.Close()
	}
}

// The text of a key inside anydata can be another one as soon as its type is known, and a
// key can have no type at all there, as nothing checks its leafref.
func TestDerefKeyWithOtherTextInAnydata(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m;
 leaf n {type string;} leaf u {type union {type leafref {path "/m:n";} type uint8;}}
 list row {key "k j"; leaf k {type union {type leafref {path "/m:n";} type uint8;}} leaf j {type string;} leaf v {type string;}}
 list ref {key k; leaf k {type leafref {path "/m:u";}} leaf v {type string;}}
 leaf-list tag {type leafref {path "/m:u";}}
 leaf p {type instance-identifier;} anydata a;
 leaf gate {type string; must "count(deref(/m:a/m:p)) = 1";}
}`)
	for _, tc := range []struct{ path, want string }{
		{"/m:row[m:k='1'][m:j='x']/m:v", "/m:a/row[k='+1'][j='x']/v"},
		{"/m:ref[m:k='1']/m:v", "/m:a/ref[k='1']/v"},
		{"/m:tag[.='1']", "/m:a/tag[.='1']"},
	} {
		doc := `<u xmlns="urn:m">1</u><row xmlns="urn:m"><k>1</k><j>x</j></row><ref xmlns="urn:m"><k>1</k></ref><tag xmlns="urn:m">1</tag>` +
			`<a xmlns="urn:m" xmlns:m="urn:m"><u>+1</u><row><k>+1</k><j>y</j><v/></row><row><k>+2</k><j>x</j><v/></row><row><k>+1</k><j>x</j><v/></row>` +
			`<ref><k>2</k><v/></ref><ref><k>1</k><v/></ref><tag>2</tag><tag>1</tag><p>` + tc.path + `</p></a><gate xmlns="urn:m">go</gate>`
		tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(doc))
		if err != nil {
			t.Errorf("%s: %v", tc.path, err)
			continue
		}
		set, err := tree.Select("deref(/m:a/m:p)")
		if err != nil {
			t.Fatal(err)
		}
		for _, node := range set.Iter() {
			if path, err := node.Path(); err != nil || path != tc.want {
				t.Errorf("%s: got %s, %v, want %s", tc.path, path, err, tc.want)
			}
		}
		tree.Close()
	}
}

// Two keys inside anydata that have no type there are the same if they have the same text,
// and not if they only begin as the same number.
func TestDerefUnsettledKeyInAnydata(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m;
 leaf n {type int64;} leaf s {type string;}
 leaf-list u {type union {type leafref {path "/m:n";} type string;} ordered-by user;}
 list row {key k; ordered-by user; leaf k {type leafref {path "/m:u";}} leaf v {type string;}}
 list alt {key k; ordered-by user; leaf k {type union {type leafref {path "/m:n";} type leafref {path "/m:s";}}} leaf v {type string;}}
 leaf x {type union {type leafref {path "/m:n";} type string;}}
 list far {key k; ordered-by user; leaf k {type union {type leafref {path "/m:x";} type int64;}} leaf v {type string;}}
 leaf w {type union {type string {pattern "1";} type int64;}}
 list fixed {key k; ordered-by user; leaf k {type union {type leafref {path "/m:w";} type string;}} leaf v {type string;}}
 leaf p {type instance-identifier {require-instance false;}} anydata a;
}`)
	for _, tc := range []struct{ inner, path, want string }{
		{`"m:u":["+1","01"]`, "/m:row[k='01']/v", "2"},
		{`"m:u":["+1","01"]`, "/m:row[k='+1']/v", "1"},
		{`"m:u":["+1","01"]`, "/m:row[k='001']/v", ""},
		{`"m:u":["+1"]`, "/m:row[k='01']/v", "2"},
		{`"m:n":"5"`, "/m:alt[k='01']/v", "2"},
		{`"m:n":"5"`, "/m:alt[k='001']/v", ""},
		{`"m:s":"+1"`, "/m:alt[k='+1']/v", "1"},
		{`"m:s":"+1"`, "/m:alt[k='1']/v", ""},
		{`"m:n":"5","m:x":"01"`, "/m:far[k='01']/v", "2"},
		{`"m:x":"01"`, "/m:far[k='+1']/v", "1"},
		{`"m:x":"01"`, "/m:far[k='001']/v", ""},
		{`"m:w":"1"`, "/m:fixed[k='01']/v", "2"},
		{`"m:w":"1"`, "/m:fixed[k='001']/v", ""},
		{`"m:w":"1"`, "/m:fixed[k='1']/v", ""},
	} {
		const rows = `[{"k":"+1","v":"1"},{"k":"01","v":"2"}]`
		doc := `{"m:a":{` + tc.inner + `,"m:row":` + rows + `,"m:alt":` + rows + `,"m:far":` + rows + `,"m:fixed":` + rows + `,"m:p":"` + tc.path + `"}}`
		tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range []string{"1", "2"} {
			set, err := tree.Select("deref(/m:a/m:p)[. = '" + v + "']")
			if err != nil {
				t.Fatal(err)
			}
			if got := len(set.Iter()) == 1; got != (v == tc.want) {
				t.Errorf("%s: entry %s found: %t, want the entry %q", doc, v, got, tc.want)
			}
		}
		tree.Close()
	}
}

// The same with texts that begin as one identity or path, but are different strings.
func TestDerefUnsettledNameInAnydata(t *testing.T) {
	for _, tc := range []struct{ member, k1, k2 string }{
		{`type leafref {path "/m:n";}`, "a1:red", "a2:red"},
		{`type instance-identifier;`, "/a1:n", "/a2:n"},
		{`type instance-identifier;`, "/m:l[m:id='01']", "/m:l[m:id='+1']"},
	} {
		ctx := constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m;
 identity base; identity red {base base;} leaf n {type identityref {base base;}} list l {key id; leaf id {type uint8;}}
 leaf-list u {type union {`+tc.member+` type string;} ordered-by user;}
 list row {key k; ordered-by user; leaf k {type leafref {path "/m:u";}} leaf v {type string;}}
 leaf p {type instance-identifier {require-instance false;}} anydata a;
}`)
		for _, keys := range [][]string{{tc.k1, tc.k2}, {tc.k2, tc.k1}, {tc.k1}} {
			var rows string
			for _, k := range keys {
				rows += `<u>` + k + `</u><row><k>` + k + `</k><v>` + k + `</v></row>`
			}
			doc := `<a xmlns="urn:m" xmlns:m="urn:m" xmlns:a1="urn:m" xmlns:a2="urn:m">` + rows + `<p>/m:row[m:k="` + tc.k2 + `"]/m:v</p></a>`
			tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(doc))
			if err != nil {
				t.Fatal(err)
			}
			for _, k := range keys {
				set, err := tree.Select(`deref(/m:a/m:p)[. = "` + k + `"]`)
				if err != nil {
					t.Fatal(err)
				}
				if got := len(set.Iter()) == 1; got != (k == tc.k2) {
					t.Errorf("%s: entry %s found: %t", doc, k, got)
				}
			}
			tree.Close()
		}
	}
}

// The same text is another name if its prefix or the default namespace is another one.
func TestDerefKeyWithOtherPrefixInAnydata(t *testing.T) {
	for _, tc := range []struct{ member, key, ns string }{
		{"identityref {base m:base;}", "x:red", "xmlns:x"},
		{"identityref {base m:base;}", "red", "xmlns"},
		{"instance-identifier;", "/x:n", "xmlns:x"},
		{"instance-identifier;", "/x:num[x:k='1']", "xmlns:x"},
	} {
		ctx := constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m;
 identity base; identity red {base base;} leaf n {type string;} list num {key k; leaf k {type uint8;}} leaf s {type string;}
 list row {key k; ordered-by user; leaf k {type union {type leafref {path "/m:s";} type `+tc.member+`}} leaf v {type string;}}
 anydata a;
}`, "o", `module o {yang-version 1.1; namespace "urn:o"; prefix o; import m {prefix m;}
 identity red {base m:base;} leaf n {type string;} list num {key k; leaf k {type uint8;}}
 leaf p {type instance-identifier {require-instance false;}}
}`)
		for _, uris := range [][3]string{{"urn:m", "urn:o", "urn:o"}, {"urn:o", "urn:m", "urn:o"}, {"urn:m", "urn:o", "urn:m"}, {"urn:m", "urn:m", "urn:o"}} {
			const content = `<m:n>a</m:n><o:n>b</o:n><m:num><m:k>1</m:k></m:num><o:num><o:k>1</o:k></o:num>`
			doc := `<m:a xmlns:m="urn:m" xmlns:o="urn:o">` + content
			want := ""
			for i, uri := range uris[:2] {
				doc += `<m:row ` + tc.ns + `="` + uri + `"><m:k>` + tc.key + `</m:k><m:v>` + strconv.Itoa(i) + `</m:v></m:row>`
				if uri == uris[2] {
					want = strconv.Itoa(i)
				}
			}
			doc += `<o:p ` + tc.ns + `="` + uris[2] + `">/m:row[m:k="` + tc.key + `"]/m:v</o:p></m:a>`
			tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(doc))
			if err != nil {
				t.Fatal(err)
			}
			for _, v := range []string{"0", "1"} {
				set, err := tree.Select("deref(/m:a/o:p)[. = '" + v + "']")
				if err != nil {
					t.Fatal(err)
				}
				if got := len(set.Iter()) == 1; got != (v == want) {
					t.Errorf("%s: entry %s found: %t, want the entry %q", doc, v, got, want)
				}
			}
			tree.Close()
		}
	}
}

// The same text is another value if its type in JSON is another one, or if a leafref of the key
// leads to another node.
func TestDerefKeyWithOtherTypeInAnydata(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m;
 leaf b {type boolean;} leaf n {type int64;}
 list flag {key k; ordered-by user; leaf k {type union {type leafref {path "/m:b";} type string;}} leaf v {type string;}}
 list ref {key id; leaf id {type string;} leaf s {type string;}}
 list row {key k; ordered-by user;
  leaf k {type union {type leafref {path "/m:ref[m:id = current()/../m:o]/m:s";} type int64;}}
  leaf o {type union {type leafref {path "/m:n";} type string;}} leaf v {type string;}}
 leaf p {type instance-identifier {require-instance false;}} anydata a;
}`)
	const (
		flags = `"m:b":true,"m:flag":[{"k":"true","v":"1"},{"k":true,"v":"2"}],`
		text  = `"m:b":true,"m:flag":[{"k":"true","v":"1"}],`
		other = `"m:flag":[{"k":"x","v":"1"},{"k":"true","v":"2"}],`
		row   = `"m:ref":[{"id":"01","s":"01"}],"m:row":[{"k":"01","o":"01","v":"1"}],`
	)
	for _, tc := range []struct{ content, path, want string }{
		{flags, "/m:flag[k='true']/v", "2"},
		{text, "/m:flag[k='true']/v", ""},
		{other, "/m:flag[k='true']/v", "2"},
		{row, "/m:row[k='01']/v", "1"},
		{row, "/m:row[k='1']/v", ""},
	} {
		doc := `{"m:a":{` + tc.content + `"m:p":"` + tc.path + `"}}`
		tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range []string{"1", "2"} {
			set, err := tree.Select("deref(/m:a/m:p)[. = '" + v + "']")
			if err != nil {
				t.Fatal(err)
			}
			if got := len(set.Iter()) == 1; got != (v == tc.want) {
				t.Errorf("%s: entry %s found: %t, want the entry %q", doc, v, got, tc.want)
			}
		}
		tree.Close()
	}
}

// The same with paths as keys, which are valid, but have such a string as a key themselves.
// If it can be a name, the path does not tell how it was written, so no entry is found.
func TestDerefPathAsKeyInAnydata(t *testing.T) {
	for _, typ := range []string{"instance-identifier;", "instance-identifier {require-instance false;}",
		"union {type instance-identifier {require-instance false;} type string;}"} {
		ctx := constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m;
 identity base; identity red {base base;} leaf n {type identityref {base base;}} leaf u {type uint8;}
 list name {key k; ordered-by user; leaf k {type union {type leafref {path "/m:n";} type string;}}}
 list fixed {key k; ordered-by user; leaf k {type union {type identityref {base base;} type string;}}}
 list late {key k; ordered-by user; leaf k {type union {type string {pattern "m:red";} type identityref {base base;} type string;}}}
 list num {key k; ordered-by user; leaf k {type union {type leafref {path "/m:u";} type string;}}}
 list plain {key k; ordered-by user; leaf k {type identityref {base base;}}}
 list ix {key i; ordered-by user; leaf i {type `+typ+`} leaf v {type string;}}
 leaf p {type instance-identifier {require-instance false;}} anydata a;
}`)
		for _, tc := range []struct{ list, k1, k2, key, want string }{
			{"name", "a1:red", "m:red", "a1:red", ""},
			{"name", "a1:red", "m:red", "m:red", ""},
			{"name", "a1:red", "m:red", "a2:red", ""},
			{"name", "a1:red", "", "m:red", ""},
			{"fixed", "a1:red", "x:red", "x:red", ""},
			{"fixed", "a1:red", "", "m:red", ""},
			{"late", "m:red", "a1:red", "a1:red", ""},
			{"late", "m:red", "", "a1:red", ""},
			{"num", "01", "+1", "01", "1"},
			{"num", "01", "+1", "+1", "2"},
			{"num", "01", "+1", "001", ""},
			{"num", "01", "", "+1", ""},
			{"num", "blue", "red", "red", "2"},
			{"plain", "a1:red", "", "m:red", "1"},
		} {
			doc := `<a xmlns="urn:m" xmlns:m="urn:m" xmlns:a1="urn:m" xmlns:a2="urn:m">`
			for i, k := range []string{tc.k1, tc.k2} {
				if k != "" {
					doc += fmt.Sprintf(`<%[1]s><k>%[2]s</k></%[1]s><ix><i>/m:%[1]s[m:k='%[2]s']</i><v>%[3]d</v></ix>`, tc.list, k, i+1)
				}
			}
			doc += fmt.Sprintf(`<p>/m:ix[m:i="/m:%s[m:k='%s']"]/m:v</p></a>`, tc.list, tc.key)
			tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(doc))
			if err != nil {
				t.Fatal(err)
			}
			for _, v := range []string{"1", "2"} {
				set, err := tree.Select("deref(/m:a/m:p)[. = '" + v + "']")
				if err != nil {
					t.Fatal(err)
				}
				if got := len(set.Iter()) == 1; got != (v == tc.want) {
					t.Errorf("%s %s: entry %s found: %t, want the entry %q", typ, doc, v, got, tc.want)
				}
			}
			tree.Close()
		}
	}
}

// To know the key of an entry, the entry that this key leads to has to be found, which can be
// the same one. No entry is found by such a path, because it has a key that could be a path.
func TestDerefKeysInCircleInAnydata(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m;
 leaf n {type uint8;}
 list row {key k; ordered-by user; leaf k {type union {type leafref {path "/m:n";} type instance-identifier; type string;}} leaf v {type string;}}
 leaf p {type instance-identifier {require-instance false;}} anydata a;
}`)
	const doc = `<a xmlns="urn:m" xmlns:m="urn:m"><row><k>/m:row[m:k='1']</k><v>1</v></row><row><k>/m:row[m:k='x']</k><v>2</v></row><row><k>x</k><v>3</v></row>` +
		`<p>/m:row[m:k="%s"]/m:v</p></a>`
	for key, want := range map[string]string{"x": "3", "y": "", "/m:row[m:k='2']": "", "/m:row[m:k='y']": "", "/m:row[m:k='x']": ""} {
		tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, fmt.Appendf(nil, doc, key))
		if err != nil {
			t.Fatal(err)
		}
		set, err := tree.Select("deref(/m:a/m:p)")
		if err != nil {
			t.Fatal(err)
		}
		if got := len(set.Iter()); got > 1 || got == 1 && want == "" {
			t.Errorf("%s: got %d nodes, want the entry %q", key, got, want)
		}
		if set, err = tree.Select("deref(/m:a/m:p)[. = '" + want + "']"); err != nil || want != "" && len(set.Iter()) != 1 {
			t.Errorf("%s: entry %s not found, %v", key, want, err)
		}
		tree.Close()
	}
}

// A key keeps its type if that is a member of a union in a union, also outside of anydata.
func TestDerefKeyWithInnerUnion(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m;
 leaf source {type union {type string {pattern "1";} type int64;}}
 typedef key {type union {type leafref {path "/m:source"; require-instance false;} type boolean;}}
 list row {key k; ordered-by user; leaf k {type key;} leaf v {type string;}} leaf-list tag {type key; ordered-by user;}
 leaf p {type instance-identifier {require-instance false;}} leaf q {type instance-identifier {require-instance false;}} anydata a;
}`)
	for _, tc := range []struct{ keys, key, want string }{
		{"1", "+1", ""}, {"1", "1", "1"}, {"+1", "1", ""}, {"+1", "+1", "1"}, {"+1", "01", "1"}, {"1 +1", "01", "2"}, {"+1 1", "1", "2"},
	} {
		content := ""
		for i, k := range strings.Fields(tc.keys) {
			content += fmt.Sprintf(`<row xmlns="urn:m"><k>%[1]s</k><v>%[2]d</v></row><tag xmlns="urn:m">%[1]s</tag>`, k, i+1)
		}
		content += fmt.Sprintf(`<p xmlns="urn:m" xmlns:m="urn:m">/m:row[m:k='%[1]s']/m:v</p><q xmlns="urn:m" xmlns:m="urn:m">/m:tag[.='%[1]s']</q>`, tc.key)
		for root, doc := range map[string]string{"": content, "/m:a": `<a xmlns="urn:m">` + content + `</a>`} {
			tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(doc))
			if err != nil {
				t.Fatal(err)
			}
			for _, v := range []string{"1", "2"} {
				for _, expr := range []string{"deref(" + root + "/m:p)[. = '" + v + "']", root + "/m:tag[" + v + "][count(. | deref(" + root + "/m:q)) = 1][deref(" + root + "/m:q)]"} {
					set, err := tree.Select(expr)
					if err != nil {
						t.Fatal(err)
					}
					if got := len(set.Iter()) == 1; got != (v == tc.want) {
						t.Errorf("%s in %s: found %t, want the entry %q", expr, doc, got, tc.want)
					}
				}
			}
			tree.Close()
		}
	}
}

// A selected node in anydata can be read, even if deref() does not find its entry.
func TestReadUnsettledKeyInAnydata(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m;
 identity base; identity red {base base;} leaf b {type boolean;}
 list flag {key k; ordered-by user; leaf k {type union {type leafref {path "/m:b";} type string;}} leaf v {type string;}}
 list name {key k; ordered-by user; leaf k {type union {type identityref {base base;} type string;}}}
 list ix {key i; ordered-by user; leaf i {type instance-identifier {require-instance false;}} leaf v {type string;}} anydata a;
}`)
	const doc = `{"m:a":{"m:b":true,"m:flag":[{"k":true,"v":"flag"}],"m:name":[{"k":"red"}],"m:ix":[{"i":"/m:name[k='red']","v":"ix"}]}}`
	tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	for _, list := range []string{"flag", "ix"} {
		set, err := tree.Select("/m:a/m:" + list + "/m:v")
		if err != nil {
			t.Fatal(err)
		}
		nodes := set.Iter()
		if len(nodes) != 1 {
			t.Fatalf("%s: got %d nodes", list, len(nodes))
		}
		if got, _, err := nodes[0].ValueStr(); err != nil || got != list {
			t.Errorf("%s: got %q, %v", list, got, err)
		}
	}
}

// The content of anyxml belongs to the data around it.
func TestDerefInAnyxml(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m;
 leaf z {type string;} leaf p {type instance-identifier;} anyxml x; anydata a;
}`)
	const doc = `{"m:z":"out","m:x":{"m:z":"no","m:p":"/m:z"},"m:a":{"m:z":"in","m:x":{"m:z":"no","m:p":"/m:z"}}}`
	tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	for expr, want := range map[string]string{"deref(/m:x/m:p)": "/m:z", "deref(/m:a/m:x/m:p)": "/m:a/z"} {
		set, err := tree.Select(expr)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, node := range set.Iter() {
			path, err := node.Path()
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, path)
		}
		if len(got) != 1 || got[0] != want {
			t.Errorf("%s: got %v, want %s", expr, got, want)
		}
	}
}

// A node-set argument can hold the document root, an annotation, a text node,
// or anydata without content. Some of them have no schema node or no value.
func TestConstraintOnNodeKinds(t *testing.T) {
	const at = "../m:v/m:x/@m:"
	for _, tc := range []struct {
		expr  string
		valid bool
	}{
		{"string(../m:empty) = ''", true},
		{"string-length(../m:bare) < 20 and contains(../m:any, 'x2')", true},
		{"contains(../m:any, 'x2')", true},
		{"contains(../m:any, 'x4')", false},
		{"contains(../m:bare, 'x2')", false},
		{"contains(.., 'x1')", true},
		{"../m:v/m:x/text() = 'x1'", true},
		{"count(../m:v/m:x/text()/..) = 1", true},
		{"preceding::m:w = 'w1'", true},
		{"deref(/)", false},
		{"deref(../m:v)", false},
		{"deref(../m:any)", false},
		{"deref(" + at + "at) = 'x3'", true},
		{"enum-value(/) = 1", false},
		{"enum-value(" + at + "num) = 7", false},
		{"bit-is-set(/, 'a')", false},
		{"bit-is-set(" + at + "num, 'a')", false},
		{"sum(/) = 1", false},
		{"count(../m:v/m:x/@*) = 5", true},
		{"count(//@*) = 5", true},
		{"count(//@m:note) = 1", true},
		{"count((../m:v | ../m:v/m:x)/@*) = 5", true},
		{"count((../m:v/m:x | ../m:z)/@*) = 5", true},
		{"(../m:v/m:x/@*)[2] = 7", true},
		{"string(((../m:v/m:x | ../m:z)/@*)[2]) = '7'", true},
		{"local-name(((../m:v/m:x | ../m:z)/@*)[last()]) = 'either'", true},
		{"count((../m:v/m:x | ../m:z)/@* | ../m:z) = 6", true},
		{"count(//@* | //m:x) = 9", true},
		{at + "num = 7", true},
		{at + "num = '7'", true},
		{at + "num = '8'", false},
		{at + "id = 'm:one'", true},
		{at + "at = '/m:q/m:x'", true},
		{at + "either = '8'", true},
		{at + "either = " + at + "num", false},
		{at + "num/m:x", false},
		{at + "num//m:x", false},
		// Loading warns that nothing matches, and names the parent.
		{"../m:v//ancestor::m:none", false},
		{"count((" + at + "num | ..)/m:v) = 1", true},
	} {
		for _, stmt := range []string{"must", "when"} {
			t.Run(stmt+" "+tc.expr, func(t *testing.T) { checkConstraint(t, stmt, tc.expr, tc.valid) })
		}
	}
}

func checkConstraint(t *testing.T, stmt, expr string, valid bool) {
	t.Helper()
	ctx := constraintContext(t, "m", fmt.Sprintf(xpathModel, stmt, expr))
	parsed, parseErr := ctx.ParseWithValidation(b.FormatXML, b.ParseMode{Strict: true}, b.ValidateMode{}, []byte(xpathDoc))
	if parsed != nil {
		parsed.Close()
	}
	tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true, ParseOnly: true}, []byte(xpathDoc))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	code := b.ValidationMust
	if stmt == "when" {
		code = b.ValidationWhen
	}
	for op, err := range map[string]error{"parse": parseErr, "validate": tree.Validate(b.ValidateMode{})} {
		if valid {
			if err != nil {
				t.Errorf("%s: %v", op, err)
			}
			continue
		}
		var ve *b.ValidationErrors
		if !errors.As(err, &ve) {
			t.Errorf("%s: want a failed %s, got %v", op, stmt, err)
		} else if d, ok := ve.Primary(); !ok || d.ValidationCode != code {
			t.Errorf("%s: wrong error: %+v", op, ve.Diagnostics())
		}
	}
}

// Values of annotations follow the same rules as values of leaves. The YANG
// prefix, the XML prefix and the module name are all different here, and
// another module has the name of this one as its prefix.
func TestConstraintOnTypedAnnotation(t *testing.T) {
	const (
		other = `module other {yang-version 1.1; namespace "urn:other"; prefix o; identity red;}`
		model = `module model {
 yang-version 1.1; namespace "urn:model"; prefix t;
 import ietf-yang-metadata {prefix md;}
 import other {prefix model;}
 typedef flags {type bits {bit active; bit up; bit down;}}
 typedef severity {type enumeration {enum major {value 7;}}}
 identity base; identity red {base base;}
 md:annotation id {type identityref {base base;}}
 md:annotation link {type instance-identifier {require-instance false;}}
 md:annotation s {type severity;}
 md:annotation e {type union {type uint8; type severity;}}
 md:annotation f {type flags;}
 md:annotation u {type union {type uint8; type flags;}}
 md:annotation n {type uint8;}
 md:annotation note {type string;}
 md:annotation either {type union {type identityref {base base;} type string;}}
 container p {
  leaf a {type string;}
  leaf mixed {type string;}
  leaf none {type string;}
  leaf state {type string;}
  leaf hidden {type string;}
  container b {list row {key k; leaf k {type string;}}}
  leaf id {type identityref {base base;}}
  leaf level {type severity;}
  leaf levels {type union {type uint8; type severity;}}
  leaf same {type leafref {path "../level";}}
  leaf nested {type union {type uint8; type leafref {path "../levels";}}}
  leaf manybits {type union {type uint8; type flags;}}
  leaf nestedbits {type union {type uint8; type leafref {path "../manybits";}}}
  leaf idstr {type union {type identityref {base base;} type string;}}
  leaf lower {type string {pattern '[a-z]*';}}
  leaf bits {type flags;}
  leaf gone {type string;}
  leaf st {config false; type string;}
  container v {%s leaf x {type string;}}
  leaf z {type string; %s}
 }
}`
		doc = `<p xmlns="urn:model" xmlns:x="urn:model">` +
			`<a x:id="x:red" x:link="/x:p/x:id" x:s="major" x:e="major" x:f="up active" x:u="active" x:note="7">1</a>` +
			`<mixed x:id="x:red" x:n="8" x:note="007">2</mixed><none x:link="/x:p/x:gone">3</none>` +
			`<state x:link="/x:p/x:st">4</state><hidden x:link="/x:p/x:v/x:x">5</hidden>` +
			`<b><row><k>7</k></row></b><id>x:red</id><level>major</level><levels>major</levels><same>major</same><nested>major</nested><manybits>up</manybits><nestedbits>up</nestedbits><idstr x:either="x:red">x:red</idstr><lower/><bits/><st>st</st><v><x>x</x></v><z>z</z></p>`
	)
	check := func(t *testing.T, onV, onZ string) {
		t.Helper()
		ctx := constraintContext(t, "other", other, "model", fmt.Sprintf(model, onV, onZ))
		tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		tree.Close()
	}
	for _, expr := range []string{
		"../a/@t:id = 't:red'",
		"'t:red' = ../a/@t:id",
		"not(../a/@t:id = 't:base')",
		"../a/@t:id = string(../id) and ../id = string(../a/@t:id)",
		"../a/@t:id = ../id",
		// Another member of the union accepts the text.
		"../idstr = 't:red' and ../idstr/@t:either = 't:red'",
		// Text that the type does not allow is not an empty value.
		"not(../lower = 'model:red') and ../lower = ''",
		"not(../bits = 'model:red') and ../bits = ''",
		"derived-from(../a/@t:id, 't:base')",
		"../a/@t:link = '/t:p/t:id'",
		"deref(../a/@t:link) = ../id",
		"count(deref(../a/@t:link)) = 1",
		"count(deref(../none/@t:link)) = 0",
		"not(../st) and not(deref(../state/@t:link))",
		"deref(../hidden/@t:link) = 'x'",
		"enum-value(../a/@t:s) = 7",
		"enum-value(../a/@t:e) = 7",
		"enum-value(../level) = 7",
		"enum-value(../levels) = 7",
		"enum-value(../same) = 7",
		"enum-value(../nested) = 7 and bit-is-set(../nestedbits, 'up') and not(bit-is-set(../nestedbits, 'down'))",
		"bit-is-set(../manybits, 'up') and not(bit-is-set(../manybits/text(), 'up'))",
		"not(enum-value(../z) = 7) and not(enum-value(../level/text()) = 7)",
		"bit-is-set(../a/@t:f, 'active')",
		"not(bit-is-set(../a/@t:f, 'down'))",
		"bit-is-set(../a/@t:u, 'active')",
		"../a/@t:f = 'up active'",
		"count((../a/@t:note | ../b)/row[k = '7']) = 1",
		// Converting the text for one annotation must not change it for the next.
		"../mixed/@* = '007'",
		"'007' = ../mixed/@*",
		"not(../mixed/@* = '7')",
	} {
		t.Run(expr, func(t *testing.T) { check(t, "", fmt.Sprintf("must %q;", expr)) })
	}
	// A condition does not see the nodes it controls, not even by reference.
	t.Run("when", func(t *testing.T) { check(t, `when "not(deref(../t:hidden/@t:link))";`, "") })
}

// The text of a node is compared as it is, also with a node of another type.
// Only text in the expression is converted to the type of the node.
func TestMustCompareNodes(t *testing.T) {
	for _, expr := range []string{
		"not(../decimal = ../number) and not(../number = ../decimal)",
		"not(../string = ../number) and not(../number = ../string)",
		"../number = ../same and ../same = ../number",
		"not(../string = ../same) and not(../@m:n = ../string) and not(../string = ../@m:n)",
		"../number = ../@m:n and ../@m:n = ../number",
		"../number = '01' and '01' = ../number and ../decimal = '1' and '1' = ../decimal",
		"../id = ../prefixed and ../prefixed = ../id and ../id = 'm:red'",
		"not(../id = ../name) and not(../name = ../id)",
		"not(../number = string(../string)) and not(string(../string) = ../number) and ../id = string(../id)",
		// A search for a list key gives the same result.
		"not(../l[k = current()/../string]) and not(../l[current()/../string = k]) and ../l[k = '01']",
		"not(../l[k = string(current()/../string)]) and ../l[k = string(current()/../same)]",
		"not(../names[k = current()/../state]) and not(../names[k = current()/../absent]) and ../names[k = '']",
	} {
		t.Run(expr, func(t *testing.T) {
			ctx := constraintContext(t, "model", fmt.Sprintf(`module model {
 yang-version 1.1; namespace "urn:model"; prefix m;
 import ietf-yang-metadata {prefix md;}
 md:annotation n {type uint8;}
 identity base; identity red {base base;}
 container p {
  leaf decimal {type decimal64 {fraction-digits 2;}}
  leaf number {type uint8;}
  leaf same {type union {type uint8; type string;}}
  leaf string {type string;}
  leaf id {type identityref {base base;}}
  leaf name {type string;}
  leaf prefixed {type string;}
  leaf state {config false; type string;}
  leaf absent {type string;}
  list l {key k; leaf k {type uint8;}}
  list names {key k; leaf k {type string;}}
  leaf z {type string; must %q;}
 }
}`, expr))
			tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(`<p xmlns="urn:model" xmlns:m="urn:model" m:n="1">`+
				`<decimal>1.0</decimal><number>1</number><same>1</same><string>01</string>`+
				`<id>red</id><name>model:red</name><prefixed>m:red</prefixed><state>1</state>`+
				`<l><k>1</k></l><names><k/></names><z>z</z></p>`))
			if err != nil {
				t.Fatal(err)
			}
			tree.Close()
		})
	}
}

// The name of a module in the value of a node can be the prefix of another one.
func TestMustCompareIdentityText(t *testing.T) {
	ctx := constraintContext(t, "other", `module other {
 yang-version 1.1; namespace "urn:other"; prefix o; identity base; identity red {base base;}
 leaf id {type identityref {base base;}}
}`, "model", `module model {
 yang-version 1.1; namespace "urn:model"; prefix t; import other {prefix model;}
 identity red {base model:base;}
 leaf id {type identityref {base model:base;}}
 leaf z {type string; must "/model:id and ../id = string(../id) and string(../id) = ../id and ../id = 't:red'";}
}`)
	tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true},
		[]byte(`{"model:id":"model:red","other:id":"other:red","model:z":"z"}`))
	if err != nil {
		t.Fatal(err)
	}
	tree.Close()
}

// A reference in a union is only one of the types that the value can have, and
// it leads to an empty set if its target does not exist.
func TestMustDeref(t *testing.T) {
	for _, expr := range []string{
		"deref(../ref)[1]/../k = 1 and count(deref(../ref)) = 2",
		"count(deref(../ref/text())) = 0",
		"count(deref(../gone)) = 0",
		"deref(../inst) = 'x'",
		"count(deref(../absent)) = 0",
		"count(deref(../state)) = 0",
		"count(deref(../plain)) = 0",
		"count(deref(../enum)) = 0",
		"count(deref(../string)) = 0",
		"count(deref(../decimal)) = 0",
		"count(deref(../flags)) = 0",
		"count(deref(../number)) = 0",
		"deref(../later)/../k = 2",
		"count(deref(../first)) = 0",
		"deref(../either) = 'x'",
		// Only the member of the union that has the value counts.
		"local-name(deref(../both)) = 'inst'",
		"count(deref(../missing)) = 0",
		"count(deref(../byst)) = 0",
		"deref(../second) = 'x' and local-name(deref(../second)) = 'plain'",
		"local-name(deref(../third)) = 'second'",
	} {
		t.Run(expr, func(t *testing.T) {
			ctx := constraintContext(t, "m", fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 typedef name {type string;}
 typedef inst {type instance-identifier {require-instance false;}}
 typedef ref {type leafref {path "/m:p/m:l/m:v"; require-instance false;}}
 container p {
  leaf plain {type name;}
  leaf st {config false; type string;}
  leaf ref {type ref;}
  leaf gone {type ref;}
  leaf inst {type inst;}
  leaf absent {type inst;}
  leaf state {type inst;}
  leaf enum {type union {type inst; type enumeration {enum a;}}}
  leaf string {type union {type inst; type string;}}
  leaf decimal {type union {type inst; type decimal64 {fraction-digits 2;}}}
  leaf flags {type union {type inst; type bits {bit a;}}}
  leaf number {type union {type inst; type uint8;}}
  leaf later {type union {type uint8; type ref;}}
  leaf first {type union {type string; type ref;}}
  leaf either {type union {type leafref {path "/m:p/m:l/m:v";} type inst;}}
  leaf both {type union {type uint8; type leafref {path "/m:p/m:inst";}}}
  leaf second {type union {type leafref {path "/m:p/m:st2";} type leafref {path "/m:p/m:plain";}}}
  leaf third {type leafref {path "/m:p/m:second";}}
  leaf st2 {type string;}
  leaf none {type name;}
  leaf missing {type union {type leafref {path "/m:p/m:none"; require-instance false;} type leafref {path "/m:p/m:plain";}}}
  leaf byst {type leafref {path "../l[k = current()/../index]/v"; require-instance false;}}
  leaf index {config false; type uint8;}
  list l {key k; leaf k {type uint8;} leaf v {type string;}}
  leaf z {type string; must %q;}
 }
}`, expr))
			tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(`{"m:p":{
 "both":"/m:p/plain","missing":"x","byst":"a","index":1,"second":"x","third":"x","st2":"y",
 "plain":"x","st":"x","ref":"a","gone":"none","inst":"/m:p/plain","absent":"/m:p/l[k='9']","state":"/m:p/st",
 "enum":"a","string":"a","decimal":"1.5","flags":"a","number":4,"later":"c","first":"a","either":"/m:p/plain",
 "l":[{"k":1,"v":"a"},{"k":2,"v":"c"},{"k":3,"v":"a"}],"z":"z"}}`))
			if err != nil {
				t.Fatal(err)
			}
			tree.Close()
		})
	}
}

// The path of a leafref sees the same nodes as the condition that follows it.
func TestWhenDeref(t *testing.T) {
	for _, tc := range []struct {
		when  string
		valid bool
	}{
		{"not(deref(../m:ref))", true},
		{"deref(../m:ref) = 'v'", false},
		{"deref(../m:other) = 'v'", true},
	} {
		t.Run(tc.when, func(t *testing.T) {
			ctx := constraintContext(t, "m", fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container p {
  container c {when %q; leaf k {type string;}}
  list l {key k; leaf k {type string;} leaf v {type string;}}
  leaf ref {type leafref {path "../l[k = current()/../c/k]/v"; require-instance false;}}
  leaf other {type leafref {path "../l[k = current()/../ref]/v"; require-instance false;}}
 }
}`, tc.when))
			tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(
				`{"m:p":{"c":{"k":"a"},"l":[{"k":"a","v":"v"},{"k":"v","v":"v"}],"ref":"v","other":"v"}}`))
			if tree != nil {
				tree.Close()
			}
			if tc.valid != (err == nil) {
				t.Fatalf("valid = %v, want %v: %v", err == nil, tc.valid, err)
			}
		})
	}
}

// While conditions are evaluated, the stored type of a union value is a guess.
func TestWhenDerefUnion(t *testing.T) {
	for _, tc := range []struct{ name, when, members, data string }{
		{"later member", "deref(../m:ref) = 'x'", "type leafref {path '../a';} type leafref {path '../b';}", `"a":"y","b":"x","ref":"x"`},
		{"leading zero", "deref(../m:ref) = '01'", "type leafref {path '../n';} type leafref {path '../b';}", `"n":2,"b":"01","ref":"01"`},
		{"no member", "not(deref(../m:ref))", "type leafref {path '../n';} type string;", `"n":2,"ref":"1"`},
		// The value cannot refer to the leaf that waits for this condition.
		{"unrelated", "not(deref(../m:ref))", "type leafref {path '../pending';} type string;", `"pending":12,"ref":"text"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := constraintContext(t, "m", fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container p {
  leaf gate {when %q; type string;}
  leaf a {type string;}
  leaf b {type string;}
  leaf n {type uint8;}
  leaf pending {when "../gate = 'go'"; type uint8;}
  leaf ref {type union {%s}}
 }
}`, tc.when, tc.members))
			xml := "<p xmlns='urn:m'><gate>go</gate>"
			for _, pair := range strings.Split(tc.data, ",") {
				name, value, _ := strings.Cut(strings.ReplaceAll(pair, `"`, ""), ":")
				xml += "<" + name + ">" + value + "</" + name + ">"
			}
			tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(xml+"</p>"))
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Close()
			if tc.name == "leading zero" {
				return // LYB has the value 1 of the first type, with or without a condition
			}
			lyb, err := tree.Serialize(b.FormatLYB, b.SerializeFlags{})
			if err != nil {
				t.Fatal(err)
			}
			again, err := ctx.Parse(b.FormatLYB, b.ParseMode{Strict: true}, lyb)
			if err != nil {
				t.Fatalf("LYB: %v", err)
			}
			defer again.Close()
			checkSelect(t, again, "/m:p/m:gate", []string{"/m:p/gate"})
		})
	}
}

// JSON decides the type of a union value by its quotes, and LYB has the number
// of that type. A reference with the text of a hidden node has no target.
func TestDerefUnionMember(t *testing.T) {
	for _, tc := range []struct{ name, when, types, data string }{
		{"quoted", "local-name(deref(../m:ref)) = 'b'", "type leafref {path '../n';} type leafref {path '../b';}", `"n":1,"b":"1","ref":"1"`},
		{"hidden target", "local-name(deref(../m:ref)) = 'b'",
			"type instance-identifier; type leafref {path '../b';}", `"b":"/m:p/gate/kid","ref":"/m:p/gate/kid"`},
		{"hidden state", "local-name(deref(../m:ref)) = 'b'",
			"type instance-identifier; type leafref {path '../b';}", `"st":"s","b":"/m:p/st","ref":"/m:p/st"`},
		{"enum", "enum-value(../m:ref) = 7", "type leafref {path '../b';} type leafref {path '../level';}", `"b":"x","level":"major","ref":"major"`},
		{"bits", "bit-is-set(../m:ref, 'up')", "type leafref {path '../b';} type leafref {path '../flags';}", `"b":"x","flags":"up","ref":"up"`},
		{"enum by two references", "enum-value(../m:far) = 7", "type leafref {path '../b';} type leafref {path '../level';}",
			`"b":"x","level":"major","ref":"major","far":"major"`},
		// The value does not depend on the target, which waits for the gate.
		{"bits by optional reference", "bit-is-set(../m:ref, 'up')", "type leafref {path '../pending'; require-instance false;} type string;",
			`"pending":"up","ref":"up"`},
		{"optional instance", "not(bit-is-set(../m:ref, 'up'))", "type instance-identifier {require-instance false;} type bits {bit up;}",
			`"pending":"up","ref":"/m:p/pending"`},
		{"bits of a union by optional reference", "bit-is-set(../m:ref, 'up')",
			"type leafref {path '../either'; require-instance false;} type string;", `"either":"up","ref":"up"`},
		{"bits before an instance by optional reference", "bit-is-set(../m:ref, 'up')",
			"type leafref {path '../first'; require-instance false;} type string;", `"first":"up","ref":"up"`},
	} {
		for _, stmt := range []string{"when", "must"} {
			t.Run(tc.name+" "+stmt, func(t *testing.T) {
				if stmt == "must" && tc.name == "hidden target" {
					// a must can see the content of its own node
					tc.when = "local-name(deref(../m:ref)) = 'kid'"
				}
				ctx := constraintContext(t, "m", fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 typedef level {type union {type uint8; type enumeration {enum major {value 7;}}}}
 container p {
  container gate {presence "p"; %s %q; leaf kid {type string;}}
  leaf n {type uint8;}
  leaf b {type string;}
  leaf st {config false; type string;}
  leaf level {type level;}
  leaf flags {type union {type uint8; type bits {bit up;}}}
  leaf ref {type union {%s}}
  leaf far {type union {type uint8; type leafref {path '../ref';}}}
  leaf pending {when "../gate"; type bits {bit up;}}
  leaf either {when "../gate"; type union {type uint8; type bits {bit up;}}}
  leaf first {when "../gate"; type union {type bits {bit up;} type instance-identifier;}}
 }
}`, stmt, tc.when, tc.types))
				data := []byte(`{"m:p":{"gate":{"kid":"v"},` + tc.data + `}}`)
				for _, format := range []b.Format{b.FormatJSONIETF, b.FormatLYB} {
					tree, err := ctx.Parse(format, b.ParseMode{Strict: true}, data)
					if err != nil {
						t.Fatalf("%v: %v", format, err)
					}
					checkSelect(t, tree, "/m:p/m:gate/m:kid", []string{"/m:p/gate/kid"})
					data, err = tree.Serialize(b.FormatLYB, b.SerializeFlags{})
					tree.Close()
					if err != nil {
						t.Fatal(err)
					}
				}
			})
		}
	}
}

// A predicate on a key can be a search by hash, and one with a second condition
// compares every entry. Both find the same entries for each pair of types that
// a union can have, for text in the expression, text of a node and numbers.
func TestKeySearchMatchesComparison(t *testing.T) {
	types := []struct{ name, key string }{
		{"type uint8;", "1"}, {"type int64;", `"1"`}, {"type decimal64 {fraction-digits 1;}", `"1.5"`}, {"type boolean;", "true"},
		{"type string {pattern '1|a|01|c';}", `"c"`}, {"type string;", `""`}, {"type inet:ipv6-address;", `"2001:db8::1"`},
		{"type inet:ipv4-prefix;", `"10.0.0.0/8"`}, {"type yang:date-and-time;", `"2020-01-01T00:00:00+00:00"`},
		{"type instance-identifier;", `"/m:p/u"`},
		{"type identityref {base id;}", `"m:a"`}, {"type bits {bit a; bit b;}", `"b a"`},
		{"type leafref {path '/m:p/m:u'; require-instance false;}", `"1"`}, {"type leafref {path '/m:p/m:u';}", `"1"`},
		{"type leafref {path '/m:p/m:n';}", "1"}, {"type instance-identifier {require-instance false;}", `"/m:p"`},
	}
	entries := []string{
		"1", `"1"`, `"01"`, `"1.0"`, "true", `"true"`, `"a"`, `"b a"`, `"a b"`, `"2001:db8::1"`, `"m:a"`, `"/m:p"`, `""`,
	}
	texts := []string{"1", "01", "1.0", "true", "a", "b a", "2001:0db8::1", "2001:db8::1", "m:a", "x:a", "/m:p", "/x:p", ""}
	operands := []string{"1", "1.0", "1.5", "300", "-1", "0 div 0", "1 div 3", "true()", "false()", "/m:p/m:none", "/m:p/m:u",
		"../m:u", "position()", "last()", "string()", "m:v"}
	var leaves, data strings.Builder
	for i, text := range texts {
		fmt.Fprintf(&leaves, " leaf s%d {type string;}\n", i)
		fmt.Fprintf(&data, `,"s%d":%q`, i, text)
		operands = append(operands, "'"+text+"'", fmt.Sprintf("/m:p/m:s%d", i), fmt.Sprintf("string(/m:p/m:s%d)", i))
	}
	for i, first := range types {
		for _, second := range slices.Concat(types[:i], types[i+1:]) {
			t.Run(first.name+second.name, func(t *testing.T) {
				ctx := constraintContext(t, "m", fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 import ietf-inet-types {prefix inet;} import ietf-yang-types {prefix yang;}
 identity id;
 identity a {base id;}
 container p {
  leaf u {type union {type uint8; type string;}}
  leaf n {type uint8;}
  leaf none {type string;}
%s
  list l {key k; ordered-by user; leaf k {type union {%s %s}} leaf v {type uint8;}}
  leaf-list number {type uint8;}
 }
}`, leaves.String(), first.name, second.name), "x", `module x {
 yang-version 1.1; namespace "urn:x"; prefix x;
 import m {prefix m;}
 identity a {base m:id;}
}`)
				parse := func(keys []string) (*b.DataTree, error) {
					var l, numbers []string
					for i, k := range keys {
						l = append(l, fmt.Sprintf(`{"k":%s,"v":%d}`, k, i))
						numbers = append(numbers, strconv.Itoa(i))
					}
					return ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, fmt.Appendf(nil,
						`{"m:p":{"u":"1","n":1%s,"l":[%s],"number":[%s]}}`, data.String(), strings.Join(l, ","), strings.Join(numbers, ",")))
				}
				// Both keys must be valid. Add the entries that are valid next to them.
				valid := slices.Compact([]string{first.key, second.key})
				for _, k := range entries {
					if tree, err := parse(append(slices.Clone(valid), k)); err == nil {
						tree.Close()
						valid = append(valid, k)
					}
				}
				tree, err := parse(valid)
				if err != nil {
					t.Fatal(err)
				}
				defer tree.Close()
				// Entries with the same text have the same path, so select their numbers.
				for _, operand := range operands {
					want := selectPaths(t, tree, "/m:p/m:number[. = /m:p/m:l[m:k = "+operand+" and true()]/m:v]")
					found := selectPaths(t, tree, "/m:p/m:number[. = /m:p/m:l[m:k = "+operand+"]/m:v]")
					if !slices.Equal(found, want) {
						t.Errorf("%s in %v: found %q, want %q", operand, valid, found, want)
					}
				}
			})
		}
	}
}

// A search by hash for a key gives the result of comparing every entry, and
// waits for the conditions of the entries only if one of them can match.
func TestKeyLookupByText(t *testing.T) {
	for _, tc := range []struct{ key, entry, value, expr, want string }{
		{"type uint8;", "2", "01", "../l[k = current()/../s]", ""},
		{"type string;", `"x"`, "", "../l[k = current()/../s]", ""},
		{"type decimal64 {fraction-digits 1;}", `"2.0"`, "1", "../l[k = number(current()/../s)]", ""},
		{"type decimal64 {fraction-digits 1;}", `"2.0"`, "1", "../l[k = number(string(current()/../s))]", ""},
		{"type decimal64 {fraction-digits 1;}", `"2.0"`, "1", "../l[k = 1.5]", ""},
		{"type decimal64 {fraction-digits 1;}", `"1.5"`, "1", "../l[k = 1.5]", "1.5"},
		{"type string;", `"false"`, "1", "../l[k = false()]", ""},
		{"type string;", `"NaN"`, "1", "../l[k = number('bad')]", ""},
		{"type uint8;", "2", "1", "../l[k = number(current()/../s = '1')]", ""},
		{"type uint8;", "1", "1", "../l[k = number(current()/../s = '1')]", "1"},
		{"type decimal64 {fraction-digits 18;}", `"2.0"`, "1", "../l[k = 1]", ""},
		{"type decimal64 {fraction-digits 18;}", `"1.0"`, "1", "../l[k = 1]", "1.0"},
		{"type union {type uint8; type boolean;}", "2", "1", "../l[k = 1]", ""},
		{"type union {type instance-identifier; type uint32;}", "2", "1", "../l[k = '1']", ""},
		{"type string;", `"2"`, "1", "../l[k = ../q[id = 1]/v]", ""},
		{"type string;", `"2"`, "1", "../l[k = ../q[id = 2]/v]", "2"},
		{"type string;", `"2"`, "1", "../l[k = ../q[1]/v]", ""},
		{"type string;", `"2"`, "1", "../l[k = ../q/v]", "2"},
		{"type string;", `"3"`, "1", "../l[k = ../q/v]", ""},
		{"type union {type uint8; type string;}", `"3"`, "1", "../l[k = ../q/v]", ""},
		{"type union {type inet:ipv4-prefix; type string;}", `"default"`, "default", "../l[k = current()/../s]", "default"},
		{"type union {type uint8; type boolean;}", "2", "bad", "../l[k = current()/../s]", ""},
		{"type union {type uint8; type string;}", `"1"`, "1", "../l[k = current()/../s]", "1"},
		{"type union {type uint8; type string;}", `"1"`, "1", "../l[k = string(current()/../s)]", "1"},
		{"type union {type uint8; type string;}", `"1"`, "1", "../l[k = '1']", "1"},
		{"type union {type uint8; type string;}", "1", "1", "../l[k = current()/../s]", "1"},
		{"type union {type uint8; type string;}", `"01"`, "01", "../l[k = current()/../s]", "01"},
		{"type union {type uint8; type uint64;}", `"1"`, "1", "../l[k = current()/../s]", "1"},
		{"type union {type uint8; type uint64;}", `"1"`, "01", "../l[k = current()/../s]", ""},
		{"type leafref {path '../../u';}", `"1"`, "1", "../l[k = current()/../s]", "1"},
		{"type union {type leafref {path '../../n';} type string;}", `"1"`, "1", "../l[k = current()/../s]", "1"},
		{"type union {type string {pattern 'a.*';} type string;}", `"b"`, "b", "../l[k = current()/../s]", "b"},
	} {
		for _, when := range []string{"", `when "deref(../ptr) = 'go'";`} {
			if when != "" && tc.want != "" {
				continue // the entry waits for a leaf that waits for the entry
			}
			t.Run(fmt.Sprintf("%s %s %s %s %v", tc.key, tc.entry, tc.value, tc.expr, when != ""), func(t *testing.T) {
				expr := "not(" + tc.expr + ")"
				if tc.want != "" {
					expr = tc.expr + "/k = '" + tc.want + "'"
				}
				ctx := constraintContext(t, "m", fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix m; import ietf-inet-types {prefix inet;}
 container p {
  leaf gate {type string; when %q; must %[1]q;}
  leaf s {type string;}
  list q {key id; leaf id {type uint8;} leaf v {type string;}}
  leaf n {type uint8;}
  leaf u {type union {type uint8; type string;}}
  leaf ptr {type instance-identifier {require-instance false;}}
  list l {key k; %s leaf k {%s}}
 }
}`, expr, when, tc.key))
				s := ""
				if tc.value != "" {
					s = `"s":"` + tc.value + `",`
				}
				tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(
					`{"m:p":{"gate":"go",`+s+`"n":2,"u":"1","ptr":"/m:p/gate","q":[{"id":1,"v":"1"},{"id":2,"v":"2"}],"l":[{"k":`+tc.entry+`}]}}`))
				if err != nil {
					t.Fatal(err)
				}
				defer tree.Close()
				checkSelect(t, tree, "/m:p/m:gate", []string{"/m:p/gate"})
			})
		}
	}
}

// Without a target, a union value has a type after the reference, which can change
// its text. A condition compares the final text with the keys of pending entries.
func TestPendingKeyOfUnion(t *testing.T) {
	const text, changes = "string;", `union {type leafref {path "/m:target";} type uint8;}`
	const empty = `union {type leafref {path "/m:flags";} type string;}`
	for _, tc := range []struct {
		name, key, value, predicate, entry string
		values                             []string
		waits                              bool
	}{
		{"values", text, changes, "../v", "1", []string{"+1", "3"}, true},
		{"one value", text, changes, "../v", "1", []string{"+1"}, true},
		{"string", text, changes, "string(../v)", "1", []string{"+1", "3"}, true},
		{"filtered", text, changes, "../v[. = '1']", "1", []string{"+1", "3"}, true},
		{"key", changes, text, "../v", "+1", []string{"1", "3"}, true},
		{"key and literal", changes, text, "'1'", "+1", []string{"3"}, true},
		{"literal of the last type", changes, text, "'01'", "1", []string{"3"}, true},
		{"value without text", text, empty, "../v", " ", []string{" "}, true},
		{"other values", text, changes, "../v", "1", []string{"abc", "3"}, false},
		{"other key", changes, text, "../v", "abc", []string{"1", "3"}, false},
		{"same number", changes, text, "../v", "2", []string{"1", "3"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := constraintContext(t, "m", fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf target {type string;}
 leaf flags {type bits {bit x;}}
 container p {
  leaf gate {type string; when "not(../l[k = %s])";}
  leaf-list v {type %s}
  leaf ptr {type instance-identifier {require-instance false;}}
  list l {key k; when "deref(../ptr) = 'go'"; leaf k {type %s}}
 }
}`, tc.predicate, tc.value, tc.key))
			doc := `<target xmlns="urn:m">abc</target><p xmlns="urn:m" xmlns:m="urn:m"><gate>go</gate>`
			for _, v := range tc.values {
				doc += "<v>" + v + "</v>"
			}
			tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(
				doc+"<ptr>/m:p/m:gate</ptr><l><k>"+tc.entry+"</k></l></p>"))
			if err == nil {
				defer tree.Close()
			}
			if tc.waits {
				if err == nil || !strings.Contains(err.Error(), "Unresolved when") {
					t.Errorf("got %v, want an unresolved condition", err)
				}
			} else if err != nil {
				t.Error(err)
			}
		})
	}
}

// A condition can remove the target of a reference in a union. The value gets the
// next type then, and conditions that have read its text are resolved again.
func TestConditionsAfterRemovedTarget(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 import ietf-yang-metadata {prefix md;}
 typedef either {type union {type leafref {path "/m:target";} type uint8;}}
 md:annotation path {type union {type instance-identifier; type string;}}
 leaf mode {type string;}
 leaf target {type string; default "+1"; when "/m:mode = 'on'";}
 leaf v {type either;}
 list l {key k; leaf k {type either;}}
 container d {
  leaf text {type string; default "x"; when "string(/m:v) = '+1'";}
  leaf next {type string; default "x"; when "../text";}
  leaf key {type string; default "x"; when "/m:l[string(m:k) = '+1']";}
  leaf other {type string; default "x"; when "/m:v";}
  leaf note {type string; default "x"; when "starts-with(/m:mode/@m:path, '/m:')";}
 }
 leaf explicit {type string; when "string(/m:v) = '+1'";}
}`)
	const doc = `<mode xmlns="urn:m" xmlns:m="urn:m" xmlns:n="urn:m" m:path="/n:target">%s</mode>
<v xmlns="urn:m">+1</v><l xmlns="urn:m"><k>+1</k></l>%s`
	const explicit = `<explicit xmlns="urn:m">x</explicit>`
	for _, tc := range []struct {
		mode, extra string
		want        []string
	}{
		{"on", explicit, []string{"/m:d/text", "/m:d/next", "/m:d/key", "/m:d/other", "/m:d/note", "/m:explicit"}},
		{"off", "", []string{"/m:d/other"}},
		{"off", explicit, nil},
	} {
		tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(fmt.Sprintf(doc, tc.mode, tc.extra)))
		if tc.want == nil {
			if err == nil {
				t.Error("accepted a node whose condition is false")
				tree.Close()
			}
			continue
		} else if err != nil {
			t.Errorf("%s: %v", tc.mode, err)
			continue
		}
		for _, step := range []string{"parsed", "validated again"} {
			t.Run(tc.mode+" "+step, func(t *testing.T) {
				checkSelect(t, tree, "/m:d/* | /m:explicit", tc.want)
			})
			if err := tree.Validate(b.ValidateMode{}); err != nil {
				t.Error(err)
			}
		}
		tree.Close()
	}
}

// Conditions and errors are decided by the final types, whatever the order in
// which nodes are removed and references are resolved.
func TestConditionsUseFinalTypes(t *testing.T) {
	const target = `leaf mode {type string;} leaf target {type string; default "+1"; when "../mode = 'on'";}
 leaf v {type union {type leafref {path "../target";} type uint8;}}`
	const lookup = `leaf absent {type string;} list l {key k; leaf k {type string;} leaf s {type string;}}
 leaf pick {type union {type leafref {path "../absent";} type uint8;}}
 leaf v {type union {type leafref {path "../l[k=current()/../pick]/s";} type uint8;}}`
	const wait = `leaf mode {type string;} leaf absent {type string;} leaf target {type uint8; default 1; when "../mode = 'on'";}
 leaf v {type union {type leafref {path "../absent";} type leafref {path "../target";} type string;}}
 leaf ptr {type instance-identifier {require-instance false;}}
 container p {leaf x {type string; when "deref(../../ptr) = 'yes'";}}
 container q {leaf y {type string; when "string(../../v) = '+1' or ../../p/x = '2'";}}`
	const entry1 = "<l><k>1</k><s>+2</s></l><pick>1</pick><v>+2</v>"
	const entry, pending = "<l><k>1</k><s>+2</s></l><pick>+1</pick><v>+2</v>", "<v>+1</v><ptr>/m:c/m:q/m:y</ptr><p><x>2</x></p><q><y>yes</y></q>"
	for _, tc := range []struct{ name, nodes, data, err, want string }{
		{"reference through a union", lookup + `leaf x {type string; when "string(../v) = '+2'";}`, entry + "<x>x</x>", "", entry1 + "<x>x</x>"},
		{"reference through a union, false", lookup + `leaf x {type string; when "string(../v) = '2'";}`, entry + "<x>x</x>", "not satisfied", ""},
		{"new node", target + `leaf x {type string; when "string(../v) = '1'";}`, "<v>+1</v><x>x</x>", "", "<v>1</v><x>x</x>"},
		{"new node, false", target + `leaf x {type string; when "string(../v) = '+1'";}`, "<v>+1</v><x>x</x>", "not satisfied", ""},
		{"removed reference", target + `leaf x {type leafref {path "../target";} default "+1"; when "string(../v) = '+1'";}`, "<v>+1</v>", "", "<v>1</v>"},
		{"removed parent", target + `container g {when "string(../v) = '+1'"; leaf x {type leafref {path "../../target";} default "+1";}}`, "<v>+1</v>", "", "<v>1</v>"},
		{"removed instance", target + `leaf x {type instance-identifier; default "/m:c/m:target"; when "string(../v) = '+1'";}`, "<v>+1</v>", "", "<v>1</v>"},
		{"default of the final text", target + `leaf x {type string; default "x"; when "string(../v) = '1'";}`, "<v>+1</v>", "", "<v>1</v><x>x</x>"},
		{"error for the earlier text", target + `leaf x {type string; when "re-match('1', string(../v))";}`, "<v>+1</v><x>x</x>", "", "<v>1</v><x>x</x>"},
		{"error for the final text", target + `leaf x {type string; when "re-match('1', string(../v))";}`, "<mode>on</mode><v>+1</v><x>x</x>", `Regular expression "+1" is not valid`, ""},
		{"depends on itself", `leaf x {type string; default "+1"; when "string(../v) = '1'";}
 leaf v {type union {type leafref {path "../x";} type uint8;}}`, "<v>+1</v>", "Unresolved when", ""},
		{"last reason to wait removed", wait, pending, "", strings.Replace(pending, "<ptr>", `<ptr xmlns:m="urn:m">`, 1)},
		{"still waits", wait, "<mode>on</mode>" + pending, "Unresolved when", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m; container c {`+tc.nodes+`}}`)
			for _, multi := range []bool{false, true} {
				tree, err := ctx.ParseWithValidation(b.FormatXML, b.ParseMode{Strict: true}, b.ValidateMode{MultiError: multi},
					[]byte(`<c xmlns="urn:m" xmlns:m="urn:m">`+tc.data+`</c>`))
				if tc.err != "" {
					if err == nil || !strings.Contains(fmt.Sprintf("%v %+v", err, diagnosticsOf(err)), tc.err) {
						t.Errorf("got %v, want %q", err, tc.err)
					}
					continue
				} else if err != nil {
					t.Error(err)
					continue
				}
				for range 2 {
					if got, want := dataWithDefaults(t, tree, b.FormatXML), `<c xmlns="urn:m">`+tc.want+`</c>`; got != want {
						t.Errorf("got %s, want %s", got, want)
					}
					if err := tree.Validate(b.ValidateMode{}); err != nil {
						t.Error("second validation:", err)
					}
				}
				tree.Close()
			}
		})
	}
}

// The value of an annotation is the only one that changes its type here. The next
// validation adds the target again at first, which must not remove a valid node.
func TestConditionsAfterChangedAnnotation(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 import ietf-yang-metadata {prefix md;}
 md:annotation path {type union {type instance-identifier; type string;}}
 leaf mode {type string;}
 leaf target {type string; default "x"; when "/m:mode = 'on'";}
 leaf note {type string; default "x"; when "starts-with(/m:mode/@m:path, '/m:')";}
 leaf other {type string; when "starts-with(/m:mode/@m:path, '/n:')";}
}`)
	for _, tc := range []struct{ mode, data, want string }{{"on", "", "/m:note"}, {"off", `<other xmlns="urn:m">x</other>`, "/m:other"}} {
		tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(
			`<mode xmlns="urn:m" xmlns:m="urn:m" xmlns:n="urn:m" m:path="/n:target">`+tc.mode+`</mode>`+tc.data))
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			checkSelect(t, tree, "/m:note | /m:other", []string{tc.want})
			if err := tree.Validate(b.ValidateMode{}); err != nil {
				t.Fatal(err)
			}
		}
		tree.Close()
	}
}

// AddDefaults does not wait for conditions, so one can be resolved before the node
// that it needs is removed. Nodes that were not validated are only used.
func TestAddDefaultsWithDependentConditions(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container c {
  leaf mode {type string;}
  leaf a {type string; default "x"; when "../mode = 'on'";}
  leaf b {type string; default "x"; when "../a";}
  leaf d {type string; default "x"; when "../b";}
  leaf given {type string; when "../mode = 'on'";}
  leaf e {type string; default "x"; when "../given = 'x'";}
 }
}`)
	for mode, want := range map[string][]string{"on": {"/m:c/a", "/m:c/b", "/m:c/d", "/m:c/e"}, "off": {"/m:c/e"}} {
		tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true, ParseOnly: true}, []byte(`<c xmlns="urn:m"><mode>`+mode+`</mode><given>x</given></c>`))
		if err != nil {
			t.Fatal(err)
		}
		if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
			t.Fatal(err)
		}
		checkSelect(t, tree, "/m:c/m:a | /m:c/m:b | /m:c/m:d | /m:c/m:e", want)
		tree.Close()
	}
}

// The conditions of defaults in one top-level node depend on defaults in others,
// before and after it and in another module.
func TestAddDefaultsAcrossTopLevelNodes(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container a {
  leaf not-x {type string; default "x"; when "not(/m:b/m:x)";}
  leaf not-gone {type string; default "x"; when "not(/m:b/m:gone)";}
  leaf last {type string; default "x"; when "/m:b/m:y";}
 }
 container b {
  leaf x {type string; default "x";}
  leaf y {type string; default "x"; when "/m:d/m:z";}
  leaf gone {type string; default "x"; when "/m:a/m:not-x";}
 }
 container d {leaf z {type string; default "x"; when "/m:b/m:x";}}
}`, "n", `module n {
 yang-version 1.1; namespace "urn:n"; prefix n; import m {prefix m;}
 leaf top {type string; default "x"; when "/m:a/m:last";}
 leaf not-top {type string; default "x"; when "not(/n:top)";}
}`)
	tree := ctx.NewData()
	defer tree.Close()
	if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
		t.Fatal(err)
	}
	want := []string{"/m:a/not-gone", "/m:a/last", "/m:b/x", "/m:b/y", "/m:d/z", "/n:top"}
	checkSelect(t, tree, "/m:*/m:* | /n:*", want)
	if err := tree.Validate(b.ValidateMode{}); err != nil {
		t.Fatal(err)
	}
	checkSelect(t, tree, "/m:*/m:* | /n:*", want)
}

// Opaque parsing keeps an invalid entry as a node without a schema, which has to
// match a predicate like any other entry.
func TestSelectOpaqueEntries(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container p {
  leaf-list s {type string;}
  leaf-list n {type uint8;}
  list l {key k; leaf k {type uint8;}}
 }
}`)
	tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Opaque: true, ParseOnly: true}, []byte(
		`{"m:p":{"s":["2","3"],"n":[1,"bad"],"l":[{"k":1},{"k":"bad"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	for value, found := range map[string]bool{
		"../m:s": false, "'2'": false, "2": false, "'1'": true, "1": true, "'bad'": true,
	} {
		var want []string
		if found {
			want = []string{"/m:p"}
		}
		checkSelect(t, tree, "/m:p[m:n[. = "+value+"]]", want)
		checkSelect(t, tree, "/m:p[m:l[m:k = "+value+"]]", want)
	}
}

// Trying each combination of these values would not end. There are 64 million for
// the first three keys, and only then it turns out that no value is a number.
func TestSelectManyKeyValues(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container p {
  leaf-list s {type string;}
  list l {key "a b c n"; leaf a {type string;} leaf b {type string;} leaf c {type string;} leaf n {type uint8;}}
 }
}`)
	var values strings.Builder
	for i := range 400 {
		fmt.Fprintf(&values, "<s>v%d</s>", i)
	}
	for extra, want := range map[string][]string{"": nil, "<s>1</s>": {"/m:p/l[a='v1'][b='v2'][c='v3'][n='1']"}} {
		tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(
			`<p xmlns="urn:m">`+values.String()+extra+`<l><a>v1</a><b>v2</b><c>v3</c><n>1</n></l></p>`))
		if err != nil {
			t.Fatal(err)
		}
		checkSelect(t, tree, "/m:p/m:l[m:a = ../m:s][m:b = ../m:s][m:c = ../m:s][m:n = ../m:s]", want)
		tree.Close()
	}
}

// The number 1 and the text "1" can both be the key of an entry. A reference
// finds an entry whichever of the two it has.
func TestKeyOfSeveralTypes(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 typedef id {type union {type uint8; type boolean; type string;}}
 container p {
  list l {key "k n"; ordered-by user; leaf k {type id;} leaf n {type uint8;} leaf v {type string;}}
  list two {key "a b"; ordered-by user; leaf a {type id;} leaf b {type id;}}
  leaf-list e {type id; ordered-by user;}
  leaf-list ref {type leafref {path "../e";}}
  leaf-list far {type leafref {path "../l/k";}}
 }
}`)
	tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(`{"m:p":{
 "l":[{"k":"1","n":1,"v":"text"},{"k":"x","n":1},{"k":1,"n":1,"v":"number"},{"k":"true","n":1},{"k":"5","n":1}],
 "two":[{"a":"1","b":1},{"a":1,"b":"1"},{"a":"1","b":"1"},{"a":1,"b":2}],
 "e":["1","x",1,"true","7"],"ref":["true","x",7],"far":["true",5]}}`))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	for _, tc := range []struct {
		expr string
		want []string
	}{
		{"/m:p/m:l[m:k = '1'][m:n = '1']", []string{"/m:p/l[k='1'][n='1']", "/m:p/l[k='1'][n='1']"}},
		{"/m:p/m:l[m:k = '1'][m:n = '1'][1][m:v = 'text']", []string{"/m:p/l[k='1'][n='1']"}},
		{"/m:p/m:l[m:k = '1'][m:n = '1'][2][m:v = 'number']", []string{"/m:p/l[k='1'][n='1']"}},
		{"deref(/m:p/m:ref[. = '7'])", []string{"/m:p/e[.='7']"}},
		{"deref(/m:p/m:far[. = '5'])", []string{"/m:p/l[k='5'][n='1']/k"}},
		{"/m:p/m:l[m:k = 'true'][m:n = '1']", []string{"/m:p/l[k='true'][n='1']"}},
		{"/m:p/m:l[m:k = '9'][m:n = '1']", nil},
		{"/m:p/m:two[m:a = '1'][m:b = '1']", []string{"/m:p/two[a='1'][b='1']", "/m:p/two[a='1'][b='1']", "/m:p/two[a='1'][b='1']"}},
		{"/m:p/m:e[. = '1']", []string{"/m:p/e[.='1']", "/m:p/e[.='1']"}},
		{"/m:p/m:e[. = 'x'] | /m:p/m:e[. = 'true']", []string{"/m:p/e[.='x']", "/m:p/e[.='true']"}},
	} {
		t.Run(tc.expr, func(t *testing.T) { checkSelect(t, tree, tc.expr, tc.want) })
	}
}

// A literal has the canonical form of the type that a union value has, the
// value of a reference is compared as it is.
func TestUnionText(t *testing.T) {
	const nested = `leaf u {type union {type uint8; type string;}}
 list l {key k; leaf k {type union {type leafref {path "../../u";} type boolean;}}}
 leaf ref {type leafref {path "../l/k";}}`
	for _, tc := range []struct {
		name, body, data, expr string
		want                   []string
		err                    string
	}{
		{"other decimal", `list l {key k; leaf k {type union {type uint32; type decimal64 {fraction-digits 1;}}}} leaf ref {type leafref {path "../l/k";}}`,
			`"l":[{"k":"1.0"}],"ref":1`, "", nil, "instance-required"},
		{"union by reference", nested, `"u":"1","l":[{"k":"1"}],"ref":"1"`, "/m:p/m:l[m:k = '1'] | deref(/m:p/m:ref)",
			[]string{"/m:p/l[k='1']", "/m:p/l[k='1']/k"}, ""},
		{"address", `leaf v {type union {type inet:ipv6-address; type string;} must ". = '2001:0db8::1'";}`,
			`"v":"2001:db8::1"`, "/m:p/m:v['2001:0db8::1' = .]", []string{"/m:p/v"}, ""},
		{"address key", `list l {key k; leaf k {type inet:ipv6-address;}}`,
			`"l":[{"k":"2001:db8::1"}]`, "/m:p/m:l['2001:0db8::1' = m:k]", []string{"/m:p/l[k='2001:db8::1']"}, ""},
		{"restricted address", `list l {key k; leaf k {type inet:ipv6-prefix {pattern '2001:0db8:.*';}}} leaf ref {type leafref {path "../l/k";}}`,
			`"l":[{"k":"2001:0db8::/64"}],"ref":"2001:0db8::/64"`, "/m:p/m:l[m:k = '2001:db8::/64'] | deref(/m:p/m:ref)",
			[]string{"/m:p/l[k='2001:db8::/64']", "/m:p/l[k='2001:db8::/64']/k"}, ""},
		{"second comparison", `list l {key k; leaf k {type uint8;}}`, `"l":[{"k":1},{"k":2}]`,
			"/m:p/m:l[m:k = 1 != 2]", []string{"/m:p/l[k='2']"}, ""},
		{"comparison in the value", `list l {key k; leaf k {type uint8;}}`, `"l":[{"k":1},{"k":2}]`,
			"/m:p/m:l[m:k = number(1 = 1)]", []string{"/m:p/l[k='1']"}, ""},
		{"other target", `leaf gate {type string; when "not(deref(../ref))";}
 leaf ptr {type instance-identifier {require-instance false;}}
 list l {when "deref(../ptr) = 'go'"; key k; leaf k {type union {type uint32; type decimal64 {fraction-digits 1;}}}}
 leaf ref {type leafref {path "../l/k"; require-instance false;}}`,
			`"gate":"go","ptr":"/m:p/gate","ref":1,"l":[{"k":"1.0"}]`, "/m:p/m:l", []string{"/m:p/l[k='1.0']"}, ""},
		{"annotation without a target", `leaf a {type string;}`, `"a":"ok","@a":{"m:kind":"up"}`, "/m:p/m:a[enum-value(@m:kind) = 7]",
			[]string{"/m:p/a"}, ""},
		{"annotation", `list l {key k; ordered-by user; leaf k {type string;}}`,
			`"l":[{"k":"a"},{"k":"b","@":{"m:note":"b"}}]`, "/m:p/m:l[m:k = @m:note]", []string{"/m:p/l[k='b']"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 import ietf-inet-types {prefix inet;} import ietf-yang-metadata {prefix md;}
 md:annotation note {type string;}
 md:annotation kind {type union {type enumeration {enum up {value 7;}} type leafref {path "/m:p"; require-instance false;}}}
 container p {`+tc.body+`}
}`)
			tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(`{"m:p":{`+tc.data+`}}`))
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Errorf("want %s, got %v", tc.err, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Close()
			checkSelect(t, tree, tc.expr, tc.want)
		})
	}
}

// Text that is not valid for the type of a value is only not equal to it. The
// engine must not print that as an error, so run it in another process.
func TestSelectPrintsNoError(t *testing.T) {
	if os.Getenv("CAMBIUM_TEST_PRINT") == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestSelectPrintsNoError$")
		cmd.Env = append(os.Environ(), "CAMBIUM_TEST_PRINT=1")
		out, err := cmd.CombinedOutput()
		if err != nil || strings.Contains(string(out), "libyang") {
			t.Fatalf("%v: %s", err, out)
		}
		return
	}
	ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container p {list l {key k; leaf k {type union {type instance-identifier {require-instance false;} type string;}}}}
}`)
	tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(`{"m:p":{"l":[{"k":"x"},{"k":"/m:p"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	for _, expr := range []string{"/m:p/m:l[m:k = 'x']", "/m:p/m:l[m:k = 'x' and true()]"} {
		checkSelect(t, tree, expr, []string{"/m:p/l[k='x']"})
	}
}

// Validation can change the type of a union value. The search by hash then does
// not know the hash that the list entry has.
func TestKeyChangesType(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 identity base; identity red {base base;}
 container p {
  leaf n {type identityref {base base;}}
  list l {key k; leaf k {type union {type leafref {path "../../n";} type string;}}}
  leaf ref {type leafref {path "../l/k"; require-instance false;}}
 }
}`, "q", `module q {
 yang-version 1.1; namespace "urn:q"; prefix q; import m {prefix m;}
 identity red {base m:base;}
}`)
	tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(
		`<p xmlns="urn:m"><l><k xmlns:q="urn:m">q:red</k></l><ref>q:red</ref></p>`))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	checkSelect(t, tree, "/m:p/m:l[m:k = 'q:red']", []string{"/m:p/l[k='q:red']"})
	checkSelect(t, tree, "deref(/m:p/m:ref)", []string{"/m:p/l[k='q:red']/k"})
}

// An edit can give the value of a union another type.
func TestReferenceChangesType(t *testing.T) {
	for want, ok := range map[int]bool{7: true, 8: false} {
		ctx := constraintContext(t, "m", fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container p {
  leaf a {type enumeration {enum up {value 7;}}}
  leaf ref {type union {type leafref {path "../a";} type enumeration {enum up {value 8;}}}}
  leaf gate {type string; when "enum-value(../ref) = %d";}
 }
}`, want))
		tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(`{"m:p":{"ref":"up"}}`))
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"a", "gate"} {
			value := "up"
			if _, err := tree.NewPath("/m:p/"+name, &value, b.NewPathOpts{}); err != nil {
				t.Fatal(err)
			}
		}
		if err := tree.Validate(b.ValidateMode{}); (err == nil) != ok {
			t.Errorf("enum-value(../ref) = %d: %v", want, err)
		}
		tree.Close()
	}
}

// LYB data has the type that accepted the original text of a union value. If it
// is not valid any more, the types before it are still not possible.
func TestLYBUnionKeepsText(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container p {
  leaf s {type string;}
  list l {key k; leaf k {type union {type uint8; type leafref {path "../../s";}}}}
  list o {key k; leaf k {type union {type uint8; type leafref {path "../../s";} type string;}}}
 }
}`)
	for _, tc := range []struct {
		list string
		ok   bool
	}{{"l", false}, {"o", true}} {
		t.Run(tc.list, func(t *testing.T) {
			tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(`{"m:p":{"s":"01","`+tc.list+`":[{"k":"01"}]}}`))
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Close()
			out, err := tree.Serialize(b.FormatLYB, b.SerializeFlags{})
			if err != nil {
				t.Fatal(err)
			}
			binary, err := ctx.Parse(b.FormatLYB, b.ParseMode{Strict: true}, out)
			if err != nil {
				t.Fatal(err)
			}
			defer binary.Close()
			for name, tree := range map[string]*b.DataTree{"json": tree, "lyb": binary} {
				if err := tree.RemovePath("/m:p/s"); err != nil {
					t.Fatal(err)
				}
				if err := tree.Validate(b.ValidateMode{}); (err == nil) != tc.ok {
					t.Errorf("%s %s: %v", name, tc.list, err)
				}
				checkSelect(t, tree, "/m:p/m:"+tc.list+"[m:k = '01']", []string{"/m:p/" + tc.list + "[k='01']"})
				checkSelect(t, tree, "/m:p/m:"+tc.list+"[m:k = '1']", nil)
			}
		})
	}
}

// The value of a leafref to an identity has the name of a module. The prefix of
// an import can be the same name for another module, with the same identity.
func TestParseLeafrefToIdentity(t *testing.T) {
	for _, tc := range []struct{ name, derived string }{{"alone", ""}, {"both", "identity red {base base;}"}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := constraintContext(t, "other", fmt.Sprintf(`module other {
 yang-version 1.1; namespace "urn:other"; prefix o; identity base; %s
 leaf id {type identityref {base base;}}
 list l {key k; leaf k {type identityref {base base;}}}
}`, tc.derived), "model", `module model {
 yang-version 1.1; namespace "urn:model"; prefix t; import other {prefix model;}
 identity red {base model:base;}
 leaf leaf {type leafref {path "/model:id";}}
 leaf key {type leafref {path "/model:l/model:k";}}
}`)
			for _, name := range []string{"leaf", "key"} {
				tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(fmt.Sprintf(
					`<id xmlns="urn:other" xmlns:x="urn:model">x:red</id><l xmlns="urn:other" xmlns:x="urn:model"><k>x:red</k></l>`+
						`<%s xmlns="urn:model" xmlns:x="urn:model">x:red</%[1]s>`, name)))
				if err != nil {
					t.Errorf("%s: %v", name, err)
					continue
				}
				tree.Close()
			}
		})
	}
}

// The engine keeps an index of a sorted list in metadata of its first entry.
func TestMustIgnoresInternalMetadata(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container p {list l {key k; leaf k {type uint8;}} leaf z {type string; must "count(../l/@*) = 0 and count(//@*) = 0";}}
}`)
	tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(`{"m:p":{"l":[{"k":2},{"k":1}],"z":"z"}}`))
	if err != nil {
		t.Fatal(err)
	}
	tree.Close()
}

// The engine resolves the target of a leafref for schema nodes only, so a value
// of an annotation has nothing to be checked by.
func TestParseLeafrefAnnotation(t *testing.T) {
	const (
		leafref     = `leafref {path "/m:a";}`
		unsupported = "annotation with a leafref type is not supported"
		module      = `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 import ietf-yang-metadata {prefix md;} %s
 md:annotation r {type %s} leaf a {type string;}}`
		xml = `<a xmlns="urn:m" xmlns:m="urn:m" m:r=%q>%[1]s</a>`
	)
	for _, tc := range []struct {
		name, typ, typedef string
		valid              bool
	}{
		{"leafref", leafref, "", false},
		{"typedef", "ref;", "typedef ref {type " + leafref + "}", false},
		{"optional", `leafref {path "/m:a"; require-instance false;}`, "", false},
		{"union", "union {type " + leafref + " type uint8;}", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := constraintContext(t, "m", fmt.Sprintf(module, tc.typedef, tc.typ))
			parse := func(format b.Format, valid bool, data []byte) {
				t.Helper()
				tree, err := ctx.Parse(format, b.ParseMode{Strict: true, LybModUpdate: format == b.FormatLYB}, data)
				if tree != nil {
					tree.Close()
				}
				if valid && err != nil {
					t.Errorf("%s: %v", data, err)
				} else if !valid && (err == nil || !strings.Contains(err.Error(), unsupported)) {
					t.Errorf("%q: want an unsupported leafref, got %v", data, err)
				}
			}
			for value, json := range map[string]string{"7": "7", "text": `"text"`} {
				valid := tc.valid && value == "7"
				parse(b.FormatXML, valid, []byte(fmt.Sprintf(xml, value)))
				parse(b.FormatJSONIETF, valid, []byte(fmt.Sprintf(`{"m:a":%q,"@m:a":{"m:r":%s}}`, value, json)))
			}
			// The size of a value in LYB depends on the type that it was written with.
			for typ, value := range map[string]string{
				"string;": "7", "uint8;": "7", "boolean;": "true", "union {type string; type uint8;}": "text", tc.typ: "7",
			} {
				valid := tc.valid && value == "7"
				if tc.valid != strings.HasPrefix(typ, "union") || (!tc.valid && typ == tc.typ) {
					continue
				}
				source, err := constraintContext(t, "m", fmt.Sprintf(module, "", typ)).
					Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(fmt.Sprintf(xml, value)))
				if err != nil {
					t.Fatal(err)
				}
				lyb, err := source.Serialize(b.FormatLYB, b.SerializeFlags{})
				source.Close()
				if err != nil {
					t.Fatal(err)
				}
				parse(b.FormatLYB, valid, lyb)
			}
			// The annotation is only a problem when data uses it.
			parse(b.FormatJSONIETF, true, []byte(`{"m:a":"7"}`))
		})
	}
}

func diagnosticsOf(err error) []b.Diagnostic {
	var ve *b.ValidationErrors
	if errors.As(err, &ve) {
		return ve.Diagnostics()
	}
	return nil
}

// The text of a node is that of the nodes below it, without anything in between.
func TestTextOfNodesBelow(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m;
 identity base; identity red {base base;}
 container c {
  leaf a {type string;} leaf b {type string;} leaf e {type empty;}
  leaf-list n {type uint8;} list l {key k; leaf k {type string;} leaf v {type string;}}
  container in {leaf i {type identityref {base base;}} container none {}}
  anydata d; anyxml x;
  must "not(in/i) or (string(.) = string(/) and starts-with(., concat(a, b)) and string(in) = 'm:red')";
 }
}`)
	for doc, text := range map[string]map[string]string{
		`<c xmlns="urn:m"><a>A</a><b>B</b><n>1</n><n>2</n><l><k>x</k><v>y</v></l><l><k>z</k></l><in><i>red</i></in><d><a>p</a><o xmlns="urn:o"><q>r</q><q/></o></d></c>`: {
			"/": "AB12xyzm:redpr", "/m:c": "AB12xyzm:redpr", "/m:c/m:l": "xy", "/m:c/m:l[2]": "z", "/m:c/m:n": "1", "/m:c/m:in": "m:red", "/m:c/m:a": "A", "/m:c/m:d": "pr",
		},
		"<c xmlns=\"urn:m\"><a> A </a><e/><b>B\nC</b></c>":                    {"/m:c": " A B\nC", "/": " A B\nC", "/m:c/m:e": ""},
		`<c xmlns="urn:m"><in/></c>`:                                          {"/m:c": "", "/m:c/m:in": "", "/m:c/m:in/m:none": "", "/": ""},
		`<c xmlns="urn:m"><d><c><a>p</a><b>q</b><in><none/></in></c></d></c>`: {"/m:c": "pq", "/m:c/m:d": "pq"},
		`<c xmlns="urn:m"><d/><b>B</b></c>`:                                   {"/m:c": "B", "/m:c/m:d": ""},
	} {
		tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(doc))
		if err != nil {
			t.Fatalf("%s: %v %+v", doc, err, diagnosticsOf(err))
		}
		t.Cleanup(tree.Close)
		for node, want := range text {
			t.Run(node+" of "+doc, func(t *testing.T) {
				checkSelect(t, tree, fmt.Sprintf("/m:c[string(%s) = '%s']", node, want), []string{"/m:c"})
			})
		}
	}
}
