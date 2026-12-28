// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

// checkInstanceIdentifier validates a require-instance instance-identifier leaf
// (O8 slice 4c): the node that the value names must exist. The check is SKIPPED if
// the value names a module that is not known, or if it depends on such a name in
// the value of a key — never a wrong verdict. A value that is not an
// instance-identifier at all is reported by validateValue.
func (v *dataView) checkInstanceIdentifier(n *xnode, out *[]string) error {
	path := n.details().path
	if !n.hasSchema || !n.leaf || path == nil {
		return nil
	}
	if t := v.schema.leafType(n.schema); t.members != nil || !t.needsNode {
		return nil
	}
	if path.open && path.nodes == nil && v.strict {
		return fmt.Errorf("%w: %s: instance-identifier %q references an unknown module", ErrUnsupportedValidation, xnodePath(n), n.value)
	}
	found, _, err := v.locate(v.root, path.nodes)
	if err == nil && found == missing {
		*out = append(*out, fmt.Sprintf("%s: instance-identifier %q references a non-existent instance", xnodePath(n), n.value))
	}
	return err
}

// locate reports whether there is, or may be, an instance of the path below parent. at
// is that instance or, if there is none, the last node on the way to it. It is nil if
// open values decide which one that is.
func (v *dataView) locate(parent *xnode, path []iidNode) (found existence, at *xnode, err error) {
	if len(path) == 0 {
		return exists, parent, nil
	}
	at = parent
	for _, n := range v.candidates(parent, path[0]) {
		start := len(v.waits)
		selected, err := v.selects(path[0].preds, n)
		if err != nil {
			return missing, nil, err
		}
		selected = min(selected, v.presence(n))
		if selected == missing {
			v.waits = v.waits[:start]
			continue
		}
		below, last, err := v.locate(n, path[1:])
		if err != nil {
			return missing, nil, err
		}
		is := min(selected, below)
		switch {
		case selected == undecided || is == undecided:
			at = nil
		case at == parent || at != nil && is > found:
			at = last
		}
		if found = max(found, is); found == exists {
			break
		}
	}
	return found, at, nil
}

// candidates returns the instances below parent that a step of a path can select. There
// can be others, except for a position. Only state data has one, where all defaults of a
// leaf-list are in use or none.
func (v *dataView) candidates(parent *xnode, step iidNode) []*xnode {
	nodes := parent.childrenNamed(schemaNodeKey(step.node))
	if len(step.preds) == 1 && step.preds[0].kind == iidPredPos {
		pos, err := strconv.Atoi(step.preds[0].pos)
		if err != nil || pos > len(nodes) {
			return nil // also if the number is too large for an int
		}
		return nodes[pos-1 : pos]
	}
	if len(nodes) <= fewNodes {
		return nodes
	}
	key := setStart{start: parent, node: step.node}
	set := v.sets[key]
	if set == nil {
		set = &nodeSet{nodes: nodes, places: []leafPlace{{}}}
		if step.node.IsList() {
			set.places = nil
			for _, k := range childRefs(step.node.ListKeys()) {
				set.places = append(set.places, leafPlace{name: schemaNodeKey(k)})
			}
		}
		v.sets[key] = set
	}
	texts := make([]*textSet, len(set.places))
	for i, place := range set.places {
		for _, pred := range step.preds {
			if pred.leafName() == place.name {
				texts[i] = &textSet{}
				texts[i].add(slices.Values(pred.value.allReadings()))
			}
		}
	}
	return v.withTexts(set, texts)
}

// selects reports whether the predicates hold, or may hold, for one of the candidates.
func (v *dataView) selects(preds []iidValuePred, n *xnode) (existence, error) {
	selected := exists
	for _, pred := range preds {
		if pred.kind == iidPredPos {
			continue
		}
		l := n.leafNamed(pred.leafName())
		if l == nil {
			return missing, nil
		}
		is, err := v.hasKeyValue(l, pred.value)
		if err != nil || is == missing {
			return missing, err
		}
		selected = min(selected, is)
	}
	return selected, nil
}

