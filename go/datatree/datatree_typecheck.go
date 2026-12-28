// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"encoding/base64"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

// intImplicitBounds is the inclusive range each integer base type permits before
// any explicit range restriction, as decimal text (uint64's max exceeds int64,
// so bounds are compared with math/big).
var intImplicitBounds = map[cambium.IntKind][2]string{
	cambium.IntKindI8:  {"-128", "127"},
	cambium.IntKindI16: {"-32768", "32767"},
	cambium.IntKindI32: {"-2147483648", "2147483647"},
	cambium.IntKindI64: {"-9223372036854775808", "9223372036854775807"},
	cambium.IntKindU8:  {"0", "255"},
	cambium.IntKindU16: {"0", "65535"},
	cambium.IntKindU32: {"0", "4294967295"},
	cambium.IntKindU64: {"0", "18446744073709551615"},
}

// validateValue checks one leaf value against its type and appends any violations.
// Reading the value has found the identity, instance-identifier, union member, or
// neutral typed Value (see valueReader).
func validateValue(t *leafType, v leafValue, path string, strict bool, out *[]string) error {
	switch about := v.details(); {
	case about.member != nil:
		if strict {
			return checkUnenforcedPatterns(about.member.TypeInfo, path)
		}
		return nil
	case v.isIdentity() || about.path != nil:
		return nil
	case v.val.IsValid():
		return validateValueConstraints(t.TypeInfo, v.val, path, strict, out)
	case t.members != nil:
		*out = append(*out, fmt.Sprintf("%s: %s matches no union member type", path, invalidDisplay(v.val)))
		return nil
	}
	inv := v.val.invalid
	if inv == nil {
		return nil
	}
	switch t.Base() {
	case cambium.BaseTypeIdentityRef:
		if !isStringLikeWire(inv.wire) {
			*out = append(*out, fmt.Sprintf("%s: expected a JSON string", path))
		} else {
			*out = append(*out, fmt.Sprintf("%s: %q is not an identity derived from the required base identity", path, inv.text))
		}
		return nil
	case cambium.BaseTypeInstanceIdentifier:
		if !isStringLikeWire(inv.wire) {
			*out = append(*out, fmt.Sprintf("%s: expected a JSON string", path))
		} else {
			*out = append(*out, fmt.Sprintf("%s: %q is not a valid instance-identifier", path, inv.text))
		}
		return nil
	}
	return validateInvalidValue(t.TypeInfo, inv, path, out)
}

func isStringLikeWire(wire rawWireKind) bool {
	return wire == rawText || wire == rawJSONString
}

func invalidDisplay(val Value) string {
	if val.invalid == nil {
		return ""
	}
	if isStringLikeWire(val.invalid.wire) {
		return strconv.Quote(val.invalid.text)
	}
	return val.invalid.jsonRaw
}

func checkUnenforcedPatterns(ti cambium.TypeInfo, path string) error {
	if r, ok := ti.Resolved().(cambium.ResolvedString); ok && len(r.Unenforced) > 0 {
		return fmt.Errorf("%w: %s: string type has %d unenforced pattern(s)", ErrUnsupportedValidation, path, len(r.Unenforced))
	}
	return nil
}

// validateValueConstraints enforces type restrictions (length, pattern, range)
// on a parsed valid neutral Value. Shared by union member matching and Validate.
func validateValueConstraints(ti cambium.TypeInfo, val Value, path string, strict bool, out *[]string) error {
	switch r := ti.Resolved().(type) {
	case cambium.ResolvedString:
		if strict && len(r.Unenforced) > 0 {
			return fmt.Errorf("%w: %s: string type has %d unenforced pattern(s)", ErrUnsupportedValidation, path, len(r.Unenforced))
		}
		checkLengthRanges(int64(utf8.RuneCountInString(val.str)), r.Length, path, out)
		return checkPatterns(val.str, r.Patterns, path, out)
	case cambium.ResolvedInt:
		if len(r.Range) == 0 {
			return nil
		}
		var n *big.Int
		if unsignedIntKind(r.Kind) {
			n = new(big.Int).SetUint64(val.u64)
		} else {
			n = big.NewInt(val.i64)
		}
		if !intInRanges(n, r.Range) {
			*out = append(*out, fmt.Sprintf("%s: %s is outside the permitted range", path, n.String()))
		}
	case cambium.ResolvedDecimal64:
		if len(r.Range) == 0 {
			return nil
		}
		if dv, ok := new(big.Rat).SetString(val.dec.String()); ok && !ratInRanges(dv, r.Range) {
			*out = append(*out, fmt.Sprintf("%s: %s is outside the permitted range", path, val.dec.String()))
		}
	case cambium.ResolvedBinary:
		checkLengthRanges(int64(len(val.b)), r.Length, path, out)
	}
	return nil
}

