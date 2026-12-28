// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"errors"
	"fmt"
	"strings"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

// ValidationError aggregates the structural validation violations found by
// Tree.Validate, in document/schema order.
type ValidationError struct {
	Violations []string
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("datatree: %d validation violation(s): %s",
		len(e.Violations), strings.Join(e.Violations, "; "))
}

// ErrUnsupportedValidation is wrapped by errors returned under
// ValidationOptions.StrictValidation when a schema or document uses a
// validation construct that datatree cannot enforce completely.
var ErrUnsupportedValidation = errors.New("datatree: unsupported validation construct")

// ValidationOptions controls additional data-tree validation. Its zero value
// performs the same checks as Validate.
type ValidationOptions struct {
	// LeafRefPredicates is retained for compatibility; predicated leafref paths
	// are now checked by default in Validate and ValidateWithOptions.
	LeafRefPredicates bool

	// StrictValidation returns an error wrapping ErrUnsupportedValidation instead
	// of silently skipping an unsupported XPath expression, leafref path,
	// unresolved external-module instance-identifier, or unenforced string
	// pattern.
	StrictValidation bool
}

// Validate checks: mandatory leaves and choices present, list / leaf-list
// min- and max-elements, choice/case exclusivity, leaf-list value uniqueness
// (configuration data only), list keys present in every entry, list key and
// unique-statement uniqueness, per-leaf value types, leafref instance
// existence, and must/when XPath constraints. It returns a *ValidationError
// listing ordinary violations found, or nil if the checks it performed
// passed. A matcher operational failure returns immediately with its typed
// cause preserved. Any prior ordinary violations are joined to that error.
//
// Constraints follow the data tree RFC 7950 describes: only the case of a
// choice whose data exists is validated, a non-presence container exists
// whenever its parent does, so the constraints below an absent one still apply,
// and must, when, leafref, and instance-identifier checks see active schema
// defaults and absent non-presence containers without mutating the tree.
// Values are compared in canonical form. The top level of every module the tree
// is bound to is checked, with or without data in the document (see ParseModules).
//
// Validate silently skips any must/when expression, leafref path,
// external-module instance-identifier, or unenforced string pattern it cannot
// evaluate unless ValidationOptions.StrictValidation is set. A missing target
// can therefore produce a nil result under the zero-value options. Patterns
// recorded in cambium.ResolvedString.Unenforced at schema load time are also
// left unchecked unless StrictValidation is enabled. Verify device-specific
// patterns separately.
func (t *Tree) Validate() error {
	return t.ValidateWithOptions(ValidationOptions{})
}

// ValidateWithOptions runs Validate's checks and any enabled optional checks.
// A leafref path evaluation error stops validation before the must/when pass.
// Earlier ordinary violations are joined to the evaluation error.
func (t *Tree) ValidateWithOptions(opts ValidationOptions) error {
	view, err := t.validationView(opts.StrictValidation)
	if err != nil {
		return err
	}
	var violations []string
	v := validator{schema: t.schema, view: view, out: &violations, opts: opts}
	if t.opType != OpTypeData {
		err = v.opNodes(view.root, t.roots, "")
		if err == nil {
			if opNode := findOpXNode(view.root); opNode != nil {
				err = walkMustWhen(view, opNode, &violations)
			}
		}
	} else {
		err = v.level(view.root, topLevelSchema(t.schema.bound...), t.roots, "")
		if err == nil {
			err = walkMustWhen(view, view.root, &violations)
		}
	}
	if len(violations) == 0 {
		return err
	}
	ordinary := &ValidationError{Violations: violations}
	if err == nil {
		return ordinary
	}
	return errors.Join(ordinary, err)
}

// validator walks the schema in declaration order and checks it against the
// data. Driving from the schema (not the data) is what surfaces
// absent-but-required nodes.
type validator struct {
	opts   ValidationOptions
	schema *schemaSet
	view   *dataView
	out    *[]string
}

func (v *validator) report(format string, args ...any) {
	*v.out = append(*v.out, fmt.Sprintf(format, args...))
}

// level validates the data of one level against schema, the level's children with
// choice and case nodes kept. parent is the level's XPath node: a detached
// placeholder when the level is an absent non-presence container.
func (v *validator) level(parent *xnode, schema []cambium.SchemaNodeRef, data []*node, path string) error {
	return v.nodes(parent, schema, indexLevel(data), path)
}

