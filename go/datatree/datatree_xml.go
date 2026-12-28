// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

// XML (de)serialization. Parsing decodes element text directly into neutral
// typed Values (see datatree_value.go), and serialization renders those Values
// back to element text and in-scope xmlns declarations. Element order, list
// keys-first, and leaf-list/list order follow the same ordered rules as JSON.

// --- parse -------------------------------------------------------------------

type xmlAttr struct {
	name   string
	ns     string
	prefix string
	value  string
}

type xmlPart struct {
	text string
	elem *xmlElem
}

// xmlElem is a generic parsed XML element: its local name plus either leaf text
// or ordered child elements.
type xmlElem struct {
	local string
	ns    string
	text  string
	attrs []xmlAttr
	kids  []*xmlElem
	parts []xmlPart   // populated lazily only for mixed content
	scope *xmlNSScope // namespace bindings in scope on the element
}

// xmlNSScope is one in-scope XML namespace binding, chained to the bindings of
// the enclosing elements, so a lookup walks outward as XML namespace scoping
// does. Leaf values that carry prefixes (identityref, instance-identifier)
// resolve them here: they are document bindings, unrelated to the schema's
// import prefixes (RFC 7950 §9.10.3, §9.13.2).
type xmlNSScope struct {
	parent *xmlNSScope
	prefix string // "" binds the default namespace
	uri    string
}

// namespace implements valueScope. An empty URI (xmlns="") unbinds.
func (s *xmlNSScope) namespace(prefix string) (string, bool) {
	for ; s != nil; s = s.parent {
		if s.prefix == prefix {
			return s.uri, s.uri != ""
		}
	}
	return "", false
}

// prefixFor returns the nearest non-empty prefix bound to uri that is not
// shadowed by a closer binding to another URI.
func (s *xmlNSScope) prefixFor(uri string) string {
	for cur := s; cur != nil; cur = cur.parent {
		if cur.prefix != "" && cur.uri == uri {
			if bound, ok := s.namespace(cur.prefix); ok && bound == uri {
				return cur.prefix
			}
		}
	}
	return ""
}

func withNSDecls(parent *xmlNSScope, attrs []xml.Attr) *xmlNSScope {
	s := parent
	for _, a := range attrs {
		switch {
		case a.Name.Space == "xmlns":
			s = &xmlNSScope{parent: s, prefix: a.Name.Local, uri: a.Value}
		case a.Name.Space == "" && a.Name.Local == "xmlns":
			s = &xmlNSScope{parent: s, uri: a.Value}
		}
	}
	return s
}

// valueScope resolves the prefixes inside a lexical identityref or
// instance-identifier value to namespace URIs ("" is the default namespace).
// XML element text resolves against the element's in-scope xmlns bindings;
// schema default values against the defining module's import prefixes.
type valueScope interface {
	namespace(prefix string) (string, bool)
}

// schemaScope resolves prefixes as YANG does in the statements of a module or submodule.
type schemaScope struct {
	prefixes interface {
		ResolvePrefix(string) (cambium.Module, bool)
	}
}

func (s schemaScope) module(prefix string) (cambium.Module, bool) {
	return s.prefixes.ResolvePrefix(prefix)
}

func (s schemaScope) namespace(prefix string) (string, bool) {
	if m, ok := s.module(prefix); ok {
		return m.Namespace(), true
	}
	return "", false
}

// defaultScope does the same for a default, but also accepts the name of an imported
// module.
type defaultScope struct {
	scope    cambium.PrefixScope
	fallback cambium.Module
}

func (s defaultScope) module(prefix string) (cambium.Module, bool) {
	if s.scope.Module().Name() != "" {
		if m, ok := s.scope.ResolvePrefix(prefix); ok {
			return m, true
		}
		for _, imp := range s.scope.Imports() {
			if imp.Name == prefix {
				return s.scope.ResolvePrefix(imp.Prefix)
			}
		}
		return cambium.Module{}, false
	}
	if m, ok := s.fallback.ResolvePrefix(prefix); ok {
		return m, true
	}
	for _, imp := range s.fallback.Imports() {
		if imp.Name == prefix {
			return s.fallback.ResolvePrefix(imp.Prefix)
		}
	}
	return cambium.Module{}, false
}

func (s defaultScope) namespace(prefix string) (string, bool) {
	if m, ok := s.module(prefix); ok {
		return m.Namespace(), true
	}
	return "", false
}

