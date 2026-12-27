// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
	"github.com/signalbreak-labs/cambium/go/datatree"
)

// checkViolation validates a document. want is a part of the only violation, or
// empty if the document is valid.
func checkViolation(t *testing.T, mods []cambium.Module, f datatree.Format, doc, want string) {
	t.Helper()
	checkTree(t, parseModules(t, mods, f, doc), want)
}

// checkTree does the same for a tree.
func checkTree(t *testing.T, tree *datatree.Tree, want string) {
	t.Helper()
	doc, _ := tree.Serialize(datatree.FormatJSONIETF) // only for the messages
	err := tree.Validate()
	if want == "" {
		if err != nil {
			t.Errorf("%s: %v", doc, err)
		}
		return
	}
	v, ok := errors.AsType[*datatree.ValidationError](err)
	if !ok || len(v.Violations) != 1 || !strings.Contains(v.Violations[0], want) {
		t.Errorf("%s: want one violation with %q, got %v", doc, want, err)
	}
}

// memberModules has values that look the same for two member types of a union: the
// enum "one" and the identity in its canonical form, or the string and the bits.
func memberModules(t *testing.T, must string) []cambium.Module {
	t.Helper()
	return loadModules(t, []string{
		`module fm {
 yang-version 1.1; namespace "urn:fm"; prefix f;
 identity base; identity one {base base;}
 typedef u {type union {type enumeration {enum one;} type identityref {base base;}}}
 typedef b {type union {type string {pattern 'up active';} type bits {bit up; bit active;}}}
 leaf a {type u;}
 list w {key k; leaf k {type u;}}
 list x {key k; leaf k {type b;}}
 leaf-list ll {type u;}
 list q {key id; unique v; leaf id {type string;} leaf v {type u;}}
 leaf-list lb {type b;}
 leaf v {type b;}
}`,
		fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix p; import fm {prefix f;}
 leaf r {type leafref {path "/f:a";}}
 leaf rb {type leafref {path "/f:v";}}
 leaf i {type instance-identifier {require-instance false;}}
 leaf ri {type instance-identifier;}
 leaf rl {type leafref {path "/p:i";}}
 leaf z {type string; must %q;}
}`, must),
	}, "fm", "m")
}

// RFC 7950 section 9.12: the member type is that of the value as it was written.
func TestUnionMemberInValueComparisons(t *testing.T) {
	mods := memberModules(t, "true()")
	for doc, want := range map[string]string{
		`{"fm:a":"fm:one","m:r":"fm:one"}`: "",
		`{"fm:a":"one","m:r":"one"}`:       "",
		`{"fm:a":"one","m:r":"fm:one"}`:    "leafref value",

		`{"fm:w":[{"k":"one"},{"k":"fm:one"}]}`:    "",
		`{"fm:w":[{"k":"fm:one"},{"k":"fm:one"}]}`: "duplicate key",

		`{"fm:ll":["one","fm:one"]}`:    "",
		`{"fm:ll":["fm:one","fm:one"]}`: "duplicate leaf-list value",

		`{"fm:q":[{"id":"1","v":"one"},{"id":"2","v":"fm:one"}]}`:    "",
		`{"fm:q":[{"id":"1","v":"fm:one"},{"id":"2","v":"fm:one"}]}`: "unique constraint",

		`{"fm:w":[{"k":"fm:one"}],"m:ri":"/fm:w[k='fm:one']"}`: "",
		`{"fm:w":[{"k":"one"}],"m:ri":"/fm:w[k='fm:one']"}`:    "non-existent instance",

		`{"fm:lb":["up active","active up"]}`:  "",
		`{"fm:lb":["active up","active  up"]}`: "duplicate leaf-list value",
		// Like libyang, a leafref compares the canonical text only.
		`{"fm:v":"up active","m:rb":"active up"}`:                      "",
		`{"m:i":"/fm:x[k='up active']","m:rl":"/fm:x[k='active up']"}`: "",
		`{"m:i":"/fm:x[k='up']","m:rl":"/fm:x[k='active']"}`:           "leafref value",
	} {
		checkViolation(t, mods, datatree.FormatJSONIETF, doc, want)
	}
	checkXPath(t, memberModules, datatree.FormatJSONIETF, `{"m:i":"/fm:w[k='fm:one']","m:z":"z"}`, []xpathCase{
		{"../i = \"/f:w[f:k='one']\"", "false"},
		{"../i = \"/f:w[f:k='f:one']\"", "true"},
	})
}

// The same holds for the XML form, where the names of an identity need a prefix.
func TestUnionMemberInXML(t *testing.T) {
	mods := loadModules(t, []string{
		`module partner {
 yang-version 1.1; namespace "urn:partner"; prefix pp;
 identity base; identity one {base base;} container foo {leaf v {type string;}}
}`,
		`module m {
 yang-version 1.1; namespace "urn:m"; prefix m; import partner {prefix p;}
 leaf v {type union {type string {pattern 'partner:.*';} type identityref {base p:base;}}}
 leaf w {type union {type string {pattern '/partner:.*';} type instance-identifier {require-instance false;}}}
 list l {key k; leaf k {type instance-identifier {require-instance false;}}}
 leaf r {type instance-identifier;}
}`,
	}, "partner", "m")
	const doc = `<v xmlns="urn:m" xmlns:x="urn:partner">x:one</v><w xmlns="urn:m" xmlns:x="urn:partner">/x:foo/x:v</w>` +
		`<l xmlns="urn:m"><k xmlns:x="urn:partner">/x:foo</k></l><r xmlns="urn:m" xmlns:a="urn:m" xmlns:x="urn:partner">/a:l[a:k='/x:foo']</r>`
	tree := parseModules(t, mods, datatree.FormatXML, doc)
	if err := tree.Validate(); err != nil {
		t.Error(err)
	}
	jsonOut, xmlOut := serializeTree(t, tree)
	wantJSON := `{"m:v":"partner:one","m:w":"/partner:foo/v","m:l":[{"k":"/partner:foo"}],"m:r":"/m:l[k='/partner:foo']"}`
	wantXML := `<v xmlns="urn:m" xmlns:pp="urn:partner">pp:one</v><w xmlns="urn:m" xmlns:pp="urn:partner">/pp:foo/pp:v</w>` +
		`<l xmlns="urn:m"><k xmlns:pp="urn:partner">/pp:foo</k></l>` +
		`<r xmlns="urn:m" xmlns:m="urn:m" xmlns:pp="urn:partner">/m:l[m:k='/pp:foo']</r>`
	if jsonOut != wantJSON || xmlOut != wantXML {
		t.Errorf("got\n%s\n%s\nwant\n%s\n%s", jsonOut, xmlOut, wantJSON, wantXML)
	}
}

// RFC 7951 section 6.11: the names in a JSON_IETF instance-identifier are those of
// modules, also where the module of the leaf imports another one with that prefix.
func TestRequireInstanceUsesModuleNames(t *testing.T) {
	mods := loadModules(t, []string{
		`module fm {yang-version 1.1; namespace "urn:fm"; prefix f; leaf ga {type string;}}`,
		`module gm {yang-version 1.1; namespace "urn:gm"; prefix g; leaf ga {type string;}}`,
		`module m {yang-version 1.1; namespace "urn:m"; prefix p; import fm {prefix gm;} leaf ga {type string;} leaf ir {type instance-identifier;}}`,
	}, "fm", "gm", "m")
	const missing, invalid = "non-existent instance", "not a valid instance-identifier"
	for doc, want := range map[string]string{
		`{"gm:ga":"1","m:ir":"/gm:ga"}`:   "",
		`{"fm:ga":"1","m:ir":"/gm:ga"}`:   missing,
		`{"fm:ga":"1","m:ir":"/fm:ga"}`:   "",
		`{"fm:ga":"1","m:ir":"/gm:nix"}`:  invalid,
		`{"m:ga":"1","m:ir":"/ga"}`:       invalid,
		`{"m:ga":"1","m:ir":"/m:ga"}`:     "",
		`{"fm:ga":"1","m:ir":"nonsense"}`: invalid,
		`{"fm:ga":"1","m:ir":"/zz:ga"}`:   "", // the module zz is not known
	} {
		checkViolation(t, mods, datatree.FormatJSONIETF, doc, want)
	}
	// The tree does not have the module gm here, and nothing imports it.
	checkViolation(t, []cambium.Module{mods[0], mods[2]}, datatree.FormatJSONIETF, `{"fm:ga":"1","m:ir":"/gm:ga"}`, "")

	const ir = `<ir xmlns="urn:m" xmlns:gm="urn:gm">/gm:ga</ir>`
	checkViolation(t, mods, datatree.FormatXML, `<ga xmlns="urn:gm">1</ga>`+ir, "")
	checkViolation(t, mods, datatree.FormatXML, `<ga xmlns="urn:fm">1</ga>`+ir, missing)
}

// A path in the value of a key can need a module that is not known. The rest of the
// path still has a meaning.
func TestInstanceIdentifierWithUnknownPathInKey(t *testing.T) {
	const partner = `module partner {yang-version 1.1; namespace "urn:partner"; prefix pp; leaf foo {type string;}}`
	const module = `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 list l {key k; leaf k {type instance-identifier {require-instance false;}} leaf v {type string;}}
 leaf r {type instance-identifier;}
}`
	mods := loadModules(t, []string{partner, module}, "m")
	doc := func(key, rest string) string {
		return `<l xmlns="urn:m"><k xmlns:x="urn:partner">/x:foo</k></l>` +
			`<r xmlns="urn:m" xmlns:a="urn:m" xmlns:x="urn:partner" xmlns:y="urn:partner">/a:l[a:k='` + key + `']` + rest + `</r>`
	}
	const missing = "non-existent instance"
	checkViolation(t, mods, datatree.FormatXML, doc("/x:foo", ""), "")
	checkViolation(t, mods, datatree.FormatXML, doc("/x:bar", ""), missing)
	checkViolation(t, mods, datatree.FormatXML, doc("/x:foo", "/a:v"), missing)
	checkViolation(t, mods, datatree.FormatXML, doc("/y:foo", ""), "") // can be the same path

	got, _ := serializeTree(t, parseModules(t, mods, datatree.FormatXML, doc("/x:foo", "")))
	if want := `{"m:l":[{"k":"/x:foo"}],"m:r":"/m:l[k='/x:foo']"}`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// RFC 7950 section 9.10.3: a prefix in an XML value is one of the document. It is
// not the name of a module, not even if there is one with that name.
func TestIdentityWithUnresolvedXMLPrefix(t *testing.T) {
	load := func(t *testing.T, must string) []cambium.Module {
		return loadModules(t, []string{
			`module fm {yang-version 1.1; namespace "urn:fm"; prefix f; identity base; identity one {base base;}}`,
			fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix p; import fm {prefix f;}
 leaf id {type identityref {base f:base;}}
 leaf u {type union {type identityref {base f:base;} type string;}}
 leaf z {type string; must %q;}
}`, must),
		}, "fm", "m")
	}
	// The expression has the prefix f, so "fm:one" is the text of a string only.
	for decl, tc := range map[string]struct{ violation, derived, text string }{
		``:                   {"not an identity", "false", "fm:one"},
		` xmlns:fm="urn:zz"`: {"not an identity", "false", "fm:one"},
		` xmlns:fm="urn:fm"`: {"", "true", "f:one"},
	} {
		checkViolation(t, load(t, "true()"), datatree.FormatXML, `<id xmlns="urn:m"`+decl+`>fm:one</id>`, tc.violation)
		checkXPath(t, load, datatree.FormatXML, `<u xmlns="urn:m"`+decl+`>fm:one</u><z xmlns="urn:m">z</z>`, []xpathCase{
			{"derived-from(../u, 'f:base')", tc.derived},
			{"../u = '" + tc.text + "'", "true"},
			{"string(../u) = '" + tc.text + "'", "true"},
			{"../u = 'fm:one' and ../u = 'f:one'", "false"},
		})
	}
}