// hasKeyValue reports whether the key l has, or may have, the value in a path. That one
// means what it would mean in l. If no member type accepts it there, it is no key.
func (v *dataView) hasKeyValue(l *xnode, value leafValue) (existence, error) {
	readings := value.allReadings()
	open := value.details().readings != nil
	if open {
		start := len(v.waits)
		var err error
		if readings, err = v.read(l, readings); err != nil {
			return missing, err
		}
		if l.open != nil && sameReadings(l.open.readings, readings) {
			v.waits = v.waits[:start]
			return exists, nil // whatever the tree decides, it does so for both
		}
	}
	return forAll(readings, func(r leafValue) (existence, error) {
		if open && !r.isAccepted() {
			return missing, nil
		}
		return v.matches(l, r, v.sameValue)
	})
}

// isAccepted reports whether a member type accepts a reading of a value.
func (v leafValue) isAccepted() bool {
	about := v.details()
	return about.member != nil || about.path != nil
}

// sameReadings reports whether the tree has to select the same one of the readings a and b
// for one leaf, and one of them is valid in any case.
func sameReadings(a, b []leafValue) bool {
	return b[len(b)-1].isAccepted() && slices.EqualFunc(a, b, func(a, b leafValue) bool {
		return a.details().path == nil && a.details().member == b.details().member && a.text() == b.text()
	})
}

// readKeys returns the value with the readings that the keys can still have in the entries
// that the path selects, or in new ones where there are none. It returns the value as it
// is if the tree has decided nothing about them.
func (v *dataView) readKeys(value leafValue) (leafValue, error) {
	if !value.hasOpenKeys() {
		return value, nil
	}
	path, start := value.details().path, len(v.waits)
	_, at, err := v.locate(v.root, path.nodes)
	if err != nil || at == nil {
		return value, err
	}
	v.waits = v.waits[:start]
	var on []*xnode // the nodes on the way
	for n := at; n.parent != nil; n = n.parent {
		on = append(on, n)
	}
	slices.Reverse(on)
	for _, step := range path.nodes[len(on):] {
		parent := v.root
		if len(on) > 0 {
			parent = on[len(on)-1]
		}
		on = append(on, dummyMissingNode(parent, step.node))
	}
	changed := false
	read, err := value.withKeys(func(step int, key iidValuePred) (leafValue, error) {
		l := on[step].leafNamed(key.leafName())
		if l == nil {
			l = dummyMissingNode(on[step], key.leaf)
		}
		readings := key.value.allReadings()
		left, err := v.read(l, readings)
		if err != nil {
			return leafValue{}, err
		}
		if len(left) > 1 || left[0].hasOpenKeys() {
			changed = changed || len(left) < len(readings) || left[0].about != readings[0].about
			return left[0].withReadings(left), nil
		}
		changed = true
		if !left[0].isAccepted() {
			// There is no such entry, but the path can still be valid if it needs no
			// instance. Like in libyang, the key has the first of all its meanings.
			return left[0].details().readings[0].withFirstKeys().withReadings(nil), nil
		}
		return left[0].withReadings(nil), nil
	})
	if err != nil || !changed {
		return value, err
	}
	return read, nil
}

// hasOpenKeys reports whether v is a path with a key that the tree has not decided yet.
func (v leafValue) hasOpenKeys() bool {
	path := v.details().path
	return path != nil && path.openKeys
}

// withFirstKeys returns the value with the first reading of each key that is open.
func (v leafValue) withFirstKeys() leafValue {
	if !v.hasOpenKeys() {
		return v
	}
	first, _ := v.withKeys(func(_ int, key iidValuePred) (leafValue, error) {
		return key.value.withFirstKeys().withReadings(nil), nil
	})
	return first
}

