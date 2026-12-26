// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package cambium

import (
	"fmt"
	"slices"
	"strings"

	"github.com/signalbreak-labs/cambium/go/internal/yangparse"
)

// BuildForSchemaPaths consumes an empty builder and returns a frozen context
// for ProjectSchemaPaths on origin. Supply a known-valid model set, unchanged
// during the call, with every candidate module name in implementation order,
// including origin and reverse augment, identity and deviation modules.
// Each name loads as LoadModule(name, nil, nil).
//
// Only the supplied absolute schema paths and their descendants are in scope.
// Other projections and Children on ancestors may silently omit nodes. Do not
// use this context for datastore validation or full schema enumeration.
//
// This reads candidate declarations but can avoid compiling independent sibling
// augments. Uncertain dependencies retain the full set. Build validates only
// retained modules. Inspect LoadReport for those modules. ProjectSchemaPaths
// resolves the paths and reports missing targets after the build.
func (b *ContextBuilder) BuildForSchemaPaths(origin string, candidates, paths []string) (*Context, error) {
	if err := b.ensureMutable(); err != nil {
		return nil, err
	}
	c := b.ctx
	if len(c.loadOrder) != 0 || origin == "" || !slices.Contains(candidates, origin) || len(paths) == 0 {
		return nil, wrap("context builder", fmt.Errorf("schema paths require an empty builder, an origin in the candidate list and at least one path"))
	}
	for _, path := range paths {
		if !validAbsoluteSchemaNodeID(path, true) {
			return nil, wrap("context builder", fmt.Errorf("invalid absolute schema path %q", path))
		}
	}
	// Use the loader itself to resolve filenames, revision pins and imports.
	// Schema expansion is deferred to Build, so the planning pass stays small.
	initial := c.snapshot()
	for _, name := range candidates {
		if err := b.LoadModule(name, nil, nil); err != nil {
			c.restore(initial)
			return nil, err
		}
	}
	if slices.Equal(initial.searchPaths, c.searchPaths) {
		c.pruneSiblingAugments(origin, paths)
	}
	ctx, err := b.Build()
	if err != nil {
		c.restore(initial)
		return nil, err
	}
	return ctx, nil
}

func (c *Context) pruneSiblingAugments(origin string, paths []string) {
	root := c.modules[origin]
	// An identityref default on an unrelated sibling can promote a module
	// during compilation, after the planning pass has finished.
	if root == nil || c.refImplemented || c.validationMode != ValidationStrict || len(c.loadWarnings) > 0 || len(c.enabledFeatures) > 0 {
		return
	}
	// Only prune beside a selected branch of a top-level container. Comparing
	// local names conservatively retains every possible namespace match.
	branches := map[string]bool{}
	top := ""
	for _, path := range paths {
		parts := strings.Split(path[1:], "/")
		if len(parts) < 2 {
			return
		}
		pfx, name, ok := strings.Cut(parts[0], ":")
		if !ok || (pfx != origin && pfx != root.prefix) || (top != "" && top != name) {
			return
		}
		top = name
		branches[localName(parts[1])] = true
	}
	if !slices.ContainsFunc(direct(root.stmt, "container"), func(s *yangparse.Statement) bool { return s.Argument == top }) {
		return
	}

	// An imported module can contribute types or identities even if it has
	// no data at a projected path. Never prune one or any registered source.
	needed := map[string]bool{origin: true}
	for id := range c.sourceCatalog {
		needed[id.name] = true
	}
	for _, m := range c.loadOrder {
		if c.modules[m.name] != m || c.modulesByNS[m.namespace] != m || len(m.submodules) > 0 || projectionCrossReference(m.stmt) {
			return
		}
		for _, dep := range m.imports {
			needed[dep.Name] = true
		}
	}
	// Keep discovery order even when an excluded candidate imported a
	// retained module before its explicit request. The checks above guarantee
	// unique names and namespaces, so no fallback index entry is needed.
	c.loadOrder = slices.DeleteFunc(c.loadOrder, func(m *moduleData) bool {
		if !m.requested || needed[m.name] || !independentAugments(m, root, top, branches) {
			return false
		}
		delete(c.modules, m.name)
		delete(c.modulesByKey, moduleKey(m.name, m.revision))
		delete(c.modulesByNS, m.namespace)
		delete(c.modulesByNSKey, moduleKey(m.namespace, m.revision))
		return true
	})
}

// XPath and deviations can reach beyond the selected branch, including
// through a wildcard or an implicit ancestor. Leave their graph intact.
func projectionCrossReference(s *yangparse.Statement) bool {
	switch s.Keyword {
	case "deviation", "when", "must", "if-feature":
		return true
	case "type":
		if s.Argument == "leafref" || s.Argument == "instance-identifier" {
			return true
		}
	}
	return slices.ContainsFunc(s.SubStatements(), projectionCrossReference)
}

func independentAugments(m, root *moduleData, top string, branches map[string]bool) bool {
	// Omitting a root must not drop an extra dependency that could contribute
	// identity values or reverse amendments to another implemented module.
	for _, dep := range m.imports {
		if dep.Name != root.name && !slices.ContainsFunc(root.imports, func(imp Import) bool { return imp.Name == dep.Name }) {
			return false
		}
	}
	groups := map[string]*yangparse.Statement{}
	var augments []*yangparse.Statement
	for _, st := range m.stmt.SubStatements() {
		switch st.Keyword {
		case "yang-version", "namespace", "prefix", "import", "organization", "contact", "description", "reference", "revision", "typedef":
		case "grouping":
			if groups[st.Argument] != nil {
				return false
			}
			groups[st.Argument] = st
		case "augment":
			augments = append(augments, st)
		default:
			return false
		}
	}
	for _, a := range augments {
		if !validAbsoluteSchemaNodeID(a.Argument, true) {
			return false
		}
		steps := strings.Split(a.Argument[1:], "/")
		if m.resolveSourceQNameModule(steps[0]) != root || localName(steps[0]) != top {
			return false
		}
		if len(steps) > 1 {
			if branches[localName(steps[1])] {
				return false
			}
			continue
		}
		for _, st := range a.SubStatements() {
			if st.Keyword == "uses" && len(st.SubStatements()) == 0 {
				st = groups[st.Argument]
				if st == nil || !unselectedChildren(st.SubStatements(), branches) {
					return false
				}
			} else if !unselectedChildren([]*yangparse.Statement{st}, branches) {
				return false
			}
		}
	}
	return len(augments) > 0
}

func unselectedChildren(children []*yangparse.Statement, branches map[string]bool) bool {
	for _, child := range children {
		switch child.Keyword {
		case "leaf", "leaf-list", "list", "container", "anyxml", "anydata":
			if branches[child.Argument] {
				return false
			}
		default:
			return false
		}
	}
	return true
}
