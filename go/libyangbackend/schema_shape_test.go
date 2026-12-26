// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend_test

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"

	b "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

const shapeBase = `module shape-base {
 yang-version 1.1; namespace "urn:s-base"; prefix b; revision 2025-03-01;
 container top {
   container before {}
   container settings {
     presence "enable";
     list item {
       key "z a"; ordered-by user; min-elements 1; max-elements 8;
       leaf a { type uint16; }
       leaf z { type string; }
       leaf-list tag { type string; ordered-by user; }
       leaf enabled { type boolean; mandatory true; description "enabled?"; }
       unique enabled;
       must "a != 4";
       action reset { input { leaf force {type boolean;} } }
       notification changed { leaf delta {type int32;} }
     }
     choice select {
       case local { leaf local-value {type string;} }
       case remote { leaf endpoint { type string; } }
       leaf shorthand { type int16; }
     }
     leaf link { type leafref {path "/b:top/b:target";} }
     leaf value { type union {type string; type uint16;} }
     anydata object;
     anyxml payload;
     container counters { config false; status deprecated; leaf n {type uint32;} }
   }
   leaf target { type string; }
 }
 rpc configure;
}`

const shapeExtra = `module shape-extra {
 yang-version 1.1; namespace "urn:s-extra"; prefix x;
 import shape-base {prefix b;}
 augment "/b:top/b:settings" { container counters {leaf ext {type string;}} }
 augment "/b:top/b:settings/b:select" { leaf extra { type uint8; } }
 deviation "/b:top/b:settings/b:item/b:enabled" { deviate replace { mandatory false; } }
}`

// Build the expected structural view via the full rich mirror.
func shapeFromSchema(n b.SchemaNodeRef, depth int, dst []b.SchemaField) []b.SchemaField {
	m := n.Module()
	rev, _ := m.Revision()
	lower, _ := n.MinElements()
	upper, _ := n.MaxElements()
	typ, _ := n.LeafType()
	desc, _ := n.Description()
	dst = append(dst, b.SchemaField{
		Name: n.Name(), Module: m.Name(), Namespace: n.Namespace(), Revision: rev, Description: desc,
		Depth: depth, Kind: n.Kind(), Config: n.Config(), Status: n.Status(), BaseType: typ.Base(),
		OrderedBy: n.OrderedBy(), IsKey: n.IsListKey(), Mandatory: n.IsMandatory(), Presence: n.IsPresenceContainer(),
		MinElements: lower, MaxElements: upper,
	})
	for child := range n.Children().Iter() {
		switch child.Kind() {
		case b.SchemaNodeKindAction, b.SchemaNodeKindNotification:
			continue
		}
		dst = shapeFromSchema(child, depth+1, dst)
	}
	return dst
}

func TestSchemaShape(t *testing.T) {
	ctx := constraintContext(t, "shape-base", shapeBase, "shape-extra", shapeExtra)
	const path = "/shape-base:top/settings"
	got, err := ctx.SchemaShape(path, 100)
	if err != nil {
		t.Fatal(err)
	}
	// Pin the traversal separately from the rich mirror, which shares
	// libyang's child links and could repeat the same ordering mistake.
	order := []string{
		"0 settings", "1 item", "2 z", "2 a", "2 tag", "2 enabled",
		"1 select", "2 local", "3 local-value", "2 remote", "3 endpoint",
		"2 shorthand", "3 shorthand", "2 extra", "3 extra",
		"1 link", "1 value", "1 object", "1 payload",
		"1 counters", "2 n", "1 counters", "2 ext",
	}
	if len(got) != len(order) {
		t.Fatalf("%d fields, want %d", len(got), len(order))
	}
	for i, field := range got {
		if row := fmt.Sprintf("%d %s", field.Depth, field.Name); row != order[i] {
			t.Errorf("field %d = %q, want %q", i, row, order[i])
		}
	}
	m, err := ctx.Schema("shape-base")
	if err != nil {
		t.Fatal(err)
	}
	start, err := m.FindPath(path)
	if err != nil {
		t.Fatal(err)
	}
	want := shapeFromSchema(start, 0, nil)
	if len(got) != len(want) {
		t.Fatalf("%d fields, want %d", len(got), len(want))
	}
	for i, node := range want {
		if node != got[i] {
			t.Errorf("field %d = %+v, want %+v", i, got[i], node)
		}
	}
	for _, field := range got {
		switch field.Name {
		case "counters":
			if field.Module == "shape-base" && (field.Config != b.ConfigRo || field.Status != b.StatusDeprecated) {
				t.Errorf("state counters: %+v", field)
			}
		case "link":
			if field.BaseType != b.BaseTypeLeafRef {
				t.Errorf("leafref: %+v", field)
			}
		case "value":
			if field.BaseType != b.BaseTypeUnion {
				t.Errorf("union: %+v", field)
			}
		}
	}
	if got[2].Name != "z" || got[3].Name != "a" || !got[2].IsKey || !got[3].IsKey || got[5].Mandatory {
		t.Fatalf("keys or deviation: %+v", got[1:6])
	}
	for _, tc := range []struct {
		suffix string
		names  []string
	}{
		{"/select/shorthand/shorthand", []string{"shorthand"}},
		{"/select/shape-extra:extra/extra", []string{"extra"}},
		{"/shape-extra:counters/ext", []string{"ext"}},
		{"/select/local", []string{"local", "local-value"}},
		{"/select/remote", []string{"remote", "endpoint"}},
		{"/shape-extra:counters", []string{"counters", "ext"}},
		{"/counters", []string{"counters", "n"}},
		{"/item/z", []string{"z"}},
	} {
		fields, err := ctx.SchemaShape(path+tc.suffix, len(tc.names))
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, entry := range fields {
			names = append(names, entry.Name)
		}
		if !slices.Equal(names, tc.names) || fields[0].Depth != 0 {
			t.Errorf("%q: %+v", tc.suffix, fields)
		}
	}
	if got, err := ctx.SchemaShape(path, len(want)-1); !errors.Is(err, b.ErrSchemaShapeLimit) || got != nil {
		t.Fatalf("over limit: %d rows, %v", len(got), err)
	}
	got[0].Name = "changed"
	other, err := ctx.SchemaShape(path, len(want))
	if err != nil || !slices.Equal(other, want) {
		t.Fatalf("exact limit or result aliasing: %v", err)
	}
}

