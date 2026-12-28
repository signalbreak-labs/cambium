# AGENTS.md

Agent + contributor guide for **Cambium** (signalbreak-labs) — a modern,
order-correct **YANG toolkit / SDK**. The **implemented stack today is Go**.
Successor to openconfig/goyang (the YANG parser/AST library — **not** ygot).
Cambium loads YANG, builds an order-correct schema tree, generates typed structs,
and serializes to generic ordered XML / JSON_IETF. For generic RFC-7950 data
parsing, validation, mutation, diff/merge, and serialization, **pure-Go
`go/datatree` (`CGO_ENABLED=0`) is the stable, primary data tier**. The optional
cgo **libyang-backed backend** (`go/libyangbackend`, `go/internal/libyang`) is
**deprecated (frozen)** — no new features or C-engine patches — and kept
temporarily pending CI workflow cutover and removal (see
`docs/adr/0007-deprecate-libyangbackend-focus-datatree.md`). A downstream
**YANG → Terraform-provider** generator that emits NETCONF lives in a **separate
repo that consumes Cambium** — not a Cambium deliverable (see Non-goals).

`CLAUDE.md` is a symlink to this file; other tools read `AGENTS.md` natively.
**Edit this file — never `CLAUDE.md` directly.**

> **Language status.** Go is the sole shipping target. The shared contract
> (`/spec`, `/conformance`, `/VERSIONS`, `/third_party`) is deliberately kept
> **language-neutral** so an additional language binding can attach as a
> first-class peer under `/<lang>/` — see "Adding a language binding".

## Read first
- **`/spec/`** — the language-neutral contract (API shape, ordering invariants
  I1–I6, rule codes) every binding implements against. PRs that diverge fail review.
- **`docs/overview.md`** — the domain problem, the design rule, the three tiers,
  and the non-goals.
- **`docs/concepts/architecture.md`** — the hexagonal design, the cgo boundary, the
  machine-enforced cgo-free import closure, and the language-neutral shared layer.

## The one rule that defines this project
Order is a **structural property of the tree** — never a sort key, sidecar, or map.
- Container / sibling / `uses`-grouping children → **effective schema declaration
  order** (what NETCONF expects; goyang returns children alphabetically, since it
  stores them in a map). Never map order. Pure-Go schema/codegen walks ordered IR
  slices only; maps are lookup caches, not traversal sources.
- `ordered-by user` → byte-exact insertion order, modeled as a positional-only
  type so reordering a system-ordered node is a **compile error**.
- List keys first; RPC/action I/O in schema order; system-ordered → canonical.
- Every serializer is **one ordered walk**, never a native map/struct serializer:
  the pure-Go `datatree` walks its ordered node slices; native Go codegen
  serializers walk Cambium's ordered field-order manifest; the deprecated libyang
  backend walks `lyd_node.next/prev`. RFC-7950 data **validation** lives in
  pure-Go `datatree` (with opt-in `StrictValidation`).

## Tiers (what is and isn't cgo-free)
Three tiers, split by what they need to build and run:
- **Schema-IR tier — pure Go, `CGO_ENABLED=0`** (`go/cambium`, `go/codegen`,
  `go/compat`): YANG parse → ordered schema IR, introspection, schema-level static
  validation, and typed-struct **codegen** with native XML/JSON_IETF (de)serializers,
  `Validate()`, with-defaults, and RFC-7952 metadata.
- **Pure-Go data tier — pure Go, `CGO_ENABLED=0`, STABLE (primary data tier)**
  (`go/datatree`, `go/gnmi` pure-Go helper): a generic data tree that
  parses/serializes JSON_IETF + XML, handles operations (RPC/action/notification),
  structured opaque `anydata`/`anyxml`, RFC 7952 metadata annotations, RFC 6243
  with-defaults modes, validation (mandatory, cardinality, uniqueness, predicated
  leafrefs, `must`/`when` over XPath 1.0 + YANG 1.1, opt-in `StrictValidation`),
  defaults, mutable path-addressed CRUD, generation-checked `NodeRef` handles,
  positional `ordered-by user` handles, `Select`, `Slice`, `Diff`/`DiffApply`/
  `Merge`, and pure-Go gNMI atomic JSON_IETF updates (invariants I1–I6), all
  cgo-free. In the default purity closure (`scripts/check-go-default-pure.sh`).
- **Backend/data tier — deprecated (frozen), requires cgo** (`go/libyangbackend`,
  `go/internal/libyang`): generic `DataTree` parse/validate/serialize/diff/merge/LYB
  over libyang. **Deprecated and frozen** — no new features or C-engine patches;
  kept temporarily pending CI workflow cutover and removal (see
  `docs/adr/0007-deprecate-libyangbackend-focus-datatree.md`). Must stay
  **outside** the default (cgo-free) import closure.

