// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"fmt"
	"slices"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

// NewPathOpts controls the behavior of Tree.NewPath.
type NewPathOpts struct {
	// Update replaces an existing explicit leaf, list entry, or leaf-list value
	// instead of returning RuleCodeDataPath.
	Update bool
}

// NodeAddr is an opaque path handle returned by Tree.NewPath.
type NodeAddr struct {
	path string
}

// Path returns the canonical absolute RFC 7951 path of the created or updated node.
func (a NodeAddr) Path() string { return a.path }

// NewPath creates (or, with opts.Update or over an implicit default, updates)
// the node addressed by path in schema declaration order (I2) with list keys
// first (I3). Invalid paths, type errors, and conflicts return RuleCodeDataPath
// (CAMBIUM_E0006) without mutating the tree or invalidating existing handles.
func (t *Tree) NewPath(path string, value *string, opts NewPathOpts) (NodeAddr, error) {
	if t == nil || t.schema == nil {
		return NodeAddr{}, newError(cambium.RuleCodeDataPath, "new path", errNilTree)
	}
	steps, _, err := parseDataPath(t.schema, t.opType, path, dataPathParseOpts{allowBareLeafList: true})
	if err != nil {
		return NodeAddr{}, newError(cambium.RuleCodeDataPath, "new path", err)
	}

	last := steps[len(steps)-1]
	leafVal, anyVal, err := parseNewPathValue(t.schema, last, value)
	if err != nil {
		return NodeAddr{}, newError(cambium.RuleCodeDataPath, "new path", err)
	}
	if err := checkNewPathConflict(t, steps, leafVal, opts); err != nil {
		return NodeAddr{}, newError(cambium.RuleCodeDataPath, "new path", err)
	}

	if leafVal.details().readings != nil || leafVal.details().written != nil {
		t.schema.unsettled = true
	}
	var parent *nodeTarget
	var target *nodeTarget
	levelPtr := &t.roots
	var parentSchema cambium.SchemaNodeRef
	for i, step := range steps {
		isLast := i == len(steps)-1
		schemaLevel := t.schema.dataLevel(parentSchema, t.opType).nodes
		dn := findDataNode(*levelPtr, step.schema)
		if dn == nil {
			*levelPtr = removeCompetingChoiceNodes(*levelPtr, step.schema)
			dn = newNodeForSchema(step.schema)
			*levelPtr = insertNodeInLevel(*levelPtr, dn, schemaLevel)
		}
		if dn.kind == kindContainer {
			dn.added = false
		}
		switch dn.kind {
		case kindList:
			idx, ok := findListEntryIndex(dn, step)
			if !ok {
				entry := buildNewListEntry(t.schema, step.schema, step.keys, t.opType)
				dn.entries = append(dn.entries, entry)
				if len(dn.entryAnnots) > 0 {
					for len(dn.entryAnnots) < len(dn.entries) {
						dn.entryAnnots = append(dn.entryAnnots, nil)
					}
				}
				sortSystemOrdered(step.schema, dn)
				idx, _ = findListEntryIndex(dn, step)
			}
			cur := &nodeTarget{parent: parent, node: dn, elemIdx: idx}
			target = cur
			if !isLast {
				parent = cur
				parentSchema = step.schema
				levelPtr = &dn.entries[idx]
			}
		case kindLeafList:
			idx := findLeafListValueIndex(dn, leafVal)
			if idx < 0 || (!step.schema.RepresentsConfigurationData() && !step.hasLeafListPred) {
				dn.values = append(dn.values, leafVal)
				if len(dn.valueAnnots) > 0 {
					for len(dn.valueAnnots) < len(dn.values) {
						dn.valueAnnots = append(dn.valueAnnots, nil)
					}
				}
				dn.added = false
				sortSystemOrdered(step.schema, dn)
				idx = findLastLeafListValueIndex(dn, leafVal)
			} else if dn.added {
				dn.added = false
			}
			target = &nodeTarget{parent: parent, node: dn, elemIdx: idx}
		case kindLeaf:
			dn.value = leafVal
			dn.added = false
			target = &nodeTarget{parent: parent, node: dn}
		case kindAnyData, kindAnyXML:
			dn.any = anyVal
			dn.added = false
			target = &nodeTarget{parent: parent, node: dn}
		default:
			cur := &nodeTarget{parent: parent, node: dn}
			target = cur
			if !isLast {
				parent = cur
				parentSchema = step.schema
				levelPtr = &dn.children
			}
		}
	}
	t.bumpGen()
	return NodeAddr{path: formatTargetPath(target)}, nil
}

