// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

// checkInstanceIdentifier validates a require-instance instance-identifier leaf
// (O8 slice 4c): the node that the value names must exist. The check is SKIPPED if
// the value names a module that is not known, or if it depends on such a name in
// the value of a key — never a wrong verdict.
func checkInstanceIdentifier(root, n *xnode, out *[]string) error {
	if !n.hasSchema || !n.leaf {
		return nil
	}
	ti, ok := n.schema.LeafType()
	if !ok || ti.Base() != cambium.BaseTypeInstanceIdentifier {
		return nil
	}
	ii, ok := ti.Resolved().(cambium.ResolvedInstanceIdentifier)
	if !ok || !ii.RequireInstance {
		return nil
	}
	found := false
	if n.path != nil {
		if n.path.nodes == nil {
			return nil
		}
		var err error
		if found, err = instanceExists(root, n.path.nodes); err != nil {
			return err
		}
	}
	if !found {
		*out = append(*out, fmt.Sprintf("%s: instance-identifier %q references a non-existent instance", xnodePath(n), n.value))
	}
	return nil
}

// instanceExists reports whether there is, or may be, an instance of the path
// below parent.
func instanceExists(parent *xnode, path []iidNode) (bool, error) {
	if len(path) == 0 {
		return true, nil
	}
	pos := 0
	for _, k := range parent.kids {
		if k.schema != path[0].node {
			continue
		}
		pos++
		ok, err := selects(path[0].preds, k, pos)
		if ok {
			ok, err = instanceExists(k, path[1:])
		}
		if ok || err != nil {
			return ok, err
		}
	}
	return false, nil
}

// selects reports whether the predicates hold, or may hold, for the instance n,
// which has the given position.
func selects(preds []iidValuePred, n *xnode, pos int) (bool, error) {
	for _, pred := range preds {
		if pred.kind == iidPredPos {
			if pred.pos != strconv.Itoa(pos) {
				return false, nil
			}
			continue
		}
		holder := n // of a leaf-list
		if pred.kind == iidPredKey {
			i := slices.IndexFunc(n.kids, func(k *xnode) bool { return k.schema == pred.leaf })
			if i < 0 {
				return false, nil
			}
			holder = n.kids[i]
		}
		if equal, known, err := holder.same(pred.value); known && !equal || err != nil {
			return false, err
		}
	}
	return true, nil
}

// Instance-identifier values (RFC 7950 §9.13) are paths to data nodes, and
// their text depends on the encoding: XML qualifies every node name with a
// prefix bound by the document's xmlns declarations, JSON_IETF (RFC 7951
// §6.11) qualifies the first node, and each node whose module differs from its
// parent's, with the module name. datatree keeps the canonical JSON_IETF form
// (as libyang does) and converts at the format boundary by resolving each node
// against the schema. A value that does not resolve is kept as written.

