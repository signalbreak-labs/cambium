// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"bytes"
	"cmp"
	"encoding/json"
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
// in the literals of a comparison see textAs.

// xnode is an XML-data-model view of a data node, with parent links for the
// parent/ancestor axes.
type xnode struct {
	leafValue // of a leaf or leaf-list instance; token is also the content of anydata

	name      string
	ns        string // namespace URI
	value     string // leaf lexical value; "" for non-leaf
	leaf      bool
	hasSchema bool
	isText    bool // the text node of a leaf, which is its parent
	schema    cambium.SchemaNodeRef
	parent    *xnode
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
	next += orderGap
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
		at := n.parent.level.find(n.schema)
		i, _ := slices.BinarySearchFunc(kids, at, func(k *xnode, at int) int { return cmp.Compare(k.at, at) })
		if i > 0 {
			last = kids[i-1]
		}
	}
	for last != n.parent && len(last.kids) > 0 {
		last = last.kids[len(last.kids)-1]
	}
	n.order = last.place() + 2 // after the text node
	return n.order
}

func sortNodes(nodes []*xnode) {
	slices.SortFunc(nodes, func(a, b *xnode) int { return cmp.Compare(a.place(), b.place()) })
}

// ownText returns the text node of a leaf, or nil if n has no characters of
// its own (XPath 1.0 §5.7).
func (n *xnode) ownText() *xnode {
	if !n.leaf || n.isText || n.value == "" {
		return nil
	}
	if n.textNode == nil {
		n.textNode = &xnode{value: n.value, leaf: true, isText: true, parent: n, order: n.order + 1}
	}
	return n.textNode
}

// valueType returns the type of the value of a leaf or leaf-list instance: that
// of the node that a leafref refers to, and for a union the member that the
// value belongs to. It returns nil for any other node.
func (n *xnode) valueType() cambium.ResolvedType {
	if !n.leaf || !n.hasSchema {
		return nil
	}
	if n.member != nil {
		return n.member.Resolved()
	}
	ti, _ := n.schema.LeafType()
	return realType(ti).Resolved()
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
// in the data. All entries of a list share one.
type schemaLevel struct {
	nodes  []cambium.SchemaNodeRef
	places map[cambium.SchemaNodeRef]int // lookup cache, see find
}

// find returns the place of a schema node in the level.
func (l *schemaLevel) find(sn cambium.SchemaNodeRef) int {
	if l.places == nil {
		l.places = make(map[cambium.SchemaNodeRef]int, len(l.nodes))
		for i, n := range l.nodes {
			l.places[n] = i
		}
	}
	return l.places[sn]
}

// dataView is the view of a tree that its constraints have. paths has the paths
// that they are written with, as many evaluations need the same ones.
type dataView struct {
	root   *xnode
	schema *schemaSet
	paths  map[writtenPath]*operandText
}

func (t *Tree) view() *dataView {
	root := &xnode{}
	root.kids = buildXNodes(&schemaLevel{nodes: flattenTopLevel(t.schema.bound...)}, t.roots, root)
	root.setOrder(orderGap)
	return &dataView{root: root, schema: t.schema, paths: make(map[writtenPath]*operandText)}
}

// buildXNodes builds the xnode children for a level, parallel to the schema, so
// names carry their namespace.
func buildXNodes(level *schemaLevel, data []*node, parent *xnode) []*xnode {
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
		case sn.IsLeaf():
			out = append(out, &xnode{leafValue: dn.value, name: sn.Name(), ns: sn.Namespace(), value: xmlTextFromToken(dn.value.token), leaf: true, schema: sn, hasSchema: true, parent: parent, at: i})
		case sn.IsLeafList():
			for _, v := range dn.values {
				out = append(out, &xnode{leafValue: v, name: sn.Name(), ns: sn.Namespace(), value: xmlTextFromToken(v.token), leaf: true, schema: sn, hasSchema: true, parent: parent, at: i})
			}
		case sn.IsContainer():
			xn := &xnode{name: sn.Name(), ns: sn.Namespace(), schema: sn, hasSchema: true, parent: parent, at: i}
			xn.kids = buildXNodes(&schemaLevel{nodes: entrySchema(sn)}, dn.children, xn)
			out = append(out, xn)
		case sn.IsList():
			children := &schemaLevel{nodes: entrySchema(sn)}
			for _, entry := range dn.entries {
				xn := &xnode{name: sn.Name(), ns: sn.Namespace(), schema: sn, hasSchema: true, parent: parent, at: i}
				xn.kids = buildXNodes(children, entry, xn)
				out = append(out, xn)
			}
		case sn.IsAnyData(), sn.IsAnyXML():
			// Opaque: visible to XPath for existence and for when/must on the node
			// itself. An expression that needs the content fails.
			out = append(out, &xnode{leafValue: leafValue{token: dn.anyRaw}, name: sn.Name(), ns: sn.Namespace(), schema: sn, hasSchema: true, parent: parent, at: i})
		}
	}
	return out
}

