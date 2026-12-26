// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build vendorbench

// Command worker measures a single vendor context in a fresh process.
package main

import (
	"fmt"
	"log"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/signalbreak-labs/cambium/go/libyangbackend"
)

func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: worker MODEL_SET LATENCY_SAMPLES")
	}
	samples, err := strconv.Atoi(os.Args[2])
	if err != nil || samples < 1 {
		log.Fatal("expected a positive integer sample count")
	}
	if err := measure(os.Args[1], samples); err != nil {
		log.Fatal(err)
	}
}

func measure(set string, count int) error {
	modules, err := os.ReadFile("modules.txt")
	if err != nil {
		return fmt.Errorf("read module list: %w", err)
	}
	names := strings.Fields(string(modules))
	before, err := rssKiB()
	if err != nil {
		return err
	}
	start := time.Now()
	ctx, err := libyangbackend.NewContext()
	if err != nil {
		return err
	}
	defer ctx.Close()
	if err := ctx.SetSearchPath("."); err != nil {
		return err
	}
	for _, name := range names {
		if err := ctx.LoadModule(name); err != nil {
			return fmt.Errorf("load %s: %w", name, err)
		}
	}
	build := time.Since(start)
	after, err := rssKiB()
	if err != nil {
		return err
	}

	var payloads [3][]byte
	switch set {
	case "juniper":
		payloads = junosPayloads()
	case "openconfig":
		payloads = openconfigPayloads()
	default:
		return fmt.Errorf("unknown model set %q", set)
	}
	var table strings.Builder
	fmt.Fprintf(&table, "\n%s | modules=%d build_ms=%.3f context_rss_MiB=%.2f (before_KiB=%d after_KiB=%d)\n", set, len(names), float64(build)/float64(time.Millisecond), float64(after-before)/1024, before, after)
	fmt.Fprintln(&table, "payload\tbytes\tsamples\tparse_p50_ms\tparse_p99_ms\tcombined_p50_ms\tcombined_p99_ms\tsplit_1_req/s\tsplit_2_req/s\tsplit_4_req/s\tsplit_8_req/s")
	for i, data := range payloads {
		fmt.Fprintf(&table, "%s\t%d\t%d", []string{"S", "M", "L"}[i], len(data), count)
		for _, combined := range []bool{false, true} {
			durations, err := latencies(ctx, data, count, combined)
			if err != nil {
				return fmt.Errorf("%s payload %d combined=%t: %w", set, i, combined, err)
			}
			fmt.Fprintf(&table, "\t%.3f\t%.3f", float64(nearestRank(durations, 50))/float64(time.Millisecond), float64(nearestRank(durations, 99))/float64(time.Millisecond))
		}
		for _, workers := range []int{1, 2, 4, 8} {
			rate, err := throughput(ctx, data, workers, count)
			if err != nil {
				return fmt.Errorf("%s payload %d throughput with %d workers: %w", set, i, workers, err)
			}
			fmt.Fprintf(&table, "\t%.1f", rate)
		}
		fmt.Fprintln(&table)
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	if _, err := w.Write([]byte(table.String())); err != nil {
		return fmt.Errorf("write benchmark table: %w", err)
	}
	return w.Flush()
}

// smaps_rollup accounts for resident Go, native and shared pages at the time of the read.
func rssKiB() (int64, error) {
	data, err := os.ReadFile("/proc/self/smaps_rollup")
	if err != nil {
		return 0, fmt.Errorf("read process RSS: %w", err)
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[0] == "Rss:" && fields[2] == "kB" {
			v, err := strconv.ParseInt(fields[1], 10, 64)
			if err != nil {
				return 0, fmt.Errorf("parse process RSS: %w", err)
			}
			return v, nil
		}
	}
	return 0, fmt.Errorf("missing Rss in /proc/self/smaps_rollup")
}

var (
	parseOnly = libyangbackend.ParseMode{Strict: true, NoState: true, ParseOnly: true}
	validate  = libyangbackend.ValidateMode{NoState: true, MultiError: true}
)

func latencies(ctx *libyangbackend.Context, data []byte, count int, combined bool) ([]time.Duration, error) {
	samples := make([]time.Duration, count)
	for i := range samples {
		var tree *libyangbackend.DataTree
		var err error
		start := time.Now()
		if combined {
			tree, err = ctx.ParseWithValidation(libyangbackend.FormatJSONIETF, libyangbackend.ParseMode{Strict: true}, validate, data)
		} else {
			tree, err = ctx.Parse(libyangbackend.FormatJSONIETF, parseOnly, data)
		}
		samples[i] = time.Since(start)
		if err != nil {
			return nil, err
		}
		tree.Close()
	}
	slices.Sort(samples)
	return samples, nil
}

// nearestRank takes a sorted, nonempty sample and a percentile from 1 through 100.
func nearestRank(samples []time.Duration, percentile int) time.Duration {
	return samples[(len(samples)*percentile-1)/100]
}

func throughput(ctx *libyangbackend.Context, data []byte, workers, samples int) (float64, error) {
	perWorker := 1 + (samples-1)/workers
	startGate := make(chan struct{})
	var ready, done sync.WaitGroup
	errors := make([]error, workers)
	for i := range workers {
		ready.Add(1)
		done.Go(func() {
			ready.Done()
			<-startGate
			for range perWorker {
				tree, err := ctx.Parse(libyangbackend.FormatJSONIETF, parseOnly, data)
				if err != nil {
					errors[i] = err
					return
				}
				err = tree.Validate(validate)
				tree.Close()
				if err != nil {
					errors[i] = err
					return
				}
			}
		})
	}
	ready.Wait()
	start := time.Now()
	close(startGate)
	done.Wait()
	elapsed := time.Since(start)
	for _, err := range errors {
		if err != nil {
			return 0, err
		}
	}
	return float64(workers*perWorker) / elapsed.Seconds(), nil
}
