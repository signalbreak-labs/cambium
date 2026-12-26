// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend_test

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cambium "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

func parseAtContext(t *testing.T) *cambium.Context {
	t.Helper()
	dir := t.TempDir()
	for name, src := range map[string]string{
		"base": `module base {
			yang-version 1.1; namespace "urn:base"; prefix b;
			container root {
                anydata blob; anyxml raw;
				list device { key name; leaf name { type string; } }
				list sample { config false; leaf v { type string; } }
			}
		}`,
		"ext": `module ext {
			yang-version 1.1; namespace "urn:ext"; prefix e; import base { prefix b; }
			container second { leaf value { type string; } }
			list typed {
				key "big flag fraction"; leaf big { type uint64; }
				leaf flag { type boolean; } leaf fraction { type decimal64 { fraction-digits 2; } }
			}
			list union-entry {
				key id;
				leaf id { type union { type uint8; type string; } }
			}
			rpc reset { input { container request; } }
			augment "/b:root/b:device" {
				container system {
					list unit {
						key "slot port";
						leaf slot { type uint16; }
						leaf port { type string; }
						leaf-list route { ordered-by user; type string; }
						leaf status { config false; type boolean; }
						leaf enabled { type boolean; mandatory true; }
					}
				}
			}
		}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name+".yang"), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, err := cambium.LoadModules([]string{dir}, []string{"base", "ext"}, cambium.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ctx.Close)
	return ctx
}

const parseAtSystem = `/base:root/device[name='et-0/0/0']/ext:system`
const parseAtUnit = parseAtSystem + `/unit[slot='7'][port="a]b's\c"]`
const parseAtEntry = `{"slot":7,"port":"a]b's\\c","route":["z","a"],"enabled":true}`
const parseAtFull = `{"base:root":{"device":[{"name":"et-0/0/0","ext:system":{"unit":[` + parseAtEntry + `]}}]}}`

func TestParseAtMatchesDocument(t *testing.T) {
	ctx := parseAtContext(t)
	mode := cambium.ParseMode{Strict: true}
	for _, tc := range []struct{ name, path, value, full string }{
		{"augmented container", parseAtSystem, `{"unit":[` + parseAtEntry + `]}`, parseAtFull},
		{"entry without keys", parseAtUnit, `{"route":["z","a"],"enabled":true}`, parseAtFull},
		{"entry with escaped qualified key", parseAtUnit, `{"route":["z","a"],"ext:sl\u006ft":7,"enabled":true}`, parseAtFull},
		{"entry including keys", parseAtUnit, parseAtEntry, parseAtFull},
		{"entry reordered predicates", parseAtSystem + `/unit[ext:port="a]b's\c"][slot='7']`, parseAtEntry, parseAtFull},
		{"union key supplied", "/ext:union-entry[id='7']", `{"id":7}`, `{"ext:union-entry":[{"id":7}]}`},
		{"union key omitted", "/ext:union-entry[id='7']", `{}`, `{"ext:union-entry":[{"id":7}]}`},
		{"native representations", `/ext:typed[big='18446744073709551615'][flag='true'][fraction='1.20']`, `{"fraction":"1.2"}`, `{"ext:typed":[{"big":"18446744073709551615","flag":true,"fraction":"1.2"}]}`},
		{"top container", "/ext:second", `{"value":"two"}`, `{"ext:second":{"value":"two"}}`},
		{"empty nonpresence", "/ext:second", `{}`, `{"ext:second":{}}`},
		{"root multiple modules", "/", `{"base:root":{"device":[{"name":"a"}]},"ext:second":{"value":"b"}}`, `{"base:root":{"device":[{"name":"a"}]},"ext:second":{"value":"b"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantTree, err := ctx.Parse(cambium.FormatJSONIETF, mode, []byte(tc.full))
			if err != nil {
				t.Fatal(err)
			}
			defer wantTree.Close()
			gotTree, err := ctx.ParseAt(tc.path, cambium.FormatJSONIETF, mode, []byte(tc.value))
			if err != nil {
				t.Fatal(err)
			}
			defer gotTree.Close()
			for _, format := range []cambium.Format{cambium.FormatJSONIETF, cambium.FormatXML} {
				flags := cambium.DefaultSerializeFlags()
				flags.KeepEmptyContainers = true
				got, err := gotTree.Serialize(format, flags)
				if err != nil {
					t.Fatal(err)
				}
				want, err := wantTree.Serialize(format, flags)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got, want) {
					t.Fatalf("ParseAt = %s, Parse = %s", got, want)
				}
			}
		})
	}
}

