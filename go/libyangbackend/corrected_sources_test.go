// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
	backend "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

// Keep Context comparable as in v0.8.1 without copying a live context's mutex.
var _ map[backend.Context]struct{}

func TestCorrectedSourcesNativeReport(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "dev.yang")
	files := map[string]string{
		"base.yang": `module base {namespace "urn:base";prefix b;leaf keep {type string;} }`,
		"dev.yang":  `module dev {namespace "urn:dev";prefix d;import base {prefix b;} deviation /b:keep {deviate not-supported;} }`,
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s, err := cambium.CorrectSource(path, cambium.DropDeviation("/b:keep"))
	if err != nil {
		t.Fatal(err)
	}
	paths := []string{dir}
	names := []string{"base", "dev"}
	opts := backend.LoadOptions{}
	if c, err := backend.LoadModulesWithSources(paths, names[:1], opts, s); c != nil || !errors.Is(err, cambium.ErrStaleCorrection) {
		t.Fatalf("unused source: %v %v", c, err)
	}
	c, err := backend.LoadModulesWithSources(paths, names, opts, s)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.LoadModule("base"); !errors.Is(err, backend.ErrContextFrozen) {
		t.Fatalf("mutable: %v", err)
	}
	doc := []byte(`{"base:keep":"ok"}`)
	tree, err := c.Parse(backend.FormatJSONIETF, backend.ParseMode{Strict: true}, doc)
	if err != nil {
		t.Fatal(err)
	}
	tree.Close()
	report := c.LoadReport()
	c.Close()
	got := report.SourceRewrites()
	if len(got) != 1 || got[0].File != path || got[0].Target != "/b:keep" || got[0].Line != 1 {
		t.Fatalf("got %+v", got)
	}
	got[0].Line = 0
	if report.SourceRewrites()[0].Line != 1 {
		t.Fatal("report alias")
	}
	plain, err := backend.LoadModules(paths, names, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	if tree, err := plain.Parse(backend.FormatJSONIETF, backend.ParseMode{Strict: true}, doc); err == nil {
		tree.Close()
		t.Fatal("source correction leaked to another context")
	}
	if len(plain.LoadReport().SourceRewrites()) != 0 {
		t.Fatal("plain load reported changes")
	}
}

func TestNilContextLoadReport(t *testing.T) {
	var zero backend.Context
	if len(zero.LoadReport().SourceRewrites()) != 0 {
		t.Fatal("zero context has corrections")
	}
	var ctx *backend.Context
	if len(ctx.LoadReport().SourceRewrites()) != 0 {
		t.Fatal("expected empty load report")
	}
}
