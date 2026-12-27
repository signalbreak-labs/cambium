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

// parseContainer parses the content of container c.
func parseContainer(t *testing.T, ctx *b.Context, data string) *b.DataTree {
	t.Helper()
	tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(`<c xmlns="urn:m" xmlns:m="urn:m" xmlns:p="urn:m">`+data+`</c>`))
	if err != nil {
		t.Fatalf("%s: %v %+v", data, err, diagnosticsOf(err))
	}
	t.Cleanup(tree.Close)
	return tree
}

// A path names only the entry whose keys have the type and value that its text means
// there. Two entries can have the same text, and the text of one key says nothing about
// the type of another one.
func TestPathNamesOneEntry(t *testing.T) {
	const ptr = ` leaf ptr {type instance-identifier;}`
	const text = `list l {key k; leaf k {type union {type leafref {path "../../t";} type uint8;}} leaf v {type string;}} leaf t {type string;}` + ptr
	const several = `leaf n {type uint8;} list l {key "id k"; leaf id {type identityref {base base;}} leaf k {type union {type leafref {path "../../n";} type string;}} leaf v {type string;}}` + ptr
	const identity = `leaf i {type identityref {base base;}} list l {key k; leaf k {type union {type leafref {path "../../i";} type string;}} leaf v {type string;}}` + ptr
	for _, tc := range []struct {
		name, nodes, data string
		found             map[string]string // the value v of the entry that a predicate names
	}{
		{"string and number", text, "<l><k>1</k><v>string</v></l><l><k>+1</k><v>number</v></l><t>1</t>",
			map[string]string{"[m:k='1']": "string", "[m:k='+1']": "number", "[m:k='01']": "number", "[m:k='2']": ""}},
		{"only the string", text, "<l><k>1</k><v>string</v></l><t>1</t>", map[string]string{"[m:k='1']": "string", "[m:k='+1']": ""}},
		{"only the number", text, "<l><k>+1</k><v>number</v></l><t>1</t>", map[string]string{"[m:k='1']": "", "[m:k='+1']": "number"}},
		{"after an identity", several, "<l><id>foo</id><k>+1</k><v>plus</v></l>",
			map[string]string{"[m:id='m:foo'][m:k='+1']": "plus", "[m:id='p:foo'][m:k='+1']": "plus", "[m:id='m:foo'][m:k='1']": ""}},
		{"strings with a prefix", identity, "<l><k>p:foo</k><v>p</v></l><l><k>m:foo</k><v>m</v></l>",
			map[string]string{"[m:k='p:foo']": "p", "[m:k='m:foo']": "m", "[m:k='foo']": ""}},
		{"one string with a prefix", identity, "<l><k>p:foo</k><v>p</v></l>", map[string]string{"[m:k='p:foo']": "p", "[m:k='m:foo']": ""}},
		{"identity", identity, "<l><k>p:foo</k><v>p</v></l><i>foo</i>", map[string]string{"[m:k='p:foo']": "p", "[m:k='m:foo']": "p"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := unionContext(t, tc.nodes)
			for predicate, want := range tc.found {
				data := tc.data + "<ptr>/m:c/m:l" + predicate + "</ptr>"
				if want == "" {
					checkValidation(t, ctx, b.FormatXML, data, "error: required instance not found")
				} else {
					tree := parseContainer(t, ctx, data)
					for range 2 {
						checkSelect(t, tree, "deref(/m:c/ptr)[v = '"+want+"']/v", selectPaths(t, tree, "/m:c/l/v[. = '"+want+"']"))
						if err := tree.Validate(b.ValidateMode{}); err != nil {
							t.Fatalf("%s: %v %+v", predicate, err, diagnosticsOf(err))
						}
					}
				}
				if strings.Contains(predicate, "p:") {
					continue // not a prefix of the document here
				}
				tree := parseContainer(t, ctx, tc.data)
				path := "/m:c/l" + strings.ReplaceAll(predicate, "[m:", "[")
				err := tree.RemovePath(path)
				if left := len(selectPaths(t, tree, "/m:c/l/v[. = '"+want+"']")); (err == nil) != (want != "") || left != 0 {
					t.Errorf("RemovePath(%s): %v, %d entries left, want %q removed", path, err, left, want)
				}
				count := len(selectPaths(t, tree, "/m:c/l"))
				value := "new"
				if _, err := tree.NewPath(path+"/v", &value, b.NewPathOpts{}); err != nil {
					t.Fatal(err)
				}
				if err := tree.Validate(b.ValidateMode{}); err != nil {
					t.Errorf("NewPath(%s): %v %+v", path, err, diagnosticsOf(err))
				}
				if got := len(selectPaths(t, tree, "/m:c/l")); got != count+1 {
					t.Errorf("NewPath(%s): %d entries, want %d", path, got, count+1)
				}
			}
		})
	}
}

