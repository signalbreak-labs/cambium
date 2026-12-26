// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cambium "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

func benchmarkValidationContext(b *testing.B) *cambium.Context {
	b.Helper()
	dir := b.TempDir()
	module := filepath.Join(dir, "cambium-validation-demo.yang")
	src := `module cambium-validation-demo {
  namespace "urn:cambium:validation";
  prefix cvd;
  yang-version 1.1;
  revision 2026-06-14;

  container top {
    leaf name { type string; }
    leaf ref { type leafref { path "../name"; } }
    container c {
      leaf x {
        type uint8;
        must "../../name = 'open'" { error-app-tag "must-violation"; }
      }
    }
    leaf y {
      when "../name = 'enable'";
      type string;
    }
    leaf z {
      mandatory "true";
      type string;
    }
  }
}`
	if err := os.WriteFile(module, []byte(src), 0o644); err != nil {
		b.Fatal(err)
	}
	ctx, err := cambium.NewContext()
	if err != nil {
		b.Fatalf("NewContext: %v", err)
	}
	b.Cleanup(func() { ctx.Close() })
	if err := ctx.SetSearchPath(dir); err != nil {
		b.Fatalf("SetSearchPath: %v", err)
	}
	if err := ctx.LoadModule("cambium-validation-demo"); err != nil {
		b.Fatalf("LoadModule: %v", err)
	}
	return ctx
}

func BenchmarkBackendParseValidateSerialize(b *testing.B) {
	ctx := benchmarkValidationContext(b)
	data := []byte(`<top xmlns="urn:cambium:validation"><name>open</name><z>ok</z></top>`)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tree, err := ctx.Parse(cambium.FormatXML, cambium.ParseMode{ParseOnly: true}, data)
		if err != nil {
			b.Fatalf("Parse: %v", err)
		}
		if err := tree.Validate(cambium.ValidateMode{Present: true}); err != nil {
			tree.Close()
			b.Fatalf("Validate: %v", err)
		}
		if _, err := tree.Serialize(cambium.FormatXML, cambium.DefaultSerializeFlags()); err != nil {
			tree.Close()
			b.Fatalf("Serialize: %v", err)
		}
		tree.Close()
	}
}

// BenchmarkConstraintOnEveryEntry validates a constraint on every entry of a
// list next to a large subtree that the constraint does not use.
func BenchmarkConstraintOnEveryEntry(bm *testing.B) {
	const entries, values = 400, 16000
	for _, bc := range []struct{ name, expr, before, after string }{
		{"union/state", "count(k | v) = 2", "<st>", "</st>"},
		{"union/anydata", "count(k | v) = 2", "<any><q>", "</q></any>"},
		{"ancestors/state", "count(*/ancestor::m:*) = 2", "<st>", "</st>"},
		{"ancestor/state", "count(v/ancestor::m:*) = 2", "<st>", "</st>"},
		{"ancestors/siblings", "count(*/ancestor::m:*) = 2", "", ""},
		{"parent/siblings", "count(. | ..) = 2", "", ""},
		{"children/siblings", "count(. | k | v) = 3", "", ""},
	} {
		bm.Run(bc.name, func(bm *testing.B) {
			ctx := constraintContext(bm, "m", fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container p {
  anydata any;
  container st {config false; leaf-list x {type string;}}
  leaf-list x {config false; type string;}
  list l {key k; must %q; leaf k {type string;} leaf v {type string;}}
 }
 container q {leaf-list x {type string;}}
}`, bc.expr))
			var doc strings.Builder
			doc.WriteString(`<p xmlns="urn:m">` + bc.before)
			for i := range values {
				fmt.Fprintf(&doc, "<x>%d</x>", i)
			}
			doc.WriteString(bc.after)
			for i := range entries {
				fmt.Fprintf(&doc, "<l><k>%d</k><v>v</v></l>", i)
			}
			doc.WriteString("</p>")
			tree, err := ctx.Parse(cambium.FormatXML, cambium.ParseMode{Strict: true, ParseOnly: true}, []byte(doc.String()))
			if err != nil {
				bm.Fatal(err)
			}
			defer tree.Close()
			for bm.Loop() {
				if err := tree.Validate(cambium.ValidateMode{}); err != nil {
					bm.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkLeafref resolves references to keys. Some start with the prefix of an
// import, like a value with a module name. A key can have a union type.
func BenchmarkLeafref(bm *testing.B) {
	const entries = 1000
	for _, tc := range []struct{ name, keyType, value string }{
		{"prefix", "string;", "abcd:%d"}, {"other", "string;", "zz:%d"}, {"address", "inet:ipv6-address;", "abcd::%x"},
		{"host", "inet:host;", "abcd::%x"}, {"numbers", "union {type uint32; type decimal64 {fraction-digits 1;}}", "%d"},
		{"instance", "union {type instance-identifier; type uint32;}", "%d"},
		{"instance last", "union {type decimal64 {fraction-digits 1;} type instance-identifier;}", "%d.0"},
		{"almost address", "union {type inet:ipv6-address; type string;}", "abcd:%d"},
	} {
		bm.Run(tc.name, func(bm *testing.B) {
			ctx := constraintContext(bm, "other", fmt.Sprintf(`module other {
 yang-version 1.1; namespace "urn:other"; prefix o; import ietf-inet-types {prefix inet;}
 container c {list l {key k; leaf k {type %s}}}
}`, tc.keyType), "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m; import other {prefix abcd;}
 leaf-list ref {type leafref {path "/abcd:c/abcd:l/abcd:k";}}
}`)
			var list, refs strings.Builder
			for i := range entries {
				value := fmt.Sprintf(tc.value, i)
				fmt.Fprintf(&list, "<l><k>%s</k></l>", value)
				fmt.Fprintf(&refs, `<ref xmlns="urn:m">%s</ref>`, value)
			}
			doc := []byte(`<c xmlns="urn:other">` + list.String() + `</c>` + refs.String())
			for bm.Loop() {
				tree, err := ctx.Parse(cambium.FormatXML, cambium.ParseMode{Strict: true}, doc)
				if err != nil {
					bm.Fatal(err)
				}
				tree.Close()
			}
		})
	}
}

