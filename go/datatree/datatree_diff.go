// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"slices"
	"strings"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

// DiffOpts controls Tree.Diff comparison behavior.
type DiffOpts struct {
	// Defaults includes implicit default nodes (added == true) in the diff.
	Defaults bool
}

// DiffOp classifies one diff edit operation.
type DiffOp int

const (
	// DiffOpCreate creates a node, entry, or leaf-list element.
	DiffOpCreate DiffOp = iota
	// DiffOpDelete deletes a node, entry, or leaf-list element.
	DiffOpDelete
	// DiffOpReplace replaces a value, annotation, or user-ordered position.
	DiffOpReplace
	// DiffOpNone represents no edit (excluded from DataDiff.Edits).
	DiffOpNone
)

// String returns the canonical operation name.
func (op DiffOp) String() string {
	switch op {
	case DiffOpCreate:
		return "create"
	case DiffOpDelete:
		return "delete"
	case DiffOpReplace:
		return "replace"
	default:
		return "none"
	}
}

// DiffEdit is one comparable materialized edit entry in a DataDiff.
type DiffEdit struct {
	op            DiffOp
	path          string
	value         string
	valueOK       bool
	isUserOrdered bool
}

// Op returns the operation to apply.
func (e DiffEdit) Op() DiffOp { return e.op }

// Path returns the canonical RFC 7951 data path of the edited node.
func (e DiffEdit) Path() string { return e.path }

// Value returns the canonical value for leaf/leaf-list edits, if any.
func (e DiffEdit) Value() (value string, ok bool) { return e.value, e.valueOK }

// IsUserOrdered reports whether the edit targets an ordered-by user list or leaf-list.
func (e DiffEdit) IsUserOrdered() bool { return e.isUserOrdered }

// DataDiff is an apply-safe, immutable diff between two compatible Trees.
type DataDiff struct {
	bound         []cambium.Module
	opType        OpType
	edits         []DiffEdit
	actions       []diffAction
	isUserOrdered bool
	unsettled     bool
}

// IsEmpty reports whether the diff contains no edits.
func (d *DataDiff) IsEmpty() bool { return d == nil || len(d.edits) == 0 }

// IsOrderedByUser reports whether any edit targets an ordered-by user collection.
func (d *DataDiff) IsOrderedByUser() bool { return d != nil && d.isUserOrdered }

// Edits returns a copy of the edits in apply-safe document order.
func (d *DataDiff) Edits() []DiffEdit {
	if d == nil {
		return nil
	}
	return slices.Clone(d.edits)
}

// Serialize encodes the diff deterministically in JSON_IETF or XML.
func (d *DataDiff) Serialize(format Format) ([]byte, error) {
	if d == nil || len(d.edits) == 0 {
		return []byte{}, nil
	}
	switch format {
	case FormatJSONIETF:
		type jsonEdit struct {
			Operation   string `json:"operation"`
			Path        string `json:"path"`
			Value       string `json:"value,omitempty"`
			UserOrdered bool   `json:"user-ordered,omitempty"`
		}
		type jsonDiff struct {
			Edits []jsonEdit `json:"edits"`
		}
		out := jsonDiff{Edits: make([]jsonEdit, len(d.edits))}
		for i, e := range d.edits {
			out.Edits[i] = jsonEdit{
				Operation:   e.op.String(),
				Path:        e.path,
				Value:       e.value,
				UserOrdered: e.isUserOrdered,
			}
		}
		b, err := json.Marshal(out)
		if err != nil {
			return nil, newError(cambium.RuleCodeSerialize, "serialize", err)
		}
		return b, nil
	case FormatXML:
		var buf bytes.Buffer
		buf.WriteString(`<diff xmlns="urn:ietf:params:xml:ns:yang:ietf-yang-patch">`)
		for _, e := range d.edits {
			buf.WriteString(`<edit operation="`)
			buf.WriteString(e.op.String())
			buf.WriteString(`" target="`)
			if err := xml.EscapeText(&buf, []byte(e.path)); err != nil {
				return nil, newError(cambium.RuleCodeSerialize, "serialize", err)
			}
			if e.isUserOrdered {
				buf.WriteString(`" user-ordered="true`)
			}
			if e.valueOK {
				buf.WriteString(`">`)
				if err := xml.EscapeText(&buf, []byte(e.value)); err != nil {
					return nil, newError(cambium.RuleCodeSerialize, "serialize", err)
				}
				buf.WriteString(`</edit>`)
				continue
			}
			buf.WriteString(`"/>`)
		}
		buf.WriteString(`</diff>`)
		return buf.Bytes(), nil
	default:
		return nil, newError(cambium.RuleCodeSerialize, "serialize", fmt.Errorf("unsupported diff format %d", format))
	}
}

type diffLocatorStep struct {
	schema cambium.SchemaNodeRef
	keys   []dataPathKeyPred
	pos    int // 1-based for keyless lists or positional state leaf-lists
	val    leafValue
	hasVal bool
}

