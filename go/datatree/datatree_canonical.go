// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

// maxNumericLexicalLen bounds the length of an integer or decimal64 lexical
// value before it is parsed. Every valid YANG integer and decimal64 value fits
// in a few dozen characters; anything longer is rejected as invalid without
// being handed to math/big, whose decimal conversion is superlinear in the
// digit count (a multi-megabyte digit string would otherwise cost seconds).
const maxNumericLexicalLen = 256

// canonicalLeafToken returns the canonical token for a value of the leaf or
// leaf-list sn (see canonicalToken).
func canonicalLeafToken(sn cambium.SchemaNodeRef, raw json.RawMessage) (json.RawMessage, error) {
	ti, ok := sn.LeafType()
	if !ok {
		return raw, nil
	}
	token, err := canonicalToken(ti, raw, sn.Module())
	if err != nil {
		return nil, fmt.Errorf("%s: canonical value: %w", sn.Path(), err)
	}
	return token, nil
}

// canonicalToken returns the canonical form of a leaf value token of type ti —
// the RFC 7950 §9 canonical lexical form in its RFC 7951 encoding, which is
// what libyang stores and prints — or raw unchanged when the value is not
// valid for the type, so Validate still reports it as written (an
// instance-identifier that does not resolve against the schema is also kept
// as written). leafModule is the leaf's module: an identityref naming one of
// its identities is written without a module qualifier (RFC 7951 §6.8).
func canonicalToken(ti cambium.TypeInfo, raw json.RawMessage, leafModule cambium.Module) (json.RawMessage, error) {
	switch ti.Base() {
	case cambium.BaseTypeString, cambium.BaseTypeBoolean, cambium.BaseTypeEmpty,
		cambium.BaseTypeEnumeration, cambium.BaseTypeBinary:
		return raw, nil // already canonical as parsed; skip resolving the type
	}
	switch r := ti.Resolved().(type) {
	case cambium.ResolvedInt:
		text, ok := integerText(raw, r.Kind)
		if !ok || len(text) > maxNumericLexicalLen {
			return raw, nil
		}
		v, ok := new(big.Int).SetString(text, 10)
		if !ok {
			return raw, nil
		}
		if integerJSONQuoted(r.Kind) {
			return jsonStringToken(v.String()), nil
		}
		return json.RawMessage(v.String()), nil
	case cambium.ResolvedDecimal64:
		s, ok := jsonStringValue(raw)
		if !ok {
			return raw, nil
		}
		fd := int(r.FractionDigits().Value())
		if num, ok := parseDecimal64(s, fd); ok {
			return jsonStringToken(formatDecimal64(num, fd)), nil
		}
	case cambium.ResolvedBits:
		if s, ok := canonicalBits(raw, r.Values()); ok {
			return jsonStringToken(s), nil
		}
	case cambium.ResolvedIdentityRef:
		s, ok := jsonStringValue(raw)
		if !ok {
			return raw, nil
		}
		if mod, name, qualified := strings.Cut(s, ":"); qualified && mod == leafModule.Name() {
			var bad []string
			validateIdentityRef(r, s, "", leafModule.Name(), &bad)
			if len(bad) == 0 {
				return jsonStringToken(name), nil
			}
		}
	case cambium.ResolvedInstanceIdentifier:
		if s, ok := jsonStringValue(raw); ok {
			path, ok, err := canonicalInstanceIdentifier(s, leafModule)
			if err != nil {
				return nil, err
			}
			if ok {
				return jsonStringToken(path), nil
			}
		}
	case cambium.ResolvedLeafRef:
		if rt, ok := r.Realtype(); ok && rt != nil {
			return canonicalToken(*rt, raw, leafModule)
		}
	case cambium.ResolvedUnion:
		for _, member := range r.Members() {
			var trial []string
			if err := validateLeafValue(member, raw, "", leafModule.Name(), &trial); err != nil {
				return nil, err
			}
			if len(trial) == 0 {
				return canonicalToken(member, raw, leafModule) // first matching member wins
			}
		}
	}
	return raw, nil
}

// valueType returns the type of a value token of type ti: for a leafref the
// type of the node it refers to, and for a union the first member type that the
// value is valid for (RFC 7950 §9.12), or the union itself if there is none.
func valueType(ti cambium.TypeInfo, raw json.RawMessage, leafModule string) (cambium.ResolvedType, error) {
	resolved := ti.Resolved()
	switch r := resolved.(type) {
	case cambium.ResolvedLeafRef:
		if rt, ok := r.Realtype(); ok && rt != nil {
			return valueType(*rt, raw, leafModule)
		}
	case cambium.ResolvedUnion:
		for _, member := range r.Members() {
			var trial []string
			if err := validateLeafValue(member, raw, "", leafModule, &trial); err != nil {
				return nil, err
			}
			if len(trial) == 0 {
				return valueType(member, raw, leafModule)
			}
		}
	}
	return resolved, nil
}

