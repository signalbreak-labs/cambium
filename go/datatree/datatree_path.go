// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

type dataPathParseOpts struct {
	allowRoot         bool
	strictSlice       bool
	allowBareList     bool
	allowBareLeafList bool
	allowPositional   bool
}

type dataPathKeyPred struct {
	schema cambium.SchemaNodeRef
	value  leafValue
}

type dataPathStep struct {
	schema          cambium.SchemaNodeRef
	keys            []dataPathKeyPred
	leafListPred    leafValue
	hasLeafListPred bool
	pos             int // 1-based positional index when > 0
}

type rawPathPred struct {
	isPos      bool
	isLeafList bool
	qual       string
	name       string
	value      string
	pos        int
}

type rawPathStep struct {
	qual  string
	name  string
	preds []rawPathPred
}

// parseDataPath strictly parses and schema-resolves an absolute Cambium data
// path using module-name qualifiers (RFC 7951 style).
func parseDataPath(s *schemaSet, op OpType, path string, opts dataPathParseOpts) ([]dataPathStep, bool, error) {
	if s == nil {
		return nil, false, fmt.Errorf("nil schema")
	}
	if path == "" {
		return nil, false, fmt.Errorf("path is empty")
	}
	if strings.IndexByte(path, 0) >= 0 {
		return nil, false, fmt.Errorf("path contains NUL byte")
	}
	if path[0] != '/' {
		return nil, false, fmt.Errorf("path must be absolute: %s", path)
	}
	if path == "/" {
		if opts.allowRoot {
			return nil, true, nil
		}
		return nil, false, fmt.Errorf("root path %q is not allowed here", path)
	}

	rawSteps, err := scanDataPath(path, opts)
	if err != nil {
		return nil, false, err
	}
	steps, err := resolveDataPathSteps(s, op, rawSteps, path, opts)
	if err != nil {
		return nil, false, err
	}
	return steps, false, nil
}

func scanDataPath(path string, opts dataPathParseOpts) ([]rawPathStep, error) {
	p := pathScanner{s: path, i: 0}
	var steps []rawPathStep
	for p.i < len(p.s) {
		if !p.eat('/') {
			return nil, fmt.Errorf("invalid data path %q at byte %d", path, p.i)
		}
		if p.i >= len(p.s) {
			return nil, fmt.Errorf("path has trailing slash: %s", path)
		}
		if p.s[p.i] == '/' {
			return nil, fmt.Errorf("descendant axis '//' is not allowed in data path: %s", path)
		}
		if p.s[p.i] == '*' {
			return nil, fmt.Errorf("wildcard '*' is not allowed in data path: %s", path)
		}
		qual, name, ok := p.readQName()
		if !ok {
			return nil, fmt.Errorf("invalid node name in data path: %s", path)
		}
		step := rawPathStep{qual: qual, name: name}
		for p.i < len(p.s) && p.s[p.i] == '[' {
			pred, err := p.readPred(path, opts)
			if err != nil {
				return nil, err
			}
			step.preds = append(step.preds, pred)
		}
		if p.i < len(p.s) && p.s[p.i] != '/' {
			return nil, fmt.Errorf("unexpected character %q in data path: %s", p.s[p.i], path)
		}
		steps = append(steps, step)
	}
	if len(steps) == 0 {
		return nil, fmt.Errorf("path contains no segments: %s", path)
	}
	return steps, nil
}

type pathScanner struct {
	s string
	i int
}

func (p *pathScanner) eat(c byte) bool {
	if p.i < len(p.s) && p.s[p.i] == c {
		p.i++
		return true
	}
	return false
}

func (p *pathScanner) readIdent() (string, bool) {
	start := p.i
	for p.i < len(p.s) {
		c := p.s[p.i]
		isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		if !isLetter && (p.i == start || ((c < '0' || c > '9') && c != '-' && c != '.')) {
			break
		}
		p.i++
	}
	return p.s[start:p.i], p.i > start
}

func (p *pathScanner) readQName() (qual, name string, ok bool) {
	first, ok := p.readIdent()
	if !ok {
		return "", "", false
	}
	if !p.eat(':') {
		return "", first, true
	}
	second, ok := p.readIdent()
	if !ok {
		return "", "", false
	}
	return first, second, true
}

