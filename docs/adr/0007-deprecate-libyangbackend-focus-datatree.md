# ADR 0007: Deprecate `libyangbackend` and focus data-tier work on pure-Go `datatree`

- Status: Accepted
- Date: 2026-12-28

## Context

Cambium originally paired its pure-Go Schema-IR tier (`cambium`, `codegen`,
`compat`) with an optional cgo data backend (`libyangbackend` /
`internal/libyang`) wrapping a vendored, statically linked libyang + PCRE2.
Over time, maintaining RFC 7950/7951/7952 edge-case behavior across the cgo
boundary required a growing private C patch stack (`go/internal/libyang/deferred-when.cmake`)
and repeated cross-language review cycles:

- Every C-engine behavioral fix carries high maintenance cost, C/UB/ASan
  verification overhead, and ongoing merge/rebase risk against upstream libyang.
- Requiring cgo and a static CMake build of libyang + PCRE2 works against the
  portability (`CGO_ENABLED=0`, `go get`, cross-compilation) that defines the
  rest of Cambium.
- Meanwhile, the pure-Go `go/datatree` package already passes 190 of the 222
  data-tier conformance cases (including all 24 must-reject cases) in pure Go
  with zero C dependencies.

## Decision

- **Deprecate and freeze `libyangbackend` / `internal/libyang`.** No new
  features or C-engine behavioral patches will land in `libyangbackend` or
  `go/internal/libyang/deferred-when.cmake`. Maintenance is limited to keeping
  the existing build and security gates healthy while `libyangbackend` serves
  as a temporary reference implementation and differential conformance oracle.
- **No Go `// Deprecated:` doc comments yet.** `.golangci.yml` enables
  `staticcheck` (`SA1019`), so deprecation is recorded in this ADR, `AGENTS.md`,
  `/spec/api.md`, and the Markdown docs rather than on Go package/symbol comments
  until `libyangbackend` is ready to be removed.
- **Focus all data-tier engineering on pure-Go `go/datatree`.** Work proceeds
  through six milestones toward full parity with the data-tier contract and
  222/222 conformance cases:
  1. Neutral value model & codec boundary (replace raw `json.RawMessage` storage).
  2. Validation & XPath completeness (defaults/NP-containers visible to
     `must`/`when`, eliminate silent skips, list indexing, submodule default
     prefix scoping, linkage conformance cases).
  3. Operations (RPC/action/notification) & structured opaque `anydata`/`anyxml`
     (including XML and cross-format round-tripping).
  4. RFC 7952 metadata annotations & with-defaults output modes.
  5. Mutable tree API, ordered handles, `Diff`/`DiffApply`/`Merge`, and pure-Go
     `gnmi` atomic JSON_IETF output.
  6. API stabilization & removal of `libyangbackend`, `internal/libyang`, and
     vendored libyang/PCRE2.
- **Remove the C backend only after parity.** `go/libyangbackend`,
  `go/internal/libyang`, `third_party/libyang`, and `third_party/pcre2` stay in
  the repository until `go/datatree` passes the full conformance corpus and
  replaces `libyangbackend` as the shipping data tier.

## Consequences

- Engineering effort consolidates on one portable, pure-Go data tree rather than
  splitting between C patch maintenance and Go implementation.
- `go/datatree` remains explicitly labeled **experimental** until its API
  stabilizes and parity gates pass; existing `libyangbackend` callers keep
  working unchanged during the transition.
- The differential conformance lane (`go run ./cmd/cambium datatree-diff`)
  remains available to verify `go/datatree` against the frozen oracle while
  closing the remaining 32 conformance cases.
- Once parity is reached, removing the vendored C stack eliminates CMake, PCRE2,
  libyang, and cgo from the repository and CI.

## Reversal cost

Low during the transition while `libyangbackend` remains intact and frozen;
high after Phase 6 removes `libyangbackend`, `internal/libyang`, and the
vendored C dependencies.

## Alternatives considered

- **Keep developing `libyangbackend` alongside `datatree`** — rejected: ongoing
  C-engine patching consumed disproportionate effort without advancing the
  pure-Go `CGO_ENABLED=0` goal.
- **Remove `libyangbackend` immediately** — rejected: `go/datatree` is still
  experimental with 32 remaining conformance cases (operations, opaque XML,
  RFC 7952 metadata, with-defaults, pure-Go gNMI, and control-unicode escaping),
  and keeping the frozen backend preserves a working differential oracle during
  the transition.
- **Add `// Deprecated:` comments in Go source now** — rejected: triggers
  `staticcheck` `SA1019` failures in `go/gnmi`, `go/cmd/cambium`, and
  `go/conformance`.
