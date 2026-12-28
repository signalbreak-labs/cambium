# Cambium

Modern, order-correct YANG for Go.

Cambium is a YANG toolkit and SDK that treats declaration order as a **structural
property of the schema tree** rather than a sort key, a sidecar, or a map.
Container children are exposed and serialized in effective schema declaration
order — the order NETCONF servers expect — `ordered-by user` lists round-trip
byte-exact, and `ordered-by system` output is deterministic and canonical. It is
the successor to [openconfig/goyang](https://github.com/openconfig/goyang) (the
YANG parser/AST library), **not** ygot.

## The one rule

Order is a structural property of the tree — never a sort key, sidecar, or map.
An ordered sibling sequence is the source of truth; any keyed index is a derived
lookup that is never consulted for traversal, codegen, or serialization. goyang
stores effective children in a Go map (`Entry.Dir`) and returns them
alphabetically; Cambium keeps the declaration order RFC 7950 §7.5.7 makes
semantically significant. This single rule is what the whole toolkit is built to
protect — see [docs/concepts/ordering.md](docs/concepts/ordering.md).

## Capability tiers

Cambium is layered into three tiers by what they need to build and run. The
**default surface is pure Go** (`CGO_ENABLED=0`); only the full libyang data
engine requires cgo.

| Tier | Packages | cgo? | What you get |
|---|---|---|---|
| **Schema + codegen** (default) | `cambium`, `codegen`, `compat`, `cmd/cambium-ir` | no | parse YANG → ordered schema IR; introspect it; generate typed Go structs that serialize/parse/validate themselves in declaration order; export the IR as versioned JSON (`cambium.schema-ir.v1`) |
| **Pure-Go data tree** (default) | `datatree`, `gnmi` (pure-Go helper) | no | generic JSON_IETF and XML trees, operations (RPC/action/notification), opaque `anydata`/`anyxml`, RFC 7952 metadata, RFC 6243 with-defaults, validation (including predicated leafrefs, `must`/`when`, and opt-in `StrictValidation`), mutable path-addressed CRUD, positional `ordered-by user` handles, `Select`/`Slice`, `Diff`/`DiffApply`/`Merge`, and pure-Go gNMI atomic JSON_IETF updates (I1–I6). [Guide](docs/guides/data-tree-pure-go.md) |
| **libyang data backend** (deprecated, frozen) | `libyangbackend`, `gnmi` (cgo wrapper) | yes | frozen cgo data engine over vendored libyang + PCRE2. No new features or C-engine patches; scheduled for removal after the pure-Go CI workflow cutover ([ADR 0007](docs/adr/0007-deprecate-libyangbackend-focus-datatree.md)) |

The first two tiers are in the cgo-free default import closure, verified
mechanically by `scripts/check-go-default-pure.sh`. The libyang backend stays
strictly outside it.

## Install

```bash
go get github.com/signalbreak-labs/cambium/go
```

The default packages need no cgo and no system libraries. The optional libyang
backend statically links a vendored libyang + PCRE2; build the engine first with
`bash go/internal/libyang/build.sh`. See [docs/guides/install.md](docs/guides/install.md).

## Quickstart

Load a module and walk a container's children. They come back in **declaration
order** — `z, m, a` — not the alphabetical `a, m, z` a map would give you.

```go
package main

import (
	"fmt"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

const orderDemo = `module order-demo {
  namespace "urn:order-demo";
  prefix od;
  container top {
    leaf z { type string; }
    leaf m { type string; }
    leaf a { type string; }
  }
}`

func main() {
	b, err := cambium.NewContextBuilder(cambium.ContextFlags{})
	if err != nil {
		panic(err)
	}
	if err := b.LoadModuleStr(orderDemo); err != nil {
		panic(err)
	}
	ctx, err := b.Build()
	if err != nil {
		panic(err)
	}

	mod, err := ctx.Schema("order-demo")
	if err != nil {
		panic(err)
	}
	top, _ := mod.TopLevel().Lookup("top")
	for child := range top.Children().Iter() {
		fmt.Println(child.Name()) // z, m, a — declaration order, not alphabetical
	}
}
```

From the same ordered IR, `codegen.GenerateGo(ctx, "order-demo")` emits typed Go
structs with keys-first, declaration-order XML/JSON_IETF serializers. To parse and
validate generic instance data, use the pure-Go `datatree` tier. See the
[quickstart](docs/guides/quickstart.md).