func (p *pathScanner) readPred(path string, opts dataPathParseOpts) (rawPathPred, error) {
	p.i++ // consume '['
	if p.i >= len(p.s) {
		return rawPathPred{}, fmt.Errorf("unterminated predicate in data path: %s", path)
	}
	if c := p.s[p.i]; c >= '0' && c <= '9' {
		if opts.strictSlice || !opts.allowPositional {
			return rawPathPred{}, fmt.Errorf("positional predicate is not allowed in data path: %s", path)
		}
		start := p.i
		for p.i < len(p.s) && p.s[p.i] >= '0' && p.s[p.i] <= '9' {
			p.i++
		}
		if !p.eat(']') {
			return rawPathPred{}, fmt.Errorf("invalid positional predicate in data path: %s", path)
		}
		pos, err := strconv.Atoi(p.s[start : p.i-1])
		if err != nil || pos < 1 {
			return rawPathPred{}, fmt.Errorf("invalid positional index in data path: %s", path)
		}
		return rawPathPred{isPos: true, pos: pos}, nil
	}

	var pred rawPathPred
	if p.eat('.') {
		pred.isLeafList = true
	} else {
		var ok bool
		pred.qual, pred.name, ok = p.readQName()
		if !ok {
			return rawPathPred{}, fmt.Errorf("invalid predicate target in data path: %s", path)
		}
	}
	if !p.eat('=') {
		return rawPathPred{}, fmt.Errorf("predicate must use '=' in data path: %s", path)
	}
	if p.i >= len(p.s) || (p.s[p.i] != '\'' && p.s[p.i] != '"') {
		return rawPathPred{}, fmt.Errorf("predicate value must be quoted in data path: %s", path)
	}
	quote := p.s[p.i]
	p.i++
	start := p.i
	end := strings.IndexByte(p.s[start:], quote)
	if end < 0 {
		return rawPathPred{}, fmt.Errorf("unterminated quote in predicate: %s", path)
	}
	pred.value = p.s[start : start+end]
	p.i = start + end + 1
	if !p.eat(']') {
		return rawPathPred{}, fmt.Errorf("unterminated predicate in data path: %s", path)
	}
	return pred, nil
}

func resolveDataPathSteps(s *schemaSet, op OpType, rawSteps []rawPathStep, path string, opts dataPathParseOpts) ([]dataPathStep, error) {
	steps := make([]dataPathStep, 0, len(rawSteps))
	var parentModule cambium.Module
	var parentSchema cambium.SchemaNodeRef
	for i, rs := range rawSteps {
		if i == 0 && rs.qual == "" {
			return nil, fmt.Errorf("root segment must be module-qualified: %s", path)
		}
		var mod cambium.Module
		if rs.qual != "" {
			var ok bool
			if i == 0 {
				mod, ok = boundModuleByName(s.bound, rs.qual)
			} else {
				mod, ok = s.moduleByName(rs.qual)
			}
			if !ok {
				return nil, fmt.Errorf("unknown module %q in data path: %s", rs.qual, path)
			}
		} else {
			mod = parentModule
		}

		var level []cambium.SchemaNodeRef
		if op != OpTypeData {
			level = s.opLevel(parentSchema, op).nodes
		} else {
			level = s.level(parentSchema).nodes
		}
		sn, ok := findSchemaChild(level, mod, rs.name)
		if !ok {
			return nil, fmt.Errorf("schema node %s:%s not found in data path: %s", mod.Name(), rs.name, path)
		}

		step, err := resolveStepPreds(s, sn, rs.preds, path, opts)
		if err != nil {
			return nil, err
		}
		steps = append(steps, step)

		if i < len(rawSteps)-1 && (sn.IsLeaf() || sn.IsLeafList() || sn.IsAnyData() || sn.IsAnyXML()) {
			return nil, fmt.Errorf("cannot descend through non-container node %q in data path: %s", sn.Name(), path)
		}
		parentModule = sn.Module()
		parentSchema = sn
	}
	return steps, nil
}

