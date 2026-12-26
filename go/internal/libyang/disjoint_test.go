// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyang

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDisjointRoots(t *testing.T) {
	path := filepath.Join(t.TempDir(), "roots.yang")
	if err := os.WriteFile(path, []byte(`module roots {
        namespace "urn:roots"; prefix r;
        container a { leaf value {type string;} }
        container b { leaf value {type string;} }
        leaf c {type string;}
        choice mode { leaf alternate {type string;} }
        list row { key id; leaf id {type uint16;} }
    }`), 0o600); err != nil {
		t.Fatal(err)
	}
	context := func() *RawContext {
		t.Helper()
		c, err := NewContext()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		if err := c.LoadModuleFromPath(path); err != nil {
			t.Fatal(err)
		}
		return c
	}
	parse := func(c *RawContext, doc string) *RawDataTree {
		t.Helper()
		tree, err := c.ParseData(FormatJSON, ParseOnly, []byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tree.Close)
		return tree
	}
	c := context()
	a := parse(c, `{"roots:a":{"value":"x"}}`)
	b := parse(c, `{"roots:b":{"value":"y"}}`)
	ac := parse(c, `{"roots:a":{"value":"x"},"roots:c":"yes"}`)
	bc := parse(c, `{"roots:b":{"value":"y"},"roots:c":"no"}`)
	row1 := parse(c, `{"roots:row":[{"id":1}]}`)
	row2 := parse(c, `{"roots:row":[{"id":2}]}`)
	other := parse(context(), `{"roots:b":{"value":"y"}}`)
	// Model an extension whose data handle belongs to c while its schema
	// belongs to another context. Borrow the node only for the read-only scan.
	foreign := &RawDataTree{tree: other.tree, owner: c, ctx: c.ctx}
	choice := parse(c, `{"roots:alternate":"x"}`)
	opaque, err := c.ParseData(FormatJSON, ParseOnly|ParseOpaque, []byte(`{"unknown:thing":"value"}`))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(opaque.Close)
	if opaque.tree == nil || opaque.tree.schema != nil {
		t.Fatal("expected opaque root")
	}
	closed := parse(c, `{"roots:b":{"value":"y"}}`)
	closed.Close()
	subtree := parse(c, `{"roots:a":{"value":"inside"}}`)
	detached, err := subtree.UnlinkPath("/roots:a/value")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(detached.Close)
	empty := c.NewData()
	t.Cleanup(empty.Close)
	var rows []string
	for i := range 257 {
		rows = append(rows, fmt.Sprintf(`{"id":%d}`, i))
	}
	limit := parse(c, `{"roots:row":[`+strings.Join(rows[:256], ",")+`]}`)
	wide := parse(c, `{"roots:row":[`+strings.Join(rows, ",")+`]}`)

	for _, tc := range []struct {
		name          string
		first, second *RawDataTree
		want          bool
	}{
		{"distinct", a, b, true},
		{"multiple", ac, b, true},
		{"same", a, a, false},
		{"overlap-last", ac, bc, false},
		{"same-list", row1, row2, false},
		{"other-context", a, other, false},
		{"released", a, closed, false},
		{"detached-child", detached, b, false},
		{"empty", a, empty, false},
		{"limit", limit, a, true},
		{"wide", wide, a, false},
		{"foreign-schema", foreign, a, false},
		{"opaque", opaque, a, false},
		{"choice", choice, a, false},
		{"nil", a, nil, false},
	} {
		if tc.first.DisjointRoots(tc.second) != tc.want || tc.second.DisjointRoots(tc.first) != tc.want {
			t.Errorf("%s: expected disjoint=%v in both directions", tc.name, tc.want)
		}
	}
}
