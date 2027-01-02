// SPDX-License-Identifier: GPL-3.0-only
//
// collab.go: 首页「拖动设备到本机」统一协同编排。
//
// 交互范式参考华为电脑管家多屏协同 / 荣耀信任环 / 小米妙享 / OPPO 跨屏互联：
// 用户不再关心「投屏」「共享至电脑」「剪贴板」分别在哪里，而是在雷达首页把附近
// 设备圆球拖到本机圆球上，由本文件统一挑选当前设备真正可用的通道：
//
//  1. 调试通道（ADB，自研 scrcpy 协议）：设备已通过 USB 调试或旧式无线调试
//     （IP:5555）授权时，电脑可以直接发起手机画面到电脑的实时镜像，并同时获得
//     鼠标/键盘反控与双向自动剪贴板同步 —— 真正的「拖一下就协同」。
//  2. 系统无线显示通道（自研 Miracast 接收端 + HDC 控制）：没有调试授权时，
//     启动内置 LumferryCast.exe 并后台尝试自动连接手机无线调试（hdc discover /
//     已保存地址 / 端口探测）。Miracast 标准要求手机端手动选择电脑发起投屏，
//     电脑无法单方面强制手机开始；控制通道需要手机开启「无线调试」授权。
//     未开启时只呈现单向投屏，界面明确标注，不再把它伪装成「多屏协同」。
//  3. 旧款鸿蒙 SMB 设备：给出共享至电脑引导，不强行启动投屏。
//
// 这里不伪造厂商私有协议（华为超级终端 / 小米妙享等需要同账号与厂商设备端信任
// 体系），只把本软件真实具备的通道编排成统一、透明、可解释的拖拽协同体验。
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

type collabDevice struct {
	Name      string `json:"name"`
	IP        string `json:"ip"`
	Host      string `json:"host"`
	Port      int    `json:"port"`
	Kind      string `json:"kind"`
	Source    string `json:"source"`
	Serial    string `json:"serial,omitempty"` // 已知 ADB 序列号（首页雷达 ADB 圆球直接带入）
	BrandKey  string `json:"brandKey"`
	BrandName string `json:"brandName"`
	Old       bool   `json:"old"`
}

type collabSessionState struct {
	Active         bool         `json:"active"`
	Route          string       `json:"route"` // adb / cast / legacy
	Phase          string       `json:"phase"` // preparing / waiting / connected / guide / error / ended
	Device         collabDevice `json:"device"`
	Serial         string       `json:"serial"`
	Message        string       `json:"message"`
	Error          string       `json:"error"`
	ScreenLive     bool         `json:"screenLive"`
	ControlReady   bool         `json:"controlReady"`
	ClipboardReady bool         `json:"clipboardReady"`
	ClipboardMode  string       `json:"clipboardMode"` // auto / pair / ""
	ActionQueued   bool         `json:"actionQueued"`
	StartedAt      int64        `json:"startedAt"`
	UpdatedAt      int64        `json:"updatedAt"`
}

type collabManager struct {
	app *uiApp

	opMu sync.Mutex

	mu        sync.Mutex
	cur       *collabSessionState
	watchStop chan struct{}
	lastPub   string
}

func newCollabManager(a *uiApp) *collabManager {
	return &collabManager{app: a}
}

func (c *collabManager) snapshot() map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cur == nil {
		return map[string]any{"active": false}
	}
	s := *c.cur
	return map[string]any{
		"active":         s.Active,
		"route":          s.Route,
		"phase":          s.Phase,
		"device":         s.Device,
		"serial":         s.Serial,
		"message":        s.Message,
		"error":          s.Error,
		"screenLive":     s.ScreenLive,
		"controlReady":   s.ControlReady,
		"clipboardReady": s.ClipboardReady,
		"clipboardMode":  s.ClipboardMode,
		"actionQueued":   s.ActionQueued,
		"startedAt":      s.StartedAt,
		"updatedAt":      s.UpdatedAt,
	}
}

