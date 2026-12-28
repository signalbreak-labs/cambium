// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"fmt"
	"slices"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

// UserOrderedList is a positional-only handle to an ordered-by user list.
// It deliberately exposes no order-agnostic setter (invariant I1). External
// mutations to the owning tree invalidate the handle with RuleCodeStale
// (CAMBIUM_E0007); operations through this handle keep it fresh.
type UserOrderedList struct {
	owner        *Tree
	parent       *nodeTarget
	parentSchema cambium.SchemaNodeRef
	node         *node
	schema       cambium.SchemaNodeRef
	gen          uint64
}

// UserOrderedListAt returns a positional handle to the ordered-by user list
// addressed by path (either a list entry path or a bare list path). System-
// ordered lists and non-list targets return RuleCodeOrderedList (CAMBIUM_E0005).
func (t *Tree) UserOrderedListAt(path string) (*UserOrderedList, error) {
	if t == nil || t.schema == nil {
		return nil, newError(cambium.RuleCodeOrderedList, "user ordered list", errNilTree)
	}
	steps, _, err := parseDataPath(t.schema, t.opType, path, dataPathParseOpts{allowBareList: true, allowPositional: true})
	if err != nil {
		return nil, newError(cambium.RuleCodeOrderedList, "user ordered list", err)
	}
	parent, dn, ok := locateNodeWrapper(t, steps)
	if !ok {
		return nil, newError(cambium.RuleCodeOrderedList, "user ordered list", fmt.Errorf("path not found: %s", path))
	}
	if dn.kind != kindList || dn.schema.OrderedBy() != cambium.OrderedByUser {
		return nil, newError(cambium.RuleCodeOrderedList, "user ordered list", fmt.Errorf("node %q is not an ordered-by user list", dn.name))
	}
	var parentSchema cambium.SchemaNodeRef
	if parent != nil {
		parentSchema = parent.node.schema
	}
	return &UserOrderedList{
		owner:        t,
		parent:       parent,
		parentSchema: parentSchema,
		node:         dn,
		schema:       dn.schema,
		gen:          t.gen,
	}, nil
}

func (l *UserOrderedList) fresh(op string) error {
	if l == nil || l.owner == nil || l.owner.gen != l.gen {
		return newError(cambium.RuleCodeStale, op, fmt.Errorf("stale user-ordered list handle"))
	}
	return nil
}

// Len returns the number of entries in the list.
func (l *UserOrderedList) Len() (int, error) {
	if err := l.fresh("user ordered list"); err != nil {
		return 0, err
	}
	return len(l.node.entries), nil
}

// IsEmpty reports whether the list currently has no entries.
func (l *UserOrderedList) IsEmpty() (bool, error) {
	n, err := l.Len()
	return n == 0, err
}

// Get returns the entry NodeRef at index i in insertion order.
func (l *UserOrderedList) Get(i int) (ref NodeRef, ok bool, err error) {
	if err := l.fresh("user ordered list"); err != nil {
		return NodeRef{}, false, err
	}
	if i < 0 || i >= len(l.node.entries) {
		return NodeRef{}, false, nil
	}
	return NodeRef{
		tree:   l.owner,
		gen:    l.owner.gen,
		target: &nodeTarget{parent: l.parent, node: l.node, elemIdx: i},
	}, true, nil
}

// Iter returns all entries in insertion order.
func (l *UserOrderedList) Iter() ([]NodeRef, error) {
	if err := l.fresh("user ordered list"); err != nil {
		return nil, err
	}
	out := make([]NodeRef, len(l.node.entries))
	for i := range l.node.entries {
		out[i] = NodeRef{
			tree:   l.owner,
			gen:    l.owner.gen,
			target: &nodeTarget{parent: l.parent, node: l.node, elemIdx: i},
		}
	}
	return out, nil
}

