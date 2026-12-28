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

// leafRef is a compiled leafref path. All instances of its effective schema
// node share it. The data context and current() still belong to the individual
// referring instance.
type leafRef struct {
	text       string // of the path
	path       leafRefPath
	keys       []leafRefKey // the predicates in the path
	places     []leafPlace  // of the keys, and of the leaf that the path leads to
	xpathAST   xExpr        // set for deref(...) leafref paths
	prefixes   cambium.PrefixScope
	unprefixed cambium.Module
	err        error // why the path cannot be evaluated
}

// leafRefPath leads from a leaf to other ones. It does not have the predicates.
type leafRefPath struct {
	up    int // levels from the leaf to the start of the steps, or -1 for the root
	steps []nodeKey
}

// leafRefKey is a predicate of a step: the key has the value of a leaf that the path
// value selects.
type leafRefKey struct {
	step  int
	name  nodeKey
	value leafRefPath
}

var errLeafRefPath = errors.New("unsupported leafref path")

// newLeafRef returns the leafref of a leaf in module m, or nil if it needs no
// instance.
//
// RFC 7950 section 6.4.1: prefixes resolve through the imports of the module or submodule
// that wrote the path, while an unprefixed name belongs to the module of the current node
// (where a grouping is used or a typedef referenced).
func newLeafRef(lr cambium.ResolvedLeafRef, m cambium.Module) *leafRef {
	if !lr.RequireInstance() {
		return nil
	}
	return compileAnyLeafRef(lr, m)
}

func startsWithDeref(expr xExpr) bool {
	loc, ok := expr.(*xLocation)
	if !ok || loc.start == nil {
		return false
	}
	start := loc.start
	if f, ok := start.(*xFilter); ok {
		start = f.expr
	}
	call, ok := start.(*xCall)
	return ok && call.name == "deref"
}

func compileAnyLeafRef(lr cambium.ResolvedLeafRef, m cambium.Module) *leafRef {
	text, ok := lr.Path()
	if !ok {
		return nil
	}
	ref := &leafRef{text: text}
	if strings.Contains(text, "deref(") {
		if target, ok := lr.Target(); ok {
			if ti, _ := target.LeafType(); ti.Base() == cambium.BaseTypeLeafRef {
				if _, err := cambium.ResolveLeafrefChain(target); err != nil {
					ref.err = err
					return ref
				}
			}
		}
		ast, err := parseXPath(text)
		if err != nil {
			ref.err = err
			return ref
		}
		if startsWithDeref(ast) {
			ref.xpathAST = ast
			ref.prefixes = lr.PrefixScope()
			ref.unprefixed = m
			return ref
		}
	}
	if ref.hasPredicates() {
		ref.path, ref.keys, ref.err = compileLeafRef(lr, text, m)
	} else if ref.path = splitLeafRef(lr, text, m); ref.path.steps == nil {
		ref.err = errLeafRefPath
	}
	for _, k := range ref.keys {
		ref.places = append(ref.places, leafPlace{up: len(ref.path.steps) - 1 - k.step, name: k.name})
	}
	ref.places = append(ref.places, leafPlace{})
	return ref
}

func (r *leafRef) hasPredicates() bool { return strings.Contains(r.text, "[") }

// splitLeafRef returns a path in the name-step subset. It has no steps if it is
// outside of that.
func splitLeafRef(lr cambium.ResolvedLeafRef, text string, m cambium.Module) leafRefPath {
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
			if mod, ok = lr.ResolvePathPrefix(s[:i]); !ok {
				return leafRefPath{}
			}
			s = s[i+1:]
		}
		if s == "" {
			return leafRefPath{}
		}
		path.steps = append(path.steps, nodeKey{module: mod.Name(), name: s})
	}
	return path
}