type diffActionKind uint8

const (
	actCreateNode diffActionKind = iota
	actDeleteNode
	actReplaceLeaf
	actReplaceAny
	actReplaceAnnots
	actSetAdded
	actCreateListEntry
	actDeleteListEntry
	actMoveListEntry
	actCreateLeafListElem
	actDeleteLeafListElem
	actMoveLeafListElem
)

type diffAction struct {
	kind         diffActionKind
	parent       []diffLocatorStep
	parentSchema cambium.SchemaNodeRef
	schema       cambium.SchemaNodeRef
	node         *node
	entry        []*node
	annots       []annotation
	value        leafValue
	any          *opaqueValue
	added        bool
	keys         []dataPathKeyPred
	pos          int
	hasAnchor    bool
	anchorFirst  bool
	anchorKeys   []dataPathKeyPred
	anchorVal    leafValue
	anchorHasVal bool
	isConfig     bool
}

// Diff computes an apply-safe diff transforming t into other. Both trees must
// share the same bound schema modules and operation type; mismatches return
// RuleCodeDataPath (CAMBIUM_E0006). User-ordered list and leaf-list moves are
// emitted as atomic edits with IsUserOrdered() == true (invariant I6).
func (t *Tree) Diff(other *Tree, opts DiffOpts) (*DataDiff, error) {
	if t == nil || t.schema == nil || other == nil || other.schema == nil {
		return nil, newError(cambium.RuleCodeDataPath, "diff", errNilTree)
	}
	if !sameBoundModules(t.schema.bound, other.schema.bound) || t.opType != other.opType {
		return nil, newError(cambium.RuleCodeDataPath, "diff", fmt.Errorf("diff requires both trees to share the same schema context"))
	}
	dc := diffCollector{
		schema:    t.schema,
		opType:    t.opType,
		defaults:  opts.Defaults,
		unsettled: other.schema.unsettled,
	}
	dc.diffLevels(nil, cambium.SchemaNodeRef{}, t.roots, other.roots)
	return &DataDiff{
		bound:         slices.Clone(t.schema.bound),
		opType:        t.opType,
		edits:         dc.edits,
		actions:       dc.actions,
		isUserOrdered: dc.userOrdered,
		unsettled:     dc.unsettled,
	}, nil
}

// DiffApply transactionally applies diff to t in place. On error t is left
// unchanged and existing handles remain fresh. On success with a non-empty diff
// previously borrowed handles are invalidated with RuleCodeStale (CAMBIUM_E0007).
func (t *Tree) DiffApply(diff *DataDiff) error {
	if t == nil || t.schema == nil {
		return newError(cambium.RuleCodeDataPath, "diff apply", errNilTree)
	}
	if diff == nil || diff.IsEmpty() {
		return nil
	}
	if !sameBoundModules(t.schema.bound, diff.bound) || t.opType != diff.opType {
		return newError(cambium.RuleCodeDataPath, "diff apply", fmt.Errorf("diff requires the same schema context as target tree"))
	}
	candidate := cloneNodesKeepAdded(t.roots)
	for _, act := range diff.actions {
		if err := applyDiffAction(t.schema, t.opType, &candidate, act); err != nil {
			return newError(cambium.RuleCodeDataPath, "diff apply", err)
		}
	}
	t.roots = candidate
	if diff.unsettled {
		t.schema.unsettled = true
	}
	t.bumpGen()
	return nil
}

type diffCollector struct {
	schema      *schemaSet
	opType      OpType
	defaults    bool
	edits       []DiffEdit
	actions     []diffAction
	userOrdered bool
	unsettled   bool
}

func (dc *diffCollector) addEdit(op DiffOp, path string, value string, valueOK, userOrdered bool, act diffAction) {
	if userOrdered {
		dc.userOrdered = true
	}
	dc.edits = append(dc.edits, DiffEdit{
		op:            op,
		path:          path,
		value:         value,
		valueOK:       valueOK,
		isUserOrdered: userOrdered,
	})
	dc.actions = append(dc.actions, act)
}

func (dc *diffCollector) diffLevels(parent []diffLocatorStep, parentSchema cambium.SchemaNodeRef, left, right []*node) {
	level := dc.schema.dataLevel(parentSchema, dc.opType).nodes
	for _, sn := range level {
		ln := findDataNode(left, sn)
		rn := findDataNode(right, sn)
		if !dc.defaults {
			if ln != nil && ln.added && rn == nil {
				ln = nil
			}
			if rn != nil && rn.added && ln == nil {
				rn = nil
			}
		}
		if ln == nil && rn == nil {
			continue
		}
		dc.diffNodePair(parent, parentSchema, sn, ln, rn)
	}
}

