// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package cambium_test

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

const selectBase = `module base {namespace "urn:base";prefix b;container config {list groups {key name; leaf name {type string;}}}}`
const selectPeer = `module peer {namespace "urn:peer";prefix p;import base {prefix r;}
 augment /r:config {uses group;} augment /r:config/r:groups {uses group;}
 grouping group {container ports {leaf number {type uint32;}}}}`
const selectSystem = `module sys {namespace "urn:sys";prefix s;import base {prefix b;}
 augment /b:config {container system {leaf name {type string;}}}}`
const selectPath = "/b:config/s:system"

func selectionBuilder(t *testing.T) (builder *cambium.ContextBuilder, dir string) {
	t.Helper()
	d := t.TempDir()
	catalogSource(t, d, "base.yang", selectBase)
	catalogSource(t, d, "peer.yang", selectPeer)
	catalogSource(t, d, "sys.yang", selectSystem)
	b := catalogBuilder(t)
	if err := b.SearchPath(d); err != nil {
		t.Fatal(err)
	}
	return b, d
}

func TestBuildForSchemaPaths(t *testing.T) {
	for _, tc := range []struct {
		name  string
		paths []string
		extra string
		want  []string
	}{
		{"sibling via local uses", []string{selectPath}, "", []string{"base", "sys"}},
		{"keep both", []string{selectPath, "/b:config/p:ports"}, "", []string{"base", "peer", "sys"}},
		{"ancestor subtree", []string{"/b:config"}, "", []string{"base", "peer", "sys"}},
		{"second augment", []string{"/b:config/b:groups/p:ports"}, "", []string{"base", "peer"}},
		{"other module adds a child", []string{selectPath}, `import sys {prefix s;} augment /b:config/s:system {leaf enabled {type boolean;}}`, []string{"base", "sys", "other"}},
		{"reverse dependency", []string{selectPath}, `import peer {prefix p;} augment /b:config/p:ports {leaf enabled {type boolean;}}`, []string{"base", "peer", "sys", "other"}},
		{"preserve deviations", []string{selectPath}, `import sys {prefix s;} deviation /b:config/s:system/s:name {deviate not-supported;}`, []string{"base", "peer", "sys", "other"}},
		{"mandatory state sibling", []string{selectPath}, `augment /b:config {leaf ready {type boolean; config false;mandatory true;}}`, []string{"base", "sys"}},
		{"wildcard constraint", []string{selectPath}, `augment /b:config {container watch {must "count(../*) < 5";}}`, []string{"base", "peer", "sys", "other"}},
		{"feature", []string{selectPath}, `feature on; augment /b:config {container watch {if-feature on;}}`, []string{"base", "peer", "sys", "other"}},
		{"preserve identities", []string{selectPath}, `identity allowed;`, []string{"base", "sys", "other"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, dir := selectionBuilder(t)
			roots := []string{"base", "peer", "sys"}
			if tc.extra != "" {
				catalogSource(t, dir, "other.yang", `module other {yang-version 1.1; namespace "urn:other"; prefix o; import base {prefix b;} `+tc.extra+`}`)
				roots = append(roots, "other")
			}
			c, err := b.BuildForSchemaPaths("base", roots, tc.paths)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			var names []string
			for _, info := range c.LoadReport().RequestedModules {
				names = append(names, info.Module.Name())
			}
			if !slices.Equal(names, tc.want) {
				t.Fatalf("requested %v, want %v", names, tc.want)
			}
			m, err := c.Schema("base")
			if err != nil {
				t.Fatal(err)
			}
			full := catalogBuilder(t)
			if err := full.SearchPath(dir); err != nil {
				t.Fatal(err)
			}
			for _, name := range roots {
				if err := full.LoadModule(name, nil, nil); err != nil {
					t.Fatal(err)
				}
			}
			all, err := full.Build()
			if err != nil {
				t.Fatal(err)
			}
			defer all.Close()
			origin, err := all.Schema("base")
			if err != nil {
				t.Fatal(err)
			}
			got, want := selectionFacts(t, m, tc.paths), selectionFacts(t, origin, tc.paths)
			if !slices.Equal(got, want) {
				t.Fatalf("selected projection %v, full projection %v", got, want)
			}
			if tc.name == "other module adds a child" {
				if _, err := m.FindPath(selectPath + "/o:enabled"); err != nil {
					t.Fatal(err)
				}
			}
			if tc.name == "preserve deviations" {
				if _, err := m.FindPath(selectPath + "/s:name"); err == nil {
					t.Fatal("deviation lost")
				}
			}
		})
	}
}

