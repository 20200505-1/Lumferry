// SPDX-License-Identifier: GPL-3.0-only
//
// multilan_test.go: 多网卡并行（电脑热点 + 家里 Wi-Fi 同时广播/互传）相关单测。

package main

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

// twoLANTestApp 构造一个同时启用两张网卡的测试 app：
// WLAN（10.20.30.39/24，主网卡，模拟家里 Wi-Fi）与 WLAN 4（192.168.137.1/24，模拟电脑移动热点）。
func twoLANTestApp(t *testing.T) (*uiApp, *lanInfo, *lanInfo) {
	t.Helper()
	t.Setenv("LOCALAPPDATA", t.TempDir())
	dir := t.TempDir()
	_, n1, _ := net.ParseCIDR("10.20.30.0/24")
	_, n2, _ := net.ParseCIDR("192.168.137.0/24")
	l1 := &lanInfo{Name: "WLAN", Address: "10.20.30.39", Prefix: 24, Network: n1, Broadcast: net.ParseIP("10.20.30.255")}
	l2 := &lanInfo{Name: "WLAN 4", Address: "192.168.137.1", Prefix: 24, Network: n2, Broadcast: net.ParseIP("192.168.137.255")}
	app := newUIApp(commonFlags{name: "TEST-PC"}, l1, &Identity{}, filepath.Join(dir, "received"), filepath.Join(dir, "outbox"), 0)
	app.lans = []*lanInfo{l1, l2}
	t.Cleanup(func() {
		app.stopWebShare(false)
		app.stopLocalSend(false)
		app.cancel()
	})
	return app, l1, l2
}

func TestMultiLANMatching(t *testing.T) {
	app, l1, l2 := twoLANTestApp(t)
	lans := []*lanInfo{l1, l2}
	cases := []struct {
		ip   string
		want *lanInfo
	}{
		{"10.20.30.77", l1},    // 家里 Wi-Fi 上的手机
		{"192.168.137.23", l2}, // 连电脑热点的手机
		{"10.0.0.5", nil},      // 陌生网段
		{"10.20.30.39", nil},   // 本机地址不算“对端主机”
		{"192.168.137.1", nil}, // 本机地址不算“对端主机”
	}
	for _, c := range cases {
		if got := lanForIP(lans, net.ParseIP(c.ip)); got != c.want {
			t.Errorf("lanForIP(%s) = %v, want %v", c.ip, got, c.want)
		}
	}
	if !onLANSegment(lans, net.ParseIP("10.20.30.39")) || !onLANSegment(lans, net.ParseIP("192.168.137.1")) || !onLANSegment(lans, net.ParseIP("192.168.137.88")) {
		t.Error("onLANSegment should accept both subnets including our own addresses")
	}
	if onLANSegment(lans, net.ParseIP("10.0.0.5")) {
		t.Error("onLANSegment must reject foreign subnets")
	}
	if app.lanForIP(net.ParseIP("192.168.137.9")) != l2 || app.lanForIP(net.ParseIP("10.0.0.5")) != nil {
		t.Error("uiApp.lanForIP mismatch")
	}
	if !app.onLocalSegment(net.ParseIP("192.168.137.9")) || app.onLocalSegment(net.ParseIP("10.0.0.5")) {
		t.Error("uiApp.onLocalSegment mismatch")
	}
}

