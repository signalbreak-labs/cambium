// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import "github.com/signalbreak-labs/cambium/go/cambium"

// nodeSet has the nodes that a path without predicates selects: entries of lists, or
// leaves. It finds the ones with some value without a look at all others.
type nodeSet struct {
	nodes []*xnode
	by    map[nodeKey]*valueIndex // lookup cache, by the name of a leaf (see leafNamed)
}

// valueIndex finds nodes by the value of one of their leaves.
type valueIndex struct {
	leaf  nodeKey
	texts map[string]*nodeSet // by each text that the value can have
	paths []*xnode            // nodes with a path that can be the same as another text
}

// fewNodes is the size up to which it is not worth it to index a nodeSet.
const fewNodes = 8

// setStart tells which nodes a nodeSet has: those that the steps of a leafref up to
// step select below start, or else the instances of node there.
type setStart struct {
	start *xnode
	node  cambium.SchemaNodeRef
	step  *leafRefStep
}

// leafNamed returns the child of n with that name, n itself for no name, or nil.
func (n *xnode) leafNamed(name nodeKey) *xnode {
	if name == (nodeKey{}) {
		return n
	}
	if found := n.childrenNamed(name); len(found) > 0 {
		return found[0]
	}
	return nil
}

func (s *nodeSet) index(leaf nodeKey) *valueIndex {
	if x := s.by[leaf]; x != nil {
		return x
	}
	x := &valueIndex{leaf: leaf, texts: make(map[string]*nodeSet)}
	for i, n := range s.nodes {
		l := n.leafNamed(leaf)
		if l == nil {
			continue
		}
		open := false
		for v := range l.possible {
			open = open || v.hasOpenPath()
			found := x.texts[v.text()]
			switch {
			case found == nil:
				x.texts[v.text()] = &nodeSet{nodes: s.nodes[i : i+1 : i+1]}
			case found.nodes[len(found.nodes)-1] != n: // else two values have this text
				found.nodes = append(found.nodes, n)
			}
		}
		if open {
			x.paths = append(x.paths, n)
		}
	}
	if s.by == nil {
		s.by = make(map[nodeKey]*valueIndex)
	}
	s.by[leaf] = x
	return x
}

// with returns the nodes whose leaf has, or can have, the text. There can be others.
func (x *valueIndex) with(text string) *nodeSet {
	found := x.texts[text]
	if found == nil {
		return &nodeSet{}
	}
	for len(found.nodes) > 0 {
		l := found.nodes[0].leafNamed(x.leaf)
		if l.open != nil || l.text() == text {
			break
		}
		found.nodes = found.nodes[1:] // the tree has decided for another text since
	}
	return found
}

// having returns the nodes whose leaf has, or can have, one of the texts. There can be
// others.
func (s *nodeSet) having(leaf nodeKey, texts ...string) *nodeSet {
	switch {
	case len(s.nodes) <= fewNodes:
		return s
	case len(texts) == 1:
		return s.index(leaf).with(texts[0])
	}
	out := &nodeSet{}
	for _, text := range texts {
		out.nodes = append(out.nodes, s.index(leaf).with(text).nodes...)
	}
	return out
}
