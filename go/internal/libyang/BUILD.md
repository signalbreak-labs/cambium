# Building the Go cgo engine (libyang + PCRE2)

The Go layer links vendored libyang and PCRE2 statically, so `go build`
needs no system libyang.

## Recipe

```sh
bash go/internal/libyang/build.sh
```

This runs the two-stage CMake build pinned by /VERSIONS.

1. **PCRE2** → static, `-fPIC`, `PCRE2_BUILD_PCRE2_8=ON`, into
   `.build/pcre2-install`.
2. **libyang** → static, `-fPIC`, `ENABLE_LYD_PRIV=OFF`, linked against the
   staged PCRE2, into `.build/libyang-install`.

The pinned libyang `xpath1.0` type plugin temporarily changes logging while
parsing a value. It clears the caller's thread-local options on return, which
can discard earlier diagnostics from a multi-error validation. The build script
restores the previous options in a private source copy under `.build/_deps/`.
It checks the two upstream calls before applying the change. Revisit this
workaround when changing the pin. The vendored snapshot and the standalone
yanglint oracle in `.build/yanglint-oracle-install` keep their original
sources. The yanglint in `.build/libyang-install`, which generates the XML, JSON
and JSON_IETF conformance goldens, is built from the private copy.

The same private copy gives the augment/deviation preparation helper its own
thread-local logging frame. Libyang 5.4.9 can otherwise leave a trailing
`/` in the diagnostic paths of a later data parse on that thread, even when
the parse uses another context. A failed batch may never reach compilation,
so the frame is restored on every exit from the helper. A checksum on the
upstream helper body requires review when it changes.

`deferred-when.cmake` also edits more files in that copy. They are the ones for
which it has a checksum, such as `validation.c`, `xpath.c`, `path.c`, `diff.c`,
`plugins_types.c` and the plugins for the types `leafref`, `union` and
`instance-identifier`. It resolves conditions once all selected modules have
added their defaults, hides the nodes a condition controls while evaluating it,
and keeps earlier diagnostics when a condition cannot be resolved. It finds the
nodes that a module adds to a choice at the top of another one. Parsing with
validation parses first, then runs standalone
validation, so errors for duplicate nodes and choices carry no input line
number. The edits also fix memory errors in XPath evaluation, for example when
sorting nodes or reading metadata, compare metadata by the type of its
annotation, and reject a value whose annotation has a leafref type, because the
engine never resolves the target of such a type. They also correct which nodes
a step selects, how predicates count positions, and the results of number and
string functions. In a diff and a merge, they compare the type of a union value
and add the position of an entry if its text finds another one. Merging and
reversing diffs (`lyd_diff_merge_*`, `lyd_diff_reverse_*`) does not know these
positions and types, and Cambium does not use it: a merged diff can keep an
outdated position, and a change between the number `1` and the string `"1"`
fails. Do not call these functions before they are changed too. A checksum on
each file stops the build if the source changes, so review every edit when
moving the pin. The standalone yanglint oracle does not have these fixes. It can
accept data with a false or unresolved `when` that the Go engine rejects, and
the reverse.

The upstream build probes for XXHash. If found, the static engine uses
the implementation in `xxhash.h` for the selected algorithm so the Go
link does not need `-lxxhash`. The independent yanglint build retains
upstream linking. Hosts without XXHash use libyang's built-in hash as
before. Keep these inputs consistent when sharing stored LYB data.

`cgo` then references these via `${SRCDIR}/.build/...` in `libyang.go`
(`CFLAGS` for the headers, `LDFLAGS` linking `libyang.a` then `libpcre2-8.a`
then `-lm -lpthread`, plus `-ldl` on Linux). Static archives are passed by
path, so there is no dynamic `-lyang`/`-lpcre2` dependency.

`.build/` is git-ignored. The script reuses completed installs with the
same build recipe. Start with a clean `.build/` when changing source
paths, C sources, host dependencies or toolchains. Force a Go rebuild
with `go build -a` after replacing native archives in place. The Go
build cache does not track external C libraries.

## Platform status (v0.1)

| Platform | Status |
|---|---|
| macOS arm64 | supported — `-lm -lpthread` resolve via libSystem |
| Linux x86_64 (glibc) | supported — same recipe |
| Linux x86_64/arm64 (musl, static) | Supported via `zig cc`. Set `CAMBIUM_CC="zig cc -target x86_64-linux-musl"` before running `build.sh`; `build.sh` will write a wrapper so CMake treats it as a single compiler. Then build the Go module with `CGO_ENABLED=1 CC="zig cc -target x86_64-linux-musl" GOOS=linux GOARCH=amd64 go build -ldflags '-extldflags "-static"' ./...`. A known-good zig is 0.13+; CI pins it. |
| Windows/MSVC | post-1.0 (needs pcre2/pthreads-win32/dlfcn-win32 vcpkg shims) |

## Release flattening

`go get` does not clone git submodules, so the vendored C must be copied into
the module before publish. Run `bash scripts/release-flatten.sh` from the repo
root. This creates `go/internal/libyang/_deps/{libyang,pcre2}`. Stage the
sources and run `bash scripts/check-flattened-build.sh` to test the module
archive from an isolated consumer. See `PUBLISHING.md`.

## Known follow-ups

- Richer FFI error mapping: pull `ly_errmsg`/`ly_err_first` and surface the
  `CAMBIUM_xxxx` rule code (currently the adapter returns the libyang `rc`).
