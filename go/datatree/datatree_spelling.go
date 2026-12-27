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

// spelling is a value for which spell selects a form.
type spelling struct {
	leaf   *xnode
	stored *leafValue // in the tree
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
	tokens, texts := value.jsonForms(r.module), value.xmlForms(r.module, "")
	if !r.isKey { // the identities in a path have a module or prefix, which is not their first form
		tokens, texts = tokens[:1], texts[:1]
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

// spell selects the forms in which the value of the leaf n is written, once the whole
// tree is settled. It keeps the usual ones if no form is read as the same value.
func (v *dataView) spell(n *xnode, stored *leafValue) error {
	written := n.details().written
	if written == nil {
		return nil
	}
	tokens := n.jsonForms(written.module)
	forms := append(n.xmlForms(written.module, ""), n.xmlForms(written.module, "1")...)
	if written.raw != nil {
		tokens = append(tokens, written.raw)
	}
	if scope, ok := written.names.scope.(*xmlNSScope); ok {
		forms = append(forms, xmlForm{written.text, scope.declarations(written.text)})
	}
	token, form := tokens[0], forms[0]
	for _, t := range tokens {
		same, err := v.isReadAs(n, written.fromJSON(t))
		if err != nil {
			return err
		}
		if same {
			token = t
			break
		}
	}
	for _, f := range forms {
		same, err := v.isReadAs(n, written.fromXML(f))
		if err != nil {
			return err
		}
		if same {
			form = f
			break
		}
	}
	about := *stored.details()
	about.xml = &form
	if !v.schema.leafType(n.schema).loose {
		about.written = nil // no change of the tree makes a difference
	}
	*stored = leafValue{token: token, about: &about}
	return nil
}

// isReadAs reports whether r surely reads the value of the leaf n.
func (v *dataView) isReadAs(n *xnode, r valueReader) (bool, error) {
	value, valid, err := r.read(v.schema.leafType(n.schema), true)
	if err != nil || !valid {
		return false, ignoreMatcherError(err)
	}
	left, err := v.read(n, value.allReadings())
	if err != nil {
		return false, ignoreMatcherError(err)
	}
	same, err := v.sameValue(left[0], n.leafValue)
	return same == exists, ignoreMatcherError(err)
}

// ignoreMatcherError drops the error of a pattern that cannot tell whether it matches.
func ignoreMatcherError(err error) error {
	if isMatcherError(err) {
		return nil
	}
	return err
}

// jsonForms returns JSON_IETF tokens that a value of a leaf in module m can have, the
// usual one first.
func (v leafValue) jsonForms(m cambium.Module) []json.RawMessage {
	var texts []string
	about := v.details()
	if v.isIdentity() {
		texts = append(texts, identityText(about.identity, m), identityQName(about.identity))
	} else {
		texts = append(texts, about.path.text)
		bare, ok := writeJSONPath(about.path.nodes, func(key leafValue) string {
			if key.isIdentity() {
				return xmlTextFromToken(key.token)
			}
			return key.text()
		})
		if ok && about.path.nodes != nil {
			texts = append(texts, bare)
		}
	}
	var out []json.RawMessage
	for _, text := range texts {
		out = append(out, jsonStringToken(text))
	}
	return out
}

// xmlForms does the same for XML. The prefixes are those of the modules with the suffix.
func (v leafValue) xmlForms(m cambium.Module, suffix string) []xmlForm {
	form, ok := v.xmlForm(suffix)
	if !ok {
		form = xmlForm{text: v.text()}
	}
	if about := v.details(); v.isIdentity() && about.identity.Module() == m && suffix == "" {
		return []xmlForm{{text: about.identity.Name()}, form}
	}
	return []xmlForm{form}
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

// hasAmbiguousKeys reports whether the usual form of a key can have another meaning.
func (p *instancePath) hasAmbiguousKeys() bool {
	for _, n := range p.nodes {
		for _, pred := range n.preds {
			if slices.ContainsFunc(pred.value.allReadings(), isWritten) {
				return true
			}
		}
	}
	return false
}
