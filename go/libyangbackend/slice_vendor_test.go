// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo && vendormodels

package libyangbackend_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	b "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

func TestSliceVendorJunos(t *testing.T) {
	root := os.Getenv("CAMBIUM_JUNOS")
	if root == "" {
		t.Fatal("set CAMBIUM_JUNOS")
	}
	files, err := filepath.Glob(filepath.Join(root, "junos", "*.yang"))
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
	ctx := censusVendor(t, []string{filepath.Join(root, "junos"), filepath.Join(root, "common")}, modules)
	payload := func(changed bool) []byte {
		var s strings.Builder
		s.WriteString(`{"junos-conf-root:configuration":{"junos-conf-interfaces:interfaces":{"interface":[`)
		for i := 0; i < 400; i++ {
			if i > 0 {
				s.WriteByte(',')
			}
			desc := i
			if changed && i == 1 {
				desc = 999
			}
			fmt.Fprintf(&s, `{"name":"et-0/0/%d","description":"uplink %d","unit":[{"name":"0"},{"name":"1"}]}`, i, desc)
		}
		s.WriteString(`]}}}`)
		return []byte(s.String())
	}
	mode := b.ParseMode{Strict: true, NoState: true, ParseOnly: true}
	a, err := ctx.Parse(b.FormatJSONIETF, mode, payload(false))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	c, err := ctx.Parse(b.FormatJSONIETF, mode, payload(true))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	diff, err := a.Diff(c, b.DiffOpts{})
	if err != nil {
		t.Fatal(err)
	}
	defer diff.Close()
	if diff.IsEmpty() {
		t.Fatal("full trees unexpectedly equal")
	}
	path := `/junos-conf-root:configuration/junos-conf-interfaces:interfaces/interface[name='et-0/0/0']`
	selected, err := a.Slice([]string{path})
	if err != nil {
		t.Fatal(err)
	}
	defer selected.Close()
	other, err := c.Slice([]string{path})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	diff, err = selected.Diff(other, b.DiffOpts{})
	if err != nil {
		t.Fatal(err)
	}
	defer diff.Close()
	if !diff.IsEmpty() {
		t.Fatalf("selected trees differ: %+v", diff.Edits())
	}
	checkJunosSlice(t, selected, []string{"0", "1"})
	unit, err := a.Slice([]string{path + `/unit[name='0']`})
	if err != nil {
		t.Fatal(err)
	}
	defer unit.Close()
	checkJunosSlice(t, unit, []string{"0"})
}

func checkJunosSlice(t *testing.T, tree *b.DataTree, units []string) {
	t.Helper()
	data, err := tree.Serialize(b.FormatJSONIETF, b.DefaultSerializeFlags())
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Configuration struct {
			Interfaces struct {
				Interface []struct {
					Name string `json:"name"`
					Unit []struct {
						Name string `json:"name"`
					} `json:"unit"`
				} `json:"interface"`
			} `json:"junos-conf-interfaces:interfaces"`
		} `json:"junos-conf-root:configuration"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	entries := doc.Configuration.Interfaces.Interface
	if len(entries) != 1 || entries[0].Name != "et-0/0/0" || len(entries[0].Unit) != len(units) {
		t.Fatalf("unexpected selection: %s", data)
	}
	for i, name := range units {
		if entries[0].Unit[i].Name != name {
			t.Fatalf("unexpected unit selection: %s", data)
		}
	}
}

func TestSliceVendorOpenConfig(t *testing.T) {
	root := os.Getenv("CAMBIUM_OPENCONFIG")
	if root == "" {
		t.Fatal("set CAMBIUM_OPENCONFIG")
	}
	ctx := censusVendor(t, []string{filepath.Join(root, "release", "models"), filepath.Join(root, "third_party", "ietf")}, []string{"iana-if-type", "openconfig-network-instance-types", "openconfig-bgp-types", "openconfig-packet-match-types", "openconfig-policy-types", "openconfig-ospf-types", "openconfig-mpls-types", "openconfig-vlan-types", "openconfig-policy-forwarding", "openconfig-system"})
	data := []byte(`{"openconfig-system:system":{"ntp":{"servers":{"server":[{"address":"192.0.2.10","config":{"address":"192.0.2.10","prefer":true}},{"address":"192.0.2.11","config":{"address":"192.0.2.11"}}]}}}}`)
	tree, err := ctx.Parse(b.FormatJSONIETF, b.ParseMode{Strict: true, NoState: true, ParseOnly: true}, data)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	selected, err := tree.Slice([]string{`/openconfig-system:system/ntp/servers/server[address='192.0.2.10']`})
	if err != nil {
		t.Fatal(err)
	}
	defer selected.Close()
	got, err := selected.Serialize(b.FormatJSONIETF, b.DefaultSerializeFlags())
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		System struct {
			NTP struct {
				Servers struct {
					Server []struct {
						Address string `json:"address"`
						Config  struct {
							Address string `json:"address"`
							Prefer  bool   `json:"prefer"`
						} `json:"config"`
					} `json:"server"`
				} `json:"servers"`
			} `json:"ntp"`
		} `json:"openconfig-system:system"`
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatal(err)
	}
	servers := doc.System.NTP.Servers.Server
	if len(servers) != 1 || servers[0].Address != "192.0.2.10" || servers[0].Config.Address != "192.0.2.10" || !servers[0].Config.Prefer {
		t.Fatalf("unexpected selection: %s", got)
	}
}
