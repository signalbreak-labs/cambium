// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo && vendormodels

package libyangbackend_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	b "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

func TestSchemaShapeJunos(t *testing.T) {
	root := os.Getenv("CAMBIUM_JUNOS")
	if root == "" {
		t.Fatal("set CAMBIUM_JUNOS as described in docs/guides/schema-memory.md")
	}
	dirs := []string{filepath.Join(root, "junos"), filepath.Join(root, "common")}
	files, err := filepath.Glob(filepath.Join(dirs[0], "*.yang"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 32 {
		t.Fatalf("expected 32 modules, got %d", len(files))
	}
	var modules []string
	for _, file := range files {
		name, _, _ := strings.Cut(filepath.Base(file), "@")
		modules = append(modules, name)
	}
	ctx, err := b.LoadModules(dirs, modules, b.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer ctx.Close()
	if names := ctx.ModuleNames(); len(names) != 36 {
		t.Fatalf("got %d names, want 36: %v", len(names), names)
	}
	const path = "/junos-conf-root:configuration/junos-conf-system:system"
	start := time.Now()
	got, err := ctx.SchemaShape(path, 50000)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("system: %d fields in %s", len(got), time.Since(start))
	ctx.Close()

	// Only these two modules contribute to this branch in the pinned corpus.
	// Build the rich reference separately to avoid mirroring the entire forest.
	ref, err := b.LoadModules(dirs, []string{"junos-conf-root", "junos-conf-system"}, b.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer ref.Close()
	checkShapeReference(t, ref, path, got)
}

func TestSchemaShapeOpenConfig(t *testing.T) {
	root := os.Getenv("CAMBIUM_OPENCONFIG")
	if root == "" {
		t.Fatal("set CAMBIUM_OPENCONFIG")
	}
	dirs := []string{filepath.Join(root, "release", "models"), filepath.Join(root, "third_party", "ietf")}
	namesToLoad := []string{"iana-if-type", "openconfig-network-instance-types", "openconfig-bgp-types", "openconfig-packet-match-types",
		"openconfig-policy-types", "openconfig-ospf-types", "openconfig-mpls-types", "openconfig-vlan-types", "openconfig-policy-forwarding",
		"openconfig-network-instance", "openconfig-interfaces", "openconfig-system", "openconfig-acl"}
	ctx, err := b.LoadModules(dirs, namesToLoad, b.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer ctx.Close()
	names := ctx.ModuleNames()
	const path = "/openconfig-system:system/ntp"
	got, err := ctx.SchemaShape(path, 5000)
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, m := range ctx.Modules() {
		want = append(want, m.Name())
	}
	if !slices.Equal(names, want) {
		t.Fatalf("names: %v, want %v", names, want)
	}
	checkShapeReference(t, ctx, path, got)
}

func checkShapeReference(t *testing.T, ctx *b.Context, path string, got []b.SchemaField) {
	t.Helper()
	owner, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), ":")
	m, err := ctx.Schema(owner)
	if err != nil {
		t.Fatal(err)
	}
	start, err := m.FindPath(path)
	if err != nil {
		t.Fatal(err)
	}
	want := shapeFromSchema(start, 0, nil)
	if len(got) != len(want) || len(got) < 2 {
		t.Fatalf("got %d fields, expected nontrivial subtree of %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("field %d: got %+v, want %+v", i, got[i], want[i])
		}
	}
}
