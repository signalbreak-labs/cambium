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
	rulesData = `<p xmlns="urn:m"><c><in><x>first</x></in><x>second</x></c><x>outside</x>` +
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
		{"../m:x = 'outside' and (../m:none or ../m:n = 1)", "false"},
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

// The dummy replaces the instances below other parents too, so a default does not
// make the condition of the next one false.
func TestWhenDummyReplacesAllInstances(t *testing.T) {
	const module = `module m {
 yang-version 1.1; namespace "urn:m"; prefix p;
 container c {
  list l {key k; leaf k {type string;} leaf x {type string; default on; when %q;}}
 }
}`
	for _, when := range []string{
		"count(/p:c/p:l/p:x) = 1",
		"count(//p:x) = 1",
		"count(//*) = 6",
		"string(/p:c) = '12'",
		"not(/p:c/p:l/p:x = 'on')",
	} {
		mod := loadModSrc(t, fmt.Sprintf(module, when), "m")
		for _, doc := range []string{`{"m:c":{"l":[{"k":"1"},{"k":"2"}]}}`, `{"m:c":{"l":[{"k":"1"},{"k":"2","x":"on"}]}}`} {
			tree := parseModules(t, []cambium.Module{mod}, datatree.FormatJSONIETF, doc)
			if err := tree.ApplyDefaults(); err != nil {
				t.Fatal(err)
			}
			got, _ := serializeTree(t, tree)
			if want := `{"m:c":{"l":[{"k":"1","x":"on"},{"k":"2","x":"on"}]}}`; got != want {
				t.Errorf("%s: got %s, want %s", when, got, want)
			}
			if err := tree.Validate(); err != nil {
				t.Errorf("%s: %v", when, err)
			}
		}
	}
}

// An empty JSON array has no instances, so it is the same as an absent node.
func TestWhenOnEmptyArray(t *testing.T) {
	const module = `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf-list a {type string; min-elements 1; when "count(../a) = %d";}
 list l {key k; min-elements 1; when "count(../l) = %[1]d"; leaf k {type string;}}
}`
	for count, violations := range map[int]int{0: 0, 1: 2} {
		mod := loadModSrc(t, fmt.Sprintf(module, count), "m")
		for _, doc := range []string{`{"m:a":[],"m:l":[]}`, `{}`} {
			err := validateOne(t, mod, doc)
			var ve *datatree.ValidationError
			if got := errors.As(err, &ve); got != (violations > 0) || got && (len(ve.Violations) != violations || strings.Contains(err.Error(), "when")) {
				t.Errorf("count %d, %s: want %d missing nodes, got %v", count, doc, violations, err)
			}
		}
	}
}

