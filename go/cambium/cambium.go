// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

// Package cambium is the default pure-Go schema and codegen surface of Cambium.
//
// It builds an ordered schema IR from Cambium's internal YANG parser adapter.
// Backend data parsing, validation, and serialization live in optional backend
// packages.
package cambium

import (
	"bytes"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/signalbreak-labs/cambium/go/internal/yangparse"
)

const memoryModuleSource = "<memory>"

// RuleCode is a stable Cambium diagnostic code (see spec/rule-codes.md). The
// same failure yields the same code in Rust and Go where the selected tier
// supports the operation.
type RuleCode string

const (
	// RuleCodeUnknown is the unclassified fallback (CAMBIUM_E0000).
	RuleCodeUnknown RuleCode = "CAMBIUM_E0000"
	// RuleCodeContext is a context/schema setup error (CAMBIUM_E0001).
	RuleCodeContext RuleCode = "CAMBIUM_E0001"
	// RuleCodeParse is a data parse error (CAMBIUM_E0002).
	RuleCodeParse RuleCode = "CAMBIUM_E0002"
	// RuleCodeValidate is an RFC-7950 validation error (CAMBIUM_E0003).
	RuleCodeValidate RuleCode = "CAMBIUM_E0003"
	// RuleCodeSerialize is a serialization error (CAMBIUM_E0004).
	RuleCodeSerialize RuleCode = "CAMBIUM_E0004"
	// RuleCodeOrderedList is a path/positional list-operation error (CAMBIUM_E0005).
	RuleCodeOrderedList RuleCode = "CAMBIUM_E0005"
	// RuleCodeDataPath is a data-tree access/mutation by path or XPath (CAMBIUM_E0006).
	RuleCodeDataPath RuleCode = "CAMBIUM_E0006"
	// RuleCodeStale is a data handle used after an invalidating mutation (CAMBIUM_E0007).
	RuleCodeStale RuleCode = "CAMBIUM_E0007"
)

func codeForOp(op string) RuleCode {
	switch op {
	case "new context", "context builder", "set search path", "unset search path", "set features", "load module", "schema tree", "schema diff":
		return RuleCodeContext
	case "parse", "parse op":
		return RuleCodeParse
	case "validate", "merge":
		return RuleCodeValidate
	case "serialize":
		return RuleCodeSerialize
	case "user ordered list", "user ordered leaf list", "user ordered view",
		"insert first", "insert last",
		"insert before", "insert after", "move before", "move after":
		return RuleCodeOrderedList
	case "get", "try get", "exists", "select", "new path", "set value",
		"remove path", "unlink path", "add defaults", "root nodes",
		"children", "siblings", "schema", "value", "diff", "diff apply":
		return RuleCodeDataPath
	case "duplicate":
		return RuleCodeSerialize
	default:
		return RuleCodeUnknown
	}
}

// Error wraps a failed Cambium operation. It supports errors.Is/As via Unwrap
// and carries a stable RuleCode.
type Error struct {
	// Code is the stable rule code.
	Code RuleCode
	// Op is the operation that failed.
	Op string
	// Err is the underlying cause.
	Err error
}

func (e *Error) Error() string {
	return fmt.Sprintf("[%s] %s: %v", e.Code, e.Op, e.Err)
}

// RuleCode returns the stable diagnostic code for this error.
func (e *Error) RuleCode() RuleCode { return e.Code }

// Unwrap returns the underlying error so errors.Is/As work.
func (e *Error) Unwrap() error { return e.Err }

func wrap(op string, err error) error {
	if err == nil {
		return nil
	}
	return &Error{Code: codeForOp(op), Op: op, Err: err}
}

// ContextFlags controls context creation. The pure-Go default has no internal
// yang-library module to suppress, but the public shape mirrors the
// backend/Rust builder and the relevant loading flags are honored.
type ContextFlags struct {
	NoYangLibrary       bool
	AllImplemented      bool
	RefImplemented      bool
	DisableSearchdirCwd bool
}

// ValidationMode controls how strictly schema source defects are handled during
// context loading.
type ValidationMode uint8

const (
	// ValidationStrict enforces RFC-compatible source validation. It is the
	// default and rejects duplicate or out-of-order revision dates unless
	// explicitly allowed.
	ValidationStrict ValidationMode = iota
	// ValidationVendorCompatible permits selected real-world vendor source
	// defects and reports each relaxation as a LoadReport warning.
	ValidationVendorCompatible
)

// RevisionPolicy controls which direct module and submodule revision declarations
// the loader accepts with a warning. In strict mode the zero value enforces both
// checks. Vendor-compatible mode already allows both.
type RevisionPolicy struct {
	// AllowDuplicateDates preserves each declaration of a repeated date.
	AllowDuplicateDates bool
	// AllowOutOfOrderDates accepts dates outside newest-first order.
	AllowOutOfOrderDates bool
}

type sourceValidation struct {
	validationMode ValidationMode
	revisionPolicy RevisionPolicy
}

func (v sourceValidation) effectiveRevisionPolicy() RevisionPolicy {
	if v.validationMode == ValidationVendorCompatible {
		return RevisionPolicy{AllowDuplicateDates: true, AllowOutOfOrderDates: true}
	}
	return v.revisionPolicy
}

// DeviationPolicy selects how loaded deviation modules change the effective
// schema. The zero value applies every deviation. IgnoreAll retains declaration
// metadata while suppressing all effects; it takes precedence over
// IgnoreNotSupported, which suppresses only removals. The policy is applied
// before any static schema reference is validated.
type DeviationPolicy struct {
	IgnoreNotSupported bool
	IgnoreAll          bool
}

// FeaturePolicy controls whether if-feature conditions filter declarations from
// the pure-Go schema. The zero value evaluates conditions against SetFeatures.
type FeaturePolicy struct {
	// RetainAll preserves every feature-gated declaration, including mutually
	// exclusive conditions, for schema analysis and generation. Conditions and
	// references are still validated and their metadata is retained. This does
	// not select a realizable device feature set: FeatureValue and the enabled /
	// disabled feature lists in LoadReport still report evaluated SetFeatures
	// selections. All other schema validation and deviation policies still apply.
	RetainAll bool
}

func validValidationMode(mode ValidationMode) bool {
	return mode == ValidationStrict || mode == ValidationVendorCompatible
}

// ContextBuilder is the mutable phase for constructing a frozen Context. Do not
// share a builder across goroutines without external synchronization.
type ContextBuilder struct {
	ctx   *Context
	built bool
}

// NewContextBuilder creates a mutable pure-Go context builder.
func NewContextBuilder(flags ContextFlags) (*ContextBuilder, error) {
	ctx, err := newContext(flags)
	if err != nil {
		return nil, err
	}
	return &ContextBuilder{ctx: ctx}, nil
}

func (b *ContextBuilder) ensureMutable() error {
	if b == nil || b.ctx == nil {
		return wrap("context builder", fmt.Errorf("nil context builder"))
	}
	if b.built {
		return wrap("context builder", fmt.Errorf("context builder has already built a context"))
	}
	// Copies share the context, which is the authority on lifecycle state.
	return b.ctx.ensureMutable("context builder")
}

// SearchPath appends a directory to the builder's module search path.
func (b *ContextBuilder) SearchPath(path string) error {
	if err := b.ensureMutable(); err != nil {
		return err
	}
	return b.ctx.SetSearchPath(path)
}

// UnsetSearchPath removes a directory from the builder's module search path.
func (b *ContextBuilder) UnsetSearchPath(path string) error {
	if err := b.ensureMutable(); err != nil {
		return err
	}
	return b.ctx.UnsetSearchPath(path)
}

// SearchPaths returns a stable snapshot of the builder's configured module
// search path. The implicit current working directory is not included.
func (b *ContextBuilder) SearchPaths() []string {
	if b == nil || b.ctx == nil {
		return nil
	}
	return b.ctx.SearchPaths()
}

// SetFeatures replaces the enabled feature set for module in the builder.
func (b *ContextBuilder) SetFeatures(module string, features []string) error {
	if err := b.ensureMutable(); err != nil {
		return err
	}
	return b.ctx.SetFeatures(module, features)
}

// SetFeaturePolicy controls declaration retention for every loaded module and
// submodule, including transitive dependencies. It must be called before Build.
func (b *ContextBuilder) SetFeaturePolicy(policy FeaturePolicy) error {
	if err := b.ensureMutable(); err != nil {
		return err
	}
	// Builder values can be copied before Build; the shared context remains
	// the authority on whether mutation is allowed after another copy builds.
	if err := b.ctx.ensureMutable("set feature policy"); err != nil {
		return err
	}
	if b.ctx.featurePolicy != policy {
		b.ctx.featurePolicy = policy
		b.ctx.dirty = true
	}
	return nil
}

// SetValidationMode selects strict RFC validation or explicit vendor-compatible
// loading for this builder. The default is ValidationStrict.
func (b *ContextBuilder) SetValidationMode(mode ValidationMode) error {
	if err := b.ensureMutable(); err != nil {
		return err
	}
	if !validValidationMode(mode) {
		return wrap("context builder", fmt.Errorf("invalid validation mode %d", mode))
	}
	b.ctx.validationMode = mode
	return nil
}

// SetRevisionPolicy selects the revision checks for subsequent source registrations
// and loads. Configure it before registering or loading sources for a uniform policy.
func (b *ContextBuilder) SetRevisionPolicy(policy RevisionPolicy) error {
	if err := b.ensureMutable(); err != nil {
		return err
	}
	b.ctx.revisionPolicy = policy
	return nil
}

// SetDeviationPolicy selects the deviation policy for this builder. The default
// applies every deviation of every loaded module.
func (b *ContextBuilder) SetDeviationPolicy(policy DeviationPolicy) error {
	if err := b.ensureMutable(); err != nil {
		return err
	}
	if b.ctx.deviationPolicy != policy {
		b.ctx.deviationPolicy = policy
		b.ctx.dirty = true
	}
	return nil
}

