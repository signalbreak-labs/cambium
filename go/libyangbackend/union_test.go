// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	b "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

// changingUnion is a type whose values are numbers as long as no node "absent" has
// the same text.
const changingUnion = `union {type leafref {path "/m:absent";} type uint8;}`

func unionContext(t testing.TB, nodes string) *b.Context {
	t.Helper()
	return constraintContext(t, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m; import ietf-inet-types {prefix inet;}
 identity base; identity foo {base base;}
 leaf absent {type string;}
 container c {`+nodes+`}
}`)
}

func dataWithDefaults(t *testing.T, tree *b.DataTree, format b.Format) string {
	t.Helper()
	out, err := tree.Serialize(format, b.SerializeFlags{Siblings: true, Shrink: true, WithDefaults: b.WithDefaultsAll})
	if err != nil {
		t.Fatal(err)
	}
	// JSON has the containers of internal modules, too
	return strings.Replace(string(out), `"ietf-yang-schema-mount:schema-mounts":{},`, "", 1)
}

// checkValidation parses the content of container c, and validates it again. It
// wants the same result each time, or the error if want starts with "error: ".
func checkValidation(t *testing.T, ctx *b.Context, format b.Format, data, want string) {
	t.Helper()
	open, end := `<c xmlns="urn:m">`, `</c>`
	doc := `<c xmlns="urn:m" xmlns:m="urn:m" xmlns:p="urn:m">` + data + end
	if format == b.FormatJSONIETF {
		open, end = `{"m:c":{`, `}}`
		doc = open + data + end
	}
	tree, err := ctx.Parse(format, b.ParseMode{Strict: true}, []byte(doc))
	if message, failure := strings.CutPrefix(want, "error: "); failure {
		if err == nil {
			t.Errorf("%s: accepted as %s", data, dataWithDefaults(t, tree, format))
			tree.Close()
		} else if got := fmt.Sprintf("%v %+v", err, diagnosticsOf(err)); !strings.Contains(got, message) {
			t.Errorf("%s: got %s, want %q", data, got, message)
		}
		return
	} else if err != nil {
		t.Errorf("%s: %v %+v", data, err, diagnosticsOf(err))
		return
	}
	defer tree.Close()
	for _, when := range []string{"first", "second", "third"} {
		if got := dataWithDefaults(t, tree, format); got != open+want+end {
			t.Errorf("%s: %s validation: got %s, want %s", data, when, got, want)
		}
		if err := tree.Validate(b.ValidateMode{}); err != nil {
			t.Errorf("%s: after the %s validation: %v %+v", data, when, err, diagnosticsOf(err))
			return
		}
	}
}

// A leafref has the value that it would have in its target (RFC 7950 section 9.9),
// also if that is a union.
func TestReferenceToUnion(t *testing.T) {
	const number = `leaf u {type ` + changingUnion + `}`
	const identity = `leaf u {type union {type leafref {path "/m:absent";} type identityref {base base;}}}`
	const address = `list n {key a; leaf a {type union {type leafref {path "/m:absent";} type inet:ipv6-address;}}}`
	const conditional = `leaf mode {type string;} leaf t {type string; default "+1"; when "../mode = 'on'";}
 leaf u {type union {type leafref {path "/m:c/m:t";} type uint8;}}`
	const noTarget = "error: no target instance"
	for _, tc := range []struct {
		name, target, ref string
		format            b.Format
		data, want        string
	}{
		{"number", number, `leaf r {type leafref {path "../u";}}`, b.FormatXML, "<u>+1</u><r>+1</r>", "<u>1</u><r>1</r>"},
		{"another text", number, `leaf r {type leafref {path "../u";}}`, b.FormatXML, "<u>+1</u><r>01</r>", "<u>1</u><r>1</r>"},
		{"another number", number, `leaf r {type leafref {path "../u";}}`, b.FormatXML, "<u>+1</u><r>2</r>", noTarget},
		{"condition", number, `leaf-list r {type leafref {path "../u";}} leaf x {type string; default x; when "string(../r) = '1'";}`, b.FormatXML,
			"<u>+1</u><r>+1</r>", "<u>1</u><r>1</r><x>x</x>"},
		{"reference to a reference", number + `leaf s {type leafref {path "../u";}}`, `leaf r {type leafref {path "../s";}}`, b.FormatXML,
			"<u>+1</u><s>+1</s><r>+1</r>", "<u>1</u><s>1</s><r>1</r>"},
		{"in another union", number, `leaf r {type union {type leafref {path "../u";} type string;}}`, b.FormatXML, "<u>+1</u><r>+1</r>", "<u>1</u><r>1</r>"},
		{"in another union, no target", number, `leaf r {type union {type leafref {path "../u";} type string;}}`, b.FormatXML,
			"<u>+1</u><r>+2</r>", "<u>1</u><r>+2</r>"},
		{"target of a removed default", conditional, `leaf r {type leafref {path "../u";}} leaf x {type string; default x; when "deref(../r) = '1'";}`,
			b.FormatXML, "<u>1</u><r>+1</r>", "<u>1</u><r>1</r><x>x</x>"},
		{"identity in XML", identity, `leaf r {type leafref {path "../u";}}`, b.FormatXML, "<u>p:foo</u><r>m:foo</r>",
			"<u>foo</u><r>foo</r>"},
		{"identity in JSON", identity, `leaf r {type leafref {path "../u";}}`, b.FormatJSONIETF, `"u":"m:foo","r":"foo"`, `"u":"foo","r":"foo"`},
		{"key", address, `leaf r {type leafref {path "../n/a";}}`, b.FormatXML, "<n><a>2001:DB8::1</a></n><r>2001:DB8::1</r>",
			"<n><a>2001:db8::1</a></n><r>2001:db8::1</r>"},
		{"one of several keys", address, `leaf r {type leafref {path "../n/a";}}`, b.FormatJSONIETF,
			`"n":[{"a":"2001:DB8::1"},{"a":"2001:DB8::2"},{"a":"2001:DB8::3"},{"a":"2001:DB8::4"},{"a":"2001:DB8::5"}],"r":"2001:db8::4"`,
			`"n":[{"a":"2001:db8::1"},{"a":"2001:db8::2"},{"a":"2001:db8::3"},{"a":"2001:db8::4"},{"a":"2001:db8::5"}],"r":"2001:db8::4"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkValidation(t, unionContext(t, tc.target+tc.ref), tc.format, tc.data, tc.want)
			if err, failure := strings.CutPrefix(tc.want, "error: "); failure {
				checkValidation(t, unionContext(t, tc.ref+tc.target), tc.format, tc.data, "error: "+err)
				return
			}
			// the order of the output is that of the schema
			ctx := unionContext(t, tc.ref+tc.target)
			open, end := `<c xmlns="urn:m" xmlns:m="urn:m" xmlns:p="urn:m">`, `</c>`
			if tc.format == b.FormatJSONIETF {
				open, end = `{"m:c":{`, `}}`
			}
			tree, err := ctx.Parse(tc.format, b.ParseMode{Strict: true}, []byte(open+tc.data+end))
			if err != nil {
				t.Fatalf("reference first: %v %+v", err, diagnosticsOf(err))
			}
			defer tree.Close()
			if err := tree.Validate(b.ValidateMode{}); err != nil {
				t.Errorf("reference first, second validation: %v", err)
			}
		})
	}
}

