// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"slices"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

// ApplyDefaults fills in absent leaves and leaf-lists that carry a schema
// default with that default value, in effective schema declaration order (RFC
// 6243 report-all, scoped to subtrees that are present). It recurses into
// present containers and list entries; absent containers and lists are not
// materialized, and it is idempotent. Values that are present stay. But a default can
// decide which member type a value in a union, or in a key of a path, belongs to, and then
// the value gets the canonical form of that type.
// At the top level it fills the defaults of every module the tree is bound to
// (see ParseModules).
//
// Inside a choice, defaults are filled only in the case whose data exists or,
// when no case has data, in the choice's default case (RFC 7950 §7.6.1,
// §7.9.3), recursively through nested choices. Once a case is in effect, an
// empty non-presence container of another case is dropped, as libyang does:
// it holds no data and would otherwise count as data of a second case.
//
// Order is preserved: each level is rebuilt in schema declaration order, list
// entries keep their keys-first ordering (I3), and ordered-by system
// leaf-list defaults are put in canonical order (I2).
//
// A default whose when condition is false is not filled in, nor is one with a condition
// that uses unsupported XPath. The conditions see the other defaults. RFC 7950 section
// 7.21.5 does not allow conditions that depend on each other in a circle. If none of them
// can be decided before another one, their defaults are left out, and so are those whose
// conditions need to know about them. The result depends only on the data that was given:
// defaults of an earlier call are decided again.
//
// The added defaults satisfy their own conditions, but they can violate a constraint of
// the given data, which Validate then reports.
//
// Matcher operational errors are returned with their original typed cause. On
// error the tree, including nested values and ordering, is unchanged.
// ImplicitOpts controls which implicit/default nodes AddDefaults materializes.
type ImplicitOpts struct {
	// NoState skips config false state data while adding defaults.
	NoState bool
}

// AddDefaults materializes active schema defaults and any absent non-presence
// containers needed to hold them (marking materialized nodes IsDefault() == true).
// When opts.NoState is set, config false defaults are skipped. On error the
// tree is unchanged and handles remain fresh.
func (t *Tree) AddDefaults(opts ImplicitOpts) error {
	if t == nil || t.schema == nil {
		return newError(cambium.RuleCodeDataPath, "add defaults", errNilTree)
	}
	filled := *t
	d := defaulter{schema: t.schema, materializeNP: true, noState: opts.NoState}
	var err error
	if t.opType != OpTypeData {
		filled.roots, err = d.opRoots(cloneNodes(t.roots))
	} else {
		filled.roots, err = d.level(topLevelSchema(t.schema.bound...), cloneNodes(t.roots))
	}
	if err != nil {
		return err
	}
	if t.schema.unsettled || d.open {
		if _, err := filled.view(true); err != nil {
			return err
		}
	}
	filled.roots = pruneEmptyAddedContainers(d.prune(filled.roots))
	t.roots = filled.roots
	t.bumpGen()
	return nil
}

func pruneEmptyAddedContainers(nodes []*node) []*node {
	out := nodes[:0]
	for _, n := range nodes {
		if n.kind == kindContainer {
			n.children = pruneEmptyAddedContainers(n.children)
			if n.added && len(n.children) == 0 && len(n.annots) == 0 {
				continue
			}
		} else if n.kind == kindList {
			for i, entry := range n.entries {
				n.entries[i] = pruneEmptyAddedContainers(entry)
			}
		}
		out = append(out, n)
	}
	clear(nodes[len(out):])
	return out
}

func (t *Tree) ApplyDefaults() error {
	roots, err := t.filledRoots()
	if err != nil {
		return err
	}
	t.roots = roots
	t.bumpGen()
	return nil
}

