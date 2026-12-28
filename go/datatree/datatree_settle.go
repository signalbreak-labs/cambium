// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import "slices"

// Some things can only be told from the whole tree: which member of a union a value
// belongs to (see datatree_union.go), and whether a default with a when condition is in
// use. Each of them can depend on others, in any order. So they are questions here, which
// settle answers each time the tree is complete: after parsing, before each validation,
// and to add defaults.
//
// An answer is only given if it is the same for everything that the questions which are
// still open can have as theirs. So the order in which they are looked at makes no
// difference. A question that has to wait knows for which others, and is tried again when
// one of them has changed. In the end, only questions are left that wait for each other in
// a circle, or for such a circle:
//   - For values, the nodes that they need are taken to exist. What only depends on the
//     circle is decided after it.
//   - RFC 7950 section 7.21.5 does not allow a circle of conditions. The defaults in it are
//     left out, and also those that wait for them.

// question is something that is open until the tree tells the answer: the value of a leaf,
// whether a default is in use, or whether one of many nodes passes a check.
type question struct {
	try       func() error // looks for the answer
	leaf      *xnode       // that has the value in question, or nil
	ofDefault bool         // it asks whether a default is in use
	done      bool

	waits  []*question // that were open when it was last tried
	asking []*question // that wait for this one, or have done so

	tried   bool
	changed bool // something that it waits for has changed since it was last tried
	queued  int  // number of times in the queue
	mark    int  // see dataView.keepWaits
}

// openValue is the value of a leaf that the tree has not decided yet.
type openValue struct {
	question
	readings []leafValue // that are still possible
	stored   *leafValue  // in the tree
}

// openDefault is a default of which it is not known whether it is in use.
type openDefault struct {
	question
	stored *leafValue // in the tree (leaves and leaf-lists)
	node   *node      // in the tree (absent non-presence containers)
}

// wait notes that the current result depends on q.
func (v *dataView) wait(q *question) { v.waits = append(v.waits, q) }

func (v *dataView) enqueue(q *question) {
	q.queued++
	v.queue = append(v.queue, q)
}

// notify makes the questions that wait for q go on.
func (v *dataView) notify(q *question) {
	for _, w := range q.asking {
		w.changed = true
		if w.queued == 0 {
			v.enqueue(w)
		}
	}
}

// finish notes that there is an answer to q.
func (v *dataView) finish(q *question) {
	q.done = true
	v.notify(q)
	q.waits, q.asking = nil, nil
}

// keepWaits stores what q waits for. One question can be there twice, and q can have
// waited for it before.
func (v *dataView) keepWaits(q *question, all []*question) {
	v.marks += 2
	known, now := v.marks-1, v.marks
	for _, w := range q.waits {
		w.mark = known
	}
	waits := make([]*question, 0, len(all))
	for _, w := range all {
		if w.mark != known && w.mark != now {
			w.asking = append(w.asking, q)
		}
		if w.mark != now {
			w.mark = now
			waits = append(waits, w)
		}
	}
	q.waits = waits
}

// run tries the questions in the queue, and then those that each result can help. The last
// one comes first, so before a question is tried again, all that it needs has been tried.
// The chain from one question to the next can be too long for recursion.
func (v *dataView) run() error {
	for len(v.queue) > 0 {
		q := v.queue[len(v.queue)-1]
		v.queue = v.queue[:len(v.queue)-1]
		q.queued--
		if q.done || q.tried && !q.changed {
			continue
		}
		q.tried, q.changed = true, false
		v.waits = v.waits[:0]
		if err := q.try(); err != nil {
			return err
		}
		if q.done {
			continue
		}
		v.keepWaits(q, v.waits)
		v.enqueue(q)
		for _, w := range q.waits {
			if !w.tried {
				v.enqueue(w)
			}
		}
	}
	return nil
}