// SetValue updates the value of an existing leaf or leaf-list element at path.
// It returns (false, nil) without invalidating handles if the existing explicit
// value already equals value. Invalid paths, list keys, non-term nodes, and
// invalid values return RuleCodeDataPath without mutating the tree.
func (t *Tree) SetValue(path, value string) (bool, error) {
	if t == nil || t.schema == nil {
		return false, newError(cambium.RuleCodeDataPath, "set value", errNilTree)
	}
	steps, _, err := parseDataPath(t.schema, t.opType, path, dataPathParseOpts{allowPositional: true})
	if err != nil {
		return false, newError(cambium.RuleCodeDataPath, "set value", err)
	}
	target, ok := locateTarget(t, steps)
	if !ok {
		return false, newError(cambium.RuleCodeDataPath, "set value", fmt.Errorf("path not found: %s", path))
	}
	dn := target.node
	if dn.kind != kindLeaf && dn.kind != kindLeafList {
		return false, newError(cambium.RuleCodeDataPath, "set value", fmt.Errorf("node %q is not a leaf or leaf-list", dn.name))
	}
	if dn.schema.IsListKey() {
		return false, newError(cambium.RuleCodeDataPath, "set value", fmt.Errorf("cannot modify list key %q", dn.name))
	}
	newVal, err := t.schema.parseValidatedText(dn.schema, value)
	if err != nil {
		return false, newError(cambium.RuleCodeDataPath, "set value", err)
	}
	if dn.kind == kindLeaf {
		if !dn.added && sameParsedValue(dn.value, newVal) {
			return false, nil
		}
		dn.value = newVal
		dn.added = false
	} else {
		cur := dn.values[target.elemIdx]
		if !dn.added && sameParsedValue(cur, newVal) {
			return false, nil
		}
		if dn.schema.RepresentsConfigurationData() {
			for i, existing := range dn.values {
				if i != target.elemIdx && sameParsedValue(existing, newVal) {
					return false, newError(cambium.RuleCodeDataPath, "set value", fmt.Errorf("duplicate leaf-list value %q", value))
				}
			}
		}
		dn.values[target.elemIdx] = newVal
		dn.added = false
		sortSystemOrdered(dn.schema, dn)
	}
	if newVal.details().readings != nil || newVal.details().written != nil {
		t.schema.unsettled = true
	}
	t.bumpGen()
	return true, nil
}

// RemovePath deletes the subtree, list entry, or leaf-list element at path.
// Attempting to remove a list key returns RuleCodeDataPath without mutating
// the tree or invalidating existing handles.
func (t *Tree) RemovePath(path string) error {
	if t == nil || t.schema == nil {
		return newError(cambium.RuleCodeDataPath, "remove path", errNilTree)
	}
	steps, _, err := parseDataPath(t.schema, t.opType, path, dataPathParseOpts{allowPositional: true})
	if err != nil {
		return newError(cambium.RuleCodeDataPath, "remove path", err)
	}
	if _, err := t.detachTarget(steps, path, "remove path"); err != nil {
		return err
	}
	return nil
}

// UnlinkPath detaches the subtree, list entry, or leaf-list element at path and
// returns it as an independent Tree. Attempting to unlink a list key returns
// RuleCodeDataPath without mutating the tree or invalidating existing handles.
func (t *Tree) UnlinkPath(path string) (*Tree, error) {
	if t == nil || t.schema == nil {
		return nil, newError(cambium.RuleCodeDataPath, "unlink path", errNilTree)
	}
	steps, _, err := parseDataPath(t.schema, t.opType, path, dataPathParseOpts{allowPositional: true})
	if err != nil {
		return nil, newError(cambium.RuleCodeDataPath, "unlink path", err)
	}
	detached, err := t.detachTarget(steps, path, "unlink path")
	if err != nil {
		return nil, err
	}
	return &Tree{
		schema: cloneSchemaSet(t.schema),
		roots:  []*node{detached},
		opType: t.opType,
		gen:    1,
	}, nil
}

