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

	"github.com/signalbreak-labs/cambium/go/cambium"
)

// Annotation is a read-only view of one RFC 7952 metadata annotation attached
// to a data node or leaf-list element.
type Annotation struct {
	name      string
	module    string
	namespace string
	val       Value
}

// Name returns the annotation local name.
func (a Annotation) Name() string { return a.name }

// Module returns the name of the module that declares the annotation.
func (a Annotation) Module() string { return a.module }

// Namespace returns the XML namespace URI of the module that declares the annotation.
func (a Annotation) Namespace() string { return a.namespace }

// Value returns the annotation's format-neutral typed value.
func (a Annotation) Value() Value { return a.val }

// Equal reports whether a and other represent the same annotation identity and value.
func (a Annotation) Equal(other Annotation) bool {
	return a.name == other.name &&
		a.module == other.module &&
		a.namespace == other.namespace &&
		a.val.Equal(other.val)
}

type annotationKey struct {
	module string
	name   string
}

type annotationDef struct {
	name           string
	module         cambium.Module
	namespace      string
	prefix         string
	hasType        bool
	isLeafRef      bool
	isImplicitBool bool
	typ            *leafType
}

type annotation struct {
	def   *annotationDef
	value leafValue
}

func (s *schemaSet) initAnnotations() {
	if s.annotationsBuilt {
		return
	}
	s.annotationsBuilt = true
	s.annotationsByName = make(map[annotationKey]*annotationDef)
	s.annotationsByNS = make(map[xmlQName]*annotationDef)
	for _, m := range s.allModules() {
		for _, def := range m.AnnotationDefinitions() {
			ad := &annotationDef{
				name:      def.Name(),
				module:    m,
				namespace: m.Namespace(),
				prefix:    m.Prefix(),
			}
			if ti, ok := def.Type(); ok {
				ad.hasType = true
				if ti.Base() == cambium.BaseTypeLeafRef {
					ad.isLeafRef = true
				} else {
					made := newLeafType(ti, m)
					t := &made
					t.linkMembers()
					if t.members != nil {
						for i := range t.members {
							if t.members[i].leafRef != nil || t.members[i].deref != nil || t.members[i].Base() == cambium.BaseTypeLeafRef {
								t.members[i].unsupported = true
								t.members[i].leafRef = nil
								t.members[i].deref = nil
							}
						}
					}
					ad.typ = t
				}
			}
			s.annotationsByName[annotationKey{module: m.Name(), name: ad.name}] = ad
			s.annotationsByNS[xmlQName{local: ad.name, ns: ad.namespace}] = ad
		}
		wdKey := annotationKey{module: "ietf-netconf-with-defaults", name: "default"}
		if m.Name() == "ietf-netconf-with-defaults" && m.Namespace() == withDefaultsNS && s.annotationsByName[wdKey] == nil {
			ad := &annotationDef{
				name:           "default",
				module:         m,
				namespace:      m.Namespace(),
				prefix:         m.Prefix(),
				hasType:        true,
				isImplicitBool: true,
			}
			s.annotationsByName[wdKey] = ad
			s.annotationsByNS[xmlQName{local: ad.name, ns: ad.namespace}] = ad
		}
	}
}

func (s *schemaSet) withDefaultsAnnotation() *annotationDef {
	def, ok := s.annotationByName("ietf-netconf-with-defaults", "default")
	if !ok || def.namespace != withDefaultsNS {
		return nil
	}
	return def
}

func (s *schemaSet) annotationByName(mod, name string) (*annotationDef, bool) {
	s.initAnnotations()
	def, ok := s.annotationsByName[annotationKey{module: mod, name: name}]
	return def, ok
}

func (s *schemaSet) annotationByNS(ns, name string) (*annotationDef, bool) {
	s.initAnnotations()
	def, ok := s.annotationsByNS[xmlQName{local: name, ns: ns}]
	return def, ok
}

func (s *schemaSet) readAnnotationJSON(def *annotationDef, in rawInput) (leafValue, error) {
	return s.readAnnotationValue(def, valueReader{
		module: def.module,
		names:  s.names(def.module, nil),
		in:     in,
	})
}

