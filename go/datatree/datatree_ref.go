// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"fmt"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

type nodeTarget struct {
	parent  *nodeTarget
	node    *node
	elemIdx int // entry index for kindList, element index for kindLeafList
}

// NodeRef is a generation-checked borrowed handle to one data node instance in
// a Tree. Any mutating operation on the tree advances its generation and causes
// subsequent calls on previously obtained NodeRefs to return RuleCodeStale
// (CAMBIUM_E0007).
type NodeRef struct {
	tree   *Tree
	gen    uint64
	target *nodeTarget
}

func (n NodeRef) assertValid(op string) error {
	if n.tree == nil || n.target == nil || n.tree.gen != n.gen {
		return newError(cambium.RuleCodeStale, op, fmt.Errorf("stale data handle"))
	}
	return nil
}

// Path returns the absolute canonical RFC 7951 data path of this node.
func (n NodeRef) Path() (string, error) {
	if err := n.assertValid("path"); err != nil {
		return "", err
	}
	return formatTargetPath(n.target), nil
}

// Name returns the schema-local node name.
func (n NodeRef) Name() (string, error) {
	if err := n.assertValid("name"); err != nil {
		return "", err
	}
	return n.target.node.name, nil
}

// Value returns the typed Value for a leaf or leaf-list element. Non-term nodes
// return (Value{}, false, nil).
func (n NodeRef) Value() (Value, bool, error) {
	if err := n.assertValid("value"); err != nil {
		return Value{}, false, err
	}
	switch n.target.node.kind {
	case kindLeaf:
		return n.target.node.value.val, true, nil
	case kindLeafList:
		return n.target.node.values[n.target.elemIdx].val, true, nil
	default:
		return Value{}, false, nil
	}
}

// ValueStr returns the canonical string value for a leaf or leaf-list element.
// Non-term nodes return ("", false, nil).
func (n NodeRef) ValueStr() (value string, ok bool, err error) {
	v, ok, err := n.Value()
	if err != nil || !ok {
		return "", false, err
	}
	return v.CanonicalString(), true, nil
}

// IsDefault reports whether this node was materialized from a schema default.
func (n NodeRef) IsDefault() (bool, error) {
	if err := n.assertValid("is default"); err != nil {
		return false, err
	}
	switch n.target.node.kind {
	case kindLeaf, kindLeafList, kindContainer:
		return n.target.node.added, nil
	default:
		return false, nil
	}
}

// Schema returns the schema node instantiated by this data node.
func (n NodeRef) Schema() (cambium.SchemaNodeRef, error) {
	if err := n.assertValid("schema"); err != nil {
		return cambium.SchemaNodeRef{}, err
	}
	return n.target.node.schema, nil
}

// Annotations returns a defensive copy of the RFC 7952 metadata annotations
// attached to this node, list entry, or leaf-list element.
func (n NodeRef) Annotations() ([]Annotation, error) {
	if err := n.assertValid("annotations"); err != nil {
		return nil, err
	}
	dn := n.target.node
	switch dn.kind {
	case kindList:
		return wrapAnnotations(annotsAt(dn.entryAnnots, n.target.elemIdx)), nil
	case kindLeafList:
		return wrapAnnotations(annotsAt(dn.valueAnnots, n.target.elemIdx)), nil
	default:
		return wrapAnnotations(dn.annots), nil
	}
}

// Children returns the immediate child instances in declaration order (keys
// first for list entries).
func (n NodeRef) Children() (DataSiblings, error) {
	if err := n.assertValid("children"); err != nil {
		return DataSiblings{}, err
	}
	dn := n.target.node
	var raw []*node
	switch dn.kind {
	case kindContainer, kindRPC, kindAction, kindNotification:
		raw = dn.children
	case kindList:
		raw = dn.entries[n.target.elemIdx]
	default:
		return DataSiblings{tree: n.tree, gen: n.gen}, nil
	}
	return DataSiblings{tree: n.tree, gen: n.gen, targets: expandTargets(n.target, raw)}, nil
}

