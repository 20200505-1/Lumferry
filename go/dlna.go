// SPDX-License-Identifier: GPL-3.0-only
//
// dlna.go: 内置 DLNA / UPnP MediaRenderer 投屏接收端。
//
// 华为视频 / 图库 / 音乐等手机 App 里的「投屏」按钮走 DLNA（UPnP AV）。
// 这里直接在光埠快传进程里跑一个轻量 MediaRenderer：SSDP 组播公告 + 设备描述 +
// AVTransport / RenderingControl / ConnectionManager SOAP 服务；实际画面由本机
// 界面里的 <video>/<audio>/<img> 播放（见 web/index.html 的「应用内投屏」卡片）。
// 全流程只在本机 / 局域网内，不依赖任何外部程序或云端。
package main

import (
	"crypto/sha1"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	dlnaSSDPPort     = 1900
	dlnaSSDPMaxAge   = 1800
	dlnaDefaultName  = "光埠快传 · Lumferry"
	dlnaModelName    = "光埠快传 · Lumferry"
	dlnaManufacturer = "Lumferry"
)

// dlnaService 既是 DLNA 服务生命周期管理器，也是渲染器状态机。
type dlnaService struct {
	app *uiApp

	mu       sync.Mutex
	off      bool // 用户关闭了 DLNA 接收（持久化到 config.dlnaOff）
	on       bool // HTTP / SSDP 服务是否在运行
	port     int
	uuid     string
	errText  string
	ssdpErr  string
	lanSig   string
	state    string // stopped / playing / paused
	uri      string
	title    string
	artist   string
	album    string
	mime     string
	kind     string // video / audio / image
	metaRaw  string // 最近一次 SetAVTransportURI 的 DIDL-Lite 元数据
	posBase  float64
	posAt    time.Time
	duration float64
	volume   int
	muted    bool
	rev      int64
	seekSeq  int64
	seekPos  float64
	updated  time.Time

	srv    *http.Server
	ln     net.Listener
	stopCh chan struct{}
	subs   map[string]*dlnaSubscription
	subSeq int

	// 测试钩子：testPort > 0 时只监听 127.0.0.1:testPort 且不启用 SSDP。
	testPort int
}

type dlnaSubscription struct {
	sid      string
	service  string
	callback string
	seq      uint32
	expires  time.Time
}

func newDLNAService(a *uiApp) *dlnaService {
	d := &dlnaService{app: a, off: loadConfig().DLNAOff, state: "stopped", volume: 80, subSeq: 1, subs: map[string]*dlnaSubscription{}}
	d.uuid = dlnaUUID("lumferry-dlna:" + dlnaIdentitySeed(a))
	return d
}

func dlnaIdentitySeed(a *uiApp) string {
	if a != nil && a.me != nil {
		if id := a.me.udid(); id != "" {
			return id
		}
	}
	return "lumferry"
}

