// SPDX-License-Identifier: GPL-3.0-only
//
// nearby_test.go: 附近匿名身份、匿名广播解析、Wi-Fi+蓝牙合并逻辑单元测试。
package main

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNearbyDiscoveryRepliesAnonymously(t *testing.T) {
	dir := t.TempDir()
	oldOverride := nearbyIdentityPathOverride
	nearbyIdentityPathOverride = filepath.Join(dir, "nearby", "identity.json")
	nearbyIdentityResetCacheForTest()
	defer func() {
		nearbyIdentityPathOverride = oldOverride
		nearbyIdentityResetCacheForTest()
	}()

	as := &appCollabServer{
		port:     54321,
		stop:     make(chan struct{}),
		nearby:   map[string]*appNearbyDevice{},
		blePeers: map[string]*appBlePeer{},
		closed:   false,
	}
	srv, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("监听测试 UDP 失败：%v", err)
	}
	defer srv.Close()
	defer close(as.stop)
	go as.serveDiscovery(srv)
	// 主动搜索循环与发现回复共用同一个 UDP socket，会留下已过期的写超时；回复必须仍能成功。
	_ = srv.SetWriteDeadline(time.Now().Add(-time.Second))

	cli, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("创建测试客户端失败：%v", err)
	}
	defer cli.Close()
	probe := fmt.Sprintf(`%s:{"v":1,"t":"phone","tag":"aabbccddeeff0011","e":%d,"proto":3}`, nearbyBeaconMsg, nearbyTagEpoch())
	if _, err := cli.WriteToUDP([]byte(probe), srv.LocalAddr().(*net.UDPAddr)); err != nil {
		t.Fatalf("发送匿名探测失败：%v", err)
	}
	_ = cli.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 2048)
	n, _, err := cli.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("未收到电脑端匿名握手回复：%v", err)
	}
	var reply map[string]any
	if err := json.Unmarshal(buf[:n], &reply); err != nil {
		t.Fatalf("回复不是合法 JSON：%v / %s", err, buf[:n])
	}
	if reply["t"] != "lumferry-pc" || reply["tag"] != nearbyTagHex() || reply["nearby"] != true || reply["e2ee"] != true {
		t.Fatalf("匿名握手回复字段不对：%v", reply)
	}
	for _, forbidden := range []string{"name", "model", "platform", "caps"} {
		if _, ok := reply[forbidden]; ok {
			t.Fatalf("匿名握手回复不应包含字段 %q：%v", forbidden, reply)
		}
	}
	rawReply, _ := json.Marshal(reply)
	if strings.Contains(string(rawReply), "DESKTOP") || strings.Contains(string(rawReply), "windows") {
		t.Fatalf("匿名握手回复泄露了电脑名或平台：%s", rawReply)
	}
}

func TestNearbyIdentityLocalOnlyAndRandom(t *testing.T) {
	dir := t.TempDir()
	oldOverride := nearbyIdentityPathOverride
	nearbyIdentityPathOverride = filepath.Join(dir, "nearby", "identity.json")
	nearbyIdentityResetCacheForTest()
	defer func() {
		nearbyIdentityPathOverride = oldOverride
		nearbyIdentityResetCacheForTest()
	}()

	ident, err := nearbyIdentityLoad()
	if err != nil {
		t.Fatalf("生成附近身份失败：%v", err)
	}
	if !nearbyValidHex(ident.ID, 16) || !nearbyValidHex(ident.Secret, 32) {
		t.Fatalf("身份长度不对：id=%q secret=%q", ident.ID, ident.Secret)
	}
	if len(nearbyShortID()) != 12 || !strings.HasPrefix(nearbyShortID(), "LF-") {
		t.Fatalf("短 ID 格式不对：%q", nearbyShortID())
	}
	// 重新加载应得到同一个 ID（持久化在本机目录）。
	nearbyIdentityResetCacheForTest()
	again, err := nearbyIdentityLoad()
	if err != nil || again.ID != ident.ID || again.Secret != ident.Secret {
		t.Fatalf("重新加载应与首次生成一致：err=%v", err)
	}
	// 再生成一个全新身份，不能与现有 ID 重复（随机性冒烟检查）。
	other, err := nearbyNewIdentity()
	if err != nil || other.ID == ident.ID || other.Secret == ident.Secret {
		t.Fatalf("两次生成的身份不应相同")
	}
	// 持久化文件只包含 id/secret/version/createdAt，不含设备名、型号等字段。
	raw, _ := os.ReadFile(filepath.Join(dir, "nearby", "identity.json"))
	for _, forbidden := range []string{"name", "model", "hostname", "mac", "serial"} {
		if strings.Contains(strings.ToLower(string(raw)), `"`+forbidden+`"`) {
			t.Fatalf("身份文件不应包含字段 %q：%s", forbidden, raw)
		}
	}
}

