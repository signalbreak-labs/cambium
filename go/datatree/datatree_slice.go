// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"slices"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

type sliceMark uint8

const (
	markNone sliceMark = iota
	markAncestor
	markSubtree
)

type sliceElemKey struct {
	node *node
	idx  int
}

type sliceMarks struct {
	nodes map[*node]sliceMark
	elems map[sliceElemKey]sliceMark
}

func (m *sliceMarks) markNode(n *node, kind sliceMark) {
	if m.nodes[n] < kind {
		m.nodes[n] = kind
	}
}

func (m *sliceMarks) markElem(n *node, idx int, kind sliceMark) {
	k := sliceElemKey{node: n, idx: idx}
	if m.elems[k] < kind {
		m.elems[k] = kind
	}
}

// Slice returns an independent Tree containing the union of the exact instance
// subtrees selected by paths together with their ancestors and ancestor list
// keys in source order. Every path is strictly validated upfront (even on an
// empty tree or alongside "/"); invalid paths return RuleCodeDataPath
// (CAMBIUM_E0006). An empty paths slice yields an empty Tree, and "/" selects
// the whole tree.
func (t *Tree) Slice(paths []string) (*Tree, error) {
	if t == nil || t.schema == nil {
		return nil, newError(cambium.RuleCodeDataPath, "slice", errNilTree)
	}
	parsed := make([][]dataPathStep, 0, len(paths))
	selectAll := false
	for _, p := range paths {
		steps, isRoot, err := parseDataPath(t.schema, t.opType, p, dataPathParseOpts{allowRoot: true, strictSlice: true})
		if err != nil {
			return nil, newError(cambium.RuleCodeDataPath, "slice", err)
		}
		if isRoot {
			selectAll = true
			continue
		}
		parsed = append(parsed, steps)
	}
	if len(paths) == 0 {
		return &Tree{schema: cloneSchemaSet(t.schema), opType: t.opType, gen: 1}, nil
	}
	if selectAll {
		return t.Duplicate()
	}

	marks := sliceMarks{
		nodes: make(map[*node]sliceMark),
		elems: make(map[sliceElemKey]sliceMark),
	}
	for _, steps := range parsed {
		markSlicePath(t.roots, steps, &marks)
	}
	return &Tree{
		schema: cloneSchemaSet(t.schema),
		roots:  copyMarkedNodes(t.roots, &marks),
		opType: t.opType,
		gen:    1,
	}, nil
}

func markSlicePath(level []*node, steps []dataPathStep, marks *sliceMarks) {
	type nodeMark struct {
		node *node
		kind sliceMark
	}
	type elemMark struct {
		node *node
		idx  int
		kind sliceMark
	}
	pendingNodes := make([]nodeMark, 0, len(steps))
	var pendingElems []elemMark
	for i, step := range steps {
		dn := findDataNode(level, step.schema)
		if dn == nil {
			return
		}
		isLast := i == len(steps)-1
		kind := markAncestor
		if isLast {
			kind = markSubtree
		}
		pendingNodes = append(pendingNodes, nodeMark{node: dn, kind: kind})
		switch dn.kind {
		case kindList:
			idx, ok := findListEntryIndex(dn, step)
			if !ok {
				return
			}
			pendingElems = append(pendingElems, elemMark{node: dn, idx: idx, kind: kind})
			if isLast {
				break
			}
			level = dn.entries[idx]
		case kindLeafList:
			idx, ok := findLeafListElemIndex(dn, step)
			if !ok {
				return
			}
			pendingElems = append(pendingElems, elemMark{node: dn, idx: idx, kind: markSubtree})
		default:
			if isLast {
				break
			}
			level = dn.children
		}
	}
	for _, m := range pendingNodes {
		marks.markNode(m.node, m.kind)
	}
	for _, m := range pendingElems {
		marks.markElem(m.node, m.idx, m.kind)
	}
}