// FindByKey returns the positional index of the entry whose key leaves match
// all supplied {name, value} pairs.
func (l *UserOrderedList) FindByKey(keys [][2]string) (index int, ok bool, err error) {
	if err := l.fresh("find by key"); err != nil {
		return 0, false, err
	}
	seen := make(map[string]struct{}, len(keys))
	for _, kv := range keys {
		if _, dup := seen[kv[0]]; dup {
			return 0, false, nil
		}
		seen[kv[0]] = struct{}{}
	}
	for idx, entry := range l.node.entries {
		if entryMatchesKeyStrings(entry, keys) {
			return idx, true, nil
		}
	}
	return 0, false, nil
}

// InsertFirst inserts entry as the first entry, consuming entry on success.
func (l *UserOrderedList) InsertFirst(entry *Tree) error {
	return l.insertEntryAt(0, entry, "insert first")
}

// InsertLast inserts entry as the last entry, consuming entry on success.
func (l *UserOrderedList) InsertLast(entry *Tree) error {
	if err := l.fresh("insert last"); err != nil {
		return err
	}
	return l.insertEntryAt(len(l.node.entries), entry, "insert last")
}

// InsertBefore inserts entry before index, consuming entry on success.
func (l *UserOrderedList) InsertBefore(index int, entry *Tree) error {
	if err := l.fresh("insert before"); err != nil {
		return err
	}
	if index < 0 || index >= len(l.node.entries) {
		return newError(cambium.RuleCodeOrderedList, "insert before", fmt.Errorf("index %d out of range [0,%d)", index, len(l.node.entries)))
	}
	return l.insertEntryAt(index, entry, "insert before")
}

// InsertAfter inserts entry after index, consuming entry on success.
func (l *UserOrderedList) InsertAfter(index int, entry *Tree) error {
	if err := l.fresh("insert after"); err != nil {
		return err
	}
	if index < 0 || index >= len(l.node.entries) {
		return newError(cambium.RuleCodeOrderedList, "insert after", fmt.Errorf("index %d out of range [0,%d)", index, len(l.node.entries)))
	}
	return l.insertEntryAt(index+1, entry, "insert after")
}

// MoveBefore moves the entry at index what before the entry at index point.
func (l *UserOrderedList) MoveBefore(what, point int) error {
	return l.moveEntry(what, point, false, "move before")
}

// MoveAfter moves the entry at index what after the entry at index point.
func (l *UserOrderedList) MoveAfter(what, point int) error {
	return l.moveEntry(what, point, true, "move after")
}

// Remove deletes the entry at index. If the list becomes empty, its wrapper
// node is detached from serialization until a subsequent Insert re-attaches it.
func (l *UserOrderedList) Remove(index int) error {
	if err := l.fresh("remove"); err != nil {
		return err
	}
	if index < 0 || index >= len(l.node.entries) {
		return newError(cambium.RuleCodeOrderedList, "remove", fmt.Errorf("index %d out of range [0,%d)", index, len(l.node.entries)))
	}
	l.node.entries = slices.Delete(l.node.entries, index, index+1)
	if len(l.node.entryAnnots) > index {
		l.node.entryAnnots = slices.Delete(l.node.entryAnnots, index, index+1)
	}
	if len(l.node.entries) == 0 {
		parentSlice := l.owner.parentSlicePtr(l.parent)
		if idx := slices.Index(*parentSlice, l.node); idx >= 0 {
			*parentSlice = slices.Delete(*parentSlice, idx, idx+1)
		}
	}
	l.owner.bumpGen()
	l.gen = l.owner.gen
	return nil
}

