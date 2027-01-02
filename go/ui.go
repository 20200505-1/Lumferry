// SPDX-License-Identifier: GPL-3.0-only
//
// ui.go is the desktop shell of hwshare-go: a small localhost web console
// (the page is embedded from web/index.html) plus the JSON API it talks to.
// Running hwshare-go with no arguments starts it and opens the browser, so
// the tool behaves like a normal double-click application.

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// ---- data shared with the page ----

type uiDevice struct {
	Host     string   `json:"host"`
	Port     int      `json:"port"`
	Name     string   `json:"name"`
	Brand    string   `json:"brand"`
	Kind     string   `json:"kind"`
	Old      bool     `json:"old"`
	Version  string   `json:"version"`
	Mode     int      `json:"mode"`
	Caps     []uint32 `json:"caps,omitempty"`
	SMB      bool     `json:"smb,omitempty"`
	LastSeen int64    `json:"lastSeen"`

	// LocalSend 设备（source=localsend）：Host 为 "ls:<ip>:<port>"，IP 才是真实地址。
	// mDNS 嗅探设备（source=mdns）：Host 为 "mdns:<key>"，IP 才是真实地址。
	IP          string `json:"ip,omitempty"`
	Source      string `json:"source,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Protocol    string `json:"protocol,omitempty"`

	// 品牌识别结果（brand.go）：品牌 key 用于前端配色，BrandName 是中文名。
	// 华为分享 / LocalSend / mDNS / 蓝牙设备都会按名称统一补全。
	BrandKey  string `json:"brandKey,omitempty"`
	BrandName string `json:"brandName,omitempty"`
}

type uiTransfer struct {
	ID         string   `json:"id"`
	Dir        string   `json:"dir"`  // send | recv
	Kind       string   `json:"kind"` // lan | smb
	Peer       string   `json:"peer"`
	PeerName   string   `json:"peerName"`
	Count      int      `json:"count"`
	Total      uint64   `json:"total"`
	Done       uint64   `json:"done"`
	State      string   `json:"state"` // incoming|waiting_confirm|receiving|sending|done|declined|cancelled|failed
	Message    string   `json:"message"`
	Created    int64    `json:"created"`
	Updated    int64    `json:"updated"`
	Saved      []string `json:"saved,omitempty"`
	Cancelable bool     `json:"cancelable,omitempty"`
	AskID      string   `json:"askId,omitempty"`
	// Proto：这次传输依据的通道/方法（界面显示给用户看，如“华为分享直传”“闪传联盟 · LocalSend v2”）。
	Proto string `json:"proto,omitempty"`
	// Enc：该通道是否加密（网页互传=端到端加密；LocalSend=HTTPS/TLS；华为分享/SMB=设备原生明文协议）。
	Enc bool `json:"enc,omitempty"`
	// Speed：实时速度（字节/秒），传输结束后为本次平均速度；由 updateTransfer 按进度自动计算。
	Speed float64 `json:"speed,omitempty"`
	// EtaSec：预计剩余完成时间（秒），仅在传输进行中且速度有效时给出。
	EtaSec int `json:"etaSec,omitempty"`

	cancel func()

	// 速度计算的内部状态（不发给页面）
	lastDone  uint64
	lastTick  int64
	startTick int64

	// probeFail 标记“连接在收到文件清单前就失败/被忽略”的占位卡：同一台设备
	// 的重复失败只保留一张，避免手机反复重试时把 Dock 刷满（不发送给页面）。
	probeFail bool
}

type rxAsk struct {
	ID       string `json:"id"`
	Peer     string `json:"peer"`
	PeerName string `json:"peerName"`
	Count    int    `json:"count"`
	Total    uint64 `json:"total"`
}

type uiSMBCred struct {
	User string `json:"user"`
	Pass string `json:"pass"`
}

// ---- event hub (server-sent events) ----

type eventHub struct {
	mu       sync.Mutex
	clients  map[chan []byte]struct{}
	everHad  bool
	lastZero time.Time
}

func newEventHub() *eventHub {
	return &eventHub{clients: map[chan []byte]struct{}{}, lastZero: time.Now()}
}

func (h *eventHub) publish(typ string, data any) {
	msg, err := json.Marshal(map[string]any{"type": typ, "data": data})
	if err != nil {
		return
	}
	h.mu.Lock()
	for ch := range h.clients {
		select {
		case ch <- msg:
		default: // slow client: drop this update, the next state event catches up
		}
	}
	h.mu.Unlock()
}

func (h *eventHub) subscribe() chan []byte {
	ch := make(chan []byte, 64)
	h.mu.Lock()
	h.clients[ch] = struct{}{}
	h.everHad = true
	h.mu.Unlock()
	return ch
}

func (h *eventHub) unsubscribe(ch chan []byte) {
	h.mu.Lock()
	if _, ok := h.clients[ch]; ok {
		delete(h.clients, ch)
		if len(h.clients) == 0 {
			h.lastZero = time.Now()
		}
	}
	h.mu.Unlock()
}

func (h *eventHub) closeAll() {
	h.mu.Lock()
	for ch := range h.clients {
		delete(h.clients, ch)
		close(ch)
	}
	h.mu.Unlock()
}

func (h *eventHub) shouldExit(linger time.Duration) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.everHad && len(h.clients) == 0 && time.Since(h.lastZero) > linger
}

// ---- application state ----

type uiApp struct {
	c      commonFlags
	lanMu  sync.RWMutex // 保护 lan / lans（网卡变化时热更新）
	lan    *lanInfo     // 主网卡（界面显示 / 网页互传默认二维码 / LocalSend 证书）
	lans   []*lanInfo   // 本次运行启用的全部网卡（默认 = 所有在线私有 IPv4 网卡）
	me     *Identity
	hub    *eventHub
	linger time.Duration

	// 检查更新 / 增量更新状态（见 update.go）
	upd updateStore

	dirMu          sync.RWMutex
	recvDir        string
	defaultRecvDir string // 默认接收目录（“恢复默认保存位置”用）
	stagingDir     string

	ctx    context.Context
	cancel context.CancelFunc

	mu       sync.Mutex
	devices  map[string]*uiDevice
	xfers    map[string]*uiTransfer
	xorder   []string
	xseq     int
	scanning bool
	scanErr  string
	scanOff  bool // 雷达“扫描”开关关闭（用户主动停扫）
	scanKick chan struct{}

	// 旧款鸿蒙设备的 SMB1（“共享至电脑”）端口扫描结果：host -> 最近一次扫到的时间
	smbMu   sync.Mutex
	smbSeen map[string]int64
	smbKick chan struct{}

	// 设备名（设置里可改）与用户设置
	nameMu  sync.Mutex
	devName string
	cfg     appConfig

	// 蓝牙发现结果
	btMu sync.Mutex
	bt   btStatus

	// 桌面外壳（托盘/窗口）的退出回调；为 nil 时走默认 os.Exit 退出
	onQuit func()
	// 桌面外壳收到/解除传输确认时的回调（用于弹出全局置顶提醒）；浏览器模式为 nil
	onAskChange func(*rxAsk)

	// LAN receiver
	rxMu       sync.Mutex
	rxStarting bool
	rxRunning  bool
	rxLn       net.Listener
	rxAnn      *announcer
	rxPort     int
	rxStop     context.CancelFunc
	rxAuto     bool
	rxDir      string
	rxErr      string

	// pending receive confirmations
	askMu            sync.Mutex
	askSeq           int
	asks             map[string]chan bool
	askCur           *rxAsk // 当前等待确认的请求（供 /api/state 与全局置顶弹窗同步）
	askPopupExpected bool   // 桌面外壳：由独立的全局置顶提醒窗口负责确认
	askPopupConns    int    // 正在连接的全局提醒窗口 SSE 连接数（在线 > 0）

	// remembered SMB credentials (this process only)
	credMu sync.Mutex
	creds  map[string]uiSMBCred

	// 网页互传（内置局域网 HTTP 扫码页面）与 LocalSend 协议兼容服务
	ws *webShare
	ls *localSendService

	// 投屏（ADB + scrcpy 协议，自研客户端）、DLNA 媒体投屏与系统无线投屏（Miracast）
	mirror     *mirrorManager
	dlna       *dlnaService
	systemCast *systemCastManager

	// 局域网 mDNS 嗅探（识别小米澎湃互联 / 小米互联广播，见 mdns.go）
	mdns *mdnsWatcher

	// 临时专属通道（Windows 移动热点直连）
	hot *hotspotManager

	// 资源管理器右键「用光埠快传发送」的待发送队列
	pendingSend *pendingSendStore

	// 4 位一次性配对码 + 持久低功耗剪贴板同步
	pair *pairManager
	clip *clipSyncManager

	// 首页「拖设备到本机」统一协同编排（调试通道 / 自研无线显示 / 旧式共享）
	collab *collabManager
}

func newUIApp(c commonFlags, lan *lanInfo, me *Identity, recvDir, stagingDir string, linger time.Duration) *uiApp {
	ctx, cancel := context.WithCancel(context.Background())
	cfg := loadConfig()
	base := strings.TrimSpace(c.name)
	if base == "" {
		base = defaultName()
	}
	c.name = base
	devName := base
	if cfg.DeviceName != "" {
		devName = cfg.DeviceName
	}
	a := &uiApp{
		c: c, lan: lan, lans: []*lanInfo{lan}, me: me, hub: newEventHub(), linger: linger,
		recvDir: recvDir, defaultRecvDir: recvDir, stagingDir: stagingDir,
		ctx: ctx, cancel: cancel,
		devices: map[string]*uiDevice{}, xfers: map[string]*uiTransfer{},
		scanOff:  cfg.ScanOff,
		scanKick: make(chan struct{}, 1),
		smbSeen:  map[string]int64{},
		smbKick:  make(chan struct{}, 1),
		asks:     map[string]chan bool{}, creds: map[string]uiSMBCred{},
		devName: devName, cfg: cfg,
		bt: btStatus{Supported: runtime.GOOS == "windows"},
	}
	// 用户在设置里自定义过“保存位置”→ 启动时直接用它（不可用时退回默认目录）。
	if d := strings.TrimSpace(cfg.SaveDir); d != "" {
		if abs, err := filepath.Abs(d); err == nil && os.MkdirAll(abs, 0o755) == nil {
			a.recvDir = abs
		}
	}
	// 小米互联是可选内置插件：先清掉旧版本可能留下的独立开机自启项；
	// 插件未启用时不保留旧版释放出来的独立组件文件，也不启动任何后台进程。
	mihcCleanupLegacyAutostart()
	if !cfg.MiHCPluginOn {
		mihcRemoveExtracted()
	}
	a.ws = newWebShare(a)
	a.ls = newLocalSendService(a)
	a.mirror = newMirrorManager(a)
	a.dlna = newDLNAService(a)
	a.systemCast = newSystemCastManager(a)
	a.mdns = newMDNSWatcher(a)
	a.hot = newHotspotManager(a)
	a.pendingSend = &pendingSendStore{}
	a.clip = newClipSyncManager(a)
	a.pair = newPairManager(a)
	a.collab = newCollabManager(a)
	return a
}

// primaryLAN 返回当前主网卡（网卡热更新时可能变化）。
func (a *uiApp) primaryLAN() *lanInfo {
	a.lanMu.RLock()
	defer a.lanMu.RUnlock()
	if a.lan != nil {
		return a.lan
	}
	if len(a.lans) > 0 {
		return a.lans[0]
	}
	return nil
}

// activeLANs 返回本次运行启用的网卡列表（至少包含主网卡）。
func (a *uiApp) activeLANs() []*lanInfo {
	a.lanMu.RLock()
	defer a.lanMu.RUnlock()
	if len(a.lans) > 0 {
		return append([]*lanInfo(nil), a.lans...)
	}
	if a.lan != nil {
		return []*lanInfo{a.lan}
	}
	return nil
}

// netsPayload 列出本次运行启用的所有网卡（供界面提示“当前网络”）。
func (a *uiApp) netsPayload() []map[string]any {
	lans := a.activeLANs()
	out := make([]map[string]any, 0, len(lans))
	for _, l := range lans {
		if l == nil {
			continue
		}
		out = append(out, map[string]any{"name": l.Name, "address": l.Address, "prefix": l.Prefix})
	}
	return out
}

// lanForIP 返回 ip 所属的已启用网卡；不属于任何已启用网段时返回 nil。
func (a *uiApp) lanForIP(ip net.IP) *lanInfo {
	lans := a.activeLANs()
	if l := lanForIP(lans, ip); l != nil {
		return l
	}
	if p := a.primaryLAN(); p != nil && p.admits(ip) {
		return p
	}
	return nil
}

// onLocalSegment 判断 ip 是否落在任一已启用网卡的子网内（含本机地址）。
func (a *uiApp) onLocalSegment(ip net.IP) bool {
	lans := a.activeLANs()
	if onLANSegment(lans, ip) {
		return true
	}
	if p := a.primaryLAN(); p != nil && p.Network != nil && p.Network.Contains(ip.To4()) {
		return true
	}
	return false
}

func (a *uiApp) run() {
	// Start as a discoverable receiver right away: Huawei phones only list a
	// device that advertises as a receiver (mode 10); a PC that only sends
	// mode-1 search probes stays invisible in the phone's Huawei Share sheet.
	// Starting the receiver before the scan loop also avoids both fighting for
	// UDP 5684 at launch. Failure (e.g. the port is taken by another program)
	// is non-fatal: the UI still opens, shows the error and falls back to scan.
	if err := a.startReceive(false, ""); err != nil && a.c.debug {
		fmt.Fprintln(os.Stderr, "[ui] 自动开启接收端失败:", err)
	}
	// 网页互传（手机 / 苹果设备浏览器扫码即传）与 LocalSend 协议兼容服务默认开启。
	if !a.ws.isOff() {
		if err := a.startWebShare(); err != nil && a.c.debug {
			fmt.Fprintln(os.Stderr, "[ui] 启动网页互传失败:", err)
		}
	}
	if !a.ls.isOff() {
		if err := a.startLocalSend(); err != nil && a.c.debug {
			fmt.Fprintln(os.Stderr, "[ui] 启动 LocalSend 兼容服务失败:", err)
		}
	}
	// DLNA 媒体投屏接收（华为视频 / 图库 / 音乐等 App 的投屏按钮）：默认随软件开启。
	if a.dlna != nil && !a.dlna.isOff() {
		if err := a.dlna.start(); err != nil && a.c.debug {
			fmt.Fprintln(os.Stderr, "[ui] 启动 DLNA 投屏接收失败:", err)
		}
	}
	// mDNS 嗅探：只听不发文件，用于识别附近的小米（澎湃互联）等品牌设备。
	if a.mdns != nil {
		a.mdns.start()
	}
	go a.discoveryLoop()
	go a.smbDiscoveryLoop()
	go a.lanWatchLoop()
	go a.idleJanitor()
	if a.clip != nil {
		a.clip.start()
	}
	if a.pair != nil {
		go a.pair.startJanitor()
	}
	// 上次异常退出留下的“光埠快传”临时热点：启动后异步清理，不动用户自己的热点。
	if hotspotPlatformSupported() {
		go func() { _ = hotspotPlatformCleanup() }()
	}
}

// lanWatchLoop 持续观察在线网卡：笔记本从有线切到家里 Wi-Fi、或 Wi-Fi
// 掉线后重新连上时，不需要重启软件——自动把新网卡加入广播/探测，并同步
// 界面的本机地址与网页互传链接（设置里手动锁定了单张网卡时不做热切换）。
func (a *uiApp) lanWatchLoop() {
	t := time.NewTicker(4 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-t.C:
			if a.refreshLANs() {
				a.kickScan()
				a.kickSMB()
			}
		}
	}
}

// refreshLANs 重新枚举在线私有 IPv4 网卡；有变化时更新主网卡/网卡列表，
// 通知接收端广播换到新网卡，并推送最新状态给界面。
func (a *uiApp) refreshLANs() bool {
	if a.c.address != "" || strings.TrimSpace(loadConfig().LANAddress) != "" {
		return false // 用户通过参数或设置固定了单张网卡
	}
	all := collectLANs()
	// 热点关闭后 Windows 可能把 192.168.137.1 留在虚拟网卡上一小段时间甚至直到重启；
	// 专属通道没开时不要把它当成可用局域网，避免设置页/雷达/网页入口出现幽灵网卡。
	if a.hot == nil || !a.hot.active() {
		all = autoLANs()
	}
	if len(all) == 0 {
		return false
	}
	primary := detectLANFrom(all, outboundIPv4())
	if primary == nil {
		primary = all[0]
	}
	out := []*lanInfo{primary}
	for _, l := range all {
		if l.Address != primary.Address {
			out = append(out, l)
		}
	}

	a.lanMu.Lock()
	old := a.lans
	oldPrimary := a.lan
	changed := len(old) != len(out)
	if !changed && oldPrimary != nil && oldPrimary.Address != primary.Address {
		changed = true
	}
	if !changed {
		have := make(map[string]bool, len(old))
		for _, l := range old {
			if l != nil {
				have[fmt.Sprintf("%s/%d", l.Address, l.Prefix)] = true
			}
		}
		for _, l := range out {
			if !have[fmt.Sprintf("%s/%d", l.Address, l.Prefix)] {
				changed = true
				break
			}
		}
	}
	if changed {
		a.lan = primary
		a.lans = out
	}
	a.lanMu.Unlock()
	if !changed {
		return false
	}
	if ann := a.runningAnnouncer(); ann != nil {
		ann.setLANs(out)
	}
	a.refreshWebShareLinks()
	a.hub.publish("state", a.statePayload())
	return true
}

// smbDiscoveryLoop 定期在局域网里找“共享至电脑”（SMB1 over TCP 445）的旧款
// 鸿蒙设备。HarmonyOS 2/3/4 的旧设备在新 LAN 协议里没有接收端口，只打开了
// 共享至电脑时也不会一直回应 UDP 探测；TCP 445 的 SMB1 协商才是它们的固定入口。
func (a *uiApp) smbDiscoveryLoop() {
	sweep := func() {
		if !a.scanEnabled() {
			return
		}
		ctx, cancel := context.WithTimeout(a.ctx, 8*time.Second)
		seenHost := map[string]bool{}
		var hosts []string
		for _, l := range a.activeLANs() {
			for _, h := range scanSMB1Hosts(ctx, l) {
				if !seenHost[h] {
					seenHost[h] = true
					hosts = append(hosts, h)
				}
			}
		}
		cancel()
		if a.ctx.Err() != nil || !a.scanEnabled() {
			return
		}
		now := time.Now().UnixMilli()
		next := make(map[string]int64, len(hosts))
		for _, h := range hosts {
			next[h] = now
		}
		a.smbMu.Lock()
		changed := len(a.smbSeen) != len(next)
		if !changed {
			for h := range next {
				if _, ok := a.smbSeen[h]; !ok {
					changed = true
					break
				}
			}
		}
		a.smbSeen = next
		a.smbMu.Unlock()
		if changed {
			a.publishDevices()
		}
	}
	sweep()
	// 性能：SMB1 探测会对每张网卡的 /24 逐个连 445 端口（3 张网卡 ≈ 760 次连接），
	// 旧款鸿蒙设备“共享至电脑”状态变化很慢，没必要 25 秒扫一轮——降到 2 分钟一次。
	t := time.NewTicker(120 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-t.C:
			sweep()
		case <-a.smbKick:
			sweep()
		}
	}
}

func (a *uiApp) kickSMB() {
	select {
	case a.smbKick <- struct{}{}:
	default:
	}
}

func (a *uiApp) shutdown() {
	if a.collab != nil {
		a.collab.shutdown()
	}
	if a.pair != nil {
		a.pair.stopForQuit()
	}
	if a.clip != nil {
		a.clip.stop()
	}
	if a.hot != nil {
		a.hot.stopForQuit()
	}
	if a.mirror != nil {
		a.mirror.shutdown()
	}
	if a.dlna != nil {
		a.dlna.stopForQuit()
	}
	if a.systemCast != nil {
		a.systemCast.stopForQuit()
	}
	if a.mdns != nil {
		a.mdns.close()
	}
	a.cancel()
	a.stopReceiveQuiet()
	a.stopWebShare(false)
	a.stopLocalSend(false)
	a.hub.closeAll()
}

func (a *uiApp) idleJanitor() {
	if a.linger <= 0 {
		return
	}
	t := time.NewTicker(20 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-t.C:
			if a.hub.shouldExit(a.linger) {
				a.shutdown()
				os.Exit(0)
			}
		}
	}
}

// ---- devices ----

// mergePeers folds freshly seen discovery records into the visible device table.
func (a *uiApp) mergePeers(peers []*peer) bool {
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.scanOff {
		return false
	}
	changed := false
	for _, p := range peers {
		seen := now.UnixMilli()
		if !p.LastSeen.IsZero() {
			seen = p.LastSeen.UnixMilli()
		}
		// A device that is only searching (mode 1) and has neither a direct
		// port nor an old-style hicom version is not something we can use.
		if p.Port == 0 && p.Mode == 1 && p.Version == "" {
			continue
		}
		d, ok := a.devices[p.Host]
		if !ok {
			d = &uiDevice{Host: p.Host}
			a.devices[p.Host] = d
			changed = true
		}
		if d.Name != p.Name || d.Port != p.Port || d.Old != p.Old || d.Mode != p.Mode ||
			d.Version != p.Version || d.Kind != p.Kind || d.Brand != p.Brand || len(d.Caps) != len(p.Caps) {
			changed = true
		}
		*d = uiDevice{
			Host: p.Host, Port: p.Port, Name: p.Name, Brand: p.Brand, Kind: p.Kind,
			Old: p.Old, Version: p.Version, Mode: p.Mode, Caps: p.Caps, LastSeen: seen,
		}
	}
	for host, d := range a.devices {
		if now.UnixMilli()-d.LastSeen > 120_000 {
			delete(a.devices, host)
			changed = true
		}
	}
	return changed
}

// snapshotDevices returns devices heard from in the last 25 seconds, plus any
// host found by the SMB1 ("共享至电脑") sweep in the last minute — old HarmonyOS
// 2/3/4 devices that stay reachable over SMB even when they no longer answer
// Huawei Share's UDP probes.
func (a *uiApp) snapshotDevices() []uiDevice {
	now := time.Now().UnixMilli()
	a.smbMu.Lock()
	smb := make(map[string]int64, len(a.smbSeen))
	for h, ts := range a.smbSeen {
		if now-ts <= 60_000 {
			smb[h] = ts
		}
	}
	a.smbMu.Unlock()

	a.mu.Lock()
	out := make([]uiDevice, 0, len(a.devices)+len(smb))
	seen := make(map[string]bool, len(a.devices))
	scanOff := a.scanOff
	for _, d := range a.devices {
		if now-d.LastSeen <= 25_000 {
			cp := *d
			cp.Caps = append([]uint32(nil), d.Caps...)
			if _, ok := smb[d.Host]; ok {
				cp.SMB = true
			}
			out = append(out, cp)
			seen[d.Host] = true
		}
	}
	a.mu.Unlock()
	for h, ts := range smb {
		if seen[h] {
			continue
		}
		out = append(out, uiDevice{
			Host: h, Name: "共享至电脑设备", Old: true, Version: "SMB1", SMB: true, LastSeen: ts,
		})
	}
	// LocalSend 兼容服务发现的设备（闪传联盟）一并上雷达；扫描开关关闭时隐藏。
	if a.ls != nil && !scanOff {
		out = append(out, a.ls.deviceSnapshots()...)
	}
	// mDNS 嗅探到的品牌设备（如小米澎湃互联）：与已发现的同 IP 设备去重后上雷达。
	if a.mdns != nil && !scanOff {
		knownIP := map[string]bool{}
		for _, d := range out {
			if d.IP != "" {
				knownIP[d.IP] = true
			} else if net.ParseIP(d.Host) != nil {
				knownIP[d.Host] = true
			}
		}
		for _, d := range a.mdns.snapshot() {
			if d.IP != "" && knownIP[d.IP] {
				continue
			}
			out = append(out, d)
		}
	}
	// 过滤本机自身：多网卡/热点/虚拟网卡上的本机地址发来的设备条目（含本软件
	// 自己的回环公告、同机其它 LocalSend 兼容程序、本机 SMB/mDNS 回环）都不是
	// “附近设备”。回环地址保留给单元测试模拟远端。
	if local := localHostIPSet(); len(local) > 0 {
		kept := out[:0]
		for _, d := range out {
			if ip := uiDeviceIP(d); ip != nil && local[ip.String()] {
				continue
			}
			kept = append(kept, d)
		}
		out = kept
	}
	// 统一补全品牌识别（华为分享 peer / LocalSend / mDNS 都走这里）。
	for i := range out {
		if out[i].BrandKey == "" && out[i].BrandName == "" {
			if k, n := detectBrand(out[i].Name, out[i].Brand); k != "" {
				out[i].BrandKey, out[i].BrandName = k, n
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Old != out[j].Old {
			return !out[i].Old
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Host < out[j].Host
	})
	return out
}

func (a *uiApp) publishDevices() {
	a.hub.publish("devices", a.snapshotDevices())
}

func (a *uiApp) deviceName(host string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if d, ok := a.devices[host]; ok && d.Name != "" {
		return d.Name
	}
	return host
}

func (a *uiApp) devicePort(host string, want int) int {
	if want > 0 {
		return want
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if d, ok := a.devices[host]; ok {
		return d.Port
	}
	return 0
}

func (a *uiApp) isScanning() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.scanning
}

// scanEnabled 返回雷达“扫描附近设备”开关是否打开（默认打开）。
func (a *uiApp) scanEnabled() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return !a.scanOff
}

// setScanEnabled 拨动雷达扫描开关。关闭时会清空已发现设备并停止主动探测；
// 接收端（UDP 5684 广播）保持原状，手机上仍能把文件发到本机。
func (a *uiApp) setScanEnabled(on bool) {
	a.mu.Lock()
	changed := a.scanOff == on
	if changed {
		a.scanOff = !on
	}
	if !on {
		a.devices = map[string]*uiDevice{}
		a.scanning = false
		a.scanErr = ""
	}
	a.mu.Unlock()
	if !on {
		a.smbMu.Lock()
		a.smbSeen = map[string]int64{}
		a.smbMu.Unlock()
	}
	if changed {
		configMu.Lock()
		cfg := loadConfigLocked()
		cfg.ScanOff = !on
		_ = saveConfigLocked(cfg)
		configMu.Unlock()
		a.hub.publish("scanSwitch", map[string]any{"scanEnabled": on})
		a.hub.publish("scan", map[string]any{"scanning": false, "error": ""})
		a.publishDevices()
	}
	a.kickScan()
	a.kickSMB()
}

func (a *uiApp) setScanning(on bool, errText string) {
	a.mu.Lock()
	changed := a.scanning != on || a.scanErr != errText
	a.scanning = on
	a.scanErr = errText
	a.mu.Unlock()
	if changed {
		a.hub.publish("scan", map[string]any{"scanning": on, "error": errText})
	}
}

func (a *uiApp) kickScan() {
	select {
	case a.scanKick <- struct{}{}:
	default:
	}
}

func (a *uiApp) runningAnnouncer() *announcer {
	a.rxMu.Lock()
	defer a.rxMu.Unlock()
	return a.rxAnn
}

func (a *uiApp) receiveBusy() bool {
	a.rxMu.Lock()
	defer a.rxMu.Unlock()
	return a.rxRunning || a.rxStarting
}

// discoveryLoop keeps the device list fresh. scanLAN and the receiver's
// announcer both need UDP 5684, so while the receiver is on we read its
// announcer.peers (fed by the announcements phones broadcast) instead.
func (a *uiApp) discoveryLoop() {
	ctx := a.ctx
	for {
		if ctx.Err() != nil {
			return
		}
		if !a.scanEnabled() {
			// 扫描开关关闭：不探测、不合并接收端 announcer 的缓存设备，只等开关或退出。
			a.setScanning(false, "")
			select {
			case <-ctx.Done():
				return
			case <-a.scanKick:
			case <-time.After(1500 * time.Millisecond):
			}
			continue
		}
		if a.receiveBusy() {
			if ann := a.runningAnnouncer(); ann != nil {
				a.mergePeers(ann.peersList())
				a.setScanning(false, "")
				a.publishDevices()
			}
			select {
			case <-ctx.Done():
				return
			case <-a.scanKick:
			case <-time.After(1500 * time.Millisecond):
			}
			continue
		}
		a.setScanning(true, "")
		sctx, scancel := context.WithTimeout(ctx, 6*time.Second)
		_, err := scanLAN(sctx, a.activeLANs(), a.localName(), 4.5, a.c.debug, func(p *peer) bool {
			if a.mergePeers([]*peer{p}) {
				a.publishDevices()
			}
			return false
		})
		scancel()
		errText := ""
		if err != nil && ctx.Err() == nil {
			errText = err.Error()
		}
		a.setScanning(false, errText)
		a.publishDevices()
		if errText != "" && a.c.debug {
			fmt.Fprintln(os.Stderr, "[ui] scan:", errText)
		}
		select {
		case <-ctx.Done():
			return
		case <-a.scanKick:
		case <-time.After(2500 * time.Millisecond):
		}
	}
}

// ---- 保存目录（可在设置里自定义） ----

// recvDirPath 返回当前“收到的文件保存位置”（并发安全）。
func (a *uiApp) recvDirPath() string {
	a.dirMu.RLock()
	defer a.dirMu.RUnlock()
	return a.recvDir
}

func (a *uiApp) setRecvDir(dir string) {
	a.dirMu.Lock()
	a.recvDir = dir
	a.dirMu.Unlock()
}

// ---- transfers ----

// transferActiveState 判断传输是否仍在进行（与前端 activeState 保持一致）。
func transferActiveState(state string) bool {
	switch state {
	case "incoming", "waiting_confirm", "receiving", "sending":
		return true
	}
	return false
}

func (a *uiApp) addTransfer(t *uiTransfer) *uiTransfer {
	now := time.Now().UnixMilli()
	a.mu.Lock()
	a.xseq++
	t.ID = fmt.Sprintf("t%d", a.xseq)
	t.Created = now
	t.Updated = now
	t.lastDone = t.Done
	t.lastTick = now
	if t.Done > 0 {
		t.startTick = now
	}
	a.xfers[t.ID] = t
	a.xorder = append(a.xorder, t.ID)
	cp := *t
	a.mu.Unlock()
	a.hub.publish("transfer", cp)
	return t
}

// updateTransfer 修改一条传输记录并推送给界面；同时按 Done 的增量自动计算
// 实时速度（指数平滑），结束时换算成本次平均速度。
func (a *uiApp) updateTransfer(id string, fn func(t *uiTransfer)) {
	now := time.Now().UnixMilli()
	a.mu.Lock()
	t, ok := a.xfers[id]
	if !ok {
		a.mu.Unlock()
		return
	}
	prevDone, prevTick, prevState := t.lastDone, t.lastTick, t.State
	fn(t)
	nowActive := transferActiveState(t.State)
	wasActive := transferActiveState(prevState)
	if nowActive {
		if t.Done > prevDone && t.Done > 0 {
			if t.startTick == 0 {
				t.startTick = prevTick
			}
			if dt := now - prevTick; dt >= 60 {
				inst := float64(t.Done-prevDone) * 1000 / float64(dt)
				if t.Speed <= 0 {
					t.Speed = inst
				} else {
					t.Speed = t.Speed*0.6 + inst*0.4
				}
			}
			t.lastDone = t.Done
			t.lastTick = now
		}
		if (t.State == "receiving" || t.State == "sending") && t.Total > t.Done && t.Speed > 0 {
			t.EtaSec = int(math.Ceil(float64(t.Total-t.Done) / t.Speed))
			if t.EtaSec < 1 {
				t.EtaSec = 1
			}
		} else {
			t.EtaSec = 0
		}
	} else {
		if t.Done > prevDone && t.startTick == 0 {
			t.startTick = prevTick
		}
		if (wasActive || t.Done > prevDone) && t.State == "done" && t.Done > 0 && t.startTick > 0 && now > t.startTick {
			// 传输完成：速度改为本次平均速度（字节/秒）
			t.Speed = float64(t.Done) * 1000 / float64(now-t.startTick)
		} else if t.State != "done" {
			t.Speed = 0
		}
		t.EtaSec = 0
		t.lastDone = t.Done
		t.lastTick = now
	}
	t.Updated = now
	cp := *t
	a.mu.Unlock()
	a.hub.publish("transfer", cp)
}

func (a *uiApp) snapshotTransfers() []uiTransfer {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]uiTransfer, 0, len(a.xorder))
	for _, id := range a.xorder {
		if t, ok := a.xfers[id]; ok {
			out = append(out, *t)
		}
	}
	return out
}

func (a *uiApp) cancelTransfer(id string) {
	a.mu.Lock()
	t := a.xfers[id]
	a.mu.Unlock()
	if t != nil && t.cancel != nil {
		t.cancel()
	}
	if t != nil && t.AskID != "" {
		a.answerAsk(t.AskID, false)
	}
}

func (a *uiApp) clearFinishedTransfers() {
	a.mu.Lock()
	kept := a.xorder[:0]
	for _, id := range a.xorder {
		t := a.xfers[id]
		if t == nil {
			continue
		}
		if t.Cancelable || t.AskID != "" {
			kept = append(kept, id)
			continue
		}
		delete(a.xfers, id)
	}
	a.xorder = kept
	list := make([]uiTransfer, 0, len(kept))
	for _, id := range kept {
		list = append(list, *a.xfers[id])
	}
	a.mu.Unlock()
	a.hub.publish("transfers", list)
}

// ---- receive confirmation bookkeeping ----

func (a *uiApp) newAsk() string {
	a.askMu.Lock()
	defer a.askMu.Unlock()
	a.askSeq++
	id := fmt.Sprintf("ask%d", a.askSeq)
	a.asks[id] = make(chan bool, 1)
	return id
}

// finishAsk 收尾一次确认，只清理等待通道，不直接改动 askCur。
func (a *uiApp) finishAsk(id string) {
	a.askMu.Lock()
	delete(a.asks, id)
	a.askMu.Unlock()
}

// currentAsk 返回当前等待确认的传输请求（没有则为 nil），供状态接口与弹窗初始化。
func (a *uiApp) currentAsk() *rxAsk {
	a.askMu.Lock()
	defer a.askMu.Unlock()
	if a.askCur == nil {
		return nil
	}
	cp := *a.askCur
	return &cp
}

// setAskPopupExpected 标记当前桌面外壳会为确认请求拉起全局置顶提醒窗口。
// 主窗口据此隐藏重复的确认弹窗，只在提醒窗口没起来/被意外关闭时回退显示。
func (a *uiApp) setAskPopupExpected(v bool) {
	a.askMu.Lock()
	if a.askPopupExpected == v {
		a.askMu.Unlock()
		return
	}
	a.askPopupExpected = v
	a.askMu.Unlock()
	a.publishAskSurface()
}

// askPopupStatus 返回（是否由桌面提醒接管，提醒窗口当前是否在线）。
func (a *uiApp) askPopupStatus() (expected, online bool) {
	a.askMu.Lock()
	defer a.askMu.Unlock()
	return a.askPopupExpected, a.askPopupConns > 0
}

// askPopupConn 记录全局提醒页面 SSE 连接的建立/断开，并在在线状态变化时通知主界面。
func (a *uiApp) askPopupConn(delta int) {
	a.askMu.Lock()
	before := a.askPopupConns > 0
	a.askPopupConns += delta
	if a.askPopupConns < 0 {
		a.askPopupConns = 0
	}
	after := a.askPopupConns > 0
	a.askMu.Unlock()
	if before != after {
		a.publishAskSurface()
	}
}

func (a *uiApp) publishAskSurface() {
	expected, online := a.askPopupStatus()
	a.hub.publish("askSurface", map[string]any{"askPopupExpected": expected, "askPopupOnline": online})
}

// showAsk 发布一条新的确认请求，并通知桌面外壳弹出全局置顶提醒。
func (a *uiApp) showAsk(q *rxAsk) {
	if q == nil {
		return
	}
	a.askMu.Lock()
	a.askCur = q
	a.askMu.Unlock()
	a.hub.publish("ask", q)
	if a.onAskChange != nil {
		go a.onAskChange(q)
	}
}

// clearAsk 仅在当前请求就是 id 对应那条时清空，避免并发请求互相误清。
func (a *uiApp) clearAsk(id string) {
	a.askMu.Lock()
	if a.askCur == nil || (id != "" && a.askCur.ID != id) {
		a.askMu.Unlock()
		return
	}
	a.askCur = nil
	a.askMu.Unlock()
	a.hub.publish("ask", nil)
	if a.onAskChange != nil {
		go a.onAskChange(nil)
	}
}

// clearAskAll 停止接收时清空所有待确认请求并通知界面与弹窗。
func (a *uiApp) clearAskAll() {
	a.askMu.Lock()
	a.askCur = nil
	a.askMu.Unlock()
	a.hub.publish("ask", nil)
	if a.onAskChange != nil {
		go a.onAskChange(nil)
	}
}

// answerAsk resolves a pending confirmation; declines must arrive even when
// the waiting select already returned via ctx (buffered channel drops safely).
func (a *uiApp) answerAsk(id string, accept bool) bool {
	a.askMu.Lock()
	ch, ok := a.asks[id]
	a.askMu.Unlock()
	if !ok {
		return false
	}
	select {
	case ch <- accept:
	default:
	}
	return true
}

// ---- LAN receiver ----

func (a *uiApp) rxInfoLocked() map[string]any {
	return map[string]any{
		"running": a.rxRunning, "starting": a.rxStarting, "port": a.rxPort,
		"autoAccept": a.rxAuto, "dir": a.rxDir, "error": a.rxErr,
	}
}

func (a *uiApp) publishRx() {
	a.rxMu.Lock()
	info := a.rxInfoLocked()
	a.rxMu.Unlock()
	a.hub.publish("receive", info)
}

func (a *uiApp) autoAccept() bool {
	a.rxMu.Lock()
	defer a.rxMu.Unlock()
	return a.rxAuto
}

func (a *uiApp) startReceive(autoAccept bool, dir string) error {
	a.rxMu.Lock()
	if a.rxStarting {
		a.rxMu.Unlock()
		return errors.New("接收端正在启动，请稍候")
	}
	if dir != "" {
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
		a.rxDir = dir
	}
	a.rxAuto = autoAccept
	if a.rxRunning {
		info := a.rxInfoLocked()
		a.rxMu.Unlock()
		a.hub.publish("receive", info)
		return nil
	}
	a.rxStarting = true
	folder := a.rxDir
	if folder == "" {
		folder = a.recvDir
	}
	a.rxMu.Unlock()

	ctx, cancel := context.WithCancel(a.ctx)
	var (
		ln   net.Listener
		ann  *announcer
		port int
		gerr error
	)
	defer func() {
		if gerr != nil {
			cancel()
		}
	}()
	if err := os.MkdirAll(folder, 0o755); err != nil {
		gerr = fmt.Errorf("无法创建接收目录 %s: %v", folder, err)
	} else if ln, gerr = listenTCP(""); gerr != nil { // 0.0.0.0：所有已启用网段都能连进来
		gerr = fmt.Errorf("监听 TCP %d–%d 失败: %v", rxPortStart, rxPortEnd, gerr)
	} else {
		port = ln.Addr().(*net.TCPAddr).Port
		// A scan may be holding UDP 5684 for a few more seconds; wait it out.
		for attempt := 0; ; attempt++ {
			ann, gerr = startAnnouncer(a.activeLANs(), a.localName(), port, a.me.udid(), a.c.debug)
			if gerr == nil || (!a.isScanning() && attempt > 2) || attempt >= 30 {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		if gerr != nil {
			_ = ln.Close()
			gerr = fmt.Errorf("广播失败: %v", gerr)
		}
	}

	a.rxMu.Lock()
	a.rxStarting = false
	if gerr != nil {
		a.rxErr = gerr.Error()
		info := a.rxInfoLocked()
		a.rxMu.Unlock()
		a.hub.publish("receive", info)
		return gerr
	}
	a.rxRunning = true
	a.rxLn = ln
	a.rxAnn = ann
	a.rxPort = port
	a.rxStop = cancel
	a.rxDir = folder
	a.rxErr = ""
	info := a.rxInfoLocked()
	a.rxMu.Unlock()

	go a.rxAcceptLoop(ctx, ln, ann, folder)
	go func() {
		<-ctx.Done()
		_ = ln.Close()
		ann.stop()
	}()
	a.hub.publish("receive", info)
	a.kickScan() // pick up the announcer's peer feed right away
	return nil
}

func (a *uiApp) stopReceiveQuiet() {
	a.rxMu.Lock()
	stop := a.rxStop
	if a.rxRunning {
		a.rxRunning = false
		a.rxStop = nil
		a.rxLn = nil
		a.rxAnn = nil
		a.rxPort = 0
	}
	a.rxMu.Unlock()
	if stop != nil {
		stop()
	}
}

func (a *uiApp) stopReceive() {
	a.stopReceiveQuiet()
	// drop any pending confirmation dialog
	a.askMu.Lock()
	ids := make([]string, 0, len(a.asks))
	for id := range a.asks {
		ids = append(ids, id)
	}
	a.askMu.Unlock()
	for _, id := range ids {
		a.answerAsk(id, false)
	}
	a.clearAskAll()
	a.publishRx()
	a.kickScan()
}

func (a *uiApp) rxAcceptLoop(ctx context.Context, ln net.Listener, ann *announcer, folder string) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		tc, ok := conn.(*net.TCPConn)
		if !ok {
			_ = conn.Close()
			continue
		}
		host, _, _ := net.SplitHostPort(tc.RemoteAddr().String())
		pl := a.lanForIP(net.ParseIP(host))
		if pl == nil {
			_ = tc.Close()
			continue
		}
		go a.handleIncoming(ctx, tc, host, ann, folder, pl.Address)
	}
}

// recvHandshakeErrText 把“还没走到文件清单就失败”的握手错误翻成用户能看懂的话。
func recvHandshakeErrText(err error) string {
	s := err.Error()
	switch {
	case strings.Contains(s, "unsupported session"):
		return "对方的连接请求与当前协议不兼容，已忽略这次尝试"
	case strings.Contains(s, "timeout") || strings.Contains(s, "deadline"):
		return "对方没有完成握手（等待超时）"
	case strings.Contains(s, "EOF") || strings.Contains(s, "reset") || strings.Contains(s, "forcibly closed"):
		return "对方在握手时断开了连接"
	}
	return "连接握手失败：" + s
}

// noteRecvHandshakeFailure 记录一次没完成的接收握手：同一台设备只留一张提示卡，
// 重复失败只静默刷新时间，不新增记录、不反复推送（手机一秒重试一次也不会刷屏）。
func (a *uiApp) noteRecvHandshakeFailure(host, sender, msg string) {
	now := time.Now().UnixMilli()
	a.mu.Lock()
	for _, id := range a.xorder {
		x := a.xfers[id]
		if x == nil || !x.probeFail || x.Peer != host || x.State != "failed" {
			continue
		}
		changed := x.Message != msg || (sender != "" && sender != "Huawei" && x.PeerName != sender)
		x.Updated = now
		if !changed {
			a.mu.Unlock()
			return
		}
		x.Message = msg
		if sender != "" && sender != "Huawei" {
			x.PeerName = sender
		}
		cp := *x
		a.mu.Unlock()
		a.hub.publish("transfer", cp)
		return
	}
	a.mu.Unlock()
	a.addTransfer(&uiTransfer{
		Dir: "recv", Kind: "lan", Peer: host, PeerName: sender,
		State: "failed", Message: msg, probeFail: true, Proto: "华为分享直传",
	})
}

func (a *uiApp) handleIncoming(ctx context.Context, conn *net.TCPConn, host string, ann *announcer, folder, localIP string) {
	sender := ann.peerName(host)
	stopCh := make(chan struct{})
	var stopOnce sync.Once
	var tMu sync.Mutex
	var t *uiTransfer
	var last time.Time

	progress := func(done, total uint64) {
		tMu.Lock()
		cur := t
		tMu.Unlock()
		if cur == nil {
			return
		}
		if time.Since(last) < 180*time.Millisecond && done != total {
			return
		}
		last = time.Now()
		a.updateTransfer(cur.ID, func(x *uiTransfer) {
			if x.State == "waiting_confirm" {
				return // confirmed later re-enters receiving
			}
			x.State = "receiving"
			x.Done = done
			x.Total = total
			x.Message = "正在接收…"
			x.AskID = ""
		})
	}
	// ask 只在对方发来文件清单（握手完成）后才被调用：这时才在 Dock 里建接收卡。
	// 之前失败的探测/不兼容连接不会留下普通传输卡片。
	ask := func(count int, total uint64) bool {
		cur := &uiTransfer{
			Dir: "recv", Kind: "lan", Peer: host, PeerName: sender,
			Count: count, Total: total, State: "waiting_confirm",
			Message: "等待你确认接收", Cancelable: true, Proto: "华为分享直传",
		}
		cur.cancel = func() { stopOnce.Do(func() { close(stopCh) }) }
		cur = a.addTransfer(cur)
		tMu.Lock()
		t = cur
		tMu.Unlock()
		if a.autoAccept() {
			a.updateTransfer(cur.ID, func(x *uiTransfer) {
				x.State = "receiving"
				x.Message = "正在接收…"
				x.Cancelable = true
			})
			return true
		}
		askID := a.newAsk()
		a.updateTransfer(cur.ID, func(x *uiTransfer) { x.AskID = askID })
		a.showAsk(&rxAsk{ID: askID, Peer: host, PeerName: sender, Count: count, Total: total})
		defer func() {
			a.finishAsk(askID)
			a.clearAsk(askID)
		}()
		select {
		case ok := <-a.asks[askID]:
			if !ok {
				return false
			}
			a.updateTransfer(cur.ID, func(x *uiTransfer) {
				x.State = "receiving"
				x.AskID = ""
				x.Message = "正在接收…"
			})
			return true
		case <-stopCh:
			return false
		case <-ctx.Done():
			return false
		case <-time.After(120 * time.Second):
			return false
		}
	}

	job := &rxJob{me: a.me, name: a.localName(), local: localIP, phone: host, folder: folder}
	stored, err := receiveOne(job, conn, stopCh, ask, progress)
	tMu.Lock()
	cur := t
	tMu.Unlock()

	switch {
	case cur == nil && err != nil:
		// 还没收到文件清单就失败：不建普通卡片，同设备只留一张提示。
		a.noteRecvHandshakeFailure(host, sender, recvHandshakeErrText(err))
	case cur == nil:
		// 已拒绝/已取消/双方都没开始，不展示。
	case err != nil:
		a.updateTransfer(cur.ID, func(x *uiTransfer) {
			x.State = "failed"
			x.Message = err.Error()
			x.Cancelable = false
			x.AskID = ""
		})
	case stored == nil:
		a.updateTransfer(cur.ID, func(x *uiTransfer) {
			x.State = "declined"
			x.Message = "已拒绝或对方已取消"
			x.Cancelable = false
			x.AskID = ""
		})
	default:
		var sum uint64
		for _, p := range stored {
			if st, e := os.Stat(p); e == nil {
				sum += uint64(st.Size())
			}
		}
		a.updateTransfer(cur.ID, func(x *uiTransfer) {
			x.State = "done"
			x.Saved = stored
			x.Done = sum
			if sum > x.Total {
				x.Total = sum
			}
			if x.Count == 0 {
				x.Count = len(stored)
			}
			x.Message = "已保存"
			x.Cancelable = false
			x.AskID = ""
		})
	}
}

// ---- LAN sender ----

func (a *uiApp) launchSend(host string, port int, files []Outgoing) (string, error) {
	// LocalSend（闪传联盟）设备：走 LocalSend 协议 v2 的 HTTPS 上传。
	if dev := a.lsDeviceByHost(host); dev != nil {
		return a.ls.sendFiles(*dev, files)
	}
	ip := net.ParseIP(host).To4()
	if ip == nil {
		return "", errors.New("设备地址无效")
	}
	if port <= 0 {
		port = a.devicePort(host, 0)
	}
	if port <= 0 {
		return "", errors.New("这台设备没有直传端口（旧式鸿蒙设备请用“共享至电脑”）")
	}
	name := a.deviceName(host)
	stopCh := make(chan struct{})
	var once sync.Once
	var total uint64
	for _, f := range files {
		total += f.Size
	}
	t := &uiTransfer{
		Dir: "send", Kind: "lan", Peer: host, PeerName: name,
		Count: len(files), Total: total, State: "waiting_confirm",
		Message: "等待手机确认…", Cancelable: true, Proto: "华为分享直传",
	}
	t.cancel = func() { once.Do(func() { close(stopCh) }) }
	t = a.addTransfer(t)

	localAddr := ""
	if p := a.primaryLAN(); p != nil {
		localAddr = p.Address
	}
	if pl := a.lanForIP(ip); pl != nil {
		localAddr = pl.Address
	}
	job := &sendJob{me: a.me, name: a.localName(), local: net.ParseIP(localAddr).To4(), toIP: ip, toPort: port, files: files}
	go func() {
		var last time.Time
		report := func(done uint64) {
			if time.Since(last) < 180*time.Millisecond && done != total {
				return
			}
			last = time.Now()
			a.updateTransfer(t.ID, func(x *uiTransfer) {
				if x.State == "waiting_confirm" {
					x.State = "sending"
					x.Message = "正在发送…"
				}
				x.Done = done
			})
		}
		sent, err := sendOnce(job, stopCh, report)
		if err != nil {
			a.updateTransfer(t.ID, func(x *uiTransfer) {
				x.State = "failed"
				x.Message = err.Error()
				x.Cancelable = false
			})
			return
		}
		switch sent {
		case SentDelivered:
			a.updateTransfer(t.ID, func(x *uiTransfer) {
				x.State = "done"
				x.Done = total
				x.Message = "已送达"
				x.Cancelable = false
			})
		case SentDeclined:
			a.updateTransfer(t.ID, func(x *uiTransfer) {
				x.State = "declined"
				// 鸿蒙手机的华为分享在“仅分享过的设备可见”时会无弹窗直接拒绝陌生发送方
				// （anDrop huawei_runtime.py 的同名结论）。把处理办法写进提示里。
				x.Message = "对方拒绝了接收：请在手机「华为分享」里把可见性设为「所有人可见（10 分钟）」，解锁屏幕后再发"
				x.Cancelable = false
			})
		default:
			a.updateTransfer(t.ID, func(x *uiTransfer) {
				x.State = "cancelled"
				x.Message = "已取消"
				x.Cancelable = false
			})
		}
	}()
	return t.ID, nil
}

// ---- helpers for the HTTP layer ----

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func writeAPIOK(w http.ResponseWriter, kv map[string]any) {
	if kv == nil {
		kv = map[string]any{}
	}
	kv["ok"] = true
	writeJSON(w, kv)
}

func writeAPIError(w http.ResponseWriter, err error) {
	writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
}

func readJSON(r *http.Request, v any) error {
	defer r.Body.Close()
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(v); err != nil {
		return fmt.Errorf("请求格式错误: %v", err)
	}
	return nil
}

func uiUniquePath(dir, name string) string {
	dest := filepath.Join(dir, safeName(name))
	if _, err := os.Stat(dest); err != nil {
		return dest
	}
	ext := filepath.Ext(dest)
	stem := strings.TrimSuffix(filepath.Base(dest), ext)
	for i := 1; i < 10000; i++ {
		cand := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
		if _, err := os.Stat(cand); err != nil {
			return cand
		}
	}
	return dest
}

func (a *uiApp) statePayload() map[string]any {
	a.rxMu.Lock()
	rx := a.rxInfoLocked()
	a.rxMu.Unlock()
	a.mu.Lock()
	scanning, scanErr, scanOn := a.scanning, a.scanErr, !a.scanOff
	a.mu.Unlock()
	a.credMu.Lock()
	creds := make(map[string]uiSMBCred, len(a.creds))
	for k, v := range a.creds {
		creds[k] = v
	}
	a.credMu.Unlock()
	primary := a.primaryLAN()
	primaryIP, primaryPrefix, primaryName := "", 24, ""
	if primary != nil {
		primaryIP, primaryPrefix, primaryName = primary.Address, primary.Prefix, primary.Name
	}
	askPopupExpected, askPopupOnline := a.askPopupStatus()
	return map[string]any{
		"me": map[string]any{
			"name": a.localName(), "ip": primaryIP, "prefix": primaryPrefix,
			"iface": primaryName, "udid": a.me.udid(), "sender": a.me.senderID(),
			"nets": a.netsPayload(),
		},
		"settings":         a.settingsPayload(),
		"bt":               a.btPayload(),
		"receive":          rx,
		"devices":          a.snapshotDevices(),
		"transfers":        a.snapshotTransfers(),
		"ask":              a.currentAsk(),
		"askPopupExpected": askPopupExpected,
		"askPopupOnline":   askPopupOnline,
		"scanning":         scanning,
		"scanError":        scanErr,
		"scanEnabled":      scanOn,
		"creds":            creds,
		"recvDir":          a.recvDirPath(),
		"platform":         runtime.GOOS,
		"webshare":         a.webShareInfo(),
		"localsend":        a.localSendInfo(),
		"mirror":           a.mirror.info(),
		"hotspot":          a.hot.snapshot(),
		"dlna":             a.dlna.info(),
		"systemcast":       a.systemCast.info(),
		"collab":           a.collab.snapshot(),
		"pair":             a.pair.snapshot(),
		"clip":             a.clip.snapshot(),
	}
}

// ---- HTTP handlers ----

func (a *uiApp) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", a.handleIndex)
	mux.HandleFunc("/ask-popup", a.handleAskPopup)
	mux.HandleFunc("/share-popup", a.handleSharePopup)
	mux.HandleFunc("/assets/icon.png", a.handleAppIcon)
	mux.HandleFunc("/api/state", a.handleState)
	mux.HandleFunc("/api/events", a.handleEvents)
	mux.HandleFunc("/api/discover", a.handleDiscover)
	mux.HandleFunc("/api/scan", a.handleScanSwitch)
	mux.HandleFunc("/api/webshare", a.handleWebShareSwitch)
	mux.HandleFunc("/api/web/qr", a.handleWebQR)
	mux.HandleFunc("/api/webshare/outbox/file", a.handleWebOutboxUpload)
	mux.HandleFunc("/api/webshare/outbox/link", a.handleWebOutboxLink)
	mux.HandleFunc("/api/webshare/outbox/delete", a.handleWebOutboxDelete)
	mux.HandleFunc("/api/webshare/outbox/clear", a.handleWebOutboxClear)
	mux.HandleFunc("/api/localsend", a.handleLocalSendSwitch)
	mux.HandleFunc("/api/localsend/scan", a.handleLocalSendScan)
	mux.HandleFunc("/api/mihc/status", a.handleMiHCStatus)
	mux.HandleFunc("/api/mihc/send", a.handleMiHCSend)
	mux.HandleFunc("/api/hotspot/start", a.handleHotspotStart)
	mux.HandleFunc("/api/hotspot/stop", a.handleHotspotStop)
	mux.HandleFunc("/api/hotspot/qr", a.handleHotspotQR)
	mux.HandleFunc("/api/hotspot/prepare-web", a.handleHotspotPrepareWeb)
	mux.HandleFunc("/api/hotspot/webqr", a.handleHotspotWebQR)
	mux.HandleFunc("/api/send/enqueue", a.handleSendEnqueue)
	mux.HandleFunc("/api/send/share-enqueue", a.handleShareEnqueue)
	mux.HandleFunc("/api/send/share-pending", a.handleSharePending)
	mux.HandleFunc("/api/send/share-ack", a.handleShareAck)
	mux.HandleFunc("/api/send/pending", a.handlePendingSend)
	mux.HandleFunc("/api/send/pending/ack", a.handlePendingAck)
	a.pair.routes(mux)
	a.clip.routes(mux)
	mux.HandleFunc("/api/receive/start", a.handleRxStart)
	mux.HandleFunc("/api/receive/stop", a.handleRxStop)
	mux.HandleFunc("/api/receive/answer", a.handleRxAnswer)
	mux.HandleFunc("/api/send", a.handleSend)
	mux.HandleFunc("/api/transfer/cancel", a.handleCancel)
	mux.HandleFunc("/api/transfer/clear", a.handleClear)
	mux.HandleFunc("/api/upload", a.handleUpload)
	mux.HandleFunc("/api/stat", a.handleStat)
	mux.HandleFunc("/api/reveal", a.handleReveal)
	mux.HandleFunc("/api/open", a.handleOpenDir)
	mux.HandleFunc("/api/settings", a.handleSettings)
	mux.HandleFunc("/api/settings/pick-dir", a.handlePickSaveDir)
	mux.HandleFunc("/api/desktop-icon", a.handleDesktopIcon)
	mux.HandleFunc("/api/background", a.handleBackground)
	mux.HandleFunc("/api/bt", a.handleBT)
	mux.HandleFunc("/api/bt/scan", a.handleBTScan)
	mux.HandleFunc("/api/smb/shares", a.handleSMBShares)
	mux.HandleFunc("/api/smb/ls", a.handleSMBLs)
	mux.HandleFunc("/api/smb/get", a.handleSMBGet)
	mux.HandleFunc("/api/smb/put", a.handleSMBPut)
	mux.HandleFunc("/api/quit", a.handleQuit)
	a.aboutRoutes(mux)
	a.mirrorRoutes(mux)
	a.dlnaRoutes(mux)
	a.systemCast.routes(mux)
	a.collab.routes(mux)
	return mux
}

func (a *uiApp) handleAppIcon(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(appIconPNG)
}

func (a *uiApp) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" && r.URL.Path != "/index.html" {
		http.NotFound(w, r)
		return
	}
	if len(uiIndexHTML) == 0 {
		http.Error(w, "界面资源缺失", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(uiIndexHTML)
}

func (a *uiApp) handleState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, a.statePayload())
}

func (a *uiApp) handleEvents(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	hdr := w.Header()
	hdr.Set("Content-Type", "text/event-stream; charset=utf-8")
	hdr.Set("Cache-Control", "no-cache, no-transform")
	hdr.Set("Connection", "keep-alive")
	hdr.Set("X-Accel-Buffering", "no")
	ch := a.hub.subscribe()
	defer a.hub.unsubscribe(ch)
	// 全局即时提醒窗口的 SSE 连接代表它当前在线；主界面据此避免同时弹出两份确认框。
	if r.URL.Query().Get("surface") == "popup" {
		a.askPopupConn(1)
		defer a.askPopupConn(-1)
	}

	_, _ = io.WriteString(w, "retry: 1500\n\n")
	intro, _ := json.Marshal(map[string]any{"type": "state", "data": a.statePayload()})
	_, _ = fmt.Fprintf(w, "data: %s\n\n", intro)
	fl.Flush()

	keep := time.NewTicker(20 * time.Second)
	defer keep.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case msg, ok := <-ch:
			if !ok {
				return
			}
			if _, err := fmt.Fprintf(w, "data: %s\n\n", msg); err != nil {
				return
			}
			fl.Flush()
		case <-keep.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			fl.Flush()
		}
	}
}

func (a *uiApp) handleDiscover(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	a.kickScan()
	a.kickSMB()
	writeAPIOK(w, nil)
}

// handleScanSwitch 是雷达“扫描附近设备”开关：POST {"on":true|false}。
func (a *uiApp) handleScanSwitch(w http.ResponseWriter, r *http.Request) {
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
	a.setScanEnabled(*req.On)
	writeAPIOK(w, map[string]any{"scanEnabled": *req.On, "scanning": a.isScanning()})
}

func (a *uiApp) handleRxStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		AutoAccept bool   `json:"autoAccept"`
		Dir        string `json:"dir"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	if err := a.startReceive(req.AutoAccept, strings.TrimSpace(req.Dir)); err != nil {
		writeAPIError(w, err)
		return
	}
	writeAPIOK(w, map[string]any{"receive": a.rxInfo()})
}

