// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyang

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const correctedCatalog = `module catalog {
  namespace "urn:catalog";
  prefix cat;
  include entries;
  revision 2025-01-01;
  typedef label { type enumeration { enum green; } }
  leaf from-memory { type string; }
}`

func writeSourceFixture(t *testing.T, dir, name, text string) {
	t.Helper()
	path := filepath.Join(dir, name+".yang")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCorrectedModuleSelection(t *testing.T) {
	dir := t.TempDir()
	writeSourceFixture(t, dir, "catalog@2026-01-01", `module catalog {
	  namespace "urn:catalog"; prefix cat; revision 2026-01-01; typedef label { type uint8; }
	}`)
	writeSourceFixture(t, dir, "catalog@2025-01-01", `module catalog {
	  namespace "urn:catalog"; prefix cat; revision 2025-01-01; typedef label { type uint8; }
	}`)
	writeSourceFixture(t, dir, "entries", `submodule entries {
	  belongs-to catalog { prefix cat; } leaf from-submodule { type string; }
	}`)
	for _, tc := range []struct{ root, pin string }{
		{"unpinned", ""}, {"pinned", "revision-date 2025-01-01;"},
	} {
		writeSourceFixture(t, dir, tc.root, "module "+tc.root+` {
		  namespace "urn:`+tc.root+`"; prefix r; import catalog { prefix cat; `+tc.pin+` }
		  leaf item { type cat:label; default green; }
		}`)
	}
	source := ModuleSource{Name: "catalog", Revision: "2025-01-01", Text: correctedCatalog}
	for _, tc := range []struct {
		name  string
		roots []string
	}{
		{"direct", []string{"catalog", "unpinned"}},
		{"transitive", []string{"unpinned"}},
		{"pinned then latest", []string{"pinned", "unpinned", "catalog"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := LoadModulesWithSources([]string{dir}, tc.roots, false, []ModuleSource{source})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if tc.name == "transitive" {
				for _, m := range c.Modules() {
					if m.Name == "catalog" && m.IsImplemented {
						t.Fatal("a corrected import was implicitly implemented")
					}
				}
			} else {
				_, root, err := c.SchemaModule("catalog")
				if err != nil {
					t.Fatal(err)
				}
				if len(root.Children) != 2 {
					t.Fatalf("catalog should include its local and submodule leaves, got %v", root.Children)
				}
			}
			if err := c.LoadModule("catalog"); !errors.Is(err, ErrContextFrozen) {
				t.Fatalf("load after corrections = %v, want ErrContextFrozen", err)
			}
			if err := c.LoadModuleFromPath(filepath.Join(dir, "catalog@2026-01-01.yang")); !errors.Is(err, ErrContextFrozen) {
				t.Fatalf("path load after corrections = %v, want ErrContextFrozen", err)
			}
			tree, err := c.ParseData(FormatJSON, ParseOnly|ParseStrict, []byte(`{"unpinned:item":"green"}`))
			if err != nil {
				t.Fatal(err)
			}
			tree.Close()
		})
	}
}

func TestCorrectedModuleFailures(t *testing.T) {
	dir := t.TempDir()
	const valid = `module colors {
	  namespace "urn:colors"; prefix c; revision 2025-01-01; leaf a { type string; }
	}`
	writeSourceFixture(t, dir, "colors@2025-01-01", valid)
	writeSourceFixture(t, dir, "colors@2024-01-01", strings.ReplaceAll(valid, "2025", "2024"))
	writeSourceFixture(t, dir, "historical", `module historical {
	  namespace "urn:historical"; prefix h; import colors { prefix c; revision-date 2024-01-01; }
	}`)
	source := ModuleSource{"colors", "2025-01-01", valid}
	for _, tc := range []struct {
		name    string
		roots   []string
		sources []ModuleSource
		unused  bool
	}{
		{"unused", nil, []ModuleSource{source}, true},
		{"implemented builtin", []string{"yang"}, []ModuleSource{{Name: "yang", Text: "module yang {}"}}, true},
		{"imported builtin", []string{"ietf-inet-types"}, []ModuleSource{{Name: "ietf-inet-types", Text: "module ietf-inet-types {}"}}, true},
		{"duplicate", []string{"colors"}, []ModuleSource{source, source}, false},
		{"duplicate name different revision", []string{"colors"}, []ModuleSource{source, {"colors", "2024-01-01", strings.ReplaceAll(valid, "2025", "2024")}}, false},
		{"unmatched pin", []string{"colors", "historical"}, []ModuleSource{source}, false},
		{"invalid supplied text", []string{"colors"}, []ModuleSource{{"colors", "2025-01-01", "}"}}, false},
		{"invalid compiled schema", []string{"colors"}, []ModuleSource{{"colors", "2025-01-01", strings.ReplaceAll(valid, "type string", "type bad")}}, false},
		{"wrong name", []string{"colors"}, []ModuleSource{{"colors", "2025-01-01", strings.ReplaceAll(valid, "colors", "other")}}, false},
		{"wrong declared revision", []string{"colors"}, []ModuleSource{{"colors", "2024-01-01", valid}}, false},
		{"unexpected declared revision", []string{"colors"}, []ModuleSource{{"colors", "", valid}}, false},
		{"submodule", []string{"colors"}, []ModuleSource{{"colors", "2025-01-01", `submodule colors { belongs-to elsewhere { prefix e; } }`}}, false},
		{"NUL text", []string{"colors"}, []ModuleSource{{"colors", "2025-01-01", valid + "\x00junk"}}, false},
		{"NUL name", []string{"colors"}, []ModuleSource{{"colors\x00junk", "2025-01-01", valid}}, false},
		{"NUL revision", []string{"colors"}, []ModuleSource{{"colors", "2025-01-01\x00junk", valid}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := LoadModulesWithSources([]string{dir}, tc.roots, false, tc.sources)
			if c != nil {
				c.Close()
				t.Fatal("received a context from a failed batch")
			}
			if err == nil || errors.Is(err, ErrUnusedSource) != tc.unused {
				t.Fatalf("load error = %v, want error with unused=%v", err, tc.unused)
			}
		})
	}

	// A failed correction batch cannot affect an independent ordinary load.
	c, err := LoadModulesWithSources([]string{dir}, nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.LoadModule("historical"); err != nil {
		t.Fatal(err)
	}
}

func TestCorrectedModulesAreContextLocal(t *testing.T) {
	// Both contexts resolve the same names from different in-memory sources.
	// Each root also imports another corrected module before its own callback
	// data can be released.
	for _, color := range []string{"red", "blue"} {
		t.Run(color, func(t *testing.T) {
			t.Parallel()
			sources := []ModuleSource{
				{Name: "palette", Text: `module palette {
					namespace "urn:palette"; prefix p;
					import colors { prefix c; }
					leaf chosen { type c:color; default ` + color + `; }
				}`},
				{Name: "colors", Text: `module colors {
					namespace "urn:colors"; prefix c;
					typedef color { type enumeration { enum ` + color + `; } }
				}`},
			}
			c, err := LoadModulesWithSources(nil, []string{"palette"}, false, sources)
			if err != nil {
				t.Fatal(err)
			}
			tree, err := c.ParseData(FormatJSON, ParseOnly|ParseStrict, []byte(`{"palette:chosen":"`+color+`"}`))
			c.Close()
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Close()
			got, err := tree.Serialize(FormatJSON, PrintShrink|PrintWithSiblings)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != `{"palette:chosen":"`+color+`"}` {
				t.Fatalf("serialized after context close = %s", got)
			}
		})
	}
}