// withKeys returns the value of a path with other values for the keys that are open.
func (v leafValue) withKeys(read func(step int, key iidValuePred) (leafValue, error)) (leafValue, error) {
	old := v.details().path
	path := &instancePath{nodes: slices.Clone(old.nodes), names: old.names}
	for i := range path.nodes {
		preds := slices.Clone(path.nodes[i].preds)
		for j := range preds {
			key := &preds[j]
			if key.value.details().readings != nil {
				value, err := read(i, *key)
				if err != nil {
					return leafValue{}, err
				}
				key.value = value
				path.openKeys = path.openKeys || value.details().readings != nil
			}
			path.open = path.open || key.value.isUnknownPath()
		}
		path.nodes[i].preds = preds
	}
	var ok bool
	if path.text, ok = jsonPath(path.nodes); !ok {
		path.text = old.text // both quotes are in the new value
	}
	about := *v.details()
	about.path, about.readings = path, nil
	return leafValue{val: Value{kind: ValueInstanceIdentifier, str: path.text}, about: &about}, nil
}

// Instance-identifier values (RFC 7950 §9.13) are paths to data nodes, and
// their text depends on the encoding: XML qualifies every node name with a
// prefix bound by the document's xmlns declarations, JSON_IETF (RFC 7951
// §6.11) qualifies the first node, and each node whose module differs from its
// parent's, with the module name. datatree keeps the canonical JSON_IETF form
// (as libyang does) and converts at the format boundary by resolving each node
// against the schema. A value that is not valid is kept as written.

// instancePath is the value of an instance-identifier that names a node, or that
// may do so.
type instancePath struct {
	text  string    // canonical JSON_IETF form, or as written if there are no nodes
	nodes []iidNode // the path, or nil if it needs a module that is not known
	names valueNames

	open     bool // it needs a module that is not known, maybe only in the value of a key
	openKeys bool // the tree decides what the value of a key means

	steps []iidStep                               // the path as written, if there are no nodes
	loose string                                  // see looseText
	from  map[cambium.SchemaNodeRef]*instancePath // results of startingAt
}

type iidPredKind uint8

const (
	iidPredKey      iidPredKind = iota // [key='value']
	iidPredLeafList                    // [.='value']
	iidPredPos                         // [N]
)

// iidPred is one predicate as written.
type iidPred struct {
	kind  iidPredKind
	qual  string // key qualifier ("" when absent)
	name  string // key name
	value string // unquoted value, or the position digits
}

// iidStep is one path node as written.
type iidStep struct {
	qual  string // XML prefix or JSON module name ("" when absent)
	name  string
	preds []iidPred
}

// parseInstanceIdentifier splits an instance-identifier into its steps,
// keeping qualifiers as written. Like libyang, it allows more than the grammar in
// RFC 7950 section 14: whitespace after each part, a position with leading zeros,
// and a number without quotes as a value.
func parseInstanceIdentifier(s string) ([]iidStep, bool) {
	p := iidParser{s: s}
	var steps []iidStep
	for p.i < len(p.s) {
		if !p.eat('/') {
			return nil, false
		}
		p.skipWS()
		qual, name, ok := p.qname()
		if !ok {
			return nil, false
		}
		p.skipWS()
		step := iidStep{qual: qual, name: name}
		for p.eat('[') {
			p.skipWS()
			var pred iidPred
			switch digits := p.digits(); {
			case digits != "":
				pred.kind, pred.value = iidPredPos, strings.TrimLeft(digits, "0")
				if pred.value == "" {
					return nil, false
				}
			case p.eat('.'):
				pred.kind = iidPredLeafList
			default:
				pred.kind = iidPredKey
				if pred.qual, pred.name, ok = p.qname(); !ok {
					return nil, false
				}
			}
			if pred.kind != iidPredPos {
				p.skipWS()
				if !p.eat('=') {
					return nil, false
				}
				p.skipWS()
				if pred.value, ok = p.literal(); !ok {
					return nil, false
				}
			}
			p.skipWS()
			if !p.eat(']') {
				return nil, false
			}
			p.skipWS()
			step.preds = append(step.preds, pred)
		}
		steps = append(steps, step)
	}
	return steps, len(steps) > 0
}

