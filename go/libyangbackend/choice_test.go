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

// The default case is in use as soon as validation removes the last given node of
// another one, also if that case has defaults or the node is in a container.
func TestDefaultCaseAfterRemovedNode(t *testing.T) {
	const nodes = `leaf mode {type string;}
 choice ch {
  default a;
  case a {leaf x {type string; default x;} container p {leaf y {type string; default y; when "../../mode = 'off'";} leaf z {type string; default z; when "../../mode = 'on'";}}}
  case b {leaf other {type string; when "../mode = 'on'";} leaf more {type string; default m;}}
  case c {container q {leaf other {type string; when "../../mode = 'on'";} leaf more {type string; default m;}}}
  case h {leaf other2 {type string; when "../mode = 'on'";} choice in2 {default k; case k {leaf k {type string; default k;}}}}
  case d {choice in {default e; case e {leaf e {type string; default e;}} case f {leaf f {type string; when "../mode = 'on'";} leaf g {type string; default g;}}}}
 }`
	const off = "<mode>off</mode><x>x</x><p><y>y</y></p>"
	for _, tc := range []struct{ name, nodes, data, on, want string }{
		{"leaf", "", "<other>b</other>", "<other>b</other><more>m</more>", off},
		{"constraint", `must "other or x";`, "<other>b</other>", "<other>b</other><more>m</more>", off},
		{"container", "", "<q><other>b</other></q>", "<q><other>b</other><more>m</more></q>", off},
		{"nested choice", "", "<f>f</f>", "<f>f</f><g>g</g>", off},
		{"default of a nested choice", "", "<other2>b</other2>", "<other2>b</other2><k>k</k>", off},
		{"another given node", "", "<other>b</other><more>b</more>", "<other>b</other><more>b</more>", "<mode>off</mode><more>b</more>"},
		{"kept because of the default case", `leaf w {type string; when "../mode = 'on' or ../x";} leaf v {type string; when "../w";}`, "<other>b</other><w>w</w><v>v</v>",
			"<other>b</other><more>m</more><w>w</w><v>v</v>", off + "<w>w</w><v>v</v>"},
		{"condition on the default case", `leaf w {type string; when "not(../x)";}`, "<other>b</other><w>w</w>", "<other>b</other><more>m</more><w>w</w>", off},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := unionContext(t, nodes+tc.nodes)
			tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(`<c xmlns="urn:m"><mode>on</mode>`+tc.data+`</c>`))
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Close()
			if got, want := dataWithDefaults(t, tree, b.FormatXML), `<c xmlns="urn:m"><mode>on</mode>`+tc.on+`</c>`; got != want {
				t.Errorf("got %s, want %s", got, want)
			}
			if _, err := tree.SetValue("/m:c/mode", "off"); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := tree.Validate(b.ValidateMode{}); err != nil {
					t.Fatalf("%v %+v", err, diagnosticsOf(err))
				}
				if got, want := dataWithDefaults(t, tree, b.FormatXML), `<c xmlns="urn:m">`+tc.want+`</c>`; got != want {
					t.Errorf("got %s, want %s", got, want)
				}
			}
		})
	}
}

// A case has its defaults also if its only given node is in a choice inside it.
func TestDefaultsAroundNestedChoice(t *testing.T) {
	ctx := unionContext(t, `choice ch {case a {choice in {default b; case b {leaf b {type string;}} case c {leaf c {type string;}}} leaf x {type string; default x;}}}`)
	checkValidation(t, ctx, b.FormatXML, "<b>b</b>", "<b>b</b><x>x</x>")
	checkValidation(t, ctx, b.FormatXML, "<c>c</c>", "<c>c</c><x>x</x>")
}

// A new node whose condition becomes false because the default case is added is an
// error. Only a node that was valid before can be removed.
func TestNewNodeWithoutDefaultCase(t *testing.T) {
	ctx := unionContext(t, `leaf mode {type string;}
 choice ch {default a; case a {leaf x {type string; default x;}} case b {leaf other {type string; when "../mode = 'on'";}}}
 leaf w {type string; when "not(../x)";}`)
	tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(`<c xmlns="urn:m"><mode>on</mode><other>b</other></c>`))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	value := "w"
	if _, err := tree.NewPath("/m:c/w", &value, b.NewPathOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := tree.SetValue("/m:c/mode", "off"); err != nil {
		t.Fatal(err)
	}
	if err := tree.Validate(b.ValidateMode{}); err == nil || !strings.Contains(fmt.Sprintf("%v %+v", err, diagnosticsOf(err)), "not satisfied") {
		t.Errorf("got %v as %s", err, dataWithDefaults(t, tree, b.FormatXML))
	}
}