func TestLocalSendAnnounceMultiLAN(t *testing.T) {
	app, l1, l2 := twoLANTestApp(t)
	ls := app.ls
	addrs := ls.announceTargets()
	if len(addrs) != 3 {
		t.Fatalf("announceTargets = %v, want multicast + 2 broadcasts", addrs)
	}
	if !addrs[0].IP.Equal(net.ParseIP(lsMulticastIP)) {
		t.Fatalf("first target should be multicast, got %v", addrs[0])
	}
	var b1, b2 *net.UDPAddr
	for _, a := range addrs[1:] {
		if a.IP.Equal(l1.Broadcast) {
			b1 = a
		}
		if a.IP.Equal(l2.Broadcast) {
			b2 = a
		}
	}
	if b1 == nil || b2 == nil {
		t.Fatalf("missing subnet broadcast targets: %v", addrs)
	}
	if got := ls.announceSrcIP(b1); !got.Equal(net.ParseIP(l1.Address)) {
		t.Errorf("src for WLAN broadcast = %v, want %s", got, l1.Address)
	}
	if got := ls.announceSrcIP(b2); !got.Equal(net.ParseIP(l2.Address)) {
		t.Errorf("src for hotspot broadcast = %v, want %s", got, l2.Address)
	}
	if got := ls.announceSrcIP(addrs[0]); !got.Equal(net.ParseIP(l1.Address)) {
		t.Errorf("src for multicast = %v, want primary %s", got, l1.Address)
	}
}

