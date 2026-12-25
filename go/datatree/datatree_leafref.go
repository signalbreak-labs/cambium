// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

// Leafref instance-existence checking (O8 slice 4a). When a leaf's type is a
// leafref with require-instance true, its value must equal some value of the
// leaf(s) the leafref path points at, within the same data tree.
//
// Validate uses the original name-step resolver. ValidateWithOptions can
// additionally evaluate list-key predicates against the referring instance.
func (v *validator) checkLeafRefInstance(sn cambium.SchemaNodeRef, lr cambium.ResolvedLeafRef, expr string, value json.RawMessage, ancestors [][]*node, path string, referring *xnode) error {
	// RFC 7950 section 6.4.1: prefixes resolve through the imports of the
	// module that wrote the path, while an unprefixed name belongs to the
	// module of the current node (where a grouping is used or a typedef
	// referenced).
	current := sn.Module()
	sourceModule := lr.SourceModule()
	if sourceModule.Name() == "" {
		sourceModule = current
	}
	ti, _ := sn.LeafType() // leafValues has established this is a typed leaf or leaf-list.
	want, err := valueKey(ti, value, current.Name())
	if err != nil {
		return fmt.Errorf("%s: leafref: %w", path, err)
	}
	var found bool
	if referring != nil {
		found, err = v.predicatedLeafRefExists(referring, lr, expr, want)
		if err != nil {
			return fmt.Errorf("%s: cannot evaluate leafref path %q: %w", path, expr, err)
		}
	} else {
		var supported bool
		found, supported, err = leafRefTargetExists(expr, ancestors, sourceModule, current, want)
		if err == nil && !supported {
			return nil
		}
	}
	if err != nil {
		return fmt.Errorf("%s: leafref: %w", path, err)
	}
	if !found {
		v.report("%s: leafref value %s has no matching instance at path %q", path, value, expr)
	}
	return nil
}

// A path can be reused by every instance of its effective schema node. The
// data context and current() still belong to the individual referring instance.
type predicatedLeafRefPath struct {
	location   *xLocation
	target     cambium.SchemaNodeRef
	namespaces map[string]string
}

func compilePredicatedLeafRef(sn cambium.SchemaNodeRef, lr cambium.ResolvedLeafRef, expr string) (*predicatedLeafRefPath, error) {
	resolution, err := cambium.ResolveLeafrefChain(sn)
	if err != nil {
		return nil, err
	}
	ast, err := parseXPath(expr)
	if err != nil {
		return nil, err
	}
	loc, ok := ast.(*xLocation)
	if !ok {
		return nil, fmt.Errorf("expected a location path")
	}
	// Bind and check the complete path even if data at an early step is absent.
	// Otherwise evaluation could mistake an unsupported predicate for a missing target.
	namespaces := make(map[string]string)
	if loc.start != nil {
		return nil, fmt.Errorf("unsupported path start %s", loc.start)
	}
	if err := bindLeafRefSteps(lr, loc.steps, namespaces, true); err != nil {
		return nil, err
	}
	return &predicatedLeafRefPath{location: loc, target: resolution.Trace[0].Target, namespaces: namespaces}, nil
}

// predicatedLeafRefExists compares values only after selecting the target instances.
func (v *validator) predicatedLeafRefExists(referring *xnode, lr cambium.ResolvedLeafRef, expr, want string) (bool, error) {
	p := v.leafRefPaths[referring.schema]
	if p == nil {
		var err error
		p, err = compilePredicatedLeafRef(referring.schema, lr, expr)
		if err != nil {
			return false, err
		}
		if v.leafRefPaths == nil {
			v.leafRefPaths = make(map[cambium.SchemaNodeRef]*predicatedLeafRefPath)
		}
		v.leafRefPaths[referring.schema] = p
	}
	ev := evaluator{root: v.root, current: referring, unprefixedNS: referring.ns, prefixNS: p.namespaces, leafRefKeys: true}
	nodes, err := ev.evalPath(p.location, ectx{node: referring, pos: 1, size: 1})
	if err != nil {
		return false, err
	}
	for _, n := range nodes {
		if !n.leaf || n.schema != p.target {
			return false, fmt.Errorf("unexpected schema target %s", n.schema.Path())
		}
		key, err := leafValueKey(n.schema, n.raw)
		if err != nil {
			return false, err
		}
		if key == want {
			return true, nil
		}
	}
	return false, nil
}

// bindLeafRefSteps accepts parent steps followed by named child steps. Only
// the main target path may contain key predicates (RFC 7950 section 9.9.2).
func bindLeafRefSteps(lr cambium.ResolvedLeafRef, steps []*xStep, namespaces map[string]string, allowPredicates bool) error {
	for i, step := range steps {
		if step.axis == "parent" && (i == 0 || steps[i-1].axis == "parent") {
			continue
		}
		if step.axis != "child" || step.test == "*" || step.test == "node()" {
			return fmt.Errorf("unsupported leafref step %s", step)
		}
		if prefix, _, qualified := strings.Cut(step.test, ":"); qualified {
			mod, ok := lr.ResolvePathPrefix(prefix)
			if !ok {
				return fmt.Errorf("unknown leafref prefix %q", prefix)
			}
			namespaces[prefix] = mod.Namespace()
		}
		for _, pred := range step.preds {
			eq, ok := pred.(*xBinary)
			if !allowPredicates || !ok || eq.op != "=" {
				return fmt.Errorf("unsupported leafref predicate %s", pred)
			}
			key, leftOK := eq.lhs.(*xLocation)
			rhs, rightOK := eq.rhs.(*xLocation)
			if !leftOK || key.abs || key.start != nil || len(key.steps) != 1 || key.steps[0].axis != "child" ||
				!rightOK || len(rhs.steps) < 2 || rhs.steps[0].axis != "parent" || rhs.steps[len(rhs.steps)-1].axis != "child" {
				return fmt.Errorf("unsupported leafref predicate %s", pred)
			}
			fn, ok := rhs.start.(*xCall)
			if !ok || fn.name != "current" || len(fn.args) != 0 {
				return fmt.Errorf("expected current() in leafref predicate %s", pred)
			}
			if err := bindLeafRefSteps(lr, key.steps, namespaces, false); err != nil {
				return err
			}
			if err := bindLeafRefSteps(lr, rhs.steps, namespaces, false); err != nil {
				return err
			}
		}
	}
	return nil
}

