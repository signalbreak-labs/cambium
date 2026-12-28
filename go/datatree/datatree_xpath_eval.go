// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"cmp"
	"errors"
	"fmt"
	"iter"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

// XPath evaluator over the data tree (O8 slice 4b). Names are resolved to
// namespaces via the context module's prefix map (an unprefixed name is the
// context module's own namespace, per RFC 7950 §6.4.1) — never matched by bare
// local name, so a same-local-name node in another module can't be confused.
// An unimplemented function, a prefix that does not resolve in a node name or in
// an argument of derived-from(), and a need for the content of anydata return an
// error; the caller skips the check rather than risk a wrong verdict. For names
// in the literals of a comparison see textFor.

// xnode is an XML-data-model view of a data node, with parent links for the
// parent/ancestor axes.
type xnode struct {
	leafValue              // of a leaf or leaf-list instance
	any       *opaqueValue // opaque content of an anydata/anyxml node
	open      *openValue   // nil once the value has been decided (see dataView.settle)
	inUse     *openDefault // for a default, nil once it has been decided whether it is in use
	absent    bool         // a default that is not in use
	added     bool         // materialized default leaf/leaf-list or absent NP container

	name      string
	ns        string // namespace URI
	value     string // leaf lexical value; "" for non-leaf
	leaf      bool
	hasSchema bool
	isText    bool // the text node of a leaf, which is its parent
	isAttr    bool // RFC 7952 metadata annotation attribute node
	isOp      bool // RPC, action, or notification root in an operation tree
	schema    cambium.SchemaNodeRef
	annotDef  *annotationDef
	parent    *xnode
	target    *nodeTarget
	attrs     []*xnode
	kids      []*xnode
	level     *schemaLevel        // schema of kids
	at        int                 // place of schema in the level of the parent
	order     int64               // place in document order (see setOrder)
	textNode  *xnode              // of this leaf, once a step has selected it
	operand   *operand            // this leaf in comparisons, once it has been compared
	members   map[string][]string // of the content of anydata, once a step has needed them
}

// orderGap is the distance between two nodes of a tree in document order. It
// leaves numbers after each node for its text node, and then for an absent node
// and any absent nodes below that one (see place).
const orderGap = 1 << 16

// setOrder numbers n and everything below it in document order, starting with
// next, and returns the number of the node that follows. An absent node has the
// number zero until place finds its place.
func (n *xnode) setOrder(next int64) int64 {
	n.order = next
	attrEnd := next
	for _, a := range n.attrs {
		attrEnd++
		a.order = attrEnd
	}
	next = max(next+orderGap, attrEnd+orderGap)
	for _, k := range n.kids {
		next = k.setOrder(next)
	}
	return next
}

// place returns the place of n in document order. For a node that is not in the
// tree that is the one that the schema gives it among the children of its parent.
func (n *xnode) place() int64 {
	if n.order != 0 || n.parent == nil {
		return n.order
	}
	last, kids := n.parent, n.parent.kids
	if len(kids) > 0 {
		at, _ := n.parent.level.find(schemaNodeKey(n.schema))
		if i := firstAt(kids, at); i > 0 {
			last = kids[i-1]
		}
	}
	for last != n.parent && len(last.kids) > 0 {
		last = last.kids[len(last.kids)-1]
	}
	n.order = last.place() + 2 + int64(len(last.attrs)) // after the text node and attrs
	return n.order
}

// firstAt returns the index of the first node that has the given place in the level of
// its parent, or a later one.
func firstAt(kids []*xnode, at int) int {
	i, _ := slices.BinarySearchFunc(kids, at, func(k *xnode, at int) int { return cmp.Compare(k.at, at) })
	return i
}

// childrenNamed returns the children of n with that name, in document order.
func (n *xnode) childrenNamed(name nodeKey) []*xnode {
	if len(n.kids) == 0 {
		return nil
	}
	at, ok := n.level.find(name)
	if !ok {
		return nil
	}
	first, end := firstAt(n.kids, at), firstAt(n.kids, at+1)
	return n.kids[first:end:end]
}

func sortNodes(nodes []*xnode) {
	slices.SortFunc(nodes, func(a, b *xnode) int { return cmp.Compare(a.place(), b.place()) })
}

// ownText returns the text node of a leaf, or nil if n has no characters of
// its own (XPath 1.0 §5.7).
func (n *xnode) ownText() *xnode {
	if !n.leaf || n.isText || n.isAttr || n.value == "" {
		return nil
	}
	if n.textNode == nil {
		n.textNode = &xnode{leaf: true, isText: true, parent: n, order: n.order + 1 + int64(len(n.attrs))}
	}
	return n.textNode
}

// mayBeEmpty reports whether n is a leaf with an open value that has no characters in one
// of its types, but some in another one.
func (n *xnode) mayBeEmpty() bool {
	if n.open == nil {
		return false
	}
	first := n.open.readings[0].text() == ""
	return slices.ContainsFunc(n.open.readings, func(r leafValue) bool { return (r.text() == "") != first })
}

// valueType returns the type of the value of a leaf or leaf-list instance: that
// of the node that a leafref refers to, and for a union the member that the
// value belongs to. It returns nil for any other node.
func (n *xnode) valueType() cambium.ResolvedType {
	if !n.leaf || (!n.hasSchema && !n.isAttr) {
		return nil
	}
	if m := n.details().member; m != nil {
		return m.Resolved()
	}
	if n.isAttr {
		if n.annotDef != nil && n.annotDef.isImplicitBool {
			return cambium.ResolvedBoolean{}
		}
		if n.annotDef == nil || !n.annotDef.hasType || n.annotDef.isLeafRef || n.annotDef.typ == nil {
			return nil
		}
		return n.annotDef.typ.Resolved()
	}
	ti, _ := n.schema.LeafType()
	return realType(ti).Resolved()
}

func (n *xnode) leafType(s *schemaSet) *leafType {
	if n.isAttr {
		if n.annotDef == nil || !n.annotDef.hasType || n.annotDef.isLeafRef {
			return nil
		}
		return n.annotDef.typ
	}
	if !n.hasSchema {
		return nil
	}
	return s.leafType(n.schema)
}

func (n *xnode) valueModule() cambium.Module {
	if n.isAttr && n.annotDef != nil {
		return n.annotDef.module
	}
	if n.hasSchema {
		return n.schema.Module()
	}
	return cambium.Module{}
}

// entrySchema returns the children of a list or container in the order that they
// have in the data: the keys of a list come first (see keysFirst).
func entrySchema(sn cambium.SchemaNodeRef) []cambium.SchemaNodeRef {
	children := childRefs(sn.DataChildren(true))
	keys := childRefs(sn.ListKeys())
	if len(keys) == 0 {
		return children
	}
	return append(keys, slices.DeleteFunc(children, func(c cambium.SchemaNodeRef) bool { return slices.Contains(keys, c) })...)
}

// schemaLevel is the schema of the children of a node, in the order that they have
// in the data. All instances of the node share one.
type schemaLevel struct {
	nodes  []cambium.SchemaNodeRef
	places map[nodeKey]int // lookup cache, see find
}

