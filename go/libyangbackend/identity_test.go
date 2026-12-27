// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	b "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

const (
	identityBase = `module types {yang-version 1.1; namespace "urn:types"; prefix t; identity base; identity foo {base base;}}`
	// a module with the name that another module uses as a prefix
	identityOther = `module d {yang-version 1.1; namespace "urn:d"; prefix o; import types {prefix t;} identity foo {base t:base;}}`
)

// identityContext loads the named modules. Files for submodules are not loaded themselves.
func identityContext(t *testing.T, files map[string]string, modules ...string) *b.Context {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name+".yang"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, err := b.NewContext()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ctx.Close)
	if err := ctx.SetSearchPath(dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range modules {
		if err := ctx.LoadModule(name); err != nil {
			t.Fatal(err)
		}
	}
	return ctx
}

// The text of an identityref in a constraint has the prefix from the import statement,
// or that of the module itself (RFC 7950, section 9.10.3).
func TestTextOfIdentity(t *testing.T) {
	const imported, own, unknown, dnode = "types:foo", "m:own", "far:foo", "d:foo"
	for _, tc := range []struct {
		when  string
		value string
		want  bool
	}{
		{"string(../i) = 'd:foo'", imported, true},
		{"string(../i) = 'types:foo'", imported, false},
		{"string(../i) = 'foo'", imported, false},
		{"string(../i) = 'd:foo'", dnode, false},
		{"string(../i) = 'other:foo'", dnode, true},
		{"string(../i) = 'p:own'", own, true},
		{"string(../i) = 'own'", own, false},
		{"string(../i) = 'far:foo'", unknown, true},
		{"starts-with(../i, 'd:')", imported, true},
		{"starts-with(../i, 'd:')", dnode, false},
		{"substring-before(../i, ':') = 'd'", imported, true},
		{"concat(../i, '') = 'd:foo'", imported, true},
		{"string-length(../i) = 5", imported, true},
		{"string-length(../i) = 9", dnode, true},
		{"normalize-space(../i) = 'd:foo'", imported, true},
		{"contains(../i, 'types')", imported, false},
		{"re-match(../i, 'd:foo')", imported, true},
		{"string(../u) = 'd:foo'", imported, true},
		{"string(../r) = 'd:foo'", imported, true},
		{"string(deref(../r)) = 'd:foo'", imported, true},
		// comparisons know the identity, whatever text it has
		{"../i = 'd:foo'", imported, true},
		{"../i = 'd:foo'", dnode, false},
		{"../i = 'other:foo'", dnode, true},
		{"../i = 'own'", own, true},
		{"../i = ../j", imported, true},
		{"string(../i) = string(../j)", imported, true},
		{"string(../i) = ../j", imported, true},
		{"../j = string(../i)", dnode, true},
		{"../i != string(../j)", dnode, false},
		{"concat(../i, '') = ../j", imported, true},
		{"../i = concat('d', ':foo')", imported, true},
		{"../l[k = ../i]", imported, true},
		{"../l[k = string(../i)]", imported, true},
		{"../l[k = string(../i)]", dnode, true},
		{"../l[k = 'd:foo']", dnode, false},
		{"../l[k = string('own')]", own, true},
		// the result of a function is text, not a name that an expression has for an identity
		{"../i = concat('p:', 'own')", own, true},
		{"../i = concat('own', '')", own, false},
		{"concat('own', '') = ../i", own, false},
		{"../i != concat('own', '')", own, true},
		{"../i = normalize-space('own')", own, false},
		{"../i = translate('own', 'x', 'y')", own, false},
		{"../i = substring('own', 1)", own, false},
		{"../i = substring-before('own;', ';')", own, false},
		{"../i = substring-after(../i, ':')", own, false},
		{"../u = concat('own', '')", own, false},
		{"../l[k = concat('own', '')]", own, false},
		{"../l[k = concat('p:', 'own')]", own, true},
		{"../i = normalize-space(string(../i))", own, true},
		{"../i = normalize-space(concat('p:', 'own'))", own, true},
		{"../i = normalize-space(concat('m:', 'own'))", own, false},
		{"../l[k = normalize-space(string(../i))]", own, true},
		{"../i = string(concat('own', ''))", own, false},
		{"../i = string(true())", "m:true", false},
		{"../l[k = string(true())]", "m:true", false},
		{"derived-from-or-self(../i, ../j)", imported, true},
		{"derived-from-or-self(../i, ../j)", dnode, true},
		{"name(../i) = 'p:i'", imported, true},
	} {
		t.Run(tc.when+" for "+tc.value, func(t *testing.T) {
			ctx := constraintContext(t, "types", identityBase, "d", identityOther,
				"far", strings.NewReplacer("module d ", "module far ", "urn:d", "urn:far").Replace(identityOther),
				"m", `module m {yang-version 1.1; namespace "urn:m"; prefix p; import types {prefix d;} import d {prefix other;}
 identity own {base d:base;} identity true {base d:base;}
 container c {
  leaf i {type identityref {base d:base;}} leaf j {type identityref {base d:base;}}
  leaf u {type union {type identityref {base d:base;} type string;}} leaf r {type leafref {path "../i";}}
  list l {key k; leaf k {type identityref {base d:base;}}}
  leaf x {type string; default yes; when "`+tc.when+`";}
  leaf other {type string;}
 }}`)
			doc := strings.ReplaceAll(`{"m:c":{"i":"V","j":"V","u":"V","r":"V","l":[{"k":"V"}]}}`, "V", tc.value)
			tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(doc))
			if err != nil {
				t.Fatalf("%v %+v", err, diagnosticsOf(err))
			}
			defer tree.Close()
			if got := len(selectPaths(t, tree, "/m:c/x")) == 1; got != tc.want {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// A name without a prefix is one of the module with the expression, also if another module
// uses the grouping that has it (RFC 7950, section 5.4).
func TestDerivedFromInGrouping(t *testing.T) {
	for _, must := range []string{
		"derived-from(i, 'base')", "derived-from-or-self(i, 'red')", "derived-from-or-self(i, name)", "derived-from(i, concat('ba', 'se'))",
		"not(derived-from(i, 'red'))", "not(derived-from-or-self(i, 'blue'))", "derived-from(i, 'g:base')", "../box[derived-from(i, 'base')]",
	} {
		for name, user := range map[string]string{
			"other names": "", "same names": "identity base; identity red; identity blue;",
		} {
			for _, submodule := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s with %s, submodule %v", must, name, submodule), func(t *testing.T) {
					body := `identity base; identity red {base base;} identity blue {base base;}
 grouping fields {container box {leaf i {type identityref {base base;}} leaf name {type string;} must "` + must + `";}}`
					files := map[string]string{
						"grp": `module grp {yang-version 1.1; namespace "urn:g"; prefix g; ` + body + "}",
						"m":   `module m {yang-version 1.1; namespace "urn:m"; prefix p; import grp {prefix gr;} ` + user + ` uses gr:fields;}`,
					}
					if submodule {
						files["grp"] = `module grp {yang-version 1.1; namespace "urn:g"; prefix g; include part;}`
						files["part"] = `submodule part {yang-version 1.1; belongs-to grp {prefix g;} ` + body + "}"
					}
					tree, err := identityContext(t, files, "grp", "m").Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(`{"m:box":{"i":"grp:red","name":"red"}}`))
					if err != nil {
						t.Fatalf("%v %+v", err, diagnosticsOf(err))
					}
					tree.Close()
				})
			}
		}
	}
}

