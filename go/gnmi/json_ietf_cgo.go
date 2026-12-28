// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package gnmi

import (
	"errors"

	backend "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

// JSONIETFAtomicUpdate serializes tree as JSON_IETF and extracts the value at
// path as one atomic update payload. The path is Cambium's absolute data path
// form (for example, "/example:top/list"). Predicates are rejected: pass the
// list or leaf-list path itself so the ordered value remains one atomic I6
// update.
func JSONIETFAtomicUpdate(tree *backend.DataTree, path string, flags backend.SerializeFlags) (Update, error) {
	if tree == nil {
		return Update{}, dataPathError("nil data tree")
	}
	segments, err := parseDataPath(path)
	if err != nil {
		return Update{}, dataPathError(err.Error())
	}
	doc, err := tree.Serialize(backend.FormatJSONIETF, flags)
	if err != nil {
		return Update{}, err
	}
	value, err := extractJSONIETFValue(doc, path, segments)
	if err != nil {
		return Update{}, dataPathError(err.Error())
	}
	return Update{
		Path:     path,
		Encoding: EncodingJSONIETF,
		Value:    value,
	}, nil
}

func dataPathError(msg string) error {
	return &backend.Error{Code: backend.RuleCodeDataPath, Op: "gnmi json_ietf update", Err: errors.New(msg)}
}
