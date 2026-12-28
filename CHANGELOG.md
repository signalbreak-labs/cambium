# Changelog

All notable changes to this project will be documented in this file.
The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project follows semantic versioning for the Go module release line.

## [Unreleased]

### Added

- [`libyangbackend.DataTree.ValidateModule`](docs/guides/data-tree-libyang.md#checking-one-module-for-diagnostics)
  checks one module's roots against current sibling data for diagnostics.
  Use full validation on a fresh candidate for admission decisions (#72).
- [`libyangbackend.Context.SchemaShape`](docs/guides/schema-memory.md#reading-one-compiled-subtree)
  copies a selected subtree in schema order with an explicit node limit,
  without building the full Go schema mirror (#73).
- [Source corrections](docs/guides/source-corrections.md) apply named
  normalizers and targeted deviation removals to a module snapshot.
  Both loaders report applied edits and reject unused corrections.
  Native batches with corrections freeze their module set on success (#63).
- [Batch loading](docs/guides/batch-loading.md) with `libyangbackend.LoadModules`
  requests modules in slice order, compiles once and returns a fresh context.
  `LoadOptions.ImplementReferences` covers schema defaults and nodes that
  `must` and `when` expressions reference. Explicitly list modules defining
  identities used only in instance data or XPath string literals (#64, #71).
- [Compiled constraints](docs/guides/constraint-census.md) are available
  through `libyangbackend.Context.Constraints`. Snapshots expose XPath scope,
  resolved leafref targets and counts before and after grouping repeated
  occurrences (#67).
- [DataTree.Slice](docs/guides/data-tree-libyang.md#comparing-selected-instances)
  selects exact instances for comparison and preserves ancestor keys,
  source order, metadata and default flags (#68).
- `libyangbackend.Context.ModuleNames` copies implemented names without
  building the full Go schema mirror (#73).
- Call [`ContextBuilder.SetRevisionPolicy`](docs/guides/revision-policy.md)
  before registering or loading sources to allow duplicate or out-of-order
  revision dates independently. Each exception produces a load warning.
  Strict defaults stay unchanged (#74).
- The [vendor benchmark](go/bench/README.md) measures Junos and OpenConfig
  loading, resident memory, latency and throughput (#69).
- [ParseAt](docs/guides/data-tree-libyang.md#parsing-a-subtree-at-an-instance-path)
  constructs a native data tree from a JSON container or keyed list entry
  and checks supplied keys against the instance path (#66).
- `libyangbackend.Context.ParseWithValidation` accepts an explicit validation
  mode and returns structured diagnostics in a single parse call (#70).
- The experimental pure-Go data tree can check leafref list-key predicates
  with `ValidateWithOptions` and `ValidationOptions.LeafRefPredicates` (#83).
  `Validate()` keeps its existing behavior. Apply defaults first if the lookup
  needs them. `ResolvedLeafRef.ResolvePathPrefix` resolves explicit prefixes in
  the declaring module or submodule.
- `MustConstraint.PrefixScope` and `WhenConstraint.PrefixScope` return the prefixes
  that an expression of the pure-Go schema can use. They are those of the module
  or submodule in which it is written. `RefImplemented` now finds the modules of
  an expression with them, too.
- [`ContextBuilder.BuildForSchemaPaths`](docs/guides/schema-memory.md)
  can skip unrelated sibling augments when building a pure-Go context
  for specific ordered projections from a known-valid model set (#73).

### Changed

- Native [`DataTree.Merge`](docs/guides/data-tree-libyang.md#validating-a-proposed-merge)
  skips the conflict diff when a bounded scan proves that the two trees
  have disjoint top-level schema nodes (#72).
- Pure-Go schema nodes allocate uncommon metadata only when present.
  `SchemaNodeRef.Path()` now builds a string from the parent chain. Reuse
  a path within hot loops to avoid repeated allocations. The path format
  and schema order are unchanged (#73).

### Fixed

- XPath in the experimental pure-Go data tree follows XPath 1.0 and RFC 7950
  more closely. `Validate` and `ApplyDefaults` can give a different result:
  - `and`, `or`, `div` and `mod` in front of a parenthesis are operators.
    Before, a constraint such as `a and (b or c)` was silently skipped.
  - A position in a predicate counts the nodes found from one context node, and
    the string value of several nodes is that of the first in document order.
  - Literals in a comparison with an `identityref` or `instance-identifier` use
    the prefixes of the module or submodule that has the expression, also for a
    union. A name without a prefix belongs to that module. The text of an
    `identityref` has such a prefix, too (RFC 7950 section 9.10.3), and everything
    other than a literal, or `string()` of one, is compared with it, as in the
    native backend. A comparison with an
    `instance-identifier` is skipped if a function has put together a text in
    which a name can have two meanings.
  - Numbers become strings without an exponent, and text such as `1e3` or `+1`
    is not a number. `round()` and `substring()` follow the rules for fractions.
  - `<` and `>` work between nodes and a boolean, `node()` selects text nodes,
    `derived-from()` accepts an identity in a union, also a node with one as the second
    argument, and `bit-is-set()` is false for a leaf that is not of type `bits`.
  - The `when` of a node sees one node without a value in place of all its
    instances, also of those below other parents and if there is none.
    `ApplyDefaults` no longer adds a default that makes its own condition false.
  - The conditions of defaults see the other defaults and the values that they change.
    `ApplyDefaults` decides again about the defaults of an earlier call, so a second
    call changes nothing. Defaults whose conditions cannot be decided, because they
    depend on each other in a circle, are left out. Two defaults of a configuration
    leaf-list that become the same value are added once.
  - A `must` or `when` on configuration data does not see state data.
  - The keys of a list come before its other nodes in document order.
  - A value in a union belongs to the first type that accepts it as it is
    written, not to the first one that accepts its canonical form. This holds for
    XPath, `Validate` (duplicates, list keys, `unique`, `require-instance`), the
    canonical order, and the prefixes in XML output.
  - A `leafref` or `instance-identifier` with `require-instance true` in a union
    accepts a value only if the tree has the node. Otherwise the next type is
    tried, and a value that no type accepts is an error. This includes the list-key
    predicates of a leafref path, which `Validate` still skips outside of a union.
    The result does not depend on the order of the nodes in the schema. A leafref in a
    submodule uses the prefixes of the submodule. A leafref to a
    union has the type of the value there, and a key in an `instance-identifier` that
    of the entry which the path selects.
  - An identity or `instance-identifier` in a union is written in a form that is read as
    the same type again, if it has one: with or without the module name, with another
    prefix in XML, or as it was written. This form does not change the order of an
    `ordered-by system` leaf-list or list.
  - An `instance-identifier` must have the qualifiers that the encoding demands
    (RFC 7951 section 6.11, RFC 7950 section 9.13.2) and name a node that the schema
    can have, with all keys of a list. `Validate` reports any other value, such as
    `/m:c/m:x` or `/m:l[m:k='1']` in JSON, also with `require-instance false`. In a
    union, such text and text such as `/var/log` belongs to another type. This
    changes the order of an `ordered-by system` leaf-list or list that has such
    values, to the order of libyang. White space around a `boolean` or `empty` key
    is an error.
  - An `instance-identifier` in XML output has different prefixes for two modules
    that have the same one, and keeps those of the document if a module is not known.
  - An identity with an empty prefix, such as `:up`, is not a valid value.
  - JSON strings that differ only in escapes, such as `"x"` and `"\u0078"`, are
    duplicates, for all characters.
  - The `require-instance` check takes the names in a JSON value for module names,
    never for prefixes. It now also checks a value from XML that names a missing
    node of a known module, or that has another path in a key.
  - A prefix in an XML `identityref` value that is not declared, or that belongs to
    another module, is an error, also if a module has that name.
  - The `when` of a top-level `choice` or `case`, and of a `case` that an augment
    adds, is no longer ignored. A `when` on several nodes, such as that of a
    `uses`, gives one answer for configuration data and state data below it. Two
    `when` statements with the same text on nested choices must both hold.
  - An empty JSON array has no instances for `Validate`, for a `when`, and for the
    choice of a case, and a leaf-list with one gets its defaults. An array that
    stays empty is still in the output.
  - An expression whose result depends on the content of an `anydata` or `anyxml`
    node is skipped. Before, the content was read as empty. A result that needs only
    the first node does not depend on content after it.
  - The nodes that a leafref or instance-identifier can refer to are looked up once
    for each parent, with an index of their values, also for list-key predicates that
    select many entries, and next to values that name a module which is not known.
    Many references to a long list take much less time.

- XPath in the native backend no longer crashes the process, hangs or reads
  invalid memory in several cases. They include `DataTree.Select`, `must` or
  `when` with an `ancestor`, `preceding` or `preceding-sibling` step, or with
  nodes inside `anydata`, `string()` of an empty `anydata`, functions applied
  to the document root, `deref()` of a union with an `instance-identifier`
  member, and steps, comparisons or `@*` on annotations. Removing or adding a
  list entry no longer does so after validation has changed the type of a
  union in its key. Data using an annotation with a `leafref` type is now
  rejected instead of crashing the parser. Parsing a `date-and-time` value of a
  union no longer reads memory after its text. Rebuild the native archives and
  relink with `go build -a` for an in-place upgrade.

- Validating a union value that was parsed from LYB no longer gives it a type
  that rejected its original text. When the target of a `leafref` in the union
  was removed, the string `01` could turn into the number `1`. LYB output now
  names the type that the value has after validation. It named the first one
  that accepts the text, so a value could be different after reading it again.

- The type of a union value can depend on other nodes, if the union has a
  `leafref` or `instance-identifier`. Native validation now uses the final type
  everywhere. A `leafref` to such a leaf takes the value that it has there, as
  RFC 7950 requires, and is resolved also if its own text is another form of
  this value, such as `+1` for the number `1`. This includes a `leafref` with
  `require-instance false` if its target exists. An `instance-identifier`,
  `NewPath` and `RemovePath` find a list entry by each such text of its key,
  and only the entry whose key has the type and value that the text means
  there. They used the first type that accepts the text, or confused the string
  `1` with the number `1`. Such a path has the text of the key after
  validation. Entries that are equal only with their final types are rejected
  as duplicates, and a sorted list has the order of the final values, also for
  a condition on a position.

- XPath in the native backend reads annotations by their type. Comparing an
  `identityref` or `instance-identifier` annotation uses the prefixes of the
  module, `deref()`, `enum-value()` and `bit-is-set()` accept annotations, and
  `@*` leaves out metadata that the engine keeps for itself. The string value
  of an `anydata` node no longer contains the rest of the document.

- `deref()` in the native backend returns an empty node set, not an error, if
  the target does not exist, as RFC 7950 requires. It returns the targets of a
  `leafref` in document order and finds the target of a `leafref` that is not
  the first member of a union, also in a `when` and after a union value was
  read from LYB. It neither returns nor uses nodes that the expression cannot
  access, such as state data in a constraint on configuration.

- `enum-value()` in the native backend also returns the number of an enum in a
  union or behind a `leafref`. It returned `NaN`. Both it and `bit-is-set()`
  accept a union that refers to another union, also in a `when`, and so do
  `derived-from()` and `derived-from-or-self()`. A text node,
  as in `deref(x/text())`, no longer counts as the leaf that contains it in
  `deref()`, `enum-value()` and `bit-is-set()`.

- XPath in the native backend compares the values of two nodes as text, as
  XPath 1.0 requires, and no longer converts one to the type of the other. A
  `uint8` with the value `1` is not equal to a string `01` or a `decimal64`
  `1.0`, but still equal to `'01'` written in the expression. The same holds
  for `string()` of a node and for a predicate on a list key, where a node that
  does not exist no longer matches an empty key. Use `number()` to compare such
  nodes as numbers. Text in the expression now also has the canonical form of
  an IP address or another string type that has one.

- XPath in the native backend finds a list entry by the text of a key with a
  union type, whatever type of the union it has. In JSON, the number `1` and
  the string `"1"` can have different types, and a predicate or `leafref` with
  the text `1` found only one of them. A predicate on a key, such as
  `l[k = 1]`, compares numbers, booleans and several nodes like any other
  predicate, and `.` and `@name` in it refer to the entry. They referred to the
  first one. A second comparison, as in `l[k = 1 != 2]`, is no longer ignored.

- `DataTree.AddDefaults` in the native backend resolves the conditions of all
  the defaults that it adds together, also if one depends on a default in
  another top-level node or module. It kept defaults with a false condition and
  left out others. Defaults that are already in the data stay there, also if
  their condition has become false. `Validate` removes those.

- Native validation adds the defaults of a case also if the only given node of
  the case is in a choice inside it. It removes the defaults of such a choice
  together with the case around it.

- Native validation no longer rejects a valid `leafref` to an `identityref` or
  `instance-identifier` if the module imports another one with a prefix that is
  the name of the module in the value.

- The native backend accepts data for a case that another module adds to a choice
  at the top of a module. It rejected such nodes as unknown, also in a path.
  Their defaults were added, but not in schema order, and the output with
  defaults could not be parsed again.

- Native validation adds a default at the end of a module after the given nodes
  of this module. If the data also had nodes of an earlier module, a top-level
  default came first, for example before the entries of a top-level list.

- LYB output with `Shrink` in the native backend keeps given nodes that have the
  default value, annotated containers and the content of `anydata`. It left them
  out like defaults that validation adds. Reading the data again could then
  select the default case of a choice, or fail because a mandatory choice had no
  data. `WithDefaultsTrim` now also leaves out leaves and leaf-list entries with
  the default value in LYB without `Shrink`, as in XML and JSON.

- `WithDefaultsTrim` in the native backend keeps a union value of another member
  type than the default, such as `"1"` in JSON_IETF if the default is the number
  `1`.

- XML and JSON output of the native backend keeps the annotations of a container
  that has no other content to print. XML lost them, and so did JSON with
  `WithDefaultsTrim`. In JSON, the annotations of a leaf-list no longer have places
  for entries that are left out, which gave them to the wrong entries. The time
  for deeply nested containers without data no longer doubles with each level.

- LYB output with `WithDefaultsAllTagged` can be read again if the context has
  `ietf-netconf-with-defaults`. It had tags in a form that ended the process of
  the reader. Without `Shrink`, LYB records which defaults were added, so it no
  longer has the tags. Data that an earlier version wrote this way still cannot
  be read: do not try, and write it again from its source.

- XPath in the native backend now selects the nodes that XPath 1.0 defines in
  more cases. Existing `must` and `when` expressions and `Select` queries can
  give a different result:
  - A position in a predicate, such as `following::x[1]` or `//x[1]`, counts
    the nodes found from one context node instead of the whole result. The same
    holds for `position()` and `last()` in a predicate on a list key.
  - `following` and `preceding` also work from a node without a sibling on
    that side, and `preceding` leaves out ancestors.
  - `node()` and `text()` find the text of leaves and `leaf-list` entries on
    every axis, and an empty value has no text node. `//` works in front of both.
  - Using `//` twice in a path no longer returns a node twice, and children of
    nested nodes come in document order. A named step also finds children
    inside `anydata` when its context has other nodes.
  - `*` no longer matches the document root.

  A module whose `when` has a step like `//self::name` or
  `/top/descendant::name` no longer fails to load because of a node that the
  step does not reach. Steps from many nodes, such as `//name/ancestor::*` or
  `//name/following::*`, no longer slow down quadratically, and neither does
  `[1]` if the node is close. A predicate that starts with an
  equality, as in `l[v = /top]`, evaluates the right side only once if it does
  not depend on the node.
  Other steps with a position are evaluated for each context node, which can be
  slower than before.

- XPath values in the native backend follow XPath 1.0 more closely. Existing
  `must` and `when` expressions and `Select` queries can give a different
  result:
  - Numbers have the precision of a double, not more. `0.1 + 0.2 = 0.3` is
    false, and integers above 2^53 that are close together can be equal.
  - A string made from a number keeps the digits that identify it, so
    `string(0.25)` is no longer `0.2`. Text such as `1e3`, `+1` or `inf` is
    not a number, and spaces around a number are ignored.
  - `floor()`, `ceiling()` and `round()` are correct for negative and large
    numbers and return `NaN` for text that is not a number. `[1.5]` no longer
    selects the first node.
  - Comparing nodes with a boolean tests whether there are any. If `flag` does
    not exist, `flag = false()` is now true.
  - `string-length()`, `substring()` and `translate()` count characters
    instead of bytes. `normalize-space()` replaces a single tab or line break.
  - In a `must` or `when`, functions such as `string()` and `starts-with()` get
    an `identityref` with the prefix from the `import` statement, as RFC 7950
    section 9.10.3 requires. They got the name of the module, so an expression
    such as `string(type) = 'module-name:identity'` has to use the prefix now.
    `type = 'prefix:identity'` works as before, and `Select` still uses module
    names. `name()` returns the prefix of the own module instead of `(null)`.
    A comparison of an `identityref` with a node of another type, as in
    `type = ../label`, also uses the text with the prefix. A prefix in the
    expression that is the name of another module no longer matches its
    identities.
  - The result of a function such as `concat()` or `substring()` is compared as
    text, like that of `string()`. Only text that is written in the expression
    is converted, so `type = 'identity'` finds an identity of the own module,
    but `type = concat('identity', '')` does not.
  - In `derived-from()` and `derived-from-or-self()`, an identity without a
    prefix is one of the module that has the expression. It was looked up in
    the module that uses a grouping from another one.
  - A `when` that reads the text of a container waits for conditional nodes
    inside it that have text. Before, it could see a default that was about to
    be removed. Two conditional siblings with text that both read the text of
    their parent now fail as unresolved.
  - The text of a container is the text of the nodes below it, as XPath 1.0
    section 5.2 requires: `string(.)` of a container with the leaves `A` and
    `B` is `AB`. It also had indentation, line breaks and the tags of `anydata`
    in it. The text of an empty container is empty.
  - Absolute paths inside `anydata` start at the top of its content. This holds
    for the path of a leafref, and for an `instance-identifier` that `deref()`
    follows. They started at the top of the document.
  - A path keeps the type of a key that refers to a leaf with a union. If this
    union has a string `1` and an integer, the integer `+1` in the path found
    the entry with the string.
  - An expression can read conditional nodes inside `anydata`. Validation does
    not evaluate their conditions, so it failed as unresolved, or the nodes were
    hidden if the same schema node outside `anydata` had the expression.
    `ValidateModule` gives a result for such an expression, too. In JSON_IETF,
    the name of a node directly in `anydata` still needs the name of its module.
    With `Opaque`, `//x` finds an invalid value of a conditional node like `/x` does, so
    validation reports the value and no longer fails as unresolved.

- Native validation now resolves `when` conditions after adding defaults in the
  selected modules and before checking leafrefs. Validation during parsing uses
  the same rules as `DataTree.Validate`, including for LYB. Native XPath
  queries using the descendant, preceding, or following axes now wait for
  pending conditions on the parents of a match. Element steps in a `when` skip
  the nodes it controls, and a node cannot read its own value or children. A
  condition reads the final text of a union value, also if another condition
  removes the target of a `leafref` in the union, and is resolved again if
  necessary. The default case of a choice is added as soon as a false condition
  removes the last given node of another case, not with the next validation,
  and before other conditions decide what is removed. A given node stays if
  its condition is true with the final default cases. The condition of a
  choice, case or `uses` of state data sees state data. Conditions that wait on
  each other are rejected, including conditional siblings that select each
  other through `*` or `node()`. `enum-value()`, `bit-is-set()` and `deref()`
  no longer crash the process on a node parsed as opaque, or on a missing
  mandatory node whose own `when` calls them. With `MultiError`, parsing now
  also reports duplicates beside an invalid value, but a syntax error hides
  those found before it. This can reject invalid data that previously passed,
  accept valid data that previously failed, and change which error is reported
  first. Rebuild the native archives and relink with `go build -a` for an
  in-place upgrade.

- A native `NodeRef` refers to its node, no longer to the path of the node. Two
  entries of a list have the same path if the key is a union and they have, for
  example, the number `1` and the string `"1"`. `ValueStr`, `Value`, `IsDefault`,
  `Children`, `Siblings` and `AsUserOrdered` returned the data of the other entry
  or `path not found`.
  - `Name` returns the name of an entry with a `/` in its key. It returned a part
    of the key, such as `1']` for `ge-0/0/1`.
  - `UserOrderedView` has only the entries of its list. It also counted the other
    children of the parent, so its positions did not fit `UserOrderedList`.
  - `UserOrderedList` tells apart two lists with the same name from two modules.
    A position could mean an entry of the other list. The inserts now refuse an
    entry of another list or `Context` with `CAMBIUM_E0005` and do not take it.
    `InsertLast` could put it into the other list.
  - `FindByKey` matches only the keys of the list, as documented. A pair with the
    name of another leaf matches no entry. Before, it was compared like a key.
  - `Merge` compares a leaf with the one that it would replace. It looked up the
    path, so it replaced a value without a conflict in an entry that has the same
    path as another one and in the reply of an RPC, and it reported a conflict
    for state data without keys in another order.
  - `Path` returns the canonical path. After `Get` or `TryGet`, it returned the
    argument, such as `/m:item[k='+01']` for `/m:item[k='1']`. It still does if
    the canonical path does not find the node, for example because a key has both
    kinds of quotes.
  - `Value` of a union returns the type of the member that accepted the value,
    such as `ValueUint8` for the number `1` and `ValueStr` for the string `"1"`.
    It returned `ValueStr` for all of them. `ValueStr()` still returns the text.
  - Handles are stale after a change that fails when it may have started, such as
    `AddDefaults`, `DiffApply` or `NewPath` with an invalid value. They stay valid
    after a conflict in `Merge` and if the node of `NewPath` exists. Handles to a
    tree are also stale after it was inserted into a list.
- `SetValue` on the first entry of a sorted list or leaf-list at the top level
  could move this entry behind the others. `Serialize` then left out the others,
  and later changes could lose them or put nodes in the wrong place.
- `UserOrderedList` works for a list at the top level and directly in `anydata`.
  All its functions failed there, and the inserts lost the entry. An entry that
  got defaults from `AddDefaults` can be inserted. `InsertLast` moved the
  defaults of the top level beside it into the list's parent. An insert of the
  tree of the list into itself is refused and leaves the tree as it is.
- `Get`, `TryGet`, `Exists`, `SetValue`, `RemovePath`, `UnlinkPath`,
  `UserOrderedListAt` and `Slice` find the nodes in the output of an RPC or
  action. They looked only for nodes of the input. A path must be valid for the
  side of the operation that the tree has: a request has only the input nodes
  and a reply only the output nodes (RFC 7950 section 6.4.1). `Slice` returns
  `CAMBIUM_E0006` for other paths. It returned an empty tree for a reply if the
  path was valid for the input.
- An RPC or action in a data tree has nodes of its input or of its output, not
  both (RFC 7950 section 6.4.1). `NewPath`, `Merge` and `DiffApply` return an
  error if a change would mix them, and leave the tree as it is. They created
  operations with both, in which lookups and changes used the wrong node.
- `AddDefaults` adds the defaults of the input to a request and those of the
  output to a reply (RFC 7950 sections 7.14.2 and 7.14.3). It added those of the
  other side if `ImplicitOpts.Output` did not match the data. The option now only
  decides for an operation without nodes.
- `AddDefaults` on data that got defaults before and then changed gives the same
  defaults as on new data. It kept defaults that were not in use any more: those
  of a leaf-list with a given entry, of a case that is not selected, and with a
  condition that is not true any more (RFC 7950 sections 7.6.1, 7.7.2 and 7.9.3).
  It adds no defaults below a node with a false condition, and with `NoState` it
  adds the defaults of a case that is selected beside a state default.
  It adds no default beside an opaque node with an invalid value for the same
  node, which JSON printed as two members with one name.
- `Validate` uses the same rules before it checks the data. It kept the other
  defaults of a leaf-list if the given entry has the value of a default, so
  `must` expressions counted them. It also did not add a default entry again
  after `RemovePath`.
- `Validate` reports data in two cases of a choice, or beside a false condition,
  also if the node was a default before it got this data (RFC 7950 sections 8.1
  and 8.3.1). It removed the data and returned no error. It also finds an entry
  with the same key or value as another one after an insert into a
  `UserOrderedList` or a `SetValue` of a key, if the data was valid before.
- Data from another tree is new for `Validate`, also if it was valid there or if the
  tree had the same data. So a false condition of a node from `Merge`, `UnlinkPath`,
  `Slice` or an insert into a `UserOrderedList` is an error (RFC 7950 section 8.3.1),
  and so is one of a node that got another value or a list entry (and its descendants)
  whose key changed via `SetValue`. `Validate` removed these nodes and returned no error.
- For `Validate`, an empty container without a `presence` statement is no data of
  its case (RFC 7950 section 7.5.1). It returned an error if another case had data,
  or removed this data if it was there first.
- An empty container with an annotation does not select its case, so
  `AddDefaults` adds the default case (RFC 7950 section 7.5.1). The container
  stays, but has no defaults if its case or its condition does not permit them.
  `Validate` keeps it too — including when a conditional child inside it is
  removed because its `when` condition became false — and returns an error if
  new data of this kind are beside data of another case. It removed both the
  container and the data.
- `Merge` adds the annotations that a node of the target does not have, and keeps those
  that it has, also for the keys of a list. It dropped them if the target had the node.
  They are new data for `Validate`. `Merge` also rejects settled union leaf values of
  different member types that share canonical text (such as `1` and `"1"`, including
  behind a `leafref`) before mutating the target, and `Diff`, `DiffApply`, and `Merge`
  preserve settled union leaf member types (RFC 7951 section 6.10). JSON parsing also
  attaches positional `@name` metadata arrays on system-ordered leaf-lists to their
  original JSON array positions before canonical sorting (RFC 7952 section 5.2.4), and
  JSON serialization keeps nested arrays distinct when a list appears inside its own
  `anydata` or `anyxml`.
- `Merge` keeps opaque nodes with the same name from different modules apart, as well as
  the opaque entries of a leaf-list. It replaced the value of the first one. Opaque entries
  of a leaf-list or list stay grouped in one JSON array per module, JSON opaque leaf-lists
  of `empty` (`[[null]]`) keep their outer array, opaque JSON scalars and `anyxml` I-JSON
  values (including `null`, empty/nested/mixed arrays, empty and escaped member names,
  UTF-16 surrogate pairs, literal `"@"` or prefixed keys, unrewritten nested or top-level
  identity/path/bits/numeric strings, literal arrays and nested `anydata`, and modeled
  subtrees including `empty` union members and list keys, arbitrary list member and array
  order, non-canonical value and RFC 7952 annotation string spellings, short/empty/all-null
  leaf-list `@name` metadata arrays, empty child list/leaf-list arrays, and valid RFC 7952
  annotations for XPath and XML round-trips) round-trip (including LYB), diff and merge
  verbatim (reconciling descendant annotations on merge and refusing duplicate literal
  `"@"`/`"@name"` or opaque-downgrade annotation conflicts with whole-tree rollback,
  updating leaf-list/list-key values in place via `SetValue`/`NewPath` without reordering
  arrays or disturbing untouched descendants, keeping modeled list entries with opaque
  non-key children modeled across JSON reparses, promoting newly applicable RFC 7952
  `"@name"` metadata on edits, preserving leaf-list metadata array length across moves,
  inserts, and removals, refusing annotated leaf-list inserts that collide with literal
  `"@name"` siblings and duplicate keyed-list or configuration leaf-list edits inside
  `anyxml`, stripping unused implicit defaults from `anyxml`/`anydata` subtrees during
  `AddDefaults` and `Validate` while preserving explicit empty non-presence containers,
  replacing or refusing conflicting literal JSON members on `NewPath`
  including `Opaque` updates and empty list/leaf-list arrays without overwriting unrelated
  unprefixed members or emitting duplicate member names, keeping empty child list/leaf-list
  arrays and paired empty metadata arrays invisible to XPath/XML and stripping them when
  unlinking subtrees out of `anyxml`, clearing raw value spellings on `SetValue`/`NewPath`
  updates, and restoring canonical child ordering when unlinking subtrees out of `anyxml`),
  `gnmi.JSONIETFAtomicUpdate` resolves qualified vs bare YANG members below `anyxml`
  (including nested containers and `anydata`) without emitting spurious path diagnostics,
  quoted JSON `int64`/`uint64` strings with leading zeros parse
  as decimal integers rather than octal (RFC 7951 section 6.1, RFC 7950 section 9.2.1),
  XML serialization rejects non-XML member names
  and raw JSON arrays cleanly, `anydata` annotations serialize inside `"@"` (RFC 7952
  section 5.2.2) while `anyxml` annotations (including arrays) serialize as a single
  sibling `"@name"` object (section 5.2.3), XML-parsed opaque children
  (including empty strings, whitespace-only containers and `anydata`, and invalid numeric
  or boolean-like tokens) serialize as valid JSON with per-entry and object `"@"`
  annotations formatted according to their declared `md:annotation` type, opaque RPC/action
  children retain their explicit input or output side across edits and merges, and opaque
  children directly in a choice case count as data of that case during `Validate`.
- `Merge` and `UserOrderedList` inserts do not add defaults of the source to a leaf-list
  with given entries, beside data of another case (including below an annotated source
  container), or when their `when` condition (or that of an ancestor) is false under the
  target's effective defaults (whether or not `AddDefaults` was called on the target first)
  while preserving pre-existing unrelated target defaults, and given entries replace the
  defaults of a leaf-list at once (RFC 7950 sections 7.6.1, 7.7.2 and 7.9.3).
- `Validate` returns an error if new data in two cases of a choice are in the tree, also if
  one of them is in a container or list entry that was there before (RFC 7950 section
  8.3.1). It removed this container with the new data and returned no error. After a failed
  validation, new data in one case (also inside an older container or list entry, or in a
  third case) removes all older cases (sections 7.9 and 8.2).
- `Validate` removes an empty container whose condition is false. It returned an error if
  the container was parsed (RFC 7950 section 7.5.1).
- `Validate` with `MultiError` reports duplicate entries each time. It returned no error if
  it was called again.
- After `Validate` returned an error, the tree has the defaults that `AddDefaults` gives. It
  could have others, such as those below a node with a false condition.
- `NewPath`, `SetValue` and an insert into a `UserOrderedList` replace the defaults
  of a leaf-list at once (RFC 7950 section 7.7.2). With the value of a default, `NewPath`
  returned no error, but the entry was not printed. A position in the path counts
  only given entries, and is an error below a new node if it is not the first one.
  It updated or replaced another entry, or created the first one.
- `NewPath` with `Opaque` creates an opaque node only if the value is not valid.
  It created one for each value. An opaque node replaces the defaults of the leaf
  or leaf-list. For a leaf with a default, the call returned an error, and for a
  leaf-list no error, but it wrote nothing.
- A leaf has one value, valid or not. `NewPath` returns an error for a leaf that
  has an opaque node, and replaces it with `Update`, but keeps the annotations. It
  added a second node, and JSON had the name twice.
- JSON output has the module in the names of annotations of an opaque node, as RFC
  7952 section 5.2.1 requires. It left out a module that is the one of the node.
- The name and structural shape of an opaque node tell its case, and the side of its
  operation when only one side fits (such as a leaf-list versus a scalar leaf).
- `gnmi.JSONIETFAtomicUpdate` tells apart nodes with the same name from two
  modules. For `/m:c/n:tag` it returned the value of `/m:c/m:tag`.
- Native schema and diff handles now report user ordering only for lists
  and leaf-lists. An explicit `mandatory false` on a leaf, choice,
  `anydata` or `anyxml` could previously be mistaken for `ordered-by user`.

- Failed native loads no longer leave a trailing slash in diagnostic paths
  from later parses on the same thread. For an in-place upgrade, run
  `env -u CAMBIUM_BUILD_DIR bash go/internal/libyang/build.sh` from the
  Cambium checkout root. Then relink with `go build -a` in your application
  module (#88).
- Independent trees can validate concurrently. Each call collects its own
  diagnostics, including after parsing XPath values (#62). Rebuild the native
  archives when upgrading and use `go build -a` after replacing them in place.
- Go module archives now include the native sources. Static builds use the
  selected XXHash implementation without requiring downstream `-lxxhash`.
  Rebuilding can change the selected hash if host dependencies have changed.
  A different hash can make stored LYB data unreadable. [Check a stored
  blob](docs/guides/data-tree-libyang.md#serializing) before switching builds.
- When parsing and validating in one call with `NoState`, the libyang
  backend now validates only configuration data. It omits implicit state defaults
  and accepts valid configurations with no root nodes (#70).
- In v0.8.1, `Validate` returned an error on an empty tree from `NewData()`.
  It now checks the schema constraints selected by the validation mode, so
  an empty tree can pass. `Duplicate` can copy it and `Select` returns no matches for
  valid node paths. Applications that require a nonempty tree should check
  for roots explicitly before validation.

## [go/v0.8.1] - 2026-10-20

### Added

- `ResolvedString.Unenforced` holds declared patterns that a
  `ValidationVendorCompatible` context could not compile. `Patterns` lists
  only the patterns Cambium enforces.

### Fixed

- A pattern with more than about 32 `\d`, `\w` or `\p{...}` escapes no
  longer exceeds the 16 MiB compile limit: translator scratch is checked
  as a peak per atom instead of accumulating. This affected, for example,
  the route-distinguisher pattern in the `ietf-routing-types` module that
  Cisco IOS-XE 17.6.1 through 17.18.1 ship.
- Each distinct pattern atom is translated once per compilation, so a
  pattern that repeats an escape a few hundred times no longer exceeds the
  compile work budget.
- In `ValidationVendorCompatible` mode, a pattern Cambium cannot compile,
  because it is not XSD syntax or exceeds a compile limit, no longer fails
  the schema load. It is kept in `ResolvedString.Unenforced`, reported once
  as a `LoadReport` warning that names its location, and left to the
  device. Strict mode still rejects it.

## [go/v0.7.1] - 2026-10-16

### Added

- `ParseStatementsWithOptions` and `ReadStatementsWithOptions` with
  `StatementParseOptions`, exposing strict vs vendor-compatible parsing
  for raw statement inspection. The zero value is strict, the existing
  `ParseStatements`/`ReadStatements` entry points stay strict, and
  vendor-compatible relaxations are returned as diagnostics in source
  order.

### Fixed

- Vendor modules that write XSD regex escapes such as `\*` and `\d`
  directly in double-quoted `pattern` arguments now load in
  `ValidationVendorCompatible` mode: the backslash is preserved verbatim
  as a regex escape (the goyang behavior consumers historically relied
  on), with one `LoadReport` warning per occurrence, and no schema
  content is dropped (RFC 7950 §6.1.3 defines only `\n`, `\t`, `\"`,
  and `\\` there). Strict mode still rejects them, and unknown escapes
  in any other argument remain errors in every mode. The relaxation
  applies on every load path that re-parses sources (source
  registration, search-path revision probes, submodule `include`
  resolution, and `compat` parsing when
  `IgnoreSubmoduleCircularDependencies` selects vendor-compatible
  loading); submodule warnings are reported on attachment, exactly once.

## [go/v0.7.0] - 2026-10-02

### Added

- `compat.FromContextWithOptions` with `ContextProjectionOptions`, whose
  `ExcludedModules` omits module roots and nodes whose effective native
  `Module().Name()` matches exactly, before child lookup caches, sibling
  collision checks, and the shared leafref index are built. Omitting a node
  omits its whole subtree; a grouping from an excluded module instantiated
  in an included one remains. The zero value behaves like `FromContext`,
  the native context stays complete for types and validation, and
  `Entry.ResolveLeafref()` reports an omitted target with an
  outside-projection error naming its qualified path.

### Changed

- RPCs and actions expose implicit `input` and `output` schema nodes when
  those optional statements are absent, so augments can supply their first
  parameters. Implicit input precedes output, explicit IO keeps source
  order, and implicit IO has no backing `Statement()` and counts against
  the schema budget.
- Augments targeting a choice, including local augments within `uses`,
  materialize an implicit case for each shorthand data child (RFC 7950
  §7.9.2, §7.17). The case and its data child share a name and module;
  structural paths include both, while `DataChildren(true)` skips the case
  and preserves augmented data order.

### Fixed

- Extension instances on nodes instantiated from an imported grouping
  resolve their prefixes in the grouping's declaring module rather than
  the instantiating module (RFC 7950 §7.12).

## [go/v0.6.0] - 2026-09-30

### Added

- `ContextBuilder.RegisterSourcePaths`, which catalogs declared
  module/submodule names and newest declared revisions before any module
  loads, independently of filenames. Dependency lookup prefers registered
  sources; an unpinned import selects the newest registered revision even
  after an older pinned import loaded. A registration batch is atomic,
  re-registering one path is idempotent, and two files with one identity
  are rejected.
- `ContextBuilder.SetFeaturePolicy` with `FeaturePolicy{RetainAll: true}`,
  which retains every `if-feature`-gated declaration (roots, transitive
  imports, included submodules) for schema analysis and generation.
  Conditions are still validated; `FeatureValue` and
  `LoadReport.EnabledFeatures`/`DisabledFeatures` keep evaluated-selection
  semantics, and `LoadReport.FeaturePolicy` records the retention.
- `ContextBuilder.SetRefinementPolicy` with
  `RefinementPolicy{IgnoreAll: true}`, which suppresses all `uses`/`refine`
  effects while preserving the grouping's declarations;
  `LoadReport.RefinementPolicy` records the selection.
- `DeviationPolicy.IgnoreAll`, which suppresses every deviation effect in
  the loaded closure and takes precedence over `IgnoreNotSupported`.
  Ignored deviations neither promote target modules to implemented status
  nor require their targets to exist; declaration shape stays validated.
  `Deviation.Statement()` exposes the property statement, or the `deviate`
  itself for an operation without properties.
- `Context.IsFrozen()`, and a `CAMBIUM_E0001` failure for a second `Build`,
  including through a builder copied before the first `Build`.
- `SchemaNodeRef.Presence()` (effective argument plus presence boolean,
  refine-aware), `UniqueConstraint.Expression()` (lexical argument,
  deviation-aware), and `Pattern.GoRegexp()` (supported XSD patterns
  translated to compiling full-string Go regexps; unsupported syntax
  errors without affecting load validity).
- `compat.FromContext`, which projects every loaded module from the live
  frozen native context with a shared native-node-identity index,
  rejecting sibling local-name collisions.
  `Entry.NativeSchemaNode()`/`NativeModule()` expose the native handles,
  and `Entry.ResolveLeafref()` follows one native hop per call, so
  repeated calls follow chains. Native projections carry effective
  presence/`unique`/`when` as `*Value`, `must` as `*Must`, transitive
  identityref derived closures, outer-typedef `YangType.Name`,
  effective-absence-aware `DefaultValues()`, and `OptionalInstance` as the
  inverse of effective `require-instance`.

### Changed

- Parent and nested submodule `include` selectors must resolve to the same
  source revision (either may be pinned); an unpinned nested include
  reuses the parent's selection, bindings are local to each parent
  revision, and conflicts fail in both validation modes.
- Default applicability follows effective use: explicit leaf-list defaults
  require YANG 1.1; leaf-lists with `min-elements` above zero and
  mandatory non-key leaves may not have explicit defaults and never
  inherit typedef defaults; YANG 1.0 leaf-lists never inherit type
  defaults; list key leaves ignore defaults and `mandatory` (RFC 7950
  §7.8.2). Declarations are still value/type-validated before
  inapplicable defaults are dropped, and `DefaultValues()` returns
  effective defaults.
- Identityref values must be strictly derived from every required base
  identity, in schema defaults, generated validators, and `datatree`
  checks.
- `datatree` and codegen leafref snapshots preserve forward chains and
  ordered union constraints; invalid forward-chain defaults are rejected,
  and snapshots are bounded for retained cycles.
- A derived `range`/`length` span may cross adjacent parent spans when
  every representable value is covered (integer/length step 1, decimal64
  step from `fraction-digits`); true gaps stay invalid. Native lexical
  bounds keep their declared segmentation, while `compat` `Range`/`Length`
  coalesce adjacent spans at the representable quantum, and native
  decimal64 projections include the intrinsic scaled-int64 range at the
  declared fraction digits.
- Automatic enum `value`/bits `position` assignment counts
  feature-disabled declarations: the first declaration is zero, otherwise
  one past the highest preceding assignment, and once the maximum reaches
  the type limit the rest must be explicit; a lower explicit assignment
  never resets the counter.
- Feature filtering may leave a derived enumeration or bits type with no
  effective members without restoring restricted values; disabled
  declarations still undergo subset and value/position validation, and an
  empty bits value stays valid.
- Vendor-compatible mode's mandatory-leaf relaxation now covers
  `config false` leaves with explicit defaults.

## [go/v0.5.0] - 2026-09-28

### Added

- 156 more existing conformance cases opt into the `datatree` differential
  lane (`datatree = true`).
- The `ietf-interfaces` conformance case opts into the `datatree`
  differential lane.
- `cambium.schema-ir.v2` bounded node table (`Context.SchemaIRTable`,
  `SchemaIRNodeID`, `SchemaIRNoParent`), `Context.SchemaIRStats`, and
  `Context.SchemaIRWithLimit`, which fails with a `resource_limit` diagnostic
  instead of materializing an oversized v1 projection (ADR 0006).
- `cmd/cambium-ir -format v2` and a v1 `-max-records` limit (default
  1,048,576).
- `DeviationPolicy` and `ContextBuilder.SetDeviationPolicy`
  (`IgnoreNotSupported` keeps not-supported targets, decided before reference
  validation); `Deviation.Applied`, `Deviation.SourceLocation`,
  `LoadReport.DeviationPolicy`, and `LoadReport.IgnoredDeviations`.
- `LoadReport.OmittedContent()` and the `omitted_schema_content` diagnostic
  kind for vendor relaxations that drop declared content.
- `DefaultOrigin` and `DefaultValue.Origin()` (node, typedef, refine, or
  deviation).
- `SchemaChildren.ConfigOnly()` and `ProjectionOptions.ConfigOnly`.
- A `LoadReport` warning when an explicitly enabled feature is disabled by
  its own `if-feature`.
- Consumer contract tests (traversal, identity, types, loading, lifetime), a
  compiled integration example, and a check that the v2 table matches the
  conformance goldens' ordering.
- `CanonicalIntegerDefault`, which turns a schema integer default written in
  decimal, hexadecimal, or octal notation into canonical decimal; codegen and
  `datatree` use it when they instantiate defaults.
- `ContextBuilder.SetMaxSchemaNodes` and `DefaultMaxSchemaNodes` (8,388,608):
  a budget on the schema nodes `Build` instantiates (every `uses` and augment
  expansion, plus the standalone check of each grouping body). 0 selects the
  default.
- `RangeBound.MinNumber`/`MaxNumber` (`Number`) and, for length restrictions,
  `RangeBound.MinLength`/`MaxLength` (`uint64`), with `min`/`max` resolved
  against the type being restricted; `Min`/`Max` stay lexical.
- SchemaIR JSON (v1 and v2) `type.range` / `type.length` arrays carrying the
  resolved bounds as canonical decimal strings (additive under ADR 0002).
- `datatree.ParseModules` parses documents whose top-level nodes come from
  several modules (JSON_IETF `{"a:x":…,"b:y":…}`, or XML siblings in several
  namespaces). Top-level nodes are grouped by module in bytewise module-name
  order, each module's in schema order, as libyang orders them; `Validate`
  and `ApplyDefaults` cover every bound module, including leafrefs and
  `must`/`when` that cross modules. `Parse` still binds one module.
- Conformance case `multi-module-top-level-order` (I2) pins libyang's order
  for top-level nodes of several modules; it and `types-leafref-cross-module`
  run in the `datatree` differential lane.
- Must-reject conformance cases: `expect = "reject"` in
  `conformance/manifest.toml` marks a data document that a strict, validating
  parse must refuse. `cmd/cambium` asserts that libyang (and the `yanglint`
  oracle, when configured) refuses it, and `datatree-diff` asserts that
  datatree does too for `datatree = true` cases; verdicts are compared, not
  error texts. 24 such cases cover choice and case, `unique`, mandatory nodes
  under an absent container, leafref leaf-lists, canonical leaf-list
  duplicates, the decimal64 range, and plain mandatory, cardinality, pattern,
  range, duplicate-key, and `must` violations. Two accept cases cover data
  datatree used to reject (a mandatory leaf in an unselected case, duplicate
  `config false` leaf-list values).
- Generated code for a module with `anydata`/`anyxml` nodes has
  `ToXMLChecked() (string, error)` on every struct. It returns an error for an
  anydata/anyxml value parsed from JSON_IETF, which has no XML form, instead of
  writing an empty element.
- A weekly `Fuzz` workflow runs each native fuzz target cgo-free for 5 minutes
  and keeps any failing input as an artifact.
- `libyangbackend.ErrContextFrozen`, the sentinel for a module load after the
  context created a data tree.

### Changed

- `Build` rejects leafref cycles, including cycles through leafref union
  members, with `CAMBIUM_E0001`, a `semantic_schema_error` diagnostic, and a
  message listing the path chain; the first cycle in load order and schema
  order is reported. Vendor-compatible mode reports each cycle as a
  `LoadReport` warning instead. libyang v5.4.9 also rejects these ("circular
  chain of leafrefs").
- An unresolved augment or deviation target fails in every validation mode
  unless the enabled feature set excluded the target (its own `if-feature`, an
  enclosing `uses`, or a disabled declaring `augment`, matched by module);
  vendor-compatible mode no longer skips typos, wrong prefixes, or missing
  dependencies.
- `compat` maps `IgnoreDeviateNotSupported` to the native deviation policy and
  projects one ordered schema; with the option set it no longer shows
  feature-gated nodes or reorders augments.
- Schema diffs no longer build a v1 SchemaIR projection, so `DiffContexts`
  scales with unique nodes.
- Integer `default` values accept hexadecimal (`0x1F`) and octal (`052`)
  notation (RFC 7950 §9.2.1). A leading `0` now means octal, so `052` is 42
  (it was read as 52) and `08` is rejected. Leaf-list defaults that write one
  value twice (`16`, `0x10`) are duplicates. `Default()` and SchemaIR report
  the value as written, as libyang does; instance data stays decimal-only.
- `Build` fails with a `resource_limit` diagnostic as soon as grouping and
  augment expansion exceeds the schema node budget, instead of running until
  memory is exhausted (a 1.2 KB module of nested `uses` used 4 GB and 45 s).
  The full Junos configuration schema needs about 3.3 million
  instantiations and OpenConfig about 60,000, so the default admits them.
- Only implemented modules contribute augments and deviations (RFC 7950
  §5.6.5). An import-only module's augments and deviations were applied, and
  declaring a deviation made a module implemented; load an augmenting or
  deviation module explicitly for its effects. Modules that an implemented
  module's augment, deviation, or leafref paths name become implemented, and
  their own augments and deviations then apply.
- Strict loading rejects more RFC 7950 compile-time errors (each fails with
  `CAMBIUM_E0001`): import and include cycles; a module and submodule with
  different `yang-version`s; a YANG 1.0 module importing a YANG 1.1 module by
  revision; malformed leafref path predicates (unknown or repeated key, a
  right-hand side that is not a `current()/..` path or resolves to no leaf, a
  predicate on a non-list); `deviate add config`/`mandatory` over an explicit
  statement; a mandatory node directly in a choice's default case; same-module
  references from current to deprecated/obsolete (or deprecated to obsolete)
  typedefs, groupings, identities, and features; derived enumeration/bits
  restrictions in YANG 1.0; enum names that are empty or have leading or
  trailing whitespace; and an identityref default equal to its base.
  Vendor-compatible mode reports the cycles, version mismatches, and status
  references as warnings.
- `compat`: `IgnoreSubmoduleCircularDependencies` now has goyang's effect. A
  circular submodule include fails `Process()` without it; with it, `Process()`
  uses vendor-compatible loading and reports the cycle in `LoadReport()`.
- `datatree` holds leaf values in canonical form (decimal64 `45.50` → `45.5`,
  `0` → `0.0`; integers without sign or leading zeros; bits in position
  order), so `LeafValue`/`LeafListValues` and both output formats return
  canonical values; a value invalid for its type is kept as written.
- `datatree` sorts `ordered-by system` configuration lists and leaf-lists at
  parse time, so `Entries`/`LeafListValues` return canonical order.
- `datatree` XML identityref values resolve prefixes only against in-scope
  `xmlns` declarations, not the schema's import prefixes.
- The `datatree` differential lane parses each case against every implemented
  module (`ParseModules`), as the backend does, instead of guessing one module
  from the input, and reports a schema build failure as such.
- The `datatree-diff` lane runs `Tree.Validate` on every accept case before
  comparing output, so a flagged case fails if datatree rejects valid data.
- Codegen names every package-level identifier from one allocator per file,
  seeded with the runtime helper names. A colliding type family gets the
  smallest free numeric suffix, chosen in a canonical order (own-module nodes
  in schema order, then other modules by module name), so names depend only on
  the schema, not module load order. Schemas without collisions keep their
  names. Generated struct fields can no longer be named `ToXMLChecked` or
  `ToJSONIETFWithDefaults` (they get a `_` suffix, like `ToXML`).
- Generated identityref types no longer accept the base identity itself, only
  identities derived from it (RFC 7950 §9.10.2).
- Generated identityref JSON_IETF prefixes are relative to the module that
  defines the leaf, not the generated module (RFC 7951 §6.8). An identity from
  the leaf's own module is also accepted in its `module:identity` form.
- Generated `Validate` rejects anydata/anyxml content that is not a
  well-formed XML fragment (no XML declaration or DTD) or a single JSON value.
- Anydata/anyxml JSON parsed by generated code and nested more than 16 levels
  is written back compact instead of indented.
- CI pins every GitHub Action to a commit SHA, reads the Go version from
  `go/go.mod`, defaults to read-only `contents` permission (only the
  `conformance-artifact` job that attaches the release asset can write),
  verifies the gitleaks download checksum, and shuffles cgo-free test order.
- Codegen tests that build generated code run in parallel, and the
  context-deadline test no longer idles 5 s on `WaitDelay`.
- `scripts/green-bar.sh` no longer repeats the cgo-free vet and tests that
  `scripts/check-go-default-pure.sh` already runs.

### Fixed

- `compat` augment order depended on map iteration when
  `IgnoreDeviateNotSupported` was set.
- An ignored `deviate not-supported` in `compat` could leave references to the
  kept node failing validation.
- Leafrefs into `choice`/`case` data failed with `target not found`.
- `unknown prefix` diagnostics were classified `unknown` instead of
  `invalid_identifier`.
- A module-top-level `uses` of a grouping that itself contains `uses` failed
  with "only valid at module top level".
- Strict mode rejected an extension statement before `revision`, as in every
  OpenConfig module; RFC 7950 allows extension instances between any
  statements.
- Unprefixed names in a leafref path written in another module's grouping or
  typedef resolved in that module instead of the current node's (RFC 7950
  §6.4.1), in schema resolution and in `datatree` instance checks.
- Notifications from a grouping used at module top level were listed by
  `TopLevel()` instead of `Notifications()`.
- A revision-named file that does not parse reported "does not declare
  filename revision" instead of its parse error.
- Typedef, `if-feature`, and identity chains resolved in cubic time (a
  1000-typedef chain took 6 s; 5000 did not finish). Typedef resolution and
  feature validation and evaluation are memoized per definition during a
  build, so typedef and feature chains are linear; identity chains are
  quadratic, the size of the derived lists they expose.
- Error text depended on map iteration: `Build` with several unknown enabled
  features (now the first module in load order, then the first feature by
  name), `datatree.Parse` with several unknown JSON members (now the first in
  document order), and `compat` `FindModuleByNamespace` for a namespace shared
  by several modules (now the first two in load order).
- `(*Context)(nil).Lint()` panicked; a nil or closed context has no findings.
- An augment whose target another augment creates failed with `target not
  found` unless the creating augment happened to be applied first (within a
  module, or depending on `LoadModule` order). Augment targets now resolve to
  a fixpoint; contributions to one target keep module-load order, then source
  order. In vendor-compatible mode the local-name path fallback no longer
  claims a node before an exact target has been created.
- A `refine` `if-feature` was treated as a condition on the refine: with the
  feature disabled the target stayed in the schema and the refine's other
  properties were dropped. It now adds the `if-feature` to the target (RFC 7950
  §7.13.2), removing it from the effective schema when disabled, and augment or
  deviation paths into it are reported as feature exclusions.
- A `refine` of a grouping node excluded by the enabled feature set failed with
  `target not found`.
- Data nodes in different cases of a choice, or in a case and outside the
  choice, could share a name (RFC 7950 §6.2.1); they now fail as duplicate
  schema children.
- Identityref defaults in an import-only module's data nodes, or in grouping
  bodies checked before use, were rejected for naming an identity of a
  non-implemented module; libyang does not check them there either.
- With `RefImplemented`, an identityref default written in an import-only
  module's grouping or typedef did not implement the identity's module where
  it was instantiated.
- `Build` rejected an augment into another module when a mandatory node sat
  below a presence container, a list, or a case of the augment (for example
  `ietf-ip@2014-06-16`, RFC 7277). Only the augment's own nodes, through
  non-presence containers, are mandatory nodes (RFC 7950 §3, §7.17), as in
  libyang.
- A derived `range` or `length` using `min`/`max` over a restricted typedef
  failed as "not within the base restriction"; the keywords now stand for the
  restricted type's bounds (RFC 7950 sections 9.2.4 and 9.4.4).
- decimal64 range bounds outside the value space for the type's
  `fraction-digits` were accepted.
- `datatree` emitted `ordered-by system` lists and leaf-lists in input order
  instead of libyang's canonical order (I2); `ordered-by user` data keeps its
  exact input order.
- `datatree` identified list keys by local name, so an augmented child sharing
  a key's name could be ordered or uniqueness-checked as the key.
- `datatree` XML output of a foreign identityref lacked its `xmlns` prefix
  declaration, and instance-identifiers were not converted between XML
  prefixes and JSON_IETF module names (nor resolved for `require-instance`).
- `datatree` spent superlinear CPU parsing very long integer or decimal64 text;
  values over 256 characters are now rejected as invalid before parsing.
- `datatree` XML output escaped quotes in text and JSON_IETF output from XML
  input HTML-escaped `<`, `>`, and `&`, unlike libyang.
- `datatree` validated choice data as if every case were present: a mandatory
  leaf or `min-elements` list in an unselected case was reported, data from
  two cases of one choice and a missing mandatory choice passed, and
  `ApplyDefaults` filled defaults into every case. Only the selected case (or,
  with no case data, the default case) now applies (RFC 7950 §7.9).
- `datatree` never checked `unique` statements; they are now enforced,
  including leaves with a default value in use (RFC 7950 §7.8.3).
- `datatree` did not report a mandatory leaf, choice, or `min-elements` list
  under an absent non-presence container.
- `datatree` never checked leafref instances of leaf-list values, and compared
  leafref values by spelling, so an identityref leafref from another module
  (`"m:one"` against `"one"`) was falsely rejected.
- `datatree` rejected duplicate values in `config false` leaf-lists, which
  RFC 7950 §7.7.1 allows in state data.
- `datatree` accepted decimal64 values outside the range fraction-digits
  implies (for example `100.0` with `fraction-digits 18`).
- `datatree` `ApplyDefaults` ignored leaf-list defaults.
- Generated `UserOrderedVec` mutators edited a backing array shared with
  struct copies, so `Remove`, `InsertBefore`, `MoveBefore` or `InsertLast` on
  a copy could reorder or overwrite the original (I1). Every mutator now
  builds a fresh slice (copy-on-write); each mutation is O(n).
- Codegen dropped a leaf augmented into a list from another module when it
  shared a key's local name: list keys are now matched by module and name, so
  the leaf keeps its own field and field-order manifest entry after the keys,
  and never stands in for the key in sorting or duplicate-key validation.
  `CambiumMetadata` keys such a leaf, like any child that shares an earlier
  sibling's local name, as `module:name`, which also fixes the duplicate
  `case` that made same-named cross-module siblings fail to compile.
- Generated `bits` values were written in declaration order; they now list set
  bits in position order (RFC 7950 §9.7.2, matching libyang), including
  schema defaults. Parsing still accepts any order.
- Codegen gave distinct leaves with the same generated name one shared
  restriction, enumeration, bits, identityref or union type, merging their
  constraints. Every such leaf now has its own type.
- Generated code failed to compile when names collided across levels (for
  example `a-b/c` and `a/b-c`, a list `foo` and a container `foo-entry`, a
  node and a helper such as `CambiumStruct`), or when an enum name was not a Go
  identifier (`a/b`, `x+y`, `$`).
- When two other modules augmented the same local name into a struct, the
  one loaded first kept the plain field name and `CambiumMetadata` key; they
  are now ordered by module name. Root-level XML/JSON serializers read
  metadata by the plain wire name, so an imported top-level node sharing a
  local name with the module's own node was written with the wrong
  annotations.
- Generated anydata/anyxml `Validate` did not check content, so raw content
  could inject sibling XML or JSON. A deeply nested anydata value parsed from
  JSON_IETF re-serialized with quadratic indentation (54 KB in, 162 MB out).
- `scripts/check-go-default-pure.sh` listed dependencies only with
  `CGO_ENABLED=0`, which hides cgo files, so a dependency with a pure-Go
  fallback passed. It now also lists them with `CGO_ENABLED=1` and fails on any
  non-standard-library package with cgo files.
- `PUBLISHING.md` described a `0.1.0` release candidate and a deleted readiness
  note, and `go/internal/libyang/build.sh` referenced a nonexistent Rust build
  script.
- `libyangbackend` `LoadModule`/`LoadModuleFromPath` after the context had
  created a data tree let libyang recompile the schema under live trees, so a
  later `Serialize` failed and `Validate` crashed (SIGSEGV). The first data
  tree (`Parse`, `ParseOp`, `NewData`) now freezes the context permanently, and
  later loads fail with `ErrContextFrozen` (`CAMBIUM_E0001`), leaving the
  schema unchanged. Load every module before creating data.
- `LoadModuleFromPath` after `Close` now returns `ErrContextClosed` instead of
  passing a destroyed context to libyang.

## [go/v0.4.0] - 2026-07-02

### Added

- `gnmi` helper package emitting `ordered-by user` subtrees as one atomic
  JSON_IETF payload value (invariant I6), gated by the un-deferred
  `gnmi-ordered-atomic` conformance fixture.
- `cmd/cambium-ir`: pure-Go CLI exporting the versioned SchemaIR as JSON for
  downstream schema consumers.
- `SchemaIR.Errors` diagnostics field surfacing schema-rebuild failures;
  `LoadReport` gains the same rebuild-failure warning.
- Datatree XPath functions `re-match`, `bit-is-set`, `derived-from`, and
  `derived-from-or-self` (`deref` still skips).
- Datatree↔libyang differential conformance lane (`cambium datatree-diff`,
  per-case `datatree = true` opt-in) and a CI yanglint-oracle lane.
- Conformance corpus packaged as a versioned artifact
  (`scripts/package-conformance.py`, `conformance-artifact` workflow).
- Native Go fuzz targets for the pure parsers, characterization benchmarks for
  the hot paths, and OSV scanning for the vendored C submodules.
- `libyangbackend.UserOrderedList` staleness guard (`RuleCodeStale` after
  external tree mutations) and `libyang.ErrContextClosed` for post-`Close`
  context operations.
- Documented concurrency contract on `Context`, `DataTree`, `NodeRef`, and
  `UserOrderedList`, with race-detector stress tests.
- CI execution of zig/musl static Go test binaries for every test-bearing
  package in the module.
- Architecture decision records 0002–0005 (versioned SchemaIR export, payload-only
  gNMI helper, conformance-corpus authority, fail-closed FFI lifecycle), and a
  status-docs refresh reflecting the landed surfaces.

### Changed

- Every libyang FFI operation now pins its OS thread across the operation and
  its error retrieval, so diagnostics are always read from the correct
  per-thread error list; a validation failure with no retrievable diagnostics
  is now an explicit error instead of silent success.
- Deviate-type application order in `compat` is deterministic (declaration
  order, not map order).
- govulncheck scans the full module including the cgo tier; golden
  regeneration refuses to run when the repo-built yanglint oracle does not
  match the `/VERSIONS` pin.
- `conformance-tool.py gen` and `add` now share the same golden-generation path
  as the authoring library, including op-type and with-defaults handling.

### Fixed

- `RawDataTree.DiffApply` rejects diffs from a different context (undefined
  behavior in libyang), matching the existing `Merge`/`Diff` guards.
- Post-`Close` and concurrent-with-`Close` context operations are fail-closed
  instead of reaching freed C memory.
- `Context.NewData` after `Close` returns a closable tree shell whose
  context-dependent operations fail with `ErrContextClosed`; `libyangbackend`
  now re-exports the sentinel for public `errors.Is` checks.
- gNMI JSON_IETF atomic updates now reject predicated data paths with
  `RuleCodeDataPath`; callers must pass the list or leaf-list path so I6
  ordered values remain atomic.

## [go/v0.3.8] - 2026-06-26

Initial tracked release. See git history for earlier changes.
