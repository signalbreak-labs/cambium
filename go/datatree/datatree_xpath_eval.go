// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	raw       json.RawMessage // canonical token of a leaf or leaf-list instance, or content of anydata
	name      string
	ns        string // namespace URI
	value     string // leaf lexical value; "" for non-leaf
	leaf      bool
	hasSchema bool
	isText    bool // the text node of a leaf, which is its parent
	schema    cambium.SchemaNodeRef
	parent    *xnode
	kids      []*xnode
	level     []cambium.SchemaNodeRef // schema of kids, in their order
	order     int64                   // place in document order (see setOrder)
	text      *xnode                  // text node of this leaf, once a step has selected it
	operand   *operand                // this leaf in comparisons, once it has been compared
}

// orderGap is the distance between two nodes of a tree in document order. It
// leaves numbers after each node for its text node, and then for an absent node
// and any absent nodes below that one (see absentOrder).
const orderGap = 1 << 16

// setOrder numbers n and everything below it in document order, starting with
// next, and returns the number of the node that follows.
func (n *xnode) setOrder(next int64) int64 {
	n.order = next
	next += orderGap
	for _, k := range n.kids {
		next = k.setOrder(next)
	}
	return next
}

// absentOrder returns the place in document order of a child of n that is not
// in the tree: the one that the schema gives sn.
func (n *xnode) absentOrder(sn cambium.SchemaNodeRef) int64 {
	last, kids := n, n.kids
	for _, s := range n.level {
		if s == sn {
			break
		}
		for len(kids) > 0 && kids[0].schema == s {
			last, kids = kids[0], kids[1:]
		}
	}
	for last != n && len(last.kids) > 0 {
		last = last.kids[len(last.kids)-1]
	}
	return last.order + 2 // after the text node
}

func sortNodes(nodes []*xnode) {
	slices.SortFunc(nodes, func(a, b *xnode) int { return cmp.Compare(a.order, b.order) })
}

// textNode returns the text node of a leaf, or nil if n has no characters of
// its own (XPath 1.0 §5.7).
func (n *xnode) textNode() *xnode {
	if !n.leaf || n.isText || n.value == "" {
		return nil
	}
	if n.text == nil {
		n.text = &xnode{value: n.value, leaf: true, isText: true, parent: n, order: n.order + 1}
	}
	return n.text
}

// valueType returns the type of the value of a leaf or leaf-list instance (see
// valueType), or nil for any other node.
func (n *xnode) valueType() (cambium.ResolvedType, error) {
	if !n.leaf || !n.hasSchema {
		return nil, nil
	}
	ti, ok := n.schema.LeafType()
	if !ok {
		return nil, nil
	}
	return valueType(ti, n.raw, n.schema.Module().Name())
}

// buildXNodes builds the xnode children for a level, parallel to the schema, so
// names carry their namespace.
func buildXNodes(schema []cambium.SchemaNodeRef, data []*node, parent *xnode) []*xnode {
	present := make(map[nodeKey]*node, len(data))
	for _, d := range data {
		present[dataNodeKey(d)] = d
	}
	parent.level = schema
	var out []*xnode
	for _, sn := range schema {
		dn := present[schemaNodeKey(sn)]
		if dn == nil {
			continue
		}
		switch {
		case sn.IsLeaf():
			out = append(out, &xnode{name: sn.Name(), ns: sn.Namespace(), value: xmlTextFromToken(dn.value), raw: dn.value, leaf: true, schema: sn, hasSchema: true, parent: parent})
		case sn.IsLeafList():
			for _, v := range dn.values {
				out = append(out, &xnode{name: sn.Name(), ns: sn.Namespace(), value: xmlTextFromToken(v), raw: v, leaf: true, schema: sn, hasSchema: true, parent: parent})
			}
		case sn.IsContainer():
			xn := &xnode{name: sn.Name(), ns: sn.Namespace(), schema: sn, hasSchema: true, parent: parent}
			xn.kids = buildXNodes(childRefs(sn.DataChildren(true)), dn.children, xn)
			out = append(out, xn)
		case sn.IsList():
			for _, entry := range dn.entries {
				xn := &xnode{name: sn.Name(), ns: sn.Namespace(), schema: sn, hasSchema: true, parent: parent}
				xn.kids = buildXNodes(childRefs(sn.DataChildren(true)), entry, xn)
				out = append(out, xn)
			}
		case sn.IsAnyData(), sn.IsAnyXML():
			// Opaque: visible to XPath for existence and for when/must on the node
			// itself. An expression that needs the content fails.
			out = append(out, &xnode{name: sn.Name(), ns: sn.Namespace(), raw: dn.anyRaw, schema: sn, hasSchema: true, parent: parent})
		}
	}
	return out
}

