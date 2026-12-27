// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

// moduleOf loads module m with that body.
func moduleOf(t *testing.T, body string) []cambium.Module {
	t.Helper()
	b, err := cambium.NewContextBuilder(cambium.ContextFlags{})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.LoadModuleStr(`module m {yang-version 1.1; namespace "urn:m"; prefix m; ` + body + `}`); err != nil {
		t.Fatal(err)
	}
	ctx, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ctx.Close)
	return ctx.Modules()
}

// The keys of a path must select the entries without a look at each of them, also where
// a key has a path that has several forms, or that needs a module that is not known.
func TestInstanceIdentifierCandidates(t *testing.T) {
	const src = `
 list one {key k; leaf k {type string;}}
 list two {key "j k"; leaf j {type string;} leaf k {type union {type leafref {path "/m:s";} type decimal64 {fraction-digits 2;}}}}
 leaf-list ll {type string;}
 list open {key k; leaf k {type instance-identifier {require-instance false;}}}
 list state {config false; leaf x {type string;}}
 leaf s {type string;}
 leaf-list ref {ordered-by user; type instance-identifier {require-instance false;}}`
	mods := moduleOf(t, src)
	const n = 50
	entries := func(format string) string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf(format, i)
		}
		return strings.Join(out, ",")
	}
	for _, tc := range []struct {
		path       string
		candidates int
		found      existence
	}{
		{"/m:one[k='7']", 1, exists},
		{"/m:one[k='x']", 0, missing},
		{"/m:two[j='j'][k='7.00']", 1, exists},
		{"/m:two[k='7'][j='j']", 1, exists},
		{"/m:two[j='x'][k='7']", 0, missing},
		{"/m:ll[.='7']", 1, exists},
		{"/m:state[7]", 1, exists},
		{"/m:state[51]", 0, missing},
		{"/m:state[99999999999999999999]", 0, missing},
		{"/m:open[k=\"/m:one[k='7']\"]", 1, exists},
		{"/m:open[k=\"/far:one[k='7']\"]", 1, missing},
	} {
		t.Run(tc.path, func(t *testing.T) {
			doc := fmt.Sprintf(`{"m:one":[%s],"m:two":[%s],"m:ll":[%s],"m:open":[%s],"m:state":[%s],"m:ref":[%q]}`,
				entries(`{"k":"%d"}`), entries(`{"j":"j","k":"%d"}`), entries(`"%d"`),
				`{"k":"/far:x"},`+entries(`{"k":"/m:one[k='%d']"}`), entries(`{"x":"%d"}`), tc.path)
			tree, err := ParseModules(mods, FormatJSONIETF, []byte(doc))
			if err != nil {
				t.Fatal(err)
			}
			v, err := tree.view(false)
			if err != nil {
				t.Fatal(err)
			}
			refs := v.root.childrenNamed(nodeKey{module: "m", name: "ref"})
			if len(refs) != 1 || refs[0].details().path == nil {
				t.Fatalf("not a path: %v", refs)
			}
			path := refs[0].details().path
			if got := len(v.candidates(v.root, path.nodes[0])); got != tc.candidates {
				t.Errorf("got %d candidates, want %d", got, tc.candidates)
			}
			if got, _, err := v.locate(v.root, path.nodes); err != nil || got != tc.found {
				t.Errorf("got %d, %v, want %d", got, err, tc.found)
			}
		})
	}
}

// More texts than fewNodes for a key are looked up, too. Before, all entries were compared,
// so the time for many such references grew with the square of the number of entries.
func TestLookupOfManyTexts(t *testing.T) {
	const n = 200
	entries := make([]string, n)
	for i := range entries {
		entries[i] = fmt.Sprintf(`{"k":"/m:l[k='%d']","s":"%d"}`, i, i%2)
	}
	tree, err := ParseModules(moduleOf(t, `list l {key k; leaf k {type union {type instance-identifier {require-instance false;} type string;}} leaf s {type string;}}`),
		FormatJSONIETF, []byte(`{"m:l":[`+strings.Join(entries, ",")+`]}`))
	if err != nil {
		t.Fatal(err)
	}
	v, err := tree.view(false)
	if err != nil {
		t.Fatal(err)
	}
	nodes := v.root.childrenNamed(nodeKey{module: "m", name: "l"})
	place := func(name string) leafPlace { return leafPlace{name: nodeKey{module: "m", name: name}} }
	texts := func(format string, count int) *textSet {
		out := &textSet{}
		for i := range count {
			out.texts = append(out.texts, fmt.Sprintf(format, i))
		}
		return out
	}
	for name, tc := range map[string]struct {
		k, s *textSet
		want int
	}{
		"one":                          {texts("/m:l[k='%d']", 1), nil, 1},
		"more than fewNodes":           {texts("/m:l[k='%d']", 3*fewNodes), nil, 3 * fewNodes},
		"none":                         {texts("%d", 3*fewNodes), nil, 0},
		"many at one place, one other": {texts("/m:l[k='%d']", 3*fewNodes), texts("%d", 1), 3 * fewNodes / 2},
		"more than nodes":              {texts("/m:l[k='%d']", 2*n), texts("%d", 1), n / 2}, // k makes no difference
	} {
		t.Run(name, func(t *testing.T) {
			s := &nodeSet{nodes: nodes, places: []leafPlace{place("k"), place("s")}}
			got := v.withTexts(s, []*textSet{tc.k, tc.s})
			if len(got) != tc.want {
				t.Errorf("got %d nodes, want %d", len(got), tc.want)
			}
			if !slices.IsSortedFunc(got, func(a, b *xnode) int { return cmp.Compare(a.order, b.order) }) {
				t.Error("not in document order")
			}
		})
	}
}
