// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

// Names in comparisons. The names in the value of an identityref or
// instance-identifier are module names, as in JSON_IETF, but those in an
// expression are prefixes of the module that it is written in (RFC 7950 §6.4.1).
//
// The text of an identity has the prefix that the module of the expression uses
// (§9.10.3). All strings are compared with this text, except for a literal of the
// expression, in which the name is resolved, so that it need not have a prefix.
//
// The RFC does not say which text an instance-identifier has in an expression. What a
// name in a string means for it depends on where the string comes from:
//   - Text of the expression is resolved for a comparison with such a value.
//   - Text of nodes is literal, whatever it looks like.
//   - The text of an instance-identifier means what the node means.
//
// It makes no difference whether a function has made the string, as long as it has
// not changed the text. A function can also put together text from several places, or
// leave out some of it. Then the string can have more than one meaning, and only a
// result that is the same for all of them is known.

// nameKind tells how the text of an operand names schema nodes or identities.
type nameKind uint8

const (
	noNames      nameKind = iota
	identityName          // "module:identity"
	pathName              // an instance-identifier
	otherNames            // in a string with the text of an instance-identifier and more
	nameKinds
)

// operandText is the text of an operand, as it is or for a comparison with a
// value of some nameKind.
type operandText struct {
	text  string
	path  *instancePath // that the text means, or nil
	other *operandText  // what the text can mean instead, or nil
}

// equalTexts compares two texts. known is false if the result can be wrong because a
// prefix or the type of a key is not known.
func (ev *evaluator) equalTexts(t, u *operandText) (equal, known bool, err error) {
	equal, known, err = ev.equalAsRead(t, u)
	for known && err == nil && (t.other != nil || u.other != nil) {
		// Two texts that both have another meaning have it for the same reason.
		t, u = cmp.Or(t.other, t), cmp.Or(u.other, u)
		var same bool
		same, known, err = ev.equalAsRead(t, u)
		known = known && same == equal
	}
	return equal, known, err
}

func (ev *evaluator) equalAsRead(t, u *operandText) (equal, known bool, err error) {
	if t.path != nil && u.path != nil {
		same, err := ev.samePath(t.path, u.path)
		return same == exists, same == exists || same == missing, err
	}
	equal = t.text == u.text
	if t.path == nil && u.path == nil {
		return equal, true, nil
	}
	// The other text names no node. It can be the same by chance if the path has
	// the prefixes of a document.
	p := cmp.Or(t.path, u.path)
	if p.openKeys {
		return equal, looseKey(t.text) != looseKey(u.text), nil
	}
	return equal, !equal || !p.open || p.names.scope == nil, nil
}

// resolveNames returns the meaning of a string for a comparison with a value of the
// given kind, if some of its text is from the expression. A name that does not resolve
// stays as written.
func (ev *evaluator) resolveNames(v xval, kind nameKind) (*operandText, error) {
	t, err := ev.resolveText(v.s, kind)
	marked := v.markNames()
	if err != nil || marked == v.s {
		return t, err
	}
	// Such a name can be one of a module, like in text that is only from nodes.
	u := &operandText{text: v.s}
	if kind == pathName {
		if u, err = ev.readPath(marked, mixedScope{ev: ev}); err != nil {
			return nil, err
		}
	}
	u.other = t
	return u, nil
}

// resolveText does the same for text of the expression.
func (ev *evaluator) resolveText(text string, kind nameKind) (*operandText, error) {
	if kind == pathName {
		return ev.resolvePath(text)
	}
	t := &operandText{text: text}
	prefix, local, ok := cutQualifier(text)
	if !ok {
		return t, nil
	}
	// A name without a prefix belongs to the module that the expression is written in.
	if mod, ok := ev.module.ResolvePrefix(prefix); ok {
		t.text = mod.Name() + ":" + local
	} else if ev.hasSubmodules() {
		// The prefix can be that of the belongs-to statement of a submodule, or unknown.
		t.text, t.other = ofNode+text, &operandText{text: ev.module.Name() + ":" + local}
	}
	return t, nil
}

// ofNode is the mark for a name in front of a colon that a node has in its text. The same
// word can be a prefix of the expression at another place. No value can have this
// character.
const ofNode = "\x00"

// markNames returns the string with a mark after each word in front of a colon that nodes
// have at least a part of.
func (v xval) markNames() string {
	if strings.Contains(v.s, ofNode) {
		return v.s // not valid in any case
	}
	var b strings.Builder
	marked := false // the word, if there is a colon now
	for _, p := range v.parts {
		for _, c := range []byte(p.s) {
			switch {
			case isNameChar(rune(c)):
				marked = marked || p.leaf != nil && !p.leaf.isIdentity() // that has a prefix
			case c == ':' && marked:
				b.WriteString(ofNode)
				fallthrough
			default:
				marked = false
			}
			b.WriteByte(c)
		}
	}
	return cmp.Or(b.String(), v.s)
}

