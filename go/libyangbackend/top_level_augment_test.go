// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend_test

import (
	"fmt"
	"strings"
	"testing"

	b "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

// A choice at the top of a module has no data node, so nodes that other modules
// add to it are top-level nodes themselves. The modules have names that sort
// before and after the one with the choice.
func topAugmentContext(t *testing.T) *b.Context {
	return constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m;
 leaf first {type string;}
 choice ch {default a; case a {leaf d {type string; default D;}} case b {leaf e {type string;}}}
 leaf last {type string; must "not(/m:first = 'no')";}
}`, "z", `module z {yang-version 1.1; namespace "urn:z"; prefix z; import m {prefix up;}
 leaf own {type string;}
 augment "/up:ch" {case other {
  leaf x {type string;} leaf y {type string; default Y;}
  list l {key k; leaf k {type string;} leaf v {type string;}} leaf-list n {type string; ordered-by user;}
  choice in {case one {leaf one {type string;}}}
 }}
 augment "/up:ch/up:a" {leaf w {type string; default W;}}
}`, "k", `module k {yang-version 1.1; namespace "urn:k"; prefix k; import m {prefix up;} import z {prefix z;}
 augment "/up:ch/z:other/z:in" {case two {container two {leaf t {type string; must "/z:x = 'X' and /up:last";}}}}
}`)
}

func TestTopLevelAugment(t *testing.T) {
	const (
		defaults = `{"m:d":"D","z:w":"W"}`
		rest     = `"z:x":"X","z:y":"Y","z:l":[{"k":"1"},{"k":"2","v":"b"}],"z:n":["b","a"],"k:two":{"t":"T"},"m:last":"L"`
		full     = `{"m:first":"F",` + rest + `,"z:own":"O"}`
	)
	ctx := topAugmentContext(t)
	parse := func(t *testing.T, format b.Format, doc string) *b.DataTree {
		t.Helper()
		tree, err := ctx.Parse(format, b.ParseMode{Strict: true}, []byte(doc))
		if err != nil {
			t.Fatalf("%v %+v", err, diagnosticsOf(err))
		}
		t.Cleanup(tree.Close)
		return tree
	}
	check := func(t *testing.T, tree *b.DataTree, want string) {
		t.Helper()
		if got := dataWithDefaults(t, tree, b.FormatJSONIETF); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}

	for _, tc := range []struct {
		name   string
		format b.Format
		doc    string
		want   string
	}{
		{"JSON", b.FormatJSONIETF, full, full},
		{"JSON in another order", b.FormatJSONIETF, `{"z:own":"O","k:two":{"t":"T"},"m:last":"L","z:n":["b","a"],"z:l":[{"k":"2","v":"b"},{"k":"1"}],"z:x":"X","m:first":"F"}`, full},
		{"XML", b.FormatXML, `<two xmlns="urn:k"><t>T</t></two><last xmlns="urn:m">L</last><own xmlns="urn:z">O</own><x xmlns="urn:z">X</x><first xmlns="urn:m">F</first>`,
			`{"m:first":"F","z:x":"X","z:y":"Y","k:two":{"t":"T"},"m:last":"L","z:own":"O"}`},
		{"defaults", b.FormatJSONIETF, "{}", defaults},
		{"defaults between other nodes", b.FormatJSONIETF, `{"m:first":"F","m:last":"L"}`, `{"m:first":"F","m:d":"D","z:w":"W","m:last":"L"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := parse(t, tc.format, tc.doc)
			check(t, tree, tc.want)
			for _, format := range []b.Format{b.FormatXML, b.FormatJSONIETF, b.FormatLYB} {
				check(t, parse(t, format, dataWithDefaults(t, tree, format)), tc.want)
			}
		})
	}

	t.Run("access", func(t *testing.T) {
		tree := parse(t, b.FormatJSONIETF, full)
		for _, path := range []string{"/z:x", "/z:l[k='1']", "/z:n[.='a']", "/k:two/t"} {
			if !tree.Exists(path) {
				t.Errorf("no node at %s", path)
			}
			checkSelect(t, tree, path, []string{path})
		}
		checkSelect(t, tree, "/m:last/preceding-sibling::*[1]", []string{"/k:two"})
		checkSelect(t, tree, "/*[. = 'X']", []string{"/z:x"})
		checkSelect(t, tree, "//z:v", []string{"/z:l[k='2']/v"})
	})

	t.Run("new", func(t *testing.T) {
		tree := parse(t, b.FormatJSONIETF, `{"m:first":"F","m:last":"L","z:own":"O"}`)
		for path, value := range map[string]string{"/z:x": "X", "/k:two/t": "T"} {
			if _, err := tree.NewPath(path, &value, b.NewPathOpts{}); err != nil {
				t.Fatal(err)
			}
		}
		if err := tree.Validate(b.ValidateMode{}); err != nil {
			t.Fatalf("%v %+v", err, diagnosticsOf(err))
		}
		check(t, tree, `{"m:first":"F","z:x":"X","z:y":"Y","k:two":{"t":"T"},"m:last":"L","z:own":"O"}`)
	})

	for doc, message := range map[string]string{
		`{"z:x":"X","m:e":"E"}`:                    `Data for both cases "b" and "other" exist.`,
		`{"z:x":"N","k:two":{"t":"T"}}`:            `Must condition "/z:x = 'X' and /up:last" not satisfied.`,
		`{"z:x":"X","m:last":"L","z:none":"none"}`: `Node "none" not found in the "z" module.`,
	} {
		t.Run("invalid "+doc, func(t *testing.T) {
			tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(doc))
			if err == nil {
				tree.Close()
				t.Fatal("accepted")
			}
			if got := fmt.Sprintf("%v %+v", err, diagnosticsOf(err)); !strings.Contains(got, message) {
				t.Errorf("got %s, want %s", got, message)
			}
		})
	}
}