// compileLeafRef returns a path that can have key predicates. The complete path is
// checked here, so an unsupported predicate is not mistaken for a missing target where
// the data at an earlier step is absent.
func compileLeafRef(lr cambium.ResolvedLeafRef, text string, m cambium.Module) (path leafRefPath, keys []leafRefKey, err error) {
	target, ok := lr.Target()
	if !ok {
		return leafRefPath{}, nil, errors.New("leafref path has no target")
	}
	if ti, _ := target.LeafType(); ti.Base() == cambium.BaseTypeLeafRef {
		if _, err := cambium.ResolveLeafrefChain(target); err != nil {
			return leafRefPath{}, nil, err
		}
	}
	ast, err := parseXPath(text)
	if err != nil {
		return leafRefPath{}, nil, err
	}
	loc, ok := ast.(*xLocation)
	if !ok {
		return leafRefPath{}, nil, fmt.Errorf("expected a location path")
	}
	if loc.start != nil {
		return leafRefPath{}, nil, fmt.Errorf("unsupported path start %s", loc.start)
	}
	path, keys, err = compileLeafRefSteps(lr, loc.steps, m, true)
	if err != nil {
		return leafRefPath{}, nil, err
	}
	if loc.abs {
		if path.up > 0 {
			return leafRefPath{}, nil, fmt.Errorf("unsupported leafref step %s", loc.steps[0])
		}
		path.up = -1
	}
	nodes := append(target.DataAncestors(), target)
	if len(path.steps) == 0 || len(path.steps) > len(nodes) {
		return leafRefPath{}, nil, fmt.Errorf("unexpected schema target %s", target.Path())
	}
	nodes = nodes[len(nodes)-len(path.steps):]
	for i, step := range path.steps {
		if schemaNodeKey(nodes[i]) != step {
			return leafRefPath{}, nil, fmt.Errorf("unexpected schema target %s", target.Path())
		}
	}
	if len(keys) > 0 && keys[len(keys)-1].step == len(path.steps)-1 {
		return leafRefPath{}, nil, fmt.Errorf("unexpected schema target %s", target.Path())
	}
	return path, keys, nil
}

// compileLeafRefSteps accepts parent steps followed by named child steps. Only
// the main target path may contain key predicates (RFC 7950 section 9.9.2).
func compileLeafRefSteps(lr cambium.ResolvedLeafRef, steps []*xStep, m cambium.Module, allowPredicates bool) (path leafRefPath, keys []leafRefKey, err error) {
	for _, step := range steps {
		if step.axis == "parent" && path.steps == nil {
			path.up++
			continue
		}
		if step.axis != "child" || step.test == "*" || step.test == "node()" {
			return path, nil, fmt.Errorf("unsupported leafref step %s", step)
		}
		name := nodeKey{module: m.Name(), name: step.test}
		if prefix, local, qualified := strings.Cut(step.test, ":"); qualified {
			mod, ok := lr.ResolvePathPrefix(prefix)
			if !ok {
				return path, nil, fmt.Errorf("unknown leafref prefix %q", prefix)
			}
			name = nodeKey{module: mod.Name(), name: local}
		}
		for _, pred := range step.preds {
			eq, ok := pred.(*xBinary)
			if !allowPredicates || !ok || eq.op != "=" {
				return path, nil, fmt.Errorf("unsupported leafref predicate %s", pred)
			}
			key, leftOK := eq.lhs.(*xLocation)
			rhs, rightOK := eq.rhs.(*xLocation)
			if !leftOK || key.abs || key.start != nil || !rightOK {
				return path, nil, fmt.Errorf("unsupported leafref predicate %s", pred)
			}
			fn, ok := rhs.start.(*xCall)
			if !ok || fn.name != "current" || len(fn.args) != 0 {
				return path, nil, fmt.Errorf("expected current() in leafref predicate %s", pred)
			}
			left, _, err := compileLeafRefSteps(lr, key.steps, m, false)
			if err != nil {
				return path, nil, err
			}
			right, _, err := compileLeafRefSteps(lr, rhs.steps, m, false)
			if err != nil {
				return path, nil, err
			}
			if left.up != 0 || len(left.steps) != 1 || right.up == 0 || right.steps == nil {
				return path, nil, fmt.Errorf("unsupported leafref predicate %s", pred)
			}
			keys = append(keys, leafRefKey{step: len(path.steps), name: left.steps[0], value: right})
		}
		path.steps = append(path.steps, name)
	}
	return path, keys, nil
}

