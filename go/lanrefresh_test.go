// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"net"
	"testing"
)

func TestFilterSMBHostsSkipsGatewayAndDedupes(t *testing.T) {
	got := filterSMBHosts([]string{"192.168.3.9", "192.168.1.1", "192.168.3.4", "192.168.3.9", ""}, map[string]bool{"192.168.1.1": true})
	if len(got) != 2 || got[0] != "192.168.3.4" || got[1] != "192.168.3.9" {
		t.Fatalf("filterSMBHosts = %v", got)
	}
}

func TestAnnouncerSetLANsReplacesListAndKicks(t *testing.T) {
	_, ipnet, _ := net.ParseCIDR("192.168.3.39/24")
	l1 := &lanInfo{Name: "WLAN", Address: "192.168.3.39", Prefix: 24, Network: ipnet, Broadcast: net.ParseIP("192.168.3.255")}
	l2 := &lanInfo{Name: "以太网", Address: "192.168.1.3", Prefix: 24, Network: ipnet, Broadcast: net.ParseIP("192.168.1.255")}
	a := &announcer{
		quit: make(chan struct{}), kick: make(chan struct{}, 1),
		visible: true, replies: map[string]bool{"old": true}, peers: map[string]*peer{},
	}
	a.setLANs([]*lanInfo{l1, l2})
	got := a.getLANs()
	if len(got) != 2 || got[0].Address != l1.Address || got[1].Address != l2.Address {
		t.Fatalf("lan list = %+v", got)
	}
	select {
	case <-a.kick:
	default:
		t.Fatal("setLANs should kick an immediate announce")
	}
	if a.tick != 0 || len(a.replies) != 0 {
		t.Fatalf("setLANs should reset tick/replies, got tick=%d replies=%d", a.tick, len(a.replies))
	}
	first := a.getLANs()
	first[0] = nil
	if a.getLANs()[0] == nil {
		t.Fatal("getLANs must return a copy")
	}
}

func TestBuildWebShareLinksPrimaryFirst(t *testing.T) {
	l1 := &lanInfo{Name: "WLAN", Address: "192.168.3.39"}
	l2 := &lanInfo{Name: "以太网", Address: "192.168.1.3"}
	links, link := buildWebShareLinks([]*lanInfo{l1, l2}, l1, 18653, "tok")
	if len(links) != 2 || link != "http://192.168.3.39:18653/w/tok/" {
		t.Fatalf("links=%v link=%s", links, link)
	}
	if links[0]["address"] != "192.168.3.39" || links[1]["address"] != "192.168.1.3" {
		t.Fatalf("unexpected order: %v", links)
	}
}
