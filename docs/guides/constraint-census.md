# Inspect compiled constraints

Use the optional libyang backend to inspect the restrictions that apply after
features, grouping expansion, augments and deviations. Load all models,
including modules that amend the tree, before taking a snapshot.

```go
set, err := ctx.Constraints("openconfig-network-instance")
if err != nil {
    return err
}
for r := range set.Iter() {
    if r.Scope == libyangbackend.ScopeExternal || r.Scope == libyangbackend.ScopeUnknown {
        fmt.Println(r.SchemaPath, r.Kind, r.Expression, r.TargetPath)
    }
}
fmt.Println(set.Census())
```

With no arguments the scan includes every implemented module, including
libyang's built-ins. A filter selects **defining module names**. For example,
an augmenting module owns the nodes it adds to another module's tree. To
inventory all constraints below a path, scan all modules and select the
relevant node paths. An unknown or import-only module returns an error.

The scan walks the compiled schema, including operations and notifications,
without building the Go schema mirror. Extension-defined trees are outside
this walk. The result owns copies of its strings
and remains usable after another load or context closure. Schema paths use
libyang's log format, with module names on namespace changes and explicit
choice and case nodes. Expressions retain YANG prefixes. A leafref also
includes the resolved schema target and its require-instance setting, even
when it is one member of a union.

## Interpreting scope

Scope is relative to the node carrying a restriction. An expression on a
leaf that reads a sibling crosses that boundary, even if both share the
same container.

- `ScopeExternal` indicates an outside schema dependency, a different
  evaluation context for an inherited when, or a leafref.
- `ScopeLocal` indicates that libyang identified only local schema nodes
  and the expression passed a conservative check for nonlocal navigation.
- `ScopeUnknown` covers unresolved analysis and potentially nonlocal
  selection such as an absolute path back into the same list.
- Mandatory and cardinality constraints have empty scope.

Keep surrounding data for external and unknown references. Locality alone
cannot establish that a partial document will validate. Ancestor constraints,
keys, uniqueness, defaults, and inbound references can still affect it.
Use full validation for an admission decision.

## Reproduce the vendor census

From the Go module directory, set `CAMBIUM_JUNOS` to a directory containing
`junos/` and `common/` with the [normalized Junos 24.4R2 models](https://github.com/signalbreak-labs/cambium/issues/64)
from Juniper/yang at `7a619c35`. Set `CAMBIUM_OPENCONFIG` to an openconfig/public
checkout at `209d0b27b3a5f88a52e0bfd2f7e82dfc4d62099c`. After building the
native backend, run

```sh
go test -tags vendormodels ./libyangbackend -run TestConstraintCensus -count=1 -v
```

The 32 Junos configuration modules have eight effective mandatory checks and
2,332 finite maxima. `DistinctCensus()` groups occurrences by parsed node,
constraint kind, slot and restriction value, yielding four mandatory checks
and 834 maxima. This measures reuse among compiled nodes. Unused groupings
and disabled nodes contribute nothing. If a deviation deletes an earlier
must, a later must may move to a different slot and count separately.

At this revision, network-instance, interfaces, system and ACL contribute
372 when checks, 790 leafrefs, 14 mandatory checks and zero must checks.
The test also loads
`openconfig-bgp-policy`, whose augments add four must checks, then verifies
that all 811 leafrefs in the five-module selection have resolved targets.
