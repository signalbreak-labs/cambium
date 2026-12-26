// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend

import (
	"errors"
	"fmt"
	"slices"

	"github.com/signalbreak-labs/cambium/go/cambium"
	"github.com/signalbreak-labs/cambium/go/internal/libyang"
)

// LoadReport is an immutable record of source corrections for a native batch.
type LoadReport struct {
	rewrites []cambium.SourceRewrite
}

// SourceRewrites returns the corrections in source registration order, with
// each source's edits in application order. It remains valid after Close.
func (r LoadReport) SourceRewrites() []cambium.SourceRewrite {
	return slices.Clone(r.rewrites)
}

// LoadReport returns a snapshot of applied source corrections. Ordinary
// loads have no corrections.
func (c *Context) LoadReport() LoadReport {
	if c == nil || c.report == nil {
		return LoadReport{}
	}
	return *c.report
}

// LoadModulesWithSources loads a batch using explicit corrected snapshots for
// the named modules, including imports. Every source must be used. A nonempty
// set of corrections freezes the module set on success so later loads cannot
// bypass it. With no sources this behaves like LoadModules.
func LoadModulesWithSources(searchPaths, names []string, options LoadOptions, sources ...cambium.CorrectedSource) (*Context, error) {
	modules := make([]libyang.ModuleSource, len(sources))
	for i, s := range sources {
		modules[i] = libyang.ModuleSource{Name: s.Name(), Revision: s.Revision(), Text: s.Text()}
	}
	raw, err := libyang.LoadModulesWithSources(searchPaths, names, options.ImplementReferences, modules)
	if err != nil {
		if errors.Is(err, libyang.ErrUnusedSource) {
			err = fmt.Errorf("%w: %w", cambium.ErrStaleCorrection, err)
		}
		return nil, wrap("load modules", err)
	}
	c := &Context{raw: raw}
	if len(sources) > 0 {
		c.report = &LoadReport{}
	}
	for _, s := range sources {
		c.report.rewrites = append(c.report.rewrites, s.SourceRewrites()...)
	}
	return c, nil
}
