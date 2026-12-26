// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

// Names in comparisons. The names in the value of an identityref or
// instance-identifier are module names, as in JSON_IETF, but those in an
// expression are prefixes of the module that it is written in (RFC 7950 §6.4.1,
// §9.10.3). Text is therefore resolved for a comparison with such a value.

// operandText is the text of an operand, as it is or for a comparison with a
// value of some nameKind.
type operandText struct {
	text string
	path *instancePath // that the text means, or nil

	// other is the meaning of the text if a prefix in it that does not resolve is
	// that of the belongs-to statement of a submodule.
	other *operandText
}

var errUnknownNames = errors.New("unsupported: comparison that depends on what the schema does not tell about names")

// equals compares two texts. known is false if the result can be wrong because a
// prefix or the type of a key is not known.
func (t *operandText) equals(u *operandText) (equal, known bool, err error) {
	equal, known, err = t.equalAsRead(u)
	if err != nil || t.other == nil && u.other == nil {
		return equal, known, err
	}
	if t.other != nil {
		t = t.other
	}
	if u.other != nil {
		u = u.other
	}
	otherEqual, otherKnown, err := t.equalAsRead(u)
	return equal, known && otherKnown && equal == otherEqual, err
}

func (t *operandText) equalAsRead(u *operandText) (equal, known bool, err error) {
	if t.path != nil && u.path != nil {
		return t.path.same(u.path)
	}
	equal = t.text == u.text
	if t.path == nil && u.path == nil {
		return equal, true, nil
	}
	// The other text names no node. It can be the same by chance if the path has
	// the prefixes of a document.
	p := cmp.Or(t.path, u.path)
	return equal, !equal || !p.open || p.names.scope == nil, nil
}

// resolveNames returns the meaning of text in an expression for a comparison with
// a value of the given kind. A name that does not resolve stays as written.
func (ev *evaluator) resolveNames(text string, kind nameKind) (*operandText, error) {
	if kind == pathName {
		return ev.resolvePath(text)
	}
	mod, local, ok := ev.resolveIdentityName(text)
	if ok {
		return &operandText{text: mod.Name() + ":" + local}, nil
	}
	t := &operandText{text: text}
	if ev.hasSubmodules() {
		t.other = &operandText{text: ev.module.Name() + ":" + local}
	}
	return t, nil
}

// resolveIdentityName resolves the name of an identity in an expression. A name
// without a prefix belongs to the module that the expression is written in.
func (ev *evaluator) resolveIdentityName(qname string) (mod cambium.Module, local string, ok bool) {
	prefix, local, qualified := strings.Cut(qname, ":")
	if !qualified {
		prefix, local = "", qname
	}
	mod, ok = ev.module.ResolvePrefix(prefix)
	return mod, local, ok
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

// resolvePath finds the node that an instance-identifier in an expression names.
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
	ev.paths[key] = t
	return t, nil
}

func (ev *evaluator) readPath(text string, scope valueScope) (*operandText, error) {
	t := &operandText{text: text}
	steps, ok := parseInstanceIdentifier(text)
	if !ok || !allPrefixed(steps) {
		return t, nil
	}
	p, _, err := ev.schema.names(ev.module, scope).path(text, false)
	if p != nil && p.nodes != nil {
		t.path = p
	}
	return t, err
}

func allPrefixed(steps []iidStep) bool {
	for _, s := range steps {
		if s.qual == "" {
			return false
		}
		for _, p := range s.preds {
			if p.kind == iidPredKey && p.qual == "" {
				return false
			}
		}
	}
	return true
}

// leafOperand returns a leaf or leaf-list instance as an operand.
func leafOperand(n *xnode) *operand {
	o := &operand{operandText: operandText{text: n.value, path: n.path}}
	switch {
	case n.isIdentity():
		o.kind, o.text = identityName, n.text()
	case n.path != nil:
		o.kind = pathName
	}
	return o
}

// looseText writes a path without nodes so that all forms of one path give the same
// text, whatever the types of its keys are. Two paths with the same text need not
// be the same.
func (p *instancePath) looseText() string {
	if p.loose == "" {
		p.loose = p.names.looseText(p.steps)
	}
	return p.loose
}

func (n valueNames) looseText(steps []iidStep) string {
	var b strings.Builder
	module := ""
	for _, s := range steps {
		module = n.looseModule(s.qual, module)
		fmt.Fprintf(&b, "/%s:%s", module, s.name)
		for _, pred := range s.preds {
			value := pred.value
			if pred.kind != iidPredPos {
				value = n.looseValue(value, module)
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
func (n valueNames) looseValue(value, module string) string {
	trimmed := strings.TrimSpace(value)
	if steps, ok := parseInstanceIdentifier(trimmed); ok {
		return n.looseText(steps)
	}
	if decimal64Lexical.MatchString(trimmed) {
		return looseNumber(trimmed)
	}
	name := iidParser{s: trimmed}
	if qual, local, ok := name.qname(); ok && name.i == len(trimmed) {
		return n.looseModule(qual, module) + ":" + local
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