// validateInvalidValue reports the type/shape violation for a value whose
// non-union, non-identityref, non-instance-identifier parse produced ValueKindNone.
func validateInvalidValue(ti cambium.TypeInfo, inv *invalidValue, path string, out *[]string) error {
	switch r := ti.Resolved().(type) {
	case cambium.ResolvedString:
		if !isStringLikeWire(inv.wire) {
			*out = append(*out, fmt.Sprintf("%s: expected a JSON string", path))
			return nil
		}
		checkLengthRanges(int64(utf8.RuneCountInString(inv.text)), r.Length, path, out)
		return checkPatterns(inv.text, r.Patterns, path, out)
	case cambium.ResolvedInt:
		if inv.wire != rawText {
			if integerJSONQuoted(r.Kind) && inv.wire != rawJSONString {
				*out = append(*out, fmt.Sprintf("%s: expected an integer JSON string", path))
				return nil
			}
			if !integerJSONQuoted(r.Kind) && inv.wire != rawJSONNumber {
				*out = append(*out, fmt.Sprintf("%s: expected an integer JSON number", path))
				return nil
			}
		}
		text := inv.text
		if inv.wire == rawText {
			text = strings.TrimSpace(text)
		} else if !integerJSONQuoted(r.Kind) && !jsonIntegerNumberLexical.MatchString(text) {
			*out = append(*out, fmt.Sprintf("%s: expected an integer JSON number", path))
			return nil
		}
		if len(text) > maxNumericLexicalLen {
			*out = append(*out, fmt.Sprintf("%s: integer value is longer than %d characters", path, maxNumericLexicalLen))
			return nil
		}
		v, ok := new(big.Int).SetString(text, 10)
		if !ok {
			*out = append(*out, fmt.Sprintf("%s: %q is not a valid integer", path, text))
			return nil
		}
		checkIntImplicit(v, r.Kind, path, out)
		if len(r.Range) > 0 && !intInRanges(v, r.Range) {
			*out = append(*out, fmt.Sprintf("%s: %s is outside the permitted range", path, v.String()))
		}
	case cambium.ResolvedDecimal64:
		if !isStringLikeWire(inv.wire) {
			*out = append(*out, fmt.Sprintf("%s: decimal64 must be a JSON string", path))
			return nil
		}
		checkDecimal(inv.text, r, path, out)
	case cambium.ResolvedBoolean:
		*out = append(*out, fmt.Sprintf("%s: expected true or false", path))
	case cambium.ResolvedEmpty:
		*out = append(*out, fmt.Sprintf("%s: empty leaf must be encoded as [null]", path))
	case cambium.ResolvedEnumeration:
		disp := inv.jsonRaw
		if isStringLikeWire(inv.wire) {
			disp = strconv.Quote(inv.text)
		}
		*out = append(*out, fmt.Sprintf("%s: %s is not a defined enum value", path, disp))
	case cambium.ResolvedBits:
		checkBits(inv, r.Values(), path, out)
	case cambium.ResolvedBinary:
		if !isStringLikeWire(inv.wire) {
			*out = append(*out, fmt.Sprintf("%s: binary must be a base64 JSON string", path))
			return nil
		}
		decoded, err := decodeBinaryValue(inv.text)
		if err != nil {
			*out = append(*out, fmt.Sprintf("%s: invalid base64: %v", path, err))
			return nil
		}
		checkLengthRanges(int64(len(decoded)), r.Length, path, out)
	default:
		// ResolvedUnknown or a future type: do not guess, do not false-flag.
	}
	return nil
}

