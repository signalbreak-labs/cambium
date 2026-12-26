// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package yangparse

import "testing"

func TestCorrectionSpans(t *testing.T) {
	const dev = `deviation "/a:x" + "/a:y" { description "}"; /* } */ deviate not-supported; }`
	src := "module a { /* λ */ " + dev + ` type string { pattern "\*"; } }`
	var got string
	_, ws, err := ParseWithOptions(src, "a", ParseOptions{AllowPatternEscapes: true, OnDeviation: func(_ *Statement, start, end int) { got = src[start:end] }})
	if err != nil || got != dev || len(ws) != 1 || src[ws[0].Offset:ws[0].Offset+2] != `\*` {
		t.Fatalf("got %q, warnings %+v, error %v", got, ws, err)
	}
}
