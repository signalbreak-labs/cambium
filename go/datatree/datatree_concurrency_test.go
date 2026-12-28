// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree_test

import (
	"fmt"
	"sync"
	"testing"

	"github.com/signalbreak-labs/cambium/go/datatree"
)

func TestConcurrentIndependentTrees(t *testing.T) {
	mods := loadOrderedMods(t)
	const seedDoc = `{"ordered-demo:config":{"marker":"M","entry":[{"name":"c","value":1},{"name":"a","value":2}],"tag":["z","a"]}}`
	seed, err := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(seedDoc))
	if err != nil {
		t.Fatal(err)
	}

	const goroutines = 8
	const iterations = 15
	errs := make(chan error, goroutines*iterations)
	var wg sync.WaitGroup
	for g := range goroutines {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range iterations {
				tr, err := seed.Duplicate()
				if err != nil {
					errs <- fmt.Errorf("g%d/%d Duplicate: %w", id, i, err)
					return
				}
				if err := tr.Validate(); err != nil {
					errs <- fmt.Errorf("g%d/%d Validate: %w", id, i, err)
					return
				}
				for _, mode := range []datatree.WithDefaultsMode{
					datatree.WithDefaultsExplicit,
					datatree.WithDefaultsTrim,
					datatree.WithDefaultsReportAll,
					datatree.WithDefaultsReportAllTagged,
				} {
					if _, err := tr.SerializeWithOptions(datatree.FormatJSONIETF, datatree.SerializeOptions{WithDefaults: mode}); err != nil {
						errs <- fmt.Errorf("g%d/%d SerializeWithOptions(%d): %w", id, i, mode, err)
						return
					}
				}
				if _, err := tr.Select("//ordered-demo:entry"); err != nil {
					errs <- fmt.Errorf("g%d/%d Select: %w", id, i, err)
					return
				}
				sl, err := tr.Slice([]string{"/ordered-demo:config/entry[name='a']"})
				if err != nil {
					errs <- fmt.Errorf("g%d/%d Slice: %w", id, i, err)
					return
				}
				list, err := tr.UserOrderedListAt("/ordered-demo:config/entry")
				if err != nil {
					errs <- fmt.Errorf("g%d/%d UserOrderedListAt: %w", id, i, err)
					return
				}
				if err := list.MoveBefore(1, 0); err != nil {
					errs <- fmt.Errorf("g%d/%d MoveBefore: %w", id, i, err)
					return
				}
				if _, err := tr.SetValue("/ordered-demo:config/marker", fmt.Sprintf("g%d-i%d", id, i)); err != nil {
					errs <- fmt.Errorf("g%d/%d SetValue: %w", id, i, err)
					return
				}
				diff, err := sl.Diff(tr, datatree.DiffOpts{})
				if err != nil {
					errs <- fmt.Errorf("g%d/%d Diff: %w", id, i, err)
					return
				}
				if err := sl.DiffApply(diff); err != nil {
					errs <- fmt.Errorf("g%d/%d DiffApply: %w", id, i, err)
					return
				}
				extra, err := datatree.ParseModules(mods, datatree.FormatJSONIETF, []byte(`{"ordered-demo:config":{"entry":[{"name":"x","value":9}]}}`))
				if err != nil {
					errs <- fmt.Errorf("g%d/%d ParseModules: %w", id, i, err)
					return
				}
				if err := tr.Merge(extra, datatree.MergeOpts{}); err != nil {
					errs <- fmt.Errorf("g%d/%d Merge: %w", id, i, err)
					return
				}
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}
