// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package cambium_test

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

const brokenPattern = `module wild {
 yang-version 1.1; namespace "urn:wild"; prefix w;
 revision 2024-01-01;
 // pattern "\*";
 typedef text { type string {
 pattern /* λ */ "\*" + "\*"; pattern '\*'; pattern "\\*";
 } }
}`

func correctedWildcard(t *testing.T, path string) cambium.CorrectedSource {
	t.Helper()
	s, err := cambium.CorrectSource(path, cambium.NormalizeWildcardEscapes())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestCorrectedSourceSnapshot(t *testing.T) {
	dir := t.TempDir()
	path := catalogSource(t, dir, "alias.yang", strings.ReplaceAll(brokenPattern, "\n", "\r\n"))
	s := correctedWildcard(t, path)
	if s.Name() != "wild" || s.Revision() != "2024-01-01" || strings.Count(s.Text(), `"\\*"`) != 3 || !strings.Contains(s.Text(), `// pattern "\*";`) {
		t.Fatalf("unexpected snapshot %q", s.Text())
	}
	if _, err := cambium.CorrectSource(catalogSource(t, dir, "clean.yang", s.Text()), cambium.NormalizeWildcardEscapes()); !errors.Is(err, cambium.ErrStaleCorrection) {
		t.Fatalf("stale escape: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	for _, how := range []string{"import", "name", "path"} {
		t.Run(how, func(t *testing.T) {
			b := catalogBuilder(t)
			if err := b.RegisterCorrectedSources(s); err != nil {
				t.Fatal(err)
			}
			if c, err := b.Build(); c != nil || !errors.Is(err, cambium.ErrStaleCorrection) {
				t.Fatalf("unused: %v %v", c, err)
			}
			var err error
			switch how {
			case "import":
				err = b.LoadModuleStr(`module use { yang-version 1.1; namespace "urn:use"; prefix u; import wild {prefix w; revision-date 2024-01-01;} leaf x { type w:text; }}`)
			case "name":
				err = b.LoadModule("wild", nil, nil)
			case "path":
				err = b.LoadModuleFromPath(path)
			}
			if err != nil {
				t.Fatal(err)
			}
			c, err := b.Build()
			if err != nil {
				t.Fatal(err)
			}
			report := c.LoadReport()
			c.Close()
			edits := report.SourceRewrites()
			if len(edits) != 2 {
				t.Fatalf("rewrites = %v", edits)
			}
			for _, e := range edits {
				if e.File != path || e.Line != 6 || e.Name == "" || e.Before != `\*` || e.After != `\\*` {
					t.Errorf("rewrite = %+v", e)
				}
			}
			edits[0].Line = 0
			if report.SourceRewrites()[0].Line != 6 || s.SourceRewrites()[0].Line != 6 {
				t.Fatal("report aliases source")
			}
		})
	}
}

func TestDropDeviationByParsedTarget(t *testing.T) {
	path := catalogSource(t, t.TempDir(), "dev.yang", `module dev {
 namespace "urn:dev"; prefix d;
 description 'deviation /d:x/d:y { deviate not-supported; }';
 d:example { deviation /d:x/d:y { deviate not-supported; } }
 deviation "/d:x" /* } */ + "/d:y" {
  description "quote } ; {"; deviate not-supported;
 } deviation /d:x/d:yes { deviate not-supported; }
}`)
	drop := cambium.DropDeviation("/d:x/d:y")
	s, err := cambium.CorrectSource(path, drop)
	if err != nil {
		t.Fatal(err)
	}
	got := s.SourceRewrites()
	if len(got) != 1 || got[0].Target != "/d:x/d:y" || got[0].Line != 5 || !strings.HasPrefix(got[0].Before, "deviation") || !strings.HasSuffix(got[0].Before, "}") {
		t.Fatalf("got %+v", got)
	}
	if strings.Count(s.Text(), "deviation") != 3 || strings.Count(s.Text(), "\n") != 7 || !strings.Contains(s.Text(), "/d:x/d:yes") {
		t.Fatalf("changed neighboring declarations: %q", s.Text())
	}
	if _, err := cambium.CorrectSource(path, drop, cambium.DropDeviation("/d:missing")); !errors.Is(err, cambium.ErrStaleCorrection) {
		t.Errorf("stale: %v", err)
	}
	for _, cs := range [][]cambium.SourceCorrection{{drop, drop}, {cambium.DropDeviation("")}, {cambium.DropDeviation("relative")}, {}, {{}}} {
		if _, err := cambium.CorrectSource(path, cs...); err == nil {
			t.Errorf("accepted invalid correction")
		}
	}
	dup := catalogSource(t, t.TempDir(), "dup.yang", `module dev { namespace "urn:dev"; prefix d; deviation /d:x/d:y {deviate not-supported;} deviation /d:x/d:y {deviate not-supported;} }`)
	if _, err := cambium.CorrectSource(dup, drop); err == nil {
		t.Fatal("ambiguous target accepted")
	}
}

func TestSourceNormalizerChecksEdits(t *testing.T) {
	path := catalogSource(t, t.TempDir(), "demo.yang", `module demo {namespace "urn:demo"; prefix d; description "bad";}`)
	normal := func(edits ...cambium.SourceEdit) cambium.SourceCorrection {
		return cambium.SourceNormalizer("repair", func(source string) ([]cambium.SourceEdit, error) { return edits, nil })
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	off := strings.Index(string(data), "bad")
	good := cambium.SourceEdit{Offset: off, Before: "bad", After: "good"}
	s, err := cambium.CorrectSource(path, normal(good))
	if err != nil || !strings.Contains(s.Text(), `"good"`) || s.SourceRewrites()[0].Name != "repair" {
		t.Fatalf("got %q %v", s.Text(), err)
	}
	if _, err := cambium.CorrectSource(path, normal()); !errors.Is(err, cambium.ErrStaleCorrection) {
		t.Errorf("missing stale: %v", err)
	}
	for _, c := range []cambium.SourceCorrection{
		normal(good, good), normal(cambium.SourceEdit{Offset: -1, Before: "bad"}), normal(cambium.SourceEdit{Offset: off, Before: "old"}),
		normal(cambium.SourceEdit{Offset: off, Before: "bad", After: "bad"}), normal(cambium.SourceEdit{Offset: off, Before: "bad", After: "\n"}),
		normal(cambium.SourceEdit{Offset: off, Before: "bad", After: "\x00"}), cambium.SourceNormalizer("nil", nil),
	} {
		if _, err := cambium.CorrectSource(path, c); err == nil {
			t.Error("invalid edit accepted")
		}
	}
}

func TestCorrectedSourceSelectionAndRollback(t *testing.T) {
	dir := t.TempDir()
	path := catalogSource(t, dir, "wild.yang", brokenPattern)
	s := correctedWildcard(t, path)
	b := catalogBuilder(t)
	if err := b.RegisterCorrectedSources(s, s); err == nil {
		t.Fatal("duplicate accepted")
	}
	if err := b.RegisterCorrectedSources(s); err != nil {
		t.Fatalf("partial registration: %v", err)
	}
	other := strings.Replace(strings.ReplaceAll(brokenPattern, `"\*"`, `"\\*"`), "2024-01-01", "2023-01-01", 1)
	alias := catalogSource(t, dir, "wild@2023-01-01.yang", other)
	if err := b.SearchPath(dir); err != nil {
		t.Fatal(err)
	}
	if err := b.RegisterSourcePaths(alias); err == nil {
		t.Fatal("conflicting registration allowed")
	}
	catalogSource(t, dir, "wild@2025-01-01.yang", strings.ReplaceAll(other, "2023-01-01", "2025-01-01"))
	if err := b.LoadModuleStr(`module pinned {namespace "urn:pinned";prefix p;import wild {prefix w;revision-date 2023-01-01;} }`); err == nil {
		t.Fatal("pinned import bypassed correction")
	}
	pin := "2023-01-01"
	if err := b.LoadModule("wild", &pin, nil); err == nil {
		t.Fatal("pin fell back to disk")
	}
	if err := b.LoadModuleFromPath(alias); err == nil {
		t.Fatal("different source for corrected name accepted")
	}
	if err := b.LoadModuleStr(other); err == nil {
		t.Fatal("string bypassed correction")
	}
	err := b.LoadModuleStr(`module use {yang-version 1.1; namespace "urn:use";prefix u;import wild {prefix w;} import missing {prefix m;} }`)
	if err == nil {
		t.Fatal("missing import accepted")
	}
	if ctx, err := b.Build(); ctx != nil || !errors.Is(err, cambium.ErrStaleCorrection) {
		t.Fatalf("failed load contributed rewrites: %v", err)
	}
	if err := b.LoadModuleStr(`module latest {namespace "urn:latest"; prefix l; import wild {prefix w;} leaf x {type w:text;} }`); err != nil {
		t.Fatal(err)
	}
	if err := b.LoadModule("wild", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := b.RegisterCorrectedSources(s); err == nil {
		t.Fatal("late registration accepted")
	}
	ctx, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	defer ctx.Close()
	if n := len(ctx.LoadReport().SourceRewrites()); n != 2 {
		t.Fatalf("got %d rewrites", n)
	}
}

func TestCorrectedSourceDefersPatternPolicy(t *testing.T) {
	dir := t.TempDir()
	file := catalogSource(t, dir, "mixed.yang", `module mixed {
 yang-version 1.1; namespace "urn:mixed"; prefix m;
 leaf x {type string {pattern "\*"; pattern "\d+";}}
}`)
	s := correctedWildcard(t, file)
	for _, mode := range []cambium.ValidationMode{cambium.ValidationStrict, cambium.ValidationVendorCompatible} {
		b := catalogBuilder(t)
		if err := b.SetValidationMode(mode); err != nil {
			t.Fatal(err)
		}
		if err := b.RegisterCorrectedSources(s); err != nil {
			t.Fatal(err)
		}
		err := b.LoadModule("mixed", nil, nil)
		if mode == cambium.ValidationStrict {
			if err == nil || !strings.Contains(err.Error(), `invalid escape sequence: \d`) {
				t.Fatalf("strict loader: %v", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		ctx, err := b.Build()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(ctx.Close)
		if r := ctx.LoadReport(); len(r.Warnings) != 1 || len(r.SourceRewrites()) != 1 {
			t.Fatalf("warnings %v, rewrites %v", r.Warnings, r.SourceRewrites())
		}
	}
}

func TestCorrectedDeviationEffects(t *testing.T) {
	dir := t.TempDir()
	catalogSource(t, dir, "base.yang", `module base { namespace "urn:base"; prefix b;
 leaf x {type string;} leaf y {type string;} leaf z {type string;}
}`)
	const src = `module dev {
 namespace "urn:dev"; prefix d; import base {prefix b;}
 deviation /b:x {deviate replace {type string {pattern "\d+";}}}
 deviation /b:y {deviate not-supported;}
 deviation /b:z {deviate not-supported;}
}`
	file := catalogSource(t, dir, "dev.yang", src)
	s, err := cambium.CorrectSource(file, cambium.DropDeviation("/b:z"), cambium.DropDeviation("/b:x"))
	if err != nil {
		t.Fatal(err)
	}
	got := s.SourceRewrites()
	if len(got) != 2 || got[0].Line != 3 || got[1].Line != 5 || got[0].Offset != strings.Index(src, "deviation") || got[1].Offset != strings.LastIndex(src, "deviation") {
		t.Fatalf("applied edits: %+v", got)
	}
	b := catalogBuilder(t)
	if err := b.SearchPath(dir); err != nil {
		t.Fatal(err)
	}
	if err := b.RegisterCorrectedSources(s); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"base", "dev"} {
		if err := b.LoadModule(name, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	ctx, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	defer ctx.Close()
	m, ok := ctx.GetModule("base", nil)
	if !ok {
		t.Fatal("base missing")
	}
	for _, leaf := range []string{"x", "y", "z"} {
		_, err := m.FindPath("/base:" + leaf)
		if (err != nil) != (leaf == "y") {
			t.Fatalf("leaf %s: %v", leaf, err)
		}
	}
}

func TestSourceNormalizersCancel(t *testing.T) {
	path := catalogSource(t, t.TempDir(), "demo.yang", `module demo {namespace "urn:demo";prefix d;description "abc";}`)
	rule := func(before, after string) cambium.SourceCorrection {
		return cambium.SourceNormalizer(before, func(src string) ([]cambium.SourceEdit, error) {
			return []cambium.SourceEdit{{Offset: strings.Index(src, before), Before: before, After: after}}, nil
		})
	}
	if _, err := cambium.CorrectSource(path, rule("abc", "def"), rule("def", "abc")); !errors.Is(err, cambium.ErrStaleCorrection) {
		t.Fatalf("cancelling edits: %v", err)
	}
}