// find returns the place of a node in the level.
func (l *schemaLevel) find(name nodeKey) (int, bool) {
	if l.places == nil {
		l.places = make(map[nodeKey]int, len(l.nodes))
		for i, n := range l.nodes {
			l.places[schemaNodeKey(n)] = i
		}
	}
	at, ok := l.places[name]
	return at, ok
}

type parsedXPath struct {
	expr xExpr
	err  error
}

// dataView is the view of a tree that its constraints have. Its maps are lookup
// caches: many evaluations need the same paths, and many values the same nodes.
type dataView struct {
	root   *xnode
	schema *schemaSet
	exprs  map[string]parsedXPath
	paths  map[writtenPath]*operandText // paths that the constraints are written with
	names  map[writtenIdentity]string   // texts of identities in the constraints
	sets   map[setStart]*nodeSet

	spelt []spelling // the values that spell looks at

	// To read the values again that spell writes: their forms, and the leaves that have them,
	// by the values in the tree. That one stays as it is.
	forms  map[*leafValue]*form
	leaves map[*leafValue]*xnode

	// The state of settle.
	opType       OpType
	filling      bool // the tree has all defaults, also those that may not be in use
	strict       bool // return ErrUnsupportedValidation instead of skipping
	trackTargets bool // populate xnode.target for Tree.Select
	readOnly     bool // copy leafValues instead of aliasing Tree nodes
	open         []*xnode
	defaults     []*xnode    // those that may not be in use
	queue        []*question // to try
	waits        []*question // that the current result depends on
	marks        int         // see keepWaits
}

// view returns the view of a tree in which everything is settled. filling tells that
// ApplyDefaults has added all defaults, and still has to decide which ones are in use.
func (t *Tree) view(filling bool) (*dataView, error) {
	v := newDataView(t.schema)
	v.opType = t.opType
	v.filling = filling
	if err := v.fill(t.roots); err != nil {
		return nil, err
	}
	if err := v.spell(t.roots); err != nil {
		return nil, err
	}
	return v, nil
}

func (v *dataView) parseExpr(expr string) (xExpr, error) {
	if cached, ok := v.exprs[expr]; ok {
		return cached.expr, cached.err
	}
	e, err := parseXPath(expr)
	v.exprs[expr] = parsedXPath{expr: e, err: err}
	return e, err
}

func newDataView(schema *schemaSet) *dataView {
	return &dataView{
		root:   &xnode{},
		schema: schema,
		exprs:  make(map[string]parsedXPath),
		paths:  make(map[writtenPath]*operandText),
		names:  make(map[writtenIdentity]string),
		sets:   make(map[setStart]*nodeSet),
	}
}

// fill adds the nodes of a tree to an empty view, and settles everything.
func (v *dataView) fill(roots []*node) error {
	if v.opType != OpTypeData {
		v.root.kids = v.buildOp(v.schema.opLevel(cambium.SchemaNodeRef{}, v.opType), roots, v.root)
	} else {
		v.root.kids = v.build(v.schema.level(cambium.SchemaNodeRef{}), roots, v.root)
	}
	v.root.setOrder(orderGap)
	err := v.settle()
	v.filling = false
	return err
}

func (v *dataView) makeTarget(parent *xnode, dn *node, elemIdx int) *nodeTarget {
	if !v.trackTargets {
		return nil
	}
	return &nodeTarget{parent: parent.target, node: dn, elemIdx: elemIdx}
}

func (v *dataView) buildOp(level *schemaLevel, data []*node, parent *xnode) []*xnode {
	present := make(map[nodeKey]*node, len(data))
	for _, d := range data {
		present[dataNodeKey(d)] = d
	}
	parent.level = level
	var out []*xnode
	for i, sn := range level.nodes {
		dn := present[schemaNodeKey(sn)]
		if dn == nil {
			continue
		}
		switch {
		case sn.IsRPC(), sn.IsAction(), sn.IsNotification():
			xn := &xnode{name: sn.Name(), ns: sn.Namespace(), schema: dn.opPayload, hasSchema: true, parent: parent, target: v.makeTarget(parent, dn, 0), at: i, isOp: true}
			xn.attrs = v.buildAttrs(dn.annots, xn)
			xn.kids = v.build(v.schema.level(dn.opPayload), dn.children, xn)
			out = append(out, xn)
		case sn.IsLeaf(), sn.IsLeafList():
			first := len(out)
			if sn.IsLeaf() && !v.isDropped(dn.value) {
				ln := v.newLeaf(sn, &dn.value, parent, i, dn.added)
				ln.target = v.makeTarget(parent, dn, 0)
				ln.attrs = v.buildAttrs(dn.annots, ln)
				out = append(out, ln)
			}
			for j := range dn.values {
				if !v.isDropped(dn.values[j]) {
					ln := v.newLeaf(sn, &dn.values[j], parent, i, dn.added)
					ln.target = v.makeTarget(parent, dn, j)
					ln.attrs = v.buildAttrs(annotsAt(dn.valueAnnots, j), ln)
					out = append(out, ln)
				}
			}
			if v.filling && dn.added {
				v.addDefaults(sn, dn, out[first:])
			}
		case sn.IsContainer():
			xn := &xnode{name: sn.Name(), ns: sn.Namespace(), schema: sn, hasSchema: true, parent: parent, target: v.makeTarget(parent, dn, 0), at: i, added: dn.added}
			xn.attrs = v.buildAttrs(dn.annots, xn)
			xn.kids = v.buildOp(v.schema.opLevel(sn, v.opType), dn.children, xn)
			out = append(out, xn)
		case sn.IsList():
			for entryIdx, entry := range dn.entries {
				xn := &xnode{name: sn.Name(), ns: sn.Namespace(), schema: sn, hasSchema: true, parent: parent, target: v.makeTarget(parent, dn, entryIdx), at: i}
				xn.attrs = v.buildAttrs(annotsAt(dn.entryAnnots, entryIdx), xn)
				xn.kids = v.buildOp(v.schema.opLevel(sn, v.opType), entry, xn)
				out = append(out, xn)
			}
		case sn.IsAnyData(), sn.IsAnyXML():
			xn := &xnode{any: dn.any, name: sn.Name(), ns: sn.Namespace(), schema: sn, hasSchema: true, parent: parent, target: v.makeTarget(parent, dn, 0), at: i}
			xn.attrs = v.buildAttrs(dn.annots, xn)
			out = append(out, xn)
		}
	}
	return out
}