func (dc *diffCollector) diffNodePair(parent []diffLocatorStep, parentSchema, sn cambium.SchemaNodeRef, ln, rn *node) {
	switch {
	case sn.IsList():
		dc.diffList(parent, parentSchema, sn, ln, rn)
	case sn.IsLeafList():
		dc.diffLeafList(parent, parentSchema, sn, ln, rn)
	case ln == nil:
		path := formatLocatorPath(append(slices.Clone(parent), diffLocatorStep{schema: sn}))
		val, hasVal := "", false
		if rn.kind == kindLeaf {
			val, hasVal = rn.value.val.CanonicalString(), true
		}
		dc.addEdit(DiffOpCreate, path, val, hasVal, false, diffAction{
			kind:         actCreateNode,
			parent:       slices.Clone(parent),
			parentSchema: parentSchema,
			schema:       sn,
			node:         cloneNodeKeepAdded(rn),
		})
	case rn == nil:
		path := formatLocatorPath(append(slices.Clone(parent), diffLocatorStep{schema: sn}))
		dc.addEdit(DiffOpDelete, path, "", false, false, diffAction{
			kind:   actDeleteNode,
			parent: slices.Clone(parent),
			schema: sn,
		})
	case sn.IsLeaf():
		path := formatLocatorPath(append(slices.Clone(parent), diffLocatorStep{schema: sn}))
		valChanged := !sameParsedValue(ln.value, rn.value)
		defChanged := dc.defaults && ln.added != rn.added
		annChanged := !sameAnnotations(ln.annots, rn.annots)
		if !dc.defaults && ln.added && !rn.added && !valChanged && !annChanged {
			return
		}
		if !valChanged && !defChanged && !annChanged {
			return
		}
		dc.addEdit(DiffOpReplace, path, rn.value.val.CanonicalString(), true, false, diffAction{
			kind:   actReplaceLeaf,
			parent: slices.Clone(parent),
			schema: sn,
			value:  rn.value,
			added:  rn.added,
			annots: cloneAnnotations(rn.annots),
		})
	case sn.IsAnyData() || sn.IsAnyXML():
		path := formatLocatorPath(append(slices.Clone(parent), diffLocatorStep{schema: sn}))
		if sameOpaque(ln.any, rn.any) && sameAnnotations(ln.annots, rn.annots) {
			return
		}
		dc.addEdit(DiffOpReplace, path, "", false, false, diffAction{
			kind:   actReplaceAny,
			parent: slices.Clone(parent),
			schema: sn,
			any:    cloneOpaque(rn.any),
			annots: cloneAnnotations(rn.annots),
		})
	default:
		curLoc := append(slices.Clone(parent), diffLocatorStep{schema: sn})
		if dc.defaults && ln.added != rn.added {
			dc.addEdit(DiffOpReplace, formatLocatorPath(curLoc), "", false, false, diffAction{
				kind:   actSetAdded,
				parent: slices.Clone(parent),
				schema: sn,
				added:  rn.added,
			})
		}
		if !sameAnnotations(ln.annots, rn.annots) {
			dc.addEdit(DiffOpReplace, formatLocatorPath(curLoc), "", false, false, diffAction{
				kind:   actReplaceAnnots,
				parent: slices.Clone(parent),
				schema: sn,
				annots: cloneAnnotations(rn.annots),
			})
		}
		dc.diffLevels(curLoc, sn, ln.children, rn.children)
	}
}