func selectionFacts(t *testing.T, origin cambium.Module, paths []string) []string {
	t.Helper()
	projection, err := cambium.ProjectSchemaPaths(origin, paths, cambium.DefaultProjectionOptions())
	if err != nil {
		t.Fatal(err)
	}
	var facts []string
	projection.WalkPreOrder(func(entry cambium.ProjectedNode) bool {
		node := entry.Node
		typ, hasType := node.LeafType()
		facts = append(facts, fmt.Sprintf("%q %d %d %d %d %t %t %t %v", node.NamespaceQualifiedPath(), node.Kind(), entry.Role, len(entry.Children), node.Config(), node.IsListKey(), node.IsMandatory(), hasType, typ.Base()))
		return true
	})
	return facts
}

func TestBuildForSchemaPathsAtomic(t *testing.T) {
	b, _ := selectionBuilder(t)
	for _, tc := range []struct {
		root         string
		names, paths []string
	}{
		{"base", nil, []string{selectPath}}, {"base", []string{"base"}, nil},
		{"base", []string{"base"}, []string{"relative"}}, {"base", []string{"base", "missing"}, []string{selectPath}},
		{"base", []string{"sys"}, []string{selectPath}},
	} {
		if _, err := b.BuildForSchemaPaths(tc.root, tc.names, tc.paths); err == nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
	c, err := b.BuildForSchemaPaths("base", []string{"base", "sys"}, []string{selectPath})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := b.BuildForSchemaPaths("base", []string{"base"}, []string{selectPath}); err == nil {
		t.Fatal("frozen builder accepted")
	}
	nonempty, _ := selectionBuilder(t)
	if err := nonempty.LoadModule("base", nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := nonempty.BuildForSchemaPaths("base", []string{"base"}, []string{selectPath}); err == nil {
		t.Fatal("nonempty builder accepted")
	}
}

func TestSelectiveBuildFailureRestoresBuilder(t *testing.T) {
	b, d := selectionBuilder(t)
	catalogSource(t, d, "broken.yang", `module broken {namespace "urn:broken"; prefix x; leaf value {type unknown;}}`)
	if _, err := b.BuildForSchemaPaths("base", []string{"base", "broken"}, []string{selectPath}); err == nil {
		t.Fatal("invalid retained module accepted")
	}
	c, err := b.BuildForSchemaPaths("base", []string{"base", "sys"}, []string{selectPath})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if !c.IsFrozen() {
		t.Fatal("successful retry returned a mutable context")
	}
	if _, ok := c.GetModule("broken", nil); ok {
		t.Fatal("failed module survived retry")
	}
}

func TestSelectiveBuildKeepsRegisteredCandidate(t *testing.T) {
	b, d := selectionBuilder(t)
	if err := b.RegisterSourcePaths(filepath.Join(d, "peer.yang")); err != nil {
		t.Fatal(err)
	}
	c, err := b.BuildForSchemaPaths("base", []string{"base", "peer", "sys"}, []string{selectPath})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, ok := c.GetModule("peer", nil); !ok {
		t.Fatal("registered candidate dropped")
	}
}

// An earlier candidate can discover an import before that module is
// explicitly requested. Removing the candidate must not reorder survivors.
func TestBuildForSchemaPathsPreservesDiscoveryOrder(t *testing.T) {
	b, d := selectionBuilder(t)
	catalogSource(t, d, "independent.yang", `module independent {namespace "urn:independent";prefix i;leaf x {type string;}}`)
	roots := []string{"peer", "independent", "base", "sys"}
	c, err := b.BuildForSchemaPaths("base", roots, []string{selectPath})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var names []string
	for _, m := range c.Modules() {
		names = append(names, m.Name())
	}
	if !slices.Equal(names, []string{"base", "independent", "sys"}) {
		t.Fatalf("changed discovery order: %v", names)
	}
	if _, ok := c.GetModule("peer", nil); ok {
		t.Fatal("pruned module still discoverable")
	}
}

func TestBuildForSchemaPathsKeepsLeafrefTarget(t *testing.T) {
	b, d := selectionBuilder(t)
	catalogSource(t, d, "sys.yang", `module sys {namespace "urn:sys";prefix s;
 import base {prefix b;} import peer {prefix p;}
 augment /b:config {container system {leaf port {type leafref {path "/b:config/p:ports/p:number";}}}}}`)
	c, err := b.BuildForSchemaPaths("base", []string{"base", "peer", "sys"}, []string{selectPath})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	m, err := c.Schema("base")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.FindPath("/b:config/p:ports/p:number"); err != nil {
		t.Fatal(err)
	}
}

func TestSelectiveBuildIncludes(t *testing.T) {
	b, d := selectionBuilder(t)
	catalogSource(t, d, "extra.yang", `module extra {namespace "urn:extra";prefix e;include child;}`)
	catalogSource(t, d, "child.yang", `submodule child {belongs-to extra {prefix e;} leaf flag {type boolean;}}`)
	c, err := b.BuildForSchemaPaths("base", []string{"base", "peer", "sys", "extra"}, []string{selectPath})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, ok := c.GetModule("peer", nil); !ok {
		t.Fatal("pruned across an include")
	}
}

func TestSelectiveBuildRequiresExplicitChoiceSteps(t *testing.T) {
	b, d := selectionBuilder(t)
	catalogSource(t, d, "base.yang", `module base {namespace "urn:base";prefix b;
        container config {choice mode {case a {container system {leaf name {type string;}}}}}}`)
	catalogSource(t, d, "peer.yang", `module peer {namespace "urn:peer";prefix p;import base {prefix r;}
        augment /r:config/r:mode/r:a/r:system {leaf enabled {type boolean;}}}`)
	c, err := b.BuildForSchemaPaths("base", []string{"base", "peer"}, []string{"/b:config/b:system"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	m, err := c.Schema("base")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cambium.ProjectSchemaPaths(m, []string{"/b:config/b:system"}, cambium.DefaultProjectionOptions()); err == nil {
		t.Fatal("accepted path hiding the choice and case")
	}
}

func TestSelectiveLoadRejectsLaterModules(t *testing.T) {
	b, d := selectionBuilder(t)
	other := *b
	catalogSource(t, d, "late.yang", `module late {namespace "urn:late";prefix l;
      import base {prefix b;} import sys {prefix s;} import peer {prefix p;}
      augment /b:config/s:system {leaf port {type leafref {path "/b:config/p:ports/p:number";}}}}`)
	c, err := b.BuildForSchemaPaths("base", []string{"base", "peer", "sys"}, []string{selectPath})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := other.LoadModule("late", nil, nil); err == nil {
		t.Fatal("late module accepted through builder copy after selective planning")
	}
}

func TestSelectiveBuildPromotesReferencedIdentity(t *testing.T) {
	dir := t.TempDir()
	catalogSource(t, dir, "ids.yang", `module ids {namespace "urn:ids"; prefix i;
        identity color; identity red {base color;}}`)
	catalogSource(t, dir, "base.yang", `module base {namespace "urn:base"; prefix b; import ids {prefix i;}
        container config {container system {leaf color {type identityref {base i:color;}}}}}`)
	catalogSource(t, dir, "peer.yang", `module peer {namespace "urn:peer"; prefix p; import base {prefix b;} import ids {prefix i;}
        augment /b:config {leaf color {type identityref {base i:color;} default "i:red";}}}`)
	b, err := cambium.NewContextBuilder(cambium.ContextFlags{DisableSearchdirCwd: true, RefImplemented: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.SearchPath(dir); err != nil {
		t.Fatal(err)
	}
	ctx, err := b.BuildForSchemaPaths("base", []string{"base", "peer"}, []string{"/b:config/b:system"})
	if err != nil {
		t.Fatal(err)
	}
	defer ctx.Close()
	if !slices.ContainsFunc(ctx.Modules(), func(m cambium.Module) bool { return m.Name() == "ids" }) {
		t.Fatal("sibling default did not implement the imported identity module")
	}
}