func (v *validator) nodes(parent *xnode, schema []cambium.SchemaNodeRef, present levelIndex, path string) error {
	for _, sn := range schema {
		if sn.IsChoice() {
			if err := v.choice(parent, sn, present, path); err != nil {
				return err
			}
			continue
		}
		childPath := path + "/" + sn.Name()
		dn := present.node(sn)
		if dn == nil || dn.added || !instantiated(dn) {
			if err := v.missing(parent, sn, childPath); err != nil {
				return err
			}
			continue
		}
		switch {
		case sn.IsList():
			checkElements(sn, len(dn.entries), childPath, v.out)
			listNodes := matchingChildXNodes(parent, sn)
			checkListKeys(sn, dn, listNodes, childPath, v.out)
			v.checkUnique(sn, dn, listNodes, childPath)
			for i, entry := range dn.entries {
				var listParent *xnode
				if i < len(listNodes) {
					listParent = listNodes[i]
				}
				entryPath := fmt.Sprintf("%s[%d]", childPath, i)
				if err := v.validateAnnotations(listParent, annotsAt(dn.entryAnnots, i), entryPath); err != nil {
					return err
				}
				if err := v.level(listParent, levelSchema(sn), entry, entryPath); err != nil {
					return err
				}
			}
		case sn.IsLeafList():
			checkElements(sn, len(dn.values), childPath, v.out)
			if sn.RepresentsConfigurationData() {
				// RFC 7950 §7.7.1: state leaf-lists may repeat a value.
				checkLeafListUnique(dn, matchingChildXNodes(parent, sn), childPath, v.out)
			}
			fallthrough
		case sn.IsLeaf():
			if err := v.leafValues(parent, sn, dn, childPath); err != nil {
				return err
			}
		case sn.IsContainer():
			contNode := firstMatchingChildXNode(parent, sn)
			if err := v.validateAnnotations(contNode, dn.annots, childPath); err != nil {
				return err
			}
			if err := v.level(contNode, levelSchema(sn), dn.children, childPath); err != nil {
				return err
			}
		case sn.IsAnyData(), sn.IsAnyXML():
			if err := v.validateAnnotations(firstMatchingChildXNode(parent, sn), dn.annots, childPath); err != nil {
				return err
			}
		}
	}
	return nil
}

// leafValues validates each scalar at its instance path, including each
// referring leaf-list element in the XPath view of its enclosing list entry.
func (v *validator) leafValues(parent *xnode, sn cambium.SchemaNodeRef, dn *node, path string) error {
	t := v.schema.leafType(sn)
	values := dn.values
	if sn.IsLeaf() {
		values = []leafValue{dn.value}
	}
	var referring []*xnode
	if t.leafRef != nil || len(values) > 0 {
		referring = matchingChildXNodes(parent, sn)
	}
	if t.leafRef != nil && len(referring) != len(values) {
		return fmt.Errorf("%s: cannot locate referring instances for leafref path %q", path, t.leafRef.text)
	}
	for i, value := range values {
		var elemNode *xnode
		if len(referring) == len(values) {
			elemNode = referring[i]
			value = elemNode.leafValue
		}
		valuePath := path
		var annots []annotation
		if sn.IsLeafList() {
			valuePath = fmt.Sprintf("%s[%d]", path, i)
			annots = annotsAt(dn.valueAnnots, i)
		} else {
			annots = dn.annots
		}
		if err := validateValue(t, value, valuePath, v.opts.StrictValidation, v.out); err != nil {
			return err
		}
		if err := v.validateAnnotations(elemNode, annots, valuePath); err != nil {
			return err
		}
		if t.leafRef != nil {
			if err := v.checkLeafRef(referring[i], t.leafRef, valuePath); err != nil {
				return err
			}
		}
	}
	return nil
}

func (v *validator) validateAnnotations(xn *xnode, annots []annotation, path string) error {
	for i, a := range annots {
		val := a.value
		if xn != nil && i < len(xn.attrs) {
			val = xn.attrs[i].leafValue
		}
		if a.def == nil {
			continue
		}
		if a.def.isImplicitBool {
			if !val.val.IsValid() {
				v.report("%s/@%s: expected true or false", path, a.def.name)
			}
			continue
		}
		if !a.def.hasType || a.def.isLeafRef || a.def.typ == nil {
			continue
		}
		if err := validateValue(a.def.typ, val, path+"/@"+a.def.name, v.opts.StrictValidation, v.out); err != nil {
			return err
		}
	}
	return nil
}

