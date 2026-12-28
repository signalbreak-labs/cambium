// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"math"
	"slices"
	"strings"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

// isConcreteQNameTest reports whether test names a single element rather than a
// wildcard or node-type test.
func isConcreteQNameTest(test string) bool {
	if test == "*" || test == "node()" || test == "text()" || test == "comment()" || strings.HasPrefix(test, "processing-instruction(") {
		return false
	}
	return !strings.HasSuffix(test, ":*")
}

func usesPosOrSize(e xExpr) bool {
	switch x := e.(type) {
	case *xNeg:
		return usesPosOrSize(x.x)
	case *xBinary:
		return usesPosOrSize(x.lhs) || usesPosOrSize(x.rhs)
	case *xFilter:
		return usesPosOrSize(x.expr) || slices.ContainsFunc(x.preds, usesPosOrSize)
	case *xCall:
		if x.name == "position" || x.name == "last" {
			return true
		}
		return slices.ContainsFunc(x.args, usesPosOrSize)
	case *xLocation:
		if x.start != nil && usesPosOrSize(x.start) {
			return true
		}
		for _, s := range x.steps {
			if slices.ContainsFunc(s.preds, usesPosOrSize) {
				return true
			}
		}
	}
	return false
}

// exprIndependentOfChild reports whether e produces the same value for every
// candidate child node of the same parent, so it can be evaluated once before
// narrowing the candidate set through nodeSet indexing.
func exprIndependentOfChild(e xExpr) bool {
	switch x := e.(type) {
	case *xNumber, *xLiteral:
		return true
	case *xNeg:
		return exprIndependentOfChild(x.x)
	case *xBinary:
		return exprIndependentOfChild(x.lhs) && exprIndependentOfChild(x.rhs)
	case *xFilter:
		// Inner predicates bind their own context node.
		return exprIndependentOfChild(x.expr)
	case *xCall:
		if x.name == "current" && len(x.args) == 0 {
			return true
		}
		switch x.name {
		case "position", "last", "lang":
			return false
		case "string", "number", "string-length", "local-name", "name", "namespace-uri", "normalize-space":
			if len(x.args) == 0 {
				return false
			}
		}
		for _, a := range x.args {
			if !exprIndependentOfChild(a) {
				return false
			}
		}
		return true
	case *xLocation:
		if x.abs {
			return true
		}
		if x.start != nil {
			return exprIndependentOfChild(x.start)
		}
		return len(x.steps) > 0 && x.steps[0].axis == "parent" && x.steps[0].test == "node()" && len(x.steps[0].preds) == 0
	default:
		return false
	}
}

func flattenAnd(e xExpr) []xExpr {
	if b, ok := e.(*xBinary); ok && b.op == "and" {
		return append(flattenAnd(b.lhs), flattenAnd(b.rhs)...)
	}
	return []xExpr{e}
}

func (ev *evaluator) matchTargetLeaf(sn cambium.SchemaNodeRef, e xExpr) (leafPlace, cambium.SchemaNodeRef, bool) {
	loc, ok := e.(*xLocation)
	if !ok || loc.abs || loc.start != nil || len(loc.steps) != 1 || len(loc.steps[0].preds) != 0 {
		return leafPlace{}, cambium.SchemaNodeRef{}, false
	}
	step := loc.steps[0]
	if sn.IsLeafList() && step.axis == "self" && step.test == "node()" {
		return leafPlace{}, sn, true
	}
	if !sn.IsList() || step.axis != "child" || !isConcreteQNameTest(step.test) {
		return leafPlace{}, cambium.SchemaNodeRef{}, false
	}
	mod, local, err := ev.resolveStepName(step.test)
	if err != nil {
		return leafPlace{}, cambium.SchemaNodeRef{}, false
	}
	key := nodeKey{module: mod.Name(), name: local}
	level := ev.schema.level(sn)
	at, found := level.find(key)
	if !found {
		return leafPlace{}, cambium.SchemaNodeRef{}, false
	}
	childSN := level.nodes[at]
	if !childSN.IsLeaf() {
		return leafPlace{}, cambium.SchemaNodeRef{}, false
	}
	if ev.configOnly && childSN.ReadOnly() || ev.dummy != nil && ev.dummy.schema == childSN || len(ev.excluded) > 0 && ev.isExcluded(childSN) {
		return leafPlace{}, cambium.SchemaNodeRef{}, false
	}
	return leafPlace{name: key}, childSN, true
}

func (ev *evaluator) extractPredicateEquality(sn cambium.SchemaNodeRef, e xExpr) (leafPlace, cambium.SchemaNodeRef, xExpr, bool) {
	b, ok := e.(*xBinary)
	if !ok || b.op != "=" {
		return leafPlace{}, cambium.SchemaNodeRef{}, nil, false
	}
	if place, leafSN, ok := ev.matchTargetLeaf(sn, b.lhs); ok && exprIndependentOfChild(b.rhs) {
		return place, leafSN, b.rhs, true
	}
	if place, leafSN, ok := ev.matchTargetLeaf(sn, b.rhs); ok && exprIndependentOfChild(b.lhs) {
		return place, leafSN, b.lhs, true
	}
	return leafPlace{}, cambium.SchemaNodeRef{}, nil, false
}