// The text of a path follows that of the key that it names, so the data can be read
// again. JSON shows if a value is a number.
func TestTextOfPath(t *testing.T) {
	const nodes = `leaf t {type string;} list l {key k; leaf k {type union {type leafref {path "../../t";} type uint8; type string;}}} leaf-list ptr {type instance-identifier;}`
	ctx := unionContext(t, nodes)
	path := func(text string) string { return "<ptr>/m:c/m:l[m:k='" + text + "']</ptr>" }
	for _, tc := range []struct{ name, data, want, json string }{
		{"number", "<l><k>+1</k></l>" + path("+1"), "<l><k>1</k></l>" + path("1"), `"l":[{"k":1}],"ptr":["/m:c/l[k='1']"]`},
		{"text of the target", "<t>+1</t><l><k>+1</k></l>" + path("+1"), "<t>+1</t><l><k>+1</k></l>" + path("+1"), `"t":"+1","l":[{"k":"+1"}],"ptr":["/m:c/l[k='+1']"]`},
		{"string", "<l><k>a</k></l>" + path("a"), "<l><k>a</k></l>" + path("a"), `"l":[{"k":"a"}],"ptr":["/m:c/l[k='a']"]`},
		{"two paths to one entry", "<l><k>+1</k></l>" + path("+1") + path("01"), "error: Duplicate instance", ""},
		{"two paths to a number next to a string", "<t>1</t><l><k>1</k></l><l><k>+1</k></l>" + path("001") + path("01"), "error: Duplicate instance", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if strings.HasPrefix(tc.want, "error: ") {
				checkValidation(t, ctx, b.FormatXML, tc.data, tc.want)
				return
			}
			tree := parseContainer(t, ctx, tc.data)
			if got, want := dataWithDefaults(t, tree, b.FormatJSONIETF), `{"m:c":{`+tc.json+`}}`; got != want {
				t.Errorf("got %s, want %s", got, want)
			}
			out := dataWithDefaults(t, tree, b.FormatXML)
			if got := strings.ReplaceAll(out, ` xmlns:m="urn:m"`, ""); got != `<c xmlns="urn:m">`+tc.want+`</c>` {
				t.Errorf("got %s, want %s", got, tc.want)
			}
			for format, data := range map[b.Format]string{b.FormatXML: out, b.FormatJSONIETF: dataWithDefaults(t, tree, b.FormatJSONIETF)} {
				again, err := ctx.Parse(format, b.ParseMode{Strict: true}, []byte(data))
				if err != nil {
					t.Fatalf("%s: %v %+v", data, err, diagnosticsOf(err))
				}
				t.Cleanup(again.Close)
				checkSelect(t, again, "deref(/m:c/ptr)", selectPaths(t, tree, "/m:c/l"))
			}
		})
	}
}