func resolveStepPreds(s *schemaSet, sn cambium.SchemaNodeRef, preds []rawPathPred, path string, opts dataPathParseOpts) (dataPathStep, error) {
	step := dataPathStep{schema: sn}
	switch {
	case sn.IsList():
		return resolveListPreds(s, sn, preds, path, opts)
	case sn.IsLeafList():
		return resolveLeafListPreds(s, sn, preds, path, opts)
	default:
		if len(preds) > 0 {
			return dataPathStep{}, fmt.Errorf("predicates are not allowed on node %q in data path: %s", sn.Name(), path)
		}
		return step, nil
	}
}

func resolveListPreds(s *schemaSet, sn cambium.SchemaNodeRef, preds []rawPathPred, path string, opts dataPathParseOpts) (dataPathStep, error) {
	step := dataPathStep{schema: sn}
	if len(preds) == 0 && opts.allowBareList {
		return step, nil
	}
	keys := childRefs(sn.ListKeys())
	if len(keys) == 0 {
		if opts.strictSlice {
			return dataPathStep{}, fmt.Errorf("keyless list %q cannot be selected in slice path: %s", sn.Name(), path)
		}
		if len(preds) == 1 && preds[0].isPos && opts.allowPositional {
			step.pos = preds[0].pos
			return step, nil
		}
		if len(preds) > 0 {
			return dataPathStep{}, fmt.Errorf("invalid predicate on keyless list %q: %s", sn.Name(), path)
		}
		return step, nil
	}

	seen := make(map[nodeKey]leafValue, len(keys))
	for _, p := range preds {
		if p.isPos || p.isLeafList {
			return dataPathStep{}, fmt.Errorf("keyed list %q requires key equality predicates: %s", sn.Name(), path)
		}
		if p.qual != "" && p.qual != sn.Module().Name() {
			return dataPathStep{}, fmt.Errorf("key %s:%s does not match list module %q in data path: %s", p.qual, p.name, sn.Module().Name(), path)
		}
		keySN, ok := findListKey(keys, p.name)
		if !ok {
			return dataPathStep{}, fmt.Errorf("%q is not a key of list %q in data path: %s", p.name, sn.Name(), path)
		}
		k := schemaNodeKey(keySN)
		if _, dup := seen[k]; dup {
			return dataPathStep{}, fmt.Errorf("duplicate key predicate %q on list %q in data path: %s", p.name, sn.Name(), path)
		}
		val, err := s.parseValidatedText(keySN, p.value)
		if err != nil {
			return dataPathStep{}, fmt.Errorf("invalid key %q value %q: %w", p.name, p.value, err)
		}
		seen[k] = val
	}
	if len(seen) != len(keys) {
		return dataPathStep{}, fmt.Errorf("list %q requires all %d key predicate(s): %s", sn.Name(), len(keys), path)
	}
	step.keys = make([]dataPathKeyPred, len(keys))
	for i, keySN := range keys {
		step.keys[i] = dataPathKeyPred{schema: keySN, value: seen[schemaNodeKey(keySN)]}
	}
	return step, nil
}

func resolveLeafListPreds(s *schemaSet, sn cambium.SchemaNodeRef, preds []rawPathPred, path string, opts dataPathParseOpts) (dataPathStep, error) {
	step := dataPathStep{schema: sn}
	isConfig := sn.RepresentsConfigurationData()
	if len(preds) == 0 {
		if opts.allowBareLeafList {
			return step, nil
		}
		return dataPathStep{}, fmt.Errorf("leaf-list %q requires a predicate: %s", sn.Name(), path)
	}
	if len(preds) != 1 {
		return dataPathStep{}, fmt.Errorf("leaf-list %q accepts at most one predicate: %s", sn.Name(), path)
	}
	p := preds[0]
	if p.isPos {
		if opts.strictSlice || !opts.allowPositional {
			return dataPathStep{}, fmt.Errorf("positional predicate not allowed on leaf-list %q: %s", sn.Name(), path)
		}
		step.pos = p.pos
		return step, nil
	}
	if !p.isLeafList {
		return dataPathStep{}, fmt.Errorf("leaf-list %q requires '.' predicate: %s", sn.Name(), path)
	}
	if !isConfig && opts.strictSlice {
		return dataPathStep{}, fmt.Errorf("state leaf-list %q cannot be selected by value in slice path: %s", sn.Name(), path)
	}
	val, err := s.parseValidatedText(sn, p.value)
	if err != nil {
		return dataPathStep{}, fmt.Errorf("invalid leaf-list %q value %q: %w", sn.Name(), p.value, err)
	}
	step.leafListPred = val
	step.hasLeafListPred = true
	return step, nil
}

