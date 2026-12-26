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

func TestModuleStatementDeclaresName(t *testing.T) {
	for _, tc := range []struct {
		keyword, argument, wantName string
		want                        bool
	}{
		{"module", "example", "example", true},
		{"module", "other", "example", false},
		{"submodule", "example", "example", false},
		{"container", "example", "example", false},
	} {
		stmt := &yangparse.Statement{Keyword: tc.keyword, Argument: tc.argument}
		if got := moduleStatementDeclaresName(stmt, tc.wantName); got != tc.want {
			t.Errorf("%s %q with expected name %q: got %v, want %v", tc.keyword, tc.argument, tc.wantName, got, tc.want)
		}
	}
}

func TestLoadNamedModulePathLocationsAndWarnings(t *testing.T) {
	dir := t.TempDir()
	absolute := filepath.Join(dir, "sample.yang")
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	path, err := filepath.Rel(cwd, absolute)
	if err != nil {
		t.Fatal(err)
	}
	write := func(source string) {
		t.Helper()
		if err := os.WriteFile(absolute, []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, err := NewContext()
	if err != nil {
		t.Fatal(err)
	}
	defer ctx.Close()
	write(`module sample { namespace "urn:sample"; prefix s; leaf x { type string { pattern "\*"; } } }`)
	ctx.validationMode = ValidationVendorCompatible
	mod, err := ctx.loadNamedModulePath(path, "sample", true, true)
	if err != nil {
		t.Fatal(err)
	}
	if file, _, _ := mod.stmt.Position(); file != absolute {
		t.Errorf("statement file = %q, want %q", file, absolute)
	}
	if len(ctx.loadWarnings) != 1 || ctx.loadWarnings[0].Source.File != absolute {
		t.Errorf("warnings = %+v, want one at %q", ctx.loadWarnings, absolute)
	}

	write(`module wrong { namespace "urn:wrong"; prefix w; }`)
	if _, err := ctx.loadNamedModulePath(path, "sample", true, true); err == nil || !strings.Contains(err.Error(), "does not declare module \"sample\"") {
		t.Errorf("name mismatch error = %v", err)
	}

	raw := `module sample { leaf broken {`
	write(raw)
	_, _, want := yangparse.ParseWithOptions(raw, path, ctx.parseOptions())
	_, got := ctx.loadNamedModulePath(path, "sample", true, true)
	if got == nil || want == nil || got.Error() != want.Error() {
		t.Errorf("parse error = %v, want %v", got, want)
	}
}

// The selector and the actual load must agree even when the file behind
// an immutable correction is replaced with another module after registration.
func TestNamedLoadRespectsCorrectedPath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "replacement.yang")
	original := `module reserved { namespace "urn:orig"; prefix o; leaf x {type string {pattern "\*";}} }`
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	src, err := CorrectSource(path, NormalizeWildcardEscapes())
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewContextBuilder(ContextFlags{DisableSearchdirCwd: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.SearchPath(dir); err != nil {
		t.Fatal(err)
	}
	if err := b.RegisterCorrectedSources(src); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`module replacement {namespace "urn:new";prefix n;}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := b.LoadModule("replacement", nil, nil); err == nil || !strings.Contains(err.Error(), "does not declare module") {
		t.Fatalf("reserved path accepted for another module: %v", err)
	}
	if err := b.LoadModule("reserved", nil, nil); err != nil {
		t.Fatal(err)
	}
	ctx, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	defer ctx.Close()
	if _, err := ctx.Schema("replacement"); err == nil {
		t.Fatal("rejected module was retained")
	}
	if len(ctx.LoadReport().SourceRewrites()) != 1 {
		t.Fatal("missing correction report")
	}
}