func (dc *diffCollector) diffList(parent []diffLocatorStep, parentSchema, sn cambium.SchemaNodeRef, ln, rn *node) {
	keys := childRefs(sn.ListKeys())
	userOrdered := sn.OrderedBy() == cambium.OrderedByUser
	var leftEntries, rightEntries [][]*node
	var leftAnnots, rightAnnots [][]annotation
	if ln != nil {
		leftEntries, leftAnnots = ln.entries, ln.entryAnnots
	}
	if rn != nil {
		rightEntries, rightAnnots = rn.entries, rn.entryAnnots
	}

	matchLeft := make([]int, len(rightEntries))
	usedLeft := make([]bool, len(leftEntries))
	for rIdx, rEntry := range rightEntries {
		matchLeft[rIdx] = -1
		for lIdx, lEntry := range leftEntries {
			if usedLeft[lIdx] {
				continue
			}
			var matched bool
			if len(keys) > 0 {
				matched = sameEntryKeys(keys, lEntry, rEntry)
			} else {
				matched = sameEntrySubtree(lEntry, rEntry)
			}
			if matched {
				matchLeft[rIdx] = lIdx
				usedLeft[lIdx] = true
				break
			}
		}
	}

	// 1. Deletes.
	for lIdx, lEntry := range leftEntries {
		if usedLeft[lIdx] {
			continue
		}
		step := listStepForEntry(sn, keys, lEntry, lIdx)
		path := formatLocatorPath(append(slices.Clone(parent), step))
		dc.addEdit(DiffOpDelete, path, "", false, userOrdered, diffAction{
			kind:         actDeleteListEntry,
			parent:       slices.Clone(parent),
			parentSchema: parentSchema,
			schema:       sn,
			keys:         step.keys,
			pos:          step.pos,
		})
	}

	// 2. LIS for surviving user-ordered entries so moves are minimal and atomic (I6).
	var inLIS map[int]bool
	if userOrdered {
		var survRight, survLeft []int
		for rIdx, lIdx := range matchLeft {
			if lIdx >= 0 {
				survRight = append(survRight, rIdx)
				survLeft = append(survLeft, lIdx)
			}
		}
		inLIS = make(map[int]bool, len(survRight))
		for _, pos := range longestIncreasingIndices(survLeft) {
			inLIS[survRight[pos]] = true
		}
	}

	// 3. Creates and atomic user-ordered moves in target order.
	var anchorKeys []dataPathKeyPred
	anchorFirst := true
	for rIdx, rEntry := range rightEntries {
		step := listStepForEntry(sn, keys, rEntry, rIdx)
		path := formatLocatorPath(append(slices.Clone(parent), step))
		lIdx := matchLeft[rIdx]
		if lIdx < 0 {
			dc.addEdit(DiffOpCreate, path, "", false, userOrdered, diffAction{
				kind:         actCreateListEntry,
				parent:       slices.Clone(parent),
				parentSchema: parentSchema,
				schema:       sn,
				entry:        cloneNodesKeepAdded(rEntry),
				annots:       cloneAnnotations(annotsAt(rightAnnots, rIdx)),
				keys:         step.keys,
				hasAnchor:    userOrdered,
				anchorFirst:  anchorFirst,
				anchorKeys:   slices.Clone(anchorKeys),
			})
		} else if userOrdered && !inLIS[rIdx] {
			dc.addEdit(DiffOpReplace, path, "", false, true, diffAction{
				kind:         actMoveListEntry,
				parent:       slices.Clone(parent),
				parentSchema: parentSchema,
				schema:       sn,
				keys:         step.keys,
				pos:          step.pos,
				hasAnchor:    true,
				anchorFirst:  anchorFirst,
				anchorKeys:   slices.Clone(anchorKeys),
			})
		}
		anchorFirst = false
		anchorKeys = step.keys
	}

	// 4. Child and annotation diffs for surviving entries.
	for rIdx, lIdx := range matchLeft {
		if lIdx < 0 {
			continue
		}
		step := listStepForEntry(sn, keys, rightEntries[rIdx], rIdx)
		entryLoc := append(slices.Clone(parent), step)
		if !sameAnnotations(annotsAt(leftAnnots, lIdx), annotsAt(rightAnnots, rIdx)) {
			dc.addEdit(DiffOpReplace, formatLocatorPath(entryLoc), "", false, userOrdered, diffAction{
				kind:   actReplaceAnnots,
				parent: slices.Clone(parent),
				schema: sn,
				keys:   step.keys,
				pos:    step.pos,
				annots: cloneAnnotations(annotsAt(rightAnnots, rIdx)),
			})
		}
		dc.diffLevels(entryLoc, sn, leftEntries[lIdx], rightEntries[rIdx])
	}
}

