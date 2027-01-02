// SPDX-License-Identifier: GPL-3.0-only
//
// CoAP discovery on UDP 5684 (ported from nekodrop-huaweishare/src/discovery.rs,
// GPL-3.0-only) plus the tolerant parser of the first-stage Go port, which also
// shows older HarmonyOS records that have no "port:" and cannot take part in
// the LAN protocol.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	coapPort  = 5684
	multicast = "224.0.0.1"
	shareBit  = 256
)

type lanInfo struct {
	Name      string
	Address   string
	Prefix    int
	Network   *net.IPNet
	Broadcast net.IP
}

type peer struct {
	ID         string
	Host       string
	Port       int
	Name       string
	Brand      string
	Kind       string
	Old        bool // 旧式记录（serviceData 里没有 port，典型为 HarmonyOS 3/4 设备）
	Version    string
	Caps       []uint32
	LastSeen   time.Time
	DeviceID   string
	Mode       int
	RawDevName string
}

func kindName(kind string) string {
	switch kind {
	case "phone":
		return "手机"
	case "tablet":
		return "平板"
	case "computer":
		return "电脑"
	}
	return "设备"
}

func kindFromType(t int) string {
	switch t {
	case 12:
		return "computer"
	case 14:
		return "phone"
	case 17:
		return "tablet"
	}
	return "unknown"
}

func isWLANIfaceName(name string) bool {
	n := strings.ToLower(name)
	return strings.Contains(n, "wlan") || strings.Contains(n, "wi-fi") || strings.Contains(n, "wifi") || strings.Contains(n, "wireless") || strings.Contains(n, "无线")
}

// collectLANs 返回所有在线、带私有 IPv4 的网卡（保持系统枚举顺序）。
func collectLANs() []*lanInfo {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var candidates []*lanInfo
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() || !ip4.IsPrivate() {
				continue
			}
			ones, _ := ipNet.Mask.Size()
			b := make(net.IP, 4)
			for i := 0; i < 4; i++ {
				b[i] = ip4[i] | ^ipNet.Mask[i]
			}
			candidates = append(candidates, &lanInfo{Name: iface.Name, Address: ip4.String(), Prefix: ones, Network: ipNet, Broadcast: b})
			break
		}
	}
	return candidates
}