func (c *collabManager) set(s *collabSessionState) {
	c.mu.Lock()
	if s != nil {
		s.UpdatedAt = time.Now().UnixMilli()
	}
	c.cur = s
	c.mu.Unlock()
	c.publish()
}

func (c *collabManager) update(fn func(s *collabSessionState)) {
	c.mu.Lock()
	if c.cur == nil {
		c.mu.Unlock()
		return
	}
	fn(c.cur)
	c.cur.UpdatedAt = time.Now().UnixMilli()
	c.mu.Unlock()
	c.publish()
}

func (c *collabManager) publish() {
	if c.app == nil || c.app.hub == nil {
		return
	}
	snap := c.snapshot()
	raw, _ := json.Marshal(snap)
	key := string(raw)
	c.mu.Lock()
	changed := key != c.lastPub
	if changed {
		c.lastPub = key
	}
	c.mu.Unlock()
	if changed {
		c.app.hub.publish("collab", snap)
	}
}

func (c *collabManager) stopWatcher() {
	c.mu.Lock()
	if c.watchStop != nil {
		close(c.watchStop)
		c.watchStop = nil
	}
	c.mu.Unlock()
}

func (c *collabManager) startWatcher() {
	c.stopWatcher()
	stop := make(chan struct{})
	c.mu.Lock()
	c.watchStop = stop
	c.mu.Unlock()
	go c.watchLoop(stop)
}

func (c *collabManager) watchLoop(stop chan struct{}) {
	t := time.NewTicker(600 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-c.app.ctx.Done():
			return
		case <-t.C:
			if !c.refreshFromChannels() {
				return
			}
		}
	}
}

// refreshFromChannels 根据底层通道实时状态更新协同阶段；返回 false 表示无需继续轮询。
func (c *collabManager) refreshFromChannels() bool {
	c.mu.Lock()
	if c.cur == nil {
		c.mu.Unlock()
		return false
	}
	s := *c.cur
	c.mu.Unlock()
	if !s.Active {
		return false
	}
	switch s.Route {
	case "adb":
		info := c.app.mirror.info()
		serial, _ := info["serial"].(string)
		state, _ := info["state"].(string)
		if serial == "" || (s.Serial != "" && serial != s.Serial) {
			c.update(func(cur *collabSessionState) {
				cur.Active = false
				cur.Phase = "ended"
				cur.ScreenLive = false
				cur.ControlReady = false
				cur.ClipboardReady = false
				if msg, _ := info["lastError"].(string); msg != "" {
					cur.Error = msg
					cur.Message = "协同未能建立：" + msg
				} else {
					cur.Message = "协同已结束"
				}
			})
			return false
		}
		connected := state == "streaming"
		c.update(func(cur *collabSessionState) {
			cur.ScreenLive = connected
			cur.ControlReady = connected
			cur.ClipboardReady = connected
			cur.ClipboardMode = "auto"
			switch state {
			case "streaming":
				cur.Phase = "connected"
				cur.Error = ""
				cur.Message = "协同中：手机画面已在电脑显示，鼠标键盘可直接操作，剪贴板双向自动同步"
			case "connecting", "":
				cur.Phase = "preparing"
				cur.Message = "正在把手机画面接到电脑，并准备键鼠控制与剪贴板同步…"
			default:
				cur.Phase = "ended"
				cur.Active = false
				cur.Message = "协同已结束"
			}
		})
		return s.Active
	case "cast":
		info := c.app.systemCast.info()
		running, _ := info["running"].(bool)
		state, _ := info["state"].(string)
		connectedDevice, _ := info["connectedDevice"].(string)
		controlReady, _ := info["controlConnected"].(bool)
		pcName, _ := info["pcName"].(string)
		if pcName == "" {
			pcName = "这台电脑"
		}
		if !running && s.Phase != "error" {
			c.update(func(cur *collabSessionState) {
				cur.Active = false
				cur.Phase = "ended"
				cur.ScreenLive = false
				cur.ControlReady = false
				cur.Message = "投屏接收端已关闭，协同结束"
			})
			return false
		}
		screenLive := state == "streaming" && connectedDevice != ""
		clipReady := false
		if c.app.pair != nil {
			snap := c.app.pair.snapshot()
			if n, ok := snap["connectedCount"].(int); ok && n > 0 {
				clipReady = true
			}
		}
		c.update(func(cur *collabSessionState) {
			cur.ScreenLive = screenLive
			cur.ControlReady = controlReady
			cur.ClipboardReady = clipReady
			cur.ClipboardMode = "pair"
			switch {
			case screenLive && controlReady:
				cur.Phase = "connected"
				cur.Message = "协同中：手机画面已在电脑显示，可用鼠标键盘直接操作，拖入文件即可上传；剪贴板按配对页同步"
			case screenLive:
				cur.Phase = "connected"
				cur.Message = fmt.Sprintf("「%s」正在单向投屏（只能看画面）；在手机打开「设置 → 系统和更新 → 开发人员选项 → 无线调试」后，这里会自动接入键鼠反控与拖拽上传", cur.Device.Name)
			case controlReady:
				cur.Phase = "waiting"
				cur.Message = fmt.Sprintf("键鼠控制通道已连上「%s」；请在手机上选择「%s」把画面投过来", cur.Device.Name, pcName)
			default:
				cur.Phase = "waiting"
				cur.Message = fmt.Sprintf("请在手机上从顶部下拉控制中心 → 无线投屏 → 选择「%s」；鼠标反控需在手机开启「无线调试」（华为多屏协同协议不对外开放，第三方软件只能走投屏或无线调试）", pcName)
			}
		})
		return true
	default:
		return false
	}
}

