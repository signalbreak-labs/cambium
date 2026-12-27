// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"bytes"
	"cmp"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

// An identityref or instance-identifier has no canonical form (RFC 7950 §9.10.2,
// §9.13.3): an identity of the own module can have the name of the module or not, and
// XML can have any prefix. Its usual form is the one that libyang writes. In a union,
// this form can belong to an earlier member type, although the value as it was written
// did not. Then the value gets the first form that is read as the same value.

// xmlForm is a value as XML text, with the prefixes that it declares.
type xmlForm struct {
	text         string
	declarations []xmlNSDecl
}

// spelling is a value for which spell selects the forms.
type spelling struct {
	leaf   *xnode
	stored *leafValue // in the tree
}

// form is one way to write a value: a JSON_IETF token, or XML text.
type form struct {
	token json.RawMessage
	xml   xmlForm
	value leafValue // that it is read as, or no token if it is not read
	fit   fit
}

// fit tells how well a form stands for a value.
type fit uint8

const (
	sameOrder  fit = iota // it is the value, and has the same place in a list with an order
	sameValue             // it is the value
	otherValue            // it is another one now, but not if the forms of others change that
	noFit
)

// formSearch goes through the forms of a value in one encoding.
type formSearch struct {
	spelling
	inXML bool
	forms []*form // that it has looked at so far; the first one is the usual one
	fit   fit     // of the forms that it tries now
	next  int     // index of the next one
}

// isAmbiguous reports whether the usual form of a value of the member m can belong to one
// of the earlier members of the union, in one of the encodings.
func (r *valueReader) isAmbiguous(value leafValue, m *leafType, earlier []leafType) bool {
	if len(earlier) == 0 {
		return false
	}
	if id := value.details().identity; value.isIdentity() && !r.isKey {
		// Many leaves can have the same identity, and its usual forms are always the same.
		ambiguous, ok := m.ambiguous[id]
		if !ok {
			usual := *r
			usual.raw = nil
			ambiguous = usual.hasOtherReading(value, earlier)
			if m.ambiguous == nil {
				m.ambiguous = make(map[cambium.Identity]bool)
			}
			m.ambiguous[id] = ambiguous
		}
		if !ambiguous {
			return false
		}
	}
	return r.hasOtherReading(value, earlier)
}

// hasOtherReading reports whether one of the types has a value with the usual form of
// the given one.
func (r *valueReader) hasOtherReading(value leafValue, types []leafType) bool {
	written := *r
	written.names.scope = nil // the form that is written now is not a usual one
	first, _ := value.xmlFormAt(&written, 0)
	tokens, texts := []json.RawMessage{value.jsonForm(r.module, 0)}, []xmlForm{first}
	if r.isKey { // an identity in a path has a module or prefix, which is not its first form
		second, _ := value.xmlFormAt(&written, 1)
		tokens, texts = append(tokens, value.jsonForm(r.module, ^uint(0))), append(texts, second)
	}
	var forms []valueReader
	for _, token := range tokens {
		if !bytes.Equal(token, r.raw) { // else the value is of an earlier type if it can be
			forms = append(forms, r.fromJSON(token))
		}
	}
	for _, form := range texts {
		forms = append(forms, r.fromXML(form))
	}
	for i := range types {
		for _, form := range forms {
			if _, valid, err := form.readAs(&types[i], true); valid || err != nil {
				return true // or the pattern of a string cannot tell
			}
		}
	}
	return false
}

// isWritten reports whether spell has to select the forms of a value.
func isWritten(value leafValue) bool { return value.details().written != nil }

// needsJSONForm reports whether it has to do so in JSON_IETF too, not only in XML.
func needsJSONForm(value leafValue) bool {
	return isWritten(value) && !value.details().written.onlyXML
}

// keep returns the value with the form that it was written in.
func (r *valueReader) keep(value leafValue) leafValue {
	about, written := *value.details(), *r
	about.written = &written
	return leafValue{token: value.token, about: &about}
}

// fromJSON returns a reader for another form of the value, as serialization writes it.
func (r *valueReader) fromJSON(token json.RawMessage) valueReader {
	return valueReader{module: r.module, names: r.names.schema.names(r.module, nil), raw: token}
}

