// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree_test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
	"github.com/signalbreak-labs/cambium/go/datatree"
)

func benchmarkModule(b *testing.B, src, name string) cambium.Module {
	b.Helper()
	builder, err := cambium.NewContextBuilder(cambium.ContextFlags{})
	if err != nil {
		b.Fatal(err)
	}
	if err := builder.LoadModuleStr(src); err != nil {
		b.Fatalf("LoadModuleStr: %v", err)
	}
	ctx, err := builder.Build()
	if err != nil {
		b.Fatalf("Build: %v", err)
	}
	b.Cleanup(func() { ctx.Close() })
	mod, err := ctx.Schema(name)
	if err != nil {
		b.Fatalf("Schema: %v", err)
	}
	return mod
}

func BenchmarkDatatreeRoundTrip(b *testing.B) {
	mod := benchmarkModule(b, dtSchema, "dt")
	in := []byte(`{"dt:c":{"z":"hi","m":7,"a":true},"dt:tags":["t1","t2"],"dt:item":[{"id":"1","name":"x"}]}`)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tree, err := datatree.Parse(mod, datatree.FormatJSONIETF, in)
		if err != nil {
			b.Fatalf("Parse: %v", err)
		}
		if _, err := tree.Serialize(datatree.FormatJSONIETF); err != nil {
			b.Fatalf("Serialize: %v", err)
		}
	}
}

