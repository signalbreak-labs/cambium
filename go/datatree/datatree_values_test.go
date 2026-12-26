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
	err := parseModules(t, mods, f, doc).Validate()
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
		`{"fm:v":"up active","m:rb":"active up"}`: "",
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
		`module m {yang-version 1.1; namespace "urn:m"; prefix p; import fm {prefix gm;} leaf ir {type instance-identifier;}}`,
	}, "fm", "gm", "m")
	const missing = "non-existent instance"
	for doc, want := range map[string]string{
		`{"gm:ga":"1","m:ir":"/gm:ga"}`:   "",
		`{"fm:ga":"1","m:ir":"/gm:ga"}`:   missing,
		`{"fm:ga":"1","m:ir":"/fm:ga"}`:   "",
		`{"fm:ga":"1","m:ir":"/gm:nix"}`:  missing,
		`{"fm:ga":"1","m:ir":"/ga"}`:      missing,
		`{"fm:ga":"1","m:ir":"nonsense"}`: missing,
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
	for decl, tc := range map[string]struct{ violation, derived string }{
		``:                   {"not an identity", "false"},
		` xmlns:fm="urn:zz"`: {"not an identity", "false"},
		` xmlns:fm="urn:fm"`: {"", "true"},
	} {
		checkViolation(t, load(t, "true()"), datatree.FormatXML, `<id xmlns="urn:m"`+decl+`>fm:one</id>`, tc.violation)
		checkXPath(t, load, datatree.FormatXML, `<u xmlns="urn:m"`+decl+`>fm:one</u><z xmlns="urn:m">z</z>`, []xpathCase{
			{"derived-from(../u, 'f:base')", tc.derived},
			{"../u = 'fm:one'", "true"},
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