// A new node can change the value that a reference has in its target.
func TestReferenceAfterNewNode(t *testing.T) {
	ctx := unionContext(t, `leaf t {type string;}
 leaf u {type union {type leafref {path "/m:c/m:t";} type decimal64 {fraction-digits 1;}}}
 leaf r {type leafref {path "../u";}} leaf s {type leafref {path "../r";}}`)
	tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(`<c xmlns="urn:m"><u>2.0</u><r>2.0</r><s>2</s></c>`))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	if got, want := dataWithDefaults(t, tree, b.FormatXML), `<c xmlns="urn:m"><u>2.0</u><r>2.0</r><s>2.0</s></c>`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	value := "2"
	if _, err := tree.NewPath("/m:c/t", &value, b.NewPathOpts{}); err != nil {
		t.Fatal(err)
	}
	err = tree.Validate(b.ValidateMode{MultiError: true})
	if got := fmt.Sprintf("%+v", diagnosticsOf(err)); !strings.Contains(got, `"../r"`) || strings.Contains(got, `"../u"`) {
		t.Errorf("got %v %s, want only the last reference without target", err, got)
	}
}

// A path in a value names an entry by the value of its keys, whatever text it has.
func TestInstanceIdentifierToUnionKey(t *testing.T) {
	const ptr = ` leaf ptr {type instance-identifier;}`
	const number = `list l {key k; leaf k {type ` + changingUnion + `}}` + ptr
	const identity = `list l {key k; leaf k {type union {type leafref {path "/m:absent";} type identityref {base base;}}}}` + ptr
	const leafList = `leaf-list l {type ` + changingUnion + `}` + ptr
	const two = `list l {key "j k"; leaf j {type string;} leaf k {type ` + changingUnion + `}}` + ptr
	for _, tc := range []struct {
		name, nodes string
		format      b.Format
		data        string
		valid       bool
	}{
		{"same text", number, b.FormatXML, "<l><k>+1</k></l><ptr>/m:c/m:l[m:k='+1']</ptr>", true},
		{"canonical text", number, b.FormatXML, "<l><k>+1</k></l><ptr>/m:c/m:l[m:k='1']</ptr>", true},
		{"other text", number, b.FormatXML, "<l><k>1</k></l><ptr>/m:c/m:l[m:k='+1']</ptr>", true},
		{"other number", number, b.FormatXML, "<l><k>1</k></l><ptr>/m:c/m:l[m:k='2']</ptr>", false},
		{"one of many", number, b.FormatXML, "<l><k>+1</k></l><l><k>+2</k></l><l><k>+3</k></l><l><k>+4</k></l><l><k>+5</k></l><ptr>/m:c/m:l[m:k='+4']</ptr>", true},
		{"two keys", two, b.FormatXML, "<l><j>a</j><k>+1</k></l><l><j>b</j><k>+2</k></l><ptr>/m:c/m:l[m:j='b'][m:k='+2']</ptr>", true},
		{"two keys of different entries", two, b.FormatXML, "<l><j>a</j><k>+1</k></l><l><j>b</j><k>+2</k></l><ptr>/m:c/m:l[m:j='a'][m:k='+2']</ptr>", false},
		{"leaf-list", leafList, b.FormatXML, "<l>+1</l><ptr>/m:c/m:l[.='+1']</ptr>", true},
		{"other number in a leaf-list", leafList, b.FormatXML, "<l>+1</l><ptr>/m:c/m:l[.='+2']</ptr>", false},
		{"identity in JSON", identity, b.FormatJSONIETF, `"l":[{"k":"foo"}],"ptr":"/m:c/l[k='foo']"`, true},
		{"identity in JSON, with its module", identity, b.FormatJSONIETF, `"l":[{"k":"foo"}],"ptr":"/m:c/l[k='m:foo']"`, true},
		{"identity in XML", identity, b.FormatXML, "<l><k>p:foo</k></l><ptr>/m:c/m:l[m:k='p:foo']</ptr>", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := unionContext(t, tc.nodes)
			open, end := `<c xmlns="urn:m" xmlns:m="urn:m" xmlns:p="urn:m">`, `</c>`
			if tc.format == b.FormatJSONIETF {
				open, end = `{"m:c":{`, `}}`
			}
			tree, err := ctx.Parse(tc.format, b.ParseMode{Strict: true}, []byte(open+tc.data+end))
			if err != nil {
				if tc.valid || !strings.Contains(fmt.Sprintf("%v %+v", err, diagnosticsOf(err)), "required instance not found") {
					t.Fatalf("%v %+v", err, diagnosticsOf(err))
				}
				return
			}
			defer tree.Close()
			if !tc.valid {
				t.Fatal("accepted")
			}
			if err := tree.Validate(b.ValidateMode{}); err != nil {
				t.Errorf("second validation: %v %+v", err, diagnosticsOf(err))
			}
		})
	}
}