func TestApplyDefaultsEmptyArray(t *testing.T) {
	const schema = `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf-list a {type string; default x; default y;}
 leaf-list b {type string; default x; when "false()";}
 list l {key k; leaf k {type string;}}
}`
	got := applyDefaultsJSON(t, schema, "m", `{"m:a":[],"m:b":[],"m:l":[]}`)
	if want := `{"m:a":["x","y"],"m:b":[],"m:l":[]}`; got != want {
		t.Errorf("got %s, want %s", got, want)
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
		"keys first": {
			`list l {key "k j"; leaf a {type string;} leaf j {type string;} leaf k {type string; must "local-name(../a | ../j | .) = 'k' and local-name(../*[2]) = 'j'";}}`, `{"m:l":[{"a":"A","j":"J","k":"K"}]}`,
		},
		"absent node after the keys": {
			`list l {key k; leaf d {type string; mandatory true; when "string(. | ../k) = ''";} leaf k {type string;}}`, `{"m:l":[{"k":"K"}]}`,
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
	// Only the name of a member can be that of an element, and it can tell the
	// module (RFC 7951 section 4).
	checkXPath(t, load, datatree.FormatJSONIETF,
		`{"m:p":{"x":"1","any":{"m:in":"x","far:y":{"x":["m:x",{"d":1}]}},"xml":["x",{"far:x":"x"}],"z":"z"}}`, []xpathCase{
			{"count(//m:x) = 1", "true"},
			{"//m:in", "skipped"},
			{"//m:y", "false"},
			{"//m:d", "false"},
		})
	checkXPath(t, load, datatree.FormatJSONIETF, `{"m:p":{"xml":[{"x":1}],"any":{"m:in":{"y":1}},"z":"z"}}`, []xpathCase{
		{"//m:x", "skipped"},
		{"//m:y", "skipped"},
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

// A node that is known can decide a result, whatever the content of anydata is. A
// result that other nodes could change is not known.
func TestXPathOpaqueContentAndKnownNode(t *testing.T) {
	const module = `module m {
 yang-version 1.1; namespace "urn:m"; prefix p;
 identity base; identity one {base base;}
 anydata payload;
 leaf x {type string;} leaf y {type string;} leaf n {type uint8;}
 leaf id {type identityref {base base;}}
 leaf bits {type bits {bit b;}}
 list l {key k; leaf k {type string;} leaf x {type string;}}
 leaf d {type string; default on; when "//p:x";}
 leaf e {type string; default on; when "not(//p:x)";}
 leaf f {type string; default on; when "//p:in";}
 leaf z {type string; must %q;}
}`
	const doc = `{"m:payload":{"m:x":"z","m:n":2,"m:id":"one","m:bits":"b","m:l":[{"k":"a","x":"b"}],"m:in":"i"},` +
		`"m:x":"X","m:y":"Y","m:n":1,"m:id":"one","m:bits":"","m:l":[{"k":"a","x":"X"},{"k":"b"}],"m:z":"z"}`
	load := func(t *testing.T, must string) []cambium.Module {
		return []cambium.Module{loadModSrc(t, fmt.Sprintf(module, must), "m")}
	}
	checkXPath(t, load, datatree.FormatJSONIETF, doc, []xpathCase{
		{"//p:x = 'X'", "true"},
		{"//p:x = 'Z'", "skipped"},
		{"//p:x != 'Z'", "true"},
		{"not(//p:x != 'X')", "skipped"},
		{"//p:n < 2", "true"},
		{"//p:n > 1", "skipped"},
		{"//p:x = ../p:l/p:x", "true"},
		{"//p:x = //p:in", "skipped"},
		{"//p:in = ../p:none", "false"},
		{"(//p:in | ../p:x) = 'X'", "true"},
		{"(//p:in | ../p:x) = 'i'", "skipped"},
		{"//p:x = true()", "true"},
		{"//p:x = false()", "false"},
		{"//p:in = true()", "skipped"},
		{"//p:in", "skipped"},
		{"not(//p:x)", "false"},
		{"boolean(//p:x)", "true"},
		{"//p:in/..", "skipped"},
		{"derived-from(//p:id, 'p:base')", "true"},
		{"derived-from-or-self(//p:id, 'p:base')", "true"},
		{"derived-from(//p:id, 'p:one')", "skipped"},
		// These need all nodes, or the first one.
		{"count(//p:x) = 2", "skipped"},
		{"count(//p:x) > 0", "skipped"},
		{"count(//p:in | ../p:x) = 1", "skipped"},
		{"sum(//p:n) = 1", "skipped"},
		{"string(//p:x) = 'X'", "skipped"},
		{"concat(//p:x, '') = 'X'", "skipped"},
		{"//p:n + 1 = 2", "skipped"},
		{"local-name(//p:x) = 'x'", "skipped"},
		{"bit-is-set(//p:bits, 'b')", "skipped"},
		// A predicate can hold for a known node. Positions count per parent.
		{"//p:x[. = 'X']", "true"},
		{"not(//p:x[. = 'X'])", "false"},
		{"//p:x[. = 'Z']", "skipped"},
		{"count(//p:x[. = 'X']) = 1", "skipped"},
		{"//p:l[p:k = 'a']/p:x = 'X'", "true"},
		{"//p:l[2]/p:k = 'b'", "true"},
		{"//p:l[3]", "skipped"},
		{"/*[//p:in]", "skipped"},
		{"count(/*[//p:in]) = 0", "skipped"},
		{"/*[//p:x]", "true"},
		{"/*[count(//p:x) = 2]", "skipped"},
		{"/p:l[//p:in or p:k = 'a']/p:x = 'X'", "true"},
		{"/p:l[//p:in or p:k = 'a'][1]/p:k = 'a'", "true"}, // the first one, also if there are others
		{"/p:l[//p:in or p:k = 'a'][1]/p:k = 'b'", "false"},
		{"/p:l[//p:in or p:k = 'b'][1]/p:k = 'b'", "skipped"},
		{"/p:l[//p:in or p:k = 'a'][position() = 1]", "true"},
		{"/p:l[//p:in or p:k = 'a'][last()]", "skipped"},
		{"/p:l[//p:in or p:k = 'a'][p:x]", "true"},
		{"/p:l[p:k = 'a'][//p:in]", "skipped"},
		{"//*[not(p:in)]", "true"},
		{"count(//*[not(p:in)]) = 12", "skipped"},
		{"../p:payload/*[1]", "skipped"},
		// One operand can be enough.
		{"//p:in or true()", "true"},
		{"true() or //p:in", "true"},
		{"//p:in or false()", "skipped"},
		{"//p:in and false()", "false"},
		{"false() and //p:in", "false"},
		{"//p:in and true()", "skipped"},
		{"not(//p:in) or ../p:x", "true"},
	})
	tree := parseModules(t, load(t, "true()"), datatree.FormatJSONIETF, doc)
	if err := tree.ApplyDefaults(); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"d": true, "e": false, "f": false} {
		if _, got := tree.Find(name); got != want {
			t.Errorf("default %s: got %v, want %v", name, got, want)
		}
	}
}

// XPath 1.0 sections 2.4 and 4: a result that needs only the first node, or the nodes up
// to a position, does not depend on nodes that can only come later. yanglint 5.4.9 gives
// the same results where there is one.
func TestXPathOpaqueContentAfterKnownNode(t *testing.T) {
	const module = `module m {
 yang-version 1.1; namespace "urn:m"; prefix p;
 container o {container c {leaf x {type string;}} leaf x {type string;}}
 leaf x {type string;} leaf n {type uint8;}
 leaf bits {type bits {bit b;}}
 list l {key k; leaf k {type string;} leaf v {type string;}}
 anydata payload;
 leaf late {type string;}
 leaf d {type string; default on; when "string(//p:n) = 1";}
 leaf z {type string; must %q;}
}`
	const doc = `{"m:o":{"c":{"x":"a"},"x":"q"},"m:x":"X","m:n":1,"m:bits":"b","m:l":[{"k":"1","v":"one"},{"k":"2","v":"two"},{"k":"3"}],` +
		`"m:payload":{"m:x":"b","m:n":2,"m:bits":"","m:late":"i","m:in":"i"},"m:late":"L","m:z":"z"}`
	load := func(t *testing.T, must string) []cambium.Module {
		return []cambium.Module{loadModSrc(t, fmt.Sprintf(module, must), "m")}
	}
	checkXPath(t, load, datatree.FormatJSONIETF, doc, []xpathCase{
		{"string(//p:x) = 'bad'", "false"},
		{"string(//p:x) = 'a'", "true"},
		{"concat(//p:x, '') = 'a'", "true"},
		{"contains(//p:x, 'a')", "true"},
		{"starts-with(//p:x, 'b')", "false"},
		{"string-length(//p:x) = 1", "true"},
		{"substring(//p:x, 1) = 'a'", "true"},
		{"re-match(//p:x, 'b')", "false"},
		{"number(//p:n) = 1", "true"},
		{"//p:n + 1 = 2", "true"},
		{"-//p:n = -1", "true"},
		{"round(//p:n) = 1", "true"},
		{"local-name(//p:x) = 'x'", "true"},
		{"local-name(//p:x/..) = ''", "true"}, // nothing comes before the root
		{"bit-is-set(//p:bits, 'b')", "true"},
		{"boolean(//p:x)", "true"},
		{"string(//p:none | //p:x) = 'a'", "true"},
		{"string(//p:x[. = 'X']) = 'X'", "true"},
		{"string(//p:late) = 'L'", "skipped"},
		{"local-name(//p:late) = 'late'", "skipped"},
		{"number(//p:late) = 1", "skipped"},
		{"string(//p:in) = ''", "skipped"},
		{"local-name(../p:payload | //p:in) = 'payload'", "true"},
		{"count(//p:x) = 4", "skipped"},
		{"sum(//p:n) = 3", "skipped"},
		// A node for which a predicate gives no result is like one that is not known.
		{"string(/p:l[//p:in or p:k = 1]/p:v) = 'one'", "true"},
		{"string(/p:l[//p:in or p:k = 2]/p:v) = 'two'", "skipped"},
		{"local-name(/p:o//p:x[//p:in or . = 'a']) = 'x'", "true"},
		{"local-name(/p:o//p:x[//p:in or . = 'a']/..) = 'c'", "skipped"}, // it can be o
		{"/p:l[//p:in or p:k < 3][2]/p:k = 2", "true"},
		{"/p:l[//p:in or p:k < 3][position() = 2]/p:k = 2", "true"},
		{"count(/p:l[//p:in or p:k < 3][2]) = 1", "true"},
		{"/p:l[//p:in or p:k < 3][3]", "skipped"},
		{"/p:l[//p:in or p:k < 3][last()]/p:k = 2", "skipped"},
		{"/p:l[//p:in or p:k > 1][1]/p:k = 2", "skipped"},
	})
	tree := parseModules(t, load(t, "true()"), datatree.FormatJSONIETF, doc)
	if err := tree.ApplyDefaults(); err != nil {
		t.Fatal(err)
	}
	if _, added := tree.Find("d"); !added {
		t.Error("default is missing")
	}
}

// RFC 7950 section 6.4.1: a constraint on configuration data does not see state
// data, and one on state data sees all of it.
func TestXPathConfigSeesNoState(t *testing.T) {
	const module = `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container p {
  leaf s {config false; type string;}
  container c {config false; anydata a; leaf x {type string;}}
  leaf y {type string;}
  %s
 }
}`
	const doc = `{"m:p":{"s":"debug","c":{"a":{"m:y":"1"},"x":"X"},"y":"Y","z":"z"}}`
	for _, tc := range []struct{ expr, config, state string }{
		{"not(../*/node() = 'debug')", "true", "false"},
		{"local-name(. | ../*) = 'y'", "true", "false"},
		{"../m:s", "false", "true"},
		{"../m:c/m:x = 'X'", "false", "true"},
		{"count(//m:x) = 0", "true", "false"},
		{"count(//m:y) = 1", "true", "skipped"},
		{"string(..) = 'Yz'", "true", "skipped"},
	} {
		for config, want := range map[string]string{"true": tc.config, "false": tc.state} {
			t.Run(tc.expr+" config "+config, func(t *testing.T) {
				load := func(t *testing.T, must string) []cambium.Module {
					leaf := fmt.Sprintf("leaf z {config %s; type string; must %q;}", config, must)
					return []cambium.Module{loadModSrc(t, fmt.Sprintf(module, leaf), "m")}
				}
				if got := xpathVerdict(t, load, datatree.FormatJSONIETF, doc, tc.expr); got != want {
					t.Errorf("got %s, want %s", got, want)
				}
			})
		}
	}
}

// The condition of a node, a choice or a case follows the same rule.
func TestWhenOnConfigSeesNoState(t *testing.T) {
	const module = `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf s {config false; type string;}
 leaf a {type string; when "not(/m:s)";}
 choice h {when "not(/m:s)"; case one {leaf b {type string;}} case two {when "not(/m:s)"; leaf c {type string;}}}
 leaf d {config false; type string; when "/m:s";}
}`
	mod := loadModSrc(t, module, "m")
	for _, doc := range []string{
		`{"m:s":"x","m:a":"1","m:b":"2","m:d":"3"}`,
		`{"m:s":"x","m:c":"2"}`,
	} {
		if err := validateOne(t, mod, doc); err != nil {
			t.Errorf("%s: %v", doc, err)
		}
	}
}

// RFC 7950 section 9.13 does not let configuration refer to state data. libyang does,
// and so does datatree, but the constraints of the leaf still do not see it.
func TestInstanceIdentifierToState(t *testing.T) {
	const module = `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf s {config false; type string;}
 leaf ii {type instance-identifier; must "not(../s)";}
 leaf u {type union {type instance-identifier; type uint8;}}
}`
	mods := []cambium.Module{loadModSrc(t, module, "m")}
	checkViolation(t, mods, datatree.FormatJSONIETF, `{"m:s":"x","m:ii":"/m:s"}`, "")
	checkViolation(t, mods, datatree.FormatJSONIETF, `{"m:s":"x","m:u":"/m:s"}`, "")
	checkViolation(t, mods, datatree.FormatJSONIETF, `{"m:u":"/m:s"}`, "matches no union member type")
	checkViolation(t, mods, datatree.FormatJSONIETF, `{"m:ii":"/m:s"}`, "non-existent instance")
}

// One condition for several nodes has one answer for each node that it is on, also
// where that node is configuration data with state data below it.
func TestWhenOnConfigWithStateBelow(t *testing.T) {
	const (
		state = `leaf st {config false; type string;}`
		below = `container b {presence p; leaf c {config false; type string;}}`
		doc   = `{"m:k":{"st":"1","b":{"c":"1"}}}`
	)
	for name, tc := range map[string]struct {
		body, doc string
		seesState bool
	}{
		"uses":      {`grouping g {` + below + `} container k {` + state + ` uses g {when "COND";}}`, doc, false},
		"augment":   {`container k {` + state + `} augment /m:k {when "COND"; ` + below + `}`, doc, false},
		"choice":    {`container k {` + state + ` choice h {when "COND"; ` + below + `}}`, doc, false},
		"case":      {`container k {` + state + ` choice h {case a {when "COND"; ` + below + `}}}`, doc, false},
		"top level": {state + ` choice h {when "COND"; ` + below + `}`, `{"m:st":"1","m:b":{"c":"1"}}`, false},
		"state":     {`container k {` + state + `} augment /m:k {when "COND"; leaf own {config false; type string;}}`, `{"m:k":{"st":"1","own":"1"}}`, true},
	} {
		for cond, valid := range map[string]bool{"m:st": tc.seesState, "not(m:st)": !tc.seesState} {
			t.Run(name+" "+cond, func(t *testing.T) {
				src := `module m {yang-version 1.1; namespace "urn:m"; prefix m; ` + strings.Replace(tc.body, "COND", cond, 1) + `}`
				if err := validateOne(t, loadModSrc(t, src, "m"), tc.doc); (err == nil) != valid {
					t.Errorf("got %v, want valid=%v", err, valid)
				}
			})
		}
	}
}

// RFC 7950 section 7.9.2: the shorthand is the same as a case with the one node in it.
// yanglint 5.4.9 agrees, except that a choice of state data whose parent is not state
// data does not see any there.
func TestWhenOnShorthandCase(t *testing.T) {
	const state = `leaf st {config false; type string;} `
	for name, tc := range map[string]struct {
		choice    string
		seesState bool
	}{
		"state in a choice of configuration": {`choice h {when "COND"; default x; NODE}`, false},
		"choice of state data":               {`choice h {config false; when "COND"; default x; NODE}`, true},
		"choice in a choice":                 {`choice o {when "COND"; default i; case i {choice h {default x; NODE}}}`, false},
	} {
		for form, node := range map[string]string{
			"shorthand": `leaf x {config false; type string; default d;}`,
			"explicit":  `case x {leaf x {config false; type string; default d;}}`,
		} {
			for cond, valid := range map[string]bool{"m:st": tc.seesState, "not(m:st)": !tc.seesState} {
				for _, below := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s %s %s %v", name, form, cond, below), func(t *testing.T) {
						body, doc, added := state+strings.NewReplacer("COND", cond, "NODE", node).Replace(tc.choice), `{"m:st":"1","m:x":"1"}`, `{"m:st":"1","m:x":"d"}`
						if below {
							body, doc, added = "container k {"+body+"}", `{"m:k":{"st":"1","x":"1"}}`, `{"m:k":{"st":"1","x":"d"}}`
						}
						src := `module m {yang-version 1.1; namespace "urn:m"; prefix m; ` + body + `}`
						if err := validateOne(t, loadModSrc(t, src, "m"), doc); (err == nil) != valid {
							t.Errorf("got %v, want valid=%v", err, valid)
						}
						in := strings.NewReplacer(`,"x":"d"`, "", `,"m:x":"d"`, "").Replace(added)
						if got := applyDefaultsJSON(t, src, "m", in); got != added && valid || got != in && !valid {
							t.Errorf("got %s, want the default %v", got, valid)
						}
					})
				}
			}
		}
	}
}

// Two conditions with the same text can have different results, because they do not
// hide the same nodes, or because only one of them sees state data. All of them must hold.
func TestWhenWithSameText(t *testing.T) {
	const nested = `leaf s {config false; type string;} choice outer {default c; when "/m:s"; case c {choice inner {default x; config false; when "COND"; leaf x {type string; default d;}}}}`
	for name, tc := range map[string]struct {
		body, doc string
		conds     []string // with one meaning
	}{
		"outer choice sees no state": {nested, `{"m:s":"1","m:x":"1"}`, []string{"/m:s", "boolean(/m:s)"}},
		"outer choice hides more": {
			`choice outer {when "/m:b"; case c {leaf b {type string;} choice inner {when "COND"; leaf x {type string;}}}}`,
			`{"m:b":"1","m:x":"1"}`, []string{"/m:b", "boolean(/m:b)"},
		},
		"below a container": {
			`container k {choice outer {when "/m:k/m:b"; case c {leaf b {type string;} choice inner {when "COND"; leaf x {type string;}}}}}`,
			`{"m:k":{"b":"1","x":"1"}}`, []string{"/m:k/m:b", "boolean(/m:k/m:b)"},
		},
		"choice and augment": {
			`container k {choice h {when "m:e"; case one {container e {leaf n {type string;}}}}} augment /m:k/m:h {when "COND"; case two {leaf x {type string;}}}`,
			`{"m:k":{"e":{},"x":"1"}}`, []string{"m:e", "boolean(m:e)"},
		},
	} {
		for _, cond := range tc.conds {
			t.Run(name+" "+cond, func(t *testing.T) {
				src := `module m {yang-version 1.1; namespace "urn:m"; prefix m; ` + strings.Replace(tc.body, "COND", cond, 1) + `}`
				err := validateOne(t, loadModSrc(t, src, "m"), tc.doc)
				if err == nil || !strings.Contains(err.Error(), "/x: when condition") {
					t.Errorf("want a violation, got %v", err)
				}
			})
		}
	}
	src := `module m {yang-version 1.1; namespace "urn:m"; prefix m; ` + strings.Replace(nested, "COND", "/m:s", 1) + `}`
	if got, want := applyDefaultsJSON(t, src, "m", `{"m:s":"1"}`), `{"m:s":"1"}`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// A condition that several statements of the schema have is reported once.
func TestWhenIsReportedOnce(t *testing.T) {
	const module = `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container k {choice h {when "m:t"; case one {when "m:t"; leaf a {type string;}}} leaf t {type string;}}
 augment /m:k/m:h {leaf b {type string;}}
}`
	mod := loadModSrc(t, module, "m")
	for _, doc := range []string{`{"m:k":{"a":"1"}}`, `{"m:k":{"b":"1"}}`} {
		var ve *datatree.ValidationError
		if err := validateOne(t, mod, doc); !errors.As(err, &ve) || len(ve.Violations) != 1 {
			t.Errorf("%s: want one violation, got %v", doc, err)
		}
	}
}

// The condition of a choice does not see the nodes in the choice (RFC 7950 section
// 7.21.5), also if it only tells whether the choice is mandatory.
func TestWhenOnMandatoryChoiceHidesItsNodes(t *testing.T) {
	const module = `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container k {choice h {mandatory true; when "not(m:e)"; case one {container e {leaf n {type string;}}}}}
}`
	mods := []cambium.Module{loadModSrc(t, module, "m")}
	checkViolation(t, mods, datatree.FormatJSONIETF, `{"m:k":{"e":{}}}`, "missing mandatory choice")
	checkViolation(t, mods, datatree.FormatJSONIETF, `{"m:k":{"e":{"n":"1"}}}`, "")
}

// The schema does not pass on the condition of a top-level choice, or of a case
// that an augment adds.
func TestWhenOnTopLevelChoice(t *testing.T) {
	const choice = `leaf t {type string;} choice h {%s default one; case one {%s leaf a {type string; default A;}} leaf b {type string;}}`
	const when = `when "t = '2'";`
	for name, body := range map[string]string{
		"choice":    fmt.Sprintf(choice, when, ""),
		"case":      fmt.Sprintf(choice, "", when),
		"both":      fmt.Sprintf(choice, when, when),
		"grouping":  `grouping g {` + fmt.Sprintf(choice, when, "") + `} uses g;`,
		"nested":    `leaf t {type string;} choice o {` + when + ` default in; case in {choice h {default a; leaf a {type string; default A;}}}}`,
		"shorthand": `leaf t {type string;} choice h {` + when + ` default a; leaf a {type string; default A;}}`,
	} {
		t.Run(name, func(t *testing.T) {
			mod := loadModSrc(t, `module m {yang-version 1.1; namespace "urn:m"; prefix m; `+body+`}`, "m")
			checkViolation(t, []cambium.Module{mod}, datatree.FormatJSONIETF, `{"m:t":"2","m:a":"x"}`, "")
			err := validateOne(t, mod, `{"m:t":"1","m:a":"x"}`)
			if err == nil || !strings.Contains(err.Error(), "/a: when condition") {
				t.Errorf("want a violation, got %v", err)
			}
			for doc, want := range map[string]string{
				`{"m:t":"1"}`: `{"m:t":"1"}`,
				`{"m:t":"2"}`: `{"m:t":"2","m:a":"A"}`,
			} {
				tree := parseModules(t, []cambium.Module{mod}, datatree.FormatJSONIETF, doc)
				if err := tree.ApplyDefaults(); err != nil {
					t.Fatal(err)
				}
				if got, _ := serializeTree(t, tree); got != want {
					t.Errorf("got %s, want %s", got, want)
				}
			}
		})
	}

	mods := loadModules(t, []string{
		`module m {yang-version 1.1; namespace "urn:m"; prefix m; container k {leaf t {type string;} choice h {leaf a {type string;}}}}`,
		`module n {yang-version 1.1; namespace "urn:n"; prefix n; import m {prefix m;}
 augment /m:k/m:h {case x {when "m:t = '2'"; leaf y {type string;}}}}`,
	}, "m", "n")
	checkViolation(t, mods, datatree.FormatJSONIETF, `{"m:k":{"t":"2","n:y":"x"}}`, "")
	checkViolation(t, mods, datatree.FormatJSONIETF, `{"m:k":{"t":"1","n:y":"x"}}`, "/k/y: when condition")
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
		{"string(1000000000000000128) = '1000000000000000128'", "true"},
		{"string(-9007199254740994) = '-9007199254740994'", "true"},
		{"concat(9007199254740992 * 1024, '') = '9223372036854775808'", "true"},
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
		{"../m:x/node() = 'outside'", "true"},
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
		{"../i:type = 'iana-ift:eth'", "false"},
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
		{"../i:types = ../i:named", "false"},
		{"../i:named = ../i:types", "false"},
		{"../i:type = ../i:prefixed", "false"},
	})
}

