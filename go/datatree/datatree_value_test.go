// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
	"github.com/signalbreak-labs/cambium/go/datatree"
)

const neutralValueSchema = `module nv {
  yang-version 1.1;
  namespace "urn:nv";
  prefix nv;
  identity base;
  identity alpha { base base; }
  container top {
    leaf i8  { type int8; }
    leaf i16 { type int16; }
    leaf i32 { type int32; }
    leaf i64 { type int64; }
    leaf u8  { type uint8; }
    leaf u16 { type uint16; }
    leaf u32 { type uint32; }
    leaf u64 { type uint64; }
    leaf d2  { type decimal64 { fraction-digits 2; } }
    leaf b   { type boolean; }
    leaf e   { type empty; }
    leaf s   { type string; }
    leaf bin { type binary; }
    leaf en  { type enumeration { enum one { value 1; } enum two { value 2; } } }
    leaf bt  { type bits { bit hi { position 9; } bit lo { position 0; } bit mid { position 3; } } }
    leaf bt0 { type bits { bit a; bit b; } }
    leaf id  { type identityref { base base; } }
    leaf ii  { type instance-identifier { require-instance false; } }
    leaf un  { type union { type uint8; type identityref { base base; } type string; } }
    leaf lr  { type leafref { path "../u16"; } }
    leaf-list ll { ordered-by user; type uint8; }
  }
}`