// Text such as a file name is an instance-identifier only if its names have the
// qualifiers that the encoding demands, and the schema can have the node.
func TestUnionOfPathAndString(t *testing.T) {
	load := func(t *testing.T, must string) []cambium.Module {
		return []cambium.Module{loadModSrc(t, fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 typedef u {type union {type instance-identifier {require-instance false;} type string;}}
 leaf a {type string;}
 leaf b {type string;}
 leaf s {type string;}
 leaf v {type u;}
 leaf w {type u;}
 leaf-list l {type u;}
 leaf z {type string; must %q;}
}`, must), "m")}
	}
	xml := func(name, text string) string {
		return `<` + name + ` xmlns="urn:m" xmlns:q="urn:m">` + text + `</` + name + `>`
	}
	checkXPath(t, load, datatree.FormatXML, xml("s", "/var/log")+xml("v", "/var/log")+xml("w", "/q:a")+xml("z", "z"), []xpathCase{
		{"../v = '/var/log'", "true"},
		{"../v != '/var/log'", "false"},
		{"../v = ../s", "true"},
		{"../w = '/m:a'", "true"},
		{"../w = ../v", "false"},
	})

	// The members of the union decide the order, the last one first.
	for in, want := range map[string]string{
		`"b","/var/log","a"`:               `"/var/log","a","b"`,
		`"b","/m:b","/var/log","a","/m:a"`: `"/var/log","a","b","/m:a","/m:b"`,
		`"b","/m:nix","/m:a","/a"`:         `"/a","/m:nix","b","/m:a"`,
		`"b","/zz:log","a"`:                `"a","b","/zz:log"`, // zz can be a module
	} {
		got, _ := serializeTree(t, parseModules(t, load(t, "true()"), datatree.FormatJSONIETF, `{"m:l":[`+in+`]}`))
		if want := `{"m:l":[` + want + `]}`; got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	got, _ := serializeTree(t, parseModules(t, load(t, "true()"), datatree.FormatXML,
		xml("l", "b")+xml("l", "/q:a")+xml("l", "/m:a")+xml("l", "/var/log")))
	if want := `{"m:l":["/m:a","/var/log","b","/m:a"]}`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// The member type is a part of the value, and JSON can write a character as an escape.
func TestDuplicateValues(t *testing.T) {
	const module = `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 typedef many {type union {
  type uint8 {range "10..99";}
  type boolean; type boolean; type boolean; type boolean; type boolean;
  type boolean; type boolean; type boolean; type boolean; type boolean;
  type uint8;
 }}
 leaf-list a {type many;}
 list l {key k; leaf k {type many;}}
 list q {key id; unique v; leaf id {type string;} leaf v {type many;}}
 leaf-list as {type string;}
 list ls {key k; leaf k {type string;}}
 list qs {key id; unique v; leaf id {type string;} leaf v {type string;}}
 leaf-list au {type union {type uint8; type string;}}
}`
	mods := []cambium.Module{loadModSrc(t, module, "m")}
	for doc, want := range map[string]string{
		`{"m:a":[23,3]}`:                                      "", // in the first and the twelfth member
		`{"m:l":[{"k":23},{"k":3}]}`:                          "",
		`{"m:q":[{"id":"1","v":23},{"id":"2","v":3}]}`:        "",
		`{"m:a":[3,3]}`:                                       "duplicate leaf-list value",
		`{"m:as":["x","\u0078"]}`:                             "duplicate leaf-list value",
		"{\"m:as\":[\"\\u2028\",\"\u2028\"]}":                 "duplicate leaf-list value",
		"{\"m:as\":[\"\\u003c\",\"<\"]}":                      "duplicate leaf-list value",
		"{\"m:ls\":[{\"k\":\"\\u2028\"},{\"k\":\"\u2028\"}]}": "duplicate key",
		"{\"m:qs\":[{\"id\":\"1\",\"v\":\"\\u2029\"},{\"id\":\"2\",\"v\":\"\u2029\"}]}": "unique constraint",
		`{"m:au":["1",1]}`:                                  "", // a string and a number
		`{"m:au":["x","\u0078"]}`:                           "duplicate leaf-list value",
		`{"m:ls":[{"k":"x"},{"k":"\u0078"}]}`:               "duplicate key",
		`{"m:qs":[{"id":"1","v":"/"},{"id":"2","v":"\/"}]}`: "unique constraint",
	} {
		checkViolation(t, mods, datatree.FormatJSONIETF, doc, want)
	}
}

// RFC 7950 section 9.12: a member type that needs an instance only accepts a value
// if the tree has it. Section 9.12.4 has such a leafref.
func TestUnionMemberNeedsInstance(t *testing.T) {
	load := func(t *testing.T, must string) []cambium.Module {
		return []cambium.Module{loadModSrc(t, fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix p;
 identity base; identity up {base base;}
 leaf id {type identityref {base base;}}
 leaf a {type string;}
 leaf dec {type decimal64 {fraction-digits 2;}}
 leaf u {type union {type leafref {path /p:id;} type string;}}
 leaf n {type union {type instance-identifier; type uint8;}}
 leaf w {type union {type leafref {path ../p:dec;} type instance-identifier; type string;}}
 leaf rw {type leafref {path /p:w;}}
 leaf in {type union {type union {type leafref {path /p:dec;}} type string;}}
 leaf loose {type union {type leafref {path /p:dec; require-instance false;} type string;}}
 list l {key k; leaf k {type string;} leaf v {type decimal64 {fraction-digits 2;}}}
 leaf key {type leafref {path /p:l/p:k;}}
 leaf pred {type union {type leafref {path "/p:l[p:k=current()/../p:key]/p:v";} type string;}}
 leaf z {type string; must %q;}
}`, must), "m")}
	}
	const noMember = "matches no union member type"
	for doc, want := range map[string]string{
		`{"m:n":"/m:a"}`:                          noMember,
		`{"m:a":"1","m:n":"/m:a"}`:                "",
		`{"m:n":7}`:                               "",
		`{"m:n":"/m:l[k='1']"}`:                   noMember,
		`{"m:l":[{"k":"1"}],"m:n":"/m:l[k='1']"}`: "",
		`{"m:n":"/zz:a"}`:                         "", // the module zz is not known
		// The leafref has the value as the leaf has it, whatever its member is.
		`{"m:w":"2.50","m:rw":"2.50"}`:              "",
		`{"m:dec":"2.5","m:w":"2.50","m:rw":"2.5"}`: "",
		`{"m:w":"2.50","m:rw":"2.5"}`:               "leafref value",
	} {
		checkViolation(t, load(t, "true()"), datatree.FormatJSONIETF, doc, want)
	}
	// Only a decimal64 has another canonical form.
	for in, want := range map[string]string{
		`{"m:w":"2.50"}`:                                  ``,
		`{"m:dec":"1.0","m:w":"2.50"}`:                    ``,
		`{"m:dec":"2.5","m:w":"2.50"}`:                    `{"m:dec":"2.5","m:w":"2.5"}`,
		`{"m:dec":"2.50","m:in":"2.50","m:loose":"1.50"}`: `{"m:dec":"2.5","m:in":"2.5","m:loose":"1.5"}`,
		`{"m:dec":"1.0","m:in":"2.50"}`:                   ``,
		`{"m:l":[{"k":"1","v":"1.5"},{"k":"2","v":"2.5"}],"m:key":"2","m:pred":"1.50"}`: ``,
		`{"m:l":[{"k":"1","v":"1.5"},{"k":"2","v":"2.5"}],"m:key":"2","m:pred":"2.50"}`: `{"m:l":[{"k":"1","v":"1.5"},{"k":"2","v":"2.5"}],"m:key":"2","m:pred":"2.5"}`,
	} {
		if want == "" {
			want = in
		}
		tree := parseModules(t, load(t, "true()"), datatree.FormatJSONIETF, in)
		for range 2 { // Validate decides again
			if got, _ := serializeTree(t, tree); got != want {
				t.Errorf("got %s, want %s", got, want)
			}
			if err := tree.Validate(); err != nil {
				t.Errorf("%s: %v", in, err)
			}
		}
	}
	for id, derived := range map[string]string{``: "false", `"m:id":"up",`: "true"} {
		checkXPath(t, load, datatree.FormatJSONIETF, `{`+id+`"m:u":"up","m:z":"z"}`, []xpathCase{
			{"derived-from(../u, 'p:base')", derived},
		})
	}
	checkXPath(t, load, datatree.FormatXML, `<dec xmlns="urn:m">2.5</dec><w xmlns="urn:m">2.50</w><z xmlns="urn:m">z</z>`, []xpathCase{
		{"../w = '2.5'", "true"},
	})
}

