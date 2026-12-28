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
	// All references select the same entries, and only the value tells which one it is.
	"leafref with some of the keys": func(n int) (schema, doc string) {
		return `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 list l {key "j k"; leaf j {type string;} leaf k {type string;} leaf v {type string;}}
 leaf j {type string;}
 leaf-list r {ordered-by user; type union {type leafref {path "/m:l[m:j=current()/../m:j]/m:v";} type string;}}
}`, fmt.Sprintf(`{"m:l":[%s],"m:j":"a","m:r":[%s]}`, repeated(`{"j":"a","k":"k%04d","v":"v%[1]04d"}`, n/6), repeated(`"v%04d"`, n/6))
	},
	"leafref with many selectors": func(n int) (schema, doc string) {
		return `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 list l {key k; leaf k {type string;} leaf v {type string;}}
 list s {key k; leaf k {type string;}}
 leaf-list r {ordered-by user; type union {type leafref {path "/m:l[m:k=current()/../m:s/m:k]/m:v";} type string;}}
}`, fmt.Sprintf(`{"m:l":[%s],"m:s":[%s],"m:r":[%s]}`, repeated(`{"k":"k%04d","v":"v%[1]04d"}`, n/6), repeated(`{"k":"k%04d"}`, n/6), repeated(`"v%04d"`, n/6))
	},
	// The first member of r does not have the value, as no entry has the leaf d.
	"leafref to a union": func(n int) (schema, doc string) {
		return `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 list l {key k; leaf k {type uint32;} leaf d {type bits {bit up;}} leaf v {type union {type leafref {path "../m:d";} type string;}}}
 list r {key k; leaf k {type uint32;} leaf v {type union {type leafref {path "/m:l/m:v";} type string;} must "not(bit-is-set(., 'up'))";}}
}`, fmt.Sprintf(`{"m:l":[%s],"m:r":[%[1]s]}`, repeated(`{"k":%d,"v":"up"}`, n/6))
	},
	"leafref with a predicate to a union": func(n int) (schema, doc string) {
		return `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 list l {key "j k"; leaf j {type string;} leaf k {type uint32;} leaf d {type bits {bit up;}} leaf v {type union {type leafref {path "../m:d";} type string;}}}
 list r {key k; leaf j {type string;} leaf k {type uint32;} leaf v {type union {type leafref {path "/m:l[m:j=current()/../m:j]/m:v";} type string;}}}
}`, fmt.Sprintf(`{"m:l":[%s],"m:r":[%[1]s]}`, repeated(`{"j":"j","k":%d,"v":"up"}`, n/8))
	},
	"instance-identifiers with one unresolved": func(n int) (schema, doc string) {
		return `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 list x {key i; leaf i {type string;}}
 list l {key k; leaf k {type instance-identifier {require-instance false;}}}
 leaf-list r {ordered-by user; type union {type instance-identifier; type string;}}
}`, fmt.Sprintf(`{"m:l":[{"k":"/other:x"},%s],"m:r":[%s]}`, repeated(`{"k":"/m:x[i='%04d']"}`, n/3), repeated(`"/m:l[k=\"/m:x[i='%04d']\"]"`, n/3))
	},
	"instance-identifiers, all unresolved": func(n int) (schema, doc string) {
		return `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 list l {key k; leaf k {type instance-identifier {require-instance false;}}}
 leaf-list r {ordered-by user; type union {type instance-identifier; type string;}}
}`, fmt.Sprintf(`{"m:l":[%s],"m:r":[%s]}`, repeated(`{"k":"/other:x[i='%04d']"}`, n/3), repeated(`"/m:l[k=\"/other:x[i='%04d']\"]"`, n/3))
	},
	// ApplyDefaults has to look at the conditions more than once.
	"conditions on defaults": func(n int) (schema, doc string) {
		return `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 list l {key k; leaf k {type uint32;}
  leaf c {type string; default c; when "not(../m:b)";} leaf b {type string; default b; when "../m:a";} leaf a {type string; default a;}}
}`, fmt.Sprintf(`{"m:l":[%s]}`, repeated(`{"k":%d}`, n/4))
	},
	// Each key depends on the one before it and on the next one. Only the first one is certain.
	"keys that both neighbours decide": func(n int) (schema, doc string) {
		entries := []string{
			`{"k":"seed","d":["0.0"]}`,
			`{"k":"0.00","p":[{"n":"1.0"},{"n":"seed"}],"d":["1.0"]}`, `{"k":"1.00","p":[{"n":"2.0"},{"n":"0.0"}],"d":["0.0","2.0"]}`,
		}
		for i := 2; i < n/8; i++ {
			entries = append(entries, fmt.Sprintf(`{"k":"%d.00","p":[{"n":"%d.0"},{"n":"%d.0"}],"d":["%[3]d.0","%[2]d.0"]}`, i, i+1, i-1))
		}
		return `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 list l {key k; ordered-by user; list p {key n; ordered-by user; leaf n {type string;}} leaf-list d {type decimal64 {fraction-digits 2;}}
  leaf k {type union {type leafref {path "/m:l[m:k=current()/../m:p/m:n]/m:d";} type string;}}}
}`, `{"m:l":[` + strings.Join(entries, ",") + `]}`
	},
	// The tree has to decide each selector, and all of them have the same text.
	"leafref with open selectors": func(n int) (schema, doc string) {
		return `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf dec {type decimal64 {fraction-digits 2;}}
 leaf-list r {ordered-by user; type union {type leafref {path "/m:l[m:j=current()/../m:s/m:v]/m:x";} type string;}}
 list s {key i; leaf i {type string;} leaf v {type union {type leafref {path "/m:dec";} type string;}}}
 list l {key "j k"; leaf k {type string;} leaf j {type string;} leaf x {type string;}}
}`, fmt.Sprintf(`{"m:s":[%s],"m:l":[%s],"m:r":["x"]}`, repeated(`{"i":"%d","v":"5.00"}`, n/4), repeated(`{"k":"%d","j":"5.0","x":"x"}`, n/4))
	},
	"leafrefs with settled selectors": func(n int) (schema, doc string) {
		return `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf dec {type decimal64 {fraction-digits 2;}}
 list s {key i; leaf i {type string;} leaf v {type union {type leafref {path "/m:dec";} type string;}}}
 list l {key "j k"; leaf k {type string;} leaf j {type string;} leaf x {type string;}}
 leaf-list r {ordered-by user; type union {type leafref {path "/m:l[m:j=current()/../m:s/m:v]/m:x";} type string;}}
}`, fmt.Sprintf(`{"m:s":[%s],"m:l":[%s],"m:r":[%s]}`, repeated(`{"i":"%d","v":"5.00"}`, n/6), repeated(`{"k":"%d","j":"5.0","x":"x%[1]d"}`, n/6), repeated(`"x%d"`, n/6))
	},
	"identities in a union": func(n int) (schema, doc string) {
		return `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 identity base; identity i1 {base base;} identity i2 {base base;}
 leaf-list l {config false; type union {type enumeration {enum i1;} type identityref {base base;} type string;}}
}`, `{"m:l":[` + strings.TrimSuffix(strings.Repeat(`"m:i1",`, n), ",") + `]}`
	},
	"open keys": func(n int) (schema, doc string) {
		return `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf-list d {type decimal64 {fraction-digits 2;}}
 list l {key k; leaf k {type union {type leafref {path /m:d;} type string;}}}
 leaf-list r {ordered-by user; type instance-identifier;}
}`, fmt.Sprintf(`{"m:d":[%s],"m:l":[%s],"m:r":[%s]}`, repeated(`"%d.0"`, n/6), repeated(`{"k":"%d.00"}`, n/6), repeated(`"/m:l[k='%d']"`, n/6))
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
	"xpath key predicate": func(n int) (schema, doc string) {
		count := n / 3
		entries := make([]string, count)
		for i := range count {
			if i+1 < count {
				entries[i] = fmt.Sprintf(`{"k":"k%04d","next":"k%04d","v":"ok"}`, i, i+1)
			} else {
				entries[i] = fmt.Sprintf(`{"k":"k%04d","v":"ok"}`, i)
			}
		}
		return `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 list l {key k; leaf k {type string;} leaf next {type string;} leaf v {type string;}
  must "not(m:next) or /m:l[m:k=current()/m:next]/m:v = 'ok'";}
}`, fmt.Sprintf(`{"m:l":[%s]}`, strings.Join(entries, ","))
	},
	"xpath composite key predicate": func(n int) (schema, doc string) {
		return `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 list a {key "j k"; leaf j {type string;} leaf k {type string;} leaf v {type string;}}
 list l {key k; leaf j {type string;} leaf k {type string;}
  must "/m:a[m:j=current()/m:j][m:k=current()/m:k]/m:v = 'ok'";}
}`, fmt.Sprintf(`{"m:a":[%s],"m:l":[%s]}`, repeated(`{"j":"j","k":"v%04d","v":"ok"}`, n/6), repeated(`{"j":"j","k":"v%04d"}`, n/6))
	},
	"xpath deref lookup": func(n int) (schema, doc string) {
		count := n / 6
		a := make([]string, count)
		l := make([]string, count)
		for i := range count {
			a[i] = fmt.Sprintf(`{"k":"v%04d","v":"ok"}`, i)
			l[i] = fmt.Sprintf(`{"k":"v%04d","ref":"v%04d"}`, i, i)
		}
		return `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 list a {key k; leaf k {type string;} leaf v {type string;}}
 list l {key k; leaf k {type string;} leaf ref {type leafref {path "/m:a/m:k";}}
  must "deref(m:ref)/../m:v = 'ok'";}
}`, fmt.Sprintf(`{"m:a":[%s],"m:l":[%s]}`, strings.Join(a, ","), strings.Join(l, ","))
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
		"leafref with predicates in a union", "leafref with some of the keys", "leafref with many selectors", "leafref to a union", "leafref with a predicate to a union",
		"keys that both neighbours decide", "leafref with open selectors", "leafrefs with settled selectors",
		"instance-identifiers", "instance-identifiers in a union", "instance-identifiers with one unresolved", "instance-identifiers, all unresolved",
		"conditions on defaults", "open keys", "names in anydata", "identities",
		"xpath key predicate", "xpath composite key predicate", "xpath deref lookup",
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

// Conditions that look up list entries by key must scale linearly in ApplyDefaults,
// and no condition may be evaluated repeatedly along a chain or inside circles.
func TestApplyDefaultsAllocations(t *testing.T) {
	for name, tc := range map[string]struct {
		leaves  string
		entries func(n int) []string
	}{
		"chain": {
			`leaf a {type decimal64 {fraction-digits 2;} default 2.5; when "../m:on or ../../m:l[m:k=current()/../m:next]/m:w = '2.5'";}
 leaf w {type union {type leafref {path "../m:a";} type string;}}`,
			func(n int) []string {
				out := []string{`{"k":"0","on":"x","w":"2.50"}`}
				for i := 1; i < n; i++ {
					out = append(out, fmt.Sprintf(`{"k":"%d","next":"%d","w":"2.50"}`, i, i-1))
				}
				return out
			},
		},
		"circles": {
			`leaf a {type string; default x; when "boolean(../m:on) != boolean(../../m:l[m:k=current()/../m:next]/m:b)";} leaf b {type string; default x; when "../m:a";}`,
			func(n int) (out []string) {
				for size := 3; len(out) < n; size += 2 {
					first := len(out)
					out = append(out, fmt.Sprintf(`{"k":"%d","next":"%d","on":"x"}`, first, first+1))
					for i := 1; i < size; i++ {
						out = append(out, fmt.Sprintf(`{"k":"%d","next":"%d"}`, first+i, first+(i+1)%size))
					}
				}
				return out
			},
		},
	} {
		mods := unionModule(t, `list l {key k; ordered-by user; leaf k {type string;} leaf next {type string;} leaf on {type string;} `+tc.leaves+`}`)
		allocs := func(n int) float64 {
			tree := parseModules(t, mods, datatree.FormatJSONIETF, `{"m:l":[`+strings.Join(tc.entries(n), ",")+`]}`)
			return testing.AllocsPerRun(1, func() {
				if err := tree.ApplyDefaults(); err != nil {
					t.Fatal(err)
				}
			})
		}
		few, many := allocs(100), allocs(800)
		if many > 12*few {
			t.Errorf("%s: %.0f allocations for 100 entries, %.0f for 800", name, few, many)
		}
	}
}

// A value of an identityref has a usual form, and it must not cost much to see that an
// earlier type of the union does not accept it.
func TestIdentityInUnionAllocations(t *testing.T) {
	allocs := func(first string) float64 {
		mod := unionModule(t, `identity base; identity i1 {base base;} list l {key k; leaf k {type string;} leaf v {type union {`+first+` type identityref {base base;} type string;}}}`)[0]
		doc := []byte(`{"m:l":[` + repeated(`{"k":"%d","v":"m:i1"}`, 1000) + `]}`)
		return testing.AllocsPerRun(1, func() {
			if _, err := datatree.Parse(mod, datatree.FormatJSONIETF, doc); err != nil {
				t.Fatal(err)
			}
		})
	}
	if few, many := allocs(""), allocs("type enumeration {enum i2;}"); many > 1.5*few {
		t.Errorf("%.0f allocations, %.0f with an enumeration before it", few, many)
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