func (l *UserOrderedList) insertEntryAt(pos int, entry *Tree, op string) error {
	if err := l.fresh(op); err != nil {
		return err
	}
	if entry == nil || entry.schema == nil || len(entry.roots) != 1 ||
		entry.roots[0].kind != kindList || len(entry.roots[0].entries) != 1 ||
		entry.roots[0].schema != l.schema {
		return newError(cambium.RuleCodeOrderedList, op, fmt.Errorf("entry must be a single detached entry of list %s:%s", l.schema.Module().Name(), l.schema.Name()))
	}
	src := entry.roots[0]
	srcEntry := src.entries[0]
	keys := childRefs(l.schema.ListKeys())
	if len(keys) > 0 {
		for _, existing := range l.node.entries {
			if sameEntryKeys(keys, existing, srcEntry) {
				return newError(cambium.RuleCodeOrderedList, op, fmt.Errorf("duplicate list entry key"))
			}
		}
	}
	srcAnn := cloneAnnotations(annotsAt(src.entryAnnots, 0))
	l.ensureAttached()
	if len(l.node.entryAnnots) > 0 || len(srcAnn) > 0 {
		for len(l.node.entryAnnots) < len(l.node.entries) {
			l.node.entryAnnots = append(l.node.entryAnnots, nil)
		}
		l.node.entryAnnots = slices.Insert(l.node.entryAnnots, pos, srcAnn)
	}
	l.node.entries = slices.Insert(l.node.entries, pos, srcEntry)
	if entry.schema.unsettled {
		l.owner.schema.unsettled = true
	}
	entry.roots = nil
	entry.bumpGen()
	l.owner.bumpGen()
	l.gen = l.owner.gen
	return nil
}

func (l *UserOrderedList) moveEntry(what, point int, after bool, op string) error {
	if err := l.fresh(op); err != nil {
		return err
	}
	n := len(l.node.entries)
	if what < 0 || what >= n || point < 0 || point >= n {
		return newError(cambium.RuleCodeOrderedList, op, fmt.Errorf("index out of range: what=%d point=%d len=%d", what, point, n))
	}
	if what == point {
		return nil
	}
	moved := l.node.entries[what]
	var movedAnn []annotation
	hasAnn := len(l.node.entryAnnots) > 0
	if hasAnn {
		for len(l.node.entryAnnots) < n {
			l.node.entryAnnots = append(l.node.entryAnnots, nil)
		}
		movedAnn = l.node.entryAnnots[what]
		l.node.entryAnnots = slices.Delete(l.node.entryAnnots, what, what+1)
	}
	l.node.entries = slices.Delete(l.node.entries, what, what+1)
	dst := moveDestIndex(what, point, after)
	l.node.entries = slices.Insert(l.node.entries, dst, moved)
	if hasAnn {
		l.node.entryAnnots = slices.Insert(l.node.entryAnnots, dst, movedAnn)
	}
	l.owner.bumpGen()
	l.gen = l.owner.gen
	return nil
}

func (l *UserOrderedList) ensureAttached() {
	parentSlice := l.owner.parentSlicePtr(l.parent)
	if slices.Index(*parentSlice, l.node) >= 0 {
		return
	}
	schemaLevel := l.owner.schema.dataLevel(l.parentSchema, l.owner.opType).nodes
	*parentSlice = insertNodeInLevel(*parentSlice, l.node, schemaLevel)
}

func moveDestIndex(what, point int, after bool) int {
	dst := point
	if after {
		dst = point + 1
	}
	if what < point {
		dst--
	}
	return dst
}

// UserOrderedLeafList is a positional-only handle to an ordered-by user
// leaf-list. It deliberately exposes no order-agnostic setter (invariant I1).
type UserOrderedLeafList struct {
	owner        *Tree
	parent       *nodeTarget
	parentSchema cambium.SchemaNodeRef
	node         *node
	schema       cambium.SchemaNodeRef
	gen          uint64
}

