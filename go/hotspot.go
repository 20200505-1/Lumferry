// SPDX-License-Identifier: GPL-3.0-only
//
// 临时专属通道：电脑临时开一个 Wi-Fi 热点（Windows 移动热点，频段由系统自动选择），
// 手机扫码连上后与电脑直连（单跳、不经过路由器中转），用于更快地互传大文件。
// 通道是临时的：空闲一段时间自动关闭，退出软件也会还原并关闭。
package main

import (
	"crypto/rand"
	"errors"
	"net"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

const (
	hotspotIdleWindow = 10 * time.Minute // 无传输时自动关闭
	hotspotBusyHold   = 2 * time.Minute  // 传输进行中/刚结束后继续保留
)

type hotspotStartInfo struct {
	IP       string
	Band     string
	Clients  int
	PrevSsid string
	PrevPass string
	PrevBand string
	PrevAuth string
}

type hotspotManager struct {
	a *uiApp

	op sync.Mutex // 串行化启动/停止
	mu sync.Mutex

	on       bool
	starting bool
	ssid     string
	pass     string
	ip       string
	band     string
	err      string
	warn     string

	startedAt time.Time
	expiresAt time.Time
	clients   int
	gen       int

	// 开启前 Windows 热点原来的配置，关闭时还原（只保存在内存，不写日志/界面）。
	prevSsid string
	prevPass string
	prevBand string
	prevAuth string
}

func newHotspotManager(a *uiApp) *hotspotManager {
	return &hotspotManager{a: a}
}

func newHotspotCreds() (ssid, pass string) {
	const letters = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	const lower = "abcdefghjkmnpqrstuvwxyz23456789"
	buf := make([]byte, 6)
	_, _ = rand.Read(buf)
	ssid = "Lumferry-"
	for i := 0; i < 4; i++ {
		ssid += string(letters[int(buf[i])%len(letters)])
	}
	buf = make([]byte, 10)
	_, _ = rand.Read(buf)
	for i := 0; i < 10; i++ {
		pass += string(lower[int(buf[i])%len(lower)])
	}
	return ssid, pass
}

func (h *hotspotManager) snapshot() map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.snapshotLocked()
}

// active 报告专属通道是否处于开启或正在开启状态；用于决定是否保留 192.168.137.0/24 网段。
func (h *hotspotManager) active() bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.on || h.starting
}

func (h *hotspotManager) publish() {
	if h.a != nil && h.a.hub != nil {
		h.a.hub.publish("state", h.a.statePayload())
	}
}