func (r *valueReader) fromXML(form xmlForm) valueReader {
	scope := &xmlNSScope{uri: r.module.Namespace()} // of the element
	for _, d := range form.declarations {
		scope = &xmlNSScope{parent: scope, prefix: d.prefix, uri: d.uri}
	}
	return valueReader{module: r.module, names: r.names.schema.names(r.module, scope), text: form.text}
}

// spell selects the forms in which the values are written that need it, once the whole tree
// is settled. A value keeps its usual form if none is read as the same value.
func (v *dataView) spell(roots []*node) error {
	var searches [2][]*formSearch // in JSON_IETF and XML
	for _, s := range v.spelt {
		if !s.leaf.absent && isWritten(s.leaf.leafValue) {
			inJSON := &formSearch{spelling: s}
			if !needsJSONForm(s.leaf.leafValue) {
				inJSON.forms = []*form{{token: s.leaf.token}}
			}
			searches[0] = append(searches[0], inJSON)
			searches[1] = append(searches[1], &formSearch{spelling: s, inXML: true})
		}
	}
	for _, all := range searches {
		all = slices.DeleteFunc(slices.Clone(all), func(s *formSearch) bool { return s.forms != nil })
		if err := v.selectForms(roots, all); err != nil {
			return err
		}
	}
	for i, inJSON := range searches[0] {
		about := *inJSON.stored.details()
		about.xml = &searches[1][i].selected().xml
		if !v.schema.leafType(inJSON.leaf.schema).loose {
			about.written = nil // no change of the tree makes a difference
		}
		*inJSON.stored = leafValue{token: inJSON.selected().token, about: &about}
	}
	return nil
}

