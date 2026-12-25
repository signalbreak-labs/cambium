// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	cambium "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

func combinedContext(t *testing.T) *cambium.Context {
	t.Helper()
	path := filepath.Join(t.TempDir(), "combined.yang")
	const src = `module combined {
  yang-version 1.1;
  namespace "urn:combined"; prefix c;
  import ietf-yang-types { prefix yang; }
  leaf low { type uint8; }
  leaf filter { type yang:xpath1.0; must ". = '/combined:item/name'"; }
  leaf high { type uint8; }
  list item {
    key name;
    leaf name { type string; }
    leaf first { type string; mandatory true; }
    leaf second { type string; mandatory true; }
    leaf status { config false; type string; mandatory true; }
  }
 }`
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, err := cambium.NewContext()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ctx.Close)
	if err := ctx.LoadModuleFromPath(path); err != nil {
		t.Fatal(err)
	}
	return ctx
}

func checkItemDiagnostics(err error, name string, code cambium.RuleCode) error {
	var outer *cambium.Error
	var ve *cambium.ValidationErrors
	if !errors.As(err, &outer) || outer.Code != code || !errors.As(err, &ve) {
		return fmt.Errorf("expected structured %s diagnostics for %s, got %v", code, name, err)
	}
	first, second := false, false
	for _, d := range ve.Diagnostics() {
		if d.Code != code || d.ValidationCode != cambium.ValidationMandatory || !strings.Contains(d.DataPath, "[name='"+name+"']") {
			return fmt.Errorf("unexpected diagnostic for %s: %+v", name, d)
		}
		first = first || strings.Contains(d.Message, `"first"`)
		second = second || strings.Contains(d.Message, `"second"`)
	}
	if ve.Len() != 2 || !first || !second {
		return fmt.Errorf("want both missing config leaves, got %+v", ve.Diagnostics())
	}
	return nil
}

func TestParseWithValidationMultiError(t *testing.T) {
	ctx := combinedContext(t)
	data := []byte(`{"combined:item":[{"name":"router"}]}`)
	mode := cambium.ParseMode{Strict: true, NoState: true}
	tree, err := ctx.ParseWithValidation(cambium.FormatJSONIETF, mode, cambium.ValidateMode{MultiError: true}, data)
	if tree != nil {
		tree.Close()
		t.Fatal("invalid data returned a tree")
	}
	if check := checkItemDiagnostics(err, "router", cambium.RuleCodeParse); check != nil {
		t.Fatal(check)
	}
}

func TestParseWithValidationModes(t *testing.T) {
	ctx := combinedContext(t)
	parse := cambium.ParseMode{Strict: true}
	config := cambium.ValidateMode{NoState: true, MultiError: true}
	const valid = `{"combined:item":[{"name":"router","first":"x","second":"y"}]}`
	for _, tc := range []struct {
		name, data string
		pm         cambium.ParseMode
		vm         cambium.ValidateMode
		wantErr    bool
	}{
		{"validate config", valid, parse, config, false},
		{"parse config", valid, cambium.ParseMode{NoState: true}, cambium.ValidateMode{}, false},
		{"state required", valid, parse, cambium.ValidateMode{}, true},
		{"state forbidden", `{"combined:item":[{"name":"router","first":"x","second":"y","status":"up"}]}`, parse, config, true},
		{"empty datastore", `{}`, parse, config, false},
		{"conflicting parse flags", valid, cambium.ParseMode{Strict: true, Opaque: true}, config, true},
		{"parse only conflict", valid, cambium.ParseModeDataOnly, config, true},
		{"syntax", `{"combined:item":[`, parse, config, true},
		{"NUL", "{}\x00", parse, config, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree, err := ctx.ParseWithValidation(cambium.FormatJSONIETF, tc.pm, tc.vm, []byte(tc.data))
			if tree != nil {
				defer tree.Close()
			}
			if tc.wantErr {
				var pe *cambium.Error
				if tree != nil || !errors.As(err, &pe) || pe.Code != cambium.RuleCodeParse {
					t.Fatalf("expected no tree and parse error, got %v, %v", tree, err)
				}
			} else if err != nil || tree == nil {
				t.Fatalf("expected success, got %v, %v", tree, err)
			}
		})
	}
}

func TestParseWithValidationFailureLifecycle(t *testing.T) {
	ctx := combinedContext(t)
	data := []byte(`<item xmlns="urn:combined"><name>edge</name></item>`)
	mode := cambium.ParseMode{Strict: true, NoState: true}
	tree, err := ctx.ParseWithValidation(cambium.FormatXML, mode, cambium.ValidateMode{MultiError: true}, data)
	if tree != nil {
		tree.Close()
		t.Fatal("unexpected partial tree")
	}
	if check := checkItemDiagnostics(err, "edge", cambium.RuleCodeParse); check != nil {
		t.Fatal(check)
	}
	// A failed combined parse cannot freeze the context or leave diagnostics
	// visible to an unrelated operation on the same thread.
	if loadErr := ctx.LoadModule("combined"); loadErr != nil {
		t.Fatal(loadErr)
	}
	legacy, legacyErr := ctx.Parse(cambium.FormatXML, mode, data)
	if legacy != nil {
		legacy.Close()
		t.Fatal("unexpected legacy parse success")
	}
	var ve *cambium.ValidationErrors
	if legacyErr == nil || errors.As(legacyErr, &ve) || !strings.Contains(legacyErr.Error(), `"first"`) {
		t.Fatalf("legacy error changed: %v", legacyErr)
	}
	if check := checkItemDiagnostics(err, "edge", cambium.RuleCodeParse); check != nil {
		t.Fatal(check)
	}
	ctx.Close()
	if closed, closedErr := ctx.ParseWithValidation(cambium.FormatXML, mode, cambium.ValidateMode{}, data); closedErr == nil || closed != nil {
		t.Fatalf("closed context returned %v, %v", closed, closedErr)
	}
}

