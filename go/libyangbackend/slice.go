// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend

// Slice returns an independent tree containing each selected subtree, its
// ancestors, and their list keys in source order. Paths are absolute and use
// module names, quoted equality predicates for every list key, and [.='value']
// for a configuration leaf-list. Keyless lists and state leaf-lists can be
// included by selecting their parent. A valid path with no match adds no data.
// Select anydata and anyxml as whole nodes only.
// Predicates use the first matching union member. A differently typed value
// with the same spelling can yield an empty result even on validated data.
// "/" selects the entire tree. An empty paths slice selects nothing.
// A connecting non-presence container is default if all retained children
// are default. Do not apply a slice diff to a full tree, as it can remove
// ancestors of unselected nodes. The caller owns the result and must Close it.
func (t *DataTree) Slice(paths []string) (*DataTree, error) {
	if t == nil {
		return nil, &Error{Code: RuleCodeDataPath, Op: "slice", Err: ErrContextClosed}
	}
	raw, err := t.raw.Slice(paths)
	if err != nil {
		return nil, &Error{Code: RuleCodeDataPath, Op: "slice", Err: err}
	}
	return &DataTree{owner: t.owner, raw: raw}, nil
}
