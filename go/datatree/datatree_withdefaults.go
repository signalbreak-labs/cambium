// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"fmt"
	"slices"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

const withDefaultsNS = "urn:ietf:params:xml:ns:yang:ietf-netconf-with-defaults"

// WithDefaultsMode controls how default-valued nodes are emitted by
// (*Tree).SerializeWithOptions (RFC 6243).
type WithDefaultsMode int

const (
	// WithDefaultsExplicit emits explicit nodes and any applied defaults on
	// config false state data (RFC 6243 §3.3). It is the zero value.
	WithDefaultsExplicit WithDefaultsMode = iota
	// WithDefaultsTrim suppresses non-key leaves and leaf-list elements whose
	// settled canonical value equals a schema default, and drops non-presence
	// containers left empty without annotations.
	WithDefaultsTrim
	// WithDefaultsReportAll emits explicit nodes together with active schema
	// defaults without mutating the tree.
	WithDefaultsReportAll
	// WithDefaultsReportAllTagged emits explicit nodes together with active
	// schema defaults, tagging default-valued nodes with
	// ietf-netconf-with-defaults:default = true when that module is present.
	WithDefaultsReportAllTagged
)

// SerializeOptions configures (*Tree).SerializeWithOptions.
type SerializeOptions struct {
	WithDefaults WithDefaultsMode
}

// SerializeWithOptions encodes the tree in schema declaration order under opts
// without mutating t.
func (t *Tree) SerializeWithOptions(f Format, opts SerializeOptions) ([]byte, error) {
	if f != FormatJSONIETF && f != FormatXML {
		return nil, fmt.Errorf("datatree: unsupported format %d", f)
	}
	var roots []*node
	var err error
	switch opts.WithDefaults {
	case WithDefaultsExplicit:
		roots = filterExplicitNodes(cloneNodesKeepAdded(t.roots))
	case WithDefaultsTrim:
		roots, err = t.trimmedRoots()
	case WithDefaultsReportAll:
		roots, err = t.filledRoots()
	case WithDefaultsReportAllTagged:
		roots, err = t.taggedDefaultRoots()
	default:
		return nil, fmt.Errorf("datatree: unsupported with-defaults mode %d", opts.WithDefaults)
	}
	if err != nil {
		return nil, err
	}
	return serializeRoots(f, t.schema, roots)
}

func cloneNodesKeepAdded(nodes []*node) []*node {
	out := make([]*node, len(nodes))
	for i, original := range nodes {
		n := *original
		n.any = cloneOpaque(original.any)
		n.children = cloneNodesKeepAdded(original.children)
		n.values = slices.Clone(original.values)
		n.annots = cloneAnnotations(original.annots)
		n.valueAnnots = cloneAnnotationGroups(original.valueAnnots)
		n.entryAnnots = cloneAnnotationGroups(original.entryAnnots)
		n.entries = make([][]*node, len(original.entries))
		for j, entry := range original.entries {
			n.entries[j] = cloneNodesKeepAdded(entry)
		}
		out[i] = &n
	}
	return out
}

func filterExplicitNodes(nodes []*node) []*node {
	out := make([]*node, 0, len(nodes))
	for _, n := range nodes {
		if n.added && !n.schema.ReadOnly() {
			continue
		}
		n.children = filterExplicitNodes(n.children)
		for i, entry := range n.entries {
			n.entries[i] = filterExplicitNodes(entry)
		}
		out = append(out, n)
	}
	return out
}

func (t *Tree) trimmedRoots() ([]*node, error) {
	explicit := cloneNodes(t.roots)
	viewTree := &Tree{schema: t.schema, roots: explicit, opType: t.opType}
	view, err := viewTree.view(false)
	if err != nil {
		return nil, err
	}
	return trimNodes(view, view.root, explicit)
}

