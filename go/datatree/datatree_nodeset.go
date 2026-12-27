// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"iter"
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
	// loose, the nodes by the texts of the leaves there (see withTexts), and what is known
	// about nodes that have the same ones.
	texts   *textSet
	loose   []bool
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
// have if loose is set, or the type of these is loose (see looseKey).
type textSet struct {
	texts []string
	loose bool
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
		used[i] = placeExact
		if ts.loose || s.loose[i] {
			used[i] = placeLoose
		}
		next := make([]string, 0, len(ts.texts)*len(keys))
		for _, key := range keys {
			for _, text := range ts.texts {
				next = append(next, indexKey(key, text, used[i] == placeLoose))
			}
		}
		slices.Sort(next)
		keys = slices.Compact(next)
	}
	index := s.index[string(used)]
	if index == nil {
		index = make(map[string][]*xnode)
		for _, n := range s.nodes {
			for _, key := range s.indexKeys(n, used) {
				index[key] = append(index[key], n)
			}
		}
		if s.index == nil {
			s.index = make(map[string]map[string][]*xnode)
		}
		s.index[string(used)] = index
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
)

// indexKeys returns the keys of n in an index that has the used places. There are more
// than one if the text of an open value is not known yet.
func (s *nodeSet) indexKeys(n *xnode, used []byte) []string {
	keys := []string{""}
	for i, place := range s.places {
		if used[i] == placeUnused {
			continue
		}
		l := place.of(n)
		if l == nil {
			return nil
		}
		if l.open == nil { // the usual case
			for j := range keys {
				keys[j] = indexKey(keys[j], l.text(), used[i] == placeLoose)
			}
			continue
		}
		var next []string
		for _, key := range keys {
			for value := range l.possible {
				if key := indexKey(key, value.text(), used[i] == placeLoose); !slices.Contains(next, key) {
					next = append(next, key)
				}
			}
		}
		keys = next
	}
	return keys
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

func indexKey(before, text string, loose bool) string {
	// Two different texts are only one value if both are paths, not if they look like the
	// name of an identity or a number.
	if loose && strings.HasPrefix(text, "/") {
		text = looseKey(text)
	}
	return before + text + "\x00"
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
