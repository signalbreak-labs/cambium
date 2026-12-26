// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package cambium

import (
	"reflect"
	"testing"
)

func TestPlainSchemaNodeStorage(t *testing.T) {
	// Each extra inline word costs 8 MB per million schema nodes
	// on 64-bit systems, even when every instance leaves the field empty.
	const maxBytes = 320
	if size := reflect.TypeFor[schemaNodeData]().Size(); size > maxBytes {
		t.Errorf("schema node uses %d bytes before optional metadata, want at most %d", size, maxBytes)
	}
}

func TestSchemaNodePropertiesAcrossUses(t *testing.T) {
	builder, err := NewContextBuilder(ContextFlags{})
	if err != nil {
		t.Fatal(err)
	}
	const source = `module demo {
		namespace "urn:demo"; prefix d;
		grouping entries {
			list items {
				key "id";
				leaf id { type string; }
				leaf value { type string; }
			}
		}
		container plain { uses entries; }
		container refined {
			uses entries {
				refine "items/value" {
					reference "local reference";
					must "../id";
				}
			}
		}
	}`
	if err := builder.LoadModuleStr(source); err != nil {
		t.Fatal(err)
	}
	ctx, err := builder.Build()
	if err != nil {
		t.Fatal(err)
	}
	defer ctx.Close()
	mod, err := ctx.Schema("demo")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/plain", "/plain/items", "/plain/items/id", "/plain/items/value"} {
		node, err := mod.FindPath(path)
		if err != nil {
			t.Fatal(err)
		}
		if node.node.properties != nil {
			t.Errorf("%s retained optional schema properties", path)
		}
	}
	node, err := mod.FindPath("/refined/items/value")
	if err != nil {
		t.Fatal(err)
	}
	if ref, ok := node.Reference(); !ok || ref != "local reference" {
		t.Errorf("refined reference = %q, %t", ref, ok)
	}
	if musts := node.Musts(); len(musts) != 1 || musts[0].Expression() != "../id" {
		t.Errorf("refined must constraints = %v", musts)
	}
}
