// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

// Data-tree read / navigation API.
//
// This file adds NodeRef, NodeSet, DataSiblings, Value, Decimal64, and the
// read-only DataTree accessors per the language-neutral adapter contract (see
// /spec, /conformance, and docs/contributing/adding-a-binding.md).

package libyangbackend

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"

	"github.com/signalbreak-labs/cambium/go/internal/libyang"
)

// Decimal64 is a fixed-point decimal64 value.
type Decimal64 struct {
	raw            int64
	fractionDigits uint8
}

// NewDecimal64 creates a Decimal64 from its raw fixed-point integer and the
// number of fraction digits (1..=18).
func NewDecimal64(raw int64, fractionDigits uint8) Decimal64 {
	return Decimal64{raw: raw, fractionDigits: fractionDigits}
}

// Raw returns the fixed-point integer representation.
func (d Decimal64) Raw() int64 { return d.raw }

// FractionDigits returns the number of fractional digits.
func (d Decimal64) FractionDigits() uint8 { return d.fractionDigits }

// String returns the RFC-7950 canonical form (at least one fractional digit
// when fraction-digits > 0).
func (d Decimal64) String() string {
	return libyang.FormatDecimal64(d.raw, d.fractionDigits, true)
}

// ValueKind classifies a typed YANG leaf/leaf-list value.
type ValueKind int

// Typed value kinds; ValueKindNone is the zero value for an absent or
// uninterpreted value.
const (
	ValueKindNone ValueKind = iota
	ValueInt8
	ValueInt16
	ValueInt32
	ValueInt64
	ValueUint8
	ValueUint16
	ValueUint32
	ValueUint64
	ValueDecimal64
	ValueBool
	ValueEmpty
	ValueStr
	ValueBinary
	ValueEnum
	ValueBits
	ValueIdentityref
	ValueInstanceIdentifier
)

// Value is a typed YANG leaf/leaf-list value.
type Value struct {
	kind    ValueKind
	i64     int64
	u64     uint64
	str     string
	b       []byte
	bits    []string
	dec     Decimal64
	boolean bool
}

// NewPathOpts controls the behaviour of DataTree.NewPath.
type NewPathOpts struct {
	// Update replaces an existing leaf/list value instead of returning an error.
	Update bool
	// Output creates the path under an RPC/action output node. An operation that
	// has nodes of its input cannot get nodes of its output, and the other way
	// around.
	Output bool
	// Opaque creates an opaque node if the value is not valid. It replaces the
	// defaults of the node. A valid value creates an ordinary node. A leaf has
	// one value, so a leaf with an opaque node exists: Update replaces it.
	Opaque bool
}

func (o NewPathOpts) raw() uint32 {
	var opts uint32
	if o.Update {
		opts |= libyang.NewPathUpdate
	}
	if o.Output {
		opts |= libyang.NewPathOutput
	}
	if o.Opaque {
		opts |= libyang.NewPathOpaque
	}
	return opts
}

// ImplicitOpts controls which implicit/default nodes AddDefaults materializes.
type ImplicitOpts struct {
	// NoState adds no defaults of state data. Those that the tree has stay.
	NoState bool
	// Output adds the defaults of the output of an RPC or action that has no
	// nodes yet. Otherwise its nodes decide: a request gets the defaults of the
	// input and a reply those of the output.
	Output bool
}

func (o ImplicitOpts) raw() uint32 {
	var opts uint32
	if o.NoState {
		opts |= libyang.ImplicitNoState
	}
	if o.Output {
		opts |= libyang.ImplicitOutput
	}
	return opts
}

// NodeAddr is an opaque path-key handle returned by DataTree.NewPath. It
// identifies the created/updated node by its absolute data path and survives
// root re-anchoring.
type NodeAddr struct {
	path string
}

// Path returns the absolute data path of the node this handle addresses.
func (a NodeAddr) Path() string { return a.path }

// Kind returns the value kind.
func (v Value) Kind() ValueKind { return v.kind }

// Int8 returns the int8 value, if any.
func (v Value) Int8() (int8, bool) {
	if v.kind != ValueInt8 {
		return 0, false
	}
	return int8(v.i64), true // #nosec G115 -- kind==ValueInt8 guarantees i64 was ParseInt'd at bitSize 8
}

