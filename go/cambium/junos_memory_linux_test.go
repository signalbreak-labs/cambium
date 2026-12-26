// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build linux && vendormodels

package cambium_test

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/signalbreak-labs/cambium/go/cambium"
)

// TestGoMirrorBudget measures the pure-Go Junos mirror in its own Linux test
// process. From go/ on an 8-vCPU machine, run:
//
//	CAMBIUM_JUNOS=/path/to/bundle GOMAXPROCS=8 CGO_ENABLED=0 go test -tags vendormodels ./cambium -run '^TestGoMirrorBudget$' -count=1 -v
//
// Under bundle/{junos,common}, use Juniper/yang at 7a619c35, 24.4/24.4R2/native/
// conf-and-rpcs/{junos/conf,common}/models. In the class-of-service and
// dynamic-profiles modules, fix the five occurrences each of pattern "\*";
// to pattern "\\*"; for strict parsing, matching the original measurement.
func TestGoMirrorBudget(t *testing.T) {
	goMirrorBudget(t, false)
}

// TestSelectiveGoMirrorBudget checks the same projections on the reduced context.
func TestSelectiveGoMirrorBudget(t *testing.T) {
	goMirrorBudget(t, true)
}

func goMirrorBudget(t *testing.T, selective bool) {
	t.Helper()
	// VmHWM covers the entire process. Isolate each build even when running
	// the full vendormodels suite or repeating the test with -count.
	if os.Getenv("CAMBIUM_MEMORY_CHILD") != t.Name() {
		binary, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), binary, "-test.v", "-test.run=^"+t.Name()+"$")
		cmd.Env = append(os.Environ(), "CAMBIUM_MEMORY_CHILD="+t.Name())
		output, err := cmd.CombinedOutput()
		t.Log(string(output))
		if err != nil {
			t.Fatalf("measuring %s: %v", t.Name(), err)
		}
		return
	}
	root := os.Getenv("CAMBIUM_JUNOS")
	if root == "" {
		t.Fatal("set CAMBIUM_JUNOS to the directory containing junos/ and common/")
	}
	builder, err := cambium.NewContextBuilder(cambium.ContextFlags{DisableSearchdirCwd: true})
	if err != nil {
		t.Fatal(err)
	}
	// The digest covers relative paths and contents, including dependencies.
	// A smaller or different revision can otherwise produce a false budget pass.
	filesHash := sha256.New()
	var modules []string
	for _, dir := range []string{"junos", "common"} {
		path := filepath.Join(root, dir)
		if err := builder.SearchPath(path); err != nil {
			t.Fatal(err)
		}
		files, err := filepath.Glob(filepath.Join(path, "*.yang"))
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			name := filepath.Base(file)
			if _, err := fmt.Fprintf(filesHash, "%s/%s %x\n", dir, name, sha256.Sum256(data)); err != nil {
				t.Fatal(err)
			}
			if dir == "junos" {
				module, _, _ := strings.Cut(name, "@")
				modules = append(modules, module)
			}
		}
	}
	const corpus = "26b1cec9400850862b63e3c31f38c97f650f0f207ee5e27bc2475315e321d5f3"
	if got := fmt.Sprintf("%x", filesHash.Sum(nil)); got != corpus {
		t.Fatalf("unexpected Junos corpus: digest %s, want %s", got, corpus)
	}
	const system = "/jc:configuration/jc-system:system"
	cases := []struct {
		path   string
		nodes  int
		digest string
	}{
		{system + "/jc-system:ntp", 66, "5311a1bfd7fe7389b681a2f0005137c27aaafd6fb4febdfc4950a3144ec83449"},
		{system + "/jc-system:syslog", 223, "d71a5dc12de9db096ef6a4284ec8b192c79217ad9140466e09c6481b8344cf5f"},
		{system + "/jc-system:login", 230, "50aa8f08d1492fef859521e77d53f1768eb69c7ec838c9d56f2aadfef482c034"},
		{system, 35337, "6f7e768589ca48a334c38fbd81657fe18bd2c4ab2d24681e740f3022d87af17d"},
	}
	var ctx *cambium.Context
	start := time.Now()
	if selective {
		paths := make([]string, 0, len(cases))
		for _, tc := range cases {
			paths = append(paths, tc.path)
		}
		ctx, err = builder.BuildForSchemaPaths("junos-conf-root", modules, paths)
	} else {
		for _, name := range modules {
			if err := builder.LoadModule(name, nil, nil); err != nil {
				t.Fatal(err)
			}
		}
		ctx, err = builder.Build()
	}
	if err != nil {
		t.Fatal(err)
	}
	defer ctx.Close()
	if selective {
		t.Logf("selective loading and Build took %s (target 3s on 8 CPUs)", time.Since(start))
		var got []string
		for _, module := range ctx.Modules() {
			got = append(got, module.Name())
		}
		want := []string{"junos-conf-root", "junos-conf-system"}
		if !slices.Equal(got, want) {
			t.Errorf("loaded modules = %v, want %v", got, want)
		}
	}
	buildPeak := junosPeakRSS(t)
	mod, err := ctx.Schema("junos-conf-root")
	if err != nil {
		t.Fatal(err)
	}
	options := cambium.DefaultProjectionOptions()
	options.ConfigOnly = true
	for _, tc := range cases {
		projection, err := cambium.ProjectSchemaPaths(mod, []string{tc.path}, options)
		if err != nil {
			t.Fatal(err)
		}
		hash := sha256.New()
		nodes := 0
		projection.WalkPreOrder(func(n cambium.ProjectedNode) bool {
			nodes++
			_, err := fmt.Fprintf(hash, "%q %q %q %d %d %d\n",
				n.Node.Path(), n.Node.QualifiedPath(), n.Node.NamespaceQualifiedPath(), n.Node.Kind(), n.Role, len(n.Children))
			if err != nil {
				t.Fatal(err)
			}
			return true
		})
		if digest := fmt.Sprintf("%x", hash.Sum(nil)); nodes != tc.nodes || digest != tc.digest {
			t.Errorf("%s: %d ordered nodes with digest %s, want %d with digest %s", tc.path, nodes, digest, tc.nodes, tc.digest)
		}
	}
	peak := junosPeakRSS(t)
	t.Logf("32 candidates, peak RSS: %d KiB at Build, %d KiB through projections", buildPeak, peak)
	budgetKiB := int64(1_500_000_000 / 1024)
	if selective {
		budgetKiB = 512_000_000 / 1024
	}
	if peak > budgetKiB {
		t.Errorf("peak RSS %d KiB exceeds budget (%d KiB)", peak, budgetKiB)
	}
}

func junosPeakRSS(t *testing.T) int64 {
	t.Helper()
	status, err := os.ReadFile("/proc/self/status")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(string(status), "\n") {
		if value, ok := strings.CutPrefix(line, "VmHWM:"); ok {
			var kib int64
			if _, err := fmt.Sscanf(value, "%d kB", &kib); err != nil || kib <= 0 {
				t.Fatalf("invalid VmHWM %q", value)
			}
			return kib
		}
	}
	t.Fatal("/proc/self/status has no VmHWM field")
	return 0
}
