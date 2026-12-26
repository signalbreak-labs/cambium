// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree_test

import (
	"cmp"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
	"github.com/signalbreak-labs/cambium/go/datatree"
)

// unionModule is a module m with the given body.
func unionModule(t *testing.T, body string) []cambium.Module {
	t.Helper()
	return []cambium.Module{loadModSrc(t, `module m {yang-version 1.1; namespace "urn:m"; prefix m; `+body+`}`, "m")}
}

// RFC 7950 section 9.12: the first member type that accepts a value wins. This also
// holds in the union that a leafref refers to: a later member cannot have a value that
// an earlier one accepts without a condition. libyang 5.4.9 gives the same results,
// except that u is "6.0" there in the first case with a conditional member.
func TestLeafRefToUnionKeepsFirstMember(t *testing.T) {
	const text = `leaf c {type union {type string {length 1..5;} type decimal64 {fraction-digits 2;}}} `
	const refOrString = `type union {type leafref {path /m:c;} type string;}`
	for name, tc := range map[string]struct{ body, doc, out, want string }{
		"must": {
			text + `leaf u {` + refOrString + ` must "not(. = '6.0')";}`,
			`{"m:c":"6.0","m:u":"6"}`, "", "",
		},
		"list key": {
			text + `list l {key k; leaf k {` + refOrString + `} leaf v {type string;}}`,
			`{"m:c":"6.0","m:l":[{"k":"6","v":"a"},{"k":"6.0","v":"b"}]}`, "", "",
		},
		"leaf-list": {
			text + `leaf-list u {` + refOrString + ` ordered-by user;}`,
			`{"m:c":"6.0","m:u":["6.00","6"]}`, "", "",
		},
		"leafref after a path": {
			`leaf c {type union {type instance-identifier; type string {length 1..5;} type decimal64 {fraction-digits 2;}}} leaf r {type leafref {path /m:c;}}`,
			`{"m:c":"6.0","m:r":"6"}`, "", `leafref value "6" has no matching instance`,
		},
		"identity": {
			`identity b; identity lag {base b;} leaf c {type union {type string {length 1..9;} type identityref {base b;}}} leaf u {` + refOrString + ` must "not(. = 'm:lag')";}`,
			`{"m:c":"m:lag","m:u":"lag"}`, "", "",
		},
		"later member of the outer union": {
			text + `leaf u {type union {type leafref {path /m:c;} type decimal64 {fraction-digits 1;}}}`,
			`{"m:c":"6.0","m:u":"6"}`, `{"m:c":"6.0","m:u":"6.0"}`, "",
		},
		"no later member": {
			text + `leaf u {type union {type leafref {path /m:c;} type boolean;}}`,
			`{"m:c":"6.0","m:u":"6"}`, "", "matches no union member type",
		},
		// Here the first member of c needs an instance itself, so the second one counts too.
		"conditional member": {
			`leaf d {type decimal64 {fraction-digits 2;}} leaf c {type union {type leafref {path /m:d;} type string;}} leaf u {type union {type leafref {path /m:c;} type boolean;}}`,
			`{"m:c":"6.00","m:u":"6.00"}`, "", "",
		},
		"conditional member in a nested union": {
			`leaf e {type union {type string {length 1..4;} type decimal64 {fraction-digits 2;}}} leaf c {type union {type leafref {path /m:e;} type string;}} leaf u {type union {type leafref {path /m:c;} type boolean;}}`,
			`{"m:e":"6.0","m:c":"6.00","m:u":"6.00"}`, "", "",
		},
	} {
		t.Run(name, func(t *testing.T) {
			mods := unionModule(t, tc.body)
			checkViolation(t, mods, datatree.FormatJSONIETF, tc.doc, tc.want)
			tree := parseModules(t, mods, datatree.FormatJSONIETF, tc.doc)
			jsonOut, xmlOut := serializeTree(t, tree)
			if want := cmp.Or(tc.out, tc.doc); jsonOut != want {
				t.Errorf("got %s, want %s", jsonOut, want)
			}
			checkViolation(t, mods, datatree.FormatJSONIETF, jsonOut, tc.want)
			checkViolation(t, mods, datatree.FormatXML, xmlOut, tc.want)
		})
	}

	// In XML, a number has no quotes that would tell it from a string.
	mods := unionModule(t, text+`leaf u {type union {type leafref {path /m:c;} type uint8;}}`)
	tree := parseModules(t, mods, datatree.FormatXML, `<c xmlns="urn:m">6.0</c><u xmlns="urn:m">6</u>`)
	if err := tree.Validate(); err != nil {
		t.Error(err)
	}
	if got, _ := serializeTree(t, tree); got != `{"m:c":"6.0","m:u":6}` {
		t.Errorf("got %s", got)
	}
}

// permutations calls f with each order of the statements.
func permutations(statements []string, f func([]string)) {
	if len(statements) == 0 {
		f(nil)
		return
	}
	for i := range statements {
		rest := slices.Delete(slices.Clone(statements), i, i+1)
		permutations(rest, func(p []string) { f(append([]string{statements[i]}, p...)) })
	}
}

