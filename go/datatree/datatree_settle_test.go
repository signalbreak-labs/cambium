// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree_test

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
	"github.com/signalbreak-labs/cambium/go/datatree"
)

// Which member of a union a value has is settled once for the whole tree. These tests
// look at the same settled value from all sides: comparisons, constraints, and output.

// checkStable parses a document and checks its JSON_IETF form, now and after each of
// two validations, and that both encodings of the result are read as the same tree.
// want is a part of the only violation, or empty if the document is valid.
func checkStable(t *testing.T, mods []cambium.Module, f datatree.Format, doc, out, want string) {
	t.Helper()
	tree := parseModules(t, mods, f, doc)
	for _, when := range []string{"Parse", "first Validate", "second Validate"} {
		if got, _ := serializeTree(t, tree); got != out {
			t.Errorf("after %s: got %s, want %s", when, got, out)
		}
		if err := tree.Validate(); (err == nil) != (want == "") {
			t.Errorf("after %s: got %v, want %q", when, err, want)
		}
	}
	checkViolation(t, mods, f, doc, want)
	jsonOut, xmlOut := serializeTree(t, tree)
	for f, text := range map[datatree.Format]string{datatree.FormatJSONIETF: jsonOut, datatree.FormatXML: xmlOut} {
		checkViolation(t, mods, f, text, want)
		if again, _ := serializeTree(t, parseModules(t, mods, f, text)); again != out {
			t.Errorf("%s is read as %s, want %s", text, again, out)
		}
	}
}

// The value of a key in an instance-identifier is what it would be in the key itself.
func TestSettledKeyInPath(t *testing.T) {
	const body = `
 identity base; identity up {base base;}
 typedef num {type union {type leafref {path /m:d;} type string;}}
 typedef name {type union {type leafref {path /m:id;} type string;}}
 leaf d {type decimal64 {fraction-digits 2;}}
 leaf id {type identityref {base base;}}
 list l {key k; leaf k {type num;} leaf v {type string;}}
 list n {key k; leaf k {type name;}}
 list row {key k; leaf k {type union {type leafref {path ../m:own;} type string;}} leaf own {type decimal64 {fraction-digits 2;}}}
 list two {key "a b"; leaf a {type num;} leaf b {type name;}}
 leaf-list ll {type num;}
 leaf-list r {type instance-identifier; ordered-by user;}
 leaf-list any {type instance-identifier {require-instance false;} ordered-by user;}
 leaf-list u {type union {type instance-identifier; type string;} ordered-by user;}
 list i {key k; leaf k {type instance-identifier;} ordered-by user;}
 list q {key id; unique v; leaf id {type string;} leaf v {type instance-identifier;}}
 leaf ref {type leafref {path /m:r;}}
 leaf deep {type instance-identifier;}
 leaf text {type string;}`
	const duplicate = "duplicate leaf-list value"
	mods := unionModule(t, body)
	for name, tc := range map[string]struct{ doc, out, want string }{
		"two forms of one number": {
			`{"m:d":"2.5","m:l":[{"k":"2.5"}],"m:r":["/m:l[k='2.5']","/m:l[k='2.50']"]}`,
			`{"m:d":"2.5","m:l":[{"k":"2.5"}],"m:r":["/m:l[k='2.5']","/m:l[k='2.5']"]}`, duplicate,
		},
		"two texts": {`{"m:l":[{"k":"2.5"},{"k":"2.50"}],"m:r":["/m:l[k='2.5']","/m:l[k='2.50']"]}`, "", ""},
		"no such entry": {
			`{"m:d":"2.5","m:any":["/m:l[k='2.5']","/m:l[k='2.50']"]}`,
			`{"m:d":"2.5","m:any":["/m:l[k='2.5']","/m:l[k='2.5']"]}`, duplicate,
		},
		"no such entry, two texts": {`{"m:any":["/m:l[k='2.5']","/m:l[k='2.50']"]}`, "", ""},
		"no such child": {
			`{"m:d":"2.5","m:l":[{"k":"2.5"}],"m:any":["/m:l[k='2.5']/v","/m:l[k='2.50']/v"]}`,
			`{"m:d":"2.5","m:l":[{"k":"2.5"}],"m:any":["/m:l[k='2.5']/v","/m:l[k='2.5']/v"]}`, duplicate,
		},
		"each entry has its own number": {
			`{"m:row":[{"k":"1.50","own":"1.5"},{"k":"2.50"}],"m:r":["/m:row[k='1.50']","/m:row[k='1.5']","/m:row[k='2.50']"]}`,
			`{"m:row":[{"k":"1.5","own":"1.5"},{"k":"2.50"}],"m:r":["/m:row[k='1.5']","/m:row[k='1.5']","/m:row[k='2.50']"]}`, duplicate,
		},
		"value of a leaf-list": {
			`{"m:d":"2.5","m:ll":["2.50"],"m:r":["/m:ll[.='2.50']","/m:ll[.='2.5']"]}`,
			`{"m:d":"2.5","m:ll":["2.5"],"m:r":["/m:ll[.='2.5']","/m:ll[.='2.5']"]}`, duplicate,
		},
		"in a union": {
			`{"m:d":"2.5","m:l":[{"k":"2.5"}],"m:u":["/m:l[k='2.5']","/m:l[k='2.50']"]}`,
			`{"m:d":"2.5","m:l":[{"k":"2.5"}],"m:u":["/m:l[k='2.5']","/m:l[k='2.5']"]}`, duplicate,
		},
		"list key": {
			`{"m:d":"2.5","m:l":[{"k":"2.5"}],"m:i":[{"k":"/m:l[k='2.5']"},{"k":"/m:l[k='2.50']"}]}`,
			`{"m:d":"2.5","m:l":[{"k":"2.5"}],"m:i":[{"k":"/m:l[k='2.5']"},{"k":"/m:l[k='2.5']"}]}`, "duplicate key",
		},
		"unique": {
			`{"m:d":"2.5","m:l":[{"k":"2.5"}],"m:q":[{"id":"1","v":"/m:l[k='2.5']"},{"id":"2","v":"/m:l[k='2.50']"}]}`,
			`{"m:d":"2.5","m:l":[{"k":"2.5"}],"m:q":[{"id":"1","v":"/m:l[k='2.5']"},{"id":"2","v":"/m:l[k='2.5']"}]}`, "unique constraint",
		},
		"leafref": {
			`{"m:d":"2.5","m:l":[{"k":"2.5"}],"m:r":["/m:l[k='2.50']"],"m:ref":"/m:l[k='2.5']"}`,
			`{"m:d":"2.5","m:l":[{"k":"2.5"}],"m:r":["/m:l[k='2.5']"],"m:ref":"/m:l[k='2.5']"}`, "",
		},
		"leafref to another text": {
			`{"m:l":[{"k":"2.50"},{"k":"2.5"}],"m:r":["/m:l[k='2.50']"],"m:ref":"/m:l[k='2.5']"}`, "", "leafref value",
		},
		"string that is also an identity": {`{"m:n":[{"k":"up"}],"m:r":["/m:n[k='up']"]}`, "", ""},
		"identity": {
			`{"m:id":"up","m:n":[{"k":"up"}],"m:r":["/m:n[k='up']"]}`,
			`{"m:id":"up","m:n":[{"k":"up"}],"m:r":["/m:n[k='m:up']"]}`, "",
		},
		"two keys": {
			`{"m:d":"1.5","m:two":[{"a":"1.50","b":"up"}],"m:r":["/m:two[b='up'][a='1.500']","/m:two[b='up'][a='1.50']"]}`,
			`{"m:d":"1.5","m:two":[{"a":"1.5","b":"up"}],"m:r":["/m:two[b='up'][a='1.500']","/m:two[b='up'][a='1.5']"]}`, "non-existent instance",
		},
		"path in a key": {
			`{"m:d":"2.5","m:l":[{"k":"2.5"}],"m:i":[{"k":"/m:l[k='2.5']"}],"m:deep":"/m:i[k=\"/m:l[k='2.50']\"]"}`,
			`{"m:d":"2.5","m:l":[{"k":"2.5"}],"m:i":[{"k":"/m:l[k='2.5']"}],"m:deep":"/m:i[k=\"/m:l[k='2.5']\"]"}`, "",
		},
	} {
		t.Run(name, func(t *testing.T) {
			checkStable(t, mods, datatree.FormatJSONIETF, tc.doc, cmp.Or(tc.out, tc.doc), tc.want)
		})
	}

	load := func(t *testing.T, must string) []cambium.Module {
		return unionModule(t, body+fmt.Sprintf(` leaf z {type string; must %q;}`, must))
	}
	checkXPath(t, load, datatree.FormatJSONIETF, `{"m:d":"2.5","m:l":[{"k":"2.5"}],"m:deep":"/m:l[k='2.50']","m:text":"2.500","m:z":"z"}`, []xpathCase{
		{`../deep = "/m:l[m:k='2.5']"`, "true"},
		{`../deep = "/m:l[m:k='2.50']"`, "true"},
		{`../deep = "/m:l[m:k='2.51']"`, "false"},
		{`string(../deep) = "/m:l[m:k='2.50']"`, "true"},
		{`../deep = concat("/m:l[m:k='", substring(../text, 1, 4), "']")`, "true"},
		{`../deep = concat("/m:l[m:k='", ../text, "']")`, "false"}, // too many digits for a number
	})
	checkXPath(t, load, datatree.FormatJSONIETF, `{"m:l":[{"k":"2.5"},{"k":"2.50"}],"m:deep":"/m:l[k='2.50']","m:text":"2.50","m:z":"z"}`, []xpathCase{
		{`../deep = "/m:l[m:k='2.5']"`, "false"},
		{`../deep = "/m:l[m:k='2.50']"`, "true"},
		{`string(../deep) = "/m:l[m:k='2.5']"`, "false"},
		{`../deep = concat("/m:l[m:k='", ../text, "']")`, "true"},
	})
}

