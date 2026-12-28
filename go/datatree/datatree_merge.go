// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"fmt"
	"slices"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

// MergeOpts configures Tree.Merge behavior. Source trees are always borrowed
// and never mutated.
type MergeOpts struct{}

// Merge merges source into t in place while preserving user-ordered order (I1)
// and canonical system order (I2). Conflicting explicit values for the same
// leaf or opaque node return RuleCodeValidate (CAMBIUM_E0003) before any
// mutation, leaving t unchanged and handles fresh. An explicit value replaces
// an implicit default.
func (t *Tree) Merge(source *Tree, _ MergeOpts) error {
	if t == nil || t.schema == nil || source == nil || source.schema == nil {
		return newError(cambium.RuleCodeDataPath, "merge", errNilTree)
	}
	if !sameBoundModules(t.schema.bound, source.schema.bound) || t.opType != source.opType {
		return newError(cambium.RuleCodeDataPath, "merge", fmt.Errorf("merge requires both trees to share the same schema context"))
	}
	if len(source.roots) == 0 {
		return nil
	}
	merged := cloneNodesKeepAdded(t.roots)
	if err := mergeLevels(t.schema, t.opType, nil, cambium.SchemaNodeRef{}, &merged, source.roots); err != nil {
		return err
	}
	t.roots = merged
	if source.schema.unsettled {
		t.schema.unsettled = true
	}
	t.bumpGen()
	return nil
}

func mergeLevels(s *schemaSet, op OpType, parent []diffLocatorStep, parentSchema cambium.SchemaNodeRef, dst *[]*node, src []*node) error {
	level := s.dataLevel(parentSchema, op).nodes
	for _, sn := range src {
		dn := findDataNode(*dst, sn.schema)
		if dn == nil {
			*dst = insertNodeInLevel(*dst, cloneNodeKeepAdded(sn), level)
			continue
		}
		if err := mergeNode(s, op, parent, dn, sn); err != nil {
			return err
		}
	}
	return nil
}

func mergeNode(s *schemaSet, op OpType, parent []diffLocatorStep, dst, src *node) error {
	curLoc := append(slices.Clone(parent), diffLocatorStep{schema: dst.schema})
	switch dst.kind {
	case kindLeaf:
		if src.added && !dst.added {
			return nil
		}
		if dst.added && !src.added {
			dst.value = src.value
			dst.added = false
			dst.annots = mergeAnnotations(dst.annots, src.annots)
			return nil
		}
		if !sameParsedValue(dst.value, src.value) {
			return newError(cambium.RuleCodeValidate, "merge", fmt.Errorf("merge conflict at %s", formatLocatorPath(curLoc)))
		}
		dst.annots = mergeAnnotations(dst.annots, src.annots)
		return nil
	case kindAnyData, kindAnyXML:
		if !sameOpaque(dst.any, src.any) {
			return newError(cambium.RuleCodeValidate, "merge", fmt.Errorf("merge conflict at %s", formatLocatorPath(curLoc)))
		}
		dst.annots = mergeAnnotations(dst.annots, src.annots)
		return nil
	case kindList:
		return mergeList(s, op, parent, dst, src)
	case kindLeafList:
		return mergeLeafList(dst, src)
	default:
		if !src.added {
			dst.added = false
		}
		dst.annots = mergeAnnotations(dst.annots, src.annots)
		return mergeLevels(s, op, curLoc, dst.schema, &dst.children, src.children)
	}
}

func mergeList(s *schemaSet, op OpType, parent []diffLocatorStep, dst, src *node) error {
	keys := childRefs(dst.schema.ListKeys())
	for sIdx, sEntry := range src.entries {
		matchIdx := -1
		for dIdx, dEntry := range dst.entries {
			var matched bool
			if len(keys) > 0 {
				matched = sameEntryKeys(keys, dEntry, sEntry)
			} else {
				matched = sameEntrySubtree(dEntry, sEntry)
			}
			if matched {
				matchIdx = dIdx
				break
			}
		}
		srcAnn := annotsAt(src.entryAnnots, sIdx)
		if matchIdx < 0 {
			if len(dst.entryAnnots) > 0 || len(srcAnn) > 0 {
				for len(dst.entryAnnots) < len(dst.entries) {
					dst.entryAnnots = append(dst.entryAnnots, nil)
				}
				dst.entryAnnots = append(dst.entryAnnots, cloneAnnotations(srcAnn))
			}
			dst.entries = append(dst.entries, cloneNodesKeepAdded(sEntry))
			continue
		}
		if len(srcAnn) > 0 {
			mergedAnn := mergeAnnotations(annotsAt(dst.entryAnnots, matchIdx), srcAnn)
			setAnnotGroup(&dst.entryAnnots, len(dst.entries), matchIdx, mergedAnn)
		}
		entryLoc := append(slices.Clone(parent), listStepForEntry(dst.schema, keys, sEntry, sIdx))
		if err := mergeLevels(s, op, entryLoc, dst.schema, &dst.entries[matchIdx], sEntry); err != nil {
			return err
		}
	}
	sortSystemOrdered(dst.schema, dst)
	return nil
}

func mergeLeafList(dst, src *node) error {
	if src.added && !dst.added {
		return nil
	}
	if dst.added && !src.added {
		dst.values = slices.Clone(src.values)
		dst.valueAnnots = cloneAnnotationGroups(src.valueAnnots)
		dst.added = false
		sortSystemOrdered(dst.schema, dst)
		return nil
	}
	for i, sv := range src.values {
		srcAnn := annotsAt(src.valueAnnots, i)
		if idx := findLeafListValueIndex(dst, sv); idx >= 0 {
			if len(srcAnn) > 0 {
				mergedAnn := mergeAnnotations(annotsAt(dst.valueAnnots, idx), srcAnn)
				setAnnotGroup(&dst.valueAnnots, len(dst.values), idx, mergedAnn)
			}
			continue
		}
		if len(dst.valueAnnots) > 0 || len(srcAnn) > 0 {
			for len(dst.valueAnnots) < len(dst.values) {
				dst.valueAnnots = append(dst.valueAnnots, nil)
			}
			dst.valueAnnots = append(dst.valueAnnots, cloneAnnotations(srcAnn))
		}
		dst.values = append(dst.values, sv)
	}
	sortSystemOrdered(dst.schema, dst)
	return nil
}

func mergeAnnotations(dst, src []annotation) []annotation {
	if len(src) == 0 {
		return dst
	}
	out := cloneAnnotations(dst)
	for _, sa := range src {
		exists := false
		for _, da := range out {
			if da.def == sa.def {
				exists = true
				break
			}
		}
		if !exists {
			out = append(out, sa)
		}
	}
	return out
}
