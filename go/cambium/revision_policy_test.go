// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package cambium_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

func TestRevisionPolicyDates(t *testing.T) {
	duplicate := cambium.RevisionPolicy{AllowDuplicateDates: true}
	outOfOrder := cambium.RevisionPolicy{AllowOutOfOrderDates: true}
	for _, tc := range []struct {
		name, second, warning string
		policy                cambium.RevisionPolicy
		allow                 bool
	}{
		{"duplicate allowed", "2024-01-01", "duplicate revision", duplicate, true},
		{"duplicate rejected", "2024-01-01", "duplicate revision", outOfOrder, false},
		{"order allowed", "2025-01-01", "out of order", outOfOrder, true},
		{"order rejected", "2025-01-01", "out of order", duplicate, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := catalogBuilder(t)
			if err := b.SetRevisionPolicy(tc.policy); err != nil {
				t.Fatal(err)
			}
			err := b.LoadModuleStr(`module history {
  namespace "urn:history"; prefix h;
  revision 2024-01-01 { description "first"; }
  revision ` + tc.second + ` { description "second"; }
}`)
			if !tc.allow {
				if err == nil || !strings.Contains(err.Error(), tc.warning) {
					t.Fatalf("LoadModuleStr error = %v, want %q", err, tc.warning)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			ctx, err := b.Build()
			if err != nil {
				t.Fatal(err)
			}
			defer ctx.Close()
			mod, err := ctx.SchemaRevision("history", tc.second)
			if err != nil {
				t.Fatal(err)
			}
			revs := mod.Revisions()
			if len(revs) != 2 || revs[0].Date() != "2024-01-01" || revs[1].Date() != tc.second {
				t.Fatalf("revision declarations = %v", revs)
			}
			for i, want := range []string{"first", "second"} {
				if got, ok := revs[i].Description(); !ok || got != want {
					t.Errorf("revision[%d] description = %q, want %q", i, got, want)
				}
			}
			warnings := ctx.LoadReport().Warnings
			if len(warnings) != 1 {
				t.Fatalf("warnings = %+v, want one", warnings)
			}
			w := warnings[0]
			if w.Kind != cambium.DiagnosticSemanticSchemaError || w.Code != cambium.RuleCodeContext ||
				w.Module != "history" || !strings.Contains(w.Message, tc.warning) || !strings.Contains(w.Message, tc.second) ||
				w.Source.Line != 4 || w.Source.Column != 3 || len(w.Related) != 1 || w.Related[0].Line != 3 || w.Related[0].Column != 3 {
				t.Fatalf("unexpected revision diagnostic: %+v", w)
			}
		})
	}
}

func TestRevisionPolicyPreservesStrictErrors(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"invalid calendar date", "revision 2025-02-29;", "invalid revision"},
		{"duplicate metadata", "revision 2024-01-01 { description a; description b; }", "duplicate description"},
		{"invalid metadata", "revision 2024-01-01 { status current; }", "not valid under revision"},
		{"placement", "container top; revision 2024-01-01;", "is out of order"},
		{"pattern escape", `leaf x { type string { pattern "\*"; } }`, "escape"},
		{"missing import", "import misspelled { prefix m; }", `module "misspelled" not found`},
		{"malformed import", `import "bad name" { prefix b; }`, "invalid identifier"},
		{"invalid dependency date", "import dep { prefix d; revision-date 2024-13-01; }", "invalid revision-date"},
		{"repeated dependency pin", "include sub { revision-date 2024-01-01; revision-date 2024-01-01; }", "duplicate revision-date"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := catalogBuilder(t)
			if err := b.SetRevisionPolicy(cambium.RevisionPolicy{AllowDuplicateDates: true, AllowOutOfOrderDates: true}); err != nil {
				t.Fatal(err)
			}
			err := b.LoadModuleStr(`module history { yang-version 1.1; namespace "urn:history"; prefix h; ` + tc.body + "}")
			if err == nil || !strings.Contains(err.Error(), tc.want) || cambium.DiagnosticFromError(err).Code != cambium.RuleCodeContext {
				t.Fatalf("LoadModuleStr error = %v, want context error containing %q", err, tc.want)
			}
		})
	}
}