// Siblings returns this node together with all siblings sharing the same parent
// in declaration order (expanded per list entry / leaf-list element).
func (n NodeRef) Siblings() (DataSiblings, error) {
	if err := n.assertValid("siblings"); err != nil {
		return DataSiblings{}, err
	}
	var raw []*node
	parent := n.target.parent
	switch {
	case parent == nil:
		raw = n.tree.roots
	case parent.node.kind == kindList:
		raw = parent.node.entries[parent.elemIdx]
	default:
		raw = parent.node.children
	}
	return DataSiblings{tree: n.tree, gen: n.gen, targets: expandTargets(parent, raw)}, nil
}

// AsUserOrdered returns a read-only positional view if this node belongs to an
// ordered-by user list or leaf-list. System-ordered nodes return (zero, false, nil).
func (n NodeRef) AsUserOrdered() (UserOrderedView, bool, error) {
	if err := n.assertValid("as user ordered"); err != nil {
		return UserOrderedView{}, false, err
	}
	dn := n.target.node
	if (dn.kind != kindList && dn.kind != kindLeafList) || dn.schema.OrderedBy() != cambium.OrderedByUser {
		return UserOrderedView{}, false, nil
	}
	return UserOrderedView{entry: n}, true, nil
}

func expandTargets(parent *nodeTarget, nodes []*node) []*nodeTarget {
	var out []*nodeTarget
	for _, dn := range nodes {
		switch dn.kind {
		case kindList:
			for i := range dn.entries {
				out = append(out, &nodeTarget{parent: parent, node: dn, elemIdx: i})
			}
		case kindLeafList:
			for i := range dn.values {
				out = append(out, &nodeTarget{parent: parent, node: dn, elemIdx: i})
			}
		default:
			out = append(out, &nodeTarget{parent: parent, node: dn})
		}
	}
	return out
}

// NodeSet is an ordered set of NodeRefs returned by Tree.Select in document order (I5).
type NodeSet struct {
	tree    *Tree
	gen     uint64
	targets []*nodeTarget
}

// Len returns the number of matched nodes.
func (s NodeSet) Len() int { return len(s.targets) }

// IsEmpty reports whether the selection is empty.
func (s NodeSet) IsEmpty() bool { return len(s.targets) == 0 }

// Get returns the node at index i.
func (s NodeSet) Get(i int) (NodeRef, bool) {
	if i < 0 || i >= len(s.targets) {
		return NodeRef{}, false
	}
	return NodeRef{tree: s.tree, gen: s.gen, target: s.targets[i]}, true
}

// Iter returns all matched nodes in document order.
func (s NodeSet) Iter() []NodeRef {
	out := make([]NodeRef, len(s.targets))
	for i, t := range s.targets {
		out[i] = NodeRef{tree: s.tree, gen: s.gen, target: t}
	}
	return out
}

// DataSiblings is an ordered sequence of sibling NodeRefs.
type DataSiblings struct {
	tree    *Tree
	gen     uint64
	targets []*nodeTarget
}

// Len returns the number of siblings.
func (s DataSiblings) Len() int { return len(s.targets) }

// IsEmpty reports whether there are no siblings.
func (s DataSiblings) IsEmpty() bool { return len(s.targets) == 0 }

// Get returns the sibling at index i.
func (s DataSiblings) Get(i int) (NodeRef, bool) {
	if i < 0 || i >= len(s.targets) {
		return NodeRef{}, false
	}
	return NodeRef{tree: s.tree, gen: s.gen, target: s.targets[i]}, true
}

// Iter returns all siblings in declaration order.
func (s DataSiblings) Iter() []NodeRef {
	out := make([]NodeRef, len(s.targets))
	for i, t := range s.targets {
		out[i] = NodeRef{tree: s.tree, gen: s.gen, target: t}
	}
	return out
}

// UserOrderedView is a read-only positional view of an ordered-by user list or
// leaf-list.
type UserOrderedView struct {
	entry NodeRef
}

func (v UserOrderedView) count() (int, error) {
	if err := v.entry.assertValid("user ordered view"); err != nil {
		return 0, err
	}
	dn := v.entry.target.node
	if dn.kind == kindList {
		return len(dn.entries), nil
	}
	return len(dn.values), nil
}