// A name without a prefix belongs to the module of the expression only where the
// expression has it. The value of a string, enumeration or bits leaf is no name.
func TestXPathIdentityAndPlainNode(t *testing.T) {
	const module = `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 identity base; identity up {base base;}
 leaf id {type identityref {base base;}}
 leaf s {type string;}
 leaf e {type enumeration {enum up;}}
 leaf b {type bits {bit up;}}
 leaf u {type union {type identityref {base base;} type string;}}
 leaf z {type string; must %q;}
}`
	load := func(t *testing.T, must string) []cambium.Module {
		return []cambium.Module{loadModSrc(t, fmt.Sprintf(module, must), "m")}
	}
	checkXPath(t, load, datatree.FormatJSONIETF, `{"m:id":"up","m:s":"up","m:e":"up","m:b":"up","m:u":"up","m:z":"z"}`, []xpathCase{
		{"../id = ../s", "false"},
		{"../id != ../s", "true"},
		{"../s = ../id", "false"},
		{"../id = ../e", "false"},
		{"../id = ../b", "false"},
		{"../id = ../u", "true"},
		{"../id = 'up'", "true"},
		{"../id = concat('u', 'p')", "false"},
		{"../s = ../e", "true"},
		{"(../id | ../s) = ../s", "true"},
	})
}

