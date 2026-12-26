// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

// Leafref instance-existence checking (O8 slice 4a). When a leaf's type is a
// leafref with require-instance true, its value must equal some value of the
// leaf(s) the leafref path points at, within the same data tree.
//
// For a leaf with a leafref type, only ValidateWithOptions evaluates a path with
// list-key predicates. The value of a union needs the result to find its member (see
// Tree.settle), so there Parse, ApplyDefaults, and Validate evaluate such a path too.

// leafRef is a leafref that needs an instance. All instances of its effective schema
// node share it. The data context and current() still belong to the individual
// referring instance.
type leafRef struct {
	text string // of the path
	path leafRefPath
	err  error // why the path cannot be evaluated
}

// leafRefPath leads from a leaf to other ones.
type leafRefPath struct {
	up    int // levels from the leaf to the start of the steps, or -1 for the root
	steps []leafRefStep
}

type leafRefStep struct {
	name nodeKey
	keys []leafRefKey
}

// leafRefKey is a predicate: the key has the value of a leaf that the path selects.
type leafRefKey struct {
	name  nodeKey
	value leafRefPath
}

var errLeafRefPath = errors.New("unsupported leafref path")

// newLeafRef returns the leafref of a leaf in module m, or nil if it needs no
// instance.
//
// RFC 7950 section 6.4.1: prefixes resolve through the imports of the module that
// wrote the path, while an unprefixed name belongs to the module of the current node
// (where a grouping is used or a typedef referenced).
func newLeafRef(lr cambium.ResolvedLeafRef, m cambium.Module) *leafRef {
	text, ok := lr.Path()
	if !ok || !lr.RequireInstance() {
		return nil
	}
	ref := &leafRef{text: text}
	if ref.hasPredicates() {
		ref.path, ref.err = compileLeafRef(lr, text, m)
	} else if ref.path = splitLeafRef(lr, text, m); ref.path.steps == nil {
		ref.err = errLeafRefPath
	}
	return ref
}

func (r *leafRef) hasPredicates() bool { return strings.Contains(r.text, "[") }

// splitLeafRef returns a path in the name-step subset. It has no steps if it is
// outside of that.
func splitLeafRef(lr cambium.ResolvedLeafRef, text string, m cambium.Module) leafRefPath {
	source := lr.SourceModule()
	if source.Name() == "" {
		source = m
	}
	rest := strings.TrimSpace(text)
	if strings.ContainsAny(rest, "()") {
		return leafRefPath{}
	}
	path := leafRefPath{up: -1}
	if !strings.HasPrefix(rest, "/") {
		for path.up = 0; strings.HasPrefix(rest, "../"); path.up++ {
			rest = rest[len("../"):]
		}
		if path.up == 0 {
			return leafRefPath{} // descendant-of-leaf path: nothing to match
		}
	}
	for s := range strings.SplitSeq(rest, "/") {
		if s == "" {
			continue
		}
		mod := m
		if i := strings.LastIndex(s, ":"); i >= 0 {
			var ok bool
			mod, ok = source.ResolvePrefix(s[:i])
			if !ok {
				return leafRefPath{}
			}
			s = s[i+1:]
		}
		if s == "" {
			return leafRefPath{}
		}
		path.steps = append(path.steps, leafRefStep{name: nodeKey{module: mod.Name(), name: s}})
	}
	return path
}

