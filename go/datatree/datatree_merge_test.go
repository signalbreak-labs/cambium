// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
	"github.com/signalbreak-labs/cambium/go/datatree"
)

func TestMergePreservesUserOrder(t *testing.T) {
	mods := loadOrderedMods(t)
	source, err := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(
		`{"ordered-demo:config":{"entry":[{"name":"c","value":1},{"name":"a","value":2},{"name":"b","value":3}],"tag":["z","a"]}}`,
	))
	if err != nil {
		t.Fatal(err)
	}
	srcBefore, _ := source.Serialize(datatree.FormatJSONIETF)

	target, err := datatree.NewModules(mods)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := target.NewPath("/ordered-demo:config", nil, datatree.NewPathOpts{}); err != nil {
		t.Fatal(err)
	}
	if err := target.Merge(source, datatree.MergeOpts{}); err != nil {
		t.Fatalf("Merge: %v", err)
	}
	got, _ := target.Serialize(datatree.FormatJSONIETF)
	if !bytes.Equal(got, srcBefore) {
		t.Fatalf("Merge lost order:\ngot:  %s\nwant: %s", got, srcBefore)
	}
	srcAfter, _ := source.Serialize(datatree.FormatJSONIETF)
	if !bytes.Equal(srcBefore, srcAfter) {
		t.Fatal("Merge mutated source tree")
	}
}

