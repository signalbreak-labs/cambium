// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

// Decimal64 is a fixed-point YANG decimal64 value (RFC 7950 §9.3).
type Decimal64 struct {
	raw            int64
	fractionDigits uint8
}

// NewDecimal64 creates a Decimal64 from its scaled fixed-point integer and
// fraction-digits count (1..18).
func NewDecimal64(raw int64, fractionDigits uint8) Decimal64 {
	return Decimal64{raw: raw, fractionDigits: fractionDigits}
}

// Raw returns the scaled fixed-point integer representation.
func (d Decimal64) Raw() int64 { return d.raw }

// FractionDigits returns the number of fractional digits.
func (d Decimal64) FractionDigits() uint8 { return d.fractionDigits }

// String returns the RFC 7950 canonical lexical form (at least one fractional
// digit, zero rendered as "0.0").
func (d Decimal64) String() string {
	return formatDecimal64(d.raw, int(d.fractionDigits))
}

// ValueKind classifies a typed YANG leaf or leaf-list value.
type ValueKind int

// Typed YANG value kinds; ValueKindNone is the zero value for an absent or
// invalid (uninterpreted) value.
const (
	ValueKindNone ValueKind = iota
	ValueInt8
	ValueInt16
	ValueInt32
	ValueInt64
	ValueUint8
	ValueUint16
	ValueUint32
	ValueUint64
	ValueDecimal64
	ValueBool
	ValueEmpty
	ValueStr
	ValueBinary
	ValueEnum
	ValueBits
	ValueIdentityref
	ValueInstanceIdentifier
)

// String returns the canonical YANG type name for k.
func (k ValueKind) String() string {
	switch k {
	case ValueKindNone:
		return "none"
	case ValueInt8:
		return "int8"
	case ValueInt16:
		return "int16"
	case ValueInt32:
		return "int32"
	case ValueInt64:
		return "int64"
	case ValueUint8:
		return "uint8"
	case ValueUint16:
		return "uint16"
	case ValueUint32:
		return "uint32"
	case ValueUint64:
		return "uint64"
	case ValueDecimal64:
		return "decimal64"
	case ValueBool:
		return "boolean"
	case ValueEmpty:
		return "empty"
	case ValueStr:
		return "string"
	case ValueBinary:
		return "binary"
	case ValueEnum:
		return "enumeration"
	case ValueBits:
		return "bits"
	case ValueIdentityref:
		return "identityref"
	case ValueInstanceIdentifier:
		return "instance-identifier"
	default:
		return fmt.Sprintf("ValueKind(%d)", int(k))
	}
}

// Value is a format-neutral, typed YANG leaf or leaf-list value.
//
// Valid parsed values always have Kind() != ValueKindNone and IsValid() == true.
// Values that fail lexical or type parsing during Parse are retained as
// ValueKindNone with their original input metadata so Validate reports them.
type Value struct {
	kind    ValueKind
	i64     int64            // signed integers, enum numeric value
	u64     uint64           // unsigned integers
	str     string           // string, enum name, canonical bits, binary base64, qualified identityref, canonical instance-identifier
	b       []byte           // decoded binary bytes
	dec     Decimal64        // decimal64
	id      cambium.Identity // identityref
	boolean bool             // boolean
	invalid *invalidValue    // non-nil only when kind == ValueKindNone for an invalid parsed value
}

// rawWireKind classifies the source wire shape of a leaf value at parse time so
// Validate can enforce RFC 7951 JSON type rules without retaining JSON tokens on
// valid values.
type rawWireKind uint8

const (
	rawText rawWireKind = iota
	rawJSONString
	rawJSONNumber
	rawJSONBool
	rawJSONEmpty
	rawJSONNull
	rawJSONOther
)

type rawInput struct {
	wire    rawWireKind
	text    string
	jsonRaw string
}

type invalidValue struct {
	wire    rawWireKind
	text    string
	jsonRaw string
}

func invalidFromInput(in rawInput) Value {
	inv := invalidValue(in)
	return Value{kind: ValueKindNone, invalid: &inv}
}

