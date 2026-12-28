// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"cmp"
	"fmt"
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
	identities []cambium.Identity // of the values that an identityref can have

	// A value of these types needs an instance in the tree.
	leafRef   *leafRef
	deref     *leafRef // compiled even when require-instance is false, for XPath deref()
	needsNode bool     // an instance-identifier

	// For a member of a union that a leafref refers to: its place there, and whether it needs
	// an instance there too, so that a value only belongs to it if it does so there.
	target       int
	targetNeeded bool

	loose       bool // different texts can be the same value (see looseKey)
	hasIdentity bool // type is identityref or union containing one

	// For a member of a union.
	place int          // among the members, from 1
	next  int          // index of the next member that can have a value that this one accepts
	value valueDetails // of a value that only has a member

	ambiguous map[cambium.Identity]bool // lookup cache, see valueReader.isAmbiguous

	ordered     bool // the first reading of a value has a place in an order (see hasOrder)
	unsupported bool // union member unsupported in this context (e.g. leafref inside annotation)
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
		t.identities = derivedFromAll(r.Bases())
	case cambium.ResolvedInstanceIdentifier:
		t.needsNode, t.loose = r.RequireInstance, true
	}
	t.loose = t.loose || slices.ContainsFunc(t.members, func(m leafType) bool { return m.loose || m.needsInstance() })
	_, isID := ti.Resolved().(cambium.ResolvedIdentityRef)
	t.hasIdentity = isID || slices.ContainsFunc(t.members, func(m leafType) bool { return m.hasIdentity })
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
	t.deref = compileAnyLeafRef(lr, m)
	if lr.RequireInstance() {
		t.leafRef = t.deref
	}
	t.needsNode = false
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
		member.leafRef, member.deref, member.needsNode = t.leafRef, t.deref, false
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

	// The value as it is written: either decoded from JSON_IETF or raw text
	// (XML, schema default, or instance-identifier key).
	in        rawInput
	isDefault bool // the text is a default in a schema
	isKey     bool // the text is the value of a key in an instance-identifier
}

// withoutMarks returns the reader for a type that has no names (see mixedScope).
func (r *valueReader) withoutMarks() *valueReader {
	if r.in.wire != rawText || !strings.Contains(r.in.text, ofNode) {
		return r // the usual case
	}
	plain := *r
	plain.in.text = strings.ReplaceAll(r.in.text, ofNode, "")
	return &plain
}

// readJSON returns the canonical value of the leaf or leaf-list sn decoded from
// a JSON_IETF scalar/value token.
func (s *schemaSet) readJSON(sn cambium.SchemaNodeRef, in rawInput) (leafValue, error) {
	return s.readLeaf(sn, valueReader{names: s.names(sn.Module(), nil), in: in})
}

