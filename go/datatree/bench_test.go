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
 list l {key k; leaf k {type string;} leaf ii {type instance-identifier {require-instance false;} must "not(. = /m:l/m:k)";}}
}`, fmt.Sprintf(`{"m:l":[%s]}`, strings.Join(entries, ","))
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

// The number of allocations tells the same without a clock. Absent nodes and
// numbers are left out: to find the place of a node, or to read a number, takes
// time, but allocates nothing.
func TestValidateWideAllocations(t *testing.T) {
	for _, name := range []string{"empty operand", "unknown function", "unresolved paths", "paths in strings", "names in anydata", "identities"} {
		allocs := func(n int) float64 {
			schema, doc := wideCases[name](n)
			tree := parseModules(t, []cambium.Module{loadModSrc(t, schema, "m")}, datatree.FormatJSONIETF, doc)
			return testing.AllocsPerRun(1, func() {
				if err := tree.Validate(); err != nil {
					t.Fatal(err)
				}
			})
		}
		if few, many := allocs(200), allocs(1600); many > 12*few {
			t.Errorf("%s: %.0f allocations for 200 nodes, %.0f for 1600", name, few, many)
		}
	}
}