// mixedScope resolves the prefixes of the expression, but takes a name with the mark
// ofNode for the name of a module.
type mixedScope struct{ ev *evaluator }

func (s mixedScope) namespace(prefix string) (string, bool) {
	name, marked := strings.CutSuffix(prefix, ofNode)
	if !marked {
		return schemaScope{module: s.ev.module}.namespace(prefix)
	}
	for _, m := range s.ev.schema.knownTo(s.ev.module) {
		if m.Name() == name {
			return m.Namespace(), true
		}
	}
	return "", false
}

// hasSubmodules reports whether the expression may be written in a submodule,
// whose belongs-to prefix cambium.Module does not resolve.
func (ev *evaluator) hasSubmodules() bool { return len(ev.module.Includes()) > 0 }

// submoduleScope takes a prefix that does not resolve in the module for the
// belongs-to prefix of a submodule.
type submoduleScope struct{ module cambium.Module }

func (s submoduleScope) namespace(prefix string) (string, bool) {
	if m, ok := s.module.ResolvePrefix(prefix); ok {
		return m.Namespace(), true
	}
	return s.module.Namespace(), true
}

// writtenPath is the text of an instance-identifier in an expression of a module.
type writtenPath struct {
	module cambium.Module
	text   string
}

// resolvePath finds the node that an instance-identifier in an expression names. The
// values of its keys mean what they would mean in a leaf of the tree.
// Any other text is returned as it is, also a path in which a name has no prefix
// (RFC 7950 §9.13.2).
func (ev *evaluator) resolvePath(text string) (*operandText, error) {
	key := writtenPath{module: ev.module, text: text}
	if t, ok := ev.paths[key]; ok {
		return t, nil
	}
	t, err := ev.readPath(text, schemaScope{module: ev.module})
	if err != nil {
		return nil, err
	}
	if ev.hasSubmodules() {
		other, err := ev.readPath(text, submoduleScope{module: ev.module})
		if err != nil {
			return nil, err
		}
		t.other = other
	}
	if t.path == nil || !t.path.openKeys {
		ev.paths[key] = t
	}
	return t, nil
}

func (ev *evaluator) readPath(text string, scope valueScope) (*operandText, error) {
	t := &operandText{text: strings.ReplaceAll(text, ofNode, "")}
	p, _, err := ev.schema.names(ev.module, scope).path(text)
	if err != nil || p == nil || p.nodes == nil {
		return t, err
	}
	value, err := ev.readKeys(leafValue{about: &valueDetails{path: p}})
	t.path = value.details().path
	return t, err
}

// asOperand returns a leaf or leaf-list instance as an operand.
func (n *xnode) asOperand() *operand {
	if n.operand != nil {
		return n.operand
	}
	o := &operand{operandText: operandText{text: n.value, path: n.details().path}, leaf: n, ofNodes: true}
	switch {
	case n.isIdentity():
		o.kind, o.text = identityName, n.text()
	case o.path != nil:
		o.kind = pathName
	}
	n.operand = o
	return o
}

// textOperand returns a string as an operand.
func (ev *evaluator) textOperand(v xval) *operand {
	if len(v.parts) == 1 && v.parts[0].named() && v.parts[0].whole() {
		return v.parts[0].leaf.asOperand()
	}
	if slices.ContainsFunc(v.parts, textPart.named) {
		t, known := ev.forms(v.parts)
		return &operand{operandText: t, kind: otherNames, opaque: !known}
	}
	ofExpression := v.parts == nil || slices.ContainsFunc(v.parts, func(p textPart) bool { return p.leaf == nil })
	return &operand{operandText: operandText{text: v.s}, literal: v.literal && ev.hasKnownPrefix(v.s), ofNodes: !ofExpression}
}

// hasKnownPrefix reports whether the name in a literal can be resolved.
func (ev *evaluator) hasKnownPrefix(name string) bool {
	prefix, _, ok := cutQualifier(name)
	_, known := ev.module.ResolvePrefix(prefix)
	return ok && known || ev.hasSubmodules()
}

// writtenIdentity is an identity in an expression of a module.
type writtenIdentity struct {
	module cambium.Module
	id     cambium.Identity
}

// prefixedName returns the text that an identity has in the expression.
func (ev *evaluator) prefixedName(n *xnode) (string, error) {
	if ev.hasSubmodules() {
		return "", errUnknown // the prefixes are not known
	}
	key := writtenIdentity{module: ev.module, id: n.details().identity}
	text, ok := ev.names[key]
	if !ok {
		text = ev.prefixOf(key.id.Module()) + ":" + key.id.Name()
		ev.names[key] = text
	}
	return text, nil
}

