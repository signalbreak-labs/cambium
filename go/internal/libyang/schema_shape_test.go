// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyang

import "testing"

func TestSchemaShapeConfig(t *testing.T) {
	c, _ := freezeRawContext(t)
	fields, err := c.SchemaShape("/freeze-a:top", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(fields) != 2 || fields[0].Config != RawConfigRw || fields[1].Config != RawConfigRw {
		t.Fatalf("expected effective config true on parent and child: %+v", fields)
	}
}