// XPath 1.0 section 3.4: the string-value of a node is the same whatever it is compared
// with, so two different strings cannot both be equal to one identity or path. It makes
// no difference whether a function has made a string of the node. The string-value of an
// identity has the prefix of the expression (RFC 7950 section 9.10.3). The native backend
// gives the same results, except that a literal which is equal to string(../ii) must have
// the name of the module there, not the prefix.
func TestXPathTextOfNodeIsLiteral(t *testing.T) {
	const module = `module m {
 yang-version 1.1; namespace "urn:m"; prefix p;
 identity base; identity up {base base;}
 leaf id {type identityref {base base;}}
 leaf one {type string;} leaf two {type string;} leaf local {type string;}
 leaf ii {type instance-identifier {require-instance false;}}
 leaf path-one {type string;} leaf path-two {type string;}
 leaf z {type string; must %q;}
}`
	load := func(t *testing.T, must string) []cambium.Module {
		return []cambium.Module{loadModSrc(t, fmt.Sprintf(module, must), "m")}
	}
	const doc = `{"m:id":"up","m:one":"m:up","m:two":"p:up","m:local":"up","m:ii":"/m:id","m:path-one":"/m:id","m:path-two":"/p:id","m:z":"z"}`
	cases := []xpathCase{
		{"../id = ../one and ../id = ../two and ../one != ../two", "false"},
		{"../ii = ../path-one and ../ii = ../path-two and ../path-one != ../path-two", "false"},
	}
	for _, tc := range []struct {
		value, other string
		equal        bool
	}{
		{"../id", "../one", false},
		{"../id", "../two", true},
		{"../id", "../local", false},
		{"../id", "string(../one)", false},
		{"../id", "string(../two)", true},
		{"../id", "'p:up'", true},
		{"../id", "'up'", true},
		{"../id", "concat('p:', 'up')", true},
		{"../id", "concat('p:', ../local)", true},
		{"../id", "string(../id)", true},
		{"../ii", "../path-one", true},
		{"../ii", "../path-two", false},
		{"../ii", "string(../path-one)", true},
		{"../ii", "string(../path-two)", false},
		{"../ii", "'/p:id'", true},
		{"../ii", "'/id'", false},
		{"string(../id)", "../one", false},
		{"string(../id)", "../two", true},
		{"string(../id)", "../local", false},
		{"string(../id)", "'p:up'", true},
		{"string(../id)", "'up'", false},
		{"string(../id)", "concat('p:', 'up')", true},
		{"string(../id)", "string(../one)", false},
		{"string(../id)", "string(../two)", true},
		{"string(../id)", "string(../id)", true},
		{"string(../id)", "string(../ii)", false},
		{"string(../ii)", "../path-one", true},
		{"string(../ii)", "../path-two", false},
		{"string(../ii)", "'/p:id'", true},
		{"string(../ii)", "substring(../path-one, 1)", true},
		{"concat(../id, '')", "../one", false},
		{"substring(../id, 1)", "concat('', ../two)", true},
		{"../id", "concat(../one, '')", false},
		{"../id", "concat(../two, '')", true},
		{"../id", "concat('', ../two, '')", true},
		{"../id", "substring(../one, 1)", false},
		{"../id", "substring(../two, 1)", true},
		{"../id", "string(concat(substring(../two, 1), ''))", true},
		{"../id", "concat(../local, '')", false},
		{"../ii", "concat(../path-two, '')", false},
		{"../ii", "substring(../path-two, 1)", false},
		{"'p:up'", "string(../one)", false},
		{"'p:up'", "string(../two)", true},
		{"'p:up'", "'m:up'", false},
		// Nodes have all of the text.
		{"../id", "substring(concat(../local, ../two), 3)", true},
		{"../id", "concat(substring(../one, 1, 1), substring(../one, 2))", false},
		{"../id", "concat(substring(../two, 1, 1), substring(../two, 2))", true},
	} {
		equal, differs := fmt.Sprint(tc.equal), fmt.Sprint(!tc.equal)
		cases = append(cases, xpathCase{tc.value + " = " + tc.other, equal}, xpathCase{tc.other + " = " + tc.value, equal},
			xpathCase{tc.value + " != " + tc.other, differs}, xpathCase{tc.other + " != " + tc.value, differs})
	}
	checkXPath(t, load, datatree.FormatJSONIETF, doc, append(cases, []xpathCase{
		{"(../id | ../ii) = (../two | ../path-two)", "true"},
		{"(../two | ../path-two) = (../id | ../ii)", "true"},
		{"(../id | ../ii) = (../two | ../path-one)", "true"},
		{"(../one | ../path-two) = (../id | ../ii)", "false"},
		{"(../id | ../two) = 'p:up'", "true"},
		{"(../local | ../two) = 'm:up'", "false"},
		{"(../id | ../two) = concat(../two, '')", "true"},
		{"concat(../two, '') = (../id | ../local)", "true"},
	}...))
}