func TestMergeConflictErrorsWithoutMutation(t *testing.T) {
	mod := loadCRUDModule(t)
	target, _ := datatree.New(mod)
	if _, err := target.NewPath("/cambium-data-crud-demo:top/counter", strPtr("1"), datatree.NewPathOpts{}); err != nil {
		t.Fatal(err)
	}
	source, _ := datatree.New(mod)
	if _, err := source.NewPath("/cambium-data-crud-demo:top/nested/name", strPtr("n"), datatree.NewPathOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := source.NewPath("/cambium-data-crud-demo:top/counter", strPtr("2"), datatree.NewPathOpts{}); err != nil {
		t.Fatal(err)
	}
	ref, _ := target.Get("/cambium-data-crud-demo:top/counter")

	if err := target.Merge(source, datatree.MergeOpts{}); !hasRuleCode(err, cambium.RuleCodeValidate) {
		t.Fatalf("Merge conflict = %v, want RuleCodeValidate", err)
	}
	if target.Exists("/cambium-data-crud-demo:top/nested/name") {
		t.Fatal("failed Merge partially mutated target")
	}
	if s, ok, err := ref.ValueStr(); err != nil || !ok || s != "1" {
		t.Fatalf("ref after failed Merge = (%q, %v, %v), want fresh 1", s, ok, err)
	}
}

func TestMergeUnionKeySamePrintedPathAndReply(t *testing.T) {
	mods := buildModuleSet(t, "m", `module m {
		yang-version 1.1; namespace "urn:m"; prefix m;
		container c {
			list row {
				key k; ordered-by user;
				leaf k { type union { type uint8; type string; } }
				leaf v { type string; }
				leaf d { type string; default "x"; }
			}
			leaf-list tag { type union { type uint8; type string; } ordered-by user; }
		}
		container st {
			config false;
			list e { leaf a { type string; } }
			leaf-list d { type string; }
		}
	}`)
	for _, tc := range []struct {
		name, base, source string
		conflict           bool
	}{
		{"number", `{"m:c":{"row":[{"k":1,"v":"a"}]}}`, `{"m:c":{"row":[{"k":1,"v":"b"}]}}`, true},
		{"string", `{"m:c":{"row":[{"k":"1","v":"a"}]}}`, `{"m:c":{"row":[{"k":"1","v":"b"}]}}`, true},
		{"string while number has new value", `{"m:c":{"row":[{"k":1,"v":"b"},{"k":"1","v":"a"}]}}`, `{"m:c":{"row":[{"k":"1","v":"b"}]}}`, true},
		{"equal", `{"m:c":{"row":[{"k":1,"v":"a"},{"k":"1","v":"b"}]}}`, `{"m:c":{"row":[{"k":"1","v":"b"}]}}`, false},
		{"other union key", `{"m:c":{"row":[{"k":1,"v":"a"}]}}`, `{"m:c":{"row":[{"k":"1","v":"b"}]}}`, false},
		{"reordered user data", `{"m:c":{"row":[{"k":1},{"k":"1"}],"tag":["a","b","c"]}}`, `{"m:c":{"row":[{"k":"1"},{"k":1}],"tag":["c","b","a"]}}`, false},
		{"reordered state data", `{"m:st":{"e":[{"a":"1"},{"a":"2"}],"d":["1","2"]}}`, `{"m:st":{"e":[{"a":"2"},{"a":"1"}],"d":["2","1"]}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, err := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(tc.base))
			if err != nil {
				t.Fatal(err)
			}
			src, err := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(tc.source))
			if err != nil {
				t.Fatal(err)
			}
			err = base.Merge(src, datatree.MergeOpts{})
			if tc.conflict != hasRuleCode(err, cambium.RuleCodeValidate) || (!tc.conflict && err != nil) {
				t.Fatalf("Merge error = %v, want conflict=%v", err, tc.conflict)
			}
		})
	}

	replyMods := buildModuleSet(t, "m", `module m { yang-version 1.1; namespace "urn:m"; prefix m; rpc r { output { leaf a { type string; } } } }`)
	reply := func(val string) *datatree.Tree {
		tr, err := datatree.ParseOpModules(replyMods, datatree.FormatJSONIETF, datatree.OpTypeReply, []byte(`{"m:r":{"a":"`+val+`"}}`))
		if err != nil {
			t.Fatal(err)
		}
		return tr
	}
	if err := reply("1").Merge(reply("1"), datatree.MergeOpts{}); err != nil {
		t.Fatalf("equal reply merge: %v", err)
	}
	if err := reply("1").Merge(reply("2"), datatree.MergeOpts{}); !hasRuleCode(err, cambium.RuleCodeValidate) {
		t.Fatalf("conflicting reply merge = %v, want RuleCodeValidate", err)
	}
}

func TestMergeImplicitDefaultStaleAndReverseMust(t *testing.T) {
	mods := buildModuleSet(t, "modes", `module modes {
		yang-version 1.1; namespace "urn:modes"; prefix m;
		leaf guard {
			type string;
			must "not(/m:settings/m:mode = 'forbidden')" { error-message "forbidden"; }
		}
		container settings {
			leaf active { type boolean; }
			leaf mode { type string; default "auto"; }
		}
	}`)
	base, err := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(`{"modes:guard":"ok","modes:settings":{"active":true}}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := base.AddDefaults(datatree.ImplicitOpts{}); err != nil {
		t.Fatal(err)
	}
	ref, _ := base.Get("/modes:settings/mode")
	incoming, _ := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(`{"modes:settings":{"mode":"manual"}}`))
	if err := base.Merge(incoming, datatree.MergeOpts{}); err != nil {
		t.Fatalf("Merge over default: %v", err)
	}
	if _, err := ref.Name(); !hasRuleCode(err, cambium.RuleCodeStale) {
		t.Fatalf("Merge did not stale handle: %v", err)
	}
	modeNode, err := base.Get("/modes:settings/mode")
	if err != nil {
		t.Fatal(err)
	}
	if s, ok, err := modeNode.ValueStr(); err != nil || !ok || s != "manual" {
		t.Fatalf("mode = (%q, %v, %v), want manual", s, ok, err)
	}
	if def, err := modeNode.IsDefault(); err != nil || def {
		t.Fatalf("mode IsDefault = (%v, %v), want false", def, err)
	}

	badIncoming, _ := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(`{"modes:settings":{"mode":"forbidden"}}`))
	cand, _ := base.Duplicate()
	if err := cand.RemovePath("/modes:settings/mode"); err != nil {
		t.Fatal(err)
	}
	if err := cand.Merge(badIncoming, datatree.MergeOpts{}); err != nil {
		t.Fatal(err)
	}
	err = cand.Validate()
	if err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Fatalf("Validate after reverse must merge = %v, want forbidden violation", err)
	}
}

func TestMergeCrossContextRejected(t *testing.T) {
	m1 := loadCRUDModule(t)
	m2 := loadCRUDModule(t)
	t1, _ := datatree.New(m1)
	t2, _ := datatree.New(m2)
	if err := t1.Merge(t2, datatree.MergeOpts{}); !hasRuleCode(err, cambium.RuleCodeDataPath) {
		t.Fatalf("cross-context Merge = %v, want RuleCodeDataPath", err)
	}
}