func TestParseAtInvalid(t *testing.T) {
	ctx := parseAtContext(t)
	mode := cambium.ParseMode{Strict: true, ParseOnly: true}
	for _, tc := range []struct{ name, path, value string }{
		{"different key", parseAtUnit, `{"port":"other"}`},
		{"different union member", "/ext:union-entry[id='7']", `{"id":"7"}`},
		{"different numeric key", parseAtUnit, `{"slot":8}`},
		{"invalid numeric encoding", parseAtUnit, `{"slot":"7"}`},
		{"duplicate key", parseAtUnit, `{"slot":7,"sl\u006ft":7}`},
		{"duplicate key alias", parseAtUnit, `{"slot":7,"ext:slot":7}`},
		{"duplicate nested name", parseAtSystem, `{"unit":[{"slot":7,"port":"p","enabled":false,"enabled":true}]}`},
		{"missing key", parseAtSystem + "/unit[slot='7']", `{}`},
		{"unselected list", parseAtSystem + "/unit", `{}`},
		{"unselected ancestor", "/base:root/device/ext:system", `{}`},
		{"repeated key", parseAtSystem + "/unit[slot='7'][ext:slot='7']", `{}`},
		{"non-key", parseAtSystem + "/unit[enabled='true'][port='p']", `{}`},
		{"invalid predicate type", parseAtSystem + "/unit[slot='abc'][port='p']", `{}`},
		{"wrong module", "/other:root", `{}`},
		{"leaf target", parseAtUnit + "/enabled", `{}`},
		{"keyless list", "/base:root/sample", `{}`},
		{"anydata ancestor", "/base:root/blob/ext:second", `{"value":"x"}`},
		{"anyxml ancestor", "/base:root/raw/ext:second", `{"value":"x"}`},
		{"rpc ancestor", "/ext:reset/request", `{}`},
		{"keyless ancestor", "/base:root/sample[1]", `{}`},
		{"wrong leaf in strict mode", parseAtSystem, `{"typo":1}`},
		{"array", parseAtSystem, `[]`},
		{"scalar", parseAtSystem, `false`},
		{"trailing input", parseAtSystem, `{}{}`},
		{"empty path", "", `{}`},
		{"relative path", "base:root", `{}`},
		{"predicate syntax", `/base:root/device[name="x]`, `{}`},
		{"not equality", `/base:root/device[name!="x"]`, `{}`},
		{"variable", `/base:root/device[name=$x]`, `{}`},
		{"unquoted", `/base:root/device[name=1]`, `{}`},
		{"NUL in path", "/base:root\x00/ignored", `{}`},
		{"NUL in JSON", parseAtSystem, "{}\x00"},
		{"escaped NUL", "/ext:second", `{"value":"x\u0000y"}`},
		{"bad UTF-8", parseAtUnit, "{\"port\":\"\xff\"}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree, err := ctx.ParseAt(tc.path, cambium.FormatJSONIETF, mode, []byte(tc.value))
			if tree != nil {
				tree.Close()
				t.Fatal("unexpected tree")
			}
			var ce *cambium.Error
			if !errors.As(err, &ce) || ce.Code != cambium.RuleCodeParse {
				t.Fatalf("want parse error, got %v", err)
			}
			if tc.name == "leaf target" && !strings.Contains(err.Error(), "container or keyed-list") {
				t.Fatalf("missing target-shape diagnostic: %v", err)
			}
			if strings.HasPrefix(tc.name, "different") && !strings.Contains(err.Error(), "key") {
				t.Fatalf("missing key diagnostic: %v", err)
			}
		})
	}
	if err := ctx.LoadModule("base"); err != nil {
		t.Fatalf("failed parse froze context: %v", err)
	}
}