// checkLeafRef checks that the leaf n refers to an existing node. A path outside
// the supported subset is skipped unless StrictValidation is set.
func (v *validator) checkLeafRef(n *xnode, ref *leafRef, path string) error {
	found, err := v.view.refersTo(n, ref, n.leafValue, 0)
	switch {
	case errors.Is(err, errLeafRefPath):
		if v.opts.StrictValidation {
			return fmt.Errorf("%w: %s: leafref path %q: %w", ErrUnsupportedValidation, path, ref.text, err)
		}
		return nil
	case err != nil:
		return fmt.Errorf("%s: cannot evaluate leafref path %q: %w", path, ref.text, err)
	case found == missing:
		v.report("%s: leafref value %s has no matching instance at path %q", path, encodeLeafJSON(n.leafValue, n.schema), ref.text)
	}
	return nil
}

// missing checks an absent node whose when conditions (if any) hold: it must
// not be mandatory or require elements, and an absent non-presence container
// is validated as an empty one.
func (v *validator) missing(parent *xnode, sn cambium.SchemaNodeRef, path string) error {
	active, err := schemaNodeActiveForMissing(v.view, parent, sn)
	if err != nil {
		return err
	}
	if !active {
		return nil
	}
	if sn.IsMandatory() {
		v.report("missing mandatory node %s", path)
	}
	if minE, ok := sn.MinElements(); ok && minE > 0 {
		v.report("%s has 0 entries, fewer than min-elements %d", path, minE)
	}
	if sn.IsLeaf() || sn.IsLeafList() {
		if t := v.schema.leafType(sn); t.leafRef != nil {
			for i, defNode := range matchingChildXNodes(parent, sn) {
				valuePath := path
				if sn.IsLeafList() {
					valuePath = fmt.Sprintf("%s[%d]", path, i)
				}
				if err := v.checkLeafRef(defNode, t.leafRef, valuePath); err != nil {
					return err
				}
			}
		}
	}
	if sn.IsContainer() && !sn.IsPresenceContainer() {
		childXNode := firstMatchingChildXNode(parent, sn)
		if childXNode == nil {
			childXNode = dummyMissingNode(parent, sn)
		}
		if err := v.level(childXNode, levelSchema(sn), nil, path); err != nil {
			return err
		}
	}
	return nil
}

// choice checks that at most one case has data and that a mandatory choice
// has one, then validates the selected case only: constraints inside the
// other cases do not apply (RFC 7950 §7.9). With data in several cases, the
// first is validated, as libyang does.
func (v *validator) choice(parent *xnode, choice cambium.SchemaNodeRef, present levelIndex, path string) error {
	var withData []cambium.SchemaNodeRef
	for _, c := range choiceCases(choice) {
		if caseHas(c, present, instantiated) {
			withData = append(withData, c)
		}
	}
	if len(withData) > 1 {
		v.report("%s: data for both cases %q and %q of choice %q exist", displayPath(path), withData[0].Name(), withData[1].Name(), choice.Name())
	}
	selected, ok := dataCase(choice, present)
	if !ok {
		if choice.IsMandatory() {
			active, err := choiceActive(v.view, parent, choice)
			if err != nil {
				return err
			}
			if active {
				v.report("missing mandatory choice %s/%s", path, choice.Name())
			}
		}
		return nil
	}
	return v.nodes(parent, caseSchema(selected), present, path)
}

func displayPath(path string) string {
	if path == "" {
		return "/"
	}
	return path
}

func schemaNodeActiveForMissing(view *dataView, parent *xnode, sn cambium.SchemaNodeRef) (bool, error) {
	active, err := conditionsHold(view, parent, sn)
	return active == exists, err
}