// A default can be the instance that the value of a union needs, or need one itself.
func TestApplyDefaultsUnionMemberNeedsInstance(t *testing.T) {
	const module = `module m {
 yang-version 1.1; namespace "urn:m"; prefix p;
 leaf dec {type decimal64 {fraction-digits 2;} default 2.5;}
 leaf before {type string; default "2.5"; when "../w = '2.5'";}
 leaf after {type string; default "2.50"; when "../w = '2.50'";}
 leaf w {type union {type leafref {path /p:dec;} type string;}}
 leaf d {type union {type leafref {path /p:dec;} type string;} default "2.50";}
 leaf e {type union {type leafref {path /p:dec;} type string;} default "1.50";}
}`
	for in, want := range map[string]string{
		`{"m:w":"2.50"}`:               `{"m:dec":"2.5","m:before":"2.5","m:w":"2.5","m:d":"2.5","m:e":"1.50"}`,
		`{"m:dec":"1.5","m:w":"1.50"}`: `{"m:dec":"1.5","m:w":"1.5","m:d":"2.50","m:e":"1.5"}`,
	} {
		if got := applyDefaultsJSON(t, module, "m", in); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
		checkViolation(t, []cambium.Module{loadModSrc(t, module, "m")}, datatree.FormatJSONIETF, want, "")
	}
}