func (h *hotspotManager) start() (map[string]any, error) {
	h.op.Lock()
	defer h.op.Unlock()

	if !hotspotPlatformSupported() {
		return nil, errors.New("当前系统不支持临时专属通道（仅 Windows 10/11 可用）")
	}
	// 锁定单网卡时无法把热点网段加入广播，手机也就发现不了本机。
	if h.a.c.address != "" || strings.TrimSpace(loadConfig().LANAddress) != "" {
		return nil, errors.New("已锁定单张网卡：请先到「设置 → 设备与网络」把网络网卡改回“自动（全部在线网卡）”")
	}

	h.mu.Lock()
	if h.on && !h.starting {
		st := h.snapshotLocked()
		h.mu.Unlock()
		return st, nil
	}
	h.starting = true
	h.err = ""
	h.warn = ""
	h.mu.Unlock()
	h.publish()
	defer func() {
		h.mu.Lock()
		h.starting = false
		h.mu.Unlock()
		h.publish()
	}()

	ssid, pass := newHotspotCreds()
	info, err := hotspotPlatformStart(ssid, pass)
	if err != nil {
		h.mu.Lock()
		h.err = err.Error()
		h.mu.Unlock()
		return nil, err
	}
	ip := info.IP
	if ip == "" {
		ip = "192.168.137.1"
	}

	// 等网卡热更新把热点网段（192.168.137.0/24）加入广播/探测列表。
	deadline := time.Now().Add(7 * time.Second)
	for {
		h.a.refreshLANs()
		if h.a.lanForIP(net.ParseIP(ip)) != nil {
			break
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(350 * time.Millisecond)
	}

	// 专属通道只为互传服务：接收端没开就自动打开（已开则保留原设置）。
	h.a.rxMu.Lock()
	rxBusy := h.a.rxRunning || h.a.rxStarting
	h.a.rxMu.Unlock()
	warn := ""
	if !rxBusy {
		if err := h.a.startReceive(false, ""); err != nil {
			warn = "接收端未能自动开启：" + err.Error()
		}
	}
	if h.a.lanForIP(net.ParseIP(ip)) == nil {
		warn = "热点已开启，但本机还没识别到热点网卡，请稍等几秒或重新打开"
	}

	h.mu.Lock()
	h.on = true
	h.ssid = ssid
	h.pass = pass
	h.ip = ip
	h.band = info.Band
	if h.band == "" {
		h.band = "自动频段"
	}
	h.clients = info.Clients
	h.startedAt = time.Now()
	h.expiresAt = h.startedAt.Add(hotspotIdleWindow)
	h.prevSsid, h.prevPass, h.prevBand, h.prevAuth = info.PrevSsid, info.PrevPass, info.PrevBand, info.PrevAuth
	h.warn = warn
	h.gen++
	gen := h.gen
	st := h.snapshotLocked()
	h.mu.Unlock()

	h.publish()
	go h.idleWatch(gen)
	return st, nil
}

func (h *hotspotManager) snapshotLocked() map[string]any {
	exp := int64(0)
	if h.on && !h.expiresAt.IsZero() {
		exp = h.expiresAt.UnixMilli()
	}
	return map[string]any{
		"supported": hotspotPlatformSupported(),
		"on":        h.on,
		"starting":  h.starting,
		"ssid":      h.ssid,
		"pass":      h.pass,
		"ip":        h.ip,
		"band":      h.band,
		"clients":   h.clients,
		"error":     h.err,
		"warn":      h.warn,
		"expiresAt": exp,
	}
}

func (h *hotspotManager) stop(reason string) error {
	h.op.Lock()
	defer h.op.Unlock()
	return h.stopLocked(reason)
}

func (h *hotspotManager) stopLocked(reason string) error {
	h.mu.Lock()
	if !h.on && !h.starting {
		h.mu.Unlock()
		return nil
	}
	prevSsid, prevPass, prevBand, prevAuth := h.prevSsid, h.prevPass, h.prevBand, h.prevAuth
	h.gen++
	h.mu.Unlock()

	err := hotspotPlatformStop(prevSsid, prevPass, prevBand, prevAuth)
	h.mu.Lock()
	if err != nil {
		msg := "关闭临时专属通道失败：" + err.Error()
		h.err = msg
		h.mu.Unlock()
		h.publish()
		return errors.New(msg)
	}
	h.on = false
	h.starting = false
	h.ssid = ""
	h.pass = ""
	h.ip = ""
	h.band = ""
	h.err = ""
	h.warn = ""
	h.expiresAt = time.Time{}
	h.startedAt = time.Time{}
	h.clients = 0
	h.prevSsid, h.prevPass, h.prevBand, h.prevAuth = "", "", "", ""
	h.mu.Unlock()

	// 网卡列表立刻刷新一次（热点网段随即从广播列表移除）。
	h.a.refreshLANs()
	h.publish()
	return nil
}

// stopForQuit 在软件退出时同步关闭热点，避免留下一个“幽灵热点”。
func (h *hotspotManager) stopForQuit() {
	if h == nil {
		return
	}
	h.op.Lock()
	defer h.op.Unlock()
	h.mu.Lock()
	on := h.on || h.starting
	prevSsid, prevPass, prevBand, prevAuth := h.prevSsid, h.prevPass, h.prevBand, h.prevAuth
	h.mu.Unlock()
	if !on {
		return
	}
	_ = hotspotPlatformStop(prevSsid, prevPass, prevBand, prevAuth)
	h.mu.Lock()
	h.on = false
	h.starting = false
	h.mu.Unlock()
}

func (h *hotspotManager) hasActiveTransfer() bool {
	// 配对码直连有设备在线时，热点保持开启（持久低功耗剪贴板通道）。
	if h.a != nil && h.a.pair != nil && h.a.pair.hasConnected() {
		return true
	}
	h.a.mu.Lock()
	defer h.a.mu.Unlock()
	for _, t := range h.a.xfers {
		if t == nil {
			continue
		}
		if t.Kind == "lan" && transferActiveState(t.State) {
			return true
		}
	}
	return false
}

func (h *hotspotManager) idleWatch(gen int) {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-h.a.ctx.Done():
			return
		case <-t.C:
		}
		h.mu.Lock()
		if !h.on || h.gen != gen {
			h.mu.Unlock()
			return
		}
		expires := h.expiresAt
		h.mu.Unlock()

		if h.hasActiveTransfer() {
			next := time.Now().Add(hotspotBusyHold)
			h.mu.Lock()
			if h.on && h.gen == gen && next.After(h.expiresAt) {
				h.expiresAt = next
				h.mu.Unlock()
				h.publish()
				continue
			}
			h.mu.Unlock()
			continue
		}
		if !expires.IsZero() && time.Now().After(expires) {
			_ = h.stop("空闲自动关闭")
			return
		}
	}
}

// qrPayload 返回手机相机可直接识别的 Wi-Fi 二维码内容。
func (h *hotspotManager) qrPayload() (string, error) {
	h.mu.Lock()
	on, ssid, pass := h.on, h.ssid, h.pass
	h.mu.Unlock()
	if !on || ssid == "" || pass == "" {
		return "", errors.New("临时专属通道未开启")
	}
	esc := func(s string) string {
		r := strings.NewReplacer(`\`, `\\`, `;`, `\;`, `,`, `\,`, `:`, `\:`, `"`, `\"`)
		return r.Replace(s)
	}
	return "WIFI:T:WPA;S:" + esc(ssid) + ";P:" + esc(pass) + ";;", nil
}

func (a *uiApp) handleHotspotStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	st, err := a.hot.start()
	if err != nil {
		writeAPIError(w, err)
		return
	}
	writeAPIOK(w, map[string]any{"hotspot": st})
}

func (a *uiApp) handleHotspotStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if err := a.hot.stop(""); err != nil {
		writeAPIError(w, err)
		return
	}
	writeAPIOK(w, map[string]any{"hotspot": a.hot.snapshot()})
}

func (a *uiApp) handleHotspotQR(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	payload, err := a.hot.qrPayload()
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	png, err := qrcode.Encode(payload, qrcode.Medium, 512)
	if err != nil {
		http.Error(w, "二维码生成失败", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(png)
}

func hotspotPlatformSupported() bool {
	return runtime.GOOS == "windows"
}