// listLANs 供设置里的“网络网卡”下拉展示：Wi-Fi 类网卡在前，其次按名称排序。
func listLANs() []*lanInfo {
	out := collectLANs()
	sort.SliceStable(out, func(i, j int) bool {
		wi, wj := isWLANIfaceName(out[i].Name), isWLANIfaceName(out[j].Name)
		if wi != wj {
			return wi
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Address < out[j].Address
	})
	return out
}

// lanByAddress 按 IPv4 找当前在线的网卡（用于设置里保存过的网卡是否仍然可用）。
func lanByAddress(addr string) *lanInfo {
	for _, l := range collectLANs() {
		if l.Address == addr {
			return l
		}
	}
	return nil
}

// lanForIP 返回 ip 所属的网卡（ip 须是该网段内除本机地址以外的主机地址）。
func lanForIP(lans []*lanInfo, ip net.IP) *lanInfo {
	for _, l := range lans {
		if l != nil && l.admits(ip) {
			return l
		}
	}
	return nil
}

// onLANSegment 判断 ip 是否落在任一给定网卡的子网内（含本机地址本身）。
func onLANSegment(lans []*lanInfo, ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil {
		return false
	}
	for _, l := range lans {
		if l != nil && l.Network != nil && l.Network.Contains(ip4) {
			return true
		}
	}
	return false
}

// outboundIPv4 通过一次 UDP "connect"（不发包）拿到系统默认路由出口对应的本机 IPv4。
func outboundIPv4() net.IP {
	conn, err := net.Dial("udp4", "8.8.8.8:53")
	if err != nil {
		return nil
	}
	defer conn.Close()
	ua, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || ua.IP == nil {
		return nil
	}
	return ua.IP.To4()
}

// isHotspotGatewayIP 判断是否为 Windows 移动热点（ICS）固定网关网段地址。
func isHotspotGatewayIP(addr string) bool {
	return strings.HasPrefix(addr, "192.168.137.")
}

// autoLANs 返回自动模式下参与启用的网卡：默认排除 Windows 移动热点关闭后
// 可能残留在虚拟网卡上的 192.168.137.* 地址；若机器只剩这一张网卡则保留兜底。
func autoLANs() []*lanInfo {
	all := collectLANs()
	kept := make([]*lanInfo, 0, len(all))
	for _, l := range all {
		if l != nil && !isHotspotGatewayIP(l.Address) {
			kept = append(kept, l)
		}
	}
	if len(kept) == 0 {
		return all
	}
	return kept
}

// detectLAN picks the primary private IPv4 interface: a Wi-Fi adapter that holds
// the default route (家里 Wi-Fi) first, then any non-hotspot Wi-Fi adapter, then
// the adapter holding the default route (有线), then any non-hotspot adapter,
// then the first candidate. 手机一般连的是 Wi-Fi / 电脑热点，所以主网卡（界面显示
// 的地址、网页互传默认二维码、LocalSend 身份）优先落在 Wi-Fi 类网卡上；但
// Windows 移动热点关闭后常会把 192.168.137.1 残留在虚拟网卡上，不能被它抢占
// 主网卡，否则界面与二维码会显示一个手机连不上的地址。
func detectLAN() (*lanInfo, error) {
	if l := detectLANFrom(collectLANs(), outboundIPv4()); l != nil {
		return l, nil
	}
	return nil, errors.New("找不到可用的私有 IPv4 网卡，请用 -address 指定")
}

// detectLANFrom 从给定候选网卡中按优先级选出主网卡；out 为默认路由出口 IPv4（可为 nil）。
func detectLANFrom(candidates []*lanInfo, out net.IP) *lanInfo {
	if len(candidates) == 0 {
		return nil
	}
	var wlans []*lanInfo
	for _, c := range candidates {
		if c != nil && isWLANIfaceName(c.Name) {
			wlans = append(wlans, c)
		}
	}
	if out != nil {
		for _, c := range wlans {
			if c.Address == out.String() {
				return c
			}
		}
	}
	// 2) 任意不是 Windows 移动热点残留地址的 WLAN 类网卡。
	for _, c := range wlans {
		if !isHotspotGatewayIP(c.Address) {
			return c
		}
	}
	// 3) 默认路由所在的网卡（典型为有线/以太网）。
	if out != nil {
		for _, c := range candidates {
			if c != nil && c.Address == out.String() {
				return c
			}
		}
	}
	// 4) 任意不是热点残留地址的网卡，避免只有 192.168.137.* 时仍优先选它。
	for _, c := range candidates {
		if c != nil && !isHotspotGatewayIP(c.Address) {
			return c
		}
	}
	if len(wlans) > 0 {
		return wlans[0]
	}
	return candidates[0]
}

func lanFromAddress(addr string, prefix int) (*lanInfo, error) {
	ip := net.ParseIP(addr).To4()
	if ip == nil || !ip.IsPrivate() {
		return nil, fmt.Errorf("不是私有 IPv4 地址: %s", addr)
	}
	if prefix == 0 {
		prefix = 24
	}
	mask := net.CIDRMask(prefix, 32)
	netw := &net.IPNet{IP: ip.Mask(mask), Mask: mask}
	b := make(net.IP, 4)
	for i := 0; i < 4; i++ {
		b[i] = ip[i] | ^mask[i]
	}
	name := "manual"
	if ifaces, err := net.Interfaces(); err == nil {
		for _, iface := range ifaces {
			addrs, _ := iface.Addrs()
			for _, a := range addrs {
				if ipn, ok := a.(*net.IPNet); ok && ipn.IP.Equal(ip) {
					name = iface.Name
				}
			}
		}
	}
	return &lanInfo{Name: name, Address: ip.String(), Prefix: prefix, Network: netw, Broadcast: b}, nil
}

// admits reports whether ip is another private host on this LAN.
func (l *lanInfo) admits(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil || !ip4.IsPrivate() {
		return false
	}
	return l.Network.Contains(ip4) && ip4.String() != l.Address
}

func randomSeq() uint16 {
	b := randomBytes(2)
	return uint16(b[0])<<8 | uint16(b[1])
}

type advertisement struct {
	DeviceID          string   `json:"deviceId"`
	DeviceName        string   `json:"devicename"`
	Type              int      `json:"type"`
	HicomVersion      string   `json:"hicomversion"`
	Mode              int      `json:"mode"`
	DeviceHash        string   `json:"deviceHash"`
	ServiceData       string   `json:"serviceData"`
	ExtendServiceData string   `json:"extendServiceData"`
	WlanIP            string   `json:"wlanIp"`
	CapabilityBitmap  []uint32 `json:"capabilityBitmap"`
	CoapURI           string   `json:"coapUri,omitempty"`
	BType             int      `json:"bType"`
	SeqNo             uint16   `json:"seqNo"`
}

// buildAdvertisement mirrors anDrop's huawei_runtime.advertisement().
// discovering=true -> mode 1 + coapUri (active search); false -> mode 10 (recipient).
func buildAdvertisement(local, name string, listenPort int, discovering bool, deviceID string) []byte {
	mode := 10
	uri := ""
	if discovering {
		mode = 1
		uri = fmt.Sprintf("coap://%s:5684/device_discover", local)
	}
	adv := advertisement{
		DeviceID:          fmt.Sprintf(`{"UDID":%q}`, deviceID),
		DeviceName:        truncateRunes(name, 60),
		Type:              12, // TYPE_PC_ID
		Mode:              mode,
		ServiceData:       fmt.Sprintf("port:%d,", listenPort),
		ExtendServiceData: "osType:2,nbVer:9,rssi:-58,abl:8",
		WlanIP:            local,
		CapabilityBitmap:  []uint32{shareBit},
		CoapURI:           uri,
		BType:             5,
		SeqNo:             randomSeq(),
	}
	payload, _ := json.Marshal(adv)
	// CoAP: ver=1 CON TKL=2, POST(0.02), Message-ID(2)+Token(2), Uri-Path=device_discover,
	// Content-Format=application/json(50), payload marker 0xff.
	out := []byte{0x42, 0x02}
	out = append(out, randomBytes(4)...)
	out = append(out, 0xbd, 0x02)
	out = append(out, []byte("device_discover")...)
	out = append(out, 0x11, 0x32, 0xff)
	out = append(out, payload...)
	return out
}

// buildACK returns the 4-byte CoAP ACK for a confirmable message id (bytes 2:4 of the request).
func buildACK(messageID []byte) []byte {
	return []byte{0x60, 0x00, messageID[0], messageID[1]}
}

var portRe = regexp.MustCompile(`(?:^|,)port:(\d+)(?:,|$)`)

func parseRecord(data []byte, host string) (*peer, []byte, error) {
	if len(data) < 4 || data[0]>>6 != 1 {
		return nil, nil, errors.New("short or non-CoAP packet")
	}
	msgType := (data[0] >> 4) & 3
	if msgType != 0 && msgType != 1 { // only CON / NON carry discovery records
		return nil, nil, errors.New("ack or reset")
	}
	if data[1] != 0x02 || len(data) < 16 || len(data) > 8192 {
		return nil, nil, errors.New("not a discovery POST")
	}
	idx := bytes.IndexByte(data, '{')
	if idx < 0 {
		return nil, nil, errors.New("no JSON payload")
	}
	payload := bytes.TrimRight(data[idx:], "\x00")
	var adv advertisement
	if err := json.Unmarshal(payload, &adv); err != nil {
		return nil, nil, fmt.Errorf("bad JSON: %w", err)
	}
	if adv.WlanIP != host || adv.BType != 5 || adv.DeviceID == "" {
		return nil, nil, errors.New("not a Huawei Share discovery record")
	}
	p := &peer{
		Host:       host,
		Name:       adv.DeviceName,
		Brand:      "Huawei",
		Kind:       kindFromType(adv.Type),
		Version:    adv.HicomVersion,
		Caps:       adv.CapabilityBitmap,
		DeviceID:   adv.DeviceID,
		Mode:       adv.Mode,
		RawDevName: adv.DeviceName,
		LastSeen:   time.Now(),
	}
	// "osType:2" marks the Apple-compatible computer advertisement; only a label.
	for _, item := range strings.Split(adv.ExtendServiceData, ",") {
		if item == "osType:2" && p.Kind == "computer" {
			p.Brand = "Apple"
		}
	}
	if m := portRe.FindStringSubmatch(adv.ServiceData); m != nil {
		if v, err := strconv.Atoi(m[1]); err == nil && v > 0 && v <= 65535 {
			p.Port = v
		}
	}
	shares := len(adv.CapabilityBitmap) > 0 && adv.CapabilityBitmap[0]&shareBit != 0
	if p.Port == 0 {
		p.Old = true
	} else if !shares && p.Kind != "phone" && p.Kind != "tablet" {
		return nil, nil, errors.New("device does not offer sharing")
	}
	p.ID = "hw:" + sha256Hex(host+"\x00"+adv.DeviceID)
	return p, data[2:4], nil
}

func sha256Hex(s string) string {
	h := sha256.New()
	h.Write([]byte(s))
	return hex.EncodeToString(h.Sum(nil))
}

type registry struct {
	mu    sync.Mutex
	peers map[string]*peer
}

func (r *registry) add(p *peer) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, existed := r.peers[p.ID]
	r.peers[p.ID] = p
	return !existed
}

