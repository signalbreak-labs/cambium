# Vendor model benchmarks

From the repository root, run the tagged benchmark on a Linux host with
procfs, Go with cgo, a C compiler, CMake, Bash, Git and Python 3.

```sh
cd go
go test ./bench -bench . -tags vendorbench
```

The benchmark fetches the two pinned model sets, builds the vendored native
engine using the repository's build script, and compiles a worker. Each worker
prints a table for one model set. Use a clean checkout when comparing engine
revisions so an existing native archive cannot mask a pin change. The
benchmark clears `CAMBIUM_BUILD_DIR` for the build to match the cgo link path.
Record the Cambium revision, Go version, CPU count and available
memory alongside the tables.

## Models and payloads

- **Junos** uses Juniper/yang at `7a619c35c7d59d87fc224d96bd215aaa4e02ed25`.
  The worker implements all 32 native configuration modules from 24.4R2 with
  the four common modules on the search path. Preparation doubles each of
  the ten invalid wildcard escapes in the two files identified in issue #64.
  The S, M and L payloads from issue #62 are exactly 143, 3,867 and 323,046
  bytes. They range from two NTP servers to a device configuration with
  interfaces, routing policies, firewall filters and BGP neighbors.
- **OpenConfig** uses openconfig/public at
  `209d0b27b3a5f88a52e0bfd2f7e82dfc4d62099c`. The worker implements all
  177 modules from `release/models`, plus `iana-if-type`. Submodules and
  `third_party/ietf` supply dependencies. S configures the same two NTP
  servers. M and L add 20 and 1,600 Ethernet interfaces, each with one
  subinterface. The table reports the actual encoded size of every payload.

## Using an offline models cache

From the Go module directory, create the cache once with network access.
Use an absolute path for `CAMBIUM_BENCH_MODELS`, since Go runs each test
binary from its package directory.

```sh
python3 bench/models.py fetch "$HOME/.cache/cambium-vendor-models"
export CAMBIUM_BENCH_MODELS="$HOME/.cache/cambium-vendor-models"
go test ./bench -bench . -tags vendorbench
```

Copy both Git repositories, including their `.git` directories, when moving the
cache to an offline host. Existing local Git repositories named `juniper/` and
`openconfig/` also work if they contain the pinned trees and model blobs.
An explicit cache uses only local Git objects at the specified commits.
Normalization writes to the benchmark's temporary directory.

## Reading the table

Each model set runs in a fresh worker process. Build time covers
`NewContext`, setting the search path and loading all implemented modules one
at a time. Context RSS is the change in process RSS from immediately before
construction to immediately after the final load. Both readings come from
Linux `/proc/self/smaps_rollup` and include resident Go and native memory.

Each latency column measures one strict JSON_IETF parse at a time. Parse-only
uses `ParseOnly` and `NoState`. Combined uses `ParseWithValidation` with
`NoState` and `MultiError`. Timers stop before tree cleanup. Each percentile
uses the nearest rank in the sorted sample of completed calls. The default is
100 samples per payload and mode.

Throughput is completed requests per wall-clock second using 1, 2, 4 or 8
goroutines on the same context. Every request performs a strict parse-only
call, a separate `Validate(NoState, MultiError)`, and tree cleanup. Workers
start together and process equal shares of the sample count, rounded up.
The Go benchmark's `ns/op` covers an entire model-set run.

For a short check of all paths, use
`CAMBIUM_BENCH_SAMPLES=2 go test ./bench -bench . -tags vendorbench -benchtime=1x`.
Small sample counts are for smoke testing. For comparisons, use the same
sample count and collect repeated runs on an idle host. Short throughput
windows are sensitive to scheduling noise. Use one iteration per table and
allow extra time for model preparation and slow hosts.

```sh
go test ./bench -bench . -tags vendorbench -benchtime=1x -count=3 -timeout=60m
```

To verify the payload digests and percentile calculations separately, run
`go test -tags vendorbench ./bench/internal/worker` after the native build.