// settle answers all questions about the nodes of the tree.
func (v *dataView) settle() error {
	for _, n := range v.open {
		v.enqueue(&n.open.question)
	}
	for _, n := range v.defaults {
		v.enqueue(&n.inUse.question)
	}
	if err := v.run(); err != nil {
		return err
	}
	if err := v.closeCircles(); err != nil {
		return err
	}
	for _, n := range v.defaults {
		if n.inUse != nil {
			v.closeDefault(n, false)
		}
	}
	if err := v.run(); err != nil {
		return err
	}
	return v.closeCircles()
}

// closeCircles decides the open values, except for those that wait for a default.
func (v *dataView) closeCircles() error {
	for {
		v.open = slices.DeleteFunc(v.open, func(n *xnode) bool { return n.open == nil })
		found, err := v.closeCirclesOf(v.open)
		if err != nil || !found {
			return err
		}
	}
}

// closeCirclesOf does the same for some leaves and what they wait for. It reports whether
// it has found a circle.
func (v *dataView) closeCirclesOf(open []*xnode) (bool, error) {
	circles := findCircles(open)
	for i, circle := range circles {
		if i > 0 {
			// The circles before this one can have changed it.
			if _, err := v.closeCirclesOf(circle); err != nil {
				return false, err
			}
			continue
		}
		// The nodes are taken to exist first, as that can decide what the keys mean.
		for _, n := range circle {
			open := n.open
			open.readings, open.changed = open.readings[:1], true
			v.notify(&open.question)
			v.enqueue(&open.question)
		}
		if err := v.run(); err != nil {
			return false, err
		}
		for _, n := range circle {
			if n.open != nil {
				v.close(n, n.open.readings[0].withFirstKeys())
			}
		}
		if err := v.run(); err != nil {
			return false, err
		}
	}
	return len(circles) > 0, nil
}

// close sets the value of an open leaf, in the view and in the tree.
func (v *dataView) close(n *xnode, value leafValue) {
	if value.details().readings == nil {
		value = value.withReadings(n.details().readings) // the next validation decides again
	}
	open := n.open
	*open.stored = value
	n.setValue(value)
	n.open = nil
	v.finish(&open.question)
}

// findCircles returns the leaves in open, and the open ones that they wait for, in groups
// of those that wait for each other in a circle. Each group only waits for the ones before
// it. Groups that wait for a default are left out. This is Tarjan's algorithm for strongly
// connected components, with a stack in place of recursion.
func findCircles(open []*xnode) [][]*xnode {
	type state struct {
		order, low int
		at         int // in pending
		next       int // of the waits to look at
		done       bool
		blocked    bool // it waits for a default
	}
	states := make(map[*question]*state, len(open))
	var groups [][]*xnode
	var path, pending []*question
	enter := func(q *question) {
		states[q] = &state{order: len(states), low: len(states), at: len(pending), blocked: q.ofDefault}
		path, pending = append(path, q), append(pending, q)
	}
	for _, n := range open {
		if n.open == nil || states[&n.open.question] != nil {
			continue
		}
		enter(&n.open.question)
		for len(path) > 0 {
			q := path[len(path)-1]
			s := states[q]
			if s.next < len(q.waits) {
				w := q.waits[s.next]
				s.next++
				switch other := states[w]; {
				case w.done:
				case other == nil:
					enter(w)
				case other.done:
					s.blocked = s.blocked || other.blocked
				default:
					s.low = min(s.low, other.order)
				}
				continue
			}
			path = path[:len(path)-1]
			if len(path) > 0 {
				parent := states[path[len(path)-1]]
				parent.low, parent.blocked = min(parent.low, s.low), parent.blocked || s.blocked
			}
			if s.low < s.order {
				continue
			}
			var group []*xnode
			for _, member := range pending[s.at:] {
				states[member].done, states[member].blocked = true, s.blocked
				if member.leaf != nil {
					group = append(group, member.leaf)
				}
			}
			pending = pending[:s.at]
			if group != nil && !s.blocked {
				groups = append(groups, group)
			}
		}
	}
	return groups
}
