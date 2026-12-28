// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build !cgo

package main

import (
	"fmt"
	"os"
)

func runDefault(dir string, selected []string) {
	runPure(dir, selected)
}

func runDataTreeDiff(_ string, _ []string) {
	fmt.Fprintln(os.Stderr, "datatree-diff requires cgo (deprecated libyang backend)")
	os.Exit(1)
}
