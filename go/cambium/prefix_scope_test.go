// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package cambium_test

import (
	"path/filepath"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

// RFC 7950 section 6.4.1: an expression has the prefixes of the module or submodule in which
// it is written, wherever the node is.
func TestPrefixScope(t *testing.T) {
	root := t.TempDir()
	for name, src := range map[string]string{
		"a": `module a {yang-version 1.1; namespace "urn:a"; prefix a;}`,
		"b": `module b {yang-version 1.1; namespace "urn:b"; prefix b;}`,
		"lib": `module lib {yang-version 1.1; namespace "urn:lib"; prefix l; import b {prefix x;}
 grouping g {leaf grouped {type string; must "'grouping'"; when "'grouping'";}}
}`,
		"main": `module main {yang-version 1.1; namespace "urn:main"; prefix m; import a {prefix x;} import lib {prefix lib;} include part;
 leaf own {type string; must "'main'"; when "'main'";}
 uses lib:g {refine grouped {must "'main'";}}
}`,
		"part": `submodule part {yang-version 1.1; belongs-to main {prefix own;} import b {prefix x;} import a {prefix m;}
 leaf other {type string; must "'part'"; when "'part'";}
 container c;
}`,
		"dev": `module dev {yang-version 1.1; namespace "urn:dev"; prefix d; import main {prefix x;}
 deviation /x:own {deviate add {must "'dev'";}}
 augment /x:c {when "'dev'"; leaf added {type string;}}
}`,
	} {
		writeTestFile(t, filepath.Join(root, name+".yang"), src)
	}
	builder, err := cambium.NewContextBuilder(cambium.ContextFlags{})
	if err != nil {
		t.Fatal(err)
	}
	if err := builder.SearchPath(root); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b", "lib", "main", "dev"} {
		if err := builder.LoadModule(name, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	ctx, err := builder.Build()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ctx.Close)
	module := func(name string) cambium.Module {
		mod, err := ctx.Schema(name)
		if err != nil {
			t.Fatal(err)
		}
		return mod
	}

	// The expression of each constraint is the name of the file or grouping that has it.
	files := map[string]struct {
		module   string
		prefixes map[string]string
		first    map[string]string // the prefix of each module
	}{
		"'main'":     {"main", map[string]string{"": "main", "m": "main", "main": "main", "x": "a", "lib": "lib", "own": "", "a": ""}, map[string]string{"main": "m", "a": "x", "lib": "lib", "b": ""}},
		"'part'":     {"main", map[string]string{"": "main", "own": "main", "main": "main", "x": "b", "m": "a", "lib": ""}, map[string]string{"main": "own", "a": "m", "b": "x", "lib": ""}},
		"'grouping'": {"lib", map[string]string{"": "lib", "l": "lib", "x": "b", "m": ""}, map[string]string{"lib": "l", "b": "x", "main": ""}},
		"'dev'":      {"dev", map[string]string{"": "dev", "d": "dev", "x": "main", "m": ""}, map[string]string{"dev": "d", "main": "x", "a": ""}},
	}
	seen := map[string]cambium.PrefixScope{}
	check := func(expr string, scope cambium.PrefixScope) {
		file, ok := files[expr]
		if !ok {
			t.Fatalf("unexpected expression %s", expr)
		}
		if got := scope.Module().Name(); got != file.module {
			t.Errorf("%s: got module %q, want %q", expr, got, file.module)
		}
		for prefix, want := range file.prefixes {
			mod, ok := scope.ResolvePrefix(prefix)
			if ok != (want != "") || ok && mod.Name() != want {
				t.Errorf("%s: prefix %q is %q %v, want %q", expr, prefix, mod.Name(), ok, want)
			}
		}
		for name, want := range file.first {
			if got, ok := scope.PrefixOf(module(name)); got != want || ok != (want != "") {
				t.Errorf("%s: module %s has prefix %q %v, want %q", expr, name, got, ok, want)
			}
		}
		if first, ok := seen[expr]; ok && first != scope {
			t.Errorf("%s: two scopes of one file differ", expr)
		}
		seen[expr] = scope
	}
	count := 0
	for _, path := range []string{"/m:own", "/m:grouped", "/m:other", "/m:c/d:added"} {
		node := schemaNodeAt(t, module("main"), path)
		for _, must := range node.Musts() {
			check(must.Expression(), must.PrefixScope())
			count++
		}
		for _, when := range node.Whens() {
			check(when.Expression(), when.PrefixScope())
			count++
		}
	}
	if count != 9 || len(seen) != len(files) {
		t.Errorf("got %d constraints of %d files, want 9 of %d", count, len(seen), len(files))
	}
	if seen["'main'"] == seen["'part'"] {
		t.Error("a module and its submodule have one scope")
	}

	var none cambium.PrefixScope
	if _, ok := none.ResolvePrefix(""); ok {
		t.Error("the zero scope has a prefix")
	}
	if _, ok := none.PrefixOf(module("a")); ok {
		t.Error("the zero scope has a prefix for a module")
	}
}
