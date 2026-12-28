// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree_test

import (
	"strings"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
	"github.com/signalbreak-labs/cambium/go/datatree"
)

const sliceYANG = `module inventory {
  yang-version 1.1;
  namespace "urn:inv";
  prefix i;
  import ietf-yang-metadata { prefix md; }
  md:annotation origin { type string; }
  container device {
    list port {
      key "site name";
      ordered-by user;
      leaf name { type string; }
      leaf site { type string; }
      leaf label { type string; }
      list unit {
        key "id";
        ordered-by user;
        leaf id { type uint16; }
        leaf vlan { type uint16; }
        leaf enabled { type boolean; default true; }
      }
    }
    leaf-list tag { type string; ordered-by user; }
    leaf active { type boolean; default true; }
    leaf-list reading { config false; type string; }
  }
  leaf revision { type string; }
}`

const (
	sliceInput = `{"inventory:device":{"port":[{"site":"a","name":"et-0/0/0","label":"first","unit":[{"id":7,"vlan":70},{"id":1,"vlan":10}]},{"site":"z","name":"other","label":"second"},{"site":"a","name":"last","label":"third"}],"tag":["z","a"]},"inventory:revision":"current"}`
	slicePort  = `/inventory:device/port[site='a'][name="et-0/0/0"]`
)

func loadSliceMods(t *testing.T, sources ...string) []cambium.Module {
	t.Helper()
	all := append([]string{"ietf-yang-metadata", ietfYangMetadataYANG}, sources...)
	return buildModuleSet(t, all...)
}

