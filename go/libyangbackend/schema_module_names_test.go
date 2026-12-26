// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestModuleNames(t *testing.T) {
	dir := t.TempDir()
	for name, source := range map[string]string{
		"names-base":   `module names-base { namespace "urn:base"; prefix b; typedef word { type string; } }`,
		"names-reader": `module names-reader { namespace "urn:reader"; prefix r; import names-base { prefix b; } leaf text { type b:word; } }`,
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
	if err := ctx.LoadModule("names-reader"); err != nil {
		t.Fatal(err)
	}
	names := ctx.ModuleNames()
	if !slices.Contains(names, "names-reader") || slices.Contains(names, "names-base") {
		t.Fatalf("ModuleNames = %v, want implemented reader and no import-only base", names)
	}
	if ctx.forest != nil {
		t.Fatal("ModuleNames built the schema forest")
	}
	fields, err := ctx.SchemaShape("/names-reader:text", 1)
	if err != nil || len(fields) != 1 || fields[0].Name != "text" {
		t.Fatalf("SchemaShape: %+v, %v", fields, err)
	}
	if ctx.forest != nil {
		t.Fatal("SchemaShape built the schema forest")
	}
	var want []string
	for _, m := range ctx.Modules() {
		want = append(want, m.Name())
	}
	if !slices.Equal(names, want) {
		t.Fatalf("ModuleNames = %v, Modules names = %v", names, want)
	}
	names[0] = "caller value"
	if got := ctx.ModuleNames(); !slices.Equal(got, want) {
		t.Fatalf("ModuleNames after caller mutation = %v, want %v", got, want)
	}
	if err := ctx.LoadModule("names-base"); err != nil {
		t.Fatal(err)
	}
	afterLoad := ctx.ModuleNames()
	if !slices.Contains(afterLoad, "names-base") || slices.Contains(names, "names-base") {
		t.Fatalf("names before and after implementing base = %v, %v", names, afterLoad)
	}
	ctx.Close()
	if got := ctx.ModuleNames(); got != nil {
		t.Fatalf("ModuleNames after Close = %v", got)
	}
	if !slices.Contains(afterLoad, "names-reader") || !slices.Contains(afterLoad, "names-base") {
		t.Fatalf("names snapshot after Close = %v", afterLoad)
	}
}

func TestModuleNamesNilContext(t *testing.T) {
	var ctx *Context
	if got := ctx.ModuleNames(); got != nil {
		t.Fatalf("ModuleNames on nil context = %v", got)
	}
}
