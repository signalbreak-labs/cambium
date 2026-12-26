// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo && vendormodels

package libyangbackend_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
	"github.com/signalbreak-labs/cambium/go/internal/yangparse"
	backend "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

func TestVendorSourceCorrections(t *testing.T) {
	t.Run("JunosNative", func(t *testing.T) {
		root := rawVendorRoot(t, "CAMBIUM_RAW_JUNOS")
		paths := vendorPaths(root, "junos", "common")
		files, err := filepath.Glob(filepath.Join(paths[0], "*.yang"))
		if err != nil || len(files) != 32 {
			t.Fatalf("Junos modules: %d files, error %v; want 32", len(files), err)
		}
		var names []string
		for _, file := range files {
			name, _, _ := strings.Cut(strings.TrimSuffix(filepath.Base(file), ".yang"), "@")
			names = append(names, name)
		}
		if ctx, err := backend.LoadModules(paths, []string{"junos-conf-class-of-service"}, backend.LoadOptions{}); err == nil {
			ctx.Close()
			t.Fatal("uncorrected Junos module unexpectedly loaded")
		} else if !strings.Contains(err.Error(), `Parsing module "junos-conf-class-of-service" failed`) {
			t.Fatalf("uncorrected Junos batch: %v", err)
		}
		// Libyang's returned error contains only the final module diagnostic.
		// Check the actual offending token using the strict Go parser as well.
		b, err := cambium.NewContextBuilder(cambium.ContextFlags{DisableSearchdirCwd: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := b.LoadModuleFromPath(vendorSource(t, paths[0], "junos-conf-class-of-service*.yang")); err == nil || !strings.Contains(err.Error(), `invalid escape sequence: \*`) {
			t.Fatalf("uncorrected Junos escape: %v", err)
		}

		var sources []cambium.CorrectedSource
		var want []string
		for _, name := range []string{"junos-conf-class-of-service", "junos-conf-dynamic-profiles"} {
			file := vendorSource(t, paths[0], name+"*.yang")
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			for i, line := range strings.Split(string(data), "\n") {
				if strings.Contains(line, `"\*"`) {
					want = append(want, fmt.Sprintf("%s:%d", filepath.Base(file), i+1))
				}
			}
			source, err := cambium.CorrectSource(file, cambium.NormalizeWildcardEscapes())
			if err != nil {
				t.Fatal(err)
			}
			sources = append(sources, source)
		}
		if len(want) != 10 {
			t.Fatalf("original wildcard matches = %v, want 10", want)
		}
		checkVendorCorrected(t, paths, names, sources, cambium.RevisionPolicy{}, func(rewrites []cambium.SourceRewrite) {
			var got []string
			for _, rewrite := range rewrites {
				got = append(got, fmt.Sprintf("%s:%d", filepath.Base(rewrite.File), rewrite.Line))
			}
			sort.Strings(got)
			sort.Strings(want)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("rewrites = %v, want %v", got, want)
			}
		})
	})

	t.Run("JuniperOpenConfig", func(t *testing.T) {
		root := rawVendorRoot(t, "CAMBIUM_RAW_JUNIPER_OC")
		paths := vendorPaths(root, "models", "ietf", "jti")
		names := []string{
			"openconfig-platform-types", "openconfig-ospf-types", "openconfig-network-instance-types",
			"openconfig-bgp-types", "openconfig-packet-match-types", "openconfig-policy-types",
			"openconfig-vlan-types", "openconfig-mpls-types", "iana-if-type", "openconfig-interfaces",
			"openconfig-if-ip", "openconfig-if-ethernet", "openconfig-if-aggregate", "openconfig-vlan",
			"openconfig-routing-policy", "openconfig-bgp-policy", "openconfig-network-instance",
			"openconfig-system", "openconfig-acl", "openconfig-lldp", "openconfig-local-routing", "jnx-openconfig-dev",
		}
		// Reproduce the original incremental load. A single deferred
		// compilation can reach a different disabled leafref first.
		eager, err := backend.NewContext()
		if err != nil {
			t.Fatal(err)
		}
		defer eager.Close()
		for _, path := range paths {
			if err := eager.SetSearchPath(path); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range names[:len(names)-1] {
			if err := eager.LoadModule(name); err != nil {
				t.Fatal(err)
			}
		}
		if err := eager.LoadModule("jnx-openconfig-dev"); err == nil || !strings.Contains(err.Error(), `Target of leafref "index" cannot be referenced because it is disabled`) {
			t.Fatalf("uncorrected incremental OpenConfig: %v", err)
		}
		if ctx, err := backend.LoadModules(paths, names, backend.LoadOptions{}); err == nil {
			ctx.Close()
			t.Fatal("uncorrected OpenConfig unexpectedly loaded")
		} else if !strings.Contains(err.Error(), "Target of leafref") || !strings.Contains(err.Error(), "cannot be referenced because it is disabled") {
			t.Fatalf("uncorrected OpenConfig error = %v", err)
		}
		data, err := os.ReadFile("testdata/juniper-24.4R2-deviations.txt")
		if err != nil {
			t.Fatal(err)
		}
		targets := strings.Split(strings.TrimSpace(string(data)), "\n")
		if len(targets) != 25 {
			t.Fatalf("deviation targets = %d, want 25", len(targets))
		}
		var corrections []cambium.SourceCorrection
		for _, target := range targets {
			corrections = append(corrections, cambium.DropDeviation(target))
		}
		file := vendorSource(t, paths[0], "jnx-openconfig-dev.yang")
		original, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		_, err = cambium.CorrectSource(file, append(corrections, cambium.DropDeviation("/nonexistent:node"))...)
		if !errors.Is(err, cambium.ErrStaleCorrection) {
			t.Fatalf("stale correction error = %v", err)
		}
		source, err := cambium.CorrectSource(file, corrections...)
		if err != nil {
			t.Fatal(err)
		}
		// Independently parse both snapshots. Every surviving statement,
		// including its children and source location, must be unchanged.
		before, err := yangparse.Parse(string(original), file)
		if err != nil {
			t.Fatal(err)
		}
		after, err := yangparse.Parse(source.Text(), file)
		if err != nil {
			t.Fatal(err)
		}
		var retained []*yangparse.Statement
		for _, st := range before[0].SubStatements() {
			if st.Keyword != "deviation" || !slices.Contains(targets, st.Argument) {
				retained = append(retained, st)
			}
		}
		if len(before[0].SubStatements())-len(retained) != 25 || !reflect.DeepEqual(after[0].SubStatements(), retained) {
			t.Fatal("expected only the 25 selected deviations to change")
		}
		checkVendorCorrected(t, paths, names, []cambium.CorrectedSource{source}, cambium.RevisionPolicy{AllowDuplicateDates: true, AllowOutOfOrderDates: true}, func(rewrites []cambium.SourceRewrite) {
			var got []string
			for _, rewrite := range rewrites {
				got = append(got, rewrite.Target)
			}
			want := append([]string(nil), targets...)
			sort.Strings(got)
			sort.Strings(want)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("deviation rewrites = %v, want %v", got, want)
			}
		})
		disk, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(original, disk) {
			t.Fatal("changed the original deviation module")
		}
	})
}

func rawVendorRoot(t *testing.T, key string) string {
	t.Helper()
	if root := os.Getenv(key); root != "" {
		return root
	}
	t.Skipf("set %s to the raw 24.4R2 bundle", key)
	return ""
}

func vendorPaths(root string, dirs ...string) []string {
	paths := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		paths = append(paths, filepath.Join(root, dir))
	}
	return paths
}