// valueKey returns the comparison key of a canonical value token of type ti,
// so two values compare equal exactly when they are the same value, as
// libyang compares them: the token itself, except that an identityref names
// its identity with the module it belongs to — the JSON_IETF form leaves the
// leaf's own module implicit, so the same identity reads "one" in a leaf of
// its module and "m:one" in a leaf of another. leafModule is the name of the
// module of the leaf holding the value.
func valueKey(ti cambium.TypeInfo, raw json.RawMessage, leafModule string) (string, error) {
	if !valueKeyQualifies(ti) {
		return string(raw), nil
	}
	resolved, err := valueType(ti, raw, leafModule)
	if err != nil {
		return "", err
	}
	if _, ok := resolved.(cambium.ResolvedIdentityRef); ok {
		if s, ok := jsonStringValue(raw); ok && !strings.Contains(s, ":") {
			return string(jsonStringToken(leafModule + ":" + s)), nil
		}
	}
	return string(raw), nil
}

// valueKeyQualifies reports whether a value of type ti may name an identity,
// so its comparison key can differ from its token.
func valueKeyQualifies(ti cambium.TypeInfo) bool {
	switch ti.Base() {
	case cambium.BaseTypeIdentityRef, cambium.BaseTypeLeafRef, cambium.BaseTypeUnion:
		return true
	default:
		return false
	}
}

// leafValueKey returns the comparison key of a value of the leaf or leaf-list
// sn (see valueKey).
func leafValueKey(sn cambium.SchemaNodeRef, raw json.RawMessage) (string, error) {
	ti, ok := sn.LeafType()
	if !ok {
		return string(raw), nil
	}
	key, err := valueKey(ti, raw, sn.Module().Name())
	if err != nil {
		return "", fmt.Errorf("%s: comparison key: %w", sn.Path(), err)
	}
	return key, nil
}

// parseDecimal64 returns s as a decimal64 scaled by 10^fractionDigits (the
// integer libyang stores), rejecting non-lexical input, more fraction digits
// than the type allows, and values outside the int64 range.
func parseDecimal64(s string, fractionDigits int) (int64, bool) {
	if len(s) > maxNumericLexicalLen || !decimal64Lexical.MatchString(s) {
		return 0, false
	}
	neg := false
	switch s[0] {
	case '-':
		neg, s = true, s[1:]
	case '+':
		s = s[1:]
	}
	intPart, frac, _ := strings.Cut(s, ".")
	if len(frac) > fractionDigits {
		return 0, false
	}
	digits := strings.TrimLeft(intPart+frac+strings.Repeat("0", fractionDigits-len(frac)), "0")
	if digits == "" {
		return 0, true
	}
	if neg {
		digits = "-" + digits
	}
	v, err := strconv.ParseInt(digits, 10, 64)
	return v, err == nil
}

// formatDecimal64 renders a scaled decimal64 in canonical form (RFC 7950
// §9.3.2), exactly as libyang does: no leading zeros before the one integer
// digit of a value below one, trailing fraction zeros dropped but at least one
// fraction digit kept, no plus sign, and zero as "0.0".
func formatDecimal64(num int64, fractionDigits int) string {
	if num == 0 {
		return "0.0"
	}
	digits := strconv.FormatInt(num, 10)
	sign := ""
	if num < 0 {
		sign, digits = "-", digits[1:]
	}
	if len(digits) <= fractionDigits {
		digits = strings.Repeat("0", fractionDigits-len(digits)+1) + digits
	}
	cut := len(digits) - fractionDigits
	frac := strings.TrimRight(digits[cut:], "0")
	if frac == "" {
		frac = "0"
	}
	return sign + digits[:cut] + "." + frac
}

// canonicalBits returns a bits value with its bit names in ascending position
// order separated by single spaces (RFC 7950 §9.7.3), or false when it names
// an undefined or duplicate bit.
func canonicalBits(raw json.RawMessage, values []cambium.EnumValue) (string, bool) {
	s, ok := jsonStringValue(raw)
	if !ok {
		return "", false
	}
	type bit struct {
		name string
		pos  uint64
	}
	var bits []bit
	seen := make(map[string]bool)
	for name := range strings.SplitSeq(s, " ") {
		if name == "" {
			continue
		}
		pos, ok := bitPosition(values, name)
		if !ok || seen[name] {
			return "", false
		}
		seen[name] = true
		bits = append(bits, bit{name: name, pos: pos})
	}
	slices.SortFunc(bits, func(a, b bit) int { return cmp.Compare(a.pos, b.pos) })
	out := make([]string, len(bits))
	for i, b := range bits {
		out[i] = b.name
	}
	return strings.Join(out, " "), true
}