// The key keeps the prefix of the document as a part of the string, so the path to it
// must do so too.
func TestSettledKeyInXMLPath(t *testing.T) {
	mods := unionModule(t, `leaf a {type string;}
 list l {key k; leaf k {type union {type instance-identifier; type string;}}}
 leaf r {type instance-identifier;}`)
	const doc = `<l xmlns="urn:m"><k xmlns:q="urn:m">/q:a</k></l><r xmlns="urn:m" xmlns:q="urn:m">/q:l[q:k='/q:a']</r>`
	checkStable(t, mods, datatree.FormatXML, doc, `{"m:l":[{"k":"/q:a"}],"m:r":"/m:l[k='/q:a']"}`, "")
	checkStable(t, mods, datatree.FormatXML, `<a xmlns="urn:m">1</a>`+doc, `{"m:a":"1","m:l":[{"k":"/m:a"}],"m:r":"/m:l[k='/m:a']"}`, "")
}

// A leafref to a union has the value as the leaf has it that it refers to. So a member
// that needs an instance there needs it here too.
func TestLeafRefToUnionKeepsCondition(t *testing.T) {
	const d = `leaf d {type bits {bit up;}} leaf c {type union {type leafref {path /m:d;} type string;}} `
	const alike = ` must "bit-is-set(., 'up') = bit-is-set(/m:c, 'up')"; `
	for name, tc := range map[string]struct{ body, doc string }{
		"direct":          {d + `leaf r {type union {type leafref {path /m:c;} type string;}` + alike + `}`, `"m:c":"up","m:r":"up"`},
		"without a union": {d + `leaf r {type leafref {path /m:c;}` + alike + `}`, `"m:c":"up","m:r":"up"`},
		"in a nested one": {d + `leaf r {type union {type union {type leafref {path /m:c;}} type string;}` + alike + `}`, `"m:c":"up","m:r":"up"`},
		"leafref chain":   {d + `leaf b {type leafref {path /m:c;}} leaf r {type union {type leafref {path /m:b;} type string;}` + alike + `}`, `"m:b":"up","m:c":"up","m:r":"up"`},
		"chain of unions": {d + `leaf b {type union {type leafref {path /m:c;} type string;}} leaf r {type union {type leafref {path /m:b;} type string;}` + alike + `}`, `"m:b":"up","m:c":"up","m:r":"up"`},
		"in a typedef":    {d + `typedef t {type leafref {path /m:c;}} leaf r {type union {type t; type string;}` + alike + `}`, `"m:c":"up","m:r":"up"`},
		"in a leaf-list":  {d + `leaf-list r {type union {type leafref {path /m:c;} type string;}` + alike + `}`, `"m:c":"up","m:r":["up"]`},
		"needs a node":    {`leaf d {type string;} leaf c {type union {type instance-identifier; type string;}} leaf r {type union {type leafref {path /m:c;} type string;} must "(. = '/m:d ') = (/m:c = '/m:d ')";}`, `"m:c":"/m:d","m:r":"/m:d"`},
		"own instance":    {d + `list l {key k; leaf k {type string;} leaf d {type bits {bit up;}} leaf c {type union {type leafref {path ../m:d;} type string;}}} leaf a {type string;} leaf r {type union {type leafref {path "/m:l[m:k=current()/../m:a]/m:c";} type leafref {path /m:c;} type string;}` + alike + `}`, `"m:a":"a","m:c":"up","m:l":[{"k":"b","d":"up","c":"up"}],"m:r":"up"`},
	} {
		t.Run(name, func(t *testing.T) {
			for id, doc := range map[string]string{
				"no instance": `{` + tc.doc + `}`,
				"instance":    `{"m:d":"up",` + tc.doc + `}`,
			} {
				tree := parseModules(t, unionModule(t, tc.body), datatree.FormatJSONIETF, doc)
				if err := tree.Validate(); err != nil {
					t.Errorf("%s: %v", id, err)
				}
			}
		})
	}
}

