// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend_test

import (
	"testing"

	b "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

func TestOrderedByFlagRequiresCollection(t *testing.T) {
	c := constraintContext(t, "flag", `module flag {
  yang-version 1.1; namespace "urn:flag"; prefix f;
  leaf optional { type string; mandatory false; }
  choice mode { mandatory false; case custom { leaf name {type string;} } }
  anydata payload { mandatory false; }
  anyxml fragment { mandatory false; }
  list row { key id; ordered-by user; leaf id {type uint16;} }
  leaf-list tag { type string; ordered-by user; }
  leaf-list system {type string;}
 }`)
	m, err := c.Schema("flag")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		order b.OrderedBy
	}{
		{"optional", b.OrderedBySystem}, {"mode", b.OrderedBySystem}, {"payload", b.OrderedBySystem},
		{"fragment", b.OrderedBySystem},
		{"row", b.OrderedByUser}, {"tag", b.OrderedByUser}, {"system", b.OrderedBySystem},
	} {
		n, ok := m.TopLevel().Lookup(tc.name)
		if !ok {
			t.Fatalf("missing %s", tc.name)
		}
		if got := n.OrderedBy(); got != tc.order {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.order)
		}
	}
	parse := func(doc string) *b.DataTree {
		t.Helper()
		tree, err := c.Parse(b.FormatJSONIETF, b.ParseModeDataOnly, []byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tree.Close)
		return tree
	}
	before := parse(`{"flag:optional":"old"}`)
	after := parse(`{"flag:optional":"new"}`)
	diff, err := before.Diff(after, b.DiffOpts{})
	if err != nil {
		t.Fatal(err)
	}
	defer diff.Close()
	if len(diff.Edits()) != 1 || diff.Edits()[0].Op() != b.DiffOpReplace {
		t.Fatalf("expected one replacement, got %+v", diff.Edits())
	}
	if diff.IsOrderedByUser() || diff.Edits()[0].IsUserOrdered() {
		t.Fatal("optional leaf replacement reported as a user-ordered edit")
	}

	appended := parse(`{"flag:optional":"old","flag:tag":["z"]}`)
	added, err := before.Diff(appended, b.DiffOpts{})
	if err != nil {
		t.Fatal(err)
	}
	defer added.Close()
	if len(added.Edits()) != 1 || added.Edits()[0].Op() != b.DiffOpCreate || !added.Edits()[0].IsUserOrdered() || !added.IsOrderedByUser() {
		t.Fatalf("expected one user-ordered leaf-list creation, got %+v", added.Edits())
	}
}