// Int16 returns the int16 value, if any.
func (v Value) Int16() (int16, bool) {
	if v.kind != ValueInt16 {
		return 0, false
	}
	return int16(v.i64), true // #nosec G115 -- kind==ValueInt16 guarantees i64 was ParseInt'd at bitSize 16
}

// Int32 returns the int32 value, if any.
func (v Value) Int32() (int32, bool) {
	if v.kind != ValueInt32 {
		return 0, false
	}
	return int32(v.i64), true // #nosec G115 -- kind==ValueInt32 guarantees i64 was ParseInt'd at bitSize 32
}

// Int64 returns the int64 value, if any.
func (v Value) Int64() (int64, bool) {
	if v.kind != ValueInt64 {
		return 0, false
	}
	return v.i64, true
}

// Uint8 returns the uint8 value, if any.
func (v Value) Uint8() (uint8, bool) {
	if v.kind != ValueUint8 {
		return 0, false
	}
	return uint8(v.u64), true // #nosec G115 -- kind==ValueUint8 guarantees u64 was ParseUint'd at bitSize 8
}

// Uint16 returns the uint16 value, if any.
func (v Value) Uint16() (uint16, bool) {
	if v.kind != ValueUint16 {
		return 0, false
	}
	return uint16(v.u64), true // #nosec G115 -- kind==ValueUint16 guarantees u64 was ParseUint'd at bitSize 16
}

// Uint32 returns the uint32 value, if any.
func (v Value) Uint32() (uint32, bool) {
	if v.kind != ValueUint32 {
		return 0, false
	}
	return uint32(v.u64), true // #nosec G115 -- kind==ValueUint32 guarantees u64 was ParseUint'd at bitSize 32
}

// Uint64 returns the uint64 value, if any.
func (v Value) Uint64() (uint64, bool) {
	if v.kind != ValueUint64 {
		return 0, false
	}
	return v.u64, true
}

// Decimal64 returns the decimal64 value, if any.
func (v Value) Decimal64() (Decimal64, bool) {
	if v.kind != ValueDecimal64 {
		return Decimal64{}, false
	}
	return v.dec, true
}

// Bool returns the boolean value and whether the value is a boolean.
func (v Value) Bool() (val, ok bool) {
	if v.kind != ValueBool {
		return false, false
	}
	return v.boolean, true
}

// Empty reports whether the value is the empty type.
func (v Value) Empty() bool { return v.kind == ValueEmpty }

// Str returns the string value, if this is a plain string.
func (v Value) Str() (string, bool) {
	if v.kind != ValueStr {
		return "", false
	}
	return v.str, true
}

// Binary returns the base64-decoded binary value, if any.
func (v Value) Binary() ([]byte, bool) {
	if v.kind != ValueBinary {
		return nil, false
	}
	return v.b, true
}

// Enum returns the enumeration name, if any.
func (v Value) Enum() (string, bool) {
	if v.kind != ValueEnum {
		return "", false
	}
	return v.str, true
}

// Bits returns the set of bit names, if any.
func (v Value) Bits() ([]string, bool) {
	if v.kind != ValueBits {
		return nil, false
	}
	return v.bits, true
}

// Identityref returns the identityref value, if any.
func (v Value) Identityref() (string, bool) {
	if v.kind != ValueIdentityref {
		return "", false
	}
	return v.str, true
}

// InstanceIdentifier returns the instance-identifier value, if any.
func (v Value) InstanceIdentifier() (string, bool) {
	if v.kind != ValueInstanceIdentifier {
		return "", false
	}
	return v.str, true
}

// NodeRef is a borrowed handle to one node in a DataTree. It inherits the
// tree's single-goroutine/external-synchronization contract, and mutations to
// the tree invalidate previously borrowed handles, also mutations that fail
// after they may have started. A handle to an opaque node only has a name and a
// path, all other reads fail.
type NodeRef struct {
	tree *DataTree
	raw  libyang.RawNode
}

func (n NodeRef) assertValid(op string) error {
	if n.tree == nil || !n.raw.Fresh() {
		return &Error{Code: RuleCodeStale, Op: op, Err: fmt.Errorf("stale data handle")}
	}
	return nil
}

// Path returns the absolute canonical path of this node. Two entries of a list
// have the same path if their keys differ only in the type, like the number 1
// and the string "1" in a union. The handle still refers to its own entry.
// A handle from Get or TryGet returns their argument if the canonical path does
// not find the node, for example if a key has both kinds of quotes.
func (n NodeRef) Path() (string, error) {
	if err := n.assertValid("path"); err != nil {
		return "", err
	}
	return n.raw.Path(), nil
}