func (dc *diffCollector) diffLeafList(parent []diffLocatorStep, parentSchema, sn cambium.SchemaNodeRef, ln, rn *node) {
	isConfig := sn.RepresentsConfigurationData()
	userOrdered := sn.OrderedBy() == cambium.OrderedByUser
	var leftVals, rightVals []leafValue
	var leftAnnots, rightAnnots [][]annotation
	if ln != nil {
		leftVals, leftAnnots = ln.values, ln.valueAnnots
	}
	if rn != nil {
		rightVals, rightAnnots = rn.values, rn.valueAnnots
	}

	matchLeft := make([]int, len(rightVals))
	usedLeft := make([]bool, len(leftVals))
	for rIdx, rv := range rightVals {
		matchLeft[rIdx] = -1
		for lIdx, lv := range leftVals {
			if usedLeft[lIdx] {
				continue
			}
			if sameParsedValue(lv, rv) {
				matchLeft[rIdx] = lIdx
				usedLeft[lIdx] = true
				break
			}
		}
	}

	// 1. Deletes.
	for lIdx, lv := range leftVals {
		if usedLeft[lIdx] {
			continue
		}
		step := leafListStep(sn, isConfig, lv, lIdx)
		path := formatLocatorPath(append(slices.Clone(parent), step))
		dc.addEdit(DiffOpDelete, path, lv.val.CanonicalString(), true, userOrdered, diffAction{
			kind:         actDeleteLeafListElem,
			parent:       slices.Clone(parent),
			parentSchema: parentSchema,
			schema:       sn,
			value:        lv,
			pos:          lIdx + 1,
			isConfig:     isConfig,
		})
	}

	// 2. LIS for surviving user-ordered elements.
	var inLIS map[int]bool
	if userOrdered {
		var survRight, survLeft []int
		for rIdx, lIdx := range matchLeft {
			if lIdx >= 0 {
				survRight = append(survRight, rIdx)
				survLeft = append(survLeft, lIdx)
			}
		}
		inLIS = make(map[int]bool, len(survRight))
		for _, pos := range longestIncreasingIndices(survLeft) {
			inLIS[survRight[pos]] = true
		}
	}

	// 3. Creates, moves, and annotation updates.
	var anchorVal leafValue
	anchorHasVal := false
	anchorFirst := true
	for rIdx, rv := range rightVals {
		step := leafListStep(sn, isConfig, rv, rIdx)
		path := formatLocatorPath(append(slices.Clone(parent), step))
		lIdx := matchLeft[rIdx]
		switch {
		case lIdx < 0:
			dc.addEdit(DiffOpCreate, path, rv.val.CanonicalString(), true, userOrdered, diffAction{
				kind:         actCreateLeafListElem,
				parent:       slices.Clone(parent),
				parentSchema: parentSchema,
				schema:       sn,
				value:        rv,
				annots:       cloneAnnotations(annotsAt(rightAnnots, rIdx)),
				hasAnchor:    userOrdered,
				anchorFirst:  anchorFirst,
				anchorVal:    anchorVal,
				anchorHasVal: anchorHasVal,
				isConfig:     isConfig,
			})
		case userOrdered && !inLIS[rIdx]:
			dc.addEdit(DiffOpReplace, path, rv.val.CanonicalString(), true, true, diffAction{
				kind:         actMoveLeafListElem,
				parent:       slices.Clone(parent),
				parentSchema: parentSchema,
				schema:       sn,
				value:        rv,
				pos:          lIdx + 1,
				hasAnchor:    true,
				anchorFirst:  anchorFirst,
				anchorVal:    anchorVal,
				anchorHasVal: anchorHasVal,
				isConfig:     isConfig,
			})
		}
		if lIdx >= 0 && !sameAnnotations(annotsAt(leftAnnots, lIdx), annotsAt(rightAnnots, rIdx)) {
			dc.addEdit(DiffOpReplace, path, rv.val.CanonicalString(), true, userOrdered, diffAction{
				kind:   actReplaceAnnots,
				parent: slices.Clone(parent),
				schema: sn,
				value:  rv,
				pos:    rIdx + 1,
				annots: cloneAnnotations(annotsAt(rightAnnots, rIdx)),
			})
		}
		anchorFirst = false
		anchorVal = rv
		anchorHasVal = true
	}
}