func (t *Tree) detachTarget(steps []dataPathStep, path, op string) (*node, error) {
	target, ok := locateTarget(t, steps)
	if !ok {
		return nil, newError(cambium.RuleCodeDataPath, op, fmt.Errorf("path not found: %s", path))
	}
	dn := target.node
	if dn.schema.IsListKey() {
		return nil, newError(cambium.RuleCodeDataPath, op, fmt.Errorf("cannot remove list key %q", dn.name))
	}
	parentSlice := t.parentSlicePtr(target.parent)
	idx := slices.Index(*parentSlice, dn)
	var detached *node
	switch dn.kind {
	case kindList:
		detached = newNodeForSchema(dn.schema)
		detached.entries = [][]*node{dn.entries[target.elemIdx]}
		if ann := annotsAt(dn.entryAnnots, target.elemIdx); len(ann) > 0 {
			detached.entryAnnots = [][]annotation{cloneAnnotations(ann)}
		}
		dn.entries = slices.Delete(dn.entries, target.elemIdx, target.elemIdx+1)
		if len(dn.entryAnnots) > target.elemIdx {
			dn.entryAnnots = slices.Delete(dn.entryAnnots, target.elemIdx, target.elemIdx+1)
		}
		if len(dn.entries) == 0 && idx >= 0 {
			*parentSlice = slices.Delete(*parentSlice, idx, idx+1)
		}
	case kindLeafList:
		detached = newNodeForSchema(dn.schema)
		detached.values = []leafValue{dn.values[target.elemIdx]}
		if ann := annotsAt(dn.valueAnnots, target.elemIdx); len(ann) > 0 {
			detached.valueAnnots = [][]annotation{cloneAnnotations(ann)}
		}
		dn.values = slices.Delete(dn.values, target.elemIdx, target.elemIdx+1)
		if len(dn.valueAnnots) > target.elemIdx {
			dn.valueAnnots = slices.Delete(dn.valueAnnots, target.elemIdx, target.elemIdx+1)
		}
		if len(dn.values) == 0 && idx >= 0 {
			*parentSlice = slices.Delete(*parentSlice, idx, idx+1)
		}
	default:
		detached = dn
		if idx >= 0 {
			*parentSlice = slices.Delete(*parentSlice, idx, idx+1)
		}
	}
	t.bumpGen()
	return detached, nil
}

func (t *Tree) parentSlicePtr(parent *nodeTarget) *[]*node {
	if parent == nil {
		return &t.roots
	}
	if parent.node.kind == kindList {
		return &parent.node.entries[parent.elemIdx]
	}
	return &parent.node.children
}

func (s *schemaSet) dataLevel(parent cambium.SchemaNodeRef, op OpType) *schemaLevel {
	if op != OpTypeData {
		return s.opLevel(parent, op)
	}
	return s.level(parent)
}

func parseNewPathValue(s *schemaSet, step dataPathStep, value *string) (leafValue, *opaqueValue, error) {
	sn := step.schema
	switch {
	case sn.IsContainer() || sn.IsList():
		if value != nil {
			return leafValue{}, nil, fmt.Errorf("non-leaf node %q cannot take a value", sn.Name())
		}
		return leafValue{}, nil, nil
	case sn.IsLeaf():
		ti, ok := sn.LeafType()
		if ok && ti.Base() == cambium.BaseTypeEmpty {
			if value != nil && *value != "" {
				return leafValue{}, nil, fmt.Errorf("empty leaf %q cannot take non-empty value %q", sn.Name(), *value)
			}
			return leafValue{val: Value{kind: ValueEmpty}}, nil, nil
		}
		if value == nil {
			return leafValue{}, nil, fmt.Errorf("leaf %q requires a value", sn.Name())
		}
		v, err := s.parseValidatedText(sn, *value)
		return v, nil, err
	case sn.IsLeafList():
		if step.hasLeafListPred {
			if value != nil {
				v, err := s.parseValidatedText(sn, *value)
				if err != nil {
					return leafValue{}, nil, err
				}
				if !sameParsedValue(v, step.leafListPred) {
					return leafValue{}, nil, fmt.Errorf("leaf-list %q predicate value does not match supplied value", sn.Name())
				}
			}
			return step.leafListPred, nil, nil
		}
		if value == nil {
			return leafValue{}, nil, fmt.Errorf("leaf-list %q requires a value or predicate", sn.Name())
		}
		v, err := s.parseValidatedText(sn, *value)
		return v, nil, err
	case sn.IsAnyData() || sn.IsAnyXML():
		if value == nil {
			return leafValue{}, &opaqueValue{kind: opaqueEmpty}, nil
		}
		raw := []byte(*value)
		if op, err := parseOpaqueJSON(raw); err == nil {
			return leafValue{}, op, nil
		}
		return leafValue{}, &opaqueValue{kind: opaqueString, text: *value}, nil
	default:
		return leafValue{}, nil, fmt.Errorf("unsupported schema node kind for %q", sn.Name())
	}
}

