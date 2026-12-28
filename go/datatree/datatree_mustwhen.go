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

// walkMustWhen checks the must and when constraints (O8 slice 4b) of n and of the
// nodes below it, with the XPath evaluator. An unsupported construct or function
// leaves that constraint unchecked. Supported matcher operational failures are
// returned.
func walkMustWhen(view *dataView, n *xnode, out *[]string) error {
	if n.hasSchema {
		before := len(*out)
		if !n.added {
			for _, w := range conditions(n.schema) {
				contextNode := constraintContextNode(n, w.depth)
				if contextNode == nil {
					continue
				}
				var dummy *xnode
				if w.depth == 0 {
					dummy = dummyConstraintNode(n)
					contextNode = dummy
				}
				ev := constraintEvaluator(view, contextNode, w.holder, w.PrefixScope(), w.excluded)
				ev.dummy = dummy
				c := ectx{node: contextNode, pos: 1, size: 1}
				disposition, err := constraintDisposition(ev, w.Expression(), c)
				if err != nil {
					return fmt.Errorf("%s: when %q: %w", xnodePath(n), w.Expression(), err)
				}
				if disposition == predicateFalse {
					violation := fmt.Sprintf("%s: when condition %q is not satisfied", xnodePath(n), w.Expression())
					if !slices.Contains((*out)[before:], violation) { // two conditions can have one text
						*out = append(*out, violation)
					}
				}
			}
		}
		c := ectx{node: n, pos: 1, size: 1}
		for _, m := range n.schema.Musts() {
			ev := constraintEvaluator(view, n, n.schema, m.PrefixScope(), nil)
			disposition, err := constraintDisposition(ev, m.Expression(), c)
			if err != nil {
				return fmt.Errorf("%s: must %q: %w", xnodePath(n), m.Expression(), err)
			}
			if disposition == predicateFalse {
				*out = append(*out, fmt.Sprintf("%s: %s", xnodePath(n), mustMessage(m)))
			}
		}
		if err := view.checkInstanceIdentifier(n, out); err != nil {
			return fmt.Errorf("%s: %w", xnodePath(n), err)
		}
	}
	for _, a := range n.attrs {
		if err := view.checkInstanceIdentifier(a, out); err != nil {
			return fmt.Errorf("%s/@%s: %w", xnodePath(n), a.name, err)
		}
	}
	for _, k := range n.kids {
		if err := walkMustWhen(view, k, out); err != nil {
			return err
		}
	}
	return nil
}

// condition is a when statement that a node depends on.
type condition struct {
	cambium.WhenConstraint

	// depth is the number of data ancestors from the node up to the context node.
	// It is 0 for the statement of the node itself, whose context node is a dummy.
	depth    int
	excluded []cambium.SchemaNodeRef

	// holder is the topmost node that depends on the statement, which can be a choice
	// or case. It tells whether the statement is on state data, with one answer for all
	// that is below it.
	holder cambium.SchemaNodeRef
}

// conditions returns the when statements that a data node or choice depends on.
func conditions(sn cambium.SchemaNodeRef) []condition {
	var out []condition
	for _, w := range sn.Whens() {
		if sn.IsChoice() && w.ContextAncestorDepth() == 0 {
			continue // its own one, see below
		}
		c := condition{WhenConstraint: w, depth: w.ContextAncestorDepth(), excluded: w.ExcludedSubtreeRoots(), holder: sn}
		for _, a := range sn.Ancestors() {
			if slices.Contains(c.excluded, a) {
				c.holder = a
			}
		}
		out = append(out, c)
	}
	// The schema passes on the statement of a choice or case, but not at the top
	// level of a module, nor to what an augment adds to the choice.
	around := sn
	if !sn.IsChoice() {
		around, _ = sn.Parent()
	}
	for around.IsChoice() || around.IsCase() {
		for _, w := range around.Whens() {
			if w.ContextAncestorDepth() != 0 {
				continue // passed on
			}
			c := condition{WhenConstraint: w, depth: 1, excluded: []cambium.SchemaNodeRef{around}, holder: around}
			if around.IsChoice() {
				c.excluded = choiceCases(around) // as the schema has it
			}
			if !slices.ContainsFunc(out, c.same) {
				out = append(out, c)
			}
		}
		around, _ = around.Parent()
	}
	return out
}

