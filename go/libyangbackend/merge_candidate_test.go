// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend_test

import (
	"bytes"
	"errors"
	"testing"

	b "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

func TestMergeCandidate(t *testing.T) {
	ctx := constraintContext(t, "reverse", `module reverse {
      yang-version 1.1; namespace "urn:reverse"; prefix r;
      leaf guard {
        type string;
        must "not(/r:change/r:flag = 'bad')" { error-message "guard disallows bad flag"; }
      }
      container change {
        leaf flag {type string;}
        leaf-list tag {type string; ordered-by user;}
      }
      container common { leaf name {type string;} }
    }`)
	parse := func(doc string) *b.DataTree {
		t.Helper()
		tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseModeDataOnly, []byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tree.Close)
		return tree
	}
	snapshot := func(tree *b.DataTree) []byte {
		t.Helper()
		flags := b.DefaultSerializeFlags()
		flags.Shrink = true
		data, err := tree.Serialize(b.FormatJSONIETF, flags)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	base := parse(`{"reverse:guard":"present","reverse:common":{"name":"old"}}`)
	before := snapshot(base)
	for _, tc := range []struct {
		name, doc string
	}{
		{"valid", `{"reverse:change":{"flag":"good","tag":["z","a"]}}`},
		{"reverse-must", `{"reverse:change":{"flag":"bad"}}`},
		{"shared-last", `{"reverse:change":{"flag":"good"},"reverse:common":{"name":"new"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			incoming := parse(tc.doc)
			sourceBefore := snapshot(incoming)
			candidate, err := base.Duplicate()
			if err != nil {
				t.Fatal(err)
			}
			defer candidate.Close()
			err = candidate.Merge(incoming, b.MergeOpts{})
			if tc.name == "shared-last" {
				var e *b.Error
				if !errors.As(err, &e) || e.Code != b.RuleCodeValidate || !bytes.Equal(before, snapshot(candidate)) {
					t.Fatalf("expected conflict without mutation: %v", err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				err = candidate.Validate(b.ValidateMode{Present: true})
				if tc.name == "reverse-must" {
					var diagnostics *b.ValidationErrors
					if !errors.As(err, &diagnostics) {
						t.Fatalf("expected validation error: %v", err)
					}
					primary, ok := diagnostics.Primary()
					if !ok || primary.ValidationCode != b.ValidationMust || primary.DataPath != "/reverse:guard" {
						t.Fatalf("expected a reverse must on the base guard: %+v", primary)
					}
				} else {
					if err != nil {
						t.Fatal(err)
					}
					if got := snapshot(candidate); !bytes.Contains(got, []byte(`"tag":["z","a"]`)) {
						t.Fatalf("lost user order: %s", got)
					}
				}
			}
			if !bytes.Equal(before, snapshot(base)) || !bytes.Equal(sourceBefore, snapshot(incoming)) {
				t.Fatal("input mutated")
			}
		})
	}
}

func TestMergeImplicitDefault(t *testing.T) {
	ctx := constraintContext(t, "modes", `module modes {
      yang-version 1.1; namespace "urn:modes"; prefix m;
      container settings {
        leaf active {type boolean;}
        leaf mode {type string; default "auto";}
      }
    }`)
	parse := func(doc string) *b.DataTree {
		t.Helper()
		tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseModeDataOnly, []byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tree.Close)
		return tree
	}
	base := parse(`{"modes:settings":{"active":true}}`)
	if err := base.AddDefaults(b.ImplicitOpts{}); err != nil {
		t.Fatal(err)
	}
	check := func(want string, implicit bool) {
		t.Helper()
		node, err := base.Get("/modes:settings/mode")
		if err != nil {
			t.Fatal(err)
		}
		if value, ok, err := node.ValueStr(); err != nil || !ok || value != want {
			t.Fatalf("mode = %q, ok = %v, error = %v, want %q", value, ok, err, want)
		}
		if got, err := node.IsDefault(); err != nil || got != implicit {
			t.Fatalf("default = %v, error = %v, want %v", got, err, implicit)
		}
	}
	check("auto", true)
	incoming := parse(`{"modes:settings":{"mode":"manual"}}`)
	if err := base.Merge(incoming, b.MergeOpts{}); err != nil {
		t.Fatal(err)
	}
	check("manual", false)
}
