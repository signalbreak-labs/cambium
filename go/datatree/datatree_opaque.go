// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

const (
	maxOpaqueNestingDepth = 10000
	xmlReservedNS         = "http://www.w3.org/XML/1998/namespace"
)

type opaqueKind uint8

const (
	opaqueEmpty opaqueKind = iota
	opaqueObject
	opaqueArray
	opaqueString
	opaqueNumber
	opaqueBool
	opaqueNull
	opaqueMixed
)

type opaqueAttr struct {
	name   string
	ns     string
	prefix string
	value  string
}

type opaqueValue struct {
	kind     opaqueKind
	name     string
	module   string
	ns       string
	attrs    []opaqueAttr
	text     string
	boolean  bool
	children []*opaqueValue
	fromXML  bool
	rawJSON  []byte
}

func (o *opaqueValue) isEmpty() bool {
	return o == nil || o.kind == opaqueEmpty || (o.kind == opaqueObject && len(o.children) == 0)
}

func cloneOpaque(o *opaqueValue) *opaqueValue {
	if o == nil {
		return nil
	}
	cp := *o
	cp.attrs = slices.Clone(o.attrs)
	cp.rawJSON = slices.Clone(o.rawJSON)
	if len(o.children) > 0 {
		cp.children = make([]*opaqueValue, len(o.children))
		for i, ch := range o.children {
			cp.children[i] = cloneOpaque(ch)
		}
	}
	return &cp
}

func sameOpaque(a, b *opaqueValue) bool {
	if a.isEmpty() && b.isEmpty() {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	if a.kind != b.kind || a.name != b.name || a.module != b.module || a.ns != b.ns ||
		a.text != b.text || a.boolean != b.boolean || !slices.Equal(a.attrs, b.attrs) ||
		!slices.Equal(a.rawJSON, b.rawJSON) || len(a.children) != len(b.children) {
		return false
	}
	for i := range a.children {
		if !sameOpaque(a.children[i], b.children[i]) {
			return false
		}
	}
	return true
}

func parseOpaqueJSON(raw json.RawMessage) (*opaqueValue, error) {
	compact, err := compactJSON(raw)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(compact))
	dec.UseNumber()
	val, err := decodeOpaqueJSONValue(dec, 1)
	if err != nil {
		return nil, err
	}
	val.rawJSON = compact
	return val, nil
}

func decodeOpaqueJSONValue(dec *json.Decoder, depth int) (*opaqueValue, error) {
	if depth > maxOpaqueNestingDepth {
		return nil, fmt.Errorf("opaque JSON nesting exceeds %d", maxOpaqueNestingDepth)
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			seen := make(map[string]bool)
			var children []*opaqueValue
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, ok := keyTok.(string)
				if !ok {
					return nil, fmt.Errorf("expected JSON object member name")
				}
				if seen[key] {
					return nil, fmt.Errorf("duplicate member %q in opaque JSON object", key)
				}
				seen[key] = true
				child, err := decodeOpaqueJSONValue(dec, depth+1)
				if err != nil {
					return nil, err
				}
				if mod, local, qualified := strings.Cut(key, ":"); qualified && mod != "" && local != "" && !strings.Contains(local, ":") {
					child.module, child.name = mod, local
				} else {
					child.name = key
				}
				children = append(children, child)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			if len(children) == 0 {
				return &opaqueValue{kind: opaqueEmpty}, nil
			}
			return &opaqueValue{kind: opaqueObject, children: children}, nil
		case '[':
			var children []*opaqueValue
			for dec.More() {
				item, err := decodeOpaqueJSONValue(dec, depth+1)
				if err != nil {
					return nil, err
				}
				children = append(children, item)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return &opaqueValue{kind: opaqueArray, children: children}, nil
		default:
			return nil, fmt.Errorf("unexpected JSON delimiter %q", t)
		}
	case string:
		return &opaqueValue{kind: opaqueString, text: t}, nil
	case json.Number:
		return &opaqueValue{kind: opaqueNumber, text: t.String()}, nil
	case bool:
		return &opaqueValue{kind: opaqueBool, boolean: t}, nil
	case nil:
		return &opaqueValue{kind: opaqueNull}, nil
	default:
		return nil, fmt.Errorf("unexpected JSON token %T", tok)
	}
}

func parseOpaqueXML(el *xmlElem, isAnyData bool) (*opaqueValue, error) {
	if isAnyData {
		if len(el.parts) > 0 {
			return nil, fmt.Errorf("datatree: anydata %q does not allow mixed XML content", el.local)
		}
		if len(el.kids) == 0 && strings.TrimSpace(el.text) != "" {
			return nil, fmt.Errorf("datatree: anydata %q does not allow bare text content", el.local)
		}
	}
	return xmlBodyToOpaque(el, isAnyData)
}

