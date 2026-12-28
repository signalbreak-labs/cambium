// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

// Package datatree is a pure-Go, cgo-free generic data tree for YANG instance
// data. It parses a document against a Cambium schema into an ordered tree and
// serializes it back in effective schema declaration order, so it requires no
// libyang/cgo for generic data round-tripping.
//
// Experimental: this package's public API and internal value representation are unstable and will change without notice; see the repository README "capability tiers" table.
//
// Order is structural here exactly as in the schema tier: a node's children are
// stored as an ordered slice (never a map as the traversal source), output
// follows schema declaration order (invariant I2), and list keys are emitted
// first in key-statement order (I3). ordered-by user list entries and leaf-list
// values keep their input order (I1); ordered-by system ones are put in the
// canonical order libyang uses, by key or value per type (I2). Input member
// order is irrelevant — output order comes from the schema.
//
// Parse binds one module. ParseModules binds several, for a document whose
// top-level nodes come from different modules; those are grouped by module,
// modules in name order, as libyang orders them.
//
// JSON_IETF (RFC 7951) and XML round-trip containers, leaves, leaf-lists, and
// lists. Leaf values are held as format-neutral typed Values (canonical RFC 7950
// forms, as libyang stores them), with JSON_IETF and XML encoding/decoding kept
// strictly at the format codecs; identityref and
// instance-identifier prefixes are converted between XML namespace prefixes
// and JSON_IETF module names at the format boundary. choice and case nodes
// have no data node of their own, so a case's data sits flattened among its
// parent's children (RFC 7950 section 7.9); Validate and ApplyDefaults derive
// the selected case from that data. anydata/anyxml are stored as a
// format-neutral structured opaque tree across JSON_IETF and XML (including
// namespaces, attributes, mixed anyxml in XML, and cross-format conversion
// where representable) and are never schema-validated. ParseOp and
// ParseOpModules decode RPC input, RPC/action replies, and top-level or nested
// notifications preserving effective schema declaration order (invariant I4).
// RFC 7952 metadata annotations (md:annotation) are stored structurally on each
// node (and per leaf-list element or list entry), round-trip through XML and
// JSON_IETF, participate in type and instance-identifier validation, and are
// queryable through the XPath attribute (@) axis. SerializeWithOptions supports
// non-mutating RFC 6243 with-defaults output modes (explicit, trim, report-all,
// and report-all-tagged). New, NewModules, Duplicate, AddDefaults, Get, TryGet,
// Exists, RootRefs, Select, Slice, NewPath, SetValue, RemovePath, UnlinkPath,
// positional UserOrderedList and UserOrderedLeafList handles, Diff, DiffApply,
// and Merge provide the full pure-Go mutable data-tree API with generation-
// checked NodeRef handles (CAMBIUM_E0007 when stale).
package datatree

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

// Format selects a data encoding.
type Format int

const (
	// FormatJSONIETF is RFC 7951 JSON encoding.
	FormatJSONIETF Format = iota
	// FormatXML is RFC 7950 / NETCONF-style XML encoding.
	FormatXML
)

// Tree is an ordered, schema-bound generic data tree. Tree values are mutable
// and are not concurrency-safe; give each goroutine its own parsed tree or guard
// access externally.
type Tree struct {
	schema *schemaSet
	roots  []*node
	opType OpType
	gen    uint64
}

func (t *Tree) bumpGen() {
	t.gen++
}

func newError(code cambium.RuleCode, op string, err error) error {
	if err == nil {
		return nil
	}
	return &cambium.Error{Code: code, Op: op, Err: err}
}

type nodeKind int

const (
	kindLeaf nodeKind = iota
	kindLeafList
	kindContainer
	kindList
	kindAnyData
	kindAnyXML
	kindRPC
	kindAction
	kindNotification
)

