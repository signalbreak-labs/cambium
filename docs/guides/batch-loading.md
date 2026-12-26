# Load a module set into the libyang backend

Use `libyangbackend.LoadModules` when you know the set of modules a data
context should implement. It adds the search paths, requests each named
module in slice order, and calls libyang's compiler once after all requests
succeed. The caller owns the returned context.

For example, the OpenConfig network-instance model uses identities from
imported modules in its schema defaults. The following loads it from an
OpenConfig public checkout and implements the modules that supply those
defaults.

```go
import "github.com/signalbreak-labs/cambium/go/libyangbackend"

func loadNetworkInstance() (*libyangbackend.Context, error) {
    return libyangbackend.LoadModules(
        []string{"public/release/models", "public/third_party/ietf"},
        []string{"iana-if-type", "openconfig-network-instance"},
        libyangbackend.LoadOptions{ImplementReferences: true},
    )
}
```

## Choose which modules to implement

Include the modules whose data, augments, deviations, or identity values the
application needs. With `LoadOptions{}`, a requested root can appear after
another root that imports it. Both are implemented when libyang checks
defaults. For example, a batch can list a data module first and the module
that defines its default identity second. Libyang resolves other imports and
includes through the search paths as it reads the roots. Dependency discovery
can affect the order returned by `Context.Modules()`.

`ImplementReferences` enables libyang's `LY_CTX_REF_IMPLEMENTED`. It
additionally implements modules referenced by schema defaults and modules
that define nodes referenced by `must` and `when` expressions. Libyang
already implements leafref, augment, and deviation targets.

List the defining module explicitly when an identity appears only in
instance data or an XPath string literal. For example, a comparison with
`'oc-platform-types:STORAGE'` can produce a libyang warning about an
unimplemented module even when the batch succeeds. Include
`openconfig-platform-types` in the requested names to make that identity
available. A plain typedef import can remain unimplemented.

Module-name lookup and feature selection follow `Context.LoadModule`.
Newly loaded modules start with their features disabled. An empty list of
names compiles the built-in modules.

## Handle a failed load or a model reload

An invalid search path, failed module request, or final compile error returns
a nil context and a `*libyangbackend.Error` with `RuleCodeContext`. A module
request error names the requested root. A compile error reports the engine
diagnostic and its schema path when available. A diagnostic about an identity
in a non-implemented module names the module to include.

For a reload, keep serving with the current context while building the new
one. Publish the replacement after a successful load and close the old context
when its users finish. On a successful batch, subsequent `LoadModule` and
`LoadModuleFromPath` calls compile eagerly, and the reference option remains
in effect. Creating the first data tree freezes further module loads.

## Measure schema loading

The opt-in Go benchmark takes a corpus with one implemented
`module[@revision].yang` file per module in `models/` and dependencies in
`imports/`. From the `go/` directory, run

```sh
CAMBIUM_BENCH_DIR=/absolute/path/to/corpus CGO_ENABLED=1 \
  go test ./libyangbackend -run '^$' -bench '^BenchmarkLoadModules$' -benchtime=1x -count=3
```

The timer includes context creation, search path setup, module requests, and
compilation. It excludes context destruction. To reproduce the Junos 24.4R2
case, use the 32 native configuration modules in `models/`, the common modules
in `imports/`, and the ten corrected pattern escapes in the benchmark copy.
[Corpus revision and corrections](https://github.com/signalbreak-labs/cambium/issues/64)