// NewPath and RemovePath find an entry by each text that names it.
func TestPathsOfUnionKeys(t *testing.T) {
	for _, tc := range []struct{ nodes, entry string }{
		{`list l {key k; leaf k {type ` + changingUnion + `}}`, "/m:c/l[k='%s']"},
		{`leaf-list l {type ` + changingUnion + `}`, "/m:c/l[.='%s']"},
	} {
		tree, err := unionContext(t, tc.nodes).Parse(b.FormatXML, b.ParseMode{Strict: true, ParseOnly: true}, []byte(`<c xmlns="urn:m"/>`))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tree.Close)
		for _, text := range []string{"+1", "1", "01", "+2", "2"} {
			if _, err := tree.NewPath(fmt.Sprintf(tc.entry, text), nil, b.NewPathOpts{Update: true}); err != nil {
				t.Fatal(err)
			}
			if err := tree.Validate(b.ValidateMode{}); err != nil {
				t.Fatalf("%s: %v %+v", text, err, diagnosticsOf(err))
			}
		}
		checkSelect(t, tree, "/m:c/m:l", []string{fmt.Sprintf(tc.entry, "1"), fmt.Sprintf(tc.entry, "2")})
		if err := tree.RemovePath(fmt.Sprintf(tc.entry, "+1")); err != nil {
			t.Fatal(err)
		}
		checkSelect(t, tree, "/m:c/m:l", []string{fmt.Sprintf(tc.entry, "2")})
	}
}