// The other node of a comparison gets the same text of an identity as a function.
func TestCompareIdentityWithNode(t *testing.T) {
	const imported, own, dnode, unknown = "types:foo", "m:own", "d:foo", "far:foo"
	for _, tc := range []struct {
		value, text string
		want        bool
	}{
		{imported, "alias:foo", true},
		{imported, "types:foo", false},
		{imported, "foo", false},
		{dnode, "types:foo", true},
		{dnode, "d:foo", false},
		{own, "p:own", true},
		{own, "m:own", false},
		{own, "own", false},
		{unknown, "far:foo", true},
	} {
		for _, when := range []string{
			"../i = ../s", "../s = ../i", "not(../i != ../s)", "../u = ../s", "../l[k = current()/../s]", "../l[current()/../s = k]",
			"../l[k = string(current()/../s)]", "../n[. = current()/../s]", "string(../i) = ../s", "../i = string(../s)",
		} {
			t.Run(when+" for "+tc.value+" and "+tc.text, func(t *testing.T) {
				ctx := constraintContext(t, "types", identityBase, "d", identityOther,
					"far", strings.NewReplacer("module d ", "module far ", "urn:d", "urn:far").Replace(identityOther),
					"m", `module m {yang-version 1.1; namespace "urn:m"; prefix p; import types {prefix alias;} import d {prefix types;}
 identity own {base alias:base;}
 container c {
  leaf i {type identityref {base alias:base;}} leaf s {type string;}
  leaf u {type union {type identityref {base alias:base;} type string;}}
  list l {key k; leaf k {type identityref {base alias:base;}}} leaf-list n {type identityref {base alias:base;}}
  leaf x {type string; default yes; when "`+when+`";}
 }}`)
				doc := strings.NewReplacer("V", tc.value, "S", tc.text).Replace(`{"m:c":{"i":"V","s":"S","u":"V","l":[{"k":"V"}],"n":["V"]}}`)
				tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(doc))
				if err != nil {
					t.Fatalf("%v %+v", err, diagnosticsOf(err))
				}
				defer tree.Close()
				if got := len(selectPaths(t, tree, "/m:c/x")) == 1; got != tc.want {
					t.Errorf("got %v, want %v", got, tc.want)
				}
			})
		}
	}
}

