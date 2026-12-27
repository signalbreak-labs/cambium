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

	// For a member of a union that a leafref refers to: its place there, and whether it needs
	// an instance there too, so that a value only belongs to it if it does so there.
	target       int
	targetNeeded bool

	loose bool // different texts can be the same value (see looseKey)

	// For a member of a union.
	place int          // among the members, from 1
	next  int          // index of the next member that can have a value that this one accepts
	value valueDetails // of a value that only has a member

	ambiguous map[cambium.Identity]bool // lookup cache, see valueReader.isAmbiguous

	ordered bool // the first reading of a value has a place in an order (see hasOrder)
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
	t := leafType{TypeInfo: ti}
	switch r := ti.Resolved().(type) {
	case cambium.ResolvedLeafRef:
		return leafRefType(ti, r, m)
	case cambium.ResolvedUnion:
		t.members = unionMembers(r, m)
	case cambium.ResolvedIdentityRef:
		for _, id := range derivedFromAll(r.Bases()) {
			t.identities = append(t.identities, valueDetails{identity: id})
		}
	case cambium.ResolvedInstanceIdentifier:
		t.needsNode, t.loose = r.RequireInstance, true
	}
	t.loose = t.loose || slices.ContainsFunc(t.members, func(m leafType) bool { return m.loose || m.needsInstance() })
	return t
}

// leafRefType returns the type of a leafref ti in module m: that of the leaf that it
// refers to, but a value needs an instance there. If that is a union, the first member that
// accepts a value gives the text that the other leaf has to have, as in libyang. The value
// belongs to the member that it has there, which can be another one with the same text.
func leafRefType(ti cambium.TypeInfo, lr cambium.ResolvedLeafRef, m cambium.Module) leafType {
	t := leafType{TypeInfo: ti}
	if rt, ok := lr.Realtype(); ok && rt != nil {
		if target, ok := lr.Target(); ok {
			t = newLeafType(*rt, target.Module())
		}
	}
	t.leafRef, t.needsNode = newLeafRef(lr, m), false
	next := len(t.members)
	for i := len(t.members) - 1; i >= 0; i-- {
		member := &t.members[i]
		if member.needsInstance() {
			member.next = i + 1
		} else {
			member.next = next
		}
		if member.needsInstance() || member.hasForms() {
			next = i
		}
		member.target, member.targetNeeded = i+1, member.needsInstance()
		member.leafRef, member.needsNode = t.leafRef, false
	}
	return t
}

// hasForms reports whether two texts can be the same value of the type.
func (t *leafType) hasForms() bool {
	switch t.Resolved().(type) {
	case cambium.ResolvedInt, cambium.ResolvedDecimal64, cambium.ResolvedBits, cambium.ResolvedIdentityRef, cambium.ResolvedInstanceIdentifier:
		return true
	}
	return false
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
	isKey     bool // the text is the value of a key in an instance-identifier
}

// token returns the value as the JSON_IETF token of a type that is not a union or
// leafref. The names in it stay as written.
func (r *valueReader) token(ti cambium.TypeInfo) json.RawMessage {
	if r.raw != nil {
		return r.raw
	}
	if base := ti.Base(); base != cambium.BaseTypeIdentityRef && base != cambium.BaseTypeInstanceIdentifier {
		r = r.withoutMarks()
	}
	if r.isDefault {
		// Unlike an XML value, it may use hexadecimal or octal notation (RFC 7950 §9.2.1).
		if i, ok := ti.Resolved().(cambium.ResolvedInt); ok {
			if canonical, ok := cambium.CanonicalIntegerDefault(r.text, i.Kind); ok {
				return jsonTokenFromIntegerText(canonical, i.Kind)
			}
		}
	}
	if base := ti.Base(); r.isKey && (base == cambium.BaseTypeBoolean || base == cambium.BaseTypeEmpty) && strings.TrimSpace(r.text) != r.text {
		return jsonStringToken(r.text) // not valid, as white space counts between quotes
	}
	return tokenFromText(ti, r.text)
}

// withoutMarks returns the reader for a type that has no names (see mixedScope).
func (r *valueReader) withoutMarks() *valueReader {
	if !strings.Contains(r.text, ofNode) {
		return r // the usual case
	}
	plain := *r
	plain.text = strings.ReplaceAll(r.text, ofNode, "")
	return &plain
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
	s.unsettled = s.unsettled || v.details().readings != nil || v.details().written != nil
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
		v, valid, err := r.readAs(t, check)
		if v.hasOpenKeys() {
			v = firstReading([]leafValue{v})
		}
		return v, valid, err
	}
	var readings []leafValue
	isForm := func(v leafValue, m *leafType) bool { // that has to be kept
		if !v.isIdentity() && v.details().path == nil || v.details().written != nil {
			return false
		}
		return t.ordered && !r.isKey && len(readings) > 0 || r.isAmbiguous(v, m, t.members[:m.place-1])
	}
	last := leafValue{token: r.token(t.TypeInfo)} // as it is written
	var ref *leafRef                              // of the members now, if they are those of the union that it refers to
	first := 0                                    // index of the first reading with one of them
	var refText *string                           // that the other leaf has to have, once a member has given it
	for i := 0; i < len(t.members); {
		m := &t.members[i]
		if m.leafRef != ref || m.target == 0 {
			readings = r.withTextOnly(t, readings, first)
			ref, first, refText = m.leafRef, len(readings), nil
		}
		v, valid, err := r.readAs(m, true)
		if err != nil {
			return leafValue{}, false, err
		}
		if !valid {
			i++
			continue
		}
		if isForm(v, m) {
			v = r.keep(v)
		}
		if !m.needsInstance() {
			if readings == nil && !v.hasOpenKeys() {
				return v, true, nil // the usual case
			}
			last = v
			break
		}
		if m.target != 0 {
			text := v.text()
			if refText != nil && text != *refText {
				i++
				continue
			}
			if !m.targetNeeded {
				refText = &text
			}
		}
		readings = append(readings, v)
		i = m.next
	}
	readings = r.withTextOnly(t, readings, first)
	if readings == nil && !last.hasOpenKeys() {
		return last, false, nil
	}
	if t.leafRef == nil || readings == nil { // else the last member stays, and the leafref is not valid
		readings = append(readings, last)
	}
	return firstReading(readings), true, nil
}

