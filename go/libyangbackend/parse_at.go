// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend

import "fmt"

// ParseAt parses value at an absolute instance path and returns the full data
// tree. "/" delegates to Parse in any format. At other paths, FormatJSON and
// FormatJSONIETF accept a single container or keyed-list entry as a JSON object.
// Every list step requires all its key predicates. Omitted entry keys come from
// the path, and supplied keys must identify the same instance. ParseMode applies
// to the resulting document, including the ancestors. Success freezes c.
func (c *Context) ParseAt(path string, format Format, mode ParseMode, value []byte) (*DataTree, error) {
	if path == "/" {
		return c.Parse(format, mode, value)
	}
	if format != FormatJSON && format != FormatJSONIETF {
		return nil, wrap("parse", fmt.Errorf("subtree format %d is unsupported (expected JSON or JSON_IETF)", format))
	}
	opts, err := mode.raw()
	if err != nil {
		return nil, err
	}
	raw, err := c.raw.ParseAt(path, opts, value)
	if err != nil {
		return nil, wrap("parse", err)
	}
	return &DataTree{owner: c, raw: raw}, nil
}