func TestSchemaShapeFailures(t *testing.T) {
	ctx := constraintContext(t, "shape-base", shapeBase)
	const path = "/shape-base:top/settings"
	for _, s := range []string{"", "/", "/top", "/b:top", "/shape-base:top/", "/shape-base:top//settings", "/unknown:top", path + "/local-value", path + "/select/local/endpoint", path + "/item[name='z']", path + "/item/reset", path + "/object/shape-base:top", "/shape-base:configure", path + "\x00", path + "/../target", path + "/*", path + "/shape-extra:counters"} {
		got, err := ctx.SchemaShape(s, 100)
		var e *b.Error
		if got != nil || !errors.As(err, &e) || e.Code != b.RuleCodeContext || errors.Is(err, b.ErrSchemaShapeLimit) {
			t.Errorf("path %q: %d fields, %v", s, len(got), err)
		}
	}
	for _, limit := range []int{-1, 0} {
		if got, err := ctx.SchemaShape(path, limit); got != nil || !errors.Is(err, b.ErrSchemaShapeLimit) {
			t.Errorf("limit %d: %d fields, %v", limit, len(got), err)
		}
	}
	ctx.Close()
	if got, err := ctx.SchemaShape(path, 100); got != nil || !errors.Is(err, b.ErrContextClosed) {
		t.Fatalf("closed: %d fields, %v", len(got), err)
	}
}

func TestSchemaShapeNilContext(t *testing.T) {
	var ctx *b.Context
	if got, err := ctx.SchemaShape("/shape-base:top", 100); got != nil || !errors.Is(err, b.ErrContextClosed) {
		t.Fatalf("nil context: %d fields, %v", len(got), err)
	}
}

func TestSchemaShapeSnapshot(t *testing.T) {
	ctx := constraintContext(t, "shape-base", shapeBase)
	const path = "/shape-base:top/settings"
	before, err := ctx.SchemaShape(path, 100)
	if err != nil {
		t.Fatal(err)
	}
	if !before[5].Mandatory {
		t.Fatal("missing mandatory leaf before deviation")
	}
	m, err := ctx.Schema("shape-base")
	if err != nil {
		t.Fatal(err)
	}
	start, err := m.FindPath(path)
	if err != nil {
		t.Fatal(err)
	}
	want := shapeFromSchema(start, 0, nil)
	if err := ctx.LoadModule("missing-shape"); err == nil {
		t.Fatal("unexpected load success")
	}
	file := filepath.Join(t.TempDir(), "shape-extra.yang")
	if err := os.WriteFile(file, []byte(shapeExtra), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ctx.LoadModuleFromPath(file); err != nil {
		t.Fatal(err)
	}
	after, err := ctx.SchemaShape(path, math.MaxInt)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before)+4 || after[5].Mandatory || after[len(after)-1].Module != "shape-extra" {
		t.Fatalf("missing changes after reload: %v", after)
	}
	ctx.Close()
	runtime.GC()
	if !slices.Equal(before, want) || before[0].Name != "settings" || before[0].Module != "shape-base" || before[0].Revision != "2025-03-01" {
		t.Fatal("snapshot changed after reload/close")
	}
}

func TestSchemaShapeConcurrent(t *testing.T) {
	ctx := constraintContext(t, "shape-base", shapeBase, "shape-extra", shapeExtra)
	const path = "/shape-base:top/settings"
	want, err := ctx.SchemaShape(path, 100)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for j := range 6 {
				if (i+j)%2 == 0 {
					got, err := ctx.SchemaShape(path, 100)
					if err != nil || !slices.Equal(got, want) {
						t.Errorf("snapshot %d: %v", i, err)
						return
					}
				} else {
					data, err := ctx.Parse(b.FormatJSONIETF, b.ParseModeDataOnly, []byte(fmt.Sprintf(`{"shape-base:top":{"target":"%d"}}`, j)))
					if err != nil {
						t.Error(err)
						return
					}
					data.Close()
				}
			}
		})
	}
	wg.Wait()
}