// Name returns the schema-local node name.
func (n NodeRef) Name() (string, error) {
	if err := n.assertValid("name"); err != nil {
		return "", err
	}
	return n.raw.Name()
}

// ValueStr returns the canonical value string for a leaf or leaf-list.
// For non-term nodes it returns ("", false, nil).
func (n NodeRef) ValueStr() (value string, ok bool, err error) {
	if err := n.assertValid("value str"); err != nil {
		return "", false, err
	}
	return n.raw.ValueStr()
}

// Value returns the typed value for a leaf or leaf-list.
// For non-term nodes it returns (Value{}, false, nil).
func (n NodeRef) Value() (Value, bool, error) {
	if err := n.assertValid("value"); err != nil {
		return Value{}, false, err
	}
	s, ok, err := n.raw.ValueStr()
	if err != nil || !ok {
		return Value{}, false, err
	}
	base, fractionDigits, err := n.raw.ValueType()
	if err != nil {
		return Value{}, false, wrap("value", err)
	}
	v, err := parseValue(s, baseTypeFromRaw(base), fractionDigits)
	if err != nil {
		return Value{}, false, wrap("value", err)
	}
	return v, true, nil
}

// IsDefault reports whether this node was created from a default value.
func (n NodeRef) IsDefault() (bool, error) {
	if err := n.assertValid("is default"); err != nil {
		return false, err
	}
	return n.raw.IsDefault()
}

// Schema returns the compiled schema node for this data node.
func (n NodeRef) Schema() (SchemaNodeRef, error) {
	if err := n.assertValid("schema"); err != nil {
		return SchemaNodeRef{}, err
	}
	ptr, ok, err := n.raw.SchemaPtr()
	if err != nil {
		return SchemaNodeRef{}, wrap("schema", err)
	}
	if !ok {
		return SchemaNodeRef{}, wrap("schema", fmt.Errorf("schema not found"))
	}
	forest, err := n.tree.owner.schemaForest()
	if err != nil {
		return SchemaNodeRef{}, wrap("schema", err)
	}
	ref, ok := forest.schemaRefByPtr(ptr)
	if !ok {
		return SchemaNodeRef{}, wrap("schema", fmt.Errorf("schema not in forest"))
	}
	return ref, nil
}

// Children returns the immediate children in declaration order. It is empty for
// anydata and anyxml, use Select to get nodes in their content.
func (n NodeRef) Children() (DataSiblings, error) {
	if err := n.assertValid("children"); err != nil {
		return DataSiblings{}, err
	}
	nodes, err := n.raw.Children()
	if err != nil {
		return DataSiblings{}, wrap("children", err)
	}
	return DataSiblings{tree: n.tree, nodes: nodes}, nil
}

// Siblings returns this node and all its siblings in declaration order.
func (n NodeRef) Siblings() (DataSiblings, error) {
	if err := n.assertValid("siblings"); err != nil {
		return DataSiblings{}, err
	}
	nodes, err := n.raw.Siblings()
	if err != nil {
		return DataSiblings{}, wrap("siblings", err)
	}
	return DataSiblings{tree: n.tree, nodes: nodes}, nil
}

// AsUserOrdered returns a read-only positional view if this node is an
// ordered-by user list or leaf-list. For system-ordered targets it returns
// ok=false and no error.
func (n NodeRef) AsUserOrdered() (UserOrderedView, bool, error) {
	if err := n.assertValid("as user ordered"); err != nil {
		return UserOrderedView{}, false, err
	}
	schema, err := n.Schema()
	if err != nil {
		return UserOrderedView{}, false, err
	}
	if schema.OrderedBy() != OrderedByUser {
		return UserOrderedView{}, false, nil
	}
	return UserOrderedView{entry: n}, true, nil
}

// NodeSet is an ordered set of nodes returned by an XPath selection.
type NodeSet struct {
	tree  *DataTree
	nodes []libyang.RawNode
}

// Len returns the number of matched nodes.
func (s NodeSet) Len() int { return len(s.nodes) }

// IsEmpty reports whether the selection is empty.
func (s NodeSet) IsEmpty() bool { return len(s.nodes) == 0 }