func (t *Tree) filledRoots() ([]*node, error) {
	filled := *t
	d := defaulter{schema: t.schema}
	var err error
	if t.opType != OpTypeData {
		filled.roots, err = d.opRoots(cloneNodes(t.roots))
	} else {
		filled.roots, err = d.level(topLevelSchema(t.schema.bound...), cloneNodes(t.roots))
	}
	if err != nil {
		return nil, err
	}
	if t.schema.unsettled || d.open {
		if _, err := filled.view(true); err != nil {
			return nil, err
		}
	}
	if d.open {
		filled.roots = d.prune(filled.roots)
	}
	return filled.roots, nil
}

// Clone all mutable structure, without the defaults that ApplyDefaults has added; token
// byte slices are immutable and every value update replaces the token. No candidate
// mutation can alter the original tree.
func cloneNodes(nodes []*node) []*node {
	out := make([]*node, 0, len(nodes))
	for _, original := range nodes {
		if original.added {
			continue
		}
		n := *original
		n.any = cloneOpaque(original.any)
		n.children = cloneNodes(original.children)
		n.values = slices.Clone(original.values)
		n.annots = cloneAnnotations(original.annots)
		n.valueAnnots = cloneAnnotationGroups(original.valueAnnots)
		n.entryAnnots = cloneAnnotationGroups(original.entryAnnots)
		n.entries = make([][]*node, len(original.entries))
		for j, entry := range original.entries {
			n.entries[j] = cloneNodes(entry)
		}
		out = append(out, &n)
	}
	return out
}

// defaulter adds all defaults to a tree that may be in use. Then dataView.settle decides
// about them, and prune drops the others.
type defaulter struct {
	schema        *schemaSet
	open          bool            // some may not be in use
	materializeNP bool            // materialize absent non-presence containers (validation view / AddDefaults)
	noState       bool            // skip config false defaults (AddDefaults with ImplicitOpts.NoState)
	empty         map[*node]*node // given leaf-lists without values, by the default in their place
}

func (d *defaulter) level(schema []cambium.SchemaNodeRef, data []*node) ([]*node, error) {
	return d.appendDefaults(nil, schema, indexLevel(data))
}

// appendDefaults appends to out, in schema declaration order, the data present
// at this level with defaults filled below it, plus the absent leaves and
// leaf-lists whose defaults may be in use.
func (d *defaulter) appendDefaults(out []*node, schema []cambium.SchemaNodeRef, present levelIndex) ([]*node, error) {
	for _, sn := range schema {
		if sn.IsChoice() {
			effective, ok := effectiveCase(sn, present)
			for _, c := range choiceCases(sn) {
				if ok && c == effective {
					var err error
					out, err = d.appendDefaults(out, caseSchema(c), present)
					if err != nil {
						return nil, err
					}
				} else {
					out = appendCaseData(out, c, present, ok || d.materializeNP)
				}
			}
			continue
		}
		dn := present.node(sn)
		if dn != nil && instantiated(dn) {
			if err := d.below(sn, dn); err != nil {
				return nil, err
			}
			out = append(out, dn)
			continue
		}
		if d.materializeNP && sn.IsContainer() && !sn.IsPresenceContainer() {
			if d.noState && sn.ReadOnly() {
				continue
			}
			added, err := d.defaultContainer(sn)
			if err != nil {
				return nil, err
			}
			out = append(out, added)
			continue
		}
		added, err := d.defaultNode(sn)
		if err != nil {
			return nil, err
		}
		switch {
		case added == nil && dn == nil:
			continue
		case added == nil:
			added = dn
		case dn != nil:
			if d.empty == nil {
				d.empty = make(map[*node]*node)
			}
			d.empty[added] = dn
		}
		out = append(out, added)
	}
	return out, nil
}

// appendCaseData appends the data present in a case that is not in effect,
// unchanged. When another case is in effect (dropEmpty), a node that carries
// no data is dropped.
func appendCaseData(out []*node, c cambium.SchemaNodeRef, present levelIndex, dropEmpty bool) []*node {
	for _, sn := range appendFlattened(nil, c) {
		if dn := present.node(sn); dn != nil && (!dropEmpty || carriesData(dn)) {
			out = append(out, dn)
		}
	}
	return out
}

