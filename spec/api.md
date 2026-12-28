# Cambium SDK API — Contract

> Status: **normative draft v0.2** · Layer: `/spec` (shared, **language-neutral** contract).
> **Implemented binding today: Go** (`go/cambium`, `go/codegen`, `go/compat`, the stable
> pure-Go `go/datatree`, and deprecated `go/libyangbackend`). This file specifies **behavior**, not
> signatures: the Go API reference is the package godoc on
> [pkg.go.dev](https://pkg.go.dev/github.com/signalbreak-labs/cambium/go). Where godoc and this
> contract disagree on behavior, **`/spec` wins**.
>
> The contract is **language-neutral** so a future `/<lang>/` binding can attach as a peer (see
> `AGENTS.md` → "Adding a language binding"); a few cross-language mapping notes below describe how a
> non-Go binding would render a construct, and are marked as illustrative.
>
> Cambium is the **goyang successor SDK** — it matches goyang's schema introspection and adds a real
> data layer, validation, diff/merge, and order-correct typed-struct codegen where the selected tier
> supports those features. It does **not** send NETCONF or generate Terraform providers (those are
> downstream consumers; see `AGENTS.md`).

## Implementation tiers

This API contract is tiered:

- **Schema-IR tier (pure Go, `CGO_ENABLED=0`):** packages `cambium`, `codegen`, `compat`. Guarantees
  libyang-free public handles, effective schema declaration order, type/constraint metadata,
  module/import/prefix APIs, and codegen input order.
- **Pure-Go data tier (stable, primary shipping tier, `CGO_ENABLED=0`):** package `datatree`. A
  cgo-free generic data tree providing JSON_IETF and XML parse/serialize, typed immutable `Value`
  storage, structured opaque `anydata`/`anyxml`, RPC/action/notification operations (`ParseOp` /
  `ParseOpModules`), RFC 7952 metadata annotations, RFC 6243 with-defaults output modes
  (`SerializeWithOptions`), defaults (`ApplyDefaults` / `AddDefaults`), validation (mandatory,
  cardinality, uniqueness, predicated leafrefs, `deref()`, `must`/`when` over XPath 1.0 + YANG 1.1,
  and opt-in `StrictValidation` returning `ErrUnsupportedValidation`), mutable path-addressed CRUD
  (`New`, `NewModules`, `Duplicate`, `NewPath`, `SetValue`, `RemovePath`, `UnlinkPath`),
  generation-checked `NodeRef` handles (`CAMBIUM_E0007`), `Select`, `Slice`, positional-only
  `UserOrderedList` / `UserOrderedLeafList` handles (`CAMBIUM_E0005`), transactional
  `Diff`/`DiffApply`, atomic `Merge` (`CAMBIUM_E0003`), and pure-Go gNMI atomic JSON_IETF updates
  (`go/gnmi.JSONIETFAtomicUpdateTree`, invariant I6). `Validate()` and
  `ValidateWithOptions(ValidationOptions{})` check required leafref leaves and
  leaf-lists with list-key predicates and `deref()` paths against the selected
  rows by default (`LeafRefPredicates` is retained as a compatibility field).
  Unsupported predicated paths return an evaluation error.
  `ValidationOptions{StrictValidation: true}` returns an error wrapping
  `ErrUnsupportedValidation` instead of silently skipping unsupported checks.
- **Backend/data tier (deprecated, frozen, cgo):** package `libyangbackend`. Frozen with no
  new features or C-engine patches pending CI workflow cutover and removal
  (see `docs/adr/0007-deprecate-libyangbackend-focus-datatree.md`).

The pure-Go default packages MUST build and test with `CGO_ENABLED=0` and MUST NOT import libyang or
`internal/libyang` through their dependency closure. Byte-for-byte serialization parity applies only
to Backend/data-tier runs. Schema IR parity is property-level. A future non-Go binding remains free
to implement the data tier over its own engine.

## Governing decisions

These decisions govern the whole surface.

- **D-1 — Handle model: BORROWED.** `NodeRef`/`SchemaNodeRef`/`Module` are domain handles; no engine
  pointer, cgo pointer, `unsafe` value, or backend-internal type crosses the public boundary. In Go,
  `NodeRef` is a value type carrying a generation tag; using it after a mutation that advances the
  tree's generation returns `CAMBIUM_E0007` (Stale). (A binding with compile-time borrow checking may
  enforce this statically instead.) Iterators (`children()`, `traverse()`, `select()`) materialize an
  **ordered list of handles** from the tier's ordered IR/data tree — never from map iteration and
  never from per-node cgo calls.
- **D-2 — Borrow discipline.** Reads return short-lived handles; **all mutation is path-addressed on
  the `DataTree`** (`new_path`/`set_value`/`remove_path`). There is no long-lived mutable node handle.
- **D-3 — Frozen context.** A mutable `ContextBuilder` is the only thing that loads modules / sets
  features; `Build()` consumes it into an immutable `Context` that is safe to share for reads. Data
  trees are created from a frozen `Context`, so "no mutation after freeze" is structural, not a doc
  promise. A `DataTree` is not concurrency-safe.
- **D-4 — Codegen serialization: NATIVE serializer + CI byte-gate.** Generated typed structs carry a
  per-struct field-order manifest and serialize with a **native walk** (self-contained, no live
  `Context` needed at runtime). CI asserts the generated bytes equal libyang's `LYD_XML`/`LYD_JSON`
  for the same data, so generated order can never silently disagree with the engine. (Engine
  round-trips are reserved for `validate()`/`diff()`, which genuinely need libyang.)
- **D-5 — Validation typing: RUNTIME.** Validation is a runtime `Validate(mode)` call; there is **no**
  validated/unvalidated typestate. On failure it returns a structured `ValidationErrors` list.
- **D-6 — Ordering scope.** `ordered-by user` is byte-exact (`UserOrdered`/`UserOrderedLeafList`);
  `ordered-by system` is canonical-deterministic only. No fidelity-replay API.

## Cross-language mapping

The Go surface is the reference today. The contract is language-neutral: should an additional
binding attach, it renders the same constructs idiomatically — a `Result`-style return maps to Go's
`(T, error)`, an optional to `(T, ok bool)`, an iterator to `[]T` or `iter.Seq[T]`, RAII cleanup to
`Close()`, and a consuming method to one that takes the owner and returns `(owner, error)`.

Note the one intentional Go default difference: `SerializeFlags{}` has `Siblings: false`; use
`DefaultSerializeFlags()` for the default profile (which sets `Siblings: true`). Within a tier,
type/method names, ordering semantics, and error rule-codes MUST match across bindings. Schema IR
parity is asserted on ordered properties; byte-for-byte serialization output is a CI gate only for
Backend/data-tier fixtures where both sides have a comparable backend.

## Area contracts (normative behavior; Go signatures in the package godoc)

