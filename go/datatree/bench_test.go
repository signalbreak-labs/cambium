// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree_test

import (
	"fmt"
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