## Documentation

Full docs live in [`docs/`](docs/README.md). Start with the
[overview](docs/overview.md).

**Using Cambium**
- [Install](docs/guides/install.md) · [Quickstart](docs/guides/quickstart.md)
- [Schema introspection](docs/guides/schema-introspection.md) — package `cambium`
- [Codegen](docs/guides/codegen.md) — package `codegen`
- [Pure-Go data tree](docs/guides/data-tree-pure-go.md) — package `datatree`
- [libyang backend](docs/guides/data-tree-libyang.md) — deprecated (frozen) `libyangbackend` and the cgo `gnmi` wrapper
- [Downstream schema consumers](docs/guides/downstream-schema-consumers.md) — the versioned SchemaIR export (`cmd/cambium-ir`)
- [Migrating from goyang](docs/guides/goyang-migration.md) — package `compat`

**Concepts**
- [Ordering](docs/concepts/ordering.md) · [Tiers & the cgo boundary](docs/concepts/tiers-and-cgo.md) · [Architecture](docs/concepts/architecture.md)

**Contributing & contract**
- [Development](docs/contributing/development.md) · [Conformance](docs/contributing/conformance.md) · [Roadmap](docs/contributing/roadmap.md)
- [`/spec`](spec/) — the normative, language-neutral contract: [API shape](spec/api.md), [ordering invariants I1–I6](spec/ordering-invariants.md), [rule codes](spec/rule-codes.md)

API reference is the package godoc, browsable on
[pkg.go.dev](https://pkg.go.dev/github.com/signalbreak-labs/cambium/go).

## Project status

The Schema-IR tier (schema + codegen) and the pure-Go `datatree` data tier are
**stable** and run with `CGO_ENABLED=0` (`go run ./cmd/cambium all`). 221 of the
222 backend/data conformance cases pass directly in `go/conformance` (`RunPure`)
and against the frozen differential lane (`datatree-diff`); the sole remaining
case (`json-ietf-anydata-anyxml-representation`) already matches XML
byte-for-byte and produces valid RFC 7951 JSON_IETF in pure Go, pending golden
repair when the frozen libyang 5.4.9 backend is removed. The optional cgo
`libyangbackend` is **deprecated (frozen)** — no new features or C-engine
patches — and kept temporarily pending CI workflow cutover and removal
([ADR 0007](docs/adr/0007-deprecate-libyangbackend-focus-datatree.md)). Current
status is tracked in
[docs/contributing/roadmap.md](docs/contributing/roadmap.md). gNMI support is a
deliberately small, payload-only helper (`go/gnmi`): it emits `ordered-by user`
data as one atomic JSON_IETF update value (invariant I6) via
`JSONIETFAtomicUpdateTree` and stops short of any client, session, or transport
ownership.

## Acknowledgements

Cambium owes a great deal to
[openconfig/goyang](https://github.com/openconfig/goyang) and the OpenConfig
community. goyang is the mature, widely used YANG parser and AST library this
project learned from: its parser is vendored here (see [NOTICE](NOTICE)), and its
`Entry`/AST shape directly informed Cambium's `compat` surface.

**Why build a new project instead of patching goyang?** The thing Cambium is built
around — order as a *structural* property of the schema tree — and the enhancements
that follow from it cannot be added to goyang without breaking changes to its public
design. goyang exposes a node's children through a `map[string]*Entry` (`Entry.Dir`);
making declaration order part of the public contract means changing it, and a library
as widely used as goyang should not have its API broken underneath its users. So
rather than fork or destabilize it, Cambium is a clean, order-first redesign aimed at
that one narrower goal. The difference is one of design targets, not of one tool being
right and the other wrong.

> Personally: goyang is why this exists. It taught me how YANG parsing works in Go
> and was the tool I reached for until I hit the one wall — declaration order — that
> pushed me to build the order-correct version I needed. Thank you to everyone who
> built and maintains it.
>
> — VerifiedOrganic

## License

Apache-2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE) for vendored third-party
components: the pure-Go YANG parser vendors [openconfig/goyang](https://github.com/openconfig/goyang)
(Apache-2.0), and the optional backend statically links libyang (BSD-3-Clause)
and PCRE2 (BSD-2-Clause).