// withTextOnly returns the readings with some more for those of a leafref to a union, which
// start at first: if the other leaf has the value with none of these member types, the first
// one counts for which it has the same text, as in libyang. That is no identity or path if
// another type of the union t can have the text, as the value would belong to the type of
// the identity or path if the other leaf had it.
func (r *valueReader) withTextOnly(t *leafType, readings []leafValue, first int) []leafValue {
	of := readings[first:]
	for _, v := range of {
		if m := v.details().member; m.target != 0 && !m.targetNeeded {
			plain, found := r.plainText(t, v)
			if len(of) == 1 && !found {
				readings = readings[:first]
			}
			about := *plain.details()
			about.textOnly = true
			readings = append(readings, leafValue{token: plain.token, about: &about})
		}
	}
	return readings
}

// plainText returns the value of another type in the union t with the text of an identity
// or path, if there is one, or else v.
func (r *valueReader) plainText(t *leafType, v leafValue) (plain leafValue, found bool) {
	if !v.isIdentity() && v.details().path == nil {
		return v, false
	}
	text := valueReader{module: r.module, names: r.names, text: v.text()}
	for i := range t.members {
		m := &t.members[i]
		if base := m.Base(); m.leafRef != v.details().member.leafRef || base == cambium.BaseTypeIdentityRef || base == cambium.BaseTypeInstanceIdentifier {
			continue
		}
		if plain, valid, err := text.readAs(m, true); valid && err == nil && plain.text() == v.text() {
			return plain, true
		}
	}
	return v, false
}

// firstReading returns the first reading of a value that the tree decides, with all of
// them. Each has the others too, so that the next validation can decide again.
func firstReading(readings []leafValue) leafValue {
	if len(readings) == 1 && !readings[0].hasOpenKeys() {
		return readings[0]
	}
	for i := range readings {
		about := *readings[i].details()
		about.readings = readings
		readings[i].about = &about
	}
	return readings[0]
}

// readAs does the same as read for a type that is not a union, but can be in one.
func (r *valueReader) readAs(t *leafType, check bool) (v leafValue, valid bool, err error) {
	v.token = r.token(t.TypeInfo)
	switch t.Base() {
	case cambium.BaseTypeIdentityRef:
		if v.about = r.identity(t, v.token); v.about == nil {
			return v, false, nil
		}
		v.token = jsonStringToken(identityText(v.about.identity, r.module))
		return v, true, nil
	case cambium.BaseTypeInstanceIdentifier:
		text, ok := jsonStringValue(v.token)
		if !ok {
			return v, false, nil
		}
		path, valid, err := r.names.path(text)
		if valid {
			v = leafValue{token: jsonStringToken(path.text), about: &valueDetails{member: t.value.member, path: path}}
			if _, isXML := r.names.scope.(*xmlNSScope); path.hasAmbiguousKeys() || isXML && path.open {
				v = r.keep(v) // only the document tells what the prefixes of an unknown path mean
			}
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

// identityText returns the name of an identity in the value of a leaf in module m, which
// needs the name of the module only if it is another one (RFC 7951 §6.8).
func identityText(id cambium.Identity, m cambium.Module) string {
	if id.Module() == m {
		return id.Name()
	}
	return identityQName(id)
}

func (v leafValue) isIdentity() bool { return v.details().identity != cambium.Identity{} }

// text returns the canonical form of a value, with the module name also for an identity
// of the module that the leaf is in, as libyang keeps it. The token can have another
// form (see spell).
func (v leafValue) text() string {
	switch about := v.details(); {
	case v.isIdentity():
		return identityQName(about.identity)
	case about.path != nil:
		return about.path.text
	}
	return xmlTextFromToken(v.token)
}

// key returns a text that is only the same for two values of one leaf or leaf-list
// that are surely the same value.
func (v leafValue) key() string {
	place := strconv.Itoa(v.memberPlace()) + ":"
	switch path := v.details().path; {
	case path != nil:
		return place + path.text + path.key()
	case bytes.HasPrefix(v.token, []byte(`"`)):
		return place + `"` + v.text() // one text can have several tokens
	}
	return place + string(v.token)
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