// node is one data node. Children/entries are stored in the order they will be
// serialized (schema declaration order, keys first for list entries).
type node struct {
	name      string // schema node local name
	module    string // module name owning this node (for JSON_IETF qualification)
	namespace string // module namespace URI (for XML xmlns)
	kind      nodeKind
	schema    cambium.SchemaNodeRef // the schema node this data node instantiates
	opPayload cambium.SchemaNodeRef // input/output/notification schema for op nodes

	value    leafValue   // kindLeaf: the scalar
	values   []leafValue // kindLeafList: ordered values
	children []*node     // kindContainer: ordered children
	entries  [][]*node   // kindList: each entry is its ordered child nodes
	added    bool        // by ApplyDefaults (or validationView), which decides about it again in the next call
	dropped  bool        // conditional absent non-presence container rejected by settle

	// anydata/anyxml format-neutral opaque content tree.
	any *opaqueValue

	// RFC 7952 metadata annotations attached structurally to this node.
	annots      []annotation   // leaf, container, anydata, anyxml, or operation node
	valueAnnots [][]annotation // kindLeafList: parallel to values (nil if none)
	entryAnnots [][]annotation // kindList: parallel to entries (nil if none)
}

// leafValue is a leaf or leaf-list value: its format-neutral typed Value, and
// what that Value does not tell about the value as it was written (see valueReader).
type leafValue struct {
	val   Value
	about *valueDetails // nil for most values, which keeps them small
}

type valueDetails struct {
	// member is the type in a union that the value belongs to, or nil. The canonical
	// form can also be valid for a member that comes earlier.
	member *leafType

	// textOnly tells that a leafref to a union needs a leaf with the same text, whatever the
	// member type there is (see withTextOnly).
	textOnly bool

	path *instancePath // of an instance-identifier, or nil

	// readings has the values that the text can mean if the tree decides which one
	// counts (see dataView.settle), in the order of the members of the union. The last one
	// does if no other does. Each of them has all readings too, so that the next
	// validation can decide again.
	readings []leafValue

	// written is the value as it was written, or nil if the usual form of the value is
	// surely read as the same value. Else xml is the form in XML that is, and jsonText
	// holds the JSON_IETF string override (see spell). It is also nil once no change of
	// the tree can make a difference to these forms.
	written  *valueReader
	xml      *xmlForm
	jsonText string
}

var noDetails valueDetails

func (v leafValue) details() *valueDetails {
	if v.about == nil {
		return &noDetails
	}
	return v.about
}

type nodeKey struct {
	module string
	name   string
}

func schemaNodeKey(sn cambium.SchemaNodeRef) nodeKey {
	return nodeKey{module: sn.Module().Name(), name: sn.Name()}
}

func dataNodeKey(n *node) nodeKey {
	if n == nil {
		return nodeKey{}
	}
	return nodeKey{module: n.module, name: n.name}
}

// Parse decodes data against schema m into an ordered Tree. Every top-level
// node must belong to m; ParseModules accepts a document whose top-level nodes
// come from several modules.
func Parse(m cambium.Module, f Format, data []byte) (*Tree, error) {
	return parseTree([]cambium.Module{m}, f, data)
}

// parseTree decodes data into a Tree bound to mods, which are in top-level
// order.
func parseTree(mods []cambium.Module, f Format, data []byte) (*Tree, error) {
	s := newSchemaSet(mods)
	switch f {
	case FormatJSONIETF:
		raw, err := decodeJSONObject("root", data)
		if err != nil {
			return nil, err
		}
		roots, _, err := s.parseChildren(flattenTopLevel(mods...), raw, "", false)
		if err != nil {
			return nil, err
		}
		return s.newTree(roots)
	case FormatXML:
		return s.parseXML(data)
	default:
		return nil, fmt.Errorf("datatree: unsupported format %d", f)
	}
}

func (s *schemaSet) newTree(roots []*node) (*Tree, error) {
	t := &Tree{schema: s, roots: roots, gen: 1}
	if err := t.settle(); err != nil {
		return nil, err
	}
	return t, nil
}