// conditionsHold reports whether the conditions of an absent node allow it to exist. While
// the tree is being settled, the result can be undecided.
func conditionsHold(view *dataView, parent *xnode, sn cambium.SchemaNodeRef) (existence, error) {
	whens := conditions(sn)
	if len(whens) == 0 {
		return exists, nil
	}
	hold := exists
	dummy := dummyMissingNode(parent, sn)
	for _, w := range whens {
		contextNode := missingConstraintContext(parent, dummy, w.depth)
		if contextNode == nil {
			return missing, nil
		}
		ev := constraintEvaluator(view, contextNode, w.holder, w.PrefixScope(), w.excluded)
		if w.depth == 0 {
			ev.dummy = dummy
		}
		disposition, err := constraintDisposition(ev, w.Expression(), ectx{node: contextNode, pos: 1, size: 1})
		if err != nil {
			return missing, fmt.Errorf("%s: when %q: %w", xnodePath(dummy), w.Expression(), err)
		}
		switch disposition {
		case predicateTrue:
		case predicateUndecided:
			hold = undecided
		default:
			return missing, nil
		}
	}
	return hold, nil
}

// dummyMissingNode stands for an absent node that a condition is about. It is
// not among the children of its parent (see evaluator.kids).
func dummyMissingNode(parent *xnode, sn cambium.SchemaNodeRef) *xnode {
	return &xnode{name: sn.Name(), ns: sn.Namespace(), leaf: sn.IsLeaf() || sn.IsLeafList(), schema: sn, hasSchema: true, parent: parent}
}

func missingConstraintContext(parent, dummy *xnode, ancestorDepth int) *xnode {
	if ancestorDepth == 0 {
		return dummy
	}
	n := parent
	for i := 1; i < ancestorDepth && n != nil; i++ {
		n = n.parent
	}
	return n
}

func firstMatchingChildXNode(parent *xnode, sn cambium.SchemaNodeRef) *xnode {
	nodes := matchingChildXNodes(parent, sn)
	if len(nodes) == 0 {
		return nil
	}
	return nodes[0]
}

func matchingChildXNodes(parent *xnode, sn cambium.SchemaNodeRef) []*xnode {
	if parent == nil {
		return nil
	}
	return parent.childrenNamed(schemaNodeKey(sn))
}

func checkElements(sn cambium.SchemaNodeRef, count int, path string, out *[]string) {
	if minE, ok := sn.MinElements(); ok && int64(count) < int64(minE) {
		*out = append(*out, fmt.Sprintf("%s has %d entries, fewer than min-elements %d", path, count, minE))
	}
	if maxE, ok := sn.MaxElements(); ok && int64(count) > int64(maxE) {
		*out = append(*out, fmt.Sprintf("%s has %d entries, more than max-elements %d", path, count, maxE))
	}
}

// checkListKeys verifies every list entry carries all key leaves and that the
// key tuples are unique across entries (invariant-neutral: key order in the
// tuple follows key-statement order, and entries are not reordered).
func checkListKeys(sn cambium.SchemaNodeRef, dn *node, listNodes []*xnode, path string, out *[]string) {
	keys := childRefs(sn.ListKeys())
	if len(keys) == 0 {
		return
	}
	seen := make(map[string]bool, len(dn.entries))
	for i, entry := range dn.entries {
		// Keys are looked up by qualified (module, name) identity: a same-named
		// leaf augmented in from another module is not the key.
		byKey := make(map[nodeKey]*node, len(entry))
		for _, e := range entry {
			byKey[dataNodeKey(e)] = e
		}
		var listParent *xnode
		if i < len(listNodes) {
			listParent = listNodes[i]
		}
		tuple := make([]string, 0, len(keys))
		var joined strings.Builder
		complete := true
		for _, k := range keys {
			kn := byKey[schemaNodeKey(k)]
			if kn == nil {
				*out = append(*out, fmt.Sprintf("%s[%d] is missing key leaf %q", path, i, k.Name()))
				complete = false
				continue
			}
			val := kn.value
			if xn := listParent.leafNamed(schemaNodeKey(k)); xn != nil {
				val = xn.leafValue
			}
			tuple = append(tuple, string(encodeLeafJSON(val, k)))
			joined.WriteString(val.key() + "\x00")
		}
		if !complete {
			continue
		}
		if seen[joined.String()] {
			*out = append(*out, fmt.Sprintf("%s has a duplicate key %v", path, tuple))
		}
		seen[joined.String()] = true
	}
}

func checkLeafListUnique(dn *node, settled []*xnode, path string, out *[]string) {
	seen := make(map[string]bool, len(dn.values))
	for i, v := range dn.values {
		if len(settled) == len(dn.values) {
			v = settled[i].leafValue
		}
		value := v.key()
		if seen[value] {
			*out = append(*out, fmt.Sprintf("%s[%d] has a duplicate leaf-list value", path, i))
			continue
		}
		seen[value] = true
	}
}
