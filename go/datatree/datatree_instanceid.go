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
	found, err := v.instanceExists(path)
	if err == nil && found == missing {
		*out = append(*out, fmt.Sprintf("%s: instance-identifier %q references a non-existent instance", xnodePath(n), n.value))
	}
	return err
}

// instanceExists reports whether there is, or may be, an instance of the path.
func (v *dataView) instanceExists(p *instancePath) (existence, error) {
	if p.nodes == nil {
		return exists, nil
	}
	return v.instanceBelow(v.root, p.nodes)
}

func (v *dataView) instanceBelow(parent *xnode, path []iidNode) (existence, error) {
	if len(path) == 0 {
		return exists, nil
	}
	found := missing
	for _, n := range v.candidates(parent, path[0]) {
		selected, err := v.selects(path[0].preds, n)
		if err != nil {
			return missing, err
		}
		if selected == missing {
			continue
		}
		below, err := v.instanceBelow(n, path[1:])
		if err != nil {
			return missing, err
		}
		if found = max(found, min(selected, below)); found == exists {
			break
		}
	}
	return found, nil
}

// candidates returns the instances below parent that a step of a path can select. There
// can be others, except for a position.
func (v *dataView) candidates(parent *xnode, step iidNode) []*xnode {
	name := schemaNodeKey(step.node)
	nodes := parent.childrenNamed(name)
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
		set = &nodeSet{nodes: nodes}
		v.sets[key] = set
	}
	for _, pred := range step.preds {
		set = pred.narrow(set)
	}
	return set.nodes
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
		if err != nil {
			return missing, err
		}
		selected = min(selected, is)
	}
	return selected, nil
}

// hasKeyValue reports whether the key l has, or may have, the value in a path. That one
// means what it would mean in l.
func (v *dataView) hasKeyValue(l *xnode, value leafValue) (existence, error) {
	if equal, known, err := l.sameReadings(value); known || err != nil {
		return existsIf(equal), err
	}
	if err := v.decide(l); err != nil {
		return missing, err
	}
	readings, err := v.readings(l, value.allReadings())
	if err != nil {
		return missing, err
	}
	if l.open != nil || len(readings) > 1 {
		return undecided, nil
	}
	equal, known, err := l.same(readings[0])
	return existsIf(equal || !known), err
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

	// open tells that the meaning is not fully known: there are no nodes, the value
	// of a key is such a path itself, or the tree decides about that value.
	open bool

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

// ident reads a YANG identifier: [A-Za-z_][A-Za-z0-9_.-]*.
func (p *iidParser) ident() (string, bool) {
	start := p.i
	for p.i < len(p.s) {
		c := p.s[p.i]
		letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_'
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

// narrow leaves out nodes for which the predicate does not hold.
func (p iidValuePred) narrow(nodes *nodeSet) *nodeSet {
	if len(nodes.nodes) <= fewNodes {
		return nodes
	}
	leaf, readings := p.leafName(), p.value.allReadings()
	if slices.ContainsFunc(readings, leafValue.hasOpenPath) || nodes.index(leaf).paths != nil {
		return nodes // such a path can be the same as one with another text
	}
	return nodes.having(leaf, appendTexts(nil, slices.Values(readings))...)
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
	steps, ok := parseInstanceIdentifier(text)
	if !ok || !n.qualify(steps) {
		return nil, false, nil
	}
	unresolved := &instancePath{text: strings.TrimRight(text, " \t\n\r"), names: n, open: true, steps: steps}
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
	return &instancePath{text: canonical, nodes: r.nodes, names: n, open: r.open}, true, nil
}

// resolvedPath is a path that valueNames.resolve has looked up in the schema.
type resolvedPath struct {
	nodes []iidNode // nil if the schema has no such path
	known bool      // whether that is certain, as all modules it needs are known
	open  bool      // see instancePath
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
			r := valueReader{module: pred.leaf.Module(), names: n, text: p.value}
			value, valid, err := r.read(n.schema.leafType(pred.leaf), true)
			if err != nil {
				return resolvedPath{}, fmt.Errorf("%s: predicate: %w", pred.leaf.Path(), err)
			}
			if !valid {
				return invalid, nil
			}
			if about := value.details(); about.readings != nil {
				out.open = true
				if !value.isIdentity() && about.path == nil && !value.readsAlike() {
					value.token = jsonStringToken(p.value) // the canonical form is not known
				}
			}
			out.open = out.open || value.hasOpenPath()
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

// same compares two paths. known is false if they can be two forms of one path.
func (p *instancePath) same(q *instancePath) (equal, known bool, err error) {
	if p.nodes == nil && q.nodes == nil {
		if (p.names.scope == nil) != (q.names.scope == nil) {
			return false, false, nil // namespaces and names of modules
		}
		equal = p.text == q.text
		return equal, equal == (p.looseText() == q.looseText()), nil
	}
	// The module that one path needs is known where the other one is.
	if p.nodes == nil {
		p, err = p.startingAt(q.nodes[0].node)
	} else if q.nodes == nil {
		q, err = q.startingAt(p.nodes[0].node)
	}
	if err != nil || p.nodes == nil || q.nodes == nil || len(p.nodes) != len(q.nodes) {
		return false, true, err
	}
	known = true
	for i, a := range p.nodes {
		b := q.nodes[i]
		if a.node != b.node || len(a.preds) != len(b.preds) {
			return false, true, nil
		}
		for j, x := range a.preds {
			y := b.preds[j]
			if x.kind != y.kind || x.leaf != y.leaf || x.pos != y.pos && x.kind == iidPredPos {
				return false, true, nil
			}
			if x.kind == iidPredPos {
				continue
			}
			equal, certain, err := x.value.sameReadings(y.value)
			if err != nil || certain && !equal {
				return false, true, err
			}
			known = known && certain
		}
	}
	return known, known, nil
}

// startingAt returns what a path without nodes means if its first step is the node
// first. The result has no nodes if it cannot be.
func (p *instancePath) startingAt(first cambium.SchemaNodeRef) (*instancePath, error) {
	if q, ok := p.from[first]; ok {
		return q, nil
	}
	r, err := p.names.resolve(p.steps, []cambium.SchemaNodeRef{first})
	if err != nil {
		return nil, err
	}
	q := &instancePath{nodes: r.nodes}
	if p.from == nil {
		p.from = make(map[cambium.SchemaNodeRef]*instancePath)
	}
	p.from[first] = q
	return q, nil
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
				for _, r := range pred.value.allReadings() {
					b.WriteString(" " + r.key())
				}
			}
		}
	}
	return b.String()
}

// jsonPath writes the canonical JSON_IETF form: the module name on the first node
// and wherever it changes, bare key names, values single-quoted unless they contain
// a single quote. ok is false if a value has both quotes, which no form can have.
func jsonPath(nodes []iidNode) (text string, ok bool) {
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
			if !writeIIDPred(&b, p, "", p.value.text()) {
				return "", false
			}
		}
	}
	return b.String(), true
}