// UserOrderedLeafListAt returns a positional handle to the ordered-by user
// leaf-list addressed by path (either an element path or a bare leaf-list
// path). System-ordered leaf-lists return RuleCodeOrderedList (CAMBIUM_E0005).
func (t *Tree) UserOrderedLeafListAt(path string) (*UserOrderedLeafList, error) {
	if t == nil || t.schema == nil {
		return nil, newError(cambium.RuleCodeOrderedList, "user ordered leaf list", errNilTree)
	}
	steps, _, err := parseDataPath(t.schema, t.opType, path, dataPathParseOpts{allowBareLeafList: true, allowPositional: true})
	if err != nil {
		return nil, newError(cambium.RuleCodeOrderedList, "user ordered leaf list", err)
	}
	parent, dn, ok := locateNodeWrapper(t, steps)
	if !ok {
		return nil, newError(cambium.RuleCodeOrderedList, "user ordered leaf list", fmt.Errorf("path not found: %s", path))
	}
	if dn.kind != kindLeafList || dn.schema.OrderedBy() != cambium.OrderedByUser {
		return nil, newError(cambium.RuleCodeOrderedList, "user ordered leaf list", fmt.Errorf("node %q is not an ordered-by user leaf-list", dn.name))
	}
	var parentSchema cambium.SchemaNodeRef
	if parent != nil {
		parentSchema = parent.node.schema
	}
	return &UserOrderedLeafList{
		owner:        t,
		parent:       parent,
		parentSchema: parentSchema,
		node:         dn,
		schema:       dn.schema,
		gen:          t.gen,
	}, nil
}

func (l *UserOrderedLeafList) fresh(op string) error {
	if l == nil || l.owner == nil || l.owner.gen != l.gen {
		return newError(cambium.RuleCodeStale, op, fmt.Errorf("stale user-ordered leaf-list handle"))
	}
	return nil
}

// Len returns the number of elements in the leaf-list.
func (l *UserOrderedLeafList) Len() (int, error) {
	if err := l.fresh("user ordered leaf list"); err != nil {
		return 0, err
	}
	return len(l.node.values), nil
}

// IsEmpty reports whether the leaf-list currently has no elements.
func (l *UserOrderedLeafList) IsEmpty() (bool, error) {
	n, err := l.Len()
	return n == 0, err
}

// Get returns the element NodeRef at index i in insertion order.
func (l *UserOrderedLeafList) Get(i int) (ref NodeRef, ok bool, err error) {
	if err := l.fresh("user ordered leaf list"); err != nil {
		return NodeRef{}, false, err
	}
	if i < 0 || i >= len(l.node.values) {
		return NodeRef{}, false, nil
	}
	return NodeRef{
		tree:   l.owner,
		gen:    l.owner.gen,
		target: &nodeTarget{parent: l.parent, node: l.node, elemIdx: i},
	}, true, nil
}

// Iter returns all elements in insertion order.
func (l *UserOrderedLeafList) Iter() ([]NodeRef, error) {
	if err := l.fresh("user ordered leaf list"); err != nil {
		return nil, err
	}
	out := make([]NodeRef, len(l.node.values))
	for i := range l.node.values {
		out[i] = NodeRef{
			tree:   l.owner,
			gen:    l.owner.gen,
			target: &nodeTarget{parent: l.parent, node: l.node, elemIdx: i},
		}
	}
	return out, nil
}

// InsertFirst inserts value as the first element of the leaf-list.
func (l *UserOrderedLeafList) InsertFirst(value string) error {
	return l.insertValueAt(0, value, "insert first")
}

// InsertLast inserts value as the last element of the leaf-list.
func (l *UserOrderedLeafList) InsertLast(value string) error {
	if err := l.fresh("insert last"); err != nil {
		return err
	}
	return l.insertValueAt(len(l.node.values), value, "insert last")
}

// InsertBefore inserts value before index.
func (l *UserOrderedLeafList) InsertBefore(index int, value string) error {
	if err := l.fresh("insert before"); err != nil {
		return err
	}
	if index < 0 || index >= len(l.node.values) {
		return newError(cambium.RuleCodeOrderedList, "insert before", fmt.Errorf("index %d out of range [0,%d)", index, len(l.node.values)))
	}
	return l.insertValueAt(index, value, "insert before")
}

// InsertAfter inserts value after index.
func (l *UserOrderedLeafList) InsertAfter(index int, value string) error {
	if err := l.fresh("insert after"); err != nil {
		return err
	}
	if index < 0 || index >= len(l.node.values) {
		return newError(cambium.RuleCodeOrderedList, "insert after", fmt.Errorf("index %d out of range [0,%d)", index, len(l.node.values)))
	}
	return l.insertValueAt(index+1, value, "insert after")
}

