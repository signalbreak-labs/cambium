// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cambium "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

func writeParseModeModule(t *testing.T) string {
	t.Helper()
	dir := filepath.Join("..", "..", "target", "tests", "parse-mode", "modules")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "parse-mode-demo.yang")
	yang := `module parse-mode-demo {
    namespace "urn:parse-mode";
    prefix pmd;
    yang-version 1.1;
    revision 2026-06-14;

    leaf config-value {
        type string;
    }
    leaf state-value {
        config false;
        type string;
    }
}
`
	if err := os.WriteFile(path, []byte(yang), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func parseModeContext(t *testing.T) *cambium.Context {
	t.Helper()
	dir := writeParseModeModule(t)
	ctx, err := cambium.NewContext()
	if err != nil {
		t.Fatal(err)
	}
	if err := ctx.SetSearchPath(dir); err != nil {
		t.Fatal(err)
	}
	if err := ctx.LoadModule("parse-mode-demo"); err != nil {
		t.Fatal(err)
	}
	return ctx
}

func TestParseModeStrictRejectsUnknown(t *testing.T) {
	ctx := parseModeContext(t)
	defer ctx.Close()

	xml := []byte(`<config-value xmlns="urn:parse-mode">cfg</config-value>
<unknown xmlns="urn:parse-mode">x</unknown>`)
	_, err := ctx.Parse(cambium.FormatXML, cambium.ParseMode{Strict: true}, xml)
	if err == nil {
		t.Fatal("expected strict parse to reject unknown node")
	}
	var ce *cambium.Error
	if !errors.As(err, &ce) || ce.RuleCode() != cambium.RuleCodeParse {
		t.Fatalf("want E0002 parse error, got %v", err)
	}
}

func TestParseModeStrictAllowsKnownState(t *testing.T) {
	ctx := parseModeContext(t)
	defer ctx.Close()

	xml := []byte(`<config-value xmlns="urn:parse-mode">cfg</config-value>
<state-value xmlns="urn:parse-mode">st</state-value>`)
	tree, err := ctx.Parse(cambium.FormatXML, cambium.ParseMode{Strict: true}, xml)
	if err != nil {
		t.Fatalf("strict parse failed: %v", err)
	}
	defer tree.Close()
	// Full data-tree navigation is Slice 3; use serialization as an existence oracle.
	out, err := tree.Serialize(cambium.FormatXML, cambium.DefaultSerializeFlags())
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if !contains(s, "config-value") || !contains(s, "state-value") {
		t.Fatalf("known state data was dropped: %s", s)
	}
}

func TestParseModeNoStateForbidsState(t *testing.T) {
	ctx := parseModeContext(t)
	defer ctx.Close()

	xml := []byte(`<config-value xmlns="urn:parse-mode">cfg</config-value>
<state-value xmlns="urn:parse-mode">st</state-value>`)
	_, err := ctx.Parse(cambium.FormatXML, cambium.ParseMode{NoState: true}, xml)
	if err == nil {
		t.Fatal("expected no_state parse to reject state data")
	}
	var ce *cambium.Error
	if !errors.As(err, &ce) || ce.RuleCode() != cambium.RuleCodeParse {
		t.Fatalf("want E0002 parse error, got %v", err)
	}
}

func TestParseModeComposeStrictNoState(t *testing.T) {
	ctx := parseModeContext(t)
	defer ctx.Close()

	xml := []byte(`<config-value xmlns="urn:parse-mode">cfg</config-value>
<state-value xmlns="urn:parse-mode">st</state-value>`)
	_, err := ctx.Parse(cambium.FormatXML, cambium.ParseMode{Strict: true, NoState: true}, xml)
	if err == nil {
		t.Fatal("expected strict+no_state parse to reject state data")
	}
	var ce *cambium.Error
	if !errors.As(err, &ce) || ce.RuleCode() != cambium.RuleCodeParse {
		t.Fatalf("want E0002 parse error, got %v", err)
	}
}

func TestParseModeStrictOpaqueRejected(t *testing.T) {
	ctx := parseModeContext(t)
	defer ctx.Close()

	xml := []byte(`<config-value xmlns="urn:parse-mode">cfg</config-value>`)
	_, err := ctx.Parse(cambium.FormatXML, cambium.ParseMode{Strict: true, Opaque: true}, xml)
	if err == nil {
		t.Fatal("expected strict+opaque combination to be rejected before parsing")
	}
	var ce *cambium.Error
	if !errors.As(err, &ce) || ce.RuleCode() != cambium.RuleCodeParse {
		t.Fatalf("want E0002 parse error, got %v", err)
	}
	if !contains(err.Error(), "mutually exclusive") {
		t.Fatalf("error should mention mutually exclusive, got %v", err)
	}
}

func contains(s, substr string) bool {
	return strings.Contains(s, substr)
}

func TestParseModeNoStateValidation(t *testing.T) {
	dir := t.TempDir()
	schema := `module no-state-validation {
  yang-version 1.1;
  namespace "urn:no-state-validation";
  prefix nsv;
  leaf top-status { config false; type string; default "up"; }
  container root {
    leaf name { type string; mandatory true; }
    container state {
      config false;
      leaf type { type string; mandatory true; }
      leaf status { type string; default "up"; }
    }
  }
}`
	if err := os.WriteFile(filepath.Join(dir, "no-state-validation.yang"), []byte(schema), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, err := cambium.NewContext()
	if err != nil {
		t.Fatal(err)
	}
	defer ctx.Close()
	if err := ctx.SetSearchPath(dir); err != nil {
		t.Fatal(err)
	}
	if err := ctx.LoadModule("no-state-validation"); err != nil {
		t.Fatal(err)
	}

	formats := []struct {
		name, valid, invalid, state string
		format                      cambium.Format
	}{
		{"json", `{"no-state-validation:root":{"name":"ok"}}`, `{"no-state-validation:root":{}}`, `{"no-state-validation:root":{"name":"ok","state":{"type":"up"}}}`, cambium.FormatJSONIETF},
		{"xml", `<root xmlns="urn:no-state-validation"><name>ok</name></root>`, `<root xmlns="urn:no-state-validation"/>`, `<root xmlns="urn:no-state-validation"><name>ok</name><state><type>up</type></state></root>`, cambium.FormatXML},
	}
	for _, f := range formats {
		t.Run(f.name, func(t *testing.T) {
			cases := []struct {
				name, data string
				mode       cambium.ParseMode
				wantErr    bool
			}{
				{"config only", f.valid, cambium.ParseMode{Strict: true, NoState: true}, false},
				{"missing config", f.invalid, cambium.ParseMode{Strict: true, NoState: true}, true},
				{"state forbidden", f.state, cambium.ParseMode{Strict: true, NoState: true}, true},
				{"parse only missing config", f.invalid, cambium.ParseMode{Strict: true, NoState: true, ParseOnly: true}, false},
				{"parse only state forbidden", f.state, cambium.ParseMode{Strict: true, NoState: true, ParseOnly: true}, true},
				{"state validation enabled", f.valid, cambium.ParseMode{Strict: true}, true},
				{"state allowed", f.state, cambium.ParseMode{Strict: true}, false},
			}
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					tree, err := ctx.Parse(f.format, tc.mode, []byte(tc.data))
					if err != nil {
						if !tc.wantErr {
							t.Fatalf("Parse: %v", err)
						}
						var ce *cambium.Error
						if !errors.As(err, &ce) || ce.RuleCode() != cambium.RuleCodeParse {
							t.Fatalf("want E0002 parse error, got %v", err)
						}
						return
					}
					defer tree.Close()
					if tc.wantErr {
						t.Fatal("expected parse error")
					}
				})
			}
			t.Run("separate validation", func(t *testing.T) {
				combined, err := ctx.Parse(f.format, cambium.ParseMode{Strict: true, NoState: true}, []byte(f.valid))
				if err != nil {
					t.Fatal(err)
				}
				defer combined.Close()
				tree, err := ctx.Parse(f.format, cambium.ParseMode{Strict: true, ParseOnly: true}, []byte(f.valid))
				if err != nil {
					t.Fatal(err)
				}
				defer tree.Close()
				if err := tree.Validate(cambium.ValidateMode{NoState: true}); err != nil {
					t.Fatalf("Validate: %v", err)
				}
				flags := cambium.DefaultSerializeFlags()
				flags.WithDefaults = cambium.WithDefaultsAll
				combinedData, err := combined.Serialize(f.format, flags)
				if err != nil {
					t.Fatal(err)
				}
				splitData, err := tree.Serialize(f.format, flags)
				if err != nil {
					t.Fatal(err)
				}
				if string(combinedData) != string(splitData) || strings.Contains(string(combinedData), "status") {
					t.Fatalf("combined = %s, separate = %s; want equal config-only output", combinedData, splitData)
				}
				lyb, err := combined.Serialize(cambium.FormatLYB, flags)
				if err != nil {
					t.Fatal(err)
				}
				round, err := ctx.Parse(cambium.FormatLYB, cambium.ParseMode{Strict: true, NoState: true}, lyb)
				if err != nil {
					t.Fatalf("Parse LYB: %v", err)
				}
				defer round.Close()
				roundData, err := round.Serialize(f.format, flags)
				if err != nil {
					t.Fatal(err)
				}
				if string(roundData) != string(combinedData) || strings.Contains(string(roundData), "status") {
					t.Fatalf("LYB round trip = %s, original = %s; want equal config-only output", roundData, combinedData)
				}
			})
		})
	}
}

func TestParseModeNoStateEmptyConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty-config.yang")
	module := `module empty-config {
  yang-version 1.1;
  namespace "urn:empty-config";
  prefix ec;
  list item {
    key "name";
    leaf name { type string; }
  }
  leaf top-status { config false; type string; default "up"; }
}`
	if err := os.WriteFile(path, []byte(module), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, err := cambium.NewContext()
	if err != nil {
		t.Fatal(err)
	}
	defer ctx.Close()
	if err := ctx.LoadModuleFromPath(path); err != nil {
		t.Fatal(err)
	}
	flags := cambium.DefaultSerializeFlags()
	flags.WithDefaults = cambium.WithDefaultsAll
	config := cambium.ParseMode{NoState: true}

	t.Run("empty datastore", func(t *testing.T) {
		tree, err := ctx.Parse(cambium.FormatJSONIETF, config, []byte(`{}`))
		if err != nil {
			t.Fatalf("Parse empty config: %v", err)
		}
		defer tree.Close()
		if err := tree.Validate(cambium.ValidateMode{NoState: true}); err != nil {
			t.Fatalf("Validate empty config: %v", err)
		}
		for _, tc := range []struct {
			format cambium.Format
			want   string
		}{
			{cambium.FormatJSONIETF, "{}\n"},
			{cambium.FormatXML, ""},
		} {
			data, err := tree.Serialize(tc.format, flags)
			if err != nil || string(data) != tc.want {
				t.Fatalf("Serialize(%v) = %q, %v; want %q", tc.format, data, err, tc.want)
			}
		}
		lyb, err := tree.Serialize(cambium.FormatLYB, flags)
		if err != nil {
			t.Fatal(err)
		}
		round, err := ctx.Parse(cambium.FormatLYB, config, lyb)
		if err != nil {
			t.Fatalf("Parse empty LYB: %v", err)
		}
		defer round.Close()
		snapshot, err := tree.Duplicate()
		if err != nil {
			t.Fatalf("Duplicate empty config: %v", err)
		}
		defer snapshot.Close()
		tree.Close()
		opts := cambium.DiffOpts{Defaults: true}
		diff, err := snapshot.Diff(round, opts)
		if err != nil {
			t.Fatalf("Diff empty trees: %v", err)
		}
		defer diff.Close()
		if !diff.IsEmpty() {
			t.Fatalf("empty round-trip diff: %v", diff.Edits())
		}

		full, err := ctx.Parse(cambium.FormatJSONIETF, config, []byte(`{"empty-config:item":[{"name":"one"}]}`))
		if err != nil {
			t.Fatal(err)
		}
		defer full.Close()
		edits, err := snapshot.Diff(full, opts)
		if err != nil {
			t.Fatalf("Diff config change: %v", err)
		}
		defer edits.Close()
		got := edits.Edits()
		if len(got) != 1 || got[0].Op() != cambium.DiffOpCreate || got[0].Path() != "/empty-config:item[name='one']" {
			t.Fatalf("want a single list entry creation, got %v", got)
		}
	})

	for _, origin := range []string{"parsed empty config", "NewData"} {
		t.Run(origin+" reads and mutations", func(t *testing.T) {
			var tree *cambium.DataTree
			if origin == "NewData" {
				tree = ctx.NewData()
			} else {
				var err error
				tree, err = ctx.Parse(cambium.FormatJSONIETF, config, []byte(`{}`))
				if err != nil {
					t.Fatal(err)
				}
			}
			defer tree.Close()
			const path = "/empty-config:item[name='one']"
			if roots, err := tree.RootNodes(); err != nil || !roots.IsEmpty() {
				t.Fatalf("RootNodes: %d nodes, %v", roots.Len(), err)
			}
			for _, xpath := range []string{"/empty-config:item", "/*", "/empty-config:unknown", path} {
				if set, err := tree.Select(xpath); err != nil || !set.IsEmpty() {
					t.Errorf("Select(%q): %d nodes, %v; want 0, nil", xpath, set.Len(), err)
				}
			}
			var ce *cambium.Error
			if _, err := tree.Select("/empty-config:item["); !errors.As(err, &ce) || ce.RuleCode() != cambium.RuleCodeDataPath {
				t.Errorf("Select malformed XPath: want E0006, got %v", err)
			}
			if _, err := tree.Get(path); !errors.As(err, &ce) || ce.RuleCode() != cambium.RuleCodeDataPath || !strings.Contains(err.Error(), path) {
				t.Errorf("Get missing path: want E0006 naming %s, got %v", path, err)
			}
			if _, ok := tree.TryGet(path); ok || tree.Exists(path) {
				t.Errorf("found missing path %s", path)
			}
			target, err := tree.Duplicate()
			if err != nil {
				t.Fatal(err)
			}
			defer target.Close()
			if _, err := tree.NewPath(path, nil, cambium.NewPathOpts{}); err != nil {
				t.Fatalf("NewPath: %v", err)
			}
			if err := tree.Merge(target, cambium.MergeOpts{}); err != nil {
				t.Fatalf("Merge empty source: %v", err)
			}
			if err := target.Merge(tree, cambium.MergeOpts{}); err != nil {
				t.Fatalf("Merge into empty target: %v", err)
			}
			if !tree.Exists(path) || !target.Exists(path) {
				t.Fatal("new item missing after merge")
			}
		})
	}

	t.Run("LYB with state", func(t *testing.T) {
		tree, err := ctx.Parse(cambium.FormatJSONIETF, cambium.ParseMode{}, []byte(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		defer tree.Close()
		state, err := tree.Get("/empty-config:top-status")
		if err != nil {
			t.Fatal(err)
		}
		if value, ok, err := state.ValueStr(); err != nil || !ok || value != "up" {
			t.Fatalf("state default = %q, %v, %v; want up", value, ok, err)
		}
		lyb, err := tree.Serialize(cambium.FormatLYB, flags)
		if err != nil {
			t.Fatal(err)
		}
		for _, parseOnly := range []bool{false, true} {
			mode := cambium.ParseMode{NoState: true, ParseOnly: parseOnly}
			parsed, err := ctx.Parse(cambium.FormatLYB, mode, lyb)
			if err == nil {
				parsed.Close()
				t.Fatalf("Parse(state LYB, ParseOnly=%t) succeeded", parseOnly)
			}
			var ce *cambium.Error
			if !errors.As(err, &ce) || ce.RuleCode() != cambium.RuleCodeParse {
				t.Fatalf("Parse(state LYB, ParseOnly=%t): want E0002, got %v", parseOnly, err)
			}
		}
	})
}