// compileLeafRef returns a path that can have key predicates. The complete path is
// checked here, so an unsupported predicate is not mistaken for a missing target where
// the data at an earlier step is absent.
func compileLeafRef(lr cambium.ResolvedLeafRef, text string, m cambium.Module) (leafRefPath, error) {
	target, ok := lr.Target()
	if !ok {
		return leafRefPath{}, errors.New("leafref path has no target")
	}
	if ti, _ := target.LeafType(); ti.Base() == cambium.BaseTypeLeafRef {
		if _, err := cambium.ResolveLeafrefChain(target); err != nil {
			return leafRefPath{}, err
		}
	}
	ast, err := parseXPath(text)
	if err != nil {
		return leafRefPath{}, err
	}
	loc, ok := ast.(*xLocation)
	if !ok {
		return leafRefPath{}, fmt.Errorf("expected a location path")
	}
	if loc.start != nil {
		return leafRefPath{}, fmt.Errorf("unsupported path start %s", loc.start)
	}
	path, err := compileLeafRefSteps(lr, loc.steps, m, true)
	if err != nil {
		return leafRefPath{}, err
	}
	if loc.abs {
		if path.up > 0 {
			return leafRefPath{}, fmt.Errorf("unsupported leafref step %s", loc.steps[0])
		}
		path.up = -1
	}
	nodes := append(target.DataAncestors(), target)
	if len(path.steps) == 0 || len(path.steps) > len(nodes) {
		return leafRefPath{}, fmt.Errorf("unexpected schema target %s", target.Path())
	}
	nodes = nodes[len(nodes)-len(path.steps):]
	for i, step := range path.steps {
		if schemaNodeKey(nodes[i]) != step.name || i+1 == len(nodes) && step.keys != nil {
			return leafRefPath{}, fmt.Errorf("unexpected schema target %s", target.Path())
		}
	}
	return path, nil
}

// compileLeafRefSteps accepts parent steps followed by named child steps. Only
// the main target path may contain key predicates (RFC 7950 section 9.9.2).
func compileLeafRefSteps(lr cambium.ResolvedLeafRef, steps []*xStep, m cambium.Module, allowPredicates bool) (leafRefPath, error) {
	var path leafRefPath
	for _, step := range steps {
		if step.axis == "parent" && path.steps == nil {
			path.up++
			continue
		}
		if step.axis != "child" || step.test == "*" || step.test == "node()" {
			return path, fmt.Errorf("unsupported leafref step %s", step)
		}
		compiled := leafRefStep{name: nodeKey{module: m.Name(), name: step.test}}
		if prefix, name, qualified := strings.Cut(step.test, ":"); qualified {
			mod, ok := lr.ResolvePathPrefix(prefix)
			if !ok {
				return path, fmt.Errorf("unknown leafref prefix %q", prefix)
			}
			compiled.name = nodeKey{module: mod.Name(), name: name}
		}
		for _, pred := range step.preds {
			eq, ok := pred.(*xBinary)
			if !allowPredicates || !ok || eq.op != "=" {
				return path, fmt.Errorf("unsupported leafref predicate %s", pred)
			}
			key, leftOK := eq.lhs.(*xLocation)
			rhs, rightOK := eq.rhs.(*xLocation)
			if !leftOK || key.abs || key.start != nil || !rightOK {
				return path, fmt.Errorf("unsupported leafref predicate %s", pred)
			}
			fn, ok := rhs.start.(*xCall)
			if !ok || fn.name != "current" || len(fn.args) != 0 {
				return path, fmt.Errorf("expected current() in leafref predicate %s", pred)
			}
			left, err := compileLeafRefSteps(lr, key.steps, m, false)
			if err != nil {
				return path, err
			}
			right, err := compileLeafRefSteps(lr, rhs.steps, m, false)
			if err != nil {
				return path, err
			}
			if left.up != 0 || len(left.steps) != 1 || right.up == 0 || right.steps == nil {
				return path, fmt.Errorf("unsupported leafref predicate %s", pred)
			}
			compiled.keys = append(compiled.keys, leafRefKey{name: left.steps[0].name, value: right})
		}
		path.steps = append(path.steps, compiled)
	}
	return path, nil
}

// refersTo reports whether the value of the leaf n is, or may be, that of a node
// that ref can refer to. n need not be in the tree.
func (v *dataView) refersTo(n *xnode, ref *leafRef, value leafValue) (existence, error) {
	if ref.err != nil {
		return missing, ref.err
	}
	start := v.leafRefStart(n, ref.path)
	if start == nil {
		return missing, errLeafRefPath
	}
	return v.refersBelow(n, start, ref.path.steps, value)
}

// leafRefStart returns the node where the steps of a path from the leaf n start.
func (v *dataView) leafRefStart(n *xnode, path leafRefPath) *xnode {
	if path.up < 0 {
		return v.root
	}
	for i := 0; i < path.up && n != nil; i++ {
		n = n.parent
	}
	return n
}

