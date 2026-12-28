// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

// OpType selects whether a Tree holds ordinary datastore data or an RFC 7950
// operation document (RPC input, RPC/action reply, or notification).
type OpType int

const (
	// OpTypeData is an ordinary datastore document (the zero value).
	OpTypeData OpType = iota
	// OpTypeRPC is an RPC or YANG 1.1 action input document.
	OpTypeRPC
	// OpTypeReply is an RPC or YANG 1.1 action output reply document.
	OpTypeReply
	// OpTypeNotification is a top-level or nested YANG 1.1 notification document.
	OpTypeNotification
)

const yangActionEnvelopeNS = "urn:ietf:params:xml:ns:yang:1"

// ParseOp decodes an RPC, action, reply, or notification document bound to
// module m into an ordered Tree preserving effective schema declaration order
// (invariant I4).
func ParseOp(m cambium.Module, f Format, op OpType, data []byte) (*Tree, error) {
	return ParseOpModules([]cambium.Module{m}, f, op, data)
}

// ParseOpModules decodes an RPC, action, reply, or notification document bound
// to mods into an ordered Tree preserving effective schema declaration order
// (invariant I4).
func ParseOpModules(mods []cambium.Module, f Format, op OpType, data []byte) (*Tree, error) {
	switch op {
	case OpTypeRPC, OpTypeReply, OpTypeNotification:
	default:
		return nil, fmt.Errorf("datatree: ParseOp: unsupported operation type %d", op)
	}
	bound, err := topLevelModules(mods)
	if err != nil {
		return nil, err
	}
	return parseOpTree(bound, f, op, data)
}

// OpType returns the operation kind of the tree (OpTypeData for ordinary
// datastore documents).
func (t *Tree) OpType() OpType { return t.opType }

func opNodeKind(sn cambium.SchemaNodeRef) nodeKind {
	switch {
	case sn.IsRPC():
		return kindRPC
	case sn.IsAction():
		return kindAction
	default:
		return kindNotification
	}
}

func isOpNodeKind(k nodeKind) bool {
	return k == kindRPC || k == kindAction || k == kindNotification
}

func opPayloadSchema(sn cambium.SchemaNodeRef, op OpType) (cambium.SchemaNodeRef, bool) {
	switch {
	case sn.IsRPC() || sn.IsAction():
		switch op {
		case OpTypeRPC:
			return sn.Input()
		case OpTypeReply:
			return sn.Output()
		}
	case sn.IsNotification() && op == OpTypeNotification:
		return sn, true
	}
	return cambium.SchemaNodeRef{}, false
}

func opTopLevel(mods []cambium.Module, op OpType, allowTopOp bool) []cambium.SchemaNodeRef {
	var out []cambium.SchemaNodeRef
	for _, m := range mods {
		for n := range m.TopLevel().Iter() {
			out = appendFlattened(out, n)
		}
		if !allowTopOp {
			continue
		}
		switch op {
		case OpTypeRPC, OpTypeReply:
			out = append(out, childRefs(m.RPCs())...)
		case OpTypeNotification:
			out = append(out, childRefs(m.Notifications())...)
		}
	}
	return out
}

func opChildren(sn cambium.SchemaNodeRef, op OpType) []cambium.SchemaNodeRef {
	out := childRefs(sn.DataChildren(true))
	for _, c := range childRefs(sn.Children()) {
		switch op {
		case OpTypeRPC, OpTypeReply:
			if c.IsAction() {
				out = append(out, c)
			}
		case OpTypeNotification:
			if c.IsNotification() {
				out = append(out, c)
			}
		}
	}
	return out
}

func opEntrySchema(sn cambium.SchemaNodeRef, op OpType) []cambium.SchemaNodeRef {
	children := opChildren(sn, op)
	keys := childRefs(sn.ListKeys())
	if len(keys) == 0 {
		return children
	}
	return append(keys, slices.DeleteFunc(children, func(c cambium.SchemaNodeRef) bool { return slices.Contains(keys, c) })...)
}

type opParseState struct {
	op    OpType
	count int
}