// parseChildren builds nodes for the schema children present in raw, in schema
// declaration order. Unknown members (not matching any schema child) are an
// error, so no data is silently dropped; the first one in document order is
// reported.
func (s *schemaSet) parseChildren(children []cambium.SchemaNodeRef, raw jsonObject, parentModule string, allowSelfMeta bool) ([]*node, []annotation, error) {
	consumed := make(map[string]bool, len(raw.members))
	var selfAnnots []annotation
	if allowSelfMeta {
		if metaRaw, ok := raw.members["@"]; ok {
			consumed["@"] = true
			var err error
			selfAnnots, err = s.parseAnnotationObjectJSON("metadata", metaRaw)
			if err != nil {
				return nil, nil, err
			}
		}
	}
	var out []*node
	for _, sn := range children {
		member, val, ok := lookupMember(sn, raw.members, parentModule)
		if !ok {
			continue
		}
		consumed[member] = true
		var metaRaw json.RawMessage
		if sn.IsLeaf() || sn.IsLeafList() || sn.IsAnyData() || sn.IsAnyXML() {
			metaMember, mr, mok, err := lookupAnnotationMember(sn, raw, parentModule)
			if err != nil {
				return nil, nil, err
			}
			if mok {
				consumed[metaMember] = true
				metaRaw = mr
			}
		}
		n, err := s.parseNodeWithMeta(sn, val, metaRaw)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, n)
	}
	for _, key := range raw.names {
		if !consumed[key] {
			return nil, nil, fmt.Errorf("datatree: unknown member %q (no matching schema node)", key)
		}
	}
	return out, selfAnnots, nil
}

// lookupMember returns the raw value for a schema node under its
// module-qualified JSON_IETF name ("module:name"), or under its bare local name
// only when the node is in the same module as the enclosing data node. Root
// members are therefore always qualified, and augmentation/module-change children
// cannot be accidentally matched by bare local-name collisions.
func lookupMember(sn cambium.SchemaNodeRef, raw map[string]json.RawMessage, parentModule string) (member string, val json.RawMessage, ok bool) {
	qualified := sn.Module().Name() + ":" + sn.Name()
	if v, ok := raw[qualified]; ok {
		return qualified, v, true
	}
	if parentModule != "" && sn.Module().Name() == parentModule {
		v, ok := raw[sn.Name()]
		if !ok {
			return "", nil, false
		}
		return sn.Name(), v, true
	}
	return "", nil, false
}

// flattenTopLevel returns the modules' top-level data nodes, module after
// module in the order given, with choice/case nodes flattened away (their data
// children spliced in at the choice's position), matching how
// SchemaNodeRef.DataChildren(true) treats nested levels. TopLevel() alone does
// not flatten, so without this a leaf inside a top-level choice would be
// unreachable.
func flattenTopLevel(mods ...cambium.Module) []cambium.SchemaNodeRef {
	var out []cambium.SchemaNodeRef
	for _, m := range mods {
		for n := range m.TopLevel().Iter() {
			out = appendFlattened(out, n)
		}
	}
	return out
}

func appendFlattened(out []cambium.SchemaNodeRef, n cambium.SchemaNodeRef) []cambium.SchemaNodeRef {
	if n.IsChoice() || n.IsCase() {
		for c := range n.DataChildren(true).Iter() {
			out = appendFlattened(out, c)
		}
		return out
	}
	return append(out, n)
}

func childRefs(children cambium.SchemaChildren) []cambium.SchemaNodeRef {
	var out []cambium.SchemaNodeRef
	for n := range children.Iter() {
		out = append(out, n)
	}
	return out
}