// refersBelow does the same as refersTo for the steps below start.
func (v *dataView) refersBelow(n, start *xnode, steps []leafRefStep, value leafValue) (existence, error) {
	keyed := slices.IndexFunc(steps, func(s leafRefStep) bool { return s.keys != nil })
	if keyed < 0 {
		targets, err := v.selected(start, steps)
		if err != nil {
			return missing, err
		}
		if len(targets.nodes) > 0 && !targets.nodes[0].leaf {
			return missing, errLeafRefPath
		}
		return v.hasValue(targets, value)
	}
	entries, err := v.selected(start, steps[:keyed+1])
	if err != nil {
		return missing, err
	}
	keys := steps[keyed].keys
	allowed := make([][]*xnode, len(keys))
	for i, key := range keys {
		if allowed[i], err = v.leafRefKeyLeaves(n, key); err != nil {
			return missing, err
		}
		var texts []string
		for _, l := range allowed[i] {
			texts = appendTexts(texts, l.possible)
		}
		entries = entries.having(key.name, texts...)
	}
	found := missing
	for _, entry := range entries.nodes {
		selected := exists
		for i, key := range keys {
			l := entry.leafNamed(key.name)
			if l == nil {
				selected = missing
				break
			}
			if err := v.decide(l); err != nil {
				return missing, err
			}
			equal := missing
			for _, a := range allowed[i] {
				equal = max(equal, sameText(l, a))
			}
			selected = min(selected, equal)
		}
		if selected == missing {
			continue
		}
		below, err := v.refersBelow(n, entry, steps[keyed+1:], value)
		if err != nil {
			return missing, err
		}
		if found = max(found, min(selected, below)); found == exists {
			break
		}
	}
	return found, nil
}

// leafRefKeyLeaves returns the leaves with the values that a predicate allows for the
// referring leaf n.
func (v *dataView) leafRefKeyLeaves(n *xnode, key leafRefKey) ([]*xnode, error) {
	start := v.leafRefStart(n, key.value)
	if start == nil {
		return nil, errLeafRefPath
	}
	leaves, err := appendSelected(nil, start, key.value.steps)
	if err != nil {
		return nil, err
	}
	for _, l := range leaves {
		if !l.leaf {
			return nil, errLeafRefPath
		}
		if err := v.decide(l); err != nil {
			return nil, err
		}
	}
	return leaves, nil
}

// hasValue reports whether one of the leaves has the value. Like libyang, it compares
// the canonical text only, not the member types of a union.
func (v *dataView) hasValue(leaves *nodeSet, value leafValue) (existence, error) {
	text := value.text()
	equal := func(r leafValue) (bool, error) {
		if r.text() == text {
			return true, nil
		}
		p, q := value.details().path, r.details().path
		if p == nil || q == nil || !p.open && !q.open {
			return false, nil
		}
		same, known, err := p.same(q)
		return same || !known, err
	}
	search := [][]*xnode{leaves.nodes}
	if len(leaves.nodes) > fewNodes {
		index := leaves.index(nodeKey{})
		search = [][]*xnode{index.with(text).nodes, index.paths}
		if value.hasOpenPath() {
			search[1] = leaves.nodes
		}
	}
	found := missing
	for _, nodes := range search {
		for _, n := range nodes {
			is, err := v.whether(n, equal)
			if err != nil {
				return missing, err
			}
			if found = max(found, is); found == exists {
				return found, nil
			}
		}
	}
	return found, nil
}

// selected returns the nodes that the steps select below start, whatever their
// predicates are.
func (v *dataView) selected(start *xnode, steps []leafRefStep) (*nodeSet, error) {
	key := setStart{start: start, step: &steps[len(steps)-1]}
	if s, ok := v.sets[key]; ok {
		return s, nil
	}
	nodes, err := appendSelected(nil, start, steps)
	if err != nil {
		return nil, err
	}
	s := &nodeSet{nodes: nodes}
	v.sets[key] = s
	return s, nil
}

func appendSelected(out []*xnode, n *xnode, steps []leafRefStep) ([]*xnode, error) {
	if n.leaf {
		return nil, errLeafRefPath // before the end of the path
	}
	found := n.childrenNamed(steps[0].name)
	if len(steps) == 1 {
		return append(out, found...), nil
	}
	for _, k := range found {
		var err error
		if out, err = appendSelected(out, k, steps[1:]); err != nil {
			return nil, err
		}
	}
	return out, nil
}
