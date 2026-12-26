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
	members    []leafType     // of a union
	identities []valueDetails // of the values that an identityref can have

	// A value of these types needs an instance in the tree.
	leafRef   *leafRef
	needsNode bool // an instance-identifier

	// For a member of a union.
	place int          // among the members, from 1
	next  int          // index of the next member that can have a value that this one accepts
	value valueDetails // of a value that only has a member
}

func (t *leafType) needsInstance() bool { return t.leafRef != nil || t.needsNode }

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

// newLeafType returns the type ti of a leaf or leaf-list in module m.
func newLeafType(ti cambium.TypeInfo, m cambium.Module) leafType {
	t := leafType{TypeInfo: realType(ti)}
	switch r := t.Resolved().(type) {
	case cambium.ResolvedUnion:
		t.members = unionMembers(r, m)
	case cambium.ResolvedIdentityRef:
		for _, id := range derivedFromAll(r.Bases()) {
			t.identities = append(t.identities, valueDetails{identity: id})
		}
	case cambium.ResolvedInstanceIdentifier:
		t.needsNode = r.RequireInstance
	}
	if lr, ok := ti.Resolved().(cambium.ResolvedLeafRef); ok {
		t.leafRef, t.needsNode = newLeafRef(lr, m), false
		// The value has the member that it has in the leaf that the leafref refers to.
		// So what a member needs there only tells which ones can follow it.
		for i := range t.members {
			t.members[i].leafRef, t.members[i].needsNode = t.leafRef, false
		}
	}
	return t
}

// unionMembers returns the member types of a union with nested unions expanded in
// place, as libyang compiles them.
func unionMembers(r cambium.ResolvedUnion, m cambium.Module) []leafType {
	var out []leafType
	for _, member := range r.Members() {
		t := newLeafType(member, m)
		first := len(out)
		if t.members == nil {
			t.next = 1
			t.members = []leafType{t}
		}
		for _, n := range t.members {
			n.next += first
			out = append(out, n)
		}
	}
	for i := range out {
		if !out[i].needsInstance() {
			out[i].next = len(out) // it has every value that it accepts
		}
	}
	return out
}

// linkMembers sets what the values of a union share, once the members have their place
// in memory.
func (t *leafType) linkMembers() {
	for i := range t.members {
		m := &t.members[i]
		m.place, m.value.member = i+1, m
		for j := range m.identities {
			m.identities[j].member = m
		}
	}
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

	// The value as it is written: a JSON_IETF token, or else a text.
	raw       json.RawMessage
	text      string
	isDefault bool // the text is a default in a schema
}

// token returns the value as the JSON_IETF token of a type that is not a union or
// leafref. The names in it stay as written.
func (r *valueReader) token(ti cambium.TypeInfo) json.RawMessage {
	if r.raw != nil {
		return r.raw
	}
	if r.isDefault {
		// Unlike an XML value, it may use hexadecimal or octal notation (RFC 7950 §9.2.1).
		if i, ok := ti.Resolved().(cambium.ResolvedInt); ok {
			if canonical, ok := cambium.CanonicalIntegerDefault(r.text, i.Kind); ok {
				return jsonTokenFromIntegerText(canonical, i.Kind)
			}
		}
	}
	return tokenFromText(ti, r.text)
}

// readToken returns the canonical value of the leaf or leaf-list sn that has the
// given JSON_IETF token.
func (s *schemaSet) readToken(sn cambium.SchemaNodeRef, raw json.RawMessage) (leafValue, error) {
	return s.readLeaf(sn, valueReader{names: s.names(sn.Module(), nil), raw: raw})
}

// readText does the same for the text of an XML element. scope has the prefixes
// that the names in the text can have.
func (s *schemaSet) readText(sn cambium.SchemaNodeRef, text string, scope valueScope) (leafValue, error) {
	return s.readLeaf(sn, valueReader{names: s.names(sn.Module(), scope), text: text})
}

func (s *schemaSet) readLeaf(sn cambium.SchemaNodeRef, r valueReader) (leafValue, error) {
	r.module = sn.Module()
	v, _, err := r.read(s.leafType(sn), false)
	if err != nil {
		return leafValue{}, fmt.Errorf("%s: value: %w", sn.Path(), err)
	}
	s.unsettled = s.unsettled || v.details().readings != nil
	return v, nil
}