func boundModuleByName(bound []cambium.Module, name string) (cambium.Module, bool) {
	for _, m := range bound {
		if m.Name() == name {
			return m, true
		}
	}
	return cambium.Module{}, false
}

func findSchemaChild(level []cambium.SchemaNodeRef, mod cambium.Module, name string) (cambium.SchemaNodeRef, bool) {
	for _, sn := range level {
		if sn.Module() == mod && sn.Name() == name {
			return sn, true
		}
	}
	return cambium.SchemaNodeRef{}, false
}

func findListKey(keys []cambium.SchemaNodeRef, name string) (cambium.SchemaNodeRef, bool) {
	for _, k := range keys {
		if k.Name() == name {
			return k, true
		}
	}
	return cambium.SchemaNodeRef{}, false
}

// parseValidatedText parses a lexical RFC 7950 text value against sn, enforcing
// type and value constraints. For unions, the first accepting member wins.
func (s *schemaSet) parseValidatedText(sn cambium.SchemaNodeRef, text string) (leafValue, error) {
	ti, ok := sn.LeafType()
	if !ok {
		return leafValue{}, fmt.Errorf("schema node %q has no leaf type", sn.Name())
	}
	r := valueReader{
		module: sn.Module(),
		names:  s.names(sn.Module(), nil),
		in:     rawInput{wire: rawText, text: text},
	}
	lt := s.leafType(sn)
	v, valid, err := r.read(lt, true)
	if err != nil {
		return leafValue{}, err
	}
	if !valid || !v.val.IsValid() {
		return leafValue{}, fmt.Errorf("value %q is invalid for type %s", text, ti.Base().String())
	}
	if v.details().readings == nil {
		var bad []string
		if err := validateValueConstraints(ti, v.val, sn.Path(), false, &bad); err != nil {
			return leafValue{}, err
		}
		if len(bad) > 0 {
			return leafValue{}, fmt.Errorf("%s", bad[0])
		}
	}
	return v, nil
}

// sameParsedValue reports whether two parsed leafValues hold the same typed
// value (distinguishing union members such as uint16(1) vs string("1")).
func sameParsedValue(a, b leafValue) bool {
	if !a.val.Equal(b.val) {
		return false
	}
	ma, mb := a.details().member, b.details().member
	if ma != nil && mb != nil {
		return ma.place == mb.place
	}
	return true
}