func copyMarkedNodes(nodes []*node, marks *sliceMarks) []*node {
	var out []*node
	for _, orig := range nodes {
		mk := marks.nodes[orig]
		if mk == markNone {
			continue
		}
		if mk == markSubtree && orig.kind != kindList && orig.kind != kindLeafList {
			out = append(out, cloneNodeKeepAdded(orig))
			continue
		}
		cp := *orig
		cp.annots = cloneAnnotations(orig.annots)
		cp.any = cloneOpaque(orig.any)
		switch orig.kind {
		case kindContainer, kindRPC, kindAction, kindNotification:
			cp.children = copyMarkedNodes(orig.children, marks)
			if orig.kind == kindContainer && !orig.schema.IsPresenceContainer() && len(cp.children) > 0 {
				cp.added = orig.added || allChildrenAdded(cp.children)
			}
		case kindList:
			cp.entries = nil
			cp.entryAnnots = nil
			hasAnnots := false
			for i, entry := range orig.entries {
				emk := marks.elems[sliceElemKey{node: orig, idx: i}]
				if emk == markNone {
					continue
				}
				var copiedEntry []*node
				if emk == markSubtree {
					copiedEntry = cloneNodesKeepAdded(entry)
				} else {
					copiedEntry = copyMarkedListEntry(entry, marks)
				}
				cp.entries = append(cp.entries, copiedEntry)
				ann := cloneAnnotations(annotsAt(orig.entryAnnots, i))
				if len(ann) > 0 {
					hasAnnots = true
				}
				cp.entryAnnots = append(cp.entryAnnots, ann)
			}
			if !hasAnnots {
				cp.entryAnnots = nil
			}
			if len(cp.entries) == 0 {
				continue
			}
		case kindLeafList:
			cp.values = nil
			cp.valueAnnots = nil
			hasAnnots := false
			for i, v := range orig.values {
				if marks.elems[sliceElemKey{node: orig, idx: i}] == markNone {
					continue
				}
				cp.values = append(cp.values, v)
				ann := cloneAnnotations(annotsAt(orig.valueAnnots, i))
				if len(ann) > 0 {
					hasAnnots = true
				}
				cp.valueAnnots = append(cp.valueAnnots, ann)
			}
			if !hasAnnots {
				cp.valueAnnots = nil
			}
			if len(cp.values) == 0 {
				continue
			}
		default:
			cp.values = slices.Clone(orig.values)
			cp.valueAnnots = cloneAnnotationGroups(orig.valueAnnots)
			cp.entryAnnots = cloneAnnotationGroups(orig.entryAnnots)
		}
		out = append(out, &cp)
	}
	return out
}

func copyMarkedListEntry(entry []*node, marks *sliceMarks) []*node {
	var out []*node
	for _, child := range entry {
		if child.kind == kindLeaf && child.schema.IsListKey() {
			out = append(out, cloneNodeKeepAdded(child))
			continue
		}
		if marks.nodes[child] != markNone {
			out = append(out, copyMarkedNodes([]*node{child}, marks)...)
		}
	}
	return out
}

func cloneNodeKeepAdded(orig *node) *node {
	cp := *orig
	cp.any = cloneOpaque(orig.any)
	cp.children = cloneNodesKeepAdded(orig.children)
	cp.values = slices.Clone(orig.values)
	cp.annots = cloneAnnotations(orig.annots)
	cp.valueAnnots = cloneAnnotationGroups(orig.valueAnnots)
	cp.entryAnnots = cloneAnnotationGroups(orig.entryAnnots)
	cp.entries = make([][]*node, len(orig.entries))
	for j, entry := range orig.entries {
		cp.entries[j] = cloneNodesKeepAdded(entry)
	}
	return &cp
}

func allChildrenAdded(children []*node) bool {
	for _, ch := range children {
		if !ch.added {
			return false
		}
	}
	return true
}
