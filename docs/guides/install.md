# Install

Cambium's default surface is pure Go and installs with nothing but `go get`. The
optional libyang data backend is the only part that needs a C toolchain. This guide
covers both, plus how to verify the default surface is genuinely cgo-free.

## The default (cgo-free) packages

```bash
go get github.com/signalbreak-labs/cambium/go
```

That is all you need for the Schema-IR tier (`cambium`, `codegen`, `compat`) and
the experimental pure-Go data tier (`datatree`). No C compiler, no system libyang,
no build step. These packages build with `CGO_ENABLED=0` and cross-compile to any
target the Go toolchain supports.

```go
import (
	"github.com/signalbreak-labs/cambium/go/cambium"
	"github.com/signalbreak-labs/cambium/go/codegen"
)
```

## Verifying the default surface is cgo-free

The cgo-free guarantee is enforced, not assumed. From a checkout of the repository:

```bash
scripts/check-go-default-pure.sh
```

It exercises `cambium`, `codegen`, `compat`, and `datatree` with `CGO_ENABLED=0`,
then inspects their actual transitive dependency closure and fails if it contains
`runtime/cgo`, anything matching `libyang`, or any package carrying cgo source.
See [tiers & the cgo boundary](../concepts/tiers-and-cgo.md) for what this buys you.

## The optional libyang backend (cgo)

The [libyang backend](data-tree-libyang.md) (`libyangbackend`) is the full RFC-7950
data engine. It statically links a vendored libyang + PCRE2 — there is no
dependency on a system libyang — so it requires a one-time native build.

**Prerequisites:** a C toolchain (a C compiler and `make`) and CMake.

### From an application module

Use a release that includes `internal/libyang/_deps`. The published v0.8.1
module archive lacks the C sources. For that version, use a Git checkout at
`go/v0.8.1`, build it as below, and point the application's `replace` at the
checkout's `go/` directory. On hosts where CMake detects XXHash, v0.8.1
can still fail to link. On those hosts use a revision containing the
[static linking fix in 4e14637](https://github.com/signalbreak-labs/cambium/pull/77).
A different hash can make existing LYB data unreadable. [Test a stored
blob](data-tree-libyang.md#serializing) before switching builds.

For a release with bundled sources, first select the desired Cambium version
with `go get` in your application. Build a writable copy outside the shared
module cache. Run these commands from your application's module root with
workspace mode off, no existing Cambium replacement and module mode enabled.
An existing `vendor/` directory can select vendor mode automatically.
Use a clean application checkout without that directory for this procedure.

```bash
(
  set -eu
  export GOWORK=off
  mod=github.com/signalbreak-labs/cambium/go
  go mod download "$mod"
  src=$(go list -m -f '{{.Dir}}' "$mod")
  test -f "$src/internal/libyang/_deps/libyang/CMakeLists.txt"
  dest=$(mktemp -d "$PWD/.cambium-go.XXXXXXXX")
  cp -R "$src/." "$dest"
  chmod -R u+w "$dest"
  (cd "$dest" && bash internal/libyang/build.sh)
  go mod edit -replace "$mod=$dest"
  CGO_ENABLED=1 go build ./...
)
```

Keep this copy for the life of the replacement. Leave both the
`.cambium-go.*` directory and the machine-specific replacement out of version
control. Repeat the build for each version or target. Before changing versions or targets,
run `go mod edit -dropreplace github.com/signalbreak-labs/cambium/go`. This workflow
requires a main module. A `go mod vendor` copy omits required native inputs,
including headers. A standalone `go install pkg@version` cannot use this
local replacement. Pure-Go users can skip the native build entirely.

### From a Cambium checkout

Build once from the repository root. The new source layout uses separate
CMake build directories so old `vendor/` cache paths do not interfere.
Start with a clean `go/internal/libyang/.build/` when changing toolchains,
C sources or host libraries.

```bash
bash go/internal/libyang/build.sh
```

This is a two-stage static CMake build: PCRE2 first (static, position-independent),
then libyang against the staged PCRE2, both into a gitignored `.build/` directory.
The vendored sources and their pinned SHAs live in `/third_party` and `/VERSIONS`.

**Then build or test with cgo enabled:**

```bash
cd go
CGO_ENABLED=1 go test ./...
```

Because this tier uses cgo, cross-compiling it requires a cross C toolchain; the
pure tiers above do not.

## Running the full local gate

`scripts/green-bar.sh` runs the complete local release bar: the cgo-free purity
check first, then the cgo test suite, lint, and the conformance runner. See
[development](../contributing/development.md) and
[conformance](../contributing/conformance.md).

## Next

- [Quickstart](quickstart.md) — load a module and generate structs.
- [Tiers & the cgo boundary](../concepts/tiers-and-cgo.md) — which tier you need.
