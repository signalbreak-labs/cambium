// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"bytes"
	"strings"
)

// Node is a read-only view of one data node in a Tree. Accessors preserve the
// tree's order (children and list entries are returned in serialization order:
// schema declaration order, keys first), so callers never see map iteration.
type Node struct {
	n *node
}

func wrapNodes(ns []*node) []Node {
	out := make([]Node, len(ns))
	for i, n := range ns {
		out[i] = Node{n: n}
	}
	return out
}

// RootNodes returns the top-level data nodes in schema declaration order; in a
// tree from ParseModules, grouped by module in module-name order.
func (t *Tree) RootNodes() []Node {
	return wrapNodes(t.roots)
}

// Name is the node's schema-local name.
func (nd Node) Name() string { return nd.n.name }

// Module is the name of the module that defines this node.
func (nd Node) Module() string { return nd.n.module }

// IsLeaf reports whether the node is a leaf.
func (nd Node) IsLeaf() bool { return nd.n.kind == kindLeaf }

// IsLeafList reports whether the node is a leaf-list.
func (nd Node) IsLeafList() bool { return nd.n.kind == kindLeafList }

// IsContainer reports whether the node is a container.
func (nd Node) IsContainer() bool { return nd.n.kind == kindContainer }

// IsList reports whether the node is a list.
func (nd Node) IsList() bool { return nd.n.kind == kindList }

// IsAnyData reports whether the node is anydata.
func (nd Node) IsAnyData() bool { return nd.n.kind == kindAnyData }

// IsAnyXML reports whether the node is anyxml.
func (nd Node) IsAnyXML() bool { return nd.n.kind == kindAnyXML }

// IsRPC reports whether the node is an RPC operation node.
func (nd Node) IsRPC() bool { return nd.n.kind == kindRPC }

// IsAction reports whether the node is a YANG 1.1 action node.
func (nd Node) IsAction() bool { return nd.n.kind == kindAction }

// IsNotification reports whether the node is a notification node.
func (nd Node) IsNotification() bool { return nd.n.kind == kindNotification }

// AnyValue returns an anydata/anyxml node's opaque content in its source
// representation (compact JSON for JSON_IETF-parsed nodes, inner XML or text
// for XML-parsed nodes), and false if the node is neither anydata nor anyxml.
func (nd Node) AnyValue() (string, bool) {
	if nd.n.kind != kindAnyData && nd.n.kind != kindAnyXML {
		return "", false
	}
	if nd.n.any == nil {
		return "", true
	}
	if len(nd.n.any.rawJSON) > 0 {
		return string(nd.n.any.rawJSON), true
	}
	switch nd.n.any.kind {
	case opaqueString:
		return nd.n.any.text, true
	case opaqueObject, opaqueMixed:
		var b bytes.Buffer
		if err := writeOpaqueInnerXML(&b, nil, nd.n.name, nd.n.any, nd.n.namespace); err != nil {
			return "", false
		}
		return b.String(), true
	default:
		return "", true
	}
}

// Value returns a leaf's format-neutral typed value, and false if the node is
// not a leaf. Invalid values parsed for deferred Validate reporting return
// (v, true) with v.Kind() == ValueKindNone and v.IsValid() == false.
func (nd Node) Value() (Value, bool) {
	if nd.n.kind != kindLeaf {
		return Value{}, false
	}
	return nd.n.value.val, true
}

// Values returns a leaf-list's format-neutral typed values in order (canonical
// value order for an ordered-by system configuration leaf-list, input order
// otherwise), or nil if the node is not a leaf-list.
func (nd Node) Values() []Value {
	if nd.n.kind != kindLeafList {
		return nil
	}
	out := make([]Value, len(nd.n.values))
	for i, v := range nd.n.values {
		out[i] = v.val
	}
	return out
}

