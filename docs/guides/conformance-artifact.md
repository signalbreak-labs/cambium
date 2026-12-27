# Conformance Corpus Artifact

Cambium release automation publishes the language-neutral conformance corpus as
`cambium-conformance-<version>.tar.gz` plus a `.sha256` file. The archive contains:

- `VERSION` — the artifact version label.
- `VERSIONS` — the pinned libyang/PCRE2 source and CMake flags.
- `conformance/` — `manifest.toml`, fixtures, golden outputs, and shared corpus
  modules.

Use this artifact when building another binding or an external runner that needs
the same inputs without cloning the full Cambium repository.

```sh
tar -xzf cambium-conformance-<version>.tar.gz
cd cambium-conformance-<version>
```

Run `conformance/manifest.toml` through your binding's runner and compare against
the files under `conformance/golden/`. Cases with `expect = "reject"` have no
goldens: your runner must refuse their input with a strict, validating parse
(see the manifest header and `spec/ordering-invariants.md` §6). Backend/data
runners must also honor the engine pin in `VERSIONS` when they use libyang. The
XML, JSON and JSON_IETF goldens come from the engine that the Go binding builds,
which has [fixes](../../go/internal/libyang/BUILD.md) that the pinned release
lacks. A `gnmi-json-ietf` golden is a gNMI update that Cambium's
[`gnmi` package](../../go/gnmi) builds around such JSON_IETF data.

To build the same package locally:

```sh
scripts/package-conformance.py --version dev --out-dir dist
scripts/check-conformance-package.sh
```

Version labels that contain a release-tag path separator, such as `go/v0.4.0`,
are normalized in the archive filename and root directory, for example
`cambium-conformance-go-v0.4.0.tar.gz`.