// The value of a list key, of a leaf-list and of unique has the member that the tree
// gives it, also in a path.
func TestUnionMemberNeedsInstanceInKeys(t *testing.T) {
	mods := []cambium.Module{loadModSrc(t, `module m {
 yang-version 1.1; namespace "urn:m"; prefix p;
 typedef u {type union {type leafref {path /p:dec;} type string;}}
 leaf dec {type decimal64 {fraction-digits 2;}}
 list l {key k; leaf k {type u;} leaf v {type string;}}
 list q {key id; unique v; leaf id {type string;} leaf v {type u; default "2.50";}}
 leaf-list ll {type u;}
 leaf i {type instance-identifier;}
 leaf ref {type leafref {path /p:i;}}
}`, "m")}
	for doc, want := range map[string]string{
		`{"m:l":[{"k":"2.50"},{"k":"2.5"}]}`:                                                 "",
		`{"m:dec":"2.5","m:l":[{"k":"2.50"},{"k":"2.5"}]}`:                                   "duplicate key",
		`{"m:ll":["2.50","2.5"]}`:                                                            "",
		`{"m:dec":"2.5","m:ll":["2.50","2.5"]}`:                                              "duplicate leaf-list value",
		`{"m:q":[{"id":"1"},{"id":"2","v":"2.5"}]}`:                                          "",
		`{"m:dec":"2.5","m:q":[{"id":"1"},{"id":"2","v":"2.5"}]}`:                            "unique constraint",
		`{"m:l":[{"k":"2.50"}],"m:i":"/m:l[k='2.50']"}`:                                      "",
		`{"m:l":[{"k":"2.50"}],"m:i":"/m:l[k='2.5']"}`:                                       "non-existent instance",
		`{"m:dec":"2.5","m:l":[{"k":"2.50"}],"m:i":"/m:l[k='2.500']"}`:                       "non-existent instance",
		`{"m:dec":"2.5","m:l":[{"k":"2.50"}],"m:i":"/m:l[k='2.5']"}`:                         "",
		`{"m:dec":"2.5","m:l":[{"k":"2.5"}],"m:i":"/m:l[k='2.50']"}`:                         "",
		`{"m:dec":"2.5","m:l":[{"k":"2.5"}],"m:i":"/m:l[k='2.50']","m:ref":"/m:l[k='2.5']"}`: "",
	} {
		checkViolation(t, mods, datatree.FormatJSONIETF, doc, want)
	}
}

