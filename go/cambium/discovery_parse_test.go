// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package cambium

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/signalbreak-labs/cambium/go/internal/yangparse"
)

func TestDiscoveryParseReuse(t *testing.T) {
	for _, tc := range []struct {
		name, file, revision string
		recursive, change    bool
	}{
		{"plain", "sample.yang", "", false, false},
		{"revisioned latest", "sample@2024-01-01.yang", "", false, false},
		{"revisioned pinned", "sample@2024-01-01.yang", "2024-01-01", false, false},
		{"recursive", "sample.yang", "", true, false},
		{"recursive pinned exact", "sample@2024-01-01.yang", "2024-01-01", true, false},
		{"recursive pinned fallback", "sample.yang", "2024-01-01", true, false},
		{"recursive revisioned", "sample@2024-01-01.yang", "", true, false},
		{"changed source", "sample.yang", "", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			search := dir
			if tc.recursive {
				dir = filepath.Join(dir, "nested")
				if err := os.Mkdir(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				search = filepath.Join(search, "...")
			}
			path := filepath.Join(dir, tc.file)
			if tc.name == "revisioned latest" || tc.name == "recursive revisioned" {
				older := `module sample { namespace "urn:sample"; prefix s; revision 2023-01-01; }`
				if err := os.WriteFile(filepath.Join(dir, "sample@2023-01-01.yang"), []byte(older), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			source := `module sample { namespace "urn:sample"; prefix s; revision 2024-01-01; }`
			if tc.name == "recursive pinned exact" {
				if err := os.WriteFile(filepath.Join(dir, "sample.yang"), []byte(source+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
				t.Fatal(err)
			}
			ctx, err := NewContext()
			if err != nil {
				t.Fatal(err)
			}
			defer ctx.Close()
			if err := ctx.SetSearchPath(search); err != nil {
				t.Fatal(err)
			}
			selected, err := ctx.findModuleCandidate("sample", tc.revision)
			if err != nil {
				t.Fatal(err)
			}
			if selected.path != path {
				t.Fatalf("selected %q, want %q", selected.path, path)
			}
			if selected.stmt == nil {
				t.Fatal("discovery did not retain AST")
			}
			if tc.change {
				if err := os.WriteFile(path, []byte(source+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			mod, err := ctx.loadNamedModuleCandidate(selected, "sample", true, true)
			if err != nil {
				t.Fatal(err)
			}
			if reused := mod.stmt == selected.stmt; reused == tc.change {
				t.Fatalf("reused AST = %v; changed source = %v", reused, tc.change)
			}
		})
	}
}

func TestDiscoveryImportAndVendorWarning(t *testing.T) {
	dir := t.TempDir()
	sources := map[string]string{
		"parent.yang":           `module parent { namespace "urn:parent"; prefix p; import child { prefix c; } leaf a { type string; } }`,
		"child@2024-01-01.yang": `module child { namespace "urn:child"; prefix c; revision 2024-01-01; leaf x { type string { pattern "\*"; } } }`,
	}
	for name, source := range sources {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, err := NewContext()
	if err != nil {
		t.Fatal(err)
	}
	defer ctx.Close()
	ctx.validationMode = ValidationVendorCompatible
	if err := ctx.SetSearchPath(dir); err != nil {
		t.Fatal(err)
	}
	if err := ctx.LoadModule("parent"); err != nil {
		t.Fatal(err)
	}
	if ctx.modules["child"] == nil {
		t.Fatal("import was not loaded")
	}
	if len(ctx.loadWarnings) != 1 {
		t.Fatalf("got %d warnings, want one: %+v", len(ctx.loadWarnings), ctx.loadWarnings)
	}
}

func TestDiscoveryRelativeLocations(t *testing.T) {
	dir := t.TempDir()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	relative, err := filepath.Rel(cwd, dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "sample.yang")
	source := `module sample { namespace "urn:sample"; prefix s; leaf x { type string { pattern "\*"; } } }`
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, err := NewContext()
	if err != nil {
		t.Fatal(err)
	}
	defer ctx.Close()
	ctx.validationMode = ValidationVendorCompatible
	if err := ctx.SetSearchPath(relative); err != nil {
		t.Fatal(err)
	}
	if err := ctx.LoadModule("sample"); err != nil {
		t.Fatal(err)
	}
	file, _, _ := ctx.modules["sample"].stmt.Position()
	if file != path {
		t.Errorf("statement file = %q, want %q", file, path)
	}
	if len(ctx.loadWarnings) != 1 || ctx.loadWarnings[0].Source.File != path {
		t.Errorf("warnings = %+v, want one at %q", ctx.loadWarnings, path)
	}

	malformed := `module broken { leaf bad {`
	if err := os.WriteFile(filepath.Join(dir, "broken.yang"), []byte(malformed), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, want := yangparse.ParseWithOptions(malformed, filepath.Join(relative, "broken.yang"), ctx.parseOptions())
	if err := ctx.LoadModule("broken"); err == nil || want == nil || !strings.HasSuffix(err.Error(), want.Error()) {
		t.Fatalf("parse error = %v, want wrapped %v", err, want)
	}
}