func TestNeutralValueKindsAndCrossFormatEquality(t *testing.T) {
	mod := loadModSrc(t, neutralValueSchema, "nv")
	jsonDoc := `{"nv:top":{` +
		`"i8":-8,"i16":-16,"i32":-32,"i64":"-64",` +
		`"u8":8,"u16":16,"u32":32,"u64":"64",` +
		`"d2":"45.50","b":true,"e":[null],"s":"hello",` +
		`"bin":"AAE=","en":"two","bt":"hi lo","bt0":"",` +
		`"id":"alpha","ii":"/nv:top/s",` +
		`"un":7,"lr":16,"ll":[3,1,2]}}`
	xmlDoc := `<top xmlns="urn:nv">` +
		`<i8>-8</i8><i16>-16</i16><i32>-32</i32><i64>-64</i64>` +
		`<u8>8</u8><u16>16</u16><u32>32</u32><u64>64</u64>` +
		`<d2>45.50</d2><b>true</b><e/><s>hello</s>` +
		`<bin>AAE=</bin><en>two</en><bt>hi lo</bt><bt0></bt0>` +
		`<id>alpha</id><ii xmlns:nv="urn:nv">/nv:top/nv:s</ii>` +
		`<un>7</un><lr>16</lr><ll>3</ll><ll>1</ll><ll>2</ll></top>`

	jt, err := datatree.Parse(mod, datatree.FormatJSONIETF, []byte(jsonDoc))
	if err != nil {
		t.Fatalf("Parse JSON: %v", err)
	}
	xt, err := datatree.Parse(mod, datatree.FormatXML, []byte(xmlDoc))
	if err != nil {
		t.Fatalf("Parse XML: %v", err)
	}

	check := func(name string, wantKind datatree.ValueKind, wantCanon string, assertFn func(t *testing.T, v datatree.Value)) {
		t.Run(name, func(t *testing.T) {
			jn, ok := jt.Find("/top/" + name)
			if !ok {
				t.Fatalf("JSON Find /top/%s failed", name)
			}
			xn, ok := xt.Find("/top/" + name)
			if !ok {
				t.Fatalf("XML Find /top/%s failed", name)
			}
			jv, jok := jn.Value()
			xv, xok := xn.Value()
			if !jok || !xok {
				t.Fatalf("Value ok = (%v, %v), want (true, true)", jok, xok)
			}
			if !jv.IsValid() || !xv.IsValid() {
				t.Fatalf("IsValid = (%v, %v), want true", jv.IsValid(), xv.IsValid())
			}
			if jv.Kind() != wantKind {
				t.Fatalf("Kind = %v (%s), want %v (%s)", jv.Kind(), jv.Kind().String(), wantKind, wantKind.String())
			}
			if !jv.Equal(xv) {
				t.Fatalf("JSON value %q != XML value %q", jv.CanonicalString(), xv.CanonicalString())
			}
			if got := jv.CanonicalString(); got != wantCanon {
				t.Fatalf("CanonicalString = %q, want %q", got, wantCanon)
			}
			if jv.Kind().String() == "" || jv.Kind().String() == "unknown" {
				t.Fatalf("unexpected Kind.String() = %q", jv.Kind().String())
			}
			assertFn(t, jv)
		})
	}

	check("i8", datatree.ValueInt8, "-8", func(t *testing.T, v datatree.Value) {
		if x, ok := v.Int8(); !ok || x != -8 {
			t.Fatalf("Int8 = (%v, %v)", x, ok)
		}
		if _, ok := v.Int16(); ok {
			t.Fatal("wrong accessor Int16 returned true")
		}
	})
	check("i16", datatree.ValueInt16, "-16", func(t *testing.T, v datatree.Value) {
		if x, ok := v.Int16(); !ok || x != -16 {
			t.Fatalf("Int16 = (%v, %v)", x, ok)
		}
	})
	check("i32", datatree.ValueInt32, "-32", func(t *testing.T, v datatree.Value) {
		if x, ok := v.Int32(); !ok || x != -32 {
			t.Fatalf("Int32 = (%v, %v)", x, ok)
		}
	})
	check("i64", datatree.ValueInt64, "-64", func(t *testing.T, v datatree.Value) {
		if x, ok := v.Int64(); !ok || x != -64 {
			t.Fatalf("Int64 = (%v, %v)", x, ok)
		}
	})
	check("u8", datatree.ValueUint8, "8", func(t *testing.T, v datatree.Value) {
		if x, ok := v.Uint8(); !ok || x != 8 {
			t.Fatalf("Uint8 = (%v, %v)", x, ok)
		}
		if _, ok := v.Uint16(); ok {
			t.Fatal("wrong accessor Uint16 returned true")
		}
	})
	check("u16", datatree.ValueUint16, "16", func(t *testing.T, v datatree.Value) {
		if x, ok := v.Uint16(); !ok || x != 16 {
			t.Fatalf("Uint16 = (%v, %v)", x, ok)
		}
	})
	check("u32", datatree.ValueUint32, "32", func(t *testing.T, v datatree.Value) {
		if x, ok := v.Uint32(); !ok || x != 32 {
			t.Fatalf("Uint32 = (%v, %v)", x, ok)
		}
	})
	check("u64", datatree.ValueUint64, "64", func(t *testing.T, v datatree.Value) {
		if x, ok := v.Uint64(); !ok || x != 64 {
			t.Fatalf("Uint64 = (%v, %v)", x, ok)
		}
	})
	check("d2", datatree.ValueDecimal64, "45.5", func(t *testing.T, v datatree.Value) {
		d, ok := v.Decimal64()
		if !ok || d.Raw() != 4550 || d.FractionDigits() != 2 || d.String() != "45.5" {
			t.Fatalf("Decimal64 = (%+v, %v)", d, ok)
		}
	})
	check("b", datatree.ValueBool, "true", func(t *testing.T, v datatree.Value) {
		if x, ok := v.Bool(); !ok || !x {
			t.Fatalf("Bool = (%v, %v)", x, ok)
		}
	})
	check("e", datatree.ValueEmpty, "", func(t *testing.T, v datatree.Value) {
		if !v.Empty() {
			t.Fatal("Empty = false")
		}
	})
	check("s", datatree.ValueStr, "hello", func(t *testing.T, v datatree.Value) {
		if x, ok := v.Str(); !ok || x != "hello" {
			t.Fatalf("Str = (%q, %v)", x, ok)
		}
	})
	check("bin", datatree.ValueBinary, "AAE=", func(t *testing.T, v datatree.Value) {
		got, ok := v.Binary()
		if !ok || !bytes.Equal(got, []byte{0x00, 0x01}) {
			t.Fatalf("Binary = (%v, %v)", got, ok)
		}
		got[0] = 0xff
		again, _ := v.Binary()
		if again[0] != 0x00 {
			t.Fatal("mutating Binary() slice mutated the tree value")
		}
	})
	check("en", datatree.ValueEnum, "two", func(t *testing.T, v datatree.Value) {
		if x, ok := v.Enum(); !ok || x != "two" {
			t.Fatalf("Enum = (%q, %v)", x, ok)
		}
	})
	check("bt", datatree.ValueBits, "lo hi", func(t *testing.T, v datatree.Value) {
		got, ok := v.Bits()
		if !ok || strings.Join(got, ",") != "lo,hi" {
			t.Fatalf("Bits = (%v, %v)", got, ok)
		}
		got[0] = "tampered"
		again, _ := v.Bits()
		if again[0] != "lo" {
			t.Fatal("mutating Bits() slice mutated the tree value")
		}
	})
	check("bt0", datatree.ValueBits, "", func(t *testing.T, v datatree.Value) {
		got, ok := v.Bits()
		if !ok || len(got) != 0 {
			t.Fatalf("Bits(empty) = (%v, %v)", got, ok)
		}
	})
	check("id", datatree.ValueIdentityref, "nv:alpha", func(t *testing.T, v datatree.Value) {
		if x, ok := v.Identityref(); !ok || x != "nv:alpha" {
			t.Fatalf("Identityref = (%q, %v)", x, ok)
		}
		id, ok := v.Identity()
		if !ok || id == (cambium.Identity{}) || id.Name() != "alpha" || id.Module().Name() != "nv" {
			t.Fatalf("Identity = (%+v, %v)", id, ok)
		}
	})
	check("ii", datatree.ValueInstanceIdentifier, "/nv:top/s", func(t *testing.T, v datatree.Value) {
		if x, ok := v.InstanceIdentifier(); !ok || x != "/nv:top/s" {
			t.Fatalf("InstanceIdentifier = (%q, %v)", x, ok)
		}
	})
	check("un", datatree.ValueUint8, "7", func(t *testing.T, v datatree.Value) {
		if x, ok := v.Uint8(); !ok || x != 7 {
			t.Fatalf("union Uint8 = (%v, %v)", x, ok)
		}
	})
	check("lr", datatree.ValueUint16, "16", func(t *testing.T, v datatree.Value) {
		if x, ok := v.Uint16(); !ok || x != 16 {
			t.Fatalf("leafref Uint16 = (%v, %v)", x, ok)
		}
	})

	// Non-leaf Value() and non-leaf-list Values()
	top, _ := jt.Find("/top")
	if _, ok := top.Value(); ok {
		t.Fatal("container Value() should return false")
	}
	if vals := top.Values(); vals != nil {
		t.Fatalf("container Values() = %v, want nil", vals)
	}
	ll, _ := jt.Find("/top/ll")
	vals := ll.Values()
	if len(vals) != 3 {
		t.Fatalf("leaf-list Values() len = %d, want 3", len(vals))
	}
	for i, want := range []uint8{3, 1, 2} {
		if x, ok := vals[i].Uint8(); !ok || x != want {
			t.Fatalf("ll[%d] = (%v, %v), want %d", i, x, ok, want)
		}
	}
	if _, ok := ll.Value(); ok {
		t.Fatal("leaf-list Value() should return false")
	}
}

