// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"bytes"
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

// leafType is the type of a leaf or leaf-list: for a leafref, that of the node it
// refers to.
type leafType struct {
	cambium.TypeInfo
	members    []leafType         // of a union
	identities []cambium.Identity // that an identityref can name
}

// realType returns ti, or for a leafref the type of the node it refers to.
func realType(ti cambium.TypeInfo) cambium.TypeInfo {
	if ti.Base() == cambium.BaseTypeLeafRef {
		if r, ok := ti.Resolved().(cambium.ResolvedLeafRef); ok {
			if rt, ok := r.Realtype(); ok && rt != nil {
				return realType(*rt)
			}
		}
	}
	return ti
}

func newLeafType(ti cambium.TypeInfo) leafType {
	t := leafType{TypeInfo: realType(ti)}
	switch t.Base() {
	case cambium.BaseTypeUnion:
		if r, ok := t.Resolved().(cambium.ResolvedUnion); ok {
			t.members = unionMembers(r)
		}
	case cambium.BaseTypeIdentityRef:
		if r, ok := t.Resolved().(cambium.ResolvedIdentityRef); ok {
			t.identities = derivedFromAll(r.Bases())
		}
	}
	return t
}

// unionMembers returns the member types of a union with nested unions expanded in
// place, as libyang compiles them.
func unionMembers(r cambium.ResolvedUnion) []leafType {
	var out []leafType
	for _, m := range r.Members() {
		if t := newLeafType(m); t.members != nil {
			out = append(out, t.members...)
		} else {
			out = append(out, t)
		}
	}
	return out
}

// derivedFromAll returns the identities that are derived from each of the bases
// (RFC 7950 §9.10.2).
func derivedFromAll(bases []cambium.Identity) []cambium.Identity {
	if len(bases) == 0 {
		return nil
	}
	out := bases[0].DerivedClosure()
	for _, base := range bases[1:] {
		derived := base.DerivedClosure()
		out = slices.DeleteFunc(out, func(id cambium.Identity) bool { return !slices.Contains(derived, id) })
	}
	return out
}

// valueReader reads a value of a leaf or leaf-list.
type valueReader struct {
	module cambium.Module // of the leaf
	names  valueNames

	// token returns the value as it is written, as the JSON_IETF token of a type
	// that is not a union or leafref.
	token func(ti cambium.TypeInfo) json.RawMessage
}

// readToken returns the canonical value of the leaf or leaf-list sn that has the
// given JSON_IETF token.
func (s *schemaSet) readToken(sn cambium.SchemaNodeRef, raw json.RawMessage) (leafValue, error) {
	return s.readLeaf(sn, nil, func(cambium.TypeInfo) json.RawMessage { return raw })
}

// readText does the same for the text of an XML element. scope has the prefixes
// that the names in the text can have.
func (s *schemaSet) readText(sn cambium.SchemaNodeRef, text string, scope valueScope) (leafValue, error) {
	return s.readLeaf(sn, scope, func(ti cambium.TypeInfo) json.RawMessage { return tokenFromText(ti, text) })
}

func (s *schemaSet) readLeaf(sn cambium.SchemaNodeRef, scope valueScope, token func(cambium.TypeInfo) json.RawMessage) (leafValue, error) {
	r := valueReader{module: sn.Module(), names: s.names(sn.Module(), scope), token: token}
	v, _, err := r.read(s.leafType(sn), false)
	if err != nil {
		return leafValue{}, fmt.Errorf("%s: value: %w", sn.Path(), err)
	}
	return v, nil
}

// read returns a value of type t in canonical form, or as it is written if it is
// not valid for the type, so Validate still reports it that way. A value in a
// union belongs to the first member type that it is valid for (RFC 7950 §9.12).
// Without check, valid says nothing about types other than identityref,
// instance-identifier and union.
func (r valueReader) read(t *leafType, check bool) (v leafValue, valid bool, err error) {
	if t.members == nil {
		return r.readAs(t, check, false)
	}
	for i := range t.members {
		v, valid, err := r.readAs(&t.members[i], true, true)
		if err != nil {
			return leafValue{}, false, err
		}
		if valid {
			v.member, v.index = &t.members[i], i+1
			return v, true, nil
		}
	}
	return leafValue{token: r.token(t.TypeInfo)}, false, nil
}

