// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package cambium

import (
	"os"
	"path/filepath"
	"testing"
)

// Linux can still resolve ../sample.yang after removing the current directory.
// A failure to get an absolute path belongs to the load, not revision matching.
func TestDiscoveryWhenWorkingDirectoryRemoved(t *testing.T) {
	dir := t.TempDir()
	removed := filepath.Join(dir, "removed")
	if err := os.Mkdir(removed, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sample.yang"), []byte(`module sample { namespace "urn:sample"; prefix s; revision 2024-01-01; }`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(removed)
	if err := os.Remove(removed); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Getwd(); err == nil {
		t.Fatal("unexpected working directory")
	}
	var selected moduleCandidate
	if !moduleFileMatchesRevisionCandidate("../sample.yang", "sample", "2024-01-01", sourceValidation{}, &selected) {
		t.Fatal("lost a matching revision")
	}
}
