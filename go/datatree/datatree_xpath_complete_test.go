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

func TestXPathFunctionsComplete(t *testing.T) {
	const other = `module other {
 yang-version 1.1; namespace "urn:other"; prefix o;
 identity base;
 identity foo { base base; }
}`
	const base = `module m {
 yang-version 1.1; namespace "urn:m"; prefix p;
 import other { prefix o; }
 container c {
  leaf en-auto { type enumeration { enum zero; enum one; } }
  leaf en-exp { type enumeration { enum a { value 10; } enum b { value -3; } } }
  leaf en-union { type union { type uint8; type enumeration { enum hi { value 42; } } } }
  leaf txt { type string; }
  leaf sp { type string; }
  leaf nbsp { type string; }
  leaf utf { type string; }
  leaf empty { type string; }
  leaf id { type identityref { base o:base; } }
  leaf st { config false; type string; }
  list user {
   key uid;
   leaf uid { type string; }
   leaf home { type string; }
   leaf nick { type string; }
  }
  leaf-list tags { type string; ordered-by user; }
  leaf r-user { type leafref { path "../user/uid"; } }
  leaf r-user-nr { type leafref { path "../user/uid"; require-instance false; } }
  leaf r-id { type leafref { path "../id"; } }
  leaf r-tag { type leafref { path "../tags"; } }
  leaf r-st { type leafref { path "../st"; require-instance false; } }
  leaf r-union { type union { type leafref { path "../user/uid"; } type string; } }
  leaf ii-user { type instance-identifier; }
  leaf ii-leaf { type instance-identifier; }
  leaf ii-tag { type instance-identifier; }
  leaf ii-st { type instance-identifier; }
  leaf ii-nr { type instance-identifier { require-instance false; } }
  leaf ii-union { type union { type instance-identifier; type string; } }
  leaf z { type string; must %q; }
 }
}`
	const doc = `{"m:c":{
  "en-auto":"one",
  "en-exp":"b",
  "en-union":"hi",
  "txt":"  a\t b\r\nc  ",
  "sp":"a:b:c",
  "nbsp":"\u00a0hi\u00a0",
  "utf":"héllo",
  "empty":"",
  "id":"other:foo",
  "st":"secret",
  "user":[{"uid":"u1","home":"/h1","nick":"n1"},{"uid":"u2","home":"/h2","nick":"n2"}],
  "tags":["t1","t2"],
  "r-user":"u2",
  "r-user-nr":"missing",
  "r-id":"other:foo",
  "r-tag":"t2",
  "r-st":"secret",
  "r-union":"u1",
  "ii-user":"/m:c/user[uid='u1']",
  "ii-leaf":"/m:c/txt",
  "ii-tag":"/m:c/tags[.='t2']",
  "ii-st":"/m:c/st",
  "ii-nr":"/m:c/empty",
  "ii-union":"/m:c/user[uid='u2']/home",
  "z":"ok"
 }}`
	load := func(t *testing.T, must string) []cambium.Module {
		return loadModules(t, []string{other, fmt.Sprintf(base, must)}, "other", "m")
	}
	checkXPath(t, load, datatree.FormatJSONIETF, doc, []xpathCase{
		// enum-value()
		{"enum-value(../p:en-auto) = 1", "true"},
		{"enum-value(../p:en-exp) = -3", "true"},
		{"enum-value(../p:en-union) = 42", "true"},
		{"enum-value(../p:txt) = 0", "false"},
		{"not(enum-value(../p:txt))", "true"},
		{"not(enum-value(../p:missing))", "true"},
		{"string(enum-value(../p:txt)) = 'NaN'", "true"},

		// deref() on leafref
		{"deref(../p:r-user)/../p:home = '/h2'", "true"},
		{"deref(../p:r-user)[. = 'u2']/../p:nick = 'n2'", "true"},
		{"not(deref(../p:r-user-nr))", "true"},
		{"string(deref(../p:r-id)) = 'o:foo'", "true"},
		{"deref(../p:r-tag) = 't2'", "true"},
		{"not(deref(../p:r-st))", "true"}, // configOnly hides config false target
		{"deref(../p:r-union)/../p:home = '/h1'", "true"},
		{"not(deref(../p:txt))", "true"},
		{"not(deref(../p:missing))", "true"},

		// deref() on instance-identifier
		{"deref(../p:ii-user)/p:home = '/h1'", "true"},
		{"deref(../p:ii-leaf) = ../p:txt", "true"},
		{"normalize-space(deref(../p:ii-leaf)) = 'a b c'", "true"},
		{"deref(../p:ii-tag) = 't2'", "true"},
		{"not(deref(../p:ii-st))", "true"},
		{"deref(../p:ii-nr) = ''", "true"},
		{"deref(../p:ii-union) = '/h2'", "true"},

		// normalize-space()
		{"normalize-space(../p:txt) = 'a b c'", "true"},
		{"normalize-space(../p:nbsp) = ../p:nbsp", "true"},
		{"string-length(normalize-space(../p:nbsp)) = 4", "true"},
		{"normalize-space(../p:id) = 'o:foo'", "true"},
		{"normalize-space() = 'ok'", "true"},

		// translate()
		{"translate('bar', 'abc', 'ABC') = 'BAr'", "true"},
		{"translate('--aaa--', 'abc-', 'ABC') = 'AAA'", "true"},
		{"translate('abc', 'aa', 'XY') = 'Xbc'", "true"},
		{"translate(../p:utf, 'é', 'e') = 'hello'", "true"},

		// substring-before() / substring-after()
		{"substring-before(../p:sp, ':') = 'a'", "true"},
		{"substring-after(../p:sp, ':') = 'b:c'", "true"},
		{"substring-before(../p:sp, 'z') = ''", "true"},
		{"substring-after(../p:sp, 'z') = ''", "true"},
		{"substring-before(../p:sp, '') = ''", "true"},
		{"substring-after(../p:sp, '') = 'a:b:c'", "true"},
		{"substring-before(../p:id, ':') = 'o'", "true"},
		{"substring-after(../p:id, ':') = 'foo'", "true"},

		// name() / namespace-uri()
		{"name() = 'p:z'", "true"},
		{"name(..) = 'p:c'", "true"},
		{"name(../p:id) = 'p:id'", "true"},
		{"name(/) = ''", "true"},
		{"name(../p:txt/text()) = ''", "true"},
		{"namespace-uri() = 'urn:m'", "true"},
		{"namespace-uri(..) = 'urn:m'", "true"},
		{"namespace-uri(/) = ''", "true"},
		{"namespace-uri(../p:txt/text()) = ''", "true"},

		// lang() / id()
		{"lang('en')", "false"},
		{"count(id('a')) = 0", "true"},
	})

	// deref() on a when dummy node yields an empty node-set; enum-value() yields NaN.
	dummyMod := loadModSrc(t, `module d {
 yang-version 1.1; namespace "urn:d"; prefix d;
 leaf en { type enumeration { enum x { value 7; } } when "not(enum-value(.) = 7)"; }
 leaf tgt { type string; }
 leaf ref { type leafref { path "../tgt"; } when "not(deref(.))"; }
}`, "d")
	checkViolation(t, []cambium.Module{dummyMod}, datatree.FormatJSONIETF, `{"d:en":"x","d:tgt":"t","d:ref":"t"}`, "")

	// Cross-module augmented node name() and namespace-uri().
	aug := `module a {
 yang-version 1.1; namespace "urn:a"; prefix a;
 import m { prefix mp; }
 augment /mp:c {
  leaf ext { type string; must "name(.) = 'a:ext' and namespace-uri(.) = 'urn:a' and name(..) = 'mp:c' and namespace-uri(..) = 'urn:m'"; }
 }
}`
	augMods := loadModules(t, []string{other, fmt.Sprintf(base, "true()"), aug}, "other", "m", "a")
	checkViolation(t, augMods, datatree.FormatJSONIETF, `{"m:c":{"a:ext":"v"}}`, "")

	// deref() inside a leafref path statement (simple + predicated).
	derefLR := `module dl {
 yang-version 1.1; namespace "urn:dl"; prefix dl;
 list user {
  key uid;
  leaf uid { type string; }
  leaf home { type string; }
  list alias {
   key slot;
   leaf slot { type string; }
   leaf label { type string; }
  }
 }
 leaf logged-in { type leafref { path "/user/uid"; } }
 leaf home-dir { type leafref { path "deref(../logged-in)/../home"; } }
 leaf pick { type string; }
 leaf chosen { type leafref { path "deref(../logged-in)/../alias[slot=current()/../pick]/label"; } }
}`
	derefMods := []cambium.Module{loadModSrc(t, derefLR, "dl")}
	checkViolation(t, derefMods, datatree.FormatJSONIETF,
		`{"dl:user":[{"uid":"u1","home":"/home/a","alias":[{"slot":"s1","label":"L1"},{"slot":"s2","label":"L2"}]}],"dl:logged-in":"u1","dl:home-dir":"/home/a","dl:pick":"s1","dl:chosen":"L1"}`,
		"")
	checkViolation(t, derefMods, datatree.FormatJSONIETF,
		`{"dl:user":[{"uid":"u1","home":"/home/a"}],"dl:logged-in":"u1","dl:home-dir":"/home/wrong"}`,
		"no matching instance")
	checkViolation(t, derefMods, datatree.FormatJSONIETF,
		`{"dl:user":[{"uid":"u1","home":"/home/a","alias":[{"slot":"s1","label":"L1"},{"slot":"s2","label":"L2"}]}],"dl:logged-in":"u1","dl:home-dir":"/home/a","dl:pick":"s1","dl:chosen":"L2"}`,
		"no matching instance")
}