func parseOpTree(mods []cambium.Module, f Format, op OpType, data []byte) (*Tree, error) {
	s := newSchemaSet(mods)
	state := opParseState{op: op}
	switch f {
	case FormatJSONIETF:
		raw, err := decodeJSONObject("operation", data)
		if err != nil {
			return nil, err
		}
		roots, _, err := s.parseOpChildren(opTopLevel(mods, op, true), raw, "", &state, false)
		if err != nil {
			return nil, err
		}
		if state.count != 1 || len(roots) != 1 {
			return nil, fmt.Errorf("datatree: operation document must contain exactly one operation")
		}
		return s.newOpTree(roots, op)
	case FormatXML:
		elems, err := decodeXMLForest(data)
		if err != nil {
			return nil, err
		}
		allowTopOp := true
		if op == OpTypeRPC && len(elems) == 1 && elems[0].local == "action" && elems[0].ns == yangActionEnvelopeNS {
			if strings.TrimSpace(elems[0].text) != "" || len(elems[0].kids) != 1 || len(elems[0].attrs) > 0 {
				return nil, fmt.Errorf("datatree: invalid YANG action envelope")
			}
			elems = elems[0].kids
			allowTopOp = false
		}
		roots, err := s.bindOpXML(opTopLevel(mods, op, allowTopOp), elems, &state)
		if err != nil {
			return nil, err
		}
		if state.count != 1 || len(roots) != 1 {
			return nil, fmt.Errorf("datatree: operation document must contain exactly one operation")
		}
		return s.newOpTree(roots, op)
	default:
		return nil, fmt.Errorf("datatree: unsupported format %d", f)
	}
}

func (s *schemaSet) newOpTree(roots []*node, op OpType) (*Tree, error) {
	t := &Tree{schema: s, roots: roots, opType: op, gen: 1}
	if err := t.settle(); err != nil {
		return nil, err
	}
	return t, nil
}

func (s *schemaSet) parseOpChildren(children []cambium.SchemaNodeRef, raw jsonObject, parentModule string, state *opParseState, allowSelfMeta bool) ([]*node, []annotation, error) {
	consumed := make(map[string]bool, len(raw.members))
	var selfAnnots []annotation
	if allowSelfMeta {
		if metaRaw, ok := raw.members["@"]; ok {
			consumed["@"] = true
			var err error
			selfAnnots, err = s.parseAnnotationObjectJSON("metadata", metaRaw)
			if err != nil {
				return nil, nil, err
			}
		}
	}
	var out []*node
	for _, sn := range children {
		member, val, ok := lookupMember(sn, raw.members, parentModule)
		if !ok {
			continue
		}
		consumed[member] = true
		var metaRaw json.RawMessage
		if sn.IsLeaf() || sn.IsLeafList() || sn.IsAnyData() || sn.IsAnyXML() {
			metaMember, mr, mok, err := lookupAnnotationMember(sn, raw, parentModule)
			if err != nil {
				return nil, nil, err
			}
			if mok {
				consumed[metaMember] = true
				metaRaw = mr
			}
		}
		n, err := s.parseOpNode(sn, val, metaRaw, state)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, n)
	}
	for _, key := range raw.names {
		if !consumed[key] {
			return nil, nil, fmt.Errorf("datatree: unknown member %q (no matching schema node)", key)
		}
	}
	return out, selfAnnots, nil
}

