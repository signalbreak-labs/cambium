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

var errNilTree = errors.New("nil data tree")

// New creates an empty ordered Tree bound to module m.
func New(m cambium.Module) (*Tree, error) {
	return NewModules([]cambium.Module{m})
}

// NewModules creates an empty ordered Tree bound to mods. mods must be
// non-empty, valid, and name each module once.
func NewModules(mods []cambium.Module) (*Tree, error) {
	bound, err := topLevelModules(mods)
	if err != nil {
		return nil, newError(cambium.RuleCodeContext, "new data", err)
	}
	return &Tree{schema: newSchemaSet(bound), gen: 1}, nil
}

// Duplicate returns a deep, independent copy of t with its own schema lookup
// caches and generation counter.
func (t *Tree) Duplicate() (*Tree, error) {
	if t == nil || t.schema == nil {
		return nil, newError(cambium.RuleCodeSerialize, "duplicate", errNilTree)
	}
	return &Tree{
		schema: cloneSchemaSet(t.schema),
		roots:  cloneNodesKeepAdded(t.roots),
		opType: t.opType,
		gen:    1,
	}, nil
}

func cloneSchemaSet(s *schemaSet) *schemaSet {
	cp := newSchemaSet(slices.Clone(s.bound))
	cp.unsettled = s.unsettled
	return cp
}

// ParseModules decodes a document whose top-level nodes may belong to any of
// mods — a JSON_IETF object with members such as "a:x" and "b:y", or XML
// siblings in several namespaces — into one ordered Tree. A top-level node of
// a module not in mods is an error, as in Parse. Passing a context's
// implemented modules (cambium.Context.Modules) accepts what libyang accepts
// for a data tree parsed against that context.
//
// The tree's top-level nodes are grouped by module, modules in bytewise order
// of their names, each module's nodes in effective schema declaration order:
// the order libyang gives top-level siblings from several modules, whatever
// the input order or the order of mods. Below the top level nothing changes
// (I1-I6 hold as for Parse).
//
// The bound modules are the tree's schema from then on: Validate checks the
// top-level constraints (mandatory nodes, min-elements, choices) of every
// bound module, including one with no data in the document, and resolves
// leafref paths and must/when expressions across all of them; ApplyDefaults
// fills the top-level defaults of every bound module. mods must be non-empty
// and name each module once.
func ParseModules(mods []cambium.Module, f Format, data []byte) (*Tree, error) {
	bound, err := topLevelModules(mods)
	if err != nil {
		return nil, err
	}
	return parseTree(bound, f, data)
}

// topLevelModules returns a copy of mods in top-level order: bytewise by
// module name, the order in which libyang's lyd_insert_get_next_anchor keeps
// top-level siblings of different modules.
func topLevelModules(mods []cambium.Module) ([]cambium.Module, error) {
	if len(mods) == 0 {
		return nil, errors.New("datatree: ParseModules: no modules")
	}
	out := slices.Clone(mods)
	for _, m := range out {
		if m.Name() == "" {
			return nil, errors.New("datatree: ParseModules: invalid module (zero value)")
		}
	}
	slices.SortFunc(out, func(a, b cambium.Module) int { return strings.Compare(a.Name(), b.Name()) })
	for i := 1; i < len(out); i++ {
		if out[i].Name() == out[i-1].Name() {
			return nil, fmt.Errorf("datatree: ParseModules: module %q given more than once", out[i].Name())
		}
	}
	return out, nil
}

// schemaSet has what the values of a tree need from the schema: their types, and
// the modules and nodes that names in them can mean. Its maps are lookup caches.
type opLevelKey struct {
	node cambium.SchemaNodeRef
	op   OpType
}

type schemaSet struct {
	bound             []cambium.Module // modules of the tree
	allMods           []cambium.Module
	known             map[cambium.Module][]cambium.Module
	top               map[cambium.Module][]cambium.SchemaNodeRef
	types             map[cambium.SchemaNodeRef]*leafType
	levels            map[cambium.SchemaNodeRef]*schemaLevel // the zero node has the top level
	opLevels          map[opLevelKey]*schemaLevel
	annotationsBuilt  bool
	annotationsByName map[annotationKey]*annotationDef
	annotationsByNS   map[xmlQName]*annotationDef

	unsettled bool // some value has readings, or a form to select (see valueDetails)
}

