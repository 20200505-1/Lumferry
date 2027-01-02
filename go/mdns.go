// SPDX-License-Identifier: GPL-3.0-only
//
// mdns.go: 局域网 mDNS 被动嗅探（UDP 224.0.0.251:5353）。
//
// 为什么做这个：vivo / OPPO / 荣耀 / 小米 的「互传」走的是厂商私有协议
// （互传联盟：BLE 广播发现 + Wi-Fi Direct 传输；小米澎湃互联：mDNS/Lyra +
// 小米账号证书），电脑端无法直接加入。但小米（澎湃互联 / 小米互联）会在
// 同一局域网里发布 mDNS 服务：
//
//	_lyra-mdns._udp.local / _mi-connect._udp.local
//
// SRV 给出主机名、A 记录给出 IP、TXT AppData（base64）里带可读的设备名
// （例如 "...Redmi K50"）。本文件只做“听”和解析：识别出附近的小米设备、
// 把品牌和设备名送上雷达，再由界面提供软件内可用的替代互传入口
// （网页互传 / 闪传联盟 LocalSend / 复制 IP）。不伪造、不逆向任何私有协议。
package main

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	mdnsGroupAddr = "224.0.0.251"
	mdnsGroupPort = 5353
	// mdnsTTL：多久没再听到这台设备的广播就把它从雷达移除（小米大约每 1-2 分钟重播一次，
	// 我们每 15 秒也会主动发一次 PTR 查询，所以 70 秒足够宽裕）。
	mdnsTTL = 70 * time.Second
	// mdnsRefresh：主动发 PTR 查询的间隔。
	mdnsRefresh = 15 * time.Second
)

// mdnsVendorService 把 mDNS 服务类型映射为品牌与协议说明（本地化文案）。
type mdnsVendorService struct {
	Suffix   string // 不带末尾点、小写，例如 _lyra-mdns._udp.local
	BrandKey string
	Brand    string
	Proto    string
	Rank     int // 同一台设备同时广播多个服务时，数字小的优先（Lyra 优先）
}

var mdnsVendorServices = []mdnsVendorService{
	{"_lyra-mdns._udp.local", "xiaomi", "小米", "小米澎湃互联 · Lyra mDNS", 1},
	{"_mi-connect._udp.local", "xiaomi", "小米", "小米互联 · Mi Connect", 2},
}

// Android 11+「无线调试」通过 mDNS 广播配对/连接端口（与 ZenLink / adb 官方工具同一机制）。
// 这两个服务不是厂商互传，而是调试投屏的入口：连接服务可直接 adb connect，配对服务配合 6 位码 adb pair。
const (
	adbMDNSServiceConnect = "_adb-tls-connect._tcp.local"
	adbMDNSServicePairing = "_adb-tls-pairing._tcp.local"
)

type adbMDNSDevice struct {
	Key      string // 完整实例名
	Name     string // 实例第一段（通常形如 adb-R5CT...-xxxx）
	Kind     string // connect / pairing
	Host     string
	IP       string
	Port     int
	LastSeen time.Time
}

// adbMDNSEndpoint 是给前端/接口用的无线调试发现快照（只含地址信息，不含内部时间）。
type adbMDNSEndpoint struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"` // connect / pairing
	IP      string `json:"ip"`
	Port    int    `json:"port"`
	Addr    string `json:"addr"`
	Service string `json:"service"`
}

func adbMDNSServiceKind(name string) string {
	s := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
	switch {
	case strings.HasSuffix(s, adbMDNSServiceConnect) || strings.HasSuffix(s, strings.TrimSuffix(adbMDNSServiceConnect, ".local")):
		return "connect"
	case strings.HasSuffix(s, adbMDNSServicePairing) || strings.HasSuffix(s, strings.TrimSuffix(adbMDNSServicePairing, ".local")):
		return "pairing"
	}
	return ""
}

// mdnGenericVendors 是兜底：某些厂商固件会把自家名字写进服务类型
// （如 _oppo-xxx._tcp.local），这里按标签里出现的品牌词识别。
var mdnsGenericVendors = []struct {
	Word     string
	BrandKey string
	Brand    string
}{
	{"xiaomi", "xiaomi", "小米"},
	{"redmi", "xiaomi", "小米"},
	{"mi-connect", "xiaomi", "小米"},
	{"oppo", "oppo", "OPPO"},
	{"oplus", "oneplus", "一加"},
	{"oneplus", "oneplus", "一加"},
	{"realme", "realme", "realme"},
	{"vivo", "vivo", "vivo"},
	{"iqoo", "vivo", "vivo"},
	{"honor", "honor", "荣耀"},
	{"huawei", "huawei", "华为"},
}

