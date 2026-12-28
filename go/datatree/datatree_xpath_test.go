// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"strings"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

func TestXPathParseSupported(t *testing.T) {
	exprs := []string{
		"true()",
		"not(../enabled = 'false')",
		"count(server) <= 1",
		"../type = 'ethernet'",
		"a and b or c",
		"/m:x/m:y",
		"../../z",
		"name != 'root'",
		"port > 0 and port < 65536",
		"foo[bar = 'x']",
		"count(//item) > 0",
		"a | b",
		"1 + 2 * 3",
		"current()",
		"derived-from-or-self(type, 'mod:base')",
		"@attr",
		"child::foo",
		"ancestor::m:*",
		"(//m:l)[2]/m:k",
		"../m:x/text()",
	}
	for _, e := range exprs {
		if _, err := parseXPath(e); err != nil {
			t.Errorf("parseXPath(%q) unexpected error: %v", e, err)
		}
	}
}

func TestXPathParseRejected(t *testing.T) {
	exprs := []string{
		"$var",          // variable reference
		"bogus::foo",    // unknown axis
		"a =",           // dangling operator
		"(unclosed",     // missing ')'
		"'unterminated", // bad literal
		"a ! b",         // stray '!'
		"foo[",          // unclosed predicate
	}
	for _, e := range exprs {
		if _, err := parseXPath(e); err == nil {
			t.Errorf("parseXPath(%q) expected error, got none", e)
		}
	}
}

func TestXPathParseShape(t *testing.T) {
	cases := map[string]string{
		"../x = 'y'":          "(= ../x 'y')",
		"count(/a:b/a:c) > 0": "(> count(/a:b/a:c) 0)",
		"a and b":             "(and a b)",
		"not(z)":              "not(z)",
	}
	for in, want := range cases {
		e, err := parseXPath(in)
		if err != nil {
			t.Fatalf("parseXPath(%q): %v", in, err)
		}
		if got := e.String(); got != want {
			t.Errorf("parseXPath(%q).String() = %q, want %q", in, got, want)
		}
	}
}

func TestXPathEvalUnknownPrefixAndFunction(t *testing.T) {
	b, err := cambium.NewContextBuilder(cambium.ContextFlags{})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.LoadModuleStr(`module m { yang-version 1.1; namespace "urn:m"; prefix m; leaf x { type string; must "true()"; } }`); err != nil {
		t.Fatal(err)
	}
	ctx, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ctx.Close)
	mod, err := ctx.Schema("m")
	if err != nil {
		t.Fatal(err)
	}
	tree, err := Parse(mod, FormatJSONIETF, []byte(`{"m:x":"a"}`))
	if err != nil {
		t.Fatal(err)
	}
	view, err := tree.view(false)
	if err != nil {
		t.Fatal(err)
	}
	leaf := view.root.kids[0]
	ev := &evaluator{dataView: view, prefixes: leaf.schema.Musts()[0].PrefixScope(), unprefixed: mod, current: leaf}
	for expr, want := range map[string]string{
		"@bad:x":           `unknown prefix "bad"`,
		"../bad:* = 'A'":   `unknown prefix "bad"`,
		"unknown-fn() = 1": `unsupported function "unknown-fn"`,
	} {
		if _, err := evalConstraint(ev, expr, ectx{node: leaf, pos: 1, size: 1}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("evalConstraint(%q) err = %v, want substring %q", expr, err, want)
		}
	}
}