// leafRefKeysEqual compares XPath string-values, qualifying identityrefs in
// their respective modules before comparison.
func leafRefKeysEqual(left, right []*xnode) (bool, error) {
	for _, a := range left {
		lhs, err := leafValueKey(a.schema, a.raw)
		if err != nil {
			return false, err
		}
		for _, b := range right {
			rhs, err := leafValueKey(b.schema, b.raw)
			if err != nil {
				return false, err
			}
			if xmlTextFromToken(json.RawMessage(lhs)) == xmlTextFromToken(json.RawMessage(rhs)) {
				return true, nil
			}
		}
	}
	return false, nil
}

// leafRefTargetExists resolves a leafref path in the data tree and reports
// whether one of the leaf or leaf-list values it reaches is the value whose
// comparison key (see valueKey) is want. supported=false means the path used a
// construct outside the name-step subset and the caller must skip the check.
// Prefixes resolve in module; unprefixed steps belong to current.
func leafRefTargetExists(pathExpr string, ancestors [][]*node, module, current cambium.Module, want string) (found, supported bool, err error) {
	expr := strings.TrimSpace(pathExpr)
	if expr == "" || strings.ContainsAny(expr, "[]()") {
		return false, false, nil
	}
	var start []*node
	switch {
	case strings.HasPrefix(expr, "/"):
		start = ancestors[0] // absolute: from the data root siblings
		expr = strings.TrimLeft(expr, "/")
	default:
		up := 0
		for strings.HasPrefix(expr, "../") {
			up++
			expr = expr[len("../"):]
		}
		if up == 0 {
			return false, false, nil // descendant-of-leaf path: nothing to match, skip
		}
		idx := len(ancestors) - up
		if idx < 0 {
			return false, false, nil // path climbs above the root
		}
		start = ancestors[idx]
	}
	steps, ok := splitLeafRefSteps(expr, module, current)
	if !ok {
		return false, false, nil
	}
	if len(steps) == 0 {
		return false, false, nil
	}
	return navigateLeafRef([][]*node{start}, steps, want)
}

type leafRefStep struct {
	module string
	name   string
}

// navigateLeafRef walks name steps depth-first across a set of sibling frames,
// branching at lists, until a terminal leaf / leaf-list value matches want.
// Without a match it visits every target, so an unsupported shape anywhere on
// the path is still reported.
func navigateLeafRef(frames [][]*node, steps []leafRefStep, want string) (found, supported bool, err error) {
	step, last := steps[0], len(steps) == 1
	for _, frame := range frames {
		n := findByLeafRefStep(frame, step)
		if n == nil {
			continue
		}
		var next [][]*node
		switch {
		case last && n.kind == kindLeaf:
			matched, err := leafRefValueMatches(n, n.value, want)
			if err != nil {
				return false, false, err
			}
			if matched {
				return true, true, nil
			}
			continue
		case last && n.kind == kindLeafList:
			for _, v := range n.values {
				matched, err := leafRefValueMatches(n, v, want)
				if err != nil {
					return false, false, err
				}
				if matched {
					return true, true, nil
				}
			}
			continue
		case last:
			return false, false, nil // leafref target must be a leaf or leaf-list
		case n.kind == kindContainer:
			next = [][]*node{n.children}
		case n.kind == kindList:
			next = n.entries
		default:
			return false, false, nil // cannot descend through a leaf mid-path
		}
		found, supported, err := navigateLeafRef(next, steps[1:], want)
		if err != nil {
			return false, false, err
		}
		if found || !supported {
			return found, supported, nil
		}
	}
	return false, true, nil
}

// leafRefValueMatches reports whether value, held by the leaf or leaf-list n,
// is the value whose comparison key is want. Equal tokens are the same value;
// different tokens can only be when n's type may name an identity, so only
// then is the key computed.
func leafRefValueMatches(n *node, value json.RawMessage, want string) (bool, error) {
	if string(value) == want {
		return true, nil
	}
	ti, ok := n.schema.LeafType()
	if !ok || !valueKeyQualifies(ti) {
		return false, nil
	}
	key, err := valueKey(ti, value, n.module)
	return key == want, err
}

func splitLeafRefSteps(rest string, module, current cambium.Module) ([]leafRefStep, bool) {
	var steps []leafRefStep
	for _, s := range strings.Split(rest, "/") {
		if s == "" {
			continue
		}
		mod := current
		if i := strings.LastIndex(s, ":"); i >= 0 {
			var ok bool
			mod, ok = module.ResolvePrefix(s[:i])
			if !ok {
				return nil, false
			}
			s = s[i+1:]
		}
		if s == "" {
			return nil, false
		}
		steps = append(steps, leafRefStep{module: mod.Name(), name: s})
	}
	return steps, true
}

func findByLeafRefStep(nodes []*node, step leafRefStep) *node {
	for _, n := range nodes {
		if n.module == step.module && n.name == step.name {
			return n
		}
	}
	return nil
}