// refersTo reports whether the value of the leaf n is, or may be, that of a node that
// ref can refer to. If target is not 0, that value has to belong to the member type with
// this place in a union. n need not be in the tree.
func (v *dataView) refersTo(n *xnode, ref *leafRef, value leafValue, target int) (existence, error) {
	if ref.err != nil {
		return missing, ref.err
	}
	if ref.xpathAST != nil {
		ev := &evaluator{
			dataView:   v,
			prefixes:   ref.prefixes,
			unprefixed: ref.unprefixed,
			configOnly: false,
			current:    n,
		}
		start := len(ev.waits)
		res, err := ev.eval(ref.xpathAST, ectx{node: n, pos: 1, size: 1})
		switch {
		case errors.Is(err, errUnknown):
			if len(ev.waits) > start {
				return undecided, nil
			}
			return unknown, nil
		case err != nil:
			return missing, err
		case res.kind != kNodeset:
			return missing, fmt.Errorf("leafref path %q did not evaluate to a node-set", ref.text)
		}
		return v.anyOf(res.ns, func(cand *xnode) (existence, error) {
			return v.matches(cand, value, func(a, b leafValue) (existence, error) {
				if target != 0 && a.memberPlace() != target {
					return missing, nil
				}
				return v.sameText(a, b)
			})
		})
	}
	targets, err := v.selected(n, &ref.path)
	if err != nil {
		return missing, err
	}
	targets.places = ref.places
	allowed := make([]*nodeSet, len(ref.keys)) // for each predicate, the leaves with the values
	for i := range ref.keys {
		if allowed[i], err = v.selected(n, &ref.keys[i].value); err != nil {
			return missing, err
		}
	}
	check := func(n *xnode) (existence, error) {
		found, err := v.matches(n, value, func(a, b leafValue) (existence, error) {
			if target != 0 && a.memberPlace() != target {
				return missing, nil
			}
			return v.sameText(a, b)
		})
		for i := 0; i < len(allowed) && err == nil && found != missing; i++ {
			key := ref.places[i].of(n)
			if key == nil {
				return missing, nil
			}
			var selected existence
			selected, err = v.hasSameText(allowed[i], key)
			found = min(found, selected)
		}
		return found, err
	}
	if len(targets.nodes) <= fewNodes {
		return v.anyOf(targets.nodes, check)
	}
	texts := make([]*textSet, len(ref.places))
	for i, leaves := range allowed {
		texts[i] = leaves.leafTexts()
	}
	texts[len(allowed)] = value.textSet()
	about := func() string {
		key := fmt.Sprintf("%d %s", target, value.answerKey())
		for i, leaves := range allowed {
			if len(texts[i].texts) == 1 && !slices.ContainsFunc(leaves.nodes, (*xnode).needsMoreThanText) {
				key += "\x00=" + texts[i].texts[0]
			} else {
				key += fmt.Sprintf("\x00%p", leaves)
			}
		}
		return key
	}
	return v.anyWith(targets, texts, about, check)
}

// needsMoreThanText reports whether the comparison of the leaf n with another one depends
// on more than the text of n.
func (n *xnode) needsMoreThanText() bool {
	for r := range n.possible {
		if r.isUnknownPath() || r.hasOpenKeys() {
			return !n.absent
		}
	}
	return n.inUse != nil
}

// hasSameText reports whether one of the leaves has the same text as l.
func (v *dataView) hasSameText(leaves *nodeSet, l *xnode) (existence, error) {
	return v.forValue(l, func(value leafValue) (existence, error) {
		check := func(n *xnode) (existence, error) { return v.matches(n, value, v.sameText) }
		if len(leaves.nodes) <= fewNodes {
			return v.anyOf(leaves.nodes, check)
		}
		return v.anyWith(leaves, []*textSet{value.textSet()}, value.answerKey, check)
	})
}

// answerKey returns a text that is only the same for values that a comparison cannot tell
// apart, as long as the tree has not decided more about them.
func (v leafValue) answerKey() string {
	if v.hasOpenKeys() {
		return fmt.Sprintf("%p", v.about)
	}
	return v.key()
}

// selected returns the leaves that a path selects for the leaf n.
func (v *dataView) selected(n *xnode, path *leafRefPath) (*nodeSet, error) {
	start := v.root
	if path.up >= 0 {
		start = n
		for i := 0; i < path.up && start != nil; i++ {
			start = start.parent
		}
	}
	if start == nil {
		return nil, errLeafRefPath
	}
	key := setStart{start: start, path: path}
	if s, ok := v.sets[key]; ok {
		return s, nil
	}
	nodes, err := appendSelected(nil, start, path.steps)
	if err != nil {
		return nil, err
	}
	if len(nodes) > 0 && !nodes[0].leaf {
		return nil, errLeafRefPath
	}
	s := &nodeSet{nodes: nodes, places: []leafPlace{{}}}
	v.sets[key] = s
	return s, nil
}

func appendSelected(out []*xnode, n *xnode, steps []nodeKey) ([]*xnode, error) {
	if n.leaf {
		return nil, errLeafRefPath // before the end of the path
	}
	found := n.childrenNamed(steps[0])
	if len(steps) == 1 {
		if out == nil {
			return found, nil
		}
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
