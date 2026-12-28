// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"errors"
	"slices"
)

// A value in a union belongs to the first member type that accepts it (RFC 7950
// §9.12). A leafref or instance-identifier with require-instance true accepts it only
// if the tree has the node, so the text alone does not tell the member. Such a value
// keeps all that it can mean (valueDetails.readings), and settle selects one of them
// each time the tree is complete. The same goes for an instance-identifier with such a
// value in a key: the key means what it would mean in the entry that it selects. From
// then on, everything else uses the selected value only. The order in an ordered-by
// system list is an exception: it stays that of the first reading, as in libyang.

// settle decides the values in t that depend on other nodes of it.
func (t *Tree) settle() error {
	if !t.schema.unsettled {
		return nil
	}
	_, err := t.view(false)
	return err
}

// tryValue decides the value of an open leaf if it can.
func (v *dataView) tryValue(n *xnode) error {
	open := n.open
	left, err := v.read(n, open.readings)
	if err != nil {
		return err
	}
	if len(left) == 1 && !left[0].hasOpenKeys() {
		v.close(n, left[0])
		return nil
	}
	if len(left) < len(open.readings) || left[0].about != open.readings[0].about {
		open.readings = left
		v.notify(&open.question)
		open.changed = open.changed || slices.Contains(v.waits, &open.question)
	}
	return nil
}

// read returns the readings that a value in the leaf n can still have. It is a single
// one, without open keys, if nothing that is open makes a difference. n need not be in
// the tree.
func (v *dataView) read(n *xnode, readings []leafValue) ([]leafValue, error) {
	for start := len(v.waits); ; v.waits = v.waits[:start] {
		first, err := v.readKeys(readings[0])
		if err != nil {
			return nil, err
		}
		found := exists // the last one counts if no other does
		if len(readings) > 1 {
			keys := len(v.waits)
			if found, err = v.hasInstance(n, first, first.details().member); err != nil {
				return nil, err
			}
			if found != undecided {
				v.waits = v.waits[:keys]
			}
		}
		switch {
		case found == missing:
			readings = readings[1:]
			continue
		case found != undecided:
			readings = readings[:1]
		}
		if first.about != readings[0].about {
			readings = append([]leafValue{first}, readings[1:]...)
		}
		return readings, nil
	}
}

// existence tells whether the tree has a node, or whether two values are the same. min
// and max combine two of them.
type existence int

const (
	missing   existence = iota
	undecided           // it depends on something that is still open
	unknown             // it depends on a module that is not known, so it counts as exists
	exists
)

// hasInstance reports whether there is the instance that the type t demands for a
// value in the leaf n.
func (v *dataView) hasInstance(n *xnode, value leafValue, t *leafType) (existence, error) {
	if t.leafRef == nil {
		if !t.needsNode {
			return exists, nil
		}
		found, _, err := v.locate(v.root, value.details().path.nodes)
		return found, err
	}
	if t.leafRef.err == nil {
		target := t.target
		if value.details().textOnly {
			target = 0
		}
		found, err := v.refersTo(n, t.leafRef, value, target)
		if !errors.Is(err, errLeafRefPath) {
			return found, err
		}
	}
	return exists, nil // the path is not supported
}

