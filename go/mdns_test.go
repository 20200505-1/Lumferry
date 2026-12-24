// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"encoding/base64"
	"encoding/binary"
	"net"
	"strings"
	"testing"
	"time"
)

// ---- 测试用 mDNS 报文构造器 ----

func mdnsAppendName(b []byte, name string) []byte {
	name = strings.TrimSuffix(name, ".")
	if name != "" {
		for _, label := range strings.Split(name, ".") {
			b = append(b, byte(len(label)))
			b = append(b, label...)
		}
	}
	return append(b, 0)
}

// mdnsAppendRR 追加一条资源记录；owner 是已编码好的字节（可以是压缩指针）。
func mdnsAppendRR(b []byte, owner []byte, typ uint16, ttl uint32, rdata []byte) []byte {
	b = append(b, owner...)
	var hdr [10]byte
	binary.BigEndian.PutUint16(hdr[0:2], typ)
	binary.BigEndian.PutUint16(hdr[2:4], 1) // IN
	binary.BigEndian.PutUint32(hdr[4:8], ttl)
	binary.BigEndian.PutUint16(hdr[8:10], uint16(len(rdata)))
	b = append(b, hdr[:]...)
	return append(b, rdata...)
}

func mdnsTXTData(segs ...string) []byte {
	var out []byte
	for _, s := range segs {
		out = append(out, byte(len(s)))
		out = append(out, s...)
	}
	return out
}

// 来自 V2EX 抓包的真实小米 AppData（解码后含 "Matthew Perez的Redmi K50"）
const mdnsSampleAppData = "AkEBPy5Svug7AAIBDwoDAYNPAQEgAhlNYXR0aGV3IFBlcmV655qEUmVkbWkgSzUwIwAjAr+Q"

// buildXiaomiLyraPacket 构造一条典型的小米澎湃互联 mDNS 响应：
// PTR _lyra-mdns._udp.local → 3f2e52be._lyra-mdns._udp.local
// SRV/TXT 该实例 → 3f2e52be.local:5353 / AppData + DebugInfo
// A 3f2e52be.local → 192.168.1.46
func buildXiaomiLyraPacket(t *testing.T, service, key, ip string, withAppData bool) []byte {
	t.Helper()
	inst := key + "." + service
	host := key + ".local"
	b := make([]byte, 12)
	binary.BigEndian.PutUint16(b[4:6], 0)
	binary.BigEndian.PutUint16(b[6:8], 4) // AN=4
	// PTR
	ptrRdata := mdnsAppendName(nil, inst)
	b = mdnsAppendRR(b, mdnsAppendName(nil, service), dnsTypePTR, 120, ptrRdata)
	// SRV
	srv := make([]byte, 6)
	binary.BigEndian.PutUint16(srv[4:6], 5353)
	srv = mdnsAppendName(srv, host)
	b = mdnsAppendRR(b, mdnsAppendName(nil, inst), dnsTypeSRV, 120, srv)
	// TXT
	var txt []byte
	if withAppData {
		txt = mdnsTXTData("AppData="+mdnsSampleAppData, "MediumType=1", "DebugInfo=v4:"+ip+";v6:fe80::1")
	} else {
		txt = mdnsTXTData("MediumType=1", "DebugInfo=v4:"+ip)
	}
	b = mdnsAppendRR(b, mdnsAppendName(nil, inst), dnsTypeTXT, 4500, txt)
	// A
	a := net.ParseIP(ip).To4()
	b = mdnsAppendRR(b, mdnsAppendName(nil, host), dnsTypeA, 120, a)
	return b
}