// The condition of state data in a choice or "uses" sees state data, although it is
// evaluated for the container around it, which is configuration.
func TestConditionOfStateChoice(t *testing.T) {
	ctx := unionContext(t, `leaf mode {type string; config false;}
 choice ch {config false; when "mode = 'on'"; default a; case a {leaf x {type string; default x;}}}
 choice config {when "not(mode)"; default a; case a {leaf y {type string; default y;}}}
 grouping g {leaf z {type string; default z;}}
 uses g {when "mode = 'on'"; refine z {config false;}}`)
	checkValidation(t, ctx, b.FormatXML, "<mode>on</mode>", "<mode>on</mode><x>x</x><y>y</y><z>z</z>")
	checkValidation(t, ctx, b.FormatXML, "<mode>off</mode>", "<mode>off</mode><y>y</y>")
}

// A given node can depend on the default case of another choice. This one is known only
// after validation has removed nodes, so nothing is removed before that is final.
func TestDefaultCasesDependOnEachOther(t *testing.T) {
	const first = `leaf mode {type string;}
 choice one {default a; case a {leaf x {type string; default x;}} case b {leaf other {type string; when "../mode = 'on'";}}}`
	for _, tc := range []struct{ name, nodes, on, off string }{
		{"default", first + `
 choice two {default c; case c {leaf y {type string; default y;}} case d {leaf keep {type string; when "../mode = 'on' or ../x";}}}`,
			"<other>o</other><keep>k</keep>", "<x>x</x><keep>k</keep>"},
		{"container", first + `
 choice two {default c; case c {leaf y {type string; default y;}} case d {container p {leaf keep {type string; when "../../mode = 'on' or ../../x";} leaf z {type string; default z;}}}}`,
			"<other>o</other><p><keep>k</keep></p>", "<x>x</x><p><keep>k</keep><z>z</z></p>"},
		{"no default", first + `
 choice two {default c; case c {leaf y {type string; default y;}} case d {leaf keep {type string; when "../mode = 'on' or not(../x)";}}}`,
			"<other>o</other><keep>k</keep>", "<x>x</x><y>y</y>"},
		{"default in an ended container", first + `
 choice two {default c; case c {leaf y {type string; default y;}} case d {container p {leaf keep {type string; when "../../mode = 'on'";} leaf z {type string; default z;}}}}
 leaf w {type string; default w; when "../mode = 'on' or ../p/z";}`,
			"<other>o</other><p><keep>k</keep></p>", "<x>x</x><y>y</y>"},
		{"given node in the container", first + `
 choice two {default c; case c {leaf y {type string; default y;}} case d {container p {leaf keep {type string; when "../../mode = 'on'";} leaf z {type string; default z;}}}}`,
			"<other>o</other><p><keep>k</keep><z>k</z></p>", "<x>x</x><p><z>k</z></p>"},
		{"container with its own condition", first + `
 choice two {default c; case c {leaf y {type string; default y;}} case d {container p {when "../mode"; leaf keep {type string; when "../../mode = 'on'";} leaf z {type string; default z;}}}}`,
			"<other>o</other><p><keep>k</keep></p>", "<x>x</x><y>y</y>"},
		{"two cases with one node", first + `
 choice two {default c; case c {leaf y {type string; default y;}} case d {container p {choice in {default e; case e {leaf z {type string; default z;}} case f {leaf keep {type string; when "../../mode = 'on'";}}}}}}
 leaf w {type string; when "../mode = 'on' or ../y";}`,
			"<other>o</other><p><keep>k</keep></p><w>w</w>", "<x>x</x><y>y</y><w>w</w>"},
		{"circle", `leaf mode {type string;}
 choice one {default a; case a {leaf x {type string; default x;}} case b {leaf other {type string; when "../mode = 'on' or ../y";}}}
 choice two {default c; case c {leaf y {type string; default y;}} case d {leaf keep {type string; when "../mode = 'on' or ../x";}}}`,
			"<other>o</other><keep>k</keep>", "<x>x</x><y>y</y>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := unionContext(t, tc.nodes)
			for name, validate := range map[string]func(*b.DataTree) error{
				"all":     func(tree *b.DataTree) error { return tree.Validate(b.ValidateMode{}) },
				"present": func(tree *b.DataTree) error { return tree.Validate(b.ValidateMode{Present: true}) },
				"errors":  func(tree *b.DataTree) error { return tree.Validate(b.ValidateMode{MultiError: true}) },
				"module":  func(tree *b.DataTree) error { return tree.ValidateModule("m", b.ValidateMode{}) },
			} {
				tree, err := ctx.Parse(b.FormatXML, b.ParseMode{Strict: true}, []byte(`<c xmlns="urn:m"><mode>on</mode>`+tc.on+`</c>`))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(tree.Close)
				if _, err := tree.SetValue("/m:c/mode", "off"); err != nil {
					t.Fatal(err)
				}
				for range 2 {
					if err := validate(tree); err != nil {
						t.Fatalf("%s: %v %+v", name, err, diagnosticsOf(err))
					}
					if got, want := dataWithDefaults(t, tree, b.FormatXML), `<c xmlns="urn:m"><mode>off</mode>`+tc.off+`</c>`; got != want {
						t.Errorf("%s: got %s, want %s", name, got, want)
					}
				}
			}
		})
	}
}

