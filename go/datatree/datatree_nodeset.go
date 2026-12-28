// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"iter"
	"math"
	"slices"
	"strings"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

// nodeSet has the nodes that a path without predicates selects: entries of lists, or
// leaves. It finds the ones with some values without a look at all others.
type nodeSet struct {
	nodes  []*xnode
	places []leafPlace // of the leaves that the nodes are looked up by

	// Lookup caches: the texts that leaves can have, for each place whether the type is
	// loose or any leaf is still conditional, the nodes by the texts of the leaves there
	// (see withTexts), and what is known about nodes that have the same ones.
	texts   *textSet
	loose   []bool
	inUse   []bool
	index   map[string]map[string][]*xnode
	answers map[string]*answer
}

// leafPlace tells where a leaf is for each node of a nodeSet: it has the name in the
// node that is so many levels up. No name stands for that node itself.
type leafPlace struct {
	up   int
	name nodeKey
}

func (p leafPlace) of(n *xnode) *xnode {
	for range p.up {
		n = n.parent
	}
	return n.leafNamed(p.name)
}

// fewNodes is the size up to which it is not worth it to index a nodeSet.
const fewNodes = 8

// setStart tells which nodes a nodeSet has: those that a leafref path selects from
// start, or else the instances of node there.
type setStart struct {
	start *xnode
	node  cambium.SchemaNodeRef
	path  *leafRefPath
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

// textSet has texts to look up. All of them can be other forms of the ones that the nodes
// have if loose is set, or the type of these is loose (see looseKey). num compares by
// XPath number() value instead of raw text.
type textSet struct {
	texts []string
	loose bool
	num   bool
}

// add adds what the texts of the values can be.
func (t *textSet) add(values iter.Seq[leafValue]) {
	for value := range values {
		t.texts = append(t.texts, value.text())
		t.loose = t.loose || value.hasOpenKeys()
	}
}

// textSet returns the set of the text of v.
func (v leafValue) textSet() *textSet {
	var t textSet
	t.add(slices.Values([]leafValue{v}))
	return &t
}

// withTexts returns the nodes that have, or can have, one of the texts at each place, in
// document order. There can be others: a place without a list of texts is left out, and
// also one with so many that to look up each of them is more work than to look at the
// nodes that have the texts at the other places.
func (v *dataView) withTexts(s *nodeSet, texts []*textSet) []*xnode {
	if s.loose == nil {
		for _, place := range s.places {
			s.loose = append(s.loose, v.isLoose(s.nodes, place))
		}
	}
	nodes, all := s.lookup(texts, fewNodes)
	if !all && len(nodes) > fewNodes {
		nodes, _ = s.lookup(texts, len(nodes))
	}
	return nodes
}

// childNodeSet returns the shared nodeSet for the child list or leaf-list
// instances of sn under parent.
func (v *dataView) childNodeSet(parent *xnode, sn cambium.SchemaNodeRef, nodes []*xnode) *nodeSet {
	key := setStart{start: parent, node: sn}
	if s, ok := v.sets[key]; ok {
		return s
	}
	s := &nodeSet{nodes: nodes, places: []leafPlace{{}}}
	if sn.IsList() {
		s.places = nil
		for _, k := range childRefs(sn.ListKeys()) {
			s.places = append(s.places, leafPlace{name: schemaNodeKey(k)})
		}
	}
	v.sets[key] = s
	return s
}

// ensurePlace returns the index of place in s.places, appending it and keeping
// the parallel lookup caches synchronized if absent.
func (s *nodeSet) ensurePlace(v *dataView, place leafPlace) int {
	if i := slices.Index(s.places, place); i >= 0 {
		return i
	}
	s.places = append(s.places, place)
	if s.loose != nil {
		s.loose = append(s.loose, v.isLoose(s.nodes, place))
	}
	if s.inUse != nil {
		s.inUse = append(s.inUse, v.hasInUse(s.nodes, place))
	}
	return len(s.places) - 1
}

// placeInUse reports whether any leaf at s.places[idx] still has an undecided
// default condition during filling.
func (s *nodeSet) placeInUse(v *dataView, idx int) bool {
	if !v.filling {
		return false
	}
	if s.inUse == nil {
		s.inUse = make([]bool, len(s.places))
		for i, place := range s.places {
			s.inUse[i] = v.hasInUse(s.nodes, place)
		}
	}
	return s.inUse[idx]
}

// lookup does the same with up to limit lookups. all reports whether no place with a list of
// texts is left out.
func (s *nodeSet) lookup(texts []*textSet, limit int) (nodes []*xnode, all bool) {
	used := make([]byte, len(texts))
	keys := []string{""}
	all = true
	for i, ts := range texts {
		if ts == nil || len(ts.texts)*len(keys) > limit {
			used[i], all = placeUnused, all && ts == nil
			continue
		}
		switch {
		case ts.num:
			used[i] = placeNum
		case ts.loose || s.loose[i]:
			used[i] = placeLoose
		default:
			used[i] = placeExact
		}
		next := make([]string, 0, len(ts.texts)*len(keys))
		for _, key := range keys {
			for _, text := range ts.texts {
				if k, ok := indexKey(key, text, used[i]); ok {
					next = append(next, k)
				}
			}
		}
		if len(next) == 0 {
			return nil, true
		}
		slices.Sort(next)
		keys = slices.Compact(next)
	}
	trimmed := used
	for len(trimmed) > 0 && trimmed[len(trimmed)-1] == placeUnused {
		trimmed = trimmed[:len(trimmed)-1]
	}
	if len(trimmed) == 0 {
		return s.nodes, all
	}
	index := s.index[string(trimmed)]
	if index == nil {
		index = make(map[string][]*xnode)
		for _, n := range s.nodes {
			for _, key := range s.indexKeys(n, trimmed) {
				index[key] = append(index[key], n)
			}
		}
		if s.index == nil {
			s.index = make(map[string]map[string][]*xnode)
		}
		s.index[string(trimmed)] = index
	}
	if len(keys) == 1 {
		return index[keys[0]], all
	}
	for _, key := range keys {
		nodes = append(nodes, index[key]...)
	}
	sortNodes(nodes)
	return slices.Compact(nodes), all // an open leaf can have two of the texts
}

// anyWith reports whether one of the nodes passes the check, which needs one of the texts
// at each place (see withTexts). about returns a text that tells apart all checks for one
// nodeSet.
func (v *dataView) anyWith(s *nodeSet, texts []*textSet, about func() string, check func(*xnode) (existence, error)) (existence, error) {
	nodes := v.withTexts(s, texts)
	if len(nodes) <= fewNodes {
		return v.anyOf(nodes, check)
	}
	key := about()
	a := s.answers[key]
	if a == nil {
		var err error
		if a, err = v.newAnswer(nodes, check); err != nil {
			return missing, err
		}
		if s.answers == nil {
			s.answers = make(map[string]*answer)
		}
		s.answers[key] = a
	}
	if !a.done {
		v.wait(&a.question)
		return undecided, nil
	}
	return a.found, nil
}

// How an index uses a place.
const (
	placeUnused = '-'
	placeExact  = '='
	placeLoose  = '~' // see looseKey
	placeNum    = '#' // compare by XPath number()
)

// indexKeys returns the keys of n in an index that has the used places. There are more
// than one if the text of an open value is not known yet.
func (s *nodeSet) indexKeys(n *xnode, used []byte) []string {
	keys := []string{""}
	for i, mode := range used {
		if mode == placeUnused {
			continue
		}
		l := s.places[i].of(n)
		if l == nil || l.absent {
			return nil
		}
		if l.open == nil { // the usual case
			if mode != placeNum {
				for j := range keys {
					keys[j], _ = indexKey(keys[j], l.text(), mode)
				}
				continue
			}
			var next []string
			for _, key := range keys {
				if k, ok := indexKey(key, l.text(), mode); ok {
					next = append(next, k)
				}
			}
			if len(next) == 0 {
				return nil
			}
			keys = next
			continue
		}
		var next []string
		for _, key := range keys {
			for value := range l.possible {
				if k, ok := indexKey(key, value.text(), mode); ok && !slices.Contains(next, k) {
					next = append(next, k)
				}
			}
		}
		if len(next) == 0 {
			return nil
		}
		keys = next
	}
	return keys
}

// hasInUse reports whether any leaf at place still has an undecided default
// condition during filling.
func (v *dataView) hasInUse(nodes []*xnode, place leafPlace) bool {
	if !v.filling {
		return false
	}
	for _, n := range nodes {
		if l := place.of(n); l != nil && l.inUse != nil {
			return true
		}
	}
	return false
}

// isLoose reports whether the leaves at a place of the nodes are of a loose type. All
// of them have one schema node.
func (v *dataView) isLoose(nodes []*xnode, place leafPlace) bool {
	for _, n := range nodes {
		if l := place.of(n); l != nil {
			return v.schema.leafType(l.schema).loose
		}
	}
	return false
}

func indexKey(before, text string, mode byte) (string, bool) {
	switch mode {
	case placeLoose:
		// Two different texts are only one value if both are paths, not if they look like the
		// name of an identity or a number.
		if len(text) > 0 && (text[0] == '/' || (text[0] <= ' ' && strings.HasPrefix(strings.TrimSpace(text), "/"))) {
			text = looseKey(text)
		}
	case placeNum:
		n := parseXPathNumber(text)
		if math.IsNaN(n) {
			return "", false
		}
		text = formatXPathNumber(n)
	}
	return before + text + "\x00", true
}

// leafTexts returns the texts that the leaves can have.
func (s *nodeSet) leafTexts() *textSet {
	if s.texts == nil {
		s.texts = &textSet{}
		for _, l := range s.nodes {
			if !l.absent {
				s.texts.add(l.possible)
			}
		}
		slices.Sort(s.texts.texts)
		s.texts.texts = slices.Compact(s.texts.texts)
	}
	return s.texts
}