func trimNodes(view *dataView, parent *xnode, nodes []*node) ([]*node, error) {
	out := make([]*node, 0, len(nodes))
	for _, n := range nodes {
		switch n.kind {
		case kindLeaf:
			if n.schema.IsListKey() {
				out = append(out, n)
				continue
			}
			ref := firstMatchingChildXNode(parent, n.schema)
			val := n.value
			if ref != nil {
				val = ref.leafValue
			}
			matched, err := matchesSchemaDefault(view, ref, n.schema, val)
			if err != nil {
				return nil, err
			}
			if !matched {
				out = append(out, n)
			}
		case kindLeafList:
			kept, err := trimLeafListNode(view, parent, n)
			if err != nil {
				return nil, err
			}
			if kept {
				out = append(out, n)
			}
		case kindContainer:
			contNode := firstMatchingChildXNode(parent, n.schema)
			children, err := trimNodes(view, contNode, n.children)
			if err != nil {
				return nil, err
			}
			n.children = children
			if !n.schema.IsPresenceContainer() && len(n.children) == 0 && len(n.annots) == 0 {
				continue
			}
			out = append(out, n)
		case kindList:
			listNodes := matchingChildXNodes(parent, n.schema)
			for i, entry := range n.entries {
				var listParent *xnode
				if i < len(listNodes) {
					listParent = listNodes[i]
				}
				trimmed, err := trimNodes(view, listParent, entry)
				if err != nil {
					return nil, err
				}
				n.entries[i] = trimmed
			}
			out = append(out, n)
		case kindRPC, kindAction, kindNotification:
			opNode := firstMatchingChildXNode(parent, n.schema)
			children, err := trimNodes(view, opNode, n.children)
			if err != nil {
				return nil, err
			}
			n.children = children
			out = append(out, n)
		default:
			out = append(out, n)
		}
	}
	return out, nil
}

func trimLeafListNode(view *dataView, parent *xnode, n *node) (bool, error) {
	refs := matchingChildXNodes(parent, n.schema)
	var ref *xnode
	if len(refs) > 0 {
		ref = refs[0]
	}
	defs, err := settledDefaults(view, ref, n.schema)
	if err != nil {
		return false, err
	}
	if len(defs) == 0 {
		return true, nil
	}
	keptVals := make([]leafValue, 0, len(n.values))
	var keptAnnots [][]annotation
	hasAnnots := false
	for i, v := range n.values {
		val := v
		if i < len(refs) {
			val = refs[i].leafValue
		}
		matched, err := valueMatchesAny(view, val, defs)
		if err != nil {
			return false, err
		}
		if matched {
			continue
		}
		keptVals = append(keptVals, v)
		ann := annotsAt(n.valueAnnots, i)
		if len(ann) > 0 {
			hasAnnots = true
		}
		keptAnnots = append(keptAnnots, ann)
	}
	if len(keptVals) == 0 {
		return false, nil
	}
	n.values = keptVals
	if hasAnnots {
		n.valueAnnots = keptAnnots
	} else {
		n.valueAnnots = nil
	}
	return true, nil
}

func (t *Tree) taggedDefaultRoots() ([]*node, error) {
	roots, err := t.filledRoots()
	if err != nil {
		return nil, err
	}
	wdDef := t.schema.withDefaultsAnnotation()
	if wdDef == nil {
		return roots, nil
	}
	viewTree := &Tree{schema: t.schema, roots: roots, opType: t.opType}
	view, err := viewTree.view(false)
	if err != nil {
		return nil, err
	}
	if err := tagDefaultNodes(view, wdDef, view.root, roots); err != nil {
		return nil, err
	}
	return roots, nil
}

