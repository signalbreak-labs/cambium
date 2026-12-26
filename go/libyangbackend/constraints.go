// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend

import (
	"iter"
	"regexp"
	"slices"
)

// ConstraintKind identifies a restriction in the compiled schema.
type ConstraintKind string

// Effective restrictions included in the census.
const (
	ConstraintMust        ConstraintKind = "must"
	ConstraintWhen        ConstraintKind = "when"
	ConstraintLeafRef     ConstraintKind = "leafref"
	ConstraintMandatory   ConstraintKind = "mandatory"
	ConstraintMinElements ConstraintKind = "min-elements"
	ConstraintMaxElements ConstraintKind = "max-elements"
)

// ConstraintScope describes the static dependencies of an expression relative
// to its constrained schema node. Non-expression restrictions have empty scope.
type ConstraintScope string

// ScopeUnknown means a caller must allow for dependencies outside the subtree.
const (
	ScopeLocal    ConstraintScope = "local"
	ScopeExternal ConstraintScope = "external"
	ScopeUnknown  ConstraintScope = "unknown"
)

// Constraint describes one effective occurrence, including uses expansions.
// SchemaPath and TargetPath use module names and retain schema-only nodes.
type Constraint struct {
	Module          string
	SchemaPath      string
	Kind            ConstraintKind
	Expression      string // must, when or leafref path, using the original prefixes
	TargetPath      string // resolved leafref target
	RequireInstance bool   // leafref only
	Limit           uint32 // min-elements or max-elements
	Scope           ConstraintScope
}

// ConstraintCounts counts each kind independently, including both bounds if set.
type ConstraintCounts struct {
	Must, When, LeafRef, Mandatory, MinElements, MaxElements int
}

func (c *ConstraintCounts) add(kind ConstraintKind) {
	switch kind {
	case ConstraintMust:
		c.Must++
	case ConstraintWhen:
		c.When++
	case ConstraintLeafRef:
		c.LeafRef++
	case ConstraintMandatory:
		c.Mandatory++
	case ConstraintMinElements:
		c.MinElements++
	case ConstraintMaxElements:
		c.MaxElements++
	}
}

// ConstraintSet is a snapshot independent of subsequent module loads and Close.
type ConstraintSet struct {
	entries             []Constraint
	effective, distinct ConstraintCounts
}

// Iter walks the compiled occurrences in libyang's schema traversal order.
func (s ConstraintSet) Iter() iter.Seq[Constraint] { return slices.Values(s.entries) }

// Census counts each effective occurrence, including repeated uses.
func (s ConstraintSet) Census() ConstraintCounts { return s.effective }

// DistinctCensus groups repeated uses of the same parsed node and constraint
// slot with the same expression or limit. It cannot count unused source text.
func (s ConstraintSet) DistinctCensus() ConstraintCounts { return s.distinct }

// Schema atoms omit the document root and collapse all instances of a list
// onto one schema node. Only accept local atoms as evidence of locality for
// downward paths. An absolute path can select a different instance of the
// very same node. Mask quoted literals before looking for path operators.
var (
	xpathLiteral   = regexp.MustCompile(`'[^']*'|"[^"]*"`)
	uncertainScope = regexp.MustCompile(`\.\.|::|(?:^|[^a-zA-Z0-9_.]|(?:\b|[0-9])(?:and|or|div|mod))/|(?:deref|position|last|lang|id)\s*\(`)
)

func expressionScope(scope, expr string) ConstraintScope {
	if scope == string(ScopeLocal) && uncertainScope.MatchString(xpathLiteral.ReplaceAllString(expr, " ")) {
		return ScopeUnknown
	}
	return ConstraintScope(scope)
}

// Constraints scans all implemented modules without building the Go schema
// mirror. Supplying module names restricts results to nodes owned by those
// modules, including nodes they augment into other modules' trees.
func (c *Context) Constraints(modules ...string) (ConstraintSet, error) {
	if c == nil {
		return ConstraintSet{}, wrap("schema tree", ErrContextClosed)
	}
	rows, err := c.raw.Constraints(modules)
	if err != nil {
		return ConstraintSet{}, wrap("schema tree", err)
	}
	s := ConstraintSet{entries: make([]Constraint, len(rows))}
	for i, r := range rows {
		kind := ConstraintKind(r.Kind)
		s.entries[i] = Constraint{
			Module: r.Module, SchemaPath: r.Path, Kind: kind, Expression: r.Expression,
			TargetPath: r.Target, RequireInstance: r.Required, Limit: r.Limit,
			Scope: expressionScope(r.Scope, r.Expression),
		}
		s.effective.add(kind)
		if r.First {
			s.distinct.add(kind)
		}
	}
	return s, nil
}
