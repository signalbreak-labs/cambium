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

func buildFuzzMod(tb testing.TB) cambium.Module {
	tb.Helper()
	b, err := cambium.NewContextBuilder(cambium.ContextFlags{})
	if err != nil {
		tb.Fatal(err)
	}
	if err := b.LoadModuleStr(fuzzYANG); err != nil {
		tb.Fatal(err)
	}
	ctx, err := b.Build()
	if err != nil {
		tb.Fatal(err)
	}
	mod, err := ctx.Schema("fuzzmod")
	if err != nil {
		tb.Fatal(err)
	}
	return mod
}

func FuzzParseRoundTripJSON(f *testing.F) {
	mod := buildFuzzMod(f)
	for _, seed := range []string{
		`{}`,
		`{"fuzzmod:top":{"label":"hi","count":7}}`,
		`{"fuzzmod:top":{"item":[{"name":"b","val":"1"},{"name":"a","val":"2"}],"tag":["z","a"]}}`,
		`{"fuzzmod:top":{"count":"bad"}}`,
		`{not json`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		tree, err := datatree.Parse(mod, datatree.FormatJSONIETF, data)
		if err != nil {
			return
		}
		out1, err := tree.Serialize(datatree.FormatJSONIETF)
		if err != nil {
			return
		}
		dup, err := tree.Duplicate()
		if err != nil {
			t.Fatalf("Duplicate: %v", err)
		}
		diff, err := tree.Diff(dup, datatree.DiffOpts{})
		if err != nil {
			t.Fatalf("Diff(self): %v", err)
		}
		if !diff.IsEmpty() {
			t.Fatalf("Diff(Duplicate) not empty: %+v", diff.Edits())
		}
		out2, err := dup.Serialize(datatree.FormatJSONIETF)
		if err != nil {
			t.Fatalf("Serialize dup: %v", err)
		}
		if !bytes.Equal(out1, out2) {
			t.Fatalf("non-deterministic JSON:\n%s\nvs\n%s", out1, out2)
		}
	})
}

func FuzzParseRoundTripXML(f *testing.F) {
	mod := buildFuzzMod(f)
	for _, seed := range []string{
		`<top xmlns="urn:fuzzmod"><label>hi</label><count>7</count></top>`,
		`<top xmlns="urn:fuzzmod"><item><name>b</name><val>1</val></item><tag>z</tag></top>`,
		`<broken`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		tree, err := datatree.Parse(mod, datatree.FormatXML, data)
		if err != nil {
			return
		}
		out1, err := tree.Serialize(datatree.FormatXML)
		if err != nil {
			return
		}
		dup, err := tree.Duplicate()
		if err != nil {
			t.Fatalf("Duplicate: %v", err)
		}
		diff, err := tree.Diff(dup, datatree.DiffOpts{})
		if err != nil {
			t.Fatalf("Diff(self): %v", err)
		}
		if !diff.IsEmpty() {
			t.Fatalf("Diff(Duplicate) not empty: %+v", diff.Edits())
		}
		out2, err := dup.Serialize(datatree.FormatXML)
		if err != nil {
			t.Fatalf("Serialize dup: %v", err)
		}
		if !bytes.Equal(out1, out2) {
			t.Fatalf("non-deterministic XML:\n%s\nvs\n%s", out1, out2)
		}
	})
}

func FuzzDataPathAndCRUD(f *testing.F) {
	mod := buildFuzzMod(f)
	for _, seed := range []struct{ path, val string }{
		{"/fuzzmod:top/label", "hello"},
		{"/fuzzmod:top/count", "42"},
		{"/fuzzmod:top/item[name='x']/val", "ok"},
		{"/fuzzmod:top/tag", "t1"},
		{"/fuzzmod:top/missing", "v"},
		{"/fuzzmod:top/item[name='unterminated", "v"},
		{"invalid", "v"},
	} {
		f.Add(seed.path, seed.val)
	}
	f.Fuzz(func(t *testing.T, path, val string) {
		tree, err := datatree.New(mod)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = tree.TryGet(path)
		_ = tree.Exists(path)
		_, _ = tree.Slice([]string{path})
		_, _ = tree.NewPath(path, &val, datatree.NewPathOpts{Update: true})
		_, _ = tree.SetValue(path, val)
		_, _ = tree.Select(path)
		_ = tree.RemovePath(path)
		_, _ = tree.Serialize(datatree.FormatJSONIETF)
	})
}