// below fills defaults inside a present container or in each
// entry of a present list.
func (d *defaulter) below(sn cambium.SchemaNodeRef, dn *node) error {
	switch {
	case sn.IsContainer():
		children, err := d.level(levelSchema(sn), dn.children)
		if err != nil {
			return err
		}
		dn.children = children
	case sn.IsList():
		for i := range dn.entries {
			filled, err := d.level(levelSchema(sn), dn.entries[i])
			if err != nil {
				return err
			}
			dn.entries[i] = keysFirst(sn, filled)
		}
	}
	return nil
}

// defaultContainer returns a synthetic non-presence container with all
// active-candidate defaults and nested non-presence containers below it.
func (d *defaulter) defaultContainer(sn cambium.SchemaNodeRef) (*node, error) {
	n := newNode(sn)
	n.kind = kindContainer
	n.added = true
	var err error
	if n.children, err = d.level(levelSchema(sn), nil); err != nil {
		return nil, err
	}
	d.open = d.open || len(conditions(sn)) > 0
	return n, nil
}

// validationView returns a settled view containing active defaults and active
// absent non-presence containers without mutating t.
func (t *Tree) validationView(strict bool) (*dataView, error) {
	filled := *t
	d := defaulter{schema: t.schema, materializeNP: true}
	var err error
	if t.opType != OpTypeData {
		filled.roots, err = d.opRoots(cloneNodes(t.roots))
	} else {
		filled.roots, err = d.level(topLevelSchema(t.schema.bound...), cloneNodes(t.roots))
	}
	if err != nil {
		return nil, err
	}
	view, err := filled.view(true)
	if err != nil {
		return nil, err
	}
	view.strict = strict
	if pruneAbsentXNodes(view.root) {
		view.root.setOrder(orderGap)
		clear(view.sets)
	}
	return view, nil
}

// defaultNode returns a node with the default of an absent leaf or leaf-list, or nil if
// it has none.
func (d *defaulter) defaultNode(sn cambium.SchemaNodeRef) (*node, error) {
	if d.noState && sn.ReadOnly() {
		return nil, nil
	}
	n := newNode(sn)
	n.added = true
	var err error
	if def, ok := sn.DefaultEntry(); ok && sn.IsLeaf() {
		n.kind = kindLeaf
		n.value, err = d.schema.defaultValue(sn, def)
	} else if defs := sn.DefaultEntries(); sn.IsLeafList() && len(defs) > 0 {
		n.kind = kindLeafList
		n.values = make([]leafValue, len(defs))
		for i := 0; i < len(defs) && err == nil; i++ {
			n.values[i], err = d.schema.defaultValue(sn, defs[i])
		}
		sortSystemOrdered(sn, n)
	} else {
		return nil, nil
	}
	d.open = d.open || len(conditions(sn)) > 0 || mayRepeat(sn, n.values)
	return n, err
}

// mayRepeat reports whether the tree can give two defaults of the leaf-list sn the same
// value, which configuration must not have twice.
func mayRepeat(sn cambium.SchemaNodeRef, values []leafValue) bool {
	return len(values) > 1 && sn.RepresentsConfigurationData() &&
		slices.ContainsFunc(values, func(value leafValue) bool { return value.details().readings != nil })
}

// addDefaults makes it a question for each of the leaves, which have the defaults in dn,
// whether it is in use.
func (v *dataView) addDefaults(sn cambium.SchemaNodeRef, dn *node, leaves []*xnode) {
	conditional, repeat := len(conditions(sn)) > 0, mayRepeat(sn, dn.values)
	for i, n := range leaves {
		if !conditional && (!repeat || i == 0) {
			continue
		}
		before := leaves[:0]
		if repeat {
			before = leaves[:i]
		}
		stored := &dn.value
		if sn.IsLeafList() {
			stored = &dn.values[i]
		}
		try := func() error { return v.tryDefault(n, before) }
		n.inUse = &openDefault{question: question{try: try, ofDefault: true}, stored: stored}
		v.defaults = append(v.defaults, n)
	}
}

