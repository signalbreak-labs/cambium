// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree_test

import (
	"bytes"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
	"github.com/signalbreak-labs/cambium/go/datatree"
)

const fuzzYANG = `module fuzzmod {
  yang-version 1.1;
  namespace "urn:fuzzmod";
  prefix fm;
  container top {
    leaf label { type string; }
    leaf count { type uint32; }
    leaf flag { type boolean; default false; }
    list item {
      key name;
      ordered-by user;
      leaf name { type string; }
      leaf val { type string; }
    }
    leaf-list tag {
      type string;
      ordered-by user;
    }
  }
}`

func buildFuzzSchema(f *testing.F, name, src string) cambium.Module {
	f.Helper()
	b, err := cambium.NewContextBuilder(cambium.ContextFlags{})
	if err != nil {
		f.Fatal(err)
	}
	if err := b.LoadModuleStr(src); err != nil {
		f.Fatalf("LoadModuleStr(%s): %v", name, err)
	}
	ctx, err := b.Build()
	if err != nil {
		f.Fatalf("Build(%s): %v", name, err)
	}
	mod, err := ctx.Schema(name)
	if err != nil {
		f.Fatalf("Schema(%s): %v", name, err)
	}
	return mod
}

func checkFuzzRoundTrip(t *testing.T, mod cambium.Module, format datatree.Format, raw []byte) {
	t.Helper()
	tree, err := datatree.Parse(mod, format, raw)
	if err != nil {
		return
	}
	out1, err := tree.Serialize(format)
	if err != nil {
		return
	}
	dup, err := tree.Duplicate()
	if err != nil {
		t.Fatalf("Duplicate: %v", err)
	}
	diff, err := tree.Diff(dup, datatree.DiffOpts{})
	if err != nil {
		t.Fatalf("Diff(Duplicate): %v", err)
	}
	if !diff.IsEmpty() {
		t.Fatalf("Diff(Duplicate) not empty: %+v", diff.Edits())
	}
	out2, err := dup.Serialize(format)
	if err != nil {
		t.Fatalf("Serialize duplicate: %v", err)
	}
	if !bytes.Equal(out1, out2) {
		t.Fatalf("non-deterministic format %d:\n%s\nvs\n%s", format, out1, out2)
	}
}

func FuzzParseJSONIETF(f *testing.F) {
	dtMod := buildFuzzSchema(f, "dt", dtSchema)
	fuzzMod := buildFuzzSchema(f, "fuzzmod", fuzzYANG)

	for _, seed := range []string{
		`{"dt:c":{"a":"1","z":"2"}}`,
		`{}`,
		`[`,
		`{"fuzzmod:top":{"label":"hi","count":7}}`,
		`{"fuzzmod:top":{"item":[{"name":"b","val":"1"},{"name":"a","val":"2"}],"tag":["z","a"]}}`,
		`{"fuzzmod:top":{"count":"bad"}}`,
		`<top xmlns="urn:fuzzmod"><label>hi</label><count>7</count></top>`,
		`<top xmlns="urn:fuzzmod"><item><name>b</name><val>1</val></item><tag>z</tag></top>`,
		`<broken`,
		`/fuzzmod:top/label`,
		`/fuzzmod:top/count`,
		`/fuzzmod:top/item[name='x']/val`,
		`/fuzzmod:top/tag`,
		`/fuzzmod:top/missing`,
		`/fuzzmod:top/item[name='unterminated`,
		`invalid`,
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, doc string) {
		raw := []byte(doc)
		_, _ = datatree.Parse(dtMod, datatree.FormatJSONIETF, raw)
		checkFuzzRoundTrip(t, fuzzMod, datatree.FormatJSONIETF, raw)
		checkFuzzRoundTrip(t, fuzzMod, datatree.FormatXML, raw)

		tree, err := datatree.New(fuzzMod)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = tree.TryGet(doc)
		_ = tree.Exists(doc)
		_, _ = tree.Slice([]string{doc})
		_, _ = tree.NewPath(doc, &doc, datatree.NewPathOpts{Update: true})
		_, _ = tree.SetValue(doc, doc)
		_, _ = tree.Select(doc)
		_ = tree.RemovePath(doc)
		_, _ = tree.Serialize(datatree.FormatJSONIETF)
	})
}