var errOpaqueContent = errors.New("unsupported: content of an anydata or anyxml node")

// hasContent reports whether n is an anydata or anyxml node that is not empty.
func (n *xnode) hasContent() bool {
	return !n.leaf && len(n.raw) > 0 && string(n.raw) != "{}"
}

// mayHold reports whether the content of an anydata or anyxml node can have an
// element that a step with this test selects.
func (n *xnode) mayHold(test string) bool {
	if !n.hasContent() {
		return false
	}
	if test == "*" || test == "node()" {
		return true
	}
	name := test[strings.IndexByte(test, ':')+1:]
	if !bytes.Contains(n.raw, []byte(name)) && !bytes.Contains(n.raw, []byte(`\u`)) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(n.raw))
	dec.UseNumber()
	for {
		token, err := dec.Token()
		if err != nil {
			return !errors.Is(err, io.EOF)
		}
		if s, ok := token.(string); ok && s[strings.IndexByte(s, ':')+1:] == name {
			return true
		}
	}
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
	leafRefKeys  bool // compare list-key predicates with canonical identityref names
	root         *xnode
	module       cambium.Module
	unprefixedNS string
	excluded     map[cambium.SchemaNodeRef]bool
	current      *xnode
	dummy        *xnode                 // stands for all instances of its schema node (see kids)
	siblings     []*xnode               // children of the parent of dummy, once needed
	prefixNS     map[string]string      // explicit prefix bindings, consulted before module's
	dataNames    bool                   // names in literals are module names, as in the data
	paths        map[string]operandText // results of resolveInstancePath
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
	if ev.unprefixedNS != "" {
		return ev.unprefixedNS, qname, nil
	}
	return ev.module.Namespace(), qname, nil // fallback for callers without a bound context node
}

