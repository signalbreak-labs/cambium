// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package yangparse

import (
	"strconv"
	"strings"
	"testing"
)

func TestScanDoubleQuotedUnescapedAllocations(t *testing.T) {
	const source = "\"héllo\tworld\r!\";"
	p := parser{src: source, line: 3, col: 4, tcol: 4}
	value, err := p.scanDoubleQuoted()
	if err != nil || value != "héllo\tworld\r!" {
		t.Fatalf("scan = %q, %v", value, err)
	}
	if p.pos != len(source)-1 || p.line != 3 || p.col != 19 || p.tcol != 25 {
		t.Fatalf("position = (%d, %d, %d, %d)", p.pos, p.line, p.col, p.tcol)
	}
	allocs := testing.AllocsPerRun(100, func() {
		p := parser{src: source, line: 3, col: 4, tcol: 4}
		_, err := p.scanDoubleQuoted()
		if err != nil {
			t.Fatal(err)
		}
	})
	if allocs != 0 {
		t.Fatalf("scan allocated %g times, want zero", allocs)
	}
}

func BenchmarkParseDoubleQuoted(b *testing.B) {
	var model strings.Builder
	model.WriteString("module benchmark { namespace \"urn:benchmark\"; prefix b;\n")
	for i := range 100 {
		model.WriteString("leaf example" + strconv.Itoa(i) + " { type string; description \"A representative unescaped description.\"; }\n")
	}
	model.WriteByte('}')
	input := model.String()
	b.ReportAllocs()
	b.SetBytes(int64(len(input)))
	for b.Loop() {
		if _, err := Parse(input, "benchmark.yang"); err != nil {
			b.Fatal(err)
		}
	}
}
