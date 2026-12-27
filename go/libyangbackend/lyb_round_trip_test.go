// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend_test

import (
	"bytes"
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
 container c {leaf x {type string; default X;} leaf-list n {type uint8; default 2; default 1;} container in {leaf y {type string; default Y;}}}
 anydata a;
 container p {
  presence "given"; leaf-list u {type uint8; ordered-by user; default 1;}
  leaf one {type union {type uint8; type string;} default 1;} leaf-list ones {type union {type uint8; type string;} ordered-by user; default 1;}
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
				if tc.defaults == trim && !strings.Contains(tc.doc, "m:note") {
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