// Reject arbitrary CR/LF while preserving the documented data-parser
// compatibility for PEM newlines every 64 base64 characters.
func decodeBinaryValue(value string) ([]byte, error) {
	if len(value) > 64 && value[64] == '\n' {
		var canonical strings.Builder
		for len(value) > 64 {
			if value[64] != '\n' {
				return nil, base64.CorruptInputError(64)
			}
			canonical.WriteString(value[:64])
			value = value[65:]
		}
		canonical.WriteString(value)
		value = canonical.String()
	}
	if index := strings.IndexAny(value, "\r\n"); index >= 0 {
		return nil, base64.CorruptInputError(index)
	}
	return base64.StdEncoding.DecodeString(value)
}

func integerJSONQuoted(kind cambium.IntKind) bool {
	return kind == cambium.IntKindI64 || kind == cambium.IntKindU64
}

var jsonIntegerNumberLexical = regexp.MustCompile(`^-?(0|[1-9]\d*)$`)

func enumMemberValue(values []cambium.EnumValue, name string) (int64, bool) {
	for _, v := range values {
		if v.Name() == name {
			return v.Value(), true
		}
	}
	return 0, false
}

func checkIntImplicit(v *big.Int, kind cambium.IntKind, path string, out *[]string) {
	bounds, ok := intImplicitBounds[kind]
	if !ok {
		return
	}
	lo, _ := new(big.Int).SetString(bounds[0], 10)
	hi, _ := new(big.Int).SetString(bounds[1], 10)
	if v.Cmp(lo) < 0 || v.Cmp(hi) > 0 {
		*out = append(*out, fmt.Sprintf("%s: %s is outside the base type range [%s, %s]", path, v.String(), bounds[0], bounds[1]))
	}
}

// The "min" and "max" range keywords mean "no bound on this side" — the schema
// leaves them as literal text for length and decimal64 constraints (only the
// integer path resolves them to numbers), so every comparator below treats them
// as unbounded rather than parsing them.
func intInRanges(v *big.Int, ranges []cambium.RangeBound) bool {
	for _, r := range ranges {
		if intInRange(v, r) {
			return true
		}
	}
	return false
}

func intInRange(v *big.Int, r cambium.RangeBound) bool {
	if lo := strings.TrimSpace(r.Min()); lo != "min" {
		loV, ok := new(big.Int).SetString(lo, 10)
		if !ok || v.Cmp(loV) < 0 {
			return false
		}
	}
	if hi := strings.TrimSpace(r.Max()); hi != "max" {
		hiV, ok := new(big.Int).SetString(hi, 10)
		if !ok || v.Cmp(hiV) > 0 {
			return false
		}
	}
	return true
}

func ratInRanges(v *big.Rat, ranges []cambium.RangeBound) bool {
	for _, r := range ranges {
		if ratInRange(v, r) {
			return true
		}
	}
	return false
}

func ratInRange(v *big.Rat, r cambium.RangeBound) bool {
	if lo := strings.TrimSpace(r.Min()); lo != "min" {
		loV, ok := new(big.Rat).SetString(lo)
		if !ok || v.Cmp(loV) < 0 {
			return false
		}
	}
	if hi := strings.TrimSpace(r.Max()); hi != "max" {
		hiV, ok := new(big.Rat).SetString(hi)
		if !ok || v.Cmp(hiV) > 0 {
			return false
		}
	}
	return true
}

func checkLengthRanges(n int64, ranges []cambium.RangeBound, path string, out *[]string) {
	if len(ranges) == 0 {
		return
	}
	for _, r := range ranges {
		if lengthInRange(n, r) {
			return
		}
	}
	*out = append(*out, fmt.Sprintf("%s: length %d is outside the permitted length", path, n))
}