func (r *registry) snapshot() []*peer {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	var out []*peer
	for _, p := range r.peers {
		if now.Sub(p.LastSeen) <= 15*time.Second {
			cp := *p
			out = append(out, &cp)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Host != out[j].Host {
			return out[i].Host < out[j].Host
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// scanLAN broadcasts mode-1 discovery probes on UDP 5684 on every given LAN
// (每张网卡用自己的 IP 与广播地址，热点和家里 Wi-Fi 都能被扫到) and collects
// answers until seconds have passed or onPeer returns true.
func scanLAN(ctx context.Context, lans []*lanInfo, name string, seconds float64, debug bool, onPeer func(*peer) bool) ([]*peer, error) {
	if len(lans) == 0 {
		return nil, errors.New("没有可用的局域网网卡")
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: coapPort})
	if err != nil {
		return nil, fmt.Errorf("绑定 UDP %d 失败: %v（请检查端口是否被其他程序占用）", coapPort, err)
	}
	defer conn.Close()
	deviceID := strings.ToUpper(hex.EncodeToString(randomBytes(16)))
	reg := &registry{peers: map[string]*peer{}}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		send := func() {
			for _, lan := range lans {
				pkt := buildAdvertisement(lan.Address, name, 0, true, deviceID)
				if _, err := conn.WriteToUDP(pkt, &net.UDPAddr{IP: lan.Broadcast, Port: coapPort}); err != nil && debug {
					fmt.Fprintln(os.Stderr, "  [debug] broadcast send:", err)
				}
			}
			pkt := buildAdvertisement(lans[0].Address, name, 0, true, deviceID)
			if _, err := conn.WriteToUDP(pkt, &net.UDPAddr{IP: net.ParseIP(multicast), Port: coapPort}); err != nil && debug {
				fmt.Fprintln(os.Stderr, "  [debug] multicast send:", err)
			}
		}
		send()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				send()
			}
		}
	}()

	if seconds <= 0 {
		seconds = 8
	}
	deadline := time.Now().Add(time.Duration(seconds * float64(time.Second)))
	_ = conn.SetReadDeadline(deadline)
	buf := make([]byte, 8193)
	for {
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				break
			}
			if runCtx.Err() != nil {
				break
			}
			continue
		}
		if lanForIP(lans, src.IP) == nil {
			continue
		}
		data := append([]byte(nil), buf[:n]...)
		if debug {
			fmt.Fprintf(os.Stderr, "  [debug] udp %s:%d len=%d head=%x\n", src.IP, src.Port, len(data), data[:min(12, len(data))])
		}
		// 4-byte CoAP ACK: ignore (it only acknowledges our own CON probe).
		if len(data) == 4 && data[1] == 0x00 {
			continue
		}
		p, msgID, err := parseRecord(data, src.IP.String())
		if err != nil {
			if debug {
				fmt.Fprintf(os.Stderr, "  [debug] %s:%d ignored: %v\n", src.IP, src.Port, err)
			}
			continue
		}
		// Acknowledge CON records.
		if data[0]>>4&3 == 0 && len(msgID) == 2 {
			_, _ = conn.WriteToUDP(buildACK(msgID), &net.UDPAddr{IP: src.IP, Port: src.Port})
		}
		if reg.add(p) {
			if onPeer != nil && onPeer(p) {
				cancel()
				_ = conn.SetReadDeadline(time.Now())
			}
		}
	}
	return reg.snapshot(), nil
}

