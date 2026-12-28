// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package main

import (
	"fmt"
	"os"

	"github.com/signalbreak-labs/cambium/go/conformance"
)

func runDefault(dir string, selected []string) {
	passed, failed, err := conformance.Run(dir, selected)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	for _, name := range passed {
		fmt.Printf("PASS %s\n", name)
	}
	for _, f := range failed {
		fmt.Printf("FAIL %s\n", f)
	}
	fmt.Printf("\nconformance: %d passed, %d failed\n", len(passed), len(failed))
	if len(failed) > 0 {
		os.Exit(1)
	}
}

func runDataTreeDiff(dir string, selected []string) {
	passed, skipped, failed, err := conformance.RunDataTreeDifferential(dir, selected)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	for _, name := range passed {
		fmt.Printf("PASS %s\n", name)
	}
	for _, name := range skipped {
		fmt.Printf("SKIP %s\n", name)
	}
	for _, f := range failed {
		fmt.Printf("FAIL %s\n", f)
	}
	fmt.Printf("\ndatatree differential: %d passed, %d skipped, %d failed\n", len(passed), len(skipped), len(failed))
	if len(failed) > 0 {
		os.Exit(1)
	}
}
