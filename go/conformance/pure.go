// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

// Package conformance runs Cambium's shared /conformance corpus. It reads
// manifest.toml, parses each fixture through the pure-Go datatree engine
// (RunPure / RunPureCase), and asserts equality with the golden outputs after
// format-aware whitespace normalization (never reordering elements or members).
// While the deprecated cgo backend remains in tree, cgo builds also expose the
// legacy libyang runner (Run / RunCase) and differential lane
// (RunDataTreeDifferential). A case with expect = "reject" has no goldens: a
// validating parse must refuse its input instead.
package conformance

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	core "github.com/signalbreak-labs/cambium/go/cambium"
	"github.com/signalbreak-labs/cambium/go/datatree"
	"github.com/signalbreak-labs/cambium/go/gnmi"
	"github.com/signalbreak-labs/cambium/go/internal/confmanifest"
)

// Case is one entry in manifest.toml. Kept as an alias so existing callers
// continue to work while the parser lives in the cgo-free internal package.
type Case = confmanifest.Case

// Wrong verdicts, reported after the engine that gave them.
const (
	msgAcceptedReject = "accepted a document the case expects to be rejected"
	msgRejectedAccept = "rejected a document the case expects to be accepted"
)

// FindConformanceDir walks up from the current directory to locate the shared
// conformance directory (the one containing manifest.toml).
func FindConformanceDir() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		candidate := filepath.Join(dir, "conformance", "manifest.toml")
		if _, err := os.Stat(candidate); err == nil {
			return filepath.Join(dir, "conformance"), nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("could not locate conformance/manifest.toml above %s", dir)
		}
		dir = parent
	}
}

// LoadManifest delegates to the shared confmanifest parser.
func LoadManifest(path string) ([]Case, error) {
	return confmanifest.Load(path)
}

type pureFormat int

const (
	pureFormatXML pureFormat = iota
	pureFormatJSON
	pureFormatJSONIETF
)

type pureCaseOutput struct {
	name   string
	format pureFormat
	data   []byte
}

// RunPure executes the named datatree-enabled cases (or all datatree-enabled
// data-tier cases when only is empty) in pure Go against the shared golden
// outputs, returning the passing and failing case names.
func RunPure(conformanceDir string, only []string) (passed, failed []string, err error) {
	cases, err := LoadManifest(filepath.Join(conformanceDir, "manifest.toml"))
	if err != nil {
		return nil, nil, err
	}
	enabled := map[string]bool{}
	for _, n := range only {
		enabled[n] = true
	}
	for _, c := range cases {
		if len(only) > 0 && !enabled[c.Name] {
			continue
		}
		if c.EffectiveTier() == confmanifest.TierSchemaIR {
			continue
		}
		if !c.DataTree {
			// Skip json-ietf-anydata-anyxml-representation until its golden is
			// repaired when the frozen libyang 5.4.9 backend is removed.
			continue
		}
		if e := RunPureCase(conformanceDir, c); e != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", c.Name, e))
		} else {
			passed = append(passed, c.Name)
		}
	}
	return passed, failed, nil
}

// RunPureCase loads the case's modules in pure Go, parses and validates its
// input with datatree, and asserts every expected format matches the golden
// bytes after whitespace-only normalization. For a reject case it asserts that
// datatree refuses the input instead.
func RunPureCase(conformanceDir string, c Case) error {
	if c.EffectiveTier() == confmanifest.TierSchemaIR {
		return fmt.Errorf("RunPureCase cannot execute schema-ir case %q", c.Name)
	}
	if c.EffectiveExpect() == confmanifest.ExpectReject {
		input, err := rejectCaseInput(conformanceDir, c)
		if err != nil {
			return err
		}
		rejection, err := dataTreeRejection(conformanceDir, c, input)
		if err != nil {
			return fmt.Errorf("datatree: %w", err)
		}
		if rejection == nil {
			return fmt.Errorf("datatree: %s", msgAcceptedReject)
		}
		return nil
	}
	outputs, err := dataTreeCaseOutputs(conformanceDir, c)
	if err != nil {
		return fmt.Errorf("datatree: %w", err)
	}
	for _, actual := range outputs {
		goldenPath := filepath.Join(conformanceDir, c.Expected[actual.name])
		expected, err := os.ReadFile(goldenPath)
		if err != nil {
			return fmt.Errorf("read golden %s: %w", goldenPath, err)
		}
		if !bytes.Equal(formatPureBytesForCompare(actual.format, expected), formatPureBytesForCompare(actual.format, actual.data)) {
			return fmt.Errorf(
				"%s output does not match golden %s\n--- expected ---\n%s\n--- actual ---\n%s",
				actual.name, goldenPath, snippet(expected), snippet(actual.data),
			)
		}
	}
	return nil
}