// build returns the children of parent for a level, parallel to the schema, so
// names carry their namespace.
func (v *dataView) build(level *schemaLevel, data []*node, parent *xnode) []*xnode {
	present := make(map[nodeKey]*node, len(data))
	for _, d := range data {
		present[dataNodeKey(d)] = d
	}
	parent.level = level
	var out []*xnode
	for i, sn := range level.nodes {
		dn := present[schemaNodeKey(sn)]
		if dn == nil {
			continue
		}
		switch {
		case sn.IsLeaf(), sn.IsLeafList():
			first := len(out)
			if sn.IsLeaf() && !v.isDropped(dn.value) {
				ln := v.newLeaf(sn, &dn.value, parent, i, dn.added)
				ln.target = v.makeTarget(parent, dn, 0)
				ln.attrs = v.buildAttrs(dn.annots, ln)
				out = append(out, ln)
			}
			for j := range dn.values {
				if !v.isDropped(dn.values[j]) {
					ln := v.newLeaf(sn, &dn.values[j], parent, i, dn.added)
					ln.target = v.makeTarget(parent, dn, j)
					ln.attrs = v.buildAttrs(annotsAt(dn.valueAnnots, j), ln)
					out = append(out, ln)
				}
			}
			if v.filling && dn.added {
				v.addDefaults(sn, dn, out[first:])
			}
		case sn.IsContainer():
			xn := &xnode{name: sn.Name(), ns: sn.Namespace(), schema: sn, hasSchema: true, parent: parent, target: v.makeTarget(parent, dn, 0), at: i, added: dn.added}
			xn.attrs = v.buildAttrs(dn.annots, xn)
			xn.kids = v.build(v.schema.level(sn), dn.children, xn)
			if v.filling && dn.added && len(conditions(sn)) > 0 {
				v.addDefaultContainer(sn, dn, xn)
			}
			out = append(out, xn)
		case sn.IsList():
			for entryIdx, entry := range dn.entries {
				xn := &xnode{name: sn.Name(), ns: sn.Namespace(), schema: sn, hasSchema: true, parent: parent, target: v.makeTarget(parent, dn, entryIdx), at: i}
				xn.attrs = v.buildAttrs(annotsAt(dn.entryAnnots, entryIdx), xn)
				xn.kids = v.build(v.schema.level(sn), entry, xn)
				out = append(out, xn)
			}
		case sn.IsAnyData(), sn.IsAnyXML():
			// Opaque: visible to XPath for existence and for when/must on the node
			// itself. An expression that needs the content fails.
			xn := &xnode{any: dn.any, name: sn.Name(), ns: sn.Namespace(), schema: sn, hasSchema: true, parent: parent, target: v.makeTarget(parent, dn, 0), at: i}
			xn.attrs = v.buildAttrs(dn.annots, xn)
			out = append(out, xn)
		}
	}
	return out
}

// isDropped reports whether a value is a default that ApplyDefaults will drop (see
// closeDefault).
func (v *dataView) isDropped(value leafValue) bool { return v.forms != nil && value.isZero() }

// pruneAbsentXNodes removes nodes marked absent by settle recursively,
// returning whether any node was removed.
func pruneAbsentXNodes(n *xnode) bool {
	removed := false
	out := n.kids[:0]
	for _, k := range n.kids {
		if k.absent {
			removed = true
			continue
		}
		if pruneAbsentXNodes(k) {
			removed = true
		}
		out = append(out, k)
	}
	clear(n.kids[len(out):])
	n.kids = out
	return removed
}

func (v *dataView) newLeaf(sn cambium.SchemaNodeRef, value *leafValue, parent *xnode, at int, added bool) *xnode {
	n := &xnode{name: sn.Name(), ns: sn.Namespace(), leaf: true, schema: sn, hasSchema: true, parent: parent, at: at, added: added}
	if v.readOnly {
		cp := *value
		value = &cp
	} else if v.forms != nil {
		value = v.again(n, value)
	}
	n.setValue(*value)
	about := value.details()
	if about.readings != nil {
		try := func() error { return v.tryValue(n) }
		n.open = &openValue{question: question{try: try, leaf: n}, readings: about.readings, stored: value}
		v.open = append(v.open, n)
	}
	if !v.readOnly && slices.ContainsFunc(value.allReadings(), isWritten) {
		v.spelt = append(v.spelt, spelling{leaf: n, stored: value})
	}
	return n
}

func (v *dataView) buildAttrs(annots []annotation, parent *xnode) []*xnode {
	if len(annots) == 0 {
		return nil
	}
	out := make([]*xnode, len(annots))
	for i := range annots {
		a := &annots[i]
		n := &xnode{name: a.def.name, ns: a.def.namespace, leaf: true, isAttr: true, annotDef: a.def, parent: parent}
		value := &a.value
		if v.readOnly {
			cp := *value
			value = &cp
		} else if v.forms != nil {
			value = v.again(n, value)
		}
		n.setValue(*value)
		about := value.details()
		if about.readings != nil {
			try := func() error { return v.tryValue(n) }
			n.open = &openValue{question: question{try: try, leaf: n}, readings: about.readings, stored: value}
			v.open = append(v.open, n)
		}
		if !v.readOnly && slices.ContainsFunc(value.allReadings(), isWritten) {
			v.spelt = append(v.spelt, spelling{leaf: n, stored: value})
		}
		out[i] = n
	}
	return out
}

func (n *xnode) setValue(v leafValue) {
	n.leafValue, n.value = v, v.text()
	if v.isIdentity() {
		n.value = identityText(v.val.id, n.valueModule())
	}
}

// text returns the text of the value of a leaf (see leafValue.text).
func (n *xnode) text() string {
	if n.isIdentity() {
		return identityQName(n.val.id)
	}
	return n.value
}

// errUnknown tells that a result depends on something that is not known: the content
// of an anydata or anyxml node, or the meaning of a name.
var errUnknown = errors.New("unsupported: a result that depends on content or names that are not known")

// hasContent reports whether n is an anydata or anyxml node that is not empty.
func (n *xnode) hasContent() bool {
	return !n.leaf && n.any != nil && !n.any.isEmpty()
}

// --- values ------------------------------------------------------------------

type xkind int

const (
	kNodeset xkind = iota
	kStr
	kNum
	kBool
)

type xval struct {
	kind    xkind
	ns      []*xnode
	more    int64 // place of the first node that the node-set can have besides ns, or 0
	s       string
	parts   []textPart // of s, which is text of the expression if it has none
	literal bool       // s is a literal of the expression, in which names are resolved
	n       float64
	b       bool
}

func boolVal(b bool) xval   { return xval{kind: kBool, b: b} }
func numVal(n float64) xval { return xval{kind: kNum, n: n} }
func strVal(s string) xval  { return xval{kind: kStr, s: s} }

// textPart is a part of a string from one place, which tells what the names in it mean
// (see operandText).
type textPart struct {
	s    string
	leaf *xnode // that has the text, or nil if the expression has it
}

// whole reports whether the part of a leaf is all of its text.
func (p textPart) whole() bool { return p.s == p.leaf.value }

// named reports whether the part is from an instance-identifier.
func (p textPart) named() bool { return p.leaf != nil && p.leaf.details().path != nil }

// isCut reports whether a function has left out some of a text with names. How much there
// is of it depends on the names.
func (p textPart) isCut() bool { return p.named() && !p.whole() }

// joinText returns the string that consists of the parts.
func joinText(parts []textPart) xval {
	parts = slices.DeleteFunc(parts, func(p textPart) bool { return p.s == "" && !p.isCut() })
	switch len(parts) {
	case 0:
		return strVal("")
	case 1:
		return xval{kind: kStr, s: parts[0].s, parts: parts}
	}
	var b strings.Builder
	for _, p := range parts {
		b.WriteString(p.s)
	}
	return xval{kind: kStr, s: b.String(), parts: parts}
}

// textParts returns the parts of a value other than a node-set as a string.
func (v xval) textParts() []textPart {
	if v.parts != nil {
		return v.parts
	}
	return []textPart{{s: v.toStr()}}
}

