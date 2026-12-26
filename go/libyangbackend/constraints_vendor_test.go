// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo && vendormodels

package libyangbackend_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	b "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

func censusVendor(t *testing.T, dirs, names []string) *b.Context {
	t.Helper()
	ctx, err := b.NewContext()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ctx.Close)
	for _, path := range dirs {
		if err := ctx.SetSearchPath(path); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range names {
		if err := ctx.LoadModule(name); err != nil {
			t.Fatal(err)
		}
	}
	return ctx
}

func TestConstraintCensusJunos(t *testing.T) {
	root := os.Getenv("CAMBIUM_JUNOS")
	if root == "" {
		t.Fatal("set CAMBIUM_JUNOS as described in docs/guides/constraint-census.md")
	}
	dir := filepath.Join(root, "junos")
	files, err := filepath.Glob(filepath.Join(dir, "*.yang"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 32 {
		t.Fatalf("expected 32 Junos configuration modules, found %d", len(files))
	}
	var modules []string
	for _, file := range files {
		name, _, _ := strings.Cut(filepath.Base(file), "@")
		modules = append(modules, name)
	}
	ctx := censusVendor(t, []string{dir, filepath.Join(root, "common")}, modules)
	set, err := ctx.Constraints(modules...)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("compiled %+v, distinct %+v", set.Census(), set.DistinctCensus())
	if set.Census() != (b.ConstraintCounts{Mandatory: 8, MaxElements: 2332}) ||
		set.DistinctCensus() != (b.ConstraintCounts{Mandatory: 4, MaxElements: 834}) {
		t.Fatal("unexpected Junos constraints")
	}
}

func TestConstraintCensusOpenConfig(t *testing.T) {
	root := os.Getenv("CAMBIUM_OPENCONFIG")
	if root == "" {
		t.Fatal("set CAMBIUM_OPENCONFIG to the pinned openconfig/public checkout")
	}
	deps := []string{"iana-if-type", "openconfig-network-instance-types", "openconfig-bgp-types", "openconfig-packet-match-types",
		"openconfig-policy-types", "openconfig-ospf-types", "openconfig-mpls-types", "openconfig-vlan-types", "openconfig-policy-forwarding"}
	modules := []string{"openconfig-network-instance", "openconfig-interfaces", "openconfig-system", "openconfig-acl"}
	ctx := censusVendor(t, []string{filepath.Join(root, "release", "models"), filepath.Join(root, "third_party", "ietf")}, append(deps, modules...))
	set, err := ctx.Constraints(modules...)
	if err != nil {
		t.Fatal(err)
	}
	// The four named modules at this revision declare no must. BGP policy
	// contributes four through an augment to the imported routing policy.
	if got := set.Census(); got != (b.ConstraintCounts{When: 372, LeafRef: 790, Mandatory: 14}) {
		t.Fatalf("four OpenConfig modules: %+v", got)
	}
	if err := ctx.LoadModule("openconfig-bgp-policy"); err != nil {
		t.Fatal(err)
	}
	set, err = ctx.Constraints(append(modules, "openconfig-bgp-policy")...)
	if err != nil {
		t.Fatal(err)
	}
	counts := set.Census()
	t.Logf("compiled %+v, distinct %+v", counts, set.DistinctCensus())
	if counts != (b.ConstraintCounts{Must: 4, When: 376, LeafRef: 811, Mandatory: 16}) {
		t.Fatalf("OpenConfig with BGP policy: %+v", counts)
	}
	for r := range set.Iter() {
		if r.Kind == b.ConstraintLeafRef && !strings.HasPrefix(r.TargetPath, "/") {
			t.Fatalf("unresolved leafref %+v", r)
		}
	}
}
