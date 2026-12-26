// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo && vendormodels

package libyangbackend_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	b "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

func TestParseAtVendor(t *testing.T) {
	junos := os.Getenv("CAMBIUM_JUNOS")
	oc := os.Getenv("CAMBIUM_OPENCONFIG")
	if junos == "" || oc == "" {
		t.Fatal("set CAMBIUM_JUNOS and CAMBIUM_OPENCONFIG")
	}
	files, err := filepath.Glob(filepath.Join(junos, "junos", "*.yang"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 32 {
		t.Fatalf("expected 32 Junos modules, got %d", len(files))
	}
	var modules []string
	for _, f := range files {
		name, _, _ := strings.Cut(filepath.Base(f), "@")
		modules = append(modules, name)
	}
	jctx := censusVendor(t, []string{filepath.Join(junos, "junos"), filepath.Join(junos, "common")}, modules)
	octx := censusVendor(t, []string{filepath.Join(oc, "release", "models"), filepath.Join(oc, "third_party", "ietf")}, []string{"iana-if-type", "openconfig-network-instance-types", "openconfig-bgp-types", "openconfig-packet-match-types", "openconfig-policy-types", "openconfig-ospf-types", "openconfig-mpls-types", "openconfig-vlan-types", "openconfig-policy-forwarding", "openconfig-system"})
	mode := b.ParseMode{Strict: true, NoState: true, ParseOnly: true}
	for _, tc := range []struct {
		name              string
		ctx               *b.Context
		path, value, full string
	}{
		{"junos ntp", jctx, "/junos-conf-root:configuration/junos-conf-system:system/ntp", `{"server":[{"name":"192.0.2.10"}]}`, `{"junos-conf-root:configuration":{"junos-conf-system:system":{"ntp":{"server":[{"name":"192.0.2.10"}]}}}}`},
		{"openconfig ntp", octx, "/openconfig-system:system/ntp", `{"servers":{"server":[{"address":"192.0.2.10","config":{"address":"192.0.2.10","prefer":true}},{"address":"192.0.2.11","config":{"address":"192.0.2.11"}}]}}`, `{"openconfig-system:system":{"ntp":{"servers":{"server":[{"address":"192.0.2.10","config":{"address":"192.0.2.10","prefer":true}},{"address":"192.0.2.11","config":{"address":"192.0.2.11"}}]}}}}`},
		{"junos unit", jctx, "/junos-conf-root:configuration/junos-conf-interfaces:interfaces/interface[name='et-0/0/0']/unit[name='0']", `{"name":"0","family":{"inet":{"address":[{"name":"10.0.0.0/31"}]}}}`, `{"junos-conf-root:configuration":{"junos-conf-interfaces:interfaces":{"interface":[{"name":"et-0/0/0","unit":[{"name":"0","family":{"inet":{"address":[{"name":"10.0.0.0/31"}]}}}]}]}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want, err := tc.ctx.Parse(b.FormatJSONIETF, mode, []byte(tc.full))
			if err != nil {
				t.Fatal(err)
			}
			defer want.Close()
			got, err := tc.ctx.ParseAt(tc.path, b.FormatJSONIETF, mode, []byte(tc.value))
			if err != nil {
				t.Fatal(err)
			}
			defer got.Close()
			flags := b.DefaultSerializeFlags()
			flags.KeepEmptyContainers = true
			actual, err := got.Serialize(b.FormatJSONIETF, flags)
			if err != nil {
				t.Fatal(err)
			}
			expected, err := want.Serialize(b.FormatJSONIETF, flags)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(actual, expected) {
				t.Fatalf("ParseAt: %s\nParse: %s", actual, expected)
			}
			if tc.name == "junos unit" {
				var doc struct {
					Configuration struct {
						Interfaces struct {
							Interface []struct {
								Unit []json.RawMessage `json:"unit"`
							} `json:"interface"`
						} `json:"junos-conf-interfaces:interfaces"`
					} `json:"junos-conf-root:configuration"`
				}
				if err := json.Unmarshal(actual, &doc); err != nil {
					t.Fatal(err)
				}
				if len(doc.Configuration.Interfaces.Interface) != 1 || len(doc.Configuration.Interfaces.Interface[0].Unit) != 1 {
					t.Fatalf("unexpected unit tree: %s", actual)
				}
				round, err := tc.ctx.ParseAt(tc.path, b.FormatJSONIETF, mode, doc.Configuration.Interfaces.Interface[0].Unit[0])
				if err != nil {
					t.Fatal(err)
				}
				defer round.Close()
				serialized, err := round.Serialize(b.FormatJSONIETF, flags)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(serialized, actual) {
					t.Fatalf("round trip: %s; want %s", serialized, actual)
				}
				conflict, err := tc.ctx.ParseAt(tc.path, b.FormatJSONIETF, mode, []byte(`{"name":"1"}`))
				if conflict != nil {
					conflict.Close()
				}
				if err == nil {
					t.Fatal("conflicting unit key accepted")
				}
			}
		})
	}
}
