// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
	"github.com/signalbreak-labs/cambium/go/datatree"
)

const ietfYangMetadataYANG = `module ietf-yang-metadata {
  yang-version 1.1;
  namespace "urn:ietf:params:xml:ns:yang:ietf-yang-metadata";
  prefix md;
  revision 2016-08-05 {
    description "Initial revision";
    reference "RFC 7952";
  }

  extension annotation {
    argument name {
      yin-element true;
    }
  }
}`

func loadMetadataModules(t *testing.T, sources []string, features map[string][]string) *cambium.Context {
	t.Helper()
	b, err := cambium.NewContextBuilder(cambium.ContextFlags{})
	if err != nil {
		t.Fatalf("NewContextBuilder: %v", err)
	}
	for mod, fs := range features {
		if err := b.SetFeatures(mod, fs); err != nil {
			t.Fatalf("SetFeatures(%s): %v", mod, err)
		}
	}
	if err := b.LoadModuleStr(ietfYangMetadataYANG); err != nil {
		t.Fatalf("LoadModuleStr(ietf-yang-metadata): %v", err)
	}
	for i, src := range sources {
		if err := b.LoadModuleStr(src); err != nil {
			t.Fatalf("LoadModuleStr(%d): %v", i, err)
		}
	}
	ctx, err := b.Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	t.Cleanup(ctx.Close)
	return ctx
}

func TestMetadataAnnotationRFC7952RoundTrip(t *testing.T) {
	const modSrc = `module metadata-annotation-rfc7952 {
  yang-version 1.1;
  namespace "urn:metadata-annotation-rfc7952";
  prefix mar;

  import ietf-yang-metadata { prefix md; }
  revision 2026-06-15;

  md:annotation last-modified {
    type string;
  }

  container top {
    leaf name { type string; }
  }
}`
	ctx := loadMetadataModules(t, []string{modSrc}, nil)
	mod, err := ctx.Schema("metadata-annotation-rfc7952")
	if err != nil {
		t.Fatal(err)
	}

	inXML := `<top xmlns="urn:metadata-annotation-rfc7952" xmlns:mar="urn:metadata-annotation-rfc7952"><name mar:last-modified="2026-06-15T00:00:00Z">primary</name></top>`
	wantXML := `<top xmlns="urn:metadata-annotation-rfc7952"><name xmlns:mar="urn:metadata-annotation-rfc7952" mar:last-modified="2026-06-15T00:00:00Z">primary</name></top>`
	wantJSON := `{"metadata-annotation-rfc7952:top":{"name":"primary","@name":{"metadata-annotation-rfc7952:last-modified":"2026-06-15T00:00:00Z"}}}`

	for _, tc := range []struct {
		name string
		inF  datatree.Format
		in   string
	}{
		{"from XML", datatree.FormatXML, inXML},
		{"from JSON", datatree.FormatJSONIETF, wantJSON},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree, err := datatree.Parse(mod, tc.inF, []byte(tc.in))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if err := tree.Validate(); err != nil {
				t.Fatalf("Validate: %v", err)
			}
			gotXML, err := tree.Serialize(datatree.FormatXML)
			if err != nil {
				t.Fatalf("Serialize XML: %v", err)
			}
			if string(gotXML) != wantXML {
				t.Errorf("XML:\n got: %s\nwant: %s", gotXML, wantXML)
			}
			gotJSON, err := tree.Serialize(datatree.FormatJSONIETF)
			if err != nil {
				t.Fatalf("Serialize JSON: %v", err)
			}
			if string(gotJSON) != wantJSON {
				t.Errorf("JSON:\n got: %s\nwant: %s", gotJSON, wantJSON)
			}
		})
	}
}