- **A · Context / loading.** `ContextBuilder` (mutable: search paths, `load_module(name, revision?,
  features)`, `load_module_str`, `load_module_path(path)`, flags) → `build()` → frozen `Context`
  (safe to share for reads). The frozen context enumerates modules (`modules()`), returns `Module` handles,
  parses data/op documents, and creates empty in-memory trees (`new_data`). `ParseMode`,
  data `ValidateMode`, and `ContextFlags` are **composable flag structs**. Schema-source
  validation strictness is a separate builder-level `ValidationMode` enum.

  The native Go backend also accepts `Context.ParseAt(path, format, mode, value)`.
  At `/` it delegates to the full document parser. At any other absolute
  instance path it accepts one RFC 7951 object for a container or keyed
  list entry. Each list step requires quoted equality predicates for all
  keys. A path cannot descend into `anydata` or `anyxml` content.
  The result includes ancestors and predicate keys. Supplied keys
  must match the typed instance or parsing fails with `CAMBIUM_E0002`.
  Unless `ParseOnly` is set, validation covers the entire constructed document.

  Module loading and enumeration:
  - Go exposes `NewContextBuilder(ContextFlags)` with `SearchPath`,
    `UnsetSearchPath`, `SearchPaths`, `RegisterSourcePaths`, `SetFeatures`, `SetFeaturePolicy`, `SetValidationMode`,
    `SetDeviationPolicy`, `SetRefinementPolicy`,
    `LoadModule(name, revision, features)`, `LoadModuleFromPath`,
    `LoadModuleStr`, and `Build`. `Build` returns a frozen `Context`;
    post-build search-path, feature, validation-mode, or module-loading
    mutation or a second `Build` returns `CAMBIUM_E0001`, including through a
    builder copied before the first `Build`. `Context.IsFrozen()` reports a
    live frozen context; nil, mutable, and closed contexts return false.
    The legacy mutable `NewContext` path
    remains for the migration ramp. Public methods on a nil Go `*Context` do
    not panic; mutating methods and schema lookups return `CAMBIUM_E0001`, and
    snapshot lookups return empty results.
  - `ContextBuilder.RegisterSourcePaths(paths ...string)` catalogs declared
    module/submodule names and newest declared revisions before any module
    loads, independently of filenames. Registration parses source identity;
    it does not load, implement, or semantically compile unused sources.
    Dependency lookup selects registered sources before ordinary search paths;
    an unpinned import selects the newest registered revision even after an
    older pinned import has loaded. Revision pins remain exact. A registration
    batch is atomic; the same physical path is idempotent, and different files
    with one kind/name/revision identity are rejected. Source files must remain
    unchanged until `Build`. `LoadReport` lists only sources actually loaded.
  - Explicit source corrections are scoped to one module file. The loader
    consumes an immutable snapshot without rewriting the original file.
    Named normalizers run before deviation removal. Each edit must match
    its input bytes and each deviation target must match exactly one
    direct declaration by its decoded schema path. A missing match or a
    corrected module unused at build time is a stale correction
    (`CAMBIUM_E0001`). No partial context is published.
    Go exposes `CorrectSource`, `ContextBuilder.RegisterCorrectedSources`
    and the optional backend's `LoadModulesWithSources`. A corrected
    module reserves one revision for both direct and imported loads.
    With corrections, the native batch freezes its module set on success.
    Both tiers expose `LoadReport().SourceRewrites()` with the file, line,
    byte offset, rule, optional target, and before/after text for each edit.
  - YANG source accepted by `LoadModuleStr` / `LoadModuleFromPath` must be
    valid UTF-8 and use only legal RFC 7950 source characters: tab, carriage
    return, line feed, ordinary Unicode scalar values, and no other C0 control
    characters, surrogate code points, or Unicode noncharacters. Violations
    fail before syntax parsing with the parse rule code (`CAMBIUM_E0002` at
    public parse boundaries; context-loading wrappers may surface
    `CAMBIUM_E0001` while preserving the parse cause).
  - A loaded module must declare both `namespace` and `prefix`; missing or
    duplicate required module metadata fails loading with `CAMBIUM_E0001`.
    Direct `belongs-to` is invalid in a module.
    Optional `yang-version`, when present, must be a singleton `1` or `1.1`.
    Optional module `contact`, `organization`, `description`, and `reference`
    header metadata are singleton statements. Absent `yang-version` defaults to
    YANG 1.0; `anydata`, `action`, notifications nested under data nodes,
    direct nested `choice` shorthand cases, and `must` statements directly
    under operation `input`, operation `output`, or `notification` require
    `yang-version 1.1`; boolean `if-feature` expressions and `pattern`
    `modifier` substatements also require `yang-version 1.1`, as do
    `if-feature` statements under `enum`, `bit`, `identity`, or `refine`,
    multiple `base` statements on `identity` definitions or `identityref` type
    bodies, `empty` or `leafref` union member types, list key leaves with type
    `empty`, identifiers starting with `xml` in any case, and default
    statements on `leaf-list` nodes. Cross-module augments that add mandatory
    config nodes require `yang-version 1.1` and a direct `when` statement; only
    the augment's own nodes count, a non-presence container through its
    children (RFC 7950 §3), not nodes below a presence container, list, or case.
    Explicit `require-instance` statements on `leafref` types also require
    `yang-version 1.1`.
  - Loaded submodules must declare a `belongs-to` parent and that `belongs-to`
    statement must declare one `prefix`; missing or duplicate required
    submodule metadata fails loading with `CAMBIUM_E0001`. Direct known
    non-extension children of `belongs-to` are limited to `prefix`. Direct
    `namespace` and direct `prefix` are invalid in a submodule. Optional
    module/submodule `yang-version`, when present, must be a singleton `1` or
    `1.1` and has no standard non-extension children. Optional submodule
    `contact`, `organization`, `description`, and `reference` header metadata
    are singleton statements. In YANG 1.0, a submodule can reference
    definitions from another submodule of the same parent only if the
    referencing submodule includes the defining submodule. In YANG 1.1, a
    submodule can reference definitions in the parent module and all submodules
    included by the parent module without a direct sibling `include`. A YANG
    1.1 submodule `include` is valid only when the parent module also directly
    includes that nested submodule. Parent and nested selectors must resolve
    to the same submodule source revision; either selector may be pinned or
    unpinned. An unpinned nested include reuses the parent's resolved selection.
    Include bindings are local to each parent module revision, and conflicting
    selections fail loading in both validation modes.
  - Scalar statements with no standard substatements, including `namespace`,
    `prefix`, `contact`, `organization`, `description`, `reference`, `default`,
    `status`, `units`, and related metadata/value statements, reject known
    non-extension children with `CAMBIUM_E0001`.
  - Loaded module and submodule `revision` statements, plus `import` and
    `include` `revision-date` pins, must use valid `YYYY-MM-DD` calendar dates.
    By default, duplicate direct revision dates fail loading with
    `CAMBIUM_E0001`. Malformed dates and multiple `revision-date` statements
    on one dependency always fail with that code. Revision `description` and
    `reference` metadata are singleton statements, and direct known
    non-extension children of `revision` are limited to those statements. The
    same singleton metadata rule applies to import/include `description` and
    `reference` metadata.
  - `ContextBuilder.SetRevisionPolicy(RevisionPolicy)` selects independent
    allowances for direct module and submodule revision dates in subsequent
    source registrations and loads. The zero value keeps the selected validation
    mode's behavior. In strict mode, `AllowDuplicateDates` preserves repeated
    declarations and `AllowOutOfOrderDates` accepts dates outside newest-first
    order. Each accepted defect uses its existing `LoadReport.Warnings`
    diagnostic with the offending and previous source locations. Revision
    history stays in declaration order and the latest date remains the effective
    revision. Strict filename matching, import/include pins, statement placement,
    and revision metadata validation retain their existing rules.
  - `ValidationStrict` is the default schema-source validation mode. An explicit
    `ValidationVendorCompatible` mode may downgrade selected real-world vendor
    YANG defects to `LoadReport.Warnings` diagnostics while preserving strict
    behavior by default. Covered compatibility relaxations include duplicate
    direct module/submodule `revision` dates, out-of-order top-level
    revisions, direct submodule entrypoints that can be resolved to their
    parent module, augment and deviation targets excluded by the enabled
    feature set, cross-module mandatory config augments, config false mandatory leaves with
    explicit defaults, unambiguous local-name schema-path fallbacks
    for vendor deviation/leafref paths, leafref cycles, import and include cycles (RFC 7950
    §7.1.5, §7.1.6), a module and submodule with different `yang-version`s or a
    YANG 1.0 module importing a YANG 1.1 module by revision (§12), and
    same-module references from a current definition to a deprecated or
    obsolete one, or from a deprecated to an obsolete one, through `type`,
    `uses`, `base`, or `if-feature` (§7.21.2; a definition without `status`
    takes its closest ancestor's), and unknown backslash escapes in
    double-quoted `pattern` arguments (§6.1.3 defines only `\n`, `\t`, `\"`,
    and `\\` there), preserved verbatim as regex escapes with one warning per
    occurrence naming its source location; unknown escapes in any other
    double-quoted argument remain errors in every mode. A `pattern` that Cambium
    cannot compile, because it is not XSD syntax or exceeds a compile limit, is
    kept in `ResolvedString.Unenforced` instead of failing the load, with one
    warning per pattern statement naming its source location. `Patterns` then
    lists only enforced patterns, and enforcing the others is left to the device.
    Strict loads reject such a pattern. Duplicate revision
    warnings include
    the module/submodule name, duplicate revision date, the duplicate statement
    source location, and the previous declaration as a related location when
    available. Other revision defects, including malformed dates and duplicate
    dependency `revision-date` statements, remain errors.
  - An augment may target a node that another augment creates; augment
    targets resolve independently of declaration and module-load order.
    An augment or deviation whose target does not resolve fails loading in
    every mode unless the deviation is disabled by `DeviationPolicy.IgnoreAll`
    or the path stops at a node the enabled feature set
    excluded: one whose own `if-feature`, `refine`-added `if-feature`,
    enclosing `uses`, or declaring `augment` is disabled. The step must name that node's module, so a wrong
    or unresolvable prefix is not an exclusion. Strict mode rejects that case too, naming the excluded node
    ("excluded by feature policy"); `ValidationVendorCompatible` skips the
    statement with a warning. A skipped augment drops declared content, so its
    warning has kind `omitted_schema_content` and `LoadReport.OmittedContent()`
    returns it; an empty result means no relaxation dropped declared content.
    A typo or a missing dependency is never relaxed.
  - `ContextBuilder.SetDeviationPolicy(DeviationPolicy)` selects how loaded
    deviation modules change the effective schema. The zero value applies every
    deviation. `IgnoreNotSupported` keeps nodes targeted by `deviate
    not-supported` while still applying add/replace/delete; the decision is made
    while deviations are collected, before any static reference is validated.
    `IgnoreAll` takes precedence and suppresses add/replace/delete/not-supported
    effects throughout the loaded dependency closure. Ignored deviations do not
    promote their target modules to implemented status. Their targets need not
    exist; source syntax, property cardinality, and source-scoped type
    restrictions remain validated without checking target applicability. Every
    `Deviation` reports `Applied()` (false for any ignored operation),
    `SourceLocation()`, and `Statement()` (the property statement, including
    nested restrictions, or `deviate` for an operation without properties);
    `LoadReport.DeviationPolicy` and `LoadReport.IgnoredDeviations` record the
    policy and what it kept.
  - `ContextBuilder.SetRefinementPolicy(RefinementPolicy{IgnoreAll: true})`
    explicitly suppresses all `uses`/`refine` effects, including refine-added
    feature conditions, while preserving the grouping's original declarations
    and constraints. The zero policy applies normal RFC refinements. Ignored
    targets need not exist, but declaration syntax and shape remain validated.
    `LoadReport.RefinementPolicy` records the selection.
  - `ContextBuilder.SetMaxSchemaNodes(limit)` bounds the schema nodes `Build`
    instantiates: each node counts once per instantiation (per `uses` of its
    grouping, per augment, and once more for the standalone check of each
    grouping body). `Build` fails with a `resource_limit` diagnostic naming the
    limit as soon as expansion exceeds it, before the expansion completes.
    `0` selects `DefaultMaxSchemaNodes` (8,388,608), about 2.5 times what the
    full Junos configuration schema needs; services loading untrusted YANG
    should set a lower limit.
  - An explicitly enabled feature whose own `if-feature` condition is false is
    effectively disabled, reported in `DisabledFeatures`, and produces a
    `LoadReport` warning. `SetFeatures` takes explicit feature names; there is
    no wildcard.
  - `ContextBuilder.SetFeaturePolicy(FeaturePolicy{RetainAll: true})` retains
    every declaration that `if-feature` would otherwise filter, including
    complementary expressions such as `f` and `not f`. It covers roots,
    transitive imports, and included submodules without enumerating feature
    names. This is a schema analysis / generation view, not a realizable
    device feature profile. The zero policy preserves normal feature
    evaluation. Source expressions remain available through `IfFeatures()`;
    invalid expressions, unknown references, dependency cycles, conditional
    keys, and conditional enum/bit defaults still fail validation. Other
    schema validation and deviation policies still apply. `FeatureValue`
    and `LoadReport.EnabledFeatures` / `DisabledFeatures` retain their
    evaluated-selection semantics; `LoadReport.FeaturePolicy` identifies
    declaration retention explicitly. Changing the policy after `Build`
    fails with `CAMBIUM_E0001`.
  - A namespace cannot be reused by different module names in one context;
    namespace collisions fail loading with `CAMBIUM_E0001`.
  - Conflicting duplicate loads of the same module name plus revision fail with
    `CAMBIUM_E0001`; reloading the same file path may still promote an
    import-only module to implemented.
  - Pure-Go `ContextFlags.DisableSearchdirCwd` disables the goyang/libyang-style
    implicit current-working-directory module lookup. Without it, `LoadModule`
    searches `.` before configured search paths. `ContextFlags.AllImplemented`
    marks implicitly imported modules as implemented so `Modules()` includes
    them; without that flag, imported modules that an implemented module's
    leafref paths, augments, or non-ignored deviations name are still promoted to
    implemented status. Only implemented modules contribute augments and
    deviations (RFC 7950 §5.6.5): an import-only module's own augments and
    deviations are not applied, so a deviation module must be loaded
    explicitly. `ContextFlags.RefImplemented`
    extends promotion to imported modules referenced by explicit prefixes in
    `must`, `when`, and default values. `NoYangLibrary` is a pure-Go no-op
    because the default context does not auto-load an internal yang-library module.
  - Module names passed to `LoadModule` must be YANG module identifiers, not
    filesystem paths; malformed names fail with `CAMBIUM_E0001` before
    search-path lookup. A file discovered for `LoadModule(name)` or an
    `import` dependency must declare a matching `module` statement before it
    can enter the context; submodules load only through `include` resolution.
    For revision-suffixed filenames (`name@YYYY-MM-DD.yang`), the source's
    effective/latest declared revision must match the filename date before
    unpinned lookup may select it; an explicit revision pin also fails closed if
    the matching revision-suffixed candidate exists but its effective revision
    differs, rather than falling back to `name.yang`.
    In `ValidationVendorCompatible`, a revision-suffixed filename may match any
    direct `revision` statement with that date after duplicate-revision warnings
    are collected; the loaded module identity and cache key still use the
    effective/latest declared revision.
    Explicit revision strings passed to `LoadModule` must be valid
    `YYYY-MM-DD` calendar dates; malformed pins fail with `CAMBIUM_E0001`
    before search-path lookup. Failed module loads are transactional at the
    context boundary: a dependency/import/include error must not leave the
    requested module, newly loaded dependencies, or inline
    `ContextBuilder.LoadModule` feature mutations visible through later schema
    lookups. Use `LoadModuleFromPath` for explicit file paths.
  - `Context.SetFeatures(module string, features []string) error` replaces the
    enabled feature set for the named module in the pure-Go default path.
    The module name and every enabled feature name must be valid local YANG
    identifiers; malformed names fail immediately with `CAMBIUM_E0001`.
    Features are disabled by default; `if-feature` expressions are evaluated
    against this set when the schema IR is materialized. Invalid syntax,
    unknown local/prefixed feature references, and feature dependency cycles
    fail context construction with `CAMBIUM_E0001`. Enabled feature names must
    resolve to declared module-local features once the named module is loaded.
    YANG 1.0 sources may use only a single feature reference per `if-feature`;
    YANG 1.1 sources may use `not`, `and`, `or`, and parentheses, and may
    attach `if-feature` to `enum`, `bit`, `identity`, and `refine`. A
    `refine`'s `if-feature` statements are added to its target (RFC 7950
    §7.13.2): they remove the target from the effective schema when they
    evaluate false and never gate the refine's other properties. Public
    schema-node handles expose direct node plus applied `uses`, `augment`, and
    `refine` `if-feature` expression strings in declaration/effective order
    through `IfFeatures()`; feature, identity, enum/bit value,
    extension-instance, and deviation handles expose their direct source
    expressions.
  - `Context.LoadModuleFromPath(path string) error` loads a YANG module from a file
    path and registers that file's directory for sibling imports/includes; no
    search-directory dance is required. Valid submodules cannot be loaded
    directly through `LoadModuleFromPath` or `LoadModuleStr`; after ordinary
    submodule metadata validation they fail with `CAMBIUM_E0001` and must enter
    the context through an including parent module. In
    `ValidationVendorCompatible`, a direct submodule path is treated as a load
    request for its `belongs-to` parent module when the parent can be found by
    the configured search paths; the parent module becomes the requested
    implemented module and a warning records the submodule entrypoint. A failed
    path load must not
    leave the file's directory in the context search path unless it was already
    configured.
  - Search paths ending in `...` recursively scan the parent directory using
    goyang-compatible module filename precedence. Each scanned directory applies
    direct lookup precedence before descending: `name.yang` first, then valid
    same-directory `name@revision.yang` candidates, then child directories.
  - `Context.SearchPaths() []string` returns a copy of the configured search
    paths, excluding implicit current-working-directory lookup. `UnsetSearchPath`
    removes a configured path during the mutable phase; frozen contexts reject it
    with `CAMBIUM_E0001`.
  - `Context.Schema(module string) (Module, error)` accepts a module name or
    namespace and returns the latest/default same-name or same-namespace loaded
    module.
  - `Context.SchemaRevision(module, revision string) (Module, error)` accepts a
    module name or namespace and returns a loaded exact module revision. Use it
    when multiple revisions coexist in one context.
  - `Context.GetModule(name string, revision *string) (Module, bool)` returns a
    loaded module by name, with `nil` selecting the latest/default same-name
    module and a non-nil revision selecting an exact loaded revision.
    `Context.FindModuleByNamespace(namespace string) (Module, bool)` returns the
    latest/default loaded module for a namespace. These lookup helpers can
    return imported-but-not-implemented dependency modules. Go also keeps
    `FindModuleByNS` as a deprecated spelling alias for branch compatibility;
    new code uses `FindModuleByNamespace`.
  - `Context.Modules() []Module` returns borrowed handles for every implemented
    module in the context, including any modules auto-loaded as dependencies.
    The returned order is stable for a materialized context snapshot but is not a
    semantic ordering contract.
  - In the optional backend, `LoadModules` builds a fresh context. It adds
    search paths and requests roots in their respective input orders, then
    compiles once. Failure returns a context error and no usable context.
    A successful batch restores eager compilation for subsequent loads.
    Creating the first data tree freezes the module set.
    `LoadOptions.ImplementReferences` also implements modules referenced by
    schema defaults and modules defining nodes referenced by `must` and
    `when`. Callers must request the modules defining identities used only
    in instance data or XPath string literals.
  - The backend's `Context.ModuleNames()` returns an owned snapshot of the
    implemented names in the same order as `Modules()` without building the
    schema mirror. Dependency discovery can affect this order. Reading names
    leaves the freeze state unchanged. The snapshot survives later loads
    and context closure.
  - The backend's `Context.SchemaShape(path, maxNodes)` copies one compiled
    data subtree without constructing the rich schema mirror. The absolute
    path starts with a module-qualified name, inherits the previous module
    on unqualified steps and includes choice and case steps. No predicates,
    operations or notifications are supported. Fields are in schema preorder,
    starting at depth zero. The caller owns the result across loads and
    closure. A nonpositive or exceeded node limit yields
    `ErrSchemaShapeLimit`. Errors return no fields. The snapshot describes
    structure and outer leaf types only. Use the full handles for resolved
    types, restrictions and other semantic metadata.
