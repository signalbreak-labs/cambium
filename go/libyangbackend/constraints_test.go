// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	b "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

func constraintContext(t testing.TB, files ...string) *b.Context {
	t.Helper()
	dir := t.TempDir()
	c, err := b.NewContext()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	if err = c.SetSearchPath(dir); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(files); i += 2 {
		if err := os.WriteFile(filepath.Join(dir, files[i]+".yang"), []byte(files[i+1]), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := c.LoadModule(files[i]); err != nil {
			t.Fatal(err)
		}
	}
	return c
}

const policyModel = `module policy {
 yang-version 1.1; namespace "urn:policy"; prefix p;
 grouping limits {
  leaf name { type string; mandatory true; }
  leaf-list tag { type string; min-elements 2; max-elements 5; }
 }
 container top {
  must "count(child/tag) <= 5";
  container child { uses limits; }
  container copy { uses limits; }
  leaf link { type leafref { path "../child/name"; } }
  leaf flag { when "../child/name = 'ok'"; type boolean; must ". = 'true'"; }
  list row { key id; leaf id {type string;} max-elements unbounded; }
  leaf-list empty {type string; min-elements 0;}
 }
}`

func TestConstraintCensus(t *testing.T) {
	c := constraintContext(t, "policy", policyModel)
	set, err := c.Constraints("policy")
	if err != nil {
		t.Fatal(err)
	}
	want := b.ConstraintCounts{Must: 2, When: 1, LeafRef: 1, Mandatory: 2, MinElements: 2, MaxElements: 2}
	if got := set.Census(); got != want {
		t.Fatalf("effective constraints: %+v, want %+v", got, want)
	}
	want.Mandatory, want.MinElements, want.MaxElements = 1, 1, 1
	if got := set.DistinctCensus(); got != want {
		t.Fatalf("reused origins: %+v, want %+v", got, want)
	}
	records := slices.Collect(set.Iter())
	var actual []string
	for _, r := range records {
		if r.Module != "policy" {
			t.Fatalf("unexpected owner: %+v", r)
		}
		actual = append(actual, r.SchemaPath+" "+string(r.Kind))
	}
	expected := []string{
		"/policy:top must", "/policy:top/child/name mandatory", "/policy:top/child/tag min-elements", "/policy:top/child/tag max-elements",
		"/policy:top/copy/name mandatory", "/policy:top/copy/tag min-elements", "/policy:top/copy/tag max-elements",
		"/policy:top/link leafref", "/policy:top/flag must", "/policy:top/flag when",
	}
	if !slices.Equal(actual, expected) {
		t.Fatalf("walk: %v, want %v", actual, expected)
	}
	if records[0].Scope != b.ScopeLocal || records[0].Expression != "count(child/tag) <= 5" || records[2].Limit != 2 || records[3].Limit != 5 ||
		records[7].Scope != b.ScopeExternal || records[7].Expression != "../child/name" || records[7].TargetPath != "/policy:top/child/name" || !records[7].RequireInstance ||
		records[8].Scope != b.ScopeLocal || records[9].Scope != b.ScopeExternal {
		t.Fatalf("constraint details: %+v", records)
	}
}

func TestConstraintCensusAmendments(t *testing.T) {
	c := constraintContext(t, "policy", policyModel)
	before, err := c.Constraints("policy")
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "edit.yang")
	const edit = `module edit {
  yang-version 1.1; namespace "urn:edit";prefix e;import policy {prefix x;}
  deviation "/x:top/x:copy/x:name" {deviate replace {mandatory false;}}
  deviation "/x:top/x:copy/x:tag" {deviate replace {max-elements 7;}}
  augment "/x:top" { leaf extra {type union {type string; type leafref {path "../x:link"; require-instance false;} type leafref {path "../x:child/x:name";} }} }
 }`
	if err = os.WriteFile(f, []byte(edit), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = c.LoadModuleFromPath(f); err != nil {
		t.Fatal(err)
	}
	after, err := c.Constraints("policy", "edit", "edit")
	if err != nil {
		t.Fatal(err)
	}
	if before.Census().Mandatory != 2 || after.Census().Mandatory != 1 || after.Census().LeafRef != 3 || after.DistinctCensus().MaxElements != 2 {
		t.Fatalf("before %+v, after %+v, distinct %+v", before.Census(), after.Census(), after.DistinctCensus())
	}
	aug, err := c.Constraints("edit")
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"missing", "policy\x00other", ""} {
		if _, err = c.Constraints(invalid); err == nil {
			t.Errorf("accepted invalid module %q", invalid)
		}
	}
	c.Close()
	if _, err = c.Constraints(); !errors.Is(err, b.ErrContextClosed) {
		t.Fatalf("closed: %v", err)
	}
	if got := slices.Collect(before.Iter())[0]; got.SchemaPath != "/policy:top" || got.Expression != "count(child/tag) <= 5" {
		t.Fatalf("pre-load snapshot after close: %+v", got)
	}
	rows := slices.Collect(aug.Iter())
	if len(rows) != 2 || rows[0].Module != "edit" || rows[0].SchemaPath != "/policy:top/edit:extra" || rows[0].TargetPath != "/policy:top/link" ||
		rows[0].RequireInstance || !rows[1].RequireInstance || rows[1].TargetPath != "/policy:top/child/name" {
		t.Fatalf("union after close: %+v", rows)
	}
}