// Kind returns the value kind.
func (v Value) Kind() ValueKind { return v.kind }

// IsValid reports whether v holds a parsed valid YANG value.
func (v Value) IsValid() bool { return v.kind != ValueKindNone }

// Int8 returns the int8 value, if any.
func (v Value) Int8() (int8, bool) {
	if v.kind != ValueInt8 {
		return 0, false
	}
	return int8(v.i64), true // #nosec G115 -- kind==ValueInt8 guarantees i64 fits int8
}

// Int16 returns the int16 value, if any.
func (v Value) Int16() (int16, bool) {
	if v.kind != ValueInt16 {
		return 0, false
	}
	return int16(v.i64), true // #nosec G115 -- kind==ValueInt16 guarantees i64 fits int16
}

// Int32 returns the int32 value, if any.
func (v Value) Int32() (int32, bool) {
	if v.kind != ValueInt32 {
		return 0, false
	}
	return int32(v.i64), true // #nosec G115 -- kind==ValueInt32 guarantees i64 fits int32
}

// Int64 returns the int64 value, if any.
func (v Value) Int64() (int64, bool) {
	if v.kind != ValueInt64 {
		return 0, false
	}
	return v.i64, true
}

// Uint8 returns the uint8 value, if any.
func (v Value) Uint8() (uint8, bool) {
	if v.kind != ValueUint8 {
		return 0, false
	}
	return uint8(v.u64), true // #nosec G115 -- kind==ValueUint8 guarantees u64 fits uint8
}

// Uint16 returns the uint16 value, if any.
func (v Value) Uint16() (uint16, bool) {
	if v.kind != ValueUint16 {
		return 0, false
	}
	return uint16(v.u64), true // #nosec G115 -- kind==ValueUint16 guarantees u64 fits uint16
}

// Uint32 returns the uint32 value, if any.
func (v Value) Uint32() (uint32, bool) {
	if v.kind != ValueUint32 {
		return 0, false
	}
	return uint32(v.u64), true // #nosec G115 -- kind==ValueUint32 guarantees u64 fits uint32
}

// Uint64 returns the uint64 value, if any.
func (v Value) Uint64() (uint64, bool) {
	if v.kind != ValueUint64 {
		return 0, false
	}
	return v.u64, true
}

// Decimal64 returns the decimal64 value, if any.
func (v Value) Decimal64() (Decimal64, bool) {
	if v.kind != ValueDecimal64 {
		return Decimal64{}, false
	}
	return v.dec, true
}

// Bool returns the boolean value and whether v is a boolean.
func (v Value) Bool() (val, ok bool) {
	if v.kind != ValueBool {
		return false, false
	}
	return v.boolean, true
}

// Empty reports whether v is a YANG empty value.
func (v Value) Empty() bool { return v.kind == ValueEmpty }

// Str returns the string value, if v is a plain string.
func (v Value) Str() (string, bool) {
	if v.kind != ValueStr {
		return "", false
	}
	return v.str, true
}

// Binary returns a copy of the decoded binary bytes, if v is binary.
func (v Value) Binary() ([]byte, bool) {
	if v.kind != ValueBinary {
		return nil, false
	}
	return bytes.Clone(v.b), true
}

// Enum returns the enumeration member name, if v is an enumeration.
func (v Value) Enum() (string, bool) {
	if v.kind != ValueEnum {
		return "", false
	}
	return v.str, true
}

// Bits returns a copy of the canonical position-ordered bit names, if v is bits.
func (v Value) Bits() ([]string, bool) {
	if v.kind != ValueBits {
		return nil, false
	}
	if v.str == "" {
		return []string{}, true
	}
	return strings.Split(v.str, " "), true
}

// Identityref returns the module-qualified identityref ("module:name"), if v is an identityref.
func (v Value) Identityref() (string, bool) {
	if v.kind != ValueIdentityref {
		return "", false
	}
	return v.str, true
}