// BenchmarkValidateComparison compares node-sets of 1000 nodes: all pairs, where
// one side has names to resolve, and a comparison that the first pair decides.
func BenchmarkValidateComparison(b *testing.B) {
	var doc strings.Builder
	doc.WriteString(`{"m:l":[`)
	for i := range 1000 {
		fmt.Fprintf(&doc, `{"k":"k%d","id":"one","ii":"/m:l[k='k%[1]d']"},`, i)
	}
	in := []byte(strings.TrimSuffix(doc.String(), ",") + `],"m:z":"z"}`)
	for name, must := range map[string]string{
		"strings":              "not(../m:l/m:k = ../m:l/m:k/..)",
		"identityref":          "not(../m:l/m:id = ../m:l/m:k)",
		"instance-identifier":  "not(../m:l/m:ii = ../m:l/m:k)",
		"decided by one pair":  "../m:l != ''",
		"without a comparison": "true()",
	} {
		b.Run(name, func(b *testing.B) {
			mod := benchmarkModule(b, fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 identity base; identity one {base base;}
 list l {key k; leaf k {type string;} leaf id {type identityref {base base;}} leaf ii {type instance-identifier {require-instance false;}}}
 leaf z {type string; must %q;}
}`, must), "m")
			tree, err := datatree.Parse(mod, datatree.FormatJSONIETF, in)
			if err != nil {
				b.Fatalf("Parse: %v", err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if err := tree.Validate(); err != nil {
					b.Fatalf("Validate: %v", err)
				}
			}
		})
	}
}

// BenchmarkValidateWide validates many nodes with one parent, where the work for
// one of them must not depend on the number of the others.
func BenchmarkValidateWide(b *testing.B) {
	for name, tc := range wideCases {
		for _, n := range []int{1000, 4000} {
			b.Run(fmt.Sprintf("%s/%d", name, n), func(b *testing.B) {
				schema, doc := tc(n)
				tree, err := datatree.Parse(benchmarkModule(b, schema, "m"), datatree.FormatJSONIETF, []byte(doc))
				if err != nil {
					b.Fatalf("Parse: %v", err)
				}
				b.ReportAllocs()
				for b.Loop() {
					if err := tree.Validate(); err != nil {
						b.Fatalf("Validate: %v", err)
					}
				}
			})
		}
	}
}

var wideCases = map[string]func(n int) (schema, doc string){
	"empty operand":    func(n int) (schema, doc string) { return wideList("not(.. = opt)", n) },
	"unknown function": func(n int) (schema, doc string) { return wideList("namespace-uri(..) = 'urn:m'", n) },
	"unresolved paths": func(n int) (schema, doc string) {
		list := func(name string) string {
			paths := make([]string, n/4)
			for i := range paths {
				paths[i] = fmt.Sprintf(`"/far:l[k='%s%d']"`, name, i)
			}
			return strings.Join(paths, ",")
		}
		return `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf-list a {type instance-identifier {require-instance false;}}
 leaf-list b {type instance-identifier {require-instance false;}}
 leaf z {type string; must "not(../a = ../b)";}
}`, fmt.Sprintf(`{"m:a":[%s],"m:b":[%s],"m:z":"z"}`, list("a"), list("b"))
	},
	"paths in strings": func(n int) (schema, doc string) {
		entries := make([]string, n/4)
		for i := range entries {
			entries[i] = fmt.Sprintf(`{"k":"/m:l[m:k='a%d']","ii":"/m:l[k='b%[1]d']"}`, i)
		}
		return `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 list l {key k; leaf k {type string;} leaf ii {type instance-identifier {require-instance false;} must "not(. = /m:l/m:k) and . != concat(../m:k, '')";}}
}`, fmt.Sprintf(`{"m:l":[%s]}`, strings.Join(entries, ","))
	},
	"leafref": func(n int) (schema, doc string) {
		return `module m {
 yang-version 1.1; namespace "urn:m"; prefix p;
 leaf-list a {type string;} leaf-list b {type leafref {path "/p:a";}}
}`, fmt.Sprintf(`{"m:a":[%s],"m:b":[%[1]s]}`, repeated(`"v%04d"`, n/2))
	},
	"leafref with predicates in a union": func(n int) (schema, doc string) {
		return `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 list a {key "j k"; leaf j {type string;} leaf k {type string;} leaf v {type string;}}
 list l {key k; leaf j {type string;} leaf k {type string;}
  leaf r {type union {type leafref {path "/m:a[m:j=current()/../m:j][m:k=current()/../m:k]/m:v";} type string;}}}
}`, fmt.Sprintf(`{"m:a":[%s],"m:l":[%s]}`, repeated(`{"j":"j","k":"v%04d","v":"x"}`, n/6), repeated(`{"j":"j","k":"v%04d","r":"x"}`, n/6))
	},
	"instance-identifiers in a union": func(n int) (schema, doc string) {
		return `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf-list a {type string;} leaf-list l {type union {type instance-identifier; type string;}}
}`, fmt.Sprintf(`{"m:a":[%s],"m:l":[%s]}`, repeated(`"v%04d"`, n/2), repeated(`"/m:a[.='v%04d']"`, n/2))
	},
	"instance-identifiers": func(n int) (schema, doc string) {
		return `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 list a {key "j k"; leaf j {type string;} leaf k {type string;}} leaf-list l {type instance-identifier;}
}`, fmt.Sprintf(`{"m:a":[%s],"m:l":[%s]}`, repeated(`{"j":"j","k":"v%04d"}`, n/4), repeated(`"/m:a[j='j'][k='v%04d']"`, n/4))
	},
	"leafref leaves": func(n int) (schema, doc string) {
		return `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container c {leaf t {type string;} ` + strings.ReplaceAll(repeated(`leaf r%04d {type leafref {path "../t";}}`, n), ",", " ") + `}
}`, `{"m:c":{"t":"x",` + repeated(`"r%04d":"x"`, n) + `}}`
	},
	"names in anydata": func(n int) (schema, doc string) {
		entries := make([]string, n/4)
		for i := range entries {
			entries[i] = fmt.Sprintf(`{"k":%d,"a":{"far:middle":"id","far:id":[1,{"x":"y"}]}}`, i)
		}
		return `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container c {list l {key k; leaf k {type uint32;} anydata a; leaf id {type string;} must "not(//m:id)";}}
}`, fmt.Sprintf(`{"m:c":{"l":[%s]}}`, strings.Join(entries, ","))
	},
	"identities": func(n int) (schema, doc string) {
		var s strings.Builder
		entries := make([]string, n)
		for i := range entries {
			fmt.Fprintf(&s, " identity i%d {base base;}", i)
			entries[i] = fmt.Sprintf(`"i%d"`, i)
		}
		return `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 identity base;` + s.String() + `
 leaf-list l {type identityref {base base;} must "derived-from(., 'm:base')";}
}`, fmt.Sprintf(`{"m:l":[%s]}`, strings.Join(entries, ","))
	},
	"numbers": func(n int) (schema, doc string) {
		list := func(first int) string {
			numbers := make([]string, n/4)
			for i := range numbers {
				numbers[i] = strconv.Itoa(first + i)
			}
			return strings.Join(numbers, ",")
		}
		return `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf-list a {type uint32;} leaf-list b {type uint32;}
 leaf z {type string; must "not(../a > ../b)";}
}`, fmt.Sprintf(`{"m:a":[%s],"m:b":[%s],"m:z":"z"}`, list(0), list(n))
	},
	"absent leaves": func(n int) (schema, doc string) {
		var s strings.Builder
		for i := range n {
			fmt.Fprintf(&s, " leaf l%d {type string; when \"../m:last\";}", i)
		}
		return `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container c {` + s.String() + ` leaf last {type string;}}
}`, `{"m:c":{"last":"x"}}`
	},
	"absent containers": func(n int) (schema, doc string) {
		var s strings.Builder
		s.WriteString(`module m {yang-version 1.1; namespace "urn:m"; prefix m;`)
		for i := range n {
			fmt.Fprintf(&s, " container c%d {leaf x {type string;}}", i)
		}
		return s.String() + "}", "{}"
	},
}

// repeated returns the format for each number below n, with commas between them.
func repeated(format string, n int) string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf(format, i)
	}
	return strings.Join(out, ",")
}

func wideList(must string, n int) (schema, doc string) {
	entries := make([]string, n)
	for i := range entries {
		entries[i] = fmt.Sprintf(`{"k":%d}`, i)
	}
	return fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container c {list l {key k; leaf k {type uint32;} leaf opt {type string;} must %q;}}
}`, must), fmt.Sprintf(`{"m:c":{"l":[%s]}}`, strings.Join(entries, ","))
}