// BenchmarkConditionOnEveryEntry resolves conditions that find an entry whose key
// has a union type, and conditions that remove a default from each entry.
func BenchmarkConditionOnEveryEntry(bm *testing.B) {
	const entries = 2000
	for _, tc := range []struct{ name, key, condition string }{
		{"find", "union {type instance-identifier; type uint32;}", "../../l[k = current()/../id]"},
		{"remove", "union {type instance-identifier; type uint32;}", "not(../id)"},
	} {
		bm.Run(tc.name, func(bm *testing.B) {
			ctx := constraintContext(bm, "m", fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container c {
  list l {key k; when "true()"; leaf k {type %s}}
  list r {key id; leaf id {type string;} leaf y {type string; default yes; when %q;} container n {when "../y"; leaf z {type string; default yes; when "../../y";}}}
 }
}`, tc.key, tc.condition))
			var l, r strings.Builder
			for i := range entries {
				fmt.Fprintf(&l, "<l><k>%d</k></l>", i)
				fmt.Fprintf(&r, "<r><id>%d</id></r>", i)
			}
			doc := []byte(`<c xmlns="urn:m">` + l.String() + r.String() + `</c>`)
			for bm.Loop() {
				tree, err := ctx.Parse(cambium.FormatXML, cambium.ParseMode{Strict: true}, doc)
				if err != nil {
					bm.Fatal(err)
				}
				tree.Close()
			}
		})
	}
}

// BenchmarkRemoveSubtree removes a container with many nodes, next to many nodes
// that have a condition as well.
func BenchmarkRemoveSubtree(bm *testing.B) {
	const entries = 8000
	for _, tc := range []struct{ name, condition string }{{"plain", ""}, {"conditional", `when "true()";`}} {
		bm.Run(tc.name, func(bm *testing.B) {
			ctx := constraintContext(bm, "m", fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf keep {type string;}
 container d {when "/m:keep = 'yes'"; list l {key k; %s leaf k {type uint32;} leaf x {type string;}}}
 list r {key k; when "true()"; leaf k {type uint32;}}
}`, tc.condition))
			var l, r strings.Builder
			for i := range entries {
				fmt.Fprintf(&l, "<l><k>%d</k><x>x</x></l>", i)
				fmt.Fprintf(&r, `<r xmlns="urn:m"><k>%d</k></r>`, i)
			}
			doc := []byte(`<keep xmlns="urn:m">yes</keep><d xmlns="urn:m">` + l.String() + `</d>` + r.String())
			for bm.Loop() {
				bm.StopTimer()
				tree, err := ctx.Parse(cambium.FormatXML, cambium.ParseMode{Strict: true}, doc)
				if err != nil {
					bm.Fatal(err)
				}
				if _, err := tree.SetValue("/m:keep", "no"); err != nil {
					bm.Fatal(err)
				}
				bm.StartTimer()
				if err := tree.Validate(cambium.ValidateMode{}); err != nil {
					bm.Fatal(err)
				}
				bm.StopTimer()
				tree.Close()
				bm.StartTimer()
			}
		})
	}
}

