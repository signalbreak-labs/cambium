# Pure-Go data tree (experimental)

> **Experimental — primary active data-tier focus.** All new data-tier
> development targets `datatree` while the cgo
> [libyang backend](data-tree-libyang.md) is **deprecated (frozen)** pending
> removal at parity ([ADR 0007](../adr/0007-deprecate-libyangbackend-focus-datatree.md)).
> `datatree` is still under active development: its public API is still evolving
> as it moves through the roadmap toward full parity, and its feature scope is
> still narrower than the frozen backend. **Do not depend on its API in
> production yet.** Status and milestones are tracked in the
> [roadmap](../contributing/roadmap.md).

The `datatree` package is a generic data tree for YANG instance data that needs
**no libyang and no cgo**. It parses a document against a Cambium schema into an
ordered tree and serializes it back in effective schema declaration order, so you
can round-trip and validate generic data while staying in the pure-Go,
`CGO_ENABLED=0` world the schema tier already lives in. It is the long-term goal —
a complete data tier with the same portability as the schema tier — under
construction. The API reference is the package godoc on
[pkg.go.dev](https://pkg.go.dev/github.com/signalbreak-labs/cambium/go/datatree).

## When to use it

Reach for `datatree` when you want generic data parse/serialize/validate without a
C toolchain, you can tolerate an unstable API, and your models stay inside its
supported scope (below). When you need production-grade, RFC-complete validation — or the remaining edge
cases below — use the [libyang backend](data-tree-libyang.md) instead. The
[tiers & cgo boundary](../concepts/tiers-and-cgo.md) page lays out the trade-off.

## Parsing and serializing

`datatree.Parse(module, format, data)` decodes a document against a schema `Module`
(obtained from a frozen `Context`) into a `*Tree`. `(*Tree).Serialize(format)`
encodes it back. Both accept `FormatJSONIETF` (RFC 7951) and `FormatXML`. Output
order comes from the schema, not the input — members can arrive in any order and
come out in declaration order, keys first. List entries and leaf-list values
follow `ordered-by`: `ordered-by user` keeps the input order exactly (I1), and
`ordered-by system` configuration data comes out in the canonical order the
libyang backend uses (I2) — see [Values and canonical order](#values-and-canonical-order).

```go
const src = `module dt {
  namespace "urn:dt";
  prefix dt;
  container c {
    leaf z { type string; }
    leaf a { type string; }
  }
}`

b, err := cambium.NewContextBuilder(cambium.ContextFlags{})
if err != nil {
	panic(err)
}
if err := b.LoadModuleStr(src); err != nil {
	panic(err)
}
ctx, err := b.Build()
if err != nil {
	panic(err)
}
mod, err := ctx.Schema("dt")
if err != nil {
	panic(err)
}

// Input members are out of schema order; the tree normalizes them to z, a.
tree, err := datatree.Parse(mod, datatree.FormatJSONIETF, []byte(`{"dt:c":{"a":"1","z":"2"}}`))
if err != nil {
	panic(err)
}

roots := tree.RootNodes()
for _, child := range roots[0].Children() {
	fmt.Println(child.Name())
}
// z
// a
```

This program runs as a doc-test in `go/datatree/example_test.go`, so it stays in
sync with the API. To cross formats, parse one format and serialize another —
`Parse(mod, FormatXML, ...)` then `Serialize(FormatJSONIETF)` round-trips XML to
JSON_IETF.

`(*Tree).SerializeWithOptions(format, opts)` supports non-mutating RFC 6243
with-defaults output modes via `SerializeOptions{WithDefaults: mode}`:
`WithDefaultsExplicit` (keeps explicit nodes and applied `config false` state
defaults), `WithDefaultsTrim` (omits non-key leaves and leaf-list elements
matching settled schema defaults and drops empty unannotated non-presence
containers), `WithDefaultsReportAll` (includes active schema defaults), and
`WithDefaultsReportAllTagged` (adds `ietf-netconf-with-defaults:default`
tags when `ietf-netconf-with-defaults` is present).

`datatree.ParseOp(module, format, opType, data)` and
`datatree.ParseOpModules(modules, format, opType, data)` decode RPC inputs
(`OpTypeRPC`), RPC/action replies (`OpTypeReply`), and top-level or nested
notifications (`OpTypeNotification`), including YANG 1.1 `<action
xmlns="urn:ietf:params:xml:ns:yang:1">` XML envelopes. Output preserves
effective schema declaration order (invariant I4), enforces strict input/output
separation, and scopes `Validate` and `ApplyDefaults` to the operation payload
while still validating enclosing list keys and resolving XPath references into
enclosing ancestors.

### Documents from several modules

`Parse` binds one module: a top-level node of any other module is an error.
`datatree.ParseModules(modules, format, data)` binds several, so a JSON_IETF
object with members `"a:x"` and `"b:y"`, or XML siblings in different namespaces,
parse into one tree. Pass `ctx.Modules()` (every implemented module) to accept
what the libyang backend accepts for a tree parsed against that context:

```go
tree, err := datatree.ParseModules(ctx.Modules(), datatree.FormatJSONIETF,
	[]byte(`{"ex-ref:bound-if":"eth0","ex-base:interface":[{"name":"eth0"}]}`))
```

Top-level nodes come out grouped by module, modules in bytewise name order, each
module's nodes in schema declaration order — the order libyang gives them,
whatever the input order or the order of the modules passed (above, `ex-base`'s
`interface` before `ex-ref`'s `bound-if`). Below the top level nothing changes.
The bound modules are the tree's schema: `Validate` checks the top-level
constraints of every one of them, including a module with no data in the document
(a missing mandatory top-level leaf is reported, as libyang reports it), and
resolves leafref paths and `must`/`when` expressions across modules;
`ApplyDefaults` fills the top-level defaults of every bound module. The full
program is `ExampleParseModules` in `go/datatree/example_test.go`.

## Reading and navigating

A parsed `*Tree` exposes its data as ordered `Node` values:

- `RootNodes() []Node` — the top-level nodes in schema order (grouped by
  module in name order when they come from several modules).
- `Find(path) (Node, bool)` — a slash-path lookup.
- On a `Node`: `Name()`, `Module()`, the kind predicates (`IsLeaf()`,
  `IsLeafList()`, `IsContainer()`, `IsList()`, `IsAnyData()`, `IsAnyXML()`,
  `IsRPC()`, `IsAction()`, `IsNotification()`), `Value()` / `Values()` for
  format-neutral typed values (`ValueKind`, `Decimal64`, `Equal`,
  `CanonicalString`), `LeafValue()` / `LeafListValues()` for canonical JSON_IETF
  token strings, `AnyValue()` for opaque content, `Annotations()` /
  `LeafListAnnotations()` / `EntryAnnotations()` for defensive copies of RFC
  7952 metadata annotations, `Children()` for a container or operation node's
  ordered children, and `Entries()` for a list's entries (each with keys first).

For path-addressed navigation and mutation, `*Tree` also exposes the
generation-checked handle and mutable tree API:

- Construction & cloning: `New(module)`, `NewModules(modules)`, `Duplicate()`
  (deep copy including opaque subtrees and isolated schema lookup caches), and
  `AddDefaults(ImplicitOpts{NoState})` (materializing active defaults and
  non-presence containers needed to hold them).
- Handles & queries: `RootRefs()`, `Get(path)`, `TryGet(path)`, `Exists(path)`,
  `Select(xpath)` (XPath 1.0 over module-name qualifiers in document order, I5),
  and `Slice(paths)` (copying exact selected subtrees, ancestor chains, keys,
  annotations, and default flags without mutating the source). `NodeRef` carries
  a tree generation counter and returns `cambium.RuleCodeStale` (`CAMBIUM_E0007`)
  after any mutating call; invalid or missing paths return
  `cambium.RuleCodeDataPath` (`CAMBIUM_E0006`).
- Path-addressed CRUD: `NewPath(path, value, NewPathOpts{Update})`,
  `SetValue(path, value)` (returning `false, nil` on a no-op without advancing
  the generation), `RemovePath(path)`, and `UnlinkPath(path)`. All mutations
  keep schema declaration order (I2) and keys-first list order (I3), reject
  list-key edits/removals with `CAMBIUM_E0006`, and validate before mutating.
- Positional `ordered-by user` handles (I1): `NodeRef.AsUserOrdered()` returns
  a read-only `UserOrderedView` (`Len`, `IsEmpty`, `Get`, `Iter`, `FindByKey`),
  while `UserOrderedListAt(path)` and `UserOrderedLeafListAt(path)` expose
  positional-only mutators (`InsertFirst`, `InsertLast`, `InsertBefore`,
  `InsertAfter`, `MoveBefore`, `MoveAfter`, `Remove`). System-ordered targets
  and invalid inserts return `cambium.RuleCodeOrderedList` (`CAMBIUM_E0005`).
- Diff, apply & merge (I6): `Diff(other, DiffOpts{Defaults})`,
  `DiffApply(diff)` (transactional), `DataDiff.Serialize(format)`, and
  `Merge(source, MergeOpts{})` (returning `cambium.RuleCodeValidate` /
  `CAMBIUM_E0003` before mutating on conflicting explicit values while
  preserving user-ordered order). Pure-Go atomic gNMI updates live in
  `go/gnmi.JSONIETFAtomicUpdateTree(tree, path, opts)`.

## Values and canonical order

Leaf values are held in their canonical form, as libyang stores them, whichever
format and lexical form they arrive in: decimal64 `45.50` becomes `45.5` (and `0`
becomes `0.0`), integers lose signs and leading zeros (`"+007"` is `"7"`), bits are
listed in position order, and an identityref naming one of the leaf's own
module's identities drops its module qualifier (RFC 7951 §6.8). In a union, an identityref or instance-identifier can have another form, so
that it is read as the same member type again (see [unions](#unions)).
`Value()` and `Values()` return format-neutral typed `Value` structs
(`ValueKind`, `Decimal64`, `Int8`..`Int64`, `Uint8`..`Uint64`, `Bool`, `Empty`,
`Str`, `Binary`, `Enum`, `Bits`, `Identityref`, `Identity`,
`InstanceIdentifier`, `CanonicalString`, `Equal`). `LeafValue()` and
`LeafListValues()` encode those values as canonical JSON_IETF tokens (matching
libyang's JSON control-character escaping: `\"`, `\\`, `\r`, `\t`, uppercase
`\u00XX` for other ASCII controls and DEL, and literal UTF-8). A value that is
invalid for its type is returned with `Kind() == ValueKindNone` and
`IsValid() == false`, keeping its original input so `Validate` reports it.
Integer and decimal64 text longer than 256 characters is rejected as invalid
before any numeric parsing.

Values that name other modules convert at the format boundary:

- **identityref** — in XML, a prefix resolves against the `xmlns` declarations in
  scope on the element (an unprefixed value against the default namespace), never
  the schema's import prefixes. On output a foreign identity is written with its
  module's own prefix, declared on the element: `<type xmlns="urn:a"
  xmlns:ianaift="urn:…:iana-if-type">ianaift:ethernetCsmacd</type>`.
- **instance-identifier** — held in canonical JSON_IETF form
  (`/mod:top/list[key='v']`, module names only where the module changes). XML
  input prefixes are resolved in scope and output qualifies every node with its
  module's prefix, declared on the element. If two modules in one path have the same
  prefix, the second one gets a number after it. A path that does not resolve against
  the schema is kept as written.

`ordered-by system` lists and leaf-lists are sorted when parsed, so navigation,
validation, and both output formats see the same canonical order: leaf-list values
by value, list entries by their key values in `key` order, each compared by type
the way libyang does (numbers numerically, strings and identity names bytewise,
enums by assigned value, bits by position, binary by decoded length then bytes, and
in a union the later member types first). As in libyang, state data and keyless
lists keep their input order. Derived types that libyang orders or canonicalizes
through a dedicated plugin (such as the `ietf-inet-types` address types) are
treated here as their base type, so an IPv6 address, for example, is compared and
printed as the string it was written as.

## Validation and defaults

**A nil result covers only the checks that ran.** Under default options,
`Validate` silently skips constructs outside its supported subset (such as
XPath variables `$x`, expressions requiring opaque `anydata`/`anyxml` content,
unresolved external-module `instance-identifier` targets, and unenforced
vendor-compatible string patterns recorded in
`cambium.ResolvedString.Unenforced`). Callers cannot distinguish a skip from a
pass through the zero-value options; pass
`ValidationOptions{StrictValidation: true}` to return an error wrapping
`ErrUnsupportedValidation` instead. A device-specific pattern may prevent schema
loading or behave differently on the device; verify those patterns separately.

- `(*Tree).Validate() error` checks value types, mandatory leaves and choices,
  cardinality (`min`/`max-elements`), choice/case exclusivity, leaf-list value
  uniqueness, list-key and `unique`-statement uniqueness, leafref instance
  existence (leaves and leaf-lists), and `must`/`when` constraints over a
  growing XPath subset. Ordinary violations return a `*ValidationError`. Matcher
  operational failures return their wrapped typed cause, optionally joined with
  violations already found.
- `Validate()` and `ValidateWithOptions(ValidationOptions{})` now check
  list-key predicates such as `/m:user[m:name=current()/../m:sel]/m:alias` and
  `deref()` leafref paths by default (`LeafRefPredicates` is retained as a
  compatibility field). A missing match is an ordinary `*ValidationError`. If
  the path cannot be evaluated, the method returns an evaluation error with the
  path, including cyclic target chains retained by vendor-compatible schema
  loading. An evaluation error stops validation before the `must`/`when` pass
  and carries any ordinary violations already found. A leafref with
  `require-instance false` needs no target.
  `ValidationOptions{StrictValidation: true}` returns an error wrapping
  `ErrUnsupportedValidation` instead of silently skipping an unsupported XPath
  expression, leafref path, unresolved external-module `instance-identifier`, or
  unenforced string pattern.
  List entries and leaf-list elements are indexed by key and leaf value across
  leafref, `instance-identifier`, `deref()`, and XPath equality predicates, so
  lookup time grows with the number of references and rows rather than with the
  product of both.
- `(*Tree).ApplyDefaults() error` fills absent leaves and leaf-lists with their schema
  defaults inside the data that is present. On error, the original tree (including
  nested values and ordering) is unchanged. Values in the data stay, but a default can
  change the member type of a value in a [union](#unions), and so its canonical form.
  The `when` of a default sees the other defaults, and each default in the result
  satisfies its own. A second call changes nothing: it decides again about the defaults
  that the first one has added.

  §7.21.5 does not allow conditions that depend on each other in a circle. If none of
  them can be decided before another one, `ApplyDefaults` adds none of their defaults,
  nor one whose condition needs to know about them. This also holds if they agree, as in
  two leaves with a default that each exist `when` the other one does. A condition such as
  `"../on or ../b"` does not need to know about `b` if the data has `on`. A leaf that is not
  decided yet can count as one that a predicate selects, even if it could never do so. So
  `"count(../*[x or y]) = 1"` needs to know about all the leaves beside it that it can see. A
  predicate that is only a relative path of child names, such as `[x]`, never selects a leaf,
  so `"count(../*[x]) = 1"` does not.

  `Validate` does not add defaults, so data that was valid before can violate a
  constraint with them, for example a leaf with `when "not(../a)"` if `a` has a default.

Always check the result:

```go
if err := tree.ApplyDefaults(); err != nil {
    return err
}
```

This experimental method previously returned no value. Ordinary Go call
statements remain legal but would discard the error; method values typed `func()`
and interfaces declaring `ApplyDefaults()` require migration to the new signature.
String patterns and XPath `re-match` use the shared bounded XSD matcher, including
large and leading-zero counts. A resource or configuration failure preserves its
`yangpattern` error cause through `errors.As`; it cannot select a later union arm,
become an inverted success, or silently omit a default. Parsing returns the same
errors. Canonical sorting and serialization do not match patterns: they use the
union member that parsing has found.

Within the supported subset, validation applies the following RFC 7950 rules.

- **choice / case** (§7.9) — at most one case of a choice may have data, a
  mandatory choice needs one, and only the case whose data exists is validated:
  a mandatory leaf or `min-elements` list in another case does not apply. Nested
  choices follow the same rule inside the selected case. An empty non-presence
  container does not select its case.
- **Non-presence containers** (§7.5.1) exist whenever their parent does, so the
  constraints below an absent one still apply: a mandatory leaf under it is
  reported. An absent presence container, a false `when`, or a case that is not
  selected switches that off.
- **`unique`** (§7.8.3) compares the referenced leaves, including leaves with a
  default value in use, across the list entries in which all of them have a
  value; entries missing one are not constrained.
- **Leaf-list duplicates** are an error in configuration data only; state
  (`config false`) leaf-lists may repeat a value (§7.7.1).
- **decimal64** values must fit the type's implicit range: an int64 scaled by
  10^`fraction-digits` (§9.3.4).
- **Comparisons** — leaf-list and `unique` duplicates and leafref targets —
  compare canonical values, so `"01"` equals `"1"` and an identityref names the
  same identity with or without its module (`"one"` in its own module's leaf,
  `"m:one"` elsewhere).
- **Unions** (§9.12) — see [below](#unions).
- **instance-identifier** (§9.13) — a value must have the form that the encoding
  demands, also with `require-instance false`. In JSON_IETF, the first name and each
  name in another module than its parent has a module name, and no other name has one,
  not even a key (RFC 7951 §6.11). In XML, each name has a prefix of the document
  (§9.13.2). The schema must have the node. A list needs all of its keys once, and a
  configuration leaf-list its value. A position such as `[1]` is only for state data
  and lists without keys. Like libyang, `datatree` also accepts white space between
  the parts, a number without quotes, and a position for state data with keys. The
  value of a key must be valid for its type, and white space in it counts, except for
  integers and `bits`.
- **`require-instance`** (§9.13) — the check is skipped if the value names a module that
  neither the tree nor an import has. Like libyang, and unlike §9.13, a configuration
  leaf may refer to state data. Its `must` and `when` still do not see that data.
- **Names in comparisons** (§6.4.1, §9.10.3) — in `../if:type = 'ianaift:lag'`, the
  prefix in the string is one of the module or submodule that the expression is written
  in, not of the document. The same holds for a comparison with an
  instance-identifier, and for both types inside a union. The name of an import is no
  prefix.
- **The text of an identityref** (§9.10.3) — it has the prefix that the module of the
  expression uses, so `string(../if:type)` is `ianaift:lag`. Everything other than a literal is
  compared with this text: a leaf of type `string` with the text `ianaift:lag` is equal to that
  identity, and so is `concat('ianaift:', ../name)` if the name is `lag`. A literal
  need not have a prefix for an identity of the own module, but such a string does.
  `string()` with only a literal in it is a literal, too. The text node of the leaf, as in
  `../if:type/node()`, is no identity: it is compared by its characters with a literal as well.
  The native backend gives the same results. If the expression does not import the module of
  the identity, the name of the module is in place of the prefix.
- **The text of an instance-identifier** — the RFC does not say what it is in an expression. A
  string with the unchanged text of one node is compared like the node itself. In a string that
  is put together from more, a name can have two meanings. A comparison is skipped if they do
  not give the same result:
  - The text of the node can have prefixes or names of modules. `concat(../ii, '-1')` can be
    equal to `'/p:id-1'` or to `'/module:id-1'`, but not to `'-1'`. If `substring()`
    cuts such a text, a comparison is always skipped, also if nothing is left of it. So is
    an expression that depends on whether something is left, as in `boolean()`.
  - A prefix from another node can be one, or the name of a module, as in
    `concat('/', ../prefix, ':id')`. A prefix that the expression has itself, as in
    `concat('/p:', ../name)`, has only one meaning.

  The second argument of `derived-from()` and `derived-from-or-self()` can also be an
  identityref node, which stands for its identity. In any other string, the prefix is one of
  the module that the expression is written in, also if the string is the text of a node
  (§10.4.1). A name without a prefix belongs to that module.
- **`when` on a data node** (§7.21.5) is evaluated with a dummy node, which has
  no value and no children, in place of all instances of that node, also of those
  below other parents. The dummy is there also if the node is absent, so
  `count(../x) = 0` on `x` itself is false. The `when` of a `uses`, `augment`,
  `choice`, or `case` applies to all nodes below it, also at the top level.
- **State data in constraints** (§6.4.1) — a `must` or `when` on configuration data
  does not see `config false` nodes. One on a `config false` node sees everything.
  For a `when` that several nodes depend on, the topmost of them decides, which can be
  a `choice` or `case`. The shorthand for a `case` makes no difference.

Defaults are in use as RFC 7950 §7.6.1 and §7.9.3 define: in a choice, only in
the case whose data exists or, when no case has data, in the default case
(recursively through nested choices). `ordered-by system` leaf-list defaults are
put in canonical order. `Validate` evaluates `must`, `when`, `leafref`, and
`instance-identifier` checks against active default values and active absent
non-presence containers without mutating the tree (and resolves default value
prefixes in the defining module or submodule).

### Unions

A value belongs to the first member type that accepts it as it is written. Two values
with the same canonical text but different member types are different, for duplicates,
list keys, `unique`, and the keys in an instance-identifier. A leafref compares only the
canonical text, like libyang. Text such as `/var/log` is an instance-identifier only if
it is a valid one for the encoding and the schema.

A `leafref` or `instance-identifier` member with `require-instance true` accepts a value
only if the tree has the node, also where the path of the leafref has predicates. If it
does not, the next member type is tried, and a value that no member accepts is an error.
`Parse`, `ApplyDefaults`, and `Validate` each decide this again from the text as it was
written, so a default can change the member of a value. The order of the nodes makes no
difference. If a path cannot be evaluated or names a module that is not known, the node
is taken to exist. The same holds if the values of some unions depend on each other in a
circle, and no other node decides. What only depends on such a circle is decided after it.

If a leafref that needs an instance refers to a leaf with a union, the value has the same
member type as in that leaf. With `require-instance false`, it has the first one that accepts
it. A leafref in a union accepts the value only if the tree has such a leaf with one of the
types that the text can have. Like in libyang, it makes no difference whether the reference of
that leaf is valid itself. Values are the same if their canonical text is. So if the text of
the reference is an identity or path, it is one also if that leaf has a string with this text.

A key in an instance-identifier means what it would mean in the entry that the path
selects, or in a new entry if there is none. The output, comparisons, and duplicates use
that meaning. With a decimal `2.5` in the entry, the path `/m:l[k='2.50']` is written as
`/m:l[k='2.5']`. libyang 5.4.9 always writes the first member type that the text of the
key can have, so its output can name another entry when it is read again.

The canonical text does not always tell the member type. With a string of the pattern
`up active` before a type `bits`, the bits `active up` are written as `up active`, which
is the string when it is read again. libyang does the same. In XML, neither do `true` and
`7`, which can be a boolean, a number, or a string. Only an identity or an
instance-identifier can have another form with the same meaning: with or without the
module name, also for each key of a path, with another prefix in XML, such as `m1` to `m9`
for `m`, or as it was written. If the usual one would be read as another member type, or
would change the order of an `ordered-by system` list or leaf-list, the output has the first
of these that does not. In a path, there is one choice for each of the first six keys and one
for all others, and in XML all names of a module have the same prefix.

A string in the key of a path has no such choice. If the key has a union with an identityref
before the string, and the XML output declares a prefix for the path with which the string
names an identity of that type, it can become this identity when the output is read again. An
example is `q:up`, if the module with the prefix `q` has such an identity `up`. The path then
names another entry, or none.

Paths with the same predicates in another order, such as `[a='1'][b='2']` and
`[b='2'][a='1']`, are different values, like in libyang.

The canonical order of an `ordered-by system` list uses the first member type that
accepts the text, whether or not the tree has the node, like libyang.

## Supported scope and limitations

This is the experimental part. `datatree` currently handles containers, leaves,
leaf-lists, lists, opaque `anydata`/`anyxml` values across both JSON_IETF and
XML (including XML namespaces, attributes, mixed `anyxml` content, and
cross-format conversion where representable), RFC 7952 metadata annotations (stored
structurally on nodes, per leaf-list element, and per list entry, including
typed values and the XPath `@`/`attribute::` axis), RFC 6243 with-defaults
serialization modes (`SerializeWithOptions`), and RPC, action, and
notification operations, in documents of one module or several, with the
validation above,
and it preserves ordering invariants I1/I2/I3/I4/I5/I6 over what it supports,
including the canonical order of `ordered-by system` data, libyang's order
for top-level nodes of several modules, positional `ordered-by user` handles,
atomic user-ordered diffs, and pure-Go gNMI JSON_IETF updates. It does **not** yet handle:

- Unrepresentable cross-format opaque `anydata`/`anyxml` conversions (bare or
  nested JSON arrays to XML, unknown module qualifiers to XML, mixed `anyxml`
  XML content to JSON_IETF, XML attributes to JSON_IETF, or unknown XML
  namespaces to JSON_IETF). These return an explicit error rather than dropping
  data.
- Cross-format conversion of an instance-identifier that names a module which is not
  known. It is written with the names that it had, which mean nothing in the other format.
- The full XPath language — the engine implements XPath 1.0 (all 13 axes,
  node-type tests, module wildcards `m:*`, filter predicates such as
  `(//m:x)[1]`, and the core function library including `name`,
  `namespace-uri`, `normalize-space`, `translate`, `substring-before`,
  `substring-after`, `lang`, and `id`) plus the YANG 1.1 functions `current`,
  `deref`, `enum-value`, `re-match`, `bit-is-set`, `derived-from`, and
  `derived-from-or-self`. It skips an expression that needs anything outside
  that subset (or wraps `ErrUnsupportedValidation` under `StrictValidation`)
  rather than mis-evaluating it. Specifically, it does not yet support:
  - XPath variables (`$x`); `id()` and `lang()` always return an empty node-set
    and `false`, respectively;
  - the string-value and the children of an `anydata` or `anyxml` node that is not
    empty. A test for the node itself works, such as `../m:any`. A path such as
    `//m:x` needs the content only if that has a member `x` of that module, or of
    a module that the content does not tell. Even then, a node outside of the content
    is enough for a result that no other node can change: `//m:x = 'a'` is true if one
    is equal, but `count(//m:x)` is skipped. A result that needs only the first node, such
    as `string(//m:x)`, does not depend on content that comes after that node;
  - a comparison of two instance-identifiers that do not resolve against the schema,
    because they name a module that is not known, if they may be two forms of one
    path. The types of the keys are then not known, so `[k='1']` and `[k='01']` may
    be the same or not. The same holds for two such paths in XML that have different
    prefixes, or that use one prefix for two modules.

  Unsupported leafref paths return an evaluation error (or wrap
  `ErrUnsupportedValidation` under `StrictValidation`). Operational errors from
  supported `re-match` expressions are returned; unreachable operands of
  `and`/`or` stay unevaluated.
- The string-value of an instance-identifier in XPath functions. `starts-with()`,
  `string-length()`, and the like read it in its JSON_IETF form, not with prefixes as in
  XML. Compare the node itself.

Leaf values are now stored as format-neutral typed `Value` structs, and opaque
`anydata`/`anyxml` payloads are stored as format-neutral structured opaque
trees, with JSON_IETF and XML encoding/decoding isolated at the format codecs.

## See also

- [libyang backend](data-tree-libyang.md) — deprecated (frozen) cgo reference and differential oracle ([ADR 0007](../adr/0007-deprecate-libyangbackend-focus-datatree.md)).
- [Tiers & the cgo boundary](../concepts/tiers-and-cgo.md) — choosing a tier.
- [Architecture](../concepts/architecture.md) — the hexagonal layering and cgo boundary.
- [Roadmap](../contributing/roadmap.md) — `datatree` status and path to parity.