// RFC 7950 section 9.13 and RFC 7951 section 6.11. yanglint 5.4.9 accepts and rejects
// the same values, except that it rejects a module that it does not know.
func TestInstanceIdentifierForm(t *testing.T) {
	mods := loadModules(t, []string{
		`module m {
 yang-version 1.1; namespace "urn:m"; prefix p;
 leaf a {type string;}
 container c {leaf x {type string;} leaf nx {type string;}}
 list l {key k; leaf k {type uint8;} leaf v {type string;}}
 list two {key "k j"; leaf k {type string;} leaf j {type string;}}
 leaf-list ll {type string;}
 list bare {config false; leaf v {type string;}}
 list state {config false; key k; leaf k {type string;}}
 leaf-list sl {config false; type string;}
 choice h {case one {leaf in-case {type string;}}}
 leaf ii {type instance-identifier {require-instance false;}}
 leaf need {type instance-identifier;}
 leaf u {type union {type instance-identifier {require-instance false;} type string;}}
}`,
		`module n {yang-version 1.1; namespace "urn:n"; prefix p; import m {prefix m;}
 augment /m:c {container y {leaf z {type string;}} leaf nx {type string;}}
}`,
	}, "m", "n")
	const data = `"m:a":"1","m:c":{"x":"1","nx":"1","n:nx":"1","n:y":{"z":"1"}},"m:l":[{"k":1,"v":"1"}],"m:two":[{"k":"a","j":"b"}],"m:ll":["v"],` +
		`"m:bare":[{"v":"1"}],"m:state":[{"k":"a"}],"m:sl":["v"],"m:in-case":"1"`
	const xmlNames = ` xmlns="urn:m" xmlns:m="urn:m" xmlns:q="urn:m" xmlns:n="urn:n"`
	check := func(f datatree.Format, text, canonical string, valid bool) {
		t.Helper()
		document := func(leaf string) string {
			if f == datatree.FormatXML {
				return `<` + leaf + xmlNames + `>` + text + `</` + leaf + `>`
			}
			return fmt.Sprintf(`{%s,"m:%s":%q}`, data, leaf, text)
		}
		want := ""
		if !valid {
			want = "not a valid instance-identifier"
		}
		checkViolation(t, mods, f, document("ii"), want)
		if f == datatree.FormatJSONIETF {
			checkViolation(t, mods, f, document("need"), want)
		}
		tree := parseModules(t, mods, f, document("u"))
		if !valid {
			canonical = text // in the string member
		}
		n, _ := tree.Find("u")
		if got, _ := n.LeafValue(); got != fmt.Sprintf("%q", canonical) {
			t.Errorf("%s: got %s, want %s", text, got, canonical)
		}
		if _, out := serializeTree(t, tree); strings.Contains(out, `<u xmlns="urn:m" xmlns:`) != valid {
			t.Errorf("%s: want a path in the union %v, got %s", text, valid, out)
		}
	}
	for text, canonical := range map[string]string{
		"/m:a":                 "/m:a",
		"/m:c/x":               "/m:c/x",
		"/m:c/n:nx":            "/m:c/n:nx",
		"/m:c/n:y/z":           "/m:c/n:y/z",
		"/m:l[k='1']/v":        "/m:l[k='1']/v",
		"/m:l[k='01']":         "/m:l[k='1']",
		"/m:l[k=1]":            "/m:l[k='1']",
		"/m:two[j='b'][k='a']": "/m:two[j='b'][k='a']",
		"/m:ll[.='v']":         "/m:ll[.='v']",
		"/m:bare[1]/v":         "/m:bare[1]/v",
		"/m:bare[01]":          "/m:bare[1]",
		"/m:state[1]":          "/m:state[1]",
		"/m:state[k='a']":      "/m:state[k='a']",
		"/m:sl[1]":             "/m:sl[1]",
		"/m:in-case":           "/m:in-case",
		"/ m:c / x ":           "/m:c/x",
		"/m:l [ k = '1' ] / v": "/m:l[k='1']/v",
	} {
		check(datatree.FormatJSONIETF, text, canonical, true)
	}
	for _, text := range []string{
		"", "a", "/", "/a", "//m:a", " /m:a", "/m:a/", "/m:nix", "/m:c/nix", "/m: a", "/:a",
		"/m:c/m:x", "/m:c/y", "/m:c/n:y/n:z", "/m:c/n:y/m:z", // qualified where it must not be, or not where it must
		"/m:l[m:k='1']", "/m:l[:k='1']", "/m:l[n:k='1']",
		"/m:l", "/m:l/v", "/m:l[1]", "/m:l[k='1'][k='1']", "/m:l[v='1']", "/m:l[k='1'][v='1']", "/m:l[k='x']", "/m:l[.='1']",
		"/m:two[k='a']", "/m:two[k='a'][1]",
		"/m:a[1]", "/m:a[.='1']", "/m:c[1]/x", "/m:c[x='1']",
		"/m:ll", "/m:ll[1]", "/m:ll[.='v'][.='v']",
		"/m:bare", "/m:bare[0]", "/m:bare[1][1]", "/m:bare[v='1']",
		"/m:h/one/in-case", "/m:l[k='1'", "/m:l[k]", "/m:l[k=x]",
	} {
		check(datatree.FormatJSONIETF, text, "", false)
	}
	for text, canonical := range map[string]string{
		"/q:c/q:x":        "/m:c/x",
		"/m:c/q:x":        "/m:c/x",
		"/q:c/n:nx":       "/m:c/n:nx",
		"/q:l[q:k='1']":   "/m:l[k='1']",
		"/q:ll[.='v']":    "/m:ll[.='v']",
		"/q:bare[1] /m:v": "/m:bare[1]/v",
	} {
		check(datatree.FormatXML, text, canonical, true)
	}
	for _, text := range []string{"/a", "/q:c/x", "/q:l[k='1']", "/q:l[n:k='1']", "/q:l", "/x:a", "/q:c/n:x"} {
		check(datatree.FormatXML, text, "", false)
	}
	checkViolation(t, mods, datatree.FormatJSONIETF, `{"m:ii":1}`, "expected a JSON string")
}