func xmlBodyToOpaque(el *xmlElem, isAnyData bool) (*opaqueValue, error) {
	if len(el.parts) > 0 {
		if isAnyData {
			return nil, fmt.Errorf("datatree: anydata element %q does not allow mixed XML content", el.local)
		}
		children := make([]*opaqueValue, 0, len(el.parts))
		for _, part := range el.parts {
			if part.elem == nil {
				children = append(children, &opaqueValue{kind: opaqueString, text: part.text, fromXML: true})
				continue
			}
			child, err := xmlElemToOpaque(part.elem, isAnyData)
			if err != nil {
				return nil, err
			}
			children = append(children, child)
		}
		return &opaqueValue{kind: opaqueMixed, children: children, fromXML: true}, nil
	}
	if len(el.kids) > 0 {
		children := make([]*opaqueValue, 0, len(el.kids))
		for _, kid := range el.kids {
			child, err := xmlElemToOpaque(kid, isAnyData)
			if err != nil {
				return nil, err
			}
			children = append(children, child)
		}
		return &opaqueValue{kind: opaqueObject, children: children, fromXML: true}, nil
	}
	if el.text != "" && (!isAnyData || strings.TrimSpace(el.text) != "") {
		return &opaqueValue{kind: opaqueString, text: el.text, fromXML: true}, nil
	}
	return &opaqueValue{kind: opaqueEmpty, fromXML: true}, nil
}

func xmlElemToOpaque(el *xmlElem, isAnyData bool) (*opaqueValue, error) {
	v, err := xmlBodyToOpaque(el, isAnyData)
	if err != nil {
		return nil, err
	}
	v.name = el.local
	v.ns = el.ns
	if len(el.attrs) > 0 {
		v.attrs = make([]opaqueAttr, len(el.attrs))
		for i, a := range el.attrs {
			v.attrs[i] = opaqueAttr(a)
		}
	}
	return v, nil
}

func writeOpaqueJSON(b *bytes.Buffer, schema *schemaSet, n *node) error {
	if n.any == nil {
		if n.kind == kindAnyData {
			b.WriteString("{}")
		} else {
			b.WriteString("null")
		}
		return nil
	}
	if len(n.any.rawJSON) > 0 {
		b.Write(n.any.rawJSON)
		return nil
	}
	switch n.any.kind {
	case opaqueEmpty:
		if n.kind == kindAnyData {
			b.WriteString("{}")
		} else {
			b.WriteString("null")
		}
		return nil
	case opaqueMixed:
		return fmt.Errorf("datatree: %q: cross-format anyxml serialization unsupported: mixed XML content cannot be represented in JSON_IETF", n.name)
	case opaqueString:
		writeXMLScalarJSON(b, n.any.text)
		return nil
	case opaqueObject:
		return writeOpaqueObjectJSON(b, schema, n.name, n.any, n.namespace)
	default:
		return fmt.Errorf("datatree: %q: unsupported opaque JSON value kind %d", n.name, n.any.kind)
	}
}

func writeOpaqueObjectJSON(b *bytes.Buffer, schema *schemaSet, owner string, obj *opaqueValue, parentNS string) error {
	type memberGroup struct {
		name  string
		items []*opaqueValue
	}
	var groups []memberGroup
	index := make(map[string]int, len(obj.children))
	for _, child := range obj.children {
		if len(child.attrs) > 0 {
			return fmt.Errorf("datatree: %q: cross-format opaque serialization unsupported: XML attributes on %q cannot be represented in JSON_IETF", owner, child.name)
		}
		var member string
		switch child.ns {
		case parentNS:
			member = child.name
		case "":
			return fmt.Errorf("datatree: %q: cross-format opaque serialization unsupported: unnamespaced XML element %q inside namespaced parent cannot be represented in JSON_IETF", owner, child.name)
		default:
			mod, ok := schema.moduleByNamespace(child.ns)
			if !ok {
				return fmt.Errorf("datatree: %q: cannot resolve XML namespace %q of opaque element %q to a YANG module name", owner, child.ns, child.name)
			}
			member = mod.Name() + ":" + child.name
		}
		if idx, exists := index[member]; exists {
			groups[idx].items = append(groups[idx].items, child)
		} else {
			index[member] = len(groups)
			groups = append(groups, memberGroup{name: member, items: []*opaqueValue{child}})
		}
	}
	b.WriteByte('{')
	for i, g := range groups {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconvQuote(g.name))
		b.WriteByte(':')
		if len(g.items) == 1 {
			if err := writeOpaqueItemJSON(b, schema, owner, g.items[0]); err != nil {
				return err
			}
			continue
		}
		b.WriteByte('[')
		for j, item := range g.items {
			if j > 0 {
				b.WriteByte(',')
			}
			if err := writeOpaqueItemJSON(b, schema, owner, item); err != nil {
				return err
			}
		}
		b.WriteByte(']')
	}
	b.WriteByte('}')
	return nil
}