func tagDefaultNodes(view *dataView, wdDef *annotationDef, parent *xnode, nodes []*node) error {
	for _, n := range nodes {
		switch n.kind {
		case kindLeaf:
			if n.schema.IsListKey() {
				continue
			}
			isDef := n.added
			if !isDef {
				ref := firstMatchingChildXNode(parent, n.schema)
				val := n.value
				if ref != nil {
					val = ref.leafValue
				}
				var err error
				isDef, err = matchesSchemaDefault(view, ref, n.schema, val)
				if err != nil {
					return err
				}
			}
			if isDef {
				n.annots = appendWithDefaultTag(n.annots, wdDef)
			}
		case kindLeafList:
			if err := tagLeafListDefaults(view, wdDef, parent, n); err != nil {
				return err
			}
		case kindContainer, kindRPC, kindAction, kindNotification:
			if err := tagDefaultNodes(view, wdDef, firstMatchingChildXNode(parent, n.schema), n.children); err != nil {
				return err
			}
		case kindList:
			listNodes := matchingChildXNodes(parent, n.schema)
			for i, entry := range n.entries {
				var listParent *xnode
				if i < len(listNodes) {
					listParent = listNodes[i]
				}
				if err := tagDefaultNodes(view, wdDef, listParent, entry); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func tagLeafListDefaults(view *dataView, wdDef *annotationDef, parent *xnode, n *node) error {
	refs := matchingChildXNodes(parent, n.schema)
	var defs []leafValue
	if !n.added {
		var ref *xnode
		if len(refs) > 0 {
			ref = refs[0]
		}
		var err error
		defs, err = settledDefaults(view, ref, n.schema)
		if err != nil {
			return err
		}
		if len(defs) == 0 {
			return nil
		}
	}
	for i, v := range n.values {
		isDef := n.added
		if !isDef {
			val := v
			if i < len(refs) {
				val = refs[i].leafValue
			}
			var err error
			isDef, err = valueMatchesAny(view, val, defs)
			if err != nil {
				return err
			}
		}
		if !isDef {
			continue
		}
		if len(n.valueAnnots) < len(n.values) {
			grown := make([][]annotation, len(n.values))
			copy(grown, n.valueAnnots)
			n.valueAnnots = grown
		}
		n.valueAnnots[i] = appendWithDefaultTag(n.valueAnnots[i], wdDef)
	}
	return nil
}

func appendWithDefaultTag(annots []annotation, wdDef *annotationDef) []annotation {
	for _, a := range annots {
		if a.def.name == "default" && a.def.namespace == withDefaultsNS {
			return annots
		}
	}
	return append(annots, annotation{
		def:   wdDef,
		value: leafValue{val: Value{kind: ValueBool, boolean: true}},
	})
}

func matchesSchemaDefault(view *dataView, ref *xnode, sn cambium.SchemaNodeRef, val leafValue) (bool, error) {
	defs, err := settledDefaults(view, ref, sn)
	if err != nil || len(defs) == 0 {
		return false, err
	}
	return valueMatchesAny(view, val, defs)
}

func settledDefaults(view *dataView, ref *xnode, sn cambium.SchemaNodeRef) ([]leafValue, error) {
	switch {
	case sn.IsLeaf():
		def, ok := sn.DefaultEntry()
		if !ok {
			return nil, nil
		}
		v, err := view.schema.defaultValue(sn, def)
		if err != nil {
			return nil, err
		}
		v, err = settleDefaultValue(view, ref, v)
		if err != nil {
			return nil, err
		}
		return []leafValue{v}, nil
	case sn.IsLeafList():
		entries := sn.DefaultEntries()
		if len(entries) == 0 {
			return nil, nil
		}
		out := make([]leafValue, 0, len(entries))
		for _, def := range entries {
			v, err := view.schema.defaultValue(sn, def)
			if err != nil {
				return nil, err
			}
			v, err = settleDefaultValue(view, ref, v)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	default:
		return nil, nil
	}
}

func settleDefaultValue(view *dataView, ref *xnode, v leafValue) (leafValue, error) {
	if ref == nil || (v.details().readings == nil && !v.hasOpenKeys()) {
		return v, nil
	}
	left, err := view.read(ref, v.allReadings())
	if err != nil || len(left) == 0 {
		return v, err
	}
	return left[0], nil
}

func valueMatchesAny(view *dataView, val leafValue, defs []leafValue) (bool, error) {
	if val.val.kind == ValueKindNone && val.details().member == nil {
		return false, nil
	}
	for _, d := range defs {
		same, err := view.sameValue(val, d)
		if err != nil {
			return false, err
		}
		if same == exists {
			return true, nil
		}
	}
	return false, nil
}