// dlnaUUID 由种子生成稳定的 UUID v5 样式字符串（同一台设备重启后 UDN 不变，手机
// 不会在投屏列表里看到重复设备）。
func dlnaUUID(seed string) string {
	h := sha1.Sum([]byte(seed))
	h[6] = (h[6] & 0x0f) | 0x50
	h[8] = (h[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", h[0:4], h[4:6], h[6:8], h[8:10], h[10:16])
}

// friendlyName 是手机投屏列表里看到的设备名：用户自定义过设备名就用自定义名称，
// 否则用软件品牌名「光埠快传 · Lumferry」，让手机列表里一眼认出是它。
func (d *dlnaService) friendlyName() string {
	if cfg := loadConfig(); strings.TrimSpace(cfg.DeviceName) != "" {
		return strings.TrimSpace(cfg.DeviceName)
	}
	return dlnaDefaultName
}

func (d *dlnaService) isOff() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.off
}

// lanIPs 返回当前启用的局域网 IPv4 地址（不含回环）。
func (d *dlnaService) lanIPs() []net.IP {
	if d.app == nil {
		return nil
	}
	var out []net.IP
	for _, l := range d.app.activeLANs() {
		if l == nil {
			continue
		}
		if ip := net.ParseIP(l.Address).To4(); ip != nil && !ip.IsLoopback() {
			out = append(out, ip)
		}
	}
	return out
}

func dlnaLANSignature(ips []net.IP) string {
	parts := make([]string, 0, len(ips))
	for _, ip := range ips {
		parts = append(parts, ip.String())
	}
	// 保持稳定顺序（网卡枚举顺序在 Windows 上可能变化，不影响签名比较也行，这里简单排序）。
	for i := 0; i < len(parts); i++ {
		for j := i + 1; j < len(parts); j++ {
			if parts[j] < parts[i] {
				parts[i], parts[j] = parts[j], parts[i]
			}
		}
	}
	return strings.Join(parts, ",")
}

// locationHost 为来自 remote 的 SSDP 请求挑选同网段的网卡地址，保证 LOCATION 能被
// 手机访问（多网卡时不能总是用主网卡地址）。
func (d *dlnaService) locationHost(remote net.IP) string {
	if d.app == nil {
		return "127.0.0.1"
	}
	if remote != nil {
		if l := d.app.lanForIP(remote); l != nil && l.Address != "" {
			return l.Address
		}
		// 同机自测 / 某些系统把组播源地址带成请求方本机地址：直接返回对应网卡地址。
		for _, l := range d.app.activeLANs() {
			if l != nil && net.ParseIP(l.Address).Equal(remote.To4()) {
				return l.Address
			}
		}
	}
	if p := d.app.primaryLAN(); p != nil && p.Address != "" {
		return p.Address
	}
	return "127.0.0.1"
}

// start 启动 DLNA HTTP 服务 + SSDP 发现（默认随软件启动自动开启）。
func (d *dlnaService) start() error {
	d.mu.Lock()
	if d.on {
		d.mu.Unlock()
		return nil
	}
	addr := "0.0.0.0:0"
	if d.testPort > 0 {
		addr = fmt.Sprintf("127.0.0.1:%d", d.testPort)
	}
	ln, err := net.Listen("tcp4", addr)
	if err != nil {
		d.off = false
		d.errText = "DLNA 端口监听失败：" + err.Error()
		d.mu.Unlock()
		d.emit()
		return errors.New(d.errText)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	mux := http.NewServeMux()
	d.registerHTTP(mux)
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	stopCh := make(chan struct{})
	d.ln = ln
	d.srv = srv
	d.port = port
	d.on = true
	d.off = false
	d.errText = ""
	d.ssdpErr = ""
	d.lanSig = ""
	d.state = "stopped"
	d.uri, d.title, d.artist, d.album, d.mime, d.kind, d.metaRaw = "", "", "", "", "", "", ""
	d.posBase, d.posAt, d.duration = 0, time.Time{}, 0
	d.volume = 80
	d.muted = false
	d.seekSeq = 0
	d.seekPos = 0
	d.rev++
	d.updated = time.Now()
	d.stopCh = stopCh
	d.subs = map[string]*dlnaSubscription{}
	d.mu.Unlock()

	go func() { _ = srv.Serve(ln) }()
	if d.testPort == 0 {
		go d.ssdpLoop(stopCh)
	}
	d.emit()
	return nil
}

// stop 停止 DLNA 服务（保留 off 状态由调用方设置）；若正在播放会先清空媒体。
func (d *dlnaService) stop() {
	d.mu.Lock()
	if !d.on {
		d.mu.Unlock()
		return
	}
	stopCh := d.stopCh
	srv := d.srv
	d.on = false
	d.srv = nil
	d.ln = nil
	d.port = 0
	d.stopCh = nil
	d.errText = ""
	d.ssdpErr = ""
	d.lanSig = ""
	d.state = "stopped"
	d.uri, d.title, d.artist, d.album, d.mime, d.kind, d.metaRaw = "", "", "", "", "", "", ""
	d.posBase, d.posAt, d.duration = 0, time.Time{}, 0
	d.seekSeq = 0
	d.seekPos = 0
	d.rev++
	d.updated = time.Now()
	d.subs = map[string]*dlnaSubscription{}
	d.mu.Unlock()

	if stopCh != nil {
		close(stopCh) // ssdpLoop 收到后发送 byebye 并关闭套接字
	}
	if srv != nil {
		_ = srv.Close()
	}
	d.emit()
}

// stopForQuit 退出软件时静默关闭（不广播状态，不发 byebye 也没关系，手机端会超时丢弃）。
func (d *dlnaService) stopForQuit() {
	d.mu.Lock()
	on := d.on
	stopCh := d.stopCh
	srv := d.srv
	d.on = false
	d.mu.Unlock()
	if !on {
		return
	}
	if stopCh != nil {
		close(stopCh)
	}
	if srv != nil {
		_ = srv.Close()
	}
}

func (d *dlnaService) setOff(off bool) {
	d.mu.Lock()
	d.off = off
	d.mu.Unlock()
}

// identityChanged 在用户改设备名后，让手机列表里的 DLNA 名称立即更新。
func (d *dlnaService) identityChanged() {
	d.mu.Lock()
	on := d.on
	stopCh := d.stopCh
	ips := d.lanIPs()
	d.mu.Unlock()
	if on && stopCh != nil {
		d.sendByebye(ips)
		d.sendAlive(ips)
	}
	d.emit()
}

// ---- 状态快照 ----

func (d *dlnaService) positionLocked(now time.Time) float64 {
	pos := d.posBase
	if d.state == "playing" && !d.posAt.IsZero() {
		pos += now.Sub(d.posAt).Seconds()
	}
	if pos < 0 {
		pos = 0
	}
	if d.duration > 0 && pos > d.duration {
		pos = d.duration
	}
	return pos
}

func (d *dlnaService) info() map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	pos := d.positionLocked(now)
	out := map[string]any{
		"enabled":      !d.off,
		"running":      d.on,
		"friendlyName": d.friendlyName(),
		"port":         d.port,
		"error":        d.errText,
		"ssdpError":    d.ssdpErr,
		"ssdpOK":       d.on && d.ssdpErr == "",
		"state":        d.state,
		"uri":          d.uri,
		"title":        d.title,
		"artist":       d.artist,
		"album":        d.album,
		"mime":         d.mime,
		"kind":         d.kind,
		"position":     pos,
		"duration":     d.duration,
		"volume":       d.volume,
		"muted":        d.muted,
		"rev":          d.rev,
		"seekSeq":      d.seekSeq,
		"seekPos":      d.seekPos,
		"updated":      d.updated.UnixMilli(),
	}
	if d.uri == "" {
		out["state"] = "stopped"
		out["uri"] = ""
		out["title"] = ""
		out["artist"] = ""
		out["album"] = ""
		out["mime"] = ""
		out["kind"] = ""
		out["position"] = 0.0
		out["duration"] = 0.0
	} else if d.state == "stopped" {
		// 已收到媒体但还没 Play（或刚 Stop 前）：保留标题等信息，进度从 0 开始。
		out["position"] = 0.0
	}
	return out
}

// publish 把最新状态推给界面（SSE）并通知 GENA 订阅者。
func (d *dlnaService) emit() {
	if d == nil {
		return
	}
	snap := d.info()
	if d.app != nil && d.app.hub != nil {
		d.app.hub.publish("dlna", snap)
	}
	d.notifyEventing(snap)
}

// ---- HTTP 接口 ----

func (d *dlnaService) registerHTTP(mux *http.ServeMux) {
	mux.HandleFunc("/dlna/desc.xml", d.httpDesc)
	mux.HandleFunc("/dlna/icon.png", d.httpIcon)
	mux.HandleFunc("/dlna/avt/scpd.xml", dlnaStaticXML(dlnaAVTSCPD))
	mux.HandleFunc("/dlna/rc/scpd.xml", dlnaStaticXML(dlnaRCSPCD))
	mux.HandleFunc("/dlna/cms/scpd.xml", dlnaStaticXML(dlnaCMSCPD))
	mux.HandleFunc("/dlna/avt/control", func(w http.ResponseWriter, r *http.Request) { d.handleAVT(w, r) })
	mux.HandleFunc("/dlna/rc/control", func(w http.ResponseWriter, r *http.Request) { d.handleRC(w, r) })
	mux.HandleFunc("/dlna/cms/control", func(w http.ResponseWriter, r *http.Request) { d.handleCMS(w, r) })
	mux.HandleFunc("/dlna/avt/event", func(w http.ResponseWriter, r *http.Request) { d.handleEventing(w, r, dlnaAVT) })
	mux.HandleFunc("/dlna/rc/event", func(w http.ResponseWriter, r *http.Request) { d.handleEventing(w, r, dlnaRCS) })
}

func dlnaStaticXML(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "GET only", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", `text/xml; charset="utf-8"`)
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = io.WriteString(w, body)
	}
}

