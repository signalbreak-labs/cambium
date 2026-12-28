// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package cambium_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

const ietfYangMetadataSrc = `module ietf-yang-metadata {
  yang-version 1.1;
  namespace "urn:ietf:params:xml:ns:yang:ietf-yang-metadata";
  prefix md;
  revision 2016-08-05;

  extension annotation {
    argument name {
      yin-element true;
    }
  }
}`

func buildAnnotationModule(t *testing.T, sources []string, root string, features map[string][]string) cambium.Module {
	t.Helper()
	b, err := cambium.NewContextBuilder(cambium.ContextFlags{})
	if err != nil {
		t.Fatalf("NewContextBuilder: %v", err)
	}
	for mod, fs := range features {
		if err := b.SetFeatures(mod, fs); err != nil {
			t.Fatalf("SetFeatures(%s): %v", mod, err)
		}
	}
	for _, src := range sources {
		if err := b.LoadModuleStr(src); err != nil {
			t.Fatalf("LoadModuleStr: %v", err)
		}
	}
	ctx, err := b.Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	t.Cleanup(ctx.Close)
	mod, err := ctx.Schema(root)
	if err != nil {
		t.Fatalf("Schema(%s): %v", root, err)
	}
	return mod
}

func TestAnnotationDefinitions(t *testing.T) {
	const otherSrc = `module other {
  yang-version 1.1;
  namespace "urn:other";
  prefix o;
  identity base;
  identity red { base base; }
}`
	const demoSrc = `module demo {
  yang-version 1.1;
  namespace "urn:demo";
  prefix d;

  import ietf-yang-metadata { prefix md; }
  import other { prefix o; }

  feature extra;

  typedef code {
    type uint16 { range "1..100"; }
  }

  md:annotation note {
    type string;
    units "bytes";
    description "free text note";
    reference "RFC 7952";
    status deprecated;
  }

  md:annotation count {
    type uint8;
  }

  md:annotation code-ann {
    type code;
  }

  md:annotation kind {
    type identityref { base o:base; }
  }

  md:annotation choice-val {
    type union {
      type uint8;
      type string;
    }
  }

  md:annotation ref {
    type leafref { path "/d:top/d:name"; }
  }

  md:annotation gated-off {
    if-feature extra;
    type string;
  }

  container top {
    leaf name { type string; }
  }
}`

	mod := buildAnnotationModule(t, []string{ietfYangMetadataSrc, otherSrc, demoSrc}, "demo", nil)

	defs := mod.AnnotationDefinitions()
	wantNames := []string{"note", "count", "code-ann", "kind", "choice-val", "ref"}
	if len(defs) != len(wantNames) {
		t.Fatalf("len(AnnotationDefinitions()) = %d, want %d", len(defs), len(wantNames))
	}
	for i, want := range wantNames {
		if defs[i].Name() != want {
			t.Errorf("defs[%d].Name() = %q, want %q", i, defs[i].Name(), want)
		}
		if defs[i].Module() != mod {
			t.Errorf("defs[%d].Module() = %q, want %q", i, defs[i].Module().Name(), mod.Name())
		}
	}

	note, ok := mod.AnnotationDefinition("note")
	if !ok {
		t.Fatal("AnnotationDefinition(note) missing")
	}
	if units, ok := note.Units(); !ok || units != "bytes" {
		t.Errorf("note.Units() = (%q, %v), want (bytes, true)", units, ok)
	}
	if desc, ok := note.Description(); !ok || desc != "free text note" {
		t.Errorf("note.Description() = (%q, %v), want (free text note, true)", desc, ok)
	}
	if ref, ok := note.Reference(); !ok || ref != "RFC 7952" {
		t.Errorf("note.Reference() = (%q, %v), want (RFC 7952, true)", ref, ok)
	}
	if note.Status() != cambium.StatusDeprecated {
		t.Errorf("note.Status() = %v, want StatusDeprecated", note.Status())
	}

	count, ok := mod.AnnotationDefinition("count")
	if !ok {
		t.Fatal("AnnotationDefinition(count) missing")
	}
	if ti, ok := count.Type(); !ok || ti.Base() != cambium.BaseTypeUint8 {
		t.Errorf("count.Type() = (%v, %v), want BaseTypeUint8", ti.Base(), ok)
	}
	if count.Status() != cambium.StatusCurrent {
		t.Errorf("count.Status() = %v, want StatusCurrent", count.Status())
	}

	codeAnn, ok := mod.AnnotationDefinition("code-ann")
	if !ok {
		t.Fatal("AnnotationDefinition(code-ann) missing")
	}
	if ti, ok := codeAnn.Type(); !ok || ti.Base() != cambium.BaseTypeUint16 {
		t.Errorf("codeAnn.Type() = (%v, %v), want BaseTypeUint16", ti.Base(), ok)
	}

	kindAnn, ok := mod.AnnotationDefinition("kind")
	if !ok {
		t.Fatal("AnnotationDefinition(kind) missing")
	}
	if ti, ok := kindAnn.Type(); !ok || ti.Base() != cambium.BaseTypeIdentityRef {
		t.Errorf("kindAnn.Type() = (%v, %v), want BaseTypeIdentityRef", ti.Base(), ok)
	}

	unionAnn, ok := mod.AnnotationDefinition("choice-val")
	if !ok {
		t.Fatal("AnnotationDefinition(choice-val) missing")
	}
	if ti, ok := unionAnn.Type(); !ok || ti.Base() != cambium.BaseTypeUnion {
		t.Errorf("unionAnn.Type() = (%v, %v), want BaseTypeUnion", ti.Base(), ok)
	}

	refAnn, ok := mod.AnnotationDefinition("ref")
	if !ok {
		t.Fatal("AnnotationDefinition(ref) missing")
	}
	if ti, ok := refAnn.Type(); !ok || ti.Base() != cambium.BaseTypeLeafRef {
		t.Errorf("refAnn.Type() = (%v, %v), want BaseTypeLeafRef", ti.Base(), ok)
	}

	if _, ok := mod.AnnotationDefinition("gated-off"); ok {
		t.Error("gated-off annotation should be excluded when feature extra is disabled")
	}

	modEnabled := buildAnnotationModule(t, []string{ietfYangMetadataSrc, otherSrc, demoSrc}, "demo", map[string][]string{"demo": {"extra"}})
	gated, ok := modEnabled.AnnotationDefinition("gated-off")
	if !ok {
		t.Fatal("gated-off annotation should be present when feature extra is enabled")
	}
	if got := gated.IfFeatures(); len(got) != 1 || got[0] != "extra" {
		t.Errorf("gated.IfFeatures() = %v, want [extra]", got)
	}
}