func TestValidateCollectConcurrentDiagnostics(t *testing.T) {
	const workers = 8
	for _, shared := range []bool{true, false} {
		t.Run(fmt.Sprintf("shared=%t", shared), func(t *testing.T) {
			var contexts [workers]*cambium.Context
			for i := range contexts {
				if shared && i != 0 {
					contexts[i] = contexts[0]
					continue
				}
				contexts[i] = combinedContext(t)
				empty := contexts[i].NewData()
				empty.Close()
			}
			start := make(chan struct{})
			var wg sync.WaitGroup
			for i, ctx := range contexts {
				wg.Go(func() {
					<-start
					name := fmt.Sprintf("item-%d", i)
					data := []byte(fmt.Sprintf(`{"combined:item":[{"name":%q}]}`, name))
					for j := range 8 {
						vm := cambium.ValidateMode{NoState: true, MultiError: true}
						if j%2 == 0 {
							tree, err := ctx.ParseWithValidation(cambium.FormatJSONIETF, cambium.ParseMode{Strict: true}, vm, data)
							if tree != nil {
								tree.Close()
								t.Error("unexpected tree")
								return
							}
							if check := checkItemDiagnostics(err, name, cambium.RuleCodeParse); check != nil {
								t.Error(check)
								return
							}
						} else {
							tree, err := ctx.Parse(cambium.FormatJSONIETF, cambium.ParseModeDataOnly, data)
							if err != nil {
								t.Error(err)
								return
							}
							err = tree.Validate(vm)
							tree.Close()
							if check := checkItemDiagnostics(err, name, cambium.RuleCodeValidate); check != nil {
								t.Error(check)
								return
							}
						}
					}
				})
			}
			close(start)
			wg.Wait()
		})
	}
}

// The xpath1.0 type plugin temporarily changes logging while parsing the
// filter. The subsequent validation must still retain both diagnostics.
func TestParseWithValidationXPathValue(t *testing.T) {
	ctx := combinedContext(t)
	mode := cambium.ValidateMode{NoState: true, MultiError: true}
	for _, tc := range []struct {
		format cambium.Format
		data   string
	}{
		{cambium.FormatJSONIETF, `{"combined:filter":"/combined:item/name","combined:item":[{"name":"router"}]}`},
		{cambium.FormatXML, `<filter xmlns="urn:combined" xmlns:c="urn:combined">/c:item/c:name</filter><item xmlns="urn:combined"><name>router</name></item>`},
	} {
		tree, err := ctx.ParseWithValidation(tc.format, cambium.ParseMode{Strict: true}, mode, []byte(tc.data))
		if tree != nil {
			tree.Close()
			t.Fatal("invalid data returned a tree")
		}
		if check := checkItemDiagnostics(err, "router", cambium.RuleCodeParse); check != nil {
			t.Error(check)
		}
		tree, err = ctx.Parse(tc.format, cambium.ParseModeDataOnly, []byte(tc.data))
		if err != nil {
			t.Fatal(err)
		}
		err = tree.Validate(mode)
		tree.Close()
		if check := checkItemDiagnostics(err, "router", cambium.RuleCodeValidate); check != nil {
			t.Error(check)
		}
	}
}

func TestParseWithValidationTypeDiagnostics(t *testing.T) {
	ctx := combinedContext(t)
	data := []byte(`{"combined:low":-1,"combined:filter":"/combined:item/name","combined:high":256}`)
	tree, err := ctx.ParseWithValidation(cambium.FormatJSONIETF, cambium.ParseMode{Strict: true}, cambium.ValidateMode{MultiError: true}, data)
	if tree != nil {
		tree.Close()
		t.Fatal("invalid data returned a tree")
	}
	var ve *cambium.ValidationErrors
	if !errors.As(err, &ve) {
		t.Fatalf("missing structured parse error: %v", err)
	}
	low, high := false, false
	for _, d := range ve.Diagnostics() {
		low = low || strings.Contains(d.Message, "-1")
		high = high || strings.Contains(d.Message, "256")
	}
	if !low || !high {
		t.Fatalf("missing type diagnostics: %+v", ve.Diagnostics())
	}
}

func TestParseWithValidationPresent(t *testing.T) {
	ctx, _ := loadValidationContext(t)
	defer ctx.Close()
	for _, present := range []bool{true, false} {
		tree, err := ctx.ParseWithValidation(cambium.FormatJSONIETF, cambium.ParseMode{Strict: true}, cambium.ValidateMode{NoState: true, Present: present}, []byte(`{}`))
		if tree != nil {
			tree.Close()
		}
		if (err == nil) != present || (tree != nil) != present {
			t.Fatalf("Present=%t, got %v, %v", present, tree, err)
		}
	}
}