func TestConstraintCensusScope(t *testing.T) {
	const scopes = `module scopes {
 yang-version 1.1; namespace "urn:scopes"; prefix s;
 list item {
  key id;
  leaf id { type string; mandatory true; }
  leaf label { type string; }
  must "count(/s:item) <= 4";
  must "count(label) = 1or/s:item";
  must "not(label) or label != '../'";
  must "count(../item) > 0";
  must "count(/) = 1";
  must "count(ancestor-or-self::node()) > 0";
  must "count(./label) <= 1";
 }
}`
	c := constraintContext(t, "scopes", scopes)
	set, err := c.Constraints("scopes")
	if err != nil {
		t.Fatal(err)
	}
	if got := set.Census(); got != (b.ConstraintCounts{Must: 7}) {
		t.Errorf("key mandatory is ignored: %+v", got)
	}
	for r := range set.Iter() {
		switch r.Expression {
		case "not(label) or label != '../'", "count(./label) <= 1":
			if r.Scope != b.ScopeLocal {
				t.Errorf("local expression: %+v", r)
			}
		default:
			if r.Scope == b.ScopeLocal {
				t.Errorf("document/ancestor reference misclassified as local: %+v", r)
			}
		}
	}
}

func TestConstraintCensusOperations(t *testing.T) {
	const operations = `module operations {
 yang-version 1.1; namespace "urn:ops"; prefix op;
 grouping values { leaf link {type string;} }
 container top {
  leaf enabled {type boolean;}
  uses values {when "enabled";}
  choice select { mandatory true; case one { anydata payload {mandatory true;} } }
  action clear { input { leaf all { type boolean; mandatory true; } } }
 }
 rpc echo {
  input { must "name != ''"; leaf name {type string; mandatory true;} }
  output { must "name != ''"; leaf name {type string; mandatory true;} }
 }
 notification done { leaf message {type string; mandatory true;} }
}`
	c := constraintContext(t, "operations", operations)
	set, err := c.Constraints("operations")
	if err != nil {
		t.Fatal(err)
	}
	if got := set.Census(); got != (b.ConstraintCounts{Mandatory: 6, Must: 2, When: 1}) {
		t.Fatalf("operation checks: %+v, entries: %+v", got, slices.Collect(set.Iter()))
	}
	for r := range set.Iter() {
		switch r.Kind {
		case b.ConstraintWhen:
			if r.Scope != b.ScopeExternal || r.SchemaPath != "/operations:top/link" {
				t.Errorf("inherited when: %+v", r)
			}
		case b.ConstraintMust:
			if r.Scope != b.ScopeLocal {
				t.Errorf("operation must: %+v", r)
			}
		}
	}
}

func TestConstraintCensusAllModules(t *testing.T) {
	c := constraintContext(t, "policy", policyModel)
	all, err := c.Constraints()
	if err != nil {
		t.Fatal(err)
	}
	var selected []b.Constraint
	for row := range all.Iter() {
		if row.Module == "policy" {
			selected = append(selected, row)
		}
	}
	filtered, err := c.Constraints("policy")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(selected, slices.Collect(filtered.Iter())) {
		t.Fatal("unfiltered scan changed policy constraints or their order")
	}
}

func TestConstraintCensusNilContext(t *testing.T) {
	for _, ctx := range []*b.Context{nil, {}} {
		set, err := ctx.Constraints()
		if !errors.Is(err, b.ErrContextClosed) || set.Census() != (b.ConstraintCounts{}) {
			t.Fatalf("unavailable context: census %+v, err %v", set.Census(), err)
		}
	}
}