func writeOpaqueItemJSON(b *bytes.Buffer, schema *schemaSet, owner string, item *opaqueValue) error {
	switch item.kind {
	case opaqueObject:
		return writeOpaqueObjectJSON(b, schema, owner, item, item.ns)
	case opaqueEmpty:
		b.WriteString(`""`)
		return nil
	case opaqueString:
		writeXMLScalarJSON(b, item.text)
		return nil
	case opaqueMixed:
		return fmt.Errorf("datatree: %q: cross-format opaque serialization unsupported: mixed XML content in %q cannot be represented in JSON_IETF", owner, item.name)
	default:
		return fmt.Errorf("datatree: %q: unsupported opaque item kind %d", owner, item.kind)
	}
}

func writeXMLScalarJSON(b *bytes.Buffer, s string) {
	if s == "true" || s == "false" || isCanonicalJSONNumber(s) {
		b.WriteString(s)
		return
	}
	b.WriteString(encodeJSONString(s))
}

func isCanonicalJSONNumber(s string) bool {
	if s == "" {
		return false
	}
	i := 0
	if s[i] == '-' {
		i++
		if i == len(s) {
			return false
		}
	}
	switch {
	case s[i] == '0':
		i++
	case s[i] >= '1' && s[i] <= '9':
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
	default:
		return false
	}
	if i < len(s) && s[i] == '.' {
		i++
		start := i
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		if i == start {
			return false
		}
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
		start := i
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		if i == start {
			return false
		}
	}
	return i == len(s)
}

func writeOpaqueXML(b *bytes.Buffer, schema *schemaSet, n *node, parentNS string) error {
	if n.any == nil || n.any.kind == opaqueEmpty || n.any.kind == opaqueNull {
		b.WriteByte('<')
		b.WriteString(n.name)
		writeXMLNS(b, n, parentNS)
		writeXMLDeclsAndAttrs(b, n.schema.Module(), nil, n.annots)
		b.WriteString("/>")
		return nil
	}
	switch n.any.kind {
	case opaqueArray:
		return fmt.Errorf("datatree: %q: cross-format opaque serialization unsupported: bare JSON array cannot be represented in XML", n.name)
	case opaqueString, opaqueNumber, opaqueBool:
		text := opaqueScalarText(n.any)
		writeXMLLeaf(b, n, parentNS, text, nil, n.annots)
		return nil
	case opaqueObject, opaqueMixed:
		if len(n.any.children) == 0 {
			b.WriteByte('<')
			b.WriteString(n.name)
			writeXMLNS(b, n, parentNS)
			writeXMLDeclsAndAttrs(b, n.schema.Module(), nil, n.annots)
			b.WriteString("/>")
			return nil
		}
		writeXMLOpen(b, n, parentNS, n.annots)
		if err := writeOpaqueInnerXML(b, schema, n.name, n.any, n.namespace); err != nil {
			return err
		}
		writeXMLClose(b, n)
		return nil
	default:
		return fmt.Errorf("datatree: %q: unsupported opaque XML value kind %d", n.name, n.any.kind)
	}
}

func writeOpaqueInnerXML(b *bytes.Buffer, schema *schemaSet, owner string, v *opaqueValue, parentNS string) error {
	for _, child := range v.children {
		if v.kind == opaqueMixed && child.name == "" {
			b.WriteString(escapeXMLText(child.text))
			continue
		}
		if err := writeOpaqueElemXML(b, schema, owner, child, parentNS); err != nil {
			return err
		}
	}
	return nil
}

func writeOpaqueElemXML(b *bytes.Buffer, schema *schemaSet, owner string, el *opaqueValue, parentNS string) error {
	if !isValidXMLNCName(el.name) {
		return fmt.Errorf("datatree: %q: cross-format opaque serialization unsupported: invalid XML element name %q", owner, el.name)
	}
	elemNS := el.ns
	if !el.fromXML {
		if el.module == "" {
			elemNS = parentNS
		} else {
			mod, ok := schema.moduleByName(el.module)
			if !ok {
				return fmt.Errorf("datatree: %q: cross-format opaque serialization unsupported: unknown module %q for element %q", owner, el.module, el.name)
			}
			elemNS = mod.Namespace()
		}
	}
	if el.kind == opaqueArray {
		for _, item := range el.children {
			if item.kind == opaqueArray {
				return fmt.Errorf("datatree: %q: cross-format opaque serialization unsupported: nested JSON array in %q cannot be represented in XML", owner, el.name)
			}
			if err := writeSingleOpaqueElemXML(b, schema, owner, el.name, elemNS, item, parentNS); err != nil {
				return err
			}
		}
		return nil
	}
	return writeSingleOpaqueElemXML(b, schema, owner, el.name, elemNS, el, parentNS)
}