func lengthInRange(n int64, r cambium.RangeBound) bool {
	if lo := strings.TrimSpace(r.Min()); lo != "min" {
		loV, err := strconv.ParseInt(lo, 10, 64)
		if err != nil || n < loV {
			return false
		}
	}
	if hi := strings.TrimSpace(r.Max()); hi != "max" {
		hiV, err := strconv.ParseInt(hi, 10, 64)
		if err != nil || n > hiV {
			return false
		}
	}
	return true
}

func checkPatterns(s string, patterns []cambium.Pattern, path string, out *[]string) error {
	for _, p := range patterns {
		program, err := p.Program()
		if err != nil {
			return &patternEvaluationError{fmt.Errorf("%s: pattern %q: %w", path, p.Regex(), err)}
		}
		matched, err := program.MatchString(s)
		if err != nil {
			return &patternEvaluationError{fmt.Errorf("%s: pattern %q: %w", path, p.Regex(), err)}
		}
		if p.IsInverted() {
			if matched {
				*out = append(*out, fmt.Sprintf("%s: value matches inverted pattern %q", path, p.Regex()))
			}
		} else if !matched {
			*out = append(*out, fmt.Sprintf("%s: value does not match pattern %q", path, p.Regex()))
		}
	}
	return nil
}

func checkBits(inv *invalidValue, values []cambium.EnumValue, path string, out *[]string) {
	if !isStringLikeWire(inv.wire) {
		*out = append(*out, fmt.Sprintf("%s: bits must be a space-separated JSON string", path))
		return
	}
	defined := make(map[string]bool, len(values))
	for _, v := range values {
		defined[v.Name()] = true
	}
	seen := make(map[string]bool)
	for bit := range strings.SplitSeq(inv.text, " ") {
		if bit == "" {
			continue
		}
		if !defined[bit] {
			*out = append(*out, fmt.Sprintf("%s: %q is not a defined bit", path, bit))
			continue
		}
		if !seen[bit] {
			seen[bit] = true
			continue
		}
		*out = append(*out, fmt.Sprintf("%s: duplicate bit %q", path, bit))
	}
}

// decimal64Lexical matches the RFC 7950 decimal64 lexical form (optional sign,
// integer digits, optional fractional part). It rejects forms big.Rat would
// otherwise accept but YANG does not: hex (0x10), exponent (1.5e1), rational
// (1/2), and underscore-separated (1_000) literals.
var decimal64Lexical = regexp.MustCompile(`^[+-]?\d+(\.\d+)?$`)

func checkDecimal(s string, r cambium.ResolvedDecimal64, path string, out *[]string) {
	if len(s) > maxNumericLexicalLen {
		*out = append(*out, fmt.Sprintf("%s: decimal64 value is longer than %d characters", path, maxNumericLexicalLen))
		return
	}
	if !decimal64Lexical.MatchString(s) {
		*out = append(*out, fmt.Sprintf("%s: %q is not a valid decimal64", path, s))
		return
	}
	val, ok := new(big.Rat).SetString(s)
	if !ok {
		*out = append(*out, fmt.Sprintf("%s: %q is not a valid decimal64", path, s))
		return
	}
	maxFrac := int(r.FractionDigits().Value())
	if dot := strings.IndexByte(s, '.'); dot >= 0 && len(s)-dot-1 > maxFrac {
		*out = append(*out, fmt.Sprintf("%s: %s has %d fraction digits, more than fraction-digits %d", path, s, len(s)-dot-1, maxFrac))
	} else if _, ok := parseDecimal64(s, maxFrac); !ok {
		// RFC 7950 §9.3.4: the value is an int64 scaled by 10^fraction-digits.
		*out = append(*out, fmt.Sprintf("%s: %s is outside the decimal64 range for fraction-digits %d", path, s, maxFrac))
		return
	}
	if len(r.Range) > 0 && !ratInRanges(val, r.Range) {
		*out = append(*out, fmt.Sprintf("%s: %s is outside the permitted range", path, s))
	}
}