// Get returns the node at index.
func (s NodeSet) Get(i int) (NodeRef, bool) {
	if i < 0 || i >= len(s.nodes) {
		return NodeRef{}, false
	}
	return NodeRef{tree: s.tree, raw: s.nodes[i]}, true
}

// Iter returns all matched nodes in document order.
func (s NodeSet) Iter() []NodeRef {
	out := make([]NodeRef, len(s.nodes))
	for i, n := range s.nodes {
		out[i] = NodeRef{tree: s.tree, raw: n}
	}
	return out
}

// DataSiblings is an ordered list of data-node siblings.
type DataSiblings struct {
	tree  *DataTree
	nodes []libyang.RawNode
}

// Len returns the number of siblings.
func (s DataSiblings) Len() int { return len(s.nodes) }

// IsEmpty reports whether there are no siblings.
func (s DataSiblings) IsEmpty() bool { return len(s.nodes) == 0 }

// Get returns the sibling at index.
func (s DataSiblings) Get(i int) (NodeRef, bool) {
	if i < 0 || i >= len(s.nodes) {
		return NodeRef{}, false
	}
	return NodeRef{tree: s.tree, raw: s.nodes[i]}, true
}

// Iter returns all siblings in order.
func (s DataSiblings) Iter() []NodeRef {
	out := make([]NodeRef, len(s.nodes))
	for i, n := range s.nodes {
		out[i] = NodeRef{tree: s.tree, raw: n}
	}
	return out
}

// Get returns the node at the given absolute data path. A missing path yields
// E0006 (DataPath).
func (t *DataTree) Get(path string) (NodeRef, error) {
	node, ok, err := t.raw.FindNode(path)
	if err != nil {
		return NodeRef{}, wrap("get", err)
	}
	if !ok {
		return NodeRef{}, wrap("get", fmt.Errorf("path not found: %s", path))
	}
	return NodeRef{tree: t, raw: node}, nil
}

// TryGet returns the node at path, or ok=false for a missing path.
func (t *DataTree) TryGet(path string) (NodeRef, bool) {
	node, ok, err := t.raw.FindNode(path)
	if err != nil || !ok {
		return NodeRef{}, false
	}
	return NodeRef{tree: t, raw: node}, true
}

// Exists reports whether a node exists at path.
func (t *DataTree) Exists(path string) bool {
	_, ok, _ := t.raw.FindNode(path)
	return ok
}

// Select evaluates an XPath against the tree and returns the matched data nodes
// in document order. Text nodes, annotations and the document root are left out
// without an error. On an empty tree, Select checks the expression against the
// schema and returns no matches. Checking its runtime result type requires data.
func (t *DataTree) Select(xpath string) (NodeSet, error) {
	nodes, err := t.raw.Select(xpath)
	if err != nil {
		return NodeSet{}, wrap("select", err)
	}
	return NodeSet{tree: t, nodes: nodes}, nil
}

// RootNodes returns the top-level data nodes in declaration order.
func (t *DataTree) RootNodes() (DataSiblings, error) {
	nodes, err := t.raw.RootNodes()
	if err != nil {
		return DataSiblings{}, wrap("root nodes", err)
	}
	return DataSiblings{tree: t, nodes: nodes}, nil
}

// UserOrderedView is a read-only positional view of an ordered-by user list or
// leaf-list. Its positions are those that UserOrderedList takes.
type UserOrderedView struct {
	entry NodeRef // any entry of the list
}

func (v UserOrderedView) entries() ([]libyang.RawNode, error) {
	if err := v.entry.assertValid("user ordered view"); err != nil {
		return nil, err
	}
	nodes, err := v.entry.raw.Instances()
	return nodes, wrap("user ordered view", err)
}

// Len returns the number of entries.
func (v UserOrderedView) Len() (int, error) {
	nodes, err := v.entries()
	return len(nodes), err
}

// IsEmpty reports whether there are no entries.
func (v UserOrderedView) IsEmpty() (bool, error) {
	n, err := v.Len()
	if err != nil {
		return false, err
	}
	return n == 0, nil
}

// Get returns the entry at index.
func (v UserOrderedView) Get(i int) (NodeRef, bool, error) {
	nodes, err := v.entries()
	if err != nil || i < 0 || i >= len(nodes) {
		return NodeRef{}, false, err
	}
	return NodeRef{tree: v.entry.tree, raw: nodes[i]}, true, nil
}