func TestXPathAxesAndNodeTests(t *testing.T) {
	const other = `module other {
 yang-version 1.1; namespace "urn:other"; prefix o;
}`
	const base = `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 import other { prefix o; }
 container p {
  leaf a { type string; }
  container b {
   leaf x { type string; }
   leaf y { type string; }
  }
  list l {
   key k;
   leaf k { type string; }
  }
  leaf empty { type string; }
  leaf z { type string; must %q; }
 }
 container q { leaf w { type string; } }
}`
	const doc = `{"m:p":{"a":"A","b":{"x":"X","y":"Y"},"l":[{"k":"1"},{"k":"2"},{"k":"3"}],"empty":"","z":"Z"},"m:q":{"w":"W"}}`
	load := func(t *testing.T, must string) []cambium.Module {
		return loadModules(t, []string{other, fmt.Sprintf(base, must)}, "other", "m")
	}
	checkXPath(t, load, datatree.FormatJSONIETF, doc, []xpathCase{
		// Explicit axes
		{"child::m:z = 'Z'", "false"},
		{"../child::m:a = 'A'", "true"},
		{"self::m:z = 'Z'", "true"},
		{"parent::m:p/m:a = 'A'", "true"},
		{"ancestor::*[1]/self::m:p", "true"},
		{"ancestor::m:p", "true"},
		{"count(ancestor::*) = 1", "true"},
		{"count(ancestor::node()) = 2", "true"},
		{"count(ancestor-or-self::*) = 2", "true"},
		{"../descendant::m:x = 'X'", "true"},
		{"count(../descendant::m:p) = 0", "true"},
		{"count(../descendant-or-self::m:p) = 1", "true"},
		{"../m:a/following-sibling::*[1]/self::m:b", "true"},
		{"count(../m:a/following-sibling::*) = 6", "true"},
		{"preceding-sibling::*[1]/self::m:empty", "true"},
		{"local-name(preceding-sibling::*) = 'a'", "true"}, // output is in document order
		{"../m:b/m:y/following::*[1]/self::m:l", "true"},
		{"../m:l[1]/m:k/following::m:k[1] = '2'", "true"},
		{"../m:l[1]/m:k/following::m:k[last()] = '3'", "true"},
		{"../m:l[3]/m:k/preceding::m:k[1] = '2'", "true"},
		{"../m:l[3]/m:k/preceding::m:k[position() = 2] = '1'", "true"},
		{"/m:q/m:w/preceding::m:a = 'A'", "true"},
		{"count(namespace::*) = 0", "true"},

		// Attribute axis placeholder
		{"count(@*) = 0", "true"},
		{"count(../@*) = 0", "true"},
		{"count(attribute::m:note) = 0", "true"},

		// Node tests
		{"../m:a/text() = 'A'", "true"},
		{"count(//text()) = 8", "true"}, // A, X, Y, 1, 2, 3, Z, W (empty has no text node)
		{"count(//text()/..) = 8", "true"},
		{"count(//comment()) = 0", "true"},
		{"count(//processing-instruction()) = 0", "true"},
		{"count(//processing-instruction('pi')) = 0", "true"},
		{"count(/self::*) = 0", "true"},
		{"count(/self::node()) = 1", "true"},
		{"../m:* = 'A'", "true"},
		{"count(../m:*) = 7", "true"},
		{"count(../o:*) = 0", "true"},
	})
}