// A function can put together text of nodes and of the expression. An identity is compared
// with that text as it is. A path can then have two meanings, and only a result that is the
// same for both is known. The native backend gives the same results for identities.
func TestXPathTextOfSeveralSources(t *testing.T) {
	const module = `module m {
 yang-version 1.1; namespace "urn:m"; prefix p;
 identity base; identity up {base base;} identity down {base base;}
 container c {leaf id {type identityref {base base;}}}
 container more {leaf id {type identityref {base base;}} leaf x {type string;}}
 leaf id {type identityref {base base;}} leaf id2 {type identityref {base base;}}
 leaf name {type string;} leaf prefix {type string;} leaf mod {type string;}
 leaf by-prefix {type string;}
 list l {key k; leaf k {type string;}}
 list i {key t; leaf t {type identityref {base base;}}}
 leaf ii {type instance-identifier {require-instance false;}}
 leaf entry {type instance-identifier {require-instance false;}}
 leaf address {type instance-identifier {require-instance false;}} leaf ip {type string;}
 leaf same-word {type instance-identifier {require-instance false;}} leaf slot {type string;}
 leaf typed {type instance-identifier {require-instance false;}}
 list j {key t; leaf t {type instance-identifier {require-instance false;}}}
 leaf far {type instance-identifier {require-instance false;}}
 leaf z {type string; must %q;}
}`
	load := func(t *testing.T, must string) []cambium.Module {
		return []cambium.Module{loadModSrc(t, fmt.Sprintf(module, must), "m")}
	}
	const doc = `{"m:c":{"id":"up"},"m:more":{"id":"up","x":"X"},"m:id":"up","m:id2":"down","m:name":"up","m:prefix":"p","m:mod":"m","m:by-prefix":"p:up",` +
		`"m:ii":"/m:id","m:entry":"/m:l[k='up']","m:address":"/m:l[k='2001:db8::1']","m:ip":"2001:db8::1","m:same-word":"/m:l[k='eth p:1']","m:slot":"p:1","m:typed":"/m:i[t='up']","m:far":"/m:j[t='/other:x']","m:z":"z"}`
	var cases []xpathCase
	for _, tc := range []struct{ value, other, equal string }{
		{"../id", "concat('p:', ../name)", "true"},
		{"../id", "concat('p:u', substring(../name, 2))", "true"},
		{"../id", "concat('m:', ../name)", "false"},
		{"../id", "concat('x:', ../name)", "false"},
		{"../id", "concat('u', substring(../name, 2))", "false"},
		{"../id", "concat(../mod, ':up')", "false"},
		{"../id", "concat(../mod, ':', ../name)", "false"},
		{"../id", "concat(../name, ':up')", "false"},
		{"../ii", "concat('/', 'p:', 'id')", "true"},
		{"../ii", "concat('/', ../mod, ':id')", "true"},
		{"../entry", "concat(\"/p:l[p:k='\", ../name, \"']\")", "true"},
		{"../entry", "concat(\"/p:l[p:k='\", ../mod, \"']\")", "false"},
		{"../address", "concat(\"/p:l[p:k='\", ../ip, \"']\")", "true"}, // a string has no prefix
		{"../address", "concat(\"/p:l[p:k='\", ../by-prefix, \"']\")", "false"},
		{"../same-word", "concat(\"/p:l[p:k='eth \", ../slot, \"']\")", "true"}, // also if the expression has the same prefix
		{"../same-word", "concat(\"/p:l[p:k='\", ../slot, \"']\")", "false"},
		{"../typed", "concat(\"/p:i[p:t='p:\", ../name, \"']\")", "true"},
		{"../id", "concat(../prefix, ':up')", "true"},
		{"../id", "concat(../prefix, ':', ../name)", "true"},
		// The node has the prefix. Is it one, or the name of a module?
		{"../ii", "concat('/', ../prefix, ':id')", "skipped"},
		{"../typed", "concat(\"/p:i[p:t='\", ../by-prefix, \"']\")", "skipped"},
		// The text of an identity has the prefix. That of a path can have the name of the module.
		{"concat('x', ../id)", "'xm:up'", "false"},
		{"concat('x', ../id)", "'xp:up'", "true"},
		{"concat('x', ../id)", "'xup'", "false"},
		{"concat('x', ../id)", "../name", "false"},
		{"concat('x', ../id)", "string(concat('x', ../id))", "true"},
		{"concat('x', ../id)", "concat('x', ../id2)", "false"},
		{"concat('x', ../id)", "concat('x', ../by-prefix)", "true"},
		{"concat('p:', ../id)", "../id", "false"},
		{"concat('x', ../ii)", "'x/m:id'", "skipped"},
		{"concat('x', ../ii)", "'x/p:id'", "skipped"},
		{"concat('x', ../ii)", "'x'", "false"},
		{"../typed", "concat(\"/p:i[p:t='\", ../id, \"']\")", "true"},
		{"concat('x', ../far)", "\"x/p:j[p:t='/o:x']\"", "skipped"}, // the module in the key is not known
		{"substring(../id, 2)", "':up'", "true"},
		{"substring(../ii, 2)", "'m:id'", "skipped"}, // where is the second character?
		{"substring(../ii, 2)", "../ii", "skipped"},
		{"substring(../id, 2)", "../id", "false"},
		{"substring(../id, 2)", "5", "false"},
		{"substring(../id, 3)", "''", "false"},
		{"substring(../ii, 6)", "''", "skipped"}, // the name of the module can be long
		{"concat(substring(../ii, 6), 'x')", "'x'", "skipped"},
		{"concat(substring(../id, 3), 'x')", "'x'", "false"},
		{"concat('x', substring(../name, 3))", "'x'", "true"},
		// The string-value of a container is that of the leaves in it.
		{"../c", "'p:up'", "true"},
		{"../c", "../id", "true"},
		{"string(../c)", "../name", "false"},
		{"../more", "'p:upX'", "true"},
		{"../more", "'upX'", "false"},
		{"../more", "concat(../id, 'X')", "true"},
	} {
		differs := map[string]string{"true": "false", "false": "true", "skipped": "skipped"}[tc.equal]
		cases = append(cases, xpathCase{tc.value + " = " + tc.other, tc.equal}, xpathCase{tc.other + " = " + tc.value, tc.equal},
			xpathCase{tc.value + " != " + tc.other, differs}, xpathCase{tc.other + " != " + tc.value, differs})
	}
	checkXPath(t, load, datatree.FormatJSONIETF, doc, append(cases, []xpathCase{
		{"(../name | ../id) = concat('x', ../id)", "false"},
		{"(../id | ../prefix) = substring(../id, 2)", "false"},
		{"(../name | ../by-prefix) = concat(../prefix, ':up')", "true"},
		{"concat('x', ../id) > 0", "false"},
		{"substring(concat('x', ../id), 2) = ../id", "true"},
		{"../more > 0", "false"},
		{"substring(../id, 2) > 0", "false"},
		{"0 < substring(../id, 2)", "false"},
		{"boolean(concat('x', ../id))", "true"},
		{"boolean(substring(../id, 3))", "true"},
		{"boolean(substring(../id, 5))", "false"},
		{"boolean(substring(../ii, 6))", "skipped"},
		{"string-length(../id) = 4", "true"},
		{"starts-with(../id, 'p:')", "true"},
		{"contains(../more, 'p:upX')", "true"},
		{"boolean(substring(../id, 1))", "true"},
		{"boolean(substring(../name, 3))", "false"},
	}...))
}