func checkNewPathConflict(t *Tree, steps []dataPathStep, leafVal leafValue, opts NewPathOpts) error {
	target, ok := locateTarget(t, steps)
	if !ok {
		last := steps[len(steps)-1]
		if !last.schema.IsLeafList() {
			return nil
		}
		// Check duplicate config leaf-list value under an existing parent.
		var level []*node
		if len(steps) == 1 {
			level = t.roots
		} else {
			parent, pok := locateTarget(t, steps[:len(steps)-1])
			if !pok {
				return nil
			}
			level = *t.parentSlicePtr(parent)
		}
		dn := findDataNode(level, last.schema)
		if dn == nil || !last.schema.RepresentsConfigurationData() {
			return nil
		}
		if findLeafListValueIndex(dn, leafVal) >= 0 && !dn.added && !opts.Update {
			return fmt.Errorf("leaf-list %q value %q already exists", last.schema.Name(), leafVal.val.CanonicalString())
		}
		return nil
	}
	dn := target.node
	switch dn.kind {
	case kindLeaf:
		if !dn.added && !opts.Update {
			return fmt.Errorf("leaf %q already exists", dn.name)
		}
	case kindList:
		if !opts.Update {
			return fmt.Errorf("list entry %q already exists", dn.name)
		}
	case kindLeafList:
		if dn.schema.RepresentsConfigurationData() && !dn.added && !opts.Update {
			return fmt.Errorf("leaf-list %q value already exists", dn.name)
		}
	}
	return nil
}

func newNodeForSchema(sn cambium.SchemaNodeRef) *node {
	n := newNode(sn)
	switch {
	case sn.IsLeaf():
		n.kind = kindLeaf
	case sn.IsLeafList():
		n.kind = kindLeafList
	case sn.IsContainer():
		n.kind = kindContainer
	case sn.IsList():
		n.kind = kindList
	case sn.IsAnyData():
		n.kind = kindAnyData
	case sn.IsAnyXML():
		n.kind = kindAnyXML
	default:
		n.kind = opNodeKind(sn)
	}
	return n
}

func buildNewListEntry(s *schemaSet, listSN cambium.SchemaNodeRef, keys []dataPathKeyPred, op OpType) []*node {
	level := s.dataLevel(listSN, op).nodes
	var entry []*node
	for _, kp := range keys {
		kn := newNodeForSchema(kp.schema)
		kn.value = kp.value
		entry = insertNodeInLevel(entry, kn, level)
	}
	return entry
}

func insertNodeInLevel(level []*node, n *node, schemaLevel []cambium.SchemaNodeRef) []*node {
	targetIdx := schemaIndex(schemaLevel, n.schema)
	if targetIdx < 0 {
		return append(level, n)
	}
	for i, existing := range level {
		if idx := schemaIndex(schemaLevel, existing.schema); idx > targetIdx {
			return slices.Insert(level, i, n)
		}
	}
	return append(level, n)
}

func schemaIndex(level []cambium.SchemaNodeRef, sn cambium.SchemaNodeRef) int {
	want := schemaNodeKey(sn)
	for i, cand := range level {
		if schemaNodeKey(cand) == want {
			return i
		}
	}
	return -1
}

type choiceBranch struct {
	choice cambium.SchemaNodeRef
	branch cambium.SchemaNodeRef
}

func choiceBranches(sn cambium.SchemaNodeRef) []choiceBranch {
	var out []choiceBranch
	cur := sn
	for {
		parent, ok := cur.Parent()
		if !ok {
			return out
		}
		if parent.IsCase() {
			choice, cok := parent.Parent()
			if !cok || !choice.IsChoice() {
				return out
			}
			out = append(out, choiceBranch{choice: choice, branch: parent})
			cur = choice
			continue
		}
		if parent.IsChoice() {
			out = append(out, choiceBranch{choice: parent, branch: cur})
			cur = parent
			continue
		}
		return out
	}
}

func removeCompetingChoiceNodes(level []*node, target cambium.SchemaNodeRef) []*node {
	branches := choiceBranches(target)
	if len(branches) == 0 {
		return level
	}
	out := level[:0]
	for _, existing := range level {
		conflict := false
		for _, eb := range choiceBranches(existing.schema) {
			for _, tb := range branches {
				if eb.choice == tb.choice && eb.branch != tb.branch {
					conflict = true
					break
				}
			}
			if conflict {
				break
			}
		}
		if !conflict {
			out = append(out, existing)
		}
	}
	clear(level[len(out):])
	return out
}

func findLeafListValueIndex(dn *node, val leafValue) int {
	for i, existing := range dn.values {
		if sameParsedValue(existing, val) {
			return i
		}
	}
	return -1
}

func findLastLeafListValueIndex(dn *node, val leafValue) int {
	for i := len(dn.values) - 1; i >= 0; i-- {
		if sameParsedValue(dn.values[i], val) {
			return i
		}
	}
	return -1
}