// RFC 7950 section 9.13: the value of a key must be valid for its type. White space in
// it counts. yanglint 5.4.9 gives the same verdicts.
func TestInstanceIdentifierKeyWhiteSpace(t *testing.T) {
	const invalid = "not a valid instance-identifier"
	for _, tc := range []struct{ typ, value, want string }{
		{`boolean;`, "true", ""},
		{`boolean;`, " true", invalid},
		{`boolean;`, "true ", invalid},
		{`boolean;`, "\ttrue", invalid},
		{`empty;`, "", ""},
		{`empty;`, " ", invalid},
		{`enumeration {enum a;}`, "a", ""},
		{`enumeration {enum a;}`, " a", invalid},
		{`uint8;`, " 7 ", ""},
		{`uint8;`, "07", ""},
		{`bits {bit a; bit b;}`, "b  a ", ""},
		{`string;`, " a ", ""},
		{`union {type boolean; type empty;}`, "", ""},
		{`union {type boolean; type empty;}`, " ", invalid},
		{`union {type boolean; type empty;}`, " true ", invalid},
		{`union {type boolean; type string;}`, " true ", ""},
		{`instance-identifier {require-instance false;}`, "/m:r", ""},
		{`instance-identifier {require-instance false;}`, " /m:r", invalid},
	} {
		mods := unionModule(t, `list l {config false; key k; leaf k {type `+tc.typ+`}} leaf-list ll {type `+tc.typ+`} leaf r {type instance-identifier {require-instance false;}}`)
		for _, path := range []string{"/m:l[k='" + tc.value + "']", "/m:ll[.='" + tc.value + "']"} {
			checkViolation(t, mods, datatree.FormatJSONIETF, fmt.Sprintf(`{"m:r":%q}`, path), tc.want)
		}
	}
}