type iidParser struct {
	s string
	i int
}

func (p *iidParser) eat(c byte) bool {
	if p.i < len(p.s) && p.s[p.i] == c {
		p.i++
		return true
	}
	return false
}

func (p *iidParser) skipWS() {
	for p.i < len(p.s) && strings.IndexByte(" \t\n\r", p.s[p.i]) >= 0 {
		p.i++
	}
}

// qname reads [qualifier ":"] identifier.
func (p *iidParser) qname() (qual, name string, ok bool) {
	if name, ok = p.ident(); !ok {
		return "", "", false
	}
	if p.eat(':') {
		qual = name
		if name, ok = p.ident(); !ok {
			return "", "", false
		}
	}
	return qual, name, true
}

// ident reads a YANG identifier: [A-Za-z_][A-Za-z0-9_.-]*, maybe with a mark (see
// mixedScope).
func (p *iidParser) ident() (string, bool) {
	start := p.i
	for p.i < len(p.s) {
		c := p.s[p.i]
		letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c == ofNode[0] && p.i > start
		if !letter && (p.i == start || (c < '0' || c > '9') && c != '-' && c != '.') {
			break
		}
		p.i++
	}
	return p.s[start:p.i], p.i > start
}

// isIdent reports whether all of the text is one identifier.
func (p *iidParser) isIdent() bool {
	_, ok := p.ident()
	return ok && p.i == len(p.s)
}

func (p *iidParser) digits() string {
	start := p.i
	for p.i < len(p.s) && p.s[p.i] >= '0' && p.s[p.i] <= '9' {
		p.i++
	}
	return p.s[start:p.i]
}

// literal reads a quoted text or a number.
func (p *iidParser) literal() (string, bool) {
	start := p.i
	if p.digits() != "" {
		if p.eat('.') {
			p.digits()
		}
		return p.s[start:p.i], true
	}
	if p.i >= len(p.s) || (p.s[p.i] != '\'' && p.s[p.i] != '"') {
		return "", false
	}
	q := p.s[p.i]
	end := strings.IndexByte(p.s[p.i+1:], q)
	if end < 0 {
		return "", false
	}
	v := p.s[p.i+1 : p.i+1+end]
	p.i += end + 2
	return v, true
}

// iidNode is a path node resolved against the schema.
type iidNode struct {
	node  cambium.SchemaNodeRef
	preds []iidValuePred
}

// iidValuePred is a predicate with its value in the type of the key (or leaf-list).
type iidValuePred struct {
	kind  iidPredKind
	leaf  cambium.SchemaNodeRef // the key leaf, or the leaf-list itself
	value leafValue
	pos   string
}

// leafName returns the name of the key, or no name for the value of a leaf-list.
func (p iidValuePred) leafName() nodeKey {
	if p.kind == iidPredLeafList {
		return nodeKey{}
	}
	return schemaNodeKey(p.leaf)
}

// valueNames tells what the names in the value of an identityref or
// instance-identifier mean.
type valueNames struct {
	schema *schemaSet
	module cambium.Module // that has the value (see schemaSet.knownTo)

	// scope has the prefixes in an XML value or schema expression. It is nil for a
	// value in JSON_IETF form, which has names of modules instead.
	scope valueScope
}

func (s *schemaSet) names(m cambium.Module, scope valueScope) valueNames {
	return valueNames{schema: s, module: m, scope: scope}
}

// mean reports whether a qualifier stands for module m. In JSON_IETF form, a name
// without a qualifier belongs to the module parent.
func (n valueNames) mean(m cambium.Module, qualifier string, parent cambium.Module) bool {
	if n.scope != nil {
		ns, ok := n.scope.namespace(qualifier)
		return ok && ns == m.Namespace()
	}
	if qualifier == "" {
		return m == parent
	}
	return m.Name() == qualifier
}

