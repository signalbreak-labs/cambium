# The libyang data tree backend

This guide covers `libyangbackend`, Cambium's **backend/data tier — optional,
requires cgo**. Where the schema-IR tier (the pure-Go `cambium`, `codegen`, and
`compat` packages) works with the *ordered schema*, this package works with
*instance data*: it parses, validates, serializes, diffs, and merges generic
`DataTree`s over a vendored, statically linked libyang + PCRE2. It exists because
full RFC 7950 semantic validation (`must`/`when` XPath, `mandatory`, leafref
instance existence) and byte-faithful generic data serialization need a complete
data engine; Cambium delegates that work to libyang and exposes it behind a
small, order-correct Go surface. This tier stays **outside** the default cgo-free
import closure, so adopting it is an explicit choice, not a default cost — see
[Tiers & the cgo boundary](../concepts/tiers-and-cgo.md).

The package godoc is the authoritative API reference; this guide is the
orientation. Every snippet below mirrors the package's own `_test.go` files
against the shared conformance fixtures.

> **godoc:** <https://pkg.go.dev/github.com/signalbreak-labs/cambium/go/libyangbackend>

## When to use this tier

Cambium ships three tiers (the full boundary treatment is in
[the overview](../overview.md) and [tiers-and-cgo](../concepts/tiers-and-cgo.md)).
Two of them handle data:

- The **experimental pure-Go `datatree` tier** (`CGO_ENABLED=0`) parses,
  serializes, and validates generic trees without any C toolchain, but its scope
  is deliberately narrower (opaque `anydata`/`anyxml` are JSON_IETF-only, no
  RPC/action/notification data, and not every XPath function is implemented) and
  its API is still moving. See
  [the pure-Go data tree guide](./data-tree-pure-go.md).
- This **libyang backend tier** is the mature, RFC-complete data engine.

Reach for `libyangbackend` when you have *data* to handle and need
production-grade correctness:

- Parse a NETCONF/RESTCONF payload (XML or JSON_IETF) into a tree.
- Run full RFC 7950 validation, including `must`/`when` XPath and leafref
  instance existence — constraints the schema-IR tier's generated `Validate()`
  (emitted by `codegen.GenerateGo`) does not cover.
- Serialize a tree back to XML, JSON, JSON_IETF, or libyang's binary LYB.
- Compute and apply diffs, or merge two trees.

If you only need the ordered schema tree, typed-struct codegen, or the
goyang-shaped projection, stay in the pure tier — it builds with
`CGO_ENABLED=0` and pulls in no C code. See
[schema introspection](./schema-introspection.md) and [codegen](./codegen.md).
For installing either tier, see [install](./install.md); for an end-to-end first
run, [quickstart](./quickstart.md).

## Build the engine first