// longestIncreasingIndices returns the indices into seq forming a longest
// strictly increasing subsequence (preserving earlier smaller tails so moving
// index 1 before 0 keeps [0,2] rather than [1,2]).
func longestIncreasingIndices(seq []int) []int {
	if len(seq) == 0 {
		return nil
	}
	tails := make([]int, 0, len(seq))
	prev := make([]int, len(seq))
	for i := range seq {
		prev[i] = -1
		lo, hi := 0, len(tails)
		for lo < hi {
			mid := (lo + hi) / 2
			if seq[tails[mid]] < seq[i] {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		if lo > 0 {
			prev[i] = tails[lo-1]
		}
		if lo == len(tails) {
			tails = append(tails, i)
		} else {
			tails[lo] = i
		}
	}
	out := make([]int, len(tails))
	k := tails[len(tails)-1]
	for i := len(out) - 1; i >= 0; i-- {
		out[i] = k
		k = prev[k]
	}
	return out
}

func applyDiffAction(s *schemaSet, op OpType, roots *[]*node, act diffAction) error {
	parentSlice, err := locateLocatorSlice(roots, act.parent)
	if err != nil {
		return err
	}
	switch act.kind {
	case actCreateNode:
		if findDataNode(*parentSlice, act.schema) != nil {
			return fmt.Errorf("node %s already exists", act.schema.Name())
		}
		level := s.dataLevel(act.parentSchema, op).nodes
		*parentSlice = insertNodeInLevel(*parentSlice, cloneNodeKeepAdded(act.node), level)
		return nil
	case actDeleteNode:
		dn := findDataNode(*parentSlice, act.schema)
		if dn == nil {
			return fmt.Errorf("node %s not found for delete", act.schema.Name())
		}
		idx := slices.Index(*parentSlice, dn)
		*parentSlice = slices.Delete(*parentSlice, idx, idx+1)
		return nil
	case actReplaceLeaf:
		dn := findDataNode(*parentSlice, act.schema)
		if dn == nil || dn.kind != kindLeaf {
			return fmt.Errorf("leaf %s not found for replace", act.schema.Name())
		}
		dn.value = act.value
		dn.added = act.added
		dn.annots = cloneAnnotations(act.annots)
		return nil
	case actReplaceAny:
		dn := findDataNode(*parentSlice, act.schema)
		if dn == nil || (dn.kind != kindAnyData && dn.kind != kindAnyXML) {
			return fmt.Errorf("opaque node %s not found for replace", act.schema.Name())
		}
		dn.any = cloneOpaque(act.any)
		dn.annots = cloneAnnotations(act.annots)
		return nil
	case actSetAdded:
		dn := findDataNode(*parentSlice, act.schema)
		if dn == nil {
			return fmt.Errorf("node %s not found for default flag update", act.schema.Name())
		}
		dn.added = act.added
		return nil
	case actReplaceAnnots:
		return applyReplaceAnnots(*parentSlice, act)
	case actCreateListEntry:
		return applyCreateListEntry(s, op, parentSlice, act)
	case actDeleteListEntry:
		return applyDeleteListEntry(parentSlice, act)
	case actMoveListEntry:
		return applyMoveListEntry(*parentSlice, act)
	case actCreateLeafListElem:
		return applyCreateLeafListElem(s, op, parentSlice, act)
	case actDeleteLeafListElem:
		return applyDeleteLeafListElem(parentSlice, act)
	case actMoveLeafListElem:
		return applyMoveLeafListElem(*parentSlice, act)
	default:
		return fmt.Errorf("unknown diff action %d", act.kind)
	}
}

func applyReplaceAnnots(level []*node, act diffAction) error {
	dn := findDataNode(level, act.schema)
	if dn == nil {
		return fmt.Errorf("node %s not found for annotation update", act.schema.Name())
	}
	switch dn.kind {
	case kindList:
		idx := locateEntryIndexByAction(dn, act.keys, act.pos)
		if idx < 0 {
			return fmt.Errorf("list entry %s not found for annotation update", act.schema.Name())
		}
		setAnnotGroup(&dn.entryAnnots, len(dn.entries), idx, act.annots)
	case kindLeafList:
		idx := findLeafListValueIndex(dn, act.value)
		if idx < 0 && act.pos > 0 && act.pos <= len(dn.values) {
			idx = act.pos - 1
		}
		if idx < 0 {
			return fmt.Errorf("leaf-list element %s not found for annotation update", act.schema.Name())
		}
		setAnnotGroup(&dn.valueAnnots, len(dn.values), idx, act.annots)
	default:
		dn.annots = cloneAnnotations(act.annots)
	}
	return nil
}

func applyCreateListEntry(s *schemaSet, op OpType, parentSlice *[]*node, act diffAction) error {
	dn := findDataNode(*parentSlice, act.schema)
	if dn == nil {
		dn = newNodeForSchema(act.schema)
		level := s.dataLevel(act.parentSchema, op).nodes
		*parentSlice = insertNodeInLevel(*parentSlice, dn, level)
	}
	pos := len(dn.entries)
	if act.hasAnchor {
		if act.anchorFirst {
			pos = 0
		} else if aIdx := findEntryByKeys(dn, act.anchorKeys); aIdx >= 0 {
			pos = aIdx + 1
		}
	}
	if len(dn.entryAnnots) > 0 || len(act.annots) > 0 {
		for len(dn.entryAnnots) < len(dn.entries) {
			dn.entryAnnots = append(dn.entryAnnots, nil)
		}
		dn.entryAnnots = slices.Insert(dn.entryAnnots, pos, cloneAnnotations(act.annots))
	}
	dn.entries = slices.Insert(dn.entries, pos, cloneNodesKeepAdded(act.entry))
	sortSystemOrdered(act.schema, dn)
	return nil
}

func applyDeleteListEntry(parentSlice *[]*node, act diffAction) error {
	dn := findDataNode(*parentSlice, act.schema)
	if dn == nil || dn.kind != kindList {
		return fmt.Errorf("list %s not found for delete", act.schema.Name())
	}
	idx := locateEntryIndexByAction(dn, act.keys, act.pos)
	if idx < 0 {
		return fmt.Errorf("list entry %s not found for delete", act.schema.Name())
	}
	dn.entries = slices.Delete(dn.entries, idx, idx+1)
	if len(dn.entryAnnots) > idx {
		dn.entryAnnots = slices.Delete(dn.entryAnnots, idx, idx+1)
	}
	if len(dn.entries) == 0 {
		wIdx := slices.Index(*parentSlice, dn)
		*parentSlice = slices.Delete(*parentSlice, wIdx, wIdx+1)
	}
	return nil
}

func applyMoveListEntry(level []*node, act diffAction) error {
	dn := findDataNode(level, act.schema)
	if dn == nil || dn.kind != kindList {
		return fmt.Errorf("list %s not found for move", act.schema.Name())
	}
	src := locateEntryIndexByAction(dn, act.keys, act.pos)
	if src < 0 {
		return fmt.Errorf("list entry %s not found for move", act.schema.Name())
	}
	moved := dn.entries[src]
	var movedAnn []annotation
	hasAnn := len(dn.entryAnnots) > 0
	if hasAnn {
		for len(dn.entryAnnots) < len(dn.entries) {
			dn.entryAnnots = append(dn.entryAnnots, nil)
		}
		movedAnn = dn.entryAnnots[src]
		dn.entryAnnots = slices.Delete(dn.entryAnnots, src, src+1)
	}
	dn.entries = slices.Delete(dn.entries, src, src+1)
	dst := 0
	if !act.anchorFirst {
		if aIdx := findEntryByKeys(dn, act.anchorKeys); aIdx >= 0 {
			dst = aIdx + 1
		} else {
			dst = len(dn.entries)
		}
	}
	dn.entries = slices.Insert(dn.entries, dst, moved)
	if hasAnn {
		dn.entryAnnots = slices.Insert(dn.entryAnnots, dst, movedAnn)
	}
	return nil
}

func applyCreateLeafListElem(s *schemaSet, op OpType, parentSlice *[]*node, act diffAction) error {
	dn := findDataNode(*parentSlice, act.schema)
	if dn == nil {
		dn = newNodeForSchema(act.schema)
		level := s.dataLevel(act.parentSchema, op).nodes
		*parentSlice = insertNodeInLevel(*parentSlice, dn, level)
	}
	pos := len(dn.values)
	if act.hasAnchor {
		if act.anchorFirst {
			pos = 0
		} else if act.anchorHasVal {
			if aIdx := findLeafListValueIndex(dn, act.anchorVal); aIdx >= 0 {
				pos = aIdx + 1
			}
		}
	}
	if len(dn.valueAnnots) > 0 || len(act.annots) > 0 {
		for len(dn.valueAnnots) < len(dn.values) {
			dn.valueAnnots = append(dn.valueAnnots, nil)
		}
		dn.valueAnnots = slices.Insert(dn.valueAnnots, pos, cloneAnnotations(act.annots))
	}
	dn.values = slices.Insert(dn.values, pos, act.value)
	sortSystemOrdered(act.schema, dn)
	return nil
}

func applyDeleteLeafListElem(parentSlice *[]*node, act diffAction) error {
	dn := findDataNode(*parentSlice, act.schema)
	if dn == nil || dn.kind != kindLeafList {
		return fmt.Errorf("leaf-list %s not found for delete", act.schema.Name())
	}
	idx := findLeafListValueIndex(dn, act.value)
	if !act.isConfig && act.pos > 0 && act.pos <= len(dn.values) {
		idx = act.pos - 1
	}
	if idx < 0 {
		return fmt.Errorf("leaf-list element %s not found for delete", act.schema.Name())
	}
	dn.values = slices.Delete(dn.values, idx, idx+1)
	if len(dn.valueAnnots) > idx {
		dn.valueAnnots = slices.Delete(dn.valueAnnots, idx, idx+1)
	}
	if len(dn.values) == 0 {
		wIdx := slices.Index(*parentSlice, dn)
		*parentSlice = slices.Delete(*parentSlice, wIdx, wIdx+1)
	}
	return nil
}

func applyMoveLeafListElem(level []*node, act diffAction) error {
	dn := findDataNode(level, act.schema)
	if dn == nil || dn.kind != kindLeafList {
		return fmt.Errorf("leaf-list %s not found for move", act.schema.Name())
	}
	src := findLeafListValueIndex(dn, act.value)
	if src < 0 {
		return fmt.Errorf("leaf-list element %s not found for move", act.schema.Name())
	}
	moved := dn.values[src]
	var movedAnn []annotation
	hasAnn := len(dn.valueAnnots) > 0
	if hasAnn {
		for len(dn.valueAnnots) < len(dn.values) {
			dn.valueAnnots = append(dn.valueAnnots, nil)
		}
		movedAnn = dn.valueAnnots[src]
		dn.valueAnnots = slices.Delete(dn.valueAnnots, src, src+1)
	}
	dn.values = slices.Delete(dn.values, src, src+1)
	dst := 0
	if !act.anchorFirst && act.anchorHasVal {
		if aIdx := findLeafListValueIndex(dn, act.anchorVal); aIdx >= 0 {
			dst = aIdx + 1
		} else {
			dst = len(dn.values)
		}
	}
	dn.values = slices.Insert(dn.values, dst, moved)
	if hasAnn {
		dn.valueAnnots = slices.Insert(dn.valueAnnots, dst, movedAnn)
	}
	return nil
}

func locateLocatorSlice(roots *[]*node, path []diffLocatorStep) (*[]*node, error) {
	cur := roots
	for _, step := range path {
		dn := findDataNode(*cur, step.schema)
		if dn == nil {
			return nil, fmt.Errorf("ancestor %s not found", step.schema.Name())
		}
		switch dn.kind {
		case kindList:
			idx := locateEntryIndexByAction(dn, step.keys, step.pos)
			if idx < 0 {
				return nil, fmt.Errorf("ancestor list entry %s not found", step.schema.Name())
			}
			cur = &dn.entries[idx]
		case kindContainer, kindRPC, kindAction, kindNotification:
			cur = &dn.children
		default:
			return nil, fmt.Errorf("cannot descend through %s", step.schema.Name())
		}
	}
	return cur, nil
}

func locateEntryIndexByAction(dn *node, keys []dataPathKeyPred, pos int) int {
	if len(keys) > 0 {
		return findEntryByKeys(dn, keys)
	}
	if pos > 0 && pos <= len(dn.entries) {
		return pos - 1
	}
	return -1
}

func findEntryByKeys(dn *node, keys []dataPathKeyPred) int {
	for i, entry := range dn.entries {
		if entryMatchesKeys(entry, keys) {
			return i
		}
	}
	return -1
}

func listStepForEntry(sn cambium.SchemaNodeRef, keys []cambium.SchemaNodeRef, entry []*node, idx int) diffLocatorStep {
	if len(keys) > 0 {
		return diffLocatorStep{schema: sn, keys: entryKeyValues(keys, entry)}
	}
	return diffLocatorStep{schema: sn, pos: idx + 1}
}

func leafListStep(sn cambium.SchemaNodeRef, isConfig bool, val leafValue, idx int) diffLocatorStep {
	if isConfig {
		return diffLocatorStep{schema: sn, val: val, hasVal: true}
	}
	return diffLocatorStep{schema: sn, pos: idx + 1}
}

func formatLocatorPath(steps []diffLocatorStep) string {
	var b bytes.Buffer
	prevMod := ""
	for _, st := range steps {
		b.WriteByte('/')
		mod := st.schema.Module().Name()
		if mod != prevMod {
			b.WriteString(mod)
			b.WriteByte(':')
			prevMod = mod
		}
		b.WriteString(st.schema.Name())
		switch {
		case st.schema.IsList():
			if len(st.keys) == 0 {
				fmt.Fprintf(&b, "[%d]", st.pos)
				continue
			}
			for _, kp := range st.keys {
				writeQuotedPredBytes(&b, kp.schema.Name(), kp.value.val.CanonicalString())
			}
		case st.schema.IsLeafList():
			if st.hasVal {
				writeQuotedPredBytes(&b, ".", st.val.val.CanonicalString())
			} else {
				fmt.Fprintf(&b, "[%d]", st.pos)
			}
		}
	}
	return b.String()
}

func writeQuotedPredBytes(b *bytes.Buffer, name, val string) {
	b.WriteByte('[')
	b.WriteString(name)
	b.WriteByte('=')
	quote := byte('\'')
	if strings.IndexByte(val, '\'') >= 0 {
		quote = '"'
	}
	b.WriteByte(quote)
	b.WriteString(val)
	b.WriteByte(quote)
	b.WriteByte(']')
}

func sameBoundModules(a, b []cambium.Module) bool {
	return slices.Equal(a, b)
}

func sameAnnotations(a, b []annotation) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].def != b[i].def || !sameParsedValue(a[i].value, b[i].value) {
			return false
		}
	}
	return true
}