// Iter returns all entries in insertion order.
func (v UserOrderedView) Iter() ([]NodeRef, error) {
	nodes, err := v.entries()
	if err != nil {
		return nil, err
	}
	out := make([]NodeRef, len(nodes))
	for i, n := range nodes {
		out[i] = NodeRef{tree: v.entry.tree, raw: n}
	}
	return out, nil
}

// FindByKey returns the positional index of the list entry whose key leaves
// match the supplied [{name,value}, ...] pairs. The name of any other leaf
// matches no entry.
func (v UserOrderedView) FindByKey(keys [][2]string) (index int, ok bool, err error) {
	// A duplicate key name in the query cannot unambiguously identify a
	// composite-key entry — it would match the same child twice and inflate the
	// match count (e.g. [{"a","x"},{"a","x"}] falsely matching an entry keyed on
	// "a" alone). Reject it instead of returning a false positive.
	seen := make(map[string]struct{}, len(keys))
	for _, kv := range keys {
		if _, dup := seen[kv[0]]; dup {
			return 0, false, nil
		}
		seen[kv[0]] = struct{}{}
	}
	entries, err := v.Iter()
	if err != nil {
		return 0, false, err
	}
	for idx, entry := range entries {
		children, err := entry.Children()
		if err != nil {
			return 0, false, err
		}
		allMatch := true
		for _, kv := range keys {
			found := false
			for i := 0; i < children.Len(); i++ {
				child, _ := children.Get(i)
				name, _ := child.Name()
				if name != kv[0] {
					continue
				}
				isKey, err := child.raw.IsKey()
				if err != nil {
					return 0, false, wrap("find by key", err)
				}
				s, ok, err := child.ValueStr()
				if err != nil {
					return 0, false, err
				}
				found = isKey && ok && s == kv[1]
				break
			}
			if !found {
				allMatch = false
				break
			}
		}
		if allMatch {
			return idx, true, nil
		}
	}
	return 0, false, nil
}

func parseValue(s string, base BaseType, fractionDigits uint8) (Value, error) {
	switch base {
	case BaseTypeInt8:
		v, err := strconv.ParseInt(s, 10, 8)
		if err != nil {
			return Value{}, fmt.Errorf("invalid int8: %w", err)
		}
		return Value{kind: ValueInt8, i64: v}, nil
	case BaseTypeInt16:
		v, err := strconv.ParseInt(s, 10, 16)
		if err != nil {
			return Value{}, fmt.Errorf("invalid int16: %w", err)
		}
		return Value{kind: ValueInt16, i64: v}, nil
	case BaseTypeInt32:
		v, err := strconv.ParseInt(s, 10, 32)
		if err != nil {
			return Value{}, fmt.Errorf("invalid int32: %w", err)
		}
		return Value{kind: ValueInt32, i64: v}, nil
	case BaseTypeInt64:
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return Value{}, fmt.Errorf("invalid int64: %w", err)
		}
		return Value{kind: ValueInt64, i64: v}, nil
	case BaseTypeUint8:
		v, err := strconv.ParseUint(s, 10, 8)
		if err != nil {
			return Value{}, fmt.Errorf("invalid uint8: %w", err)
		}
		return Value{kind: ValueUint8, u64: v}, nil
	case BaseTypeUint16:
		v, err := strconv.ParseUint(s, 10, 16)
		if err != nil {
			return Value{}, fmt.Errorf("invalid uint16: %w", err)
		}
		return Value{kind: ValueUint16, u64: v}, nil
	case BaseTypeUint32:
		v, err := strconv.ParseUint(s, 10, 32)
		if err != nil {
			return Value{}, fmt.Errorf("invalid uint32: %w", err)
		}
		return Value{kind: ValueUint32, u64: v}, nil
	case BaseTypeUint64:
		v, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			return Value{}, fmt.Errorf("invalid uint64: %w", err)
		}
		return Value{kind: ValueUint64, u64: v}, nil
	case BaseTypeDecimal64:
		dec, err := parseDecimal64(s, fractionDigits)
		if err != nil {
			return Value{}, err
		}
		return Value{kind: ValueDecimal64, dec: dec}, nil
	case BaseTypeString:
		return Value{kind: ValueStr, str: s}, nil
	case BaseTypeBoolean:
		switch s {
		case "true":
			return Value{kind: ValueBool, boolean: true}, nil
		case "false":
			return Value{kind: ValueBool, boolean: false}, nil
		default:
			return Value{}, fmt.Errorf("invalid boolean: %s", s)
		}
	case BaseTypeEmpty:
		return Value{kind: ValueEmpty}, nil
	case BaseTypeBinary:
		b, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			return Value{}, fmt.Errorf("invalid base64: %w", err)
		}
		return Value{kind: ValueBinary, b: b}, nil
	case BaseTypeEnumeration:
		return Value{kind: ValueEnum, str: s}, nil
	case BaseTypeBits:
		var bits []string
		if s != "" {
			bits = strings.Fields(s)
		}
		return Value{kind: ValueBits, bits: bits}, nil
	case BaseTypeIdentityRef:
		return Value{kind: ValueIdentityref, str: s}, nil
	case BaseTypeInstanceIdentifier:
		return Value{kind: ValueInstanceIdentifier, str: s}, nil
	default:
		return Value{kind: ValueStr, str: s}, nil
	}
}

