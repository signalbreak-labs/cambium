// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package gnmi_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/signalbreak-labs/cambium/go/gnmi"
	backend "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

func TestJSONIETFAtomicUpdateCarriesUserOrderedListAsOneValue(t *testing.T) {
	_, tree := loadGNMIOrderedAtomic(t)

	update, err := gnmi.JSONIETFAtomicUpdate(tree, "/gnmi-ordered-atomic:top/rule", backend.DefaultSerializeFlags())
	if err != nil {
		t.Fatalf("JSONIETFAtomicUpdate: %v", err)
	}
	if update.Path != "/gnmi-ordered-atomic:top/rule" {
		t.Fatalf("Path = %q", update.Path)
	}
	if update.Encoding != gnmi.EncodingJSONIETF {
		t.Fatalf("Encoding = %q, want %q", update.Encoding, gnmi.EncodingJSONIETF)
	}

	var rules []struct {
		Name   string `json:"name"`
		Action string `json:"action"`
	}
	if err := json.Unmarshal(update.Value, &rules); err != nil {
		t.Fatalf("atomic value is not one JSON array: %v\n%s", err, update.Value)
	}
	got := make([]string, len(rules))
	for i, rule := range rules {
		got[i] = rule.Name + ":" + rule.Action
	}
	want := []string{"c:drop", "a:accept", "b:reject"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ordered-by user value = %v, want %v", got, want)
		}
	}
}

func TestJSONIETFAtomicUpdateRejectsPredicatedPath(t *testing.T) {
	_, tree := loadGNMIOrderedAtomic(t)

	update, err := gnmi.JSONIETFAtomicUpdate(tree, "/gnmi-ordered-atomic:top/rule[name='a']", backend.DefaultSerializeFlags())
	if err == nil {
		t.Fatalf("JSONIETFAtomicUpdate predicated path returned value %s, want error", update.Value)
	}
	var backendErr *backend.Error
	if !errors.As(err, &backendErr) || backendErr.RuleCode() != backend.RuleCodeDataPath {
		t.Fatalf("predicated path error = %v, want RuleCodeDataPath", err)
	}
	if !strings.Contains(err.Error(), "predicates are not supported; pass the list path for an atomic I6 update") {
		t.Fatalf("predicated path error = %v, want unsupported predicate guidance", err)
	}
}