// A path names the entry that its text means in the data, not the entry whose text is
// the canonical form of the first type that accepts it.
func TestPathMeansFinalText(t *testing.T) {
	const union = `union {type leafref {path "/m:n";} type string;}`
	for _, tc := range []struct{ name, nodes, entry, data, plus string }{
		{"list", `list l {key k; leaf k {type ` + union + `} leaf v {type string;}}`, "/m:c/%sl[%[1]sk='%[2]s']", "<l><k>+1</k></l><l><k>1</k></l>", "<l><k>+1</k></l>"},
		{"leaf-list", `leaf-list l {type ` + union + `}`, "/m:c/%sl[.='%s']", "<l>+1</l><l>1</l>", "<l>+1</l>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m; leaf n {type uint8;}
 container c {`+tc.nodes+` leaf-list ptr {type instance-identifier;}}}`)
			parse := func(data string) (*b.DataTree, error) {
				tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(`<c xmlns="urn:m" xmlns:m="urn:m">`+data+`</c>`))
				if err == nil {
					t.Cleanup(tree.Close)
				}
				return tree, err
			}
			ptr := func(text string) string { return "<ptr>" + fmt.Sprintf(tc.entry, "m:", text) + "</ptr>" }
			for _, text := range []string{"+1", "1"} {
				tree, err := parse(tc.data + ptr(text))
				if err != nil {
					t.Fatal(err)
				}
				want := []string{fmt.Sprintf(tc.entry, "", text)}
				checkSelect(t, tree, "deref(/m:c/m:ptr)", want)
				for _, format := range []b.Format{b.FormatXML, b.FormatJSONIETF, b.FormatLYB} {
					data, err := tree.Serialize(format, b.SerializeFlags{Siblings: true})
					if err != nil {
						t.Fatal(err)
					}
					again, err := ctx.Parse(format, b.ParseMode{Strict: true}, data)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(again.Close)
					checkSelect(t, again, "deref(/m:c/m:ptr)", want)
				}
			}
			if _, err := parse(tc.plus + ptr("1")); err == nil {
				t.Error("a path to an entry that does not exist is accepted")
			}
			tree, err := parse(tc.plus)
			if err != nil {
				t.Fatal(err)
			}
			for _, text := range []string{"1", "+2"} {
				if _, err := tree.NewPath(fmt.Sprintf(tc.entry, "", text), nil, b.NewPathOpts{}); err != nil {
					t.Fatal(err)
				}
			}
			if err := tree.Validate(b.ValidateMode{}); err != nil {
				t.Fatal(err)
			}
			if err := tree.RemovePath(fmt.Sprintf(tc.entry, "", "+1")); err != nil {
				t.Fatal(err)
			}
			checkSelect(t, tree, "/m:c/m:l", []string{fmt.Sprintf(tc.entry, "", "+2"), fmt.Sprintf(tc.entry, "", "1")})
		})
	}
}

// The order of a list that the system sorts is that of the final values. The engine
// sorts by type first, with the first type of the union at the end.
func TestOrderOfFinalTypes(t *testing.T) {
	const list, leafList = `list l {key k; leaf k {type ` + changingUnion + `}}`, `leaf-list l {type ` + changingUnion + `}`
	for _, tc := range []struct{ name, nodes, data, want string }{
		{"list", list, "<l><k>+10</k></l><l><k>+2</k></l><l><k>+1</k></l>", "<l><k>1</k></l><l><k>2</k></l><l><k>10</k></l>"},
		{"leaf-list", leafList, "<l>+10</l><l>+2</l><l>+1</l>", "<l>1</l><l>2</l><l>10</l>"},
		{"two keys", `list l {key "n k"; leaf n {type uint8;} leaf k {type ` + changingUnion + `}}`,
			"<l><n>1</n><k>+10</k></l><l><n>1</n><k>+2</k></l>", "<l><n>1</n><k>2</k></l><l><n>1</n><k>10</k></l>"},
		{"some change", `leaf t {type string;} leaf-list l {type union {type leafref {path "../t";} type uint8;}}`, "<t>+3</t><l>+10</l><l>+3</l><l>+2</l>", "<t>+3</t><l>2</l><l>10</l><l>+3</l>"},
		{"sorted by the user", `leaf-list l {ordered-by user; type ` + changingUnion + `}`, "<l>+10</l><l>+2</l>", "<l>10</l><l>2</l>"},
	} {
		t.Run(tc.name, func(t *testing.T) { checkValidation(t, unionContext(t, tc.nodes), b.FormatXML, tc.data, tc.want) })
	}
	t.Run("top level", func(t *testing.T) {
		ctx := constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m; leaf absent {type string;}`+leafList+`}`)
		tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(`<l xmlns="urn:m">+10</l><l xmlns="urn:m">+2</l>`))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tree.Close)
		if got, want := dataWithDefaults(t, tree, b.FormatXML), `<l xmlns="urn:m">2</l><l xmlns="urn:m">10</l>`; got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	})
}