// addDefaultContainer registers a conditional absent non-presence container
// whose when conditions decide whether it and its subtree exist.
func (v *dataView) addDefaultContainer(_ cambium.SchemaNodeRef, dn *node, xn *xnode) {
	try := func() error { return v.tryDefault(xn, nil) }
	xn.inUse = &openDefault{question: question{try: try, ofDefault: true}, node: dn}
	v.defaults = append(v.defaults, xn)
}

// tryDefault decides whether a default is in use, if it can: its parent exists,
// its conditions hold, and it is none of the values before it in a leaf-list.
func (v *dataView) tryDefault(n *xnode, before []*xnode) error {
	inUse := v.presence(n.parent)
	if inUse == missing {
		v.closeDefault(n, false)
		return nil
	}
	if inUse == undecided {
		return nil
	}
	var err error
	inUse, err = conditionsHold(v, n.parent, n.schema)
	if err != nil {
		return err
	}
	if inUse != missing && len(before) > 0 {
		repeats, err := v.forOpenValue(n, func(value leafValue) (existence, error) {
			return v.anyOf(before, func(n *xnode) (existence, error) { return v.matches(n, value, v.sameValue) })
		})
		if err != nil {
			return err
		}
		switch repeats {
		case exists:
			inUse = missing
		case undecided:
			inUse = undecided
		}
	}
	if inUse != undecided {
		v.closeDefault(n, inUse == exists)
	}
	return nil
}

// closeDefault notes whether a default is in use. If not, its value (or node)
// in the tree is marked for prune and any descendants are marked absent.
func (v *dataView) closeDefault(n *xnode, inUse bool) {
	open := n.inUse
	n.inUse, n.absent = nil, !inUse
	if n.absent {
		if open.stored != nil {
			*open.stored = leafValue{}
		}
		if open.node != nil {
			open.node.dropped = true
		}
		if n.open != nil {
			v.finish(&n.open.question)
			n.open = nil
		}
		v.markSubtreeAbsent(n)
	}
	v.finish(&open.question)
}

func (v *dataView) markSubtreeAbsent(n *xnode) {
	for _, k := range n.kids {
		k.absent = true
		if k.inUse != nil {
			open := k.inUse
			k.inUse = nil
			if open.stored != nil {
				*open.stored = leafValue{}
			}
			if open.node != nil {
				open.node.dropped = true
			}
			v.finish(&open.question)
		}
		if k.open != nil {
			v.finish(&k.open.question)
			k.open = nil
		}
		v.markSubtreeAbsent(k)
	}
}

// prune returns the nodes without the defaults that are not in use.
func (d *defaulter) prune(nodes []*node) []*node {
	out := nodes[:0]
	notInUse := func(value leafValue) bool { return value.isZero() }
	for _, n := range nodes {
		if n.added && n.dropped {
			continue
		}
		n.children = d.prune(n.children)
		for i, entry := range n.entries {
			n.entries[i] = d.prune(entry)
		}
		if n.added {
			n.values = slices.DeleteFunc(n.values, notInUse)
			if n.kind == kindLeaf && notInUse(n.value) || n.kind == kindLeafList && len(n.values) == 0 {
				if n = d.empty[n]; n == nil {
					continue
				}
			}
		}
		out = append(out, n)
	}
	return out
}

// defaultValue returns the canonical value of a leaf or leaf-list default,
// resolving its prefixes in the module or submodule that declared it.
func (s *schemaSet) defaultValue(sn cambium.SchemaNodeRef, def cambium.DefaultValue) (leafValue, error) {
	scope := def.PrefixScope()
	fallback := def.SourceModule()
	if fallback.Name() == "" {
		fallback = sn.Module()
	}
	return s.readLeaf(sn, valueReader{names: s.names(sn.Module(), defaultScope{scope: scope, fallback: fallback}), in: rawInput{wire: rawText, text: def.Value()}, isDefault: true})
}
