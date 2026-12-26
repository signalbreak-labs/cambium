# Limiting schema memory

## Building a pure-Go context for selected projections

For a known-valid set of YANG modules, `BuildForSchemaPaths` can avoid
expanding unrelated branches. Start with a fresh `cambium.ContextBuilder`
and configure search paths as for a normal build. Pass the **complete**
list of module names you would implement with `LoadModule(name, nil, nil)`,
in the same order. Use the ordinary build when you need a specific
revision or feature list as an argument to an individual load. Include the origin and all modules contributing augments, identities
or deviations. Keep the sources unchanged during the call.

For example, given a builder configured for Junos and a slice named
`candidates` containing the configuration module names, project NTP from
the module that owns the configuration container.

```go
paths := []string{"/jc:configuration/jc-system:system/jc-system:ntp"}
ctx, err := builder.BuildForSchemaPaths("junos-conf-root", candidates, paths)
if err != nil {
    return err
}
defer ctx.Close()
root, err := ctx.Schema("junos-conf-root")
if err != nil {
    return err
}
projection, err := cambium.ProjectSchemaPaths(root, paths, cambium.DefaultProjectionOptions())
if err != nil {
    return err
}
fmt.Println(len(projection.Roots))
```

The build reads declarations for all candidates. It can skip compilation
of independent modules that only augment sibling branches. Imports and
registered sources are retained. The builder keeps all candidates for
deviations, XPath constraints, leafrefs, instance identifiers, submodules,
`if-feature` or multiple revisions of one module. It also keeps all of them
with `RefImplemented`, non-strict validation, load warnings or additions
to the search path during loading.
Inspect `ctx.LoadReport().RequestedModules` to see which candidates remain.
A successful call freezes the builder. Resolve targets with
`ProjectSchemaPaths` to catch validly spelled paths that do not exist.

**Limit the context to those projections.** Other selections and the
children of ancestors may silently omit nodes. Skipped modules do not get
full semantic validation. For a new model set, general traversal or data
validation, load every candidate and call `Build` normally.

### Measuring the Junos projection

On Linux, prepare the Juniper 24.4R2 corpus described in
[`junos_memory_linux_test.go`](../../go/cambium/junos_memory_linux_test.go).
Run the following commands from `go/`. Each measurement starts in a fresh
process so the peak resident memory is specific to that build.

```sh
export CAMBIUM_JUNOS=/path/to/bundle CGO_ENABLED=0 GOMAXPROCS=8
go test -count=1 -v -tags vendormodels ./cambium -run '^TestGoMirrorBudget$'
go test -count=1 -v -tags vendormodels ./cambium -run '^TestSelectiveGoMirrorBudget$'
```

Both tests check the same four ordered projections. The selective test
also checks that only the root and system modules are implemented and
that peak memory stays within 512 MB. Build time is reported separately
because it varies with host load.

## Enumerating modules on the libyang backend

Use `libyangbackend.Context.ModuleNames()` to list the implemented YANG modules
in a loaded context. It copies their names from libyang in the same order as
`Modules()`. The Go allocation scales with the number and length of the names.
An import-only module is omitted until it becomes implemented.

```go
names := ctx.ModuleNames()
ctx.Close()
for _, name := range names {
	fmt.Println(name)
}
```

Each call returns a caller-owned snapshot. You can sort or edit the slice, and
its strings remain valid across later module loads and context closure.

Use `Schema(module)` or `Modules()` when you need rich schema handles. Their
first call currently builds a Go mirror of the whole loaded forest. Augmented
nodes appear beneath their target. For example, Junos system configuration
is under `junos-conf-root`'s `configuration` container, with
`junos-conf-system` as its defining module.