func (s *schemaSet) parseOpNode(sn cambium.SchemaNodeRef, raw, metaRaw json.RawMessage, state *opParseState) (*node, error) {
	switch {
	case sn.IsRPC(), sn.IsAction(), sn.IsNotification():
		payloadSN, ok := opPayloadSchema(sn, state.op)
		if !ok {
			return nil, fmt.Errorf("datatree: operation %q is not valid for operation type %d", sn.Name(), state.op)
		}
		state.count++
		if state.count > 1 {
			return nil, fmt.Errorf("datatree: operation document must contain exactly one operation")
		}
		obj, err := decodeJSONObject(fmt.Sprintf("operation %q", sn.Name()), raw)
		if err != nil {
			return nil, err
		}
		kids, selfAnnots, err := s.parseChildren(childRefs(payloadSN.DataChildren(true)), obj, sn.Module().Name(), true)
		if err != nil {
			return nil, err
		}
		n := newNode(sn)
		n.kind = opNodeKind(sn)
		n.opPayload = payloadSN
		n.children = kids
		n.annots = selfAnnots
		return n, nil
	case sn.IsContainer():
		obj, err := decodeJSONObject(fmt.Sprintf("container %q", sn.Name()), raw)
		if err != nil {
			return nil, err
		}
		kids, selfAnnots, err := s.parseOpChildren(opChildren(sn, state.op), obj, sn.Module().Name(), state, true)
		if err != nil {
			return nil, err
		}
		n := newNode(sn)
		n.kind = kindContainer
		n.children = kids
		n.annots = selfAnnots
		return n, nil
	case sn.IsList():
		elems, err := splitArray(raw)
		if err != nil {
			return nil, fmt.Errorf("datatree: list %q: %w", sn.Name(), err)
		}
		n := newNode(sn)
		n.kind = kindList
		before := state.count
		var entryAnnots [][]annotation
		hasEntryAnnots := false
		for i, e := range elems {
			obj, err := decodeJSONObject(fmt.Sprintf("list %q entry", sn.Name()), e)
			if err != nil {
				return nil, err
			}
			kids, selfAnnots, err := s.parseOpChildren(opChildren(sn, state.op), obj, sn.Module().Name(), state, true)
			if err != nil {
				return nil, err
			}
			n.entries = append(n.entries, keysFirst(sn, kids))
			if len(selfAnnots) > 0 {
				if entryAnnots == nil {
					entryAnnots = make([][]annotation, len(elems))
				}
				entryAnnots[i] = selfAnnots
				hasEntryAnnots = true
			}
		}
		if hasEntryAnnots {
			n.entryAnnots = entryAnnots
		}
		if state.count > before && len(n.entries) != 1 {
			return nil, fmt.Errorf("datatree: action or notification list ancestor must identify a single list entry")
		}
		sortSystemOrdered(sn, n)
		return n, nil
	default:
		return s.parseNodeWithMeta(sn, raw, metaRaw)
	}
}