func TestXPathFilterExpressions(t *testing.T) {
	const module = `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container p {
  leaf a { type string; }
  leaf b { type string; }
  list l { key k; leaf k { type string; } leaf v { type string; } }
  leaf r { type leafref { path "../l/k"; } }
  leaf z { type string; must %q; }
 }
}`
	const doc = `{"m:p":{"a":"A","b":"B","l":[{"k":"1","v":"one"},{"k":"2","v":"two"},{"k":"3","v":"three"}],"r":"2","z":"Z"}}`
	load := func(t *testing.T, must string) []cambium.Module {
		return []cambium.Module{loadModSrc(t, fmt.Sprintf(module, must), "m")}
	}
	checkXPath(t, load, datatree.FormatJSONIETF, doc, []xpathCase{
		{"(//m:k)[1] = '1'", "true"},
		{"(//m:k)[2] = '2'", "true"},
		{"(//m:k)[last()] = '3'", "true"},
		{"(../m:l)[2]/m:k = '2'", "true"},
		{"(../m:l/m:k)[2] = '2'", "true"},
		{"current()[. = 'Z']", "true"},
		{"current()[. = 'nope']", "false"},
		{"(../m:a | ../m:b)[2] = 'B'", "true"},
		{"deref(../m:r)[../m:k = '2']", "true"},
		{"((../m:l)[m:k > 1])[1]/m:k = '2'", "true"},
	})
}