// RFC 7950 section 10.4: the second argument is a string, in which a prefix is one of the
// module of the expression, also if a node has the text. Only that of an identityref means
// what the node means. yanglint 5.4.9 reports an error for a node with a prefix or an
// identity there.
func TestXPathDerivedFromNodeArgument(t *testing.T) {
	const base = `module m {
 yang-version 1.1; namespace "urn:m"; prefix p; identity base; identity loc {base base;}
 container c {leaf id {type identityref {base base;}} leaf id2 {type identityref {base base;}} leaf text {type string;} leaf prefixed {type string;} leaf own {type string;} leaf prefix {type string;}
  leaf either {type union {type enumeration {enum p:base;} type string;}}}
}`
	const user = `module a {
 yang-version 1.1; namespace "urn:a"; prefix a; import m {prefix p;} identity loc {base p:base;}
 augment /p:c {leaf z {type string; must %q;}}
}`
	load := func(t *testing.T, must string) []cambium.Module {
		return loadModules(t, []string{base, fmt.Sprintf(user, must)}, "m", "a")
	}
	checkXPath(t, load, datatree.FormatJSONIETF, `{"m:c":{"id":"loc","id2":"a:loc","text":"loc","prefixed":"p:loc","own":"a:loc","prefix":"p","either":"p:base","a:z":"z"}}`, []xpathCase{
		{"derived-from-or-self(../p:id, 'p:loc')", "true"},
		{"derived-from-or-self(../p:id, 'loc')", "false"},
		{"derived-from-or-self(../p:id, ../p:id)", "true"},
		{"derived-from-or-self(../p:id, string(../p:id))", "true"},
		{"derived-from-or-self(../p:id, ../p:id2)", "false"},
		{"derived-from-or-self(../p:id2, ../p:id)", "false"},
		{"derived-from-or-self(../p:id, concat('p:', ../p:text))", "true"},
		{"derived-from-or-self(../p:id2, ../p:text)", "true"},
		{"derived-from-or-self(../p:id, ../p:prefixed)", "true"},
		{"derived-from-or-self(../p:id2, ../p:prefixed)", "false"},
		{"derived-from-or-self(../p:id2, string(../p:own))", "true"},
		{"derived-from-or-self(../p:id, ../p:own)", "false"},
		{"derived-from(../p:id, concat(../p:prefix, ':base'))", "true"},
		{"derived-from(../p:id2, ../p:either)", "true"},
		{"derived-from-or-self(../p:id, concat(../p:prefix, ':', ../p:text))", "true"},
		{"derived-from-or-self(../p:id, concat('m:', ../p:text))", "skipped"}, // the name of a module is no prefix
		{"derived-from-or-self(../p:id, concat('p:', ../p:id))", "false"},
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

// The names in a value are those of modules, so one with the name "mm" is not the
// module that the prefix "mm" of a submodule means.
func TestXPathSubmodulePrefixIsAModuleName(t *testing.T) {
	load := func(t *testing.T, must string) []cambium.Module {
		return loadModuleFiles(t, map[string]string{
			"mm": `module mm {
 yang-version 1.1; namespace "urn:mm"; prefix own;
 identity base; identity one {base base;}
 leaf a {type string;}
}`,
			"main": `module main {yang-version 1.1; namespace "urn:main"; prefix mn; include part;}`,
			"part": fmt.Sprintf(`submodule part {
 yang-version 1.1; belongs-to main {prefix mm;} import mm {prefix f;}
 identity one {base f:base;}
 leaf a {type string;}
 leaf id {type identityref {base f:base;}}
 leaf ii {type instance-identifier {require-instance false;}}
 leaf z {type string; must %q;}
}`, must),
		}, "mm", "main")
	}
	checkXPath(t, load, datatree.FormatJSONIETF, `{"main:id":"mm:one","main:ii":"/mm:a","main:z":"z"}`, []xpathCase{
		{"../id = 'mm:one'", "false"},
		{"../id != 'mm:one'", "true"},
		{"../ii = '/mm:a'", "false"},
		{"../ii != '/mm:a'", "true"},
		{"../id = 'f:one'", "true"},
		{"../ii = '/f:a'", "true"},
		{"../id = 'mm:two'", "false"},
		{"../ii = '/mm:b'", "false"},
	})
}

const submoduleData = `{"far:l":[{"t":"main:one","v":"1"}],"main:c":{"own":"one","other":"far:one",` +
	`"ii":"/main:c/own","entry":"/far:l[t='main:one']/v","z":"z"}}`

// In a submodule, the prefix of belongs-to names the module (RFC 7950 section
// 7.2.2). The text of an identity has it, too.
func TestXPathSubmodulePrefixInLiteral(t *testing.T) {
	load := func(t *testing.T, must string) []cambium.Module { return loadSubmodule(t, must, "true()") }
	checkXPath(t, load, datatree.FormatJSONIETF, submoduleData, []xpathCase{
		{"../own = 'mm:one'", "true"},
		{"../own != 'mm:one'", "false"},
		{"'mm:one' = ../own", "true"},
		{"../ii = '/mm:c/mm:own'", "true"},
		{"../ii != '/mm:c/mm:own'", "false"},
		{"../entry = \"/f:l[f:t='mm:one']/f:v\"", "true"},
		{"(../own | ../other) = 'mm:one'", "true"},
		{"string(../own) = 'mm:one'", "true"},
		{"string(../own) = 'mn:one'", "false"},
		{"../own = 'mm:two'", "false"},
		{"../own != 'mm:two'", "true"},
		{"../other = 'mm:one'", "false"},
		{"../own = 'main:one'", "true"},
		{"string(../other) = 'f:one'", "true"},
		{"concat(../other, 'x') = 'x'", "false"},
		{"../other = 'f:one' and ../other = ../other", "true"},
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

// RFC 7950 section 6.4.1: an expression has the prefixes of the module or submodule in
// which it is written. Here, each file uses the prefix x for another module.
func TestXPathPrefixesOfEachFile(t *testing.T) {
	far := func(name string) string {
		return fmt.Sprintf(`module %s {yang-version 1.1; namespace "urn:%[1]s"; prefix %[1]s; identity base; identity up {base base;}}`, name)
	}
	for name, tc := range map[string]struct{ inMain, inPart string }{
		"main module": {`must "derived-from(., 'x:base') and string(.) = 'x:up'";`, ""},
		"submodule":   {"", `must "not(derived-from(../v, 'x:base')) and string(../v) = 'a:up'";`},
	} {
		t.Run(name, func(t *testing.T) {
			mods := loadModuleFiles(t, map[string]string{
				"a": far("a"), "b": far("b"),
				"main": `module main {yang-version 1.1; namespace "urn:main"; prefix m; import a {prefix x;} include part; leaf v {type identityref {base x:base;} ` + tc.inMain + `}}`,
				"part": `submodule part {yang-version 1.1; belongs-to main {prefix m;} import b {prefix x;} import a {prefix a;} leaf z {type string; ` + tc.inPart + `}}`,
			}, "a", "b", "main")
			const doc = `{"main:z":"z","main:v":"a:up"}`
			checkStable(t, mods, datatree.FormatJSONIETF, doc, doc, "")
		})
	}
}

// The path of a leafref also has the prefixes of the file that it is written in.
func TestLeafRefPrefixesOfEachFile(t *testing.T) {
	other := func(name string) string {
		return fmt.Sprintf(`module %s {yang-version 1.1; namespace "urn:%[1]s"; prefix %[1]s; leaf flag {type string;}}`, name)
	}
	for _, typ := range []string{`leafref {path "/x:flag";}`, `union {type leafref {path "/x:flag";} type boolean;}`} {
		mods := loadModuleFiles(t, map[string]string{
			"a": other("a"), "b": other("b"),
			"main": `module main {yang-version 1.1; namespace "urn:main"; prefix m; import a {prefix x;} include part;}`,
			"part": `submodule part {yang-version 1.1; belongs-to main {prefix s;} import b {prefix x;} leaf z {type ` + typ + `}}`,
		}, "a", "b", "main")
		checkViolation(t, mods, datatree.FormatJSONIETF, `{"a:flag":"no","b:flag":"yes","main:z":"yes"}`, "")
		checkViolation(t, mods, datatree.FormatJSONIETF, `{"a:flag":"no","b:flag":"yes","main:z":"no"}`, "/z: ")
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
// the value keeps the prefixes of the document. They still tell the module.
func TestXPathInstanceIdentifierInUnknownModule(t *testing.T) {
	for name, load := range map[string]func(t *testing.T, must string) []cambium.Module{
		"all modules": func(t *testing.T, must string) []cambium.Module { return loadNames(t, "true()", must) },
		// The tree does not know the module "far" here, but the expression does.
		"not all modules": func(t *testing.T, must string) []cambium.Module {
			mods := loadNames(t, "true()", must)
			return []cambium.Module{mods[0], mods[2], mods[3]}
		},
	} {
		t.Run(name, func(t *testing.T) {
			checkXPath(t, load, datatree.FormatXML, namesData, []xpathCase{
				{"../base:absent = '/far-away:there/far-away:v'", "true"},
				{"../base:absent != '/far-away:there/far-away:v'", "false"},
				{"(../base:absent | ../base:ii) = '/far-away:there/far-away:v'", "true"},
				{"../base:absent = '/far-away:there'", "false"},
				{"(../base:absent | ../base:ii) = '/base:c/base:type'", "true"},
				{"(../base:absent | ../base:ii) = '/base:c/base:own'", "false"},
				{"../base:absent = ../base:ii", "false"},
				{"../base:absent = ../base:absent", "true"},
				{"../base:absent != ''", "true"},
			})
		})
	}
}

// A prefix in XML has the meaning that the element of the value gives it, also
// where a module has that name or another element binds the same prefix.
func TestXPathInstanceIdentifierPrefixOfDocument(t *testing.T) {
	const partner = `module partner {yang-version 1.1; namespace "urn:partner"; prefix pp; leaf a {type string;}}`
	const module = `module m {
 yang-version 1.1; namespace "urn:m"; prefix p;
 leaf a {type string;}
 leaf v {type instance-identifier {require-instance false;}}
 leaf w {type instance-identifier {require-instance false;}}
 leaf need {type instance-identifier;}
 leaf z {type string; must %q;}
}`
	load := func(t *testing.T, must string) []cambium.Module {
		return loadModules(t, []string{partner, fmt.Sprintf(module, must)}, "m")
	}
	const doc = `<a xmlns="urn:m">1</a><v xmlns="urn:m" xmlns:m="urn:partner">/m:a</v><w xmlns="urn:m" xmlns:m="urn:other">/m:a</w>` +
		`<need xmlns="urn:m" xmlns:p="urn:partner">/p:a</need><z xmlns="urn:m">z</z>`
	checkXPath(t, load, datatree.FormatXML, doc, []xpathCase{
		{"../v = '/p:a'", "false"},
		{"../v != '/p:a'", "true"},
		{"../v = '/m:a'", "false"},
		{"../v = ../w", "skipped"},
		{"../v != ../w", "skipped"},
		{"../v = ../need", "skipped"},
		{"../v = ../v", "true"},
	})
}

// The value of a key can be such a path too.
func TestXPathInstanceIdentifierPrefixInKey(t *testing.T) {
	const far = `module far {yang-version 1.1; namespace "urn:far"; prefix f; container there {leaf v {type string;}}}`
	const module = `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 list l {key r; leaf r {type instance-identifier {require-instance false;}}}
 leaf v {type instance-identifier {require-instance false;}}
 leaf same {type instance-identifier {require-instance false;}}
 leaf prefix {type instance-identifier {require-instance false;}}
 leaf module {type instance-identifier {require-instance false;}}
 leaf path {type instance-identifier {require-instance false;}}
 leaf z {type string; must %q;}
}`
	load := func(t *testing.T, must string) []cambium.Module {
		return loadModules(t, []string{far, fmt.Sprintf(module, must)}, "far", "m")
	}
	// The module far is not in the tree.
	loadOne := func(t *testing.T, must string) []cambium.Module { return load(t, must)[1:] }
	leaf := func(name, prefix, ns, path string) string {
		return fmt.Sprintf(`<%s xmlns="urn:m" xmlns:m="urn:m" xmlns:%s=%q>/m:l[m:r=%q]</%[1]s>`, name, prefix, ns, path)
	}
	doc := leaf("v", "q", "urn:far", "/q:there/q:v") + leaf("same", "q", "urn:far", "/q:there/q:v") + leaf("prefix", "p", "urn:far", "/p:there/p:v") +
		leaf("module", "q", "urn:other", "/q:there/q:v") + leaf("path", "q", "urn:far", "/q:there") + `<z xmlns="urn:m">z</z>`
	checkXPath(t, load, datatree.FormatXML, doc, []xpathCase{
		{"../m:v = ../m:same", "true"},
		{"../m:v = ../m:prefix", "true"},
		{"../m:v = ../m:module", "false"},
		{"../m:v = ../m:path", "false"},
		{"../m:v = '/m:l'", "false"},
	})
	checkXPath(t, loadOne, datatree.FormatXML, doc, []xpathCase{
		{"../m:v = ../m:same", "true"},
		{"../m:v = ../m:prefix", "skipped"},
		{"../m:v = ../m:module", "skipped"},
		{"../m:v = ../m:path", "false"},
		{"../m:v = '/m:l'", "false"},
	})
}

// The names in the value of a key have the meaning of the expression, also if the
// module of the key does not import theirs.
func TestXPathInstanceIdentifierKeyOfOtherModule(t *testing.T) {
	const far = `module far {yang-version 1.1; namespace "urn:far"; prefix f; container there {leaf v {type string;}}}`
	const keys = `module k {
 yang-version 1.1; namespace "urn:k"; prefix k;
 list l {key r; leaf r {type instance-identifier {require-instance false;}}}
 leaf v {type instance-identifier {require-instance false;}}
}`
	const module = `module m {
 yang-version 1.1; namespace "urn:m"; prefix m; import far {prefix q;} import k {prefix k;}
 leaf z {type string; must %q;}
}`
	load := func(t *testing.T, must string) []cambium.Module {
		return loadModules(t, []string{far, keys, fmt.Sprintf(module, must)}, "k", "m")
	}
	for f, doc := range map[datatree.Format]string{
		datatree.FormatJSONIETF: `{"k:v":"/k:l[r='/far:there/v']","m:z":"z"}`,
		datatree.FormatXML:      `<v xmlns="urn:k" xmlns:a="urn:k" xmlns:b="urn:far">/a:l[a:r='/b:there/b:v']</v><z xmlns="urn:m">z</z>`,
	} {
		checkXPath(t, load, f, doc, []xpathCase{
			{`/k:v = "/k:l[k:r='/q:there/q:v']"`, "true"},
			{`/k:v != "/k:l[k:r='/q:there/q:v']"`, "false"},
			{`/k:v = "/k:l[k:r='/q:there']"`, "false"},
			{`/k:v = "/k:l[k:r='/far:there/far:v']"`, "false"}, // m has no prefix far
		})
	}
}

// The same names in another module are other nodes.
func TestXPathInstanceIdentifierDiffers(t *testing.T) {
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
			{"../m:ref = '/m:there/m:v'", "false"},
			{"'/m:there/m:v' = ../m:ref", "false"},
			{"(../m:ref | ../m:entry) != '/m:there/m:v'", "true"},
			{"../m:ref = ../m:entry", "false"},
			{"../m:ref = '/'", "false"},
			{"../m:entry = \"/m:l[m:k='a'][m:n='7']/m:v\"", "false"},
			{"../m:entry != \"/m:l[m:k='a'][m:n='7']/m:v\"", "true"},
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

// The type of a key is not known if no module of the tree has the list, so only
// values that no type has as two forms of one value are different.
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
		{"/x:l[k='one']", "/y:l[k='one']", "false"},
		{"/x:l[k='one']/v", "/x:l[ k = \"one\" ]/v", "skipped"},
		{"/x:l[k='one']/v", "/x:l[k='one']/y:v", "false"},
		{"one", "two", "false"},
		{"one", "x:one", "skipped"},
		{"x:one", "y:one", "false"},
		{"x:one", "x:two", "false"},
		{"2001:db8::1", "fe80::1", "false"},
		{"12:34", "13:34", "false"},
		{"a b:c", "b:c a", "false"},
		{"1 2", "2 1", "false"},
		{"up active", "active up", "skipped"},
		{"up active", "active", "false"},
		{"1.50", "1.5", "skipped"},
		{"+7", "7", "skipped"},
		{"07", "7.0", "skipped"},
		{"-0", "0", "skipped"},
		{"-7", "7", "false"},
		{"7", "8", "false"},
		{"0", "zero", "false"},
		{"9007199254740992", "9007199254740993", "false"},
		{"/x:a/x:b", "/x:a/b", "skipped"},
		{"/x:a/x:b", "/y:a/y:b", "false"},
		{"/x:a/x:b", "/x:c/x:b", "false"},
	} {
		t.Run(tc.a+" "+tc.b, func(t *testing.T) {
			if !strings.HasPrefix(tc.a, "/x:l") {
				tc.a, tc.b = fmt.Sprintf("/x:l[k='%s']", tc.a), fmt.Sprintf("/x:l[k='%s']", tc.b)
			}
			doc := fmt.Sprintf(`{"m:a":[%q,%q],"m:z":"z"}`, tc.a, tc.b)
			if got := xpathVerdict(t, load, datatree.FormatJSONIETF, doc, "../m:a[1] = ../m:a[2]"); got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestXPathUnresolvedInstanceIdentifierPosition(t *testing.T) {
	const module = `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf-list a {type union {type instance-identifier {require-instance false;} type string;} ordered-by user;}
 leaf z {type string; must %q;}
}`
	load := func(t *testing.T, must string) []cambium.Module {
		return []cambium.Module{loadModSrc(t, fmt.Sprintf(module, must), "m")}
	}
	checkXPath(t, load, datatree.FormatJSONIETF, `{"m:a":["/x:v[1]","/x:v[","/y:v[","/x:v[2]","/x:v[.='1']","/x:v[ 1 ]"],"m:z":"z"}`, []xpathCase{
		{"../m:a[1] = '/m:v[1]'", "false"},
		{"../m:a[2] = ../m:a[3]", "false"}, // neither is an instance-identifier
		{"../m:a[1] = ../m:a[4]", "false"},
		{"../m:a[1] = ../m:a[5]", "false"},
		{"../m:a[1] = ../m:a[6]", "skipped"},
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

// RFC 7950 section 9.12: a value belongs to the first member type that accepts it
// as it is written, not in its canonical form.
func TestXPathUnionMemberOfWrittenValue(t *testing.T) {
	const module = `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 typedef b {type bits {bit up; bit active;}}
 leaf v {type union {type string {pattern 'up active';} type b;}}
 leaf w {type union {type instance-identifier {require-instance false;} type b;}}
 leaf r {type leafref {path "../m:v";}}
 leaf d {type union {type string {pattern 'up active';} type b;} default "active up";}
 leaf z {type string; must %q;}
}`
	load := func(t *testing.T, must string) []cambium.Module {
		return []cambium.Module{loadModSrc(t, fmt.Sprintf(module, must), "m")}
	}
	for f, doc := range map[datatree.Format]string{
		datatree.FormatJSONIETF: `{"m:v":"active up","m:w":"up","m:r":"active up","m:z":"z"}`,
		datatree.FormatXML:      `<v xmlns="urn:m">active up</v><w xmlns="urn:m">up</w><r xmlns="urn:m">active up</r><z xmlns="urn:m">z</z>`,
	} {
		checkXPath(t, load, f, doc, []xpathCase{
			{"bit-is-set(../m:v, 'up')", "true"},
			{"bit-is-set(../m:w, 'up')", "true"},
			{"bit-is-set(../m:r, 'up')", "true"},
			{"../m:v = 'up active'", "true"},
		})
		checkXPath(t, load, f, strings.ReplaceAll(doc, "active up", "up active"), []xpathCase{
			{"bit-is-set(../m:v, 'up')", "false"},
		})
	}
	tree := parseModules(t, load(t, "bit-is-set(../m:d, 'up')"), datatree.FormatJSONIETF, `{"m:z":"z"}`)
	if err := tree.ApplyDefaults(); err != nil {
		t.Fatal(err)
	}
	if err := tree.Validate(); err != nil {
		t.Error(err)
	}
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
		{"namespace-uri(..) = 'urn:m'", "skipped"},
	})
}

// RFC 7950 section 6.4.1: only a prefix stands for a module in an expression, not the
// name of an import. A default may have such a name.
func TestXPathInstanceIdentifierWithModuleName(t *testing.T) {
	const far = `module far {yang-version 1.1; namespace "urn:far"; prefix p; container t {leaf ii {type instance-identifier {require-instance false;}}}
}`
	const near = `module near {yang-version 1.1; namespace "urn:near"; prefix p; import far {prefix q;}
 leaf d {type instance-identifier {require-instance false;} default "/far:t/far:ii";}
 augment /q:t {container c {leaf x {type string;}} leaf z {type string; must %q;}}
}`
	load := func(t *testing.T, must string) []cambium.Module {
		return loadModules(t, []string{far, fmt.Sprintf(near, must)}, "far", "near")
	}
	checkXPath(t, load, datatree.FormatJSONIETF, `{"far:t":{"ii":"/far:t/near:c/x","near:z":"z"}}`, []xpathCase{
		{"../q:ii = '/q:t/p:c/p:x'", "true"},
		{"../q:ii = '/far:t/p:c/p:x'", "false"},
		{"../q:ii = '/far:t/near:c/near:x'", "false"},
		{"../q:ii = '/far:t/near:c/x'", "true"}, // the text of the value
	})
	tree := parseModules(t, load(t, "true()"), datatree.FormatJSONIETF, `{}`)
	if err := tree.ApplyDefaults(); err != nil {
		t.Fatal(err)
	}
	if got, _ := serializeTree(t, tree); got != `{"near:d":"/far:t/ii"}` {
		t.Errorf("got %s", got)
	}
}

// The string of an identity or of an instance-identifier has the names of its own
// module, not those of the module that the expression is written in.
func TestXPathStringOfNodeWithNames(t *testing.T) {
	const base = `module m {
 yang-version 1.1; namespace "urn:m"; prefix p; identity base; identity loc {base base;} identity other {base base;}
 container c {
  leaf id {type identityref {base base;}} leaf id2 {type identityref {base base;}} leaf text {type string;}
  leaf ii {type instance-identifier;}
  list l {key k; leaf k {type identityref {base base;}}}
  leaf entry {type instance-identifier;} leaf qualified {type string;} leaf prefixed {type string;}
 }
}`
	const user = `module a {
 yang-version 1.1; namespace "urn:a"; prefix a; import m {prefix p;} identity loc {base p:base;}
 augment /p:c {leaf z {type string; must %q;}}
}`
	load := func(t *testing.T, must string) []cambium.Module {
		return loadModules(t, []string{base, fmt.Sprintf(user, must)}, "m", "a")
	}
	const doc = `{"m:c":{"id":"loc","id2":"other","text":"loc","ii":"/m:c/id","l":[{"k":"loc"}],"entry":"/m:c/l[k='loc']","qualified":"m:loc","prefixed":"p:loc","a:z":"z"}}`
	checkXPath(t, load, datatree.FormatJSONIETF, doc, []xpathCase{
		{"/p:c/p:l[p:k = string(current()/../p:id)]", "true"},
		{"/p:c/p:l[p:k = string(current()/../p:id2)]", "false"},
		{"../p:id = string(../p:id)", "true"},
		{"../p:id != string(../p:id)", "false"},
		{"../p:id = string(string(../p:id))", "true"},
		{"../p:id = string(../p:id/node())", "true"},
		{"string(../p:ii) = ../p:ii", "true"},
		{"string(../p:ii) != ../p:ii", "false"},
		{"string(../p:id) = ../p:ii", "false"},
		{"string(../p:id) = ../p:text", "false"},
		{"string(../p:id) = 'loc'", "false"},
		{"string(../p:id) = 'p:loc'", "true"},
		{"../p:id = concat(../p:id, '')", "true"},
		{"../p:id != concat('', ../p:id)", "false"},
		{"../p:id2 = concat(../p:id, '')", "false"},
		{"../p:id = substring(../p:id, 1)", "true"},
		{"../p:id = concat('p:', ../p:id)", "false"},
		{"../p:id = string(concat('p:', string(../p:id)))", "false"},
		{"../p:id = substring(../p:id, 2)", "false"},
		{"concat('x', ../p:id) = 'xm:loc'", "false"},
		{"concat('x', ../p:id) = 'xp:loc'", "true"},
		{"concat('x', ../p:id) = 'xa:loc'", "false"},
		// Which module does the name of a node in such a string belong to?
		{"../p:entry = concat(\"/p:c/p:l[p:k='\", ../p:qualified, \"']\")", "skipped"},
		{"../p:entry = concat(\"/p:c/p:l[p:k='\", ../p:prefixed, \"']\")", "skipped"},
		{"../p:entry = concat(\"/p:c/p:l[p:k='p:\", ../p:text, \"']\")", "true"},
		{"(../p:id | ../p:text) = substring(concat('x', ../p:id), 2)", "true"},
		{"concat(../p:id, '') = ../p:text", "false"},
		{"concat(../p:id, '') = 'loc'", "false"},
		// These are names of the expression.
		{"../p:id = concat('p:', 'loc')", "true"},
		{"../p:id = concat('p:', ../p:text)", "true"},
		{"../p:id = 'loc'", "false"},
	})
}
