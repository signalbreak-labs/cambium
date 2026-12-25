// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package codegen_test

import (
	"fmt"
	"testing"
)

// Cambium promises deterministic bytes in schema order, even when the
// input document presents the same fields in a different order.
func TestGeneratedArtifactsFollowSchemaOrderAndNamespace(t *testing.T) {
	const za = `leaf z { type string; } leaf a { type string; }`
	const az = `leaf a { type string; } leaf z { type string; }`
	const jsonZA = "{\n  \"generator:top\": {\n    \"z\": \"Z\",\n    \"a\": \"A\"\n  }\n}\n"
	const jsonAZ = "{\n  \"generator:top\": {\n    \"a\": \"A\",\n    \"z\": \"Z\"\n  }\n}\n"

	cases := []struct {
		name, namespace, leaves, xml, json string
	}{
		{"original", "urn:example:g", za, "<top xmlns=\"urn:example:g\">\n  <z>Z</z>\n  <a>A</a>\n</top>\n", jsonZA},
		{"reordered", "urn:example:g", az, "<top xmlns=\"urn:example:g\">\n  <a>A</a>\n  <z>Z</z>\n</top>\n", jsonAZ},
		{"namespace", "urn:example:g2", za, "<top xmlns=\"urn:example:g2\">\n  <z>Z</z>\n  <a>A</a>\n</top>\n", jsonZA},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			schema := fmt.Sprintf(`module generator { yang-version 1.1; namespace %q; prefix g; container top { %s } }`, tc.namespace, tc.leaves)
			src := generateInlineNamesModule(t, "generator", schema)
			body := fmt.Sprintf(`
func TestSerialization(t *testing.T) {
    value, err := FromJSONIETF([]byte(%q))
    if err != nil { t.Fatal(err) }
    if got := value.ToXML(); got != %q { t.Fatalf("XML: got %%q, want %%q", got, %q) }
    if got := value.ToJSONIETF(); got != %q { t.Fatalf("JSON: got %%q, want %%q", got, %q) }
}
`, `{"generator:top":{"a":"A","z":"Z"}}`, tc.xml, tc.xml, tc.json, tc.json)
			runGeneratedGoTest(t, src, body)
		})
	}
}