type xmlQName struct {
	local string
	ns    string
}

const maxXMLNestingDepth = 10000

func (s *schemaSet) parseXML(data []byte) (*Tree, error) {
	roots, err := decodeXMLForest(data)
	if err != nil {
		return nil, err
	}
	nodes, err := s.bindXML(flattenTopLevel(s.bound...), roots)
	if err != nil {
		return nil, err
	}
	return s.newTree(nodes)
}

// decodeXMLForest reads the (possibly multi-root) top-level elements; YANG data
// serializes top-level siblings as consecutive elements, which is a fragment
// rather than a single-rooted document.
func decodeXMLForest(data []byte) ([]*xmlElem, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var roots []*xmlElem
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("datatree: xml: %w", err)
		}
		if se, ok := tok.(xml.StartElement); ok {
			el, err := decodeXMLElem(dec, se, nil, 1)
			if err != nil {
				return nil, err
			}
			roots = append(roots, el)
			continue
		}
		switch t := tok.(type) {
		case xml.CharData:
			if strings.TrimSpace(string(t)) != "" {
				return nil, fmt.Errorf("datatree: xml: non-whitespace text outside the root element")
			}
		case xml.Directive:
			return nil, fmt.Errorf("datatree: xml: directives are not supported")
		}
	}
	return roots, nil
}

func decodeXMLElem(dec *xml.Decoder, start xml.StartElement, parent *xmlNSScope, depth int) (*xmlElem, error) {
	if depth > maxXMLNestingDepth {
		return nil, fmt.Errorf("datatree: xml: nesting exceeds %d", maxXMLNestingDepth)
	}
	scope := withNSDecls(parent, start.Attr)
	el := &xmlElem{local: start.Name.Local, ns: start.Name.Space, scope: scope}
	for _, a := range start.Attr {
		if a.Name.Space == "xmlns" || (a.Name.Space == "" && a.Name.Local == "xmlns") {
			continue
		}
		pfx := ""
		if a.Name.Space != "" && a.Name.Space != xmlReservedNS {
			pfx = scope.prefixFor(a.Name.Space)
		}
		el.attrs = append(el.attrs, xmlAttr{name: a.Name.Local, ns: a.Name.Space, prefix: pfx, value: a.Value})
	}
	var text strings.Builder
	var parts []xmlPart
	hasNonWSText := false
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("datatree: xml element %q: %w", el.local, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			kid, err := decodeXMLElem(dec, t, el.scope, depth+1)
			if err != nil {
				return nil, err
			}
			if parts == nil && hasNonWSText {
				parts = []xmlPart{{text: text.String()}}
			}
			el.kids = append(el.kids, kid)
			if parts != nil {
				parts = append(parts, xmlPart{elem: kid})
			}
		case xml.CharData:
			s := string(t)
			text.Write(t)
			nonWS := strings.TrimSpace(s) != ""
			if nonWS {
				hasNonWSText = true
			}
			if parts != nil {
				parts = append(parts, xmlPart{text: s})
			} else if nonWS && len(el.kids) > 0 {
				parts = make([]xmlPart, 0, len(el.kids)+1)
				for _, k := range el.kids {
					parts = append(parts, xmlPart{elem: k})
				}
				parts = append(parts, xmlPart{text: s})
			}
		case xml.EndElement:
			el.text = text.String()
			el.parts = parts
			return el, nil
		case xml.Directive:
			return nil, fmt.Errorf("datatree: xml element %q: directives are not supported", el.local)
		}
	}
}

