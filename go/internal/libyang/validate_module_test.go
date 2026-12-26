// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyang

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidateModuleExtensionRoot(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "roots.yang")
	if err := os.WriteFile(path, []byte(`module roots {
 namespace "urn:roots"; prefix r;
 choice mode {leaf alternate {type string;}}
 }`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, err := NewContext()
	if err != nil {
		t.Fatal(err)
	}
	defer ctx.Close()
	if err := ctx.LoadModuleFromPath(path); err != nil {
		t.Fatal(err)
	}
	tree, err := ctx.ParseData(FormatJSON, ParseOnly, []byte(`{"roots:alternate":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	// Simulate the extension boundary marker (LYD_EXT in pinned tree_data.h).
	flags := tree.tree.flags
	tree.tree.flags |= 0x08
	gen := tree.gen
	diagnostics, err := tree.ValidateModuleCollect("roots", 0)
	tree.tree.flags = flags
	if err == nil || len(diagnostics) != 0 || tree.gen != gen {
		t.Fatalf("expected precondition error before native validation: %v %v", diagnostics, err)
	}
	// A choice is a schema parent but no data parent, so this is a valid root.
	if d, err := tree.ValidateModuleCollect("roots", 0); err != nil || len(d) != 0 {
		t.Fatalf("top-level choice: %v %v", d, err)
	}
}