// indexedChildCandidates narrows the list or leaf-list children named under
// ctxn using a prefix of indexable equality predicates before applyPredicates
// verifies the exact predicates in document order.
func (ev *evaluator) indexedChildCandidates(ctxn *xnode, sn cambium.SchemaNodeRef, named []*xnode, preds []xExpr) ([]*xnode, bool) {
	set := ev.childNodeSet(ctxn, sn, named)
	var texts []*textSet
	constrained := false
outer:
	for _, pred := range preds {
		if usesPosOrSize(pred) {
			break
		}
		for _, conj := range flattenAnd(pred) {
			place, leafSN, rhs, ok := ev.extractPredicateEquality(sn, conj)
			if !ok {
				break outer
			}
			idx := set.ensurePlace(ev.dataView, place)
			if set.placeInUse(ev.dataView, idx) || (idx < len(texts) && texts[idx] != nil) {
				break outer
			}
			waitMark := len(ev.waits)
			val, err := ev.eval(rhs, ectx{node: named[0], pos: 0, size: 0})
			if err != nil {
				ev.waits = ev.waits[:waitMark]
				break outer
			}
			ts, ok := ev.xpathTextSet(val, leafSN, len(named))
			if !ok {
				ev.waits = ev.waits[:waitMark]
				break outer
			}
			if idx >= len(texts) {
				grown := make([]*textSet, len(set.places))
				copy(grown, texts)
				texts = grown
			}
			texts[idx] = ts
			constrained = true
		}
	}
	if !constrained {
		return nil, false
	}
	if len(texts) < len(set.places) {
		grown := make([]*textSet, len(set.places))
		copy(grown, texts)
		texts = grown
	}
	return ev.withTexts(set, texts), true
}

func (ev *evaluator) xpathTextSet(v xval, leafSN cambium.SchemaNodeRef, listLen int) (*textSet, bool) {
	lt := ev.schema.leafType(leafSN)
	canBeID := lt.hasIdentity
	leafLoose := lt.loose
	var ts textSet
	appendStringVal := func(sv xval) bool {
		o := ev.textOperand(sv)
		if o.opaque || o.kind == otherNames {
			return false
		}
		if o.kind == pathName {
			ts.loose = true
			ts.texts = append(ts.texts, o.text)
			return true
		}
		ts.texts = append(ts.texts, o.text)
		if canBeID {
			if prefix, local, ok := cutQualifier(o.text); ok && (prefix != "" || sv.literal) {
				if mod, found := ev.prefixes.ResolvePrefix(prefix); found {
					if qname := mod.Name() + ":" + local; qname != o.text {
						ts.texts = append(ts.texts, qname)
					}
				}
			}
		}
		if leafLoose {
			if trimmed := strings.TrimSpace(o.text); strings.HasPrefix(trimmed, "/") && trimmed != o.text {
				ts.texts = append(ts.texts, trimmed)
			}
		}
		return true
	}

	switch v.kind {
	case kBool:
		return nil, false
	case kNum:
		ts.num = true
		if !math.IsNaN(v.n) {
			ts.texts = []string{formatXPathNumber(v.n)}
		}
		return &ts, true
	case kStr:
		if !appendStringVal(v) {
			return nil, false
		}
		return &ts, true
	case kNodeset:
		if v.more != 0 || len(v.ns) > listLen {
			return nil, false
		}
		if len(v.ns) == 0 {
			return &ts, true
		}
		for _, rn := range v.ns {
			isText := rn.isText
			base := rn
			if isText {
				base = rn.parent
			}
			if base.inUse != nil {
				return nil, false
			}
			if base.open != nil {
				for r := range base.possible {
					text := r.text()
					ts.texts = append(ts.texts, text)
					if r.isIdentity() && !isText {
						if qname := ev.prefixOf(r.val.id.Module()) + ":" + r.val.id.Name(); qname != text {
							ts.texts = append(ts.texts, qname)
						}
					} else if !r.isIdentity() && canBeID {
						if prefix, local, ok := cutQualifier(text); ok && prefix != "" {
							if mod, found := ev.prefixes.ResolvePrefix(prefix); found {
								if qname := mod.Name() + ":" + local; qname != text {
									ts.texts = append(ts.texts, qname)
								}
							}
						}
					}
					if r.hasOpenKeys() || r.details().path != nil {
						ts.loose = true
					}
				}
				continue
			}
			if base.leaf && (!isText || !base.isIdentity()) {
				o := base.asOperand()
				switch o.kind {
				case identityName:
					ts.texts = append(ts.texts, o.text)
					if qname := ev.prefixedName(base); qname != o.text {
						ts.texts = append(ts.texts, qname)
					}
				case pathName:
					ts.loose = true
					ts.texts = append(ts.texts, o.text)
				default:
					ts.texts = append(ts.texts, o.text)
					if canBeID {
						if prefix, local, ok := cutQualifier(o.text); ok && prefix != "" {
							if mod, found := ev.prefixes.ResolvePrefix(prefix); found {
								if qname := mod.Name() + ":" + local; qname != o.text {
									ts.texts = append(ts.texts, qname)
								}
							}
						}
					}
					if leafLoose {
						if trimmed := strings.TrimSpace(o.text); strings.HasPrefix(trimmed, "/") && trimmed != o.text {
							ts.texts = append(ts.texts, trimmed)
						}
					}
				}
				continue
			}
			sv, err := ev.stringValue(rn)
			if err != nil {
				return nil, false
			}
			if !appendStringVal(sv) {
				return nil, false
			}
		}
		return &ts, true
	default:
		return nil, false
	}
}
