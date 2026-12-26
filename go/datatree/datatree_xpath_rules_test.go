// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
	"github.com/signalbreak-labs/cambium/go/datatree"
)

// Rules of XPath 1.0 and RFC 7950 for must and when expressions. libxml2 2.12
// gives the same results for the expressions that use neither YANG types nor
// YANG functions, except that it also reads and writes exponents and that
// round(0.49999999999999994) is 1 there.

type xpathCase struct{ expr, want string }

// xpathVerdict validates the same data against a must with expr and one with
// not(expr). A skipped expression passes both, so it cannot look like a true
// one. load returns the bound modules for the must expression it is given.
func xpathVerdict(t *testing.T, load func(t *testing.T, must string) []cambium.Module, f datatree.Format, doc, expr string) string {
	t.Helper()
	holds := func(must string) bool {
		tree, err := datatree.ParseModules(load(t, must), f, []byte(doc))
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		err = tree.Validate()
		var ve *datatree.ValidationError
		if err != nil && (!errors.As(err, &ve) || len(ve.Violations) != 1 || !strings.Contains(ve.Violations[0], "must condition")) {
			t.Fatalf("want one failed must at most, got %v", err)
		}
		return err == nil
	}
	switch yes, no := holds(expr), holds("not("+expr+")"); {
	case yes && no:
		return "skipped"
	case yes:
		return "true"
	case no:
		return "false"
	default:
		return "contradiction"
	}
}

func checkXPath(t *testing.T, load func(t *testing.T, must string) []cambium.Module, f datatree.Format, doc string, cases []xpathCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.expr, func(t *testing.T) {
			if got := xpathVerdict(t, load, f, doc, tc.expr); got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}
}

// The leaf x inside c comes before the leaf x of p, and p comes before q.
const (
	rulesModule = `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container p {
  container c {container in {leaf x {type string;}} leaf x {type string;}}
  leaf x {type string;}
  list l {key k; leaf k {type string;} leaf-list v {type string; ordered-by user;}}
  leaf n {type uint32;}
  leaf exp {type string;} leaf plus {type string;} leaf word {type string;}
  leaf under {type string;} leaf nbsp {type string;} leaf spaced {type string;}
  leaf long {type string;}
  leaf empty {type string;}
  leaf div {type string;}
  leaf z {type string; must %q;}
 }
 container q {leaf x {type string;}}
}`
	rulesData = `<p xmlns="urn:m"><c><in><x>first</x></in><x>second</x></c><x>third</x>` +
		`<l><k>1</k><v>a</v><v>b</v></l><l><k>2</k><v>c</v><v>d</v></l><l><k>3</k><v>e</v></l>` +
		`<n>2469135</n><exp>1e3</exp><plus>+1</plus><word>Infinity</word><under>1_000</under>` +
		"<nbsp>\u00a05</nbsp><spaced> \t5\n</spaced><long>%s</long><empty/><div>4</div><z>z</z></p>" +
		`<q xmlns="urn:m"><x>last</x></q>`
)

func checkRules(t *testing.T, cases []xpathCase) {
	t.Helper()
	load := func(t *testing.T, must string) []cambium.Module {
		return []cambium.Module{loadModSrc(t, fmt.Sprintf(rulesModule, must), "m")}
	}
	checkXPath(t, load, datatree.FormatXML, fmt.Sprintf(rulesData, strings.Repeat("9", 400)), cases)
}

// XPath 1.0 section 3.7: a name after an operand is an operator, also when a
// parenthesis follows.
func TestXPathOperatorNameBeforeParenthesis(t *testing.T) {
	checkRules(t, []xpathCase{
		{"true() and (false())", "false"},
		{"true() and (false() or true())", "true"},
		{"false() or (true())", "true"},
		{"false() or(false())", "false"},
		{"../m:x and (../m:none or ../m:n)", "true"},
		{"../m:x = 'third' and (../m:none or ../m:n = 1)", "false"},
		{"6 div (1 + 1) = 3", "true"},
		{"7 mod (2 + 2) = 3", "true"},
		{"2 * (1 + 2) = 6", "true"},
		{"../m:div div (2) = 2", "true"},
		{"../m:l[m:k = 2 and (m:v = 'c')]/m:v = 'd'", "true"},
	})
}

// XPath 1.0 section 2.4: a position counts the nodes that one context node
// selects.
func TestXPathPositionPerContextNode(t *testing.T) {
	checkRules(t, []xpathCase{
		{"count(//m:k[1]) = 3", "true"},
		{"count(//m:k[2]) = 0", "true"},
		{"count(//m:k[-1 + 2]) = 3", "true"},
		{"count(//m:k[not(position() > 1)]) = 3", "true"},
		{"count(//m:k[. > 1][1]) = 2", "true"},
		{"count(../m:l/m:v[1]) = 3", "true"},
		{"../m:l/m:v[1] = 'c'", "true"},
		{"../m:l/m:v[2] = 'd'", "true"},
		{"../m:l/m:v[2] = 'c'", "false"},
		{"count(../m:l/m:v[last()]) = 3", "true"},
		{"../m:l/m:v[last()] = 'd'", "true"},
		{"count(../m:l/m:v[last() = 1]) = 1", "true"},
		{"count(../m:l[m:v[2]]) = 2", "true"},
		{"count(/*/*[last()]) = 2", "true"},
		{"count(//m:x[1]) = 4", "true"},
		// One context node selects all entries.
		{"../m:l[2]/m:k = 2", "true"},
		{"//m:l[last()]/m:k = 3", "true"},
		{"//m:l[last() - 1]/m:k = 2", "true"},
		{"../m:l[2][1]/m:k = 2", "true"},
	})
}

