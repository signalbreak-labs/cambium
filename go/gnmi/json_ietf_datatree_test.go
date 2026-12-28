// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package gnmi_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
	"github.com/signalbreak-labs/cambium/go/datatree"
	"github.com/signalbreak-labs/cambium/go/gnmi"
)

func TestJSONIETFAtomicUpdateTreeCarriesUserOrderedListAsOneValue(t *testing.T) {
	tree, conf := loadGNMIOrderedAtomicTree(t)

	update, err := gnmi.JSONIETFAtomicUpdateTree(tree, "/gnmi-ordered-atomic:top/rule", datatree.SerializeOptions{})
	if err != nil {
		t.Fatalf("JSONIETFAtomicUpdateTree: %v", err)
	}
	if update.Path != "/gnmi-ordered-atomic:top/rule" {
		t.Fatalf("Path = %q, want %q", update.Path, "/gnmi-ordered-atomic:top/rule")
	}
	if update.Encoding != gnmi.EncodingJSONIETF {
		t.Fatalf("Encoding = %q, want %q", update.Encoding, gnmi.EncodingJSONIETF)
	}

	var rules []struct {
		Name   string `json:"name"`
		Action string `json:"action"`
	}
	if err := json.Unmarshal(update.Value, &rules); err != nil {
		t.Fatalf("atomic value is not one JSON array: %v\n%s", err, update.Value)
	}
	got := make([]string, len(rules))
	for i, rule := range rules {
		got[i] = rule.Name + ":" + rule.Action
	}
	want := []string{"c:drop", "a:accept", "b:reject"}
	for i := range want {
		if i >= len(got) || got[i] != want[i] {
			t.Fatalf("ordered-by user value = %v, want %v", got, want)
		}
	}

	actual, err := json.MarshalIndent(update, "", "  ")
	if err != nil {
		t.Fatalf("MarshalIndent: %v", err)
	}
	actual = append(actual, '\n')
	goldenPath := filepath.Join(conf, "golden", "gnmi-ordered-atomic", "output.gnmi.json")
	golden, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	if !bytes.Equal(bytes.TrimSpace(actual), bytes.TrimSpace(golden)) {
		t.Fatalf("gnmi update mismatch:\n--- actual ---\n%s\n--- golden ---\n%s", actual, golden)
	}
}

func TestJSONIETFAtomicUpdateTreeRejectsPredicatedPath(t *testing.T) {
	tree, _ := loadGNMIOrderedAtomicTree(t)

	update, err := gnmi.JSONIETFAtomicUpdateTree(tree, "/gnmi-ordered-atomic:top/rule[name='a']", datatree.SerializeOptions{})
	if err == nil {
		t.Fatalf("JSONIETFAtomicUpdateTree predicated path returned value %s, want error", update.Value)
	}
	var ce *cambium.Error
	if !errors.As(err, &ce) || ce.RuleCode() != cambium.RuleCodeDataPath {
		t.Fatalf("predicated path error = %v, want RuleCodeDataPath", err)
	}
	if !strings.Contains(err.Error(), "predicates are not supported; pass the list path for an atomic I6 update") {
		t.Fatalf("predicated path error = %v, want unsupported predicate guidance", err)
	}
}

func TestJSONIETFAtomicUpdateTreeErrorsAndOptions(t *testing.T) {
	_, err := gnmi.JSONIETFAtomicUpdateTree(nil, "/gnmi-ordered-atomic:top", datatree.SerializeOptions{})
	var ce *cambium.Error
	if !errors.As(err, &ce) || ce.RuleCode() != cambium.RuleCodeDataPath {
		t.Fatalf("nil tree error = %v, want RuleCodeDataPath", err)
	}

	b, err := cambium.NewContextBuilder(cambium.ContextFlags{})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.LoadModuleStr(`module gnmi-opt {
		yang-version 1.1;
		namespace "urn:gnmi-opt";
		prefix go;
		container top {
			leaf label { type string; }
			leaf enabled { type boolean; default true; }
		}
	}`); err != nil {
		t.Fatal(err)
	}
	ctx, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	mod, err := ctx.Schema("gnmi-opt")
	if err != nil {
		t.Fatal(err)
	}
	tree, err := datatree.Parse(mod, datatree.FormatJSONIETF, []byte(`{"gnmi-opt:top":{"label":"hi"}}`))
	if err != nil {
		t.Fatal(err)
	}

	for _, badPath := range []string{
		"",
		"gnmi-opt:top",
		"/gnmi-opt:missing",
		"/gnmi-opt:top/label/child",
	} {
		_, err := gnmi.JSONIETFAtomicUpdateTree(tree, badPath, datatree.SerializeOptions{})
		var pathErr *cambium.Error
		if !errors.As(err, &pathErr) || pathErr.RuleCode() != cambium.RuleCodeDataPath {
			t.Errorf("path %q error = %v, want RuleCodeDataPath", badPath, err)
		}
	}

	update, err := gnmi.JSONIETFAtomicUpdateTree(tree, "/gnmi-opt:top", datatree.SerializeOptions{
		WithDefaults: datatree.WithDefaultsReportAll,
	})
	if err != nil {
		t.Fatalf("WithDefaultsReportAll update: %v", err)
	}
	if !strings.Contains(string(update.Value), `"enabled":true`) {
		t.Fatalf("WithDefaultsReportAll value = %s, want enabled:true", update.Value)
	}
}

func loadGNMIOrderedAtomicTree(t *testing.T) (tree *datatree.Tree, conf string) {
	t.Helper()
	conf = findConformancePure(t)
	moduleDir := filepath.Join(conf, "fixtures", "gnmi-ordered-atomic", "module")
	inputPath := filepath.Join(conf, "fixtures", "gnmi-ordered-atomic", "input.xml")

	b, err := cambium.NewContextBuilder(cambium.ContextFlags{})
	if err != nil {
		t.Fatalf("NewContextBuilder: %v", err)
	}
	if err := b.SearchPath(moduleDir); err != nil {
		t.Fatalf("SearchPath: %v", err)
	}
	if err := b.LoadModule("gnmi-ordered-atomic", nil, nil); err != nil {
		t.Fatalf("LoadModule: %v", err)
	}
	ctx, err := b.Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	mod, err := ctx.Schema("gnmi-ordered-atomic")
	if err != nil {
		t.Fatalf("Schema: %v", err)
	}
	input, err := os.ReadFile(inputPath)
	if err != nil {
		t.Fatalf("read input: %v", err)
	}
	tree, err = datatree.Parse(mod, datatree.FormatXML, input)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return tree, conf
}

func findConformancePure(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "conformance", "manifest.toml")); err == nil {
			return filepath.Join(dir, "conformance")
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("could not locate conformance/manifest.toml")
		}
		dir = parent
	}
}