func normalizeCollabDevice(d collabDevice) collabDevice {
	d.Name = strings.TrimSpace(d.Name)
	if d.Name == "" {
		d.Name = "附近设备"
	}
	d.Host = strings.TrimSpace(d.Host)
	d.IP = strings.TrimSpace(d.IP)
	if d.IP == "" && net.ParseIP(d.Host) != nil {
		d.IP = d.Host
	}
	return d
}

func (c *collabManager) connect(dev collabDevice) (map[string]any, error) {
	dev = normalizeCollabDevice(dev)
	if c.app == nil {
		return nil, errors.New("协同服务未初始化")
	}
	c.opMu.Lock()
	defer c.opMu.Unlock()
	c.stopWatcher()

	// 切换协同设备前先收尾上一次会话，避免旧的投屏/镜像资源残留。
	c.mu.Lock()
	prev := c.cur
	c.mu.Unlock()
	if prev != nil && prev.Active {
		switch prev.Route {
		case "adb":
			if c.app.mirror != nil {
				c.app.mirror.stop("正在切换协同设备")
			}
		case "cast":
			if c.app.systemCast != nil {
				_, _ = c.app.systemCast.stop()
			}
		}
	}

	now := time.Now().UnixMilli()
	sess := &collabSessionState{
		Active:        true,
		Device:        dev,
		Phase:         "preparing",
		Message:       fmt.Sprintf("正在为「%s」准备协同通道…", dev.Name),
		ClipboardMode: "",
		StartedAt:     now,
		UpdatedAt:     now,
	}
	c.set(sess)

	if dev.Old {
		sess.Route = "legacy"
		sess.Phase = "guide"
		sess.Message = "旧款鸿蒙设备通过「共享至电脑」连接：在平板打开共享至电脑后填写账号密码即可浏览/互传文件"
		c.set(sess)
		return c.snapshot(), nil
	}

	// 1) 调试通道优先：已授权 USB 调试或旧式无线调试（:5555）的设备，电脑可以直接拉起
	//    画面镜像 + 键鼠反控 + 双向自动剪贴板，不需要手机端再做投屏确认。
	//    首页雷达 ADB 圆球会直接带 serial，USB / 无线调试设备都能立即被拖入协同。
	serial := strings.TrimSpace(dev.Serial)
	if serial != "" && !validSerial(serial) {
		serial = ""
	}
	explicit := serial != ""
	if serial == "" {
		serial = c.app.mirror.collabAdbSerial(dev.IP, dev.Name)
	}
	if serial != "" {
		err := c.app.mirror.connect(serial, mirrorOptions{}, false)
		if err == nil {
			sess.Route = "adb"
			sess.Serial = serial
			sess.Phase = "preparing"
			sess.ClipboardMode = "auto"
			sess.Message = fmt.Sprintf("已发现「%s」的调试通道，正在把画面接到电脑…", dev.Name)
			c.set(sess)
			c.startWatcher()
			return c.snapshot(), nil
		}
		if explicit {
			// 已明确是雷达上的 ADB 设备（如 USB 调试刚断开），直接反馈真实原因，不偷偷回退到系统投屏。
			sess.Route = "adb"
			sess.Serial = serial
			sess.Phase = "error"
			sess.Error = err.Error()
			sess.Message = "无法连接「" + dev.Name + "」的调试通道：" + err.Error()
			c.set(sess)
			return c.snapshot(), nil
		}
	}

	// 2) 系统无线显示通道（自研 Miracast 接收端 + HDC 控制）
	info, queued, err := c.app.systemCast.quickConnect()
	if err != nil {
		sess.Route = "cast"
		sess.Phase = "error"
		sess.Error = err.Error()
		sess.Message = "无法准备投屏接收端：" + err.Error()
		sess.ClipboardMode = "pair"
		c.set(sess)
		return c.snapshot(), nil
	}
	pcName, _ := info["pcName"].(string)
	if pcName == "" {
		pcName = "这台电脑"
	}
	sess.Route = "cast"
	sess.Phase = "waiting"
	sess.ActionQueued = queued
	sess.ClipboardMode = "pair"
	sess.Message = fmt.Sprintf("已打开电脑投屏接收端：请在手机下拉控制中心 → 无线投屏 → 选择「%s」；鼠标反控需开启手机「无线调试」", pcName)
	c.set(sess)
	c.startWatcher()
	// 后台尝试自动连接手机无线调试（hdc discover / 已知地址 / 端口探测），
	// 连上后接收端的 HDC 控制通道会自动接管键鼠与拖拽上传。
	go func(ip string) {
		_ = autoConnectHDC(ip)
	}(dev.IP)
	return c.snapshot(), nil
}