// ---- receiver announcer ----

// announcer advertises this PC while it listens and answers search probes.
// 它同时在所有在线网卡上广播（热点 + 家里 Wi-Fi / 有线），每条公告的 wlanIp
// 都是该网卡自己的地址——手机只会接受 wlanIp 等于它看到的源地址的公告。
type announcer struct {
	conn   *net.UDPConn
	lans   []*lanInfo
	name   string
	port   int
	udid   string
	debug  bool
	lookID string
	tick   int
	quit   chan struct{}
	kick   chan struct{}
	once   sync.Once

	mu      sync.Mutex
	visible bool
	replies map[string]bool
	peers   map[string]*peer
}

const (
	// Huawei phones only list a device that advertises itself as a receiver
	// (mode 10), and their share sheet listens for just a few seconds — so the
	// advertisement goes out every second (same cadence as anDrop), with the
	// first one sent the moment the announcer starts.
	advertEvery = 1 * time.Second
	// Every 6th beat also carries the mode-1 "looking" probe, so nearby
	// devices answer and keep a.peers fresh while UDP 5684 belongs to us.
	probeEvery = 6
)

func startAnnouncer(lans []*lanInfo, name string, port int, udid string, debug bool) (*announcer, error) {
	if len(lans) == 0 {
		return nil, errors.New("没有可用的局域网网卡")
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: coapPort})
	if err != nil {
		return nil, fmt.Errorf("绑定 UDP %d 失败: %v（请检查端口是否被其他程序占用）", coapPort, err)
	}
	a := &announcer{
		conn: conn, lans: append([]*lanInfo(nil), lans...), name: name, port: port, udid: udid, debug: debug,
		lookID:  strings.ToUpper(hex.EncodeToString(randomBytes(16))),
		quit:    make(chan struct{}),
		kick:    make(chan struct{}, 1),
		visible: true, replies: map[string]bool{}, peers: map[string]*peer{},
	}
	go a.sendLoop()
	go a.readLoop()
	return a, nil
}