func writeSingleOpaqueElemXML(b *bytes.Buffer, schema *schemaSet, owner, name, elemNS string, el *opaqueValue, parentNS string) error {
	b.WriteByte('<')
	b.WriteString(name)
	if elemNS != parentNS {
		b.WriteString(` xmlns="`)
		b.WriteString(escapeXMLAttr(elemNS))
		b.WriteByte('"')
	}
	if len(el.attrs) > 0 {
		writeOpaqueAttrsXML(b, el.attrs)
	}
	switch el.kind {
	case opaqueEmpty, opaqueNull:
		b.WriteString("/>")
		return nil
	case opaqueString, opaqueNumber, opaqueBool:
		text := opaqueScalarText(el)
		if text == "" {
			b.WriteString("/>")
			return nil
		}
		b.WriteByte('>')
		b.WriteString(escapeXMLText(text))
		b.WriteString("</")
		b.WriteString(name)
		b.WriteByte('>')
		return nil
	case opaqueObject, opaqueMixed:
		if len(el.children) == 0 {
			b.WriteString("/>")
			return nil
		}
		b.WriteByte('>')
		if err := writeOpaqueInnerXML(b, schema, owner, el, elemNS); err != nil {
			return err
		}
		b.WriteString("</")
		b.WriteString(name)
		b.WriteByte('>')
		return nil
	default:
		return fmt.Errorf("datatree: %q: unsupported opaque XML element kind %d", owner, el.kind)
	}
}

func writeOpaqueAttrsXML(b *bytes.Buffer, attrs []opaqueAttr) {
	declared := make(map[string]string)
	nextGen := 1
	for _, a := range attrs {
		switch a.ns {
		case "":
			b.WriteByte(' ')
			b.WriteString(a.name)
			b.WriteString(`="`)
			b.WriteString(escapeXMLAttr(a.value))
			b.WriteByte('"')
		case xmlReservedNS:
			b.WriteString(" xml:")
			b.WriteString(a.name)
			b.WriteString(`="`)
			b.WriteString(escapeXMLAttr(a.value))
			b.WriteByte('"')
		default:
			pfx := a.prefix
			if pfx == "" {
				for {
					candidate := "a" + strconv.Itoa(nextGen)
					nextGen++
					if declared[candidate] == "" {
						pfx = candidate
						break
					}
				}
			} else if existing := declared[pfx]; existing != "" && existing != a.ns {
				base := pfx
				for n := 1; ; n++ {
					candidate := base + strconv.Itoa(n)
					if declared[candidate] == "" {
						pfx = candidate
						break
					}
				}
			}
			if declared[pfx] == "" {
				declared[pfx] = a.ns
				b.WriteString(" xmlns:")
				b.WriteString(pfx)
				b.WriteString(`="`)
				b.WriteString(escapeXMLAttr(a.ns))
				b.WriteByte('"')
			}
			b.WriteByte(' ')
			b.WriteString(pfx)
			b.WriteByte(':')
			b.WriteString(a.name)
			b.WriteString(`="`)
			b.WriteString(escapeXMLAttr(a.value))
			b.WriteByte('"')
		}
	}
}

func opaqueScalarText(v *opaqueValue) string {
	if v.kind == opaqueBool {
		return strconv.FormatBool(v.boolean)
	}
	return v.text
}

func isValidXMLNCName(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		if i == 0 {
			if !unicode.IsLetter(r) && r != '_' {
				return false
			}
			continue
		}
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_' && r != '.' {
			return false
		}
	}
	return true
}

func (ev *evaluator) opaqueMembers(n *xnode) map[string][]string {
	members := make(map[string][]string)
	if n.any == nil || n.any.isEmpty() {
		return members
	}
	parent := ""
	if n.schema.IsAnyData() {
		parent = n.schema.Module().Name()
	}
	addOpaqueMembers(members, n.any, parent, ev.schema)
	return members
}

func addOpaqueMembers(members map[string][]string, v *opaqueValue, parent string, schema *schemaSet) {
	switch v.kind {
	case opaqueArray:
		for _, item := range v.children {
			addOpaqueMembers(members, item, parent, schema)
		}
	case opaqueObject, opaqueMixed:
		for _, child := range v.children {
			if child.name == "" {
				continue
			}
			mod := parent
			switch {
			case child.module != "":
				mod = child.module
			case child.fromXML:
				if child.ns == "" {
					mod = ""
				} else if m, ok := schema.moduleByNamespace(child.ns); ok {
					mod = m.Name()
				} else {
					mod = ""
				}
			}
			if !slices.Contains(members[child.name], mod) {
				members[child.name] = append(members[child.name], mod)
			}
			addOpaqueMembers(members, child, mod, schema)
		}
	}
}