func TestNearbyTagRotation(t *testing.T) {
	ident := &nearbyIdentity{ID: "00112233445566778899aabbccddeeff", Secret: strings.Repeat("00", 32)}
	base := time.Unix(600*100, 0)
	tag1 := nearbyTagFor(ident, base)
	tag1b := nearbyTagFor(ident, base.Add(599*time.Second))
	tag2 := nearbyTagFor(ident, base.Add(600*time.Second))
	if !nearbyValidHex(tag1, 8) {
		t.Fatalf("标签应为 8 字节十六进制：%q", tag1)
	}
	if tag1 != tag1b {
		t.Fatalf("同一时间片内标签应保持一致")
	}
	// 固定测试向量：Android NearbyIdentity 必须生成同一个值，保证两端蓝牙/Wi-Fi 标签能对上。
	if tag1 != "c794affdc7fc20e1" {
		t.Fatalf("轮换标签算法与约定测试向量不一致：%q", tag1)
	}
	if tag1 == tag2 {
		t.Fatalf("跨时间片标签必须轮换")
	}
	other := &nearbyIdentity{Secret: strings.Repeat("01", 32)}
	if nearbyTagFor(other, base) == tag1 {
		t.Fatalf("不同密钥不能产生相同标签")
	}
}

func TestParseNearbyHelloAnonymous(t *testing.T) {
	tag := "0123456789abcdef"
	msg := nearbyBeaconMsg + `:{"v":1,"t":"phone","tag":"` + tag + `","e":123,"name":"不应该出现","model":"secret"}`
	h := parseNearbyHello(msg)
	if !h.Near || h.Tag != tag || h.T != "phone" {
		t.Fatalf("匿名信标解析结果不对：%+v", h)
	}
	if h.Name != "" || h.Model != "" || h.Platform != "" {
		t.Fatalf("匿名协议必须忽略名称/型号/平台：%+v", h)
	}
	if bad := parseNearbyHello(nearbyBeaconMsg + `:{"tag":"xyz"}`); bad.Tag != "" {
		t.Fatalf("非法标签应被拒绝：%+v", bad)
	}
	legacy := parseNearbyHello(appCollabDiscoveryMsg + `:{"t":"lumferry-phone","name":"旧手机","model":"OLD","platform":"android"}`)
	if legacy.Name != "旧手机" || legacy.Model != "OLD" || legacy.Near {
		t.Fatalf("旧版兼容解析异常：%+v", legacy)
	}
}