func TestParseMDNSPacket(t *testing.T) {
	pkt := buildXiaomiLyraPacket(t, "_lyra-mdns._udp.local", "3f2e52be", "192.168.1.46", true)
	rrs, err := parseMDNSMessage(pkt)
	if err != nil {
		t.Fatalf("parseMDNSMessage: %v", err)
	}
	if len(rrs) != 4 {
		t.Fatalf("got %d records, want 4: %+v", len(rrs), rrs)
	}
	if rrs[0].Type != dnsTypePTR || rrs[0].Name != "_lyra-mdns._udp.local" || rrs[0].Target != "3f2e52be._lyra-mdns._udp.local" {
		t.Errorf("PTR 解析错误: %+v", rrs[0])
	}
	if rrs[1].Type != dnsTypeSRV || rrs[1].Port != 5353 || rrs[1].Target != "3f2e52be.local" {
		t.Errorf("SRV 解析错误: %+v", rrs[1])
	}
	if rrs[2].Type != dnsTypeTXT || rrs[2].TXT["appdata"] != mdnsSampleAppData {
		t.Errorf("TXT 解析错误: %+v", rrs[2].TXT)
	}
	if rrs[3].Type != dnsTypeA || rrs[3].IP.String() != "192.168.1.46" {
		t.Errorf("A 解析错误: %+v", rrs[3])
	}
}

// TestParseMDNSCompressed 验证 0xC0 压缩指针：SRV/TXT 的 owner 与 A 的 owner 都用指针指回前面出现过的名字。
func TestParseMDNSCompressed(t *testing.T) {
	b := make([]byte, 12)
	binary.BigEndian.PutUint16(b[6:8], 4)
	// PTR owner 在偏移 12；先写 PTR 头，再记 rdata（实例名）偏移，后面的记录用 0xC0 指针指回来
	ptrOwner := mdnsAppendName(nil, "_lyra-mdns._udp.local")
	inst := "3f2e52be._lyra-mdns._udp.local"
	ptrRdata := mdnsAppendName(nil, inst)
	b = append(b, ptrOwner...)
	b = append(b, 0, byte(dnsTypePTR), 0, 1, 0, 0, 0, 120, 0, byte(len(ptrRdata)))
	instOff := len(b)
	b = append(b, ptrRdata...)
	instPtr := []byte{0xC0 | byte(instOff>>8), byte(instOff & 0xFF)}
	host := "3f2e52be.local"
	srv := make([]byte, 6)
	binary.BigEndian.PutUint16(srv[4:6], 5353)
	srv = mdnsAppendName(srv, host)
	// SRV owner 用指针 → 实例名；host 名字写在 SRV rdata 里（前 6 字节之后），记下它的偏移给 A 记录用
	b = append(b, instPtr...)
	b = append(b, 0, byte(dnsTypeSRV), 0, 1, 0, 0, 0, 120, 0, byte(len(srv)))
	hostOff := len(b) + 6
	b = append(b, srv...)
	hostPtr := []byte{0xC0 | byte(hostOff>>8), byte(hostOff & 0xFF)}
	// TXT owner 用指针 → 实例名
	b = mdnsAppendRR(b, instPtr, dnsTypeTXT, 4500, mdnsTXTData("AppData="+mdnsSampleAppData))
	// A owner 用指针 → SRV rdata 里的 host 名
	b = mdnsAppendRR(b, hostPtr, dnsTypeA, 120, []byte{192, 168, 1, 46})
	rrs, err := parseMDNSMessage(b)
	if err != nil {
		t.Fatalf("parseMDNSMessage: %v", err)
	}
	if len(rrs) != 4 {
		t.Fatalf("got %d records, want 4", len(rrs))
	}
	if rrs[1].Name != inst || rrs[1].Port != 5353 {
		t.Errorf("压缩指针 SRV 解析错误: %+v", rrs[1])
	}
	if rrs[2].Name != inst || rrs[2].TXT["appdata"] == "" {
		t.Errorf("压缩指针 TXT 解析错误: %+v", rrs[2])
	}
	if rrs[3].Name != host || rrs[3].IP.String() != "192.168.1.46" {
		t.Errorf("压缩指针 A 解析错误: %+v", rrs[3])
	}
}