func (s *schemaSet) parseNodeWithMeta(sn cambium.SchemaNodeRef, raw, metaRaw json.RawMessage) (*node, error) {
	n := newNode(sn)
	switch {
	case sn.IsLeaf():
		n.kind = kindLeaf
		in, err := decodeJSONRawInput(raw)
		if err != nil {
			return nil, fmt.Errorf("datatree: leaf %q: %w", sn.Name(), err)
		}
		if n.value, err = s.readJSON(sn, in); err != nil {
			return nil, err
		}
		if len(metaRaw) > 0 {
			if n.annots, err = s.parseAnnotationObjectJSON(fmt.Sprintf("leaf %q metadata", sn.Name()), metaRaw); err != nil {
				return nil, err
			}
		}
	case sn.IsLeafList():
		n.kind = kindLeafList
		elems, err := splitArray(raw)
		if err != nil {
			return nil, fmt.Errorf("datatree: leaf-list %q: %w", sn.Name(), err)
		}
		for _, e := range elems {
			in, err := decodeJSONRawInput(e)
			if err != nil {
				return nil, fmt.Errorf("datatree: leaf-list %q element: %w", sn.Name(), err)
			}
			value, err := s.readJSON(sn, in)
			if err != nil {
				return nil, err
			}
			n.values = append(n.values, value)
		}
		if len(metaRaw) > 0 {
			if n.valueAnnots, err = s.parseLeafListAnnotationsJSON(sn, metaRaw, len(n.values)); err != nil {
				return nil, err
			}
		}
		sortSystemOrdered(sn, n)
	case sn.IsContainer():
		n.kind = kindContainer
		obj, err := decodeJSONObject(fmt.Sprintf("container %q", sn.Name()), raw)
		if err != nil {
			return nil, err
		}
		kids, selfAnnots, err := s.parseChildren(childRefs(sn.DataChildren(true)), obj, sn.Module().Name(), true)
		if err != nil {
			return nil, err
		}
		n.children = kids
		n.annots = selfAnnots
	case sn.IsList():
		n.kind = kindList
		elems, err := splitArray(raw)
		if err != nil {
			return nil, fmt.Errorf("datatree: list %q: %w", sn.Name(), err)
		}
		var entryAnnots [][]annotation
		hasEntryAnnots := false
		for i, e := range elems {
			obj, err := decodeJSONObject(fmt.Sprintf("list %q entry", sn.Name()), e)
			if err != nil {
				return nil, err
			}
			kids, selfAnnots, err := s.parseChildren(childRefs(sn.DataChildren(true)), obj, sn.Module().Name(), true)
			if err != nil {
				return nil, err
			}
			n.entries = append(n.entries, keysFirst(sn, kids))
			if len(selfAnnots) > 0 {
				if entryAnnots == nil {
					entryAnnots = make([][]annotation, len(elems))
				}
				entryAnnots[i] = selfAnnots
				hasEntryAnnots = true
			}
		}
		if hasEntryAnnots {
			n.entryAnnots = entryAnnots
		}
		sortSystemOrdered(sn, n)
	case sn.IsAnyData():
		n.kind = kindAnyData
		v, err := parseOpaqueJSON(raw)
		if err != nil {
			return nil, fmt.Errorf("datatree: anydata %q: %w", sn.Name(), err)
		}
		n.any = v
		if len(metaRaw) > 0 {
			if n.annots, err = s.parseAnnotationObjectJSON(fmt.Sprintf("anydata %q metadata", sn.Name()), metaRaw); err != nil {
				return nil, err
			}
		}
	case sn.IsAnyXML():
		n.kind = kindAnyXML
		v, err := parseOpaqueJSON(raw)
		if err != nil {
			return nil, fmt.Errorf("datatree: anyxml %q: %w", sn.Name(), err)
		}
		n.any = v
		if len(metaRaw) > 0 {
			if n.annots, err = s.parseAnnotationObjectJSON(fmt.Sprintf("anyxml %q metadata", sn.Name()), metaRaw); err != nil {
				return nil, err
			}
		}
	default:
		return nil, fmt.Errorf("datatree: unsupported node kind for %q in this slice", sn.Name())
	}
	return n, nil
}

func newNode(sn cambium.SchemaNodeRef) *node {
	return &node{name: sn.Name(), module: sn.Module().Name(), namespace: sn.Namespace(), schema: sn}
}