// read returns a value of type t in canonical form, or as it is written if it is
// not valid for the type, so Validate still reports it that way. A value in a
// union belongs to the first member type that it is valid for (RFC 7950 §9.12), or
// to a later one if that type needs an instance that the tree does not have (see
// valueDetails.readings). Without check, valid says nothing about types other than
// identityref, instance-identifier and union.
func (r *valueReader) read(t *leafType, check bool) (v leafValue, valid bool, err error) {
	if t.members == nil {
		return r.readAs(t, check)
	}
	written := leafValue{token: r.token(t.TypeInfo)}
	var readings []leafValue
	for i := 0; i < len(t.members); {
		m := &t.members[i]
		v, valid, err := r.readAs(m, true)
		if err != nil {
			return leafValue{}, false, err
		}
		if !valid {
			i++
			continue
		}
		// The earlier members have seen the value as it is written.
		if v.isIdentity() && (readings != nil || !bytes.Equal(v.token, written.token)) {
			v.token = r.distinctName(v, t.members[:i])
		}
		if !m.needsInstance() {
			if readings == nil {
				return v, true, nil // the usual case
			}
			written = v
			break
		}
		readings = append(readings, v)
		i = m.next
	}
	if readings == nil {
		return written, false, nil
	}
	if t.leafRef == nil { // else the last member stays, and the leafref is not valid
		readings = append(readings, written)
	}
	if len(readings) == 1 {
		return readings[0], true, nil
	}
	for i := range readings {
		about := *readings[i].details()
		about.readings = readings
		readings[i].about = &about
	}
	return readings[0], true, nil
}

// distinctName returns the token of an identity in a union. For an identity of the own
// module, it has the name of the module only if one of the earlier members accepts the
// value without it, or cannot tell. RFC 7951 §6.8 allows both forms.
func (r *valueReader) distinctName(v leafValue, earlier []leafType) json.RawMessage {
	bare := valueReader{module: r.module, names: r.names.schema.names(r.module, nil), raw: v.token}
	for i := range earlier {
		if _, valid, err := bare.readAs(&earlier[i], true); valid || err != nil {
			return jsonStringToken(identityQName(v.details().identity))
		}
	}
	return v.token
}

// readAs does the same as read for a type that is not a union, but can be in one.
func (r *valueReader) readAs(t *leafType, check bool) (v leafValue, valid bool, err error) {
	v.token = r.token(t.TypeInfo)
	switch t.Base() {
	case cambium.BaseTypeIdentityRef:
		if v.about = r.identity(t, v.token); v.about == nil {
			return v, false, nil
		}
		id := v.about.identity
		v.token = jsonStringToken(id.Name())
		if id.Module() != r.module { // RFC 7951 §6.8
			v.token = jsonStringToken(identityQName(id))
		}
		return v, true, nil
	case cambium.BaseTypeInstanceIdentifier:
		text, ok := jsonStringValue(v.token)
		if !ok {
			return v, false, nil
		}
		path, valid, err := r.names.path(text)
		if valid {
			v = leafValue{token: jsonStringToken(path.text), about: &valueDetails{member: t.value.member, path: path}}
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
	if t.value.member != nil {
		v.about = &t.value
	}
	return v, true, nil
}

// identity finds the identity that a value names, or returns nil.
func (r *valueReader) identity(t *leafType, token json.RawMessage) *valueDetails {
	name, ok := jsonStringValue(token)
	if !ok {
		return nil
	}
	qualifier, local, ok := cutQualifier(name)
	if !ok {
		return nil
	}
	for i := range t.identities {
		id := t.identities[i].identity
		if id.Name() == local && r.names.mean(id.Module(), qualifier, r.module) {
			return &t.identities[i]
		}
	}
	return nil
}

// cutQualifier splits the name of an identity. ok is false if it has an empty
// qualifier, which no encoding allows.
func cutQualifier(name string) (qualifier, local string, ok bool) {
	qualifier, local, qualified := strings.Cut(name, ":")
	if !qualified {
		return "", name, true
	}
	return qualifier, local, qualifier != ""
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

func (v leafValue) isIdentity() bool { return v.details().identity != cambium.Identity{} }

// text returns the lexical form of a value, with the module name also for an
// identity of the module that the leaf is in, as libyang keeps it.
func (v leafValue) text() string {
	if v.isIdentity() {
		return identityQName(v.details().identity)
	}
	return xmlTextFromToken(v.token)
}

// same reports whether v and w, of one leaf or leaf-list, are the same value. In a
// union the same text can be a value of two member types. known is false if the
// schema does not tell enough about a path in the values.
func (v leafValue) same(w leafValue) (equal, known bool, err error) {
	a, b := v.details(), w.details()
	switch {
	case a.member != b.member:
		return false, true, nil
	case a.path != nil && b.path != nil:
		return a.path.same(b.path)
	case !bytes.ContainsRune(v.token, '\\') && !bytes.ContainsRune(w.token, '\\'):
		return string(v.token) == string(w.token), true, nil // the usual case, without a copy
	}
	return v.text() == w.text(), true, nil
}

// key returns a text that is only the same for two values of one leaf or leaf-list
// that are surely the same value.
func (v leafValue) key() string {
	token := v.token
	if bytes.ContainsRune(token, '\\') {
		if s, ok := jsonStringValue(token); ok {
			token = jsonStringToken(s) // one text can have several escapes
		}
	}
	key := strconv.Itoa(v.memberPlace()) + ":" + string(token)
	if path := v.details().path; path != nil {
		key += path.key()
	}
	return key
}

// memberPlace returns the place of the member type among those of the union, from 1,
// or 0 if the value has none.
func (v leafValue) memberPlace() int {
	if m := v.details().member; m != nil {
		return m.place
	}
	return 0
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
