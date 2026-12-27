// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/signalbreak-labs/cambium/go/cambium"
	"github.com/signalbreak-labs/cambium/go/yangpattern"
)

// Core XPath 1.0 function library. Functions outside this set, such as deref(),
// enum-value() and translate(), return an error so the caller skips the check.
func (ev *evaluator) evalCall(x *xCall, c ectx) (xval, error) {
	args := make([]xval, len(x.args))
	for i, a := range x.args {
		v, err := ev.eval(a, c)
		if err != nil {
			return xval{}, err
		}
		args[i] = v
	}
	if len(args) == 0 {
		switch x.name {
		case "string", "number", "string-length", "local-name":
			args = []xval{{kind: kNodeset, ns: []*xnode{c.node}}}
		}
	}
	for i := range args {
		if takesScalar(x.name, i) {
			v, err := ev.scalar(args[i])
			if err != nil {
				return xval{}, err
			}
			args[i] = v
		}
	}
	arity := func(want int) error {
		if len(args) != want {
			return fmt.Errorf("%s() expects %d argument(s), got %d", x.name, want, len(args))
		}
		return nil
	}

	switch x.name {
	case "true":
		return boolVal(true), arity(0)
	case "false":
		return boolVal(false), arity(0)
	case "not", "boolean":
		if err := arity(1); err != nil {
			return xval{}, err
		}
		b, err := args[0].toBool()
		return boolVal(b == (x.name == "boolean")), err
	case "string":
		if err := arity(1); err != nil || args[0].kind == kStr {
			return args[0], err
		}
		return joinText(args[0].textParts()), nil
	case "number":
		return numVal(args[0].toNum()), arity(1)
	case "count":
		if err := arity(1); err != nil {
			return xval{}, err
		}
		if args[0].kind != kNodeset {
			return xval{}, fmt.Errorf("count() requires a node-set")
		}
		if args[0].more != 0 {
			return xval{}, errUnknown
		}
		return numVal(float64(len(args[0].ns))), nil
	case "sum":
		if err := arity(1); err != nil {
			return xval{}, err
		}
		if args[0].kind != kNodeset {
			return xval{}, fmt.Errorf("sum() requires a node-set")
		}
		if args[0].more != 0 {
			return xval{}, errUnknown
		}
		total := 0.0
		for _, n := range args[0].ns {
			v, err := ev.stringValue(n)
			if err != nil {
				return xval{}, err
			}
			total += v.toNum()
		}
		return numVal(total), nil
	case "position", "last":
		n := c.pos
		if x.name == "last" {
			n = c.size
		}
		if n == 0 {
			return xval{}, errUnknown
		}
		return numVal(float64(n)), arity(0)
	case "contains":
		if err := arity(2); err != nil {
			return xval{}, err
		}
		return boolVal(strings.Contains(args[0].toStr(), args[1].toStr())), nil
	case "starts-with":
		if err := arity(2); err != nil {
			return xval{}, err
		}
		return boolVal(strings.HasPrefix(args[0].toStr(), args[1].toStr())), nil
	case "string-length":
		return numVal(float64(len([]rune(args[0].toStr())))), arity(1)
	case "concat":
		if len(args) < 2 {
			return xval{}, fmt.Errorf("concat() needs at least 2 arguments")
		}
		var parts []textPart
		for _, a := range args {
			parts = append(parts, a.textParts()...)
		}
		return joinText(parts), nil
	case "substring":
		if len(args) < 2 || len(args) > 3 {
			return xval{}, fmt.Errorf("substring() takes 2 or 3 arguments")
		}
		return xpathSubstring(args), nil
	case "floor":
		if err := arity(1); err != nil {
			return xval{}, err
		}
		return numVal(math.Floor(args[0].toNum())), nil
	case "ceiling":
		if err := arity(1); err != nil {
			return xval{}, err
		}
		return numVal(math.Ceil(args[0].toNum())), nil
	case "round":
		if err := arity(1); err != nil {
			return xval{}, err
		}
		return numVal(xpathRound(args[0].toNum())), nil
	case "current":
		if err := arity(0); err != nil {
			return xval{}, err
		}
		if ev.current == nil {
			return xval{kind: kNodeset}, nil
		}
		return xval{kind: kNodeset, ns: []*xnode{ev.current}}, nil
	case "local-name":
		if err := arity(1); err != nil {
			return xval{}, err
		}
		if args[0].kind != kNodeset {
			return xval{}, fmt.Errorf("local-name() requires a node-set")
		}
		n, err := args[0].first()
		if n == nil || err != nil {
			return strVal(""), err
		}
		return strVal(n.name), nil
	case "re-match":
		if err := arity(2); err != nil {
			return xval{}, err
		}
		pattern := args[1].toStr()
		program, err := yangpattern.Compile(pattern)
		if err != nil {
			return xval{}, &patternEvaluationError{fmt.Errorf("re-match pattern %q: %w", pattern, err)}
		}
		matched, err := program.MatchString(args[0].toStr())
		if err != nil {
			return xval{}, &patternEvaluationError{fmt.Errorf("re-match pattern %q: %w", pattern, err)}
		}
		return boolVal(matched), nil
	case "bit-is-set":
		if err := arity(2); err != nil {
			return xval{}, err
		}
		if args[0].kind != kNodeset {
			return xval{}, fmt.Errorf("bit-is-set() requires a node-set")
		}
		// The first node must be of type bits (RFC 7950 section 10.6.1).
		n, err := args[0].first()
		if n == nil || err != nil {
			return boolVal(false), err
		}
		if n.open != nil {
			return xval{}, ev.unknownUntil(&n.open.question)
		}
		_, isBits := n.valueType().(cambium.ResolvedBits)
		return boolVal(isBits && slices.Contains(strings.Fields(n.value), args[1].toStr())), nil
	case "derived-from":
		if err := arity(2); err != nil {
			return xval{}, err
		}
		return ev.evalDerivedFrom(args[0], args[1], false)
	case "derived-from-or-self":
		if err := arity(2); err != nil {
			return xval{}, err
		}
		return ev.evalDerivedFrom(args[0], args[1], true)
	default:
		return xval{}, fmt.Errorf("unsupported function %q", x.name)
	}
}

