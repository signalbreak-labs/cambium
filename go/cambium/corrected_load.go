// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package cambium

import (
	"fmt"
	"maps"

	"github.com/signalbreak-labs/cambium/go/internal/yangparse"
)

// RegisterCorrectedSources reserves one explicit snapshot per module name
// before the first load. The snapshot wins over search paths for roots and
// imports. Other revisions of the same name are rejected. Build requires
// every registered correction to have participated in the successful load.
func (b *ContextBuilder) RegisterCorrectedSources(sources ...CorrectedSource) error {
	if err := b.ensureMutable(); err != nil {
		return err
	}
	c := b.ctx
	if len(c.loadOrder) != 0 {
		return wrap("context builder", fmt.Errorf("register corrected sources before loading modules"))
	}
	catalog := maps.Clone(c.sourceCatalog)
	if catalog == nil {
		catalog = make(map[sourceIdentity]string)
	}
	for _, s := range sources {
		if s.name == "" {
			return wrap("context builder", fmt.Errorf("empty corrected source"))
		}
		for id, path := range catalog {
			if path == s.path || id.kind == "module" && id.name == s.name {
				return wrap("context builder", fmt.Errorf("conflicting registration for corrected module %q: %s and %s", s.name, path, s.path))
			}
		}
		catalog[sourceIdentity{kind: "module", name: s.name, revision: s.revision}] = s.path
	}
	c.sourceCatalog = catalog
	c.correctedSources = append(c.correctedSources, sources...)
	return nil
}

func (c *Context) correctedModule(name string) (CorrectedSource, bool) {
	for _, s := range c.correctedSources {
		if s.name == name {
			return s, true
		}
	}
	return CorrectedSource{}, false
}

func (c *Context) moduleText(path string) (string, error) {
	for _, s := range c.correctedSources {
		if s.path == path {
			return s.text, nil
		}
	}
	return yangparse.ReadFile(path)
}

// Verify the final module set, not attempted loads. In particular a failed
// import chain is rolled back and cannot satisfy a correction.
func (c *Context) checkCorrections() error {
	for _, s := range c.correctedSources {
		m := c.modulesByKey[moduleKey(s.name, s.revision)]
		if m == nil || m.stmt == nil || m.file != s.path {
			return fmt.Errorf("%w: unused corrected module %q from %s", ErrStaleCorrection, s.name, s.path)
		}
	}
	return nil
}

// SourceRewrites returns independent records for corrected modules, requested
// modules first and then transitive imports, in each group's load order.
func (r LoadReport) SourceRewrites() []SourceRewrite {
	var out []SourceRewrite
	for _, group := range [][]ModuleLoadInfo{r.RequestedModules, r.TransitiveImports} {
		for _, info := range group {
			if m := info.Module.mod; m != nil {
				out = append(out, m.rewrites...)
			}
		}
	}
	return out
}