## Non-goals (out of scope — downstream consumers, not Cambium)
Cambium is a library/SDK. It does **not**: send or model NETCONF transport (no
`<edit-config>` envelope builders, NETCONF clients, or device sinks/fakes); open
transports (gNMI/NETCONF/gRPC sessions); or generate Terraform providers
(`terraform-plugin-framework` resource/provider/model emitters). Those belong to a
separate downstream "generation system" repo that consumes Cambium's ordered trees
and typed-struct codegen. Generic ordered XML / JSON_IETF serialization and
typed-struct codegen (field-order manifest + deterministic serializer, zero
NETCONF/Terraform coupling) **are** in scope and stay.

## Layout
```
/VERSIONS              SHA + CMake-flag pins (libyang v5.x, pcre2) — single neutral source
/third_party/          vendored C engine: libyang, pcre2 (submodules, static build)
/spec/                 SHARED, language-neutral contract: api.md, ordering-invariants.md, rule-codes.md
/conformance/          SHARED corpus + golden outputs (fixtures, golden, manifest.toml)
/go/                   module github.com/signalbreak-labs/cambium/go
                         package cambium  — pure-Go schema IR (cgo-free default)
                         codegen          — pure-Go typed-struct generator (cgo-free)
                         compat           — goyang-compatible surface (cgo-free)
                         datatree         — pure-Go data tree (cgo-free, stable primary data tier)
                         gnmi             — gNMI JSON_IETF I6 helper (pure-Go default + deprecated cgo wrapper)
                         libyangbackend   — deprecated (frozen) libyang data tier (cgo, outside default closure)
                         internal/libyang — deprecated (frozen) cgo engine bindings + static build
                         cmd/cambium      — conformance runner (pure Go with CGO_ENABLED=0; legacy cgo lane with CGO_ENABLED=1)
                         cmd/cambium-ir   — SchemaIR JSON exporter (cgo-free)
/scripts/              green-bar, engine-config + release-flatten checks, conformance authoring
/docs/                 overview, concepts/, consumer guides/, contributing/, glossary, faq
/.planning/            gitignored agent scratchpad
```
No libyang major in any package name — absorb it internally.

## Build / test / lint
The optional backend statically links a **vendored** libyang + PCRE2 (no system
libyang). The default Go schema/codegen/datatree surface MUST build with cgo disabled.
- **Go default (cgo-free)** — `cd go && CGO_ENABLED=0 go test ./cambium ./codegen ./compat ./datatree ./yangpattern ./gnmi ./cmd/cambium ./cmd/cambium-ir ./conformance` · `cd go && CGO_ENABLED=0 go vet ./cambium ./codegen ./compat ./datatree ./yangpattern ./cmd/cambium-ir` · `cd go && CGO_ENABLED=0 go run ./cmd/cambium all` · `scripts/check-go-default-pure.sh` · `scripts/test-go-race.sh`
- **Go backend/full (cgo)** — `bash go/internal/libyang/build.sh` · `cd go && CGO_ENABLED=1 go test ./...` · `cd go && CGO_ENABLED=1 go vet ./...` · `cd go && golangci-lint run` · `cd go && go run ./cmd/cambium all`
- **One-shot** — `scripts/green-bar.sh` runs the full local gate.

## Engineering rules (non-negotiable)
- **TDD** — failing test first, always; no production code ahead of a red test.
  Every ordering invariant (I1–I6) has a conformance fixture; coverage is a floor.
- **Hexagonal** — the schema/codegen core imports ZERO libyang/cgo types; FFI is
  an optional backend adapter. The default Go public package, codegen, and the
  pure-Go datatree import closure must contain no cgo or libyang packages (enforced
  by `scripts/check-go-default-pure.sh`). FFI is **coarse-grained** (whole-document
  parse/serialize per call; no per-node calls, no C→Go callbacks in hot paths).
  Read values via `lyd_get_value()`.
- `ly_ctx` is build-once-then-frozen; data trees are not concurrency-safe.

## Adding a language binding
The shared layer is the contract; a new binding is a **peer**, not a bolt-on:
1. Implement under `/<lang>/`, mirroring `/go/`'s split (a
   cgo/FFI-free schema+codegen core + an optional engine-backed data tier).
2. Implement against `/spec` (API shape, I1–I6, rule codes) — do not fork it.
3. Run the **shared `/conformance` corpus** with a `/<lang>/` runner; reuse the
   same `golden/` outputs. Add the binding's jobs to `.github/workflows/ci.yml`.
4. Honor `/VERSIONS` (engine SHA + cmake_flags); `scripts/diff-engine-config.sh`
   asserts the build honors the pin and generalizes to multiple stacks.
No binding is "primary": parity is defined by `/spec` + `/conformance`, not by
which language landed first.

## Scratchpad / commits / safety
- Use `/.planning/` for scratch; promote durable decisions into `docs/` or `/spec/`.
- Conventional Commits; imperative subject ≤50 chars; one logical change per PR;
  CI green (lint + tests + conformance).
- Never commit secrets. `go.sum` is committed. Pin libyang/PCRE2 by SHA in
  `/VERSIONS`; any bump re-runs the full ordering + conformance suite.