// The number of allocations tells the same without a clock, also for the other steps
// that need the whole tree. Absent nodes and numbers are left out: to find the place of
// a node, or to read a number, takes time, but allocates nothing.
func TestValidateWideAllocations(t *testing.T) {
	for _, name := range []string{
		"empty operand", "unknown function", "unresolved paths", "paths in strings", "leafref", "leafref leaves",
		"leafref with predicates in a union", "instance-identifiers", "instance-identifiers in a union", "names in anydata", "identities",
	} {
		allocs := func(n int) map[string]float64 {
			schema, doc := wideCases[name](n)
			mods := []cambium.Module{loadModSrc(t, schema, "m")}
			tree := parseModules(t, mods, datatree.FormatJSONIETF, doc)
			out := make(map[string]float64)
			for step, run := range map[string]func() error{
				"Parse": func() error {
					_, err := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(doc))
					return err
				},
				"Validate":      tree.Validate,
				"ApplyDefaults": tree.ApplyDefaults,
			} {
				out[step] = testing.AllocsPerRun(1, func() {
					if err := run(); err != nil {
						t.Fatal(err)
					}
				})
			}
			return out
		}
		few, many := allocs(200), allocs(1600)
		for step := range few {
			if many[step] > 12*few[step] {
				t.Errorf("%s: %s has %.0f allocations for 200 nodes, %.0f for 1600", name, step, few[step], many[step])
			}
		}
	}
}

// sharedBases is a leaf with an identity that has 2^depth ways to its topmost bases.
func sharedBases(depth int) (schema, doc string) {
	var s strings.Builder
	for i := 1; i <= depth; i++ {
		fmt.Fprintf(&s, " identity a%d {base a%d; base b%[2]d;} identity b%[1]d {base a%[2]d; base b%[2]d;}", i, i-1)
	}
	return fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix p;
 identity anchor; identity other; identity a0; identity b0;%s
 identity tip {base anchor; base a%d; base b%[2]d;}
 leaf x {type identityref {base anchor;} must "not(derived-from(., 'p:other'))"; must "derived-from(., 'p:b0')";}
}`, s.String(), depth), `{"m:x":"tip"}`
}

func BenchmarkValidateSharedBases(b *testing.B) {
	for _, depth := range []int{16, 20} {
		b.Run(strconv.Itoa(depth), func(b *testing.B) {
			schema, doc := sharedBases(depth)
			tree, err := datatree.Parse(benchmarkModule(b, schema, "m"), datatree.FormatJSONIETF, []byte(doc))
			if err != nil {
				b.Fatalf("Parse: %v", err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if err := tree.Validate(); err != nil {
					b.Fatalf("Validate: %v", err)
				}
			}
		})
	}
}

// To go each of the ways would not end in the time that a test has.
func TestDerivedFromSharedBases(t *testing.T) {
	schema, doc := sharedBases(48)
	checkViolation(t, []cambium.Module{loadModSrc(t, schema, "m")}, datatree.FormatJSONIETF, doc, "")
}