func (d *dlnaService) httpDesc(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", `text/xml; charset="utf-8"`)
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(d.deviceDescription())
}

func (d *dlnaService) httpIcon(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "max-age=3600")
	_, _ = w.Write(appIconPNG)
}

// dlnaRoutes 注册主界面使用的控制接口。
func (a *uiApp) dlnaRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/dlna", a.handleDLNASwitch)
	mux.HandleFunc("/api/dlna/control", a.handleDLNAControl)
	mux.HandleFunc("/api/dlna/sync", a.handleDLNASync)
}

func (a *uiApp) handleDLNASwitch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		On *bool `json:"on"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	if req.On == nil {
		writeAPIError(w, errors.New("缺少 on 参数"))
		return
	}
	d := a.dlna
	if *req.On {
		if err := d.start(); err != nil {
			writeAPIError(w, err)
			return
		}
	} else {
		d.stop()
		d.setOff(true)
	}
	cfg := loadConfig()
	cfg.DLNAOff = !*req.On
	if err := saveConfig(cfg); err != nil && a.c.debug {
		fmt.Println("[dlna] 保存开关失败:", err)
	}
	d.emit()
	writeAPIOK(w, map[string]any{"dlna": d.info()})
}

func (a *uiApp) handleDLNAControl(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Action string  `json:"action"`
		Value  float64 `json:"value"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	d := a.dlna
	if err := d.localControl(req.Action, req.Value); err != nil {
		writeAPIError(w, err)
		return
	}
	writeAPIOK(w, map[string]any{"dlna": d.info()})
}