// A default at the end of its module comes after the given nodes of the module, not after
// those of the module before.
func TestDefaultsAfterNodesOfOtherModule(t *testing.T) {
	const (
		first = `module a {yang-version 1.1; namespace "urn:a"; prefix a; leaf first {type string;} choice ch {mandatory true; leaf old {type string;}}}`
		added = `module n {yang-version 1.1; namespace "urn:n"; prefix n; import a {prefix up;} import z {prefix down;} leaf own {type string;}
 augment "/up:ch" {case branch {leaf x {type string;} leaf d {type string; default A;}}}
 augment "/down:ch" {case branch {leaf y {type string;} leaf-list e {type string; ordered-by user; default 2; default 1;} leaf-list s {type string; default 2; default 1; default 3;}}}}`
		end = ` choice ch {default none; case none {} case own {leaf x {type string;} leaf d {type string; default D;} container e {leaf v {type string; default V;}} leaf-list s {type string; default 2; default 1; default 3;}}}}`
	)
	for _, tc := range []struct {
		name, last, doc, want string
	}{
		{"own choice", end, `{"a:old":"O","z:x":"X"}`, `{"a:old":"O","z:x":"X","z:d":"D","z:e":{"v":"V"},"z:s":["1","2","3"]}`},
		{"several modules", end, `{"a:first":"F","a:old":"O","n:own":"N","z:x":"X"}`, `{"a:first":"F","a:old":"O","n:own":"N","z:x":"X","z:d":"D","z:e":{"v":"V"},"z:s":["1","2","3"]}`},
		{"no nodes of the module", ` leaf d {type string; default D;} leaf-list s {type string; default 2; default 1;}}`, `{"a:old":"O"}`, `{"a:old":"O","z:d":"D","z:s":["1","2"]}`},
		{"no choice", ` leaf x {type string;} leaf d {type string; default D;} leaf-list s {type string; default 2; default 1;}}`, `{"a:old":"O","z:x":"X"}`, `{"a:old":"O","z:x":"X","z:d":"D","z:s":["1","2"]}`},
		{"list", ` list l {key k; leaf k {type string;}} leaf d {type string; default D;}}`, `{"a:old":"O","z:l":[{"k":"2"},{"k":"1"}]}`, `{"a:old":"O","z:l":[{"k":"1"},{"k":"2"}],"z:d":"D"}`},
		{"choices of two modules", ` choice ch {mandatory true; leaf old {type string;}} leaf end {type string;}}`,
			`{"n:y":"Y","n:x":"X"}`, `{"n:x":"X","n:d":"A","n:y":"Y","n:e":["2","1"],"n:s":["1","2","3"]}`},
		{"node after the choice", ` choice ch {mandatory true; leaf old {type string;}} leaf end {type string;}}`,
			`{"z:end":"E","n:y":"Y","n:x":"X"}`, `{"n:x":"X","n:d":"A","n:y":"Y","n:e":["2","1"],"n:s":["1","2","3"],"z:end":"E"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sources := []string{"z", `module z {yang-version 1.1; namespace "urn:z"; prefix z;` + tc.last, "a", first}
			if strings.Contains(tc.doc, "n:") {
				sources = append(sources, "n", added)
			}
			ctx := constraintContext(t, sources...)
			check := func(tree *b.DataTree, err error) *b.DataTree {
				t.Helper()
				if err != nil {
					t.Fatalf("%v %+v", err, diagnosticsOf(err))
				}
				t.Cleanup(tree.Close)
				if got := dataWithDefaults(t, tree, b.FormatJSONIETF); got != tc.want {
					t.Errorf("got %s, want %s", got, tc.want)
				}
				return tree
			}
			tree := check(ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(tc.doc)))
			check(tree, tree.Validate(b.ValidateMode{}))
			for _, format := range []b.Format{b.FormatXML, b.FormatJSONIETF, b.FormatLYB} {
				out, err := tree.Serialize(format, b.SerializeFlags{Siblings: true, WithDefaults: b.WithDefaultsAll})
				if err != nil {
					t.Fatal(err)
				}
				check(ctx.Parse(format, b.ParseMode{Strict: true}, out))
			}
			parsed, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, ParseOnly: true}, []byte(tc.doc))
			if err != nil {
				t.Fatal(err)
			}
			// Present skips a module without data
			check(parsed, parsed.Validate(b.ValidateMode{Present: strings.Contains(tc.doc, "z:") || strings.Contains(tc.doc, "n:")}))
		})
	}
}