func mdnsMatchVendor(service string) (mdnsVendorService, bool) {
	s := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(service)), ".")
	for _, v := range mdnsVendorServices {
		if s == v.Suffix || strings.HasSuffix(s, "."+v.Suffix) {
			return v, true
		}
	}
	// 兜底：服务类型里带厂商词（至少像 _xxx._tcp.local 这样有下划线标签）
	if strings.HasPrefix(s, "_") && strings.Contains(s, "._") {
		first := s[1:]
		if i := strings.Index(first, "._"); i > 0 {
			first = first[:i]
		}
		for _, g := range mdnsGenericVendors {
			if first == g.Word || strings.HasPrefix(first, g.Word+"-") {
				return mdnsVendorService{Suffix: s, BrandKey: g.BrandKey, Brand: g.Brand, Proto: g.Brand + " 设备 · mDNS", Rank: 3}, true
			}
		}
	}
	return mdnsVendorService{}, false
}

// mdnsMatchInstance 判断一个实例名（如 3f2e52be._lyra-mdns._udp.local）属于哪个厂商服务，
// 并返回设备 key（第一段标签）。
func mdnsMatchInstance(name string) (vs mdnsVendorService, key string, ok bool) {
	s := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
	for _, v := range mdnsVendorServices {
		if strings.HasSuffix(s, "."+v.Suffix) {
			k := strings.TrimSuffix(s, "."+v.Suffix)
			if k == "" {
				return vs, "", false
			}
			// 只取最后一段 key（支持更长的实例名）
			if i := strings.LastIndex(k, "."); i >= 0 {
				k = k[i+1:]
			}
			return v, k, true
		}
	}
	return mdnsVendorService{}, "", false
}

// ---- DNS 报文解析 ----

type mdnsRR struct {
	Name   string // 所有者名字，小写、无末尾点
	Type   uint16
	TTL    uint32
	Target string // PTR / SRV 的目标名
	Port   uint16 // SRV 端口
	TXT    map[string]string
	IP     net.IP
}

const (
	dnsTypeA    = 1
	dnsTypePTR  = 12
	dnsTypeTXT  = 16
	dnsTypeSRV  = 33
	dnsTypeAAAA = 28
)

// readDNSName 解码 DNS 名字（支持 0xC0 压缩指针），返回小写无末尾点的名字，
// 以及名字在原报文里结束后的下一个字节偏移。
func readDNSName(msg []byte, off int) (string, int, error) {
	var labels []string
	next := off
	jumped := false
	if off < 0 || off >= len(msg) {
		return "", next, io.ErrUnexpectedEOF
	}
	for hops := 0; hops < 64; hops++ {
		if off >= len(msg) {
			return "", next, io.ErrUnexpectedEOF
		}
		l := int(msg[off])
		if l == 0 {
			if !jumped {
				next = off + 1
			}
			return strings.ToLower(strings.Join(labels, ".")), next, nil
		}
		if l&0xC0 == 0xC0 {
			if off+1 >= len(msg) {
				return "", next, io.ErrUnexpectedEOF
			}
			ptr := int(binary.BigEndian.Uint16(msg[off:off+2]) & 0x3FFF)
			if ptr >= len(msg) {
				return "", next, io.ErrUnexpectedEOF
			}
			if !jumped {
				next = off + 2
				jumped = true
			}
			off = ptr
			continue
		}
		if l > 63 || off+1+l > len(msg) {
			return "", next, io.ErrUnexpectedEOF
		}
		labels = append(labels, string(msg[off+1:off+1+l]))
		off += 1 + l
		if !jumped {
			next = off
		}
	}
	return "", next, errors.New("DNS 名字压缩层级过深")
}

// parseTXTSegments 解析 TXT 记录里的 key=value 串，key 统一小写。
func parseTXTSegments(data []byte) map[string]string {
	out := map[string]string{}
	i := 0
	for i < len(data) {
		l := int(data[i])
		i++
		if l == 0 {
			continue
		}
		if i+l > len(data) {
			l = len(data) - i
		}
		s := string(data[i : i+l])
		i += l
		if k, v, ok := strings.Cut(s, "="); ok {
			k = strings.ToLower(strings.TrimSpace(k))
			if k != "" {
				out[k] = strings.TrimSpace(v)
			}
		} else if s = strings.TrimSpace(s); s != "" {
			out[strings.ToLower(s)] = ""
		}
	}
	return out
}