// keysFirst reorders a list entry's child nodes so the key leaves come first in
// key-statement order (invariant I3), followed by the remaining children in
// their original (declaration) order. Keys are matched by qualified (module,
// name) identity, so a leaf augmented into the list from another module that
// shares a key's local name stays with the non-key children.
func keysFirst(list cambium.SchemaNodeRef, kids []*node) []*node {
	keys := childRefs(list.ListKeys())
	if len(keys) == 0 {
		return kids
	}
	rank := make(map[nodeKey]int, len(keys))
	for i, k := range keys {
		rank[schemaNodeKey(k)] = i
	}
	ordered := make([]*node, len(kids))
	copy(ordered, kids)
	sort.SliceStable(ordered, func(i, j int) bool {
		ri, iok := rank[dataNodeKey(ordered[i])]
		rj, jok := rank[dataNodeKey(ordered[j])]
		switch {
		case iok && jok:
			return ri < rj // both keys: key-statement order
		case iok != jok:
			return iok // keys before non-keys
		default:
			return false // non-keys keep declaration order (stable sort)
		}
	})
	return ordered
}

// Serialize encodes the tree in schema declaration order.
func (t *Tree) Serialize(f Format) ([]byte, error) {
	return serializeRoots(f, t.schema, t.roots)
}

func serializeRoots(f Format, schema *schemaSet, roots []*node) ([]byte, error) {
	switch f {
	case FormatJSONIETF:
		var b bytes.Buffer
		if err := writeObject(&b, schema, roots, "", nil); err != nil {
			return nil, err
		}
		return b.Bytes(), nil
	case FormatXML:
		return serializeXMLRoots(schema, roots)
	default:
		return nil, fmt.Errorf("datatree: unsupported format %d", f)
	}
}

// writeObject emits an ordered JSON object. parentModule is the module of the
// enclosing node ("" at the root, which forces every top-level member to be
// module-qualified per RFC 7951 §4).
func writeObject(b *bytes.Buffer, schema *schemaSet, nodes []*node, parentModule string, selfAnnots []annotation) error {
	b.WriteByte('{')
	first := true
	if len(selfAnnots) > 0 {
		b.WriteString(`"@":`)
		writeAnnotationObjectJSON(b, selfAnnots)
		first = false
	}
	for _, n := range nodes {
		if !first {
			b.WriteByte(',')
		}
		first = false
		name := memberName(n, parentModule)
		b.WriteString(strconvQuote(name))
		b.WriteByte(':')
		if err := writeValue(b, schema, n); err != nil {
			return err
		}
		switch n.kind {
		case kindLeaf, kindAnyData, kindAnyXML:
			if len(n.annots) > 0 {
				b.WriteByte(',')
				b.WriteString(strconvQuote("@" + name))
				b.WriteByte(':')
				writeAnnotationObjectJSON(b, n.annots)
			}
		case kindLeafList:
			if hasAnyAnnotations(n.valueAnnots) {
				b.WriteByte(',')
				b.WriteString(strconvQuote("@" + name))
				b.WriteByte(':')
				writeLeafListAnnotationsJSON(b, n.valueAnnots, len(n.values))
			}
		}
	}
	b.WriteByte('}')
	return nil
}

func memberName(n *node, parentModule string) string {
	if n.module != parentModule {
		return n.module + ":" + n.name
	}
	return n.name
}

func writeValue(b *bytes.Buffer, schema *schemaSet, n *node) error {
	switch n.kind {
	case kindLeaf:
		b.Write(encodeLeafJSON(n.value, n.schema))
	case kindLeafList:
		b.WriteByte('[')
		for i, v := range n.values {
			if i > 0 {
				b.WriteByte(',')
			}
			b.Write(encodeLeafJSON(v, n.schema))
		}
		b.WriteByte(']')
	case kindContainer, kindRPC, kindAction, kindNotification:
		return writeObject(b, schema, n.children, n.module, n.annots)
	case kindList:
		b.WriteByte('[')
		for i, entry := range n.entries {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := writeObject(b, schema, entry, n.module, annotsAt(n.entryAnnots, i)); err != nil {
				return err
			}
		}
		b.WriteByte(']')
	case kindAnyData, kindAnyXML:
		return writeOpaqueJSON(b, schema, n)
	}
	return nil
}