func TestJSONIETFAtomicUpdateOfRequest(t *testing.T) {
	dir := t.TempDir()
	module := `module a {yang-version 1.1; namespace "urn:a"; prefix a;
 rpc r {
  input {container box {leaf-list tag {type string; ordered-by user;}}}
  output {container box {leaf-list tag {type string; ordered-by user;} leaf d {type string; default d;}}}
 }
}`
	if err := os.WriteFile(filepath.Join(dir, "a.yang"), []byte(module), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, err := backend.LoadModules([]string{dir}, []string{"a"}, backend.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer ctx.Close()
	tree, err := ctx.ParseOp(backend.FormatJSONIETF, backend.OpTypeRPC, []byte(`{"a:r":{"box":{"tag":["b","a"]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	if err := tree.AddDefaults(backend.ImplicitOpts{Output: true}); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{"/a:r/box": `{"tag":["b","a"]}`, "/a:r/box/tag": `["b","a"]`} {
		update, err := gnmi.JSONIETFAtomicUpdate(tree, path, backend.SerializeFlags{Siblings: true, Shrink: true})
		if err != nil || string(update.Value) != want {
			t.Errorf("%s: got %s, %v, want %s", path, update.Value, err, want)
		}
	}
}

func TestJSONIETFAtomicUpdateTellsModulesApart(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"m": `module m {yang-version 1.1; namespace "urn:m"; prefix m;
 container c {leaf-list tag {type string; ordered-by user;} leaf only {type string;} container sub {leaf v {type string;}} anydata any;}
}`,
		"n": `module n {yang-version 1.1; namespace "urn:n"; prefix n; import m {prefix m;}
 augment "/m:c" {leaf-list tag {type string; ordered-by user;} container box {leaf v {type string;}}}
 augment "/m:c/m:sub" {leaf v {type string;}}
}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name+".yang"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, err := backend.LoadModules([]string{dir}, []string{"m", "n"}, backend.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer ctx.Close()
	tree, err := ctx.Parse(backend.FormatJSONIETF, backend.ParseMode{Strict: true}, []byte(
		`{"m:c":{"tag":["of m"],"n:tag":["of n"],"only":"m","n:box":{"v":"box"},"sub":{"v":"m","n:v":"n"},"any":{"m:c":{"only":"in any"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	for path, want := range map[string]string{
		"/m:c/tag":            `["of m"]`,
		"/m:c/m:tag":          `["of m"]`,
		"/m:c/n:tag":          `["of n"]`,
		"/m:c/only":           `"m"`,
		"/m:c/m:only":         `"m"`,
		"/m:c/n:only":         "",
		"/m:c/box":            "",
		"/m:c/n:box/v":        `"box"`,
		"/m:c/n:box/n:v":      `"box"`,
		"/m:c/n:box/m:v":      "",
		"/m:c/sub/v":          `"m"`,
		"/m:c/m:sub/n:v":      `"n"`,
		"/c/n:tag":            `["of n"]`,
		"/c/m:tag":            `["of m"]`,
		"/m:c/any/m:c/m:only": `"in any"`,
	} {
		update, err := gnmi.JSONIETFAtomicUpdate(tree, path, backend.DefaultSerializeFlags())
		var backendErr *backend.Error
		if want == "" {
			if !errors.As(err, &backendErr) || backendErr.RuleCode() != backend.RuleCodeDataPath {
				t.Errorf("%s: got %s, %v, want no value", path, update.Value, err)
			}
			continue
		}
		var compact bytes.Buffer
		if err != nil || json.Compact(&compact, update.Value) != nil || compact.String() != want {
			t.Errorf("%s: got %s, %v, want %s", path, update.Value, err, want)
		}
	}
}

func loadGNMIOrderedAtomic(t *testing.T) (*backend.Context, *backend.DataTree) {
	t.Helper()
	conf := findConformance(t)
	moduleDir := filepath.Join(conf, "fixtures", "gnmi-ordered-atomic", "module")
	inputPath := filepath.Join(conf, "fixtures", "gnmi-ordered-atomic", "input.xml")

	ctx, err := backend.NewContext()
	if err != nil {
		t.Fatalf("NewContext: %v", err)
	}
	t.Cleanup(ctx.Close)
	if err := ctx.SetSearchPath(moduleDir); err != nil {
		t.Fatalf("SetSearchPath: %v", err)
	}
	if err := ctx.LoadModule("gnmi-ordered-atomic"); err != nil {
		t.Fatalf("LoadModule: %v", err)
	}
	input, err := os.ReadFile(inputPath)
	if err != nil {
		t.Fatalf("read input: %v", err)
	}
	tree, err := ctx.Parse(backend.FormatXML, backend.ParseModeDataOnly, input)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	t.Cleanup(tree.Close)
	return ctx, tree
}

func TestJSONIETFAtomicUpdateInAnyXMLPrefersQualifiedMember(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"b": `module b {
 yang-version 1.1;
 namespace "urn:b";
 prefix b;
 anyxml sub;
 leaf n { type uint8; }
}`,
		"a": `module a {
 yang-version 1.1;
 namespace "urn:a";
 prefix a;
 import b { prefix b; }
 anyxml x;
 leaf n { type uint8; }
 leaf-list u { type uint8; ordered-by user; }
}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name+".yang"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, err := backend.LoadModules([]string{dir}, []string{"b", "a"}, backend.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer ctx.Close()

	flags := backend.SerializeFlags{Shrink: true, Siblings: true}
	for _, tc := range []struct {
		name, doc, path, want string
	}{
		{"leaf", `{"a:x":{"n":"keep","a:n":2}}`, "/a:x/a:n", "2"},
		{"leaflist", `{"a:x":{"u":["x"],"a:u":[2,1]}}`, "/a:x/a:u", "[2,1]"},
		{"nested_anyxml", `{"a:x":{"b:sub":{"n":"keep","b:n":2}}}`, "/a:x/b:sub/b:n", "2"},
		{"unqualified_only", `{"a:x":{"n":"keep"}}`, "/a:x/a:n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree, err := ctx.Parse(backend.FormatJSONIETF, backend.ParseMode{Strict: true, ParseOnly: true}, []byte(tc.doc))
			if err != nil {
				t.Fatalf("Parse = %v", err)
			}
			defer tree.Close()

			update, err := gnmi.JSONIETFAtomicUpdate(tree, tc.path, flags)
			if tc.want == "" {
				var backendErr *backend.Error
				if !errors.As(err, &backendErr) || backendErr.RuleCode() != backend.RuleCodeDataPath {
					t.Fatalf("got %s, %v; want RuleCodeDataPath", update.Value, err)
				}
				return
			}
			if err != nil || string(update.Value) != tc.want {
				t.Fatalf("got %s, %v; want %s", update.Value, err, tc.want)
			}
		})
	}
}

func TestJSONIETFAtomicUpdateNestedAnyXMLMembersAndQuietListUpdate(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"b": `module b {
 yang-version 1.1;
 namespace "urn:b";
 prefix b;
 leaf n { type uint8; }
 list item { key k; leaf k { type int64; } leaf v { type string; } }
 container box {
  presence yes;
  leaf req { type uint8; mandatory true; }
  leaf-list ns { type uint8; }
 }
 anydata data;
}`,
		"a": `module a {
 yang-version 1.1;
 namespace "urn:a";
 prefix a;
 import b { prefix b; }
 anyxml x;
 container c {
  presence on;
  leaf n { type uint8; }
  leaf-list u { type uint8; ordered-by user; }
  list row { key k; ordered-by user; leaf k { type uint8; } }
  anyxml inner;
 }
}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name+".yang"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, err := backend.LoadModules([]string{dir}, []string{"b", "a"}, backend.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer ctx.Close()

	flags := backend.SerializeFlags{Shrink: true, Siblings: true}
	for _, tc := range []struct {
		name, doc, path, want string
	}{
		{"box_req_qualified", `{"a:x":{"b:box":{"req":1,"b:req":2}}}`, "/a:x/b:box/b:req", "1"},
		{"box_req_bare", `{"a:x":{"b:box":{"b:req":"old","req":1}}}`, "/a:x/b:box/req", "1"},
		{"box_ns_qualified", `{"a:x":{"b:box":{"req":1,"ns":[2,1],"b:ns":["x"]}}}`, "/a:x/b:box/b:ns", "[2,1]"},
		{"c_n_qualified", `{"a:x":{"a:c":{"a:n":"literal","n":1}}}`, "/a:x/a:c/a:n", "1"},
		{"c_inner_qualified_sibling", `{"a:x":{"a:c":{"inner":{"n":"x"},"a:inner":{"b:n":2}}}}`, "/a:x/a:c/inner/b:n", ""},
		{"c_inner_anyxml", `{"a:x":{"a:c":{"inner":{"n":"x","b:n":1}}}}`, "/a:x/a:c/inner/b:n", "1"},
		{"anydata_in_anyxml_qualified", `{"a:x":{"b:data":{"b:n":1,"n":"literal"}}}`, "/a:x/b:data/b:n", "1"},
		{"anydata_in_anyxml_bare_only", `{"a:x":{"b:data":{"n":"literal"}}}`, "/a:x/b:data/b:n", ""},
		{"opaque_object_in_anyxml", `{"a:x":{"b:item":{"k":1}}}`, "/a:x/b:item/k", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree, err := ctx.Parse(backend.FormatJSONIETF, backend.ParseMode{Strict: true, ParseOnly: true}, []byte(tc.doc))
			if err != nil {
				t.Fatalf("Parse = %v", err)
			}
			defer tree.Close()

			update, err := gnmi.JSONIETFAtomicUpdate(tree, tc.path, flags)
			if tc.want == "" {
				var backendErr *backend.Error
				if !errors.As(err, &backendErr) || backendErr.RuleCode() != backend.RuleCodeDataPath {
					t.Fatalf("got %s, %v; want RuleCodeDataPath", update.Value, err)
				}
				return
			}
			if err != nil || string(update.Value) != tc.want {
				t.Fatalf("got %s, %v; want %s", update.Value, err, tc.want)
			}
		})
	}

	t.Run("quiet_list_and_leaflist", func(t *testing.T) {
		const childEnv = "CAMBIUM_TEST_GNMI_QUIET"
		if os.Getenv(childEnv) == "" {
			cmd := exec.Command(os.Args[0], "-test.run=^TestJSONIETFAtomicUpdateNestedAnyXMLMembersAndQuietListUpdate/quiet_list_and_leaflist$")
			cmd.Env = append(os.Environ(), childEnv+"=1")
			out, err := cmd.CombinedOutput()
			if err != nil || strings.Contains(string(out), "libyang[") {
				t.Fatalf("quiet subprocess failed: err=%v\n%s", err, out)
			}
			return
		}
		tree, err := ctx.Parse(backend.FormatJSONIETF, backend.ParseMode{Strict: true, ParseOnly: true},
			[]byte(`{"a:c":{"row":[{"k":2},{"k":1}],"u":[2,1]}}`))
		if err != nil {
			t.Fatal(err)
		}
		defer tree.Close()
		for _, tc := range []struct{ path, want string }{
			{"/a:c/row", `[{"k":2},{"k":1}]`},
			{"/a:c/u", `[2,1]`},
		} {
			u, err := gnmi.JSONIETFAtomicUpdate(tree, tc.path, flags)
			if err != nil || string(u.Value) != tc.want {
				t.Fatalf("%s: got %s, %v; want %s", tc.path, u.Value, err, tc.want)
			}
		}
	})
}

func TestJSONIETFAtomicUpdateUnqualifiedRootIgnoresMetadata(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"b": `module b {
 yang-version 1.1;
 namespace "urn:b";
 prefix b;
 leaf n { type uint8; }
}`,
		"a": `module a {
 yang-version 1.1;
 namespace "urn:a";
 prefix a;
 import ietf-yang-metadata { prefix md; }
 md:annotation note { type string; }
 anyxml x;
 leaf n { type uint8; }
 leaf-list u { type uint8; ordered-by user; }
}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name+".yang"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, err := backend.LoadModules([]string{dir}, []string{"b", "a"}, backend.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer ctx.Close()

	flags := backend.SerializeFlags{Shrink: true, Siblings: true}
	for _, tc := range []struct {
		name, doc, path, want string
	}{
		{"leaflist_unqualified_root", `{"a:u":[2,1],"@a:u":[{"a:note":"M"},null]}`, "/u", "[2,1]"},
		{"leaf_unqualified_root", `{"a:n":1,"@a:n":{"a:note":"M"}}`, "/n", "1"},
		{"anyxml_unqualified_root", `{"a:x":{"a:n":1},"@a:x":{"a:note":"M"}}`, "/x/a:n", "1"},
		{"direct_qualified_meta_path", `{"a:n":1,"@a:n":{"a:note":"M"}}`, "/@a:n", ""},
		{"direct_bare_meta_path", `{"a:n":1,"@a:n":{"a:note":"M"}}`, "/@n", ""},
		{"nested_meta_path", `{"a:x":{"a:n":1,"@a:n":{"a:note":"M"}}}`, "/a:x/@a:n", ""},
		{"ambiguous_multi_module_root", `{"a:n":1,"b:n":2,"@a:n":{"a:note":"M"}}`, "/n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree, err := ctx.Parse(backend.FormatJSONIETF, backend.ParseMode{Strict: true, ParseOnly: true}, []byte(tc.doc))
			if err != nil {
				t.Fatalf("Parse = %v", err)
			}
			defer tree.Close()

			update, err := gnmi.JSONIETFAtomicUpdate(tree, tc.path, flags)
			if tc.want == "" {
				var backendErr *backend.Error
				if !errors.As(err, &backendErr) || backendErr.RuleCode() != backend.RuleCodeDataPath {
					t.Fatalf("got %s, %v; want RuleCodeDataPath", update.Value, err)
				}
				return
			}
			if err != nil || string(update.Value) != tc.want {
				t.Fatalf("got %s, %v; want %s", update.Value, err, tc.want)
			}
		})
	}
}

func findConformance(t *testing.T) string {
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
			t.Fatal("could not locate conformance/manifest.toml")
		}
		dir = parent
	}
}