func (s *schemaSet) readAnnotationText(def *annotationDef, text string, scope valueScope) (leafValue, error) {
	return s.readAnnotationValue(def, valueReader{
		module: def.module,
		names:  s.names(def.module, scope),
		in:     rawInput{wire: rawText, text: text},
	})
}

func (s *schemaSet) readAnnotationValue(def *annotationDef, r valueReader) (leafValue, error) {
	if def.isImplicitBool {
		if r.in.wire == rawJSONBool {
			return leafValue{val: Value{kind: ValueBool, boolean: r.in.text == "true"}}, nil
		}
		if r.in.wire == rawText {
			text := strings.TrimSpace(r.in.text)
			if text == "true" || text == "false" {
				return leafValue{val: Value{kind: ValueBool, boolean: text == "true"}}, nil
			}
		}
		return leafValue{val: invalidFromInput(r.in)}, nil
	}
	if def.isLeafRef {
		return leafValue{}, fmt.Errorf("datatree: annotation %q with a leafref type is not supported", def.module.Name()+":"+def.name)
	}
	if !def.hasType || def.typ == nil {
		return leafValue{}, fmt.Errorf("datatree: annotation %q has no resolved type", def.module.Name()+":"+def.name)
	}
	v, _, err := r.read(def.typ, false)
	if err != nil {
		return leafValue{}, fmt.Errorf("datatree: annotation %q: %w", def.module.Name()+":"+def.name, err)
	}
	s.unsettled = s.unsettled || v.details().readings != nil || v.details().written != nil
	return v, nil
}

// lookupAnnotationMember returns the RFC 7952 "@<member>" entry for sn in raw,
// rejecting objects that supply both qualified and unqualified forms.
func lookupAnnotationMember(sn cambium.SchemaNodeRef, raw jsonObject, parentModule string) (member string, val json.RawMessage, ok bool, err error) {
	qual := "@" + sn.Module().Name() + ":" + sn.Name()
	qVal, qOK := raw.members[qual]
	bOK := false
	var bVal json.RawMessage
	bare := "@" + sn.Name()
	if parentModule != "" && sn.Module().Name() == parentModule {
		bVal, bOK = raw.members[bare]
	}
	if qOK && bOK {
		return "", nil, false, fmt.Errorf("datatree: duplicate metadata members %q and %q", bare, qual)
	}
	if qOK {
		return qual, qVal, true, nil
	}
	if bOK {
		return bare, bVal, true, nil
	}
	return "", nil, false, nil
}

func (s *schemaSet) parseAnnotationObjectJSON(context string, raw json.RawMessage) ([]annotation, error) {
	obj, err := decodeJSONObject(context, raw)
	if err != nil {
		return nil, err
	}
	out := make([]annotation, 0, len(obj.names))
	for _, key := range obj.names {
		modName, local, qualified := strings.Cut(key, ":")
		if !qualified || modName == "" || local == "" {
			return nil, fmt.Errorf("datatree: %s: metadata annotation %q must be module-qualified", context, key)
		}
		def, ok := s.annotationByName(modName, local)
		if !ok {
			return nil, fmt.Errorf("datatree: %s: unknown metadata annotation %q", context, key)
		}
		in, err := decodeJSONRawInput(obj.members[key])
		if err != nil {
			return nil, fmt.Errorf("datatree: %s: annotation %q: %w", context, key, err)
		}
		val, err := s.readAnnotationJSON(def, in)
		if err != nil {
			return nil, err
		}
		out = append(out, annotation{def: def, value: val})
	}
	return out, nil
}