// earlier returns the first one of two places, of which 0 is none.
func earlier(a, b int64) int64 {
	if a == 0 || b != 0 && b < a {
		return b
	}
	return a
}

// first returns the first node of a node-set, or nil. Nodes that are not known make no
// difference if they can only come after it.
func (v xval) first() (*xnode, error) {
	switch {
	case v.more != 0 && (len(v.ns) == 0 || v.more < v.ns[0].place()):
		return nil, errUnknown
	case len(v.ns) == 0:
		return nil, nil
	}
	return v.ns[0], nil
}

func (v xval) toBool() (bool, error) {
	switch v.kind {
	case kNodeset:
		if len(v.ns) == 0 && v.more != 0 {
			return false, errUnknown
		}
		return len(v.ns) > 0, nil
	case kStr:
		if slices.ContainsFunc(v.parts, func(p textPart) bool { return p.s != "" && !p.isCut() }) {
			return true, nil
		}
		if slices.ContainsFunc(v.parts, textPart.isCut) {
			return false, errUnknown
		}
		return v.s != "", nil
	case kNum:
		return v.n != 0 && !math.IsNaN(v.n), nil
	default:
		return v.b, nil
	}
}

// toStr converts a value other than a node-set (see scalar) to a string.
func (v xval) toStr() string {
	switch v.kind {
	case kStr:
		return v.s
	case kNum:
		return formatXPathNumber(v.n)
	default:
		if v.b {
			return "true"
		}
		return "false"
	}
}

// toNum converts a value other than a node-set (see scalar) to a number.
func (v xval) toNum() float64 {
	switch v.kind {
	case kNum:
		return v.n
	case kBool:
		if v.b {
			return 1
		}
		return 0
	default:
		return parseXPathNumber(v.toStr())
	}
}

func formatXPathNumber(n float64) string {
	if math.IsNaN(n) {
		return "NaN"
	}
	if math.IsInf(n, 0) {
		if n < 0 {
			return "-Infinity"
		}
		return "Infinity"
	}
	if n == 0 {
		return "0" // also for negative zero
	}
	if n == math.Trunc(n) {
		return strconv.FormatFloat(n, 'f', 0, 64) // an integer with all its digits
	}
	return strconv.FormatFloat(n, 'f', -1, 64)
}

// parseXPathNumber implements number() for a string: digits with at most one
// point, after an optional minus sign and between optional white space, or
// else NaN (XPath 1.0 §4.4). ParseFloat accepts more, such as "1e3" and "inf".
func parseXPathNumber(s string) float64 {
	s = strings.Trim(s, " \t\r\n")
	if strings.Trim(strings.TrimPrefix(s, "-"), "0123456789.") != "" {
		return math.NaN()
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return math.NaN()
	}
	return f // infinite when out of range
}

// --- evaluator ---------------------------------------------------------------

type evaluator struct {
	*dataView
	prefixes     cambium.PrefixScope
	unprefixed   cambium.Module // module of a name without a prefix
	excluded     map[cambium.SchemaNodeRef]bool
	configOnly   bool // the expression does not see state data (RFC 7950 §6.4.1)
	byModuleName bool // resolve prefixes as YANG module names (Tree.Select)
	current      *xnode
	dummy        *xnode // stands for all instances of its schema node (see kids)
	derefDepth   int    // guards against recursive deref() chains
}

func (ev *evaluator) resolvePrefix(prefix string) (cambium.Module, bool) {
	if ev.byModuleName {
		return ev.schema.moduleByName(prefix)
	}
	return ev.prefixes.ResolvePrefix(prefix)
}

type ectx struct {
	node *xnode
	pos  int // 0 if it is not known
	size int // 0 if it is not known
}

func (ev *evaluator) resolveStepName(qname string) (cambium.Module, string, error) {
	if prefix, local, ok := strings.Cut(qname, ":"); ok {
		mod, found := ev.resolvePrefix(prefix)
		if !found {
			return cambium.Module{}, "", fmt.Errorf("unknown prefix %q", prefix)
		}
		return mod, local, nil
	}
	if ev.byModuleName && ev.unprefixed.Name() == "" {
		return cambium.Module{}, "", fmt.Errorf("unprefixed node name %q requires module qualifier", qname)
	}
	return ev.unprefixed, qname, nil
}

func (ev *evaluator) resolveName(qname string) (ns, local string, err error) {
	mod, local, err := ev.resolveStepName(qname)
	if err != nil {
		return "", "", err
	}
	return mod.Namespace(), local, nil
}

// kids yields the children of n that the expression sees, in document order. For
// the condition of a data node, a dummy node replaces all instances of that
// node, or takes the place of the absent one (RFC 7950 §7.21.5).
func (ev *evaluator) kids(n *xnode) iter.Seq[*xnode] {
	return func(yield func(*xnode) bool) {
		dummy := ev.dummy
		if dummy != nil && dummy.parent != n {
			dummy = nil
		}
		for _, k := range n.kids {
			if dummy != nil && dummy.place() < k.order {
				if !yield(dummy) {
					return
				}
				dummy = nil
			}
			if !ev.hides(k) && !yield(k) {
				return
			}
		}
		if dummy != nil {
			yield(dummy)
		}
	}
}

// hides reports whether the expression does not see a node of the tree, nor what
// is below it.
func (ev *evaluator) hides(n *xnode) bool {
	return n.absent || ev.configOnly && n.schema.ReadOnly() ||
		ev.dummy != nil && ev.dummy.schema == n.schema ||
		len(ev.excluded) > 0 && ev.isExcluded(n.schema)
}

// hiddenInTree reports whether n or any of its ancestors is hidden from ev.
func (ev *evaluator) hiddenInTree(n *xnode) bool {
	for p := n; p != nil && p.parent != nil; p = p.parent {
		if ev.hides(p) {
			return true
		}
	}
	return false
}

// isExcluded reports whether sn, or a choice or case that it is in, is one of the
// excluded nodes.
func (ev *evaluator) isExcluded(sn cambium.SchemaNodeRef) bool {
	for {
		if ev.excluded[sn] {
			return true
		}
		parent, ok := sn.Parent()
		if !ok || !parent.IsChoice() && !parent.IsCase() {
			return false
		}
		sn = parent
	}
}

// mayHold reports whether the content of an anydata or anyxml node can have an
// element that a step with this test selects.
func (ev *evaluator) mayHold(n *xnode, test string) bool {
	if !n.hasContent() {
		return false
	}
	if test == "comment()" || strings.HasPrefix(test, "processing-instruction(") {
		return false
	}
	if test == "*" || test == "node()" || test == "text()" {
		return true
	}
	prefix, name, qualified := strings.Cut(test, ":")
	if !qualified {
		name = test
	}
	if qualified && name == "*" {
		mod, ok := ev.resolvePrefix(prefix)
		if !ok {
			return true
		}
		if n.members == nil {
			n.members = ev.opaqueMembers(n)
		}
		for _, modules := range n.members {
			if slices.Contains(modules, mod.Name()) || slices.Contains(modules, "") {
				return true
			}
		}
		return false
	}
	if n.members == nil {
		n.members = ev.opaqueMembers(n)
	}
	modules, found := n.members[name]
	if !found {
		return false // the usual case
	}
	mod := ev.unprefixed
	if qualified {
		var ok bool
		if mod, ok = ev.resolvePrefix(prefix); !ok {
			return true
		}
	}
	return slices.Contains(modules, mod.Name()) || slices.Contains(modules, "")
}