func TestParseAtModeAndLifetime(t *testing.T) {
	ctx := parseAtContext(t)
	for _, tc := range []struct {
		mode   cambium.ParseMode
		format cambium.Format
		value  string
	}{
		{cambium.ParseMode{Strict: true}, cambium.FormatJSONIETF, `{}`},
		{cambium.ParseMode{NoState: true, ParseOnly: true}, cambium.FormatJSONIETF, `{"status":true}`},
		{cambium.ParseMode{Strict: true, Opaque: true}, cambium.FormatJSONIETF, `{}`},
		{cambium.ParseModeDataOnly, cambium.FormatXML, `{}`},
		{cambium.ParseModeDataOnly, cambium.FormatLYB, `{}`},
	} {
		tree, err := ctx.ParseAt(parseAtUnit, tc.format, tc.mode, []byte(tc.value))
		if tree != nil {
			tree.Close()
			t.Fatal("unexpected tree")
		}
		var ce *cambium.Error
		if !errors.As(err, &ce) || ce.Code != cambium.RuleCodeParse {
			t.Fatalf("want parse error, got %v", err)
		}
		if tc.format != cambium.FormatJSONIETF && !strings.Contains(err.Error(), "JSON or JSON_IETF") {
			t.Fatalf("diagnostic omits accepted formats: %v", err)
		}
	}
	tree, err := ctx.ParseAt(parseAtUnit, cambium.FormatJSONIETF, cambium.ParseModeDataOnly, []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	if err := ctx.LoadModule("ext"); !errors.Is(err, cambium.ErrContextFrozen) {
		t.Fatalf("want frozen, got %v", err)
	}
	ctx.Close()
	if !tree.Exists(parseAtUnit) {
		t.Fatal("tree lost its context")
	}
	_, err = ctx.ParseAt(parseAtUnit, cambium.FormatJSONIETF, cambium.ParseModeDataOnly, []byte(`{}`))
	if !errors.Is(err, cambium.ErrContextClosed) {
		t.Fatalf("want closed, got %v", err)
	}
}

func TestParseAtRootFormats(t *testing.T) {
	ctx := parseAtContext(t)
	tree, err := ctx.Parse(cambium.FormatJSONIETF, cambium.ParseModeDataOnly, []byte(parseAtFull))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	for _, f := range []cambium.Format{cambium.FormatJSON, cambium.FormatXML, cambium.FormatLYB} {
		doc, err := tree.Serialize(f, cambium.DefaultSerializeFlags())
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := ctx.ParseAt("/", f, cambium.ParseModeDataOnly, doc)
		if err != nil {
			t.Fatal(err)
		}
		got, err := parsed.Serialize(f, cambium.DefaultSerializeFlags())
		parsed.Close()
		if err != nil || !bytes.Equal(got, doc) {
			t.Fatalf("format %d roundtrip: %v, %v", f, got, err)
		}
	}
}

func TestParseAtUnknownMembers(t *testing.T) {
	ctx := parseAtContext(t)
	for _, opaque := range []bool{false, true} {
		tree, err := ctx.ParseAt("/ext:second", cambium.FormatJSON, cambium.ParseMode{ParseOnly: true, Opaque: opaque}, []byte(`{"value":"ok","unknown":"extra"}`))
		if err != nil {
			t.Fatal(err)
		}
		got, err := tree.Serialize(cambium.FormatJSONIETF, cambium.DefaultSerializeFlags())
		tree.Close()
		if err != nil || !bytes.Contains(got, []byte("ok")) || bytes.Contains(got, []byte("extra")) != opaque {
			t.Fatalf("opaque=%v, got %s, %v", opaque, got, err)
		}
	}
}

func TestParseAtEmptyValue(t *testing.T) {
	ctx := parseAtContext(t)
	for _, value := range [][]byte{nil, {}, []byte(" \n\t")} {
		tree, err := ctx.ParseAt("/ext:second", cambium.FormatJSONIETF, cambium.ParseModeDataOnly, value)
		if tree != nil {
			tree.Close()
			t.Fatal("empty value returned a tree")
		}
		var ce *cambium.Error
		if !errors.As(err, &ce) || ce.Code != cambium.RuleCodeParse || !strings.Contains(err.Error(), "empty subtree value") || errors.Is(err, io.EOF) {
			t.Errorf("ParseAt(%q) = %v, errors.Is(io.EOF) = %t", value, err, errors.Is(err, io.EOF))
		}
	}
}

func TestParseAtValidationPrunesEmptyCase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty-case.yang")
	schema := `module empty-case {
		yang-version 1.1; namespace "urn:empty-case"; prefix e;
		import ietf-yang-schema-mount { prefix sm; }
		deviation "/sm:schema-mounts" { deviate not-supported; }
		choice selection { case optional { container option { leaf name { type string; } } } }
	}`
	if err := os.WriteFile(path, []byte(schema), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, err := cambium.LoadModules([]string{filepath.Dir(path)}, []string{"empty-case"}, cambium.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer ctx.Close()

	// With the built-in state container deviated away, validation removes the
	// only root. Parse permits an empty result for config-only validation.
	for _, tc := range []struct {
		name  string
		parse func(bool) (*cambium.DataTree, error)
	}{
		{"ParseAt", func(noState bool) (*cambium.DataTree, error) {
			return ctx.ParseAt("/empty-case:option", cambium.FormatJSONIETF, cambium.ParseMode{Strict: true, NoState: noState}, []byte(`{}`))
		}},
		{"Parse", func(noState bool) (*cambium.DataTree, error) {
			return ctx.Parse(cambium.FormatJSONIETF, cambium.ParseMode{Strict: true, NoState: noState}, []byte(`{"empty-case:option":{}}`))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree, err := tc.parse(false)
			if tree != nil {
				tree.Close()
				t.Fatal("expected a null tree parse error")
			}
			var ce *cambium.Error
			if !errors.As(err, &ce) || ce.Code != cambium.RuleCodeParse || !strings.Contains(err.Error(), "null tree") {
				t.Fatalf("want null tree parse error, got %v", err)
			}
			tree, err = tc.parse(true)
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Close()
			roots, err := tree.RootNodes()
			if err != nil || !roots.IsEmpty() {
				t.Fatalf("want empty config, got %d roots, %v", roots.Len(), err)
			}
		})
	}
}
