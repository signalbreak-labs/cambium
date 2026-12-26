# Correcting vendor modules during loading

A vendor release may contain an invalid pattern escape or a deviation that
disables a referenced leaf. Use an explicit correction for a reviewed
module file. The loaders read a snapshot in memory and leave the original
file untouched. No vendor exceptions apply by default.

## Prepare a snapshot

```go
source, err := cambium.CorrectSource(path,
    cambium.DropDeviation("/if:interfaces/if:interface/if:config/if:name"),
)
if err != nil {
    return err
}
```

The target uses the prefixes declared in the file. Matching uses the parsed
argument, including YANG string concatenation. Exactly one direct
`deviation` must match. The whole statement, including every `deviate`
inside it, becomes whitespace so later line numbers stay stable. Review the
effect on validation before enabling a drop. A changed statement at the
same target still matches. Pin the input revision and compare the recorded
`Before` with the approved text when upgrading.

For a malformed wildcard in a double-quoted pattern, use
`cambium.CorrectSource(path, cambium.NormalizeWildcardEscapes())`.
This changes each invalid `\*` escape in those arguments to `\\*`.
A comment, a single-quoted pattern or an already escaped backslash cannot
trigger it. Other invalid escapes still fail strict parsing.

To define a named normalizer, call `cambium.SourceNormalizer(name, fn)`.
The function receives the source string and returns
`([]cambium.SourceEdit, error)`. Each edit specifies a zero-based byte
`Offset`, a nonempty exact `Before` and its replacement `After`. Return
single-line, nonoverlapping edits in increasing offset order. Use trusted,
pure functions. They run once per snapshot in the order supplied. All
deviation drops follow in declaration order. Each pass uses offsets in its
own input. A sequence that leaves the file unchanged is stale. The module
name and revision are read after normalization. Keep them unchanged so
the snapshot reserves the intended module. Recreate the snapshot to check an updated file.

## Load and audit

Pass the same `cambium.CorrectedSource` to either loader. Supply the usual
search paths for other dependencies. The snapshot reserves the module name
for one revision, including when the module participates through an import.
Other revision pins fail. Corrections currently target modules only.
Submodules still follow the usual include resolution.

For pure Go, register snapshots before loading the first module. Configure
[revision policy](revision-policy.md) separately if needed.

```go
if err := builder.RegisterCorrectedSources(source); err != nil {
    return err
}
for _, name := range names {
    if err := builder.LoadModule(name, nil, nil); err != nil {
        return err
    }
}
ctx, err := builder.Build()
if err != nil {
    return err
}
defer ctx.Close()
rewrites := ctx.LoadReport().SourceRewrites()
```

The native [batch loader](batch-loading.md) compiles the requested roots
together. A nonempty set of corrected sources freezes the module set on
success. Use a fresh batch to add modules. Check
`errors.Is(err, libyangbackend.ErrContextFrozen)` if a load is refused.
The error message now covers both reasons for freezing a context. A built-in libyang module cannot
be replaced. Calling `LoadModules` or supplying zero corrections preserves
the normal incremental loading behavior.

```go
ctx, err := libyangbackend.LoadModulesWithSources(
    searchPaths, names, libyangbackend.LoadOptions{}, source,
)
if err != nil {
    return err
}
defer ctx.Close()
rewrites := ctx.LoadReport().SourceRewrites()
```

Each record includes the absolute filename, one-based line, byte offset,
rule name, optional target and exact before/after text for that pass.
A later pass can replace an earlier edit. Both remain in the report.
The pure-Go report
groups requested modules before imports. The native report uses registration
order. Compare records by file and position across engines. Both return
independent copies. Check `errors.Is(err, cambium.ErrStaleCorrection)` for a
rule that matched nothing or a corrected module that the context did not
consume. Treat a failed build as a failed upgrade.

## Reproduce the Juniper 24.4R2 checks

Use unmodified files from Juniper/yang at
`7a619c35c7d59d87fc224d96bd215aaa4e02ed25` under `24.4/24.4R2`.
The test expects these directories below the two environment variables.

| Root | Directory | Source |
|---|---|---|
| `CAMBIUM_RAW_JUNOS` | `junos` | `native/conf-and-rpcs/junos/conf/models` |
| | `common` | `native/conf-and-rpcs/common/models` |
| `CAMBIUM_RAW_JUNIPER_OC` | `models` | `openconfig/models` including augments and deviations |
| | `jti` | `native/jti/models` with `junos-yang-types` and `junos-extension` |
| | `ietf` | `third_party/ietf` from openconfig/public at `209d0b27b3a5f88a52e0bfd2f7e82dfc4d62099c` |

Run from the Go module. The test uses 32 Junos roots and 22 OpenConfig
roots. It verifies ten wildcard repairs and the
[25 reviewed targets](../../go/libyangbackend/testdata/juniper-24.4R2-deviations.txt).
The target list is test data. Applications choose their own rules.

```sh
go test -tags vendormodels ./libyangbackend -run '^TestVendorSourceCorrections$' -count=1 -v
```
