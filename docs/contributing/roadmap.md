# Roadmap & status

This is a **living** status document — the single place that says what is stable,
what is experimental, and what is not built yet. It deliberately replaces
date-stamped snapshot files: point-in-time audits and release-readiness notes rot,
and they live in git history when you need them. Keep this page current as work
lands rather than adding another dated file.

## Stable today

- **Schema-IR tier** (`cambium`, `codegen`, `compat`) — pure Go, `CGO_ENABLED=0`.
  YANG parse into an ordered schema IR, introspection, schema-level static
  validation, the goyang-shaped `compat` projection, and typed-struct codegen with
  native XML/JSON_IETF serializers, `Validate()`, with-defaults, and RFC-7952
  metadata. The tier carries no runtime dependency on `openconfig/goyang`: `compat`
  owns its goyang-shaped AST node types natively, and the only remaining goyang seam
  is a thin vendored raw-statement lexer, kept out of the default cgo-free closure.
  The IR is exportable as versioned JSON (`cambium.schema-ir.v1`) via the pure-Go
  `cmd/cambium-ir` CLI, with rebuild failures carried in-band
  ([ADR 0002](../adr/0002-versioned-schemair-export.md)); the bounded
  `cambium.schema-ir.v2` node table serves deep schemas without v1's
  exponential nesting ([ADR 0006](../adr/0006-bounded-schemair-table.md)).
  The native handles cover the
  [downstream schema consumer](../guides/downstream-schema-consumers.md)
  contract: explicit feature, deviation, and validation policies, completeness
  reporting, ordered config-only traversal, and qualified identity. `Build`
  rejects leafref cycles, and range/length bounds are available as resolved
  numbers through the Go API and both JSON exports.
- **Pure-Go data tree** (`datatree`, plus pure-Go `go/gnmi.JSONIETFAtomicUpdateTree`) —
  **stable**, pure Go, `CGO_ENABLED=0`, and the primary shipping data tier.
  Supports JSON_IETF and XML parse/serialize (single- and multi-module), neutral
  typed `Value` storage, structured opaque `anydata`/`anyxml` across JSON_IETF
  and XML, RPC/action/notification operations (`ParseOp`/`ParseOpModules`), RFC
  7952 metadata annotations, RFC 6243 with-defaults output modes
  (`SerializeWithOptions`), defaults (`ApplyDefaults`/`AddDefaults`), validation
  (mandatory, cardinality, uniqueness, predicated leafrefs, `deref()`,
  `must`/`when` over XPath 1.0 + YANG 1.1, opt-in `StrictValidation`), mutable
  path-addressed CRUD, generation-checked `NodeRef` handles, positional
  `ordered-by user` handles, `Select`, `Slice`, `Diff`/`DiffApply`/`Merge`, and
  pure-Go gNMI atomic JSON_IETF updates (invariants I1–I6). 221 of the 222
  backend/data conformance cases pass directly via `conformance.RunPure`
  (`CGO_ENABLED=0 go run ./cmd/cambium all`) and `datatree-diff`; the sole
  remaining case (`json-ietf-anydata-anyxml-representation`) already matches XML
  byte-for-byte and emits valid RFC 7951 JSON_IETF in
  `go/conformance/datatree_opaque_test.go`, pending golden repair when the
  frozen libyang 5.4.9 backend is removed. See the
  [pure-Go data tree guide](../guides/data-tree-pure-go.md).
- The shared [conformance corpus](conformance.md) passes, gating the ordering
  invariants across the tiers that implement them. Goldens regenerate only from
  the `/VERSIONS`-pinned, repo-built oracle, and the corpus ships as a versioned
  artifact ([ADR 0004](../adr/0004-conformance-corpus-authority.md)).

## Deprecated (frozen)

- **libyang backend tier** (`libyangbackend`, `internal/libyang`) — **deprecated
  and frozen** per [ADR 0007](../adr/0007-deprecate-libyangbackend-focus-datatree.md).
  No new features or C-engine patches will land here; kept temporarily pending
  CI workflow cutover and removal (see Phase 6 below).

## Completed data-tier parity milestones