func TestExtractReadable(t *testing.T) {
	raw, err := base64.StdEncoding.DecodeString(mdnsSampleAppData)
	if err != nil {
		t.Fatalf("样例 base64 解码失败: %v", err)
	}
	if got := extractReadable(raw); got != "Matthew Perez的Redmi K50" {
		t.Errorf("extractReadable = %q", got)
	}
	if got := extractReadable([]byte{0x01, 0x02, 0x00, 0xfe, 0x91, 0x92, 0x03}); got != "" {
		t.Errorf("纯二进制不应提取出名字，got %q", got)
	}
	if got := extractReadable([]byte{0x00, 0x0a, 'v', 'i', 'v', 'o', ' ', 'X', '1', '0', '0', 0x00}); got != "vivo X100" {
		t.Errorf("extractReadable = %q, want vivo X100", got)
	}
}

func TestMDNSTXTDevice(t *testing.T) {
	name, ip := mdnsTXTDevice(map[string]string{
		"appdata":   mdnsSampleAppData,
		"debuginfo": "v4:192.168.1.46;v6:fe80::1",
	})
	if name != "Matthew Perez的Redmi K50" || ip != "192.168.1.46" {
		t.Errorf("mdnsTXTDevice = (%q, %q)", name, ip)
	}
	name, ip = mdnsTXTDevice(map[string]string{"debuginfo": "v4:10.0.0.8"})
	if name != "" || ip != "10.0.0.8" {
		t.Errorf("mdnsTXTDevice = (%q, %q)", name, ip)
	}
}

func TestMDNSWatcherXiaomiLyra(t *testing.T) {
	w := newMDNSWatcher(nil)
	pkt := buildXiaomiLyraPacket(t, "_lyra-mdns._udp.local", "3f2e52be", "192.168.1.46", true)
	w.handlePacket(&net.UDPAddr{IP: net.IPv4(192, 168, 1, 46), Port: 5353}, pkt)
	devs := w.snapshot()
	if len(devs) != 1 {
		t.Fatalf("snapshot got %d devices, want 1: %+v", len(devs), devs)
	}
	d := devs[0]
	if d.Name != "Matthew Perez的Redmi K50" {
		t.Errorf("Name = %q", d.Name)
	}
	if d.IP != "192.168.1.46" {
		t.Errorf("IP = %q", d.IP)
	}
	if d.Host != "mdns:3f2e52be" {
		t.Errorf("Host = %q", d.Host)
	}
	if d.Source != "mdns" || d.BrandKey != "xiaomi" || d.BrandName != "小米" || d.Kind != "phone" {
		t.Errorf("设备字段错误: %+v", d)
	}
	if !strings.Contains(d.Protocol, "Lyra") || strings.Contains(d.Protocol, "Mi Connect") {
		t.Errorf("Protocol = %q", d.Protocol)
	}
	if d.LastSeen == 0 {
		t.Errorf("LastSeen 不应为 0")
	}
}

func TestMDNSWatcherMiConnectDedupeByIP(t *testing.T) {
	w := newMDNSWatcher(nil)
	// 同一台手机：Lyra 服务（带真实设备名） + Mi Connect 服务（另一个实例 key、没有 AppData）
	w.handlePacket(nil, buildXiaomiLyraPacket(t, "_lyra-mdns._udp.local", "3f2e52be", "192.168.1.46", true))
	w.handlePacket(nil, buildXiaomiLyraPacket(t, "_mi-connect._udp.local", "ab12cd34", "192.168.1.46", false))
	devs := w.snapshot()
	if len(devs) != 1 {
		t.Fatalf("同一 IP 的两条服务应合并为 1 台设备，got %d: %+v", len(devs), devs)
	}
	d := devs[0]
	if d.Name != "Matthew Perez的Redmi K50" {
		t.Errorf("合并后应保留真实设备名，got %q", d.Name)
	}
	if !strings.Contains(d.Protocol, "Lyra") {
		t.Errorf("合并后应优先 Lyra 协议，got %q", d.Protocol)
	}
}

