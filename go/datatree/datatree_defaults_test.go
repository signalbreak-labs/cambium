// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree_test

import (
	"cmp"
	"fmt"
	"strings"
	"testing"

	"github.com/signalbreak-labs/cambium/go/datatree"
)

// A default can change what a condition of another default or the member of a union
// sees, and so can an empty container that ApplyDefaults drops. The result is valid,
// does not depend on the order of the statements, and a second call changes nothing.
func TestApplyDefaultsIsFinal(t *testing.T) {
	const number = `type union {type leafref {path /m:dec;} type string;}`
	for name, tc := range map[string]struct {
		statements []string
		format     datatree.Format
		doc        string
		out        string // with the members in the order of their names
	}{
		"value that a default changes": {
			[]string{
				`leaf dec {type decimal64 {fraction-digits 2;} default 2.5;}`, `leaf w {` + number + `}`,
				`leaf before {type string; default b; when "../w = '2.5'";}`, `leaf after {type string; default a; when "../w = '2.50'";}`,
			},
			datatree.FormatJSONIETF, `{"m:w":"2.50"}`, `{"m:before":"b","m:dec":"2.5","m:w":"2.5"}`,
		},
		"container that is dropped": {
			[]string{
				`choice c {default two; case one {container a {leaf x {type string;}}} case two {leaf b {type string;}}}`,
				`leaf u {type union {type instance-identifier; type string;}}`,
				`leaf v {type string; default v; when "../a";}`, `leaf w {type string; default w; when "not(../a)";}`,
			},
			datatree.FormatXML, `<a xmlns="urn:m"/><u xmlns="urn:m" xmlns:q="urn:m">/q:a</u>`, `{"m:u":"/q:a","m:w":"w"}`,
		},
		"conditions on defaults": {
			[]string{
				`leaf a {type string; default a;}`, `leaf b {type string; default b; when "../a";}`,
				`leaf c {type string; default c; when "not(../b)";}`, `leaf d {type string; default d; when "not(../c)";}`,
			},
			datatree.FormatJSONIETF, `{}`, `{"m:a":"a","m:b":"b","m:d":"d"}`,
		},
		"condition on a default leaf-list": {
			[]string{
				`leaf-list a {type string; default a; default b; when "../b";}`, `leaf b {type string; default b;}`, `leaf c {type string; default c; when "count(../a) = 2";}`,
			},
			datatree.FormatJSONIETF, `{}`, `{"m:a":["a","b"],"m:b":"b","m:c":"c"}`,
		},
		"condition on the text of a container": {
			[]string{
				`container c {leaf a {type string; default a; when "not(../../b)";} leaf d {type string; default d;}}`, `leaf b {type string; default b;}`,
				`leaf e {type string; default e; when "../c = 'ad'";}`, `leaf f {type string; default f; when "../c = 'd'";}`,
				`leaf g {type string; default g; when "count(../c//node()) = 2 and ../c/node()[1] = 'd'";}`,
			},
			datatree.FormatJSONIETF, `{"m:c":{}}`, `{"m:b":"b","m:c":{"d":"d"},"m:f":"f","m:g":"g"}`,
		},
		// The default of dec or up decides the member types, and so also what the conditions see.
		"conditions on values that a default changes": {
			[]string{
				`leaf dec {type decimal64 {fraction-digits 2;} default 2.5; when "../on";}`, `leaf on {type string; default on;}`, `leaf w {` + number + `}`,
				`leaf a {type string; default a; when "string(../w) = '2.5'";}`, `leaf b {type string; default b; when "../w/node()[. = '2.5']";}`,
			},
			datatree.FormatJSONIETF, `{"m:w":"2.50"}`, `{"m:a":"a","m:b":"b","m:dec":"2.5","m:on":"on","m:w":"2.5"}`,
		},
		"functions on values that a default changes": {
			[]string{
				`identity base; identity up {base base;} leaf up {type bits {bit up;} default up;}`, `leaf v {type union {type leafref {path /m:up;} type identityref {base base;}}}`,
				`leaf a {type string; default a; when "bit-is-set(../v, 'up')";}`, `leaf b {type string; default b; when "derived-from(../v, 'm:base')";}`,
			},
			datatree.FormatJSONIETF, `{"m:v":"up"}`, `{"m:a":"a","m:up":"up","m:v":"up"}`,
		},
		"condition on a value that a default makes empty": {
			[]string{
				`leaf none {type bits {bit up;} default "";}`, `leaf v {type union {type leafref {path /m:none;} type string;}}`,
				`leaf a {type string; default a; when "../v/node()";}`, `leaf b {type string; default b; when "count(../v//node()) = 0";}`, `leaf c {type string; default c; when "../v";}`,
			},
			datatree.FormatJSONIETF, `{"m:v":" "}`, `{"m:b":"b","m:c":"c","m:none":"","m:v":""}`,
		},
		"not in use, with a value that depends on the tree": {
			[]string{
				`leaf dec {type decimal64 {fraction-digits 2;} default 2.5; when "../w";}`, `leaf w {` + number + ` default "2.50"; when "../on";}`, `leaf on {type string;}`,
				`identity base; identity up {base base;} leaf id {type union {type enumeration {enum up;} type identityref {base base;}} default "m:up"; when "../on";}`,
				`leaf p {type union {type leafref {path /m:w;} type string;} default "2.50";}`,
			},
			datatree.FormatJSONIETF, `{}`, `{"m:p":"2.50"}`,
		},
		"given leaf-list without values": {
			[]string{`leaf-list a {type string; default a; when "../on";}`, `leaf-list b {type string;}`, `leaf-list c {type string; default c;}`, `leaf on {type string;}`},
			datatree.FormatJSONIETF, `{"m:a":[],"m:b":[],"m:c":[]}`, `{"m:a":[],"m:b":[],"m:c":["c"]}`,
		},
		// RFC 7950 section 7.21.5 does not allow conditions that depend on each other. What
		// depends on such a circle does not settle either.
		"circle of conditions": {
			[]string{
				`leaf a {type string; default a; when "not(../b)";}`, `leaf b {type string; default b; when "not(../a)";}`,
				`leaf c {type string; default c; when "not(../a)";}`, `leaf d {type string; default d; when "../b";}`,
			},
			datatree.FormatJSONIETF, `{}`, `{}`,
		},
		"circle of conditions that agree": {
			[]string{`leaf a {type string; default a; when "../b";}`, `leaf b {type string; default b; when "../a";}`},
			datatree.FormatJSONIETF, `{}`, `{}`,
		},
		"circle through a value": {
			[]string{
				`leaf dec {type decimal64 {fraction-digits 2;} default 2.5; when "../w = '2.50'";}`, `leaf w {` + number + `}`,
				`leaf before {type string; default b; when "../w = '2.5'";}`, `leaf after {type string; default a; when "../w = '2.50'";}`,
			},
			datatree.FormatJSONIETF, `{"m:w":"2.50"}`, `{"m:w":"2.50"}`,
		},
		"two circles": {
			[]string{
				`leaf a {type string; default a; when "not(../a2)";}`, `leaf a2 {type string; default a; when "not(../a)";}`,
				`leaf b {type string; default b; when "not(../a) and not(../b2)";}`, `leaf b2 {type string; default b; when "not(../a) and not(../b)";}`,
			},
			datatree.FormatJSONIETF, `{}`, `{}`,
		},
		"circle in one of the entries": {
			[]string{`list l {key k; leaf k {type string;} leaf on {type string;}
  leaf a {type string; default a; when "../on or not(../b)";} leaf b {type string; default b; when "not(../a)";}}`},
			datatree.FormatJSONIETF, `{"m:l":[{"k":"1"},{"k":"2","on":"x"}]}`, `{"m:l":[{"k":"1"},{"k":"2","on":"x","a":"a"}]}`,
		},
		"values of a leaf-list": {
			[]string{`leaf dec {type decimal64 {fraction-digits 2;} default 2.5;}`, `leaf-list l {` + number + ` default "2.50"; default "1.50";}`},
			datatree.FormatJSONIETF, `{}`, `{"m:dec":"2.5","m:l":["1.50","2.5"]}`,
		},
		"equal values of a leaf-list": {
			[]string{`leaf dec {type decimal64 {fraction-digits 2;} default 2.5;}`, `leaf-list l {` + number + ` default x; default "2.50"; default "2.5";}`, `leaf c {type string; default c; when "count(../l) = 2";}`},
			datatree.FormatJSONIETF, `{}`, `{"m:c":"c","m:dec":"2.5","m:l":["x","2.5"]}`,
		},
		"path to a default": {
			[]string{`leaf a {type string; default a; when "../p";}`, `leaf p {type instance-identifier; default "/m:a";}`},
			datatree.FormatJSONIETF, `{}`, `{"m:a":"a","m:p":"/m:a"}`,
		},
		"key of a path": {
			[]string{
				`leaf dec {type decimal64 {fraction-digits 2;} default 2.5;}`, `list l {key k; leaf k {` + number + `}}`,
				`leaf p {type instance-identifier; default "/m:l[m:k='2.50']";}`,
			},
			datatree.FormatJSONIETF, `{"m:l":[{"k":"2.50"}]}`, `{"m:dec":"2.5","m:l":[{"k":"2.5"}],"m:p":"/m:l[k='2.5']"}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			permutations(tc.statements, func(statements []string) {
				mods := unionModule(t, strings.Join(statements, " "))
				tree := parseModules(t, mods, tc.format, tc.doc)
				for _, call := range []string{"first", "second", "third"} {
					if err := tree.ApplyDefaults(); err != nil {
						t.Fatal(err)
					}
					got, _ := serializeTree(t, tree)
					if got = sortedMembers(t, got); got != tc.out {
						t.Errorf("%v: %s call: got %s, want %s", statements, call, got, tc.out)
					}
					checkTree(t, tree, "")
				}
			})
		})
	}
}

// A leaf that a condition cannot select makes no difference for it, wherever the leaf is.
func TestApplyDefaultsWithoutLeavesOfNoUse(t *testing.T) {
	const ids = "identity base; identity up {base base;} "
	const box = "container box {leaf x {type string;}} "
	const b = `leaf b {type string; default two; when "not(derived-from(../w, 'm:base'))";} `
	const w = "leaf w {type union {type leafref {path /m:a;} type identityref {base base;}}} "
	for _, expr := range []string{
		"count(../*/x) = 1", "count(../*/./x) = 1", "count(../*[x][1]/x) = 1", "count(../*[./x][1]/x) = 1", "../*[x][1]/x = 'ok'", "count(../*[x][1]) = 1",
	} {
		a := `leaf a {type string; default up; when "` + expr + `";} `
		for _, body := range []string{b + box + a + w, box + b + a + w, w + a + box + b, w + a + b + box} {
			tree := parseModules(t, unionModule(t, ids+body), datatree.FormatJSONIETF, `{"m:box":{"x":"ok"},"m:w":"up"}`)
			if err := tree.ApplyDefaults(); err != nil {
				t.Fatal(err)
			}
			got, _ := serializeTree(t, tree)
			for _, want := range []string{`"m:a":"up"`, `"m:b":"two"`} {
				if !strings.Contains(got, want) {
					t.Errorf("%s: %s: got %s, want it to have %s", expr, body, got, want)
				}
			}
		}
	}
}

// Validate evaluates must, when, leafref, and instance-identifier constraints
// against active defaults and absent non-presence containers without mutating
// the tree. Applying those defaults yields the same verdicts.
func TestApplyDefaultsAgainstGivenData(t *testing.T) {
	for name, tc := range map[string]struct{ body, doc, out, want string }{
		"when": {
			`leaf a {type string; default a;} leaf b {type string; when "not(../a)";}`,
			`{"m:b":"x"}`, `{"m:a":"a","m:b":"x"}`, "when condition",
		},
		"dropped container": {
			`choice c {default two; case one {container a {leaf x {type string;}}} case two {leaf b {type string; default q;}}} leaf r {type instance-identifier;}`,
			`{"m:a":{},"m:r":"/m:a"}`, `{"m:b":"q","m:r":"/m:a"}`, "non-existent instance",
		},
	} {
		t.Run(name, func(t *testing.T) {
			tree := parseModules(t, unionModule(t, tc.body), datatree.FormatJSONIETF, tc.doc)
			checkTree(t, tree, tc.want)
			if got, _ := serializeTree(t, tree); got != tc.doc {
				t.Errorf("Validate mutated tree: got %s, want %s", got, tc.doc)
			}
			if err := tree.ApplyDefaults(); err != nil {
				t.Fatal(err)
			}
			if got, _ := serializeTree(t, tree); got != cmp.Or(tc.out, tc.doc) {
				t.Errorf("got %s, want %s", got, tc.out)
			}
			checkTree(t, tree, tc.want)
		})
	}
}

// Each condition depends on the default before it.
func TestApplyDefaultsLongChain(t *testing.T) {
	const n = 60
	var body, want strings.Builder
	body.WriteString(`leaf a0 {type string; default x;}`)
	want.WriteString(`{"m:a0":"x"`)
	for i := 1; i < n; i++ {
		fmt.Fprintf(&body, ` leaf a%d {type string; default x; when "not(../a%d)";}`, i, i-1)
		if i%2 == 0 {
			fmt.Fprintf(&want, `,"m:a%d":"x"`, i)
		}
	}
	tree := parseModules(t, unionModule(t, body.String()), datatree.FormatJSONIETF, `{}`)
	if err := tree.ApplyDefaults(); err != nil {
		t.Fatal(err)
	}
	if got, _ := serializeTree(t, tree); got != want.String()+"}" {
		t.Errorf("got %s, want %s", got, want.String()+"}")
	}
	checkTree(t, tree, "")
}

// Circles of different length, in which one default after the other comes and goes. It
// would take 30030 rounds until all of them are at the start again.
func TestApplyDefaultsManyCircles(t *testing.T) {
	var body strings.Builder
	for _, n := range []int{3, 5, 7, 11, 13} {
		fmt.Fprintf(&body, ` leaf c%d_0 {type string; default x; when "not(../c%[1]d_%d)";}`, n, n-1)
		for i := 1; i < n; i++ {
			fmt.Fprintf(&body, ` leaf c%d_%d {type string; default x; when "../c%[1]d_%[3]d";}`, n, i, i-1)
		}
	}
	tree := parseModules(t, unionModule(t, body.String()+` leaf d {type string; default x;} leaf e {type string; default x; when "../d";}`), datatree.FormatJSONIETF, `{}`)
	if err := tree.ApplyDefaults(); err != nil {
		t.Fatal(err)
	}
	if got, _ := serializeTree(t, tree); got != `{"m:d":"x","m:e":"x"}` {
		t.Errorf("got %s", got)
	}
}