func TestValidateStrictValidationAndDefaultLeafRefPredicates(t *testing.T) {
	// Zero-option Validate() checks predicated leafrefs by default.
	predSrc := `module refs {
 yang-version 1.1; namespace "urn:refs"; prefix r;
 list account { key name; leaf name { type string; } leaf alias { type string; } }
 leaf pick { type string; }
 leaf ref { type leafref { path "/r:account[r:name=current()/../r:pick]/r:alias"; } }
}`
	predMods := []cambium.Module{loadModSrc(t, predSrc, "refs")}
	predTree := parseModules(t, predMods, datatree.FormatJSONIETF, `{"refs:account":[{"name":"a","alias":"A"},{"name":"b","alias":"B"}],"refs:pick":"a","refs:ref":"B"}`)
	if err := predTree.Validate(); err == nil || !strings.Contains(err.Error(), "no matching instance") {
		t.Fatalf("expected default Validate() to reject bad predicated leafref, got %v", err)
	}

	strict := datatree.ValidationOptions{StrictValidation: true}
	for name, tc := range map[string]struct {
		schema string
		doc    string
	}{
		"unbound variable": {
			`module m { yang-version 1.1; namespace "urn:m"; prefix m; leaf x { type string; must "$v = 1"; } }`,
			`{"m:x":"a"}`,
		},
		"non-nodeset filter": {
			`module m { yang-version 1.1; namespace "urn:m"; prefix m; leaf x { type string; must "(1)[1]"; } }`,
			`{"m:x":"a"}`,
		},
		"invalid arg type": {
			`module m { yang-version 1.1; namespace "urn:m"; prefix m; leaf x { type string; must "bit-is-set('up', 'up')"; } }`,
			`{"m:x":"a"}`,
		},
		"opaque anydata": {
			`module m { yang-version 1.1; namespace "urn:m"; prefix m; anydata a; leaf x { type string; must "string(../a) = 'x'"; } }`,
			`{"m:a":{"k":"v"},"m:x":"a"}`,
		},
		"unresolved external instance-identifier": {
			`module m { yang-version 1.1; namespace "urn:m"; prefix m; leaf p { type instance-identifier; } }`,
			`{"m:p":"/other:node"}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			mod := loadModSrc(t, tc.schema, "m")
			tree := parseModules(t, []cambium.Module{mod}, datatree.FormatJSONIETF, tc.doc)
			err := tree.ValidateWithOptions(strict)
			if !errors.Is(err, datatree.ErrUnsupportedValidation) {
				t.Fatalf("expected ErrUnsupportedValidation, got %v", err)
			}
		})
	}

	t.Run("unenforced string pattern", func(t *testing.T) {
		mods := vendorModules(t, `module m { yang-version 1.1; namespace "urn:m"; prefix m; leaf s { type string { pattern 'a{,5}'; } } }`)
		tree := parseModules(t, mods, datatree.FormatJSONIETF, `{"m:s":"aa"}`)
		if err := tree.Validate(); err != nil {
			t.Fatalf("default Validate() should skip unenforced pattern, got %v", err)
		}
		if err := tree.ValidateWithOptions(strict); !errors.Is(err, datatree.ErrUnsupportedValidation) {
			t.Fatalf("expected ErrUnsupportedValidation, got %v", err)
		}
	})

	t.Run("valid tree with new XPath features passes strict", func(t *testing.T) {
		mod := loadModSrc(t, `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container p {
  leaf en { type enumeration { enum a { value 5; } } }
  leaf txt { type string; }
  list l { key k; leaf k { type string; } }
  leaf r { type leafref { path "../l/k"; } }
  leaf z { type string; must "enum-value(../en) = 5 and normalize-space(../txt) = 'a b' and translate('ab','a','c') = 'cb' and substring-before('a:b',':') = 'a' and substring-after('a:b',':') = 'b' and name(.) = 'm:z' and namespace-uri(.) = 'urn:m' and deref(../r) = '1' and (//m:k)[1] = '1' and ancestor::m:p and ../m:* = 'a' and not(lang('en')) and count(id('x')) = 0 and count(@*) = 0"; }
 }
}`, "m")
		tree := parseModules(t, []cambium.Module{mod}, datatree.FormatJSONIETF, `{"m:p":{"en":"a","txt":"  a  b ","l":[{"k":"1"}],"r":"1","z":"ok"}}`)
		if err := tree.ValidateWithOptions(strict); err != nil {
			t.Fatalf("expected nil error in strict mode, got %v", err)
		}
	})
}