// Of two leaves with the same text, one can have the member that a value needs, and the
// other one not.
func TestLeafRefToUnionInOwnEntry(t *testing.T) {
	load := func(t *testing.T, must string) []cambium.Module {
		return unionModule(t, `list l {key k; leaf k {type string;} leaf d {type bits {bit up;}}
  leaf c {type union {type leafref {path ../m:d;} type string;}}}
 leaf r {type union {type leafref {path /m:l/m:c;} type string;}}
 leaf z {type string; must `+fmt.Sprintf("%q", must)+`;}`)
	}
	for doc, want := range map[string]string{
		`{"m:l":[{"k":"1","c":"up"},{"k":"2","c":"up"}],"m:r":"up","m:z":"z"}`:           "false",
		`{"m:l":[{"k":"1","c":"up"},{"k":"2","d":"up","c":"up"}],"m:r":"up","m:z":"z"}`:  "true",
		`{"m:l":[{"k":"1","c":"up"},{"k":"2","d":"up"}],"m:r":"up","m:z":"z"}`:           "false",
		`{"m:l":[{"k":"1","d":"up","c":"up"},{"k":"2","c":"up"}],"m:r":"up","m:z":"z"}`:  "true",
		`{"m:l":[{"k":"1","d":"up","c":"up"},{"k":"2","c":"up"}],"m:r":"off","m:z":"z"}`: "false",
	} {
		checkXPath(t, load, datatree.FormatJSONIETF, doc, []xpathCase{{"bit-is-set(../r, 'up')", want}})
	}
}

// A value that depends on a circle is not in it. It is settled after the circle.
func TestSettledAfterCircle(t *testing.T) {
	const noMember = "matches no union member type"
	list := []string{`list l {key k; leaf k {type string;} leaf d {type decimal64 {fraction-digits 2;}} leaf e {type string;}}`}
	const a = `leaf a {type union {type leafref {path "/m:l[m:k=current()/../m:a]/m:d";} type string;}}`
	const u = `leaf u {type union {type leafref {path "/m:l[m:k=current()/../m:a]/m:e";} type boolean;}}`
	const rows = `"m:l":[{"k":"1.0","d":"1.0"},{"k":"1.00","e":"x"}]`
	for name, tc := range map[string]struct {
		statements     []string
		doc, out, want string
	}{
		"needs what the circle has": {
			append(list, a, u), `{` + rows + `,"m:a":"1.00","m:u":"x"}`, `{"m:a":"1.0",` + rows + `,"m:u":"x"}`, noMember,
		},
		// The number is ruled out, so no key is the same as q.
		"needs another value of its own": {
			[]string{
				`leaf d {type decimal64 {fraction-digits 2;}}`, `leaf q {type string;}`,
				`list l {key k; leaf k {type union {type leafref {path /m:d;} type leafref {path "/m:l[m:k=current()/../../m:q]/m:x";}}} leaf x {type string;}}`,
			},
			`{"m:l":[{"k":"5.00","x":"5.00"}],"m:q":"5.0"}`, `{"m:l":[{"k":"5.00","x":"5.00"}],"m:q":"5.0"}`, noMember,
		},
		"has a later member": {
			append(list, a, `leaf u {type union {type leafref {path "/m:l[m:k=current()/../m:a]/m:d";} type string;}}`),
			`{"m:l":[{"k":"1.0","d":"1.0"},{"k":"1.00","d":"3.0"}],"m:a":"1.00","m:u":"3.00"}`,
			`{"m:a":"1.0","m:l":[{"k":"1.0","d":"1.0"},{"k":"1.00","d":"3.0"}],"m:u":"3.00"}`, "",
		},
		"two steps after it": {
			append(list, a, u, `leaf w {type union {type leafref {path /m:u;} type boolean;}}`),
			`{"m:l":[{"k":"1.0","d":"1.0","e":"y"}],"m:a":"1.00","m:u":"y","m:w":"y"}`,
			`{"m:a":"1.0","m:l":[{"k":"1.0","d":"1.0","e":"y"}],"m:u":"y","m:w":"y"}`, "",
		},
		"no entry for the circle": {
			append(list, a), `{"m:l":[{"k":"2.0","d":"2.0"}],"m:a":"1.00"}`, `{"m:a":"1.00","m:l":[{"k":"2.0","d":"2.0"}]}`, "",
		},
		// b is in a circle of its own once a is settled.
		"circle after a circle": {
			append(list, a, `leaf b {type union {type leafref {path "/m:l[m:k=current()/../m:a]/m:d";} type leafref {path "/m:l[m:k=current()/../m:b]/m:d";} type string;}}`),
			`{"m:l":[{"k":"1.0","d":"1.0"},{"k":"2.0","d":"2.0"}],"m:a":"1.00","m:b":"2.00"}`,
			`{"m:a":"1.0","m:b":"2.0","m:l":[{"k":"1.0","d":"1.0"},{"k":"2.0","d":"2.0"}]}`, "",
		},
	} {
		t.Run(name, func(t *testing.T) {
			permutations(tc.statements, func(statements []string) {
				mods := unionModule(t, strings.Join(statements, " "))
				tree := parseModules(t, mods, datatree.FormatJSONIETF, tc.doc)
				for _, when := range []string{"Parse", "Validate"} {
					if got, _ := serializeTree(t, tree); sortedMembers(t, got) != tc.out {
						t.Errorf("%v: after %s: got %s, want %s", statements, when, sortedMembers(t, got), tc.out)
					}
					checkTree(t, tree, tc.want)
				}
				again, _ := serializeTree(t, tree)
				checkViolation(t, mods, datatree.FormatJSONIETF, again, tc.want)
			})
		})
	}
}