// LoadModule loads an implemented module, optionally pinned to revision, and
// optionally enables features for that module before schema materialization.
func (b *ContextBuilder) LoadModule(name string, revision *string, features []string) error {
	if err := b.ensureMutable(); err != nil {
		return err
	}
	snap := b.ctx.snapshot()
	if features != nil {
		if err := b.ctx.SetFeatures(name, features); err != nil {
			b.ctx.restore(snap)
			return err
		}
	}
	if err := b.ctx.loadModuleByName(name, revision, true, true); err != nil {
		b.ctx.restore(snap)
		return err
	}
	return nil
}

// LoadModuleFromPath loads an implemented module directly from path.
func (b *ContextBuilder) LoadModuleFromPath(path string) error {
	if err := b.ensureMutable(); err != nil {
		return err
	}
	snap := b.ctx.snapshot()
	if _, err := b.ctx.loadModulePath(path, true, true); err != nil {
		b.ctx.restore(snap)
		return wrap("load module", err)
	}
	return nil
}

// LoadModuleStr loads an implemented module from an in-memory YANG source.
func (b *ContextBuilder) LoadModuleStr(source string) error {
	if err := b.ensureMutable(); err != nil {
		return err
	}
	snap := b.ctx.snapshot()
	if _, err := b.ctx.loadModuleSource(source, memoryModuleSource, true, true); err != nil {
		b.ctx.restore(snap)
		return wrap("load module", err)
	}
	return nil
}

// Build consumes the mutable phase and returns a frozen schema context that may
// be shared by goroutines for read-only schema access.
func (b *ContextBuilder) Build() (*Context, error) {
	if err := b.ensureMutable(); err != nil {
		return nil, err
	}
	if err := b.ctx.checkCorrections(); err != nil {
		return nil, wrap("context builder", err)
	}
	if err := b.ctx.rebuildIfDirty(); err != nil {
		return nil, wrap("context builder", err)
	}
	for _, s := range b.ctx.correctedSources {
		b.ctx.modulesByKey[moduleKey(s.name, s.revision)].rewrites = s.rewrites
	}
	b.ctx.correctedSources = nil
	b.built = true
	b.ctx.frozen = true
	return b.ctx, nil
}

// Context is a pure-Go YANG schema loading context. Contexts returned by
// ContextBuilder.Build are frozen and may be shared by goroutines for read-only
// schema access. Contexts created by NewContext remain mutable until the caller
// stops loading modules; mutators, dirty rebuilds, and Close must not race with
// other operations.
type Context struct {
	sourceValidation
	searchPaths      []string
	sourceCatalog    map[sourceIdentity]string
	correctedSources []CorrectedSource
	modules          map[string]*moduleData
	modulesByKey     map[string]*moduleData
	modulesByNS      map[string]*moduleData
	modulesByNSKey   map[string]*moduleData
	loadOrder        []*moduleData
	enabledFeatures  map[string]map[string]struct{}
	allImplemented   bool
	refImplemented   bool
	searchCwd        bool
	deviationPolicy  DeviationPolicy
	refinementPolicy RefinementPolicy
	featurePolicy    FeaturePolicy
	loadWarnings     []Diagnostic
	dirty            bool
	frozen           bool
	closed           bool
	// importing holds the modules whose imports, and including the
	// submodules whose includes, are being loaded, outermost first; an
	// import or include of an entry closes a cycle.
	importing []*moduleData
	including []*yangparse.Statement
	// build holds the per-rebuild schema node budget and resolution memos
	// (schema_budget.go).
	build buildState
}

type contextSnapshot struct {
	searchPaths      []string
	modules          map[string]*moduleData
	modulesByKey     map[string]*moduleData
	modulesByNS      map[string]*moduleData
	modulesByNSKey   map[string]*moduleData
	loadOrder        []*moduleData
	enabledFeatures  map[string]map[string]struct{}
	sourceValidation sourceValidation
	loadWarnings     []Diagnostic
	dirty            bool
	modulesState     []moduleDataSnapshot
}

type moduleDataSnapshot struct {
	mod               *moduleData
	namespace         string
	prefix            string
	revision          string
	file              string
	stmt              *yangparse.Statement
	implemented       bool
	submodules        []*submoduleData
	imports           []Import
	importByPfx       map[string]*moduleData
	sourceImportByPfx map[*yangparse.Statement]map[string]*moduleData
	requested         bool
}

// NewContext creates an empty mutable pure-Go schema context. Prefer
// NewContextBuilder when a frozen, concurrently readable context is needed.
func NewContext() (*Context, error) {
	return newContext(ContextFlags{})
}

func newContext(flags ContextFlags) (*Context, error) {
	return &Context{
		modules:         make(map[string]*moduleData),
		modulesByKey:    make(map[string]*moduleData),
		modulesByNS:     make(map[string]*moduleData),
		modulesByNSKey:  make(map[string]*moduleData),
		enabledFeatures: make(map[string]map[string]struct{}),
		allImplemented:  flags.AllImplemented,
		refImplemented:  flags.RefImplemented,
		searchCwd:       !flags.DisableSearchdirCwd,
	}, nil
}

// Close releases context-owned schema state. It is idempotent, but must not race
// with reads or mutators.
func (c *Context) Close() {
	if c == nil {
		return
	}
	c.closed = true
	c.searchPaths = nil
	c.sourceCatalog = nil
	c.modules = nil
	c.modulesByKey = nil
	c.modulesByNS = nil
	c.modulesByNSKey = nil
	c.loadOrder = nil
	c.enabledFeatures = nil
	c.loadWarnings = nil
	c.dirty = false
}

// IsFrozen reports whether c is a live, read-only context returned by Build.
// Nil, mutable, and closed contexts return false.
func (c *Context) IsFrozen() bool { return c != nil && c.frozen && !c.closed }

func (c *Context) snapshot() contextSnapshot {
	snap := contextSnapshot{
		searchPaths:      append([]string(nil), c.searchPaths...),
		modules:          cloneModuleMap(c.modules),
		modulesByKey:     cloneModuleMap(c.modulesByKey),
		modulesByNS:      cloneModuleMap(c.modulesByNS),
		modulesByNSKey:   cloneModuleMap(c.modulesByNSKey),
		loadOrder:        append([]*moduleData(nil), c.loadOrder...),
		enabledFeatures:  cloneFeatureMap(c.enabledFeatures),
		sourceValidation: c.sourceValidation,
		loadWarnings:     append([]Diagnostic(nil), c.loadWarnings...),
		dirty:            c.dirty,
	}
	for _, mod := range c.loadOrder {
		if mod == nil {
			continue
		}
		snap.modulesState = append(snap.modulesState, moduleDataSnapshot{
			mod:               mod,
			namespace:         mod.namespace,
			prefix:            mod.prefix,
			revision:          mod.revision,
			file:              mod.file,
			stmt:              mod.stmt,
			implemented:       mod.implemented,
			submodules:        append([]*submoduleData(nil), mod.submodules...),
			imports:           append([]Import(nil), mod.imports...),
			importByPfx:       cloneModuleMap(mod.importByPfx),
			sourceImportByPfx: cloneSourceImportMap(mod.sourceImportByPfx),
			requested:         mod.requested,
		})
	}
	return snap
}

func (c *Context) restore(snap contextSnapshot) {
	c.searchPaths = snap.searchPaths
	c.modules = snap.modules
	c.modulesByKey = snap.modulesByKey
	c.modulesByNS = snap.modulesByNS
	c.modulesByNSKey = snap.modulesByNSKey
	c.loadOrder = snap.loadOrder
	c.enabledFeatures = snap.enabledFeatures
	c.sourceValidation = snap.sourceValidation
	c.loadWarnings = snap.loadWarnings
	c.dirty = snap.dirty
	for _, state := range snap.modulesState {
		mod := state.mod
		if mod == nil {
			continue
		}
		mod.namespace = state.namespace
		mod.prefix = state.prefix
		mod.revision = state.revision
		mod.file = state.file
		mod.stmt = state.stmt
		mod.implemented = state.implemented
		mod.submodules = state.submodules
		mod.imports = state.imports
		mod.importByPfx = state.importByPfx
		mod.sourceImportByPfx = state.sourceImportByPfx
		mod.requested = state.requested
	}
}

func (c *Context) addLoadWarnings(warnings []Diagnostic) {
	if len(warnings) == 0 {
		return
	}
	c.loadWarnings = append(c.loadWarnings, warnings...)
}