// Identity returns the resolved schema identity handle, if v is an identityref.
func (v Value) Identity() (cambium.Identity, bool) {
	if v.kind != ValueIdentityref {
		return cambium.Identity{}, false
	}
	return v.id, true
}

// InstanceIdentifier returns the canonical JSON_IETF path, if v is an instance-identifier.
func (v Value) InstanceIdentifier() (string, bool) {
	if v.kind != ValueInstanceIdentifier {
		return "", false
	}
	return v.str, true
}

// CanonicalString returns the format-neutral RFC 7950 canonical lexical form of v.
// Identityrefs always include their defining module name ("module:name"), empty
// returns "", and invalid values return their original text (or raw JSON if no
// decoded text exists).
func (v Value) CanonicalString() string {
	switch v.kind {
	case ValueInt8, ValueInt16, ValueInt32, ValueInt64:
		return strconv.FormatInt(v.i64, 10)
	case ValueUint8, ValueUint16, ValueUint32, ValueUint64:
		return strconv.FormatUint(v.u64, 10)
	case ValueDecimal64:
		return v.dec.String()
	case ValueBool:
		return strconv.FormatBool(v.boolean)
	case ValueEmpty:
		return ""
	case ValueStr, ValueBinary, ValueBits, ValueEnum, ValueIdentityref, ValueInstanceIdentifier:
		return v.str
	case ValueKindNone:
		if v.invalid == nil {
			return ""
		}
		if v.invalid.text != "" || v.invalid.wire == rawText || v.invalid.wire == rawJSONString || v.invalid.wire == rawJSONEmpty {
			return v.invalid.text
		}
		return v.invalid.jsonRaw
	default:
		return ""
	}
}

// Equal reports whether v and other represent the same neutral typed value.
func (v Value) Equal(other Value) bool {
	if v.kind != other.kind {
		return false
	}
	switch v.kind {
	case ValueKindNone:
		if v.invalid == nil || other.invalid == nil {
			return v.invalid == other.invalid
		}
		return *v.invalid == *other.invalid
	case ValueInt8, ValueInt16, ValueInt32, ValueInt64:
		return v.i64 == other.i64
	case ValueUint8, ValueUint16, ValueUint32, ValueUint64:
		return v.u64 == other.u64
	case ValueDecimal64:
		return v.dec == other.dec
	case ValueBool:
		return v.boolean == other.boolean
	case ValueEmpty:
		return true
	case ValueStr, ValueBits, ValueInstanceIdentifier:
		return v.str == other.str
	case ValueEnum:
		return v.str == other.str && v.i64 == other.i64
	case ValueBinary:
		return bytes.Equal(v.b, other.b)
	case ValueIdentityref:
		return v.id == other.id
	default:
		return false
	}
}

func intValueKind(kind cambium.IntKind) ValueKind {
	switch kind {
	case cambium.IntKindI8:
		return ValueInt8
	case cambium.IntKindI16:
		return ValueInt16
	case cambium.IntKindI32:
		return ValueInt32
	case cambium.IntKindI64:
		return ValueInt64
	case cambium.IntKindU8:
		return ValueUint8
	case cambium.IntKindU16:
		return ValueUint16
	case cambium.IntKindU32:
		return ValueUint32
	case cambium.IntKindU64:
		return ValueUint64
	default:
		return ValueKindNone
	}
}

func intBitSize(kind cambium.IntKind) int {
	switch kind {
	case cambium.IntKindI8, cambium.IntKindU8:
		return 8
	case cambium.IntKindI16, cambium.IntKindU16:
		return 16
	case cambium.IntKindI32, cambium.IntKindU32:
		return 32
	default:
		return 64
	}
}