func TestAnnotationDefinitionsSubmodule(t *testing.T) {
	const otherSrc = `module other {
  yang-version 1.1;
  namespace "urn:other";
  prefix o;
  typedef label { type string { length "1..10"; } }
  identity base;
  identity item { base base; }
}`
	const mainSrc = `module parent {
  yang-version 1.1;
  namespace "urn:parent";
  prefix p;
  import ietf-yang-metadata { prefix md; }
  include child;

  md:annotation first { type string; }
}`
	const subSrc = `submodule child {
  yang-version 1.1;
  belongs-to parent { prefix p; }
  import ietf-yang-metadata { prefix md; }
  import other { prefix o; }

  md:annotation sub-label { type o:label; }
  md:annotation sub-id { type identityref { base o:base; } }
}`

	b, err := cambium.NewContextBuilder(cambium.ContextFlags{})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, src := range map[string]string{
		"ietf-yang-metadata.yang": ietfYangMetadataSrc,
		"other.yang":              otherSrc,
		"parent.yang":             mainSrc,
		"child.yang":              subSrc,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.SearchPath(dir); err != nil {
		t.Fatal(err)
	}
	if err := b.LoadModule("parent", nil, nil); err != nil {
		t.Fatal(err)
	}
	ctx, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	defer ctx.Close()
	mod, err := ctx.Schema("parent")
	if err != nil {
		t.Fatal(err)
	}

	defs := mod.AnnotationDefinitions()
	want := []string{"sub-label", "sub-id", "first"}
	if len(defs) != len(want) {
		t.Fatalf("len(AnnotationDefinitions()) = %d (%v), want %v", len(defs), defs, want)
	}
	for i, name := range want {
		if defs[i].Name() != name {
			t.Errorf("defs[%d].Name() = %q, want %q", i, defs[i].Name(), name)
		}
	}
	subLabel, ok := mod.AnnotationDefinition("sub-label")
	if !ok {
		t.Fatal("missing sub-label")
	}
	if ti, ok := subLabel.Type(); !ok || ti.Base() != cambium.BaseTypeString {
		t.Errorf("sub-label.Type() = (%v, %v), want BaseTypeString", ti.Base(), ok)
	}
	subID, ok := mod.AnnotationDefinition("sub-id")
	if !ok {
		t.Fatal("missing sub-id")
	}
	if ti, ok := subID.Type(); !ok || ti.Base() != cambium.BaseTypeIdentityRef {
		t.Errorf("sub-id.Type() = (%v, %v), want BaseTypeIdentityRef", ti.Base(), ok)
	}
}

func TestAnnotationDefinitionZeroValues(t *testing.T) {
	var zeroDef cambium.AnnotationDefinition
	if zeroDef.Name() != "" {
		t.Errorf("Name = %q, want empty", zeroDef.Name())
	}
	if zeroDef.Module() != (cambium.Module{}) {
		t.Errorf("Module = %v, want zero", zeroDef.Module())
	}
	if _, ok := zeroDef.Type(); ok {
		t.Error("Type() ok = true on zero value")
	}
	if _, ok := zeroDef.Units(); ok {
		t.Error("Units() ok = true on zero value")
	}
	if _, ok := zeroDef.Description(); ok {
		t.Error("Description() ok = true on zero value")
	}
	if _, ok := zeroDef.Reference(); ok {
		t.Error("Reference() ok = true on zero value")
	}
	if zeroDef.Status() != cambium.StatusCurrent {
		t.Errorf("Status() = %v, want StatusCurrent", zeroDef.Status())
	}
	if len(zeroDef.IfFeatures()) != 0 {
		t.Errorf("IfFeatures() = %v, want empty", zeroDef.IfFeatures())
	}

	var zeroMod cambium.Module
	if len(zeroMod.AnnotationDefinitions()) != 0 {
		t.Errorf("zeroMod.AnnotationDefinitions() = %v, want empty", zeroMod.AnnotationDefinitions())
	}
	if _, ok := zeroMod.AnnotationDefinition("x"); ok {
		t.Error("zeroMod.AnnotationDefinition() ok = true on zero value")
	}
}
