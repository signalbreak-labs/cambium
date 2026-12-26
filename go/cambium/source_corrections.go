// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package cambium

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/signalbreak-labs/cambium/go/internal/yangparse"
)

// ErrStaleCorrection means that a requested correction no longer matches, or
// the corrected module did not participate in the resulting context.
var ErrStaleCorrection = errors.New("stale source correction")

// SourceEdit replaces Before at a zero-based byte offset in a normalizer's
// input. Before must be nonempty. Neither string may contain a line break.
type SourceEdit struct {
	Offset        int
	Before, After string
}

// SourceRewrite records a single applied edit. Line is one-based. Offset is
// relative to the input to this pass. Target is set for a dropped deviation.
type SourceRewrite struct {
	File, Name, Target string
	Line, Offset       int
	Before, After      string
}

// SourceCorrection is an explicit rule for one source file.
type SourceCorrection struct {
	name, target string
	normalize    func(string) ([]SourceEdit, error)
}

// SourceNormalizer defines a named, pure function that returns edits in byte
// order. Cambium checks each match and constructs the report from the edits.
func SourceNormalizer(name string, fn func(source string) ([]SourceEdit, error)) SourceCorrection {
	return SourceCorrection{name: name, normalize: fn}
}

// NormalizeWildcardEscapes repairs unescaped backslash-star sequences in
// double-quoted YANG pattern arguments. Comments and other strings are untouched.
func NormalizeWildcardEscapes() SourceCorrection {
	return SourceNormalizer("normalize-wildcard-escapes", func(source string) ([]SourceEdit, error) {
		_, ws, err := yangparse.ParseWithOptions(source, "", yangparse.ParseOptions{AllowPatternEscapes: true})
		if err != nil {
			return nil, err
		}
		var edits []SourceEdit
		for _, w := range ws {
			if strings.HasPrefix(source[w.Offset:], `\*`) {
				edits = append(edits, SourceEdit{Offset: w.Offset, Before: `\*`, After: `\\*`})
			}
		}
		return edits, nil
	})
}

// DropDeviation removes exactly one top-level deviation whose decoded
// argument matches target, using prefixes as written in the source.
func DropDeviation(target string) SourceCorrection {
	return SourceCorrection{name: "drop-deviation", target: target}
}

// CorrectedSource is an immutable snapshot of a corrected YANG module. It can
// be shared across builders and native batches without rereading the file.
type CorrectedSource struct {
	path, name, revision, text string
	rewrites                   []SourceRewrite
}

// Name returns the declared module name.
func (s CorrectedSource) Name() string { return s.name }

// Revision returns the newest declared revision, or an empty string.
func (s CorrectedSource) Revision() string { return s.revision }

// Text returns the exact YANG text presented to the loader.
func (s CorrectedSource) Text() string { return s.text }

// SourceRewrites returns an independent copy of the file's audit trail.
func (s CorrectedSource) SourceRewrites() []SourceRewrite { return slices.Clone(s.rewrites) }

// CorrectSource reads one module without modifying it. Named normalizers run
// once each in order, then all deviation targets are matched in one parse.
// A missing, duplicate or ambiguous rule fails the entire operation. Engine
// validation, including revision policy, still occurs when loading the module.
func CorrectSource(path string, corrections ...SourceCorrection) (CorrectedSource, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return CorrectedSource{}, wrap("context builder", err)
	}
	src, err := yangparse.ReadFile(abs)
	if err != nil {
		return CorrectedSource{}, wrap("context builder", err)
	}
	s := CorrectedSource{path: abs, text: src}
	if err := s.correct(corrections); err != nil {
		return CorrectedSource{}, wrap("context builder", fmt.Errorf("correct %s: %w", abs, err))
	}
	if s.text == src {
		return CorrectedSource{}, wrap("context builder", fmt.Errorf("%w: %s is unchanged", ErrStaleCorrection, abs))
	}
	return s, nil
}