// presence reports whether the tree has the node n, which can be a default (or
// inside an absent non-presence container) that is not in use.
func (v *dataView) presence(n *xnode) existence {
	for p := n; p != nil; p = p.parent {
		switch {
		case p.absent:
			return missing
		case p.inUse != nil:
			v.wait(&p.inUse.question)
			return undecided
		}
	}
	return exists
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

// matches reports whether the leaf n has the value, as same tells for two values.
func (v *dataView) matches(n *xnode, value leafValue, same func(a, b leafValue) (existence, error)) (existence, error) {
	return v.forValue(n, func(r leafValue) (existence, error) { return same(r, value) })
}

// forValue returns the result of a check for the value of the leaf n. It is missing if
// the tree does not have the leaf.
func (v *dataView) forValue(n *xnode, check func(leafValue) (existence, error)) (existence, error) {
	if n.absent {
		return missing, nil
	}
	is, err := v.forOpenValue(n, check)
	if err != nil || is == missing {
		return missing, err
	}
	return min(is, v.presence(n)), nil
}

// forOpenValue does the same whether or not the tree has the leaf.
func (v *dataView) forOpenValue(n *xnode, check func(leafValue) (existence, error)) (existence, error) {
	if n.open == nil {
		return check(n.leafValue)
	}
	start := len(v.waits)
	is, err := forAll(n.open.readings, check)
	if is == undecided {
		v.wait(&n.open.question)
	} else {
		v.waits = v.waits[:start]
	}
	return is, err
}

// forAll returns the result of a check for each of the readings. It is undecided if some
// of them pass and others do not.
func forAll(readings []leafValue, check func(leafValue) (existence, error)) (existence, error) {
	some, all := missing, exists
	for _, r := range readings {
		is, err := check(r)
		if err != nil {
			return missing, err
		}
		some, all = max(some, is), min(all, is)
	}
	if some != all && all < unknown {
		return undecided, nil
	}
	return all, nil
}

// sameText compares two values as a leafref does. Like libyang, it compares the
// canonical text only, not the member types of a union.
func (v *dataView) sameText(a, b leafValue) (existence, error) {
	p, q := a.details().path, b.details().path
	switch {
	case a.hasOpenKeys() || b.hasOpenKeys():
		return maybeSame(a, b), nil
	case a.text() == b.text():
		return exists, nil
	case p != nil && q != nil && (p.open || q.open):
		return v.samePath(p, q)
	}
	return missing, nil
}

// maybeSame compares two values of which one is still open.
func maybeSame(a, b leafValue) existence {
	if looseKey(a.text()) == looseKey(b.text()) {
		return undecided
	}
	return missing
}

// sameValue compares two values of one leaf or leaf-list. In a union the same text can
// be a value of two member types.
func (v *dataView) sameValue(a, b leafValue) (existence, error) {
	if a.details().member != b.details().member {
		return missing, nil
	}
	p, q := a.details().path, b.details().path
	if p == nil || q == nil || a.hasOpenKeys() || b.hasOpenKeys() {
		return v.sameText(a, b)
	}
	return v.samePath(p, q)
}

// allReadings returns all values that v can mean.
func (v leafValue) allReadings() []leafValue {
	if r := v.details().readings; r != nil {
		return r
	}
	return []leafValue{v}
}

// withReadings returns the same value with other readings.
func (v leafValue) withReadings(readings []leafValue) leafValue {
	about := *v.details()
	about.readings = readings
	return leafValue{val: v.val, about: &about}
}

// anyOf reports whether one of the nodes passes the check.
func (v *dataView) anyOf(nodes []*xnode, check func(*xnode) (existence, error)) (existence, error) {
	start, found := len(v.waits), missing
	for _, n := range nodes {
		before := len(v.waits)
		is, err := check(n)
		if err != nil {
			return missing, err
		}
		if is != undecided {
			v.waits = v.waits[:before]
		}
		if found = max(found, is); found > undecided {
			break
		}
	}
	if found != undecided {
		v.waits = v.waits[:start]
	}
	return found, nil
}

// answer tells whether one of many nodes passes a check. Many values can have the same
// question, so it is kept (see nodeSet.answers).
type answer struct {
	question
	found existence // for the nodes that are decided
	left  int       // number of nodes that are not
}

// newAnswer looks at all nodes. Each one that is not decided is a question of its own, as
// it would take too long to look at all of them each time that one has changed.
func (v *dataView) newAnswer(nodes []*xnode, check func(*xnode) (existence, error)) (*answer, error) {
	a := &answer{question: question{tried: true}}
	var waits []*question
	for _, n := range nodes {
		start := len(v.waits)
		is, err := check(n)
		if err != nil {
			return nil, err
		}
		if is == undecided {
			q := &question{tried: true}
			q.try = func() error {
				if a.done {
					q.done = true
					return nil
				}
				is, err := check(n)
				if err != nil || is == undecided {
					return err
				}
				v.finish(q)
				a.left--
				if a.found = max(a.found, is); a.found > undecided || a.left == 0 {
					v.finish(&a.question)
				}
				return nil
			}
			v.keepWaits(q, v.waits[start:])
			waits = append(waits, q)
			a.left++
		}
		v.waits = v.waits[:start]
		if is == undecided {
			continue
		}
		if a.found = max(a.found, is); a.found > undecided {
			break
		}
	}
	a.waits, a.done = waits, a.found > undecided || a.left == 0
	return a, nil
}