// unknownUntil returns the error for a result that depends on the answer to q.
func (ev *evaluator) unknownUntil(q *question) error {
	ev.wait(q)
	return errUnknown
}

// stringValue returns the string-value of n (XPath 1.0 §5).
func (ev *evaluator) stringValue(n *xnode) (xval, error) {
	parts, err := ev.appendText(nil, n)
	if err != nil {
		return xval{}, err
	}
	return joinText(parts), nil
}

func (ev *evaluator) appendText(parts []textPart, n *xnode) ([]textPart, error) {
	if n.isText {
		n = n.parent
	}
	switch {
	case n.inUse != nil:
		return nil, ev.unknownUntil(&n.inUse.question)
	case n.open != nil:
		return nil, ev.unknownUntil(&n.open.question)
	case n.isIdentity():
		return append(parts, textPart{s: ev.prefixedName(n), leaf: n}), nil
	case n.leaf:
		return append(parts, textPart{s: n.value, leaf: n}), nil
	case n.hasContent():
		return nil, errUnknown
	}
	var err error
	for k := range ev.kids(n) {
		if parts, err = ev.appendText(parts, k); err != nil {
			return nil, err
		}
	}
	return parts, nil
}

// scalar returns v, or for a node-set its string-value: that of the first node
// (XPath 1.0 §4.2).
func (ev *evaluator) scalar(v xval) (xval, error) {
	if v.kind != kNodeset {
		return v, nil
	}
	n, err := v.first()
	if n == nil {
		return strVal(""), err
	}
	return ev.stringValue(n)
}

func (ev *evaluator) validateTestPrefix(test string) error {
	if test == "node()" || test == "text()" || test == "comment()" || strings.HasPrefix(test, "processing-instruction(") || test == "*" {
		return nil
	}
	if prefix, local, ok := strings.Cut(test, ":"); ok && local == "*" {
		if _, found := ev.resolvePrefix(prefix); !found {
			return fmt.Errorf("unknown prefix %q", prefix)
		}
		return nil
	}
	_, _, err := ev.resolveName(test)
	return err
}

func (ev *evaluator) matchTest(n *xnode, axis, test string) (bool, error) {
	switch {
	case test == "node()":
		return true, nil
	case test == "text()":
		return n.isText, nil
	case test == "comment()" || strings.HasPrefix(test, "processing-instruction("):
		return false, nil
	case axis == "attribute":
		if !n.isAttr {
			return false, ev.validateTestPrefix(test)
		}
		if test == "*" {
			return true, nil
		}
		if prefix, local, ok := strings.Cut(test, ":"); ok && local == "*" {
			mod, found := ev.resolvePrefix(prefix)
			if !found {
				return false, fmt.Errorf("unknown prefix %q", prefix)
			}
			return n.ns == mod.Namespace(), nil
		}
		ns, local, err := ev.resolveName(test)
		if err != nil {
			return false, err
		}
		return n.name == local && n.ns == ns, nil
	case axis == "namespace":
		return false, ev.validateTestPrefix(test)
	case test == "*":
		return !n.isText && !n.isAttr && n.parent != nil, nil
	}
	if prefix, local, ok := strings.Cut(test, ":"); ok && local == "*" {
		mod, found := ev.resolvePrefix(prefix)
		if !found {
			return false, fmt.Errorf("unknown prefix %q", prefix)
		}
		return !n.isText && !n.isAttr && n.parent != nil && n.ns == mod.Namespace(), nil
	}
	ns, local, err := ev.resolveName(test)
	if err != nil {
		return false, err
	}
	return !n.isText && !n.isAttr && n.parent != nil && n.name == local && n.ns == ns, nil
}

func (ev *evaluator) eval(e xExpr, c ectx) (xval, error) {
	switch x := e.(type) {
	case *xNumber:
		return numVal(x.v), nil
	case *xLiteral:
		return xval{kind: kStr, s: x.s, literal: true}, nil
	case *xNeg:
		v, err := ev.evalScalar(x.x, c)
		if err != nil {
			return xval{}, err
		}
		return numVal(-v.toNum()), nil
	case *xCall:
		return ev.evalCall(x, c)
	case *xFilter:
		v, err := ev.eval(x.expr, c)
		if err != nil {
			return xval{}, err
		}
		if v.kind != kNodeset {
			return xval{}, fmt.Errorf("predicate on non-node-set")
		}
		kept, more, err := ev.applyPredicates(v.ns, v.more, v.more, x.preds, true, false)
		if err != nil {
			return xval{}, err
		}
		return xval{kind: kNodeset, ns: kept, more: more}, nil
	case *xLocation:
		return ev.evalPath(x, c)
	case *xBinary:
		return ev.evalBinary(x, c)
	default:
		return xval{}, fmt.Errorf("cannot evaluate %T", e)
	}
}

func (ev *evaluator) evalScalar(e xExpr, c ectx) (xval, error) {
	v, err := ev.eval(e, c)
	if err != nil {
		return xval{}, err
	}
	return ev.scalar(v)
}

func (ev *evaluator) evalBool(e xExpr, c ectx) (bool, error) {
	v, err := ev.eval(e, c)
	if err != nil {
		return false, err
	}
	return v.toBool()
}

func (ev *evaluator) evalBinary(x *xBinary, c ectx) (xval, error) {
	switch x.op {
	case "or", "and":
		decides := x.op == "or" // the value of one operand that is enough
		l, unknown := ev.evalBool(x.lhs, c)
		if unknown != nil && !errors.Is(unknown, errUnknown) {
			return xval{}, unknown
		}
		if unknown == nil && l == decides {
			return boolVal(decides), nil
		}
		r, err := ev.evalBool(x.rhs, c)
		if err != nil {
			return xval{}, err
		}
		if r == decides {
			return boolVal(decides), nil
		}
		return boolVal(!decides), unknown
	case "|":
		l, err := ev.eval(x.lhs, c)
		if err != nil {
			return xval{}, err
		}
		r, err := ev.eval(x.rhs, c)
		if err != nil {
			return xval{}, err
		}
		if l.kind != kNodeset || r.kind != kNodeset {
			return xval{}, fmt.Errorf("union of non-node-sets")
		}
		return xval{kind: kNodeset, ns: unionNodes(l.ns, r.ns), more: earlier(l.more, r.more)}, nil
	case "=", "!=", "<", "<=", ">", ">=":
		l, err := ev.eval(x.lhs, c)
		if err != nil {
			return xval{}, err
		}
		r, err := ev.eval(x.rhs, c)
		if err != nil {
			return xval{}, err
		}
		result, err := ev.compareValues(x.op, l, r)
		return boolVal(result), err
	default: // + - mul div mod
		l, err := ev.evalScalar(x.lhs, c)
		if err != nil {
			return xval{}, err
		}
		r, err := ev.evalScalar(x.rhs, c)
		if err != nil {
			return xval{}, err
		}
		return numVal(arith(x.op, l.toNum(), r.toNum())), nil
	}
}