// xmlText writes the XML form of a path that has nodes, and returns the prefix
// declarations that it uses.
func (p *instancePath) xmlText() (text string, declarations []xmlNSDecl, ok bool) {
	prefix := func(m cambium.Module) string {
		for _, d := range declarations {
			if d.uri == m.Namespace() {
				return d.prefix
			}
		}
		d := xmlNSDecl{prefix: m.Prefix(), uri: m.Namespace()}
		taken := func(other xmlNSDecl) bool { return other.prefix == d.prefix }
		for i := 1; slices.ContainsFunc(declarations, taken); i++ {
			d.prefix = m.Prefix() + strconv.Itoa(i) // two modules can have one prefix
		}
		declarations = append(declarations, d)
		return d.prefix
	}
	text, ok = prefixedPath(p.nodes, prefix)
	return text, declarations, ok
}

func prefixedPath(nodes []iidNode, prefix func(cambium.Module) string) (text string, ok bool) {
	var b strings.Builder
	for _, n := range nodes {
		b.WriteByte('/')
		b.WriteString(prefix(n.node.Module()))
		b.WriteByte(':')
		b.WriteString(n.node.Name())
		for _, p := range n.preds {
			keyPrefix := ""
			if p.kind == iidPredKey {
				keyPrefix = prefix(p.leaf.Module())
			}
			value, about := p.value.text(), p.value.details()
			if p.value.isIdentity() {
				value = prefix(about.identity.Module()) + ":" + about.identity.Name()
			} else if about.path != nil && about.path.nodes != nil {
				if value, ok = prefixedPath(about.path.nodes, prefix); !ok {
					return "", false
				}
			}
			if !writeIIDPred(&b, p, keyPrefix, value) {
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