// An empty qualifier is not a name in any encoding.
func TestIdentityWithEmptyQualifier(t *testing.T) {
	load := func(t *testing.T, must string) []cambium.Module {
		return []cambium.Module{loadModSrc(t, fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 identity base; identity up {base base;}
 leaf id {type identityref {base base;}}
 leaf u {type union {type identityref {base base;} type string;}}
 leaf z {type string; must %q;}
}`, must), "m")}
	}
	xml := func(name string) string { return `<` + name + ` xmlns="urn:m">:up</` + name + `>` }
	mods := load(t, "true()")
	checkViolation(t, mods, datatree.FormatJSONIETF, `{"m:id":":up"}`, "not an identity")
	checkViolation(t, mods, datatree.FormatXML, xml("id"), "not an identity")
	for f, doc := range map[datatree.Format]string{datatree.FormatJSONIETF: `{"m:u":":up"}`, datatree.FormatXML: xml("u")} {
		if got, _ := serializeTree(t, parseModules(t, mods, f, doc)); got != `{"m:u":":up"}` {
			t.Errorf("got %s", got)
		}
	}
	checkXPath(t, load, datatree.FormatJSONIETF, `{"m:id":"up","m:z":"z"}`, []xpathCase{
		{"../id = ':up'", "false"},
		{"../id = 'up'", "true"},
		{"derived-from-or-self(../id, ':up')", "skipped"},
	})
}

// RFC 7951 section 6.8 allows the module name for an identity of the own module, so it
// is there where the value would belong to another member without it.
func TestUnionRoundTrip(t *testing.T) {
	mods := loadModules(t, []string{
		`module far {yang-version 1.1; namespace "urn:far"; prefix p; identity base; identity up {base base;} identity x {base base;}}`,
		`module m {
 yang-version 1.1; namespace "urn:m"; prefix p; import far {prefix f;}
 identity base {base f:base;} identity up {base base;} identity x {base base;}
 leaf-list u {type union {type enumeration {enum up;} type identityref {base f:base;}}}
 leaf-list s {type union {type string {length 1..2;} type identityref {base base;}}}
 leaf-list i {type union {type identityref {base f:base;} type identityref {base base;} type string;}}
}`,
	}, "far", "m")
	for in, xml := range map[string]string{
		`{"m:u":["far:up","m:up","x","up"]}`: `<u xmlns="urn:m" xmlns:p="urn:far">p:up</u><u xmlns="urn:m" xmlns:p="urn:m">p:up</u><u xmlns="urn:m">x</u><u xmlns="urn:m">up</u>`,
		`{"m:s":["m:up","m:x","x"]}`:         `<s xmlns="urn:m" xmlns:p="urn:m">p:up</s><s xmlns="urn:m" xmlns:p="urn:m">p:x</s><s xmlns="urn:m">x</s>`,
		`{"m:i":["up","x"]}`:                 `<i xmlns="urn:m">up</i><i xmlns="urn:m">x</i>`,
	} {
		tree := parseModules(t, mods, datatree.FormatJSONIETF, in)
		if err := tree.Validate(); err != nil {
			t.Errorf("%s: %v", in, err)
		}
		gotJSON, gotXML := serializeTree(t, tree)
		if gotJSON != in || gotXML != xml {
			t.Errorf("got\n%s\n%s\nwant\n%s\n%s", gotJSON, gotXML, in, xml)
		}
		again := parseModules(t, mods, datatree.FormatXML, gotXML)
		if err := again.Validate(); err != nil {
			t.Errorf("%s: %v", gotXML, err)
		}
		if got, _ := serializeTree(t, again); got != in {
			t.Errorf("got %s after XML, want %s", got, in)
		}
	}
	// The form is only for the encoding.
	load := func(t *testing.T, must string) []cambium.Module {
		return []cambium.Module{loadModSrc(t, fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix p; identity base; identity up {base base;}
 leaf u {type union {type enumeration {enum up;} type identityref {base base;}}}
 leaf id {type identityref {base base;}}
 leaf z {type string; must %q;}
}`, must), "m")}
	}
	checkXPath(t, load, datatree.FormatJSONIETF, `{"m:u":"m:up","m:id":"up","m:z":"z"}`, []xpathCase{
		{"../u = ../id", "true"},
		{"string(../u) = string(../id)", "true"},
		{"../u = 'p:up'", "true"},
	})
}

