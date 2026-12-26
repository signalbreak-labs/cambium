# Loading vendor revision histories

The pure-Go builder rejects repeated revision dates and dates outside
newest-first order by default. If a model set needs either exception, configure
`RevisionPolicy` before registering sources or loading modules. Both flags apply
to modules and included submodules, including transitive dependencies.
The source catalog checks for duplicate dates at registration. The loader
checks both duplicates and declaration order when it loads a source.

```go
builder, err := cambium.NewContextBuilder(cambium.ContextFlags{})
if err != nil {
	return err
}
if err := builder.SetRevisionPolicy(cambium.RevisionPolicy{
	AllowDuplicateDates:  true,
	AllowOutOfOrderDates: true,
}); err != nil {
	return err
}
```

Enable the flags independently. In the Juniper 24.4R2 OpenConfig bundle,
`openconfig-bgp-types` declares `2018-03-20` twice. Including the
`jnx-openconfig-dev` root also brings in `jnx-aug-openconfig-ni`, whose dates
appear outside newest-first order. This 22-root build needs both flags.

After `Build`, inspect `ctx.LoadReport().Warnings`. A revision warning names the
module or submodule and date. Its `Source` points to the offending declaration,
and `Related[0]` points to the earlier declaration. `Module.Revisions()` retains
each entry in declaration order, including its metadata. `Module.Revision()`
returns the newest date. In strict mode, a filename revision used in search
must match the newest date, and import and include revision pins stay exact.

## Run the 24.4R2 regression

Set `CAMBIUM_JUNIPER_OC` to the prepared OpenConfig bundle with `models`,
`ietf`, and `jti` directories and the [deviation fixes](https://github.com/signalbreak-labs/cambium/issues/63). Set
`CAMBIUM_JUNOS` to the [normalized native bundle](https://github.com/signalbreak-labs/cambium/issues/64) with `junos` and `common`
directories. The native regression loads all 32 configuration modules using
the default revision policy. Both regressions compare the ordered schema
projection and load warnings with vendor-compatible mode.

```sh
cd go
go test ./cambium -run '^TestStrictParityVendorBundles$' -tags vendormodels -count=1 -v
```