func TestApplyDefaultsPositionPerContextNode(t *testing.T) {
	const schema = `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 list l {key k; leaf k {type string;} list v {key r; leaf r {type string;} leaf up {type boolean;}}}
 leaf d {type string; default on; when "/m:l/m:v[1]/m:up = 'true'";}
 leaf e {type string; default on; when "/m:l/m:v[2]/m:up = 'true'";}
}`
	got := applyDefaultsJSON(t, schema, "m", `{"m:l":[{"k":"1","v":[{"r":"a","up":false}]},{"k":"2","v":[{"r":"a","up":true}]}]}`)
	const want = `{"m:l":[{"k":"1","v":[{"r":"a","up":false}]},{"k":"2","v":[{"r":"a","up":true}]}],"m:d":"on"}`
	if got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// XPath 1.0 section 4.2: the string-value of a node-set is that of the node
// that is first in document order.
func TestXPathDocumentOrder(t *testing.T) {
	checkRules(t, []xpathCase{
		{"string(//m:x) = 'first'", "true"},
		{"string(//*//m:x) = 'first'", "true"},
		{"starts-with(//m:x, 'f')", "true"},
		{"string-length(//m:x) = 5", "true"},
		{"concat(../m:x | ../m:c/m:x, '') = 'second'", "true"},
		{"string(../m:c/m:x | ../m:x) = 'second'", "true"},
		{"string(/m:q/m:x | //m:in/m:x) = 'first'", "true"},
		{"local-name(//m:x/..) = 'p'", "true"},
		{"local-name(../m:z | ../m:c) = 'c'", "true"},
		{"local-name(. | ..) = 'p'", "true"},
		{"number(../m:l[3]/m:k | ../m:l[1]/m:k) = 1", "true"},
		{"count(//*//m:x) = 4", "true"},
		{"count(//.//m:x | //m:x) = 4", "true"},
		{"//m:x = 'last'", "true"},
	})
}

// A condition on an absent node has a context node that is not in the tree.
func TestApplyDefaultsDocumentOrder(t *testing.T) {
	const schema = `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container c {leaf x {type string;}}
 leaf x {type string;}
 container o {
  leaf d {type string; default on; when "string(//m:x) = 'in' and local-name(. | ..) = 'o' and string(. | /m:x) = 'out'";}
  leaf e {type string; default on; when "string(//m:x) = 'out'";}
 }
}`
	got := applyDefaultsJSON(t, schema, "m", `{"m:c":{"x":"in"},"m:x":"out","m:o":{}}`)
	const want = `{"m:c":{"x":"in"},"m:x":"out","m:o":{"d":"on"}}`
	if got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// RFC 7950 section 7.21.5: a condition of a data node sees one dummy node, with
// no value and no children, in place of all instances of that node, also when
// there are none. yanglint 5.4.9 gives the same results, except that it puts
// white space into the string-value of a container and rejects a condition that
// uses the value or the children of its own node.
func TestWhenOnAbsentNodeSeesDummy(t *testing.T) {
	const module = `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container c {
  leaf a {type string;}
  leaf d {type string; default d; when %q;}
  leaf z {type string;}
 }
 leaf last {type string;}
}`
	for _, tc := range []struct {
		when  string
		added bool
	}{
		{"count(../d) = 0", false},
		{"not(../d)", false},
		{"count(../*) = 2", false},
		{"count(../*) = 3", true},
		{"count(../d | .) = 1", true},
		{"count(//m:d) = 1", true},
		{"count(//.) = 9", true},
		{"count(/m:c//node()) = 5", true},
		{"count(../d/node() | ../d/*) = 0", true},
		{"string(../d) = ''", true},
		{"../d = 'd'", false},
		{"not(../d = 'd')", true},
		{"string(..) = '1Z'", true},
		// The dummy has the place that the schema gives the node.
		{"local-name(../*[2]) = 'd'", true},
		{"local-name(../*[last()]) = 'z'", true},
		{"string(. | ../z) = ''", true},
		{"string(. | ../a) = '1'", true},
		{"string(. | ../a/node()) = '1'", true},
		{"string(. | /m:last) = ''", true},
		{"local-name(.. | .) = 'c'", true},
	} {
		t.Run(tc.when, func(t *testing.T) {
			mod := loadModSrc(t, fmt.Sprintf(module, tc.when), "m")
			tree := parseModules(t, []cambium.Module{mod}, datatree.FormatJSONIETF, `{"m:c":{"a":"1","z":"Z"},"m:last":"L"}`)
			if err := tree.ApplyDefaults(); err != nil {
				t.Fatal(err)
			}
			if got, _ := serializeTree(t, tree); strings.Contains(got, `"d":"d"`) != tc.added {
				t.Errorf("want added=%v, got %s", tc.added, got)
			}
			// Whether the node exists makes no difference to its condition.
			if err := tree.Validate(); err != nil {
				t.Errorf("after ApplyDefaults: %v", err)
			}
		})
	}
}

func TestWhenOnPresentNodeSeesDummy(t *testing.T) {
	const module = `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container c {
  leaf a {type string;}
  leaf-list v {type string; %s}
  list l {key k; %s leaf k {type string;}}
  container g {presence g; %s leaf x {type string;}}
  leaf z {type string;}
 }
}`
	const doc = `{"m:c":{"a":"1","v":["p","q"],"l":[{"k":"r"},{"k":"s"}],"g":{"x":"t"},"z":"Z"}}`
	for _, tc := range []struct {
		node, when string
		valid      bool
	}{
		{"v", "count(../v) = 1", true},
		{"v", "count(../v) = 2", false},
		{"v", "../v = 'p'", false},
		{"v", "count(../*) = 6", true},
		{"v", "string(..) = '1rstZ'", true},
		{"l", "count(../l) = 1", true},
		{"l", "count(../l) = 2", false},
		{"l", "../l/k", false},
		{"l", "count(//m:k) = 0", true},
		{"l", "local-name(../*[4]) = 'l' and local-name(../*[5]) = 'g'", true},
		{"g", "../g/x", false},
		{"g", "count(..//*) = 9", true},
	} {
		t.Run(tc.node+" "+tc.when, func(t *testing.T) {
			whens := map[string]any{"v": "", "l": "", "g": ""}
			whens[tc.node] = fmt.Sprintf("when %q;", tc.when)
			err := validateOne(t, loadModSrc(t, fmt.Sprintf(module, whens["v"], whens["l"], whens["g"]), "m"), doc)
			if (err == nil) != tc.valid {
				t.Errorf("want valid=%v, got %v", tc.valid, err)
			}
		})
	}
}

// The value of the dummy is empty, whatever the type of the node is.
func TestWhenDummyHasNoIdentity(t *testing.T) {
	const grouping = `module g {
 yang-version 1.1; namespace "urn:g"; prefix g;
 identity base; identity one {base base;}
 grouping leaves {leaf d {type identityref {base base;} default one; when "../d = '' and not(../d = 'g:one')";}}
}`
	const module = `module m {yang-version 1.1; namespace "urn:m"; prefix m; import g {prefix g;} container c {uses g:leaves;}}`
	tree := parseModules(t, loadModules(t, []string{grouping, module}, "m"), datatree.FormatJSONIETF, `{"m:c":{}}`)
	if err := tree.ApplyDefaults(); err != nil {
		t.Fatal(err)
	}
	got, _ := serializeTree(t, tree)
	if want := `{"m:c":{"d":"g:one"}}`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	if err := tree.Validate(); err != nil {
		t.Error(err)
	}
}

func TestWhenNodeOrder(t *testing.T) {
	for name, tc := range map[string]struct{ body, doc string }{
		"present node after its parent": {
			`container o {leaf d {type string; when "local-name(. | ..) = 'o'";}}`, `{"m:o":{"d":"x"}}`,
		},
		// A false condition takes the mandatory leaf away.
		"absent node after its absent parent": {
			`container o {container a {container b {leaf d {type string; mandatory true; when "local-name(.. | ../..) = 'b'";}}}}`, `{"m:o":{}}`,
		},
		"absent mandatory node": {
			`container o {leaf d {type string; mandatory true; when "not(../d)";}}`, `{"m:o":{}}`,
		},
		"absent node after the content of a sibling": {
			`container o {container c {leaf x {type string;}} leaf d {type string; mandatory true; when "string(. | ../c/x) = ''";}}`, `{"m:o":{"c":{"x":"X"}}}`,
		},
		"absent first node": {
			`container o {leaf d {type string; mandatory true; when "string(. | ../x) = 'X'";} leaf x {type string;}}`, `{"m:o":{"x":"X"}}`,
		},
		"text node before the next leaf": {
			`container o {leaf a {type string;} leaf b {type string; must "string(../b | ../a/node()) = 'A'";}}`, `{"m:o":{"a":"A","b":"B"}}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			mod := loadModSrc(t, `module m {yang-version 1.1; namespace "urn:m"; prefix m; `+tc.body+`}`, "m")
			if err := validateOne(t, mod, tc.doc); err != nil {
				t.Error(err)
			}
		})
	}
}

// RFC 7950 section 7.21.5: the condition of an augment sees none of the nodes
// that the augment adds, nor their text.
func TestAugmentWhenSeesNoAugmentedText(t *testing.T) {
	const base = `module m {yang-version 1.1; namespace "urn:m"; prefix m; container o {leaf k {type string;}}}`
	for _, when := range []string{"count(.//.) = 3", "count(.//node()) = 2", "count(*) = 1", "string(.) = 'K'", ". = 'K'"} {
		aug := fmt.Sprintf(`module n {yang-version 1.1; namespace "urn:n"; prefix n; import m {prefix m;}
 augment "/m:o" {when %q; leaf a {type string;} leaf b {type string;}}}`, when)
		tree := parseModules(t, loadModules(t, []string{base, aug}, "m", "n"), datatree.FormatJSONIETF, `{"m:o":{"k":"K","n:a":"x","n:b":"y"}}`)
		if err := tree.Validate(); err != nil {
			t.Errorf("%s: %v", when, err)
		}
	}
}

func TestAugmentWhenSeesNoAugmentedAnydata(t *testing.T) {
	const base = `module m {yang-version 1.1; namespace "urn:m"; prefix m; container o {leaf k {type string;}}}`
	const aug = `module n {yang-version 1.1; namespace "urn:n"; prefix n; import m {prefix m;}
 augment "/m:o" {when "count(.//.) = 4 or contains(., 'x')"; anydata a;}}`
	tree := parseModules(t, loadModules(t, []string{base, aug}, "m", "n"), datatree.FormatJSONIETF, `{"m:o":{"k":"K","n:a":{"n:x":"x"}}}`)
	if err := tree.Validate(); err == nil || !strings.Contains(err.Error(), "when condition") {
		t.Errorf("want a false condition, got %v", err)
	}
}

// The content of anydata is not in the tree, so an expression that needs it
// gives no verdict.
func TestXPathOpaqueContentIsSkipped(t *testing.T) {
	const module = `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container p {
  leaf x {type string;} anydata any; anydata none; anyxml xml; leaf y {type string;}
  leaf d {type string; default on; when "string(../any) = ''";}
  leaf z {type string; must %q;}
 }
}`
	const doc = `{"m:p":{"x":"1","any":{"m:in":{"x2":"yy"}},"none":{},"xml":{"m:x\u0033":1e999,"m:x4":"\u003cx\u003e"},"y":"3","z":"z"}}`
	load := func(t *testing.T, must string) []cambium.Module {
		return []cambium.Module{loadModSrc(t, fmt.Sprintf(module, must), "m")}
	}
	checkXPath(t, load, datatree.FormatJSONIETF, doc, []xpathCase{
		{"contains(../any, 'yy')", "skipped"},
		{"contains(.., 'yy')", "skipped"},
		{"string(../any) = ''", "skipped"},
		{"../any = 'yy'", "skipped"},
		{"../any != 'yy'", "skipped"},
		{"../any > 0", "skipped"},
		{"../any + 1 = 2", "skipped"},
		{"-../any = 2", "skipped"},
		{"sum(../x | ../any) = 1", "skipped"},
		{"../*[. = 'yy']", "skipped"},
		{"(../any | ../y) = 4", "skipped"},
		{"../xml = 'a'", "skipped"},
		{"../any/node()", "skipped"},
		{"../any/*", "skipped"},
		{"../any/m:in", "skipped"},
		{"count(../any//.) = 1", "skipped"},
		{"//m:x2", "skipped"},
		{"//m:x3", "skipped"},
		{"count(//*) = 8", "skipped"},
		{"../any[string(.) = 'yy']", "skipped"},
		// These do not need it.
		{"../any", "true"},
		{"not(../any)", "false"},
		{"boolean(../any)", "true"},
		{"count(../any | ../xml) = 2", "true"},
		{"../any = true()", "true"},
		{"local-name(../any) = 'any'", "true"},
		{"../any/..", "true"},
		{"../any/m:other", "false"},
		{"count(//m:x4/m:in) = 0", "skipped"},
		{"count(../*) = 6", "true"},
		{"count(//m:x) = 1", "true"},
		{"count(//m:y) = 1", "true"},
		{"string(../x | ../any) = '1'", "true"},
		{"(../any | ../y) = 3", "true"},
		{"(../any | ../y) != 4", "true"},
		{"string(../none) = ''", "true"},
		{"../none/node()", "false"},
		{"count(../none//.) = 1", "true"},
	})
	tree := parseModules(t, load(t, "true()"), datatree.FormatJSONIETF, doc)
	if err := tree.ApplyDefaults(); err != nil {
		t.Fatal(err)
	}
	out, err := tree.Serialize(datatree.FormatJSONIETF)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != doc {
		t.Errorf("got %s, want %s", out, doc)
	}
}

// XPath 1.0 section 4.2: a number is written as a decimal without an exponent.
func TestXPathNumberToString(t *testing.T) {
	checkRules(t, []xpathCase{
		{"concat(../m:n div 2, '') = '1234567.5'", "true"},
		{"concat(../m:n div 0, '') = 'Infinity'", "true"},
		{"string(-1 div 0) = '-Infinity'", "true"},
		{"string(0 div 0) = 'NaN'", "true"},
		{"string(1 div 100000) = '0.00001'", "true"},
		{"string(1 div 16777216) = '0.00000005960464477539063'", "true"},
		{"string(-0) = '0'", "true"},
		{"concat(0 * -1, '') = '0'", "true"},
		{"concat(ceiling(-0.5), '') = '0'", "true"},
		{"string(-4 mod 2) = '0'", "true"},
		{"string(100000000000000000000) = '100000000000000000000'", "true"},
		{"string(0.25) = '0.25'", "true"},
		{"string(-3) = '-3'", "true"},
	})
}

// XPath 1.0 section 4.4: a string that is not an optional minus sign and a
// Number between white space is NaN.
func TestXPathStringToNumber(t *testing.T) {
	checkRules(t, []xpathCase{
		{"../m:exp = 1000", "false"},
		{"../m:plus > 0", "false"},
		{"../m:word > 0", "false"},
		{"../m:under = 1000", "false"},
		{"../m:nbsp = 5", "false"},
		{"string(number(../m:exp)) = 'NaN'", "true"},
		{"string(sum(../m:plus)) = 'NaN'", "true"},
		{"number('0x1p4') = 16", "false"},
		{"number('inf') > 1", "false"},
		{"number('--5') = 5", "false"},
		{"number('1.2.3') > 0", "false"},
		{"number('- 5') = -5", "false"},
		{"string(number('-')) = 'NaN'", "true"},
		{"string(number('.')) = 'NaN'", "true"},
		{"string(number('')) = 'NaN'", "true"},
		{"../m:spaced = 5", "true"},
		{"number('-.5') = -0.5", "true"},
		{"number('5.') = 5", "true"},
		{"../m:long > 1", "true"},
		{"string(number(../m:long)) = 'Infinity'", "true"},
	})
}

// XPath 1.0 section 4.2 rounds the start and the length, then adds them.
func TestXPathSubstring(t *testing.T) {
	checkRules(t, []xpathCase{
		{"substring('12345', 1.5, 2.6) = '234'", "true"},
		{"substring('12345', 2, 3) = '234'", "true"},
		{"substring('12345', 2) = '2345'", "true"},
		{"substring('12345', 0, 3) = '12'", "true"},
		{"substring('12345', 0.4, 1.4) = ''", "true"},
		{"substring('12345', 0 div 0, 3) = ''", "true"},
		{"substring('12345', 1, 0 div 0) = ''", "true"},
		{"substring('12345', -42, 1 div 0) = '12345'", "true"},
		{"substring('12345', -1 div 0, 1 div 0) = ''", "true"},
	})
}

// XPath 1.0 section 4.4: round gives the closest integer, the larger one of
// two, and negative zero from -0.5 up to zero.
func TestXPathRound(t *testing.T) {
	checkRules(t, []xpathCase{
		{"round(0.49999999999999994) = 0", "true"},
		{"round(4503599627370497) = 4503599627370497", "true"},
		{"round(-4503599627370497) = -4503599627370497", "true"},
		{"round(9007199254740991) = 9007199254740991", "true"},
		{"1 div round(-0.2) < 0", "true"},
		{"1 div round(-0.5) < 0", "true"},
		{"1 div round(0.2) > 0", "true"},
		{"round(2.5) = 3", "true"},
		{"round(-2.5) = -2", "true"},
		{"round(-2.6) = -3", "true"},
		{"round(1 div 0) = 1 div 0", "true"},
		{"string(round('x')) = 'NaN'", "true"},
	})
}

// XPath 1.0 section 3.4: compared with a boolean, a node-set is a boolean.
func TestXPathNodeSetAndBoolean(t *testing.T) {
	checkRules(t, []xpathCase{
		{"../m:x >= true()", "true"},
		{"../m:x > true()", "false"},
		{"../m:x > false()", "true"},
		{"../m:x <= false()", "false"},
		{"true() <= ../m:x", "true"},
		{"false() < ../m:x", "true"},
		{"true() < ../m:x", "false"},
		{"true() > ../m:none", "true"},
		{"../m:none < true()", "true"},
		{"../m:none >= false()", "true"},
		{"../m:none = false()", "true"},
		{"../m:x != false()", "true"},
		// A string or number is not turned into a boolean by < and the like.
		{"'5' > true()", "true"},
		{"false() < 0.5", "true"},
		{"'x' = true()", "true"},
	})
}

// XPath 1.0 section 5.7: the characters of an element are a text node, which
// node() selects and * does not.
func TestXPathNodeTestSelectsText(t *testing.T) {
	checkRules(t, []xpathCase{
		{"../m:x/node()", "true"},
		{"../m:empty/node()", "false"},
		{"../m:x/node() = 'third'", "true"},
		{"local-name(../m:x/node()) = ''", "true"},
		{"count(../m:l/m:k/node()) = 3", "true"},
		{"count(../m:l/m:k//.) = 6", "true"},
		{"count(../m:c//node()) = 5", "true"},
		{"count(../m:c//.) = 6", "true"},
		{"count(../m:c//..) = 5", "true"},
		{"count(../m:x/node()/node()) = 0", "true"},
		{"count(../m:x/node()/..) = 1", "true"},
		{"count(../m:x/node() | ../m:x/node() | ../m:x) = 2", "true"},
		{"local-name(../m:x/node() | ../m:x) = 'x'", "true"},
		{"count(../m:l/m:v[2]/node()[1]) = 2", "true"},
		{"count(../m:c/node()) = 2", "true"},
		{"count(../m:c//*) = 3", "true"},
		{"count(../m:x/*) = 0", "true"},
		{"node() = 'z'", "true"},
		{"string() = 'z'", "true"},
		{"string-length() = 1", "true"},
		{"local-name() = 'z'", "true"},
		{"../m:n[number() > 1]", "true"},
		{"not(node())", "false"},
	})
}

const (
	namesIfType = `module iana-ift {
 yang-version 1.1; namespace "urn:ift"; prefix ianaift;
 identity itype; identity eth {base itype;} identity lag {base itype;}
}`
	namesFar = `module far {
 yang-version 1.1; namespace "urn:far"; prefix f;
 container there {leaf v {type string;}}
}`
	// The first %q is a must in the module of the data, the second one is in a
	// module that knows the others by other prefixes: "ifm" is iana-ift there.
	namesModule = `module ifm {
 yang-version 1.1; namespace "urn:ifm"; prefix i;
 import iana-ift {prefix ianaift;}
 identity local; identity one {base local;}
 container c {
  leaf type {type identityref {base ianaift:itype;}}
  leaf own {type identityref {base local;}}
  leaf either {type union {type uint8; type identityref {base ianaift:itype;}}}
  leaf either-own {type union {type uint8; type identityref {base local;}}}
  leaf either-text {type union {type string; type identityref {base ianaift:itype;}}}
  leaf ref {type leafref {path "../i:type";}}
  leaf-list types {type identityref {base ianaift:itype;}}
  leaf prefixed {type string;}
  leaf named {type string;}
  leaf absent {type instance-identifier {require-instance false;}}
  leaf ii {type instance-identifier;}
  leaf either-ii {type union {type uint8; type instance-identifier;}}
  leaf entry {type instance-identifier;}
  list l {key t; leaf t {type identityref {base ianaift:itype;}} leaf v {type string;}}
  leaf bits {type bits {bit up; bit active;}}
  leaf either-bits {type union {type uint8; type bits {bit up; bit active;}}}
  leaf words {type string;}
  leaf z {type string; must %q;}
 }
}`
	namesOther = `module other {
 yang-version 1.1; namespace "urn:other"; prefix o;
 import iana-ift {prefix ifm;} import ifm {prefix base;} import far {prefix far-away;}
 identity one {base base:local;}
 augment "/base:c" {
  leaf same {type identityref {base base:local;}}
  leaf z {type string; must %q;}
 }
}`
	namesData = `<c xmlns="urn:ifm" xmlns:a="urn:ift" xmlns:b="urn:ifm" xmlns:x="urn:far">` +
		`<type>a:eth</type><own>one</own><either>a:eth</either><either-own>b:one</either-own><either-text>ianaift:eth</either-text>` +
		`<ref>a:eth</ref><types>a:eth</types><types>a:lag</types><prefixed>ianaift:lag</prefixed><named>iana-ift:eth</named>` +
		`<ii>/b:c/b:type</ii><either-ii>/b:c/b:type</either-ii><entry>/b:c/b:l[b:t='a:eth']/b:v</entry><absent>/x:there/x:v</absent>` +
		`<l><t>a:eth</t><v>1</v></l><l><t>a:lag</t><v>2</v></l>` +
		`<bits>active up</bits><either-bits>active</either-bits><words>up active</words><z>z</z>` +
		`<same xmlns="urn:other">b:one</same><z xmlns="urn:other">z</z></c>`
)

func loadNames(t *testing.T, must, otherMust string) []cambium.Module {
	t.Helper()
	return loadModules(t, []string{namesIfType, namesFar, fmt.Sprintf(namesModule, must), fmt.Sprintf(namesOther, otherMust)},
		"iana-ift", "far", "ifm", "other")
}

func checkNames(t *testing.T, cases []xpathCase) {
	t.Helper()
	load := func(t *testing.T, must string) []cambium.Module { return loadNames(t, must, "true()") }
	checkXPath(t, load, datatree.FormatXML, namesData, cases)
}

// RFC 7950 section 9.10.3: in an expression, a prefix in the value of an
// identityref is one of the module that the expression is written in.
func TestXPathIdentityLiteral(t *testing.T) {
	checkNames(t, []xpathCase{
		{"../i:type = 'ianaift:eth'", "true"},
		{"'ianaift:eth' = ../i:type", "true"},
		{"../i:type != 'ianaift:eth'", "false"},
		{"'ianaift:eth' != ../i:type", "false"},
		{"../i:type = 'ianaift:lag'", "false"},
		{"../i:type != 'ianaift:lag'", "true"},
		{"../i:type = concat('ianaift:', 'eth')", "true"},
		{"../i:type = 'i:eth'", "false"},
		{"../i:type = 'eth'", "false"},
		{"../i:type = 'iana-ift:eth'", "true"},
		{"../i:type = ''", "false"},
		{"../i:none = 'ianaift:eth'", "false"},
		{"../i:own = 'i:one'", "true"},
		{"../i:own = 'one'", "true"},
		{"../i:own = 'unknown:one'", "false"},
		{"../i:either = 'ianaift:eth'", "true"},
		{"'ianaift:eth' != ../i:either", "false"},
		{"../i:either-own = 'i:one'", "true"},
		{"../i:ref = 'ianaift:eth'", "true"},
		{"../i:type/node() = 'ianaift:eth'", "true"},
		{"count(../i:types[. = 'ianaift:lag']) = 1", "true"},
		{"count(../i:l[i:t = 'ianaift:eth']) = 1", "true"},
		{"../i:l[i:t = 'ianaift:lag']/i:v = 2", "true"},
		// The union holds a string here, which has no prefix to resolve.
		{"../i:either-text = 'ianaift:eth'", "true"},
		{"../i:either-text = 'iana-ift:eth'", "false"},
		// Every node is compared with the literal as it was written.
		{"(../i:type | ../i:prefixed) = 'ianaift:lag'", "true"},
		{"(../i:type | ../i:named) = 'ianaift:lag'", "false"},
		{"(../i:types[2] | ../i:named) = 'ianaift:eth'", "false"},
		{"'ianaift:lag' = (../i:type | ../i:prefixed)", "true"},
		// Both sides are nodes.
		{"../i:type = ../i:ref", "true"},
		{"../i:type != ../i:either", "false"},
		{"../i:types = ../i:prefixed", "true"},
		{"../i:prefixed = ../i:types", "true"},
		{"../i:type = ../i:prefixed", "false"},
	})
}

// A condition on an absent leaf follows the same rule.
func TestApplyDefaultsIdentityCondition(t *testing.T) {
	const module = `module ifm {
 yang-version 1.1; namespace "urn:ifm"; prefix i;
 import iana-ift {prefix ianaift;}
 leaf type {type identityref {base ianaift:itype;}}
 leaf d {type string; default on; when "../i:type = 'ianaift:eth'";}
 leaf e {type string; default on; when "../i:type = 'ianaift:lag'";}
}`
	tree := parseModules(t, loadModules(t, []string{namesIfType, module}, "ifm"), datatree.FormatJSONIETF, `{"ifm:type":"iana-ift:eth"}`)
	if err := tree.ApplyDefaults(); err != nil {
		t.Fatal(err)
	}
	got, _ := serializeTree(t, tree)
	if want := `{"ifm:type":"iana-ift:eth","ifm:d":"on"}`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestXPathLiteralInOtherModule(t *testing.T) {
	load := func(t *testing.T, must string) []cambium.Module { return loadNames(t, "true()", must) }
	checkXPath(t, load, datatree.FormatXML, namesData, []xpathCase{
		{"../base:type = 'ifm:eth'", "true"},
		{"../base:type = 'ianaift:eth'", "false"},
		{"../base:either = 'ifm:eth'", "true"},
		{"../base:own = 'base:one'", "true"},
		{"../base:own = 'ifm:one'", "false"},
		{"../base:own = 'o:one'", "false"},
		{"../base:own = 'one'", "false"},
		{"../base:own = ../o:same", "true"},
		{"../o:same != ../base:own", "false"},
		{"../o:same = 'base:one'", "true"},
		{"../base:ii = '/base:c/base:type'", "true"},
		{"../base:entry = \"/base:c/base:l[base:t='ifm:eth']/base:v\"", "true"},
		{"../base:entry = \"/base:c/base:l[base:t='base:eth']/base:v\"", "false"},
	})
}

func loadModuleFiles(t *testing.T, srcs map[string]string, names ...string) []cambium.Module {
	t.Helper()
	dir := t.TempDir()
	for name, src := range srcs {
		if err := os.WriteFile(filepath.Join(dir, name+".yang"), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	b, err := cambium.NewContextBuilder(cambium.ContextFlags{})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.SearchPath(dir); err != nil {
		t.Fatal(err)
	}
	mods := make([]cambium.Module, len(names))
	for _, name := range names {
		if err := b.LoadModule(name, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	ctx, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ctx.Close)
	for i, name := range names {
		if mods[i], err = ctx.Schema(name); err != nil {
			t.Fatal(err)
		}
	}
	return mods
}

func loadSubmodule(t *testing.T, must, when string) []cambium.Module {
	t.Helper()
	return loadModuleFiles(t, map[string]string{
		"far": `module far {
 yang-version 1.1; namespace "urn:far"; prefix f;
 identity base; identity one {base base;}
 list l {key t; leaf t {type identityref {base base;}} leaf v {type string;}}
}`,
		"main": `module main {yang-version 1.1; namespace "urn:main"; prefix mn; include part;}`,
		"part": fmt.Sprintf(`submodule part {
 yang-version 1.1; belongs-to main {prefix mm;} import far {prefix f;}
 identity one {base f:base;} identity two {base f:base;}
 container c {
  leaf own {type identityref {base f:base;}}
  leaf other {type identityref {base f:base;}}
  leaf ii {type instance-identifier;}
  leaf entry {type instance-identifier;}
  leaf d {type string; default on; when %q;}
  leaf z {type string; must %q;}
 }
}`, when, must),
	}, "far", "main")
}

const submoduleData = `{"far:l":[{"t":"main:one","v":"1"}],"main:c":{"own":"one","other":"far:one",` +
	`"ii":"/main:c/own","entry":"/far:l[t='main:one']/v","z":"z"}}`

// In a submodule, the prefix of belongs-to names the module (RFC 7950 section
// 7.2.2). The schema does not tell that prefix, so a literal with it gives no
// verdict where its meaning matters.
func TestXPathSubmodulePrefixInLiteral(t *testing.T) {
	load := func(t *testing.T, must string) []cambium.Module { return loadSubmodule(t, must, "true()") }
	checkXPath(t, load, datatree.FormatJSONIETF, submoduleData, []xpathCase{
		{"../own = 'mm:one'", "skipped"},
		{"../own != 'mm:one'", "skipped"},
		{"'mm:one' = ../own", "skipped"},
		{"../ii = '/mm:c/mm:own'", "skipped"},
		{"../ii != '/mm:c/mm:own'", "skipped"},
		{"../entry = \"/f:l[f:t='mm:one']/f:v\"", "skipped"},
		{"(../own | ../other) = 'mm:one'", "skipped"},
		// These do not depend on it.
		{"../own = 'mm:two'", "false"},
		{"../own != 'mm:two'", "true"},
		{"../other = 'mm:one'", "false"},
		{"../own = 'main:one'", "true"},
		{"../own = 'f:one'", "false"},
		{"../other = 'f:one'", "true"},
		{"../ii = '/mm:c/mm:other'", "false"},
		{"../ii = '/main:c/own'", "true"},
		{"../entry = \"/f:l[f:t='mm:two']/f:v\"", "false"},
		{"(../own | ../other) = 'f:one'", "true"},
		{"(../own | ../other) != 'mm:one'", "true"},
	})
}

func TestApplyDefaultsSubmodulePrefixInLiteral(t *testing.T) {
	for when, added := range map[string]bool{
		"../own != 'mm:one'": false,
		"../own != 'mm:two'": true,
		"../own = 'mm:two'":  false,
	} {
		tree := parseModules(t, loadSubmodule(t, "true()", when), datatree.FormatJSONIETF, submoduleData)
		if err := tree.ApplyDefaults(); err != nil {
			t.Fatal(err)
		}
		if got, _ := serializeTree(t, tree); strings.Contains(got, `"d":"on"`) != added {
			t.Errorf("%s: want default added=%v, got %s", when, added, got)
		}
	}
}

// RFC 7950 sections 6.4.1 and 9.13: the same holds for an instance-identifier,
// where every name has a prefix.
func TestXPathInstanceIdentifierLiteral(t *testing.T) {
	checkNames(t, []xpathCase{
		{"../i:ii = '/i:c/i:type'", "true"},
		{"'/i:c/i:type' = ../i:ii", "true"},
		{"../i:ii != '/i:c/i:type'", "false"},
		{"../i:ii = '/i:c/i:own'", "false"},
		{"../i:ii != '/i:c/i:own'", "true"},
		{"../i:ii = '/ifm:c/type'", "true"},
		{"../i:ii = '/c/type'", "false"},
		{"../i:ii = '/i:c/type'", "false"},
		{"../i:ii = '/i:c/i:nowhere'", "false"},
		{"../i:ii = '/unknown:c/unknown:type'", "false"},
		{"../i:ii = 'i:one'", "false"},
		{"../i:either-ii = '/i:c/i:type'", "true"},
		{"../i:either-ii = ../i:ii", "true"},
		{"../i:ii = ../i:type", "false"},
		{"../i:entry = \"/i:c/i:l[i:t='ianaift:eth']/i:v\"", "true"},
		{"../i:entry = \"/i:c/i:l[ i:t = 'ianaift:eth' ]/i:v\"", "true"},
		{"../i:entry = \"/i:c/i:l[i:t='ianaift:lag']/i:v\"", "false"},
		{"../i:entry = \"/i:c/i:l[t='ianaift:eth']/i:v\"", "false"},
		{"(../i:type | ../i:ii) = '/i:c/i:type'", "true"},
	})
}

// The module of the leaf does not import the module that the value names, so
// the value keeps the prefixes of the document, whose meaning is not known.
func TestXPathUnresolvedInstanceIdentifierIsSkipped(t *testing.T) {
	load := func(t *testing.T, must string) []cambium.Module { return loadNames(t, "true()", must) }
	checkXPath(t, load, datatree.FormatXML, namesData, []xpathCase{
		{"../base:absent = '/far-away:there/far-away:v'", "skipped"},
		{"../base:absent != '/far-away:there/far-away:v'", "skipped"},
		{"(../base:absent | ../base:ii) = '/far-away:there/far-away:v'", "skipped"},
		// These do not depend on it.
		{"(../base:absent | ../base:ii) = '/base:c/base:type'", "true"},
		{"(../base:absent | ../base:ii) = '/base:c/base:own'", "false"},
		{"../base:absent = ../base:ii", "false"},
		{"../base:absent = ../base:absent", "true"},
		{"../base:absent != ''", "true"},
	})
}

// Paths that differ in more than their prefixes are not equal, whatever the
// prefixes mean.
func TestXPathUnresolvedInstanceIdentifierDiffers(t *testing.T) {
	const far = `module far {
 yang-version 1.1; namespace "urn:far"; prefix f;
 container there {leaf v {type string;}}
 list l {key "k n"; leaf k {type string;} leaf n {type uint8;} leaf v {type string;}}
}`
	const module = `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf own {type string;}
 container there {leaf v {type string;} leaf w {type string;}}
 list l {key "k n"; leaf k {type string;} leaf n {type uint8;} leaf v {type string;}}
 leaf ref {type instance-identifier {require-instance false;}}
 leaf entry {type instance-identifier {require-instance false;}}
 leaf d {type string; default on; when "../m:ref != '/m:own'";}
 leaf z {type string; must %q;}
}`
	load := func(t *testing.T, must string) []cambium.Module {
		return loadModules(t, []string{far, fmt.Sprintf(module, must)}, "far", "m")
	}
	for f, doc := range map[datatree.Format]string{
		datatree.FormatJSONIETF: `{"far:there":{"v":"x"},"m:ref":"/far:there/v","m:entry":"/far:l[k='a'][n='07']/v","m:z":"z"}`,
		datatree.FormatXML: `<there xmlns="urn:far"><v>x</v></there><ref xmlns="urn:m" xmlns:q="urn:far">/q:there/q:v</ref>` +
			`<entry xmlns="urn:m" xmlns:q="urn:far">/q:l[q:k='a'][q:n='07']/q:v</entry><z xmlns="urn:m">z</z>`,
	} {
		checkXPath(t, load, f, doc, []xpathCase{
			{"../m:ref = '/m:own'", "false"},
			{"../m:ref != '/m:own'", "true"},
			{"../m:ref = '/m:there'", "false"},
			{"../m:ref != '/m:there/m:w'", "true"},
			{"../m:ref = '/m:l/m:v'", "false"},
			{"../m:ref = '/m:there/m:v'", "skipped"},
			{"'/m:there/m:v' = ../m:ref", "skipped"},
			{"(../m:ref | ../m:entry) != '/m:there/m:v'", "true"},
			{"../m:ref = ../m:entry", "false"},
			{"../m:ref = '/'", "false"},
			{"../m:entry = \"/m:l[m:k='a'][m:n='7']/m:v\"", "skipped"},
			{"../m:entry != \"/m:l[m:k='a'][m:n='7']/m:v\"", "skipped"},
			{"../m:entry = \"/m:l[m:k='b'][m:n='7']/m:v\"", "false"},
			{"../m:entry != \"/m:l[m:k='a'][m:n='8']/m:v\"", "true"},
			{"../m:entry = \"/m:l[m:k='a']/m:v\"", "false"},
			{"../m:entry = \"/m:l[m:k='a'][m:v='7']/m:v\"", "false"},
			{"../m:entry = \"/m:l[m:n='7'][m:k='a']/m:v\"", "false"},
			{"../m:entry = '/m:l[1]/m:v'", "false"},
			{"../m:entry = '/m:l[1][2]/m:v'", "false"},
		})
		tree := parseModules(t, load(t, "true()"), f, doc)
		if err := tree.ApplyDefaults(); err != nil {
			t.Fatal(err)
		}
		if got, _ := serializeTree(t, tree); !strings.Contains(got, `"m:d":"on"`) {
			t.Errorf("default is missing: %s", got)
		}
	}
}

// The type of a key is not known either, so only values that no type has as two
// forms of one value are different.
func TestXPathUnresolvedInstanceIdentifierKeys(t *testing.T) {
	const module = `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf-list a {type instance-identifier {require-instance false;} ordered-by user;}
 leaf z {type string; must %q;}
}`
	load := func(t *testing.T, must string) []cambium.Module {
		return []cambium.Module{loadModSrc(t, fmt.Sprintf(module, must), "m")}
	}
	for _, tc := range []struct{ a, b, want string }{
		{"one", "two", "false"},
		{"x:one", "y:one", "skipped"},
		{"one", "y:one", "skipped"},
		{"x:one", "y:two", "false"},
		{"2001:db8::1", "fe80::1", "false"},
		{"up active", "active up", "skipped"},
		{"up active", "active", "false"},
		{"1.50", "1.5", "skipped"},
		{"+7", "7", "skipped"},
		{"7", "8", "false"},
		{"0", "zero", "false"},
		{"/x:a/x:b", "/y:a/y:b", "skipped"},
		{"/x:a/x:b", "/y:c/y:b", "false"},
	} {
		t.Run(tc.a+" "+tc.b, func(t *testing.T) {
			doc := fmt.Sprintf(`{"m:a":["/x:l[k='%s']","/y:l[k='%s']"],"m:z":"z"}`, tc.a, tc.b)
			if got := xpathVerdict(t, load, datatree.FormatJSONIETF, doc, "../m:a[1] = ../m:a[2]"); got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestXPathUnresolvedInstanceIdentifierPosition(t *testing.T) {
	const module = `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf-list a {type instance-identifier {require-instance false;} ordered-by user;}
 leaf z {type string; must %q;}
}`
	load := func(t *testing.T, must string) []cambium.Module {
		return []cambium.Module{loadModSrc(t, fmt.Sprintf(module, must), "m")}
	}
	checkXPath(t, load, datatree.FormatJSONIETF, `{"m:a":["/x:v[1]","/x:v[","/y:v["],"m:z":"z"}`, []xpathCase{
		{"../m:a[1] = '/m:v[1]'", "skipped"},
		{"../m:a[1] = '/m:v[2]'", "false"},
		{`../m:a[1] = "/m:v[.='1']"`, "false"},
		{"../m:a[2] = ../m:a[3]", "false"}, // neither is an instance-identifier
	})
}

// Such a path can also be the value of a key.
func TestXPathUnresolvedInstanceIdentifierInKey(t *testing.T) {
	const module = `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 import t {prefix t;}
 list l {key r; leaf r {type string;}}
 leaf a {type instance-identifier {require-instance false;}}
 leaf z {type string; must %q;}
}`
	const types = `module t {yang-version 1.1; namespace "urn:t"; prefix t;}`
	load := func(t *testing.T, must string) []cambium.Module {
		return loadModules(t, []string{types, fmt.Sprintf(module, must)}, "m")
	}
	checkXPath(t, load, datatree.FormatJSONIETF, `{"m:a":"/far:l[r=\"/x:a/b[k='x:one']\"]","m:z":"z"}`, []xpathCase{
		{`../m:a = "/m:l[m:r='/y:a/y:b[k=1]']"`, "false"},
		{`../m:a = "/m:l[m:r='/y:a/y:c']"`, "false"},
		{`../m:a = concat('/m:l[m:r="/y:c/y:b[y:k=', "'t:one'", ']"]')`, "false"},
		{`../m:a = concat('/m:l[m:r="/y:a/y:b[y:k=', "'t:one'", ']"]')`, "skipped"},
		{`../m:a = concat('/m:l[m:r="/y:a/y:b[y:k=', "'t:two'", ']"]')`, "false"},
	})
}

// The predicates of an instance-identifier value name modules, not prefixes of
// the module of the leaf: "one" is ifm:one here, although other:one exists. A
// must that compares the key first makes no difference.
func TestInstanceIdentifierKeyIsNotALiteral(t *testing.T) {
	base := `module ifm {
 yang-version 1.1; namespace "urn:ifm"; prefix i;
 identity local; identity one {base local;}
 list l {key t; leaf t {type identityref {base local;} must ". != 'i:local'";} leaf v {type string;}}
}`
	other := `module other {
 yang-version 1.1; namespace "urn:other"; prefix o;
 import ifm {prefix i;}
 identity one {base i:local;} identity two {base i:local;}
 leaf ii {type instance-identifier;}
}`
	mods := loadModules(t, []string{base, other}, "ifm", "other")
	for value, valid := range map[string]bool{
		"/ifm:l[t='ifm:one']/v":   true,
		"/ifm:l[t='one']/v":       true,
		"/ifm:l[t='other:two']/v": true,
		"/ifm:l[t='other:one']/v": false,
	} {
		doc := fmt.Sprintf(`{"ifm:l":[{"t":"one","v":"1"},{"t":"other:two","v":"2"}],"other:ii":%q}`, value)
		if err := parseModules(t, mods, datatree.FormatJSONIETF, doc).Validate(); (err == nil) != valid {
			t.Errorf("%s: got %v, want valid=%v", value, err, valid)
		}
	}
}

// RFC 7950 section 10.4: the type of a value in a union is that of the member
// it belongs to (section 9.12).
func TestXPathDerivedFromUnion(t *testing.T) {
	checkNames(t, []xpathCase{
		{"derived-from(../i:either, 'ianaift:itype')", "true"},
		{"derived-from(../i:either-own, 'i:local')", "true"},
		{"derived-from(../i:either, 'ianaift:eth')", "false"},
		{"derived-from-or-self(../i:either, 'ianaift:eth')", "true"},
		{"derived-from-or-self(../i:either, 'ianaift:lag')", "false"},
		{"derived-from(../i:either-text, 'ianaift:itype')", "false"},
		{"derived-from(../i:either-bits, 'ianaift:itype')", "false"},
		{"derived-from(../i:type, 'ianaift:itype')", "true"},
		{"derived-from(../i:ref, 'ianaift:itype')", "true"},
		{"derived-from(../i:type/node(), 'ianaift:itype')", "false"},
	})
}

// RFC 7950 section 10.6.1: the first node must be of type bits.
func TestXPathBitIsSetNeedsBits(t *testing.T) {
	checkNames(t, []xpathCase{
		{"bit-is-set(../i:words, 'active')", "false"},
		{"bit-is-set(../i:none, 'active')", "false"},
		{"bit-is-set(../i:type, 'eth')", "false"},
		{"bit-is-set(.., 'active')", "false"},
		{"bit-is-set(../i:words | ../i:bits, 'active')", "true"},
		{"bit-is-set(../i:words | ../i:type, 'active')", "false"},
		{"bit-is-set(../i:bits, 'active')", "true"},
		{"bit-is-set(../i:bits, 'act')", "false"},
		{"bit-is-set(../i:either-bits, 'active')", "true"},
		{"bit-is-set(../i:either-bits, 'up')", "false"},
		{"bit-is-set('up active', 'active')", "skipped"},
	})
}

// What the evaluator does not implement never gives a verdict.
func TestXPathUnsupportedIsSkipped(t *testing.T) {
	checkRules(t, []xpathCase{
		{"deref(../m:x)", "skipped"},
		{"enum-value(../m:x) = 1", "skipped"},
		{"normalize-space(../m:x) = 'x'", "skipped"},
		{"translate(../m:x, 'a', 'b') = 'x'", "skipped"},
		{"substring-before(../m:x, 'a') = 'x'", "skipped"},
		{"substring-after(../m:x, 'a') = 'x'", "skipped"},
		{"name(../m:x) = 'y'", "skipped"},
		{"namespace-uri(../m:x) = 'y'", "skipped"},
		{"lang('en')", "skipped"},
		{"id('a')", "skipped"},
		{"../m:x/text() = 'y'", "skipped"},
		{"text() = 'y'", "skipped"},
		{"../@*", "skipped"},
		{"../child::m:x = 'y'", "skipped"},
		{"ancestor::m:q", "skipped"},
		{"following-sibling::*", "skipped"},
		{"$x = 1", "skipped"},
		{"../m:* = 'y'", "skipped"},
		{"(../m:l)[2]/m:k = 1", "skipped"},
		{"current()[. = 'y']", "skipped"},
		{"true() and (deref(../m:x))", "skipped"},
	})
}