func (s *schemaSet) parseLeafListAnnotationsJSON(sn cambium.SchemaNodeRef, raw json.RawMessage, count int) ([][]annotation, error) {
	elems, err := splitArray(raw)
	if err != nil {
		return nil, fmt.Errorf("datatree: leaf-list %q metadata: %w", sn.Name(), err)
	}
	if len(elems) > count {
		return nil, fmt.Errorf("datatree: leaf-list %q metadata has %d entries for %d values", sn.Name(), len(elems), count)
	}
	var out [][]annotation
	hasAny := false
	for i, e := range elems {
		trimmed := bytes.TrimSpace(e)
		if bytes.Equal(trimmed, []byte("null")) {
			continue
		}
		annots, err := s.parseAnnotationObjectJSON(fmt.Sprintf("leaf-list %q metadata[%d]", sn.Name(), i), trimmed)
		if err != nil {
			return nil, err
		}
		if len(annots) > 0 {
			if out == nil {
				out = make([][]annotation, count)
			}
			out[i] = annots
			hasAny = true
		}
	}
	if !hasAny {
		return nil, nil
	}
	return out, nil
}

func (s *schemaSet) parseXMLAnnotations(el *xmlElem) ([]annotation, error) {
	if len(el.attrs) == 0 {
		return nil, nil
	}
	out := make([]annotation, 0, len(el.attrs))
	seen := make(map[annotationKey]bool, len(el.attrs))
	for _, a := range el.attrs {
		if a.ns == "" {
			return nil, fmt.Errorf("datatree: XML element %q: unqualified attribute %q is not a declared annotation", el.local, a.name)
		}
		def, ok := s.annotationByNS(a.ns, a.name)
		if !ok {
			return nil, fmt.Errorf("datatree: XML element %q: unknown metadata annotation %q in namespace %q", el.local, a.name, a.ns)
		}
		key := annotationKey{module: def.module.Name(), name: def.name}
		if seen[key] {
			return nil, fmt.Errorf("datatree: XML element %q: duplicate metadata annotation %q", el.local, key.module+":"+key.name)
		}
		seen[key] = true
		val, err := s.readAnnotationText(def, a.value, el.scope)
		if err != nil {
			return nil, err
		}
		out = append(out, annotation{def: def, value: val})
	}
	return out, nil
}

func encodeAnnotationJSON(v leafValue, def *annotationDef) []byte {
	var m cambium.Module
	var ti cambium.TypeInfo
	var hasType bool
	if def != nil {
		m = def.module
		if def.hasType && def.typ != nil {
			ti, hasType = def.typ.TypeInfo, true
		}
	}
	return encodeTypedJSON(v, m, ti, hasType)
}

func writeAnnotationObjectJSON(b *bytes.Buffer, annots []annotation) {
	b.WriteByte('{')
	for i, a := range annots {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconvQuote(a.def.module.Name() + ":" + a.def.name))
		b.WriteByte(':')
		b.Write(encodeAnnotationJSON(a.value, a.def))
	}
	b.WriteByte('}')
}

func hasAnyAnnotations(groups [][]annotation) bool {
	for _, g := range groups {
		if len(g) > 0 {
			return true
		}
	}
	return false
}

func writeLeafListAnnotationsJSON(b *bytes.Buffer, groups [][]annotation, count int) {
	b.WriteByte('[')
	for i := range count {
		if i > 0 {
			b.WriteByte(',')
		}
		items := annotsAt(groups, i)
		if len(items) == 0 {
			b.WriteString("null")
			continue
		}
		writeAnnotationObjectJSON(b, items)
	}
	b.WriteByte(']')
}

func xmlAnnotationText(v leafValue, elemModule cambium.Module) (string, []xmlNSDecl) {
	return xmlLeafText(v, elemModule)
}

func resolveNonCollidingDecls(v leafValue, elemModule cambium.Module, text string, valDecls []xmlNSDecl, declared map[string]string) (string, []xmlNSDecl) {
	collides := false
	for _, vd := range valDecls {
		if bound, ok := declared[vd.prefix]; ok && bound != vd.uri {
			collides = true
			break
		}
	}
	if !collides {
		return text, valDecls
	}
	for i := 1; ; i++ {
		cand, ok := v.xmlForm(strconv.Itoa(i))
		if !ok {
			return text, valDecls
		}
		conflict := false
		for _, vd := range cand.declarations {
			if bound, exists := declared[vd.prefix]; exists && bound != vd.uri {
				conflict = true
				break
			}
		}
		if !conflict {
			if v.isIdentity() && v.val.id.Module() == elemModule {
				return v.val.id.Name(), nil
			}
			return cand.text, cand.declarations
		}
	}
}

