// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package cambium

import (
	"strings"
	"testing"
)

func TestSchemaPathStorage(t *testing.T) {
	mod := &moduleData{name: "origin"}
	mod.root = &schemaNodeData{kind: SchemaNodeKindModule, module: mod}
	augment := &moduleData{name: "augment"}
	const depth = 128
	node := mod.root
	for range depth {
		child := &schemaNodeData{name: "child", kind: SchemaNodeKindContainer, module: augment, parent: node}
		node.children = []*schemaNodeData{child}
		node = child
	}
	leaf := SchemaNodeRef{node: node}
	if path := leaf.Path(); path != "" {
		t.Fatalf("path before schema assembly = %q", path)
	}
	if allocations := testing.AllocsPerRun(5, mod.prepareSchemaPaths); allocations > 1 {
		t.Errorf("preparing schema paths allocated %.0f times for %d nodes, want at most 1", allocations, depth)
	}
	var got string
	if allocations := testing.AllocsPerRun(5, func() { got = leaf.Path() }); allocations > 1 {
		t.Errorf("reading one path allocated %.0f times, want at most 1", allocations)
	}
	if want := "/origin" + strings.Repeat("/child", depth); got != want {
		t.Errorf("path = %q, want %q", got, want)
	}
}