func (a *uiApp) rxInfo() map[string]any {
	a.rxMu.Lock()
	defer a.rxMu.Unlock()
	return a.rxInfoLocked()
}

func (a *uiApp) handleRxStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	a.stopReceive()
	writeAPIOK(w, map[string]any{"receive": a.rxInfo()})
}

func (a *uiApp) handleRxAnswer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ID     string `json:"id"`
		Accept bool   `json:"accept"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	if !a.answerAsk(req.ID, req.Accept) {
		writeAPIError(w, errors.New("这个请求已失效"))
		return
	}
	writeAPIOK(w, nil)
}

func (a *uiApp) handleSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Peer  string   `json:"peer"`
		Port  int      `json:"port"`
		Files []string `json:"files"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	if len(req.Files) == 0 {
		writeAPIError(w, errors.New("请先添加要发送的文件"))
		return
	}
	files, err := outgoing(req.Files)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	id, err := a.launchSend(req.Peer, req.Port, files)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	writeAPIOK(w, map[string]any{"id": id, "files": len(files)})
}

func (a *uiApp) handleCancel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	a.cancelTransfer(req.ID)
	writeAPIOK(w, nil)
}

func (a *uiApp) handleClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	a.clearFinishedTransfers()
	writeAPIOK(w, nil)
}