// bindXML matches parsed elements to schema children by namespace URI and local
// name (grouping repeats for lists/leaf-lists), in schema declaration order.
// Elements with no matching schema node are an error.
func (s *schemaSet) bindXML(children []cambium.SchemaNodeRef, elems []*xmlElem) ([]*node, error) {
	byName := make(map[xmlQName][]*xmlElem, len(elems))
	for _, e := range elems {
		byName[xmlQName{local: e.local, ns: e.ns}] = append(byName[xmlQName{local: e.local, ns: e.ns}], e)
	}
	matched := make(map[*xmlElem]bool, len(elems))
	var out []*node
	for _, sn := range children {
		group := byName[schemaXMLName(sn)]
		if len(group) == 0 {
			continue
		}
		for _, e := range group {
			matched[e] = true
		}
		n, err := s.bindXMLNode(sn, group)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	for _, e := range elems {
		if !matched[e] {
			return nil, fmt.Errorf("datatree: unknown XML element %q in namespace %q (no matching schema node)", e.local, e.ns)
		}
	}
	return out, nil
}

func schemaXMLName(sn cambium.SchemaNodeRef) xmlQName {
	return xmlQName{local: sn.Name(), ns: sn.Namespace()}
}

func (s *schemaSet) bindXMLNode(sn cambium.SchemaNodeRef, group []*xmlElem) (*node, error) {
	n := newNode(sn)
	switch {
	case sn.IsLeaf():
		if err := requireSingleXML(sn, group); err != nil {
			return nil, err
		}
		if len(group[0].kids) > 0 {
			return nil, fmt.Errorf("datatree: XML leaf %q contains child elements", sn.Name())
		}
		n.kind = kindLeaf
		value, err := s.readText(sn, group[0].text, group[0].scope)
		if err != nil {
			return nil, err
		}
		n.value = value
		if n.annots, err = s.parseXMLAnnotations(group[0]); err != nil {
			return nil, err
		}
	case sn.IsLeafList():
		n.kind = kindLeafList
		var valueAnnots [][]annotation
		hasValueAnnots := false
		for i, e := range group {
			if len(e.kids) > 0 {
				return nil, fmt.Errorf("datatree: XML leaf-list %q contains child elements", sn.Name())
			}
			value, err := s.readText(sn, e.text, e.scope)
			if err != nil {
				return nil, err
			}
			n.values = append(n.values, value)
			annots, err := s.parseXMLAnnotations(e)
			if err != nil {
				return nil, err
			}
			if len(annots) > 0 {
				if valueAnnots == nil {
					valueAnnots = make([][]annotation, len(group))
				}
				valueAnnots[i] = annots
				hasValueAnnots = true
			}
		}
		if hasValueAnnots {
			n.valueAnnots = valueAnnots
		}
		sortSystemOrdered(sn, n)
	case sn.IsContainer():
		if err := requireSingleXML(sn, group); err != nil {
			return nil, err
		}
		if strings.TrimSpace(group[0].text) != "" {
			return nil, fmt.Errorf("datatree: XML container %q contains non-whitespace text", sn.Name())
		}
		n.kind = kindContainer
		annots, err := s.parseXMLAnnotations(group[0])
		if err != nil {
			return nil, err
		}
		n.annots = annots
		kids, err := s.bindXML(childRefs(sn.DataChildren(true)), group[0].kids)
		if err != nil {
			return nil, err
		}
		n.children = kids
	case sn.IsList():
		n.kind = kindList
		var entryAnnots [][]annotation
		hasEntryAnnots := false
		for i, e := range group {
			if strings.TrimSpace(e.text) != "" {
				return nil, fmt.Errorf("datatree: XML list %q entry contains non-whitespace text", sn.Name())
			}
			annots, err := s.parseXMLAnnotations(e)
			if err != nil {
				return nil, err
			}
			kids, err := s.bindXML(childRefs(sn.DataChildren(true)), e.kids)
			if err != nil {
				return nil, err
			}
			n.entries = append(n.entries, keysFirst(sn, kids))
			if len(annots) > 0 {
				if entryAnnots == nil {
					entryAnnots = make([][]annotation, len(group))
				}
				entryAnnots[i] = annots
				hasEntryAnnots = true
			}
		}
		if hasEntryAnnots {
			n.entryAnnots = entryAnnots
		}
		sortSystemOrdered(sn, n)
	case sn.IsAnyData(), sn.IsAnyXML():
		if err := requireSingleXML(sn, group); err != nil {
			return nil, err
		}
		if sn.IsAnyData() {
			n.kind = kindAnyData
		} else {
			n.kind = kindAnyXML
		}
		annots, err := s.parseXMLAnnotations(group[0])
		if err != nil {
			return nil, err
		}
		n.annots = annots
		v, err := parseOpaqueXML(group[0], sn.IsAnyData())
		if err != nil {
			return nil, err
		}
		n.any = v
	default:
		return nil, fmt.Errorf("datatree: unsupported node kind for %q in this slice", sn.Name())
	}
	return n, nil
}

func requireSingleXML(sn cambium.SchemaNodeRef, group []*xmlElem) error {
	if len(group) <= 1 {
		return nil
	}
	return fmt.Errorf("datatree: duplicate XML element %q in namespace %q", sn.Name(), sn.Namespace())
}

// --- serialize ---------------------------------------------------------------

func serializeXMLRoots(schema *schemaSet, roots []*node) ([]byte, error) {
	var b bytes.Buffer
	for _, n := range roots {
		if err := writeXMLNode(&b, schema, n, ""); err != nil {
			return nil, err
		}
	}
	return b.Bytes(), nil
}

func writeXMLNode(b *bytes.Buffer, schema *schemaSet, n *node, parentNS string) error {
	switch n.kind {
	case kindLeaf:
		text, decls := xmlLeafText(n.value, n.schema.Module())
		writeXMLLeaf(b, n, parentNS, text, decls, n.annots)
	case kindLeafList:
		for i, v := range n.values {
			text, decls := xmlLeafText(v, n.schema.Module())
			writeXMLLeaf(b, n, parentNS, text, decls, annotsAt(n.valueAnnots, i))
		}
	case kindContainer, kindRPC, kindAction, kindNotification:
		writeXMLOpen(b, n, parentNS, n.annots)
		for _, c := range n.children {
			if err := writeXMLNode(b, schema, c, n.namespace); err != nil {
				return err
			}
		}
		writeXMLClose(b, n)
	case kindList:
		for i, entry := range n.entries {
			writeXMLOpen(b, n, parentNS, annotsAt(n.entryAnnots, i))
			for _, c := range entry {
				if err := writeXMLNode(b, schema, c, n.namespace); err != nil {
					return err
				}
			}
			writeXMLClose(b, n)
		}
	case kindAnyData, kindAnyXML:
		return writeOpaqueXML(b, schema, n, parentNS)
	}
	return nil
}

func writeXMLLeaf(b *bytes.Buffer, n *node, parentNS, text string, decls []xmlNSDecl, annots []annotation) {
	b.WriteByte('<')
	b.WriteString(n.name)
	writeXMLNS(b, n, parentNS)
	writeXMLDeclsAndAttrs(b, n.schema.Module(), decls, annots)
	if text == "" {
		b.WriteString("/>")
		return
	}
	b.WriteByte('>')
	b.WriteString(escapeXMLText(text))
	writeXMLClose(b, n)
}

func writeXMLOpen(b *bytes.Buffer, n *node, parentNS string, annots []annotation) {
	b.WriteByte('<')
	b.WriteString(n.name)
	writeXMLNS(b, n, parentNS)
	writeXMLDeclsAndAttrs(b, n.schema.Module(), nil, annots)
	b.WriteByte('>')
}

func writeXMLClose(b *bytes.Buffer, n *node) {
	b.WriteString("</")
	b.WriteString(n.name)
	b.WriteByte('>')
}

// writeXMLNS emits an xmlns declaration when the node's namespace differs from
// the enclosing element's (always at the root, where parentNS is "").
func writeXMLNS(b *bytes.Buffer, n *node, parentNS string) {
	if n.namespace != "" && n.namespace != parentNS {
		b.WriteString(` xmlns="`)
		b.WriteString(escapeXMLAttr(n.namespace))
		b.WriteByte('"')
	}
}

// xmlNSDecl is a prefixed namespace declaration a leaf value needs on its own
// element.
type xmlNSDecl struct{ prefix, uri string }

// xmlLeafText renders a value of a leaf or leaf-list as XML text. Values that name
// identities or data nodes of another module are written with each such module's own
// prefix, declared on the value's element, as libyang prints them. An identity of the
// leaf's own module needs none.
func xmlLeafText(v leafValue, leafModule cambium.Module) (string, []xmlNSDecl) {
	about := v.details()
	if about.xml != nil {
		return about.xml.text, about.xml.declarations
	}
	if v.val.kind == ValueIdentityref {
		if v.val.id.Module() == leafModule {
			return v.val.id.Name(), nil
		}
		if form, ok := v.xmlForm(""); ok {
			return form.text, form.declarations
		}
	}
	if about.path != nil {
		if form, ok := v.xmlForm(""); ok {
			return form.text, form.declarations
		}
	}
	return v.val.CanonicalString(), nil
}

// Escaping matches libyang's printer (lyxml_dump_text): element text escapes
// &, < and > (the last only for readability); attribute values, which are
// double-quoted, also escape ".
var (
	xmlTextEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	xmlAttrEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
)

func escapeXMLText(s string) string { return xmlTextEscaper.Replace(s) }

func escapeXMLAttr(s string) string { return xmlAttrEscaper.Replace(s) }