func (a *announcer) stop() {
	a.once.Do(func() {
		close(a.quit)
		_ = a.conn.Close()
	})
}

func (a *announcer) advert(lan *lanInfo, looking bool) []byte {
	a.mu.Lock()
	name := a.name
	a.mu.Unlock()
	return buildAdvertisement(lan.Address, name, a.port, looking, a.udid)
}

// setName 在接收端运行期间修改广播里的设备名（设置页改设备名时调用）。
func (a *announcer) setName(name string) {
	a.mu.Lock()
	a.name = name
	a.mu.Unlock()
}

func (a *announcer) currentName() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.name
}

// setLANs 在网卡热更新时切换广播网卡，并立刻补发一轮公告（不必等下一秒）。
func (a *announcer) setLANs(lans []*lanInfo) {
	if len(lans) == 0 {
		return
	}
	a.mu.Lock()
	a.lans = append([]*lanInfo(nil), lans...)
	a.replies = map[string]bool{}
	a.tick = 0 // 让下一拍立刻带一次 mode-1 探测
	a.mu.Unlock()
	select {
	case a.kick <- struct{}{}:
	default:
	}
}

func (a *announcer) getLANs() []*lanInfo {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]*lanInfo(nil), a.lans...)
}

func (a *announcer) sendLoop() {
	ticker := time.NewTicker(advertEvery)
	defer ticker.Stop()
	a.beat() // announce immediately: the phone must not wait for the first tick
	for {
		select {
		case <-a.quit:
			return
		case <-a.kick:
			a.beat()
		case <-ticker.C:
			a.beat()
		}
	}
}

