// SPDX-License-Identifier: GPL-3.0-only
//
// appnearby_test.go: 「手机端光埠快传 App 正在附近」存在感记录测试。
package main

import (
	"strings"
	"testing"
	"time"
)

func TestParseNearbyHello(t *testing.T) {
	if h := parseNearbyHello(appCollabDiscoveryMsg); h.Name != "" || h.Platform != "" {
		t.Fatalf("旧版纯文本探测不应解析出信息，got %+v", h)
	}
	raw := appCollabDiscoveryMsg + `:{"t":"lumferry-phone","v":1,"name":"HUAWEI Mate 70 Pro","model":"CLS-AL00","platform":"harmony"}`
	h := parseNearbyHello(raw)
	if h.Name != "HUAWEI Mate 70 Pro" || h.Model != "CLS-AL00" || h.Platform != "harmony" {
		t.Fatalf("解析新版探测失败：%+v", h)
	}
	long := parseNearbyHello(appCollabDiscoveryMsg + `:{"name":"` + strings.Repeat("鸿", 55) + `","platform":"harmony"}`)
	if n := len([]rune(long.Name)); n != 40 {
		t.Fatalf("名称应截断到 40 字符，got %d", n)
	}
	if bad := parseNearbyHello(appCollabDiscoveryMsg + `:{bad json`); bad.Name != "" || bad.Platform != "" {
		t.Fatalf("坏 JSON 不应影响发现：%+v", bad)
	}
}

func TestNoteNearbyLifecycle(t *testing.T) {
	as := &appCollabServer{nearby: map[string]*appNearbyDevice{}}
	// 首次广播：新设备 -> 需要刷新状态。
	if !as.noteNearby("192.168.1.50", appNearbyHello{Name: "Mate 70", Model: "CLS-AL00", Platform: "harmony"}) {
		t.Fatal("首次发现手机应返回 changed=true")
	}
	list := as.nearbyList()
	if len(list) != 1 || list[0].Host != "192.168.1.50" || list[0].Name != "Mate 70" || list[0].Platform != "harmony" {
		t.Fatalf("nearbyList 不符合预期：%+v", list)
	}
	if list[0].Seen <= 0 {
		t.Fatalf("seen 应为毫秒时间戳：%+v", list[0])
	}
	// 同一台手机重复广播、信息不变：不应触发刷新。
	if as.noteNearby("192.168.1.50", appNearbyHello{Name: "Mate 70", Model: "CLS-AL00", Platform: "harmony"}) {
		t.Fatal("重复广播不应返回 changed=true")
	}
	// 旧版 App 只发纯文本探测：也应出现，平台为空、有默认名称。
	if !as.noteNearby("192.168.1.51", parseNearbyHello(appCollabDiscoveryMsg)) {
		t.Fatal("旧版 App 探测也应被登记")
	}
	old := as.nearbyList()
	if len(old) != 2 {
		t.Fatalf("应有两台附近手机，got %d", len(old))
	}
	var legacy *appNearbyInfo
	for i := range old {
		if old[i].Host == "192.168.1.51" {
			legacy = &old[i]
		}
	}
	if legacy == nil || legacy.Name == "" || legacy.Platform != "" {
		t.Fatalf("旧版 App 记录不符合预期：%+v", legacy)
	}
	// 超时后 list 与 janitor 都应清理。
	as.mu.Lock()
	as.nearby["192.168.1.50"].Seen = time.Now().Add(-appNearbyTTL - time.Second)
	as.mu.Unlock()
	if got := as.nearbyList(); len(got) != 1 || got[0].Host != "192.168.1.51" {
		t.Fatalf("超时设备应不在 nearbyList 中：%+v", got)
	}
	// 过期的同一 IP 重新广播，仍算新设备。
	if !as.noteNearby("192.168.1.50", appNearbyHello{Name: "Mate 70", Platform: "harmony"}) {
		t.Fatal("过期后重新出现应返回 changed=true")
	}
}

func TestAppNearbyInviteRejectsBadHost(t *testing.T) {
	m := &mirrorManager{appCollab: &appCollabServer{nearby: map[string]*appNearbyDevice{}, port: 53319}}
	for _, host := range []string{"", "not-an-ip", "8.8.8.8", "::1"} {
		if ip := parseNearbyInviteHost(host); ip != nil {
			t.Fatalf("host %q 不应通过校验", host)
		}
	}
	if ip := parseNearbyInviteHost("192.168.1.50"); ip == nil {
		t.Fatal("局域网私有 IPv4 应通过校验")
	}
	_ = m
}