func TestMetadataAnnotationsAllNodeKinds(t *testing.T) {
	const baseSrc = `module base {
  yang-version 1.1;
  namespace "urn:base";
  prefix b;

  import ietf-yang-metadata { prefix md; }

  md:annotation note { type string; }
  md:annotation origin { type string; }

  leaf top-leaf { type string; }
  container top {
    leaf a { type string; }
    leaf flag { type empty; }
    leaf-list ll-sys { type uint8; }
    leaf-list ll-user { type string; ordered-by user; }
    list rows-sys {
      key k;
      leaf k { type uint8; }
      leaf v { type string; }
    }
    list rows-user {
      key k;
      ordered-by user;
      leaf k { type string; }
    }
    anydata raw-data;
    anyxml raw-xml;
  }
  container empty-c {
    leaf d { type string; default "def"; }
  }
  choice ch {
    case first {
      container c1 {}
    }
    case second {
      leaf l2 { type string; mandatory true; }
    }
  }
}`
	const augSrc = `module aug {
  yang-version 1.1;
  namespace "urn:aug";
  prefix a;

  import base { prefix b; }
  import ietf-yang-metadata { prefix md; }

  md:annotation tag { type string; }

  augment "/b:top" {
    leaf extra { type string; }
  }
}`
	ctx := loadMetadataModules(t, []string{baseSrc, augSrc}, nil)

	t.Run("forward json, top-level, augmented, empty, leaf-list, container, list, anydata, anyxml", func(t *testing.T) {
		doc := `{
			"@base:top-leaf": {"base:note": "top-note"},
			"base:top-leaf": "tl",
			"base:top": {
				"@": {"base:origin": "intended"},
				"@a": {"base:note": "n1"},
				"a": "hello",
				"@flag": {"base:note": "ef"},
				"flag": [null],
				"@ll-sys": [{"base:note": "two"}, null, {"base:note": "one"}],
				"ll-sys": [2, 3, 1],
				"@ll-user": [null, {"base:note": "second"}],
				"ll-user": ["z", "a", "m"],
				"rows-sys": [
					{"@": {"base:note": "r2"}, "k": 2, "v": "two"},
					{"@": {"base:note": "r1"}, "k": 1, "v": "one"}
				],
				"rows-user": [
					{"@": {"base:note": "uz"}, "k": "z"},
					{"@": {"base:note": "ua"}, "k": "a"}
				],
				"@raw-data": {"base:note": "ad"},
				"raw-data": {"x": 1},
				"@raw-xml": {"base:note": "ax"},
				"raw-xml": {"y": 2},
				"@aug:extra": {"aug:tag": "at"},
				"aug:extra": "ev"
			}
		}`
		tree, err := datatree.ParseModules(ctx.Modules(), datatree.FormatJSONIETF, []byte(doc))
		if err != nil {
			t.Fatalf("ParseModules: %v", err)
		}
		if err := tree.Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}

		// Public read accessors and defensive copying.
		tl, ok := tree.Find("/top-leaf")
		if !ok {
			t.Fatal("missing top-leaf")
		}
		tlAnnots := tl.Annotations()
		if len(tlAnnots) != 1 || tlAnnots[0].Name() != "note" || tlAnnots[0].Module() != "base" || tlAnnots[0].Namespace() != "urn:base" || tlAnnots[0].Value().CanonicalString() != "top-note" {
			t.Fatalf("unexpected top-leaf annotations: %+v", tlAnnots)
		}
		tlAnnots[0] = datatree.Annotation{}
		if got := tl.Annotations()[0].Name(); got != "note" {
			t.Fatalf("Annotations() did not return a defensive copy: %q", got)
		}
		if !tl.Annotations()[0].Equal(tl.Annotations()[0]) {
			t.Error("Annotation.Equal failed reflexivity")
		}

		llSys, ok := tree.Find("/top/ll-sys")
		if !ok {
			t.Fatal("missing ll-sys")
		}
		llVals := llSys.Values()
		llAnnots := llSys.LeafListAnnotations()
		if len(llVals) != 3 || len(llAnnots) != 3 {
			t.Fatalf("ll-sys len=%d annots=%d", len(llVals), len(llAnnots))
		}
		if llAnnots[0][0].Value().CanonicalString() != "one" || llAnnots[1][0].Value().CanonicalString() != "two" || len(llAnnots[2]) != 0 {
			t.Fatalf("system leaf-list sort did not preserve annotations: %+v", llAnnots)
		}
		llAnnots[0][0] = datatree.Annotation{}
		if got := llSys.LeafListAnnotations()[0][0].Value().CanonicalString(); got != "one" {
			t.Fatalf("LeafListAnnotations() did not return a defensive copy: %q", got)
		}

		top, _ := tree.Find("/top")
		var rowsSys, rowsUser datatree.Node
		for _, ch := range top.Children() {
			switch ch.Name() {
			case "rows-sys":
				rowsSys = ch
			case "rows-user":
				rowsUser = ch
			}
		}
		rowSysAnnots := rowsSys.EntryAnnotations()
		if len(rowSysAnnots) != 2 || rowSysAnnots[0][0].Value().CanonicalString() != "r1" || rowSysAnnots[1][0].Value().CanonicalString() != "r2" {
			t.Fatalf("system list sort did not preserve entry annotations: %+v", rowSysAnnots)
		}
		rowSysAnnots[0][0] = datatree.Annotation{}
		if got := rowsSys.EntryAnnotations()[0][0].Value().CanonicalString(); got != "r1" {
			t.Fatalf("EntryAnnotations() did not return a defensive copy: %q", got)
		}
		rowUserAnnots := rowsUser.EntryAnnotations()
		if len(rowUserAnnots) != 2 || rowUserAnnots[0][0].Value().CanonicalString() != "uz" || rowUserAnnots[1][0].Value().CanonicalString() != "ua" {
			t.Fatalf("user list order/annotations mismatch: %+v", rowUserAnnots)
		}

		// JSON serialization puts "@" first in containers and list entries, and keeps trailing nulls in @ll-* arrays.
		wantJSON := `{"base:top-leaf":"tl","@base:top-leaf":{"base:note":"top-note"},"base:top":{"@":{"base:origin":"intended"},"a":"hello","@a":{"base:note":"n1"},"flag":[null],"@flag":{"base:note":"ef"},"ll-sys":[1,2,3],"@ll-sys":[{"base:note":"one"},{"base:note":"two"},null],"ll-user":["z","a","m"],"@ll-user":[null,{"base:note":"second"},null],"rows-sys":[{"@":{"base:note":"r1"},"k":1,"v":"one"},{"@":{"base:note":"r2"},"k":2,"v":"two"}],"rows-user":[{"@":{"base:note":"uz"},"k":"z"},{"@":{"base:note":"ua"},"k":"a"}],"raw-data":{"x":1},"@raw-data":{"base:note":"ad"},"raw-xml":{"y":2},"@raw-xml":{"base:note":"ax"},"aug:extra":"ev","@aug:extra":{"aug:tag":"at"}}}`
		gotJSON, err := tree.Serialize(datatree.FormatJSONIETF)
		if err != nil {
			t.Fatalf("Serialize JSON: %v", err)
		}
		if string(gotJSON) != wantJSON {
			t.Fatalf("JSON mismatch:\n got: %s\nwant: %s", gotJSON, wantJSON)
		}

		// XML serialization round-trip preserves annotations.
		xmlBytes, err := tree.Serialize(datatree.FormatXML)
		if err != nil {
			t.Fatalf("Serialize XML: %v", err)
		}
		reparsed, err := datatree.ParseModules(ctx.Modules(), datatree.FormatXML, xmlBytes)
		if err != nil {
			t.Fatalf("reparse XML: %v\nxml=%s", err, xmlBytes)
		}
		gotJSON2, err := reparsed.Serialize(datatree.FormatJSONIETF)
		if err != nil {
			t.Fatalf("Serialize JSON2: %v", err)
		}
		if string(gotJSON2) != wantJSON {
			t.Fatalf("JSON after XML round-trip mismatch:\n got: %s\nwant: %s\nxml: %s", gotJSON2, wantJSON, xmlBytes)
		}
	})

	t.Run("empty non-presence container with annotation carries data and survives ApplyDefaults", func(t *testing.T) {
		doc := `{"base:empty-c":{"@":{"base:note":"keep"}},"base:c1":{"@":{"base:note":"selected"}}}`
		tree, err := datatree.ParseModules(ctx.Modules(), datatree.FormatJSONIETF, []byte(doc))
		if err != nil {
			t.Fatalf("ParseModules: %v", err)
		}
		if err := tree.Validate(); err != nil {
			t.Fatalf("Validate should select case first via annotated empty container: %v", err)
		}
		if err := tree.ApplyDefaults(); err != nil {
			t.Fatalf("ApplyDefaults: %v", err)
		}
		gotJSON, err := tree.Serialize(datatree.FormatJSONIETF)
		if err != nil {
			t.Fatalf("Serialize JSON: %v", err)
		}
		want := `{"base:empty-c":{"@":{"base:note":"keep"},"d":"def"},"base:c1":{"@":{"base:note":"selected"}}}`
		if string(gotJSON) != want {
			t.Fatalf("got %s, want %s", gotJSON, want)
		}
	})

	t.Run("anyxml outer annotation distinct from inner opaque XML attribute", func(t *testing.T) {
		in := `<top xmlns="urn:base"><raw-xml xmlns:b="urn:base" b:note="outer"><inner xmlns:x="urn:x" x:attr="1">val</inner></raw-xml></top>`
		tree, err := datatree.ParseModules(ctx.Modules(), datatree.FormatXML, []byte(in))
		if err != nil {
			t.Fatalf("ParseModules: %v", err)
		}
		raw, ok := tree.Find("/top/raw-xml")
		if !ok {
			t.Fatal("missing raw-xml")
		}
		annots := raw.Annotations()
		if len(annots) != 1 || annots[0].Value().CanonicalString() != "outer" {
			t.Fatalf("unexpected raw-xml annotations: %+v", annots)
		}
		out, err := tree.Serialize(datatree.FormatXML)
		if err != nil {
			t.Fatalf("Serialize XML: %v", err)
		}
		want := `<top xmlns="urn:base"><raw-xml xmlns:b="urn:base" b:note="outer"><inner xmlns:x="urn:x" x:attr="1">val</inner></raw-xml></top>`
		if string(out) != want {
			t.Fatalf("XML mismatch:\n got: %s\nwant: %s", out, want)
		}
	})
}