All six phases of [ADR 0007](../adr/0007-deprecate-libyangbackend-focus-datatree.md)
have reached stabilization; only the CI workflow cutover PR and subsequent
removal of the deprecated C stack remain:

  1. **Neutral value model & codec boundary (done).** Replaced raw
     `json.RawMessage` leaf storage with a format-neutral typed `Value`
     (`Node.Value()` / `Node.Values()`, `ValueKind`, `Decimal64`), keeping
     JSON/XML encoding strictly at the codecs, and closed the JSON
     control-unicode escaping case (`190 → 191/222`).
  2. **Validation & XPath completeness (done).** Defaults and absent
     non-presence containers are visible to `must`, `when`, `leafref`, and
     `instance-identifier` checks inside `Validate` without mutating the tree;
     submodule prefix scoping is fixed for default values; the 3
     deviation/refine linkage conformance cases pass (`191 → 194/222`); all 13
     XPath 1.0 axes, node tests (`text()`, `comment()`,
     `processing-instruction()`, `prefix:*`), filter expressions,
     `deref()` / `enum-value()` / `normalize-space()` / `translate()` /
     `substring-before()` / `substring-after()` / `name()` / `namespace-uri()` /
     `lang()` / `id()`, default predicated leafref checking, opt-in
     `StrictValidation` (`ErrUnsupportedValidation`), per-view XPath AST
     caching, and indexed XPath list/leaf-list and `deref()` lookups (linear
     scaling in `Validate` and `ApplyDefaults`) are implemented.
  3. **Operations & opaque `anydata`/`anyxml` (done).** Format-neutral
     structured opaque tree for `anydata`/`anyxml` across XML (including
     namespaces, attributes, and mixed `anyxml`), JSON_IETF (strict unique
     member names), XPath `mayHold`/`hasContent`, and representable
     cross-format conversion (`194 → 197/222` in `datatree-diff`; the 4th case,
     `json-ietf-anydata-anyxml-representation`, matches XML byte-for-byte and
     produces valid JSON_IETF in `go/conformance/datatree_opaque_test.go`,
     staying unflagged until Phase 6 because frozen libyang 5.4.9 emits
     syntax-invalid `2, ,{` JSON in its golden). RPC, action, and notification
     data via `ParseOp`/`ParseOpModules` preserving schema order I4, strict
     input/output separation, YANG 1.1 `<action>` envelope unwrapping, and
     op-scoped defaults/validation (`197 → 215/222` in `datatree-diff`).
  4. **RFC 7952 metadata & with-defaults modes (done).**
     - **4a — RFC 7952 metadata (done).** `cambium.AnnotationDefinition` plus
       structural annotation storage on nodes, leaf-list elements, and list
       entries, XML & JSON_IETF codecs, typed validation (including leafref
       rejection when used and union member handling), public read accessors
       (`Annotations`, `LeafListAnnotations`, `EntryAnnotations`), and XPath
       `@`/`attribute::` axis evaluation (`215 → 216/222`).
     - **4b — With-defaults output modes (done).** Non-mutating
       `SerializeWithOptions` with `WithDefaultsExplicit`, `WithDefaultsTrim`,
       `WithDefaultsReportAll`, and `WithDefaultsReportAllTagged` (supporting
       both explicit `md:annotation default` and standard RFC 6243
       `ietf-netconf-with-defaults`, `216 → 220/222`).
  5. **Mutable tree API, ordered handles, diff/merge & pure-Go gNMI (done).**
     - **5a — CRUD, `Select`, `Slice`, `NodeRef` & pure-Go gNMI (done).**
       `New`/`NewModules`/`Duplicate`, `AddDefaults(ImplicitOpts)`,
       generation-checked `NodeRef`/`NodeSet`/`DataSiblings`/`UserOrderedView`,
       `RootRefs`/`Get`/`TryGet`/`Exists`, `Select(xpath)` over module names
       (I5), `Slice(paths)`, path-addressed `NewPath`/`SetValue`/`RemovePath`/
       `UnlinkPath`, pure-Go `go/gnmi.JSONIETFAtomicUpdateTree`, and flipped
       `gnmi-ordered-atomic` (`220 → 221/222` in `datatree-diff`).
     - **5b — Positional handles, `Diff`/`DiffApply`/`Merge`, race & fuzz (done).**
       Positional-only `UserOrderedList` and `UserOrderedLeafList` handles
       (`CAMBIUM_E0005` on system-ordered targets, `CAMBIUM_E0007` when stale),
       pure-Go transactional `Diff`/`DiffApply` with LIS-based atomic
       user-ordered edits (I6), pure-Go `Merge` (`CAMBIUM_E0003` on conflicts
       before mutation), concurrent `-race` suite, and expanded
       `FuzzParseJSONIETF` fuzz coverage (JSON_IETF, XML, `Duplicate`, `Diff`,
       and path/CRUD).
  6. **Stabilization & `libyangbackend` removal.**
     - **6a — API stabilization & pure-Go runner (done).** Removed experimental
       warnings from `go/datatree`, `spec/api.md`, and docs; added untagged
       `conformance.RunPure` / `RunPureCase`; made `go/cmd/cambium` run in pure
       Go under `CGO_ENABLED=0`; added `scripts/test-go-race.sh`; and extended
       pure-Go boundary checks to `./datatree`.
     - **6b — Pure-Go CI workflow cutover (next, separate `.github/workflows/` PR).**
       Switch CI, CodeQL, govulncheck, and OSV workflows to pure Go and drop
       `vendor-bench.yml`.
     - **6c — Remove deprecated C stack (after 6b merges).** Delete
       `go/libyangbackend`, `go/internal/libyang`, `third_party/libyang`,
       `third_party/pcre2`, `.gitmodules`, `/VERSIONS`, and obsolete C scripts;
       promote `go/gnmi.JSONIETFAtomicUpdate` to `*datatree.Tree`; repair
       `json-ietf-anydata-anyxml-representation` golden JSON (`222/222` pure Go);
       and mark ADR 0007 Implemented.

  Graduation is machine-gated: every conformance case marked `datatree = true`
  runs through **both** engines in the differential lane
  (`go run ./cmd/cambium datatree-diff`), which byte-compares output after
  compact-only normalization — element and member order is never normalized away.