func TestWebShareMultiLANLinks(t *testing.T) {
	app, l1, l2 := twoLANTestApp(t)
	if err := app.startWebShare(); err != nil {
		t.Fatalf("startWebShare: %v", err)
	}
	info := app.webShareInfo()
	links, _ := info["links"].([]map[string]any)
	if len(links) != 2 {
		t.Fatalf("links = %#v, want 2 entries", info["links"])
	}
	u1, _ := links[0]["url"].(string)
	u2, _ := links[1]["url"].(string)
	if links[0]["address"] != l1.Address || !strings.HasPrefix(u1, "http://10.20.30.39:") || !strings.Contains(u1, "/w/") {
		t.Fatalf("primary link wrong: %#v", links[0])
	}
	if links[1]["address"] != l2.Address || !strings.HasPrefix(u2, "http://192.168.137.1:") || !strings.Contains(u2, "/w/") {
		t.Fatalf("hotspot link wrong: %#v", links[1])
	}
	if info["url"] != u1 {
		t.Fatalf("primary url = %v, want %s", info["url"], u1)
	}
	// 二维码：默认给主网卡链接；?addr= 指定热点网卡也应返回 PNG。
	srv := httptest.NewServer(app.routes())
	defer srv.Close()
	for _, q := range []string{"", "?addr=" + url.QueryEscape(l2.Address)} {
		resp, err := http.Get(srv.URL + "/api/web/qr" + q)
		if err != nil {
			t.Fatalf("GET qr%s: %v", q, err)
		}
		if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/png" {
			t.Fatalf("qr%s status=%d type=%s", q, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
		var b [8]byte
		_, _ = resp.Body.Read(b[:])
		resp.Body.Close()
		if b[0] != 0x89 || b[1] != 'P' {
			t.Fatalf("qr%s is not a PNG", q)
		}
	}
	// 放行规则：两张网卡所在网段的手机、本机两个地址都放行；陌生网段拒绝。
	for _, ra := range []string{"192.168.137.23:5000", "10.20.30.77:5000", "10.20.30.39:5000", "192.168.137.1:5000", "127.0.0.1:5000"} {
		if !app.wsRemoteAllowed(&http.Request{RemoteAddr: ra}) {
			t.Errorf("wsRemoteAllowed(%s) = false, want true", ra)
		}
	}
	for _, ra := range []string{"10.9.9.9:5000", "198.51.100.7:5000"} {
		if app.wsRemoteAllowed(&http.Request{RemoteAddr: ra}) {
			t.Errorf("wsRemoteAllowed(%s) = true, want false", ra)
		}
	}
}

func TestUISettingsMultiLANPayload(t *testing.T) {
	app, l1, l2 := twoLANTestApp(t)
	p := app.settingsPayload()
	if p["lanMode"] != "all" {
		t.Errorf("lanMode = %v, want all", p["lanMode"])
	}
	if p["lanAddress"] != l1.Address || p["lanName"] != l1.Name {
		t.Errorf("primary lan wrong in settings payload: %v %v", p["lanAddress"], p["lanName"])
	}
	if p["lanPending"] != false {
		t.Errorf("lanPending = %v, want false", p["lanPending"])
	}
	items, _ := p["lanList"].([]map[string]any)
	// lanList 来自本机真实网卡；合成测试网卡不会出现在其中，因此这里只校验每项字段完整、current 为布尔值。
	if len(items) == 0 || items[0]["name"] == "" || items[0]["address"] == "" {
		t.Errorf("lanList missing real adapters: %v", items)
	}
	if _, ok := items[0]["current"].(bool); !ok {
		t.Errorf("lanList item current should be bool: %v", items[0])
	}
	// state.me.nets 应列出两张网卡（界面提示“已启用网络”用）。
	st := app.statePayload()
	me, _ := st["me"].(map[string]any)
	nets, _ := me["nets"].([]map[string]any)
	if len(nets) != 2 || nets[0]["address"] != l1.Address || nets[1]["address"] != l2.Address {
		t.Fatalf("me.nets = %v", me["nets"])
	}
	// 真实网卡列表里若存在 l2 的地址（本机开着热点），走 API 选择它：应写入配置并提示需重启。
	if lanByAddress(l2.Address) == nil {
		t.Skip("real machine has no 192.168.137.1 adapter to select via settings API")
	}
	srv := httptest.NewServer(app.routes())
	defer srv.Close()
	postLan := func(v string) map[string]any {
		resp, err := http.Post(srv.URL+"/api/settings", "application/json", strings.NewReader(`{"lanAddress":"`+v+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	out := postLan(l2.Address)
	if out["ok"] != true || out["restartNeeded"] != true {
		t.Fatalf("select single hotspot lan: %+v", out)
	}
	st2, _ := out["settings"].(map[string]any)
	if st2["lanPending"] != true {
		t.Errorf("pending should be true right after saving a single-LAN choice: %v", st2["lanPending"])
	}
	if cfg := loadConfig(); cfg.LANAddress != l2.Address {
		t.Errorf("config.LANAddress = %q, want %q", cfg.LANAddress, l2.Address)
	}
	// 已保存「只用 l2」但本次运行还在用两张 → 再提交同一个 l2 仍提示需重启；清空回自动也应提示需重启。
	if out := postLan(l2.Address); out["ok"] != true || out["restartNeeded"] != true {
		t.Fatalf("reselect same lan while pending: %+v", out)
	}
	if out := postLan(""); out["ok"] != true {
		t.Fatalf("reset to auto failed: %+v", out)
	}
	if cfg := loadConfig(); cfg.LANAddress != "" {
		t.Errorf("config.LANAddress should be cleared, got %q", cfg.LANAddress)
	}
}

// 回归：applyState 收到 /api/state 后必须重绘“接收台”面板（之前漏调 renderReceive，
// 导致接收端明明在运行，界面却显示“接收台 关闭 / 未开启”，用户点开关反而把接收端关掉）。
func TestIndexApplyStateRendersReceive(t *testing.T) {
	if !strings.Contains(string(uiIndexHTML), "renderScanChip(); renderReceive(); renderQueue(); updateSendUI()") {
		t.Fatal("applyState in web/index.html must call renderReceive() after syncing state")
	}
}

// 品牌图标：界面左上角 / favicon 走 /assets/icon.png，返回的是内嵌的新图标 PNG。
func TestAppIconEndpoint(t *testing.T) {
	_, srv := newTestUIApp(t)
	resp, err := http.Get(srv.URL + "/assets/icon.png")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("icon status=%d type=%s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	buf := make([]byte, 8)
	_, _ = resp.Body.Read(buf)
	if buf[0] != 0x89 || string(buf[1:4]) != "PNG" {
		t.Fatalf("not a PNG: % x", buf)
	}
	idx, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Body.Close()
	b := make([]byte, 65536)
	n, _ := idx.Body.Read(b)
	s := string(b[:n])
	if !strings.Contains(s, "/assets/icon.png") || !strings.Contains(s, `rel="icon"`) {
		t.Fatal("index should reference /assets/icon.png as brand mark and favicon")
	}
}

func TestDetectLANFromSkipsGhostHotspot(t *testing.T) {
	_, nEth, _ := net.ParseCIDR("192.168.1.0/24")
	_, nHot, _ := net.ParseCIDR("192.168.137.0/24")
	_, nWifi, _ := net.ParseCIDR("192.168.3.0/24")
	eth := &lanInfo{Name: "以太网", Address: "192.168.1.3", Prefix: 24, Network: nEth}
	hot := &lanInfo{Name: "WLAN 4", Address: "192.168.137.1", Prefix: 24, Network: nHot}
	wifi := &lanInfo{Name: "WLAN", Address: "192.168.3.39", Prefix: 24, Network: nWifi}
	// 仅热点残留虚拟网卡 + 默认路由有线：应选默认路由所在的以太网，而不是 192.168.137.1。
	if got := detectLANFrom([]*lanInfo{hot, eth}, net.ParseIP("192.168.1.3")); got != eth {
		t.Fatalf("ghost hotspot + default-route ethernet: got %v, want ethernet", got)
	}
	// 没有默认路由信息时，也不应优先选 192.168.137.* 热点残留地址。
	if got := detectLANFrom([]*lanInfo{hot, eth}, nil); got != eth {
		t.Fatalf("ghost hotspot without outbound ip: got %v, want ethernet", got)
	}
	// 真实 Wi-Fi 在线时保持原有偏好：优先 Wi-Fi（即使默认路由当前走在有线）。
	if got := detectLANFrom([]*lanInfo{hot, eth, wifi}, net.ParseIP("192.168.1.3")); got != wifi {
		t.Fatalf("active wifi + ethernet: got %v, want wifi", got)
	}
	// 机器只剩热点残留网卡时兜底返回它，避免找不到任何网卡。
	if got := detectLANFrom([]*lanInfo{hot}, nil); got != hot {
		t.Fatalf("only hotspot adapter: got %v, want hotspot fallback", got)
	}
	if got := detectLANFrom(nil, nil); got != nil {
		t.Fatalf("empty candidates: got %v, want nil", got)
	}
}

func TestResolveLANsDefaultAllAndSavedSingle(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	all := autoLANs()
	lans, err := (&commonFlags{}).resolveLANs()
	if err != nil {
		t.Fatalf("resolveLANs: %v", err)
	}
	if len(all) > 0 && len(lans) != len(all) {
		t.Fatalf("auto mode should enable every usable LAN: got %d, usable %d", len(lans), len(all))
	}
	// 主网卡应与 detectLANFrom 的选择一致（有 Wi-Fi 且连通时优先是 Wi-Fi，而不是有线）。
	if prim := detectLANFrom(all, outboundIPv4()); prim != nil && len(lans) > 0 && lans[0].Address != prim.Address {
		t.Errorf("primary lan = %s, want detectLAN primary %s", lans[0].Address, prim.Address)
	}
	if out := outboundIPv4(); out != nil {
		hasWLAN := false
		for _, l := range all {
			if isWLANIfaceName(l.Name) {
				hasWLAN = true
			}
		}
		if !hasWLAN && len(lans) > 0 && lans[0].Address != out.String() {
			t.Errorf("no Wi-Fi adapter: primary lan = %s, want default-route egress %s", lans[0].Address, out.String())
		}
	}
	if len(all) < 2 {
		t.Skip("single LAN machine: cannot test saved single-interface mode")
	}
	saved := all[len(all)-1].Address
	cfg := loadConfig()
	cfg.LANAddress = saved
	if err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	one, err := (&commonFlags{}).resolveLANs()
	if err != nil || len(one) != 1 || one[0].Address != saved {
		t.Fatalf("saved single LAN: got %v err=%v, want only %s", one, err, saved)
	}
	cfg.LANAddress = ""
	if err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}
}