func vendorSource(t *testing.T, root, pattern string) string {
	t.Helper()
	var matches []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			ok, err := filepath.Match(pattern, entry.Name())
			if err != nil {
				return err
			}
			if ok {
				matches = append(matches, path)
			}
		}
		return nil
	})
	if err != nil || len(matches) != 1 {
		t.Fatalf("source %s under %s: %v, error %v", pattern, root, matches, err)
	}
	return matches[0]
}

func checkVendorCorrected(t *testing.T, paths, names []string, sources []cambium.CorrectedSource, policy cambium.RevisionPolicy, check func([]cambium.SourceRewrite)) {
	t.Helper()
	native, err := backend.LoadModulesWithSources(paths, names, backend.LoadOptions{}, sources...)
	if err != nil {
		t.Fatalf("native load: %v", err)
	}
	defer native.Close()
	check(native.LoadReport().SourceRewrites())
	b, err := cambium.NewContextBuilder(cambium.ContextFlags{DisableSearchdirCwd: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.SetRevisionPolicy(policy); err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if err := b.SearchPath(filepath.Join(path, "...")); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.RegisterCorrectedSources(sources...); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if err := b.LoadModule(name, nil, nil); err != nil {
			t.Fatalf("pure load %s: %v", name, err)
		}
	}
	pure, err := b.Build()
	if err != nil {
		t.Fatalf("pure build: %v", err)
	}
	defer pure.Close()
	check(pure.LoadReport().SourceRewrites())
	if len(pure.LoadReport().RequestedModules) != len(names) || len(pure.LoadReport().OmittedContent()) != 0 {
		t.Fatalf("pure report: requested %d of %d, omissions %v", len(pure.LoadReport().RequestedModules), len(names), pure.LoadReport().OmittedContent())
	}
}