// parseMDNSMessage 从一条 mDNS 报文里解出全部资源记录（answer + authority + additional）。
// 问题段会被跳过；报文损坏时返回已经解出的部分和 error。
func parseMDNSMessage(pkt []byte) ([]mdnsRR, error) {
	if len(pkt) < 12 {
		return nil, errors.New("mDNS 报文过短")
	}
	qd := int(binary.BigEndian.Uint16(pkt[4:6]))
	an := int(binary.BigEndian.Uint16(pkt[6:8]))
	ns := int(binary.BigEndian.Uint16(pkt[8:10]))
	ar := int(binary.BigEndian.Uint16(pkt[10:12]))
	off := 12
	var rrs []mdnsRR
	for i := 0; i < qd; i++ {
		_, next, err := readDNSName(pkt, off)
		if err != nil {
			return rrs, err
		}
		off = next + 4
		if off > len(pkt) {
			return rrs, io.ErrUnexpectedEOF
		}
	}
	total := an + ns + ar
	if total > 512 {
		total = 512
	}
	for i := 0; i < total; i++ {
		name, next, err := readDNSName(pkt, off)
		if err != nil {
			return rrs, err
		}
		off = next
		if off+10 > len(pkt) {
			return rrs, io.ErrUnexpectedEOF
		}
		typ := binary.BigEndian.Uint16(pkt[off : off+2])
		class := binary.BigEndian.Uint16(pkt[off+2 : off+4])
		ttl := binary.BigEndian.Uint32(pkt[off+4 : off+8])
		rdlen := int(binary.BigEndian.Uint16(pkt[off+8 : off+10]))
		off += 10
		if off+rdlen > len(pkt) {
			return rrs, io.ErrUnexpectedEOF
		}
		rd := pkt[off : off+rdlen]
		rr := mdnsRR{Name: name, Type: typ, TTL: ttl}
		// class 最高位（0x8000）是 cache-flush 标志，低 15 位是类别
		_ = class
		switch typ {
		case dnsTypePTR:
			if t, _, err := readDNSName(pkt, off); err == nil {
				rr.Target = t
				rrs = append(rrs, rr)
			}
		case dnsTypeSRV:
			if rdlen >= 6 {
				rr.Port = binary.BigEndian.Uint16(rd[4:6])
				if t, _, err := readDNSName(pkt, off+6); err == nil {
					rr.Target = t
				}
				rrs = append(rrs, rr)
			}
		case dnsTypeTXT:
			rr.TXT = parseTXTSegments(rd)
			rrs = append(rrs, rr)
		case dnsTypeA:
			if rdlen == 4 {
				rr.IP = net.IPv4(rd[0], rd[1], rd[2], rd[3])
				rrs = append(rrs, rr)
			}
		case dnsTypeAAAA:
			// 暂不使用 IPv6（电脑端动作都走 IPv4）
		}
		off += rdlen
	}
	return rrs, nil
}

// ---- 从 TXT 里提取设备名 / IP ----

// extractReadable 从二进制块里挑出最长的一段可读文本（ASCII 可打印 + 合法 UTF-8 文字）。
// 小米 AppData 的结构大致是「若干二进制头 + 长度前缀 + UTF-8 设备名 + 若干二进制尾」，
// 例如：02 19 "Matthew Perez的Redmi K50" 23 00 23 02 bf 90。
func extractReadable(data []byte) string {
	var best, cur []rune
	flush := func() {
		if len(cur) >= 4 && len(cur) > len(best) {
			best = append([]rune(nil), cur...)
		}
		cur = cur[:0]
	}
	for i := 0; i < len(data); {
		b := data[i]
		if b < 0x20 || b == 0x7f {
			flush()
			i++
			continue
		}
		r, sz := utf8.DecodeRune(data[i:])
		if r == utf8.RuneError || !unicode.IsPrint(r) {
			flush()
			i += sz
			continue
		}
		cur = append(cur, r)
		i += sz
	}
	flush()
	s := strings.TrimFunc(string(best), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	if !strings.ContainsFunc(s, unicode.IsLetter) {
		return ""
	}
	return s
}

func mdnsDecodeBase64(v string) []byte {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil
	}
	encs := []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding}
	for _, enc := range encs {
		if b, err := enc.DecodeString(v); err == nil && len(b) > 0 {
			return b
		}
	}
	return nil
}