func (c *collabManager) stop() map[string]any {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	c.stopWatcher()
	c.mu.Lock()
	cur := c.cur
	c.mu.Unlock()
	if cur != nil {
		switch cur.Route {
		case "adb":
			if c.app.mirror != nil {
				c.app.mirror.stop("已结束协同")
			}
		case "cast":
			if c.app.systemCast != nil {
				_, _ = c.app.systemCast.stop()
			}
		}
	}
	c.set(nil)
	return map[string]any{"active": false}
}

func (c *collabManager) shutdown() {
	c.stopWatcher()
}

// collabAdbSerial 尝试为首页拖入的设备找到可用的 ADB 调试通道。
// 只做不会弹手机授权框的自动尝试：已授权设备（state=device）或 5555 端口已开的老式
// 无线调试。找不到就返回空串，由上层回退到系统无线显示通道。
func (m *mirrorManager) collabAdbSerial(ip, name string) string {
	ip = strings.TrimSpace(ip)
	if ip == "" || net.ParseIP(ip) == nil {
		return ""
	}
	wantAddr := ip + ":5555"
	match := func(list []mirrorDevice) string {
		for _, d := range list {
			if d.State != "device" {
				continue
			}
			if strings.HasPrefix(d.Serial, ip+":") {
				return d.Serial
			}
		}
		// 部分 USB 设备可通过型号/名称匹配到雷达设备；匹配不到时宁可不猜，避免连错设备。
		n := strings.ToLower(strings.TrimSpace(name))
		if n != "" {
			for _, d := range list {
				if d.State != "device" || d.Kind == "wifi" {
					continue
				}
				dn := strings.ToLower(strings.TrimSpace(d.Model))
				if dn == "" {
					dn = strings.ToLower(strings.TrimSpace(d.Name))
				}
				if dn != "" && (dn == n || strings.Contains(n, dn) || strings.Contains(dn, n)) {
					return d.Serial
				}
			}
		}
		return ""
	}
	list, errMsg := m.listDevices()
	if serial := match(list); serial != "" {
		return serial
	}
	if errMsg != "" {
		return ""
	}
	// 老式 tcpip 无线调试：只有 5555 端口确实开着才去 connect，避免无谓等待。
	c, err := net.DialTimeout("tcp", wantAddr, 180*time.Millisecond)
	if err != nil {
		return ""
	}
	_ = c.Close()
	if _, err := m.connectWifi(wantAddr); err != nil {
		return ""
	}
	list, _ = m.listDevices()
	if serial := match(list); serial != "" {
		return serial
	}
	if hasAuthorized(list, wantAddr) {
		return wantAddr
	}
	return ""
}

