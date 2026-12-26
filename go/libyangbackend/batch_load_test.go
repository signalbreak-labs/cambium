// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	backend "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

func batchModelDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, source := range map[string]string{
		"batch-base": `module batch-base { namespace "urn:base"; prefix b; identity kind; }`,
		"batch-types": `module batch-types { namespace "urn:types"; prefix t;
			import batch-base { prefix b; }
			identity router { base b:kind; }
		}`,
		"batch-wire": `module batch-wire { namespace "urn:wire"; prefix w;
			import batch-base { prefix b; }
			typedef label { type string; }
			identity bridge { base b:kind; }
		}`,
		"batch-root": `module batch-root { namespace "urn:root"; prefix r;
			import batch-base { prefix b; }
			import batch-types { prefix t; }
			import batch-wire { prefix w; }
			container device {
				leaf kind { type identityref { base b:kind; } default t:router; }
				leaf label { type w:label; }
			}
		}`,
		"batch-gate": `module batch-gate { namespace "urn:gate"; prefix g; leaf gate { type string; } }`,
		"batch-rule": `module batch-rule { namespace "urn:rule"; prefix r;
			import batch-gate { prefix g; }
			leaf value { type string; must "/g:gate = 'open'"; }
		}`,
		"batch-extra": `module batch-extra { namespace "urn:extra"; prefix e;
			import batch-root { prefix r; }
			augment "/r:device" { leaf extra { type string; } }
		}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name+".yang"), []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestLoadModulesIdentities(t *testing.T) {
	dir := batchModelDir(t)
	for _, tc := range []struct {
		name       string
		roots      []string
		references bool
		wire       bool
	}{
		{"explicit roots after importer", []string{"batch-root", "batch-types", "batch-wire"}, false, true},
		{"identity default implements referenced module", []string{"batch-root"}, true, false},
		{"data-only identity needs explicit root", []string{"batch-root", "batch-wire"}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := backend.LoadModules([]string{dir}, tc.roots, backend.LoadOptions{ImplementReferences: tc.references})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(c.Close)
			var implemented []string
			for _, mod := range c.Modules() {
				implemented = append(implemented, mod.Name())
			}
			if !slices.Contains(implemented, "batch-types") || slices.Contains(implemented, "batch-wire") != tc.wire {
				t.Fatalf("implemented modules = %v", implemented)
			}
			for _, value := range []string{"batch-types:router", "batch-wire:bridge"} {
				tree, err := c.Parse(backend.FormatJSONIETF, backend.ParseMode{Strict: true}, []byte(`{"batch-root:device":{"kind":"`+value+`"}}`))
				if tree != nil {
					tree.Close()
				}
				if (err == nil) != (value == "batch-types:router" || tc.wire) {
					t.Fatalf("parse %q: %v", value, err)
				}
			}
		})
	}
}

func TestLoadModulesReferencedConstraint(t *testing.T) {
	dir := batchModelDir(t)
	ctx, err := backend.LoadModules([]string{dir}, []string{"batch-rule"}, backend.LoadOptions{ImplementReferences: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ctx.Close)
	for _, tc := range []struct {
		gate  string
		valid bool
	}{{"open", true}, {"shut", false}} {
		doc := []byte(`{"batch-gate:gate":"` + tc.gate + `","batch-rule:value":"x"}`)
		tree, err := ctx.Parse(backend.FormatJSONIETF, backend.ParseMode{Strict: true}, doc)
		if tree != nil {
			tree.Close()
		}
		if (err == nil) != tc.valid {
			t.Errorf("parse with gate %q: %v", tc.gate, err)
		}
	}
}

func TestLoadModulesFailure(t *testing.T) {
	dir := batchModelDir(t)
	for _, tc := range []struct {
		name  string
		dirs  []string
		roots []string
		want  []string
	}{
		{"first missing root in caller order", []string{dir}, []string{"batch-types", "absent-z", "absent-a"}, []string{"absent-z"}},
		{"final compile", []string{dir}, []string{"batch-root"}, []string{`non-implemented module "batch-types"`, "/batch-root:device/kind", "ImplementReferences"}},
		{"missing directory", []string{filepath.Join(dir, "absent")}, nil, []string{"absent"}},
		{"interior NUL in directory", []string{dir + "\x00/missing"}, nil, []string{"NUL"}},
		{"interior NUL in name", []string{dir}, []string{"batch-types\x00suffix"}, []string{"NUL"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := backend.LoadModules(tc.dirs, tc.roots, backend.LoadOptions{})
			if c != nil {
				c.Close()
				t.Fatal("received a partial context")
			}
			var e *backend.Error
			if !errors.As(err, &e) || e.Code != backend.RuleCodeContext {
				t.Fatalf("error = %v, want RuleCodeContext", err)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %v, want %q", err, want)
				}
			}
		})
	}
}

func TestFailedBatchPreservesOtherContextDiagnostics(t *testing.T) {
	// Libyang's log location stack is thread-local even across distinct contexts.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	dir := batchModelDir(t)
	ctx, err := backend.LoadModules([]string{dir}, []string{"batch-root", "batch-types"}, backend.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ctx.Close)
	checkPath := func() {
		t.Helper()
		tree, err := ctx.ParseWithValidation(backend.FormatJSONIETF, backend.ParseMode{Strict: true}, backend.ValidateMode{}, []byte(`{"batch-root:device":{"unknown":1}}`))
		if tree != nil {
			tree.Close()
		}
		var ve *backend.ValidationErrors
		if !errors.As(err, &ve) {
			t.Fatalf("parse error = %v, want diagnostics", err)
		}
		d, ok := ve.Primary()
		if !ok || d.DataPath != "/batch-root:device" {
			t.Fatalf("diagnostic = %+v, want path /batch-root:device", d)
		}
	}
	checkPath()
	partial, err := backend.LoadModules([]string{dir}, []string{"batch-extra", "missing-module"}, backend.LoadOptions{})
	if partial != nil {
		partial.Close()
		t.Fatal("received a partial context")
	}
	if err == nil {
		t.Fatal("load succeeded with a missing module")
	}
	checkPath()
}

func TestLoadModulesIncrementalLoad(t *testing.T) {
	c, err := backend.LoadModules([]string{batchModelDir(t)}, nil, backend.LoadOptions{ImplementReferences: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	if err := c.LoadModule("batch-root"); err != nil {
		t.Fatal(err)
	}
	tree, err := c.Parse(backend.FormatJSONIETF, backend.ParseMode{Strict: true}, []byte(`{"batch-root:device":{"kind":"batch-types:router"}}`))
	if err != nil {
		t.Fatal(err)
	}
	tree.Close()
	assertFrozenLoad(t, c.LoadModule("batch-extra"))
}

// BenchmarkLoadModules times only schema loading. CAMBIUM_BENCH_DIR has
// implemented module[@revision].yang files in models/ and dependencies in imports/.
func BenchmarkLoadModules(b *testing.B) {
	dir := os.Getenv("CAMBIUM_BENCH_DIR")
	if dir == "" {
		b.Skip("set CAMBIUM_BENCH_DIR to a model corpus")
	}
	models := filepath.Join(dir, "models")
	files, err := filepath.Glob(filepath.Join(models, "*.yang"))
	if err != nil || len(files) == 0 {
		b.Fatalf("model files in %s: count=%d, error=%v", models, len(files), err)
	}
	var names []string
	for _, file := range files {
		name, _, _ := strings.Cut(strings.TrimSuffix(filepath.Base(file), ".yang"), "@")
		names = append(names, name)
	}
	paths := []string{models, filepath.Join(dir, "imports")}
	for b.Loop() {
		ctx, err := backend.LoadModules(paths, names, backend.LoadOptions{})
		if err != nil {
			b.Fatal(err)
		}
		b.StopTimer()
		ctx.Close()
		b.StartTimer()
	}
	b.ReportMetric(float64(len(names)), "modules/op")
}