// selectForms does so for one encoding. What a form means can depend on the forms of other
// values, and of the value itself. So all of them are read together, until each one has the
// value that it stands for.
func (v *dataView) selectForms(roots []*node, searches []*formSearch) error {
	for _, s := range searches {
		if err := v.nextForm(s); err != nil {
			return err
		}
	}
	for done := false; !done; {
		again := newDataView(v.schema)
		again.forms, again.leaves = make(map[*leafValue]*form), make(map[*leafValue]*xnode)
		open := false
		for _, s := range searches {
			if f := s.selected(); f.value.token != nil {
				again.forms[s.stored] = f
				open = open || f.value.details().readings != nil
			}
		}
		if !open {
			return nil // the usual case
		}
		if err := again.fill(roots); err != nil {
			return err
		}
		done = true
		for _, s := range searches {
			n := again.leaves[s.stored]
			if n == nil {
				continue
			}
			same, err := again.sameValue(n.leafValue, s.leaf.leafValue)
			if err != nil {
				return err
			}
			if same != exists {
				done = false
				if err := v.nextForm(s); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// again returns a copy of the value in the tree of the leaf n, as its form is read.
func (v *dataView) again(n *xnode, stored *leafValue) *leafValue {
	value := *stored
	if f := v.forms[stored]; f != nil {
		value, v.leaves[stored] = f.value, n
	}
	return &value
}

// selected returns the form that nextForm has selected.
func (s *formSearch) selected() *form { return s.forms[max(s.next-1, 0)] }

// nextForm selects the next form, the best ones first, or the usual one if none is left.
func (v *dataView) nextForm(s *formSearch) error {
	for ; s.fit < noFit; s.fit++ {
		for {
			f, err := v.formAt(s, s.next)
			if err != nil {
				return err
			}
			if f == nil {
				break
			}
			s.next++
			if f.fit == s.fit {
				return nil
			}
		}
		s.next = 0
	}
	usual := *s.forms[0]
	usual.value = leafValue{}
	s.forms = []*form{&usual}
	return nil
}

// formAt returns the form with the index i, or nil if there are not so many.
func (v *dataView) formAt(s *formSearch, i int) (*form, error) {
	if i < len(s.forms) {
		return s.forms[i], nil
	}
	written := s.leaf.details().written
	var f form
	var r valueReader
	var ok bool
	if s.inXML {
		if f.xml, ok = s.leaf.xmlFormAt(written, i); ok {
			r = written.fromXML(f.xml)
		}
	} else if f.token, ok = s.leaf.jsonFormAt(written, i); ok {
		r = written.fromJSON(f.token)
	}
	if !ok {
		return nil, nil
	}
	s.forms = append(s.forms, &f)
	return &f, v.readForm(s.leaf, &f, r)
}

// readForm notes what r reads in the place of the leaf n, in the tree as it is.
func (v *dataView) readForm(n *xnode, f *form, r valueReader) error {
	f.fit = noFit
	value, valid, err := r.read(v.schema.leafType(n.schema), true)
	if err != nil || !valid {
		return ignoreMatcherError(err)
	}
	left, err := v.read(n, value.allReadings())
	if err != nil {
		return ignoreMatcherError(err)
	}
	same, err := v.sameValue(left[0], n.leafValue)
	if err != nil {
		return ignoreMatcherError(err)
	}
	switch {
	case same == exists && n.hasOrderOf(value):
		f.fit = sameOrder
	case same == exists:
		f.fit = sameValue
	case value.details().readings != nil:
		f.fit = otherValue
	default:
		return nil
	}
	f.value = value
	return nil
}

// hasOrderOf reports whether the leaf n and a value have the same place in a list that is
// ordered by the system, which depends on the first reading.
func (n *xnode) hasOrderOf(value leafValue) bool {
	if !hasOrder(n.schema) {
		return true
	}
	ti, _ := n.schema.LeafType()
	ti = realType(ti)
	return compareOrderKeys(n.allReadings()[0].orderKey(ti), value.orderKey(ti)) == 0
}

// hasOrder reports whether the system orders the values of a leaf or leaf-list, or the
// entries that have them as keys.
func hasOrder(sn cambium.SchemaNodeRef) bool {
	if sn.IsListKey() {
		list, _ := sn.Parent()
		return systemOrdered(list)
	}
	return systemOrdered(sn)
}

// ignoreMatcherError drops the error of a pattern that cannot tell whether it matches.
func ignoreMatcherError(err error) error {
	if isMatcherError(err) {
		return nil
	}
	return err
}

// jsonFormAt returns the form in JSON_IETF with the index i. A name of the own module can be
// without the name of the module, also in the key of a path. The last one is as it was
// written.
func (v leafValue) jsonFormAt(written *valueReader, i int) (json.RawMessage, bool) {
	keys := 1 // that have two forms
	if !v.isIdentity() {
		keys = 0
		v.jsonText(func(leafValue) bool { keys++; return false })
		keys = min(keys, maxKeyForms)
	}
	if i == 1<<keys {
		return written.raw, written.raw != nil
	}
	return v.jsonForm(written.module, uint(i)), i < 1<<keys
}

// maxKeyForms limits the number of keys in a path that jsonFormAt gives each its own form.
const maxKeyForms = 6

// jsonForm returns the form in which other tells for each name whether it is in its other
// form: for an identity, that is with the name of the module, and for those in the keys of
// a path, without. The value is that of a leaf in module m.
func (v leafValue) jsonForm(m cambium.Module, other uint) json.RawMessage {
	if v.isIdentity() {
		id := v.details().identity
		if other != 0 {
			return jsonStringToken(identityQName(id))
		}
		return jsonStringToken(identityText(id, m))
	}
	first := 0 // the keys that need a certain form come first, as most paths have no others that do
	v.jsonText(func(key leafValue) bool {
		if needsJSONForm(key) {
			first++
		}
		return false
	})
	written, usual := 0, first
	text, ok := v.jsonText(func(key leafValue) bool {
		next := &usual
		if needsJSONForm(key) {
			next = &written
		}
		*next++
		return other>>(min(*next, maxKeyForms)-1)&1 != 0
	})
	if !ok {
		text = v.text()
	}
	return jsonStringToken(text)
}

// jsonText returns the text of a key or path in JSON_IETF. bare tells which identities are
// without the name of their module if they are of the module that the key is in. ok is
// false if a key has both quotes.
func (v leafValue) jsonText(bare func(leafValue) bool) (text string, ok bool) {
	path := v.details().path
	switch {
	case v.isIdentity() && !bytes.ContainsRune(v.token, ':') && bare(v):
		return xmlTextFromToken(v.token), true
	case path == nil || path.nodes == nil:
		return v.text(), true
	}
	valid := true
	text, ok = writeJSONPath(path.nodes, func(key leafValue) string {
		text, ok := key.jsonText(bare)
		valid = valid && ok
		return text
	})
	return text, ok && valid
}

// xmlFormAt returns the form in XML with the index i. Each prefix can have a number, in
// case that another member type accepts the one before. One of the forms is as it was
// written.
func (v leafValue) xmlFormAt(written *valueReader, i int) (xmlForm, bool) {
	if id := v.details().identity; v.isIdentity() && id.Module() == written.module {
		if i == 0 {
			return xmlForm{text: id.Name()}, true
		}
		i--
	}
	const numbers = 9
	if scope, ok := written.names.scope.(*xmlNSScope); ok && i >= 2 {
		if i == 2 {
			return xmlForm{written.text, scope.declarations(written.text)}, true
		}
		i--
	}
	suffix := ""
	if i > 0 {
		suffix = strconv.Itoa(i)
	}
	form, ok := v.xmlForm(suffix)
	if !ok {
		form = xmlForm{text: v.text()}
	}
	return form, i <= numbers
}

// xmlForm returns the form in which each name has the prefix of its module with the
// suffix. If another module in the value has the same one, a number follows.
func (v leafValue) xmlForm(suffix string) (form xmlForm, ok bool) {
	prefix := func(m cambium.Module) string {
		for _, d := range form.declarations {
			if d.uri == m.Namespace() {
				return d.prefix
			}
		}
		d := xmlNSDecl{prefix: m.Prefix() + suffix, uri: m.Namespace()}
		taken := func(other xmlNSDecl) bool { return other.prefix == d.prefix }
		for i := 1; slices.ContainsFunc(form.declarations, taken); i++ {
			d.prefix = m.Prefix() + suffix + strconv.Itoa(i)
		}
		form.declarations = append(form.declarations, d)
		return d.prefix
	}
	form.text, ok = v.prefixedText(prefix)
	return form, ok
}

// declarations returns the bindings of the prefixes that a value can use, in the order in
// which it uses them.
func (s *xmlNSScope) declarations(value string) []xmlNSDecl {
	var out []xmlNSDecl
	seen := map[string]bool{"": true}
	for ; s != nil; s = s.parent {
		if !seen[s.prefix] && s.uri != "" && strings.Contains(value, s.prefix+":") {
			out = append(out, xmlNSDecl{prefix: s.prefix, uri: s.uri})
		}
		seen[s.prefix] = true
	}
	slices.SortStableFunc(out, func(a, b xmlNSDecl) int {
		return cmp.Compare(strings.Index(value, a.prefix+":"), strings.Index(value, b.prefix+":"))
	})
	return out
}

// declaresPrefixOfKey reports whether the usual form of a path in XML declares a prefix that
// a string in one of its keys has, so that the string can become the name of an identity.
func (v leafValue) declaresPrefixOfKey() bool {
	texts := v.details().path.keysLikeNames()
	if texts == nil {
		return false
	}
	form, _ := v.xmlForm("")
	return slices.ContainsFunc(form.declarations, func(d xmlNSDecl) bool {
		return slices.ContainsFunc(texts, func(text string) bool { return strings.Contains(text, d.prefix+":") })
	})
}

// keysLikeNames returns the strings with a colon in the keys of a path, also of those in a
// key, that an earlier member type could accept as a name.
func (p *instancePath) keysLikeNames() (texts []string) {
	for _, n := range p.nodes {
		for _, pred := range n.preds {
			about := pred.value.details()
			switch text := pred.value.text(); {
			case about.path != nil:
				texts = append(texts, about.path.keysLikeNames()...)
			case about.member != nil && !pred.value.isIdentity() && strings.ContainsRune(text, ':'):
				earlier := p.names.schema.leafType(pred.leaf).members[:about.member.place-1]
				if slices.ContainsFunc(earlier, func(t leafType) bool {
					return t.Base() == cambium.BaseTypeIdentityRef || t.Base() == cambium.BaseTypeInstanceIdentifier
				}) {
					texts = append(texts, text)
				}
			}
		}
	}
	return texts
}

// hasAmbiguousKeys reports whether the usual form of a key can have another meaning.
func (p *instancePath) hasAmbiguousKeys() bool {
	for _, n := range p.nodes {
		for _, pred := range n.preds {
			if slices.ContainsFunc(pred.value.allReadings(), needsJSONForm) {
				return true
			}
		}
	}
	return false
}