// parseYANGInt parses s as an exact-width integer of kind, accepting leading
// '+' and zeros (and normalizing "-0" to 0) when strictJSON is false. When
// strictJSON is true, s must already be a valid RFC 8259 integer token.
func parseYANGInt(s string, kind cambium.IntKind, strictJSON bool) (Value, bool) {
	if s == "" || len(s) > maxNumericLexicalLen {
		return Value{}, false
	}
	if strictJSON {
		if !jsonIntegerNumberLexical.MatchString(s) {
			return Value{}, false
		}
		if s == "-0" {
			s = "0"
		}
	} else {
		neg := false
		digits := s
		switch digits[0] {
		case '-':
			neg, digits = true, digits[1:]
		case '+':
			digits = digits[1:]
		}
		if digits == "" {
			return Value{}, false
		}
		for i := range len(digits) {
			if digits[i] < '0' || digits[i] > '9' {
				return Value{}, false
			}
		}
		digits = strings.TrimLeft(digits, "0")
		if digits == "" {
			s = "0"
		} else if neg {
			s = "-" + digits
		} else {
			s = digits
		}
	}
	vk := intValueKind(kind)
	if vk == ValueKindNone {
		return Value{}, false
	}
	bits := intBitSize(kind)
	if unsignedIntKind(kind) {
		u, err := strconv.ParseUint(s, 10, bits)
		if err != nil {
			return Value{}, false
		}
		return Value{kind: vk, u64: u}, true
	}
	i, err := strconv.ParseInt(s, 10, bits)
	if err != nil {
		return Value{}, false
	}
	return Value{kind: vk, i64: i}, true
}

// encodeJSONString renders s as a JSON string literal (including quotes),
// matching libyang's json_print_string and codegen's cambiumJSONEscape:
// named escapes only for ", \, \r, and \t; every other ASCII control (and DEL)
// is \uXXXX with uppercase hex; multi-byte UTF-8 and <, >, & pass through verbatim.
func encodeJSONString(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, c := range s {
		switch c {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if c < 0x20 || c == 0x7f {
				fmt.Fprintf(&b, `\u%04X`, c)
			} else {
				b.WriteRune(c)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// encodeLeafJSON encodes a neutral leafValue to its RFC 7951 JSON_IETF token.
func encodeLeafJSON(v leafValue, sn cambium.SchemaNodeRef) []byte {
	var m cambium.Module
	var ti cambium.TypeInfo
	var hasType bool
	if sn != (cambium.SchemaNodeRef{}) {
		m = sn.Module()
		ti, hasType = sn.LeafType()
	}
	return encodeTypedJSON(v, m, ti, hasType)
}

func encodeTypedJSON(v leafValue, m cambium.Module, ti cambium.TypeInfo, hasType bool) []byte {
	if jt := v.details().jsonText; jt != "" {
		return []byte(encodeJSONString(jt))
	}
	val := v.val
	switch val.kind {
	case ValueInt8, ValueInt16, ValueInt32:
		return strconv.AppendInt(nil, val.i64, 10)
	case ValueInt64:
		return []byte(`"` + strconv.FormatInt(val.i64, 10) + `"`)
	case ValueUint8, ValueUint16, ValueUint32:
		return strconv.AppendUint(nil, val.u64, 10)
	case ValueUint64:
		return []byte(`"` + strconv.FormatUint(val.u64, 10) + `"`)
	case ValueDecimal64:
		return []byte(`"` + val.dec.String() + `"`)
	case ValueBool:
		if val.boolean {
			return []byte("true")
		}
		return []byte("false")
	case ValueEmpty:
		return []byte("[null]")
	case ValueIdentityref:
		return []byte(encodeJSONString(identityText(val.id, m)))
	case ValueStr, ValueBinary, ValueBits, ValueEnum, ValueInstanceIdentifier:
		return []byte(encodeJSONString(val.str))
	case ValueKindNone:
		inv := val.invalid
		if inv == nil {
			return nil
		}
		if inv.jsonRaw != "" {
			return []byte(inv.jsonRaw)
		}
		if hasType {
			resolved := realType(ti)
			if r, ok := resolved.Resolved().(cambium.ResolvedInt); ok && !integerJSONQuoted(r.Kind) {
				s := strings.TrimSpace(inv.text)
				if jsonIntegerNumberLexical.MatchString(s) {
					return []byte(s)
				}
			}
		}
		return []byte(encodeJSONString(inv.text))
	default:
		return nil
	}
}