var errOpaqueContent = errors.New("unsupported: content of an anydata or anyxml node")

// hasContent reports whether n is an anydata or anyxml node that is not empty.
func (n *xnode) hasContent() bool {
	return !n.leaf && len(n.token) > 0 && string(n.token) != "{}"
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
	kind xkind
	ns   []*xnode
	s    string
	n    float64
	b    bool
}

func boolVal(b bool) xval   { return xval{kind: kBool, b: b} }
func numVal(n float64) xval { return xval{kind: kNum, n: n} }
func strVal(s string) xval  { return xval{kind: kStr, s: s} }

func (v xval) toBool() bool {
	switch v.kind {
	case kNodeset:
		return len(v.ns) > 0
	case kStr:
		return v.s != ""
	case kNum:
		return v.n != 0 && !math.IsNaN(v.n)
	default:
		return v.b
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
	leafRefKeys bool // compare list-key predicates with canonical identityref names
	module      cambium.Module
	unprefixed  cambium.Module // module of a name without a prefix
	excluded    map[cambium.SchemaNodeRef]bool
	configOnly  bool // the expression does not see state data (RFC 7950 §6.4.1)
	current     *xnode
	dummy       *xnode            // stands for all instances of its schema node (see kids)
	prefixNS    map[string]string // explicit prefix bindings, consulted before module's
}

type ectx struct {
	node *xnode
	pos  int
	size int
}

func (ev *evaluator) resolveName(qname string) (ns, local string, err error) {
	if i := strings.Index(qname, ":"); i >= 0 {
		prefix := qname[:i]
		local = qname[i+1:]
		if ns, ok := ev.prefixNS[prefix]; ok {
			return ns, local, nil
		}
		mod, ok := ev.module.ResolvePrefix(prefix)
		if !ok {
			return "", "", fmt.Errorf("unknown prefix %q", prefix)
		}
		return mod.Namespace(), local, nil
	}
	return ev.unprefixed.Namespace(), qname, nil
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
	return ev.configOnly && n.schema.ReadOnly() ||
		ev.dummy != nil && ev.dummy.schema == n.schema ||
		len(ev.excluded) > 0 && ev.isExcluded(n.schema)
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
	if test == "*" || test == "node()" {
		return true
	}
	prefix, name, qualified := strings.Cut(test, ":")
	if !qualified {
		name = test
	}
	if n.members == nil {
		var err error
		if n.members, err = contentMembers(n); err != nil {
			return true
		}
	}
	modules, found := n.members[name]
	if !found {
		return false // the usual case
	}
	mod := ev.unprefixed
	if qualified {
		var ok bool
		if mod, ok = ev.module.ResolvePrefix(prefix); !ok {
			return true
		}
	}
	return slices.Contains(modules, mod.Name()) || slices.Contains(modules, "")
}

// contentMembers returns the names of all members in the content of an anydata or
// anyxml node, at any depth, each with the modules that it belongs to. The name of
// a module is empty if it is not known.
func contentMembers(n *xnode) (map[string][]string, error) {
	parent := ""
	if n.schema.IsAnyData() {
		parent = n.schema.Module().Name()
	}
	dec := json.NewDecoder(bytes.NewReader(n.token))
	dec.UseNumber() // a number can be too large for a float64
	members := make(map[string][]string)
	return members, addMembers(members, dec, parent)
}

// addMembers adds the names of the members in the next JSON value. A member without
// a module name belongs to the module of the object it is in, parent (RFC 7951
// section 4).
func addMembers(members map[string][]string, dec *json.Decoder, parent string) error {
	open, err := dec.Token()
	if err != nil || open != json.Delim('{') && open != json.Delim('[') {
		return err
	}
	for dec.More() {
		module := parent
		if open == json.Delim('{') {
			key, err := dec.Token()
			if err != nil {
				return err
			}
			name, _ := key.(string)
			if mod, local, qualified := strings.Cut(name, ":"); qualified {
				module, name = mod, local
			}
			if !slices.Contains(members[name], module) {
				members[name] = append(members[name], module)
			}
		}
		if err := addMembers(members, dec, module); err != nil {
			return err
		}
	}
	_, err = dec.Token() // the closing delimiter
	return err
}

// stringValue returns the string-value of n (XPath 1.0 §5).
func (ev *evaluator) stringValue(n *xnode) (string, error) {
	if n.leaf {
		return n.value, nil
	}
	if n.hasContent() {
		return "", errOpaqueContent
	}
	var b strings.Builder
	for k := range ev.kids(n) {
		s, err := ev.stringValue(k)
		if err != nil {
			return "", err
		}
		b.WriteString(s)
	}
	return b.String(), nil
}

// scalar returns v, or for a node-set its string-value: that of the first node
// (XPath 1.0 §4.2).
func (ev *evaluator) scalar(v xval) (xval, error) {
	if v.kind != kNodeset {
		return v, nil
	}
	if len(v.ns) == 0 {
		return strVal(""), nil
	}
	s, err := ev.stringValue(v.ns[0])
	return strVal(s), err
}

func (ev *evaluator) matchTest(n *xnode, test string) (bool, error) {
	if test == "node()" || test == "*" {
		return true, nil // the steps select text nodes for node() only
	}
	ns, local, err := ev.resolveName(test)
	if err != nil {
		return false, err
	}
	return n.name == local && n.ns == ns, nil
}

func (ev *evaluator) eval(e xExpr, c ectx) (xval, error) {
	switch x := e.(type) {
	case *xNumber:
		return numVal(x.v), nil
	case *xLiteral:
		return strVal(x.s), nil
	case *xNeg:
		v, err := ev.evalScalar(x.x, c)
		if err != nil {
			return xval{}, err
		}
		return numVal(-v.toNum()), nil
	case *xCall:
		return ev.evalCall(x, c)
	case *xLocation:
		ns, err := ev.evalPath(x, c)
		if err != nil {
			return xval{}, err
		}
		return xval{kind: kNodeset, ns: ns}, nil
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

func (ev *evaluator) evalBinary(x *xBinary, c ectx) (xval, error) {
	switch x.op {
	case "or":
		l, err := ev.eval(x.lhs, c)
		if err != nil {
			return xval{}, err
		}
		if l.toBool() {
			return boolVal(true), nil
		}
		r, err := ev.eval(x.rhs, c)
		if err != nil {
			return xval{}, err
		}
		return boolVal(r.toBool()), nil
	case "and":
		l, err := ev.eval(x.lhs, c)
		if err != nil {
			return xval{}, err
		}
		if !l.toBool() {
			return boolVal(false), nil
		}
		r, err := ev.eval(x.rhs, c)
		if err != nil {
			return xval{}, err
		}
		return boolVal(r.toBool()), nil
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
		return xval{kind: kNodeset, ns: unionNodes(l.ns, r.ns)}, nil
	case "=", "!=", "<", "<=", ">", ">=":
		l, err := ev.eval(x.lhs, c)
		if err != nil {
			return xval{}, err
		}
		r, err := ev.eval(x.rhs, c)
		if err != nil {
			return xval{}, err
		}
		if ev.leafRefKeys && x.op == "=" && l.kind == kNodeset && r.kind == kNodeset {
			return boolVal(leafRefKeysEqual(l.ns, r.ns)), nil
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
	// With a boolean, a node-set is a boolean too and not compared by node.
	if a.kind == kBool && b.kind == kNodeset {
		b = boolVal(b.toBool())
	} else if b.kind == kBool && a.kind == kNodeset {
		a = boolVal(a.toBool())
	}
	switch equality := op == "=" || op == "!="; {
	case a.kind == kNodeset || b.kind == kNodeset:
		return ev.compareNodeset(op, a, b)
	case equality && (a.kind == kBool || b.kind == kBool):
		return (a.toBool() == b.toBool()) == (op == "="), nil
	case !equality || a.kind == kNum || b.kind == kNum:
		return applyNumOp(op, a.toNum(), b.toNum()), nil
	default:
		return (a.s == b.s) == (op == "="), nil
	}
}

// nameKind tells how the text of an operand names schema nodes or identities.
type nameKind uint8

const (
	noNames      nameKind = iota
	identityName          // "module:identity"
	pathName              // an instance-identifier
	nameKinds
)

// operand is one operand of a pair in a comparison: a number, a string, or a
// node of a node-set as its string-value.
type operand struct {
	operandText
	kind   nameKind
	isNum  bool // a number, not a text
	num    float64
	hasNum bool // num is the number that the text means
	opaque bool // the string-value is not known (see errOpaqueContent)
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
	nodes  []*xnode
	scalar operand                   // the only operand if there are no nodes
	ready  []*operand                // of nodes that do not keep it themselves
	texts  [nameKinds][]*operandText // see textAs
}

func (ev *evaluator) operands(v xval) operands {
	s := operands{ev: ev, count: 1}
	switch v.kind {
	case kNodeset:
		s.nodes, s.count = v.ns, len(v.ns)
	case kNum:
		s.scalar.num, s.scalar.isNum = v.n, true
	default:
		s.scalar.text = v.toStr()
	}
	return s
}

func (s *operands) at(i int) *operand {
	if s.nodes == nil {
		return &s.scalar
	}
	if i < len(s.ready) && s.ready[i] != nil {
		return s.ready[i]
	}
	n := s.nodes[i]
	if n.isText {
		n = n.parent
	}
	if n.leaf {
		if n.operand == nil {
			n.operand = leafOperand(n)
		}
		return n.operand
	}
	// The string-value of any other node depends on the evaluator.
	text, err := s.ev.stringValue(n)
	o := &operand{operandText: operandText{text: text}, opaque: err != nil}
	if s.ready == nil {
		s.ready = make([]*operand, s.count)
	}
	s.ready[i] = o
	return o
}

// textAs returns the text of operand i, which is o, for a comparison with a
// value of the given kind (see resolveNames).
func (s *operands) textAs(i int, o *operand, kind nameKind) (*operandText, error) {
	if o.kind != noNames || kind == noNames {
		return &o.operandText, nil
	}
	if kind == identityName && s.nodes != nil && !strings.Contains(o.text, ":") {
		// A value of a string leaf, for example, is no name in the expression.
		return &o.operandText, nil
	}
	if s.texts[kind] == nil {
		s.texts[kind] = make([]*operandText, s.count)
	}
	if s.texts[kind][i] == nil {
		t, err := s.ev.resolveNames(o.text, kind)
		if err != nil {
			return nil, err
		}
		s.texts[kind][i] = t
	}
	return s.texts[kind][i], nil
}

func (ev *evaluator) compareNodeset(op string, a, b xval) (bool, error) {
	left, right := ev.operands(a), ev.operands(b)
	if left.count == 0 || right.count == 0 {
		return false, nil // before the work to prepare the other side
	}
	wantEqual, numbers := op == "=", op != "=" && op != "!="
	var unknown error
	for i := range left.count {
		l := left.at(i)
		for j := range right.count {
			r := right.at(j)
			if l.opaque || r.opaque {
				unknown = errOpaqueContent
				continue
			}
			if numbers || l.isNum || r.isNum {
				if applyNumOp(op, l.toNum(), r.toNum()) {
					return true, nil
				}
				continue
			}
			lt, err := left.textAs(i, l, r.kind)
			if err != nil {
				return false, err
			}
			rt, err := right.textAs(j, r, l.kind)
			if err != nil {
				return false, err
			}
			equal, known, err := lt.equals(rt)
			if err != nil {
				return false, err
			}
			if !known {
				unknown = errUnknownNames
				continue
			}
			if equal == wantEqual {
				return true, nil
			}
		}
	}
	return false, unknown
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

func (ev *evaluator) evalPath(loc *xLocation, c ectx) ([]*xnode, error) {
	var cur []*xnode
	switch {
	case loc.start != nil:
		v, err := ev.eval(loc.start, c)
		if err != nil {
			return nil, err
		}
		if v.kind != kNodeset {
			return nil, fmt.Errorf("location step on non-node-set")
		}
		cur = v.ns
	case loc.abs:
		cur = []*xnode{ev.root}
	default:
		cur = []*xnode{c.node}
	}
	for i, step := range loc.steps {
		// Only a child step tells whether it needs the content of anydata, and a
		// text node has no children, so "//name" does not need to select them.
		texts := i+1 == len(loc.steps) || loc.steps[i+1].axis != "child"
		next, err := ev.evalStep(step, cur, texts)
		if err != nil {
			return nil, err
		}
		cur = next
	}
	return cur, nil
}

// evalStep returns the nodes that a step selects from the nodes in cur, in
// document order. cur has no node twice. texts tells whether text nodes matter
// to the caller.
func (ev *evaluator) evalStep(step *xStep, cur []*xnode, texts bool) ([]*xnode, error) {
	var out, cand []*xnode
	var seen map[*xnode]bool // only these axes can select a node from two others
	if len(cur) > 1 && (step.axis == "parent" || step.axis == "descendant-or-self") {
		seen = make(map[*xnode]bool)
	}
	add := func(n *xnode) error {
		if n == nil {
			return nil
		}
		ok, err := ev.matchTest(n, step.test)
		if ok {
			cand = append(cand, n)
		}
		return err
	}
	for _, ctxn := range cur {
		cand = cand[:0]
		switch step.axis {
		case "self":
			if err := add(ctxn); err != nil {
				return nil, err
			}
		case "parent":
			if err := add(ctxn.parent); err != nil {
				return nil, err
			}
		case "child":
			if ev.mayHold(ctxn, step.test) {
				return nil, errOpaqueContent
			}
			for k := range ev.kids(ctxn) {
				if err := add(k); err != nil {
					return nil, err
				}
			}
			if step.test == "node()" {
				if err := add(ctxn.ownText()); err != nil {
					return nil, err
				}
			}
		case "descendant-or-self":
			if seen[ctxn] {
				continue // selected from an ancestor, with all that is below it
			}
			var walk func(n *xnode) error
			walk = func(n *xnode) error {
				if err := add(n); err != nil {
					return err
				}
				if texts {
					if n.hasContent() {
						return errOpaqueContent
					}
					if err := add(n.ownText()); err != nil {
						return err
					}
				}
				for k := range ev.kids(n) {
					if err := walk(k); err != nil {
						return err
					}
				}
				return nil
			}
			if err := walk(ctxn); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("unsupported axis %q", step.axis)
		}
		// A position counts the nodes of one context node (XPath 1.0 §2.4).
		kept, err := ev.applyPredicates(cand, step.preds)
		if err != nil {
			return nil, err
		}
		for _, n := range kept {
			if seen[n] {
				continue
			}
			if seen != nil {
				seen[n] = true
			}
			out = append(out, n)
		}
	}
	if len(cur) > 1 {
		sortNodes(out) // nodes at different depths can be out of order
	}
	return out, nil
}

func (ev *evaluator) applyPredicates(nodes []*xnode, preds []xExpr) ([]*xnode, error) {
	for _, pred := range preds {
		var kept []*xnode
		size := len(nodes)
		for i, n := range nodes {
			v, err := ev.eval(pred, ectx{node: n, pos: i + 1, size: size})
			if err != nil {
				return nil, err
			}
			keep := v.toBool()
			if v.kind == kNum {
				keep = v.n == float64(i+1) // positional predicate
			}
			if keep {
				kept = append(kept, n)
			}
		}
		nodes = kept
	}
	return nodes, nil
}