// mdnsTXTDevice 从 TXT 键值里提取设备名与 IPv4（小米 AppData / DebugInfo）。
func mdnsTXTDevice(txt map[string]string) (name, ip string) {
	if txt == nil {
		return "", ""
	}
	if v := txt["appdata"]; v != "" {
		if raw := mdnsDecodeBase64(v); len(raw) > 0 {
			name = extractReadable(raw)
			if name == "" {
				name = extractReadable([]byte(v))
			}
		}
	}
	if v := txt["debuginfo"]; v != "" {
		// DebugInfo 形如 "v4:192.168.1.46;v6:..." 或含 "v4:192.168.1.46"
		for _, part := range strings.FieldsFunc(v, func(r rune) bool { return r == ';' || r == ' ' || r == ',' || r == '|' }) {
			p := strings.TrimSpace(part)
			if len(p) >= 3 && (p[:3] == "v4:" || strings.EqualFold(p[:3], "v4:")) {
				cand := p[3:]
				if parsed := net.ParseIP(cand); parsed != nil && parsed.To4() != nil {
					ip = parsed.To4().String()
					break
				}
			}
		}
	}
	for _, k := range []string{"name", "fn", "model", "md"} {
		if name != "" {
			break
		}
		if v := strings.TrimSpace(txt[k]); v != "" {
			if dec := mdnsDecodeBase64(v); len(dec) > 0 {
				if r := extractReadable(dec); r != "" {
					name = r
					continue
				}
			}
			name = v
		}
	}
	return strings.Trim(name, "\"\x00 "), ip
}

// ---- 监听器 ----

type mdnsDevice struct {
	Key      string
	Service  string
	Protocol string
	BrandKey string
	Brand    string
	Rank     int
	Name     string
	IP       string
	Host     string
	Port     int
	LastSeen time.Time
}

type mdnsWatcher struct {
	app *uiApp

	mu   sync.Mutex
	devs map[string]*mdnsDevice
	adb  map[string]*adbMDNSDevice

	conns []*net.UDPConn
	stop  chan struct{}
	once  sync.Once
	wg    sync.WaitGroup
}

func newMDNSWatcher(app *uiApp) *mdnsWatcher {
	return &mdnsWatcher{app: app, devs: map[string]*mdnsDevice{}, adb: map[string]*adbMDNSDevice{}, stop: make(chan struct{})}
}

// start 开始监听 224.0.0.251:5353 组播（每个已启用的局域网网卡都加入组）。
// Windows 上由 mdnsListen（mdns_windows.go）手工建套接字：SO_REUSEADDR 允许与系统
// mDNS / adb 等同样占用 5353 的程序共存；绑定或加组失败只是跳过，不影响其他功能。
func (w *mdnsWatcher) start() {
	var ips []net.IP
	for _, l := range w.app.activeLANs() {
		if l == nil || l.Address == "" {
			continue
		}
		if ip := net.ParseIP(l.Address).To4(); ip != nil {
			ips = append(ips, ip)
		}
	}
	conns, err := mdnsListen(ips)
	if err == nil {
		for _, c := range conns {
			_ = c.SetReadBuffer(1 << 20)
			w.conns = append(w.conns, c)
			w.wg.Add(1)
			go w.readLoop(c)
		}
	}
	w.wg.Add(1)
	go w.loop()
}

func (w *mdnsWatcher) readLoop(c *net.UDPConn) {
	defer w.wg.Done()
	buf := make([]byte, 9000)
	for {
		n, src, err := c.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-w.stop:
				return
			default:
			}
			// 关闭 / 超时等错误：退避一下，避免空转
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			select {
			case <-w.stop:
				return
			case <-time.After(200 * time.Millisecond):
			}
			continue
		}
		if n <= 12 {
			continue
		}
		pkt := append([]byte(nil), buf[:n]...)
		w.handlePacket(src, pkt)
	}
}

func (w *mdnsWatcher) loop() {
	defer w.wg.Done()
	// 启动时先发一轮查询，让在线的手机立刻回应
	w.sendQueries()
	qt := time.NewTicker(mdnsRefresh)
	et := time.NewTicker(5 * time.Second)
	defer qt.Stop()
	defer et.Stop()
	for {
		select {
		case <-w.stop:
			return
		case <-qt.C:
			w.sendQueries()
		case <-et.C:
			w.expire()
		}
	}
}