// kids returns the children of n. For the condition of a data node, a dummy
// node replaces all instances of that node, or takes the place of the absent
// one (RFC 7950 §7.21.5).
func (ev *evaluator) kids(n *xnode) []*xnode {
	d := ev.dummy
	if d == nil || n != d.parent {
		return n.kids
	}
	if ev.siblings == nil {
		at := 0
		for _, k := range n.kids {
			if k.schema == d.schema {
				continue
			}
			ev.siblings = append(ev.siblings, k)
			if k.order < d.order {
				at = len(ev.siblings)
			}
		}
		ev.siblings = slices.Insert(ev.siblings, at, d)
	}
	return ev.siblings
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
	for _, k := range ev.kids(n) {
		if ev.isExcluded(k) {
			continue
		}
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
			equal, err := leafRefKeysEqual(l.ns, r.ns)
			return boolVal(equal), err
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
	instancePath          // an instance-identifier in canonical JSON_IETF form
	nameKinds
)

// operand is one operand of a pair in a comparison: a number, a string, or a
// node of a node-set as its string-value.
type operand struct {
	operandText
	num    float64
	isNum  bool
	kind   nameKind
	opaque bool // the string-value is not known (see errOpaqueContent)
}

// operandText is the text of an operand, as it is or for a comparison with a
// value of some nameKind.
type operandText struct {
	text  string
	names *names // set if the text has names that may not be resolved
}

type names struct {
	// guess is the text if a prefix that does not resolve is that of the
	// belongs-to statement of a submodule, or else empty.
	guess string
	steps []iidStep // of an instance-identifier, as written
	// asWritten is set for the instance-identifier in a leaf whose schema does
	// not tell what it names, so that its prefixes are not known.
	asWritten bool
}

// mayEqual reports whether two different texts can be equal once the prefixes
// in them are known.
func (t *operandText) mayEqual(u *operandText) bool {
	a, b := t.names, u.names
	if a != nil && a.guess != "" && a.guess == u.text || b != nil && b.guess != "" && b.guess == t.text {
		return true
	}
	return a != nil && b != nil && (a.asWritten || b.asWritten) && mayBeSamePath(a.steps, b.steps)
}

func (o *operand) toNum() float64 {
	if o.isNum {
		return o.num
	}
	return parseXPathNumber(o.text)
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

func (s *operands) at(i int) (*operand, error) {
	if s.nodes == nil {
		return &s.scalar, nil
	}
	if i < len(s.ready) && s.ready[i] != nil {
		return s.ready[i], nil
	}
	n := s.nodes[i]
	if n.isText {
		n = n.parent
	}
	if n.operand != nil && !s.ev.dataNames {
		return n.operand, nil
	}
	return s.prepare(i, n)
}

func (s *operands) prepare(i int, n *xnode) (*operand, error) {
	if n.leaf && !s.ev.dataNames {
		var err error
		n.operand, err = leafOperand(n)
		return n.operand, err
	}
	// The string-value of any other node depends on the evaluator.
	text, err := s.ev.stringValue(n)
	o := &operand{operandText: operandText{text: text}, opaque: err != nil}
	if s.ready == nil {
		s.ready = make([]*operand, s.count)
	}
	s.ready[i] = o
	return o, nil
}

// textAs returns the text of operand i, which is o, for a comparison with a
// value of the given kind. The names in the value of an identityref or
// instance-identifier are module names, as in JSON_IETF, but those in an
// expression are prefixes of the module that it is written in (RFC 7950 §6.4.1,
// §9.10.3). Text is therefore resolved for such a comparison. A name that does
// not resolve stays as written.
func (s *operands) textAs(i int, o *operand, kind nameKind) (*operandText, error) {
	if o.kind != noNames || kind == noNames {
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
		s.texts[kind][i] = &t
	}
	return s.texts[kind][i], nil
}

func (ev *evaluator) resolveNames(text string, kind nameKind) (operandText, error) {
	if kind == instancePath {
		return ev.resolveInstancePath(text)
	}
	mod, local, ok := ev.resolveIdentityName(text)
	switch {
	case ok:
		return operandText{text: mod.Name() + ":" + local}, nil
	case ev.hasSubmodules():
		return operandText{text: text, names: &names{guess: ev.module.Name() + ":" + local}}, nil
	default:
		return operandText{text: text}, nil
	}
}

func (ev *evaluator) compareNodeset(op string, a, b xval) (bool, error) {
	left, right := ev.operands(a), ev.operands(b)
	wantEqual, numbers := op == "=", op != "=" && op != "!="
	var unknown error
	for i := range left.count {
		l, err := left.at(i)
		if err != nil {
			return false, err
		}
		for j := range right.count {
			r, err := right.at(j)
			if err != nil {
				return false, err
			}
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
			lt, rt := &l.operandText, &r.operandText
			if l.kind != r.kind {
				if lt, err = left.textAs(i, l, r.kind); err != nil {
					return false, err
				}
				if rt, err = right.textAs(j, r, l.kind); err != nil {
					return false, err
				}
			}
			equal := lt.text == rt.text
			if !equal && (lt.names != nil || rt.names != nil) && lt.mayEqual(rt) {
				unknown = errUnknownPrefix
				continue
			}
			if equal == wantEqual {
				return true, nil
			}
		}
	}
	return false, unknown
}

var errUnknownPrefix = errors.New("unsupported: comparison that depends on an unknown prefix")

func leafOperand(n *xnode) (*operand, error) {
	o := &operand{operandText: operandText{text: n.value}}
	if ti, ok := n.schema.LeafType(); !ok || n.value == "" || !holdsNames(ti) {
		return o, nil
	}
	resolved, err := n.valueType()
	if err != nil {
		return nil, err
	}
	switch resolved.(type) {
	case cambium.ResolvedIdentityRef:
		o.kind = identityName
		if !strings.Contains(o.text, ":") {
			o.text = n.schema.Module().Name() + ":" + o.text
		}
	case cambium.ResolvedInstanceIdentifier:
		o.kind = instancePath
		_, resolves, err := resolveJSONInstanceIdentifier(n.value, n.schema.Module())
		if err != nil {
			return nil, err
		}
		steps, _ := parseInstanceIdentifier(n.value)
		o.names = &names{steps: steps, asWritten: !resolves}
	}
	return o, nil
}

// holdsNames reports whether a value of type ti can be that of an identityref
// or instance-identifier, which only the value itself tells for a union.
func holdsNames(ti cambium.TypeInfo) bool {
	switch ti.Base() {
	case cambium.BaseTypeIdentityRef, cambium.BaseTypeInstanceIdentifier:
		return true
	case cambium.BaseTypeLeafRef, cambium.BaseTypeUnion:
		switch r := ti.Resolved().(type) {
		case cambium.ResolvedLeafRef:
			rt, ok := r.Realtype()
			return ok && rt != nil && holdsNames(*rt)
		case cambium.ResolvedUnion:
			return slices.ContainsFunc(r.Members(), holdsNames)
		}
	}
	return false
}

// mayBeSamePath reports whether two instance-identifiers can be equal, given
// that the prefixes in them, and the types of the keys, are not known.
func mayBeSamePath(a, b []iidStep) bool {
	return len(a) > 0 && slices.EqualFunc(a, b, func(a, b iidStep) bool {
		return a.name == b.name && slices.EqualFunc(a.preds, b.preds, func(a, b iidPred) bool {
			return a.kind == b.kind && a.name == b.name && mayBeSameValue(a.value, b.value)
		})
	})
}

func mayBeSameValue(a, b string) bool {
	x, isPath := parseInstanceIdentifier(a)
	if y, ok := parseInstanceIdentifier(b); isPath && ok {
		return mayBeSamePath(x, y)
	}
	if a[strings.IndexByte(a, ':')+1:] == b[strings.IndexByte(b, ':')+1:] {
		return true // maybe one identity
	}
	if slices.Equal(slices.Sorted(strings.FieldsSeq(a)), slices.Sorted(strings.FieldsSeq(b))) {
		return true // maybe the same bits
	}
	n, errN := strconv.ParseFloat(a, 64)
	m, errM := strconv.ParseFloat(b, 64)
	return errN == nil && errM == nil && n == m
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

// submoduleScope resolves prefixes as schemaScope does, and any other as the
// belongs-to prefix of a submodule.
type submoduleScope struct{ schemaScope }

func (s submoduleScope) namespace(prefix string) (string, bool) {
	if ns, ok := s.schemaScope.namespace(prefix); ok {
		return ns, true
	}
	return s.module.Namespace(), true
}

// resolveInstancePath converts an instance-identifier in an expression to the
// canonical form of the data. Any other text is returned as it is, also a path
// in which a name has no prefix (RFC 7950 §9.13.2).
func (ev *evaluator) resolveInstancePath(text string) (operandText, error) {
	if t, ok := ev.paths[text]; ok {
		return t, nil
	}
	t := operandText{text: text}
	if steps, ok := parseInstanceIdentifier(text); ok {
		t.names = &names{steps: steps}
	}
	if t.names != nil && fullyQualified(t.names.steps) {
		scope := schemaScope{module: ev.module}
		path, ok, err := instanceIdentifierFromLexical(text, ev.module, scope)
		if err != nil {
			return operandText{}, err
		}
		if ok {
			t.text = path
		}
		if ev.hasSubmodules() {
			if t.names.guess, _, err = instanceIdentifierFromLexical(text, ev.module, submoduleScope{scope}); err != nil {
				return operandText{}, err
			}
		}
	}
	if ev.paths == nil {
		ev.paths = make(map[string]operandText)
	}
	ev.paths[text] = t
	return t, nil
}

func fullyQualified(steps []iidStep) bool {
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
	seen := make(map[*xnode]bool)
	add := func(n *xnode) error {
		if n == nil || ev.isExcluded(n) {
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
			if ctxn.mayHold(step.test) {
				return nil, errOpaqueContent
			}
			for _, k := range ev.kids(ctxn) {
				if err := add(k); err != nil {
					return nil, err
				}
			}
			if step.test == "node()" {
				if err := add(ctxn.textNode()); err != nil {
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
					if n.hasContent() && !ev.isExcluded(n) {
						return errOpaqueContent
					}
					if err := add(n.textNode()); err != nil {
						return err
					}
				}
				for _, k := range ev.kids(n) {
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
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	if len(cur) > 1 {
		sortNodes(out) // nodes at different depths can be out of order
	}
	return out, nil
}

func (ev *evaluator) isExcluded(n *xnode) bool {
	if ev == nil || len(ev.excluded) == 0 || n == nil {
		return false
	}
	if n.isText {
		n = n.parent
	}
	if !n.hasSchema {
		return false
	}
	if ev.excluded[n.schema] {
		return true
	}
	for _, ancestor := range n.schema.Ancestors() {
		if ev.excluded[ancestor] {
			return true
		}
	}
	return false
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