// instancePath is the value of an instance-identifier that names a node, or that
// may do so.
type instancePath struct {
	text  string    // canonical JSON_IETF form, or as written if there are no nodes
	nodes []iidNode // the path, or nil if it needs a module that is not known
	names valueNames

	// open tells that the meaning is not fully known: there are no nodes, or the
	// value of a key is such a path itself.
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
// keeping qualifiers as written. Whitespace is allowed inside predicates.
func parseInstanceIdentifier(s string) ([]iidStep, bool) {
	p := iidParser{s: s}
	var steps []iidStep
	for p.i < len(p.s) {
		if !p.eat('/') {
			return nil, false
		}
		qual, name, ok := p.qname()
		if !ok {
			return nil, false
		}
		step := iidStep{qual: qual, name: name}
		for p.eat('[') {
			p.skipWS()
			var pred iidPred
			switch {
			case p.eat('.'):
				pred.kind = iidPredLeafList
			case p.i < len(p.s) && p.s[p.i] >= '1' && p.s[p.i] <= '9':
				start := p.i
				for p.i < len(p.s) && p.s[p.i] >= '0' && p.s[p.i] <= '9' {
					p.i++
				}
				pred.kind, pred.value = iidPredPos, p.s[start:p.i]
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
				if pred.value, ok = p.quoted(); !ok {
					return nil, false
				}
			}
			p.skipWS()
			if !p.eat(']') {
				return nil, false
			}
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

func (p *iidParser) quoted() (string, bool) {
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
// demands: in XML each name a prefix that has a meaning (RFC 7950 §9.13.2), and in
// JSON_IETF the first one a module (RFC 7951 §6.11).
func (n valueNames) qualify(steps []iidStep) bool {
	if n.scope == nil {
		return steps[0].qual != ""
	}
	unbound := func(prefix string) bool {
		_, ok := n.scope.namespace(prefix)
		return prefix == "" || !ok
	}
	return !slices.ContainsFunc(steps, func(s iidStep) bool {
		return unbound(s.qual) || slices.ContainsFunc(s.preds, func(p iidPred) bool { return p.kind == iidPredKey && unbound(p.qual) })
	})
}

// path returns the instance-identifier with the given text, or nil if the schema
// has no such node. In a union only a text with all qualifiers is one, so that it
// does not hide the types after it. The path is not valid if a key has a value that
// is not valid for its type.
func (n valueNames) path(text string, inUnion bool) (p *instancePath, valid bool, err error) {
	if !inUnion {
		text = strings.TrimSpace(text)
	}
	steps, ok := parseInstanceIdentifier(text)
	if !ok || inUnion && !n.qualify(steps) {
		return nil, false, nil
	}
	open := &instancePath{text: text, names: n, open: true, steps: steps}
	first, ok := n.moduleOf(steps[0].qual)
	if !ok {
		return open, true, nil
	}
	r, err := n.resolve(steps, n.schema.topLevel(first))
	if err != nil {
		return nil, false, err
	}
	if r.nodes == nil {
		if r.known {
			return nil, false, nil
		}
		return open, true, nil
	}
	canonical, ok := jsonPath(r.nodes)
	if !ok {
		return open, true, nil
	}
	return &instancePath{text: canonical, nodes: r.nodes, names: n, open: r.open}, r.valid, nil
}

// resolvedPath is a path that valueNames.resolve has looked up in the schema.
type resolvedPath struct {
	nodes []iidNode // nil if there is no such path
	known bool      // whether that is certain, as all modules it needs are known
	valid bool      // whether all keys have values that are valid for their types
	open  bool      // see instancePath
}

// resolve resolves parsed steps against the schema: the given nodes for the first
// step, then each node's data children, augmentations included.
func (n valueNames) resolve(steps []iidStep, candidates []cambium.SchemaNodeRef) (resolvedPath, error) {
	parent := n.module
	out := resolvedPath{nodes: make([]iidNode, 0, len(steps)), known: true, valid: true}
	for _, st := range steps {
		node, ok := n.find(candidates, st.name, st.qual, parent)
		if !ok {
			_, known := n.moduleOf(st.qual)
			return resolvedPath{known: known}, nil
		}
		resolved := iidNode{node: node}
		for _, p := range st.preds {
			pred := iidValuePred{kind: p.kind, pos: p.value}
			switch p.kind {
			case iidPredKey:
				if pred.leaf, ok = n.find(childRefs(node.ListKeys()), p.name, p.qual, node.Module()); !ok {
					return resolvedPath{known: true}, nil
				}
			case iidPredLeafList:
				if !node.IsLeafList() {
					return resolvedPath{known: true}, nil
				}
				pred.leaf = node
			}
			if p.kind != iidPredPos {
				r := valueReader{module: pred.leaf.Module(), names: n}
				r.token = func(ti cambium.TypeInfo) json.RawMessage { return tokenFromText(ti, p.value) }
				value, valid, err := r.read(n.schema.leafType(pred.leaf), true)
				if err != nil {
					return resolvedPath{}, fmt.Errorf("%s: predicate: %w", pred.leaf.Path(), err)
				}
				pred.value = value
				out.valid = out.valid && valid
				out.open = out.open || value.path != nil && value.path.open
			}
			resolved.preds = append(resolved.preds, pred)
		}
		out.nodes = append(out.nodes, resolved)
		parent = node.Module()
		candidates = childRefs(node.DataChildren(true))
	}
	return out, nil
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
			equal, certain, err := x.value.same(y.value)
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
	var decls []xmlNSDecl
	conflict := false
	prefix := func(m cambium.Module) string {
		for _, d := range decls {
			if d.prefix == m.Prefix() {
				conflict = conflict || d.uri != m.Namespace()
				return d.prefix
			}
		}
		decls = append(decls, xmlNSDecl{prefix: m.Prefix(), uri: m.Namespace()})
		return m.Prefix()
	}
	text, ok = prefixedPath(p.nodes, prefix)
	if !ok || conflict {
		return "", nil, false // two modules share a prefix: no single-element form
	}
	return text, decls, true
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
			value := p.value.text()
			if p.value.isIdentity() {
				value = prefix(p.value.identity.Module()) + ":" + p.value.identity.Name()
			} else if p.value.path != nil && p.value.path.nodes != nil {
				if value, ok = prefixedPath(p.value.path.nodes, prefix); !ok {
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