// moduleOf returns the known module that a qualifier stands for.
func (n valueNames) moduleOf(qualifier string) (cambium.Module, bool) {
	if resolver, ok := n.scope.(interface {
		module(string) (cambium.Module, bool)
	}); ok {
		if m, ok := resolver.module(qualifier); ok {
			return m, true
		}
	}
	for _, m := range n.schema.knownTo(n.module) {
		if n.mean(m, qualifier, n.module) {
			return m, true
		}
	}
	return cambium.Module{}, false
}

// qualify reports whether the names in a path have the qualifiers that its form
// demands. In XML, each name has a prefix with a meaning (RFC 7950 §9.13.2). In
// JSON_IETF, a name has that of its module if the node it is below, if any, is in
// another module, and none otherwise (RFC 7951 §6.11).
func (n valueNames) qualify(steps []iidStep) bool {
	unbound := func(prefix string) bool {
		_, ok := n.scope.namespace(prefix)
		return prefix == "" || !ok
	}
	module := ""
	for _, s := range steps {
		if n.scope != nil && unbound(s.qual) || n.scope == nil && s.qual == module {
			return false
		}
		if s.qual != "" {
			module = s.qual
		}
		for _, p := range s.preds {
			// A key is always in the module of its list.
			if p.kind == iidPredKey && (n.scope != nil && unbound(p.qual) || n.scope == nil && p.qual != "") {
				return false
			}
		}
	}
	return true
}

// path returns the instance-identifier with the given text. It is not valid if a
// name lacks its qualifier, if the schema cannot have such a node, or if a key has a
// value that is not valid for its type.
func (n valueNames) path(text string) (p *instancePath, valid bool, err error) {
	if _, mixed := n.scope.(mixedScope); !mixed && strings.Contains(text, ofNode) {
		return nil, false, nil // no name can have this character
	}
	steps, ok := parseInstanceIdentifier(text)
	if !ok || !n.qualify(steps) {
		return nil, false, nil
	}
	written := strings.ReplaceAll(strings.TrimRight(text, " \t\n\r"), ofNode, "")
	unresolved := &instancePath{text: written, names: n, open: true, steps: steps}
	first, ok := n.moduleOf(steps[0].qual)
	if !ok {
		return unresolved, true, nil
	}
	r, err := n.resolve(steps, n.schema.topLevel(first))
	if err != nil || r.nodes == nil && r.known {
		return nil, false, err
	}
	if r.nodes == nil {
		return unresolved, true, nil
	}
	canonical, ok := jsonPath(r.nodes)
	if !ok {
		return unresolved, true, nil
	}
	return &instancePath{text: canonical, nodes: r.nodes, names: n, open: r.open, openKeys: r.openKeys}, true, nil
}

// resolvedPath is a path that valueNames.resolve has looked up in the schema.
type resolvedPath struct {
	nodes          []iidNode // nil if the schema has no such path
	known          bool      // whether that is certain, as all modules it needs are known
	open, openKeys bool      // see instancePath
}

// resolve resolves parsed steps against the schema: the given nodes for the first
// step, then each node's data children, augmentations included.
func (n valueNames) resolve(steps []iidStep, candidates []cambium.SchemaNodeRef) (resolvedPath, error) {
	parent := n.module
	invalid := resolvedPath{known: true}
	out := resolvedPath{nodes: make([]iidNode, 0, len(steps)), known: true}
	for _, st := range steps {
		node, ok := n.find(candidates, st.name, st.qual, parent)
		if !ok {
			_, known := n.moduleOf(st.qual)
			return resolvedPath{known: known}, nil
		}
		resolved := iidNode{node: node}
		for _, p := range st.preds {
			pred := iidValuePred{kind: p.kind, leaf: node, pos: p.value}
			if p.kind == iidPredKey {
				if pred.leaf, ok = n.find(childRefs(node.ListKeys()), p.name, p.qual, node.Module()); !ok {
					return invalid, nil
				}
			}
			resolved.preds = append(resolved.preds, pred)
		}
		if !resolved.selectsOne() {
			return invalid, nil
		}
		for i, p := range st.preds {
			if p.kind == iidPredPos {
				continue
			}
			pred := &resolved.preds[i]
			r := valueReader{module: pred.leaf.Module(), names: n, in: rawInput{wire: rawText, text: p.value}, isKey: true}
			value, valid, err := r.read(n.schema.leafType(pred.leaf), true)
			if err != nil {
				return resolvedPath{}, fmt.Errorf("%s: predicate: %w", pred.leaf.Path(), err)
			}
			if !valid {
				return invalid, nil
			}
			out.openKeys = out.openKeys || value.details().readings != nil
			out.open = out.open || value.isUnknownPath()
			pred.value = value
		}
		out.nodes = append(out.nodes, resolved)
		parent = node.Module()
		candidates = childRefs(node.DataChildren(true))
	}
	return out, nil
}

