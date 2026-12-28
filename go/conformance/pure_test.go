// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package conformance

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/signalbreak-labs/cambium/go/internal/confmanifest"
)

func TestRunPureAllFlaggedCases(t *testing.T) {
	dir, err := FindConformanceDir()
	if err != nil {
		t.Fatal(err)
	}
	passed, failed, err := RunPure(dir, nil)
	if err != nil {
		t.Fatalf("RunPure: %v", err)
	}
	for _, f := range failed {
		t.Errorf("pure-Go conformance failure: %s", f)
	}
	if len(passed) != 221 {
		t.Fatalf("len(passed) = %d, want 221 (passed: %v)", len(passed), passed)
	}
	for _, name := range []string{
		"scrambled-children",
		"keys-first",
		"ordered-user",
		"constraints-when-xpath-functions",
		"rpc-order",
		"action-list-keys-context",
		"notification-nested-list",
		"metadata-annotation-rfc7952",
		"json-ietf-with-defaults-modes-explicit",
		"json-ietf-with-defaults-modes-trim",
		"json-ietf-with-defaults-modes-all",
		"json-ietf-with-defaults-modes-all-tagged",
		"gnmi-ordered-atomic",
		"anydata-untyped-container",
		"anyxml-opaque-passthrough",
		"anyxml-attributes-namespaced",
		"json-ietf-string-escaping-control-unicode",
	} {
		if !slices.Contains(passed, name) {
			t.Errorf("%s not in passed list", name)
		}
	}
}

func TestRunPureSkipsSchemaIRCases(t *testing.T) {
	dir, err := FindConformanceDir()
	if err != nil {
		t.Fatal(err)
	}
	passed, failed, err := RunPure(dir, []string{"scrambled-children", "schema-cross-kind-order"})
	if err != nil {
		t.Fatalf("RunPure: %v", err)
	}
	if !slices.Contains(passed, "scrambled-children") {
		t.Errorf("scrambled-children not in passed list: %v", passed)
	}
	if slices.Contains(passed, "schema-cross-kind-order") {
		t.Errorf("schema-cross-kind-order should be skipped, not passed: %v", passed)
	}
	for _, f := range failed {
		t.Errorf("unexpected failure: %s", f)
	}
}

func TestRunPureCaseRejectsSchemaIR(t *testing.T) {
	dir, err := FindConformanceDir()
	if err != nil {
		t.Fatal(err)
	}
	c := confmanifest.Case{
		Name:       "schema-cross-kind-order",
		Tier:       confmanifest.TierSchemaIR,
		Module:     "fixtures/schema-cross-kind-order/module",
		ExpectedIR: "fixtures/schema-cross-kind-order/expected-ir.json",
	}
	err = RunPureCase(dir, c)
	if err == nil {
		t.Fatal("RunPureCase(schema-ir) succeeded, want error")
	}
	if err.Error() != `RunPureCase cannot execute schema-ir case "schema-cross-kind-order"` {
		t.Fatalf("unexpected error: %v", err)
	}
}

func writePureVerdictCase(t *testing.T, expect confmanifest.Expect, input string) (dir string, c Case) {
	t.Helper()
	const module = `module pure-verdict {
  yang-version 1.1;
  namespace "urn:pure-verdict";
  prefix pv;

  container c {
    leaf name { type string; mandatory true; }
    leaf d { type string; default "x"; }
    leaf bad { type string; must "../name = 'other'"; }
  }
}
`
	dir = t.TempDir()
	moduleDir := filepath.Join(dir, "fixtures", "pure-verdict", "module")
	if err := os.MkdirAll(moduleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(moduleDir, "pure-verdict.yang"), []byte(module), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fixtures", "pure-verdict", "input.json"), []byte(input), 0o644); err != nil {
		t.Fatal(err)
	}
	c = Case{
		Name:        "pure-verdict",
		Expect:      expect,
		Module:      "fixtures/pure-verdict/module",
		Input:       "fixtures/pure-verdict/input.json",
		InputFormat: "json_ietf",
		DataTree:    true,
		Expected:    map[string]string{},
	}
	if expect != confmanifest.ExpectReject {
		c.Expected["json_ietf"] = "golden/pure-verdict/output.json_ietf"
	}
	return dir, c
}

func assertErrContains(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("got nil error, want one containing %q", want)
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("error %q does not contain %q", err, want)
	}
}

func TestRunPureCaseRejectVerdicts(t *testing.T) {
	dir, c := writePureVerdictCase(t, confmanifest.ExpectReject, `{"pure-verdict:c":{"bad":"a"}}`)
	if err := RunPureCase(dir, c); err != nil {
		t.Fatalf("missing mandatory leaf: %v, want nil", err)
	}

	dir, c = writePureVerdictCase(t, confmanifest.ExpectReject, `{"pure-verdict:c":{"name":"n","bogus":"b"}}`)
	if err := RunPureCase(dir, c); err != nil {
		t.Fatalf("unknown leaf: %v, want nil", err)
	}

	dir, c = writePureVerdictCase(t, confmanifest.ExpectReject, `{"pure-verdict:c":{"name":"n"}}`)
	assertErrContains(t, RunPureCase(dir, c), "datatree: "+msgAcceptedReject)

	for _, empty := range []string{`{}`, " \n"} {
		dir, c = writePureVerdictCase(t, confmanifest.ExpectReject, empty)
		assertErrContains(t, RunPureCase(dir, c), "needs at least one top-level data node")
	}

	dir, c = writePureVerdictCase(t, confmanifest.ExpectReject, `{"pure-verdict:c":{"bad":"a"}}`)
	c.Input = "fixtures/pure-verdict/missing.json"
	assertErrContains(t, RunPureCase(dir, c), "read input")

	dir, c = writePureVerdictCase(t, confmanifest.ExpectReject, `{"pure-verdict:c":{"bad":"a"}}`)
	broken := filepath.Join(dir, c.Module, "pure-verdict.yang")
	if err := os.WriteFile(broken, []byte("module pure-verdict {"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RunPureCase(dir, c); err == nil || strings.Contains(err.Error(), "accepted") {
		t.Fatalf("broken module = %v, want harness failure", err)
	}

	dir, c = writePureVerdictCase(t, confmanifest.ExpectAccept, `{"pure-verdict:c":{"name":"n","bad":"a"}}`)
	assertErrContains(t, RunPureCase(dir, c), "datatree: "+msgRejectedAccept)
}