// Two modules can have the same prefix, and a path can have names of both.
func TestInstanceIdentifierPrefixes(t *testing.T) {
	mods := loadModules(t, []string{
		`module far {yang-version 1.1; namespace "urn:far"; prefix p; identity base; identity one {base base;} leaf a {type string;}}`,
		`module near {yang-version 1.1; namespace "urn:near"; prefix p1; leaf a {type string;}}`,
		`module m {
 yang-version 1.1; namespace "urn:m"; prefix p; import far {prefix q;} import near {prefix r;}
 list l {key "k n"; leaf k {type instance-identifier {require-instance false;}} leaf n {type instance-identifier {require-instance false;}}}
 list i {key k; leaf k {type identityref {base q:base;}}}
 leaf r {type instance-identifier;}
 leaf s {type instance-identifier;}
}`,
	}, "far", "near", "m")
	const doc = `{"m:l":[{"k":"/far:a","n":"/near:a"}],"m:i":[{"k":"far:one"}],"m:r":"/m:l[k='/far:a'][n='/near:a']","m:s":"/m:i[k='far:one']"}`
	const xml = `<l xmlns="urn:m"><k xmlns:p="urn:far">/p:a</k><n xmlns:p1="urn:near">/p1:a</n></l><i xmlns="urn:m"><k xmlns:p="urn:far">p:one</k></i>` +
		`<r xmlns="urn:m" xmlns:p="urn:m" xmlns:p1="urn:far" xmlns:p11="urn:near">/p:l[p:k='/p1:a'][p:n='/p11:a']</r>` +
		`<s xmlns="urn:m" xmlns:p="urn:m" xmlns:p1="urn:far">/p:i[p:k='p1:one']</s>`
	for f, in := range map[datatree.Format]string{datatree.FormatJSONIETF: doc, datatree.FormatXML: xml} {
		tree := parseModules(t, mods, f, in)
		if err := tree.Validate(); err != nil {
			t.Error(err)
		}
		if gotJSON, gotXML := serializeTree(t, tree); gotJSON != doc || gotXML != xml {
			t.Errorf("got\n%s\n%s\nwant\n%s\n%s", gotJSON, gotXML, doc, xml)
		}
	}
}