// Values that need an instance can depend on each other. The result does not depend on
// the order of the nodes, nor on how often they have been validated.
func TestUnionMembersThatDependOnEachOther(t *testing.T) {
	const b = `leaf b {type union {type instance-identifier; type string;}}`
	const a = `leaf a {type union {type instance-identifier; type leafref {path /m:b;}}}`
	xml := func(name, text string) string {
		return `<` + name + ` xmlns="urn:m" xmlns:m="urn:m">` + text + `</` + name + `>`
	}
	for name, tc := range map[string]struct {
		statements []string
		format     datatree.Format
		doc        string
		out        string // with the members in the order of their names
		want       string
	}{
		"duplicate key": {
			[]string{b, a, `list l {key k; leaf k {type union {type leafref {path /m:a;}}}}`},
			datatree.FormatXML,
			xml("b", "/m:l[m:k='x']") + xml("a", "/m:l[m:k='x']") + strings.Repeat(xml("l", "<k>/m:l[m:k='x']</k>"), 2),
			`{"m:a":"/m:l[m:k='x']","m:b":"/m:l[m:k='x']","m:l":[{"k":"/m:l[m:k='x']"},{"k":"/m:l[m:k='x']"}]}`,
			"duplicate key",
		},
		"duplicate key in JSON": {
			[]string{b, a, `list l {key k; leaf k {type union {type leafref {path /m:a;}}}}`},
			datatree.FormatJSONIETF,
			`{"m:b":"/m:l[k = 'x']","m:a":"/m:l[k = 'x']","m:l":[{"k":"/m:l[k = 'x']"},{"k":"/m:l[k = 'x']"}]}`,
			`{"m:a":"/m:l[k = 'x']","m:b":"/m:l[k = 'x']","m:l":[{"k":"/m:l[k = 'x']"},{"k":"/m:l[k = 'x']"}]}`,
			"duplicate key",
		},
		"two keys": {
			[]string{b, a, `list l {key "k j"; leaf k {type leafref {path /m:a;}} leaf j {type uint8;}}`},
			datatree.FormatXML,
			xml("b", "/m:l[m:k='x'][m:j='1']") + xml("a", "/m:l[m:k='x'][m:j='1']") +
				xml("l", "<k>/m:l[m:k='x'][m:j='1']</k><j>1</j>") + xml("l", "<k>/m:l[m:k='x'][m:j='1']</k><j>2</j>"),
			`{"m:a":"/m:l[m:k='x'][m:j='1']","m:b":"/m:l[m:k='x'][m:j='1']","m:l":[{"k":"/m:l[m:k='x'][m:j='1']","j":1},{"k":"/m:l[m:k='x'][m:j='1']","j":2}]}`,
			"",
		},
		"path to a key that is no path": {
			[]string{`list l {key k; ordered-by user; leaf k {type union {type instance-identifier; type string;}}}`},
			datatree.FormatXML,
			xml("l", "<k>/m:l[m:k='x']</k>") + xml("l", `<k>/m:l[m:k="/m:l[m:k='x']"]</k>`),
			`{"m:l":[{"k":"/m:l[m:k='x']"},{"k":"/m:l[k=\"/m:l[k='x']\"]"}]}`,
			"",
		},
		// The value of u is a decimal64 if id is a string, and id is a string if u is
		// one. No choice of the members fits, so both nodes are taken to exist.
		"cycle of predicates": {
			[]string{
				`leaf d {type decimal64 {fraction-digits 2;}}`,
				`list l1 {key id; leaf id {type string;} leaf s {type string;} leaf u {type union {type leafref {path "/m:l2[m:id=current()/../m:s]/m:w";} type string;}}}`,
				`list l2 {key id; leaf id {type union {type leafref {path "/m:l1[m:id=current()/../m:s]/m:u";} type leafref {path /m:d;} type string;}} leaf s {type string;} leaf w {type decimal64 {fraction-digits 2;}}}`,
			},
			datatree.FormatJSONIETF,
			`{"m:d":"1.0","m:l1":[{"id":"1","s":"1.00","u":"1.00"}],"m:l2":[{"id":"1.00","s":"1","w":"1.0"}]}`,
			`{"m:d":"1.0","m:l1":[{"id":"1","s":"1.00","u":"1.0"}],"m:l2":[{"id":"1.0","s":"1","w":"1.0"}]}`,
			"",
		},
	} {
		t.Run(name, func(t *testing.T) {
			permutations(tc.statements, func(statements []string) {
				body := strings.Join(statements, " ")
				tree := parseModules(t, unionModule(t, body), tc.format, tc.doc)
				check := func(when string) {
					t.Helper()
					got, _ := serializeTree(t, tree)
					var members map[string]json.RawMessage
					if err := json.Unmarshal([]byte(got), &members); err != nil {
						t.Fatal(err)
					}
					var sorted strings.Builder
					enc := json.NewEncoder(&sorted)
					enc.SetEscapeHTML(false)
					if err := enc.Encode(members); err != nil {
						t.Fatal(err)
					}
					if got := strings.TrimSpace(sorted.String()); got != tc.out {
						t.Errorf("%s: %s: got %s, want %s", body, when, got, tc.out)
					}
				}
				check("Parse")
				for _, when := range []string{"first Validate", "second Validate"} {
					err := tree.Validate()
					v, ok := errors.AsType[*datatree.ValidationError](err)
					if tc.want == "" && err != nil || tc.want != "" && (!ok || len(v.Violations) != 1 || !strings.Contains(v.Violations[0], tc.want)) {
						t.Errorf("%s: %s: got %v, want %q", body, when, err, tc.want)
					}
					check(when)
				}
			})
		})
	}
}