func cloneModuleMap(in map[string]*moduleData) map[string]*moduleData {
	if in == nil {
		return nil
	}
	out := make(map[string]*moduleData, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func cloneSourceImportMap(in map[*yangparse.Statement]map[string]*moduleData) map[*yangparse.Statement]map[string]*moduleData {
	if in == nil {
		return nil
	}
	out := make(map[*yangparse.Statement]map[string]*moduleData, len(in))
	for source, imports := range in {
		out[source] = cloneModuleMap(imports)
	}
	return out
}

func cloneFeatureMap(in map[string]map[string]struct{}) map[string]map[string]struct{} {
	if in == nil {
		return nil
	}
	out := make(map[string]map[string]struct{}, len(in))
	for module, features := range in {
		copied := make(map[string]struct{}, len(features))
		for feature := range features {
			copied[feature] = struct{}{}
		}
		out[module] = copied
	}
	return out
}

func (c *Context) ensureMutable(op string) error {
	if c == nil {
		return wrap(op, fmt.Errorf("nil context"))
	}
	if c.closed {
		return wrap(op, fmt.Errorf("context is closed"))
	}
	if c.frozen {
		return wrap(op, fmt.Errorf("context is frozen; use ContextBuilder before Build"))
	}
	return nil
}

// SetSearchPath appends a directory to the module search path.
func (c *Context) SetSearchPath(path string) error {
	if err := c.ensureMutable("set search path"); err != nil {
		return err
	}
	if path == "" {
		return wrap("set search path", fmt.Errorf("empty search path"))
	}
	c.searchPaths = append(c.searchPaths, path)
	return nil
}

// UnsetSearchPath removes a directory from the module search path.
func (c *Context) UnsetSearchPath(path string) error {
	if err := c.ensureMutable("unset search path"); err != nil {
		return err
	}
	if path == "" {
		return wrap("unset search path", fmt.Errorf("empty search path"))
	}
	for i, existing := range c.searchPaths {
		if existing == path {
			c.searchPaths = append(c.searchPaths[:i], c.searchPaths[i+1:]...)
			return nil
		}
	}
	return wrap("unset search path", fmt.Errorf("search path %q not configured", path))
}

// SearchPaths returns a stable snapshot of the configured module search path.
// The implicit current working directory is not included.
func (c *Context) SearchPaths() []string {
	if c == nil {
		return nil
	}
	return append([]string(nil), c.searchPaths...)
}

// SetFeatures replaces the enabled feature set for module. Features are
// disabled by default; pass an empty slice to disable all features for a
// module. Feature names are local to module and must not include a prefix.
func (c *Context) SetFeatures(module string, features []string) error {
	if err := c.ensureMutable("set features"); err != nil {
		return err
	}
	if !validYangIdentifier(module, true) {
		return wrap("set features", fmt.Errorf("invalid module name %q", module))
	}
	set := make(map[string]struct{}, len(features))
	for _, feature := range features {
		if !validYangIdentifier(feature, true) {
			return wrap("set features", fmt.Errorf("invalid feature name %q for module %q", feature, module))
		}
		set[feature] = struct{}{}
	}
	if c.enabledFeatures == nil {
		c.enabledFeatures = make(map[string]map[string]struct{})
	}
	if len(set) == 0 {
		delete(c.enabledFeatures, module)
	} else {
		c.enabledFeatures[module] = set
	}
	c.dirty = true
	return nil
}

// LoadModule loads an implemented module by name from the configured search
// paths. The loader looks for name.yang first, then any name@revision.yang file.
func (c *Context) LoadModule(name string) error {
	return c.loadModuleByName(name, nil, true, true)
}

// LoadModuleFromPath loads an implemented module directly from path.
func (c *Context) LoadModuleFromPath(path string) error {
	if err := c.ensureMutable("load module"); err != nil {
		return err
	}
	snap := c.snapshot()
	if _, err := c.loadModulePath(path, true, true); err != nil {
		c.restore(snap)
		return wrap("load module", err)
	}
	return nil
}

func (c *Context) loadModuleByName(name string, revision *string, implemented, requested bool) error {
	if err := c.ensureMutable("load module"); err != nil {
		return err
	}
	if !validYangIdentifier(name, true) {
		return wrap("load module", fmt.Errorf("invalid module name %q", name))
	}
	revisionValue := revisionString(revision)
	if revisionValue != "" && !validRevisionDate(revisionValue) {
		return wrap("load module", fmt.Errorf("invalid revision %q", revisionValue))
	}
	snap := c.snapshot()
	candidate, err := c.findModuleCandidate(name, revisionValue)
	if err != nil {
		c.restore(snap)
		return wrap("load module", err)
	}
	if _, err := c.loadNamedModuleCandidate(candidate, name, implemented, requested); err != nil {
		c.restore(snap)
		return wrap("load module", err)
	}
	return nil
}

func (c *Context) findModulePathRevision(name, revision string) (string, error) {
	return c.findSourcePathRevision("module", name, revision)
}

type moduleCandidate struct {
	path, abs, source string
	stmt              *yangparse.Statement
	warnings          []yangparse.Warning
}

func (c *Context) findModuleCandidate(name, revision string) (moduleCandidate, error) {
	var candidate moduleCandidate
	path, err := c.findSourcePathRevisionCandidate("module", name, revision, &candidate)
	candidate.path = path
	return candidate, err
}

func (c *Context) findSourcePathRevision(kind, name, revision string) (string, error) {
	return c.findSourcePathRevisionCandidate(kind, name, revision, nil)
}

func (c *Context) findSourcePathRevisionCandidate(kind, name, revision string, selected *moduleCandidate) (string, error) {
	if kind == "module" && revision != "" {
		if s, ok := c.correctedModule(name); ok && revision != s.revision {
			return "", fmt.Errorf("corrected module %q revision %q does not match requested %q", name, s.revision, revision)
		}
	}
	if _, path := c.registeredSource(kind, name, revision); path != "" {
		return path, nil
	}
	for _, dir := range c.moduleSearchDirs() {
		path, ok, err := findModuleInSearchDir(dir, name, revision, c.sourceValidation, selected)
		if err != nil {
			return "", err
		}
		if ok {
			return path, nil
		}
	}
	if revision != "" {
		return "", fmt.Errorf("module %q revision %q not found in search path", name, revision)
	}
	return "", fmt.Errorf("module %q not found in search path", name)
}

func findModuleInSearchDir(dir, name, revision string, validation sourceValidation, selected *moduleCandidate) (file string, found bool, err error) {
	clean := filepath.Clean(dir)
	if filepath.Base(clean) == "..." {
		return findModuleRecursive(moduleSourceDirectory(clean), name, revision, validation, selected)
	}
	return findModuleDirect(clean, name, revision, validation, selected)
}

func findModuleDirect(dir, name, revision string, validation sourceValidation, selected *moduleCandidate) (file string, found bool, err error) {
	if revision != "" {
		revisioned := filepath.Join(dir, name+"@"+revision+".yang")
		if ok, err := fileExists(revisioned); err != nil {
			return "", false, err
		} else if ok {
			if moduleFileMatchesRevisionCandidate(revisioned, name, revision, validation, selected) {
				return revisioned, true, nil
			}
			return "", false, filenameRevisionError(revisioned, revision, validation)
		}
		candidate := filepath.Join(dir, name+".yang")
		if ok, err := fileExists(candidate); err != nil {
			return "", false, err
		} else if ok && moduleFileMatchesRevisionCandidate(candidate, name, revision, validation, selected) {
			return candidate, true, nil
		}
		return "", false, nil
	}
	candidate := filepath.Join(dir, name+".yang")
	if _, err := os.Stat(candidate); err == nil {
		ok, err := moduleFileDeclaresNameCandidate(candidate, name, validation.validationMode, selected)
		if err != nil {
			return "", false, err
		}
		if !ok {
			return "", false, fmt.Errorf("YANG file %q does not declare module or submodule %q", candidate, name)
		}
		return candidate, true, nil
	} else if !os.IsNotExist(err) {
		// In the else of os.Stat's err==nil, err is necessarily non-nil.
		return "", false, err
	}
	matches, err := filepath.Glob(filepath.Join(dir, name+"@*.yang"))
	if err != nil {
		return "", false, err
	}
	var valid []string
	for _, match := range matches {
		revision, ok := moduleFilenameRevision(filepath.Base(match), name)
		if !ok {
			continue
		}
		if selected != nil {
			*selected = moduleCandidate{}
		}
		if moduleFileMatchesRevisionCandidate(match, name, revision, validation, selected) {
			valid = append(valid, match)
			continue
		}
		return "", false, filenameRevisionError(match, revision, validation)
	}
	if len(valid) > 0 {
		return valid[len(valid)-1], true, nil
	}
	return "", false, nil
}

func findModuleRecursive(dir, name, revision string, validation sourceValidation, selected *moduleCandidate) (file string, found bool, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, err
	}
	if revision != "" {
		moduleFile := name + ".yang"
		revisionedFile := name + "@" + revision + ".yang"
		var fallback string
		var dirs []string
		for _, entry := range entries {
			entryName := entry.Name()
			path := filepath.Join(dir, entryName)
			if entry.IsDir() {
				dirs = append(dirs, path)
				continue
			}
			switch entryName {
			case revisionedFile:
				if moduleFileMatchesRevisionCandidate(path, name, revision, validation, selected) {
					return path, true, nil
				}
				return "", false, filenameRevisionError(path, revision, validation)
			case moduleFile:
				if moduleFileMatchesRevisionCandidate(path, name, revision, validation, selected) {
					fallback = path
				}
			}
		}
		if fallback != "" {
			return fallback, true, nil
		}
		for _, dirPath := range dirs {
			subFile, ok, err := findModuleRecursive(dirPath, name, revision, validation, selected)
			if err != nil || ok {
				return subFile, ok, err
			}
		}
		return "", false, nil
	}
	var revisions []string
	moduleFile := name + ".yang"
	var dirs []string
	for _, entry := range entries {
		entryName := entry.Name()
		path := filepath.Join(dir, entryName)
		if entry.IsDir() {
			dirs = append(dirs, path)
			continue
		}
		if entryName == moduleFile {
			ok, err := moduleFileDeclaresNameCandidate(path, name, validation.validationMode, selected)
			if err != nil {
				return "", false, err
			}
			if !ok {
				return "", false, fmt.Errorf("YANG file %q does not declare module or submodule %q", path, name)
			}
			return path, true, nil
		}
		if filenameRevision, ok := moduleFilenameRevision(entryName, name); ok {
			if selected != nil {
				*selected = moduleCandidate{}
			}
			if moduleFileMatchesRevisionCandidate(path, name, filenameRevision, validation, selected) {
				revisions = append(revisions, path)
				continue
			}
			return "", false, filenameRevisionError(path, filenameRevision, validation)
		}
	}
	if len(revisions) > 0 {
		return revisions[len(revisions)-1], true, nil
	}
	for _, dirPath := range dirs {
		subFile, ok, err := findModuleRecursive(dirPath, name, revision, validation, selected)
		if err != nil || ok {
			return subFile, ok, err
		}
	}
	return "", false, nil
}

func fileExists(path string) (bool, error) {
	if _, err := os.Stat(path); err == nil {
		return true, nil
	} else if !os.IsNotExist(err) {
		return false, err
	}
	return false, nil
}

func moduleFilenameRevision(filename, name string) (string, bool) {
	if !strings.HasPrefix(filename, name+"@") || !strings.HasSuffix(filename, ".yang") {
		return "", false
	}
	revision := strings.TrimSuffix(strings.TrimPrefix(filename, name+"@"), ".yang")
	if !validRevisionDate(revision) {
		return "", false
	}
	return revision, true
}

func (c *Context) moduleSearchDirs() []string {
	dirs := make([]string, 0, len(c.searchPaths)+1)
	if c.searchCwd {
		dirs = append(dirs, ".")
	}
	dirs = append(dirs, c.searchPaths...)
	return dirs
}

func revisionString(revision *string) string {
	if revision == nil {
		return ""
	}
	return *revision
}

func moduleStatementDeclaresName(stmt *yangparse.Statement, name string) bool {
	return stmt.Keyword == "module" && stmt.Argument == name
}

// parseDiscoverySource uses absolute locations on success, while preserving
// the search path spelling in errors from discovery.
func parseDiscoverySource(path string, mode ValidationMode, relativeErrors bool) (moduleCandidate, error) {
	raw, err := yangparse.ReadFile(path)
	if err != nil {
		return moduleCandidate{}, err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		// Discovery only needs the declared name and revision. Preserve
		// those checks and let the load report the path error. A relative
		// position cannot match the absolute path required for reuse.
		abs = path
	}
	stmts, warnings, err := yangparse.ParseWithOptions(raw, abs, parseOptionsForMode(mode))
	if err != nil {
		if relativeErrors && path != abs {
			if _, _, relErr := yangparse.ParseWithOptions(raw, path, parseOptionsForMode(mode)); relErr != nil {
				err = relErr
			}
		}
		return moduleCandidate{}, err
	}
	if len(stmts) != 1 {
		return moduleCandidate{}, fmt.Errorf("%s: expected one module or submodule statement, got %d", path, len(stmts))
	}
	return moduleCandidate{path: path, abs: abs, source: raw, stmt: stmts[0], warnings: warnings}, nil
}

func moduleFileDeclaresNameCandidate(path, name string, mode ValidationMode, selected *moduleCandidate) (bool, error) {
	candidate, err := parseDiscoverySource(path, mode, true)
	if err != nil {
		return false, err
	}
	stmt := candidate.stmt
	if (stmt.Keyword != "module" && stmt.Keyword != "submodule") || stmt.Argument != name {
		return false, nil
	}
	if selected != nil {
		*selected = candidate
	}
	return true, nil
}

func moduleFileMatchesRevisionCandidate(path, name, revision string, validation sourceValidation, selected *moduleCandidate) bool {
	candidate, err := parseDiscoverySource(path, validation.validationMode, false)
	if err != nil {
		return false
	}
	stmt := candidate.stmt
	if (stmt.Keyword != "module" && stmt.Keyword != "submodule") || stmt.Argument != name {
		return false
	}
	effectiveRevision, _, err := moduleRevisionValidated(stmt, validation.effectiveRevisionPolicy())
	if err != nil {
		return false
	}
	matches := effectiveRevision == revision
	if validation.validationMode == ValidationVendorCompatible {
		matches = moduleDeclaresRevision(stmt, revision)
	}
	if matches && selected != nil {
		*selected = candidate
	}
	return matches
}

// filenameRevisionError explains why the file at path failed
// moduleFileMatchesRevisionCandidate: its own read, parse or revision error when it
// has one, rather than a claim about its revision statements.
func filenameRevisionError(path, revision string, validation sourceValidation) error {
	raw, err := yangparse.ReadFile(path)
	if err != nil {
		return err
	}
	stmts, _, err := yangparse.ParseWithOptions(raw, path, parseOptionsForMode(validation.validationMode))
	if err != nil {
		return err
	}
	if len(stmts) == 1 {
		if _, _, err := moduleRevisionValidated(stmts[0], validation.effectiveRevisionPolicy()); err != nil {
			return err
		}
	}
	return fmt.Errorf("YANG file %q does not declare filename revision %q", path, revision)
}

func moduleDeclaresRevision(stmt *yangparse.Statement, revision string) bool {
	for _, rev := range direct(stmt, "revision") {
		if rev.Argument == revision {
			return true
		}
	}
	return false
}

func (c *Context) loadModulePath(path string, implemented, requested bool) (*moduleData, error) {
	return c.loadNamedModulePath(path, "", implemented, requested)
}

// Name-based requests must check the exact tree being loaded. Direct path
// loads pass an empty name because they may also load a submodule.
func (c *Context) loadNamedModulePath(path, name string, implemented, requested bool) (*moduleData, error) {
	return c.loadNamedModuleCandidate(moduleCandidate{path: path}, name, implemented, requested)
}

func (c *Context) loadNamedModuleCandidate(candidate moduleCandidate, name string, implemented, requested bool) (*moduleData, error) {
	path := candidate.path
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	raw, err := c.moduleText(abs)
	if err != nil {
		return nil, err
	}
	stmt, warnings := candidate.stmt, candidate.warnings
	if stmt == nil || candidate.abs != abs || candidate.source != raw {
		stmt, warnings, err = c.parseModuleSource(raw, abs)
	}
	if err != nil {
		if name != "" && path != abs {
			// The former name check reported the search path spelling.
			// Preserve that diagnostic without changing successful locations.
			if _, _, relErr := c.parseModuleSource(raw, path); relErr != nil {
				return nil, relErr
			}
		}
		return nil, err
	}
	if name != "" && !moduleStatementDeclaresName(stmt, name) {
		return nil, fmt.Errorf("YANG file %q does not declare module %q", path, name)
	}
	dir := moduleSourceDirectory(abs)
	addedSearchPath := c.addSearchPathIfMissing(dir)
	mod, err := c.loadParsedModuleSource(stmt, warnings, abs, implemented, requested)
	if err != nil && addedSearchPath {
		c.removeSearchPath(dir)
	}
	return mod, err
}

func moduleSourceDirectory(path string) string {
	dir, _ := filepath.Split(path)
	if dir == "" {
		return "."
	}
	return filepath.Clean(dir)
}

func (c *Context) addSearchPathIfMissing(path string) bool {
	if path == "" {
		return false
	}
	for _, existing := range c.searchPaths {
		if existing == path {
			return false
		}
	}
	c.searchPaths = append(c.searchPaths, path)
	return true
}

func (c *Context) removeSearchPath(path string) {
	for i, existing := range c.searchPaths {
		if existing == path {
			c.searchPaths = append(c.searchPaths[:i], c.searchPaths[i+1:]...)
			return
		}
	}
}

// parseOptionsForMode maps a validation mode to parser relaxations. Only
// vendor-compatible loading preserves unknown pattern argument escapes.
func parseOptionsForMode(mode ValidationMode) yangparse.ParseOptions {
	return yangparse.ParseOptions{AllowPatternEscapes: mode == ValidationVendorCompatible}
}

func (c *Context) parseOptions() yangparse.ParseOptions {
	return parseOptionsForMode(c.validationMode)
}

// patternEscapeDiagnostics converts parser pattern-escape warnings into load
// diagnostics for module. The content is preserved, so these are plain
// warnings, never OmittedContent.
func patternEscapeDiagnostics(module string, warnings []yangparse.Warning) []Diagnostic {
	if len(warnings) == 0 {
		return nil
	}
	diagnostics := make([]Diagnostic, len(warnings))
	for i, warning := range warnings {
		message := fmt.Sprintf("%s at %s", warning.Message, warning.Location())
		diagnostics[i] = Diagnostic{
			Kind:    DiagnosticSyntaxError,
			Code:    RuleCodeContext,
			Message: message,
			Module:  module,
			Source: SourceLocation{
				File:   warning.File,
				Line:   warning.Line,
				Column: warning.Column,
				Text:   warning.Location(),
			},
			Underlying: fmt.Errorf("%s", message),
		}
	}
	return diagnostics
}

func (c *Context) parseModuleSource(source, sourceName string) (*yangparse.Statement, []yangparse.Warning, error) {
	stmts, warnings, err := yangparse.ParseWithOptions(source, sourceName, c.parseOptions())
	if err != nil {
		return nil, nil, err
	}
	if len(stmts) != 1 {
		return nil, nil, fmt.Errorf("%s: expected one module or submodule statement, got %d", sourceName, len(stmts))
	}
	return stmts[0], warnings, nil
}

func (c *Context) loadModuleSource(source, sourceName string, implemented, requested bool) (*moduleData, error) {
	stmt, warnings, err := c.parseModuleSource(source, sourceName)
	if err != nil {
		return nil, err
	}
	return c.loadParsedModuleSource(stmt, warnings, sourceName, implemented, requested)
}

func (c *Context) loadParsedModuleSource(stmt *yangparse.Statement, parseWarnings []yangparse.Warning, sourceName string, implemented, requested bool) (*moduleData, error) {
	if c.allImplemented {
		implemented = true
	}
	parseDiagnostics := patternEscapeDiagnostics(stmt.Argument, parseWarnings)
	if stmt.Keyword == "submodule" {
		if c.validationMode == ValidationVendorCompatible {
			// The direct statement is discarded in favor of the parent's
			// include resolution, which re-parses this file and reports
			// its diagnostics when the submodule attaches; adding them
			// here too would report every occurrence twice.
			return c.loadDirectSubmoduleSource(sourceName, stmt, implemented, requested)
		}
		return nil, c.rejectDirectSubmoduleSource(sourceName, stmt)
	}
	if stmt.Keyword != "module" {
		return nil, fmt.Errorf("%s: top-level statement is %q, want module", sourceName, stmt.Keyword)
	}
	name := stmt.Argument
	if s, ok := c.correctedModule(name); ok && sourceName != s.path {
		return nil, fmt.Errorf("module %q must use the registered corrected source %s", name, s.path)
	}
	allowXMLPrefix := childArg(stmt, "yang-version") == "1.1"
	if err := validateYangIdentifierArg("module", name, stmt, allowXMLPrefix); err != nil {
		return nil, err
	}
	if err := validateNoStandardChildStatements(stmt); err != nil {
		return nil, err
	}
	orderWarnings, err := validateTopLevelStatementOrder(stmt, c.effectiveRevisionPolicy())
	if err != nil {
		return nil, err
	}
	if err := validateYangVersion(stmt); err != nil {
		return nil, err
	}
	if err := validateModuleHeaderTextMetadata(stmt); err != nil {
		return nil, err
	}
	if belongs := first(stmt, "belongs-to"); belongs != nil {
		return nil, fmt.Errorf("belongs-to %q is not valid in module %q at %s", belongs.Argument, name, belongs.Location())
	}
	namespaceStmt, err := singletonChild(stmt, "namespace")
	if err != nil {
		return nil, err
	}
	if namespaceStmt == nil {
		return nil, fmt.Errorf("module %q has no namespace", name)
	}
	namespace := namespaceStmt.Argument
	prefixStmt, err := singletonChild(stmt, "prefix")
	if err != nil {
		return nil, err
	}
	prefix := ""
	if prefixStmt != nil {
		prefix = prefixStmt.Argument
	}
	if prefix == "" {
		return nil, fmt.Errorf("module %q has no prefix", name)
	}
	if err := validateYangIdentifierArg("prefix", prefix, prefixStmt, allowXMLPrefix); err != nil {
		return nil, err
	}
	if existing := c.namespaceOwner(namespace, name); existing != "" {
		return nil, fmt.Errorf("namespace %q already belongs to module %q", namespace, existing)
	}
	revision, revisionWarnings, err := moduleRevisionValidated(stmt, c.effectiveRevisionPolicy())
	if err != nil {
		return nil, err
	}
	warnings := make([]Diagnostic, 0, len(parseDiagnostics)+len(orderWarnings)+len(revisionWarnings))
	warnings = append(warnings, parseDiagnostics...)
	warnings = append(warnings, orderWarnings...)
	warnings = append(warnings, revisionWarnings...)
	c.addLoadWarnings(warnings)
	key := moduleKey(name, revision)
	mod := c.modulesByKey[key]
	if mod == nil {
		mod = &moduleData{
			ctx:               c,
			name:              name,
			file:              sourceName,
			stmt:              stmt,
			importByPfx:       make(map[string]*moduleData),
			sourceImportByPfx: make(map[*yangparse.Statement]map[string]*moduleData),
		}
		c.modulesByKey[key] = mod
		c.loadOrder = append(c.loadOrder, mod)
	} else {
		if mod.stmt != nil && !equivalentModuleSource(mod.file, sourceName) {
			return nil, duplicateModuleIdentityError(name, revision)
		}
		mod.file = sourceName
		mod.stmt = stmt
		mod.submodules = nil
	}
	if implemented {
		mod.implemented = true
	}
	if requested {
		mod.requested = true
	}
	mod.loadMeta()
	c.registerNameDefault(mod)
	if err := c.loadIncludes(mod); err != nil {
		return nil, err
	}
	c.importing = append(c.importing, mod)
	err = c.loadImports(mod)
	c.importing = c.importing[:len(c.importing)-1]
	if err != nil {
		return nil, err
	}
	c.dirty = true
	return mod, nil
}

func equivalentModuleSource(existing, current string) bool {
	if existing == "" || current == "" {
		return false
	}
	if existing == memoryModuleSource || current == memoryModuleSource {
		return false
	}
	if existing == current {
		return true
	}
	if sameResolvedSourcePath(existing, current) {
		return true
	}
	return sameSourceContent(existing, current)
}

func sameResolvedSourcePath(a, b string) bool {
	aAbs, aErr := filepath.Abs(a)
	bAbs, bErr := filepath.Abs(b)
	if aErr != nil || bErr != nil {
		return false
	}
	aReal, aErr := filepath.EvalSymlinks(aAbs)
	bReal, bErr := filepath.EvalSymlinks(bAbs)
	if aErr == nil && bErr == nil && aReal == bReal {
		return true
	}
	aInfo, aErr := os.Stat(aAbs)
	bInfo, bErr := os.Stat(bAbs)
	return aErr == nil && bErr == nil && os.SameFile(aInfo, bInfo)
}

func sameSourceContent(a, b string) bool {
	aRaw, aErr := os.ReadFile(a)
	bRaw, bErr := os.ReadFile(b)
	return aErr == nil && bErr == nil && bytes.Equal(aRaw, bRaw)
}

func duplicateModuleIdentityError(name, revision string) error {
	if revision == "" {
		return fmt.Errorf("module %q with no revision already loaded", name)
	}
	return fmt.Errorf("module %q revision %q already loaded", name, revision)
}

func (c *Context) namespaceOwner(namespace, moduleName string) string {
	for _, mod := range c.loadOrder {
		if mod == nil || mod.stmt == nil || mod.namespace != namespace || mod.name == moduleName {
			continue
		}
		return mod.name
	}
	return ""
}

func moduleKey(name, revision string) string {
	return name + "\x00" + revision
}

func moduleRevision(stmt *yangparse.Statement) string {
	revision := ""
	for _, r := range direct(stmt, "revision") {
		if r.Argument > revision {
			revision = r.Argument
		}
	}
	return revision
}

func moduleRevisionValidated(stmt *yangparse.Statement, policy RevisionPolicy) (string, []Diagnostic, error) {
	revision := ""
	seen := make(map[string]*yangparse.Statement)
	var warnings []Diagnostic
	for _, r := range direct(stmt, "revision") {
		if !validRevisionDate(r.Argument) {
			return "", nil, fmt.Errorf("invalid revision %q at %s", r.Argument, r.Location())
		}
		if err := validateRevisionMetadata(r); err != nil {
			return "", nil, err
		}
		if previous := seen[r.Argument]; previous != nil {
			if !policy.AllowDuplicateDates {
				return "", nil, diagnosticErrorf(
					r,
					[]*yangparse.Statement{previous},
					"duplicate revision %q at %s",
					r.Argument,
					r.Location(),
				)
			}
			warnings = append(warnings, duplicateRevisionWarning(stmt, previous, r))
		} else {
			seen[r.Argument] = r
		}
		if r.Argument > revision {
			revision = r.Argument
		}
	}
	return revision, warnings, nil
}

func duplicateRevisionWarning(owner, previous, duplicate *yangparse.Statement) Diagnostic {
	ownerKind := "module"
	ownerName := ""
	if owner != nil {
		ownerKind = owner.Keyword
		ownerName = owner.Argument
	}
	revision := ""
	if duplicate != nil {
		revision = duplicate.Argument
	}
	message := fmt.Sprintf(
		"%s %q has duplicate revision %q at %s; previous declaration at %s",
		ownerKind,
		ownerName,
		revision,
		locationText(duplicate),
		locationText(previous),
	)
	return Diagnostic{
		Kind:       DiagnosticSemanticSchemaError,
		Code:       RuleCodeContext,
		Message:    message,
		Module:     ownerName,
		Source:     sourceLocation(duplicate),
		Related:    sourceLocations([]*yangparse.Statement{previous}),
		Underlying: fmt.Errorf("%s", message),
	}
}

func locationText(stmt *yangparse.Statement) string {
	if stmt == nil {
		return "unknown"
	}
	return stmt.Location()
}

func validateRevisionMetadata(stmt *yangparse.Statement) error {
	if err := validateRevisionStatementChildren(stmt); err != nil {
		return err
	}
	return validateStatementTextMetadata(stmt)
}

func validateRevisionStatementChildren(stmt *yangparse.Statement) error {
	for _, child := range stmt.SubStatements() {
		if err := validateNestedChildPlacement(stmt, child); err != nil {
			return err
		}
	}
	return nil
}

func statementRevisionDate(stmt *yangparse.Statement) (string, error) {
	if err := validateStatementTextMetadata(stmt); err != nil {
		return "", err
	}
	dates := direct(stmt, "revision-date")
	if len(dates) == 0 {
		return "", nil
	}
	if len(dates) > 1 {
		return "", fmt.Errorf("duplicate revision-date in %s %q at %s", stmt.Keyword, stmt.Argument, dates[1].Location())
	}
	revision := dates[0].Argument
	if !validRevisionDate(revision) {
		return "", fmt.Errorf("invalid revision-date %q at %s", revision, dates[0].Location())
	}
	return revision, nil
}

func validateDependencyStatementChildren(stmt *yangparse.Statement) error {
	for _, child := range stmt.SubStatements() {
		if err := validateNestedChildPlacement(stmt, child); err != nil {
			return err
		}
	}
	return nil
}

func validateBelongsToStatementChildren(stmt *yangparse.Statement) error {
	for _, child := range stmt.SubStatements() {
		if err := validateNestedChildPlacement(stmt, child); err != nil {
			return err
		}
	}
	return nil
}

func validateNoStandardChildStatements(stmt *yangparse.Statement) error {
	for _, child := range stmt.SubStatements() {
		if err := validateNestedNoStandardChildrenStatementChildPlacement(stmt, child); err != nil {
			return err
		}
		if err := validateNoStandardChildStatements(child); err != nil {
			return err
		}
	}
	return nil
}

func validateStatementTextMetadata(stmt *yangparse.Statement) error {
	if _, err := singletonChild(stmt, "description"); err != nil {
		return err
	}
	if _, err := singletonChild(stmt, "reference"); err != nil {
		return err
	}
	return nil
}

func validateModuleHeaderTextMetadata(stmt *yangparse.Statement) error {
	for _, keyword := range []string{"contact", "organization", "description", "reference"} {
		if _, err := singletonChild(stmt, keyword); err != nil {
			return err
		}
	}
	return nil
}

func singletonChild(stmt *yangparse.Statement, keyword string) (*yangparse.Statement, error) {
	children := direct(stmt, keyword)
	if len(children) == 0 {
		return nil, nil
	}
	if len(children) > 1 {
		return nil, fmt.Errorf("duplicate %s in %s %q at %s", keyword, stmt.Keyword, stmt.Argument, children[1].Location())
	}
	return children[0], nil
}

func validateYangVersion(stmt *yangparse.Statement) error {
	version, err := singletonChild(stmt, "yang-version")
	if err != nil || version == nil {
		return err
	}
	if err := validateYangVersionStatementChildren(version); err != nil {
		return err
	}
	switch version.Argument {
	case "1", "1.1":
		return nil
	default:
		return fmt.Errorf("invalid yang-version %q in %s %q at %s", version.Argument, stmt.Keyword, stmt.Argument, version.Location())
	}
}

func validateYangVersionStatementChildren(stmt *yangparse.Statement) error {
	for _, child := range stmt.SubStatements() {
		if err := validateNestedChildPlacement(stmt, child); err != nil {
			return err
		}
	}
	return nil
}

func validRevisionDate(revision string) bool {
	if len(revision) != len("2006-01-02") {
		return false
	}
	for i, ch := range revision {
		switch i {
		case 4, 7:
			if ch != '-' {
				return false
			}
		default:
			if ch < '0' || ch > '9' {
				return false
			}
		}
	}
	t, err := time.Parse("2006-01-02", revision)
	return err == nil && t.Format("2006-01-02") == revision
}

func (c *Context) registerNameDefault(mod *moduleData) {
	if mod == nil {
		return
	}
	if preferModuleDefault(mod, c.modules[mod.name]) {
		c.modules[mod.name] = mod
	}
	c.modulesByNSKey[moduleKey(mod.namespace, mod.revision)] = mod
	if preferModuleDefault(mod, c.modulesByNS[mod.namespace]) {
		c.modulesByNS[mod.namespace] = mod
	}
}

func preferModuleDefault(candidate, current *moduleData) bool {
	if candidate == nil {
		return false
	}
	if current == nil {
		return true
	}
	if candidate.implemented && !current.implemented {
		return true
	}
	return candidate.implemented == current.implemented && candidate.revision >= current.revision
}

type submoduleValidation struct {
	name       string
	parentName string
	revision   string
}

func validateSubmoduleSource(path string, stmt *yangparse.Statement, parent *moduleData, policy RevisionPolicy) (submoduleValidation, []Diagnostic, error) {
	info := submoduleValidation{name: stmt.Argument}
	name := info.name
	allowXMLPrefix := childArg(stmt, "yang-version") == "1.1"
	if err := validateYangIdentifierArg("submodule", name, stmt, allowXMLPrefix); err != nil {
		return submoduleValidation{}, nil, err
	}
	if err := validateNoStandardChildStatements(stmt); err != nil {
		return submoduleValidation{}, nil, err
	}
	orderWarnings, err := validateTopLevelStatementOrder(stmt, policy)
	if err != nil {
		return submoduleValidation{}, nil, err
	}
	if err := validateYangVersion(stmt); err != nil {
		return submoduleValidation{}, nil, err
	}
	if err := validateModuleHeaderTextMetadata(stmt); err != nil {
		return submoduleValidation{}, nil, err
	}
	if namespace := first(stmt, "namespace"); namespace != nil {
		return submoduleValidation{}, nil, fmt.Errorf("namespace %q is not valid in submodule %q at %s", namespace.Argument, name, namespace.Location())
	}
	if prefix := first(stmt, "prefix"); prefix != nil {
		return submoduleValidation{}, nil, fmt.Errorf("prefix %q is not valid in submodule %q at %s", prefix.Argument, name, prefix.Location())
	}
	parentName := ""
	belongs, err := singletonChild(stmt, "belongs-to")
	if err != nil {
		return submoduleValidation{}, nil, err
	}
	if belongs != nil {
		parentName = belongs.Argument
		if err := validateYangIdentifierArg("belongs-to", parentName, belongs, allowXMLPrefix); err != nil {
			return submoduleValidation{}, nil, err
		}
		if err := validateBelongsToStatementChildren(belongs); err != nil {
			return submoduleValidation{}, nil, err
		}
		prefixStmt, err := singletonChild(belongs, "prefix")
		if err != nil {
			return submoduleValidation{}, nil, err
		}
		prefix := ""
		if prefixStmt != nil {
			prefix = prefixStmt.Argument
		}
		if prefix == "" {
			return submoduleValidation{}, nil, fmt.Errorf("%s: submodule belongs-to %q has no prefix", path, parentName)
		}
		if err := validateYangIdentifierArg("prefix", prefix, prefixStmt, allowXMLPrefix); err != nil {
			return submoduleValidation{}, nil, err
		}
	}
	if parentName == "" {
		return submoduleValidation{}, nil, fmt.Errorf("%s: submodule has no belongs-to", path)
	}
	if parent != nil && parent.name != parentName {
		return submoduleValidation{}, nil, fmt.Errorf("%s: submodule belongs to %q, included by %q", path, parentName, parent.name)
	}
	if err := validateSubmoduleIncludeStatements(stmt, allowXMLPrefix); err != nil {
		return submoduleValidation{}, nil, err
	}
	revision, revisionWarnings, err := moduleRevisionValidated(stmt, policy)
	if err != nil {
		return submoduleValidation{}, nil, err
	}
	info.parentName = parentName
	info.revision = revision
	return info, append(orderWarnings, revisionWarnings...), nil
}

func (c *Context) rejectDirectSubmoduleSource(path string, stmt *yangparse.Statement) error {
	info, _, err := validateSubmoduleSource(path, stmt, nil, c.effectiveRevisionPolicy())
	if err != nil {
		return err
	}
	return fmt.Errorf("%s: direct submodule %q load is not allowed; load parent module %q", path, info.name, info.parentName)
}

func (c *Context) loadDirectSubmoduleSource(path string, stmt *yangparse.Statement, implemented, requested bool) (*moduleData, error) {
	info, warnings, err := validateSubmoduleSource(path, stmt, nil, c.effectiveRevisionPolicy())
	if err != nil {
		return nil, err
	}
	c.addLoadWarnings(warnings)
	parentPath, err := c.findModulePathRevision(info.parentName, "")
	if err != nil {
		return nil, fmt.Errorf("%s: direct submodule %q belongs to parent module %q but parent module was not found: %w", path, info.name, info.parentName, err)
	}
	message := fmt.Sprintf("%s: direct submodule %q load resolved to parent module %q in vendor-compatible mode", path, info.name, info.parentName)
	c.addLoadWarnings([]Diagnostic{{
		Kind:       DiagnosticSemanticSchemaError,
		Code:       RuleCodeContext,
		Message:    message,
		Module:     info.parentName,
		Source:     sourceLocation(stmt),
		Underlying: fmt.Errorf("%s", message),
	}})
	return c.loadModulePath(parentPath, implemented, requested)
}

func (c *Context) loadSubmodule(path string, stmt, inc *yangparse.Statement, parent *moduleData, resolved map[string]*submoduleData) error {
	info, warnings, err := validateSubmoduleSource(path, stmt, parent, c.effectiveRevisionPolicy())
	if err != nil {
		return err
	}
	c.addLoadWarnings(warnings)
	if parent == nil {
		parent = c.modules[info.parentName]
	}
	if parent == nil {
		parent = &moduleData{
			ctx:               c,
			name:              info.parentName,
			importByPfx:       make(map[string]*moduleData),
			sourceImportByPfx: make(map[*yangparse.Statement]map[string]*moduleData),
		}
		c.modules[info.parentName] = parent
		c.modulesByKey[moduleKey(info.parentName, "")] = parent
		c.loadOrder = append(c.loadOrder, parent)
	}
	for _, sub := range parent.submodules {
		if sub.stmt != nil && sub.stmt.Argument == stmt.Argument {
			if moduleRevision(sub.stmt) != info.revision {
				return conflictingIncludeRevision(parent, inc, sub, info.revision)
			}
			if !equivalentModuleSource(sub.file, path) {
				return fmt.Errorf("conflicting sources for submodule %q revision %q: %s and %s", info.name, info.revision, sub.file, path)
			}
			if i := slices.Index(c.including, sub.stmt); i >= 0 {
				chain := make([]string, 0, len(c.including)-i+1)
				for _, including := range c.including[i:] {
					chain = append(chain, including.Argument)
				}
				chain = append(chain, sub.stmt.Argument)
				if err := parent.sourceRuleViolation(inc, nil, "include cycle %s at %s", strings.Join(chain, " -> "), locationText(inc)); err != nil {
					return err
				}
			}
			return nil
		}
	}
	// RFC 7950 §12: a module and the submodules it includes share one YANG
	// version.
	if moduleVersion, submoduleVersion := sourceRootYangVersion(parent.stmt), sourceRootYangVersion(stmt); parent.stmt != nil && moduleVersion != submoduleVersion {
		if err := parent.sourceRuleViolation(inc, nil, "YANG version %s module %q must not include YANG version %s submodule %q at %s", moduleVersion, parent.name, submoduleVersion, stmt.Argument, locationText(inc)); err != nil {
			return err
		}
	}
	parent.submodules = append(parent.submodules, &submoduleData{file: path, stmt: stmt})
	if candidate := resolved[stmt.Argument]; candidate != nil && candidate.stmt == stmt && len(candidate.parseDiagnostics) != 0 {
		c.addLoadWarnings(candidate.parseDiagnostics)
		candidate.parseDiagnostics = nil
	}
	c.including = append(c.including, stmt)
	err = c.loadSubmoduleIncludes(parent, stmt, resolved)
	c.including = c.including[:len(c.including)-1]
	if err != nil {
		return err
	}
	c.dirty = true
	return nil
}

// sourceRuleViolation reports a source rule violation in m that leaves a
// well-defined schema: an error, or in vendor-compatible mode a warning and a
// nil error.
func (m *moduleData) sourceRuleViolation(source *yangparse.Statement, related []*yangparse.Statement, format string, args ...any) error {
	if m.ctx != nil && m.ctx.validationMode == ValidationVendorCompatible {
		m.recordVendorCompatibleWarning(source, related, format+"; allowed in vendor-compatible mode", args...)
		return nil
	}
	return diagnosticErrorf(source, related, format, args...)
}

func (c *Context) loadIncludes(mod *moduleData) error {
	includes := direct(mod.stmt, "include")
	if err := validateDuplicateIncludes("module "+strconv.Quote(mod.name), includes); err != nil {
		return err
	}
	// Resolve every direct include before descending. A nested unpinned include
	// must reuse its parent's selection even when the parent's explicit pin
	// appears later in source order (RFC 7950 sections 5.1 and 7.1.6).
	resolved := make(map[string]*submoduleData, len(includes))
	for _, inc := range includes {
		revision, err := validateIncludeStatement(inc, mod.yangVersionForStatement(inc) == "1.1")
		if err != nil {
			return err
		}
		sub, err := c.resolveIncludedSubmodule(mod, inc, revision)
		if err != nil {
			return err
		}
		resolved[inc.Argument] = sub
	}
	// The map binds identities only; loading and expansion keep source order.
	for _, inc := range includes {
		sub := resolved[inc.Argument]
		if err := c.loadSubmodule(sub.file, sub.stmt, inc, mod, resolved); err != nil {
			return err
		}
	}
	return nil
}

func (c *Context) loadSubmoduleIncludes(parent *moduleData, stmt *yangparse.Statement, resolved map[string]*submoduleData) error {
	parentYang11 := parent != nil && parent.yangVersionForStatement(parent.stmt) == "1.1"
	for _, inc := range direct(stmt, "include") {
		revision, err := validateIncludeStatement(inc, childArg(stmt, "yang-version") == "1.1")
		if err != nil {
			return err
		}
		if parentYang11 && !parentDirectlyIncludesSubmoduleName(parent, inc.Argument) {
			return fmt.Errorf("YANG 1.1 submodule %q includes %q but parent module %q does not include it at %s", stmt.Argument, inc.Argument, parent.name, inc.Location())
		}
		sub := resolved[inc.Argument]
		if sub == nil || revision != "" {
			candidate, err := c.resolveIncludedSubmodule(parent, inc, revision)
			if err != nil {
				return err
			}
			if sub == nil {
				// YANG 1.0 permits includes that are only reachable through
				// another submodule; bind those on their first encounter.
				sub = candidate
				resolved[inc.Argument] = sub
			} else if moduleRevision(sub.stmt) != moduleRevision(candidate.stmt) {
				if parentYang11 {
					return fmt.Errorf("YANG 1.1 submodule %q includes %q revision %q but parent module %q does not include the same revision at %s", stmt.Argument, inc.Argument, revision, parent.name, inc.Location())
				}
				return conflictingIncludeRevision(parent, inc, sub, moduleRevision(candidate.stmt))
			} else if !equivalentModuleSource(sub.file, candidate.file) {
				return fmt.Errorf("conflicting sources for submodule %q revision %q: %s and %s", inc.Argument, moduleRevision(sub.stmt), sub.file, candidate.file)
			}
		}
		if err := c.loadSubmodule(sub.file, sub.stmt, inc, parent, resolved); err != nil {
			return err
		}
	}
	return nil
}

func conflictingIncludeRevision(parent *moduleData, inc *yangparse.Statement, selected *submoduleData, revision string) error {
	return fmt.Errorf("submodule %q revision %q conflicts with revision %q already selected by parent module %q at %s", inc.Argument, revision, moduleRevision(selected.stmt), parent.name, inc.Location())
}

func parentDirectlyIncludesSubmoduleName(parent *moduleData, name string) bool {
	if parent == nil || parent.stmt == nil {
		return false
	}
	for _, inc := range direct(parent.stmt, "include") {
		if inc.Argument == name {
			return true
		}
	}
	return false
}

func validateSubmoduleIncludeStatements(stmt *yangparse.Statement, allowXMLPrefix bool) error {
	includes := direct(stmt, "include")
	if err := validateDuplicateIncludes("submodule "+strconv.Quote(stmt.Argument), includes); err != nil {
		return err
	}
	for _, inc := range includes {
		if _, err := validateIncludeStatement(inc, allowXMLPrefix); err != nil {
			return err
		}
	}
	return nil
}

func validateDuplicateIncludes(scope string, includes []*yangparse.Statement) error {
	seen := make(map[string]*yangparse.Statement, len(includes))
	for _, inc := range includes {
		if prev := seen[inc.Argument]; prev != nil {
			return fmt.Errorf("duplicate include %q in %s at %s; previous include at %s", inc.Argument, scope, inc.Location(), prev.Location())
		}
		seen[inc.Argument] = inc
	}
	return nil
}

func validateIncludeStatement(inc *yangparse.Statement, allowXMLPrefix bool) (string, error) {
	if err := validateYangIdentifierArg("include", inc.Argument, inc, allowXMLPrefix); err != nil {
		return "", err
	}
	if err := validateDependencyStatementChildren(inc); err != nil {
		return "", err
	}
	revision, err := statementRevisionDate(inc)
	if err != nil {
		return "", err
	}
	return revision, nil
}

func (c *Context) resolveIncludedSubmodule(parent *moduleData, inc *yangparse.Statement, revision string) (*submoduleData, error) {
	path, err := c.findSourcePathRevision("submodule", inc.Argument, revision)
	if err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	raw, err := yangparse.ReadFile(abs)
	if err != nil {
		return nil, err
	}
	stmts, parseWarnings, err := yangparse.ParseWithOptions(raw, abs, c.parseOptions())
	if err != nil {
		return nil, err
	}
	if len(stmts) != 1 {
		return nil, fmt.Errorf("%s: expected one submodule statement, got %d", abs, len(stmts))
	}
	stmt := stmts[0]
	if stmt.Keyword != "submodule" {
		return nil, fmt.Errorf("%s: included file top-level statement is %q, want submodule", abs, stmt.Keyword)
	}
	if stmt.Argument != inc.Argument {
		return nil, fmt.Errorf("%s: included submodule is %q, want %q", abs, stmt.Argument, inc.Argument)
	}
	if _, _, err := validateSubmoduleSource(abs, stmt, parent, c.effectiveRevisionPolicy()); err != nil {
		return nil, err
	}
	// Defer the warnings to attachment: a candidate resolved only to
	// compare revisions (nested pinned include) is discarded and must
	// not report occurrences the selected candidate already reported.
	return &submoduleData{file: abs, stmt: stmt, parseDiagnostics: patternEscapeDiagnostics(stmt.Argument, parseWarnings)}, nil
}

func (c *Context) loadImports(mod *moduleData) error {
	mod.imports = mod.imports[:0]
	mod.importByPfx = make(map[string]*moduleData)
	mod.sourceImportByPfx = make(map[*yangparse.Statement]map[string]*moduleData)
	for _, scope := range mod.importScopes() {
		seenPrefixes := make(map[string]importPrefixSeen)
		scopeImports := make(map[string]*moduleData)
		mod.sourceImportByPfx[scope.root] = scopeImports
		for _, impStmt := range scope.imports {
			allowXMLPrefix := sourceRootYangVersion(scope.root) == "1.1"
			if err := validateYangIdentifierArg("import", impStmt.Argument, impStmt, allowXMLPrefix); err != nil {
				return err
			}
			if err := validateDependencyStatementChildren(impStmt); err != nil {
				return err
			}
			prefixStmt, err := singletonChild(impStmt, "prefix")
			if err != nil {
				return err
			}
			pfx := ""
			if prefixStmt != nil {
				pfx = prefixStmt.Argument
			}
			if pfx == "" {
				return fmt.Errorf("import %q in %s has no prefix", impStmt.Argument, scope.label)
			}
			if err := validateYangIdentifierArg("prefix", pfx, prefixStmt, allowXMLPrefix); err != nil {
				return err
			}
			if pfx == scope.localPrefix {
				return fmt.Errorf("import prefix %q in %s collides with %s prefix", pfx, scope.label, scope.localPrefixKind)
			}
			if pfx == mod.name {
				return fmt.Errorf("import prefix %q in %s collides with module name", pfx, scope.label)
			}
			targetRevision, err := statementRevisionDate(impStmt)
			if err != nil {
				return err
			}
			if prev := seenPrefixes[pfx]; prev.name != "" {
				if c.validationMode == ValidationVendorCompatible && prev.name == impStmt.Argument && prev.revision == targetRevision {
					mod.recordVendorCompatibleWarning(
						impStmt,
						[]*yangparse.Statement{prev.stmt},
						"duplicate import prefix %q in %s for equivalent import %q revision %q at %s; ignored in vendor-compatible mode",
						pfx,
						scope.label,
						impStmt.Argument,
						targetRevision,
						impStmt.Location(),
					)
					continue
				}
				return fmt.Errorf("duplicate import prefix %q in %s for imports %q at %s and %q at %s", pfx, scope.label, prev.name, prev.stmt.Location(), impStmt.Argument, impStmt.Location())
			}
			seenPrefixes[pfx] = importPrefixSeen{name: impStmt.Argument, revision: targetRevision, stmt: impStmt}
			if impStmt.Argument == mod.name {
				return fmt.Errorf("module %q imports itself at %s", mod.name, impStmt.Location())
			}
			mod.imports = append(mod.imports, Import{
				Prefix:      pfx,
				Name:        impStmt.Argument,
				Revision:    targetRevision,
				description: childArg(impStmt, "description"),
				reference:   childArg(impStmt, "reference"),
			})
			targetName := impStmt.Argument
			target := c.modulesByKey[moduleKey(targetName, targetRevision)]
			if targetRevision == "" {
				if identity, path := c.registeredSource("module", targetName, ""); path != "" {
					// An earlier pinned import must not override the catalog's
					// deterministic choice for an unpinned dependency.
					target = c.modulesByKey[moduleKey(targetName, identity.revision)]
				} else if target == nil {
					target = c.modules[targetName]
				}
			}
			if target == nil || target.stmt == nil || targetRevision != "" && target.revision != targetRevision {
				candidate, err := c.findModuleCandidate(targetName, targetRevision)
				if err != nil {
					return err
				}
				var loadErr error
				target, loadErr = c.loadNamedModuleCandidate(candidate, targetName, c.allImplemented, false)
				if loadErr != nil {
					return loadErr
				}
			}
			// RFC 7950 §7.1.5: there MUST NOT be any circular chains of
			// imports.
			if i := slices.Index(c.importing, target); i >= 0 {
				chain := make([]string, 0, len(c.importing)-i+1)
				for _, importing := range c.importing[i:] {
					chain = append(chain, importing.name)
				}
				chain = append(chain, target.name)
				if err := mod.sourceRuleViolation(impStmt, nil, "import cycle %s at %s", strings.Join(chain, " -> "), impStmt.Location()); err != nil {
					return err
				}
			}
			// RFC 7950 §12: a YANG version 1 module or submodule MUST NOT
			// import a YANG version 1.1 module by revision.
			if targetRevision != "" && target != nil && target.stmt != nil && sourceRootYangVersion(scope.root) != "1.1" && sourceRootYangVersion(target.stmt) == "1.1" {
				if err := mod.sourceRuleViolation(impStmt, nil, "YANG version 1 %s must not import YANG version 1.1 module %q by revision at %s", scope.label, targetName, impStmt.Location()); err != nil {
					return err
				}
			}
			if c.allImplemented && target != nil && !target.implemented {
				c.markImplemented(target)
				c.dirty = true
			}
			scopeImports[pfx] = target
			if _, ok := mod.importByPfx[pfx]; !ok {
				mod.importByPfx[pfx] = target
			}
		}
	}
	return nil
}

func (c *Context) markImplemented(mod *moduleData) {
	if mod == nil || mod.implemented {
		return
	}
	mod.implemented = true
	c.registerNameDefault(mod)
}

// Schema returns the loaded module's schema IR.
func (c *Context) Schema(module string) (Module, error) {
	if err := c.rebuildIfDirty(); err != nil {
		return Module{}, wrap("schema tree", err)
	}
	mod := c.modules[module]
	if mod == nil {
		mod = c.modulesByNS[module]
	}
	if mod == nil || mod.stmt == nil {
		return Module{}, wrap("schema tree", fmt.Errorf("module %q not loaded", module))
	}
	return Module{mod: mod}, nil
}

// SchemaRevision returns the loaded module revision's schema IR. An empty
// revision looks up a module that declares no revision; use Schema for the
// context's latest/default same-name module view.
func (c *Context) SchemaRevision(module, revision string) (Module, error) {
	if err := c.rebuildIfDirty(); err != nil {
		return Module{}, wrap("schema tree", err)
	}
	mod := c.modulesByKey[moduleKey(module, revision)]
	if mod == nil {
		mod = c.modulesByNSKey[moduleKey(module, revision)]
	}
	if mod == nil || mod.stmt == nil {
		if revision == "" {
			return Module{}, wrap("schema tree", fmt.Errorf("module %q with no revision not loaded", module))
		}
		return Module{}, wrap("schema tree", fmt.Errorf("module %q revision %q not loaded", module, revision))
	}
	return Module{mod: mod}, nil
}

// GetModule returns a loaded module by name. A nil revision selects the
// context's latest/default same-name module; a non-nil revision selects that
// exact loaded revision.
func (c *Context) GetModule(name string, revision *string) (Module, bool) {
	if err := c.rebuildIfDirty(); err != nil {
		return Module{}, false
	}
	var mod *moduleData
	if revision == nil {
		mod = c.modules[name]
	} else {
		mod = c.modulesByKey[moduleKey(name, revisionString(revision))]
	}
	if mod == nil || mod.stmt == nil {
		return Module{}, false
	}
	return Module{mod: mod}, true
}

// FindModuleByNamespace returns the context's latest/default loaded module for a
// namespace.
func (c *Context) FindModuleByNamespace(namespace string) (Module, bool) {
	if err := c.rebuildIfDirty(); err != nil {
		return Module{}, false
	}
	mod := c.modulesByNS[namespace]
	if mod == nil || mod.stmt == nil {
		return Module{}, false
	}
	return Module{mod: mod}, true
}

// FindModuleByNS returns the context's latest/default loaded module for a
// namespace.
//
// Deprecated: use FindModuleByNamespace.
func (c *Context) FindModuleByNS(namespace string) (Module, bool) {
	return c.FindModuleByNamespace(namespace)
}

// Modules returns a stable snapshot of modules known to the context.
func (c *Context) Modules() []Module {
	if err := c.rebuildIfDirty(); err != nil {
		return nil
	}
	out := make([]Module, 0, len(c.loadOrder))
	for _, mod := range c.loadOrder {
		if mod.stmt != nil && mod.implemented {
			out = append(out, Module{mod: mod})
		}
	}
	return out
}

func (c *Context) rebuildIfDirty() error {
	if c == nil || c.closed {
		return fmt.Errorf("context is closed")
	}
	if !c.dirty {
		return nil
	}
	warnings := len(c.loadWarnings)
	for {
		amending, err := c.rebuild()
		if amending < 0 || c.implementedAmendingModules() == amending {
			if err != nil {
				return err
			}
			break
		}
		// A module implemented only after augments and deviations were
		// applied, such as one a leafref path names, contributes its own:
		// rebuild with it implemented. Implemented modules only accumulate,
		// so this ends.
		c.loadWarnings = c.loadWarnings[:warnings]
	}
	c.dirty = false
	return nil
}

// rebuild materializes the schema IR of every loaded module. It returns the
// number of implemented modules that declare augments or deviations when
// those were applied, or -1 if it failed before applying them.
func (c *Context) rebuild() (amending int, err error) {
	c.beginRebuild()
	defer func() { err = c.endRebuild(err) }()
	for _, mod := range c.loadOrder {
		mod.resetIR()
		if err := mod.collectDefinitions(); err != nil {
			return -1, err
		}
	}
	for _, mod := range c.loadOrder {
		if err := mod.validateExtensionInstances(); err != nil {
			return -1, err
		}
	}
	if err := c.validateEnabledFeatures(); err != nil {
		return -1, err
	}
	for _, mod := range c.loadOrder {
		mod.validateIfFeatureExpressions()
	}
	for _, mod := range c.loadOrder {
		mod.validateStatusReferences()
	}
	if err := c.firstSchemaError(); err != nil {
		return -1, err
	}
	for _, mod := range c.loadOrder {
		if mod.stmt != nil {
			mod.buildIR()
		}
	}
	if err := c.firstSchemaError(); err != nil {
		return -1, err
	}
	for _, mod := range c.loadOrder {
		for _, top := range mod.sourceTopStatements() {
			if err := mod.validateYangVersionSpecificStatements(top); err != nil {
				return -1, err
			}
		}
	}
	c.implementAmendmentTargets()
	amending = c.implementedAmendingModules()
	c.applyAugments()
	for _, mod := range c.loadOrder {
		mod.collectDeviations()
	}
	for _, mod := range c.loadOrder {
		mod.prepareSchemaPaths()
	}
	for _, mod := range c.loadOrder {
		mod.validateSiblingNames()
	}
	for _, mod := range c.loadOrder {
		mod.validateListConstraints()
	}
	for _, mod := range c.loadOrder {
		mod.validateDefaultRules()
	}
	if err := c.firstSchemaError(); err != nil {
		return amending, err
	}
	for _, mod := range c.loadOrder {
		if err := mod.parseTypes(); err != nil {
			return amending, err
		}
	}
	for _, mod := range c.loadOrder {
		if err := mod.validateGroupingBodyTypes(); err != nil {
			return amending, err
		}
	}
	for _, mod := range c.loadOrder {
		if err := mod.validateTypedefTypes(); err != nil {
			return amending, err
		}
	}
	for _, mod := range c.loadOrder {
		if err := mod.validateTypedefDefaultValues(); err != nil {
			return amending, err
		}
	}
	for _, mod := range c.loadOrder {
		if err := mod.validateListConstraintTypes(); err != nil {
			return amending, err
		}
	}
	for _, mod := range c.loadOrder {
		mod.resolveLeafRefs()
	}
	if err := c.validateLeafrefCycles(); err != nil {
		return amending, err
	}
	c.resolveLeafrefRealtypes()
	for _, mod := range c.loadOrder {
		if err := mod.validateDefaultValues(); err != nil {
			return amending, err
		}
	}
	for _, mod := range c.loadOrder {
		mod.resolveIdentities()
	}
	if err := c.firstSchemaError(); err != nil {
		return amending, err
	}
	for _, mod := range c.loadOrder {
		mod.applyRefImplementedPolicy()
	}
	return amending, nil
}

// validateEnabledFeatures reports the first unknown enabled feature, visiting
// modules in load order and each module's features by name, so the error does
// not depend on map iteration order.
func (c *Context) validateEnabledFeatures() error {
	if c == nil {
		return nil
	}
	for _, mod := range c.loadOrder {
		if mod == nil || mod.stmt == nil || c.modules[mod.name] != mod {
			continue
		}
		for _, feature := range slices.Sorted(maps.Keys(c.enabledFeatures[mod.name])) {
			if mod.featureMap[feature] == nil {
				return fmt.Errorf("unknown feature %q for module %q", feature, mod.name)
			}
		}
	}
	return nil
}

func (c *Context) firstSchemaError() error {
	for _, mod := range c.loadOrder {
		if mod.schemaErr != nil {
			return mod.schemaErr
		}
	}
	return nil
}