// selectsOne reports whether the predicates select one instance of the node: all
// keys of a list, or the value of a leaf-list (RFC 7950 §9.13). Like libyang, it
// allows a position not only for a list without keys, but for all state data.
func (n iidNode) selectsOne() bool {
	keys := n.node.KeyNames()
	switch {
	case !n.node.IsList() && !n.node.IsLeafList():
		return len(n.preds) == 0
	case len(n.preds) == 1 && n.preds[0].kind == iidPredPos:
		return !n.node.RepresentsConfigurationData()
	case n.node.IsLeafList():
		return len(n.preds) == 1 && n.preds[0].kind == iidPredLeafList
	}
	for i, p := range n.preds {
		if p.kind != iidPredKey || slices.ContainsFunc(n.preds[:i], func(q iidValuePred) bool { return q.leaf == p.leaf }) {
			return false
		}
	}
	return len(keys) > 0 && len(n.preds) == len(keys)
}

func (n valueNames) find(candidates []cambium.SchemaNodeRef, name, qualifier string, parent cambium.Module) (cambium.SchemaNodeRef, bool) {
	for _, c := range candidates {
		if c.Name() == name && n.mean(c.Module(), qualifier, parent) {
			return c, true
		}
	}
	return cambium.SchemaNodeRef{}, false
}

// isUnknownPath reports whether v is a path that can be the same as one with another
// text, as it needs a module that is not known.
func (v leafValue) isUnknownPath() bool {
	path := v.details().path
	return path != nil && path.open
}

// samePath compares two paths.
func (v *dataView) samePath(p, q *instancePath) (same existence, err error) {
	if p.nodes == nil && q.nodes == nil {
		equal := p.text == q.text
		if (p.names.scope == nil) != (q.names.scope == nil) || equal != (p.looseText() == q.looseText()) {
			return unknown, nil // they have namespaces and names of modules, or two forms
		}
		if !equal {
			return missing, nil
		}
		return exists, nil
	}
	// The module that one path needs is known where the other one is.
	if p.nodes == nil {
		p, err = v.startingAt(p, q.nodes[0].node)
	} else if q.nodes == nil {
		q, err = v.startingAt(q, p.nodes[0].node)
	}
	if err != nil || len(p.nodes) != len(q.nodes) {
		return missing, err
	}
	same = exists
	for i, a := range p.nodes {
		b := q.nodes[i]
		if a.node != b.node || len(a.preds) != len(b.preds) {
			return missing, nil
		}
		for j, x := range a.preds {
			y := b.preds[j]
			if x.kind != y.kind || x.leaf != y.leaf || x.pos != y.pos && x.kind == iidPredPos {
				return missing, nil
			}
			if x.kind == iidPredPos {
				continue
			}
			is := maybeSame(x.value, y.value)
			if x.value.details().readings == nil && y.value.details().readings == nil {
				is, err = v.sameValue(x.value, y.value)
			}
			if err != nil || is == missing {
				return missing, err
			}
			same = min(same, is)
		}
	}
	return same, nil
}