## Not built yet

- **Richer SchemaIR JSON metadata.** Both export versions carry a narrow
  per-node contract (base type name, range/length bounds, expression strings);
  typedef chains, patterns, enum/bit values, cardinality, and extensions are
  available only through the Go handles. Widening the JSON is an additive
  change under the ADR 0002 policy. Related schema gap: `must`/`when` carry no
  source location.
- **Codegen value gaps.** Mandatory leaves outside a `choice` are value fields,
  so `Validate` cannot detect one left unset in Go (fixing it means pointer
  fields, a breaking change); an identityref with several bases accepts
  identities derived from any base rather than all; and anydata/anyxml content
  is not converted between XML and JSON. See the
  [codegen guide](../guides/codegen.md).
- **An additional language binding.** The contract (`/spec`, `/conformance`,
  `/VERSIONS`) is kept language-neutral so another binding can attach as a peer;
  none exists today. The enabling step has landed: the corpus is published as a
  versioned, checksummed artifact a peer can consume without cloning this repo
  ([conformance artifact guide](../guides/conformance-artifact.md)). See
  [adding a binding](adding-a-binding.md).

## How status is tracked

- This page — the living narrative of stable / experimental / unbuilt.
- The [conformance corpus](conformance.md) — the machine-checkable floor; a
  capability is not "done" without passing fixtures. For `datatree`, the
  differential lane (`datatree = true` cases) is the graduation gate; it
  compares validation verdicts, including must-reject documents
  (`expect = "reject"`), as well as output.
- [Architecture decision records](../adr/) — the one-way-door decisions and their
  reversal costs.
- Git history — past point-in-time audits and release-readiness snapshots remain
  there for anyone who needs the historical record.

## See also

- [Overview](../overview.md) — the three tiers and the design rule.
- [Pure-Go data tree guide](../guides/data-tree-pure-go.md) — the pure-Go data tier in detail.
- [Conformance](conformance.md) — the shared corpus and gating.
- [Development](development.md) — build/test/lint and the TDD rule.