- **B · Schema introspection.** `Module` and `SchemaNodeRef` are borrowed handles with goyang-grade
  metadata (module namespace/prefix/revision/header text, node name, kind,
  config, status, mandatory, presence, description, units, default, min/max
  elements, uniques). `children()`/`top_level()`/`input()`/`output()` walk Cambium's ordered
  effective-schema IR in **declaration order** (I2/I4) — never a map, goyang `Entry.Dir`, or goyang's
  kind-separated typed child slices. `list_keys()` is **key-statement order** (I3). Type info is
  `TypeInfo` → `ResolvedType`, a sum type where each variant carries only the constraints valid for
  its base type (a range cannot exist on a string; patterns cannot exist on an int). `Identity`
  exposes the transitive derived closure.
  Go additionally exposes `Module.Children()` for the synthetic module-root
  ordered child sequence, including data nodes, RPCs, actions, notifications,
  and top-level `uses` expansions in effective declaration order.
  RPCs and actions expose implicit input/output nodes when those optional
  statements are absent, allowing augments to add their first parameters.
  Implicit input precedes output; explicitly declared children retain their
  source order. Implicit IO has no backing `Statement()`.
  Augments targeting a choice materialize an implicit case for each shorthand
  child, including local augments within `uses`. The case and its data child
  share a name and module; only the data child has a backing `Statement()`.
  Structural paths include both nodes, while `DataChildren(true)` skips the
  case and preserves the augmented data order.

  Module metadata:
  - `Module.Organization()`, `Module.Contact()`, `Module.Description()`, and
    `Module.Reference()` expose optional header text from the module statement.
    Absent values return `false`.
  - `Module.Revision() (string, bool)` returns the latest declared revision
    date when present. `Module.Revisions() []Revision` returns module revision
    statements in declaration order, preserving duplicate dates accepted by
    `ValidationVendorCompatible`. `Revision` exposes `Date()`, optional
    `Description()`, optional `Reference()`, and extension instances attached to
    that revision statement.

  Navigation and provenance:
  - `SchemaNodeRef.Path()` returns the slash-separated schema path beginning with
    the module name, for example `/module-name/container/leaf`, with no prefix
    colons — goyang-compatible in shape.
  - `SchemaNodeRef.QualifiedName()` returns the node local name plus the defining
    module name, prefix, and namespace. `SchemaNodeRef.QualifiedPath()` returns
    an absolute schema path whose segments are qualified with the defining
    module name, for example `/base-module:top/augment-module:leaf`; it is the
    non-ambiguous path form for augmented siblings that share a local name.
  - `Module.FindPath(path)` resolves module-name paths and schema-prefix paths.
    Imported prefix bindings take precedence; if a qualifier is otherwise
    unresolved on an augmented child, it may match that child's owning module
    prefix or module name. Missing or invalid schema paths fail with
    `CAMBIUM_E0001`; Go wraps a structured `SchemaPathError` cause that reports
    `Kind` (`invalid`, `not_found`, or `no_parent`), `Path`, failing `Segment`,
    and lookup origin `From`.
  - `SchemaNodeRef.Parent()` returns the immediate parent node, or `false` for the
    synthetic module root.
  - `SchemaNodeRef.Ancestors()` returns the ancestor chain in **root-to-leaf**
    order, excluding the synthetic module root and the node itself, never
    per-node FFI.
  - `SchemaChildren.Lookup(name)` finds the first child with the given name in
    declaration order.
  - `SchemaChildren.LookupAll(name)` returns all children with the given local
    name in declaration order. This is the preferred discovery path when augments
    can introduce same-local-name siblings from different modules.
  - `SchemaChildren.LookupQualified(module, name)` and
    `SchemaChildren.LookupQualifiedName(qname)` resolve a child by local name plus
    defining module identity. The `QualifiedName` matcher accepts any non-empty
    combination of module name, source prefix, and namespace. `QualifiedNames()`
    returns the defining-module identity for each child in order. Go keeps
    `LookupQName` as a deprecated spelling alias for `LookupQualifiedName`.
  - `SchemaNodeRef.DataChildren(flattenChoices bool)` returns the data children
    of a node, excluding RPC/action/notification operation nodes. When
    `flattenChoices` is `true`, choice and case nodes are skipped and their
    non-choice/case descendants are returned in schema declaration order,
    matching goyang's data-child compatibility shape without using `Entry.Dir`
    as the traversal source.
  - Bindings expose named traversal profiles for schema consumers: structural
    children preserving choice/case nodes, data children with choice/case
    flattening, serialization/data-shape order, schema declaration order, and
    list-entry order with keys first in key-statement order. These profiles are
    schema/YANG concepts, not target-generator concepts, and each materializes an
    ordered list from Cambium's IR.
  - No traversal profile filters state. `SchemaChildren.ConfigOnly()` keeps the
    children whose effective config is true (inherited `config false`
    included), preserving order, and `ProjectionOptions.ConfigOnly` applies the
    same filter to projections; `DefaultProjectionOptions()` does not set it.
    Under `ConfigOnly`, a config-false selection yields an empty projection
    without error, while an unresolvable selection path is still an error.
  - A binding may build a reduced schema for a declared set of absolute
    projection paths. Given unchanged, valid sources and the complete ordered
    candidates, projections for those paths from the given origin must match
    full compilation, including ancestor roles, keys and effective order.
    Other paths and ancestor child lists may be incomplete. This scope does
    not provide full model or data validation. Go's `BuildForSchemaPaths`
    consumes an empty builder on success, returns a frozen context and
    leaves path resolution to `ProjectSchemaPaths`.
  - Leafref paths resolve over the data tree: `..` moves to the nearest data
    ancestor and named steps look through choice and case nodes.
  - Bindings expose a versioned ordered schema projection for downstream schema
    consumers. The projection includes modules, schema nodes, local paths,
    module-qualified paths, namespace-expanded paths, ordered structural
    children, flattened data children, list keys in key-statement order, node
    kind, type metadata, defaults, config/read-only state, constraints, source
    location, defining and instantiating module, augmenting module when known,
    grouping/uses origin when known, and deviation provenance/effects. Unknown
    provenance is left absent rather than inferred from strings or map
    iteration.
  - Bindings expose a context load report for observability: explicitly
    requested modules, loaded transitive imports, included submodules, deviation
    modules, enabled/disabled features, skipped/excluded modules where the
    binding supports filtering, warnings/diagnostics, and source files
    participating in the context.
  - Leafref helpers resolve one hop, resolve a chain, return a trace, and fail
    with structured reasons. Identity helpers expose identity lookup, base
    identities, and transitive derived identity closure.
  - A leafref whose chain of targets returns to a node already on the chain
    fails schema/context construction with `CAMBIUM_E0001` and a
    `semantic_schema_error` diagnostic, as libyang does. Chains follow
    leafref union members. The walk visits implemented modules in load order
    and nodes in schema order, so the first cycle reported depends only on the
    load order. The message keeps the leafref cycle wording and lists the path
    chain (`leafref chain from /m/entry contains a cycle at /m/a: /m/a -> /m/b
    -> /m/a`), and the cause is a leafref resolution error with the cycle
    reason. `ValidationVendorCompatible` reports each cycle as a
    `LoadReport.Warnings` entry instead, and chain resolution keeps its
    query-time cycle guard.
  - Errors and warnings are inspectable as structured diagnostics carrying a
    stable rule code where available, diagnostic category, module/path when
    known, source location, and related locations when available. Structured
    diagnostic causes remain recoverable through the host language's equivalent
    of `errors.As`; message parsing is only a fallback classifier.
  - Bindings expose a generic schema diff API for comparing loaded contexts or
    modules. It reports added/removed nodes, node-kind changes, type changes,
    list-key changes, default changes, config/read-only changes, constraint
    changes, augment provenance changes, and deviation provenance/effect
    changes. Diff change records carry local, module-qualified, and
    namespace-expanded paths where applicable. Same-local augmented siblings are
    matched by qualified identity when local paths collide. The diff walks
    Cambium's ordered schema IR and may use maps only as lookup indexes, never
    as an ordering source.
  - Operation nodes are also available through `Children()` for navigation and
    through `Module.RPCs()`, `Module.Actions()`, and `Module.Notifications()`.
    `DataChildren` is the order-sensitive data-child view. If a backend exposes
    data children, actions, and notifications as separate compiled lists, the
    adapter must materialize Cambium's ordered IR rather than leaking backend
    grouping as public traversal order.
  - `SchemaNodeRef.IsChoiceDescendant()` reports whether the node lives under a
    choice node (directly, or transitively through a case).
  - `SchemaNodeRef.GroupingOrigin() (string, bool)` returns the grouping name if
    the node was instantiated from a `uses` of that grouping. Directly defined
    nodes return false. If a backend cannot expose the detail cleanly, the method
    returns false rather than faking a value.
  - Go `go/compat` provides a read-only `Entry` projection for migration from
    goyang-style code. It includes a cgo-free `Modules` facade with
    `NewModules`, `AddPath`, `Parse`, `Read`, `Process`, `GetModule`,
    `FindModule`, `FindModuleByNamespace`, and `LoadReport` helpers backed by
    Cambium's pure-Go builder.
    `Process` supports goyang-style in-memory `Parse` sets containing modules
    and submodules by internally staging those parsed sources for the builder's
    ordinary include/import search path; Cambium's public direct-submodule load
    rejection remains unchanged.
    `AddPath` accepts path-list strings, suppresses duplicate paths, and
    supports `dir/...` recursive lookup with direct-directory filename
    precedence before descending. `Modules.ParseOptions`, `Options`,
    `DeviateOptions`, and `DeviateOpt` exist for goyang call-shape
    compatibility. Package-level parser/AST helpers `Parse`, `Statement`,
    `Node`, `Typedefer`, `ErrorNode`, `Source`, `RootNode`,
    `FindModuleByPrefix`, `MatchingExtensions`,
    `MatchingEntryExtensions`, `FindGrouping`, `NodePath`, `FindNode`,
    `ChildNode`, `PrintNode`, `PathsWithModules`, and `CamelCase` are exposed
    for cgo-free goyang migration code; `Parse` uses Cambium's bounded parser wrapper rather
    than the raw upstream parser boundary. `RootNode` and
    `FindModuleByPrefix` return the compat `Module` facade while still
    accepting parser AST nodes, including imported prefixes already linked by
    an upstream-style AST `Modules.Process()` call. `ToEntry` accepts compat module nodes and
    source-backed parser AST module/statement nodes; `FromModule` accepts
    Cambium module handles. Compat-owned `Module`, `Value`, and `Identity`
    nodes retain goyang-compatible `yang` struct tags so reflection-based
    helpers such as `ChildNode`, `FindNode`, `NodePath`, and
    `MatchingExtensions` traverse loader-backed module facades as they do
    upstream AST nodes. `FindGrouping` resolves local, imported, and included
    grouping definitions through the compat module facade instead of depending
    on upstream-only `Import.Module` / `Include.Module` links. Loader-backed compat modules return the full ordered Cambium
    projection; AST-only conversion walks ordered `Statement.SubStatements()`
    and fails closed when no ordered source statement is available rather than
    reconstructing order from kind-separated typed AST slices. Non-conflicting parser AST node
    structs are exposed as aliases; names that collide with the compat
    projection use `ASTValue`, `ASTModule`, and `ASTIdentity`; `ASTModule`
    is for explicitly constructing raw parser nodes, not the helper return
    type. `Value` carries
    goyang-style `Parent`, `Source`, `Extensions`, and `Description` fields
    and implements the parser `Node` shape. Projected `Identity` values carry
    goyang-style `Parent`, `Source`, and `Extensions` fields and also implement
    the parser `Node` shape. `Modules.ClearEntryCache()` clears compat-owned
    cached `Entry` projections so repeated `ToEntry` calls match goyang's cache
    lifecycle without making the cache a traversal authority. `Entry.Dir` exists only as a lookup cache; ordered
    traversal uses `Entry.Children()`, backed by Cambium's ordered IR.
    `Entry.Node` is exposed as a goyang-style parser `Node`; Cambium-specific
    schema handles used by helpers such as `Namespace()`, `Path()`, and
    `GetWhenXPath()` remain internal so migrated code can compile against the
    expected field type without making parser nodes a traversal authority.
    `Modules.LoadReport()` returns the native Cambium load report through compat
    aliases after a successful `Process()` or `GetModule()` so migrated loader
    code can inspect requested modules and transitive imports without relying on
    unordered module maps.
    `Entry.Find(path)` supports goyang-style slash paths, `"."`, `".."`,
    absolute paths, and module/prefix-qualified path parts without iterating
    `Entry.Dir`. The projection carries common goyang-style read fields
    (`Description`, `Default`, `Units`, `Config`, `Mandatory`, `Key`, `Type`,
    `Exts`,
    `ListAttr`, `RPC`, `Augments`, `Augmented`, `AugmentedBy` (a migration alias
    of `Augmented`), `Deviations`, `Deviate`,
    and `Uses`) from Cambium's effective schema IR where that metadata is
    available. `MatchingEntryExtensions` resolves extension instances whose
    keywords use either a source prefix or Cambium's projected defining module
    name, including imported extension modules. `UsesStmt`, `DeviatedEntry`, and the `Deviation*` constants are
    present for goyang source-shape compatibility; these fields are metadata
    surfaces, not ordered traversal sources. The projection also exposes
    module-root `Identities`, `Entry.GetErrors()`, `Entry.Annotation`,
    `NewDefaultListAttr()`, compat `Module.Namespace`/`Module.Prefix`,
    `Module.Contact`, `Module.Description`, `Module.Organization`,
    `Module.Reference`, `Module.YangVersion`, `Module.Revision`,
    `Module.Import`, `Module.Include`, top-level parser-backed AST slices
    (`Module.Anydata`, `Module.Anyxml`, `Module.Augment`,
    `Module.Choice`, `Module.Container`, `Module.Deviation`,
    `Module.Extension`, `Module.Feature`, `Module.Leaf`,
    `Module.LeafList`, `Module.List`, `Module.Notification`,
    `Module.RPC`, and `Module.Uses`), `Module.Source`, `Module.Kind()`,
    `Module.ParentNode()`, `Module.NName()`, `Module.Statement()`,
    `Module.Exts()`, `Module.Groupings()`, `Module.Typedefs()`,
    parser-backed top-level `Module.Leaf` / `Module.LeafList` /
    `Module.Anydata` / `Module.Anyxml` / `Module.Leaf` /
    `Module.LeafList` / `Module.List` child metadata such as `Type`,
    `if-feature` and `must` children, defaults, keys,
    cardinality, unique constraints, `must` statements, nested list leaf
    types, and list-scoped action / notification children, plus
    parser-backed nested
    `Container`, `Choice` / `Case`, `Augment`, `Notification`, `Grouping`,
    `Typedef`, `Uses` / `Refine`, `Action`, and RPC `Input` / `Output`
    child slices,
    parser-backed `Module.Extension` / `Module.Feature` / `Module.Deviation`
    / `Module.Identity` definition metadata, `Deviation.Deviate` `type` /
    `must` / `unique` children, and submodule `BelongsTo.Prefix` metadata,
    `Module.Identity`, `Module.Identities()`, `Module.Current()`, `Module.FullName()`,
    `Module.GetPrefix()`, goyang-shaped `Module.Import` / `Module.Include`
    nodes with parser `Statement()` / `ParentNode()` / `Source()` metadata,
    goyang-shaped module scalar `Value` nodes (`Namespace`, `Prefix`,
    `YangVersion`, `Organization`, `Contact`, `Description`, and
    `Reference`) with parser `Statement()` / `ParentNode()` / `Source()`
    metadata, and goyang-shaped `Module.Revision` nodes whose
    `Description` / `Reference` value children point back to the revision,
    exact `revision-date` import/include lookup through `Modules.FindModule()`
    when the revisioned source is available, goyang-style bare-module fallback
    when the requested revision is absent, parsed-record namespace lookup
    through `Modules.FindModuleByNamespace()` before full processing,
    `Entry.Namespace()`, `Entry.Modules()`, `Entry.Augment()`,
    `Entry.ApplyDeviate()`, `Entry.FixChoice()`, and
    `Entry.InstantiatingModule()` as goyang-style migration conveniences.
    These mutating migration conveniences preserve Cambium's ordered child
    slice when they add, remove, or wrap entries; they must not rely on
    `Entry.Dir` map iteration for result order.
    `Entry.GetWhenXPath()` exposes the first effective `when` expression as a
    goyang-style convenience over Cambium's `Whens()` metadata.
    `compat.FromContext(ctx)` projects every loaded requested module and import
    once from the live frozen native context, in requested-then-import load
    order. It shares a native-node-identity index across the returned trees and
    rejects sibling local-name collisions, including after choice/case
    flattening, with an error and no roots. `Entry.NativeSchemaNode()` and
    `Entry.NativeModule()` expose the original native handles and a presence
    boolean: nil and AST-only entries have neither, module roots have only a
    module, and native implicit cases keep their node handle. The context must
    remain alive while its read-only projections are used. Nil, mutable, and
    closed contexts return an error without rebuilding or projecting sources.
    `compat.FromContextWithOptions(ctx, ContextProjectionOptions)` adds optional
    `ExcludedModules []string`. The zero value has the same behavior as
    `FromContext`. Exclusions match exact module names (not prefixes, namespaces,
    or source filenames); duplicates and names absent from the context have no
    effect. Excluded module roots and nodes whose effective native
    `Module().Name()` is excluded are omitted before child lookup caches,
    collision checking, and the shared index are built. Omitting a node omits
    its entire subtree, including descendants owned by included modules.
    Source-module ownership does not decide exclusion: an excluded module's
    grouping instantiated in an included module remains. Retained entries keep
    their effective order, metadata, and native handles. Native contexts remain
    complete and unchanged for type/identity/grouping resolution and validation;
    projection exclusions neither reload sources nor relax native schema errors.
    Collisions between included nodes still return an error and no roots.
    `Entry.ResolveLeafref()` resolves one native hop to an existing entry in
    that shared projection, preserving cross-module and augment context and
    native resolution errors. A native target outside the selected projection
    returns an error identifying its qualified path, including targets beneath
    an excluded ancestor. Native leafref types retain their complete target and
    real-type metadata. Repeated calls follow chains. Entries built with
    `FromModule` or AST helpers lack that index and return an explicit error
    requiring `FromContext`; `FromModule` retains unchecked name projection.
    Native projections populate effective `Extra` presence/unique/when values
    as `*Value`, and must constraints as `*Must` with expression, description,
    reference, error-message, and error-app-tag metadata. Identityref base
    `Identity.Values` includes the transitive derived closure in lexical local
    name order. Schema child order and extension metadata remain unchanged.
    `Entry.Print(w)`
    renders children through `Entry.Children()` in effective declaration order,
    never by sorting or ranging over `Entry.Dir`. `TriState.String()` and
    `EntryKind.String()` keep goyang-compatible spellings for existing logging
    and diagnostics. `BaseTypedefs` exposes the vendored parser's goyang-shaped
    manufactured typedefs for built-in YANG types. `YangType` exposes
    goyang-compatible `TypeKind` constants and common read fields such as
    `Base`, `Root`, `Default`, `HasDefault`, `Units`, `FractionDigits`,
    `Length`, `Range`, `Pattern`, `Path`, `OptionalInstance` (the inverse of
    effective `require-instance` for leafrefs and instance-identifiers), enum/bit
    name-value maps, identityref `IdentityBase` plus full `IdentityBases`, and
    union member `Type`. `YangType.Default`/`HasDefault` are populated from
    type-level typedef defaults, matching goyang; explicit schema node defaults
    remain on `Entry.Default`/`Entry.DefaultValues()`. Native `DefaultValues()`
    respects effective absence, including inapplicable key/type defaults;
    AST-only entries retain their type-default fallback. `TypeInfo.TypedefChain()`
    exposes typedef-derived names from the outer referenced typedef to the
    innermost typedef before the final built-in base, and compat
    `YangType.Base` projects that intermediate chain in goyang-compatible
    parser type shape. `YangType.Name` preserves the outer referenced typedef,
    including union and leafref aliases and nested union members; `Kind`
    retains the resolved built-in type. `YangType.Root` reflects the final built-in base known
    through `TypeInfo`. `YangType.Equal` provides goyang-style name-insensitive type
    comparison over projected metadata and ignores `Base`/`Root`, matching
    goyang's current comparison behavior. `Number`/`YangRange` expose goyang-style constructors,
    parsers, validation/containment helpers, numeric constants, and built-in
    integer ranges (`FromInt`, `FromUint`, `FromFloat`, `ParseInt`,
    `ParseDecimal`, `ParseRangesInt`, `ParseRangesDecimal`, `Frac`,
    `Int8Range` through `Uint64Range`) for migration code. The cgo-free
    `go/compat` test suite includes an executable API parity guard against the
    vendored goyang v1.6.3 package for exported top-level names, exported
    struct field names/types/tags, non-struct type declarations, const/var
    declaration shape, public function signatures, and public method sets, plus
    behavioral differentials for compat AST helpers, module
    loader lookup behavior, and common `Entry` metadata / `YangType`
    projection semantics. The behavioral differential keeps
    Cambium-only improvements such as declaration-order `Children()` traversal
    and richer units metadata outside the exact-match comparison.
    Native decimal64 projections include the intrinsic scaled int64 range when
    unrestricted, at the declared fraction digits, without floating-point
    conversion. Native `Range` and `Length` projections coalesce adjacent spans
    at their representable quantum, including inherited and union-member
    restrictions, while preserving true gaps.
  - `SchemaNodeRef.IfFeatures() []string` returns direct source `if-feature`
    expression strings plus applied `uses`, `augment`, and `refine`
    `if-feature` expression strings in declaration/effective order for the node
    that survived feature filtering. Absent expressions return an empty or nil
    slice. Generated implicit cases for choice shorthand children inherit the
    shorthand child `if-feature` expressions that controlled case materialization.
  - Active `uses`/`refine` paths that cannot be resolved fail schema/context
    construction with `CAMBIUM_E0001`; unmatched refinements are not silently
    ignored unless `RefinementPolicy.IgnoreAll` is selected. A `refine` whose path stops at a grouping node the enabled
    feature set excluded has nothing to refine and is accepted.

  Defaults and leafref metadata:
  - `SchemaNodeRef.DefaultValues()` returns all effective default values in declaration
    order; leaf-list nodes may carry more than one. `SchemaNodeRef.DefaultValue()`
    remains a convenience that returns the first value, if any.
    `SchemaNodeRef.TypeDefaultValue()` returns the inherited typedef default
    value, if the node's type chain defines one, without treating an explicit
    leaf or leaf-list default as a type default.
  - `SchemaNodeRef.DefaultEntries()` carries each effective default with its
    source module and `Origin()`: `node` (the node's own `default`), `typedef`
    (inherited from the type chain), `refine`, or `deviation`. An explicit empty
    string, `false`, or `0` default is present; absence is reported as no entry.
  - Illegal defaults fail schema/context construction with `CAMBIUM_E0001`:
    defaults are valid only on leaf, leaf-list, and choice nodes; leaves may not
    have multiple defaults, leaf-list default values may not be duplicated
    (integer defaults compare by value, whatever their notation),
    explicit leaf-list defaults require `yang-version 1.1`, leaf-lists with
    `min-elements` greater than zero and mandatory non-key leaves may not have
    explicit defaults. Inherited typedef defaults are inapplicable to those
    nodes; YANG 1.0 leaf-lists never inherit type defaults. List key leaves
    ignore defaults and mandatory statements (RFC 7950 §7.8.2). Default
    declarations still undergo value/type validation before inapplicable
    defaults are removed from the effective schema. Choice defaults must name an existing case, mandatory choices may
    not have defaults, the default case of the effective schema (after
    `refine`, augments, and deviations) may not directly contain a mandatory
    node as RFC 7950 §3 defines it, whatever its config, and typedef definitions may not carry multiple default
    statements whether or not the typedef is referenced. Typedef default values
    must satisfy the typedef's effective type even when the typedef is unused.
    `refine` defaults are singleton statements and preserve the exact argument,
    including the empty string. Boolean defaults must be `true` or `false`;
    integer defaults must parse within the effective base type and range
    restriction, in decimal, hexadecimal (`0x`/`0X`), or octal (leading `0`)
    notation (RFC 7950/6020 §9.2.1), and are reported as written, like
    libyang's lexical default; `CanonicalIntegerDefault` gives the canonical
    decimal value that codegen and `datatree` instantiate (instance data stays
    decimal-only); decimal64 defaults must satisfy the effective
    `fraction-digits` and range restriction; enumeration defaults must name an
    effective enum value not marked with `if-feature`; bits defaults must name
    effective bit values not marked with `if-feature`, without duplicate
    tokens. Feature filtering may leave a derived enumeration or bits type with
    no effective members; this never restores values excluded by its restriction.
    Disabled declarations still undergo subset and assigned value/position
    validation. An empty bits value remains valid with no effective members.
    String defaults must satisfy effective length and pattern
    restrictions; binary defaults must be base64 and satisfy effective decoded
    length restrictions; identityref defaults must resolve to an identity
    strictly derived from every identity in the effective base set, and, on a node
    instantiated in an implemented module (not in an import-only module or an
    unused grouping body), from an implemented module; `empty` types
    cannot have defaults;
    union defaults try effective member types in declaration order until a member
    accepts the value; an operational pattern-evaluation failure stops selection
    and is returned rather than selecting a later member;
    leafref defaults are validated against the resolved target real type when
    resolvable.
    Generated validators and pure-Go data-tree validators likewise require an
    identityref value to be strictly derived from every required base identity.
  - `ResolvedLeafRef.Path()` returns the raw leafref path string, for example
    `/module-name/container/leaf`.
  - `ResolvedLeafRef.ResolvePathPrefix(prefix)` resolves an explicit prefix in the
    module or submodule where the path was written. It returns a module handle
    and a success flag. Unprefixed names use the referring node's effective module.
  - `ResolvedLeafRef.Target()` returns the resolved target schema node, if the
    selected resolver can resolve the leafref path. Pure schema resolvers should
    handle absolute paths, relative parent segments, schema predicates including
    `current()`, and simple leading `deref()` paths when the target can be
    determined without instance data. The target is returned as a borrowed
    `SchemaNodeRef` handle; it is `false` if the path failed to compile or the
    target is otherwise unavailable.
  - A leafref whose referring node represents configuration data and whose
    effective `require-instance` is true must not target a `config false`
    schema node; schema/context construction fails with `CAMBIUM_E0001`.
    RPC/action input/output and notification payload nodes are not treated as
    configuration data for this restriction.
  - `ResolvedInstanceIdentifier` exposes `require-instance`, defaulting to true.
    Generated typed serializers must preserve the XML lexical form, JSON_IETF
    lexical form, and XML namespace bindings needed by instance-identifier
    values; a single raw string is not enough for byte parity.

  Extension instances:
  - `Extension` is a libyang-free handle with `Name()`, `Argument()` (the optional
    argument string), `ModuleName()` of the defining module, and direct
    `IfFeatures()`.
  - Duplicate extension definitions in one module fail schema/context
    construction with `CAMBIUM_E0001`.
  - Extension definition `description`, `reference`, `argument`, and
    `argument` `yin-element` metadata are singleton statements; `argument` is
    valid only under `extension`, `yin-element` is valid only under `argument`,
    and `yin-element` must be `true` or `false`.
  - `Module.ExtensionDefinitions() []ExtensionDefinition` returns declared
    extension definitions in declaration order. `ExtensionDefinition` exposes
    `Name()`, `Module()`, optional `Argument()`, optional
    `YinElement() (bool, bool)`, optional `Description()` / `Reference()`, and
    `Status()`.
  - Prefixed extension statements anywhere in loaded module/submodule source
    must resolve to a declared extension in the local or imported module;
    unknown extension instances fail schema/context construction with
    `CAMBIUM_E0001`. Extension instances must provide an argument exactly when
    the resolved extension definition declares an `argument` statement.
  - `Module.Extensions()` returns top-level extension instances in source
    declaration order, including extension instances from included submodules
    in effective include order.
  - `SchemaNodeRef.Extensions()` returns extension instances in declaration order.
  - `SchemaNodeRef.Extension(name)` returns the first extension with the given
    name in declaration order, if present.

  Constraint introspection:
  - `SchemaNodeRef.Presence()` returns the effective presence argument and a
    presence boolean, including uses refinements. An empty argument remains
    distinguishable from an absent presence statement.
  - `MustConstraint` exposes `Expression() string`, plus optional
    `ErrorMessage()`, `ErrorAppTag()`, `Description()`, and `Reference()`.
  - `WhenConstraint` exposes `Expression() string`, plus optional
    `Description()` and `Reference()`.
  - `MustConstraint.PrefixScope()` and `WhenConstraint.PrefixScope()` return the
    prefixes that the expression can use: those of the module or submodule in
    which it is written, also for a grouping of another module, a refine, an
    augment, or a deviation. `PrefixScope.Module()` returns the module,
    `ResolvePrefix(prefix)` the module bound to a prefix, and `PrefixOf(module)`
    the prefix bound to a module. The last two have a success flag. An empty
    prefix and the name of the module itself resolve to the module. Two scopes
    are equal if they are of one module or submodule.
  - `SchemaNodeRef.Musts()` returns the compiled must restrictions in declaration
    order. `must` metadata children (`error-message`, `error-app-tag`,
    `description`, `reference`) cannot be duplicated on one `must`, including
    `must` statements introduced by deviations. `must` is valid only on
    container, leaf, leaf-list, list, anydata, and anyxml nodes, including when
    introduced by `refine` or `deviation`. Direct known non-extension children
    of `must` are limited to those metadata statements.
  - `SchemaNodeRef.Whens()` returns the compiled when restriction; schema nodes
    cannot carry more than one `when` statement, and `when` metadata children
    (`description`, `reference`) cannot be duplicated. `when` is valid only on
    data, choice, and case nodes. Direct known non-extension children of `when`
    are limited to `description` and `reference`.
  - `UniqueConstraint` is one `unique` specification on a list node; `Leafs()`
    returns the participating leaf nodes in unique-statement order, and
    `Expression()` retains the effective statement's lexical argument,
    including constraints added, replaced, or removed by deviations.
  - `SchemaNodeRef.UniqueConstraints()` returns a list's unique specifications in
    declaration order; non-list nodes return nil.
  - `key` and `unique` statements are valid only on list nodes; empty or
    misplaced `key`/`unique` statements fail schema/context construction with
    `CAMBIUM_E0001`, including `unique` statements introduced by deviations.
    Configuration-data lists with final effective `config true` must define a
    non-empty `key`; keyless lists are allowed for state data and for
    RPC/action input/output or notification payload data. Final effective
    `config` is evaluated after `uses`, `refine`, `augment`, and deviation
    processing. Key leaves cannot carry direct or `refine`-applied `if-feature`
    statements and cannot carry effective `when` statements; inherited gating
    from a containing `uses` or augment remains visible through `IfFeatures()`
    but does not by itself invalidate the key.
    Key leaves' final effective `config` must match the list. A `unique`
    constraint cannot mix leaves that represent configuration data with leaves
    that do not; RPC/action input/output and notification payload leaves never
    represent configuration data even when their raw `Config()` is `ConfigRw`.
    Key leaves with type `empty` require `yang-version 1.1`, and unique leaves
    cannot have type `empty`.
  - Malformed `min-elements` values, malformed or zero numeric `max-elements`
    values, and `min-elements` greater than a finite `max-elements` fail
    schema/context construction with `CAMBIUM_E0001`, including when introduced
    by `refine` or `deviation`. `min-elements 0` is valid.
    Deviation operations for `min-elements` and `max-elements` also fail closed:
    `add` requires the target statement to be absent, `replace` requires it to
    exist, and `delete` requires a matching target value. Explicit
    `max-elements unbounded` counts as an existing statement for those
    operation rules while `MaxElements()` still reports no finite bound.
  - Malformed `range`/`length` restrictions, repeated restriction statements,
    out-of-domain bounds, reversed lower/upper bound segments, and unordered or
    overlapping segments fail schema/context construction with `CAMBIUM_E0001`.
    Known type restriction substatements such as `range`, `length`, and
    `fraction-digits` are valid only on compatible effective base types.
    Type-body substatements (`bit`, `enum`, `fraction-digits`, `length`,
    `path`, `pattern`, `range`, and `require-instance`) are valid only under a
    `type` statement; `base` is valid only under `identity` or `type`. Direct
    known non-extension children of `type` are limited to those statements plus
    nested union member `type` statements. Union member types `empty` and
    `leafref` require `yang-version 1.1`.
	    Typedef-derived `range` and `length` restrictions must stay within the
	    typedef base restriction. In a derived restriction, `min` and `max`
	    stand for the bounds of the type being restricted (RFC 7950 sections
	    9.2.4 and 9.4.4). decimal64 bounds must lie within the decimal64 value
	    space for the type's `fraction-digits`.
	    A derived span may cross adjacent parent spans when every representable
	    value is covered (integer/length step 1, decimal64 step determined by
	    `fraction-digits`). True gaps remain invalid. Native lexical bounds retain
	    their declared segmentation and metadata.
	    `range`/`length` metadata children (`error-message`, `error-app-tag`,
	    `description`, `reference`) are singleton statements. Direct known
	    non-extension children of `range` and `length` are limited to those
	    metadata statements. `RangeBound` exposes `Min()`, `Max()`, optional
	    `ErrorMessage()`, `ErrorAppTag()`, `Description()`, and `Reference()`.
	    `Min()`/`Max()` are lexical: integer bounds are decimal numbers, and
	    length and decimal64 bounds keep a `min`/`max` keyword that stands for
	    the built-in limit. `MinNumber()`/`MaxNumber()` return the bounds as a
	    `Number` with keywords resolved (decimal64 limits are the int64 limits
	    scaled by `fraction-digits`); `MinLength()`/`MaxLength()` return length
	    bounds as `uint64` (built-in limits 0 and 18446744073709551615) and report
	    false for range bounds.
	    String pattern `modifier`, when present, must be a singleton
	    `invert-match` and requires `yang-version 1.1`; pattern expressions
	    are YANG/XML Schema regular expressions. Cambium validates and preserves
	    the raw XSD/YANG pattern text in schema IR/codegen; Go/native regexp
	    compilation is not part of schema-load validity because XSD regex syntax
	    and native regex engines differ. Pattern
	    metadata children (`error-message`, `error-app-tag`, `description`,
	    `reference`) are singleton statements. Direct known non-extension
	    children of `pattern` are limited to those metadata statements plus
	    `modifier`.
	    `Pattern` exposes `Regex()`, optional `ErrorMessage()`,
	    `ErrorAppTag()`, `Description()`, and `Reference()`, plus
	    `IsInverted()`. The Go API also exposes `GoRegexp() (string, error)`:
	    it translates a supported XSD pattern to a full-string Go regular
	    expression and verifies that it compiles. Unsupported native syntax
	    returns an empty expression and an error, without changing schema-load
	    validity or raw `Regex()` text. The returned expression does not apply
	    `invert-match`; consumers apply `IsInverted()` separately.
    Cambium retains its existing named ASCII character-class compatibility
    extension (for example `[[:alnum:]_]*`), using Go's documented named classes
    and complements. This is an extension to XSD syntax, not Unicode category
    matching. A standalone raw dash is allowed at the beginning/end of a positive
    group or immediately after a completed range, as in `[a-b-c]`. The post-range
    case preserves existing compatibility beyond the literal XSD1.0 rule; it
    does not adopt all XSD1.1 or Go/PCRE syntax. Raw dashes remain invalid range
    endpoints; escaped dashes may be endpoints. XSD subtraction after a nonempty
    base retains its precedence, including in `[a-z--[aeiou]]`.

    The Go API additionally exposes `Pattern.Program() (*yangpattern.Program,
    error)` for the bounded XSD compiler/runtime in `go/yangpattern`. Compilation
    structurally normalizes arbitrary-magnitude decimal counts, including leading
    zeros, while preserving the raw source and separate inversion. `GoRegexp`
    uses that same normalized representation; native-inexpressible counts may
    still return an error without making a pattern invalid.

    `Compile`/`CompileWithLimits`, `Restore`/`RestoreWithLimits`, and
    `MatchString`/`MatchStringWithLimits` have distinct phase policies. Zero policy
    fields select documented defaults. Matching returns an exact full-string
    boolean or a typed operational error; exhaustion is never a nonmatch or an
    inverted success. `ResourceError` identifies phase, stage, limit, allowance
    and observed work. `ConfigurationError` identifies invalid source/metadata.
    Programs are immutable and concurrency-safe; export and restore deep-copy
    metadata. Saturating numeric bounds are precomputed once in charged
    constructor work; no matching engine rescans arbitrary-length decimal bounds.
    The versioned portable DAG validates all indexes, cycles, arities,
    scalar ranges and canonical bounds, including unreachable nodes. Policies and
    native handles are not serialized. The compiler exposes an explicit,
    byte-copyable Apache-2.0 runtime inventory requiring only Go 1.26 stdlib.
    Schema string-default validation uses `Pattern.Program` and its bounded
    matcher, including inherited typedef restrictions/defaults, leaf-list defaults,
    nested ordered unions and resolved leafref real types. Native translation
    refusal cannot by itself reject a valid default. Pattern compilation validates
    all stored string/union pattern metadata during type construction, including
    later union members; in `ValidationVendorCompatible` a pattern that does not
    compile is kept in `ResolvedString.Unenforced` instead, and no consumer
    evaluates it. Value matching still short-circuits in declaration order
    and is not performed when there is no default. Ordinary proven default
    mismatches keep their constraint diagnostics. Matcher operational errors carry
    pattern and schema/default context, retain `CAMBIUM_E0001` at the context
    boundary, and preserve the underlying `ResourceError` or `ConfigurationError`
    through Go `errors.As`. A compile-resource refusal is not a syntax verdict.
    The experimental pure-Go data tree uses this same bounded matcher for string
    restrictions and supported XPath `re-match`, with exact full-string XSD
    semantics. Matcher failures propagate through ordered union selection,
    canonicalization, ordering, XML conversion, validation and defaults to the
    initiating public operation, preserving their typed cause through `errors.As`.
    Inversion applies only to successful booleans. Ordinary mismatch remains a
    validation violation; unsupported XPath retains its existing skip/inactive
    policy, and `and`/`or` retain short-circuit evaluation.

    `Tree.ApplyDefaults() error` is transactional: failure leaves all original
    nodes, nested values and ordering unchanged. Successful application preserves
    schema order, keys-first order, user order, canonical system order and
    idempotence. Guards see the other defaults, and the result satisfies the guard of
    every default in it. Defaults whose guards cannot be decided, because each of them
    needs the result of another one in a circle, are omitted, and so are those whose
    guards need to know about them. The result depends only on the data that was given,
    not on schema order or on earlier calls.
    Callers must handle the returned error. Ordinary Go call statements remain
    legal, but method values typed `func()` and interfaces declaring
    `ApplyDefaults()` must migrate to the error-returning signature; this is a real
    compatibility change in the experimental API. `Validate` retains ordinary
    `*ValidationError` results and may join prior violations to an operational
    error. Parse/ParseModules and Serialize retain their existing public signatures.
    Generated Go uses the same bounded matcher, rendering all five inventoried
    runtime files as unchanged declarations in its self-contained file, with
    merged standard-library imports and no Cambium runtime dependency. Portable
    metadata is restored before pattern value trials; ordered unions validate
    metadata from all members before selecting a value arm. Legitimate earlier
    value success still short-circuits later matching. Generated `Validate` and
    `FromJSONIETF` (including operation documents) preserve the generated runtime's
    `ResourceError`/`ConfigurationError` through `errors.As`, with field/path
    context; ordinary pattern violations retain their existing diagnostics and
    `Validate`'s `ValidationError`. Generation-time default member selection uses
    the shared fallible matcher, including leafrefs/nested unions, and computes
    fallible default sort keys before sorting. `GenerateGo` preserves operational
    causes at its error boundary. Serializer string-returning signatures do not
    change. These finite budgets do not guarantee every valid pattern/value pair
    can be evaluated, and do not extend the existing XPath capability subset.

    Before schema names are allocated, Go codegen reserves every package-level
    declaration in the portable pattern runtime, whether or not a schema uses
    patterns or emits that runtime. This keeps generated schema names stable when
    pattern helpers later become necessary, while preserving the runtime
    declarations unchanged in the single self-contained generated file. It is a
    bounded generated-source compatibility exception: an existing no-pattern
    schema may gain suffixed public names after regeneration (for example, module
    `program` changes root type `Program` to `Program2`), and callers of affected
    generated or planned identifiers must migrate. The public `PlanVersion`
    remains `cambium.codegen.plan.v1` because the planning record format is
    unchanged; it does not guarantee identical name values across generator
    versions. See the [codegen generated-name migration guide](../docs/guides/codegen.md#generated-names).

    Public resolved type slice metadata is defensive: mutating returned
    `Range`, `Length`, `Patterns`, `Values()`, `Bases()`, or `Members()` slices
    must not mutate the schema IR observed by later handle reads.
    Constraint error metadata (`error-message`, `error-app-tag`) is valid
    only under `must`, `range`, `length`, and `pattern`; `modifier` is valid
    only under `pattern`.
  - Malformed enum/bool schema metadata values fail schema/context construction
    with `CAMBIUM_E0001`: `status` must be `current`, `deprecated`, or
    `obsolete`; `config` and `mandatory` must be `true` or `false`; `ordered-by`
    must be `system` or `user`. Singleton schema metadata statements (`status`,
    `config`, `mandatory`, `ordered-by`, `presence`, `description`, `reference`,
    `units`, list `key`, and node `when`) cannot be duplicated on one schema
    node or within a `refine` that applies the same property. `units` is valid
    only on leaf and leaf-list nodes, including when introduced by deviations.
    `mandatory` is valid only on leaf, choice, anydata, and anyxml nodes,
    including when introduced by `refine` or `deviation`. `config` is valid
    only on data nodes, including when introduced by `refine` or `deviation`,
    and descendants of a `config false` node cannot set `config true`.
    Effective `config` inheritance is recomputed after `refine` or deviation
    changes so descendants without their own `config` statement inherit the
    final parent value, not the pre-refine/pre-deviation build value.
    `presence` is valid only on container nodes, including when introduced by
    `refine`. `status` is valid only on data, choice, case, rpc, action, and
    notification nodes. `SchemaNodeRef.Status()` reports the node's own
    `status` statement, or `current` without one; RFC 7950 defines no status
    inheritance, so an ancestor's status is not reported. Operation `input` and `output` nodes are valid only
    under rpc or action nodes, and `action` nodes are valid only under
    container or list nodes. `notification` nodes are valid only at module top
    level or under container or list nodes. `action` and `notification` nodes
    cannot have a keyless list ancestor or an `rpc`, `action`, or
    `notification` ancestor. `rpc` nodes are valid only at module top level.
    RPC/action nodes may contain at most one `input` and at most one
    `output` body. Direct known non-extension children of `rpc` and `action`
    are limited to `input`, `output`, nested `typedef`/`grouping`,
    `if-feature`, `status`, `description`, and `reference`. Direct known
    non-extension children of operation `input` and `output` are limited to data
    nodes (`container`, `leaf`, `leaf-list`, `list`, `choice`, `anydata`,
    `anyxml`), `must` in YANG 1.1 sources, `uses`, and nested
    `typedef`/`grouping`. Direct known non-extension children of `notification`
    are limited to data nodes, `must` in YANG 1.1 sources, `uses`, nested
    `typedef`/`grouping`, `if-feature`, `status`, `description`, and
    `reference`. `case` nodes are valid only under choice nodes.
    Direct known non-extension children of `choice` are limited to shorthand
    data nodes (`container`, `leaf`, `leaf-list`, `list`, `anydata`, `anyxml`),
    direct nested `choice` shorthand in YANG 1.1 sources, `case`, supported
    choice metadata (`config`, `default`, `description`, `if-feature`,
    `mandatory`, `reference`, `status`, `when`), and `uses` only so the
    dedicated direct-`uses` rejection path can report the placement error.
    Direct known non-extension children of `case` are limited to data
    nodes (`container`, `leaf`, `leaf-list`, `list`, `choice`, `anydata`,
    `anyxml`), `uses`, `when`, and supported case metadata (`description`,
    `if-feature`, `reference`, `status`).
    `description` and `reference` on schema/operation nodes follow the same
    placement rule.
  - Data definition nodes (`container`, `leaf`, `leaf-list`, `list`, `choice`,
    `anydata`, and `anyxml`) are valid only at module top level or under
    `container`, `list`, `choice`, `case`, `input`, `output`, or
    `notification` nodes. Direct data children under scalar nodes or directly
    under `rpc`/`action` operation bodies fail schema/context construction with
    `CAMBIUM_E0001`.
  - `uses` statements are valid at module top level or under `container`,
    `list`, `case`, `input`, `output`, or `notification` nodes. Direct `uses`
    under scalar nodes, raw `rpc`/`action` bodies, or directly under `choice`
    nodes fail schema/context construction with `CAMBIUM_E0001`. Direct known
    non-extension children of `uses` are limited to `augment`, `description`,
    `if-feature`, `reference`, `refine`, `status`, and singleton `when`.
    Recursive grouping expansion through `uses` cycles fails schema/context
    construction with `CAMBIUM_E0001` instead of recursing unboundedly. Direct
    `augment` substatements under `uses` apply only to that use instance and
    append augmented children after the target's expanded grouping children.
    `uses` substatement `refine` and `augment` target arguments must be valid
    descendant schema-nodeids; prefixed target steps must resolve instead of
    matching by local name only.
    A direct `when` substatement under `uses` is retained as an effective
    condition on the expanded grouping instance's schema nodes.
    Direct known non-extension children of `augment` are limited to data
    definition nodes, `case`, `uses`, `action`, `notification`, `when`,
    `if-feature`, `status`, `description`, and `reference`. A direct `when`
    substatement under `augment` is retained as an effective condition on the
    augmented schema nodes. Module-level `augment` arguments must be valid
    absolute schema-nodeids; relative-looking or otherwise malformed paths fail
    schema/context construction. In YANG 1.0, cross-module augments cannot add
    mandatory nodes that represent configuration data; in YANG 1.1,
    cross-module augments that add such nodes must have a direct `when`.
    Mandatory RPC/action input/output and notification payload nodes are not
    subject to this config-data augment rule.
    `refine` and `augment` are valid only directly under `uses`; missing target
    arguments or nesting anywhere else below schema/grouping statements fails
    schema/context construction. Direct known non-extension children of
    `refine` are limited to `config`, `default`, `description`, `if-feature`,
    `mandatory`, `max-elements`, `min-elements`, `must`, `presence`, and
    `reference`. `description` and `reference` under `refine` replace the
    effective schema node text metadata exposed by `SchemaNodeRef`.
  - Known YANG statements outside the module/submodule top-level allowlist fail
    schema/context construction with `CAMBIUM_E0001` instead of being ignored.
    `module` and `submodule` statements are valid only as the parsed source root;
    nested appearances fail schema/context construction.
    Known non-extension children under scalar statements with no standard
    substatements fail schema/context construction.
    Unknown unprefixed statement keywords fail at any depth instead of being
    ignored. Extension-prefixed statements are not rejected by this generic
    allowlist.
  - `leafref` and `instance-identifier` `require-instance` values must be absent,
    `true`, or `false`; malformed values fail schema/context construction with
    `CAMBIUM_E0001`. Explicit `require-instance` statements on `leafref` types
    require `yang-version 1.1`; instance-identifier `require-instance` remains
    valid in YANG 1.0. Typedef-derived leafref and instance-identifier
    restrictions preserve explicit `require-instance` overrides. Config leafrefs
    with effective `require-instance true` cannot target state data.
    In an implemented module, each leafref path predicate must have the form
    `key = current()/../path` (RFC 7950 §9.9.2): it must sit on a list step,
    name a key of that list once, and its right-hand side must resolve to a
    leaf. Steps through `deref()` or that do not resolve are not checked.
  - Leaf and leaf-list nodes must have exactly one `type` statement, and every
    typedef definition must have exactly one `type` statement whether or not the
    typedef is referenced. Typedef type resolution, including unknown types,
    cycles, and type-body restrictions, is validated even for unused typedefs.
    `Module.TypedefDefinitions() []TypedefDefinition` returns module-level
    typedef definitions, including include-expanded top-level submodule
    typedefs, in effective declaration order. `TypedefDefinition` exposes
    `Name()`, `Module()`, `Type() (TypeInfo, bool)`, optional `Units()`,
    optional `Default()`, optional `Description()` / `Reference()`, and
    `Status()`.
    Built-in YANG type names are valid only in unprefixed form; prefixed type
    names must resolve as typedef QNames or fail schema/context construction.
    Missing or duplicate type statements fail schema/context construction with
    `CAMBIUM_E0001`; `type` statements on other schema node kinds are rejected,
    including those introduced by deviations. Under known non-extension parents
    outside schema nodes, direct `type` statements are valid only under
    `typedef`, `type` (union member), or `deviate`; other nested appearances
    fail schema/context construction.
  - Grouping bodies are type-validated independently of `uses` expansion:
    missing/duplicate/unknown types and invalid type restrictions inside an
    unused grouping fail schema/context construction with `CAMBIUM_E0001`.
    Choice and case nodes do not open an identifier namespace (RFC 7950
    §6.2.1): a node in any case may not reuse the name of another node under
    the same enclosing data node, in any case or outside the choice.
    Duplicate sibling names, default
    placement/cardinality rules, and list
    `unique` leaf type rules are also validated inside unused grouping bodies,
    without adding grouping contents to public module traversal.
    `Module.GroupingDefinitions() []GroupingDefinition` returns module-level
    grouping definitions, including include-expanded top-level submodule
    groupings, in effective declaration order. `GroupingDefinition` exposes
    `Name()`, `Module()`, direct schema child `ChildNames()`, optional
    `Description()` / `Reference()`, and `Status()`.
  - Enumeration `value` and bits `position` substatements, when present, must be
    singletons on their `enum` or `bit`; `value` is valid only under `enum`,
    `position` is valid only under `bit`, and duplicates fail schema/context
    construction with `CAMBIUM_E0001`. An omitted value/position is zero for
    the first declaration, otherwise one greater than the highest preceding
    assignment, including feature-disabled declarations. Once that maximum
    reaches the type's limit, subsequent values/positions must be explicit;
    a lower explicit assignment does not reset the automatic counter.
    Enum and bit `description`, `reference`,
    and `status` metadata are singleton statements; `status` must be `current`,
    `deprecated`, or `obsolete`. Direct known non-extension children of `enum`
    and `bit` are limited to their value/position statement, `if-feature`, and
    supported metadata. Enum names must not be empty or have leading or
    trailing whitespace (any Unicode `White_Space` character). Typedef-derived
    enum and bits restrictions require `yang-version 1.1` and narrow the
    ordered value set to the declared subset while preserving base
    values/positions. `EnumValue` exposes `Name()`, `Value()`, optional
    `Description()` and `Reference()`, `IfFeatures()`, and `Status()` for both
    enumeration values and bits positions.
  - Identity definitions and identityref type bodies cannot repeat the same
    `base` statement; duplicate or unknown identity bases fail schema/context
    construction with `CAMBIUM_E0001`. YANG 1.0 sources may declare only one
    `base`; multiple identity or identityref bases require `yang-version 1.1`.
    Typedef-derived identityref restrictions narrow the ordered base set to the
    declared derived base identities.

  Module imports and prefix resolution:
  - `Feature` is a value handle with `Name()`, `Module()`, optional
    `Description()` / `Reference()`, direct `IfFeatures()`, and `Status()`.
  - `Module.Features() []Feature` returns declared features in declaration
    order.
  - Feature, identity, typedef, grouping, and extension `description` and
    `reference` metadata are singleton statements; duplicates fail
    schema/context construction with `CAMBIUM_E0001`. Feature, identity,
    typedef, grouping, and extension `status` metadata is singleton and must be
    `current`, `deprecated`, or `obsolete`.
  - `Identity` exposes `Name()`, `Module()`, optional `Description()` and
    `Reference()`, direct `IfFeatures()`, `Status()`, direct `Bases()`, and
    transitive `Derived()` identities in declaration/resolution order.
  - Scoped `typedef` and `grouping` definitions are indexed only under legal
    lexical definition scopes: `grouping`, `container`, `list`, `rpc`, `action`,
    `input`, `output`, and `notification` statements. Direct definitions under
    invalid parents such as `leaf`, `leaf-list`, `type`, `choice`, and
    `augment` fail schema/context construction with `CAMBIUM_E0001`; they are
    never added to lexical resolver maps. Direct known non-extension children
    of `grouping` are limited to data nodes (`container`, `leaf`, `leaf-list`,
    `list`, `choice`, `anydata`, `anyxml`), `action`, `notification`, `uses`,
    nested `typedef`/`grouping`, and supported grouping metadata
    (`description`, `reference`, `status`). Direct known non-extension
    children of `typedef` are limited to `type`, `default`, `units`,
    `description`, `reference`, and `status`.
  - Top-level-only definition statements (`identity`, `feature`, and
    `extension`) fail schema/context construction with `CAMBIUM_E0001` when
    nested under schema or grouping statements; they are never silently ignored.
    Direct known non-extension children of `identity` are limited to `base`,
    `description`, `if-feature`, `reference`, and `status`; direct known
    non-extension children of `feature` are limited to `description`,
    `if-feature`, `reference`, and `status`; direct known non-extension
    children of `extension` are limited to `argument`, `description`,
    `reference`, and `status`; direct known non-extension children of
    `argument` are limited to `yin-element`.
  - Module/submodule-body-only statements (`belongs-to`, `contact`,
    `deviation`, `import`, `include`, `namespace`, `organization`, `revision`,
    and `yang-version`) fail schema/context construction with `CAMBIUM_E0001`
    when nested under schema or grouping statements; they are never silently
    ignored by top-level loaders.
  - YANG statement keywords, required standard statement arguments,
    identifier-valued arguments, and simple identifier-ref/QName arguments
    (`type`, `base`, `uses`) are validated before they enter resolver maps or
    schema IR. Malformed names such as quoted names containing spaces or
    identifiers starting with digits fail schema/context construction with
    `CAMBIUM_E0001`. Identifiers starting with `xml` in any case fail in YANG
    1.0 sources and are accepted in YANG 1.1 sources. Every known unprefixed
    standard statement except `input` and `output` must carry an explicit
    argument, while `input` and `output` must not carry arguments.
  - `Module.FeatureValue(name string) (bool, bool)` reports whether a declared
    module-local feature is enabled; the second result is false if the feature
    is not declared by that module.
  - `Import` is a value type with `Prefix`, `Name`, `Revision`, and optional
    `Description()` / `Reference()`.
  - `Module.Imports()` returns the module's import statements in declaration
    order.
  - `Include` is a value type with `Name`, `Revision`, and optional
    `Description()` / `Reference()`.
  - `Module.Includes()` returns the module statement's direct include
    statements in declaration order.
  - Import cycles and include cycles fail loading with `CAMBIUM_E0001`, naming
    the chain (`import cycle a -> b -> a`). So do a YANG 1.1 module including a
    YANG 1.0 submodule or the reverse, and a YANG 1.0 module or submodule
    importing a YANG 1.1 module by `revision-date` (RFC 7950 §12). Vendor-
    compatible mode reports each as a warning instead.
  - Import prefixes must be explicit singleton `prefix` children and unique
    across the module/include source set. Prefixes that collide with the
    module's own prefix or self-resolving module-name alias fail schema/context
    construction with `CAMBIUM_E0001`.
  - Direct known non-extension children of `import` are limited to `prefix`,
    `revision-date`, `description`, and `reference`; direct known
    non-extension children of `include` are limited to `revision-date`,
    `description`, and `reference`. Other known children fail before dependency
    lookup with `CAMBIUM_E0001`.
  - Nested `prefix` statements are valid only under `import` or `belongs-to`;
    misplaced nested prefixes fail schema/context construction.
  - `revision-date` is valid only under `import` or `include`; misplaced
    `revision-date` statements fail schema/context construction.
  - `Module.ResolvePrefix(prefix string) (Module, bool)` maps a data-model prefix
    to the imported module it identifies. An empty prefix resolves to the
    receiver module itself, as does the receiver module's declared prefix.
    Imported-but-not-implemented modules are retained in the forest so prefix
    resolution works.

  Module-level augment/deviation provenance:
  - `Module.AugmentedBy()` returns the names of modules that augment this module.
  - `Module.DeviatedBy()` returns the names of modules that deviate this module.
  - Included `augment` and `deviation` statements whose target paths are
    malformed absolute schema-nodeids or cannot be resolved fail schema/context
    construction with `CAMBIUM_E0001`; they are not silently skipped.
  - Deviation operation types are limited to `not-supported`, `add`, `replace`,
    and `delete`. A `deviation` must contain at least one `deviate`; missing or
    unknown `deviate` arguments fail schema/context construction with
    `CAMBIUM_E0001`. `deviate` statements are valid only directly under
    `deviation`; misplaced `deviate` statements fail schema/context
    construction instead of being ignored. Direct known non-extension children
    of `deviation` are limited to `deviate`, `if-feature`, `description`, and
    `reference`.
  - Deviation `description` and `reference` metadata are singleton statements;
    duplicates fail schema/context construction with `CAMBIUM_E0001`.
  - Direct known non-extension children of `deviate` are operation-specific:
    `not-supported` has none; `add` accepts `config`, `default`, `mandatory`,
    `max-elements`, `min-elements`, `must`, `unique`, and `units`; `replace`
    accepts those plus `type`; `delete` accepts `default`, `max-elements`,
    `min-elements`, `must`, `unique`, and `units`. Valid extension-prefixed
    substatements under `deviate` remain extension instances and do not produce
    `Deviation.Property()` entries.
  - Singleton deviation semantics fail closed for `units`: `deviate add units`
    requires the target to have no existing `units`, and `deviate replace units`
    requires the target to already have `units`; `deviate delete units` requires
    a matching target `units` value.
  - `deviate add default` rejects an already-present target default value,
    `deviate replace default` requires an existing target default, and
    `deviate delete default` requires a matching target default value.
  - `deviate replace must` and `deviate replace unique` require existing target
    constraints; `deviate delete must` and `deviate delete unique` require
    matching target constraints.
  - `deviate add`, `deviate replace`, and `deviate delete` on `min-elements`
    and `max-elements` enforce the same existence and exact-match semantics as
    singleton deviation properties.
  - `deviate add config` and `deviate add mandatory` fail when the target
    already has an explicit `config` or `mandatory` statement (its own, or one
    a `refine` or earlier deviation set); a value inherited from an ancestor or
    a default does not count.
  - `Module.Deviations() []Deviation` returns the deviations defined by this
    module (i.e., this module is the deviation source). Each `Deviation` exposes
    `TargetPath()`, `SourceModule()`, `Type()` (`not-supported`, `add`, `replace`,
    or `delete`), `Property()` (for example `type`, `units`, `must`, `unique`,
    `default`, `config`, `mandatory`, `min-elements`, or `max-elements`),
    `NewValue()`, direct `IfFeatures()`, plus optional `Description()` and
    `Reference()`. A single `deviate` statement that affects multiple
    properties yields one entry per property. Extension-prefixed sidecar
    statements are excluded from this property list.
  - `SchemaNodeRef.DeviationProvenance() []Deviation` returns deviations from any
    loaded module whose target path matches this node's path. Deviation target
    prefixes are resolved against the deviation source module before matching, so
    modules with the same local path do not collide. This is a convenience filter
    over the per-module `Deviations()` data.

  Kind predicates, read-only convenience, and namespace:
  - `SchemaNodeRef.IsLeaf()`, `IsLeafList()`, `IsContainer()`, `IsList()`,
    `IsChoice()`, `IsCase()`, `IsAnyData()`, and `IsAnyXML()` report the node
    kind. `anydata` (YANG 1.1, RFC 7950 §7.10) and `anyxml` (YANG 1.0, RFC 7950
    §7.11) are distinct statements and are reported as distinct kinds — never
    collapsed into one.
  - `SchemaNodeRef.IsRPC()`, `IsAction()`, and `IsNotification()` report
    operation node kinds.
  - `SchemaNodeRef.IsDir()` reports whether the node can contain children in the
    goyang `Entry` model: container, list, choice, case, rpc, action, input,
    output, and notification.
  - `SchemaNodeRef.Statement()` returns a read-only handle to the YANG statement
    that defined the node, exposing the verbatim statement keyword (e.g.
    `anydata` vs `anyxml`, including any extension prefix), argument, and
    substatements for raw-syntax inspection. Synthetic nodes such as the module
    root report an invalid handle.
  - `SchemaNodeRef.ReadOnly()` is a convenience for `Config() == ConfigRo`.
  - `SchemaNodeRef.RepresentsConfigurationData()` reports whether the node is
    configuration data for validation/codegen purposes: it must be effective
    `config true` and not be inside an RPC/action input/output or notification
    payload subtree.
  - `SchemaNodeRef.Namespace()` returns the XML namespace of the owning module.
  - `Module.YangVersion()` returns `"1"` or `"1.1"` for the module statement,
    defaulting to `"1"` when absent. `SchemaNodeRef.YangVersion()` returns the
    YANG version of the source statement that defined the node, including
    included submodule sources.

  Type names, list keys, and module-level operations:
  - `BaseType.String() string` returns the canonical YANG builtin name for a
    leaf/leaf-list base type (for example `"uint64"`, `"identityref"`,
    `"instance-identifier"`, or `"unknown"`).
  - `SchemaNodeRef.KeyNames() []string` returns a list's key leaf names in
    key-statement order. It is a convenience over `ListKeys()`.
  - List keys must name direct child leaves. Key leaves with type `empty`
    require `yang-version 1.1`; unique leaves cannot have type `empty`.
  - `Module.RPCs() SchemaChildren` returns the module-level RPCs in schema
    declaration order.
  - `Module.Notifications() SchemaChildren` returns the module-level
    notifications in schema declaration order.
  - `Module.Actions() SchemaChildren` returns the module-level actions in schema
    declaration order. YANG 1.1 does not allow actions at module top-level, so
    this is normally empty, but it is exposed for completeness.

  The pure-Go default produces the above from its ordered schema IR with no cgo.
  A backend may produce them from a coarse whole-tree materialization pass. No
  libyang pointer, `unsafe`, or internal type crosses the public boundary.
- **C · Data tree CRUD + navigation (Backend/data tier).** `new_path`/`get`/`try_get`/`select(xpath)`/`exists`/`set_value`/
  `remove_path`/`unlink_path`/`add_defaults` on `&mut`/`&` `DataTree`. `NodeRef` reads typed `value()`
  / canonical `value_str()` (`lyd_get_value`), bridges to `schema()`, and walks ordered
  `children()`/`siblings()`/`ancestors()`/`traverse()`. `new_path` inserts at the schema-correct
  position, so a freshly built tree already serializes in declaration order. `select()` returns
  document order (I5). `set_value` reports changed-vs-same for idempotency/diff. **Reordering stays
  exclusively on the ordered-by-user handle** (§D); the CRUD layer never reorders.
  The native Go backend's `DataTree.Slice(paths)` copies the union of exact
  instance subtrees and their ancestor chains, including ancestor keys, into
  an independent tree. Preserve source order, metadata and selected subtree
  default flags. Derive a connecting non-presence container's default flag
  from its retained children. Each list step requires all key predicates.
  A configuration leaf-list requires a value predicate. Union predicates
  use the first matching member. Select `anydata` and `anyxml` as whole
  nodes only. Missing instances contribute nothing. Invalid
  paths return `CAMBIUM_E0006`, including on empty trees. An empty selection
  yields an empty tree and `/` selects all data. Slicing does not validate
  the result or add defaults.
- **D · Ordered nodes (Backend/data tier).** `UserOrdered`/`UserOrderedLeafList` are **positional-only**
  — `insert_first/last/before/after`, `move_before/after`, plus a read side (`len`/`get`/`iter`/
  `find_by_key`/`remove`). There is **no** order-agnostic setter. They are reachable only for an
  `ordered-by user` target; for a system-ordered node the handle is absent (in Go, lookup returns
  `CAMBIUM_E0005`; a binding with compile-time typing may omit the method entirely). This is the I1 mechanism.
- **E · Validation (Backend/data tier).** `Validate(mode)`; `ValidateMode { NoState, Present, MultiError }`.
  On failure returns `ValidationErrors` — a **list** of `Diagnostic`s (data path, schema path,
  `error-type`, `error-app-tag`, `validation_code`) — recovered via `errors.As`. Full
  `must`/`when`/`mandatory`/leafref validation is what this tier adds over the schema-only tiers.
  `ParseWithValidation(format, parseMode, validateMode, data)` runs both stages together.
  It rejects `ParseOnly` and applies `NoState` to both stages when either mode requests it.
  `Present` limits validation to modules with data. `MultiError` requests all recoverable
  diagnostics. A syntax error may stop parsing. Failure returns no tree and uses
  `CAMBIUM_E0002` for the error and any structured diagnostics. Standalone `Validate`
  uses `CAMBIUM_E0003`. The existing `Parse` interface is unchanged.
  `ValidateModule(module, mode)` checks all data owned by one top-level module,
  including augmented descendants. The module must be implemented with at least
  one top-level data schema node. It accepts ordinary datastore nodes in native
  module order. It rejects `Present` and unevaluated `when` conditions on nodes
  under other modules' roots, except inside `anydata`, which is read as it is.
  Sibling modules supply their current values.
  Their constraints, defaults and conditional data may change the outcome of a
  full check. Use full validation on a fresh candidate for acceptance decisions.
  Native validation invalidates existing handles even on failure. Module validation
  returns error diagnostics in engine order under `CAMBIUM_E0003`. Precondition
  failures have no validation diagnostics and leave the tree unchanged.
  Other failures without diagnostics may have changed it.
  A compiled constraint snapshot lists effective must, when, leafref,
  mandatory (excluding list keys), positive minimum and finite maximum
  restrictions in schema traversal order. A module filter selects defining
  modules, including nodes introduced by augment. Each expression has a
  conservative scope relative to its node (local, external, or unknown).
  Leafrefs include the resolved target path. The census counts occurrences
  after expansion. A separate distinct census groups equal restrictions at
  the same parsed node and slot. Snapshots survive later loads and closure.
- **F · Serialization (Backend/data tier).** Every format (XML / JSON / JSON_IETF / LYB) is
  produced by exactly one in-order walk of the backend's ordered data tree (libyang
  `lyd_node.next/prev` for the libyang backend; the experimental `datatree` walks its own ordered
  node slices to the same invariant for the formats it supports). `with_defaults`/`shrink`/`keep_empty_containers` are print options, never a
  re-sort. `WithDefaults` is an enum (`Explicit`/`Trim`/`All`/`AllTagged`), not four bools. The
  default profile reproduces Backend/data conformance golden bytes. JSON list/leaf-list members
  carry order; JSON object member order is deterministic under the single selected printer.
- **G · Diff / merge / dup (Backend/data tier).** `diff`/`diff_apply`/`merge`/`duplicate`. `DataDiff` flags
  `is_ordered_by_user` edits and preserves libyang's `yang:insert` metadata so a consumer carries
  user-ordered changes **atomically**, never as N scalar updates (I6). `merge` preserves user-ordered
  order; a conflicting leaf value is an error. This is instance-data diffing; schema/module diffing
  is part of the Schema-IR tier contract above.
- **H · Typed-struct codegen.** `generate(ctx, module, opts)` emits typed structs + a per-struct
  field-order manifest (keys-first, declaration order) and a **native** serializer (D-4).
  Bindings also expose a public planning API before rendering. The planning
  model is versioned and includes ordered records/structs, ordered fields,
  target-neutral schema/type handles, identity metadata, serializer field order,
  and validation metadata. A binding may include renderer-specific type names in
  its plan, but downstream renderers must be able to ignore them and rely on the
  ordered Cambium schema metadata instead.

  This section describes the full codegen contract, which the **Go** emitter
  (`codegen.GenerateGo`) implements: typed structs, the field-order manifest, the
  native XML + JSON_IETF serializers, positional user-ordered fields,
  range/length-bounded newtypes, choice/case data nodes flattened into the parent
  in effective schema order, `FromJSONIETF` parsers, `Validate()`,
  `ToJSONIETFWithDefaults(WithDefaultsMode)`, RFC-7952 `CambiumMetadata`,
  `anydata`/`anyxml` opaque emission, and standalone RPC/action/notification
  operation-document structs. (This is the language-neutral target; a future
  binding under `/<lang>/` implements the same surface — see `AGENTS.md`.)
  `enumeration`/`identityref`/`union` → generated enums; `bits` → bit constants; `ordered-by user`
  field → `UserOrderedVec[T]` (positional-only — reordering an ordinary slice field is a compile
  error); ranges → range-bounded newtypes; `anydata`/`anyxml` → a raw helper carrying separate XML and
  JSON forms; mandatory → a value field, optional → a pointer/nil field. Native serializers preserve user-ordered
  vectors exactly and canonicalize system-ordered leaf-lists by scalar value and keyed system lists
  by key tuple before emitting bytes. Module-level RPCs and notifications emit standalone typed
  operation document structs. RPCs with both `input` and `output` preserve the existing
  request-shaped `<RpcName>RPC` struct and also emit a response-shaped
  `<RpcName>RPCOutput` struct over the output payload; output-only RPCs keep the
  `<RpcName>RPC` name. Nested actions and notifications are exposed as optional operation
  fields on the containing generated struct; leaving them nil preserves ordinary data-only output,
  while setting them emits operation payload children after ordinary data children, matching the
  operation document byte fixtures. Generated Go structs with scalar children expose
  `CambiumMetadata map[string][]MetadataAnnotation` for RFC 7952 instance metadata by child wire
  name; serializers emit XML attributes and JSON `@node` siblings immediately after the annotated
  node. Generated Go structs implement `ToJSONIETFWithDefaults(WithDefaultsMode) string`, with
  `Explicit` matching `ToJSONIETF()`, `Trim` omitting scalar fields and leaf-list fields equal to
  schema defaults, and `All`/`AllTagged` materializing absent scalar defaults in declaration order
  and absent leaf-list defaults through the same `ordered-by` policy as explicit values:
  default-statement order for `ordered-by user`, canonical scalar order for `ordered-by system`.
  Defaults under `choice`/`case` materialize only when their case is selected, or when that case is
  the choice default and no other case is selected.
  Leaf-list default comparison under `Trim` uses that same policy. Schema default
  literals resolve through effective type information before emission/comparison, so canonical
  JSON_IETF wire forms are used for constrained scalars and through ordered union member trials,
  including canonical bits order, decimal64 normalization, bare smaller integers, and quoted
  `int64`/`uint64`/`decimal64`.
  Generated root packages expose
  `FromJSONIETF([]byte) (*Root, error)` for native JSON_IETF parsing of generated shapes, including
  ordered scalar union member trials, leafref-resolved union targets, union `instance-identifier`
  members with XML namespace bindings, malformed decimal64 lexical/raw-range
  rejection, `int64`/`uint64` string canonicalization of libyang-compatible surrounding JSON
  whitespace plus unsigned `+N`/`-0` forms, invalid UTF-8 input bytes, JSON string code points outside
  libyang's accepted YANG string character set, binary values with malformed
  base64 whitespace while canonicalizing libyang-compatible PEM newlines every
  64 base64 characters, bits values that use non-space whitespace separators, strict unknown-field rejection
  with deterministic lexicographic unknown-member diagnostics,
  duplicate JSON object member
  rejection, rejection of missing ordinary mandatory leaves and list entries missing required key
  fields, rejection of omitted unconditional non-presence containers that carry mandatory scalar
  descendants, explicit choice/case JSON members whose parsed zero value would otherwise look
  absent, deterministic anydata JSON reserialization, and RFC 7952 metadata siblings without the
  corresponding data node or a module-qualified annotation name declared by an
  RFC 7952 `md:annotation` statement in the generated module/import closure.
  Generated identityref parsers accept bare names only for identities in the generated module;
  foreign-module identities must use their JSON_IETF `module:name` spelling.
  Successful generated parses run `Validate()` before returning, so generated structural safety
  checks are enforced at the parse boundary.
  Top-level generated RPC, RPC-output, and notification document structs expose typed
  `From<Operation>JSONIETF([]byte) (*Operation, error)` parsers. Generated Go
  root document structs include the selected module's top-level data first, followed by direct
  imported modules' top-level data in import statement order, so cross-module documents can
  serialize leafref targets and referencing nodes together without cgo; root validation uses the
  same boundary for flattened choice/case checks. Generated Go structs
  implement `Validate() error`, returning a
  local `ValidationError` for structural safety checks that can be proven from typed fields:
  `min-elements`/`max-elements` on lists and leaf-lists, duplicate leaf-list
  values where YANG requires uniqueness (configuration-data leaf-lists, plus
  YANG 1.0 compatibility), duplicate list key tuples, direct list
  `unique` tuples, recursive child validation, generated string length
  wrappers using Unicode character counts rather than UTF-8 byte counts, and
  flattened choice/case single-case plus
  mandatory-choice checks, including nested choice constraints, scalar constraints on selected
  case descendants, mandatory descendants, and `min-elements`/`max-elements` collections only
  when their case is selected; a choice default case is treated as selected when no case data is
  present. Generated validation also rejects `CambiumMetadata` entries for unknown/absent child
  nodes or annotations whose module-qualified JSON name is not declared by an
  RFC 7952 `md:annotation` statement or cannot be bound for XML emission.
  Generated RFC 7952 XML metadata attribute values are escaped as XML
  attributes, including double quotes. Generated XML namespace attribute values,
  including schema-derived static namespaces and namespaces carried by
  identityref/instance-identifier helpers, are escaped the same way. Dynamic XML
  namespace prefixes supplied through generated helper values are validated as
  XML namespace prefixes before validation succeeds; malformed or reserved
  prefixes fail closed instead of being spliced into `xmlns:` attribute names.
  YANG 1.1 read-only leaf-lists may contain repeated values. This generated
  safety net does not replace Backend/data validation for XPath `must`/`when`, `leafref`
  instance existence, or parse-time data errors. Pure-Go codegen is gated by Schema IR property
  fixtures; byte equality to libyang is a Backend/data compatibility gate only when that backend
  participates in the test.
- **I · Errors.** Errors preserve the cause chain (Go `Unwrap()`, so `errors.Is`/`errors.As` work).
  Stable `RuleCode` (see `rule-codes.md`), append-only. `Diagnostic` adds machine-readable location +
  `error-app-tag` as **sub-fields under the stable top-level code** (no renumbering). The adapter maps
  libyang `ly_err_item` → `Diagnostic` at the boundary; no raw libyang error bubbles up.

## Invariant → mechanism

| Invariant | Mechanism in this contract |
|---|---|
| **I1** user-ordered byte-exact | Backend/data `UserOrderedList`/`UserOrderedLeafList` and generated `UserOrderedVec[T]` positional-only; no order-agnostic setter |
| **I2** declaration order + canonical | Schema IR walks ordered IR slices; Backend/data and generated native serializers walk ordered data siblings; never a map; system-ordered collections are canonicalized before byte emission |
| **I3** keys first | `list_keys()` in key-statement order; codegen field-order manifest puts keys first |
| **I4** RPC/action I/O order | `input()`/`output()` walk ordered schema IR in declaration order |
| **I5** JSON arrays carry order | Backend/data single-printer output; `select()`/`NodeSet` in document order; byte gate only for comparable backend tiers |
| **I6** gNMI atomic | Backend-tier `go/gnmi.JSONIETFAtomicUpdate` emits one JSON_IETF subtree value; predicated paths are rejected so list/leaf-list order is not silently widened or decomposed |

## Helper JSON Surfaces

These JSON surfaces are intentionally small and target-neutral. They are part of
the Go binding's current public contract, but only the fields named here are
stable.

### gNMI JSON_IETF Update

`go/gnmi/json_ietf.go` defines `Update` with three JSON fields:

- `path`: Cambium's absolute data path for the selected subtree, for example
  `/example:top/rule`.
- `encoding`: always the string `JSON_IETF`.
- `value`: the selected JSON_IETF value as raw JSON.

`JSONIETFAtomicUpdate` rejects path predicates with `RuleCodeDataPath`; callers
must pass the list or leaf-list path itself when they need an atomic I6 update.
Cambium does not define a gNMI client, RPC, transport, or protobuf envelope.

### `cambium-ir`

`go/cambium/schema_ir.go` defines the projection version string
`cambium.schema-ir.v1`; `go/cmd/cambium-ir` emits that projection as JSON by
default. The v1 shape embeds full copies of each node's `children`,
`data_children`, and `list_keys` subtrees, so its size can grow exponentially
with schema depth. `cambium-ir` therefore refuses a v1 document that would
exceed `-max-records` node records (default 1,048,576) and exits 1 with a
`resource_limit` diagnostic; `Context.SchemaIRWithLimit` is the Go form and
`Context.SchemaIRStats` measures the size without materializing it. The count
saturates at the largest `uint64`, and no limit admits a saturated count.

`-format v2` emits `cambium.schema-ir.v2`
(`go/cambium/schema_ir_table.go`, [ADR 0006](../docs/adr/0006-bounded-schemair-table.md)):
a node table in which every schema node appears once, in pre-order of the
structural walk over modules in context load order. Stable v2 fields are
`version`, `modules` (the v1 module fields with `children` as node ids),
`nodes`, and optional `errors`. Each node carries `id` (its index in `nodes`),
`parent` (the structural parent id, or `-1` at module top level), the v1 node
name/kind/path/type/default/config/constraint/source/provenance fields, and
`children`, `data_children`, and `list_keys` as ordered id arrays with v1
ordering semantics. Record count equals unique schema nodes and reference count
equals view relationships; only absolute path strings grow with depth. The
same v1 compatibility policy applies to v2.

Both JSON versions are value projections with a deliberately narrow per-node
contract. They carry the base type name, the type's effective range or length
restriction, defaults and must/when as expression strings, and deviation
records without description or source location. An integer or decimal64 type
carries `type.range`, and a string or binary type `type.length`: an ordered
array of `{"min", "max"}` segments with `min`/`max` keywords resolved, encoded
as canonical decimal strings (`"18446744073709551615"`, `"-1.50"`) so 64-bit
and decimal64 values keep full precision. Unrestricted types omit both fields.
Typedef chains, patterns, union members, enum/bit values, presence, ordering,
cardinality, description, units, status, extensions, constraint error metadata,
and XPath prefix context are available only through the native Go handles
(`SchemaIRNode.Ref` / `SchemaIRTableNode.Ref`). Native consumers never need a
JSON round trip.

For v1, the documented object layout is stable for `version`, `modules`, optional
`errors`, module identity/import/include fields, ordered node path/name/kind
fields, type/default/config/constraint fields, source location, and provenance.
Future v1 output may add fields or enum/string values without changing existing
meaning. Removing fields, renaming fields, or changing path/order semantics
requires a new version string.

## Error contract

- Stable `CAMBIUM_E####` rule codes — see [`rule-codes.md`](./rule-codes.md). New for this surface:
  **`E0006` DataPath** (data CRUD by path/XPath) and **`E0007` Stale** (handle used after an
  invalidating mutation — a Go runtime check; a binding with compile-time borrow checking may catch it statically).
- `ValidationErrors` is a **list**; `error-app-tag`, `data_path`, `schema_path`, and `validation_code`
  are informational sub-fields under the stable top-level code (no renumbering).
- `SchemaIR` / `SchemaIRTable` — versioned value projections; callers must inspect `Errors` after rebuild (`go/cambium/schema_ir.go`, `go/cambium/schema_ir_table.go`). `SchemaIRWithLimit` fails with a `resource_limit` diagnostic before materializing an oversized v1 projection.
- `ErrContextClosed` — returned by libyangbackend operations after `Context.Close` (`go/internal/libyang/libyang.go`).
- The same failure yields the **same rule code across bindings** — a conformance assertion.

## Conformance

Behavior specified here is verified by the shared `/conformance` corpus
(`manifest.toml` plus golden outputs) and the binding's unit tests — never by
hand-authored expectations. Every ordering invariant (I1–I6) has at least one
fixture and coverage is a floor; per the TDD house rule, a change to observable
behavior lands its failing fixture or test before the implementation. Data
validation verdicts are covered too: must-reject cases (`expect = "reject"`)
hold invalid documents that every engine a case covers must refuse. The fixture
tiers and runner contract are specified in
[`ordering-invariants.md`](./ordering-invariants.md) §6.
