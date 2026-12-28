// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/signalbreak-labs/cambium/go/datatree"
)

const mwSchema = `module mw {
    namespace "urn:mw"; prefix mw;
    leaf kind { type string; }
    leaf speed {
        when "../kind = 'fast'";
        must ". <= 100";
        type uint16;
    }
}`

func TestMustWhenSatisfied(t *testing.T) {
	mod := loadModSrc(t, mwSchema, "mw")
	if err := validateOne(t, mod, `{"mw:kind":"fast","mw:speed":50}`); err != nil {
		t.Fatalf("when true + must true should be valid: %v", err)
	}
	// boundary: 100 <= 100
	if err := validateOne(t, mod, `{"mw:kind":"fast","mw:speed":100}`); err != nil {
		t.Fatalf("speed=100 should satisfy must '. <= 100': %v", err)
	}
}

func TestWhenViolation(t *testing.T) {
	mod := loadModSrc(t, mwSchema, "mw")
	err := validateOne(t, mod, `{"mw:kind":"slow","mw:speed":50}`)
	if err == nil || !strings.Contains(err.Error(), "when condition") {
		t.Fatalf("speed present but when false, expected when violation, got %v", err)
	}
}

func TestMustViolation(t *testing.T) {
	mod := loadModSrc(t, mwSchema, "mw")
	err := validateOne(t, mod, `{"mw:kind":"fast","mw:speed":200}`)
	if err == nil || !strings.Contains(err.Error(), "must condition") {
		t.Fatalf("speed=200 violates must '. <= 100', expected must violation, got %v", err)
	}
}

const mwCountSchema = `module mwc {
    namespace "urn:mwc"; prefix mwc;
    list srv { key id; leaf id { type string; } }
    leaf onlyone { type string; must "count(/mwc:srv) <= 2"; }
}`

func TestMustCountAbsolutePath(t *testing.T) {
	mod := loadModSrc(t, mwCountSchema, "mwc")
	if err := validateOne(t, mod, `{"mwc:srv":[{"id":"a"},{"id":"b"}],"mwc:onlyone":"x"}`); err != nil {
		t.Fatalf("2 servers satisfies count<=2: %v", err)
	}
	err := validateOne(t, mod, `{"mwc:srv":[{"id":"a"},{"id":"b"},{"id":"c"}],"mwc:onlyone":"x"}`)
	if err == nil || !strings.Contains(err.Error(), "must condition") {
		t.Fatalf("3 servers violates count<=2, expected must violation, got %v", err)
	}
}

// TestMustUnsupportedFunctionSkipped guards the safety rule: a must using a
// construct the engine does not support (here an unbound variable reference) is
// SKIPPED under default options, and fails with ErrUnsupportedValidation under
// StrictValidation.
func TestMustUnsupportedFunctionSkipped(t *testing.T) {
	mod := loadModSrc(t, `module mws {
        namespace "urn:mws"; prefix mws;
        leaf x { must "$var = 1"; type string; }
    }`, "mws")
	if err := validateOne(t, mod, `{"mws:x":"abc"}`); err != nil {
		t.Fatalf("unsupported must expression must be skipped under default options, got %v", err)
	}
	tree, err := datatree.Parse(mod, datatree.FormatJSONIETF, []byte(`{"mws:x":"abc"}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := tree.ValidateWithOptions(datatree.ValidationOptions{StrictValidation: true}); !errors.Is(err, datatree.ErrUnsupportedValidation) {
		t.Fatalf("expected ErrUnsupportedValidation under StrictValidation, got %v", err)
	}
}

func TestMustReMatchFunction(t *testing.T) {
	mod := loadModSrc(t, `module mwu {
        namespace "urn:mwu"; prefix mwu;
        leaf x { must "re-match(., '[0-9]+')"; type string; }
    }`, "mwu")
	if err := validateOne(t, mod, `{"mwu:x":"123"}`); err != nil {
		t.Fatalf("re-match should accept digit-only value: %v", err)
	}
	err := validateOne(t, mod, `{"mwu:x":"abc"}`)
	if err == nil || !strings.Contains(err.Error(), "must condition") {
		t.Fatalf("re-match should reject non-matching value, got %v", err)
	}
}

func TestWhenBitIsSetFunction(t *testing.T) {
	mod := loadModSrc(t, `module mwb {
        namespace "urn:mwb"; prefix mwb;
        container top {
            leaf flags { type bits { bit enabled; bit debug; } }
            leaf guarded { when "bit-is-set(../flags, 'enabled')"; type string; }
        }
    }`, "mwb")
	if err := validateOne(t, mod, `{"mwb:top":{"flags":"enabled debug","guarded":"ok"}}`); err != nil {
		t.Fatalf("bit-is-set should accept present bit: %v", err)
	}
	err := validateOne(t, mod, `{"mwb:top":{"flags":"debug","guarded":"blocked"}}`)
	if err == nil || !strings.Contains(err.Error(), "when condition") {
		t.Fatalf("bit-is-set should reject absent bit, got %v", err)
	}
}

func TestWhenDerivedFromFunctions(t *testing.T) {
	mod := loadModSrc(t, `module mwd {
        namespace "urn:mwd"; prefix mwd;
        identity root;
        identity base { base root; }
        identity child { base base; }
        container top {
            leaf kind { type identityref { base root; } }
            leaf strict { when "derived-from(../kind, 'mwd:base')"; type string; }
            leaf self { when "derived-from-or-self(../kind, 'mwd:base')"; type string; }
        }
    }`, "mwd")
	if err := validateOne(t, mod, `{"mwd:top":{"kind":"child","strict":"ok","self":"ok"}}`); err != nil {
		t.Fatalf("derived-from should accept child identity: %v", err)
	}
	if err := validateOne(t, mod, `{"mwd:top":{"kind":"base","self":"ok"}}`); err != nil {
		t.Fatalf("derived-from-or-self should accept base identity: %v", err)
	}
	err := validateOne(t, mod, `{"mwd:top":{"kind":"base","strict":"blocked"}}`)
	if err == nil || !strings.Contains(err.Error(), "when condition") {
		t.Fatalf("derived-from should reject base itself, got %v", err)
	}
}