func dataTreeCaseOutputs(conformanceDir string, c Case) ([]pureCaseOutput, error) {
	var dtWD datatree.WithDefaultsMode
	if c.SerializeDefaults != "" {
		var err error
		dtWD, err = parseDataTreeWithDefaults(c.SerializeDefaults)
		if err != nil {
			return nil, err
		}
	}
	if c.Input == "" {
		return nil, fmt.Errorf("case %q has no input", c.Name)
	}
	if c.InputFormat == "" {
		return nil, fmt.Errorf("case %q has no input-format", c.Name)
	}

	moduleDir := filepath.Join(conformanceDir, c.Module)
	inputPath := filepath.Join(conformanceDir, c.Input)
	ctx, err := core.NewContext()
	if err != nil {
		return nil, err
	}
	defer ctx.Close()
	if err := ctx.SetSearchPath(moduleDir); err != nil {
		return nil, err
	}
	if err := loadModulesInDirPure(ctx, moduleDir); err != nil {
		return nil, err
	}

	input, err := os.ReadFile(inputPath)
	if err != nil {
		return nil, fmt.Errorf("read input: %w", err)
	}
	inFmt, err := parseDataTreeFormat(c.InputFormat)
	if err != nil {
		return nil, err
	}
	// Bind every implemented module so top-level nodes from several modules are
	// accepted and validated together.
	var tree *datatree.Tree
	if c.OpType != "" {
		dtOp, err := parseDataTreeOpType(c.OpType)
		if err != nil {
			return nil, err
		}
		tree, err = datatree.ParseOpModules(ctx.Modules(), inFmt, dtOp, input)
		if err != nil {
			return nil, err
		}
	} else {
		tree, err = datatree.ParseModules(ctx.Modules(), inFmt, input)
		if err != nil {
			return nil, err
		}
	}
	if err := tree.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", msgRejectedAccept, err)
	}

	formats := make([]string, 0, len(c.Expected))
	for f := range c.Expected {
		formats = append(formats, f)
	}
	sort.Strings(formats)

	outputs := make([]pureCaseOutput, 0, len(formats))
	for _, fmtName := range formats {
		if strings.EqualFold(fmtName, "gnmi-json-ietf") {
			if c.GNMIPath == "" {
				return nil, fmt.Errorf("case %q requests gnmi-json-ietf output without gnmi-path", c.Name)
			}
			update, err := gnmi.JSONIETFAtomicUpdateTree(tree, c.GNMIPath, datatree.SerializeOptions{WithDefaults: dtWD})
			if err != nil {
				return nil, err
			}
			actual, err := json.MarshalIndent(update, "", "  ")
			if err != nil {
				return nil, fmt.Errorf("marshal gnmi update: %w", err)
			}
			actual = append(actual, '\n')
			outputs = append(outputs, pureCaseOutput{name: fmtName, format: pureFormatJSONIETF, data: actual})
			continue
		}
		dtFmt, outFmt, err := parsePureOutputFormat(fmtName)
		if err != nil {
			return nil, err
		}
		var data []byte
		if c.SerializeDefaults != "" {
			data, err = tree.SerializeWithOptions(dtFmt, datatree.SerializeOptions{WithDefaults: dtWD})
		} else {
			data, err = tree.Serialize(dtFmt)
		}
		if err != nil {
			return nil, err
		}
		outputs = append(outputs, pureCaseOutput{name: fmtName, format: outFmt, data: data})
	}
	return outputs, nil
}

// rejectCaseInput reads a reject case's input. A document with no top-level
// data node is refused: an empty document proves nothing about validation.
func rejectCaseInput(conformanceDir string, c Case) ([]byte, error) {
	if c.Input == "" || c.InputFormat == "" {
		return nil, fmt.Errorf("case %q has no input or input-format", c.Name)
	}
	input, err := os.ReadFile(filepath.Join(conformanceDir, c.Input))
	if err != nil {
		return nil, fmt.Errorf("read input: %w", err)
	}
	if !hasTopLevelData(c.InputFormat, input) {
		return nil, fmt.Errorf("case %q: a reject input needs at least one top-level data node", c.Name)
	}
	return input, nil
}