func entryMatchesKeys(entry []*node, keys []dataPathKeyPred) bool {
	for _, kp := range keys {
		want := schemaNodeKey(kp.schema)
		found := false
		for _, c := range entry {
			if c.kind == kindLeaf && dataNodeKey(c) == want {
				found = sameParsedValue(c.value, kp.value)
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func sameEntryKeys(keys []cambium.SchemaNodeRef, a, b []*node) bool {
	for _, k := range keys {
		want := schemaNodeKey(k)
		var va, vb leafValue
		foundA, foundB := false, false
		for _, c := range a {
			if c.kind == kindLeaf && dataNodeKey(c) == want {
				va, foundA = c.value, true
				break
			}
		}
		for _, c := range b {
			if c.kind == kindLeaf && dataNodeKey(c) == want {
				vb, foundB = c.value, true
				break
			}
		}
		if foundA != foundB || (foundA && !sameParsedValue(va, vb)) {
			return false
		}
	}
	return true
}

func entryKeyValues(keys []cambium.SchemaNodeRef, entry []*node) []dataPathKeyPred {
	out := make([]dataPathKeyPred, 0, len(keys))
	for _, k := range keys {
		want := schemaNodeKey(k)
		for _, c := range entry {
			if c.kind == kindLeaf && dataNodeKey(c) == want {
				out = append(out, dataPathKeyPred{schema: k, value: c.value})
				break
			}
		}
	}
	return out
}

func locateNodeWrapper(t *Tree, steps []dataPathStep) (parent *nodeTarget, dn *node, ok bool) {
	if len(steps) == 0 {
		return nil, nil, false
	}
	var level []*node
	if len(steps) == 1 {
		level = t.roots
	} else {
		p, pok := locateTarget(t, steps[:len(steps)-1])
		if !pok {
			return nil, nil, false
		}
		parent = p
		level = *t.parentSlicePtr(p)
	}
	dn = findDataNode(level, steps[len(steps)-1].schema)
	if dn == nil {
		return nil, nil, false
	}
	return parent, dn, true
}

func locateTarget(t *Tree, steps []dataPathStep) (*nodeTarget, bool) {
	if len(steps) == 0 {
		return nil, false
	}
	var parent *nodeTarget
	level := t.roots
	for i, step := range steps {
		dn := findDataNode(level, step.schema)
		if dn == nil {
			return nil, false
		}
		last := i == len(steps)-1
		switch dn.kind {
		case kindList:
			idx, ok := findListEntryIndex(dn, step)
			if !ok {
				return nil, false
			}
			cur := &nodeTarget{parent: parent, node: dn, elemIdx: idx}
			if last {
				return cur, true
			}
			parent = cur
			level = dn.entries[idx]
		case kindLeafList:
			idx, ok := findLeafListElemIndex(dn, step)
			if !ok {
				return nil, false
			}
			return &nodeTarget{parent: parent, node: dn, elemIdx: idx}, true
		default:
			cur := &nodeTarget{parent: parent, node: dn}
			if last {
				return cur, true
			}
			parent = cur
			level = dn.children
		}
	}
	return nil, false
}

func findDataNode(level []*node, sn cambium.SchemaNodeRef) *node {
	want := schemaNodeKey(sn)
	for _, n := range level {
		if dataNodeKey(n) == want {
			return n
		}
	}
	return nil
}

func findListEntryIndex(dn *node, step dataPathStep) (int, bool) {
	if step.pos > 0 {
		if step.pos > len(dn.entries) {
			return -1, false
		}
		return step.pos - 1, true
	}
	for i, entry := range dn.entries {
		if entryMatchesKeys(entry, step.keys) {
			return i, true
		}
	}
	return -1, false
}

func findLeafListElemIndex(dn *node, step dataPathStep) (int, bool) {
	if step.pos > 0 {
		if step.pos > len(dn.values) {
			return -1, false
		}
		return step.pos - 1, true
	}
	if !step.hasLeafListPred {
		return -1, false
	}
	for i, v := range dn.values {
		if sameParsedValue(v, step.leafListPred) {
			return i, true
		}
	}
	return -1, false
}

func formatTargetPath(target *nodeTarget) string {
	var chain []*nodeTarget
	for cur := target; cur != nil; cur = cur.parent {
		chain = append(chain, cur)
	}
	slices.Reverse(chain)

	var b strings.Builder
	prevMod := ""
	for _, t := range chain {
		n := t.node
		b.WriteByte('/')
		if n.module != prevMod {
			b.WriteString(n.module)
			b.WriteByte(':')
			prevMod = n.module
		}
		b.WriteString(n.name)
		switch n.kind {
		case kindList:
			keys := childRefs(n.schema.ListKeys())
			if len(keys) == 0 {
				fmt.Fprintf(&b, "[%d]", t.elemIdx+1)
				continue
			}
			entry := n.entries[t.elemIdx]
			for _, k := range keys {
				kw := schemaNodeKey(k)
				for _, c := range entry {
					if c.kind == kindLeaf && dataNodeKey(c) == kw {
						writeQuotedPred(&b, k.Name(), c.value.val.CanonicalString())
						break
					}
				}
			}
		case kindLeafList:
			if n.schema.RepresentsConfigurationData() {
				writeQuotedPred(&b, ".", n.values[t.elemIdx].val.CanonicalString())
			} else {
				fmt.Fprintf(&b, "[%d]", t.elemIdx+1)
			}
		}
	}
	return b.String()
}

func writeQuotedPred(b *strings.Builder, name, val string) {
	b.WriteByte('[')
	b.WriteString(name)
	b.WriteByte('=')
	quote := byte('\'')
	if strings.ContainsRune(val, '\'') {
		quote = '"'
	}
	b.WriteByte(quote)
	b.WriteString(val)
	b.WriteByte(quote)
	b.WriteByte(']')
}