func TestNoteNearbyAnonymousAndBleMerge(t *testing.T) {
	as := &appCollabServer{nearby: map[string]*appNearbyDevice{}, blePeers: map[string]*appBlePeer{}}
	tag := "0123456789abcdef"
	if !as.noteNearby("192.168.3.12", parseNearbyHello(nearbyBeaconMsg+`:{ "t":"phone","tag":"`+tag+`" }`)) {
		t.Fatalf("首次匿名记录应触发刷新")
	}
	list := as.nearbyList()
	if len(list) != 1 || list[0].Model != "" || list[0].Platform != "android" || list[0].Via != "wifi" || !strings.Contains(list[0].Name, "0123") {
		t.Fatalf("匿名 nearby 不应带型号，名称只含标签指纹：%+v", list)
	}
	// 蓝牙先听到同标签：应合并为 wifi+ble，并带上 RSSI。
	as.noteBlePeer(tag, -55)
	list = as.nearbyList()
	if len(list) != 1 || list[0].Via != "wifi+ble" || list[0].BLERssi != -55 {
		t.Fatalf("蓝牙与 Wi-Fi 应按轮换标签合并：%+v", list)
	}
	// 再收到同一个标签的更新：仍保持 wifi+ble，不改成只有 wifi。
	as.noteNearby("192.168.3.12", parseNearbyHello(nearbyBeaconMsg+`:{ "t":"phone","tag":"`+tag+`" }`))
	list = as.nearbyList()
	if len(list) != 1 || list[0].Via != "wifi+ble" {
		t.Fatalf("轮询更新不应丢掉蓝牙合并状态：%+v", list)
	}
	// 蓝牙听到未走 Wi-Fi 的陌生匿名标签：只进 blePeers，不伪造可连接设备。
	as.noteBlePeer("fedcba9876543210", -70)
	as.mu.Lock()
	peers := as.blePeersListLocked(time.Now())
	as.mu.Unlock()
	if len(peers) != 2 {
		t.Fatalf("应记录 2 个蓝牙匿名标签：%+v", peers)
	}
	for _, p := range peers {
		if strings.Contains(p.Tag, "192.168") || p.Short == "" {
			t.Fatalf("蓝牙 peer 结构异常：%+v", p)
		}
	}
}

func TestParseLumferryBeaconMfg(t *testing.T) {
	cases := []struct {
		in   string
		tag  string
		want bool
	}{
		{"ffff:4c46010123456789abcdef", "0123456789abcdef", true},
		{"004c:1005,ffff:4c4601fedcba9876543210", "fedcba9876543210", true},
		{"ffff:4c4601", "", false},
		{"0006:4c46010123456789abcdef", "", false},
		{"ffff:4d46010123456789abcdef", "", false},
	}
	for _, c := range cases {
		got, ok := parseLumferryBeaconMfg(c.in)
		if ok != c.want || got != c.tag {
			t.Fatalf("parseLumferryBeaconMfg(%q)=%q,%v，期望 %q,%v", c.in, got, ok, c.tag, c.want)
		}
	}
	list := []bleDevice{
		{MfgHex: "ffff:4c4601aaaaaaaaaaaaaaaa", RSSI: -80},
		{MfgHex: "ffff:4c4601aaaaaaaaaaaaaaaa", RSSI: -50},
		{MfgHex: "004c:1234", RSSI: -30},
	}
	tags := bleLumferryTags(list)
	if len(tags) != 1 || tags["aaaaaaaaaaaaaaaa"] != -50 {
		t.Fatalf("bleLumferryTags 应只保留光埠标签的最强 RSSI：%+v", tags)
	}
}

func TestNearbyTabletKindAndBleOnlyFallback(t *testing.T) {
	tag := "0123456789abcdef"
	h := parseNearbyHello(nearbyBeaconMsg + `:{"t":"tablet","tag":"` + tag + `","name":"不该出现"} `)
	if !h.Near || h.Kind != "tablet" || h.Name != "" {
		t.Fatalf("平板匿名 hello 应保留 tablet 形态并丢弃名称：%+v", h)
	}
	as := &appCollabServer{nearby: map[string]*appNearbyDevice{}, blePeers: map[string]*appBlePeer{}}
	if !as.noteNearby("192.168.3.20", h) {
		t.Fatalf("平板首次匿名记录应触发刷新")
	}
	list := as.nearbyList()
	if len(list) != 1 || list[0].Kind != "tablet" || !strings.Contains(list[0].Name, "平板") || strings.Contains(list[0].Name, "手机") {
		t.Fatalf("平板应显示为光埠快传平板，不能识别成手机：%+v", list)
	}
	// 只能通过蓝牙听到的平板（Wi-Fi 广播未到达）：也应进入附近列表，但没有 IP、不可直接配对。
	as2 := &appCollabServer{nearby: map[string]*appNearbyDevice{}, blePeers: map[string]*appBlePeer{}}
	as2.noteBlePeerKind("fedcba9876543210", -62, "tablet")
	list2 := as2.nearbyList()
	if len(list2) != 1 || list2[0].Via != "ble" || list2[0].Host != "" || list2[0].Kind != "tablet" || !strings.Contains(list2[0].Name, "平板") {
		t.Fatalf("仅蓝牙发现的平板应标记为 ble 且无 IP：%+v", list2)
	}
	// BLE 厂商数据带设备形态字节：解析出 tablet；旧格式仍按未知设备处理。
	if tg, kind, ok := parseLumferryBeaconMfgInfo("ffff:4c46010123456789abcdef02"); !ok || tg != tag || kind != "tablet" {
		t.Fatalf("带形态的 BLE 信标解析异常：%q %q %v", tg, kind, ok)
	}
	if tg, kind, ok := parseLumferryBeaconMfgInfo("ffff:4c4601fedcba9876543210"); !ok || tg != "fedcba9876543210" || kind != "" {
		t.Fatalf("旧格式 BLE 信标应保持兼容且形态为空：%q %q %v", tg, kind, ok)
	}
	kinds := bleLumferryKinds([]bleDevice{
		{MfgHex: "ffff:4c46010123456789abcdef"},
		{MfgHex: "ffff:4c46010123456789abcdef02", RSSI: -60},
	})
	if kinds[tag] != "tablet" {
		t.Fatalf("同标签新旧广播应优先保留带形态的一条：%+v", kinds)
	}
}

