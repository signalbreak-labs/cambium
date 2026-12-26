// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build vendorbench

package main

import (
	"fmt"
	"strings"
)

// The three issue #62 fixtures are byte-for-byte reproducible.
func junosPayloads() [3][]byte {
	return [3][]byte{
		[]byte(`{"junos-conf-root:configuration":{"junos-conf-system:system":{"ntp":{"server":[{"name":"192.0.2.10","prefer":[null]},{"name":"192.0.2.11"}]}}}}`),
		[]byte(junosConfig(2, 1, 4, 2, 10, 4)),
		[]byte(junosConfig(400, 2, 400, 100, 1000, 200)),
	}
}

func junosConfig(nIf, unitsPer, nNbr, nPol, nTerms, nSys int) string {
	var b strings.Builder
	b.WriteString(`{"junos-conf-root:configuration":{`)
	b.WriteString(`"junos-conf-system:system":{"host-name":"r1","ntp":{"server":[`)
	for i := 0; i < max(2, nSys/10); i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"name":"192.0.2.%d"}`, i%250+1)
	}
	b.WriteString(`]},"syslog":{"host":[`)
	for i := 0; i < max(1, nSys/10); i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"name":"198.51.100.%d","contents":[{"name":"any","notice":[null]}]}`, i%250+1)
	}
	b.WriteString(`]}},`)
	b.WriteString(`"junos-conf-interfaces:interfaces":{"interface":[`)
	for i := 0; i < nIf; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"name":"et-0/0/%d","description":"uplink %d","mtu":9192,"unit":[`, i, i)
		for u := 0; u < unitsPer; u++ {
			if u > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, `{"name":"%d","family":{"inet":{"address":[{"name":"10.%d.%d.%d/31"}]}}}`, u, (i/256)%256, i%256, u*2)
		}
		b.WriteString(`]}`)
	}
	b.WriteString(`]},`)
	b.WriteString(`"junos-conf-policy-options:policy-options":{"policy-statement":[`)
	for p := 0; p < nPol; p++ {
		if p > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"name":"POL-%d","term":[`, p)
		for t := 0; t < 5; t++ {
			if t > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, `{"name":"t%d","from":{"route-filter":[{"address":"10.%d.0.0/16","choice-ident":"orlonger","choice-value":""}]},"then":{"accept":[null]}}`, t, (p*5+t)%256)
		}
		b.WriteString(`]}`)
	}
	b.WriteString(`]},`)
	b.WriteString(`"junos-conf-firewall:firewall":{"family":{"inet":{"filter":[`)
	nf := max(1, nTerms/50)
	per := nTerms / nf
	for f := 0; f < nf; f++ {
		if f > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"name":"FLT-%d","term":[`, f)
		for t := 0; t < per; t++ {
			if t > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, `{"name":"t%d","from":{"source-address":[{"name":"10.%d.%d.0/24"}],"protocol":["tcp"],"destination-port":["%d"]},"then":{"accept":[null]}}`, t, f%256, t%256, 1000+t)
		}
		b.WriteString(`]}`)
	}
	b.WriteString(`]}}},`)
	b.WriteString(`"junos-conf-protocols:protocols":{"bgp":{"group":[`)
	ng := max(1, nNbr/20)
	pn := nNbr / ng
	for g := 0; g < ng; g++ {
		if g > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"name":"EBGP-%d","type":"external","import":["POL-0"],"export":["POL-1"],"neighbor":[`, g)
		for n := 0; n < pn; n++ {
			if n > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, `{"name":"10.%d.%d.1","description":"peer %d","peer-as":"%d"}`, 100+g, n, n, 64512+n)
		}
		b.WriteString(`]}`)
	}
	b.WriteString(`]}}`)
	b.WriteString(`}}`)
	return b.String()
}

func openconfigPayloads() [3][]byte {
	const ntp = `"openconfig-system:system":{"ntp":{"servers":{"server":[{"address":"192.0.2.10","config":{"address":"192.0.2.10","prefer":true}},{"address":"192.0.2.11","config":{"address":"192.0.2.11"}}]}}}`
	withInterfaces := func(count int) []byte {
		var b strings.Builder
		b.WriteString("{" + ntp + `,"openconfig-interfaces:interfaces":{"interface":[`)
		for i := 0; i < count; i++ {
			if i > 0 {
				b.WriteByte(',')
			}
			fmt.Fprintf(&b, `{"name":"eth%[1]d","config":{"name":"eth%[1]d","type":"iana-if-type:ethernetCsmacd","description":"uplink %[1]d","mtu":9192},"subinterfaces":{"subinterface":[{"index":0,"config":{"index":0}}]}}`, i)
		}
		b.WriteString(`]}}`)
		return []byte(b.String())
	}
	return [3][]byte{[]byte("{" + ntp + "}"), withInterfaces(20), withInterfaces(1600)}
}