func TestMetadataAnnotationsOperations(t *testing.T) {
	const opSrc = `module opmeta {
  yang-version 1.1;
  namespace "urn:opmeta";
  prefix om;
  import ietf-yang-metadata { prefix md; }

  md:annotation note { type string; }

  rpc ping {
    input {
      leaf host { type string; }
    }
    output {
      leaf ok { type boolean; }
    }
  }

  container sys {
    list iface {
      key name;
      leaf name { type string; }
      action reset {
        input {
          leaf hard { type boolean; }
        }
      }
    }
  }

  notification alert {
    leaf msg { type string; }
  }
}`
	ctx := loadMetadataModules(t, []string{opSrc}, nil)
	mod, err := ctx.Schema("opmeta")
	if err != nil {
		t.Fatal(err)
	}

	t.Run("rpc json and xml", func(t *testing.T) {
		inJSON := `{"opmeta:ping":{"@":{"opmeta:note":"req"},"host":"h1","@host":{"opmeta:note":"target"}}}`
		tree, err := datatree.ParseOp(mod, datatree.FormatJSONIETF, datatree.OpTypeRPC, []byte(inJSON))
		if err != nil {
			t.Fatalf("ParseOp JSON: %v", err)
		}
		if err := tree.Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		gotJSON, err := tree.Serialize(datatree.FormatJSONIETF)
		if err != nil {
			t.Fatal(err)
		}
		if string(gotJSON) != inJSON {
			t.Fatalf("JSON mismatch:\n got: %s\nwant: %s", gotJSON, inJSON)
		}
		gotXML, err := tree.Serialize(datatree.FormatXML)
		if err != nil {
			t.Fatal(err)
		}
		reparsed, err := datatree.ParseOp(mod, datatree.FormatXML, datatree.OpTypeRPC, gotXML)
		if err != nil {
			t.Fatalf("ParseOp XML: %v\nxml=%s", err, gotXML)
		}
		gotJSON2, err := reparsed.Serialize(datatree.FormatJSONIETF)
		if err != nil {
			t.Fatal(err)
		}
		if string(gotJSON2) != inJSON {
			t.Fatalf("JSON2 mismatch:\n got: %s\nwant: %s", gotJSON2, inJSON)
		}
	})

	t.Run("nested action xml envelope rejects attributes", func(t *testing.T) {
		bad := `<action xmlns="urn:ietf:params:xml:ns:yang:1" xmlns:om="urn:opmeta" om:note="bad"><sys xmlns="urn:opmeta"><iface><name>eth0</name><reset><hard>true</hard></reset></iface></sys></action>`
		if _, err := datatree.ParseOp(mod, datatree.FormatXML, datatree.OpTypeRPC, []byte(bad)); err == nil {
			t.Fatal("expected error for attribute on YANG 1.1 <action> envelope")
		}
		good := `<action xmlns="urn:ietf:params:xml:ns:yang:1"><sys xmlns="urn:opmeta" xmlns:om="urn:opmeta" om:note="sc"><iface om:note="if"><name>eth0</name><reset om:note="act"><hard om:note="h">true</hard></reset></iface></sys></action>`
		tree, err := datatree.ParseOp(mod, datatree.FormatXML, datatree.OpTypeRPC, []byte(good))
		if err != nil {
			t.Fatalf("ParseOp action XML: %v", err)
		}
		if err := tree.Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		gotJSON, err := tree.Serialize(datatree.FormatJSONIETF)
		if err != nil {
			t.Fatal(err)
		}
		wantJSON := `{"opmeta:sys":{"@":{"opmeta:note":"sc"},"iface":[{"@":{"opmeta:note":"if"},"name":"eth0","reset":{"@":{"opmeta:note":"act"},"hard":true,"@hard":{"opmeta:note":"h"}}}]}}`
		if string(gotJSON) != wantJSON {
			t.Fatalf("action JSON mismatch:\n got: %s\nwant: %s", gotJSON, wantJSON)
		}
	})

	t.Run("notification", func(t *testing.T) {
		inJSON := `{"opmeta:alert":{"@":{"opmeta:note":"n"},"msg":"hi","@msg":{"opmeta:note":"m"}}}`
		tree, err := datatree.ParseOp(mod, datatree.FormatJSONIETF, datatree.OpTypeNotification, []byte(inJSON))
		if err != nil {
			t.Fatalf("ParseOp notification: %v", err)
		}
		if err := tree.Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		got, err := tree.Serialize(datatree.FormatJSONIETF)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != inJSON {
			t.Fatalf("got %s, want %s", got, inJSON)
		}
	})
}

