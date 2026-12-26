# Enumerating modules on the libyang backend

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