// beat is one announcement round: reset the per-host reply budget, advertise
// this PC as a receiver (mode 10 — phones never list a mode-1 discoverer) on
// every active LAN, and on every probeEvery-th beat also send the mode-1
// looking probe.
func (a *announcer) beat() {
	a.mu.Lock()
	a.replies = map[string]bool{}
	visible := a.visible
	a.tick++
	probe := visible && a.tick%probeEvery == 1
	lans := append([]*lanInfo(nil), a.lans...)
	a.mu.Unlock()
	if !visible || len(lans) == 0 {
		return
	}
	// 每张网卡向自己的子网广播地址各发一份公告。
	for _, lan := range lans {
		data := a.advert(lan, false)
		if _, err := a.conn.WriteToUDP(data, &net.UDPAddr{IP: lan.Broadcast, Port: coapPort}); err != nil && a.debug {
			fmt.Fprintln(os.Stderr, "  [debug] announce send:", err)
		}
	}
	// 组播走系统默认路由网卡，补一份（有些路由器只放行多播不放行广播）。
	primary := lans[0]
	if _, err := a.conn.WriteToUDP(a.advert(primary, false), &net.UDPAddr{IP: net.ParseIP(multicast), Port: coapPort}); err != nil && a.debug {
		fmt.Fprintln(os.Stderr, "  [debug] multicast announce send:", err)
	}
	if probe {
		nm := a.currentName()
		for _, lan := range lans {
			pkt := buildAdvertisement(lan.Address, nm, 0, true, a.lookID)
			if _, err := a.conn.WriteToUDP(pkt, &net.UDPAddr{IP: lan.Broadcast, Port: coapPort}); err != nil && a.debug {
				fmt.Fprintln(os.Stderr, "  [debug] discover send:", err)
			}
		}
		pkt := buildAdvertisement(primary.Address, nm, 0, true, a.lookID)
		if _, err := a.conn.WriteToUDP(pkt, &net.UDPAddr{IP: net.ParseIP(multicast), Port: coapPort}); err != nil && a.debug {
			fmt.Fprintln(os.Stderr, "  [debug] multicast discover send:", err)
		}
	}
}

// peersList returns the devices the announcer heard from in the last 15s.
func (a *announcer) peersList() []*peer {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	var out []*peer
	for _, p := range a.peers {
		if now.Sub(p.LastSeen) <= 15*time.Second {
			cp := *p
			out = append(out, &cp)
		}
	}
	return out
}

func (a *announcer) readLoop() {
	buf := make([]byte, 8193)
	for {
		n, src, err := a.conn.ReadFromUDP(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		lan := lanForIP(a.getLANs(), src.IP)
		if lan == nil {
			continue
		}
		data := append([]byte(nil), buf[:n]...)
		if len(data) == 4 && data[1] == 0x00 {
			continue
		}
		p, msgID, err := parseRecord(data, src.IP.String())
		if err != nil {
			continue
		}
		host := src.IP.String()
		if data[0]>>4&3 == 0 && len(msgID) == 2 {
			_, _ = a.conn.WriteToUDP(buildACK(msgID), &net.UDPAddr{IP: src.IP, Port: src.Port})
		}
		a.mu.Lock()
		a.peers[host] = p
		needReply := a.visible && !a.replies[host] && len(a.replies) < 256
		if needReply {
			a.replies[host] = true
		}
		a.mu.Unlock()
		if needReply {
			// 回给这台手机的公告必须带它所在网卡的地址（wlanIp == 源 IP 才会被接受）。
			_, _ = a.conn.WriteToUDP(a.advert(lan, false), &net.UDPAddr{IP: src.IP, Port: coapPort})
		}
	}
}

func (a *announcer) peerName(host string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if p, ok := a.peers[host]; ok && p.Name != "" && p.Name != "Huawei" {
		return p.Name
	}
	return "Huawei"
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func defaultName() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		h = "Windows"
	}
	return h + "-PC"
}