// MoveBefore moves the element at index what before the element at index point.
func (l *UserOrderedLeafList) MoveBefore(what, point int) error {
	return l.moveValue(what, point, false, "move before")
}

// MoveAfter moves the element at index what after the element at index point.
func (l *UserOrderedLeafList) MoveAfter(what, point int) error {
	return l.moveValue(what, point, true, "move after")
}

// Remove deletes the element at index.
func (l *UserOrderedLeafList) Remove(index int) error {
	if err := l.fresh("remove"); err != nil {
		return err
	}
	if index < 0 || index >= len(l.node.values) {
		return newError(cambium.RuleCodeOrderedList, "remove", fmt.Errorf("index %d out of range [0,%d)", index, len(l.node.values)))
	}
	l.node.values = slices.Delete(l.node.values, index, index+1)
	if len(l.node.valueAnnots) > index {
		l.node.valueAnnots = slices.Delete(l.node.valueAnnots, index, index+1)
	}
	if len(l.node.values) == 0 {
		parentSlice := l.owner.parentSlicePtr(l.parent)
		if idx := slices.Index(*parentSlice, l.node); idx >= 0 {
			*parentSlice = slices.Delete(*parentSlice, idx, idx+1)
		}
	}
	l.owner.bumpGen()
	l.gen = l.owner.gen
	return nil
}

func (l *UserOrderedLeafList) insertValueAt(pos int, value, op string) error {
	if err := l.fresh(op); err != nil {
		return err
	}
	parsed, err := l.owner.schema.parseValidatedText(l.schema, value)
	if err != nil {
		return newError(cambium.RuleCodeOrderedList, op, err)
	}
	if l.schema.RepresentsConfigurationData() && findLeafListValueIndex(l.node, parsed) >= 0 {
		return newError(cambium.RuleCodeOrderedList, op, fmt.Errorf("duplicate leaf-list value %q", value))
	}
	parentSlice := l.owner.parentSlicePtr(l.parent)
	if slices.Index(*parentSlice, l.node) < 0 {
		schemaLevel := l.owner.schema.dataLevel(l.parentSchema, l.owner.opType).nodes
		*parentSlice = insertNodeInLevel(*parentSlice, l.node, schemaLevel)
	}
	if len(l.node.valueAnnots) > 0 {
		for len(l.node.valueAnnots) < len(l.node.values) {
			l.node.valueAnnots = append(l.node.valueAnnots, nil)
		}
		l.node.valueAnnots = slices.Insert(l.node.valueAnnots, pos, nil)
	}
	l.node.values = slices.Insert(l.node.values, pos, parsed)
	l.node.added = false
	if parsed.details().readings != nil || parsed.details().written != nil {
		l.owner.schema.unsettled = true
	}
	l.owner.bumpGen()
	l.gen = l.owner.gen
	return nil
}

func (l *UserOrderedLeafList) moveValue(what, point int, after bool, op string) error {
	if err := l.fresh(op); err != nil {
		return err
	}
	n := len(l.node.values)
	if what < 0 || what >= n || point < 0 || point >= n {
		return newError(cambium.RuleCodeOrderedList, op, fmt.Errorf("index out of range: what=%d point=%d len=%d", what, point, n))
	}
	if what == point {
		return nil
	}
	moved := l.node.values[what]
	var movedAnn []annotation
	hasAnn := len(l.node.valueAnnots) > 0
	if hasAnn {
		for len(l.node.valueAnnots) < n {
			l.node.valueAnnots = append(l.node.valueAnnots, nil)
		}
		movedAnn = l.node.valueAnnots[what]
		l.node.valueAnnots = slices.Delete(l.node.valueAnnots, what, what+1)
	}
	l.node.values = slices.Delete(l.node.values, what, what+1)
	dst := moveDestIndex(what, point, after)
	l.node.values = slices.Insert(l.node.values, dst, moved)
	if hasAnn {
		l.node.valueAnnots = slices.Insert(l.node.valueAnnots, dst, movedAnn)
	}
	l.owner.bumpGen()
	l.gen = l.owner.gen
	return nil
}