// hasTopLevelData reports whether input holds a top-level data node. Input
// that does not decode counts as data: refusing it is the engines' verdict.
func hasTopLevelData(format string, input []byte) bool {
	if len(bytes.TrimSpace(input)) == 0 {
		return false
	}
	if strings.EqualFold(format, "xml") {
		dec := xml.NewDecoder(bytes.NewReader(input))
		for {
			tok, err := dec.Token()
			if err != nil {
				return !errors.Is(err, io.EOF)
			}
			if _, ok := tok.(xml.StartElement); ok {
				return true
			}
		}
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(input, &members); err != nil {
		return true
	}
	return len(members) > 0
}

// dataTreeRejection parses input with datatree and validates the tree. It
// returns datatree's refusal (a parse or validation error), or nil when
// datatree accepts the document; err is a harness failure, never a verdict.
func dataTreeRejection(conformanceDir string, c Case, input []byte) (rejection, err error) {
	moduleDir := filepath.Join(conformanceDir, c.Module)
	ctx, err := core.NewContext()
	if err != nil {
		return nil, err
	}
	defer ctx.Close()
	if err := ctx.SetSearchPath(moduleDir); err != nil {
		return nil, err
	}
	if err := loadModulesInDirPure(ctx, moduleDir); err != nil {
		return nil, err
	}
	inFmt, err := parseDataTreeFormat(c.InputFormat)
	if err != nil {
		return nil, err
	}
	// Bind every implemented module, as dataTreeCaseOutputs does.
	tree, rejection := datatree.ParseModules(ctx.Modules(), inFmt, input)
	if rejection != nil {
		return rejection, nil
	}
	return tree.Validate(), nil
}

func loadModulesInDirPure(ctx *core.Context, dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read module dir: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".yang" {
			continue
		}
		if isSubmodule(filepath.Join(dir, e.Name())) {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	stems := make([]string, 0, len(names))
	for _, n := range names {
		stem := strings.TrimSuffix(n, ".yang")
		if at := strings.IndexByte(stem, '@'); at >= 0 {
			stem = stem[:at]
		}
		if err := ctx.LoadModule(stem); err != nil {
			return err
		}
		stems = append(stems, stem)
	}
	// Loading defers the schema build: surface its error here, not as a
	// module missing from ctx.Modules().
	for _, stem := range stems {
		if _, err := ctx.Schema(stem); err != nil {
			return err
		}
	}
	return nil
}

func isSubmodule(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return strings.HasPrefix(strings.TrimSpace(string(data)), "submodule ")
}

func parseDataTreeWithDefaults(s string) (datatree.WithDefaultsMode, error) {
	switch strings.ToLower(s) {
	case "", "explicit":
		return datatree.WithDefaultsExplicit, nil
	case "trim":
		return datatree.WithDefaultsTrim, nil
	case "all", "report-all":
		return datatree.WithDefaultsReportAll, nil
	case "all-tagged", "report-all-tagged":
		return datatree.WithDefaultsReportAllTagged, nil
	default:
		return 0, fmt.Errorf("with-defaults serialization mode %q is not supported", s)
	}
}

func parseDataTreeOpType(s string) (datatree.OpType, error) {
	switch strings.ToLower(s) {
	case "rpc":
		return datatree.OpTypeRPC, nil
	case "reply":
		return datatree.OpTypeReply, nil
	case "notification":
		return datatree.OpTypeNotification, nil
	default:
		return 0, fmt.Errorf("unsupported datatree op-type: %s", s)
	}
}

func parseDataTreeFormat(s string) (datatree.Format, error) {
	switch strings.ToLower(s) {
	case "xml":
		return datatree.FormatXML, nil
	case "json", "json-ietf", "json_ietf":
		return datatree.FormatJSONIETF, nil
	default:
		return 0, fmt.Errorf("unsupported datatree input format: %s", s)
	}
}

func parsePureOutputFormat(s string) (dtFormat datatree.Format, outFormat pureFormat, err error) {
	switch strings.ToLower(s) {
	case "xml":
		return datatree.FormatXML, pureFormatXML, nil
	case "json":
		return datatree.FormatJSONIETF, pureFormatJSON, nil
	case "json-ietf", "json_ietf":
		return datatree.FormatJSONIETF, pureFormatJSONIETF, nil
	default:
		return 0, 0, fmt.Errorf("unsupported datatree output format: %s", s)
	}
}

func formatPureBytesForCompare(format pureFormat, b []byte) []byte {
	b = normalize(b)
	switch format {
	case pureFormatJSON, pureFormatJSONIETF:
		var buf bytes.Buffer
		if err := json.Compact(&buf, b); err == nil {
			return buf.Bytes()
		}
	case pureFormatXML:
		return compactXMLWhitespace(b)
	}
	return b
}

func compactXMLWhitespace(b []byte) []byte {
	dec := xml.NewDecoder(bytes.NewReader(b))
	var out bytes.Buffer
	enc := xml.NewEncoder(&out)
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return b
		}
		if chars, ok := tok.(xml.CharData); ok && strings.TrimSpace(string(chars)) == "" {
			continue
		}
		if err := enc.EncodeToken(tok); err != nil {
			return b
		}
	}
	if err := enc.Flush(); err != nil {
		return b
	}
	return out.Bytes()
}

// normalize strips trailing ASCII whitespace, matching the conformance contract.
func normalize(b []byte) []byte {
	return bytes.TrimRight(b, " \t\r\n\v\f")
}

func snippet(b []byte) string {
	if len(b) > 512 {
		b = b[:512]
	}
	return string(b)
}
