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
		if !takesNodeset(x.name, i) {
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
	case "not":
		if err := arity(1); err != nil {
			return xval{}, err
		}
		return boolVal(!args[0].toBool()), nil
	case "boolean":
		if err := arity(1); err != nil {
			return xval{}, err
		}
		return boolVal(args[0].toBool()), nil
	case "string":
		return strVal(args[0].toStr()), arity(1)
	case "number":
		return numVal(args[0].toNum()), arity(1)
	case "count":
		if err := arity(1); err != nil {
			return xval{}, err
		}
		if args[0].kind != kNodeset {
			return xval{}, fmt.Errorf("count() requires a node-set")
		}
		return numVal(float64(len(args[0].ns))), nil
	case "sum":
		if err := arity(1); err != nil {
			return xval{}, err
		}
		if args[0].kind != kNodeset {
			return xval{}, fmt.Errorf("sum() requires a node-set")
		}
		total := 0.0
		for _, n := range args[0].ns {
			s, err := ev.stringValue(n)
			if err != nil {
				return xval{}, err
			}
			total += parseXPathNumber(s)
		}
		return numVal(total), nil
	case "position":
		return numVal(float64(c.pos)), arity(0)
	case "last":
		return numVal(float64(c.size)), arity(0)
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
		var b strings.Builder
		for _, a := range args {
			b.WriteString(a.toStr())
		}
		return strVal(b.String()), nil
	case "substring":
		if len(args) < 2 || len(args) > 3 {
			return xval{}, fmt.Errorf("substring() takes 2 or 3 arguments")
		}
		return strVal(xpathSubstring(args)), nil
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
		if args[0].kind != kNodeset {
			return xval{}, fmt.Errorf("local-name() requires a node-set")
		}
		if len(args[0].ns) == 0 {
			return strVal(""), arity(1)
		}
		return strVal(args[0].ns[0].name), arity(1)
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
		if len(args[0].ns) == 0 {
			return boolVal(false), nil
		}
		// The first node must be of type bits (RFC 7950 section 10.6.1).
		n := args[0].ns[0]
		resolved, err := n.valueType()
		if err != nil {
			return xval{}, err
		}
		_, isBits := resolved.(cambium.ResolvedBits)
		return boolVal(isBits && slices.Contains(strings.Fields(n.value), args[1].toStr())), nil
	case "derived-from":
		if err := arity(2); err != nil {
			return xval{}, err
		}
		return ev.evalDerivedFrom(args[0], args[1].toStr(), false)
	case "derived-from-or-self":
		if err := arity(2); err != nil {
			return xval{}, err
		}
		return ev.evalDerivedFrom(args[0], args[1].toStr(), true)
	default:
		return xval{}, fmt.Errorf("unsupported function %q", x.name)
	}
}

// takesNodeset reports whether argument i of a function can be a node-set that
// is not converted to its string-value.
func takesNodeset(function string, i int) bool {
	switch function {
	case "not", "boolean", "count", "sum", "local-name":
		return true
	case "bit-is-set", "derived-from", "derived-from-or-self":
		return i == 0
	}
	return false
}

func (ev *evaluator) evalDerivedFrom(value xval, targetQName string, orSelf bool) (xval, error) {
	if value.kind != kNodeset {
		return xval{}, fmt.Errorf("derived-from() requires a node-set")
	}
	target, ok, err := ev.identityForQName(targetQName)
	if err != nil {
		return xval{}, err
	}
	if !ok {
		return boolVal(false), nil
	}
	for _, n := range value.ns {
		if !n.hasSchema || !n.leaf {
			continue
		}
		actual, ok, err := identityValue(n.schema, n.raw)
		if err != nil {
			return xval{}, err
		}
		if ok && identityDerivedFrom(actual, target, orSelf) {
			return boolVal(true), nil
		}
	}
	return boolVal(false), nil
}

func (ev *evaluator) identityForQName(qname string) (cambium.Identity, bool, error) {
	mod, local, ok := ev.resolveIdentityName(qname)
	if !ok {
		return cambium.Identity{}, false, fmt.Errorf("unknown prefix in identity %q", qname)
	}
	id, ok := mod.Identity(local)
	return id, ok, nil
}

func identityDerivedFrom(actual, target cambium.Identity, orSelf bool) bool {
	if identityQName(actual) == identityQName(target) {
		return orSelf
	}
	for _, derived := range target.Derived() {
		if identityQName(actual) == identityQName(derived) || identityDerivedFrom(actual, derived, true) {
			return true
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

func xpathSubstring(args []xval) string {
	rs := []rune(args[0].toStr())
	from := xpathRound(args[1].toNum())
	to := math.Inf(1)
	if len(args) == 3 {
		to = from + xpathRound(args[2].toNum())
	}
	var b strings.Builder
	for i, r := range rs {
		pos := float64(i + 1)
		if pos >= from && pos < to {
			b.WriteRune(r)
		}
	}
	return b.String()
}