func writeXMLDeclsAndAttrs(b *bytes.Buffer, elemModule cambium.Module, valueDecls []xmlNSDecl, annots []annotation) {
	if len(annots) == 0 {
		for _, d := range valueDecls {
			b.WriteString(" xmlns:")
			b.WriteString(d.prefix)
			b.WriteString(`="`)
			b.WriteString(escapeXMLAttr(d.uri))
			b.WriteByte('"')
		}
		return
	}
	declared := make(map[string]string, len(valueDecls)+len(annots))
	for _, d := range valueDecls {
		declared[d.prefix] = d.uri
		b.WriteString(" xmlns:")
		b.WriteString(d.prefix)
		b.WriteString(`="`)
		b.WriteString(escapeXMLAttr(d.uri))
		b.WriteByte('"')
	}
	type renderedAttr struct {
		prefix string
		name   string
		value  string
	}
	rendered := make([]renderedAttr, 0, len(annots))
	for _, a := range annots {
		text, valDecls := xmlAnnotationText(a.value, elemModule)
		text, valDecls = resolveNonCollidingDecls(a.value, elemModule, text, valDecls, declared)
		for _, vd := range valDecls {
			if declared[vd.prefix] != "" {
				continue
			}
			declared[vd.prefix] = vd.uri
			b.WriteString(" xmlns:")
			b.WriteString(vd.prefix)
			b.WriteString(`="`)
			b.WriteString(escapeXMLAttr(vd.uri))
			b.WriteByte('"')
		}
		pfx := a.def.prefix
		if bound, exists := declared[pfx]; exists && bound != a.def.namespace {
			for i := 1; ; i++ {
				cand := a.def.prefix + strconv.Itoa(i)
				if b2, ex2 := declared[cand]; !ex2 || b2 == a.def.namespace {
					pfx = cand
					break
				}
			}
		}
		if declared[pfx] == "" {
			declared[pfx] = a.def.namespace
			b.WriteString(" xmlns:")
			b.WriteString(pfx)
			b.WriteString(`="`)
			b.WriteString(escapeXMLAttr(a.def.namespace))
			b.WriteByte('"')
		}
		rendered = append(rendered, renderedAttr{prefix: pfx, name: a.def.name, value: text})
	}
	for _, r := range rendered {
		b.WriteByte(' ')
		b.WriteString(r.prefix)
		b.WriteByte(':')
		b.WriteString(r.name)
		b.WriteString(`="`)
		b.WriteString(escapeXMLAttr(r.value))
		b.WriteByte('"')
	}
}

func cloneAnnotations(src []annotation) []annotation {
	return slices.Clone(src)
}

func cloneAnnotationGroups(src [][]annotation) [][]annotation {
	if src == nil {
		return nil
	}
	out := make([][]annotation, len(src))
	for i, g := range src {
		out[i] = slices.Clone(g)
	}
	return out
}

func wrapAnnotations(src []annotation) []Annotation {
	if len(src) == 0 {
		return nil
	}
	out := make([]Annotation, len(src))
	for i, a := range src {
		out[i] = Annotation{
			name:      a.def.name,
			module:    a.def.module.Name(),
			namespace: a.def.namespace,
			val:       a.value.val,
		}
	}
	return out
}

func wrapAnnotationGroups(src [][]annotation, count int) [][]Annotation {
	if !hasAnyAnnotations(src) {
		return nil
	}
	out := make([][]Annotation, count)
	for i := 0; i < len(src) && i < count; i++ {
		out[i] = wrapAnnotations(src[i])
	}
	return out
}

func annotsAt(groups [][]annotation, i int) []annotation {
	if i < 0 || i >= len(groups) {
		return nil
	}
	return groups[i]
}