func (s *CorrectedSource) correct(rules []SourceCorrection) error {
	if len(rules) == 0 {
		return errors.New("expected at least one correction")
	}
	if err := yangparse.CheckInputBounds(s.text, s.path); err != nil {
		return err
	}
	names := make(map[string]bool)
	var targets []string
	for _, r := range rules {
		if r.normalize == nil && r.name == "drop-deviation" {
			if !validAbsoluteSchemaNodeID(r.target, true) || slices.Contains(targets, r.target) {
				return fmt.Errorf("invalid or duplicate deviation target %q", r.target)
			}
			targets = append(targets, r.target)
			continue
		}
		if r.normalize == nil || strings.TrimSpace(r.name) == "" || r.name == "drop-deviation" || names[r.name] {
			return fmt.Errorf("invalid or duplicate normalizer %q", r.name)
		}
		names[r.name] = true
		edits, err := r.normalize(s.text)
		if err != nil {
			return fmt.Errorf("%s: %w", r.name, err)
		}
		if len(edits) == 0 {
			return fmt.Errorf("%w: %s", ErrStaleCorrection, r.name)
		}
		if err := s.apply(r.name, edits); err != nil {
			return fmt.Errorf("%s: %w", r.name, err)
		}
	}

	// A dropped statement may itself contain a nonstandard pattern escape.
	// The chosen engine enforces its policy on the remaining statements.
	opts := yangparse.ParseOptions{AllowPatternEscapes: true}
	spans := make(map[*yangparse.Statement][2]int)
	if len(targets) > 0 {
		opts.OnDeviation = func(st *yangparse.Statement, start, end int) { spans[st] = [2]int{start, end} }
	}
	roots, _, err := yangparse.ParseWithOptions(s.text, s.path, opts)
	if err != nil {
		return err
	}
	if len(roots) != 1 || roots[0].Keyword != "module" || !validYangIdentifier(roots[0].Argument, true) {
		return errors.New("expected a single named module")
	}
	root := roots[0]
	s.name, s.revision = strings.Clone(root.Argument), strings.Clone(moduleRevision(root))
	if len(targets) == 0 {
		return nil
	}
	return s.drop(root, targets, spans)
}

func (s *CorrectedSource) apply(name string, edits []SourceEdit) error {
	var out strings.Builder
	start, line := 0, 1
	for _, edit := range edits {
		pos := edit.Offset
		if pos < start || pos > len(s.text) || edit.Before == "" || edit.Before == edit.After || !utf8.ValidString(edit.Before) || !utf8.ValidString(edit.After) ||
			strings.ContainsAny(edit.Before, "\r\n") || strings.ContainsAny(edit.After, "\r\n") {
			return fmt.Errorf("invalid or overlapping edit at byte %d", pos)
		}
		if !strings.HasPrefix(s.text[pos:], edit.Before) {
			return fmt.Errorf("%w at byte %d", ErrStaleCorrection, pos)
		}
		if len(edit.After) > yangparse.MaxInputBytes-out.Len()-(pos-start) {
			return fmt.Errorf("corrected source exceeds %d bytes", yangparse.MaxInputBytes)
		}
		segment := s.text[start:pos]
		line += strings.Count(segment, "\n") + strings.Count(segment, "\r") - strings.Count(segment, "\r\n")
		out.WriteString(segment)
		out.WriteString(edit.After)
		s.rewrites = append(s.rewrites, SourceRewrite{File: s.path, Name: name, Line: line, Offset: pos, Before: strings.Clone(edit.Before), After: strings.Clone(edit.After)})
		start = pos + len(edit.Before)
	}
	if len(s.text)-start > yangparse.MaxInputBytes-out.Len() {
		return fmt.Errorf("corrected source exceeds %d bytes", yangparse.MaxInputBytes)
	}
	out.WriteString(s.text[start:])
	s.text = out.String()
	return nil
}

func (s *CorrectedSource) drop(root *yangparse.Statement, targets []string, spans map[*yangparse.Statement][2]int) error {
	found := make(map[string]bool)
	var out strings.Builder
	start := 0
	for _, st := range root.SubStatements() {
		if st.Keyword != "deviation" || !slices.Contains(targets, st.Argument) {
			continue
		}
		if found[st.Argument] {
			return fmt.Errorf("ambiguous deviation target %q", st.Argument)
		}
		found[st.Argument] = true
		span := spans[st]
		before := s.text[span[0]:span[1]]
		// Keep subsequent locations stable, including on the same line.
		after := strings.Map(func(r rune) rune {
			if r == '\n' || r == '\r' || r == '\t' {
				return r
			}
			return ' '
		}, before)
		_, line, _ := st.Position()
		s.rewrites = append(s.rewrites, SourceRewrite{File: s.path, Name: "drop-deviation", Target: strings.Clone(st.Argument), Line: line, Offset: span[0], Before: strings.Clone(before), After: after})
		out.WriteString(s.text[start:span[0]])
		out.WriteString(after)
		start = span[1]
	}
	for _, target := range targets {
		if !found[target] {
			return fmt.Errorf("%w: deviation %q", ErrStaleCorrection, target)
		}
	}
	out.WriteString(s.text[start:])
	s.text = out.String()
	return nil
}