// LeafValue returns a leaf's value as its JSON_IETF token, in canonical form
// whatever format it was parsed from (e.g. `"hi"`, `7`, `true`, or `"45.5"` for
// a decimal64 written 45.50), and false if the node is not a leaf. Prefer
// Value() for format-neutral typed access. A value that is invalid for its type
// is kept as written. If a union has a leafref or instance-identifier that needs
// an instance, the form is that of the member which accepts the value in the
// tree as it was last parsed, validated or given defaults.
func (nd Node) LeafValue() (string, bool) {
	if nd.n.kind != kindLeaf {
		return "", false
	}
	return string(encodeLeafJSON(nd.n.value, nd.n.schema)), true
}

// LeafListValues returns a leaf-list's values in order (canonical value order
// for an ordered-by system configuration leaf-list, input order otherwise),
// each as its JSON_IETF token like LeafValue; nil if the node is not a
// leaf-list. Prefer Values() for format-neutral typed access.
func (nd Node) LeafListValues() []string {
	if nd.n.kind != kindLeafList {
		return nil
	}
	out := make([]string, len(nd.n.values))
	for i, v := range nd.n.values {
		out[i] = string(encodeLeafJSON(v, nd.n.schema))
	}
	return out
}

// Children returns a container or operation node's child nodes in declaration
// order; nil for other node kinds.
func (nd Node) Children() []Node {
	switch nd.n.kind {
	case kindContainer, kindRPC, kindAction, kindNotification:
		return wrapNodes(nd.n.children)
	default:
		return nil
	}
}

// Entries returns a list's entries in order (canonical key order for an
// ordered-by system configuration list, input order otherwise); each entry is
// its child nodes with keys first. nil if the node is not a list.
func (nd Node) Entries() [][]Node {
	if nd.n.kind != kindList {
		return nil
	}
	out := make([][]Node, len(nd.n.entries))
	for i, e := range nd.n.entries {
		out[i] = wrapNodes(e)
	}
	return out
}

// Annotations returns a defensive copy of the RFC 7952 metadata annotations
// attached directly to this node (leaf, container, anydata, anyxml, or
// operation node), or nil if none are present.
func (nd Node) Annotations() []Annotation {
	return wrapAnnotations(nd.n.annots)
}

// LeafListAnnotations returns a defensive copy of per-element RFC 7952 metadata
// annotations in element order for a leaf-list node, or nil if no element has
// annotations.
func (nd Node) LeafListAnnotations() [][]Annotation {
	if nd.n.kind != kindLeafList {
		return nil
	}
	return wrapAnnotationGroups(nd.n.valueAnnots, len(nd.n.values))
}

// EntryAnnotations returns a defensive copy of per-entry RFC 7952 metadata
// annotations in entry order for a list node, or nil if no entry has
// annotations.
func (nd Node) EntryAnnotations() [][]Annotation {
	if nd.n.kind != kindList {
		return nil
	}
	return wrapAnnotationGroups(nd.n.entryAnnots, len(nd.n.entries))
}

// Find returns the node at a slash-separated path of container/leaf names, e.g.
// "/c/z" or "c/z" (a leading slash is optional). It descends containers only;
// lists are not indexed (a list segment yields false). The lookup is by name; a
// name index per level is built on demand and is never the traversal source.
func (t *Tree) Find(path string) (Node, bool) {
	segments := splitPath(path)
	if len(segments) == 0 {
		return Node{}, false
	}
	level := t.roots
	for i, seg := range segments {
		match := findByName(level, seg)
		if match == nil {
			return Node{}, false
		}
		if i == len(segments)-1 {
			return Node{n: match}, true
		}
		switch match.kind {
		case kindContainer, kindRPC, kindAction, kindNotification:
			level = match.children
		default:
			return Node{}, false // cannot descend into a non-container mid-path
		}
	}
	return Node{}, false
}

func splitPath(path string) []string {
	var out []string
	for _, seg := range strings.Split(path, "/") {
		if seg != "" {
			out = append(out, seg)
		}
	}
	return out
}

func findByName(nodes []*node, name string) *node {
	for _, n := range nodes {
		if n.name == name {
			return n
		}
	}
	return nil
}