`libyangbackend` links a vendored libyang + PCRE2 statically; there is no
dependency on a system libyang. Applications using a downloaded Go module
should follow the [consumer build instructions](install.md#from-an-application-module).
From a Cambium checkout, build the engine once before compiling or testing
against this package.

```bash
bash go/internal/libyang/build.sh
```

This runs a two-stage static CMake build of the vendored PCRE2 and libyang under
`go/internal/libyang/.build/` (gitignored). The engine SHA and CMake flags are
pinned in `/VERSIONS`. The build also applies [fixes](../../go/internal/libyang/BUILD.md)
to libyang's logging, validation and XPath evaluation, in a private copy of the
sources. Rebuild the archives after upgrading Cambium and use
`go build -a` if replacing the archives in place.

Then build and test with cgo enabled:

```bash
cd go
CGO_ENABLED=1 go test ./...
CGO_ENABLED=1 go vet ./...
```

Every file in the package carries a `//go:build cgo` constraint, so with
`CGO_ENABLED=0` the package simply drops out of the build. That is what keeps the
default schema/codegen surface cgo-free — a property machine-enforced by
`scripts/check-go-default-pure.sh`.

> **Import alias.** The package name is `libyangbackend`, but tests and examples
> import it aliased as `cambium`, because the data-tier surface mirrors the pure
> tier's names. This guide uses that alias, so `cambium.FormatXML`,
> `cambium.ParseModeDataOnly`, and `cambium.DefaultSerializeFlags()` below all
> resolve to symbols declared in this package.

```go
import cambium "github.com/signalbreak-labs/cambium/go/libyangbackend"
```

## Lifecycle and concurrency

A `Context` is a compiled YANG context. It is **build-once-then-frozen**: load
every module you need up front, then use it read-only to parse and validate data.
`NewContext()` returns an empty context; `SetSearchPath` appends a directory to
the module search path; `LoadModule` loads by name (resolving imports/includes
from the search path); `LoadModuleFromPath` loads a specific `.yang` file;
`NewData()` returns an empty in-memory tree bound to the context.

```go
ctx, err := cambium.NewContext()
if err != nil {
    return err
}
defer ctx.Close()

if err := ctx.SetSearchPath(moduleDir); err != nil {
    return err
}
if err := ctx.LoadModule("ordered-user-demo"); err != nil {
    return err
}
```

The freeze is enforced. The first data tree the context creates (a successful
`Parse`, `ParseWithValidation` or `ParseOp`, or any `NewData`) freezes it for good. After that,
`LoadModule` and `LoadModuleFromPath` return an `*Error` with `RuleCodeContext`
(`CAMBIUM_E0001`) that wraps `ErrContextFrozen`, and the schema is left
unchanged. Loading a module that augments or deviates an existing one makes
libyang recompile the schema and free the compiled nodes live trees point at, so
allowing it would crash later `Serialize` or `Validate` calls. Closing every tree
does not lift the freeze; build a new `Context` for a different module set.
Schema reads (`Schema`, `Modules`) and a failed parse do not freeze the context,
but `Module` and `SchemaNodeRef` handles taken before a later load describe the
earlier schema, so fetch them again.

```go
if err := ctx.LoadModule("late-module"); errors.Is(err, cambium.ErrContextFrozen) {
    // A tree already exists: load every module before parsing.
}
```

For large model sets, [load a batch](./batch-loading.md) to create a new
context and compile all requested modules together.
`LoadOptions.ImplementReferences` follows node references in `must` and
`when`. An identity in an XPath string literal can still need its defining
module listed explicitly. For example, include `openconfig-platform-types`
when a model compares a leaf to `'oc-platform-types:STORAGE'`.

Use [`ModuleNames()`](./schema-memory.md) to list implemented modules and
[`Constraints()`](./constraint-census.md) to inspect the checks that apply
after augments and deviations. Both return snapshots that survive closure.
Neither call freezes the context.

The concurrency contract is explicit:

- A **frozen `Context` is safe to share for reads** across goroutines — load all
  modules before any concurrent use, then never mutate the schema again.
- A **`*DataTree` is not concurrency-safe.** Do not parse into or mutate one tree
  from multiple goroutines. Give each goroutine its own tree via `Duplicate()`
  (a deep, independent copy), or serialize all access behind your own lock.
- The **FFI boundary is coarse-grained**: each `Parse`, `Serialize`, `Validate`,
  `Diff`, or `Merge` is one whole-document call into libyang, never a per-node
  chatter of C calls.

Close what you open. `Context.Close`, `DataTree.Close`, and `DataDiff.Close` free
the underlying C resources. A `DataTree` keeps its owning `Context` alive, so
close trees before (or alongside) the context.

## Parsing data

`Parse` reads a full data document; `ParseOp` reads an operation document (an
RPC, action, or notification reply).

```go
tree, err := ctx.Parse(cambium.FormatXML, cambium.ParseModeDataOnly, input)
if err != nil {
    return err
}
defer tree.Close()
```

`Format` selects the wire encoding: `FormatXML` (RFC 7950 XML), `FormatJSON` and
`FormatJSONIETF` (RFC 7951 JSON / gNMI JSON_IETF), and `FormatLYB` (libyang's
binary format).

`ParseMode` is a struct of separable options, not an enum. The common choice is
the package-level var `ParseModeDataOnly`, which parses without validating
(equivalent to `ParseMode{ParseOnly: true}`) so you can validate explicitly in a
later step. Other fields are `Strict` (reject unknown data nodes), `Opaque`
(parse unknown data as opaque nodes), `NoState`, and `LybModUpdate`. `Strict`
and `Opaque` are mutually exclusive — combining them returns `CAMBIUM_E0002`.

For operation documents, pass an `OpType` — `OpTypeRPC`, `OpTypeNotification`,
or `OpTypeReply`:

```go
op, err := ctx.ParseOp(cambium.FormatXML, cambium.OpTypeRPC, rpcXML)
```

### Parsing a subtree at an instance path

When a request supplies just one container or keyed list entry, pass its
JSON object to `ParseAt`. The following example assumes a context with the
Junos configuration, interface and dependency modules loaded.

```go
path := "/junos-conf-root:configuration/junos-conf-interfaces:interfaces/" +
    "interface[name='et-0/0/0']/unit[name='0']"
mode := cambium.ParseMode{Strict: true, NoState: true, ParseOnly: true}
tree, err := ctx.ParseAt(path, cambium.FormatJSONIETF, mode, []byte(`{}`))
if err != nil {
    return err
}
defer tree.Close()
```

The returned tree starts at `configuration` and includes both list keys.
Use module names on the first node and whenever the module changes. Quote
each key value with single or double quotes and include every key. A key
in the object must agree with its predicate after type conversion. For a
list entry, pass one object without the surrounding array or member name.
Use `Strict` to catch misspelled or accidentally wrapped members that a
permissive parse can discard.

A path predicate uses the first matching member of a union. For a key
declared as `uint8` followed by `string`, `[id='7']` matches the JSON
number `7`. The JSON string `"7"` selects the string member and conflicts
with that path. An omitted key is filled from the canonical predicate value.
For unions, canonicalization can change which member matches first. If
that produces a key mismatch, supply the original value explicitly.

At `/`, pass a complete document in any format supported by `Parse`.
Other paths accept `FormatJSON` and `FormatJSONIETF` only. Leaf values,
keyless lists, operations and XPath expressions are outside this API.
Paths cannot descend into `anydata` or `anyxml` content.
A malformed fragment or conflicting key returns `CAMBIUM_E0002`.

The example checks structure and types. With `ParseOnly` set to false,
validation runs on the entire constructed document. Missing siblings and
external leafref targets can make that document invalid. For admission
checks, apply the requested change to a copy of the current tree and
validate that candidate. A merge retains unspecified children. For a
replacement, remove the previous subtree from the copy before merging
the new value so deleted children cannot satisfy a reference. For entries
in an `ordered-by user` list, restore the original position after merging.

## Validating

Use `ParseWithValidation` to parse and validate a configuration in one engine call
and get structured diagnostics. Existing `Parse` calls keep their error behavior.

```go
tree, err := ctx.ParseWithValidation(cambium.FormatJSONIETF,
    cambium.ParseMode{Strict: true},
    cambium.ValidateMode{NoState: true, MultiError: true}, input)
if err != nil {
    var ve *cambium.ValidationErrors
    if errors.As(err, &ve) {
        for _, d := range ve.Diagnostics() {
            log.Printf("validation failed with code %s [%d]", d.Code, d.ValidationCode)
        }
    }
    return err
}
defer tree.Close()
```

`NoState` in either argument applies to both stages. `ParseOnly` conflicts with
this method. Failure returns no tree. The outer error and each available diagnostic
use `CAMBIUM_E0002` (`RuleCodeParse`). A syntax error can stop the parser early,
and operational failures may have no structured diagnostics.

Libyang can also write diagnostics to standard error. Paths and messages may
contain keys and rejected configuration values. Treat returned errors, diagnostic
fields and standard error as sensitive when logging or forwarding them.

An empty tree from `NewData()` can pass validation. For example, with
`ValidateMode{NoState: true}`, a schema with only optional configuration
leaves permits an empty tree. In that mode, a mandatory top-level
configuration leaf must still be present. Adding `Present: true` limits
validation to modules with data, so an empty tree passes even in that case.

If your application requires a nonempty tree, check for roots before
validation can add defaults. Call `tree.RootNodes()`, handle its error,
and check the result with `IsEmpty()`. When parsing and validating in a
single call, defaults may already be present in the returned tree.

To validate an already parsed or edited tree, use `Validate`. It runs full
RFC 7950 semantic validation. Use `errors.As` to recover a `*ValidationErrors`
from a validation failure and inspect the structured diagnostics.

Validation collects defaults across the selected modules, resolves
`when` dependencies, then checks references against the resulting data.
A conditional default can disappear during this process. So can a previously
validated node whose condition has become false, along with its descendants.
If a new explicit node remains under an active parent and its own condition
is false, validation fails. Inspect the diagnostic paths and codes. The first
failure can change as dependencies resolve, and even `MultiError` can stop
early if a later constraint depends on an invalid node.

When an XPath query skips over a parent, the engine waits for the conditions
of the matching nodes and of any parents in between. This applies to `//m:mode`
and to the `descendant`, `descendant-or-self`, `preceding`, and `following`
axes. While a `when` is evaluated, element steps skip the nodes it controls,
as RFC 7950 section 7.21.5 requires. A `when` written directly on a data node
still sees that node, but not its value, its children, or its other instances.
Use `must` to check a node's own value.

Conditions that wait on each other fail with an unresolved condition. Two
conditional siblings can cause this by selecting each other through `*` or
`node()`, so name the node you need. The same happens if both read the text of
their parent, as in `contains(.., 'x')`, because that text includes theirs. A
grouping used in two places can do the same if its condition uses `//` to find
a name that also occurs inside it. Give the full path instead. Unless an
earlier validation error was collected, this failure has no
`*ValidationErrors` to recover.

Validation during parsing follows the same rules. It parses the document,
then validates the result as a whole. To check an assembled candidate, parse
with `ParseOnly`, finish editing the tree, then call `Validate`.

```go
if err := tree.Validate(cambium.ValidateMode{Present: true, MultiError: true}); err != nil {
    var ve *cambium.ValidationErrors
    if errors.As(err, &ve) {
        if primary, ok := ve.Primary(); ok {
            log.Printf("first validation code %d", primary.ValidationCode)
        }
        for _, d := range ve.Diagnostics() {
            log.Printf("validation failed with code %s [%d]", d.Code, d.ValidationCode)
        }
    }
    return err
}
```

`ValidateMode` carries `NoState` (reject state data), `Present` (validate only
modules that have data), and `MultiError` (continue after recoverable errors).
Mandatory nodes in present modules are still checked. Each `Diagnostic` carries
`Message`, `DataPath`, `SchemaPath`, `ErrorType`, `ErrorAppTag`, and a
fine-grained `ValidationCode` — `ValidationMust`, `ValidationWhen`,
`ValidationMandatory`, `ValidationLeafref`, or `ValidationInvalidValue`. The
top-level `Code` on failure of standalone `Validate` is `CAMBIUM_E0003`
(`RuleCodeValidate`); see [rule-codes](../../spec/rule-codes.md).

## Serializing

`Serialize` writes one ordered walk of the tree. Element order is structural — a
single pass over libyang's `lyd_node.next/prev` sibling chain — never a map or
struct iteration, so `ordered-by user` insertion order and schema declaration
order both survive the round trip.

```go
out, err := tree.Serialize(cambium.FormatJSONIETF, cambium.DefaultSerializeFlags())
```

Use `DefaultSerializeFlags()` for the conformance-golden profile. The Go zero
value of `SerializeFlags` is **not** that default — in particular its `Siblings`
field is `false`, which serializes only the first root and its descendants. Call
`DefaultSerializeFlags()` (which sets `Siblings: true`) or set `Siblings`
explicitly. The other fields are `Shrink` (drop insignificant whitespace, and
in LYB the defaults that validation adds again), `KeepEmptyContainers`, and
`WithDefaults` — one of `WithDefaultsExplicit` (the default), `WithDefaultsTrim`,
`WithDefaultsAll`, or `WithDefaultsAllTagged`. The tags need the module
`ietf-netconf-with-defaults` in the context.

`WithDefaultsTrim` also leaves out leaves and leaf-list entries that were given
with the default value, also inside `anydata`, and with their annotations. This can
lose information: if such a leaf was the only node of a case in a choice, reading the
output gives the default case or an error, and a `must` can have another result.

You can also start from the default and adjust a field:

```go
flags := cambium.DefaultSerializeFlags()
flags.Shrink = true
flags.KeepEmptyContainers = true
out, err := tree.Serialize(cambium.FormatXML, flags)
```

`FormatLYB` serializes to libyang's compact binary format, which round-trips
through `Parse(cambium.FormatLYB, ...)` with a compatible build, except for what
`WithDefaultsTrim` leaves out. LYB does not tell a JSON string such as `"1"` in a union
from the number `1`. For a `leafref` with `require-instance false`, validation after reading
can turn one into the other if its target is the number. Only read LYB
that a compatible build wrote with the same schemas and that is not damaged:
the reader does not check it completely, and wrong data can end the process.

**Persisted LYB data depends on the build.** As in v0.8.1, libyang selects
its hash based on the available XXHash library and features. The static Go
engine now inlines the selected XXHash implementation. Hosts without
XXHash still use the built-in algorithm. These formats are incompatible.
Even on the same host, a rebuild can select a different hash if the installed
dependencies have changed. Before deploying a rebuilt engine, read a
representative stored blob with it and verify the decoded data. Keep the
original reader and blobs for rollback. To migrate between incompatible builds, pause
writes, export with the original reader to XML or JSON_IETF and validate
against the same schemas before re-encoding. Compare explicit values,
defaults, metadata and order. If writes resumed, include the latest changes
when converting back for rollback.

## Reading and mutating by path

The tree exposes a path/XPath access surface. `Get` returns a `NodeRef` at an
absolute data path (a missing path is `CAMBIUM_E0006`, `RuleCodeDataPath`);
`TryGet` returns `ok=false` instead of an error; `Exists` is the boolean form;
`Select` evaluates an XPath and returns a `NodeSet` of matches in document order,
leaving out text nodes, annotations and the document root without an error;
`RootNodes` returns the top-level data nodes in declaration order.

```go
node, err := tree.Get("/cambium-data-read-demo:top/rw-flag")
if err != nil {
    return err
}
v, ok, err := node.Value()       // typed value; (Value{}, false, nil) for non-term nodes
if err == nil && ok {
    if b, ok := v.Bool(); ok {
        _ = b
    }
}

set, err := tree.Select("/cambium-data-read-demo:top/*")
```

A `NodeRef` also offers `ValueStr` (canonical value string), `Schema` (the
compiled `SchemaNodeRef` for the node), `Children`/`Siblings` (in declaration
order), and `AsUserOrdered`. It refers to the node itself. Every change of the
tree makes earlier handles stale (`CAMBIUM_E0007`), and so does a change that
fails after it may have started. Get them again after a change.

A path is not always unique. If the key of a list is a union such as
`uint8 | string`, the entries with the number `1` and the string `"1"` both have
the path `/m:row[k='1']`. Functions that take a path, such as `Get`, `SetValue`
and `RemovePath`, read `1` as the first type of the union that accepts it, so
here they only find the entry with the number. `Select` with an expression such
as `/m:row[2]` returns a handle to any entry.

For mutation: `NewPath` creates or updates a node (a nil `value` creates an inner
container/list node, a non-nil `*string` sets a leaf/leaf-list); `SetValue`
changes an existing leaf value and reports whether it actually changed;
`RemovePath` removes and frees a subtree; `UnlinkPath` detaches a subtree and
returns it as an owned tree sharing the same context; `AddDefaults` materializes
implicit/default nodes.

```go
if _, err := tree.NewPath("/cambium-data-crud-demo:top", nil, cambium.NewPathOpts{}); err != nil {
    return err
}
counter := "5"
if _, err := tree.NewPath("/cambium-data-crud-demo:top/counter", &counter, cambium.NewPathOpts{}); err != nil {
    return err
}
if err := tree.AddDefaults(cambium.ImplicitOpts{}); err != nil {
    return err
}
```

## Comparing selected instances

Use `Slice` to compare the same part of two trees. For example, to ignore
changes to other OpenConfig NTP servers, select one server from both trees.

```go
paths := []string{"/openconfig-system:system/ntp/servers/server[address='192.0.2.10']"}
left, err := current.Slice(paths)
if err != nil {
    return err
}
defer left.Close()
right, err := desired.Slice(paths)
if err != nil {
    return err
}
defer right.Close()
// This example expects a server in the desired configuration.
if !right.Exists(paths[0]) {
    return fmt.Errorf("no desired server matches %s", paths[0])
}
diff, err := left.Diff(right, cambium.DiffOpts{})
if err != nil {
    return err
}
defer diff.Close()
```

Each selection includes the subtree, ancestors and ancestor list keys.
Overlapping selections appear once, in source order. Copies retain metadata
and the selected subtrees' default flags. A non-presence container copied
only to connect selections derives its default flag from the retained
children. Changing a slice leaves the source alone.

**Use the diff for comparison only.** If a selected instance is absent
on one side, a deletion can refer to an ancestor container or list entry
that still exists in the source. Applying that diff to the original tree
could delete unrelated entries.

Validate both full inputs before relying on an empty diff. A parse-only
tree can contain duplicate keys, and a path lookup can return just one
of those entries. A mistyped key can also select nothing on either side.
For admission, build and validate the full candidate separately.

Predicates use the first matching union member. For a key declared as
`uint16` followed by `string`, `[id='1']` selects the JSON number `1`
and misses the JSON string `"1"`, even on validated inputs. The same
rule applies to leaf-list values. Check that expected instances exist
in each slice. To compare an ambiguous key, select its parent and
inspect the typed values.

Use absolute paths with module names and quoted equality predicates for
every key at each list step. Use `[.='value']` on configuration leaf-lists.
Select the parent to include a keyless list or state leaf-list. Select
`anydata` and `anyxml` as whole nodes. Paths into their contents return
an error even when the inner names match top-level schema nodes. A missing
instance contributes nothing. A malformed path, unknown schema node or
invalid key type returns `CAMBIUM_E0006` even on an empty tree. Passing
`nil` selects nothing. The path `/` selects the whole tree.

## Ordered-by user lists (invariant I1)

`ordered-by user` lists and leaf-lists carry caller insertion order as
significant data. `UserOrderedListAt` returns a **positional-only**
`UserOrderedList` handle. It deliberately has no order-agnostic mutator — only
`InsertFirst`, `InsertLast`, `InsertBefore`, `InsertAfter`, `MoveBefore`, and
`MoveAfter` — so reordering a system-ordered node by mistake cannot even be
expressed. Asking for a handle on a *system*-ordered list fails at the boundary
with `CAMBIUM_E0005` (`RuleCodeOrderedList`).

```go
list, err := tree.UserOrderedListAt("/ordered-user-demo:config/entry[name='c']")
if err != nil {
    return err
}
// indices: 0=c, 1=a, 2=b. Move b before c -> b, c, a.
if err := list.MoveBefore(2, 0); err != nil {
    return err
}
```

The handle needs a parent node. For a list at the top level or directly in
`anydata`, moves fail with `CAMBIUM_E0005`, because it finds no entries.

For a read-only view, `NodeRef.AsUserOrdered` returns a `UserOrderedView`
(positional `Len`/`Get`/`Iter`/`FindByKey`) for user-ordered targets, and
`ok=false` with no error for system-ordered ones. This is the mechanism behind
invariant **I1**: insertion order is byte-exact across parse → tree → serialize.
The full normative text is in [ordering-invariants](../../spec/ordering-invariants.md).

## Diff, apply, and merge

`Diff` computes a `*DataDiff` describing the edits that turn one tree into
another; `DiffApply` applies a diff to a tree in place; `Merge` merges a source
tree into a destination in place. Both trees must share the same context.

```go
diff, err := base.Diff(updated, cambium.DiffOpts{})
if err != nil {
    return err
}
defer diff.Close()
if !diff.IsEmpty() {
    if err := base.DiffApply(diff); err != nil {
        return err
    }
}
```

`Diff` compares the values as the trees have them now. Validation can give a
value in a union another text, such as `1.5` for `1.50`, so validate both trees
first.

`DiffOpts` has a `Defaults` field (include default nodes in the diff). A
`*DataDiff` reports `IsEmpty`, `IsOrderedByUser`, and `Edits()` (apply-safe
document order); each `DiffEdit` exposes `Op()` (`DiffOpCreate`, `DiffOpDelete`,
`DiffOpReplace`), `Path()`, `Value()`, and `IsUserOrdered()`. A reorder of an
`ordered-by user` list has one `DiffOpReplace` edit for each entry that moves,
without a value and flagged `IsUserOrdered()`. The edits do not say where an
entry goes. Use `DiffApply` for all of them together, or send the whole list.

In the output of `DataDiff.Serialize`, `yang:key` or `yang:value` names the
entry before a new or moved one. In a union, this text stands for the value with
the first member type that accepts it. For another value with this text, such as
the number `1` beside the string `"1"`, `yang:position` also gives the position
of the entry, counted from 1. It is there for an empty value too, and it is alone
if a key has both kinds of quotes, which no predicate can express.

`DiffApply` also accepts another tree than the one the diff was made from. If the
entry at `yang:position` is not such a value there, `DiffApply` uses the first
entry that is. If there is none, it returns `CAMBIUM_E0006` (`RuleCodeDataPath`).
The diff does not name the member type, so with three or more types that accept
the text, this can be an entry of another type. For a key with both kinds of
quotes there is only the position, so the diff then needs a tree with the same
entries before it.

A diff leaves out differences between unknown nodes that `Opaque` kept, unless
they are in a new or deleted node.

When both trees supply different explicit values for the same leaf, `anydata`
or `anyxml` node, `Merge` **rejects the change before any mutation** with
`CAMBIUM_E0003` (`RuleCodeValidate`). Use the same `errors.As` pattern as for
validation. These values are different:

- In a union, the number `1` and the string `"1"`. XML does not tell them
  apart, so there the text has the first member type that accepts it. The type
  can also depend on other nodes, as with a `leafref`, and is then only known
  after validation. Two values that were written the same do not conflict if they
  can still have the same type, without validation or in other data.
- The content of `anydata` and `anyxml`, which `Merge` does not combine. An
  empty node also differs from one with content. The JSON values `null` and `{}`
  both give an empty node. The order of members is not significant, nor is that of
  the entries of a system-ordered list from a loaded module. JSON types count for
  unknown members, unless one side comes from XML or LYB, which do not have them.

An explicit value can replace an implicit default. Explicit entries of a
leaf-list replace all of its implicit ones. Implicit nodes of the source do not
replace explicit data, also not that of another case of a choice.

`Merge` does not check unknown nodes that `Opaque` kept for conflicts. A node of
the source replaces the first one with the same name in the target. It does not
combine JSON arrays: merging `["u","v"]` with itself gives `["v","v"]`.

```go
if err := dst.Merge(src, cambium.MergeOpts{}); err != nil {
    var ce *cambium.Error
    if errors.As(err, &ce) && ce.RuleCode() == cambium.RuleCodeValidate {
        // conflicting values; dst is unmodified
    }
    return err
}
```

### Validating a proposed merge

Keep the base and incoming trees in the same context. Parse the update
without validation when it refers to nodes in the base. Use a private
candidate so validation can add defaults or remove nodes without changing
either input. For an admission decision, check all implemented modules.
Leave `Present` off so the engine also evaluates requirements in modules
with no explicit data.

```go
candidate, err := base.Duplicate()
if err != nil {
    return err
}
defer candidate.Close()
if err := candidate.Merge(incoming, cambium.MergeOpts{}); err != nil {
    return err
}
return candidate.Validate(cambium.ValidateMode{NoState: true})
```

This checks an additive merge. When a bounded scan proves that the trees
share no top-level schema nodes, `Merge` can skip building a full diff.
The example still copies the base and validates the combined tree. For
replacement or deletion, first construct a base without the old object's
contribution. An additive merge retains omitted values.

Use a base known to be valid under the same validation policy. A constraint
on a base node can fail because of the incoming value. Filtering diagnostics
by the incoming subtree would hide that failure. An invalid base can also
produce unrelated errors. Comparing old and new error lists cannot prove
that a change is safe. Two failures at the same path can have different causes.

### Checking one module for diagnostics

When investigating a network instance, you can check its interface
references against the interfaces already in the candidate. On a separate
private candidate built as above, replace the last line with

```go
return candidate.ValidateModule("openconfig-network-instance",
    cambium.ValidateMode{NoState: true, MultiError: true})
```

Pass the name of the module that owns the top-level data. This checks
*all* its roots, including existing entries and augmented descendants.
It can report earlier errors under those roots. An augment-only module
has no roots to select. Unknown, unimplemented and rootless modules,
`Present`, opaque or extension nodes, operations and detached children
give operational errors. The check also scans the candidate for unevaluated
`when` conditions on nodes under other modules' roots. If it finds one, it
returns an operational error before changing the tree. This can happen with
parse-only inputs, or after a failed validation. Use full validation instead.
Conditions inside `anydata` are not part of this. The check reads such data as it is.
In data from JSON_IETF, an expression finds a node directly in `anydata` only if its name
there has the name of the module, as in `{"m:x": 1}`.
Use `errors.As` to recover `*cambium.ValidationErrors`
for data failures. Even with `MultiError`, the engine can stop early.

**Use the full check for admission.** Other roots supply their current
values. A missing default in another module can make a valid reference
fail. A stale node whose `when` has become false can make a broken
reference succeed. A constraint anchored elsewhere can also reject the
change. Running module checks in sequence does not resolve these cases.
Validation can modify the tree and invalidate node handles even on
failure. Build a fresh candidate for the full check.

To compare the checks, set `CAMBIUM_OPENCONFIG` to the
[pinned OpenConfig checkout](constraint-census.md). From `go/`, run

```sh
CGO_ENABLED=1 go test -tags vendormodels ./libyangbackend -run '^TestCandidateOpenConfigLeafrefs$' \
  -bench '^BenchmarkCandidateOpenConfig$' -benchtime=200x -benchmem -count=1
```

The benchmark reports the 99th percentile for runs of at least 100
iterations. It times duplication, merge, validation and cleanup with
preparsed inputs. It checks both a valid association and one whose
subinterface exists only on a different physical interface. Unprefixed
cases use the original `Present` baseline, `full-` checks all implemented
modules and `module-` checks only the network-instance roots.

## Round-trip worked example

This walks the full data path end to end: load a module, parse JSON, validate,
serialize to LYB, parse the LYB back, and confirm the JSON is identical. It uses
the shared `ordered-user` conformance fixture, whose `ordered-by user` list
exercises insertion-order preservation (invariant I1). The pattern mirrors
`go/libyangbackend/lyb_round_trip_test.go`.

```go
package main

import (
    "bytes"
    "errors"
    "fmt"
    "os"

    cambium "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

func run(moduleDir string, inputJSON []byte) error {
    ctx, err := cambium.NewContext()
    if err != nil {
        return err
    }
    defer ctx.Close()

    if err := ctx.SetSearchPath(moduleDir); err != nil {
        return err
    }
    if err := ctx.LoadModule("ordered-user-demo"); err != nil {
        return err
    }

    // Parse without validating, then validate explicitly.
    tree, err := ctx.Parse(cambium.FormatJSON, cambium.ParseModeDataOnly, inputJSON)
    if err != nil {
        return err
    }
    defer tree.Close()

    if err := tree.Validate(cambium.ValidateMode{}); err != nil {
        var ve *cambium.ValidationErrors
        if errors.As(err, &ve) {
            if p, ok := ve.Primary(); ok {
                return fmt.Errorf("validate: %s at %s", p.Message, p.DataPath)
            }
        }
        return err
    }

    // Serialize to LYB, then parse it back — the binary form round-trips.
    lyb, err := tree.Serialize(cambium.FormatLYB, cambium.DefaultSerializeFlags())
    if err != nil {
        return err
    }
    round, err := ctx.Parse(cambium.FormatLYB, cambium.ParseModeDataOnly, lyb)
    if err != nil {
        return err
    }
    defer round.Close()

    roundJSON, err := round.Serialize(cambium.FormatJSON, cambium.DefaultSerializeFlags())
    if err != nil {
        return err
    }
    if !bytes.Equal(bytes.TrimSpace(roundJSON), bytes.TrimSpace(inputJSON)) {
        return fmt.Errorf("round trip mismatch:\nwant %s\ngot  %s", inputJSON, roundJSON)
    }
    return nil
}

func main() {
    // conformance/fixtures/ordered-user/module + conformance/golden/ordered-user/output.json
    data, err := os.ReadFile("output.json")
    if err != nil {
        panic(err)
    }
    if err := run("module", data); err != nil {
        panic(err)
    }
}
```

Because both serializations use `DefaultSerializeFlags()` and order is a
structural property of the tree, the JSON before and after the LYB hop is
byte-for-byte identical, including the `ordered-by user` entries.

## Invariants this tier guarantees

Over real instance data, the libyang backend guarantees:

- **I1** — `ordered-by user` entry/value order is byte-exact across
  parse → tree → serialize (the positional `UserOrderedList`/`UserOrderedView`
  mechanism above).
- **I2** — schema children are exposed and serialized in effective declaration
  order; data output is canonical and deterministic, never from a map.
- **I3** — list keys are exposed and serialized first, in `key`-statement order.
- **I4** — RPC, action, and notification children appear in schema order.
- **I5** — lists and leaf-lists serialize as JSON arrays carrying I1/I2 order.

Serialization realizes all of these as a single ordered walk of libyang's
`lyd_node.next/prev` chain. I6 is exposed through the backend-tier `go/gnmi`
payload helper, which emits one atomic JSON_IETF value for the requested gNMI
path and does not own client or transport behavior. The normative statements are
in [ordering-invariants](../../spec/ordering-invariants.md).

`go/gnmi.JSONIETFAtomicUpdate` returns the helper envelope implemented in
`go/gnmi/json_ietf.go`:

```json
{
  "path": "/module:top/list",
  "encoding": "JSON_IETF",
  "value": []
}
```

`path` is Cambium's absolute data path form and must be unpredicated; pass the
list or leaf-list path itself for ordered I6 updates. `encoding` is always the
string `JSON_IETF`. `value` is the extracted JSON_IETF subtree value for that
path, so an `ordered-by user` list remains one JSON array rather than scalar
updates that would lose order.

## See also

- [Overview](../overview.md) — the order-semantics problem, the design response, and the three tiers
- [Tiers & the cgo boundary](../concepts/tiers-and-cgo.md) · [Architecture](../concepts/architecture.md)
- [Install](./install.md) · [Quickstart](./quickstart.md)
- [Pure-Go data tree](./data-tree-pure-go.md) — the experimental cgo-free data tier
- [Glossary](../glossary.md) — LYB, tiers, ordered-by user/system, and more
- [Ordering invariants](../../spec/ordering-invariants.md) · [Rule codes](../../spec/rule-codes.md)
- [Documentation index](../README.md)