func TestNeutralValueInvalidAndOutOfWidth(t *testing.T) {
	mod := loadModSrc(t, neutralValueSchema, "nv")
	tree, err := datatree.Parse(mod, datatree.FormatJSONIETF, []byte(`{"nv:top":{"u8":256,"i8":-129}}`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	for _, leaf := range []struct {
		name, want string
	}{
		{"u8", "256"},
		{"i8", "-129"},
	} {
		nd, _ := tree.Find("/top/" + leaf.name)
		v, ok := nd.Value()
		if !ok {
			t.Fatalf("%s Value ok = false", leaf.name)
		}
		if v.Kind() != datatree.ValueKindNone || v.IsValid() {
			t.Fatalf("%s got kind=%v valid=%v, want ValueKindNone/invalid", leaf.name, v.Kind(), v.IsValid())
		}
		if got := v.CanonicalString(); got != leaf.want {
			t.Fatalf("%s CanonicalString = %q, want %q", leaf.name, got, leaf.want)
		}
	}
	if err := tree.Validate(); err == nil {
		t.Fatal("Validate accepted out-of-width integers")
	}
}

func TestNeutralValueUnionMemberResolution(t *testing.T) {
	mod := loadModSrc(t, neutralValueSchema, "nv")
	for _, tc := range []struct {
		in   string
		kind datatree.ValueKind
	}{
		{`"alpha"`, datatree.ValueIdentityref},
		{`"7"`, datatree.ValueStr},
		{`7`, datatree.ValueUint8},
		{`256`, datatree.ValueKindNone},
	} {
		tree, err := datatree.Parse(mod, datatree.FormatJSONIETF, []byte(`{"nv:top":{"un":`+tc.in+`}}`))
		if err != nil {
			t.Fatalf("Parse(%s): %v", tc.in, err)
		}
		nd, _ := tree.Find("/top/un")
		v, _ := nd.Value()
		if v.Kind() != tc.kind {
			t.Errorf("un=%s: got kind %v, want %v", tc.in, v.Kind(), tc.kind)
		}
	}
}

func TestDecimal64AndValueKindString(t *testing.T) {
	d := datatree.NewDecimal64(-105, 2)
	if d.Raw() != -105 || d.FractionDigits() != 2 || d.String() != "-1.05" {
		t.Fatalf("Decimal64 = %+v (%q)", d, d.String())
	}
	if got := datatree.ValueKindNone.String(); got != "none" {
		t.Fatalf("ValueKindNone.String() = %q, want \"none\"", got)
	}
	if got := datatree.ValueDecimal64.String(); got != "decimal64" {
		t.Fatalf("ValueDecimal64.String() = %q, want \"decimal64\"", got)
	}
}

func TestJSONIETFControlAndUnicodeEscaping(t *testing.T) {
	const schema = `module esc {
  yang-version 1.1;
  namespace "urn:esc";
  prefix e;
  container top {
    leaf with-control { type string; }
    leaf with-quote { type string; }
    leaf with-backslash { type string; }
    leaf french { type string; }
    leaf emoji { type string; }
    leaf greek { type string; }
    leaf more-ctrl { type string; }
  }
}`
	mod := loadModSrc(t, schema, "esc")
	xmlIn := "<top xmlns=\"urn:esc\">" +
		"<with-control>line1\nline2\tend</with-control>" +
		"<with-quote>say \"hello\"</with-quote>" +
		"<with-backslash>C:\\path</with-backslash>" +
		"<french>café</french>" +
		"<emoji>🚀</emoji>" +
		"<greek>αβγ</greek>" +
		"<more-ctrl>a&#13;b&lt;&gt;&amp;</more-ctrl>" +
		"</top>"
	wantXMLToJSON := `{"esc:top":{"with-control":"line1\u000Aline2\tend","with-quote":"say \"hello\"","with-backslash":"C:\\path","french":"café","emoji":"🚀","greek":"αβγ","more-ctrl":"a\rb<>&"}}`

	xt, err := datatree.Parse(mod, datatree.FormatXML, []byte(xmlIn))
	if err != nil {
		t.Fatalf("Parse XML: %v", err)
	}
	gotXMLToJSON, err := xt.Serialize(datatree.FormatJSONIETF)
	if err != nil {
		t.Fatalf("Serialize JSON from XML: %v", err)
	}
	if string(gotXMLToJSON) != wantXMLToJSON {
		t.Fatalf("XML->JSON:\n got: %s\nwant: %s", gotXMLToJSON, wantXMLToJSON)
	}

	// JSON input allows ASCII control characters forbidden in XML 1.0 (\b, \f, \x1f, \x7f).
	jsonIn := `{"esc:top":{"with-control":"line1\nline2\tend","more-ctrl":"a\rb\bc\fd\u001fe\u007f<>&"}}`
	wantJSON := `{"esc:top":{"with-control":"line1\u000Aline2\tend","more-ctrl":"a\rb\u0008c\u000Cd\u001Fe\u007F<>&"}}`
	jt, err := datatree.Parse(mod, datatree.FormatJSONIETF, []byte(jsonIn))
	if err != nil {
		t.Fatalf("Parse JSON: %v", err)
	}
	gotJSONToJSON, err := jt.Serialize(datatree.FormatJSONIETF)
	if err != nil {
		t.Fatalf("Serialize JSON from JSON: %v", err)
	}
	if string(gotJSONToJSON) != wantJSON {
		t.Fatalf("JSON->JSON:\n got: %s\nwant: %s", gotJSONToJSON, wantJSON)
	}
}