func (a *uiApp) handleUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST /api/upload only", http.StatusMethodNotAllowed)
		return
	}
	name := r.URL.Query().Get("name")
	if name == "" {
		name = "file"
	}
	dir := filepath.Join(a.stagingDir, fmt.Sprintf("%d", time.Now().UnixNano()))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		writeAPIError(w, err)
		return
	}
	dest := filepath.Join(dir, safeName(name))
	f, err := os.Create(dest)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	n, err := copyBuffered(f, r.Body)
	cerr := f.Close()
	if err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(dest)
		writeAPIError(w, err)
		return
	}
	writeAPIOK(w, map[string]any{"path": dest, "name": filepath.Base(dest), "size": n})
}

func (a *uiApp) handleStat(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	if p == "" {
		writeAPIError(w, errors.New("路径为空"))
		return
	}
	p = strings.Trim(p, `"`)
	st, err := os.Stat(p)
	if err != nil {
		writeAPIError(w, fmt.Errorf("找不到该文件: %s", p))
		return
	}
	if st.IsDir() {
		writeAPIError(w, errors.New("这是文件夹：请拖入或选择里面的具体文件"))
		return
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	writeAPIOK(w, map[string]any{"path": abs, "name": st.Name(), "size": st.Size()})
}

func (a *uiApp) handleReveal(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	if _, err := os.Stat(req.Path); err != nil {
		writeAPIError(w, errors.New("文件不存在"))
		return
	}
	if runtime.GOOS == "windows" {
		if err := execRun("explorer.exe", "/select,"+req.Path); err != nil {
			writeAPIError(w, err)
			return
		}
		writeAPIOK(w, nil)
		return
	}
	writeAPIError(w, errors.New("仅 Windows 支持在资源管理器中定位"))
}

func (a *uiApp) handleOpenDir(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Which string `json:"which"`
		Path  string `json:"path"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	dir := req.Path
	if dir == "" || req.Which == "recv" {
		dir = a.recvDirPath()
	}
	if _, err := os.Stat(dir); err != nil {
		_ = os.MkdirAll(dir, 0o755)
	}
	var err error
	switch runtime.GOOS {
	case "windows":
		err = execRun("explorer.exe", dir)
	case "darwin":
		err = execRun("open", dir)
	default:
		err = execRun("xdg-open", dir)
	}
	if err != nil {
		writeAPIError(w, err)
		return
	}
	writeAPIOK(w, nil)
}

// ---- SMB (HarmonyOS 2/3/4 "共享至电脑") ----

type smbReq struct {
	Peer      string   `json:"peer"`
	Port      int      `json:"port"`
	User      string   `json:"user"`
	Pass      string   `json:"pass"`
	Share     string   `json:"share"`
	Path      string   `json:"path"`
	Remote    string   `json:"remote"`
	Dir       string   `json:"dir"`
	Files     []string `json:"files"`
	Overwrite bool     `json:"overwrite"`
}

type uiSmbEntry struct {
	Name    string `json:"name"`
	IsDir   bool   `json:"isDir"`
	Size    int64  `json:"size"`
	ModTime int64  `json:"modTime"`
}

func (a *uiApp) smbCred(host string) (uiSMBCred, bool) {
	a.credMu.Lock()
	defer a.credMu.Unlock()
	c, ok := a.creds[host]
	return c, ok
}

func (a *uiApp) saveSMBCred(host, user, pass string) {
	a.credMu.Lock()
	a.creds[host] = uiSMBCred{User: user, Pass: pass}
	a.credMu.Unlock()
}

// smbConnect dials and logs in, falling back to remembered credentials when
// the page left user/pass empty (and remembering freshly entered ones).
func (a *uiApp) smbConnect(req *smbReq) (*smbClient, error) {
	host := strings.TrimSpace(req.Peer)
	if host == "" {
		return nil, errors.New("缺少设备 IP")
	}
	user, pass := req.User, req.Pass
	if saved, ok := a.smbCred(host); ok {
		if user == "" {
			user = saved.User
		}
		if pass == "" {
			pass = saved.Pass
		}
	}
	if user == "" {
		return nil, errors.New("请填写平板上“电脑端访问验证”里的用户名和密码")
	}
	c, err := smbDial(host, req.Port, a.c.debug)
	if err != nil {
		return nil, err
	}
	if err := c.login(user, pass); err != nil {
		_ = c.closeConn()
		return nil, err
	}
	a.saveSMBCred(host, user, pass)
	return c, nil
}

var smbShareCandidates = []string{"内部存储", "相册", "内部存储卡", "内部共享存储空间", "Huawei Share", "SD卡", "sdcard"}

func (a *uiApp) handleSMBShares(w http.ResponseWriter, r *http.Request) {
	var req smbReq
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	c, err := a.smbConnect(&req)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	defer c.closeConn()
	candidates := smbShareCandidates
	if strings.TrimSpace(req.Share) != "" {
		candidates = []string{strings.TrimSpace(req.Share)}
	}
	type shareInfo struct {
		Name  string   `json:"name"`
		Count int      `json:"count"`
		Names []string `json:"names"`
	}
	var shares []shareInfo
	for _, name := range candidates {
		if err := c.treeConnect(name); err != nil {
			continue
		}
		items, _ := c.listDir("")
		si := shareInfo{Name: name, Count: len(items)}
		for i, e := range items {
			if i >= 8 {
				break
			}
			if e.IsDir {
				si.Names = append(si.Names, e.Name+"/")
			} else {
				si.Names = append(si.Names, e.Name)
			}
		}
		shares = append(shares, si)
		c.treeDisconnect()
	}
	if len(shares) == 0 {
		writeAPIError(w, errors.New("登录成功，但没找到可用的共享（确认平板上“共享至电脑”已打开）"))
		return
	}
	writeAPIOK(w, map[string]any{"shares": shares})
}

func (a *uiApp) handleSMBLs(w http.ResponseWriter, r *http.Request) {
	var req smbReq
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	share := strings.TrimSpace(req.Share)
	if share == "" {
		share = smbShareCandidates[0]
	}
	c, err := a.smbConnect(&req)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	defer c.closeConn()
	if err := c.treeConnect(share); err != nil {
		writeAPIError(w, err)
		return
	}
	defer c.treeDisconnect()
	items, err := c.listDir(req.Path)
	if err != nil {
		if smbErrIsMissing(err) {
			items = nil
		} else {
			writeAPIError(w, err)
			return
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].IsDir != items[j].IsDir {
			return items[i].IsDir
		}
		return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
	})
	out := make([]uiSmbEntry, 0, len(items))
	for _, e := range items {
		var mt int64
		if !e.ModTime.IsZero() && e.ModTime.Year() > 1980 {
			mt = e.ModTime.UnixMilli()
		}
		out = append(out, uiSmbEntry{Name: e.Name, IsDir: e.IsDir, Size: e.Size, ModTime: mt})
	}
	writeAPIOK(w, map[string]any{"entries": out, "share": share, "path": cleanSMBPath(req.Path)})
}

func cleanSMBPath(p string) string {
	p = strings.ReplaceAll(p, "/", `\`)
	p = strings.Trim(p, `\`)
	for strings.Contains(p, `\\`) {
		p = strings.ReplaceAll(p, `\\`, `\`)
	}
	return p
}

func (a *uiApp) handleSMBGet(w http.ResponseWriter, r *http.Request) {
	var req smbReq
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	remote := cleanSMBPath(req.Remote)
	if remote == "" {
		writeAPIError(w, errors.New("缺少要下载的文件"))
		return
	}
	share := strings.TrimSpace(req.Share)
	if share == "" {
		share = smbShareCandidates[0]
	}
	c, err := a.smbConnect(&req)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	defer c.closeConn()
	if err := c.treeConnect(share); err != nil {
		writeAPIError(w, err)
		return
	}
	defer c.treeDisconnect()

	dir := a.recvDirPath()
	if strings.TrimSpace(req.Dir) != "" {
		dir = req.Dir
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		writeAPIError(w, err)
		return
	}
	base := path.Base(strings.ReplaceAll(remote, `\`, "/"))
	dest := uiUniquePath(dir, base)
	t := a.addTransfer(&uiTransfer{
		Dir: "recv", Kind: "smb", Peer: req.Peer, PeerName: a.deviceName(strings.TrimSpace(req.Peer)),
		Count: 1, State: "receiving", Message: "正在从共享下载…", Proto: "共享至电脑 · SMB1",
	})
	var lastTick time.Time
	err = c.smbGet(remote, dest, func(done, total uint64) {
		if time.Since(lastTick) < 180*time.Millisecond && done != total {
			return
		}
		lastTick = time.Now()
		a.updateTransfer(t.ID, func(x *uiTransfer) {
			x.Done = done
			x.Total = total
		})
	})
	if err != nil {
		_ = os.Remove(dest)
		a.updateTransfer(t.ID, func(x *uiTransfer) {
			x.State = "failed"
			x.Message = err.Error()
		})
		writeAPIError(w, err)
		return
	}
	var sz int64
	if st, err := os.Stat(dest); err == nil {
		sz = st.Size()
	}
	a.updateTransfer(t.ID, func(x *uiTransfer) {
		x.State = "done"
		x.Done = uint64(sz)
		if x.Total < uint64(sz) {
			x.Total = uint64(sz)
		}
		x.Message = "共享下载完成"
		x.Saved = []string{dest}
	})
	writeAPIOK(w, map[string]any{"path": dest, "size": sz})
}

func (a *uiApp) handleSMBPut(w http.ResponseWriter, r *http.Request) {
	var req smbReq
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	if len(req.Files) == 0 {
		writeAPIError(w, errors.New("没有要上传的文件"))
		return
	}
	share := strings.TrimSpace(req.Share)
	if share == "" {
		share = smbShareCandidates[0]
	}
	c, err := a.smbConnect(&req)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	defer c.closeConn()
	if err := c.treeConnect(share); err != nil {
		writeAPIError(w, err)
		return
	}
	defer c.treeDisconnect()

	remoteDir := cleanSMBPath(req.Dir)
	if remoteDir != "" {
		if err := c.mkdirAll(remoteDir); err != nil {
			writeAPIError(w, err)
			return
		}
	}
	type putResult struct {
		Name     string `json:"name"`
		OK       bool   `json:"ok"`
		Error    string `json:"error,omitempty"`
		Conflict bool   `json:"conflict,omitempty"`
		Size     uint64 `json:"size"`
	}
	results := make([]putResult, 0, len(req.Files))
	allOK := true
	for _, local := range req.Files {
		base := filepath.Base(local)
		st, err := os.Stat(local)
		if err != nil {
			results = append(results, putResult{Name: base, Error: err.Error()})
			allOK = false
			continue
		}
		remote := base
		if remoteDir != "" {
			remote = remoteDir + `\` + base
		}
		if err := c.smbPut(local, remote, req.Overwrite, nil); err != nil {
			pr := putResult{Name: base, Error: err.Error()}
			if strings.Contains(err.Error(), "已存在") {
				pr.Conflict = true
			}
			results = append(results, pr)
			allOK = false
			continue
		}
		results = append(results, putResult{Name: base, OK: true, Size: uint64(st.Size())})
	}
	writeJSON(w, map[string]any{"ok": allOK, "results": results})
}

func (a *uiApp) handleQuit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	writeAPIOK(w, nil)
	if fl, ok := w.(http.Flusher); ok {
		fl.Flush()
	}
	go func() {
		time.Sleep(120 * time.Millisecond)
		// 退出光埠快传时，一并停掉由本进程拉起的小米互联后台服务（不触碰用户自己启动的实例）。
		mihcShutdownIfOwned(700 * time.Millisecond)
		if a.onQuit != nil {
			a.onQuit()
			return
		}
		a.shutdown()
		os.Exit(0)
	}()
}

func execRun(name string, args ...string) error {
	return exec.Command(name, args...).Start()
}

// defaultStagingDir is where the page's picked/dropped files are copied so the
// Go side can read them; it survives restarts but is safe to delete.
func defaultStagingDir() (string, error) {
	if d, err := os.UserCacheDir(); err == nil && d != "" {
		return filepath.Join(d, "hwshare", "outbox"), nil
	}
	return filepath.Join(os.TempDir(), "hwshare-outbox"), nil
}

// ---- command entry: hwshare-go ui ----

type uiServeOptions struct {
	port    int
	dir     string
	linger  time.Duration
	desktop bool
}

type uiServing struct {
	app    *uiApp
	srv    *http.Server
	ln     net.Listener
	url    string
	absDir string
}

// startUIServing 准备网卡/身份/接收目录并启动本地 HTTP 服务（不阻塞）。cmdUI
// （浏览器模式）与 desktopMain（原生窗口 + 托盘模式）共用这一入口。
func startUIServing(c commonFlags, o uiServeOptions) (*uiServing, error) {
	lan, err := c.resolveLANs()
	if err != nil {
		return nil, err
	}
	me, err := loadIdentity(c.identity)
	if err != nil {
		return nil, fmt.Errorf("读取身份失败: %v", err)
	}
	folder := o.dir
	if folder == "" {
		if o.desktop {
			folder = defaultDesktopRecvDir()
		} else {
			folder = filepath.Join(".", "received")
		}
	}
	absFolder, err := filepath.Abs(folder)
	if err != nil {
		absFolder = folder
	}
	if err := os.MkdirAll(absFolder, 0o755); err != nil {
		return nil, fmt.Errorf("无法创建接收目录: %v", err)
	}
	staging, err := defaultStagingDir()
	if err != nil {
		return nil, fmt.Errorf("无法准备暂存目录: %v", err)
	}
	_ = os.MkdirAll(staging, 0o755)

	app := newUIApp(c, lan[0], me, absFolder, staging, o.linger)
	app.lans = lan
	app.mirror.startAppCollab()
	ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", o.port))
	if err != nil {
		return nil, fmt.Errorf("无法监听本地端口: %v", err)
	}
	url := "http://" + ln.Addr().String() + "/"
	app.run()
	srv := &http.Server{Handler: app.routes(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) && c.debug {
			fmt.Fprintln(os.Stderr, "[ui] 服务退出:", err)
		}
	}()
	return &uiServing{app: app, srv: srv, ln: ln, url: url, absDir: absFolder}, nil
}

func cmdUI(args []string) int {
	fs := flag.NewFlagSet("ui", flag.ContinueOnError)
	var c commonFlags
	addCommon(fs, &c)
	port := fs.Int("port", 0, "界面服务端口（0 = 每次启动自动挑一个空闲端口）")
	noOpen := fs.Bool("no-open", false, "启动后不自动打开浏览器")
	dir := fs.String("dir", "", `收到的文件保存目录（默认 .\received）`)
	linger := fs.Duration("linger", 3*time.Minute, "浏览器全部关闭后自动退出的等待时间（0 = 不自动退出）")
	if !parseFlags(fs, args) {
		return 2
	}
	sv, err := startUIServing(c, uiServeOptions{port: *port, dir: *dir, linger: *linger})
	if err != nil {
		fmt.Fprintln(os.Stderr, "光埠快传：", err)
		return 2
	}
	if !*noOpen && os.Getenv("HWSHARE_NO_BROWSER") == "" {
		if err := openBrowser(sv.url); err != nil && c.debug {
			fmt.Fprintln(os.Stderr, "[ui] 打开浏览器失败:", err)
		}
	}
	prim := sv.app.primaryLAN()
	primIP, primPrefix := "", 24
	if prim != nil {
		primIP, primPrefix = prim.Address, prim.Prefix
	}
	fmt.Printf("光埠快传 已启动\n  界面:     %s\n  本机:     %s (%s/%d)\n  接收目录: %s\n  保持本窗口（或后台）运行即可；在界面右上角点“退出”结束。\n", sv.url, sv.app.localName(), primIP, primPrefix, sv.absDir)

	sigCtx, stopSig := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stopSig()
	go func() {
		<-sigCtx.Done()
		sv.app.shutdown()
		_ = sv.srv.Close()
	}()
	select {
	case <-sigCtx.Done():
	case <-time.After(365 * 24 * time.Hour):
	}
	return 0
}