// NewPath creates or updates a node at `path`.
// A nil `value` creates an inner node (container/list); a non-nil value sets a
// leaf or leaf-list. The returned NodeAddr is an opaque path-key handle.
func (t *DataTree) NewPath(path string, value *string, opts NewPathOpts) (NodeAddr, error) {
	if err := t.raw.NewPath(path, value, opts.raw()); err != nil {
		return NodeAddr{}, wrap("new path", err)
	}
	return NodeAddr{path: path}, nil
}

// SetValue changes the value of an existing leaf or leaf-list at `path`.
// It returns true if the value (or default flag) changed and false if the
// value was identical (a true no-op). A default entry of a leaf-list becomes a
// given one, which replaces the other defaults (RFC 7950 section 7.7.2).
func (t *DataTree) SetValue(path, value string) (bool, error) {
	changed, err := t.raw.SetValue(path, value)
	return changed, wrap("set value", err)
}

// RemovePath removes and frees the subtree at `path`.
func (t *DataTree) RemovePath(path string) error {
	return wrap("remove path", t.raw.RemovePath(path))
}

// UnlinkPath detaches the subtree at `path` and returns it as an owned tree.
// The detached tree shares this tree's context.
func (t *DataTree) UnlinkPath(path string) (*DataTree, error) {
	raw, err := t.raw.UnlinkPath(path)
	if err != nil {
		return nil, wrap("unlink path", err)
	}
	return &DataTree{owner: t.owner, raw: raw}, nil
}

// AddDefaults materializes implicit/default nodes according to `opts`. It also
// removes those that are not in use any more after a change of the data.
func (t *DataTree) AddDefaults(opts ImplicitOpts) error {
	return wrap("add defaults", t.raw.AddDefaults(opts.raw()))
}

func parseDecimal64(s string, fractionDigits uint8) (Decimal64, error) {
	if fractionDigits == 0 {
		raw, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return Decimal64{}, fmt.Errorf("invalid decimal64: %w", err)
		}
		return Decimal64{raw: raw}, nil
	}
	negative := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	s = strings.TrimPrefix(s, "+")
	wholeStr, fracStr, _ := strings.Cut(s, ".")
	if wholeStr == "" && fracStr == "" {
		return Decimal64{}, fmt.Errorf("empty decimal64 value")
	}
	var whole int64
	if wholeStr != "" {
		v, err := strconv.ParseInt(wholeStr, 10, 64)
		if err != nil {
			return Decimal64{}, fmt.Errorf("invalid decimal64: %w", err)
		}
		whole = v
	}
	fracDigits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, fracStr)
	width := int(fractionDigits)
	if len(fracDigits) < width {
		fracDigits += strings.Repeat("0", width-len(fracDigits))
	} else if len(fracDigits) > width {
		fracDigits = fracDigits[:width]
	}
	fracVal, err := strconv.ParseInt(fracDigits, 10, 64)
	if err != nil {
		return Decimal64{}, fmt.Errorf("invalid decimal64: %w", err)
	}
	divisor := int64(1)
	for i := uint8(0); i < fractionDigits; i++ {
		divisor *= 10
	}
	raw := whole*divisor + fracVal
	if negative {
		raw = -raw
	}
	return Decimal64{raw: raw, fractionDigits: fractionDigits}, nil
}