// readAs does the same for a type that is not a union, but can be in one.
func (r valueReader) readAs(t *leafType, check, inUnion bool) (v leafValue, valid bool, err error) {
	v.token = r.token(t.TypeInfo)
	switch t.Base() {
	case cambium.BaseTypeIdentityRef:
		if v.identity, valid = r.identity(t, v.token); valid {
			v.token = jsonStringToken(v.identity.Name())
			if v.identity.Module() != r.module { // RFC 7951 §6.8
				v.token = jsonStringToken(identityQName(v.identity))
			}
		}
		return v, valid, nil
	case cambium.BaseTypeInstanceIdentifier:
		text, ok := jsonStringValue(v.token)
		if !ok {
			return v, false, nil
		}
		if v.path, valid, err = r.names.path(text, inUnion); v.path != nil {
			v.token = jsonStringToken(v.path.text)
		}
		return v, valid, err
	}
	if check {
		var bad []string
		if err := validateLeafValue(t.TypeInfo, v.token, "", &bad); err != nil || len(bad) > 0 {
			return v, false, err
		}
	}
	v.token = canonicalToken(t.TypeInfo, v.token)
	return v, true, nil
}

// identity finds the identity that a value names.
func (r valueReader) identity(t *leafType, token json.RawMessage) (cambium.Identity, bool) {
	name, ok := jsonStringValue(token)
	if !ok {
		return cambium.Identity{}, false
	}
	qualifier, local, qualified := strings.Cut(name, ":")
	if !qualified {
		qualifier, local = "", name
	}
	for _, id := range t.identities {
		if id.Name() == local && r.names.mean(id.Module(), qualifier, r.module) {
			return id, true
		}
	}
	return cambium.Identity{}, false
}

// canonicalToken returns the canonical form of a leaf value token of type ti —
// the RFC 7950 §9 canonical lexical form in its RFC 7951 encoding, which is
// what libyang stores and prints — or raw unchanged when the value is not
// valid for the type. The other types are canonical as they are parsed, or have
// names that valueReader resolves.
func canonicalToken(ti cambium.TypeInfo, raw json.RawMessage) json.RawMessage {
	switch ti.Base() {
	case cambium.BaseTypeString, cambium.BaseTypeBoolean, cambium.BaseTypeEmpty,
		cambium.BaseTypeEnumeration, cambium.BaseTypeBinary:
		return raw // skip resolving the type
	}
	switch r := ti.Resolved().(type) {
	case cambium.ResolvedInt:
		text, ok := integerText(raw, r.Kind)
		if !ok || len(text) > maxNumericLexicalLen {
			return raw
		}
		v, ok := new(big.Int).SetString(text, 10)
		if !ok {
			return raw
		}
		if integerJSONQuoted(r.Kind) {
			return jsonStringToken(v.String())
		}
		return json.RawMessage(v.String())
	case cambium.ResolvedDecimal64:
		s, ok := jsonStringValue(raw)
		if !ok {
			return raw
		}
		fd := int(r.FractionDigits().Value())
		if num, ok := parseDecimal64(s, fd); ok {
			return jsonStringToken(formatDecimal64(num, fd))
		}
	case cambium.ResolvedBits:
		if s, ok := canonicalBits(raw, r.Values()); ok {
			return jsonStringToken(s)
		}
	}
	return raw
}

func (v leafValue) isIdentity() bool { return v.identity != cambium.Identity{} }

// text returns the lexical form of a value, with the module name also for an
// identity of the module that the leaf is in, as libyang keeps it.
func (v leafValue) text() string {
	if v.isIdentity() {
		return identityQName(v.identity)
	}
	return xmlTextFromToken(v.token)
}

// same reports whether v and w, of one leaf or leaf-list, are the same value. In a
// union the same text can be a value of two member types. known is false if the
// schema does not tell enough about a path in the values.
func (v leafValue) same(w leafValue) (equal, known bool, err error) {
	switch {
	case v.index != w.index:
		return false, true, nil
	case v.path == nil && !bytes.ContainsRune(v.token, '\\') && !bytes.ContainsRune(w.token, '\\'):
		return string(v.token) == string(w.token), true, nil // the usual case, without a copy
	}
	return v.sameText(w)
}

// sameText does the same without regard to the member types.
func (v leafValue) sameText(w leafValue) (equal, known bool, err error) {
	if v.path != nil && w.path != nil {
		return v.path.same(w.path)
	}
	return v.text() == w.text(), true, nil
}

// key returns a text that is only the same for two values of one leaf or leaf-list
// that are surely the same value.
func (v leafValue) key() string {
	key := strconv.Itoa(v.index) + string(v.token)
	if v.path != nil {
		key += v.path.key()
	}
	return key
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