func (s *schemaSet) bindOpXML(children []cambium.SchemaNodeRef, elems []*xmlElem, state *opParseState) ([]*node, error) {
	byName := make(map[xmlQName][]*xmlElem, len(elems))
	for _, e := range elems {
		byName[xmlQName{local: e.local, ns: e.ns}] = append(byName[xmlQName{local: e.local, ns: e.ns}], e)
	}
	matched := make(map[*xmlElem]bool, len(elems))
	var out []*node
	for _, sn := range children {
		group := byName[schemaXMLName(sn)]
		if len(group) == 0 {
			continue
		}
		for _, e := range group {
			matched[e] = true
		}
		n, err := s.bindOpXMLNode(sn, group, state)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	for _, e := range elems {
		if !matched[e] {
			return nil, fmt.Errorf("datatree: unknown XML element %q in namespace %q (no matching schema node)", e.local, e.ns)
		}
	}
	return out, nil
}

func (s *schemaSet) bindOpXMLNode(sn cambium.SchemaNodeRef, group []*xmlElem, state *opParseState) (*node, error) {
	switch {
	case sn.IsRPC(), sn.IsAction(), sn.IsNotification():
		if err := requireSingleXML(sn, group); err != nil {
			return nil, err
		}
		if strings.TrimSpace(group[0].text) != "" {
			return nil, fmt.Errorf("datatree: XML operation %q contains non-whitespace text", sn.Name())
		}
		payloadSN, ok := opPayloadSchema(sn, state.op)
		if !ok {
			return nil, fmt.Errorf("datatree: operation %q is not valid for operation type %d", sn.Name(), state.op)
		}
		state.count++
		if state.count > 1 {
			return nil, fmt.Errorf("datatree: operation document must contain exactly one operation")
		}
		annots, err := s.parseXMLAnnotations(group[0])
		if err != nil {
			return nil, err
		}
		kids, err := s.bindXML(childRefs(payloadSN.DataChildren(true)), group[0].kids)
		if err != nil {
			return nil, err
		}
		n := newNode(sn)
		n.kind = opNodeKind(sn)
		n.opPayload = payloadSN
		n.children = kids
		n.annots = annots
		return n, nil
	case sn.IsContainer():
		if err := requireSingleXML(sn, group); err != nil {
			return nil, err
		}
		if strings.TrimSpace(group[0].text) != "" {
			return nil, fmt.Errorf("datatree: XML container %q contains non-whitespace text", sn.Name())
		}
		annots, err := s.parseXMLAnnotations(group[0])
		if err != nil {
			return nil, err
		}
		kids, err := s.bindOpXML(opChildren(sn, state.op), group[0].kids, state)
		if err != nil {
			return nil, err
		}
		n := newNode(sn)
		n.kind = kindContainer
		n.children = kids
		n.annots = annots
		return n, nil
	case sn.IsList():
		n := newNode(sn)
		n.kind = kindList
		before := state.count
		var entryAnnots [][]annotation
		hasEntryAnnots := false
		for i, e := range group {
			if strings.TrimSpace(e.text) != "" {
				return nil, fmt.Errorf("datatree: XML list %q entry contains non-whitespace text", sn.Name())
			}
			annots, err := s.parseXMLAnnotations(e)
			if err != nil {
				return nil, err
			}
			kids, err := s.bindOpXML(opChildren(sn, state.op), e.kids, state)
			if err != nil {
				return nil, err
			}
			n.entries = append(n.entries, keysFirst(sn, kids))
			if len(annots) > 0 {
				if entryAnnots == nil {
					entryAnnots = make([][]annotation, len(group))
				}
				entryAnnots[i] = annots
				hasEntryAnnots = true
			}
		}
		if hasEntryAnnots {
			n.entryAnnots = entryAnnots
		}
		if state.count > before && len(n.entries) != 1 {
			return nil, fmt.Errorf("datatree: action or notification list ancestor must identify a single list entry")
		}
		sortSystemOrdered(sn, n)
		return n, nil
	default:
		return s.bindXMLNode(sn, group)
	}
}

func (d *defaulter) opRoots(nodes []*node) ([]*node, error) {
	for _, n := range nodes {
		if err := d.opNode(n); err != nil {
			return nil, err
		}
	}
	return nodes, nil
}

func (d *defaulter) opNode(n *node) error {
	if isOpNodeKind(n.kind) {
		filled, err := d.level(levelSchema(n.opPayload), n.children)
		if err != nil {
			return err
		}
		n.children = filled
		return nil
	}
	switch n.kind {
	case kindContainer:
		for _, c := range n.children {
			if err := d.opNode(c); err != nil {
				return err
			}
		}
	case kindList:
		for _, entry := range n.entries {
			for _, c := range entry {
				if err := d.opNode(c); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (v *validator) opNodes(parent *xnode, nodes []*node, path string) error {
	for _, dn := range nodes {
		childPath := path + "/" + dn.name
		switch dn.kind {
		case kindContainer:
			contNode := firstMatchingChildXNode(parent, dn.schema)
			if err := v.validateAnnotations(contNode, dn.annots, childPath); err != nil {
				return err
			}
			if err := v.opNodes(contNode, dn.children, childPath); err != nil {
				return err
			}
		case kindList:
			listNodes := matchingChildXNodes(parent, dn.schema)
			checkListKeys(dn.schema, dn, listNodes, childPath, v.out)
			for i, entry := range dn.entries {
				var listParent *xnode
				if i < len(listNodes) {
					listParent = listNodes[i]
				}
				entryPath := fmt.Sprintf("%s[%d]", childPath, i)
				if err := v.validateAnnotations(listParent, annotsAt(dn.entryAnnots, i), entryPath); err != nil {
					return err
				}
				if err := v.opNodes(listParent, entry, entryPath); err != nil {
					return err
				}
			}
		case kindLeafList:
			if dn.schema.RepresentsConfigurationData() {
				checkLeafListUnique(dn, matchingChildXNodes(parent, dn.schema), childPath, v.out)
			}
			fallthrough
		case kindLeaf:
			if err := v.leafValues(parent, dn.schema, dn, childPath); err != nil {
				return err
			}
		case kindAnyData, kindAnyXML:
			if err := v.validateAnnotations(firstMatchingChildXNode(parent, dn.schema), dn.annots, childPath); err != nil {
				return err
			}
		case kindRPC, kindAction, kindNotification:
			opXNode := firstMatchingChildXNode(parent, dn.schema)
			if err := v.validateAnnotations(opXNode, dn.annots, childPath); err != nil {
				return err
			}
			if err := v.level(opXNode, levelSchema(dn.opPayload), dn.children, childPath); err != nil {
				return err
			}
		}
	}
	return nil
}

func findOpXNode(n *xnode) *xnode {
	if n.isOp {
		return n
	}
	for _, k := range n.kids {
		if found := findOpXNode(k); found != nil {
			return found
		}
	}
	return nil
}