// Len returns the number of entries or elements in the user-ordered collection.
func (v UserOrderedView) Len() (int, error) {
	return v.count()
}

// IsEmpty reports whether the collection has no entries.
func (v UserOrderedView) IsEmpty() (bool, error) {
	n, err := v.count()
	return n == 0, err
}

// Get returns the entry or element at index i in insertion order.
func (v UserOrderedView) Get(i int) (NodeRef, bool, error) {
	n, err := v.count()
	if err != nil || i < 0 || i >= n {
		return NodeRef{}, false, err
	}
	return NodeRef{
		tree:   v.entry.tree,
		gen:    v.entry.gen,
		target: &nodeTarget{parent: v.entry.target.parent, node: v.entry.target.node, elemIdx: i},
	}, true, nil
}

// Iter returns all entries or elements in insertion order.
func (v UserOrderedView) Iter() ([]NodeRef, error) {
	n, err := v.count()
	if err != nil {
		return nil, err
	}
	out := make([]NodeRef, n)
	for i := range n {
		out[i] = NodeRef{
			tree:   v.entry.tree,
			gen:    v.entry.gen,
			target: &nodeTarget{parent: v.entry.target.parent, node: v.entry.target.node, elemIdx: i},
		}
	}
	return out, nil
}

// FindByKey returns the positional index of the list entry whose key leaves
// match all supplied {name, value} pairs. Duplicate query key names and
// non-key leaf names match no entry.
func (v UserOrderedView) FindByKey(keys [][2]string) (index int, ok bool, err error) {
	if err := v.entry.assertValid("find by key"); err != nil {
		return 0, false, err
	}
	seen := make(map[string]struct{}, len(keys))
	for _, kv := range keys {
		if _, dup := seen[kv[0]]; dup {
			return 0, false, nil
		}
		seen[kv[0]] = struct{}{}
	}
	dn := v.entry.target.node
	if dn.kind != kindList {
		return 0, false, nil
	}
	for idx, entry := range dn.entries {
		if entryMatchesKeyStrings(entry, keys) {
			return idx, true, nil
		}
	}
	return 0, false, nil
}

func entryMatchesKeyStrings(entry []*node, keys [][2]string) bool {
	for _, kv := range keys {
		found := false
		for _, c := range entry {
			if c.kind != kindLeaf || c.name != kv[0] {
				continue
			}
			found = c.schema.IsListKey() && c.value.val.CanonicalString() == kv[1]
			break
		}
		if !found {
			return false
		}
	}
	return true
}

// RootRefs returns top-level data node instances as generation-checked NodeRefs
// in declaration/module order.
func (t *Tree) RootRefs() (DataSiblings, error) {
	if t == nil || t.schema == nil {
		return DataSiblings{}, newError(cambium.RuleCodeDataPath, "root nodes", errNilTree)
	}
	return DataSiblings{tree: t, gen: t.gen, targets: expandTargets(nil, t.roots)}, nil
}

// Get returns the NodeRef at the given absolute module-qualified data path.
// Invalid or missing paths return RuleCodeDataPath (CAMBIUM_E0006).
func (t *Tree) Get(path string) (NodeRef, error) {
	if t == nil || t.schema == nil {
		return NodeRef{}, newError(cambium.RuleCodeDataPath, "get", errNilTree)
	}
	steps, _, err := parseDataPath(t.schema, t.opType, path, dataPathParseOpts{allowPositional: true})
	if err != nil {
		return NodeRef{}, newError(cambium.RuleCodeDataPath, "get", err)
	}
	target, ok := locateTarget(t, steps)
	if !ok {
		return NodeRef{}, newError(cambium.RuleCodeDataPath, "get", fmt.Errorf("path not found: %s", path))
	}
	return NodeRef{tree: t, gen: t.gen, target: target}, nil
}

// TryGet returns the NodeRef at path, or (zero, false) if invalid or missing.
func (t *Tree) TryGet(path string) (NodeRef, bool) {
	ref, err := t.Get(path)
	if err != nil {
		return NodeRef{}, false
	}
	return ref, true
}

// Exists reports whether a node exists at path.
func (t *Tree) Exists(path string) bool {
	_, ok := t.TryGet(path)
	return ok
}