func arith(op string, a, b float64) float64 {
	switch op {
	case "+":
		return a + b
	case "-":
		return a - b
	case "mul":
		return a * b
	case "div":
		return a / b
	case "mod":
		return math.Mod(a, b)
	}
	return math.NaN()
}

func unionNodes(a, b []*xnode) []*xnode {
	seen := make(map[*xnode]bool, len(a)+len(b))
	var out []*xnode
	for _, n := range append(append([]*xnode{}, a...), b...) {
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	sortNodes(out)
	return out
}

// --- comparison (XPath 1.0 §3.4) ---------------------------------------------

func (ev *evaluator) compareValues(op string, a, b xval) (bool, error) {
	equality := op == "=" || op == "!="
	// With a boolean, a node-set is a boolean too and not compared by node. For = and
	// != so is any other value.
	if (a.kind == kBool || b.kind == kBool) && (equality || a.kind == kNodeset || b.kind == kNodeset) {
		l, err := a.toBool()
		if err != nil {
			return false, err
		}
		r, err := b.toBool()
		if err != nil {
			return false, err
		}
		a, b = boolVal(l), boolVal(r)
	}
	return ev.compareOperands(op, a, b)
}

// operand is one operand of a pair in a comparison: a number or boolean, a string, or
// a node of a node-set as its string-value.
type operand struct {
	operandText
	kind    nameKind
	leaf    *xnode // that the operand is, or nil
	literal bool   // the text is a literal of the expression, in which a name can be resolved
	ofNodes bool   // it is from nodes only
	isText  bool   // it is the text node of leaf
	isNum   bool   // not a text
	num     float64
	hasNum  bool // num is the number that the text means
	opaque  bool // the text is not known
}

func (o *operand) toNum() float64 {
	if !o.isNum && !o.hasNum {
		o.num, o.hasNum = parseXPathNumber(o.text), true
	}
	return o.num
}

// operands are the operands on one side of a comparison. They are prepared when
// a pair first needs them, because the first pair can decide the comparison.
type operands struct {
	ev     *evaluator
	count  int
	value  xval
	ready  []*operand              // of nodes that do not keep it themselves
	scalar *operand                // the only operand if value is not a node-set
	texts  [nameKinds]*operandText // the meanings of scalar, see textFor
}

func (ev *evaluator) operands(v xval) operands {
	s := operands{ev: ev, count: 1, value: v}
	switch v.kind {
	case kNodeset:
		s.count = len(v.ns)
	case kStr:
		s.scalar = ev.textOperand(v)
	default: // a boolean is only compared with a boolean, or as a number
		s.scalar = &operand{num: v.toNum(), isNum: true}
	}
	return s
}

func (s *operands) at(i int) *operand {
	if s.scalar != nil {
		return s.scalar
	}
	if i < len(s.ready) && s.ready[i] != nil {
		return s.ready[i]
	}
	n := s.value.ns[i]
	isText := n.isText
	if isText {
		n = n.parent
	}
	if n.open != nil {
		return &operand{leaf: n, isText: isText} // see compareOpen
	}
	if n.leaf && (!isText || !n.isIdentity()) {
		return n.asOperand()
	}
	// The string-value of any other node depends on the evaluator.
	o := &operand{opaque: true}
	if v, err := s.ev.stringValue(n); err == nil {
		o = s.ev.textOperand(v)
		o.ofNodes = true // also if it is empty
	}
	if s.ready == nil {
		s.ready = make([]*operand, s.count)
	}
	s.ready[i] = o
	return o
}

// textFor returns the text of o, which is one of the operands, for a comparison with other
// (see operandText).
func (s *operands) textFor(o, other *operand) (*operandText, error) {
	kind := other.kind
	switch {
	case o.kind == identityName && kind == noNames && !other.literal:
		return &operandText{text: s.ev.prefixedName(o.leaf)}, nil
	case kind == noNames || o.ofNodes || kind == identityName && !o.literal:
		return &o.operandText, nil
	}
	if s.texts[kind] == nil { // o is the scalar, as text of the expression is no node
		t, err := s.ev.resolveNames(s.value, kind)
		if err != nil {
			return nil, err
		}
		s.texts[kind] = t
	}
	return s.texts[kind], nil
}

func (ev *evaluator) compareOperands(op string, a, b xval) (bool, error) {
	left, right := ev.operands(a), ev.operands(b)
	if left.count == 0 && a.more == 0 || right.count == 0 && b.more == 0 {
		return false, nil // before the work to prepare the other side
	}
	var unknown error // unless a known pair decides
	if a.more != 0 || b.more != 0 {
		unknown = errUnknown
	}
	for i := range left.count {
		l := left.at(i)
		for j := range right.count {
			r := right.at(j)
			result, err := left.compare(op, l, &right, r)
			switch {
			case err == nil && result:
				return true, nil
			case err == nil:
			case errors.Is(err, errUnknown):
				unknown = err
			default:
				return false, err
			}
		}
	}
	return false, unknown
}

// compare compares l with an operand of the other side.
func (s *operands) compare(op string, l *operand, right *operands, r *operand) (bool, error) {
	switch {
	case l.opaque || r.opaque:
		return false, errUnknown
	case l.isOpen() || r.isOpen():
		return s.compareOpen(op, l, right, r)
	case op != "=" && op != "!=" || l.isNum || r.isNum:
		return applyNumOp(op, l.toNum(), r.toNum()), nil
	case l.kind == noNames && r.kind == noNames:
		return (l.text == r.text) == (op == "="), nil // the usual case
	}
	equal, err := s.equal(l, right, r)
	return equal == (op == "="), err
}

// compareOpen compares two operands of which one is a leaf with an open value. The result
// is only known if it is the same for all values that the leaf can still have.
func (s *operands) compareOpen(op string, l *operand, right *operands, r *operand) (bool, error) {
	var results [2]bool // whether there is a false one, and a true one
	start := len(s.ev.waits)
	for _, x := range s.ev.possible(l) {
		for _, y := range s.ev.possible(r) {
			result, err := s.compare(op, x, right, y)
			switch {
			case errors.Is(err, errUnknown):
				results = [2]bool{true, true}
			case err != nil:
				return false, err
			case result:
				results[1] = true
			default:
				results[0] = true
			}
		}
	}
	if results[0] != results[1] {
		s.ev.waits = s.ev.waits[:start]
		return results[1], nil
	}
	for _, o := range []*operand{l, r} {
		if o.isOpen() {
			s.ev.wait(&o.leaf.open.question)
		}
	}
	return false, errUnknown
}

func (o *operand) isOpen() bool { return o.leaf != nil && o.leaf.open != nil }

// possible returns the operands that o can still be.
func (ev *evaluator) possible(o *operand) []*operand {
	if !o.isOpen() {
		return []*operand{o}
	}
	var values []*xnode
	for value := range o.leaf.possible {
		n := &xnode{schema: o.leaf.schema, hasSchema: o.leaf.hasSchema, leaf: true, isAttr: o.leaf.isAttr, annotDef: o.leaf.annotDef}
		n.setValue(value)
		if o.isText {
			n = &xnode{leaf: true, isText: true, parent: n}
		}
		values = append(values, n)
	}
	nodes := ev.operands(xval{kind: kNodeset, ns: values})
	out := make([]*operand, len(values))
	for i := range values {
		out[i] = nodes.at(i)
	}
	return out
}

// equal compares the texts of two operands of which one has names.
func (s *operands) equal(l *operand, right *operands, r *operand) (bool, error) {
	if l.kind == otherNames || r.kind == otherNames {
		return s.ev.compareForms(l, r)
	}
	lt, err := s.textFor(l, r)
	if err != nil {
		return false, err
	}
	rt, err := right.textFor(r, l)
	if err != nil {
		return false, err
	}
	equal, known, err := s.ev.equalTexts(lt, rt)
	if err == nil && !known {
		err = errUnknown
	}
	return equal, err
}

func applyNumOp(op string, a, b float64) bool {
	switch op {
	case "=":
		return a == b
	case "!=":
		return a != b
	default:
		return numCompare(op, a, b)
	}
}

func numCompare(op string, a, b float64) bool {
	switch op {
	case "<":
		return a < b
	case "<=":
		return a <= b
	case ">":
		return a > b
	case ">=":
		return a >= b
	}
	return false
}

// --- location paths ----------------------------------------------------------

func (ev *evaluator) evalPath(loc *xLocation, c ectx) (xval, error) {
	cur := xval{kind: kNodeset, ns: []*xnode{c.node}}
	switch {
	case loc.start != nil:
		v, err := ev.eval(loc.start, c)
		if err != nil {
			return xval{}, err
		}
		if v.kind != kNodeset {
			return xval{}, fmt.Errorf("location step on non-node-set")
		}
		cur = v
	case loc.abs:
		cur.ns[0] = ev.root
	}
	for i, step := range loc.steps {
		next, err := ev.evalStep(step, cur, loc.steps[i+1:])
		if err != nil {
			return xval{}, err
		}
		cur = next
	}
	return cur, nil
}

func isReverseAxis(axis string) bool {
	switch axis {
	case "parent", "ancestor", "ancestor-or-self", "preceding-sibling", "preceding":
		return true
	}
	return false
}

// leavesMatter reports whether the steps can select something from a leaf, or from a text
// node if there are no others.
func leavesMatter(steps []*xStep) (leaves, texts bool) {
	if len(steps) == 0 {
		return true, true
	}
	switch step := steps[0]; {
	case step.axis == "self":
		return leavesMatter(steps[1:])
	case step.axis != "child":
		return true, true
	case step.test != "node()" && step.test != "text()":
		return false, false // the usual case, as in "//name"
	}
	_, texts = leavesMatter(steps[1:])
	return texts, false
}

// excludesLeaves reports whether a predicate holds for no leaf, such as [name].
func excludesLeaves(pred xExpr) bool {
	loc, ok := pred.(*xLocation)
	if !ok || loc.abs || loc.start != nil {
		return false
	}
	leaves, _ := leavesMatter(loc.steps)
	return !leaves
}

// evalStep returns the nodes that a step selects from the nodes in cur, in
// document order. cur has no node twice. rest has the steps that follow: a leaf that is
// nothing to them is left out, as it may not be known whether the tree has it.
func (ev *evaluator) evalStep(step *xStep, cur xval, rest []*xStep) (xval, error) {
	leaves, texts := leavesMatter(rest)
	leaves = leaves && !slices.ContainsFunc(step.preds, excludesLeaves)
	texts = texts || len(step.preds) > 0 // they have a position too
	reverse := isReverseAxis(step.axis)
	out := xval{kind: kNodeset, more: cur.more}
	if cur.more != 0 && (step.axis == "parent" || step.axis == "ancestor" || step.axis == "ancestor-or-self" || step.axis == "preceding" || step.axis == "preceding-sibling") {
		out.more = ev.root.place() // it is not known which nodes these are
	}
	var cand []*xnode
	var seen map[*xnode]bool
	if len(cur.ns) > 1 && step.axis != "self" && step.axis != "child" {
		seen = make(map[*xnode]bool)
	}
	// For one node in cur: more is like out.more, and all is the same with the leaves too
	// that are nothing to the rest, as those have a position.
	var more, all int64
	mayBe := func(n *xnode, q *question) {
		ev.wait(q)
		if leaves || !n.leaf {
			more = earlier(more, n.place())
		}
		all = earlier(all, n.place())
	}
	add := func(n *xnode) error {
		if n == nil {
			return nil
		}
		ok, err := ev.matchTest(n, step.axis, step.test)
		switch {
		case ok && n.leaf && !leaves && len(step.preds) == 0:
		case ok && n.inUse != nil:
			mayBe(n, &n.inUse.question)
		case ok:
			cand = append(cand, n)
		}
		return err
	}
	addText := func(n *xnode) error {
		var waits *question
		if n.inUse != nil {
			waits = &n.inUse.question
		} else if n.mayBeEmpty() {
			waits = &n.open.question
		}
		if waits == nil {
			return add(n.ownText())
		}
		mayBe(n, waits)
		return nil
	}
	var walkForward func(n *xnode) error
	walkForward = func(n *xnode) error {
		if !n.leaf && n.inUse != nil {
			mayBe(n, &n.inUse.question)
			return nil
		}
		if err := add(n); err != nil {
			return err
		}
		if texts {
			if n.hasContent() {
				more = earlier(more, n.place())
			}
			if err := addText(n); err != nil {
				return err
			}
		}
		for k := range ev.kids(n) {
			if err := walkForward(k); err != nil {
				return err
			}
		}
		return nil
	}
	var walkReverse func(n *xnode) error
	walkReverse = func(n *xnode) error {
		if !n.leaf && n.inUse != nil {
			mayBe(n, &n.inUse.question)
			return nil
		}
		var kids []*xnode
		for k := range ev.kids(n) {
			kids = append(kids, k)
		}
		for i := len(kids) - 1; i >= 0; i-- {
			if err := walkReverse(kids[i]); err != nil {
				return err
			}
		}
		if texts {
			if n.hasContent() {
				more = earlier(more, n.place())
			}
			if err := addText(n); err != nil {
				return err
			}
		}
		return add(n)
	}
	concreteChild := step.axis == "child" && isConcreteQNameTest(step.test) && (!ev.byModuleName || strings.Contains(step.test, ":"))
	var stepMod cambium.Module
	var stepLocal string
	var stepKey nodeKey
	if concreteChild {
		var err error
		if stepMod, stepLocal, err = ev.resolveStepName(step.test); err != nil {
			return xval{}, err
		}
		stepKey = nodeKey{module: stepMod.Name(), name: stepLocal}
	}
	for _, ctxn := range cur.ns {
		if step.axis == "descendant-or-self" && seen[ctxn] {
			continue // selected from an ancestor, with all that is below it
		}
		prevUnprefixed := ev.unprefixed
		if ev.byModuleName && ctxn.hasSchema {
			ev.unprefixed = ctxn.schema.Module()
		}
		cand, more, all = cand[:0], 0, 0
		switch step.axis {
		case "self":
			if err := add(ctxn); err != nil {
				return xval{}, err
			}
		case "parent":
			if err := add(ctxn.parent); err != nil {
				return xval{}, err
			}
		case "ancestor":
			for p := ctxn.parent; p != nil; p = p.parent {
				if err := add(p); err != nil {
					return xval{}, err
				}
			}
		case "ancestor-or-self":
			for p := ctxn; p != nil; p = p.parent {
				if err := add(p); err != nil {
					return xval{}, err
				}
			}
		case "child":
			if ev.mayHold(ctxn, step.test) {
				more = ctxn.place() // or later
			}
			if concreteChild {
				if ev.dummy != nil && ev.dummy.parent == ctxn && ev.dummy.ns == stepMod.Namespace() && ev.dummy.name == stepLocal {
					if err := add(ev.dummy); err != nil {
						return xval{}, err
					}
				} else if named := ctxn.childrenNamed(stepKey); len(named) > 0 {
					sn := named[0].schema
					hidden := ev.configOnly && sn.ReadOnly() || ev.dummy != nil && ev.dummy.schema == sn || len(ev.excluded) > 0 && ev.isExcluded(sn)
					if !hidden {
						pool := named
						if len(named) > fewNodes && len(step.preds) > 0 && !named[0].added && (sn.IsList() || sn.IsLeafList()) {
							if indexed, ok := ev.indexedChildCandidates(ctxn, sn, named, step.preds); ok {
								pool = indexed
							}
						}
						for _, k := range pool {
							switch {
							case k.absent:
							case k.leaf && !leaves && len(step.preds) == 0:
							case k.inUse != nil:
								mayBe(k, &k.inUse.question)
							default:
								cand = append(cand, k)
							}
						}
					}
				}
				break
			}
			for k := range ev.kids(ctxn) {
				if err := add(k); err != nil {
					return xval{}, err
				}
			}
			if (step.test == "node()" || step.test == "text()") && texts {
				if err := addText(ctxn); err != nil {
					return xval{}, err
				}
			}
		case "descendant":
			if texts {
				if ctxn.hasContent() {
					more = earlier(more, ctxn.place())
				}
				if err := addText(ctxn); err != nil {
					return xval{}, err
				}
			}
			for k := range ev.kids(ctxn) {
				if err := walkForward(k); err != nil {
					return xval{}, err
				}
			}
		case "descendant-or-self":
			if seen[ctxn] {
				continue // selected from an ancestor, with all that is below it
			}
			if err := walkForward(ctxn); err != nil {
				return xval{}, err
			}
		case "following-sibling":
			if ctxn.parent != nil && !ctxn.isText && !ctxn.isAttr {
				for k := range ev.kids(ctxn.parent) {
					if k.place() > ctxn.place() {
						if err := add(k); err != nil {
							return xval{}, err
						}
					}
				}
			}
		case "preceding-sibling":
			if ctxn.parent != nil && !ctxn.isText && !ctxn.isAttr {
				var sibs []*xnode
				for k := range ev.kids(ctxn.parent) {
					if k.place() < ctxn.place() {
						sibs = append(sibs, k)
					}
				}
				for i := len(sibs) - 1; i >= 0; i-- {
					if err := add(sibs[i]); err != nil {
						return xval{}, err
					}
				}
			}
		case "following":
			start := ctxn
			if start.isAttr && start.parent != nil {
				parent := start.parent
				if texts {
					if parent.hasContent() {
						more = earlier(more, parent.place())
					}
					if err := addText(parent); err != nil {
						return xval{}, err
					}
				}
				for k := range ev.kids(parent) {
					if err := walkForward(k); err != nil {
						return xval{}, err
					}
				}
				start = parent
			} else if start.isText {
				start = start.parent
			}
			for p := start; p != nil && p.parent != nil; p = p.parent {
				for k := range ev.kids(p.parent) {
					if k.place() > p.place() {
						if err := walkForward(k); err != nil {
							return xval{}, err
						}
					}
				}
			}
		case "preceding":
			start := ctxn
			if start.isText || start.isAttr {
				start = start.parent
			}
			for p := start; p != nil && p.parent != nil; p = p.parent {
				var sibs []*xnode
				for k := range ev.kids(p.parent) {
					if k.place() < p.place() {
						sibs = append(sibs, k)
					}
				}
				for i := len(sibs) - 1; i >= 0; i-- {
					if err := walkReverse(sibs[i]); err != nil {
						return xval{}, err
					}
				}
			}
		case "attribute":
			if err := ev.validateTestPrefix(step.test); err != nil {
				return xval{}, err
			}
			if !ctxn.isText && !ctxn.isAttr && ctxn.parent != nil {
				for _, a := range ctxn.attrs {
					if err := add(a); err != nil {
						return xval{}, err
					}
				}
			}
		case "namespace":
			if err := ev.validateTestPrefix(step.test); err != nil {
				return xval{}, err
			}
		default:
			return xval{}, fmt.Errorf("unsupported axis %q", step.axis)
		}
		// A position counts the nodes of one context node (XPath 1.0 §2.4).
		kept, more, err := ev.applyPredicates(cand, more, earlier(more, all), step.preds, leaves, reverse)
		ev.unprefixed = prevUnprefixed
		if err != nil {
			return xval{}, err
		}
		out.more = earlier(out.more, more)
		for _, n := range kept {
			if seen[n] || n.leaf && !leaves {
				continue
			}
			if seen != nil {
				seen[n] = true
			}
			out.ns = append(out.ns, n)
		}
	}
	if len(cur.ns) > 1 || reverse {
		sortNodes(out.ns) // nodes at different depths or from a reverse axis can be out of order
	}
	return out, nil
}

// applyPredicates returns the nodes for which the predicates hold. more is the place of
// the first other node that there can be: one that is not known, or one for which it is
// not known whether a predicate holds. It leaves the positions before it as they are. If
// leaves are nothing to the caller, more is without them, but they still have a position,
// for which all is the first place.
func (ev *evaluator) applyPredicates(nodes []*xnode, more, all int64, preds []xExpr, leaves, reverse bool) ([]*xnode, int64, error) {
	for _, pred := range preds {
		var kept []*xnode
		unknown, first := more, all
		for i, n := range nodes {
			c := ectx{node: n, pos: i + 1, size: len(nodes)}
			if first != 0 {
				c.size = 0
				if reverse || first < n.place() {
					c.pos = 0
				}
			}
			prevUnprefixed := ev.unprefixed
			if ev.byModuleName && n.hasSchema {
				ev.unprefixed = n.schema.Module()
			}
			keep, err := ev.holds(pred, c)
			ev.unprefixed = prevUnprefixed
			switch {
			case errors.Is(err, errUnknown):
				all = earlier(all, n.place())
				if leaves || !n.leaf {
					unknown = earlier(unknown, n.place())
				}
			case err != nil:
				return nil, 0, err
			case keep:
				kept = append(kept, n)
			}
		}
		if _, position := pred.(*xNumber); position && len(kept) > 0 {
			unknown, all = 0, 0 // no other node has this position
		} else if excludesLeaves(pred) {
			all = unknown
		}
		nodes, more = kept, unknown
	}
	return nodes, more, nil
}

// holds evaluates a predicate for one node. A number is a position.
func (ev *evaluator) holds(pred xExpr, c ectx) (bool, error) {
	v, err := ev.eval(pred, c)
	switch {
	case err != nil:
		return false, err
	case v.kind == kNum && c.pos == 0:
		return false, errUnknown
	case v.kind == kNum:
		return v.n == float64(c.pos), nil
	}
	return v.toBool()
}