func TestNearbyKindEvidenceOverridesDefaultPhone(t *testing.T) {
	cases := []struct {
		kind, name, model, want string
	}{
		// 华为 / 荣耀平板（W09 系列）
		{"phone", "HUAWEI GOT-W09", "GOT-W09", "tablet"}, // 手机端默认上报 phone 的 MatePad Pro 11
		{"phone", "HUAWEI MatePad Pro 11", "GOT-W09", "tablet"},
		{"phone", "HONOR MagicPad 13", "GDI-W09", "tablet"},
		{"phone", "HONOR Pad 8", "HEY2-W09", "tablet"},
		{"phone", "HUAWEI VOG-AL10", "VOG-AL10", "phone"},
		{"phone", "HONOR Magic5 Pro", "PGT-AN10", "phone"},
		{"phone", "HONOR Magic V2", "VER-AN10", "phone"},
		// 小米 / Redmi 平板
		{"phone", "23043RP34C", "23043RP34C", "tablet"}, // Xiaomi Pad 6
		{"phone", "23073RPBFC", "23073RPBFC", "tablet"}, // Redmi Pad SE
		{"phone", "Redmi Pad Pro", "2405CRPFDC", "tablet"},
		{"phone", "Xiaomi Pad 5", "21051191C", "tablet"},
		{"phone", "Redmi Pad", "22081283G", "tablet"},
		{"phone", "Xiaomi 14 Ultra", "2405CPX3DC", "phone"},
		// OPPO / 一加平板
		{"phone", "OPPO Pad 2", "OPD2201", "tablet"},
		{"phone", "OPD2409", "OPD2409", "tablet"}, // OPPO Pad 4 Pro
		{"phone", "OnePlus Pad", "OPD2203", "tablet"},
		{"phone", "OPPO Find X7 Ultra", "PHY110", "phone"},
		{"phone", "OnePlus 12", "PJD110", "phone"},
		// vivo / iQOO 平板
		{"phone", "vivo Pad", "PA2170", "tablet"},
		{"phone", "vivo Pad 2", "PA2373", "tablet"},
		{"phone", "iQOO Pad", "iPA2375", "tablet"},
		{"phone", "iQOO Pad Air", "iPA2451", "tablet"},
		{"phone", "vivo X100 Pro", "V2324A", "phone"},
		// realme 平板
		{"phone", "realme Pad X", "RMP2107", "tablet"},
		{"phone", "realme Pad 2", "RMP2204RU", "tablet"},
		{"phone", "realme GT5", "RMX3820", "phone"},
		// 三星 Galaxy Tab 与三星手机
		{"phone", "Galaxy Tab S9", "SM-X710", "tablet"},
		{"phone", "SM-T870", "SM-T870", "tablet"}, // Galaxy Tab S7
		{"phone", "Galaxy Tab A9+", "SM-X210", "tablet"},
		{"phone", "Galaxy Tab S6 Lite", "SM-P613", "tablet"},
		{"phone", "Galaxy S23 Ultra", "SM-S918B", "phone"},
		{"phone", "Galaxy A54", "SM-A5460", "phone"},
		{"phone", "Galaxy Z Fold5", "SM-F9460", "phone"},
		// 联想小新 / YOGA / 拯救者平板与联想手机
		{"phone", "Lenovo Tab P11", "TB-J606F", "tablet"},
		{"phone", "小新Pad 2024", "TB331FC", "tablet"},
		{"phone", "拯救者 Y700", "TB320FC", "tablet"},
		{"phone", "Lenovo YOGA Pad Pro", "YT-K606F", "tablet"},
		{"phone", "拯救者电竞手机 2 Pro", "L70081", "phone"},
		// 亚马逊 Fire 平板与 iPad
		{"phone", "Fire HD 10", "KFTRWI", "tablet"},
		{"phone", "Kindle Fire HDX", "", "tablet"},
		{"phone", "iPad Pro 12.9", "iPad16,3", "tablet"},
		// 电脑：必须压过 ThinkPad 中的 pad 子串
		{"", "RedmiBook Pro 16", "", "computer"},
		{"phone", "ThinkPad X1 Carbon", "21HM", "computer"},
		{"phone", "HUAWEI MateBook 14s", "", "computer"},
		{"phone", "HONOR MagicBook 14", "", "computer"},
		{"phone", "Samsung Galaxy Book4 Pro", "NT960XGK", "computer"},
		{"phone", "Surface Pro 11", "", "computer"},
		{"phone", "Surface Go 4", "", "computer"},
		{"phone", "MacBook Pro 14", "Mac14,9", "computer"},
		{"phone", "iMac 24", "", "computer"},
		{"phone", "Google Pixelbook Go", "", "computer"},
		{"", "Xiaomi 15", "", "phone"},
		{"phone", "iPhone 15 Pro", "iPhone16,1", "phone"},
		// 电视
		{"", "Redmi MAX 86", "", "tv"},
		{"phone", "Xiaomi TV A 65", "", "tv"},
		{"phone", "Apple TV 4K", "", "tv"},
		{"tablet", "Xiaomi 15", "", "tablet"}, // 明确上报的形态优先
		{"", "客厅设备", "", "phone"},             // 无证据时保持旧客户端默认手机
	}
	for _, c := range cases {
		if got := nearbyKindFromIdentity(c.kind, c.name, c.model); got != c.want {
			t.Errorf("nearbyKindFromIdentity(%q,%q,%q)=%q want %q", c.kind, c.name, c.model, got, c.want)
		}
	}
	ps := &appPairStore{devices: []appPairDevice{
		{ID: "pad1", Name: "HUAWEI GOT-W09", Model: "GOT-W09", Kind: "phone"},
		{ID: "pad2", Name: "Galaxy Tab S9", Model: "SM-X710", Kind: "phone"},
		{ID: "pad3", Name: "23043RP34C", Model: "23043RP34C", Kind: "phone"},
		{ID: "phone1", Name: "HUAWEI VOG-AL10", Model: "VOG-AL10", Kind: "phone"},
	}}
	list := ps.listDevices()
	for _, d := range list {
		want := "tablet"
		if d.ID == "phone1" {
			want = "phone"
		}
		if d.Kind != want {
			t.Fatalf("旧配对记录 %s 应在下发时校正为 %s，实际 %+v", d.ID, want, d)
		}
	}
	if got := lsKind("mobile", "GOT-W09 HUAWEI GOT-W09"); got != "tablet" {
		t.Fatalf("LocalSend 的华为平板型号应识别为 tablet：%q", got)
	}
	if got := lsKind("mobile", "OPD2203 OnePlus Pad"); got != "tablet" {
		t.Fatalf("LocalSend 的一加平板型号应识别为 tablet：%q", got)
	}
	if got := lsKind("mobile", "SM-S918B Galaxy S23 Ultra"); got != "phone" {
		t.Fatalf("LocalSend 的三星手机不应被误判为平板：%q", got)
	}
}