// The prefix of a module can be the name of another one, also of one that the
// module with the expression does not import.
func TestIdentityWithPrefixOfOtherModule(t *testing.T) {
	const typedef = ` typedef id {type identityref {base t:base;}}}`
	for name, module := range map[string]string{
		"derived":   strings.TrimSuffix(identityOther, "}") + typedef,
		"missing":   `module d {yang-version 1.1; namespace "urn:d"; prefix o; import types {prefix t;}` + typedef,
		"unrelated": `module d {yang-version 1.1; namespace "urn:d"; prefix o; import types {prefix t;} identity foo;` + typedef,
	} {
		for when, want := range map[string]bool{
			"../i = 'types:foo'": false, "../l[k = 'types:foo']": false, "../i != 'types:foo'": true,
			"../i = ../j": true, "../l[k = ../i]": true, "../l[k = string(../i)]": true,
		} {
			t.Run(name+" "+when, func(t *testing.T) {
				imports := "import d {prefix types;}"
				if strings.Contains(when, "'") {
					imports += " import types {prefix alias;}"
				}
				ctx := constraintContext(t, "types", identityBase, "d", module, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix p; `+imports+`
 container c {leaf i {type types:id;} leaf j {type types:id;} list l {key k; leaf k {type types:id;}} leaf x {type string; default yes; when "`+when+`";}}}`)
				tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(`{"m:c":{"i":"types:foo","j":"types:foo","l":[{"k":"types:foo"}]}}`))
				if err != nil {
					t.Fatalf("%v %+v", err, diagnosticsOf(err))
				}
				defer tree.Close()
				if got := len(selectPaths(t, tree, "/m:c/x")) == 1; got != want {
					t.Errorf("got %v, want %v", got, want)
				}
			})
		}
	}
}

// A submodule has its own prefixes.
func TestTextOfIdentityInSubmodule(t *testing.T) {
	ctx := identityContext(t, map[string]string{"types": identityBase, "part": `submodule part {yang-version 1.1; belongs-to m {prefix own;} import types {prefix sub;}
 grouping g {leaf a {type string; default a; when "string-length(../i) = 7 and substring-before(../i, ':') = 'sub'";}}
 container s {leaf i {type identityref {base sub:base;}} uses g; leaf b {type string; default b; when "string(../i) = concat('own', ':here')";}}}`,
		"m": `module m {yang-version 1.1; namespace "urn:m"; prefix p; import types {prefix d;} include part; identity here {base d:base;}
 container c {leaf i {type identityref {base d:base;}} uses g;}}`}, "types", "m")
	for value, want := range map[string]string{
		"types:foo": `"m:c":{"i":"types:foo","a":"a"},"m:s":{"i":"types:foo","a":"a"}`,
		"m:here":    `"m:c":{"i":"here"},"m:s":{"i":"here","b":"b"}`,
	} {
		tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(strings.ReplaceAll(`{"m:s":{"i":"V"},"m:c":{"i":"V"}}`, "V", value)))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tree.Close)
		if got := dataWithDefaults(t, tree, b.FormatJSONIETF); got != "{"+want+"}" {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}

// Select has no module with prefixes, so names in a value are those of modules.
func TestSelectIdentityText(t *testing.T) {
	ctx := constraintContext(t, "types", identityBase, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix p; import types {prefix d;} leaf i {type identityref {base d:base;}}}`)
	tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(`{"m:i":"types:foo"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	checkSelect(t, tree, "/m:i[string(.) = 'types:foo' and starts-with(., 'types:') and . = 'types:foo']", []string{"/m:i"})
	checkSelect(t, tree, "/m:i[string(.) = 'd:foo' or . = 'd:foo']", nil)
}
