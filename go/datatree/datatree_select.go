// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"fmt"
	"strings"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

// Select evaluates an XPath 1.0 expression against t using module-name
// qualifiers (RFC 7951 style) and returns matched data nodes in document order
// (invariant I5). Text nodes, metadata annotations, and the document root are
// omitted without error. On an empty tree, syntax and module names are still
// validated and an empty NodeSet is returned. Invalid syntax, unknown module
// names, and non-node-set results return RuleCodeDataPath (CAMBIUM_E0006).
func (t *Tree) Select(xpath string) (NodeSet, error) {
	if t == nil || t.schema == nil {
		return NodeSet{}, newError(cambium.RuleCodeDataPath, "select", errNilTree)
	}
	if strings.TrimSpace(xpath) == "" {
		return NodeSet{}, newError(cambium.RuleCodeDataPath, "select", fmt.Errorf("empty xpath"))
	}
	ast, err := parseXPath(xpath)
	if err != nil {
		return NodeSet{}, newError(cambium.RuleCodeDataPath, "select", err)
	}
	if err := validateSelectPrefixes(t.schema, ast); err != nil {
		return NodeSet{}, newError(cambium.RuleCodeDataPath, "select", err)
	}
	if len(t.roots) == 0 {
		return NodeSet{tree: t, gen: t.gen}, nil
	}
	view := newDataView(t.schema)
	view.opType = t.opType
	view.trackTargets = true
	view.readOnly = true
	if err := view.fill(t.roots); err != nil {
		return NodeSet{}, newError(cambium.RuleCodeDataPath, "select", err)
	}
	var unprefixed cambium.Module
	if len(t.schema.bound) == 1 {
		unprefixed = t.schema.bound[0]
	}
	ev := &evaluator{
		dataView:     view,
		unprefixed:   unprefixed,
		current:      view.root,
		byModuleName: true,
	}
	val, err := ev.eval(ast, ectx{node: view.root, pos: 1, size: 1})
	if err != nil {
		return NodeSet{}, newError(cambium.RuleCodeDataPath, "select", err)
	}
	if val.kind != kNodeset {
		return NodeSet{}, newError(cambium.RuleCodeDataPath, "select", fmt.Errorf("xpath expression did not evaluate to a node-set"))
	}
	var targets []*nodeTarget
	for _, xn := range val.ns {
		if xn == nil || xn == view.root || xn.isText || xn.isAttr || xn.target == nil {
			continue
		}
		targets = append(targets, xn.target)
	}
	return NodeSet{tree: t, gen: t.gen, targets: targets}, nil
}

func validateSelectPrefixes(s *schemaSet, e xExpr) error {
	if e == nil {
		return nil
	}
	switch x := e.(type) {
	case *xBinary:
		if err := validateSelectPrefixes(s, x.lhs); err != nil {
			return err
		}
		return validateSelectPrefixes(s, x.rhs)
	case *xNeg:
		return validateSelectPrefixes(s, x.x)
	case *xCall:
		for _, arg := range x.args {
			if err := validateSelectPrefixes(s, arg); err != nil {
				return err
			}
		}
	case *xFilter:
		if err := validateSelectPrefixes(s, x.expr); err != nil {
			return err
		}
		for _, pred := range x.preds {
			if err := validateSelectPrefixes(s, pred); err != nil {
				return err
			}
		}
	case *xLocation:
		if err := validateSelectPrefixes(s, x.start); err != nil {
			return err
		}
		for _, step := range x.steps {
			if err := validateSelectStepPrefix(s, step.test); err != nil {
				return err
			}
			for _, pred := range step.preds {
				if err := validateSelectPrefixes(s, pred); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func validateSelectStepPrefix(s *schemaSet, test string) error {
	if test == "*" || test == "node()" || test == "text()" || test == "comment()" || strings.HasPrefix(test, "processing-instruction(") {
		return nil
	}
	prefix, _, ok := strings.Cut(test, ":")
	if !ok {
		return nil
	}
	if _, found := s.moduleByName(prefix); !found {
		return fmt.Errorf("unknown module %q", prefix)
	}
	return nil
}