func newSchemaSet(mods []cambium.Module) *schemaSet {
	return &schemaSet{
		bound:    mods,
		known:    make(map[cambium.Module][]cambium.Module),
		top:      make(map[cambium.Module][]cambium.SchemaNodeRef),
		types:    make(map[cambium.SchemaNodeRef]*leafType),
		levels:   make(map[cambium.SchemaNodeRef]*schemaLevel),
		opLevels: make(map[opLevelKey]*schemaLevel),
	}
}

// level returns the children of a list or container, or for the zero node the
// top-level nodes of the tree.
func (s *schemaSet) level(sn cambium.SchemaNodeRef) *schemaLevel {
	l := s.levels[sn]
	if l == nil {
		l = &schemaLevel{}
		if sn == (cambium.SchemaNodeRef{}) {
			l.nodes = flattenTopLevel(s.bound...)
		} else {
			l.nodes = entrySchema(sn)
		}
		s.levels[sn] = l
	}
	return l
}

func (s *schemaSet) opLevel(sn cambium.SchemaNodeRef, op OpType) *schemaLevel {
	key := opLevelKey{node: sn, op: op}
	l := s.opLevels[key]
	if l == nil {
		l = &schemaLevel{}
		switch {
		case sn == (cambium.SchemaNodeRef{}):
			l.nodes = opTopLevel(s.bound, op, true)
		case sn.IsList():
			l.nodes = opEntrySchema(sn, op)
		default:
			l.nodes = opChildren(sn, op)
		}
		s.opLevels[key] = l
	}
	return l
}

func (s *schemaSet) leafType(sn cambium.SchemaNodeRef) *leafType {
	t := s.types[sn]
	if t == nil {
		ti, _ := sn.LeafType()
		made := newLeafType(ti, sn.Module())
		t = &made
		t.linkMembers()
		t.ordered = hasOrder(sn)
		s.types[sn] = t
	}
	return t
}

// knownTo returns the modules that a name can belong to if it is used in module
// m: the modules of the tree, m, and all that these import. The schema has no
// other way to tell which modules there are.
func (s *schemaSet) knownTo(m cambium.Module) []cambium.Module {
	mods, ok := s.known[m]
	if !ok {
		mods = moduleClosure(append(slices.Clone(s.bound), m))
		s.known[m] = mods
	}
	return mods
}

// topLevel returns the top-level data nodes of m (see flattenTopLevel).
func (s *schemaSet) topLevel(m cambium.Module) []cambium.SchemaNodeRef {
	nodes, ok := s.top[m]
	if !ok {
		nodes = flattenTopLevel(m)
		s.top[m] = nodes
	}
	return nodes
}

func (s *schemaSet) allModules() []cambium.Module {
	if s.allMods == nil {
		s.allMods = moduleClosure(slices.Clone(s.bound))
	}
	return s.allMods
}

func (s *schemaSet) moduleByName(name string) (cambium.Module, bool) {
	for _, m := range s.allModules() {
		if m.Name() == name {
			return m, true
		}
	}
	return cambium.Module{}, false
}

func (s *schemaSet) moduleByNamespace(ns string) (cambium.Module, bool) {
	for _, m := range s.allModules() {
		if m.Namespace() == ns {
			return m, true
		}
	}
	return cambium.Module{}, false
}

// moduleClosure returns the given modules and every module they import,
// transitively, in breadth-first order.
func moduleClosure(mods []cambium.Module) []cambium.Module {
	var out []cambium.Module
	seen := make(map[cambium.Module]bool, len(mods))
	add := func(m cambium.Module) {
		if !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	for _, m := range mods {
		add(m)
	}
	for i := 0; i < len(out); i++ {
		for _, imp := range out[i].Imports() {
			if dep, ok := out[i].ResolvePrefix(imp.Prefix); ok {
				add(dep)
			}
		}
	}
	return out
}
