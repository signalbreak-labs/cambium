// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"iter"
	"slices"
)

// A value in a union belongs to the first member type that accepts it (RFC 7950
// §9.12). A leafref or instance-identifier with require-instance true accepts it only
// if the tree has the node, so the text alone does not tell the member. Such a value
// keeps all that it can mean (valueDetails.readings), and settle selects one of them
// each time the tree is complete: after parsing, after defaults have been added, and
// before each validation. Its order in an ordered-by system list stays that of the
// first reading, as in libyang.
//
// The node that a value needs can have such a value itself. The result must not depend
// on which of the two is looked at first, so nothing is decided from a value that is
// still open. Values that depend on each other in a circle stay open. For them, the
// node is taken to exist.

// settle decides the values in t that depend on other nodes of it.
func (t *Tree) settle() error {
	if !t.schema.unsettled {
		return nil
	}
	_, err := t.view()
	return err
}

// openValue is the value of a leaf that the tree has not decided yet.
type openValue struct {
	readings []leafValue // that are still possible
	stored   *leafValue  // in the tree
	pass     int         // that has tried to decide it
}

// maxSettleDepth limits the recursion. The next pass goes on from there.
const maxSettleDepth = 1000

// settle decides the values of the leaves in open.
func (v *dataView) settle(open []*xnode) error {
	for v.progress = true; v.progress; {
		v.progress = false
		v.pass++
		for _, n := range open {
			if err := v.decide(n); err != nil {
				return err
			}
		}
		open = slices.DeleteFunc(open, func(n *xnode) bool { return n.open == nil })
	}
	for _, n := range open {
		n.close(n.open.readings[0])
	}
	return nil
}

// decide decides the value of the leaf n, in the view and in the tree, if it can.
func (v *dataView) decide(n *xnode) error {
	if n.open == nil || n.open.pass == v.pass || v.depth == maxSettleDepth {
		return nil
	}
	n.open.pass = v.pass // before the nodes that n needs, which can need n
	v.depth++
	left, err := v.readings(n, n.open.readings)
	v.depth--
	if err != nil {
		return err
	}
	v.progress = v.progress || len(left) < len(n.open.readings)
	n.open.readings = left
	if len(left) == 1 {
		n.close(left[0])
	}
	return nil
}

func (n *xnode) close(value leafValue) {
	*n.open.stored = value
	n.setValue(value)
	n.open = nil
}

// possible yields the values that the leaf n can still have.
func (n *xnode) possible(yield func(leafValue) bool) {
	if n.open == nil {
		yield(n.leafValue)
		return
	}
	for _, r := range n.open.readings {
		if !yield(r) {
			return
		}
	}
}

// readings returns the readings that a value in the leaf n can still have. It is a
// single one if no open value makes a difference. n need not be in the tree.
func (v *dataView) readings(n *xnode, readings []leafValue) ([]leafValue, error) {
	for len(readings) > 1 {
		found, err := v.hasInstance(n, readings[0])
		switch {
		case err != nil:
			return nil, err
		case found == exists:
			return readings[:1], nil
		case found == undecided:
			return readings, nil
		}
		readings = readings[1:]
	}
	return readings, nil
}

// existence tells whether the tree has a node. min and max combine two of them.
type existence int

const (
	missing   existence = iota
	undecided           // it depends on a value that is still open
	exists              // or can exist, for a path that is not supported or not known
)

func existsIf(found bool) existence {
	if found {
		return exists
	}
	return missing
}

// hasInstance reports whether there is the instance that the member type of a value in
// the leaf n needs.
func (v *dataView) hasInstance(n *xnode, value leafValue) (existence, error) {
	about := value.details()
	if about.member.leafRef == nil {
		return v.instanceExists(about.path)
	}
	switch found, err := v.refersTo(n, about.member.leafRef, value); {
	case err == nil || isMatcherError(err):
		return found, err
	default:
		return exists, nil // the path is not supported
	}
}

// whether reports whether the test holds for the value of the leaf n.
func (v *dataView) whether(n *xnode, test func(leafValue) (bool, error)) (existence, error) {
	if err := v.decide(n); err != nil {
		return missing, err
	}
	some, all := false, true
	for r := range n.possible {
		holds, err := test(r)
		if err != nil {
			return missing, err
		}
		some, all = some || holds, all && holds
	}
	if some && !all {
		return undecided, nil
	}
	return existsIf(all), nil
}

// sameText reports whether the values of two leaves have the same text.
func sameText(a, b *xnode) existence {
	some, all := false, true
	for v := range a.possible {
		for w := range b.possible {
			same := v.text() == w.text()
			some, all = some || same, all && same
		}
	}
	if some && !all {
		return undecided
	}
	return existsIf(all)
}

// appendTexts appends the texts that a value with these readings can have, each once.
func appendTexts(texts []string, readings iter.Seq[leafValue]) []string {
	first := len(texts)
	for r := range readings {
		if text := r.text(); !slices.Contains(texts[first:], text) {
			texts = append(texts, text)
		}
	}
	return texts
}

// allReadings returns the values that a key in a path can have, whatever the tree is.
func (v leafValue) allReadings() []leafValue {
	if r := v.details().readings; r != nil {
		return r
	}
	return []leafValue{v}
}

// readsAlike reports whether all readings have the same text.
func (v leafValue) readsAlike() bool {
	return !slices.ContainsFunc(v.details().readings, func(r leafValue) bool { return r.text() != v.text() })
}

// hasOpenPath reports whether v is a path that can be the same as one with another text.
func (v leafValue) hasOpenPath() bool {
	path := v.details().path
	return path != nil && path.open
}

// sameReadings does the same as same for the values of a key in two paths. known is
// also false if the tree decides whether they are the same.
func (v leafValue) sameReadings(w leafValue) (equal, known bool, err error) {
	if v.details().readings == nil && w.details().readings == nil {
		return v.same(w)
	}
	a, b := v.allReadings(), w.allReadings()
	some, all := false, len(a) == len(b)
	for _, r := range a {
		found := false
		for _, q := range b {
			equal, known, err := r.same(q)
			if err != nil {
				return false, false, err
			}
			some = some || equal || !known
			found = found || equal && known
		}
		all = all && found
	}
	return all, all || !some, nil
}