// takesScalar reports whether a node-set that is argument i of a function is
// converted to its string-value.
func takesScalar(function string, i int) bool {
	switch function {
	case "string", "number", "contains", "starts-with", "string-length", "concat", "substring", "floor", "ceiling", "round", "re-match":
		return true
	case "bit-is-set":
		return i == 1
	}
	return false
}

func (ev *evaluator) evalDerivedFrom(value, name xval, orSelf bool) (xval, error) {
	if value.kind != kNodeset {
		return xval{}, fmt.Errorf("derived-from() requires a node-set")
	}
	target, ok, err := ev.identityOf(name)
	if err != nil {
		return xval{}, err
	}
	if !ok {
		return boolVal(false), nil
	}
	var unknown error
	if value.more != 0 {
		unknown = errUnknown
	}
	for _, n := range value.ns {
		if n.open != nil {
			unknown = ev.unknownUntil(&n.open.question)
		} else if id := n.details().identity; n.isIdentity() && (orSelf && id == target || derivedFrom(id, target)) {
			return boolVal(true), nil
		}
	}
	return boolVal(false), unknown
}

// identityOf returns the identity that a string names. An identityref node stands for its
// identity. In any string the prefix is one of the module that the expression is written
// in, also if a node has the text (RFC 7950 section 10.4.1).
func (ev *evaluator) identityOf(name xval) (cambium.Identity, bool, error) {
	if name.kind == kNodeset {
		n, err := name.first()
		if n != nil && n.isText {
			n = n.parent
		}
		if n != nil && n.inUse == nil && n.open == nil && n.isIdentity() {
			return n.details().identity, true, nil
		}
		if err == nil {
			name, err = ev.scalar(name)
		}
		if err != nil {
			return cambium.Identity{}, false, err
		}
	}
	if slices.ContainsFunc(name.parts, textPart.named) {
		return cambium.Identity{}, false, errUnknown
	}
	prefix, local, ok := cutQualifier(name.s)
	mod, known := ev.prefixes.ResolvePrefix(prefix)
	if !ok || !known {
		return cambium.Identity{}, false, fmt.Errorf("unknown prefix in identity %q", name.s)
	}
	id, ok := mod.Identity(local)
	return id, ok, nil
}

// derivedFrom goes from the identity to its bases, which are few. An identity can
// have many that are derived from it. Two bases can share the bases above them.
func derivedFrom(id, target cambium.Identity) bool {
	found := id.Bases()
	for i := 0; i < len(found); i++ {
		if found[i] == target {
			return true
		}
		for _, base := range found[i].Bases() {
			if !slices.Contains(found, base) {
				found = append(found, base)
			}
		}
	}
	return false
}

func identityQName(id cambium.Identity) string {
	return id.Module().Name() + ":" + id.Name()
}

// xpathRound implements XPath round(): the closest integer, the larger one of
// two, and negative zero from -0.5 up to zero. Adding 0.5 to x would round the
// sum first.
func xpathRound(x float64) float64 {
	f := math.Floor(x)
	if x-f >= 0.5 {
		f++
	}
	return math.Copysign(f, x)
}

func xpathSubstring(args []xval) xval {
	from := xpathRound(args[1].toNum())
	to := math.Inf(1)
	if len(args) == 3 {
		to = from + xpathRound(args[2].toNum())
	}
	var parts []textPart
	pos := 0.0
	for _, p := range args[0].textParts() {
		var b strings.Builder
		for _, r := range p.s {
			pos++
			if pos >= from && pos < to {
				b.WriteRune(r)
			}
		}
		parts = append(parts, textPart{s: b.String(), leaf: p.leaf})
	}
	return joinText(parts)
}