func TestMetadataAnnotationsTypedValues(t *testing.T) {
	const otherSrc = `module other {
  yang-version 1.1;
  namespace "urn:other";
  prefix o;
  import ietf-yang-metadata { prefix md; }

  identity base;
  identity blue { base base; }
  md:annotation foreign-id { type identityref { base base; } }
  md:annotation shared-pfx { type string; }
}`
	const mainSrc = `module typed {
  yang-version 1.1;
  namespace "urn:typed";
  prefix t;
  import ietf-yang-metadata { prefix md; }
  import other { prefix o; }

  identity local-base;
  identity red { base local-base; }

  typedef flags {
    type bits { bit active; bit up; bit down; }
  }
  typedef sev {
    type enumeration { enum info { value 1; } enum major { value 7; } }
  }

  md:annotation u8 { type uint8; }
  md:annotation i64 { type int64; }
  md:annotation dec { type decimal64 { fraction-digits 2; } }
  md:annotation flag { type boolean; }
  md:annotation emp { type empty; }
  md:annotation en { type sev; }
  md:annotation bs { type flags; }
  md:annotation bin { type binary; }
  md:annotation id { type identityref { base local-base; } }
  md:annotation link { type instance-identifier { require-instance true; } }
  md:annotation ulink { type union { type instance-identifier { require-instance true; } type string; } }
  md:annotation uid { type union { type identityref { base local-base; } type string; } }
  md:annotation uref { type union { type leafref { path "/t:top/t:name"; } type uint8; } }
  md:annotation pat { type string { pattern '[a-z]+'; } }

  container top {
    leaf name { type string; }
    leaf target { type string; }
  }
}`
	ctx := loadMetadataModules(t, []string{otherSrc, mainSrc}, nil)

	t.Run("all typed annotations round-trip XML and JSON", func(t *testing.T) {
		doc := `{"typed:top":{
			"name":"ok",
			"@name":{
				"typed:u8":7,
				"typed:i64":"-42",
				"typed:dec":"1.50",
				"typed:flag":true,
				"typed:emp":[null],
				"typed:en":"major",
				"typed:bs":"up active",
				"typed:bin":"AQID",
				"typed:id":"red",
				"other:foreign-id":"other:blue",
				"typed:link":"/typed:top/target",
				"typed:ulink":"/typed:top/missing",
				"typed:uid":"red",
				"typed:uref":9
			},
			"target":"t"
		}}`
		tree, err := datatree.ParseModules(ctx.Modules(), datatree.FormatJSONIETF, []byte(doc))
		if err != nil {
			t.Fatalf("ParseModules: %v", err)
		}
		if err := tree.Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		gotJSON, err := tree.Serialize(datatree.FormatJSONIETF)
		if err != nil {
			t.Fatal(err)
		}
		wantJSON := `{"typed:top":{"name":"ok","@name":{"typed:u8":7,"typed:i64":"-42","typed:dec":"1.5","typed:flag":true,"typed:emp":[null],"typed:en":"major","typed:bs":"active up","typed:bin":"AQID","typed:id":"red","other:foreign-id":"blue","typed:link":"/typed:top/target","typed:ulink":"/typed:top/missing","typed:uid":"red","typed:uref":9},"target":"t"}}`
		if string(gotJSON) != wantJSON {
			t.Fatalf("JSON mismatch:\n got: %s\nwant: %s", gotJSON, wantJSON)
		}

		// Check typed Value accessors.
		nameNode, _ := tree.Find("/top/name")
		byName := map[string]datatree.Value{}
		for _, a := range nameNode.Annotations() {
			byName[a.Module()+":"+a.Name()] = a.Value()
		}
		if u8, ok := byName["typed:u8"].Uint8(); !ok || u8 != 7 {
			t.Errorf("u8 = (%v, %v)", u8, ok)
		}
		if i64, ok := byName["typed:i64"].Int64(); !ok || i64 != -42 {
			t.Errorf("i64 = (%v, %v)", i64, ok)
		}
		if b, ok := byName["typed:flag"].Bool(); !ok || !b {
			t.Errorf("flag = (%v, %v)", b, ok)
		}
		if !byName["typed:emp"].Empty() {
			t.Errorf("emp not empty: %+v", byName["typed:emp"])
		}
		if got := byName["typed:bs"].CanonicalString(); got != "active up" {
			t.Errorf("bs canonical = %q, want active up", got)
		}

		// Round-trip through XML and back to JSON.
		xmlBytes, err := tree.Serialize(datatree.FormatXML)
		if err != nil {
			t.Fatal(err)
		}
		reparsed, err := datatree.ParseModules(ctx.Modules(), datatree.FormatXML, xmlBytes)
		if err != nil {
			t.Fatalf("reparse XML: %v\nxml=%s", err, xmlBytes)
		}
		if err := reparsed.Validate(); err != nil {
			t.Fatalf("Validate reparsed XML: %v\nxml=%s", err, xmlBytes)
		}
		gotJSON2, err := reparsed.Serialize(datatree.FormatJSONIETF)
		if err != nil {
			t.Fatal(err)
		}
		if string(gotJSON2) != wantJSON {
			t.Fatalf("JSON after XML round-trip mismatch:\n got: %s\nwant: %s\nxml: %s", gotJSON2, wantJSON, xmlBytes)
		}
	})

	t.Run("foreign annotation with identity from foreign module on host element", func(t *testing.T) {
		inXML := `<top xmlns="urn:typed"><name xmlns:o="urn:other" o:foreign-id="o:blue">ok</name></top>`
		tree, err := datatree.ParseModules(ctx.Modules(), datatree.FormatXML, []byte(inXML))
		if err != nil {
			t.Fatalf("ParseModules: %v", err)
		}
		gotXML, err := tree.Serialize(datatree.FormatXML)
		if err != nil {
			t.Fatal(err)
		}
		// blue is foreign relative to element module "typed", so it must carry o:blue!
		if !strings.Contains(string(gotXML), `o:foreign-id="o:blue"`) {
			t.Fatalf("expected prefixed foreign identity in XML, got %s", gotXML)
		}
	})

	t.Run("union leafref annotation rejects non-uint8", func(t *testing.T) {
		doc := `{"typed:top":{"name":"ok","@name":{"typed:uref":"text"}}}`
		tree, err := datatree.ParseModules(ctx.Modules(), datatree.FormatJSONIETF, []byte(doc))
		if err != nil {
			t.Fatalf("ParseModules: %v", err)
		}
		if err := tree.Validate(); err == nil {
			t.Fatal("expected validation error for non-uint8 value in union{leafref,uint8} annotation")
		}
	})

	t.Run("missing instance-identifier target reported by Validate", func(t *testing.T) {
		doc := `{"typed:top":{"name":"ok","@name":{"typed:link":"/typed:top/missing"}}}`
		tree, err := datatree.ParseModules(ctx.Modules(), datatree.FormatJSONIETF, []byte(doc))
		if err != nil {
			t.Fatalf("ParseModules: %v", err)
		}
		var ve *datatree.ValidationError
		if err := tree.Validate(); !errors.As(err, &ve) {
			t.Fatalf("expected ValidationError for missing instance-identifier target, got %v", err)
		}
	})

	t.Run("type violations reported by Validate", func(t *testing.T) {
		for _, tc := range []struct {
			name, doc string
		}{
			{"uint8 overflow", `{"typed:top":{"name":"ok","@name":{"typed:u8":300}}}`},
			{"bad enum", `{"typed:top":{"name":"ok","@name":{"typed:en":"bogus"}}}`},
			{"pattern mismatch", `{"typed:top":{"name":"ok","@name":{"typed:pat":"UPPER"}}}`},
			{"bad identityref", `{"typed:top":{"name":"ok","@name":{"typed:id":"missing"}}}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tree, err := datatree.ParseModules(ctx.Modules(), datatree.FormatJSONIETF, []byte(tc.doc))
				if err != nil {
					t.Fatalf("ParseModules: %v", err)
				}
				var ve *datatree.ValidationError
				if err := tree.Validate(); !errors.As(err, &ve) {
					t.Fatalf("expected ValidationError, got %v", err)
				}
			})
		}
	})
}

func TestMetadataAnnotationLeafRefRejectedWhenUsed(t *testing.T) {
	const leafref = `leafref { path "/m:a"; }`
	for _, tc := range []struct {
		name, typedef, typ string
	}{
		{"direct", "", leafref},
		{"typedef", "typedef ref { type " + leafref + " }", "ref;"},
		{"require-instance false", "", `leafref { path "/m:a"; require-instance false; }`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := `module m {
  yang-version 1.1;
  namespace "urn:m";
  prefix m;
  import ietf-yang-metadata { prefix md; }
  ` + tc.typedef + `
  md:annotation r { type ` + tc.typ + ` }
  leaf a { type string; }
}`
			ctx := loadMetadataModules(t, []string{src}, nil)
			mod, err := ctx.Schema("m")
			if err != nil {
				t.Fatal(err)
			}
			// Unused annotation is fine.
			if _, err := datatree.Parse(mod, datatree.FormatJSONIETF, []byte(`{"m:a":"7"}`)); err != nil {
				t.Fatalf("unused leafref annotation should parse: %v", err)
			}
			// Used in JSON fails.
			if _, err := datatree.Parse(mod, datatree.FormatJSONIETF, []byte(`{"m:a":"7","@m:a":{"m:r":"7"}}`)); err == nil || !strings.Contains(err.Error(), "leafref") {
				t.Fatalf("JSON: want leafref unsupported error, got %v", err)
			}
			// Used in XML fails.
			if _, err := datatree.Parse(mod, datatree.FormatXML, []byte(`<a xmlns="urn:m" xmlns:m="urn:m" m:r="7">7</a>`)); err == nil || !strings.Contains(err.Error(), "leafref") {
				t.Fatalf("XML: want leafref unsupported error, got %v", err)
			}
		})
	}
}

func TestMetadataAnnotationXPathAttributeAxis(t *testing.T) {
	const otherSrc = `module other {
  yang-version 1.1;
  namespace "urn:other";
  prefix o;
  identity red;
}`
	const modelSrc = `module model {
  yang-version 1.1;
  namespace "urn:model";
  prefix t;
  import ietf-yang-metadata { prefix md; }
  import other { prefix o; }
  typedef flags { type bits { bit active; bit up; bit down; } }
  typedef severity { type enumeration { enum major { value 7; } } }
  identity base;
  identity red { base base; }
  md:annotation id { type identityref { base base; } }
  md:annotation link { type instance-identifier { require-instance false; } }
  md:annotation s { type severity; }
  md:annotation e { type union { type uint8; type severity; } }
  md:annotation f { type flags; }
  md:annotation u { type union { type uint8; type flags; } }
  md:annotation n { type uint8; }
  md:annotation note { type string; }
  container p {
    leaf a { type string; }
    leaf mixed { type string; }
    leaf none { type string; }
    leaf state { type string; }
    leaf hidden { type string; }
    container b { list row { key k; leaf k { type string; } } }
    leaf id { type identityref { base base; } }
    leaf gone { type string; }
    leaf st { config false; type string; }
    container v { %s leaf x { type string; } }
    leaf z { type string; %s }
  }
}`
	const doc = `<p xmlns="urn:model" xmlns:x="urn:model">` +
		`<a x:id="x:red" x:link="/x:p/x:id" x:s="major" x:e="major" x:f="up active" x:u="active" x:note="7">1</a>` +
		`<mixed x:id="x:red" x:n="8" x:note="007">2</mixed>` +
		`<none x:link="/x:p/x:gone">3</none>` +
		`<state x:link="/x:p/x:st">4</state>` +
		`<hidden x:link="/x:p/x:v/x:x">5</hidden>` +
		`<b><row><k>7</k></row></b>` +
		`<id>x:red</id><st>st</st><v><x>x</x></v><z>z</z></p>`

	exprs := []string{
		"../a/@t:id = 't:red'",
		"'t:red' = ../a/@t:id",
		"not(../a/@t:id = 't:base')",
		"../a/@t:id = ../id",
		"../a/@t:id = string(../id)",
		"derived-from(../a/@t:id, 't:base')",
		"../a/@t:link = '/t:p/t:id'",
		"deref(../a/@t:link) = ../id",
		"count(deref(../a/@t:link)) = 1",
		"count(deref(../none/@t:link)) = 0",
		"not(deref(../state/@t:link))",
		"deref(../hidden/@t:link) = 'x'",
		"enum-value(../a/@t:s) = 7",
		"enum-value(../a/@t:e) = 7",
		"bit-is-set(../a/@t:f, 'active')",
		"not(bit-is-set(../a/@t:f, 'down'))",
		"bit-is-set(../a/@t:u, 'active')",
		"../a/@t:f = 'active up'",
		"local-name(../a/@t:id) = 'id'",
		"name(../a/@t:id) = 't:id'",
		"namespace-uri(../a/@t:id) = 'urn:model'",
		"../mixed/@* = '007'",
		"not(../mixed/@* = '7')",
		"count(../a/@t:*) = 7",
		"count((../a/@t:note | ../b)/row[k = '7']) = 1",
		"../a/@t:note/.. = '1'",
		"string(..) = '123457t:redxz'",
		"not(../a/@t:note/following-sibling::*)",
		"not(../a/@t:note/preceding-sibling::*)",
	}
	for _, expr := range exprs {
		t.Run(expr, func(t *testing.T) {
			src := strings.Replace(strings.Replace(modelSrc, "%s", "", 1), "%s", `must "`+expr+`";`, 1)
			ctx := loadMetadataModules(t, []string{otherSrc, src}, nil)
			tree, err := datatree.ParseModules(ctx.Modules(), datatree.FormatXML, []byte(doc))
			if err != nil {
				t.Fatalf("ParseModules: %v", err)
			}
			if err := tree.Validate(); err != nil {
				t.Fatalf("Validate(%s): %v", expr, err)
			}
		})
	}
	t.Run("when", func(t *testing.T) {
		src := strings.Replace(strings.Replace(modelSrc, "%s", `when "not(deref(../t:hidden/@t:link))";`, 1), "%s", "", 1)
		ctx := loadMetadataModules(t, []string{otherSrc, src}, nil)
		tree, err := datatree.ParseModules(ctx.Modules(), datatree.FormatXML, []byte(doc))
		if err != nil {
			t.Fatalf("ParseModules: %v", err)
		}
		if err := tree.Validate(); err != nil {
			t.Fatalf("Validate(when): %v", err)
		}
	})
}

func TestMetadataAnnotationErrors(t *testing.T) {
	const modSrc = `module m {
  yang-version 1.1;
  namespace "urn:m";
  prefix m;
  import ietf-yang-metadata { prefix md; }
  md:annotation note { type string; }
  leaf top { type string; }
  container c {
    leaf a { type string; }
    leaf-list ll { type string; }
    container sub {}
    list l { key k; leaf k { type string; } }
  }
}`
	ctx := loadMetadataModules(t, []string{modSrc}, nil)
	mod, err := ctx.Schema("m")
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		f    datatree.Format
		doc  string
	}{
		{"unknown module json", datatree.FormatJSONIETF, `{"m:c":{"a":"1","@a":{"nope:note":"x"}}}`},
		{"unknown annotation json", datatree.FormatJSONIETF, `{"m:c":{"a":"1","@a":{"m:nope":"x"}}}`},
		{"unqualified json key", datatree.FormatJSONIETF, `{"m:c":{"a":"1","@a":{"note":"x"}}}`},
		{"duplicate json annotation member", datatree.FormatJSONIETF, `{"m:c":{"a":"1","@a":{"m:note":"x"},"@m:a":{"m:note":"y"}}}`},
		{"root @ in json", datatree.FormatJSONIETF, `{"@":{"m:note":"x"},"m:top":"t"}`},
		{"@container in json", datatree.FormatJSONIETF, `{"m:c":{"sub":{},"@sub":{"m:note":"x"}}}`},
		{"@list in json", datatree.FormatJSONIETF, `{"m:c":{"l":[{"k":"1"}],"@l":{"m:note":"x"}}}`},
		{"orphan @name json", datatree.FormatJSONIETF, `{"m:c":{"@a":{"m:note":"x"}}}`},
		{"@ll not array", datatree.FormatJSONIETF, `{"m:c":{"ll":["a"],"@ll":{"m:note":"x"}}}`},
		{"@ll too long", datatree.FormatJSONIETF, `{"m:c":{"ll":["a"],"@ll":[{"m:note":"x"},null]}}`},
		{"@ll invalid element", datatree.FormatJSONIETF, `{"m:c":{"ll":["a"],"@ll":[123]}}`},
		{"unknown xml annotation", datatree.FormatXML, `<c xmlns="urn:m" xmlns:m="urn:m"><a m:nope="x">1</a></c>`},
		{"unqualified xml attr", datatree.FormatXML, `<c xmlns="urn:m"><a foo="bar">1</a></c>`},
		{"duplicate xml attr via two prefixes", datatree.FormatXML, `<c xmlns="urn:m" xmlns:m1="urn:m" xmlns:m2="urn:m"><a m1:note="x" m2:note="y">1</a></c>`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := datatree.Parse(mod, tc.f, []byte(tc.doc)); err == nil {
				t.Fatalf("expected error for %s: %s", tc.name, tc.doc)
			}
		})
	}
}