func sliceJSONString(t *testing.T, tree *datatree.Tree, mode datatree.WithDefaultsMode) string {
	t.Helper()
	b, err := tree.SerializeWithOptions(datatree.FormatJSONIETF, datatree.SerializeOptions{WithDefaults: mode})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSliceKeyedSubtrees(t *testing.T) {
	mods := loadSliceMods(t, "inventory", sliceYANG)
	source, err := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(sliceInput))
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name  string
		paths []string
		want  string
	}{
		{"whole entry after a descendant", []string{slicePort + "/label", slicePort}, `{"inventory:device":{"port":[{"site":"a","name":"et-0/0/0","label":"first","unit":[{"id":7,"vlan":70},{"id":1,"vlan":10}]}]}}`},
		{"descendant with ancestor keys", []string{slicePort + "/unit[id='1']/vlan"}, `{"inventory:device":{"port":[{"site":"a","name":"et-0/0/0","unit":[{"id":1,"vlan":10}]}]}}`},
		{"overlapping reverse order", []string{"/inventory:revision", "/inventory:device/port[site='a'][name='last']", slicePort + "/unit[id='1']/id", slicePort + "/unit[id='7']", slicePort + "/unit[id='1']/vlan", slicePort + "/unit[id='7']"}, `{"inventory:device":{"port":[{"site":"a","name":"et-0/0/0","unit":[{"id":7,"vlan":70},{"id":1,"vlan":10}]},{"site":"a","name":"last","label":"third"}]},"inventory:revision":"current"}`},
		{"qualified keys and reordered predicates", []string{`/inventory:device/inventory:port[inventory:name="et-0/0/0"][inventory:site='a']/label`}, `{"inventory:device":{"port":[{"site":"a","name":"et-0/0/0","label":"first"}]}}`},
		{"leaf-list order", []string{"/inventory:device/tag[.='a']", "/inventory:device/tag[.='z']"}, `{"inventory:device":{"tag":["z","a"]}}`},
		{"missing", []string{slicePort + "/unit[id='8']/vlan", "/inventory:device/port[site='missing'][name='other']"}, `{}`},
		{"root", []string{slicePort, "/"}, sliceInput},
		{"no selections", nil, `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sliced, err := source.Slice(tc.paths)
			if err != nil {
				t.Fatalf("Slice(%q): %v", tc.paths, err)
			}
			if got := sliceJSONString(t, sliced, datatree.WithDefaultsExplicit); got != tc.want {
				t.Fatalf("Slice(%q) = %s, want %s", tc.paths, got, tc.want)
			}
		})
	}
}

func TestSliceDefaultFlagsDependOnSelectedChildren(t *testing.T) {
	mods := loadSliceMods(t, "inventory", sliceYANG)
	source, err := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(sliceInput))
	if err != nil {
		t.Fatal(err)
	}
	if err := source.AddDefaults(datatree.ImplicitOpts{}); err != nil {
		t.Fatal(err)
	}
	mustSlice := func(paths ...string) *datatree.Tree {
		t.Helper()
		tr, err := source.Slice(paths)
		if err != nil {
			t.Fatal(err)
		}
		return tr
	}
	projected := mustSlice("/inventory:device/active")
	projAll, err := projected.Slice([]string{"/"})
	if err != nil {
		t.Fatal(err)
	}
	projDev, err := projected.Slice([]string{"/inventory:device"})
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		tree     *datatree.Tree
		implicit bool
	}{
		{source, false},
		{mustSlice("/"), false},
		{mustSlice("/inventory:device"), false},
		{mustSlice("/inventory:device/active", slicePort), false},
		{projected, true},
		{projAll, true},
		{projDev, true},
	} {
		for path, want := range map[string]bool{"/inventory:device": tc.implicit, "/inventory:device/active": true} {
			ref, err := tc.tree.Get(path)
			if err != nil {
				t.Fatal(err)
			}
			got, err := ref.IsDefault()
			if err != nil || got != want {
				t.Fatalf("%s IsDefault = (%v, %v), want %v", path, got, err, want)
			}
		}
	}
}

func TestSliceRejectsInvalidInstancePaths(t *testing.T) {
	mods := loadSliceMods(t, "inventory", sliceYANG)
	full, err := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(sliceInput))
	if err != nil {
		t.Fatal(err)
	}
	empty, err := datatree.NewModules(mods)
	if err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{
		"", "device", "/device", "/i:device", "/inventory:missing", "/inventory:device//port",
		"/inventory:device/*", "/inventory:device | /inventory:revision", "/inventory:device/", "/inventory:device\x00",
		"/inventory:device/port", "/inventory:device/port/unit[id='1']", "/inventory:device/port[site='a']",
		"/inventory:device/port[name='x'][inventory:name='x']", "/inventory:device/tag[.='z'][.='a']",
		"/inventory:device/port[name='x'][name='x']", "/inventory:device/port[site='a'][label='first']",
		"/inventory:device/port[site!='a'][name='x']", "/inventory:device/port[site=$site][name='x']",
		"/inventory:device/port[site='a'][name='x]", "/inventory:device/port[1]", slicePort + "/unit[id='bad']",
		"/inventory:device/port[site='missing'][name='missing']/unit[id='bad']", slicePort + "/unit[id=1]",
		"/inventory:device/tag", "/inventory:device/reading[.='twice']", "/inventory:revision[.='current']",
	} {
		for _, source := range []*datatree.Tree{full, empty} {
			for _, paths := range [][]string{{path}, {"/", path}} {
				tr, err := source.Slice(paths)
				if tr != nil || !hasRuleCode(err, cambium.RuleCodeDataPath) {
					t.Fatalf("Slice(%q) = (%v, %v), want RuleCodeDataPath", paths, tr, err)
				}
			}
		}
	}
}

func TestSliceMetadataDefaultFlagsAndSystemOrderAfterMutation(t *testing.T) {
	mods := loadSliceMods(t, "inventory", sliceYANG)
	const metaDoc = `{"inventory:device":{"@":{"inventory:origin":"device"},"port":[{"@":{"inventory:origin":"port"},"site":"a","name":"et-0/0/0","@name":{"inventory:origin":"key"},"unit":[{"id":1,"vlan":10,"@vlan":{"inventory:origin":"leaf"}}]}]}}`
	source, err := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(metaDoc))
	if err != nil {
		t.Fatal(err)
	}
	if err := source.AddDefaults(datatree.ImplicitOpts{}); err != nil {
		t.Fatal(err)
	}
	sliced, err := source.Slice([]string{slicePort + "/unit[id='1']"})
	if err != nil {
		t.Fatal(err)
	}
	if got := sliceJSONString(t, sliced, datatree.WithDefaultsExplicit); got != metaDoc {
		t.Fatalf("metadata explicit = %s, want %s", got, metaDoc)
	}
	if !sliced.Exists(slicePort + "/unit[id='1']/enabled") {
		t.Fatal("missing implicit default in sliced subtree")
	}

	// System order after inserting into a sliced tree.
	sysMods := loadSliceMods(t, "sys", `module sys {
		yang-version 1.1; namespace "urn:sys"; prefix s;
		container config {
			list server {
				key name;
				leaf name { type string; }
				leaf value { type uint8; }
			}
		}
	}`)
	sysSrc, err := datatree.ParseModules(sysMods, datatree.FormatJSONIETF, []byte(`{"sys:config":{"server":[{"name":"a","value":1},{"name":"b","value":2},{"name":"c","value":3}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	sysSlice, err := sysSrc.Slice([]string{"/sys:config/server[name='c']", "/sys:config/server[name='a']"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sysSlice.NewPath("/sys:config/server[name='b']/value", strPtr("2"), datatree.NewPathOpts{}); err != nil {
		t.Fatal(err)
	}
	if got, want := sliceJSONString(t, sysSlice, datatree.WithDefaultsExplicit), sliceJSONString(t, sysSrc, datatree.WithDefaultsExplicit); got != want {
		t.Fatalf("system order after insert = %s, want %s", got, want)
	}
}

func TestSliceAnydataRootInstancesAndTypedUnionPredicates(t *testing.T) {
	blobMods := loadSliceMods(t, "blob", `module blob {
		yang-version 1.1; namespace "urn:blob"; prefix b;
		container top { anydata content; anyxml raw; }
		container nested { leaf val { type string; } }
	}`)
	blobDoc := `{"blob:top":{"content":{"blob:nested":{"val":"1"}}}}`
	blob, err := datatree.ParseModules(blobMods, datatree.FormatJSONIETF, []byte(blobDoc))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/blob:top/content", "/blob:top", "/"} {
		sl, err := blob.Slice([]string{p})
		if err != nil {
			t.Fatal(err)
		}
		if got := sliceJSONString(t, sl, datatree.WithDefaultsExplicit); got != blobDoc {
			t.Errorf("Slice(%q) = %s, want %s", p, got, blobDoc)
		}
	}
	sl, err := blob.Slice([]string{"/blob:top/content"})
	if err != nil {
		t.Fatal(err)
	}
	if err := sl.RemovePath("/blob:top/content"); err != nil {
		t.Fatal(err)
	}
	if !blob.Exists("/blob:top/content") {
		t.Fatal("slice mutation affected source")
	}
	for _, bad := range []string{"/blob:top/content/blob:nested", "/blob:top/raw/blob:nested"} {
		if tr, err := blob.Slice([]string{bad}); tr != nil || !hasRuleCode(err, cambium.RuleCodeDataPath) {
			t.Errorf("Slice(%q) = (%v, %v), want RuleCodeDataPath", bad, tr, err)
		}
	}

	topMods := loadSliceMods(t, "toplist", `module toplist {
		yang-version 1.1; namespace "urn:toplist"; prefix t;
		list row { key "name"; ordered-by user; leaf name { type string; } }
		leaf-list id { type uint16; }
	}`)
	topTree, err := datatree.ParseModules(topMods, datatree.FormatJSONIETF, []byte(`{"toplist:row":[{"name":"z]'/["},{"name":"b"},{"name":"a"}],"toplist:id":[1,2,7]}`))
	if err != nil {
		t.Fatal(err)
	}
	topSel, err := topTree.Slice([]string{"/toplist:row[name='a']", `/toplist:row[name="z]'/["]`, "/toplist:id[.='007']", "/toplist:id[.='1']"})
	if err != nil {
		t.Fatal(err)
	}
	wantTop := `{"toplist:row":[{"name":"z]'/["},{"name":"a"}],"toplist:id":[1,7]}`
	if got := sliceJSONString(t, topSel, datatree.WithDefaultsExplicit); got != wantTop {
		t.Fatalf("root slice = %s, want %s", got, wantTop)
	}

	mixedMods := loadSliceMods(t, "mixed", `module mixed {
		yang-version 1.1; namespace "urn:mixed"; prefix m;
		typedef identifier { type union { type uint16; type string; } }
		list row { key "id"; leaf id { type identifier; } leaf label { type string; } }
		leaf-list tag { type identifier; }
	}`)
	for _, tc := range []struct{ name, input, want string }{
		{"number", `{"mixed:row":[{"id":1,"label":"number"}],"mixed:tag":[1]}`, `{"mixed:row":[{"id":1,"label":"number"}],"mixed:tag":[1]}`},
		{"string", `{"mixed:row":[{"id":"1","label":"string"}],"mixed:tag":["1"]}`, `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr, err := datatree.ParseModules(mixedMods, datatree.FormatJSONIETF, []byte(tc.input))
			if err != nil {
				t.Fatal(err)
			}
			sel, err := tr.Slice([]string{"/mixed:row[id='1']", "/mixed:tag[.='1']"})
			if err != nil {
				t.Fatal(err)
			}
			got := sliceJSONString(t, sel, datatree.WithDefaultsExplicit)
			if got != tc.want {
				t.Fatalf("union predicate slice = %s, want %s", got, tc.want)
			}
			if strings.Contains(tc.name, "string") && got != "{}" {
				t.Fatalf("unexpected match on string union key: %s", got)
			}
		})
	}
}