// compareForms compares two operands of which one is a string that has the text of an
// instance-identifier and more.
func (ev *evaluator) compareForms(l, r *operand) (bool, error) {
	var texts [2]operandText
	for i, o := range []*operand{l, r} {
		texts[i] = o.operandText
		switch o.kind {
		case identityName:
			text, err := ev.prefixedName(o.leaf)
			if err != nil {
				return false, err
			}
			texts[i] = operandText{text: text}
		case pathName:
			t, known := ev.forms([]textPart{{s: o.leaf.value, leaf: o.leaf}})
			if !known {
				return false, errUnknown
			}
			texts[i] = t
		}
	}
	equal, known, err := ev.equalTexts(&texts[0], &texts[1])
	if err == nil && !known {
		err = errUnknown
	}
	return equal, err
}

// forms returns a string that has the text of an instance-identifier in it. The names in
// that are prefixes in RFC 7950 (§9.13.2), but names of modules in libyang. known is false if a function has cut such a text, as
// it depends on the names where that would be, or if one of the modules is not known.
func (ev *evaluator) forms(parts []textPart) (t operandText, known bool) {
	if ev.hasSubmodules() {
		return t, false // the prefixes are not known
	}
	var modules, prefixes strings.Builder
	for _, p := range parts {
		module, prefix := p.s, p.s
		if p.named() {
			prefix, known = p.leaf.prefixedText(ev.prefixOf)
			if !known || p.isCut() || p.leaf.isUnknownPath() || p.leaf.hasOpenKeys() {
				return t, false
			}
			module = p.leaf.text()
		}
		modules.WriteString(module)
		prefixes.WriteString(prefix)
	}
	return operandText{text: modules.String(), other: &operandText{text: prefixes.String()}}, true
}

// prefixOf returns the prefix that the expression has for a module, or the name of the
// module if it has none, which the RFC does not provide for.
func (ev *evaluator) prefixOf(m cambium.Module) string {
	if m == ev.module {
		return m.Prefix()
	}
	for _, imp := range ev.module.Imports() {
		if dep, ok := ev.module.ResolvePrefix(imp.Prefix); ok && dep == m {
			return imp.Prefix
		}
	}
	return m.Name()
}

// looseText writes a path without nodes so that all forms of one path give the same
// text, whatever the types of its keys are. Two paths with the same text need not
// be the same.
func (p *instancePath) looseText() string {
	if p.loose == "" {
		p.loose = looseText(p.steps, p.names.looseModule)
	}
	return p.loose
}

// looseKey returns a text that is the same for all forms of one value, in whatever type
// and encoding. Two values with the same one need not be the same.
func looseKey(text string) string {
	return looseValue(text, "", func(string, string) string { return "" })
}

func looseText(steps []iidStep, moduleOf func(qualifier, parent string) string) string {
	var b strings.Builder
	module := ""
	for _, s := range steps {
		module = moduleOf(s.qual, module)
		fmt.Fprintf(&b, "/%s:%s", module, s.name)
		for _, pred := range s.preds {
			value := pred.value
			if pred.kind != iidPredPos {
				value = looseValue(value, module, moduleOf)
			}
			fmt.Fprintf(&b, "[%d %s=%q]", pred.kind, pred.name, value)
		}
	}
	return b.String()
}

// looseModule returns the name of the module that a name in a path belongs to, or
// its namespace in a value from XML. parent is the module of a name without a
// qualifier in JSON_IETF form.
func (n valueNames) looseModule(qualifier, parent string) string {
	switch {
	case n.scope != nil:
		ns, _ := n.scope.namespace(qualifier)
		return ns
	case qualifier == "":
		return parent
	default:
		return qualifier
	}
}

// looseValue does the same as looseText for the value of a key: a path, a number,
// the name of an identity, or bits.
func looseValue(value, module string, moduleOf func(qualifier, parent string) string) string {
	trimmed := strings.TrimSpace(value)
	if steps, ok := parseInstanceIdentifier(trimmed); ok {
		return looseText(steps, moduleOf)
	}
	if decimal64Lexical.MatchString(trimmed) {
		return looseNumber(trimmed)
	}
	name := iidParser{s: trimmed}
	if qual, local, ok := name.qname(); ok && name.i == len(trimmed) {
		return moduleOf(qual, module) + ":" + local
	}
	bits := strings.Fields(value)
	for _, bit := range bits {
		if name := (iidParser{s: bit}); !name.isIdent() {
			return value
		}
	}
	slices.Sort(bits)
	return strings.Join(bits, " ")
}

// looseNumber drops what does not change the value of a decimal number.
func looseNumber(s string) string {
	whole, fraction, _ := strings.Cut(strings.TrimLeft(s, "+-"), ".")
	number := strings.TrimLeft(whole, "0")
	if number == "" {
		number = "0"
	}
	if fraction = strings.TrimRight(fraction, "0"); fraction != "" {
		number += "." + fraction
	}
	if s[0] == '-' && number != "0" {
		number = "-" + number
	}
	return number
}