// A key in an instance-identifier means what it means in the entry that the path selects,
// also if the path itself is in a circle. Here the key is a string, as there is no leaf d.
func TestSettledKeyOfPathInCircle(t *testing.T) {
	const body = `leaf d {type decimal64 {fraction-digits 2;}}
 list t {key k; leaf k {type union {type leafref {path /m:d;} type string;}}}
 list two {key "j k"; leaf j {type union {type leafref {path /m:d;} type string;}} leaf k {type union {type leafref {path "/m:l[m:k=current()/../../m:b]/m:v";} type string;}}}
 list l {key k; leaf k {type string;} leaf v {type instance-identifier;}}
 leaf a {type union {type leafref {path "/m:l[m:k=current()/../m:a]/m:v";}}}
 leaf b {type union {type leafref {path "/m:l[m:k=current()/../m:c]/m:v";}}}
 leaf c {type union {type leafref {path "/m:l[m:k=current()/../m:b]/m:v";}}}
 list own {key k; leaf k {type union {type leafref {path "/m:o[m:k=current()/../../m:e]/m:d";} type string;}}}
 list o {key k; leaf k {type string;} leaf d {type decimal64 {fraction-digits 2;}}}
 leaf e {type instance-identifier {require-instance false;}}
 leaf z {type string; must "/m:a = /m:l[m:k=\"/m:t[k='2.50']\"]/m:v";}`
	const one = `"m:t":[{"k":"2.50"}],"m:l":[{"k":"/m:t[k='2.50']","v":"/m:t[k='2.50']"}]`
	const both = `"m:t":[{"k":"2.5"},{"k":"2.50"}],"m:l":[{"k":"/m:t[k='2.5']","v":"/m:t[k='2.5']"},{"k":"/m:t[k='2.50']","v":"/m:t[k='2.50']"}]`
	mods := unionModule(t, body)
	for name, doc := range map[string]string{
		"one entry":            `{` + one + `,"m:a":"/m:t[k='2.50']"}`,
		"two entries":          `{` + both + `,"m:a":"/m:t[k='2.50']"}`,
		"must":                 `{` + both + `,"m:a":"/m:t[k='2.50']","m:z":"1"}`,
		"circle of two leaves": `{` + both + `,"m:b":"/m:t[k='2.50']","m:c":"/m:t[k='2.50']"}`,
		// The key in e is a number if e has the text of the entry in o.
		"path that decides its own key": `{"m:own":[{"k":"x"}],"m:o":[{"k":"/m:own[k='2.5']","d":"2.5"}],"m:e":"/m:own[k='2.5']"}`,
		"other key in the circle":       `{"m:two":[{"j":"2.50","k":"x"}],"m:l":[{"k":"/m:two[j='2.50'][k='x']","v":"/m:two[j='2.50'][k='x']"}],"m:b":"/m:two[j='2.50'][k='x']","m:c":"/m:two[j='2.50'][k='x']"}`,
	} {
		t.Run(name, func(t *testing.T) { checkStable(t, mods, datatree.FormatJSONIETF, doc, doc, "") })
	}
}

// The entries of q are all alike, so it makes no difference how many there are.
func TestSettleSameForManyNodes(t *testing.T) {
	mods := unionModule(t, `list t {key id; leaf id {type string;} leaf d {type decimal64 {fraction-digits 2;}}}
 list q {key i; leaf i {type string;} leaf v {type union {type leafref {path "/m:t[m:id=current()/../../m:l/m:u]/m:d";} type string;}}}
 list l {key i; unique u; leaf i {type string;} leaf u {type union {type leafref {path "/m:q/m:v";} type string;} default "5.00";}}`)
	for _, n := range []int{1, 8, 9, 40} {
		doc := fmt.Sprintf(`{"m:t":[{"id":"5.00","d":"5.0"}],"m:q":[%s],"m:l":[{"i":"1","u":"5.00"},{"i":"2"}]}`, repeated(`{"i":"%d","v":"5.00"}`, n))
		checkViolation(t, mods, datatree.FormatJSONIETF, doc, `unique constraint "u" is violated`)
	}
}

