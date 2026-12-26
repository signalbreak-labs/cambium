// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build vendormodels

package cambium

import (
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestStrictParityVendorBundles(t *testing.T) {
	t.Run("JuniperOpenConfig", func(t *testing.T) {
		root := vendorBundleRoot(t, "CAMBIUM_JUNIPER_OC")
		names := []string{
			"openconfig-platform-types", "openconfig-ospf-types", "openconfig-network-instance-types",
			"openconfig-bgp-types", "openconfig-packet-match-types", "openconfig-policy-types",
			"openconfig-vlan-types", "openconfig-mpls-types", "iana-if-type", "openconfig-interfaces",
			"openconfig-if-ip", "openconfig-if-ethernet", "openconfig-if-aggregate", "openconfig-vlan",
			"openconfig-routing-policy", "openconfig-bgp-policy", "openconfig-network-instance",
			"openconfig-system", "openconfig-acl", "openconfig-lldp", "openconfig-local-routing", "jnx-openconfig-dev",
		}
		warnings := checkVendorParity(t, root, []string{"models", "ietf", "jti"}, names,
			RevisionPolicy{AllowDuplicateDates: true, AllowOutOfOrderDates: true})
		for _, want := range []struct {
			module, message string
			line, previous  int
		}{
			{"openconfig-bgp-types", `duplicate revision "2018-03-20"`, 120, 114},
			{"jnx-aug-openconfig-ni", "out of order revision", 27, 21},
			{"jnx-aug-openconfig-ni", "out of order revision", 44, 36},
		} {
			found := false
			for _, w := range warnings {
				if w.Module == want.module && strings.Contains(w.Message, want.message) &&
					w.Source.Line == want.line && len(w.Related) == 1 && w.Related[0].Line == want.previous {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("missing %s warning at %s:%d (previous line %d)", want.message, want.module, want.line, want.previous)
			}
		}
	})

	t.Run("JunosNative", func(t *testing.T) {
		root := vendorBundleRoot(t, "CAMBIUM_JUNOS")
		files, err := filepath.Glob(filepath.Join(root, "junos", "*.yang"))
		if err != nil {
			t.Fatal(err)
		}
		if len(files) != 32 {
			t.Fatalf("found %d Junos configuration modules, want 32", len(files))
		}
		var names []string
		for _, file := range files {
			name, _, _ := strings.Cut(strings.TrimSuffix(filepath.Base(file), ".yang"), "@")
			names = append(names, name)
		}
		if w := checkVendorParity(t, root, []string{"junos", "common"}, names, RevisionPolicy{}); len(w) != 0 {
			t.Errorf("normalized Junos models produced %d warnings: %v", len(w), w[0])
		}
	})
}

func vendorBundleRoot(t *testing.T, key string) string {
	t.Helper()
	if root := os.Getenv(key); root != "" {
		return root
	}
	t.Skipf("set %s to the prepared 24.4R2 bundle", key)
	return ""
}

func checkVendorParity(t *testing.T, root string, dirs, names []string, policy RevisionPolicy) []Diagnostic {
	t.Helper()
	build := func(mode ValidationMode, revisions RevisionPolicy) ([]byte, []Diagnostic) {
		t.Helper()
		b, err := NewContextBuilder(ContextFlags{DisableSearchdirCwd: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := b.SetValidationMode(mode); err != nil {
			t.Fatal(err)
		}
		if err := b.SetRevisionPolicy(revisions); err != nil {
			t.Fatal(err)
		}
		for _, dir := range dirs {
			if err := b.SearchPath(filepath.Join(root, dir)); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range names {
			if err := b.LoadModule(name, nil, nil); err != nil {
				t.Fatalf("load %s: %v", name, err)
			}
		}
		ctx, err := b.Build()
		if err != nil {
			t.Fatal(err)
		}
		defer ctx.Close()
		report := ctx.LoadReport()
		if len(report.RequestedModules) != len(names) || len(report.OmittedContent()) != 0 {
			t.Fatalf("requested %d of %d modules, omissions = %v", len(report.RequestedModules), len(names), report.OmittedContent())
		}
		table := ctx.SchemaIRTable()
		if len(table.Nodes) == 0 || len(table.Errors) != 0 {
			t.Fatalf("projection has %d nodes and errors %v", len(table.Nodes), table.Errors)
		}
		// Hash records one at a time so the two million-node projections need
		// never coexist. Some public fields are handles with private data, so
		// include the schema diff's value fingerprints for those fields.
		h := sha256.New()
		enc := json.NewEncoder(h)
		if err := enc.Encode(table.Modules); err != nil {
			t.Fatal(err)
		}
		for _, n := range table.Nodes {
			record := struct {
				SchemaIRTableNode
				TypeValue, DefaultValues, Constraints, Deviations string
			}{n, typeDiffFingerprint(n.Ref), defaultsDiffFingerprint(n.Ref), constraintsDiffFingerprint(n.Ref), deviationsDiffFingerprint(n.Ref)}
			if err := enc.Encode(record); err != nil {
				t.Fatal(err)
			}
		}
		t.Logf("mode=%d modules=%d nodes=%d warnings=%d projection=%x", mode, len(table.Modules), len(table.Nodes), len(report.Warnings), h.Sum(nil))
		return h.Sum(nil), report.Warnings
	}
	strict, warnings := build(ValidationStrict, policy)
	vendor, vendorWarnings := build(ValidationVendorCompatible, RevisionPolicy{})
	if !reflect.DeepEqual(strict, vendor) || !reflect.DeepEqual(warnings, vendorWarnings) {
		t.Fatalf("projection or warnings differ: strict %x (%d warnings), vendor %x (%d warnings)", strict, len(warnings), vendor, len(vendorWarnings))
	}
	return warnings
}