func hasAuthorized(list []mirrorDevice, serial string) bool {
	for _, d := range list {
		if d.Serial == serial && d.State == "device" {
			return true
		}
	}
	return false
}

// openReceiver 把已运行的自研接收端调到前台；没运行则启动它。
func (c *collabManager) openReceiver() (map[string]any, error) {
	info, err := c.app.systemCast.start()
	if err != nil {
		return info, err
	}
	return info, nil
}

// openControl 通知自研接收端打开「连接手机控制」设置弹窗；没运行则先启动。
func (c *collabManager) openControl() (map[string]any, error) {
	if !c.app.systemCast.receiverRunning(true) {
		if _, err := c.app.systemCast.start(); err != nil {
			return c.app.systemCast.info(), err
		}
	} else {
		// 已运行时也调一次 start()：单实例互斥会把接收窗带到前台。
		_, _ = c.app.systemCast.start()
	}
	if err := writeSysCastAction(sysCastActionOpenControl); err != nil {
		return c.app.systemCast.info(), errors.New("无法通知自研接收端打开控制设置")
	}
	return c.app.systemCast.info(), nil
}

func (c *collabManager) routes(mux *http.ServeMux) {
	mux.HandleFunc("/api/collab/status", c.handleStatus)
	mux.HandleFunc("/api/collab/connect", c.handleConnect)
	mux.HandleFunc("/api/collab/stop", c.handleStop)
	mux.HandleFunc("/api/collab/open-receiver", c.handleOpenReceiver)
	mux.HandleFunc("/api/collab/open-control", c.handleOpenControl)
}

func (c *collabManager) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	writeAPIOK(w, map[string]any{"collab": c.snapshot()})
}

func (c *collabManager) handleConnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Device collabDevice `json:"device"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	snap, err := c.connect(req.Device)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	writeAPIOK(w, map[string]any{"collab": snap})
}

func (c *collabManager) handleStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	_, _ = io.Copy(io.Discard, r.Body)
	writeAPIOK(w, map[string]any{"collab": c.stop()})
}

func (c *collabManager) handleOpenReceiver(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	_, _ = io.Copy(io.Discard, r.Body)
	info, err := c.openReceiver()
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "systemcast": info})
		return
	}
	writeAPIOK(w, map[string]any{"systemcast": info})
}

func (c *collabManager) handleOpenControl(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	_, _ = io.Copy(io.Discard, r.Body)
	info, err := c.openControl()
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "systemcast": info})
		return
	}
	writeAPIOK(w, map[string]any{"systemcast": info})
}