// BenchmarkUnionThatChanges validates values of a union whose type depends on other
// nodes, also as list keys that references name, and as defaults that are discarded.
func BenchmarkUnionThatChanges(bm *testing.B) {
	const entries = 2000
	const list = `list l {key k; leaf k {type union {type leafref {path "/m:absent";} type uint32;}}}`
	for _, tc := range []struct{ name, nodes, each string }{
		{"keys", list, "<l><k>+%d</k></l>"},
		{"references", list + `leaf-list r {type leafref {path "../l/k";}}`, "<l><k>+%[1]d</k></l><r>+%[1]d</r>"},
		{"paths", list + `leaf-list r {type instance-identifier;}`, "<l><k>+%[1]d</k></l><r>/m:c/m:l[m:k='+%[1]d']</r>"},
		{"discarded defaults", `list l {key k; leaf k {type uint32;} leaf v {type string;}
 leaf x {type union {type leafref {path "../../l/v";} type string;} default a; when "../k = 0";}}`, "<l><k>%d</k><v>b</v></l>"},
	} {
		bm.Run(tc.name, func(bm *testing.B) {
			ctx := constraintContext(bm, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m; leaf absent {type string;} container c {`+tc.nodes+`}
}`)
			var doc strings.Builder
			doc.WriteString(`<c xmlns="urn:m" xmlns:m="urn:m">`)
			for i := range entries {
				fmt.Fprintf(&doc, tc.each, i+1)
			}
			doc.WriteString("</c>")
			data := []byte(doc.String())
			for bm.Loop() {
				tree, err := ctx.Parse(cambium.FormatXML, cambium.ParseMode{Strict: true}, data)
				if err != nil {
					bm.Fatal(err)
				}
				tree.Close()
			}
		})
	}
}

// BenchmarkSelectValue compares every entry with a leaf that comes after them.
func BenchmarkSelectValue(bm *testing.B) {
	const entries = 4000
	ctx := constraintContext(bm, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 list l {key k; leaf k {type string;} leaf v {type string;}}
 leaf y {type string;}
}`)
	var doc strings.Builder
	for i := range entries {
		fmt.Fprintf(&doc, `<l xmlns="urn:m"><k>%d</k><v>%[1]d</v></l>`, i)
	}
	doc.WriteString(`<y xmlns="urn:m">300</y>`)
	tree, err := ctx.Parse(cambium.FormatXML, cambium.ParseMode{Strict: true}, []byte(doc.String()))
	if err != nil {
		bm.Fatal(err)
	}
	defer tree.Close()
	for _, expr := range []string{
		"/m:l[m:v = /m:y]", "/m:l[m:k = number(/m:y)]", "/m:l[m:k = number(../m:y)]", "/m:l[m:v = /m:y + number(false())]",
	} {
		bm.Run(expr, func(bm *testing.B) {
			for bm.Loop() {
				if _, err := tree.Select(expr); err != nil {
					bm.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkSelectSubstring needs only the first character of long values.
func BenchmarkSelectSubstring(bm *testing.B) {
	ctx := constraintContext(bm, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 list l {key k; leaf k {type string;} leaf v {type string;}}
}`)
	var doc strings.Builder
	for i := range 500 {
		fmt.Fprintf(&doc, `<l xmlns="urn:m"><k>%d</k><v>%s</v></l>`, i, strings.Repeat("x", 16<<10))
	}
	tree, err := ctx.Parse(cambium.FormatXML, cambium.ParseMode{Strict: true}, []byte(doc.String()))
	if err != nil {
		bm.Fatal(err)
	}
	defer tree.Close()
	for bm.Loop() {
		if set, err := tree.Select("/m:l[substring(m:v, 1, 1) = 'x']"); err != nil || set.Len() != 500 {
			bm.Fatal(set.Len(), err)
		}
	}
}

// BenchmarkSelectRepeatedValue finds all the entries of a leaf-list that has one
// value many times. They have the same hash.
func BenchmarkSelectRepeatedValue(bm *testing.B) {
	ctx := constraintContext(bm, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container p {leaf-list x {config false; type uint8;}}
}`)
	tree, err := ctx.Parse(cambium.FormatXML, cambium.ParseMode{Strict: true},
		[]byte(`<p xmlns="urn:m">`+strings.Repeat("<x>1</x>", 8000)+`</p>`))
	if err != nil {
		bm.Fatal(err)
	}
	defer tree.Close()
	for bm.Loop() {
		if set, err := tree.Select("/m:p[count(m:x[. = '1']) = 8000]"); err != nil || set.Len() != 1 {
			bm.Fatal(set.Len(), err)
		}
	}
}

// BenchmarkSelectOrderOfTexts compares two leaf-lists whose texts are no numbers.
// No pair can match, so one value of the second leaf-list is enough.
func BenchmarkSelectOrderOfTexts(bm *testing.B) {
	ctx := constraintContext(bm, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container p {leaf-list s {type string;} leaf-list t {type string;}}
}`)
	var doc strings.Builder
	for i := range 1000 {
		fmt.Fprintf(&doc, "<s>v%d</s><t>v%[1]d</t>", i)
	}
	tree, err := ctx.Parse(cambium.FormatXML, cambium.ParseMode{Strict: true}, []byte(`<p xmlns="urn:m">`+doc.String()+`</p>`))
	if err != nil {
		bm.Fatal(err)
	}
	defer tree.Close()
	for bm.Loop() {
		if set, err := tree.Select("/m:p[m:s > m:t]"); err != nil || set.Len() != 0 {
			bm.Fatal(set.Len(), err)
		}
	}
}

// BenchmarkValidateParallel measures one parse, validation and close per
// request on a shared context. Set CAMBIUM_BENCH_DIR to use a larger corpus
// with implemented modules in models/, dependencies in imports/ and a valid
// configuration document in data.json. Schema loading is outside the timer.
func BenchmarkValidateParallel(b *testing.B) {
	var ctx *cambium.Context
	var data []byte
	if dir := os.Getenv("CAMBIUM_BENCH_DIR"); dir != "" {
		ctx, data = benchmarkCorpus(b, dir)
	} else {
		ctx = benchmarkValidationContext(b)
		data = []byte(`{"cambium-validation-demo:top":{"name":"open","ref":"open","z":"ok"}}`)
	}
	pm := cambium.ParseMode{Strict: true, ParseOnly: true}
	vm := cambium.ValidateMode{NoState: true, MultiError: true}
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			tree, err := ctx.Parse(cambium.FormatJSONIETF, pm, data)
			if err != nil {
				b.Error(err)
				return
			}
			err = tree.Validate(vm)
			tree.Close()
			if err != nil {
				b.Error(err)
				return
			}
		}
	})
}

func benchmarkCorpus(b *testing.B, dir string) (ctx *cambium.Context, data []byte) {
	b.Helper()
	ctx, err := cambium.NewContext()
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(ctx.Close)
	models := filepath.Join(dir, "models")
	for _, path := range []string{models, filepath.Join(dir, "imports")} {
		if err := ctx.SetSearchPath(path); err != nil {
			b.Fatal(err)
		}
	}
	entries, err := os.ReadDir(models)
	if err != nil {
		b.Fatal(err)
	}
	loaded := 0
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".yang" {
			continue
		}
		if err := ctx.LoadModuleFromPath(filepath.Join(models, entry.Name())); err != nil {
			b.Fatal(err)
		}
		loaded++
	}
	if loaded == 0 {
		b.Fatal("no YANG modules in models/")
	}
	data, err = os.ReadFile(filepath.Join(dir, "data.json"))
	if err != nil {
		b.Fatal(err)
	}
	b.Logf("loaded %d modules and %d input bytes", loaded, len(data))
	return ctx, data
}

// A predicate is evaluated once if it does not depend on the entry.
func BenchmarkSelectNestedPredicate(bm *testing.B) {
	ctx := constraintContext(bm, "m", `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container p {list l {key k; leaf k {type string;}}}
}`)
	tree, err := ctx.Parse(cambium.FormatJSONIETF, cambium.ParseMode{Strict: true}, []byte(`{"m:p":{"l":[{"k":"a"},{"k":"b"},{"k":"c"}]}}`))
	if err != nil {
		bm.Fatal(err)
	}
	defer tree.Close()
	expr := "/m:p/m:l/m:k"
	for range 10 {
		expr = "/m:p/m:l[m:k = " + expr + "]/m:k"
	}
	for bm.Loop() {
		set, err := tree.Select(expr)
		if err != nil {
			bm.Fatal(err)
		}
		if n := set.Len(); n != 3 {
			bm.Fatalf("%d nodes", n)
		}
	}
}