// The keys of l have no member type, so the paths in v and w name no valid entry.
func TestPathToInvalidKey(t *testing.T) {
	const number = `{"m:p":[{"j":"zzz","e":"up"}],"m:p2":[{"i":"up","d":"5.0"}],"m:l":[{"k":"#"}],"m:u":"up","m:w":"/m:l[k='#']"}`
	const path = `/m:l[k=\"/m:l[k='/m:id']\"]/x`
	statements := []string{
		`leaf u {type union {type leafref {path "/m:p[m:j=current()/../m:w]/m:e";} type identityref {base base;}}}`,
		`leaf w {type union {type instance-identifier; type uint8;}}`,
		`list l {key k; leaf k {type union {type leafref {path "/m:p2[m:i=current()/../../m:u]/m:d";} type boolean;}}}`,
	}
	for name, tc := range map[string]struct {
		statements []string
		doc        string
	}{
		"number":             {statements, strings.ReplaceAll(number, "#", "5.0")},
		"number, other form": {statements, strings.ReplaceAll(number, "#", "5.00")},
		"two entries": {
			[]string{
				`list l {key k; leaf k {type union {type leafref {path /m:l/m:w;}}} leaf w {type union {type instance-identifier;}} leaf x {type string;}}`,
				`leaf v {type instance-identifier;}`,
			},
			`{"m:l":[{"k":"/m:l[k='/m:id']","w":"` + path + `"},{"k":"/m:l[k='/m:id']","x":"x"}],"m:v":"` + path + `"}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			var want []string
			permutations(tc.statements, func(statements []string) {
				mods := unionModule(t, `identity base; identity up {base base;} leaf id {type string;}
 list p {key j; leaf j {type string;} leaf e {type string;}} list p2 {key i; leaf i {type string;} leaf d {type decimal64 {fraction-digits 2;}}} `+strings.Join(statements, " "))
				var invalid *datatree.ValidationError
				if err := parseModules(t, mods, datatree.FormatJSONIETF, tc.doc).Validate(); !errors.As(err, &invalid) {
					t.Fatalf("%v: got %v", statements, err)
				}
				got := slices.Sorted(slices.Values(invalid.Violations))
				if want == nil {
					want = got
				}
				all := strings.Join(got, "\n")
				if !slices.Equal(got, want) || !strings.Contains(all, "/w: ") || !strings.Contains(all, "/l[0]/k: ") {
					t.Errorf("%v: got %s, want %s", statements, all, strings.Join(want, "\n"))
				}
			})
		})
	}
}

// Each list refers to the one before it. To follow all ways from the last one to the first
// would not end in the time that a test has.
func TestLeafRefThroughManyUnions(t *testing.T) {
	const depth = 16
	var body, doc strings.Builder
	body.WriteString(`leaf v0 {type bits {bit up;}} list l0 {key k; leaf k {type string;} leaf v {type union {type leafref {path /m:v0;} type string;}}}`)
	for i := range depth {
		if i > 0 {
			fmt.Fprintf(&body, ` list l%d {key k; leaf k {type string;} leaf v {type union {type leafref {path /m:l%d/m:v;} type string;}}}`, i, i-1)
		}
		fmt.Fprintf(&doc, `,"m:l%d":[%s]`, i, repeated(`{"k":"%d","v":"up"}`, 8))
	}
	load := func(t *testing.T, must string) []cambium.Module {
		return unionModule(t, body.String()+fmt.Sprintf(` leaf z {type string; must %q;}`, must))
	}
	last := fmt.Sprintf(`bit-is-set(/m:l%d[1]/m:v, 'up')`, depth-1)
	checkXPath(t, load, datatree.FormatJSONIETF, `{`+doc.String()[1:]+`,"m:z":"z"}`, []xpathCase{{last, "false"}})
	checkXPath(t, load, datatree.FormatJSONIETF, `{"m:v0":"up"`+doc.String()+`,"m:z":"z"}`, []xpathCase{{last, "true"}})
}

// Many values can depend on each other in one long chain. Here each key is a number if
// the key of the next entry is not one.
func TestSettleLongChain(t *testing.T) {
	const n = 20000
	mods := unionModule(t, `list l {key k; leaf next {type string;} leaf d {type decimal64 {fraction-digits 2;}}
  leaf k {type union {type leafref {path "/m:l[m:k=current()/../m:next]/m:d";} type string;}}}`)
	var rows strings.Builder
	for i := range n {
		fmt.Fprintf(&rows, `,{"k":"%d.00","next":"%d.00","d":"%d.0"}`, i, i+1, max(i-1, 0))
	}
	tree := parseModules(t, mods, datatree.FormatJSONIETF, `{"m:l":[`+rows.String()[1:]+`]}`)
	if err := tree.Validate(); err != nil {
		t.Error(err)
	}
	got, _ := serializeTree(t, tree)
	if numbers := strings.Count(got, `.0","next"`); numbers != n/2 || !strings.Contains(got, `"k":"19998.0"`) {
		t.Errorf("%d keys are numbers, want %d", numbers, n/2)
	}
}

// The meaning of a value does not depend on the place of the leaf in the module, and it is
// the same after the output is read again.
func TestMeaningIsStable(t *testing.T) {
	const ids = "identity base; identity up {base base;} "
	const isIdentity = ` must "derived-from(., 'm:base')";`
	const s = "leaf s {type string {pattern up;}} "
	const list = "list l {key k; leaf k {type union {type leafref {path /m:s;} type identityref {base base;}}}} "
	const ref = "leaf r {type union {type instance-identifier; type boolean;}} "
	const noEntry = `{"m:s":"up","m:l":[{"k":"up"}],"m:r":"/m:l[k='m:up']"}`
	for name, tc := range map[string]struct{ body, doc, out, want string }{
		"key of another type, list first":      {ids + s + list + ref, noEntry, "", "matches no union member type"},
		"key of another type, reference first": {ids + s + ref + list, noEntry, `{"m:s":"up","m:r":"/m:l[k='m:up']","m:l":[{"k":"up"}]}`, "matches no union member type"},
		"key of each type": {
			ids + s + list + `leaf r {type instance-identifier;}`,
			`{"m:s":"up","m:l":[{"k":"m:up"},{"k":"up"}],"m:r":"/m:l[k='m:up']"}`, "", "",
		},
		"identity that the target of a leafref has": {
			ids + `leaf t {type union {type string {pattern 'm:up';} type identityref {base base;}}} leaf r {type leafref {path /m:t;}` + isIdentity + `}`,
			`{"m:t":"up","m:r":"m:up"}`, `{"m:t":"up","m:r":"up"}`, "",
		},
		"string that the target of a leafref has": {
			ids + `leaf t {type union {type string {pattern 'm:up';} type identityref {base base;}}} leaf r {type leafref {path /m:t;} must "not(derived-from(., 'm:base'))";}`,
			`{"m:t":"m:up","m:r":"m:up"}`, "", "",
		},
		"list that the own value selects": {
			ids + `list l {key k; leaf k {type string;} leaf s {type string;}} leaf v {type union {type leafref {path "/m:l[m:k=current()/../m:v]/m:s";} type identityref {base base;}}` + isIdentity + `}`,
			`{"m:l":[{"k":"up","s":"up"}],"m:v":"m:up"}`, "", "",
		},
		"order of a leaf-list": {
			ids + s + `identity zzz {base base;} leaf-list v {type union {type leafref {path /m:s;} type identityref {base base;}}} leaf z {type string; must "../v[1] = 'm:up'";}`,
			`{"m:v":["m:up","zzz"],"m:z":"x"}`, "", "",
		},
		"order that depends on the form": {
			ids + `identity zzz {base base;} leaf s {type string {pattern 'm:up';}} list l {key k; leaf k {type union {type leafref {path /m:s;} type identityref {base base;}}}} leaf z {type string; must "../l[1]/k = 'm:zzz'";}`,
			`{"m:l":[{"k":"m:up"},{"k":"zzz"}],"m:z":"x"}`, `{"m:l":[{"k":"zzz"},{"k":"m:up"}],"m:z":"x"}`, "",
		},
		"path with an identity": {
			ids + `list l {key k; leaf k {type identityref {base base;}}} leaf r {type union {type string {pattern '.*m:up.*';} type instance-identifier;} default "/m:l[m:k='m:up']"; must ". = \"/m:l[m:k='up']\"";}
 leaf z {type string; default ok; when "../r = \"/m:l[m:k='m:up']\"";}`,
			`{"m:l":[{"k":"up"}],"m:r":"/m:l[k='up']","m:z":"ok"}`, "", "",
		},
	} {
		t.Run(name, func(t *testing.T) {
			out := tc.out
			if out == "" {
				out = tc.doc
			}
			checkStable(t, unionModule(t, tc.body), datatree.FormatJSONIETF, tc.doc, out, tc.want)
		})
	}
}

// A string in the key of a path can begin like a name with a prefix. The output must not
// declare this prefix, or the key is an identity when it is read again.
func TestOutputKeepsStringKeyOfPath(t *testing.T) {
	const ids = `identity base; identity up {base base;} list l {key k; leaf k {type union {type identityref {base base;} type string;}}} `
	for name, tc := range map[string]struct{ body, doc, xml string }{
		"key": {
			ids + `leaf r {type instance-identifier;}`,
			`{"m:l":[{"k":"q:up"},{"k":"up"}],"m:r":"/m:l[k='q:up']"}`, `<r xmlns="urn:m" xmlns:q1="urn:m">/q1:l[q1:k='q:up']</r>`,
		},
		"key of a path in a key": {
			ids + `list o {key p; leaf p {type instance-identifier;}} leaf r {type instance-identifier;}`,
			`{"m:l":[{"k":"q:up"},{"k":"up"}],"m:o":[{"p":"/m:l[k='q:up']"}],"m:r":"/m:o[p=\"/m:l[k='q:up']\"]"}`, "",
		},
		"other prefix": {
			ids + `leaf r {type instance-identifier;}`,
			`{"m:l":[{"k":"z:up"},{"k":"up"}],"m:r":"/m:l[k='z:up']"}`, `<r xmlns="urn:m" xmlns:q="urn:m">/q:l[q:k='z:up']</r>`,
		},
		"other key needs a prefix too": {
			ids + `list o {key "k i"; leaf k {type union {type identityref {base base;} type string;}} leaf i {type union {type string {pattern 'q1:up';} type identityref {base base;}}}}
 leaf r {type instance-identifier;}`,
			`{"m:o":[{"k":"q:up","i":"up"}],"m:r":"/m:o[k='q:up'][i='m:up']"}`, `<r xmlns="urn:m" xmlns:q2="urn:m">/q2:o[q2:k='q:up'][q2:i='q2:up']</r>`,
		},
		"other key as it is written": {
			ids + `leaf t {type string;} list o {key "k n"; leaf k {type union {type identityref {base base;} type string;}} leaf n {type union {type leafref {path "/q:t";} type uint8;}}}
 leaf-list r {type instance-identifier;}`,
			`{"m:o":[{"k":"q:up","n":7}],"m:r":["/m:o[k='q:up'][n='7']"]}`, `<r xmlns="urn:m" xmlns:q1="urn:m">/q1:o[q1:k='q:up'][q1:n='7']</r>`,
		},
		"other key of a path in a key": {
			ids + `leaf t {type string;} list o {key "k n"; leaf k {type union {type identityref {base base;} type string;}} leaf n {type union {type leafref {path "/q:t";} type uint8;}}}
 leaf-list r {type instance-identifier;} leaf-list s {type instance-identifier;}`,
			`{"m:o":[{"k":"q:up","n":7}],"m:r":["/m:o[k='q:up'][n='7']"],"m:s":["/m:r[.=\"/m:o[k='q:up'][n='7']\"]"]}`, `<s xmlns="urn:m" xmlns:q1="urn:m">/q1:r[.="/q1:o[q1:k='q:up'][q1:n='7']"]</s>`,
		},
		"prefix of no module": {
			`identity base; identity up {base base;} list l {key "s n"; leaf s {type union {type identityref {base base;} type string;}} leaf n {type union {type string {pattern '2[.]5';} type decimal64 {fraction-digits 2;}}}}
 leaf r {type instance-identifier;}`,
			`{"m:l":[{"s":"z:up","n":"2.5"}],"m:r":"/m:l[s='z:up'][n='2.5']"}`, `<r xmlns="urn:m" xmlns:q="urn:m">/q:l[q:s='z:up'][q:n='2.5']</r>`,
		},
		"always a string": {
			`list l {key "s e"; leaf s {type string;} leaf e {type enumeration {enum "q:up";}}} leaf r {type instance-identifier;}`,
			`{"m:l":[{"s":"q:up","e":"q:up"}],"m:r":"/m:l[s='q:up'][e='q:up']"}`, `<r xmlns="urn:m" xmlns:q="urn:m">/q:l[q:s='q:up'][q:e='q:up']</r>`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			mods := loadModules(t, []string{`module m {yang-version 1.1; namespace "urn:m"; prefix q; ` + tc.body + `}`}, "m")
			doc := strings.ReplaceAll(tc.doc, "[n='7']", "[n='007']") // not its canonical form
			tree := parseModules(t, mods, datatree.FormatJSONIETF, doc)
			if err := tree.Validate(); err != nil {
				t.Fatal(err)
			}
			json, xml := serializeTree(t, tree)
			if json != tc.doc {
				t.Errorf("got %s, want %s", json, tc.doc)
			}
			if !strings.Contains(xml, tc.xml) {
				t.Errorf("got %s, want it to have %s", xml, tc.xml)
			}
			if got, _ := serializeTree(t, parseModules(t, mods, datatree.FormatXML, xml)); got != tc.doc {
				t.Errorf("%s is read as %s, want %s", xml, got, tc.doc)
			}
		})
	}
}

