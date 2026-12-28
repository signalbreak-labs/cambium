// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package conformance

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	core "github.com/signalbreak-labs/cambium/go/cambium"
	"github.com/signalbreak-labs/cambium/go/datatree"
)

func loadOpaqueCaseModules(t *testing.T, moduleDir string) []core.Module {
	t.Helper()
	ctx, err := core.NewContext()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ctx.Close)
	if err := ctx.SetSearchPath(moduleDir); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(moduleDir)
	if err != nil {
		t.Fatal(err)
	}
	var stems []string
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".yang" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(moduleDir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(strings.TrimSpace(string(data)), "submodule ") {
			continue
		}
		stem := strings.TrimSuffix(e.Name(), ".yang")
		if at := strings.IndexByte(stem, '@'); at >= 0 {
			stem = stem[:at]
		}
		stems = append(stems, stem)
	}
	sort.Strings(stems)
	for _, stem := range stems {
		if err := ctx.LoadModule(stem); err != nil {
			t.Fatalf("LoadModule(%q): %v", stem, err)
		}
	}
	for _, stem := range stems {
		if _, err := ctx.Schema(stem); err != nil {
			t.Fatalf("Schema(%q): %v", stem, err)
		}
	}
	return ctx.Modules()
}

func compactOpaqueXML(b []byte) []byte {
	b = bytes.TrimRight(b, " \t\r\n\v\f")
	dec := xml.NewDecoder(bytes.NewReader(b))
	var out bytes.Buffer
	enc := xml.NewEncoder(&out)
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return b
		}
		if chars, ok := tok.(xml.CharData); ok && strings.TrimSpace(string(chars)) == "" {
			continue
		}
		if err := enc.EncodeToken(tok); err != nil {
			return b
		}
	}
	if err := enc.Flush(); err != nil {
		return b
	}
	return out.Bytes()
}

func compactOpaqueJSON(t *testing.T, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := json.Compact(&buf, bytes.TrimRight(b, " \t\r\n\v\f")); err != nil {
		t.Fatalf("json.Compact(%s): %v", b, err)
	}
	return buf.Bytes()
}

func findConfDir(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "conformance", "manifest.toml")); err == nil {
			return filepath.Join(dir, "conformance")
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate conformance/manifest.toml above %s", dir)
		}
		dir = parent
	}
}

func TestDataTreeOpaqueConformanceCases(t *testing.T) {
	confDir := findConfDir(t)

	for _, tc := range []struct {
		name     string
		wantJSON bool
	}{
		{name: "anydata-untyped-container", wantJSON: true},
		{name: "anyxml-opaque-passthrough", wantJSON: true},
		{name: "anyxml-attributes-namespaced", wantJSON: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mods := loadOpaqueCaseModules(t, filepath.Join(confDir, "fixtures", tc.name, "module"))
			input, err := os.ReadFile(filepath.Join(confDir, "fixtures", tc.name, "input.xml"))
			if err != nil {
				t.Fatal(err)
			}
			tree, err := datatree.ParseModules(mods, datatree.FormatXML, input)
			if err != nil {
				t.Fatalf("ParseModules: %v", err)
			}
			if err := tree.Validate(); err != nil {
				t.Fatalf("Validate: %v", err)
			}
			gotXML, err := tree.Serialize(datatree.FormatXML)
			if err != nil {
				t.Fatalf("Serialize(XML): %v", err)
			}
			wantXML, err := os.ReadFile(filepath.Join(confDir, "golden", tc.name, "output.xml"))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(compactOpaqueXML(gotXML), compactOpaqueXML(wantXML)) {
				t.Fatalf("XML mismatch:\n got: %s\nwant: %s", gotXML, wantXML)
			}
			if tc.wantJSON {
				gotJSON, err := tree.Serialize(datatree.FormatJSONIETF)
				if err != nil {
					t.Fatalf("Serialize(JSON_IETF): %v", err)
				}
				wantJSON, err := os.ReadFile(filepath.Join(confDir, "golden", tc.name, "output.json_ietf"))
				if err != nil {
					t.Fatal(err)
				}
				if got, want := compactOpaqueJSON(t, gotJSON), compactOpaqueJSON(t, wantJSON); !bytes.Equal(got, want) {
					t.Fatalf("JSON_IETF mismatch:\n got: %s\nwant: %s", got, want)
				}
			}
		})
	}

	// json-ietf-anydata-anyxml-representation stays datatree=false until Phase 6
	// because frozen libyang 5.4.9 emits syntax-invalid JSON (`2, ,{`) in
	// golden/json-ietf-anydata-anyxml-representation/output.json*. Verify the
	// XML golden byte-for-byte and assert valid RFC 7951 JSON_IETF output here.
	t.Run("json-ietf-anydata-anyxml-representation", func(t *testing.T) {
		const name = "json-ietf-anydata-anyxml-representation"
		mods := loadOpaqueCaseModules(t, filepath.Join(confDir, "fixtures", name, "module"))
		input, err := os.ReadFile(filepath.Join(confDir, "fixtures", name, "input.xml"))
		if err != nil {
			t.Fatal(err)
		}
		tree, err := datatree.ParseModules(mods, datatree.FormatXML, input)
		if err != nil {
			t.Fatalf("ParseModules: %v", err)
		}
		if err := tree.Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		gotXML, err := tree.Serialize(datatree.FormatXML)
		if err != nil {
			t.Fatalf("Serialize(XML): %v", err)
		}
		wantXML, err := os.ReadFile(filepath.Join(confDir, "golden", name, "output.xml"))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(compactOpaqueXML(gotXML), compactOpaqueXML(wantXML)) {
			t.Fatalf("XML mismatch:\n got: %s\nwant: %s", gotXML, wantXML)
		}
		gotJSON, err := tree.Serialize(datatree.FormatJSONIETF)
		if err != nil {
			t.Fatalf("Serialize(JSON_IETF): %v", err)
		}
		if !json.Valid(gotJSON) {
			t.Fatalf("Serialize(JSON_IETF) produced invalid JSON: %s", gotJSON)
		}
		const wantJSON = `{"json-ietf-anydata-anyxml-representation:top":{"config":{"metadata":{"custom":[1,2,{"nested":true}]}},"payload":{"data":{"foo":{"bar":"test"}}}}}`
		if string(compactOpaqueJSON(t, gotJSON)) != wantJSON {
			t.Fatalf("JSON_IETF mismatch:\n got: %s\nwant: %s", gotJSON, wantJSON)
		}
	})
}
