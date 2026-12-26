// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package cambium

import (
	"testing"

	"github.com/signalbreak-labs/cambium/go/internal/yangparse"
)

func TestPatternSyntaxMemoScope(t *testing.T) {
	ctx := &Context{}
	m := &moduleData{ctx: ctx}
	stmts, err := yangparse.Parse(`type string {
		pattern "[a-z]+" { error-message "first"; }
		pattern "[a-z]+" { modifier invert-match; error-message "second"; }
	}
	type string { pattern "["; }
	type string { pattern "[a-z]+" { modifier unknown; } }`, "patterns.yang")
	if err != nil {
		t.Fatal(err)
	}
	ctx.beginRebuild()
	patterns, _, err := m.patterns(stmts[0])
	if err != nil || len(patterns) != 2 || len(ctx.build.validPatterns) != 1 || !ctx.build.validPatterns["[a-z]+"] {
		t.Fatalf("patterns = %+v, cache = %v, err = %v", patterns, ctx.build.validPatterns, err)
	}
	for i, want := range []string{"first", "second"} {
		message, ok := patterns[i].ErrorMessage()
		if !ok || message != want || patterns[i].IsInverted() != (i == 1) {
			t.Fatalf("pattern %d lost its own metadata: %+v", i, patterns[i])
		}
	}
	if err := ctx.endRebuild(nil); err != nil || ctx.build.validPatterns != nil {
		t.Fatalf("cache retained on success: %v, %v", ctx.build.validPatterns, err)
	}
	ctx.beginRebuild()
	if len(ctx.build.validPatterns) != 0 {
		t.Fatal("reused an earlier build's results")
	}
	if _, _, err := m.patterns(stmts[0]); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.patterns(stmts[2]); err == nil {
		t.Fatal("cached syntax hid an invalid modifier")
	}
	_, _, err = m.patterns(stmts[1])
	if err == nil || len(ctx.build.validPatterns) != 1 {
		t.Fatalf("invalid expression cached: %v, %v", ctx.build.validPatterns, err)
	}
	if err := ctx.endRebuild(err); err == nil || ctx.build.validPatterns != nil {
		t.Fatalf("cache retained on failure: %v, %v", ctx.build.validPatterns, err)
	}
}