// startingAt returns what a path without nodes means if its first step is the node
// first. The result has no nodes if it cannot be.
func (v *dataView) startingAt(p *instancePath, first cambium.SchemaNodeRef) (*instancePath, error) {
	q, ok := p.from[first]
	if !ok {
		r, err := p.names.resolve(p.steps, []cambium.SchemaNodeRef{first})
		if err != nil {
			return nil, err
		}
		q = &instancePath{nodes: r.nodes, openKeys: r.openKeys}
		if p.from == nil {
			p.from = make(map[cambium.SchemaNodeRef]*instancePath)
		}
		p.from[first] = q
	}
	read, err := v.readKeys(leafValue{val: Value{kind: ValueInstanceIdentifier, str: q.text}, about: &valueDetails{path: q}})
	return read.details().path, err
}

// key returns what the text of a path does not tell about it (see leafValue.key).
func (p *instancePath) key() string {
	if p.nodes == nil {
		return " " + p.looseText()
	}
	var b strings.Builder
	for _, n := range p.nodes {
		for _, pred := range n.preds {
			if pred.kind != iidPredPos {
				b.WriteString(" " + pred.value.key())
			}
		}
	}
	return b.String()
}

// jsonPath writes the canonical JSON_IETF form: the module name on the first node
// and wherever it changes, bare key names, values single-quoted unless they contain
// a single quote. ok is false if a value has both quotes, which no form can have.
func jsonPath(nodes []iidNode) (text string, ok bool) {
	return writeJSONPath(nodes, func(p iidValuePred) string { return p.value.text() })
}

// writeJSONPath does the same with another text for the values of the keys.
func writeJSONPath(nodes []iidNode, key func(iidValuePred) string) (text string, ok bool) {
	var b strings.Builder
	prev := ""
	for _, n := range nodes {
		b.WriteByte('/')
		if m := n.node.Module().Name(); m != prev {
			b.WriteString(m)
			b.WriteByte(':')
			prev = m
		}
		b.WriteString(n.node.Name())
		for _, p := range n.preds {
			if !writeIIDPred(&b, p, "", key(p)) {
				return "", false
			}
		}
	}
	return b.String(), true
}

// prefixedText returns the text of a value with prefixes in place of the names of
// modules, as XML and expressions have them. A path that needs a module which is not known
// keeps the names that it has. ok is false if a key has both quotes, which no form can have.
func (v leafValue) prefixedText(prefix func(cambium.Module) string) (text string, ok bool) {
	about := v.details()
	switch {
	case v.isIdentity():
		return prefix(v.val.id.Module()) + ":" + v.val.id.Name(), true
	case about.path == nil || about.path.nodes == nil:
		return v.text(), true
	}
	var b strings.Builder
	for _, n := range about.path.nodes {
		b.WriteByte('/')
		b.WriteString(prefix(n.node.Module()))
		b.WriteByte(':')
		b.WriteString(n.node.Name())
		for _, p := range n.preds {
			keyPrefix := ""
			if p.kind == iidPredKey {
				keyPrefix = prefix(p.leaf.Module())
			}
			value, ok := p.value.prefixedText(prefix)
			if !ok || !writeIIDPred(&b, p, keyPrefix, value) {
				return "", false
			}
		}
	}
	return b.String(), true
}

func writeIIDPred(b *strings.Builder, p iidValuePred, keyPrefix, value string) bool {
	b.WriteByte('[')
	switch p.kind {
	case iidPredPos:
		b.WriteString(p.pos)
		b.WriteByte(']')
		return true
	case iidPredLeafList:
		b.WriteByte('.')
	default:
		if keyPrefix != "" {
			b.WriteString(keyPrefix)
			b.WriteByte(':')
		}
		b.WriteString(p.leaf.Name())
	}
	quote := byte('\'')
	if strings.IndexByte(value, '\'') >= 0 {
		if strings.IndexByte(value, '"') >= 0 {
			return false // not expressible as an XPath literal
		}
		quote = '"'
	}
	b.WriteByte('=')
	b.WriteByte(quote)
	b.WriteString(value)
	b.WriteByte(quote)
	b.WriteByte(']')
	return true
}