// readText does the same for the text of an XML element. scope has the prefixes
// that the names in the text can have.
func (s *schemaSet) readText(sn cambium.SchemaNodeRef, text string, scope valueScope) (leafValue, error) {
	return s.readLeaf(sn, valueReader{names: s.names(sn.Module(), scope), in: rawInput{wire: rawText, text: text}})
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

// read returns a value of type t in canonical form, or as an invalid Value when
// it is not valid for the type, so Validate still reports it that way. A value
// in a union belongs to the first member type that it is valid for (RFC 7950
// §9.12), or to a later one if that type needs an instance that the tree does
// not have (see valueDetails.readings). Without check, valid says nothing about
// types other than identityref, instance-identifier and union.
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
	last := leafValue{val: invalidFromInput(r.in)} // as it is written
	var ref *leafRef                               // of the members now, if they are those of the union that it refers to
	first := 0                                     // index of the first reading with one of them
	var refText *string                            // that the other leaf has to have, once a member has given it
	for i := 0; i < len(t.members); {
		m := &t.members[i]
		if m.leafRef != ref || m.target == 0 {
			readings = withTextOnly(readings, first)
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
	readings = withTextOnly(readings, first)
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
// one counts for which it has the same text, as in libyang.
func withTextOnly(readings []leafValue, first int) []leafValue {
	of := readings[first:]
	for _, r := range of {
		if m := r.details().member; m.target != 0 && !m.targetNeeded {
			if len(of) == 1 {
				readings = readings[:first]
			}
			about := *r.details()
			about.textOnly = true
			readings = append(readings, leafValue{val: r.val, about: &about})
		}
	}
	return readings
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

// readAs parses r.in directly into a format-neutral typed Value for a type that
// is not a union, though it may be a member of one.
func (r *valueReader) readAs(t *leafType, check bool) (v leafValue, valid bool, err error) {
	if t.unsupported {
		return leafValue{val: invalidFromInput(r.in)}, false, nil
	}
	in := r.in
	if base := t.Base(); base != cambium.BaseTypeIdentityRef && base != cambium.BaseTypeInstanceIdentifier {
		in = r.withoutMarks().in
	}
	member := t.value.member
	var memberAbout *valueDetails
	if member != nil {
		memberAbout = &t.value
	}
	switch t.Base() {
	case cambium.BaseTypeIdentityRef:
		id, ok := r.identity(t, in)
		if !ok {
			return leafValue{val: invalidFromInput(in)}, false, nil
		}
		return leafValue{
			val:   Value{kind: ValueIdentityref, str: identityQName(id), id: id},
			about: memberAbout,
		}, true, nil
	case cambium.BaseTypeInstanceIdentifier:
		if !isStringLikeWire(in.wire) {
			return leafValue{val: invalidFromInput(in)}, false, nil
		}
		path, ok, err := r.names.path(in.text)
		if !ok {
			return leafValue{val: invalidFromInput(in)}, false, err
		}
		v = leafValue{
			val:   Value{kind: ValueInstanceIdentifier, str: path.text},
			about: &valueDetails{member: member, path: path},
		}
		if _, isXML := r.names.scope.(*xmlNSScope); path.hasAmbiguousKeys() || isXML && path.open {
			v = r.keep(v) // only the document tells what the prefixes of an unknown path mean
		}
		return v, true, err
	}

	val, ok := parseNeutralValue(t.TypeInfo, in, r.isDefault, r.isKey)
	if !ok {
		return leafValue{val: invalidFromInput(in), about: memberAbout}, false, nil
	}
	if check && val.IsValid() {
		var bad []string
		if err := validateValueConstraints(t.TypeInfo, val, "", false, &bad); err != nil || len(bad) > 0 {
			return leafValue{val: invalidFromInput(in), about: memberAbout}, false, err
		}
	}
	return leafValue{val: val, about: memberAbout}, true, nil
}

// parseNeutralValue parses in directly into a format-neutral typed Value for
// non-union, non-identityref, non-instance-identifier YANG types.
func parseNeutralValue(ti cambium.TypeInfo, in rawInput, isDefault, isKey bool) (Value, bool) {
	switch r := ti.Resolved().(type) {
	case cambium.ResolvedString:
		if !isStringLikeWire(in.wire) {
			return Value{}, false
		}
		return Value{kind: ValueStr, str: in.text}, true
	case cambium.ResolvedBoolean:
		if in.wire == rawJSONBool {
			return Value{kind: ValueBool, boolean: in.text == "true"}, true
		}
		if in.wire == rawText {
			s := in.text
			if !isKey {
				s = strings.TrimSpace(s)
			}
			if s == "true" || s == "false" {
				return Value{kind: ValueBool, boolean: s == "true"}, true
			}
		}
		return Value{}, false
	case cambium.ResolvedEmpty:
		if in.wire == rawJSONEmpty {
			return Value{kind: ValueEmpty}, true
		}
		if in.wire == rawText {
			if isKey && in.text != "" {
				return Value{}, false
			}
			if strings.TrimSpace(in.text) == "" {
				return Value{kind: ValueEmpty}, true
			}
		}
		return Value{}, false
	case cambium.ResolvedInt:
		if in.wire == rawText {
			s := in.text
			if isDefault {
				if canonical, ok := cambium.CanonicalIntegerDefault(s, r.Kind); ok {
					s = canonical
				}
			}
			s = strings.TrimSpace(s)
			return parseYANGInt(s, r.Kind, false)
		}
		if integerJSONQuoted(r.Kind) {
			if in.wire != rawJSONString {
				return Value{}, false
			}
			return parseYANGInt(in.text, r.Kind, false)
		}
		if in.wire != rawJSONNumber {
			return Value{}, false
		}
		return parseYANGInt(in.text, r.Kind, true)
	case cambium.ResolvedDecimal64:
		if !isStringLikeWire(in.wire) {
			return Value{}, false
		}
		fd := int(r.FractionDigits().Value())
		num, ok := parseDecimal64(in.text, fd)
		if !ok {
			return Value{}, false
		}
		return Value{kind: ValueDecimal64, dec: NewDecimal64(num, uint8(fd))}, true // #nosec G115 -- YANG fraction-digits is 1..18
	case cambium.ResolvedEnumeration:
		if !isStringLikeWire(in.wire) {
			return Value{}, false
		}
		ev, ok := enumMemberValue(r.Values(), in.text)
		if !ok {
			return Value{}, false
		}
		return Value{kind: ValueEnum, str: in.text, i64: ev}, true
	case cambium.ResolvedBits:
		if !isStringLikeWire(in.wire) {
			return Value{}, false
		}
		s, ok := canonicalBitsString(in.text, r.Values())
		if !ok {
			return Value{}, false
		}
		return Value{kind: ValueBits, str: s}, true
	case cambium.ResolvedBinary:
		if !isStringLikeWire(in.wire) {
			return Value{}, false
		}
		decoded, err := decodeBinaryValue(in.text)
		if err != nil {
			return Value{}, false
		}
		return Value{kind: ValueBinary, str: in.text, b: decoded}, true
	default:
		// ResolvedUnknown or an unresolved/cyclic leafref: accept as opaque
		// invalid-marked ValueKindNone so union matching and Validate do not false-flag.
		return invalidFromInput(in), true
	}
}

// identity finds the identity that a value names, or returns false.
func (r *valueReader) identity(t *leafType, in rawInput) (cambium.Identity, bool) {
	if !isStringLikeWire(in.wire) {
		return cambium.Identity{}, false
	}
	qualifier, local, ok := cutQualifier(in.text)
	if !ok {
		return cambium.Identity{}, false
	}
	for _, id := range t.identities {
		if id.Name() == local && r.names.mean(id.Module(), qualifier, r.module) {
			return id, true
		}
	}
	return cambium.Identity{}, false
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

// identityText returns the name of an identity in the value of a leaf in module m, which
// needs the name of the module only if it is another one (RFC 7951 §6.8).
func identityText(id cambium.Identity, m cambium.Module) string {
	if id.Module() == m {
		return id.Name()
	}
	return identityQName(id)
}

func (v leafValue) isZero() bool { return v.val.kind == ValueKindNone && v.val.invalid == nil }

func (v leafValue) isIdentity() bool { return v.val.kind == ValueIdentityref }

// text returns the canonical form of a value, with the module name also for an identity
// of the module that the leaf is in, as libyang keeps it.
func (v leafValue) text() string {
	if path := v.details().path; path != nil {
		return path.text
	}
	return v.val.CanonicalString()
}

// key returns a text that is only the same for two values of one leaf or leaf-list
// that are surely the same value.
func (v leafValue) key() string {
	place := strconv.Itoa(v.memberPlace()) + ":"
	if path := v.details().path; path != nil {
		return place + path.text + path.key()
	}
	val := v.val
	switch val.kind {
	case ValueInt8, ValueInt16, ValueInt32, ValueInt64:
		return place + strconv.FormatInt(val.i64, 10)
	case ValueUint8, ValueUint16, ValueUint32, ValueUint64:
		return place + strconv.FormatUint(val.u64, 10)
	case ValueDecimal64:
		return place + `"` + val.dec.String()
	case ValueBool:
		return place + strconv.FormatBool(val.boolean)
	case ValueEmpty:
		return place + "[null]"
	case ValueIdentityref:
		return place + `"` + identityQName(val.id)
	case ValueStr, ValueBinary, ValueBits, ValueEnum, ValueInstanceIdentifier:
		return place + `"` + val.str
	case ValueKindNone:
		if val.invalid == nil {
			return place
		}
		if isStringLikeWire(val.invalid.wire) {
			return place + `"` + val.invalid.text
		}
		return place + val.invalid.jsonRaw
	default:
		return place
	}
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

// canonicalBitsString returns a bits value with its bit names in ascending
// position order separated by single spaces (RFC 7950 §9.7.3), or false when
// it names an undefined or duplicate bit.
func canonicalBitsString(s string, values []cambium.EnumValue) (string, bool) {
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
