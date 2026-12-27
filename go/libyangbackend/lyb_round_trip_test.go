// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend_test

import (
	"bytes"
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cambium "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

func TestSerializeLYBRoundTrip(t *testing.T) {
	conf := findConformance(t)
	moduleDir := filepath.Join(conf, "fixtures", "ordered-user", "module")
	inputJSON, err := os.ReadFile(filepath.Join(conf, "golden", "ordered-user", "output.json"))
	if err != nil {
		t.Fatal(err)
	}

	ctx, err := cambium.NewContext()
	if err != nil {
		t.Fatalf("NewContext: %v", err)
	}
	defer ctx.Close()
	if err := ctx.SetSearchPath(moduleDir); err != nil {
		t.Fatalf("SetSearchPath: %v", err)
	}
	if err := ctx.LoadModule("ordered-user-demo"); err != nil {
		t.Fatalf("LoadModule: %v", err)
	}

	tree, err := ctx.Parse(cambium.FormatJSON, cambium.ParseModeDataOnly, inputJSON)
	if err != nil {
		t.Fatalf("Parse JSON: %v", err)
	}
	defer tree.Close()

	lyb, err := tree.Serialize(cambium.FormatLYB, cambium.DefaultSerializeFlags())
	if err != nil {
		t.Fatalf("Serialize LYB: %v", err)
	}
	if len(lyb) == 0 {
		t.Fatal("Serialize LYB returned empty output")
	}

	round, err := ctx.Parse(cambium.FormatLYB, cambium.ParseModeDataOnly, lyb)
	if err != nil {
		t.Fatalf("Parse LYB: %v", err)
	}
	defer round.Close()

	roundJSON, err := round.Serialize(cambium.FormatJSON, cambium.DefaultSerializeFlags())
	if err != nil {
		t.Fatalf("Serialize JSON: %v", err)
	}
	if !bytes.Equal(bytes.TrimSpace(roundJSON), bytes.TrimSpace(inputJSON)) {
		t.Fatalf("JSON round trip mismatch\nwant:\n%s\n\ngot:\n%s", inputJSON, roundJSON)
	}

	expectedXML, err := os.ReadFile(filepath.Join(conf, "golden", "ordered-user", "output.xml"))
	if err != nil {
		t.Fatal(err)
	}
	roundXML, err := round.Serialize(cambium.FormatXML, cambium.DefaultSerializeFlags())
	if err != nil {
		t.Fatalf("Serialize XML: %v", err)
	}
	if !bytes.Equal(bytes.TrimSpace(roundXML), bytes.TrimSpace(expectedXML)) {
		t.Fatalf("XML round trip mismatch\nwant:\n%s\n\ngot:\n%s", expectedXML, roundXML)
	}
}

// Compact LYB only leaves out what validation adds again.
func TestCompactLYBKeepsGivenData(t *testing.T) {
	const withDefaults = `module ietf-netconf-with-defaults {namespace "urn:ietf:params:xml:ns:yang:ietf-netconf-with-defaults"; prefix ncwd; import ietf-yang-metadata {prefix md;} revision 2011-06-01; md:annotation default {type boolean;}}`
	ctx := constraintContext(t, "ietf-netconf-with-defaults", withDefaults, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m;
 import ietf-yang-metadata {prefix md;}
 md:annotation note {type string;}
 identity base; identity red {base base;}
 container c {leaf x {type string; default X;} leaf-list n {type uint8; default 2; default 1;} container in {leaf y {type string; default Y;}}}
 anydata a;
 container p {
  presence "given"; leaf-list u {type uint8; ordered-by user; default 1;}
  leaf one {type union {type uint8; type string;} default 1;} leaf-list ones {type union {type uint8; type string;} ordered-by user; default 1;}
 }
 container q {
  presence "given"; leaf other {type union {type uint8; type identityref {base base;} type string;}}
  typedef ref {type union {type leafref {path "/m:q/m:other"; require-instance false;} type boolean;}}
  leaf one {type ref; default 1;} leaf-list ones {type ref; ordered-by user; default 1;}
  leaf color {type ref; default m:red;} leaf-list colors {type ref; ordered-by user; default m:red;}
 }
}`)
	const (
		added    = `"x":"X","n":[1,2],"in":{"y":"Y"}`
		explicit = cambium.WithDefaultsExplicit
		all      = cambium.WithDefaultsAll
		tagged   = cambium.WithDefaultsAllTagged
		trim     = cambium.WithDefaultsTrim
	)
	for _, tc := range []struct {
		name, doc string
		parseOnly bool
		defaults  cambium.WithDefaults
		want      string
	}{
		{"added defaults", `{}`, false, explicit, `{"m:c":{` + added + `}}`},
		{"given default", `{"m:c":{"x":"X"}}`, true, explicit, `{"m:c":{"x":"X"}}`},
		{"given default with metadata", `{"m:c":{"x":"X","@x":{"m:note":"n"}}}`, true, explicit, `{"m:c":{"x":"X","@x":{"m:note":"n"}}}`},
		{"container with metadata", `{"m:c":{"@":{"m:note":"n"}}}`, false, explicit, `{"m:c":{"@":{"m:note":"n"},` + added + `}}`},
		{"nested container with metadata", `{"m:c":{"in":{"@":{"m:note":"n"}}}}`, false, explicit, `{"m:c":{"x":"X","n":[1,2],"in":{"@":{"m:note":"n"},"y":"Y"}}}`},
		{"container with metadata, not validated", `{"m:c":{"@":{"m:note":"n"}}}`, true, explicit, `{"m:c":{"@":{"m:note":"n"}}}`},
		{"container inside anydata", `{"m:a":{"m:c":{}}}`, true, explicit, `{"m:a":{"c":{}}}`},
		{"metadata inside anydata", `{"m:a":{"m:c":{"@":{"m:note":"n"}}}}`, true, explicit, `{"m:a":{"c":{"@":{"m:note":"n"}}}}`},
		{"tagged", `{"m:c":{"x":"X"}}`, true, tagged, `{"m:c":{"x":"X"}}`},
		{"tagged after validation", `{"m:c":{"x":"other"}}`, false, tagged, `{"m:c":{"x":"other","n":[1,2],"in":{"y":"Y"}}}`},
		{"one entry with metadata", `{"m:c":{"n":[1,2],"@n":[{"ietf-netconf-with-defaults:default":true},{"ietf-netconf-with-defaults:default":true,"m:note":"n"}]}}`, true, explicit, `{"m:c":{"n":[1,2],"@n":[null,{"m:note":"n"}]}}`},
		{"trimmed container with metadata", `{"m:c":{"@":{"m:note":"n"},"x":"X"},"m:a":{"m:c":{"@":{"m:note":"n"}}}}`, true, trim, `{"m:c":{"@":{"m:note":"n"}},"m:a":{"c":{"@":{"m:note":"n"}}}}`},
		{"trimmed entries", `{"m:c":{"n":[1,3]},"m:p":{"u":[2,1,3,1]}}`, true, trim, `{"m:c":{"n":[3]},"m:p":{"u":[2,3]}}`},
		{"trimmed last entry", `{"m:p":{"u":[2,1]}}`, true, trim, `{"m:p":{"u":[2]}}`},
		{"trimmed union", `{"m:p":{"one":1,"ones":[1,2]}}`, true, trim, `{"m:p":{"ones":[2]}}`},
		{"trimmed union with another member type", `{"m:p":{"one":"1","ones":["1",1]}}`, true, trim, `{"m:p":{"one":"1","ones":["1"]}}`},
		{"trimmed reference to a union", `{"m:q":{"one":1,"ones":[1,2],"color":"red","colors":["red","blue"]}}`, true, trim, `{"m:q":{"ones":[2],"colors":["blue"]}}`},
		{"trimmed reference to another member type", `{"m:q":{"one":"1","ones":[2,"1",3,1]}}`, true, trim, `{"m:q":{"one":"1","ones":[2,"1",3]}}`},
		{"trimmed container in containers", `{"m:c":{"in":{"@":{"m:note":"n"},"y":"Y"}}}`, true, trim, `{"m:c":{"in":{"@":{"m:note":"n"}}}}`},
		{"trimmed first entry with metadata", `{"m:p":{"u":[1,2],"@u":[null,{"m:note":"two"}]}}`, true, trim, `{"m:p":{"u":[2],"@u":[{"m:note":"two"}]}}`},
		{"trimmed entries with metadata", `{"m:p":{"u":[2,1,3,4],"@u":[{"m:note":"two"},null,{"m:note":"three"}]}}`, true, trim, `{"m:p":{"u":[2,3,4],"@u":[{"m:note":"two"},{"m:note":"three"},null]}}`},
		{"trimmed last entry with metadata", `{"m:p":{"u":[2,1],"@u":[{"m:note":"two"}]}}`, true, trim, `{"m:p":{"u":[2],"@u":[{"m:note":"two"}]}}`},
		{"trimmed", `{"m:c":{"x":"X","n":[3]}}`, true, trim, `{"m:c":{"n":[3]}}`},
	} {
		for _, shrink := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, shrink %v", tc.name, shrink), func(t *testing.T) {
				mode := cambium.ParseMode{Strict: true, ParseOnly: tc.parseOnly}
				tree, err := ctx.Parse(cambium.FormatJSONIETF, mode, []byte(tc.doc))
				if err != nil {
					t.Fatalf("%v %+v", err, diagnosticsOf(err))
				}
				defer tree.Close()
				lyb, err := tree.Serialize(cambium.FormatLYB, cambium.SerializeFlags{Siblings: true, Shrink: shrink, WithDefaults: tc.defaults})
				if err != nil {
					t.Fatal(err)
				}
				again, err := ctx.Parse(cambium.FormatLYB, mode, lyb)
				if err != nil {
					t.Fatalf("%v %+v", err, diagnosticsOf(err))
				}
				defer again.Close()
				if got := dataWithDefaults(t, again, cambium.FormatJSONIETF); got != tc.want {
					t.Errorf("got %s, want %s", got, tc.want)
				}
				if tc.defaults == trim {
					trimmed, err := tree.Serialize(cambium.FormatJSONIETF, cambium.SerializeFlags{Siblings: true, Shrink: true, WithDefaults: trim})
					if err != nil || string(trimmed) != tc.want {
						t.Errorf("JSON_IETF: got %s %v, want %s", trimmed, err, tc.want)
					}
				}
				if tc.defaults == trim || shrink && strings.Contains(tc.doc, "with-defaults:default") {
					return // compact LYB has no mark for an added default that it keeps
				}
				// whether a node was given is the same as before
				given := cambium.SerializeFlags{Siblings: true, Shrink: true, WithDefaults: explicit}
				before, err := tree.Serialize(cambium.FormatJSONIETF, given)
				if err != nil {
					t.Fatal(err)
				}
				after, err := again.Serialize(cambium.FormatJSONIETF, given)
				if err != nil || !bytes.Equal(before, after) {
					t.Errorf("got %s %v, want %s", after, err, before)
				}
			})
		}
	}
}

// The text of a string can be the same as that of a default identity.
func TestTrimKeepsTextOfOtherMemberType(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m;
 identity base; identity red {base base;}
 typedef name {type union {type identityref {base base;} type string;}}
 container p {
  presence "given"; leaf target {type name;}
  leaf direct {type name; default m:red;}
  leaf ref {type union {type leafref {path "../target"; require-instance false;} type boolean;} default m:red;}
 }
}`)
	for _, tc := range []struct{ doc, want string }{
		{`<p xmlns="urn:m" xmlns:m="urn:m"><direct>m:red</direct><ref>m:red</ref></p>`, `{"m:p":{}}`},
		{`<p xmlns="urn:m" xmlns:m="urn:other"><direct>m:red</direct><ref>m:red</ref></p>`, `{"m:p":{"direct":"m:red","ref":"m:red"}}`},
	} {
		tree, err := ctx.Parse(cambium.FormatXML, cambium.ParseMode{Strict: true}, []byte(tc.doc))
		if err != nil {
			t.Fatal(err)
		}
		got, err := tree.Serialize(cambium.FormatJSONIETF, cambium.SerializeFlags{Siblings: true, Shrink: true, WithDefaults: cambium.WithDefaultsTrim})
		tree.Close()
		if err != nil || string(got) != tc.want {
			t.Errorf("%s: got %s %v, want %s", tc.doc, got, err, tc.want)
		}
	}
}

