// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo && vendormodels

package libyangbackend_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	b "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

func candidateContext(tb testing.TB) *b.Context {
	tb.Helper()
	root := os.Getenv("CAMBIUM_OPENCONFIG")
	if root == "" {
		tb.Fatal("set CAMBIUM_OPENCONFIG")
	}
	dirs := []string{filepath.Join(root, "release", "models"), filepath.Join(root, "third_party", "ietf")}
	modules := []string{"iana-if-type", "openconfig-network-instance-types", "openconfig-bgp-types", "openconfig-packet-match-types",
		"openconfig-policy-types", "openconfig-ospf-types", "openconfig-mpls-types", "openconfig-vlan-types",
		"openconfig-policy-forwarding", "openconfig-network-instance", "openconfig-interfaces"}
	ctx, err := b.LoadModules(dirs, modules, b.LoadOptions{})
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(ctx.Close)
	return ctx
}

func candidateParse(tb testing.TB, ctx *b.Context, data string) *b.DataTree {
	tb.Helper()
	tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, NoState: true, ParseOnly: true}, []byte(data))
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(tree.Close)
	return tree
}

func candidateBase(tb testing.TB, n int, targetIndex bool) string {
	tb.Helper()
	var s strings.Builder
	s.WriteString(`{"openconfig-interfaces:interfaces":{"interface":[`)
	for i := 0; i < n; i++ {
		if i > 0 {
			s.WriteByte(',')
		}
		if _, err := fmt.Fprintf(&s, `{"name":"et-0/0/%d","config":{"name":"et-0/0/%d","description":%q,"type":"iana-if-type:ethernetCsmacd"}`, i, i, strings.Repeat("a", 240)); err != nil {
			tb.Fatal(err)
		}
		if i != 0 || targetIndex {
			s.WriteString(`,"subinterfaces":{"subinterface":[{"index":0,"config":{"index":0}}]}`)
		}
		s.WriteByte('}')
	}
	s.WriteString(`]}}`)
	return s.String()
}

func candidateIncoming(tb testing.TB, n int, subinterface bool) string {
	tb.Helper()
	var s strings.Builder
	s.WriteString(`{"openconfig-network-instance:network-instances":{"network-instance":[`)
	for i := 0; i < n; i++ {
		if i > 0 {
			s.WriteByte(',')
		}
		if _, err := fmt.Fprintf(&s, `{"name":"instance-%d","config":{"name":"instance-%d","type":"openconfig-network-instance-types:DEFAULT_INSTANCE"},"interfaces":{"interface":[{"id":"arbitrary-%d","config":{"id":"arbitrary-%d","interface":"et-0/0/0"`, i, i, i, i); err != nil {
			tb.Fatal(err)
		}
		if subinterface {
			s.WriteString(`,"subinterface":0`)
		}
		s.WriteString(`}}]}}`)
	}
	s.WriteString(`]}}`)
	return s.String()
}

func candidateBytes(tb testing.TB, tree *b.DataTree) []byte {
	tb.Helper()
	v, err := tree.Serialize(b.FormatJSONIETF, b.DefaultSerializeFlags())
	if err != nil {
		tb.Fatal(err)
	}
	return v
}

// Preserve the original present-module benchmark as the comparison point.
var candidateChecks = []struct {
	prefix   string
	validate func(*b.DataTree) error
}{
	{"", func(tree *b.DataTree) error { return tree.Validate(b.ValidateMode{NoState: true, Present: true}) }},
	{"full-", func(tree *b.DataTree) error { return tree.Validate(b.ValidateMode{NoState: true}) }},
	{"module-", func(tree *b.DataTree) error {
		return tree.ValidateModule("openconfig-network-instance", b.ValidateMode{NoState: true})
	}},
}

func TestCandidateOpenConfigLeafrefs(t *testing.T) {
	ctx := candidateContext(t)
	for _, tc := range []struct {
		name       string
		count      int
		index      bool
		diagnostic string
	}{
		{"missing-interface", 0, false, "interface"},
		{"subinterface-on-wrong-interface", 2, false, "subinterface"},
		{"valid", 1, true, ""},
	} {
		for _, check := range candidateChecks {
			t.Run(check.prefix+tc.name, func(t *testing.T) {
				base := candidateParse(t, ctx, candidateBase(t, tc.count, tc.index))
				source := candidateParse(t, ctx, candidateIncoming(t, 1, tc.name != "missing-interface"))
				beforeBase, beforeSource := candidateBytes(t, base), candidateBytes(t, source)
				candidate, err := base.Duplicate()
				if err != nil {
					t.Fatal(err)
				}
				defer candidate.Close()
				if err := candidate.Merge(source, b.MergeOpts{}); err != nil {
					t.Fatal(err)
				}
				err = check.validate(candidate)
				if tc.diagnostic == "" {
					if err != nil {
						t.Fatal(err)
					}
				} else {
					var diagnostics *b.ValidationErrors
					if !errors.As(err, &diagnostics) {
						t.Fatalf("expected validation diagnostics, got %v", err)
					}
					diagnostic, ok := diagnostics.Primary()
					if !ok || diagnostic.ValidationCode != b.ValidationLeafref || !strings.HasSuffix(diagnostic.DataPath, "/"+tc.diagnostic) {
						t.Fatalf("expected %s leafref diagnostic, got %+v", tc.diagnostic, diagnostic)
					}
					t.Logf("expected diagnostic: %+v", diagnostic)
				}
				if !bytes.Equal(beforeBase, candidateBytes(t, base)) || !bytes.Equal(beforeSource, candidateBytes(t, source)) {
					t.Fatal("merge or validation mutated input")
				}
			})
		}
	}
}

func BenchmarkCandidateOpenConfig(bm *testing.B) {
	ctx := candidateContext(bm)
	for _, tc := range []struct {
		name  string
		valid bool
	}{{"valid", true}, {"wrong-subinterface", false}} {
		for _, check := range candidateChecks {
			bm.Run(check.prefix+tc.name, func(bm *testing.B) {
				baseJSON, incomingJSON := candidateBase(bm, 724, tc.valid), candidateIncoming(bm, 16, true)
				base, source := candidateParse(bm, ctx, baseJSON), candidateParse(bm, ctx, incomingJSON)
				samples := make([]time.Duration, bm.N)
				bm.ResetTimer()
				for i := range samples {
					start := time.Now()
					candidate, err := base.Duplicate()
					if err != nil {
						bm.Fatal(err)
					}
					if err := candidate.Merge(source, b.MergeOpts{}); err != nil {
						candidate.Close()
						bm.Fatal(err)
					}
					err = check.validate(candidate)
					candidate.Close()
					samples[i] = time.Since(start)
					if tc.valid {
						if err != nil {
							bm.Fatal(err)
						}
					} else {
						var diagnostics *b.ValidationErrors
						if !errors.As(err, &diagnostics) {
							bm.Fatalf("expected validation diagnostics, got %v", err)
						}
						d, ok := diagnostics.Primary()
						if !ok || d.ValidationCode != b.ValidationLeafref || !strings.HasSuffix(d.DataPath, "/subinterface") {
							bm.Fatalf("wrong diagnostic: %+v", d)
						}
					}
				}
				bm.StopTimer()
				bm.ReportMetric(float64(len(baseJSON)), "base-B")
				bm.ReportMetric(float64(len(incomingJSON)), "value-B")
				if len(samples) >= 100 {
					slices.Sort(samples)
					bm.ReportMetric(float64(samples[len(samples)-len(samples)/100-1]), "p99-ns")
				}
			})
		}
	}
}