func (w *mdnsWatcher) close() {
	w.once.Do(func() {
		close(w.stop)
		for _, c := range w.conns {
			_ = c.Close()
		}
	})
}

// sendQueries 对每个厂商服务发一条 PTR 查询（发到 224.0.0.251:5353）。
func (w *mdnsWatcher) sendQueries() {
	group := &net.UDPAddr{IP: net.ParseIP(mdnsGroupAddr), Port: mdnsGroupPort}
	services := make([]string, 0, len(mdnsVendorServices)+2)
	for _, v := range mdnsVendorServices {
		services = append(services, v.Suffix)
	}
	services = append(services, adbMDNSServiceConnect, adbMDNSServicePairing)
	for _, svc := range services {
		q := buildMDNSPTRQuery(svc)
		// 优先从每个网卡自己的地址发出（多网卡时保证每个网段都能问到）
		sent := false
		for _, l := range w.app.activeLANs() {
			if l == nil || l.Address == "" {
				continue
			}
			ip := net.ParseIP(l.Address)
			if ip == nil {
				continue
			}
			conn, err := net.DialUDP("udp4", &net.UDPAddr{IP: ip}, group)
			if err != nil {
				continue
			}
			_, _ = conn.Write(q)
			_ = conn.Close()
			sent = true
		}
		if !sent {
			if conn, err := net.DialUDP("udp4", nil, group); err == nil {
				_, _ = conn.Write(q)
				_ = conn.Close()
			}
		}
	}
}

// buildMDNSPTRQuery 构造一个标准 mDNS PTR 查询报文（QD=1，QU 位关闭）。
func buildMDNSPTRQuery(service string) []byte {
	pkt := []byte{0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0}
	for _, label := range strings.Split(strings.TrimSuffix(service, "."), ".") {
		if label == "" {
			continue
		}
		if len(label) > 63 {
			label = label[:63]
		}
		pkt = append(pkt, byte(len(label)))
		pkt = append(pkt, label...)
	}
	pkt = append(pkt, 0)
	pkt = append(pkt, 0, byte(dnsTypePTR), 0, 1)
	return pkt
}

func (w *mdnsWatcher) expire() {
	now := time.Now()
	changed := false
	w.mu.Lock()
	for id, d := range w.devs {
		if now.Sub(d.LastSeen) > mdnsTTL {
			delete(w.devs, id)
			changed = true
		}
	}
	for id, d := range w.adb {
		if now.Sub(d.LastSeen) > mdnsTTL {
			delete(w.adb, id)
		}
	}
	w.mu.Unlock()
	if changed && w.app != nil {
		w.app.publishDevices()
	}
}