func (a *uiApp) handleDLNASync(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Position *float64 `json:"position"`
		Duration *float64 `json:"duration"`
		State    string   `json:"state"`
		Volume   *int     `json:"volume"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	a.dlna.localSync(req.Position, req.Duration, req.State, req.Volume)
	writeAPIOK(w, map[string]any{})
}

// localControl 处理界面里播放器上的操作（停止、播放/暂停、音量、拖动进度）。
func (d *dlnaService) localControl(action string, value float64) error {
	d.mu.Lock()
	switch action {
	case "stop":
		if d.state == "stopped" && d.uri == "" {
			d.mu.Unlock()
			return nil
		}
		d.state = "stopped"
		d.uri, d.title, d.artist, d.album, d.mime, d.kind, d.metaRaw = "", "", "", "", "", "", ""
		d.posBase, d.posAt, d.duration = 0, time.Time{}, 0
		d.seekSeq = 0
	case "play":
		if d.uri == "" {
			d.mu.Unlock()
			return errors.New("还没有可以播放的投屏内容")
		}
		if d.state != "playing" {
			now := time.Now()
			if d.state == "stopped" {
				d.posBase = 0
			}
			d.state = "playing"
			d.posAt = now
		}
	case "pause":
		if d.uri == "" {
			d.mu.Unlock()
			return nil
		}
		if d.state == "playing" {
			d.posBase = d.positionLocked(time.Now())
			d.state = "paused"
			d.posAt = time.Now()
		}
	case "volume":
		d.volume = clampInt(int(value+0.5), 0, 100)
		if d.volume > 0 {
			d.muted = false
		}
	case "seek":
		if d.uri == "" {
			d.mu.Unlock()
			return nil
		}
		pos := value
		if pos < 0 {
			pos = 0
		}
		d.posBase = pos
		d.posAt = time.Now()
		d.seekSeq++
		d.seekPos = pos
	default:
		d.mu.Unlock()
		return errors.New("不支持的投屏控制操作")
	}
	d.rev++
	d.updated = time.Now()
	d.mu.Unlock()
	d.emit()
	return nil
}

// localSync 接收网页播放器的真实播放进度 / 时长 / 状态回写，让手机端
// GetPositionInfo / GetMediaInfo 看到准确进度。
func (d *dlnaService) localSync(pos, dur *float64, state string, vol *int) {
	changed := false
	d.mu.Lock()
	if d.uri == "" {
		d.mu.Unlock()
		return
	}
	now := time.Now()
	if pos != nil {
		p := *pos
		if p < 0 {
			p = 0
		}
		// 只有偏差超过 1 秒才回写，避免和播放器 timeupdate 抖动打架。
		if cur := d.positionLocked(now); p-cur > 1 || cur-p > 1 {
			d.posBase = p
			d.posAt = now
		}
	}
	if dur != nil && *dur > 0 && (*dur-d.duration > 0.5 || d.duration-*dur > 0.5) {
		d.duration = *dur
	}
	if state == "playing" || state == "paused" {
		if d.state != state {
			d.posBase = d.positionLocked(now)
			d.posAt = now
			d.state = state
			d.rev++
			changed = true
		}
	}
	if vol != nil {
		v := clampInt(*vol, 0, 100)
		if v != d.volume {
			d.volume = v
			d.rev++
			changed = true
		}
	}
	d.updated = now
	d.mu.Unlock()
	if changed {
		d.emit()
	}
}

// ---- SSDP ----

// ssdpLoop 在后台维持 SSDP 组播监听与周期公告；网卡变化（例如开了热点 / 切 Wi-Fi）
// 时自动重建组播成员，保证手机始终能在投屏列表看到这台设备。
func (d *dlnaService) ssdpLoop(stopCh chan struct{}) {
	var conn *net.UDPConn
	var sig string
	var readStop chan struct{}
	closeConn := func() {
		if readStop != nil {
			close(readStop)
			readStop = nil
		}
		if conn != nil {
			_ = conn.Close()
			conn = nil
		}
	}
	reopen := func(ips []net.IP) {
		closeConn()
		if len(ips) == 0 {
			d.setSSDPError("没有可用的局域网，手机暂时无法发现这台设备")
			return
		}
		conns, err := ssdpListen(ips)
		if err != nil {
			d.setSSDPError("SSDP 发现端口监听失败：" + err.Error())
			return
		}
		conn = conns[0]
		readStop = make(chan struct{})
		d.setSSDPError("")
		go d.ssdpReadLoop(conn, readStop)
		d.sendAlive(ips)
	}
	tick := time.NewTicker(25 * time.Second)
	defer tick.Stop()
	// 启动后连续发 3 轮公告，降低手机刚好在扫描间隙错过第一包的概率。
	quick := time.NewTimer(900 * time.Millisecond)
	defer quick.Stop()
	quick2 := time.NewTimer(2200 * time.Millisecond)
	defer quick2.Stop()
	aliveCount := 0
	for {
		ips := d.lanIPs()
		curSig := dlnaLANSignature(ips)
		if curSig != sig {
			if sig != "" {
				d.sendByebye(parseLANIPs(sig))
			}
			sig = curSig
			reopen(ips)
			aliveCount = 1
		}
		select {
		case <-stopCh:
			if conn != nil {
				d.sendByebye(d.lanIPs())
			}
			closeConn()
			return
		case <-quick.C:
			if aliveCount < 3 && conn != nil {
				d.sendAlive(ips)
				aliveCount++
			}
		case <-quick2.C:
			if aliveCount < 3 && conn != nil {
				d.sendAlive(ips)
				aliveCount++
			}
		case <-tick.C:
			if conn != nil {
				fresh := d.lanIPs()
				if dlnaLANSignature(fresh) == sig {
					d.sendAlive(fresh)
				}
			}
		}
	}
}

func parseLANIPs(sig string) []net.IP {
	if sig == "" {
		return nil
	}
	var out []net.IP
	for _, s := range strings.Split(sig, ",") {
		if ip := net.ParseIP(strings.TrimSpace(s)).To4(); ip != nil {
			out = append(out, ip)
		}
	}
	return out
}

func (d *dlnaService) setSSDPError(msg string) {
	d.mu.Lock()
	changed := d.ssdpErr != msg
	d.ssdpErr = msg
	d.mu.Unlock()
	if changed {
		d.emit()
	}
}

func (d *dlnaService) ssdpReadLoop(conn *net.UDPConn, stop chan struct{}) {
	buf := make([]byte, 8192)
	for {
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-stop:
				return
			default:
			}
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return
		}
		if src == nil || n <= 0 {
			continue
		}
		d.handleSSDPPacket(conn, buf[:n], src)
	}
}

func (d *dlnaService) handleSSDPPacket(conn *net.UDPConn, pkt []byte, src *net.UDPAddr) {
	text := string(pkt)
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if len(lines) == 0 {
		return
	}
	if !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(lines[0])), "M-SEARCH") {
		return
	}
	hdr := map[string]string{}
	for _, ln := range lines[1:] {
		if i := strings.Index(ln, ":"); i > 0 {
			hdr[strings.ToLower(strings.TrimSpace(ln[:i]))] = strings.TrimSpace(ln[i+1:])
		}
	}
	st := strings.TrimSpace(hdr["st"])
	if st == "" {
		return
	}
	targets := d.ssdpMatchTargets(st)
	if len(targets) == 0 {
		return
	}
	host := d.locationHost(src.IP)
	d.mu.Lock()
	port := d.port
	d.mu.Unlock()
	if port <= 0 {
		return
	}
	maxAge := dlnaSSDPMaxAge
	for _, t := range targets {
		resp := fmt.Sprintf("HTTP/1.1 200 OK\r\nCACHE-CONTROL: max-age=%d\r\nEXT:\r\nLOCATION: http://%s:%d/dlna/desc.xml\r\nSERVER: %s UPnP/1.0 Lumferry/%s\r\nST: %s\r\nUSN: %s\r\nBOOTID.UPNP.ORG: 1\r\nCONFIGID.UPNP.ORG: 1\r\n\r\n",
			maxAge, host, port, dlnaServerOS(), appVersion, t.st, t.usn)
		_, _ = conn.WriteToUDP([]byte(resp), src)
	}
}

func dlnaServerOS() string {
	return "Windows/10"
}

type ssdpTarget struct {
	st  string
	usn string
}

// ssdpMatchTargets 按 M-SEARCH 的 ST 返回需要回应的 (ST, USN) 列表。
func (d *dlnaService) ssdpMatchTargets(st string) []ssdpTarget {
	d.mu.Lock()
	uuid := d.uuid
	d.mu.Unlock()
	id := "uuid:" + uuid
	root := ssdpTarget{"upnp:rootdevice", id + "::upnp:rootdevice"}
	self := ssdpTarget{id, id}
	dev := ssdpTarget{dlnaDeviceType, id + "::" + dlnaDeviceType}
	svcs := []ssdpTarget{
		{dlnaAVT, id + "::" + dlnaAVT},
		{dlnaRCS, id + "::" + dlnaRCS},
		{dlnaCMS, id + "::" + dlnaCMS},
	}
	switch st {
	case "ssdp:all":
		out := []ssdpTarget{root, self, dev}
		return append(out, svcs...)
	case "upnp:rootdevice":
		return []ssdpTarget{root}
	case dlnaDeviceType:
		return []ssdpTarget{dev}
	case id:
		return []ssdpTarget{self}
	case dlnaAVT, dlnaRCS, dlnaCMS:
		for _, s := range svcs {
			if s.st == st {
				return []ssdpTarget{s}
			}
		}
	}
	return nil
}

func (d *dlnaService) ssdpNotifyMessage(st, usn, nts, host string, port int) string {
	if nts == "ssdp:byebye" {
		return fmt.Sprintf("NOTIFY * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nNT: %s\r\nNTS: ssdp:byebye\r\nUSN: %s\r\nBOOTID.UPNP.ORG: 1\r\nCONFIGID.UPNP.ORG: 1\r\n\r\n", st, usn)
	}
	return fmt.Sprintf("NOTIFY * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nCACHE-CONTROL: max-age=%d\r\nLOCATION: http://%s:%d/dlna/desc.xml\r\nNT: %s\r\nNTS: ssdp:alive\r\nSERVER: %s UPnP/1.0 Lumferry/%s\r\nUSN: %s\r\nBOOTID.UPNP.ORG: 1\r\nCONFIGID.UPNP.ORG: 1\r\n\r\n",
		dlnaSSDPMaxAge, host, port, st, dlnaServerOS(), appVersion, usn)
}

func (d *dlnaService) sendAnnounce(ips []net.IP, nts string) {
	d.mu.Lock()
	port := d.port
	uuid := d.uuid
	d.mu.Unlock()
	if port <= 0 {
		return
	}
	id := "uuid:" + uuid
	entries := []ssdpTarget{
		{"upnp:rootdevice", id + "::upnp:rootdevice"},
		{id, id},
		{dlnaDeviceType, id + "::" + dlnaDeviceType},
		{dlnaAVT, id + "::" + dlnaAVT},
		{dlnaRCS, id + "::" + dlnaRCS},
		{dlnaCMS, id + "::" + dlnaCMS},
	}
	for _, lan := range ips {
		host := lan.String()
		for _, e := range entries {
			msg := d.ssdpNotifyMessage(e.st, e.usn, nts, host, port)
			_ = ssdpSendMulticast(lan, []byte(msg))
		}
	}
}

func (d *dlnaService) sendAlive(ips []net.IP)  { d.sendAnnounce(ips, "ssdp:alive") }
func (d *dlnaService) sendByebye(ips []net.IP) { d.sendAnnounce(ips, "ssdp:byebye") }