// Validation of the modules that have data also covers a module whose last node it
// removes, so another module can depend on the default case of this one.
func TestDefaultCaseOfModuleWithoutData(t *testing.T) {
	ctx := constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m; leaf mode {type string;}}`,
		"n", `module n {yang-version 1.1; namespace "urn:n"; prefix n; import m {prefix m;}
 choice ch {default a; case a {leaf x {type string; default x;}} case b {leaf other {type string; when "/m:mode = 'on'";}}}}`,
		"o", `module o {yang-version 1.1; namespace "urn:o"; prefix o; import m {prefix m;} import n {prefix n;}
 leaf keep {type string; when "/m:mode = 'on' or /n:x";}}`)
	for _, mode := range []b.ValidateMode{{}, {Present: true}, {Present: true, MultiError: true}} {
		tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(`{"m:mode":"on","n:other":"o","o:keep":"k"}`))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tree.Close)
		if _, err := tree.SetValue("/m:mode", "off"); err != nil {
			t.Fatal(err)
		}
		if err := tree.Validate(mode); err != nil {
			t.Fatalf("%+v: %v %+v", mode, err, diagnosticsOf(err))
		}
		for _, node := range []string{`"n:x":"x"`, `"o:keep":"k"`} {
			if got := dataWithDefaults(t, tree, b.FormatJSONIETF); !strings.Contains(got, node) {
				t.Errorf("%+v: got %s without %s", mode, got, node)
			}
		}
	}
}

// A node that is given selects its case, also if it has the default value.
func TestGivenDefaultSelectsCase(t *testing.T) {
	const other = `case old {leaf backup {type string; default OLD;} container settings {leaf v {type string; default V;}}}`
	for rule, module := range map[string]string{
		"default":   `choice ch {default old; ` + other + ` case alt {leaf x {type string; default X;} container box {leaf y {type string; default Y;}} leaf-list n {type string; default one;}}}`,
		"mandatory": `choice ch {mandatory true; ` + other + ` case alt {leaf x {type string; default X;} container box {leaf y {type string; default Y;}} leaf-list n {type string; default one;}}}`,
	} {
		ctx := constraintContext(t, "m", `module m {yang-version 1.1; namespace "urn:m"; prefix m; `+module+` container c {`+module+`}}`)
		const all = `"x":"X","box":{"y":"Y"},"n":["one"]`
		for _, given := range []string{`"x":"X"`, `"box":{"y":"Y"}`, `"n":["one"]`} {
			for doc, want := range map[string]string{
				`{"m:c":{` + given + `},"m:` + given[1:] + `}`: `{"m:x":"X","m:box":{"y":"Y"},"m:n":["one"],"m:c":{` + all + `}}`,
			} {
				for _, format := range []b.Format{b.FormatXML, b.FormatJSONIETF, b.FormatLYB} {
					for _, shrink := range []bool{false, true} {
						t.Run(fmt.Sprintf("%s %s format %v shrink %v", rule, given, format, shrink), func(t *testing.T) {
							tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true}, []byte(doc))
							if err != nil {
								t.Fatalf("%v %+v", err, diagnosticsOf(err))
							}
							defer tree.Close()
							explicit := b.SerializeFlags{Siblings: true, Shrink: true}
							before, err := tree.Serialize(b.FormatJSONIETF, explicit)
							if err != nil {
								t.Fatal(err)
							}
							out, err := tree.Serialize(format, b.SerializeFlags{Siblings: true, Shrink: shrink})
							if err != nil {
								t.Fatal(err)
							}
							again, err := ctx.Parse(format, b.ParseMode{Strict: true}, out)
							if err != nil {
								t.Fatalf("%v %+v", err, diagnosticsOf(err))
							}
							defer again.Close()
							if got := dataWithDefaults(t, again, b.FormatJSONIETF); got != want {
								t.Errorf("got %s, want %s", got, want)
							}
							// a given node is still one that was given
							if after, err := again.Serialize(b.FormatJSONIETF, explicit); err != nil || string(after) != string(before) {
								t.Errorf("got %s %v, want %s", after, err, before)
							}
						})
					}
				}
			}
		}
	}
}
