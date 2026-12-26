// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build vendorbench

package main

import (
	"crypto/sha256"
	"fmt"
	"testing"
	"time"
)

func TestJunosIssue62Payloads(t *testing.T) {
	want := []struct {
		size   int
		digest string
	}{
		{143, "f4461ca8996de930a94ddecb555984aa0ea853bdc2ae8c9f9cbfdba4d53d72e8"},
		{3867, "215d3a53f017a384422f752b6a227c21ebc88e233d7e2c81ae36aeba9c550f21"},
		{323046, "2ca7cc3bd8a79dd3d1429d4f41e88ab59c5318ef1a99fbc8542149637b743308"},
	}
	for i, data := range junosPayloads() {
		if len(data) != want[i].size || fmt.Sprintf("%x", sha256.Sum256(data)) != want[i].digest {
			t.Errorf("payload %d: got %d bytes, SHA-256 %x", i, len(data), sha256.Sum256(data))
		}
	}
}

func TestNearestRank(t *testing.T) {
	for _, tc := range []struct{ count, p50, p99 int }{
		{1, 1, 1}, {2, 1, 2}, {99, 50, 99}, {100, 50, 99}, {101, 51, 100},
	} {
		samples := make([]time.Duration, tc.count)
		for i := range samples {
			samples[i] = time.Duration(i + 1)
		}
		if got := nearestRank(samples, 50); got != time.Duration(tc.p50) {
			t.Errorf("p50 of %d: %d", tc.count, got)
		}
		if got := nearestRank(samples, 99); got != time.Duration(tc.p99) {
			t.Errorf("p99 of %d: %d", tc.count, got)
		}
	}
}