// Two entries that have the same value only as another type than the first one that
// accepts their text are duplicates.
func TestDuplicatesOfFinalTypes(t *testing.T) {
	const list, leafList = `list l {key k; leaf k {type ` + changingUnion + `}}`, `leaf-list l {type ` + changingUnion + `}`
	const more = "<l>+2</l><l>+3</l><l>+4</l><l>+5</l>"
	for _, tc := range []struct{ name, nodes, data, want string }{
		{"list", list, "<l><k>+1</k></l><l><k>1</k></l>", "error: Duplicate instance"},
		{"leaf-list", leafList, "<l>+1</l><l>1</l>", "error: Duplicate instance"},
		{"many", leafList, more + "<l>+1</l><l>1</l>", "error: Duplicate instance"},
		{"many, different", leafList, more + "<l>+1</l>", "<l>1</l><l>2</l><l>3</l><l>4</l><l>5</l>"},
		{"reference", leafList + `leaf-list r {type leafref {path "../l";}}`, "<l>+1</l><r>+1</r><r>1</r>", "error: Duplicate instance"},
		{"defaults", `leaf-list l {type ` + changingUnion + ` default "+1"; default "1";}`, "", "error: Duplicate instance"},
		{"with a condition", list + `leaf x {type string; default x; when "count(../l) = 2";}`, "<l><k>+1</k></l><l><k>1</k></l>", "error: Duplicate instance"},
		{"equal as another type only", `leaf n {type uint8;} leaf-list l {type union {type leafref {path "../n";} type string;}}`, "<l>+1</l><l>1</l>", "<l>+1</l><l>1</l>"},
		{"state data", `leaf-list l {config false; type ` + changingUnion + `}`, "<l>+1</l><l>1</l>", "<l>1</l><l>1</l>"},
	} {
		t.Run(tc.name, func(t *testing.T) { checkValidation(t, unionContext(t, tc.nodes), b.FormatXML, tc.data, tc.want) })
	}
	t.Run("with other errors", func(t *testing.T) {
		tree, err := unionContext(t, leafList).Parse(b.FormatXML, b.ParseMode{Strict: true, ParseOnly: true}, []byte(`<c xmlns="urn:m"><l>+10</l><l>10</l><l>+2</l></c>`))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tree.Close)
		if err := tree.Validate(b.ValidateMode{MultiError: true}); err == nil {
			t.Error("accepted")
		}
	})
	t.Run("top level", func(t *testing.T) {
		ctx := constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m; leaf absent {type string;}`+leafList+`}`)
		tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(`<l xmlns="urn:m">+1</l><l xmlns="urn:m">1</l>`))
		if err == nil {
			tree.Close()
			t.Error("accepted")
		}
	})
}

// The place of an entry in a sorted list depends on its type. An entry has to be
// found there after its type has changed.
func TestSortedListAfterTypeChange(t *testing.T) {
	for _, nodes := range []string{`list l {key k; leaf k {type ` + changingUnion + `}}`, `leaf-list l {type ` + changingUnion + `}`} {
		ctx := unionContext(t, nodes)
		tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true, ParseOnly: true}, []byte(`<c xmlns="urn:m"/>`))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tree.Close)
		entry, value := "/m:c/l[k='%d']", (*string)(nil)
		if strings.HasPrefix(nodes, "leaf-list") {
			entry = "/m:c/l[.='%d']"
		}
		add := func(numbers ...int) {
			for _, i := range numbers {
				if _, err := tree.NewPath(fmt.Sprintf(entry, i), value, b.NewPathOpts{}); err != nil {
					t.Fatal(err)
				}
			}
		}
		// as strings 100 comes before 20 and 3
		add(3, 100, 20, 7, 50)
		if err := tree.Validate(b.ValidateMode{}); err != nil {
			t.Fatal(err)
		}
		for _, i := range []int{100, 3, 50} {
			if err := tree.RemovePath(fmt.Sprintf(entry, i)); err != nil {
				t.Fatal(err)
			}
		}
		add(1, 60, 200, 9)
		if err := tree.Validate(b.ValidateMode{}); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, path := range selectPaths(t, tree, "/m:c/m:l") {
			got = append(got, strings.Split(path, "'")[1])
		}
		if want := []string{"1", "7", "9", "20", "60", "200"}; !slices.Equal(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

// The default case is in use as soon as validation removes the last given node of
// another one, also if that case has defaults or the node is in a container.
func TestDefaultCaseAfterRemovedNode(t *testing.T) {
	const nodes = `leaf mode {type string;}
 choice ch {
  default a;
  case a {leaf x {type string; default x;} container p {leaf y {type string; default y; when "../../mode = 'off'";} leaf z {type string; default z; when "../../mode = 'on'";}}}
  case b {leaf other {type string; when "../mode = 'on'";} leaf more {type string; default m;}}
  case c {container q {leaf other {type string; when "../../mode = 'on'";} leaf more {type string; default m;}}}
  case h {leaf other2 {type string; when "../mode = 'on'";} choice in2 {default k; case k {leaf k {type string; default k;}}}}
  case d {choice in {default e; case e {leaf e {type string; default e;}} case f {leaf f {type string; when "../mode = 'on'";} leaf g {type string; default g;}}}}
 }`
	const off = "<mode>off</mode><x>x</x><p><y>y</y></p>"
	for _, tc := range []struct{ name, nodes, data, on, want string }{
		{"leaf", "", "<other>b</other>", "<other>b</other><more>m</more>", off},
		{"constraint", `must "other or x";`, "<other>b</other>", "<other>b</other><more>m</more>", off},
		{"container", "", "<q><other>b</other></q>", "<q><other>b</other><more>m</more></q>", off},
		{"nested choice", "", "<f>f</f>", "<f>f</f><g>g</g>", off},
		{"default of a nested choice", "", "<other2>b</other2>", "<other2>b</other2><k>k</k>", off},
		{"another given node", "", "<other>b</other><more>b</more>", "<other>b</other><more>b</more>", "<mode>off</mode><more>b</more>"},
		{"kept because of the default case", `leaf w {type string; when "../mode = 'on' or ../x";} leaf v {type string; when "../w";}`, "<other>b</other><w>w</w><v>v</v>",
			"<other>b</other><more>m</more><w>w</w><v>v</v>", off + "<w>w</w><v>v</v>"},
		{"condition on the default case", `leaf w {type string; when "not(../x)";}`, "<other>b</other><w>w</w>", "<other>b</other><more>m</more><w>w</w>", off},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := unionContext(t, nodes+tc.nodes)
			tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(`<c xmlns="urn:m"><mode>on</mode>`+tc.data+`</c>`))
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Close()
			if got, want := dataWithDefaults(t, tree, b.FormatXML), `<c xmlns="urn:m"><mode>on</mode>`+tc.on+`</c>`; got != want {
				t.Errorf("got %s, want %s", got, want)
			}
			if _, err := tree.SetValue("/m:c/mode", "off"); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := tree.Validate(b.ValidateMode{}); err != nil {
					t.Fatalf("%v %+v", err, diagnosticsOf(err))
				}
				if got, want := dataWithDefaults(t, tree, b.FormatXML), `<c xmlns="urn:m">`+tc.want+`</c>`; got != want {
					t.Errorf("got %s, want %s", got, want)
				}
			}
		})
	}
}

// A case has its defaults also if its only given node is in a choice inside it.
func TestDefaultsAroundNestedChoice(t *testing.T) {
	ctx := unionContext(t, `choice ch {case a {choice in {default b; case b {leaf b {type string;}} case c {leaf c {type string;}}} leaf x {type string; default x;}}}`)
	checkValidation(t, ctx, b.FormatXML, "<b>b</b>", "<b>b</b><x>x</x>")
	checkValidation(t, ctx, b.FormatXML, "<c>c</c>", "<c>c</c><x>x</x>")
}

// A new node whose condition becomes false because the default case is added is an
// error. Only a node that was valid before can be removed.
func TestNewNodeWithoutDefaultCase(t *testing.T) {
	ctx := unionContext(t, `leaf mode {type string;}
 choice ch {default a; case a {leaf x {type string; default x;}} case b {leaf other {type string; when "../mode = 'on'";}}}
 leaf w {type string; when "not(../x)";}`)
	tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(`<c xmlns="urn:m"><mode>on</mode><other>b</other></c>`))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	value := "w"
	if _, err := tree.NewPath("/m:c/w", &value, b.NewPathOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := tree.SetValue("/m:c/mode", "off"); err != nil {
		t.Fatal(err)
	}
	if err := tree.Validate(b.ValidateMode{}); err == nil || !strings.Contains(fmt.Sprintf("%v %+v", err, diagnosticsOf(err)), "not satisfied") {
		t.Errorf("got %v as %s", err, dataWithDefaults(t, tree, b.FormatXML))
	}
}

// The condition of state data in a choice or "uses" sees state data, although it is
// evaluated for the container around it, which is configuration.
func TestConditionOfStateChoice(t *testing.T) {
	ctx := unionContext(t, `leaf mode {type string; config false;}
 choice ch {config false; when "mode = 'on'"; default a; case a {leaf x {type string; default x;}}}
 choice config {when "not(mode)"; default a; case a {leaf y {type string; default y;}}}
 grouping g {leaf z {type string; default z;}}
 uses g {when "mode = 'on'"; refine z {config false;}}`)
	checkValidation(t, ctx, b.FormatXML, "<mode>on</mode>", "<mode>on</mode><x>x</x><y>y</y><z>z</z>")
	checkValidation(t, ctx, b.FormatXML, "<mode>off</mode>", "<mode>off</mode><y>y</y>")
}

// One node without a value stands for all instances of a node in its own condition,
// also if AddDefaults evaluates it.
func TestAddDefaultsConditionOnItself(t *testing.T) {
	ctx := unionContext(t, `leaf mode {type string;}
 leaf-list l {type string; ordered-by user; default a; default b; when "count(../l) = 1 and ../mode";}
 leaf x {type string; default x; when "string(.) = ''";}`)
	tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true, ParseOnly: true}, []byte(`<c xmlns="urn:m"><mode>on</mode></c>`))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	for range 2 {
		if err := tree.AddDefaults(b.ImplicitOpts{}); err != nil {
			t.Fatal(err)
		}
		if got, want := dataWithDefaults(t, tree, b.FormatXML), `<c xmlns="urn:m"><mode>on</mode><l>a</l><l>b</l><x>x</x></c>`; got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	if err := tree.Validate(b.ValidateMode{}); err != nil {
		t.Error(err)
	}
}

// LYB data names the type of a union value. Validation starts with this one, and then
// tries the types whose target can exist now, but not those that have rejected the text.
func TestTypesAfterLYB(t *testing.T) {
	ctx := unionContext(t, `leaf t0 {type string;} leaf t1 {type string;}
 leaf u {type union {type enumeration {enum "2";} type leafref {path "../t0";} type leafref {path "../t1";} type uint8;}}
 leaf r {type union {type leafref {path "../u";} type string;}}`)
	throughLYB := func(tree *b.DataTree) *b.DataTree {
		t.Helper()
		t.Cleanup(tree.Close)
		data, err := tree.Serialize(b.FormatLYB, b.SerializeFlags{Siblings: true})
		if err != nil {
			t.Fatal(err)
		}
		again, err := ctx.Parse(b.FormatLYB, b.ParseMode{Strict: true, ParseOnly: true}, data)
		if err != nil {
			t.Fatal(err)
		}
		return again
	}
	tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(`<c xmlns="urn:m"><t1>+2</t1><u>+2</u><r>+2</r></c>`))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { tree.Close() }()
	check := func(want string) {
		t.Helper()
		tree = throughLYB(tree)
		for range 2 {
			if got := dataWithDefaults(t, tree, b.FormatXML); got != `<c xmlns="urn:m">`+want+`</c>` {
				t.Errorf("got %s, want %s", got, want)
			}
			if err := tree.Validate(b.ValidateMode{}); err != nil {
				t.Fatal(err)
			}
		}
	}
	check("<t1>+2</t1><u>+2</u><r>+2</r>")
	value := "+2"
	if _, err := tree.NewPath("/m:c/t0", &value, b.NewPathOpts{}); err != nil {
		t.Fatal(err)
	}
	if err := tree.RemovePath("/m:c/t1"); err != nil {
		t.Fatal(err)
	}
	check("<t0>+2</t0><u>+2</u><r>+2</r>")
	if err := tree.RemovePath("/m:c/t0"); err != nil {
		t.Fatal(err)
	}
	if err := tree.Validate(b.ValidateMode{}); err != nil {
		t.Fatal(err)
	}
	check("<u>2</u><r>2</r>")
}

// LYB data names the type of a union value. The next validation has to start with
// the type that the value has, and printing must not change it.
func TestLYBNamesFinalType(t *testing.T) {
	ctx := unionContext(t, `leaf u {type `+changingUnion+`} leaf-list l {type `+changingUnion+`}`)
	tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(`<c xmlns="urn:m"><u>+1</u><l>+1</l><l>+2</l></c>`))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	lyb, err := tree.Serialize(b.FormatLYB, b.SerializeFlags{Siblings: true})
	if err != nil {
		t.Fatal(err)
	}
	checkSelect(t, tree, "/m:c/m:u[string(.) = '1']", []string{"/m:c/u"})
	again, err := ctx.Parse(b.FormatLYB, b.ParseMode{Strict: true, ParseOnly: true}, lyb)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if got, want := dataWithDefaults(t, again, b.FormatXML), `<c xmlns="urn:m"><u>1</u><l>1</l><l>2</l></c>`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}