func TestMDNSWatcherFallbackIPFromSrc(t *testing.T) {
	// 报文里只有 SRV/TXT，没有 A 记录：IP 应该取报文来源地址
	w := newMDNSWatcher(nil)
	inst := "9a8b7c6d._mi-connect._udp.local"
	host := "9a8b7c6d.local"
	b := make([]byte, 12)
	binary.BigEndian.PutUint16(b[6:8], 2)
	srv := make([]byte, 6)
	binary.BigEndian.PutUint16(srv[4:6], 5353)
	srv = mdnsAppendName(srv, host)
	b = mdnsAppendRR(b, mdnsAppendName(nil, inst), dnsTypeSRV, 120, srv)
	b = mdnsAppendRR(b, mdnsAppendName(nil, inst), dnsTypeTXT, 120, mdnsTXTData("DebugInfo=v4:10.20.30.77"))
	w.handlePacket(&net.UDPAddr{IP: net.IPv4(192, 168, 3, 77), Port: 5353}, b)
	devs := w.snapshot()
	if len(devs) != 1 {
		t.Fatalf("got %d devices, want 1", len(devs))
	}
	if devs[0].IP != "10.20.30.77" || devs[0].BrandName != "小米" {
		t.Errorf("设备 = %+v", devs[0])
	}
	if devs[0].Name != "小米 设备 7C6D" {
		t.Errorf("没有 AppData 时应生成占位名，got %q", devs[0].Name)
	}
	if !strings.Contains(devs[0].Protocol, "Mi Connect") {
		t.Errorf("Protocol = %q", devs[0].Protocol)
	}
}

func TestMDNSWatcherIgnoresUnrelatedServices(t *testing.T) {
	w := newMDNSWatcher(nil)
	b := make([]byte, 12)
	binary.BigEndian.PutUint16(b[6:8], 1)
	b = mdnsAppendRR(b, mdnsAppendName(nil, "_http._tcp.local"), dnsTypePTR, 120, mdnsAppendName(nil, "printer._http._tcp.local"))
	w.handlePacket(nil, b)
	if devs := w.snapshot(); len(devs) != 0 {
		t.Fatalf("普通 _http 服务不应上雷达，got %+v", devs)
	}
	// 垃圾报文不应 panic
	w.handlePacket(nil, []byte{1, 2, 3})
	w.handlePacket(nil, nil)
}

func TestMDNSWatcherExpire(t *testing.T) {
	w := newMDNSWatcher(nil)
	w.handlePacket(nil, buildXiaomiLyraPacket(t, "_lyra-mdns._udp.local", "3f2e52be", "192.168.1.46", true))
	if len(w.snapshot()) != 1 {
		t.Fatalf("应发现 1 台设备")
	}
	w.mu.Lock()
	for _, d := range w.devs {
		d.LastSeen = time.Now().Add(-mdnsTTL - time.Second)
	}
	w.mu.Unlock()
	w.expire()
	if devs := w.snapshot(); len(devs) != 0 {
		t.Fatalf("过期设备应被移除，got %+v", devs)
	}
	w.mu.Lock()
	n := len(w.devs)
	w.mu.Unlock()
	if n != 0 {
		t.Errorf("过期后 devs 表应清空，len=%d", n)
	}
}

func TestMDNSGenericVendorService(t *testing.T) {
	vs, ok := mdnsMatchVendor("_oppo-share._tcp.local")
	if !ok || vs.BrandKey != "oppo" || vs.Brand != "OPPO" {
		t.Fatalf("mdnsMatchVendor(_oppo-share._tcp.local) = %+v, %v", vs, ok)
	}
	w := newMDNSWatcher(nil)
	b := make([]byte, 12)
	binary.BigEndian.PutUint16(b[6:8], 2)
	b = mdnsAppendRR(b, mdnsAppendName(nil, "_oppo-share._tcp.local"), dnsTypePTR, 120, mdnsAppendName(nil, "dev1._oppo-share._tcp.local"))
	b = mdnsAppendRR(b, mdnsAppendName(nil, "dev1._oppo-share._tcp.local"), dnsTypeTXT, 120, mdnsTXTData("name=OPPO Reno 12"))
	w.handlePacket(&net.UDPAddr{IP: net.IPv4(192, 168, 1, 90), Port: 5353}, b)
	devs := w.snapshot()
	if len(devs) != 1 {
		t.Fatalf("got %d devices, want 1", len(devs))
	}
	if devs[0].BrandKey != "oppo" || devs[0].Name != "OPPO Reno 12" || devs[0].IP != "192.168.1.90" {
		t.Errorf("设备 = %+v", devs[0])
	}
}