func compactJSON(raw json.RawMessage) (json.RawMessage, error) {
	var b bytes.Buffer
	if err := json.Compact(&b, raw); err != nil {
		return nil, err
	}
	return json.RawMessage(b.Bytes()), nil
}

// decodeJSONRawInput decodes one compact JSON scalar/value token into a neutral
// rawInput at the JSON codec boundary so downstream value logic never imports
// encoding/json.
func decodeJSONRawInput(raw json.RawMessage) (rawInput, error) {
	compact, err := compactJSON(raw)
	if err != nil {
		return rawInput{}, err
	}
	s := string(compact)
	switch {
	case s == "":
		return rawInput{wire: rawJSONOther}, nil
	case s[0] == '"':
		var decoded string
		if err := json.Unmarshal(compact, &decoded); err != nil {
			return rawInput{}, err
		}
		return rawInput{wire: rawJSONString, text: decoded, jsonRaw: s}, nil
	case s == "true" || s == "false":
		return rawInput{wire: rawJSONBool, text: s, jsonRaw: s}, nil
	case s == "[null]":
		return rawInput{wire: rawJSONEmpty, text: "", jsonRaw: s}, nil
	case s == "null":
		return rawInput{wire: rawJSONNull, text: "null", jsonRaw: s}, nil
	case s[0] == '-' || (s[0] >= '0' && s[0] <= '9'):
		return rawInput{wire: rawJSONNumber, text: s, jsonRaw: s}, nil
	default:
		return rawInput{wire: rawJSONOther, text: s, jsonRaw: s}, nil
	}
}

func splitArray(raw json.RawMessage) ([]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, fmt.Errorf("expected JSON array")
	}
	var elems []json.RawMessage
	if err := json.Unmarshal(trimmed, &elems); err != nil {
		return nil, err
	}
	return elems, nil
}

// jsonObject is a decoded JSON object. members is a lookup cache; names keeps
// the member names in document order for anything that reaches an error.
type jsonObject struct {
	members map[string]json.RawMessage
	names   []string
}

func decodeJSONObject(context string, raw []byte) (jsonObject, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return jsonObject{}, fmt.Errorf("datatree: %s: %w", context, err)
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return jsonObject{}, fmt.Errorf("datatree: %s: expected JSON object", context)
	}
	obj := jsonObject{members: make(map[string]json.RawMessage)}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return jsonObject{}, fmt.Errorf("datatree: %s: read member name: %w", context, err)
		}
		key, ok := tok.(string)
		if !ok {
			return jsonObject{}, fmt.Errorf("datatree: %s: expected JSON object member name", context)
		}
		if _, exists := obj.members[key]; exists {
			return jsonObject{}, fmt.Errorf("datatree: %s: duplicate member %q", context, key)
		}
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return jsonObject{}, fmt.Errorf("datatree: %s member %q: %w", context, key, err)
		}
		obj.members[key] = val
		obj.names = append(obj.names, key)
	}
	tok, err = dec.Token()
	if err != nil {
		return jsonObject{}, fmt.Errorf("datatree: %s: close object: %w", context, err)
	}
	delim, ok = tok.(json.Delim)
	if !ok || delim != '}' {
		return jsonObject{}, fmt.Errorf("datatree: %s: expected end of JSON object", context)
	}
	if tok, err = dec.Token(); err != io.EOF {
		if err != nil {
			return jsonObject{}, fmt.Errorf("datatree: %s: trailing data: %w", context, err)
		}
		return jsonObject{}, fmt.Errorf("datatree: %s: unexpected trailing JSON token %v", context, tok)
	}
	return obj, nil
}

// strconvQuote JSON-quotes a member name. Member names are YANG identifiers
// (optionally module-qualified), so they need no escaping, but we route through
// the JSON encoder to stay correct if that ever changes.
func strconvQuote(s string) string {
	if !strings.ContainsAny(s, `"\`+"\n\r\t") {
		return `"` + s + `"`
	}
	encoded, _ := json.Marshal(s)
	return string(encoded)
}