// If the canonical text of a number means a string, JSON data still tells them apart.
func TestTextOfPathNextToString(t *testing.T) {
	ctx := unionContext(t, `leaf t {type string;} list l {key k; leaf k {type union {type leafref {path "../../t";} type uint8;}}} leaf ptr {type instance-identifier;}`)
	tree := parseContainer(t, ctx, "<t>1</t><l><k>1</k></l><l><k>+1</k></l><ptr>/m:c/m:l[m:k='01']</ptr>")
	want := `{"m:c":{"t":"1","l":[{"k":1},{"k":"1"}],"ptr":"/m:c/l[k='+1']"}}`
	if got := dataWithDefaults(t, tree, b.FormatJSONIETF); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// What refers to a path, or reads it, uses the text that it has after validation.
func TestReferenceToPath(t *testing.T) {
	path := func(name, text string) string { return "<" + name + ">/m:c/m:l[m:k='" + text + "']</" + name + ">" }
	const list = "<l><k>1</k></l>"
	for _, tc := range []struct{ name, nodes, data, want string }{
		{"leafref", `leaf p {type instance-identifier;} leaf r {type leafref {path "../p";}}`, path("p", "+1") + path("r", "+1"), path("p", "1") + path("r", "1")},
		{"leafref with other text", `leaf p {type instance-identifier;} leaf r {type leafref {path "../p";}}`, path("p", "+1") + path("r", "01"), path("p", "1") + path("r", "1")},
		{"leafref before", `leaf r {type leafref {path "../p";}} leaf p {type instance-identifier;}`, path("r", "+1") + path("p", "+1"), path("r", "1") + path("p", "1")},
		{"optional leafref", `leaf p {type instance-identifier;} leaf r {type leafref {path "../p"; require-instance false;}}`, path("p", "+1") + path("r", "01"), path("p", "1") + path("r", "1")},
		{"leafref to a key", `list q {key i; leaf i {type instance-identifier;}} leaf r {type leafref {path "../q/i";}}`, "<q>" + path("i", "+1") + "</q>" + path("r", "+1"), "<q>" + path("i", "1") + "</q>" + path("r", "1")},
		{"leafref in a union", `leaf p {type instance-identifier;} leaf r {type union {type leafref {path "../p";} type string;}}`, path("p", "+1") + path("r", "+1"), path("p", "1") + path("r", "1")},
		{"path in a union", `leaf-list p {type union {type instance-identifier; type string;}}`, path("p", "+1") + path("p", "01"), "error: Duplicate instance"},
		{"path without target in a union", `leaf-list p {ordered-by user; type union {type instance-identifier; type string;}}`, path("p", "+2") + path("p", "02"), path("p", "+2") + path("p", "02")},
		{"optional path", `leaf p {type instance-identifier {require-instance false;}} leaf r {type leafref {path "../p";}}`, path("p", "+1") + path("r", "+1"), path("p", "+1") + path("r", "+1")},
		{"condition", `leaf p {type instance-identifier;} leaf r {type instance-identifier;} leaf x {type string; default x; when "../p = ../r";}`, path("p", "+1") + path("r", "01"), path("p", "1") + path("r", "1") + "<x>x</x>"},
		{"duplicate keys", `list q {key i; leaf i {type instance-identifier;}}`, "<q>" + path("i", "+1") + "</q><q>" + path("i", "01") + "</q>", "error: Duplicate instance"},
		{"path in a path", `list q {key i; leaf i {type instance-identifier;}} leaf r {type instance-identifier;}`, "<q>" + path("i", "+1") + `</q><r>/m:c/m:q[m:i="/m:c/m:l[m:k='01']"]</r>`,
			"<q>" + path("i", "1") + `</q><r>/m:c/m:q[m:i="/m:c/m:l[m:k='1']"]</r>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := unionContext(t, "list l {key k; leaf k {type "+changingUnion+"}} "+tc.nodes)
			if strings.HasPrefix(tc.want, "error: ") {
				checkValidation(t, ctx, b.FormatXML, "<l><k>+1</k></l>"+tc.data, tc.want)
				return
			}
			tree := parseContainer(t, ctx, "<l><k>+1</k></l>"+tc.data)
			for _, when := range []string{"first", "second"} {
				got := strings.ReplaceAll(dataWithDefaults(t, tree, b.FormatXML), ` xmlns:m="urn:m"`, "")
				if want := `<c xmlns="urn:m">` + list + tc.want + `</c>`; got != want {
					t.Errorf("%s validation: got %s, want %s", when, got, want)
				}
				if err := tree.Validate(b.ValidateMode{}); err != nil {
					t.Fatalf("after the %s validation: %v %+v", when, err, diagnosticsOf(err))
				}
			}
			for _, format := range []b.Format{b.FormatXML, b.FormatJSONIETF, b.FormatLYB} {
				data, err := tree.Serialize(format, b.SerializeFlags{Siblings: true})
				if err != nil {
					t.Fatal(err)
				}
				again, err := ctx.Parse(format, b.ParseMode{Strict: true}, data)
				if err != nil {
					t.Fatalf("%s: %v %+v", data, err, diagnosticsOf(err))
				}
				t.Cleanup(again.Close)
				if got, want := dataWithDefaults(t, again, b.FormatXML), dataWithDefaults(t, tree, b.FormatXML); got != want {
					t.Errorf("read again: got %s, want %s", got, want)
				}
			}
		})
	}
}

// A reference that does not need a target takes the type of its target if there is one.
func TestOptionalReferenceToUnion(t *testing.T) {
	ctx := unionContext(t, `leaf u {type `+changingUnion+`} leaf r {type leafref {path "../u"; require-instance false;}}
 leaf x {type string; default x; when "string(../r) = '1' and deref(../r)";}`)
	checkValidation(t, ctx, b.FormatXML, "<u>+1</u><r>+1</r>", "<u>1</u><r>1</r><x>x</x>")
	checkValidation(t, ctx, b.FormatXML, "<u>+1</u><r>01</r>", "<u>1</u><r>1</r><x>x</x>")
	checkSelect(t, parseContainer(t, ctx, "<u>+1</u><r>+1</r>"), "deref(/m:c/r)", []string{"/m:c/u"})
	checkSelect(t, parseContainer(t, ctx, "<u>+2</u><r>+1</r>"), "deref(/m:c/r)", nil)
	checkSelect(t, parseContainer(t, ctx, "<r>+1</r>"), "deref(/m:c/r)", nil)
}

// The value of a reference that needs no instance is a path here, not a union. Without a
// target, it was read like a union.
func TestOptionalReferenceToPath(t *testing.T) {
	for _, typ := range []string{
		`leafref {path "../t"; require-instance false;}`,
		`union {type leafref {path "../t"; require-instance false;} type boolean;}`,
	} {
		ctx := unionContext(t, `leaf z {type string;} leaf t {type instance-identifier;} leaf r {type `+typ+` default "/m:c/m:z";}`)
		for _, tc := range []struct{ doc, want string }{
			{`<z>z</z><r xmlns:m="urn:m">/m:c/m:z</r>`, `<z>z</z><r xmlns:m="urn:m">/m:c/m:z</r>`},
			{`<z>z</z>`, `<z>z</z><r xmlns:m="urn:m">/m:c/m:z</r>`},
			{`<z>z</z><t xmlns:m="urn:m">/m:c/m:z</t><r xmlns:m="urn:m">/m:c/m:z</r>`, `<z>z</z><t xmlns:m="urn:m">/m:c/m:z</t><r xmlns:m="urn:m">/m:c/m:z</r>`},
		} {
			checkValidation(t, ctx, b.FormatXML, tc.doc, tc.want)
		}
	}
}

// The identity of a value can be in a union that another union refers to.
func TestDerivedFromReferenceToUnion(t *testing.T) {
	ctx := unionContext(t, `leaf u {type union {type leafref {path "/m:absent";} type identityref {base base;}}}
 leaf r {type union {type leafref {path "../u";} type string;}}
 leaf s {type leafref {path "../r";}}
 leaf a {type string; default a; when "derived-from(../u, 'm:base')";}
 leaf d {type string; default d; when "derived-from(../r, 'm:base')";}
 leaf e {type string; default e; when "derived-from-or-self(../s, 'm:foo')";}
 leaf f {type string; default f; when "derived-from(../s, 'm:foo')";}`)
	checkValidation(t, ctx, b.FormatXML, "<u>p:foo</u><r>m:foo</r><s>foo</s>", "<u>foo</u><r>foo</r><s>foo</s><a>a</a><d>d</d><e>e</e>")
	checkValidation(t, ctx, b.FormatXML, "<r>bar</r><s>bar</s>", "<r>bar</r><s>bar</s>")
}

// A condition on a position sees the order that the data has after validation.
func TestConditionOnFinalOrder(t *testing.T) {
	ctx := unionContext(t, `list l {key k; leaf k {type `+changingUnion+`}}
 leaf ok {type string; when "string(../l[1]/k) = '2'"; default yes;}`)
	const want = "<l><k>2</k></l><l><k>10</k></l>"
	checkValidation(t, ctx, b.FormatXML, "<l><k>+10</k></l><l><k>+2</k></l>", want+"<ok>yes</ok>")
	checkValidation(t, ctx, b.FormatXML, "<l><k>+10</k></l><l><k>+2</k></l><ok>given</ok>", want+"<ok>given</ok>")
	checkValidation(t, ctx, b.FormatXML, "<l><k>+10</k></l><l><k>+1</k></l><ok>given</ok>", "error: not satisfied")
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