func TestSnapshotDevicesIncludesBrandAndMDNS(t *testing.T) {
	app, _ := newTestUIApp(t)
	app.mergePeers([]*peer{{Host: "10.20.30.60", Port: 40003, Name: "HONOR Magic6", Brand: "Huawei", Mode: 10}})
	app.mdns.handlePacket(nil, buildXiaomiLyraPacket(t, "_lyra-mdns._udp.local", "3f2e52be", "10.20.30.88", true))
	devs := app.snapshotDevices()
	byHost := map[string]uiDevice{}
	for _, d := range devs {
		byHost[d.Host] = d
	}
	if d := byHost["10.20.30.60"]; d.BrandKey != "honor" || d.BrandName != "荣耀" {
		t.Errorf("华为分享 peer 品牌识别错误: %+v", d)
	}
	md, ok := byHost["mdns:3f2e52be"]
	if !ok {
		t.Fatalf("mDNS 设备未进入 snapshotDevices: %+v", devs)
	}
	if md.BrandKey != "xiaomi" || md.BrandName != "小米" || md.IP != "10.20.30.88" || md.Source != "mdns" || md.Name != "Matthew Perez的Redmi K50" {
		t.Errorf("mdns 设备字段错误: %+v", md)
	}
	// 同一 IP 已有华为分享设备时，mDNS 副本应被去重
	app.mergePeers([]*peer{{Host: "10.20.30.88", Port: 40004, Name: "Xiaomi 14", Mode: 10}})
	n := 0
	for _, d := range app.snapshotDevices() {
		if d.Source == "mdns" {
			n++
		}
	}
	if n != 0 {
		t.Errorf("同 IP 已有直连设备时不应重复出现 mDNS 设备，got %d", n)
	}
	// 扫描关闭时隐藏 mDNS 设备
	app.mergePeers([]*peer{{Host: "10.20.30.60", Port: 40003, Name: "HONOR Magic6", Brand: "Huawei", Mode: 10}})
	app.mu.Lock()
	app.scanOff = true
	app.mu.Unlock()
	for _, d := range app.snapshotDevices() {
		if d.Source == "mdns" {
			t.Errorf("扫描关闭时不应出现 mDNS 设备: %+v", d)
		}
	}
	app.mu.Lock()
	app.scanOff = false
	app.mu.Unlock()
}

func TestBuildMDNSPTRQuery(t *testing.T) {
	q := buildMDNSPTRQuery("_lyra-mdns._udp.local")
	if len(q) < 12 {
		t.Fatalf("查询报文过短")
	}
	if binary.BigEndian.Uint16(q[4:6]) != 1 || binary.BigEndian.Uint16(q[6:8]) != 0 {
		t.Errorf("QD/AN 计数错误: % x", q[:12])
	}
	tail := q[len(q)-5:]
	if tail[0] != 0 {
		t.Errorf("名字应以 0 结尾: % x", tail)
	}
	if binary.BigEndian.Uint16(tail[1:3]) != dnsTypePTR || binary.BigEndian.Uint16(tail[3:5]) != 1 {
		t.Errorf("QTYPE/QCLASS 错误: % x", tail[1:])
	}
	// 自身解析不报错（无记录）
	if _, err := parseMDNSMessage(q); err != nil {
		t.Errorf("parseMDNSMessage(query): %v", err)
	}
}