// same reports whether two conditions of one node have the same result in any tree.
// Two statements with the same text need not: each one hides other nodes, and only one
// may see state data.
func (c condition) same(d condition) bool {
	return c.Expression() == d.Expression() && c.PrefixScope() == d.PrefixScope() && c.depth == d.depth &&
		c.holder.RepresentsConfigurationData() == d.holder.RepresentsConfigurationData() && slices.Equal(c.excluded, d.excluded)
}

func constraintContextNode(n *xnode, ancestorDepth int) *xnode {
	for i := 0; i < ancestorDepth && n != nil; i++ {
		n = n.parent
	}
	return n
}

func dummyConstraintNode(n *xnode) *xnode {
	if n == nil {
		return nil
	}
	return &xnode{name: n.name, ns: n.ns, leaf: n.leaf, schema: n.schema, hasSchema: n.hasSchema, parent: n.parent, order: n.order}
}

// constraintEvaluator returns the evaluator for a constraint on a node with the
// schema sn, which tells whether the constraint sees state data.
func constraintEvaluator(view *dataView, contextNode *xnode, sn cambium.SchemaNodeRef, prefixes cambium.PrefixScope, excluded []cambium.SchemaNodeRef) *evaluator {
	ev := &evaluator{dataView: view, prefixes: prefixes, unprefixed: prefixes.Module(), excluded: excludedMap(excluded), configOnly: sn.RepresentsConfigurationData(), current: contextNode}
	if contextNode.hasSchema {
		ev.unprefixed = contextNode.schema.Module()
	}
	return ev
}

func excludedMap(roots []cambium.SchemaNodeRef) map[cambium.SchemaNodeRef]bool {
	if len(roots) == 0 {
		return nil
	}
	out := make(map[cambium.SchemaNodeRef]bool, len(roots))
	for _, root := range roots {
		out[root] = true
	}
	return out
}

// evalConstraint parses and evaluates a constraint expression to a boolean. Any
// parse or evaluation error is returned to the predicate-disposition boundary.
func evalConstraint(ev *evaluator, expr string, c ectx) (bool, error) {
	ast, err := ev.parseExpr(expr)
	if err != nil {
		return false, err
	}
	return ev.evalBool(ast, c)
}

func mustMessage(m mustConstraintLike) string {
	if msg, ok := m.ErrorMessage(); ok && msg != "" {
		return msg
	}
	return fmt.Sprintf("must condition %q is not satisfied", m.Expression())
}

// mustConstraintLike captures the cambium.MustConstraint accessors used here.
type mustConstraintLike interface {
	Expression() string
	ErrorMessage() (string, bool)
}

func xnodePath(n *xnode) string {
	var parts []string
	for cur := n; cur != nil && cur.name != ""; cur = cur.parent {
		parts = append([]string{cur.name}, parts...)
	}
	return "/" + strings.Join(parts, "/")
}

// patternEvaluationError distinguishes supported matcher failures from legacy
// unsupported XPath expressions. Its cause remains available through errors.As.
type patternEvaluationError struct{ err error }

func (e *patternEvaluationError) Error() string { return e.err.Error() }
func (e *patternEvaluationError) Unwrap() error { return e.err }

func isMatcherError(err error) bool {
	_, matcher := errors.AsType[*patternEvaluationError](err)
	return matcher
}

type predicateResult uint8

const (
	predicateFalse predicateResult = iota
	predicateTrue
	legacyUnsupported
	predicateUndecided // only while the tree is being settled
)

// constraintDisposition is the sole compatibility boundary for predicates.
// Only matcher-origin errors escape under default options; under
// StrictValidation, unsupported XPath wraps ErrUnsupportedValidation.
func constraintDisposition(ev *evaluator, expr string, c ectx) (predicateResult, error) {
	start := len(ev.waits)
	ok, err := evalConstraint(ev, expr, c)
	if err != nil {
		switch {
		case len(ev.waits) > start:
			return predicateUndecided, nil // the error may not come back
		case isMatcherError(err):
			return predicateFalse, err
		case ev.strict:
			return predicateFalse, fmt.Errorf("%w: %w", ErrUnsupportedValidation, err)
		}
		return legacyUnsupported, nil
	}
	ev.waits = ev.waits[:start]
	if ok {
		return predicateTrue, nil
	}
	return predicateFalse, nil
}