func TestRevisionPolicyPinnedDependencies(t *testing.T) {
	const date = "2025-01-01"
	const revisions = "revision 2024-01-01; revision 2025-01-01; revision 2025-01-01;"
	for _, lookup := range []string{"search", "plain", "recursive", "catalog"} {
		t.Run(lookup, func(t *testing.T) {
			dir := t.TempDir()
			suffix := "@" + date + ".yang"
			if lookup == "plain" {
				suffix = ".yang"
			}
			paths := []string{
				catalogSource(t, dir, "part"+suffix, "submodule part { belongs-to dep { prefix d; } "+revisions+"}"),
				catalogSource(t, dir, "dep"+suffix, `module dep { namespace "urn:dep"; prefix d;
					include part { revision-date 2025-01-01; } `+revisions+"}"),
			}
			root := catalogSource(t, dir, "root.yang", `module root { namespace "urn:root"; prefix r; import dep { prefix d; revision-date 2025-01-01; } }`)
			b := catalogBuilder(t)
			if err := b.SetRevisionPolicy(cambium.RevisionPolicy{AllowDuplicateDates: true, AllowOutOfOrderDates: true}); err != nil {
				t.Fatal(err)
			}
			switch lookup {
			case "catalog":
				if err := b.RegisterSourcePaths(paths...); err != nil {
					t.Fatal(err)
				}
			case "recursive":
				if err := b.SearchPath(filepath.Join(filepath.Dir(dir), "...")); err != nil {
					t.Fatal(err)
				}
			case "search", "plain":
				if err := b.SearchPath(dir); err != nil {
					t.Fatal(err)
				}
			}
			if err := b.LoadModuleFromPath(root); err != nil {
				t.Fatal(err)
			}
			ctx, err := b.Build()
			if err != nil {
				t.Fatal(err)
			}
			defer ctx.Close()
			r := ctx.LoadReport()
			if len(r.TransitiveImports) != 1 || r.TransitiveImports[0].Revision != date ||
				len(r.IncludedSubmodules) != 1 || r.IncludedSubmodules[0].Revision != date {
				t.Fatalf("unexpected pinned dependencies: %+v, %+v", r.TransitiveImports, r.IncludedSubmodules)
			}
			if len(r.Warnings) != 4 || len(r.OmittedContent()) != 0 {
				t.Fatalf("warnings = %+v, want two revision warnings per dependency", r.Warnings)
			}
			for _, name := range []string{"dep", "part"} {
				for _, want := range []string{"duplicate revision", "out of order revision"} {
					if !diagnosticContains(r.Warnings, name, want) {
						t.Errorf("%s missing %s warning", name, want)
					}
				}
			}
			if err := b.SetRevisionPolicy(cambium.RevisionPolicy{}); err == nil {
				t.Fatal("built context accepted a policy change")
			}
		})
	}
}

func TestRevisionPolicyRequiresLatestFilenameDate(t *testing.T) {
	b := catalogBuilder(t)
	if err := b.SetRevisionPolicy(cambium.RevisionPolicy{AllowDuplicateDates: true, AllowOutOfOrderDates: true}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	old := "2024-01-01"
	catalogSource(t, dir, "history@"+old+".yang", `module history { namespace "urn:history"; prefix h;
		revision 2024-01-01; revision 2025-01-01; revision 2025-01-01; }`)
	catalogSource(t, dir, "history.yang", `module history { namespace "urn:history"; prefix h; revision 2024-01-01; }`)
	if err := b.SearchPath(dir); err != nil {
		t.Fatal(err)
	}
	if err := b.LoadModule("history", &old, nil); err == nil || !strings.Contains(err.Error(), "does not declare filename revision") {
		t.Fatalf("pinned historical filename error = %v", err)
	}
	ctx, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	defer ctx.Close()
	if r := ctx.LoadReport(); len(r.Warnings) != 0 || len(r.RequestedModules) != 0 {
		t.Fatalf("failed lookup left warnings or modules: %+v", r)
	}
}