// The type of a leafref is that of its target, also if it needs no instance. Nothing told
// that the default had not been settled yet, so trim took the default 1 for a string. The
// content of anydata is data of its own.
func TestTrimSettlesDefaultOfOptionalLeafref(t *testing.T) {
	const number, path = `type uint8;`, `type instance-identifier;`
	for _, tc := range []struct{ target, dflt, doc, json, xml string }{
		{number, "1", `{"m:p":{"t":1}}`, `{"m:p":{"t":1}}`, `<p xmlns="urn:m"><t>1</t></p>`},
		{number, "1", `{"m:p":{"t":1,"r":1}}`, `{"m:p":{"t":1}}`, `<p xmlns="urn:m"><t>1</t></p>`},
		{number, "1", `{"m:p":{"t":1,"r":"1"}}`, `{"m:p":{"t":1,"r":"1"}}`, `<p xmlns="urn:m"><t>1</t><r>1</r></p>`},
		{number, "1", `{"m:p":{"r":1}}`, `{"m:p":{"r":1}}`, `<p xmlns="urn:m"><r>1</r></p>`},
		{number, "1", `{"m:p":{"r":"1"}}`, `{"m:p":{}}`, `<p xmlns="urn:m"/>`},
		{number, "+1", `{"m:p":{"t":1,"r":1}}`, `{"m:p":{"t":1}}`, `<p xmlns="urn:m"><t>1</t></p>`},
		{path, "/m:p/m:z", `{"m:p":{"z":"z","t":"/m:p/z","r":"/m:p/z"}}`, `{"m:p":{"z":"z","t":"/m:p/z"}}`, `<p xmlns="urn:m"><z>z</z><t xmlns:m="urn:m">/m:p/m:z</t></p>`},
		{number, "1", `{"m:p":{"t":1},"m:a":{"p":{"r":1}}}`, "", `<p xmlns="urn:m"><t>1</t></p><a xmlns="urn:m"><p><r>1</r></p></a>`},
		{number, "1", `{"m:a":{"p":{"t":1,"r":"1"}}}`, "", `<a xmlns="urn:m"><p><t>1</t><r>1</r></p></a>`},
		{number, "1", `{"m:a":{"p":{"t":1,"r":1}}}`, `{"m:a":{"p":{"t":1}}}`, `<a xmlns="urn:m"><p><t>1</t></p></a>`},
	} {
		for _, target := range []string{"../t", "/m:p/m:t"} {
			for _, typ := range []string{
				`leafref {path "` + target + `"; require-instance false;}`,
				`union {type leafref {path "` + target + `"; require-instance false;} type boolean;}`,
			} {
				ctx := constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m;
 leaf absent {type string;}
 container p {
  presence "given"; leaf z {type string;} leaf t {type union {type leafref {path "/m:absent";} `+tc.target+`}}
  leaf r {type `+typ+` default "`+tc.dflt+`";}
 }
 anydata a;
}`)
				tree, err := ctx.Parse(cambium.FormatJSONIETF, cambium.ParseMode{Strict: true}, []byte(strings.Replace(tc.doc, `{"p"`, `{"m:p"`, 1)))
				if err != nil {
					t.Fatal(err)
				}
				for format, want := range map[cambium.Format]string{cambium.FormatJSONIETF: cmp.Or(tc.json, tc.doc), cambium.FormatXML: tc.xml} {
					got, err := tree.Serialize(format, cambium.SerializeFlags{Siblings: true, Shrink: true, WithDefaults: cambium.WithDefaultsTrim})
					if err != nil || string(got) != want {
						t.Errorf("%s default %s, %s: got %s %v, want %s", typ, tc.dflt, tc.doc, got, err, want)
					}
				}
				tree.Close()
			}
		}
	}
}

// RFC 7952 section 5.1: a container can have annotations, also without any child.
func TestPrintAnnotatedContainer(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m;
 import ietf-yang-metadata {prefix md;}
 md:annotation note {type string;}
 container p {presence "given"; container out {container c {leaf n {type uint8;} leaf d {type string; default D;}}}}
 leaf-list top {type uint8;}
}`)
	for _, defaults := range []cambium.WithDefaults{cambium.WithDefaultsExplicit, cambium.WithDefaultsTrim, cambium.WithDefaultsAll} {
		for _, parseOnly := range []bool{true, false} {
			tree, err := ctx.Parse(cambium.FormatJSONIETF, cambium.ParseMode{Strict: true, ParseOnly: parseOnly}, []byte(`{"m:p":{"out":{"c":{"@":{"m:note":"n"}}}}}`))
			if err != nil {
				t.Fatal(err)
			}
			d, dXML := "", `/>`
			if defaults == cambium.WithDefaultsAll && !parseOnly {
				d, dXML = `,"d":"D"`, `><d>D</d></c>`
			}
			for format, want := range map[cambium.Format]string{
				cambium.FormatJSONIETF: `"m:p":{"out":{"c":{"@":{"m:note":"n"}` + d + `}}}}`,
				cambium.FormatXML:      `<p xmlns="urn:m"><out><c xmlns:m="urn:m" m:note="n"` + dXML + `</out></p>`,
			} {
				got, err := tree.Serialize(format, cambium.SerializeFlags{Siblings: true, Shrink: true, WithDefaults: defaults})
				if err != nil || !strings.HasSuffix(strings.TrimSpace(string(got)), want) {
					t.Errorf("defaults %v, parse only %v: got %s %v, want %s", defaults, parseOnly, got, err, want)
				}
			}
			tree.Close()
		}
	}

	tree, err := ctx.Parse(cambium.FormatJSONIETF, cambium.ParseMode{Strict: true, ParseOnly: true}, []byte(`{"m:top":[1,2],"@m:top":[{"m:note":"one"},{"m:note":"two"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	got, err := tree.Serialize(cambium.FormatJSONIETF, cambium.SerializeFlags{Shrink: true})
	if want := `{"m:top":[1],"@m:top":[{"m:note":"one"}]}`; err != nil || string(got) != want {
		t.Errorf("only the first node: got %s %v, want %s", got, err, want)
	}
}
