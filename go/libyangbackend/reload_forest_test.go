// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestFailedLoadRefreshesForest(t *testing.T) {
	for _, byPath := range []bool{false, true} {
		t.Run(map[bool]string{false: "name", true: "path"}[byPath], func(t *testing.T) {
			dir := t.TempDir()
			for name, source := range map[string]string{
				"reload-base": `module reload-base { namespace "urn:reload-base"; prefix b; container top { leaf x { type string; } } }`,
				"reload-bad":  `module reload-bad { namespace "urn:reload-bad"; prefix a; import reload-base { prefix b; } augment "/b:top" { leaf y { type string; } } augment "/b:missing" { leaf z { type string; } } }`,
			} {
				if err := os.WriteFile(filepath.Join(dir, name+".yang"), []byte(source), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			ctx, err := NewContext()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(ctx.Close)
			if err := ctx.SetSearchPath(dir); err != nil {
				t.Fatal(err)
			}
			if err := ctx.LoadModule("reload-base"); err != nil {
				t.Fatal(err)
			}
			snapshot, err := ctx.Schema("reload-base")
			if err != nil {
				t.Fatal(err)
			}
			oldNode, err := snapshot.FindPath("/reload-base:top/x")
			if err != nil {
				t.Fatal(err)
			}
			var loadErr error
			if byPath {
				loadErr = ctx.LoadModuleFromPath(filepath.Join(dir, "reload-bad.yang"))
			} else {
				loadErr = ctx.LoadModule("reload-bad")
			}
			if loadErr == nil {
				t.Fatal("bad module loaded")
			}
			if ctx.forest != nil {
				t.Fatal("failed compilation left the previous schema forest cached")
			}
			if oldNode.Name() != "x" {
				t.Fatalf("old node name = %q", oldNode.Name())
			}
			if snapshot.Name() != "reload-base" {
				t.Fatalf("old snapshot name = %q", snapshot.Name())
			}
			tree, err := ctx.Parse(FormatXML, ParseModeDataOnly, []byte(`<top xmlns="urn:reload-base"><x>1</x></top>`))
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Close()
			node, err := tree.Get("/reload-base:top/x")
			if err != nil {
				t.Fatal(err)
			}
			ref, err := node.Schema()
			if err != nil {
				t.Fatalf("Schema after failed load: %v", err)
			}
			if ref.Name() != "x" {
				t.Fatalf("schema name = %q", ref.Name())
			}
		})
	}
}

func TestRejectedLoadsKeepForest(t *testing.T) {
	for _, closed := range []bool{false, true} {
		t.Run(map[bool]string{false: "frozen", true: "closed"}[closed], func(t *testing.T) {
			ctx, err := NewContext()
			if err != nil {
				t.Fatal(err)
			}
			defer ctx.Close()
			if _, err := ctx.schemaForest(); err != nil {
				t.Fatal(err)
			}
			forest := ctx.forest
			want := ErrContextFrozen
			if closed {
				ctx.Close()
				want = ErrContextClosed
			} else {
				tree := ctx.NewData()
				defer tree.Close()
			}
			for _, load := range []func() error{
				func() error { return ctx.LoadModule("missing") },
				func() error { return ctx.LoadModuleFromPath("missing.yang") },
			} {
				if err := load(); !errors.Is(err, want) {
					t.Fatalf("load error = %v, want %v", err, want)
				}
				if ctx.forest != forest {
					t.Fatal("rejected load invalidated forest")
				}
			}
		})
	}
}