// handlePacket 解析一条 mDNS 报文并更新设备表。src 用于在报文没带 A 记录时兜底取 IP。
func (w *mdnsWatcher) handlePacket(src *net.UDPAddr, pkt []byte) {
	rrs, err := parseMDNSMessage(pkt)
	if err != nil && len(rrs) == 0 {
		return
	}
	ipByHost := map[string]string{}
	for _, rr := range rrs {
		if rr.Type == dnsTypeA && rr.IP != nil && strings.HasSuffix(rr.Name, ".local") {
			ipByHost[rr.Name] = rr.IP.String()
		}
	}
	// Android 11+ 无线调试：单独记录 _adb-tls-connect / _adb-tls-pairing 服务，
	// 不与厂商互传混在一起（前者用来 ADB 投屏/反控，后者只用来发起配对）。
	{
		type adbInst struct {
			kind string
			host string
			port int
			name string
		}
		insts := map[string]*adbInst{}
		get := func(full, kind string) *adbInst {
			key := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(full)), ".")
			if key == "" {
				return nil
			}
			if kind == "" {
				kind = adbMDNSServiceKind(key)
			}
			if kind == "" {
				return nil
			}
			it := insts[key]
			if it == nil {
				it = &adbInst{kind: kind, name: mdnsFirstLabel(key)}
				insts[key] = it
			}
			if it.kind == "" {
				it.kind = kind
			}
			return it
		}
		for i := range rrs {
			rr := &rrs[i]
			switch rr.Type {
			case dnsTypePTR:
				if kind := adbMDNSServiceKind(rr.Name); kind != "" && rr.Target != "" {
					get(rr.Target, kind)
				}
			case dnsTypeSRV:
				if it := get(rr.Name, ""); it != nil {
					if rr.Target != "" {
						it.host = strings.TrimSuffix(strings.ToLower(rr.Target), ".")
					}
					if rr.Port > 0 {
						it.port = int(rr.Port)
					}
				}
			case dnsTypeTXT:
				get(rr.Name, "")
			}
		}
		if len(insts) > 0 {
			now := time.Now()
			w.mu.Lock()
			for key, it := range insts {
				ip := ""
				if it.host != "" {
					ip = ipByHost[it.host]
				}
				if ip == "" && it.name != "" {
					ip = ipByHost[it.name+".local"]
				}
				if ip == "" && src != nil && src.IP != nil {
					if v4 := src.IP.To4(); v4 != nil && !v4.IsLoopback() && !v4.IsUnspecified() {
						ip = v4.String()
					}
				}
				v4 := net.ParseIP(ip).To4()
				if v4 == nil || v4.IsLoopback() || v4.IsUnspecified() || it.port <= 0 {
					continue
				}
				d := w.adb[key]
				if d == nil {
					d = &adbMDNSDevice{Key: key, Name: it.name, Kind: it.kind}
					w.adb[key] = d
				}
				d.Kind, d.Host, d.Port, d.IP = it.kind, it.host, it.port, v4.String()
				if d.Name == "" {
					d.Name = it.name
				}
				d.LastSeen = now
			}
			w.mu.Unlock()
		}
	}
	type instInfo struct {
		vs  mdnsVendorService
		key string
		srv *mdnsRR
		txt map[string]string
	}
	insts := map[string]*instInfo{}
	getInst := func(name string, vs mdnsVendorService, key string) *instInfo {
		it := insts[name]
		if it == nil {
			it = &instInfo{vs: vs, key: key}
			insts[name] = it
		}
		return it
	}
	for i := range rrs {
		rr := &rrs[i]
		if rr.Type != dnsTypePTR {
			continue
		}
		if vs, ok := mdnsMatchVendor(rr.Name); ok && rr.Target != "" {
			if _, key, ok2 := mdnsMatchInstance(rr.Target); ok2 {
				getInst(rr.Target, vs, key)
			} else if key := mdnsFirstLabel(rr.Target); key != "" {
				getInst(rr.Target, vs, key)
			}
		}
	}
	// SRV / TXT：优先按 PTR 已经登记的实例名精确匹配（兼容兜底的厂商服务），
	// 没有 PTR 的报文再按实例名反推服务类型。
	for i := range rrs {
		rr := &rrs[i]
		switch rr.Type {
		case dnsTypeSRV:
			if it := insts[rr.Name]; it != nil {
				it.srv = rr
				continue
			}
			if vs, key, ok := mdnsMatchInstance(rr.Name); ok {
				it := getInst(rr.Name, vs, key)
				it.srv = rr
			}
		case dnsTypeTXT:
			if it := insts[rr.Name]; it != nil {
				it.txt = rr.TXT
				continue
			}
			if vs, key, ok := mdnsMatchInstance(rr.Name); ok {
				it := getInst(rr.Name, vs, key)
				it.txt = rr.TXT
			}
		}
	}
	if len(insts) == 0 {
		return
	}
	now := time.Now()
	changed := false
	w.mu.Lock()
	for instName, it := range insts {
		if it.key == "" || it.vs.BrandKey == "" {
			continue
		}
		id := "mdns:" + it.key
		d := w.devs[id]
		if d == nil {
			d = &mdnsDevice{Key: it.key, BrandKey: it.vs.BrandKey, Brand: it.vs.Brand, Rank: it.vs.Rank}
			w.devs[id] = d
			changed = true
		}
		// 同一设备同时广播 Lyra 与 Mi Connect 两个服务时，按 Rank 选更具体的那个
		if d.Service == "" || (it.vs.Rank < d.Rank && it.vs.Suffix != d.Service) {
			if d.Service != it.vs.Suffix || d.Protocol != it.vs.Proto || d.Rank != it.vs.Rank {
				d.Service, d.Protocol, d.Rank = it.vs.Suffix, it.vs.Proto, it.vs.Rank
				changed = true
			}
		}
		if it.srv != nil {
			if it.srv.Target != "" && d.Host != it.srv.Target {
				d.Host = it.srv.Target
				changed = true
			}
			if it.srv.Port > 0 {
				d.Port = int(it.srv.Port)
			}
			if ip := ipByHost[it.srv.Target]; ip != "" && d.IP != ip {
				d.IP = ip
				changed = true
			}
		}
		if ip := ipByHost[strings.ToLower(it.key)+".local"]; ip != "" && d.IP != ip {
			d.IP = ip
			changed = true
		}
		if it.txt != nil {
			name, ip := mdnsTXTDevice(it.txt)
			if name != "" && d.Name != name {
				d.Name = name
				changed = true
			}
			if d.IP == "" && ip != "" {
				d.IP = ip
				changed = true
			}
		}
		// 兜底：报文来自哪台机器就用它的地址（多网卡时取私有 IPv4）
		if d.IP == "" && src != nil && src.IP != nil {
			if v4 := src.IP.To4(); v4 != nil && !v4.IsLoopback() && !v4.IsUnspecified() {
				d.IP = v4.String()
				changed = true
			}
		}
		if d.Name == "" {
			d.Name = it.vs.Brand + " 设备 " + mdnsShortKey(it.key)
			changed = true
		}
		_ = instName
		d.LastSeen = now
	}
	w.mu.Unlock()
	if changed && w.app != nil {
		w.app.publishDevices()
	}
}