// The place of a path in an order can depend on the form that it is written in. In XML, no
// other form has the same place here.
func TestOutputKeepsOrderOfPaths(t *testing.T) {
	mods := unionModule(t, `identity base; identity up {base base;} identity zzz {base base;} list l {key k; leaf k {type identityref {base base;}}} leaf s {type string {pattern ".*='up'.*";}}
 leaf-list v {type union {type leafref {path /m:s;} type instance-identifier;}} leaf z {type string; must "../v[1] = \"/m:l[m:k='m:zzz']\"";}`)
	const out = `{"m:l":[{"k":"up"},{"k":"zzz"}],"m:v":["/m:l[k='m:zzz']","/m:l[k='up']"],"m:z":"x"}`
	for _, doc := range []string{`{"m:l":[{"k":"up"},{"k":"zzz"}],"m:v":["/m:l[k='up']","/m:l[k='zzz']"],"m:z":"x"}`, out} {
		if got, _ := serializeTree(t, parseModules(t, mods, datatree.FormatJSONIETF, doc)); got != out {
			t.Errorf("got %s, want %s", got, out)
		}
		checkViolation(t, mods, datatree.FormatJSONIETF, doc, "")
	}
}

// RFC 7951 section 6.8 allows two forms for an identity of the own module, and XML any
// prefix. The output has one that is read as the same value. The conditions tell the
// member: only a path is equal to one with additional white space.
func TestOutputKeepsMember(t *testing.T) {
	const names = ` identity base; identity up {base base;} identity true {base base;} identity b2 {base base;} `
	const isIdentity = ` must "derived-from(., 'm:base')"; `
	for name, tc := range map[string]struct {
		body string
		f    datatree.Format
		doc  string
		json string
		xml  string // of the leaf v
	}{
		"leafref has the qualified form": {
			`leaf s {type string;} leaf v {type union {type leafref {path /m:s;} type identityref {base base;}}` + isIdentity + `}`,
			datatree.FormatJSONIETF, `{"m:s":"m:up","m:v":"up"}`, "", `<v xmlns="urn:m">up</v>`,
		},
		"leafref has the bare form": {
			`leaf s {type string;} leaf v {type union {type leafref {path /m:s;} type identityref {base base;}}` + isIdentity + `}`,
			datatree.FormatJSONIETF, `{"m:s":"up","m:v":"m:up"}`, "", `<v xmlns="urn:m" xmlns:m="urn:m">m:up</v>`,
		},
		"boolean in XML": {
			`leaf v {type union {type boolean; type identityref {base base;}}` + isIdentity + `}`,
			datatree.FormatXML, `<v xmlns="urn:m" xmlns:p="urn:m">p:true</v>`, `{"m:v":"true"}`, `<v xmlns="urn:m" xmlns:m="urn:m">m:true</v>`,
		},
		"prefix that another member has": {
			`leaf v {type union {type string {pattern 'm:.*|up';} type identityref {base base;}}` + isIdentity + `}`,
			datatree.FormatXML, `<v xmlns="urn:m" xmlns:p="urn:m">p:up</v>`, "-", `<v xmlns="urn:m" xmlns:m1="urn:m">m1:up</v>`,
		},
		"prefix of the document": {
			`leaf v {type union {type string {pattern 'm1?:.*|up';} type identityref {base base;}}` + isIdentity + `}`,
			datatree.FormatXML, `<v xmlns="urn:m" xmlns:p="urn:m">p:up</v>`, "-", `<v xmlns="urn:m" xmlns:p="urn:m">p:up</v>`,
		},
		"path that a string has": {
			`leaf a {type string;} leaf v {type union {type string {pattern '/m:.*';} type instance-identifier;} must ". = '/m:a '";}`,
			datatree.FormatXML, `<a xmlns="urn:m">1</a><v xmlns="urn:m" xmlns:p="urn:m">/p:a</v>`, "-", `<v xmlns="urn:m" xmlns:m1="urn:m">/m1:a</v>`,
		},
		"path as it was written": {
			`list l {key k; leaf k {type string;}} leaf v {type union {type string {pattern "/m:l\\[k='1'\\]";} type instance-identifier;} must ". = \"/m:l [m:k='1']\"";}`,
			datatree.FormatJSONIETF, `{"m:l":[{"k":"1"}],"m:v":"/m:l[k=\"1\"]"}`, "", `<v xmlns="urn:m" xmlns:m="urn:m">/m:l[m:k='1']</v>`,
		},
		"identity in the key of a path": {
			`list l {key k; leaf k {type union {type string {pattern 'm:.*|up';} type identityref {base base;}}}} leaf v {type instance-identifier;}`,
			datatree.FormatXML, `<l xmlns="urn:m"><k xmlns:p="urn:m">p:up</k></l><v xmlns="urn:m" xmlns:p="urn:m">/p:l[p:k='p:up']</v>`, "-",
			`<v xmlns="urn:m" xmlns:m1="urn:m">/m1:l[m1:k='m1:up']</v>`,
		},
		"identity in the key that is not its first meaning": {
			`leaf s {type string;} list l {key k; leaf k {type union {type string {pattern 'm:.*';} type leafref {path /m:s;} type identityref {base base;}}}} leaf v {type instance-identifier;}`,
			datatree.FormatJSONIETF, `{"m:l":[{"k":"up"}],"m:v":"/m:l[k='up']"}`, "", `<v xmlns="urn:m" xmlns:m1="urn:m">/m1:l[m1:k='m1:up']</v>`,
		},
		"identities in two keys with different forms": {
			`list l {key "a b"; leaf a {type union {type string {pattern up;} type identityref {base base;}}} leaf b {type union {type string {pattern 'm:up';} type identityref {base base;}}}} leaf v {type instance-identifier;}`,
			datatree.FormatXML, `<l xmlns="urn:m" xmlns:q="urn:m"><a>q:up</a><b>q:up</b></l><v xmlns="urn:m" xmlns:q="urn:m">/q:l[q:a='q:up'][q:b='q:up']</v>`,
			`{"m:l":[{"a":"m:up","b":"up"}],"m:v":"/m:l[a='m:up'][b='up']"}`, `<v xmlns="urn:m" xmlns:m1="urn:m">/m1:l[m1:a='m1:up'][m1:b='m1:up']</v>`,
		},
		"two prefixes that another member has": {
			`leaf v {type union {type string {pattern 'up|m:up|m1:up';} type identityref {base base;}}` + isIdentity + `}`,
			datatree.FormatXML, `<v xmlns="urn:m" xmlns:p="urn:m">p:up</v>`, "-", `<v xmlns="urn:m" xmlns:p="urn:m">p:up</v>`,
		},
		"path to a module that is not known": {
			`leaf v {type instance-identifier {require-instance false;}}`,
			datatree.FormatXML, `<v xmlns="urn:m" xmlns:q="urn:q">/q:a</v>`, "-", `<v xmlns="urn:m" xmlns:q="urn:q">/q:a</v>`,
		},
		"path to two modules that are not known": {
			`leaf v {type instance-identifier {require-instance false;}}`,
			datatree.FormatXML, `<v xmlns="urn:m" xmlns:g="urn:g" xmlns:f="urn:f">/f:x/g:y</v>`, "-", `<v xmlns="urn:m" xmlns:f="urn:f" xmlns:g="urn:g">/f:x/g:y</v>`,
		},
		"such a path in a key": {
			`list l {key k; leaf k {type instance-identifier {require-instance false;}}} leaf v {type instance-identifier;}`,
			datatree.FormatXML, `<l xmlns="urn:m"><k xmlns:g="urn:g" xmlns:f="urn:f">/g:x/f:y</k></l><v xmlns="urn:m" xmlns:q="urn:m" xmlns:f="urn:f" xmlns:g="urn:g">/q:l[q:k='/g:x/f:y']</v>`, "-",
			`<v xmlns="urn:m" xmlns:q="urn:m" xmlns:g="urn:g" xmlns:f="urn:f">/q:l[q:k='/g:x/f:y']</v>`,
		},
		"key that no entry can have": {
			`list l {key k; leaf k {type union {type instance-identifier; type uint8;}}} leaf v {type union {type instance-identifier {require-instance false;} type string;} must ". = \"/m:l [m:k='/m:l[m:k=7]']\"";}`,
			datatree.FormatJSONIETF, `{"m:v":"/m:l[k=\"/m:l[k='7']\"]"}`, "", `<v xmlns="urn:m" xmlns:m="urn:m">/m:l[m:k="/m:l[m:k='7']"]</v>`,
		},
		"identity in the key of a path that a string has": {
			`list l {key k; leaf k {type identityref {base base;}}} leaf v {type union {type string {pattern '.*m:up.*';} type instance-identifier;} must ". = \"/m:l [m:k='up']\"";}`,
			datatree.FormatXML, `<l xmlns="urn:m"><k>up</k></l><v xmlns="urn:m" xmlns:z="urn:m">/z:l[z:k='z:up']</v>`,
			`{"m:l":[{"k":"up"}],"m:v":"/m:l[k='up']"}`, `<v xmlns="urn:m" xmlns:m1="urn:m">/m1:l[m1:k='m1:up']</v>`,
		},
		"such a path in the key of another path": {
			`list l {key k; leaf k {type identityref {base base;}}} list i {key p; leaf p {type union {type string {pattern '.*m:up.*';} type instance-identifier;}}} leaf v {type instance-identifier;}`,
			datatree.FormatXML, `<l xmlns="urn:m"><k>up</k></l><i xmlns="urn:m" xmlns:z="urn:m"><p>/z:l[z:k='z:up']</p></i><v xmlns="urn:m" xmlns:z="urn:m">/z:i[z:p="/z:l[z:k='z:up']"]</v>`,
			`{"m:l":[{"k":"up"}],"m:i":[{"p":"/m:l[k='up']"}],"m:v":"/m:i[p=\"/m:l[k='up']\"]"}`, `<v xmlns="urn:m" xmlns:m1="urn:m">/m1:i[m1:p="/m1:l[m1:k='m1:up']"]</v>`,
		},
		"bare identity in the key of a path": {
			`list l {key k; leaf k {type union {type string {pattern 'm:.*';} type identityref {base base;}}}} leaf v {type instance-identifier;}`,
			datatree.FormatJSONIETF, `{"m:l":[{"k":"up"}],"m:v":"/m:l[k='up']"}`, "", `<v xmlns="urn:m" xmlns:m1="urn:m">/m1:l[m1:k='m1:up']</v>`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			mods := unionModule(t, names+tc.body)
			tree := parseModules(t, mods, tc.f, tc.doc)
			if err := tree.Validate(); err != nil {
				t.Fatal(err)
			}
			jsonOut, xmlOut := serializeTree(t, tree)
			if tc.json != "-" { // else no form in JSON_IETF is the same value
				if want := cmp.Or(tc.json, tc.doc); jsonOut != want {
					t.Errorf("got %s, want %s", jsonOut, want)
				}
				checkViolation(t, mods, datatree.FormatJSONIETF, jsonOut, "")
			}
			if !strings.HasSuffix(xmlOut, tc.xml) {
				t.Errorf("got %s, want %s", xmlOut, tc.xml)
			}
			again := parseModules(t, mods, datatree.FormatXML, xmlOut)
			if err := again.Validate(); err != nil {
				t.Errorf("%s: %v", xmlOut, err)
			}
			if _, got := serializeTree(t, again); got != xmlOut {
				t.Errorf("%s is read as %s", xmlOut, got)
			}
		})
	}
}
