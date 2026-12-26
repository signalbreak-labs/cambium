// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build vendorbench

package bench

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func BenchmarkVendor(b *testing.B) {
	dir := b.TempDir()
	run(b, "", "python3", "models.py", "prepare", dir)
	// The worker links the archives under internal/libyang/.build.
	b.Setenv("CAMBIUM_BUILD_DIR", "")
	run(b, "", "bash", "../internal/libyang/build.sh")
	worker := filepath.Join(dir, "worker")
	// The Go cache does not track the native archives linked by cgo.
	run(b, "", "go", "build", "-a", "-tags=vendorbench", "-o", worker, "./internal/worker")
	samples := os.Getenv("CAMBIUM_BENCH_SAMPLES")
	if samples == "" {
		samples = "100"
	}
	for _, name := range []string{"juniper", "openconfig"} {
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				table := run(b, filepath.Join(dir, name), worker, name, samples)
				b.Logf("\n%s", table)
			}
		})
	}
}

func run(b *testing.B, dir, cmd string, args ...string) []byte {
	b.Helper()
	command := exec.CommandContext(b.Context(), cmd, args...)
	command.Dir = dir
	out, err := command.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			b.Fatalf("%s: %v\n%s%s", cmd, err, out, exit.Stderr)
		}
		b.Fatal(err)
	}
	return out
}