func setAnnotGroup(groups *[][]annotation, total, idx int, annots []annotation) {
	if len(annots) == 0 && len(*groups) == 0 {
		return
	}
	for len(*groups) < total {
		*groups = append(*groups, nil)
	}
	(*groups)[idx] = cloneAnnotations(annots)
	if !hasAnyAnnotations(*groups) {
		*groups = nil
	}
}

func sameEntrySubtree(a, b []*node) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !sameNodeSubtree(a[i], b[i]) {
			return false
		}
	}
	return true
}

func sameNodeSubtree(a, b *node) bool {
	if a.kind != b.kind || a.schema != b.schema || a.added != b.added || !sameAnnotations(a.annots, b.annots) {
		return false
	}
	switch a.kind {
	case kindLeaf:
		return sameParsedValue(a.value, b.value)
	case kindLeafList:
		if len(a.values) != len(b.values) {
			return false
		}
		for i := range a.values {
			if !sameParsedValue(a.values[i], b.values[i]) || !sameAnnotations(annotsAt(a.valueAnnots, i), annotsAt(b.valueAnnots, i)) {
				return false
			}
		}
		return true
	case kindAnyData, kindAnyXML:
		return sameOpaque(a.any, b.any)
	case kindList:
		if len(a.entries) != len(b.entries) {
			return false
		}
		for i := range a.entries {
			if !sameEntrySubtree(a.entries[i], b.entries[i]) || !sameAnnotations(annotsAt(a.entryAnnots, i), annotsAt(b.entryAnnots, i)) {
				return false
			}
		}
		return true
	default:
		return sameEntrySubtree(a.children, b.children)
	}
}