func mdnsFirstLabel(name string) string {
	s := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
	if i := strings.Index(s, "."); i >= 0 {
		s = s[:i]
	}
	return s
}

func mdnsShortKey(key string) string {
	if len(key) > 4 {
		return strings.ToUpper(key[len(key)-4:])
	}
	return strings.ToUpper(key)
}

// mdnsNameIsAuto 判断名字是不是监听器生成的占位名（“小米 设备 AB12”）。
func mdnsNameIsAuto(name string) bool {
	return name == "" || (strings.Contains(name, " 设备 ") && len(name) <= 24)
}

// snapshot 返回当前在线（TTL 内）的 mDNS 设备；同一 IP 被多个服务实例广播时只保留
// Rank 最高（Lyra 优先）的一条，名称取最完整的那个。
func (w *mdnsWatcher) snapshot() []uiDevice {
	now := time.Now()
	byIP := map[string]*mdnsDevice{}
	w.mu.Lock()
	for _, d := range w.devs {
		if now.Sub(d.LastSeen) > mdnsTTL || d.IP == "" {
			continue
		}
		cur := byIP[d.IP]
		if cur == nil {
			cp := *d
			byIP[d.IP] = &cp
			continue
		}
		keepName := cur.Name
		if mdnsNameIsAuto(keepName) && !mdnsNameIsAuto(d.Name) {
			keepName = d.Name
		}
		if d.Rank < cur.Rank {
			cp := *d
			cp.Name = keepName
			byIP[d.IP] = &cp
		} else {
			cur.Name = keepName
		}
	}
	w.mu.Unlock()
	out := make([]uiDevice, 0, len(byIP))
	for ip, d := range byIP {
		brandKey, brandName := d.BrandKey, d.Brand
		if brandKey == "" {
			brandKey, brandName = detectBrand(d.Name, "")
		}
		out = append(out, uiDevice{
			Host:      "mdns:" + d.Key,
			IP:        ip,
			Name:      d.Name,
			Kind:      "phone",
			Source:    "mdns",
			Protocol:  d.Protocol,
			LastSeen:  d.LastSeen.UnixMilli(),
			BrandKey:  brandKey,
			BrandName: brandName,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// adbEndpoints 返回 TTL 内由 mDNS 发现的 Android 无线调试端口（connect 可直接连，pairing 用于 6 位码配对）。
func (w *mdnsWatcher) adbEndpoints() []adbMDNSEndpoint {
	now := time.Now()
	w.mu.Lock()
	out := make([]adbMDNSEndpoint, 0, len(w.adb))
	for _, d := range w.adb {
		if d.IP == "" || d.Port <= 0 || now.Sub(d.LastSeen) > mdnsTTL {
			continue
		}
		svc := adbMDNSServiceConnect
		if d.Kind == "pairing" {
			svc = adbMDNSServicePairing
		}
		out = append(out, adbMDNSEndpoint{
			Name: d.Name, Kind: d.Kind, IP: d.IP, Port: d.Port,
			Addr: net.JoinHostPort(d.IP, strconv.Itoa(d.Port)), Service: svc,
		})
	}
	w.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Addr < out[j].Addr
	})
	return out
}
