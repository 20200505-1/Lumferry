// SPDX-License-Identifier: GPL-3.0-only
//
// pair.go: 配对码直连（自研简化版「极光互联」思路）。
//
// 与极光「手机开热点 + 电脑输手机屏幕上的 4 位码」相反，Lumferry 不需要手机端
// App：电脑临时开热点（Windows 移动热点）→ 生成 4 位一次性配对码 → 手机连上
// 热点后扫码/打开 http://192.168.137.1:<port>/pair 输入配对码（扫二维码时自动
// 带入）→ 建立一条 WebSocket 常连，用于剪贴板同步与识别设备。
//
// 安全与克制：
//   - 4 位码 5 分钟有效、成功使用一次即作废，同一 IP 连续输错 8 次锁定 5 分钟；
//   - 会话令牌是 128 位随机数，只保存在内存；
//   - 关闭配对 / 空闲超时 / 软件退出都会断开会话并自动还原热点。
package main

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

const (
	pairCodeTTL         = 5 * time.Minute
	pairDisconnectGrace = 24 * time.Hour
	pairHeartbeat       = 45 * time.Second
	pairReadDeadline    = 3 * time.Minute
	pairMaxAttempts     = 8
	pairAttemptWindow   = 5 * time.Minute
)

type pairSession struct {
	ID        string
	Name      string
	IP        string
	UserAgent string
	CreatedAt time.Time
	LastSeen  time.Time
}

type pairManager struct {
	a *uiApp

	op sync.Mutex // start / stop / regenerate 串行化

	mu             sync.Mutex
	active         bool
	code           string
	codeExpires    time.Time
	directURL      string
	hotspotStarted bool
	errText        string
	qrKey          int64
	sessions       map[string]*pairSession
	conns          map[string]map[*wsConn]struct{}
	connSession    map[*wsConn]string
	attempts       map[string][]time.Time
}

func newPairManager(a *uiApp) *pairManager {
	pm := &pairManager{
		a:           a,
		sessions:    map[string]*pairSession{},
		conns:       map[string]map[*wsConn]struct{}{},
		connSession: map[*wsConn]string{},
		attempts:    map[string][]time.Time{},
	}
	if a.clip != nil {
		a.clip.remotePush = pm.broadcastClip
	}
	return pm
}

func (pm *pairManager) publish() {
	if pm.a != nil && pm.a.hub != nil {
		pm.a.hub.publish("pair", pm.snapshot())
		if pm.a.clip != nil {
			pm.a.hub.publish("clip", pm.a.clip.snapshot())
		}
	}
}

func generatePairCode() string {
	// 1000–9999：固定 4 位、不含前导零，输入框和口头报数都不容易歧义。
	return strconv.Itoa(1000 + rand.IntN(9000))
}

func pairDeviceName(ua string) string {
	u := strings.ToLower(ua)
	switch {
	case strings.Contains(u, "harmony") || strings.Contains(u, "huawei") || strings.Contains(u, "honor"):
		return "华为手机"
	case strings.Contains(u, "iphone"):
		return "iPhone"
	case strings.Contains(u, "ipad"):
		return "iPad"
	case strings.Contains(u, "android"):
		return "安卓手机"
	case strings.Contains(u, "windows"):
		return "Windows 电脑"
	case strings.Contains(u, "macintosh") || strings.Contains(u, "mac os"):
		return "Mac 电脑"
	default:
		return "浏览器设备"
	}
}

func pairRemoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (pm *pairManager) webSharePort() int {
	pm.a.ws.mu.Lock()
	defer pm.a.ws.mu.Unlock()
	if pm.a.ws.on {
		return pm.a.ws.port
	}
	return 0
}

// startDirect 启动配对码直连：确保网页互传服务在监听，开临时热点（若尚未开启），
// 生成 4 位一次性配对码与手机可访问的配对地址。
func (pm *pairManager) startDirect() (map[string]any, error) {
	pm.op.Lock()
	defer pm.op.Unlock()
	if !hotspotPlatformSupported() {
		return nil, errors.New("配对码直连目前只支持 Windows（需要临时热点）")
	}
	pm.mu.Lock()
	if pm.active && pm.directURL != "" {
		// 热点仍开启时直接复用当前直连状态；若热点已被系统或用户关闭，
		// 清掉失效的配对码 / 会话，继续往下重新启动热点并生成新码。
		if pm.a.hot == nil || pm.a.hot.active() {
			st := pm.snapshotLocked()
			pm.mu.Unlock()
			return st, nil
		}
		pm.active = false
		pm.code = ""
		pm.codeExpires = time.Time{}
		pm.directURL = ""
		pm.hotspotStarted = false
		pm.closeAllConnsLocked()
		pm.sessions = map[string]*pairSession{}
		pm.attempts = map[string][]time.Time{}
	}
	pm.mu.Unlock()

	if pm.webSharePort() == 0 {
		if err := pm.a.startWebShare(); err != nil {
			pm.setErr("网页配对页启动失败：" + err.Error())
			return nil, errors.New("无法启动本地配对页面：" + err.Error())
		}
	}
	wasHot := pm.a.hot.active()
	if !wasHot {
		if _, err := pm.a.hot.start(); err != nil {
			pm.setErr(err.Error())
			return nil, err
		}
	}
	port := pm.webSharePort()
	if port == 0 {
		pm.setErr("本地配对页面未就绪")
		return nil, errors.New("本地配对页面未就绪，请稍后重试")
	}
	ip := "192.168.137.1"
	if snap := pm.a.hot.snapshot(); snap != nil {
		if v, ok := snap["ip"].(string); ok && v != "" {
			ip = v
		}
	}
	directURL := fmt.Sprintf("http://%s/pair", net.JoinHostPort(ip, strconv.Itoa(port)))
	code := generatePairCode()

	pm.mu.Lock()
	pm.active = true
	pm.code = code
	pm.codeExpires = time.Now().Add(pairCodeTTL)
	pm.directURL = directURL
	pm.hotspotStarted = !wasHot
	pm.errText = ""
	pm.qrKey++
	// 全新一轮直连：旧会话全部断开。
	pm.closeAllConnsLocked()
	pm.sessions = map[string]*pairSession{}
	pm.attempts = map[string][]time.Time{}
	st := pm.snapshotLocked()
	pm.mu.Unlock()
	pm.publish()
	return st, nil
}

func (pm *pairManager) setErr(msg string) {
	pm.mu.Lock()
	pm.errText = msg
	pm.mu.Unlock()
	pm.publish()
}

// regenerate 重新生成 4 位配对码（保留已连接会话与热点），用于再连一台设备或码过期。
func (pm *pairManager) regenerate() (map[string]any, error) {
	pm.op.Lock()
	defer pm.op.Unlock()
	pm.mu.Lock()
	if !pm.active {
		pm.mu.Unlock()
		return nil, errors.New("配对码直连未开启")
	}
	if pm.a.hot != nil && !pm.a.hot.active() {
		pm.mu.Unlock()
		return nil, errors.New("临时热点已关闭，请重新开启配对码直连")
	}
	pm.code = generatePairCode()
	pm.codeExpires = time.Now().Add(pairCodeTTL)
	pm.errText = ""
	pm.qrKey++
	pm.attempts = map[string][]time.Time{}
	st := pm.snapshotLocked()
	pm.mu.Unlock()
	pm.publish()
	return st, nil
}

func (pm *pairManager) closeAllConnsLocked() {
	for _, set := range pm.conns {
		for c := range set {
			go c.close()
		}
	}
	pm.conns = map[string]map[*wsConn]struct{}{}
	pm.connSession = map[*wsConn]string{}
}

// stop 关闭配对码直连：断开会话、清空配对码；若是本功能开启的热点则一并还原关闭。
func (pm *pairManager) stop(stopHotspot bool) error {
	pm.op.Lock()
	defer pm.op.Unlock()
	pm.mu.Lock()
	wasActive := pm.active
	hotOwned := pm.hotspotStarted
	pm.active = false
	pm.code = ""
	pm.codeExpires = time.Time{}
	pm.directURL = ""
	pm.errText = ""
	pm.hotspotStarted = false
	pm.qrKey++
	pm.closeAllConnsLocked()
	pm.sessions = map[string]*pairSession{}
	pm.attempts = map[string][]time.Time{}
	pm.mu.Unlock()
	if wasActive {
		pm.publish()
	}
	if stopHotspot && hotOwned && pm.a.hot != nil && pm.a.hot.active() {
		if err := pm.a.hot.stop("配对结束"); err != nil {
			return err
		}
	}
	return nil
}

func (pm *pairManager) stopForQuit() {
	_ = pm.stop(false)
}

// hasConnected 供热点空闲计时判断：只要还有已配对设备在线，热点就不自动关闭。
func (pm *pairManager) hasConnected() bool {
	if pm == nil {
		return false
	}
	pm.mu.Lock()
	defer pm.mu.Unlock()
	for _, set := range pm.conns {
		if len(set) > 0 {
			return true
		}
	}
	return false
}

func (pm *pairManager) snapshotLocked() map[string]any {
	connCount := 0
	for _, set := range pm.conns {
		connCount += len(set)
	}
	ids := make([]string, 0, len(pm.sessions))
	for id := range pm.sessions {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return pm.sessions[ids[i]].CreatedAt.Before(pm.sessions[ids[j]].CreatedAt) })
	sessions := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		s := pm.sessions[id]
		sessions = append(sessions, map[string]any{
			"id":        id,
			"name":      s.Name,
			"ip":        s.IP,
			"online":    len(pm.conns[id]) > 0,
			"createdAt": s.CreatedAt.UnixMilli(),
			"lastSeen":  s.LastSeen.UnixMilli(),
		})
	}
	exp := int64(0)
	if !pm.codeExpires.IsZero() {
		exp = pm.codeExpires.UnixMilli()
	}
	var hot map[string]any
	if pm.a.hot != nil {
		hot = pm.a.hot.snapshot()
	}
	return map[string]any{
		"supported":      hotspotPlatformSupported(),
		"active":         pm.active,
		"code":           pm.code,
		"codeUsed":       pm.active && pm.code == "" && len(pm.sessions) > 0,
		"expiresAt":      exp,
		"url":            pm.directURL,
		"qrKey":          pm.qrKey,
		"heartbeatSec":   int(pairHeartbeat / time.Second),
		"connectedCount": connCount,
		"sessions":       sessions,
		"hotspot":        hot,
		"error":          pm.errText,
	}
}

func (pm *pairManager) snapshot() map[string]any {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	return pm.snapshotLocked()
}

// claim 校验 4 位配对码并签发会话令牌；成功一次后配对码立即作废。
func (pm *pairManager) claim(rawCode, ip, ua string) (string, *pairSession, error) {
	code := strings.TrimSpace(rawCode)
	for _, r := range code {
		if r < '0' || r > '9' {
			return "", nil, errors.New("配对码应为 4 位数字")
		}
	}
	now := time.Now()
	pm.mu.Lock()
	// 防爆破：同一 IP 5 分钟内最多失败 8 次。
	fails := pm.attempts[ip]
	kept := fails[:0]
	for _, t := range fails {
		if now.Sub(t) < pairAttemptWindow {
			kept = append(kept, t)
		}
	}
	pm.attempts[ip] = kept
	if len(kept) >= pairMaxAttempts {
		pm.mu.Unlock()
		return "", nil, errors.New("尝试次数过多，请 5 分钟后再试")
	}
	if !pm.active || pm.code == "" || now.After(pm.codeExpires) {
		pm.mu.Unlock()
		return "", nil, errors.New("配对码已失效，请在电脑上重新生成")
	}
	if len(code) != 4 || subtle.ConstantTimeCompare([]byte(code), []byte(pm.code)) != 1 {
		pm.attempts[ip] = append(pm.attempts[ip], now)
		pm.mu.Unlock()
		return "", nil, errors.New("配对码不正确")
	}
	// 一次性：成功使用后立即作废。
	pm.code = ""
	pm.codeExpires = time.Time{}
	pm.qrKey++
	delete(pm.attempts, ip)
	token := randomHex(16)
	s := &pairSession{
		ID: token, Name: pairDeviceName(ua), IP: ip, UserAgent: ua,
		CreatedAt: now, LastSeen: now,
	}
	pm.sessions[token] = s
	pm.conns[token] = map[*wsConn]struct{}{}
	cp := *s
	pm.mu.Unlock()
	pm.publish()
	return token, &cp, nil
}

func (pm *pairManager) sessionByToken(token string) (*pairSession, bool) {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	s, ok := pm.sessions[token]
	if !ok || !pm.active {
		return nil, false
	}
	cp := *s
	return &cp, true
}

func (pm *pairManager) broadcastClip(e clipEntry, from string) {
	msg, err := json.Marshal(map[string]any{"t": "clip", "entry": e})
	if err != nil {
		return
	}
	pm.mu.Lock()
	targets := make([]*wsConn, 0)
	for _, set := range pm.conns {
		for c := range set {
			if fmt.Sprintf("%p", c) == from {
				continue
			}
			targets = append(targets, c)
		}
	}
	pm.mu.Unlock()
	for _, c := range targets {
		_ = c.writeText(string(msg))
	}
}

func (pm *pairManager) startJanitor() {
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-pm.a.ctx.Done():
			return
		case <-t.C:
			pm.janitorOnce()
		}
	}
}

func (pm *pairManager) janitorOnce() {
	now := time.Now()
	changed := false
	pm.mu.Lock()
	if !pm.active {
		pm.mu.Unlock()
		return
	}
	if pm.code != "" && now.After(pm.codeExpires) {
		pm.code = ""
		pm.codeExpires = time.Time{}
		pm.qrKey++
		changed = true
	}
	for id, s := range pm.sessions {
		if len(pm.conns[id]) == 0 && now.Sub(s.LastSeen) > pairDisconnectGrace {
			delete(pm.sessions, id)
			delete(pm.conns, id)
			changed = true
		}
	}
	// 热点已被系统/用户关闭、也没有在线设备时，配对直连随之收尾。
	// 不能要求 sessions 为空：断线会话会保留 24 小时，若只等会话过期，
	// 界面会长时间停在「已开启」但热点实际已关，重新扫码 / 再连都进不来。
	online := false
	for _, set := range pm.conns {
		if len(set) > 0 {
			online = true
			break
		}
	}
	if pm.active && !online && (pm.a.hot == nil || !pm.a.hot.active()) {
		pm.active = false
		pm.code = ""
		pm.codeExpires = time.Time{}
		pm.directURL = ""
		pm.hotspotStarted = false
		pm.closeAllConnsLocked()
		pm.sessions = map[string]*pairSession{}
		pm.attempts = map[string][]time.Time{}
		pm.qrKey++
		changed = true
	}
	pm.mu.Unlock()
	if changed {
		pm.publish()
	}
}

// ---- 手机配对页与接口（挂在网页互传的局域网 HTTP 服务上） ----

func (pm *pairManager) registerOnWebShare(mux *http.ServeMux) {
	mux.HandleFunc("/pair", pm.handlePage)
	mux.HandleFunc("/pair/", pm.handlePage)
	mux.HandleFunc("/pair/api/claim", pm.handleClaim)
	mux.HandleFunc("/pair/ws", pm.handleWS)
	mux.HandleFunc("/pair/assets/icon.png", pm.handleIcon)
	mux.HandleFunc("/assets/icon.png", pm.handleIcon)
}

func (pm *pairManager) handleIcon(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(appIconPNG)
}

func (pm *pairManager) handlePage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/pair" && r.URL.Path != "/pair/" {
		http.NotFound(w, r)
		return
	}
	page := strings.ReplaceAll(pairPageHTML, "{{ACCENT_CSS}}", buildPalette(loadConfig().Accent).cssVars())
	page = strings.ReplaceAll(page, "{{PC_NAME}}", htmlEscape(pm.a.localName()))
	page = strings.ReplaceAll(page, "{{CODE}}", htmlEscape(strings.TrimSpace(r.URL.Query().Get("code"))))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(page))
}

func htmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;")
	return r.Replace(s)
}

func (pm *pairManager) handleClaim(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	token, sess, err := pm.claim(req.Code, pairRemoteIP(r), r.UserAgent())
	if err != nil {
		writeAPIError(w, err)
		return
	}
	writeAPIOK(w, map[string]any{
		"token":     token,
		"session":   map[string]any{"id": sess.ID, "name": sess.Name},
		"pcName":    pm.a.localName(),
		"heartbeat": int(pairHeartbeat / time.Second),
		"clip":      pm.a.clip.snapshot(),
	})
}

func (pm *pairManager) handleWS(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(r.URL.Query().Get("token"))
	sess, ok := pm.sessionByToken(token)
	if !ok {
		http.Error(w, "配对已失效，请在电脑上重新生成配对码", http.StatusUnauthorized)
		return
	}
	c, err := wsUpgrade(w, r)
	if err != nil {
		return
	}
	connKey := fmt.Sprintf("%p", c)
	pm.mu.Lock()
	if !pm.active || pm.sessions[token] == nil {
		pm.mu.Unlock()
		c.close()
		return
	}
	if pm.conns[token] == nil {
		pm.conns[token] = map[*wsConn]struct{}{}
	}
	pm.conns[token][c] = struct{}{}
	pm.connSession[c] = token
	if s := pm.sessions[token]; s != nil {
		s.LastSeen = time.Now()
	}
	pm.mu.Unlock()
	go pm.publish()

	defer func() {
		pm.mu.Lock()
		delete(pm.connSession, c)
		if set := pm.conns[token]; set != nil {
			delete(set, c)
		}
		if s := pm.sessions[token]; s != nil {
			s.LastSeen = time.Now()
		}
		pm.mu.Unlock()
		c.close()
		go pm.publish()
	}()

	hello, _ := json.Marshal(map[string]any{
		"t": "hello", "pcName": pm.a.localName(), "session": sess.Name,
		"heartbeat": int(pairHeartbeat / time.Second), "clip": pm.a.clip.snapshot(),
	})
	if err := c.writeText(string(hello)); err != nil {
		return
	}
	_ = c.conn.SetReadDeadline(time.Now().Add(pairReadDeadline))
	for {
		op, data, err := c.readMessage()
		if err != nil || op == 0x8 {
			return
		}
		_ = c.conn.SetReadDeadline(time.Now().Add(pairReadDeadline))
		var msg struct {
			T    string `json:"t"`
			Text string `json:"text"`
		}
		if json.Unmarshal(data, &msg) != nil {
			continue
		}
		pm.mu.Lock()
		if s := pm.sessions[token]; s != nil {
			s.LastSeen = time.Now()
		}
		pm.mu.Unlock()
		switch msg.T {
		case "ping":
			_ = c.writeText(`{"t":"pong","at":` + strconv.FormatInt(time.Now().UnixMilli(), 10) + `}`)
		case "clip":
			e, err := pm.a.clip.fromRemote(msg.Text, sess.Name, connKey)
			if err != nil {
				b, _ := json.Marshal(map[string]any{"t": "error", "error": err.Error()})
				_ = c.writeText(string(b))
				continue
			}
			b, _ := json.Marshal(map[string]any{"t": "clip_ack", "entry": e})
			_ = c.writeText(string(b))
		case "bye":
			return
		}
	}
}

func (pm *pairManager) routes(mux *http.ServeMux) {
	mux.HandleFunc("/api/pair/start", pm.handleStart)
	mux.HandleFunc("/api/pair/stop", pm.handleStop)
	mux.HandleFunc("/api/pair/regenerate", pm.handleRegenerate)
	mux.HandleFunc("/api/pair/qr", pm.handleQR)
	mux.HandleFunc("/api/pair/wifi-qr", pm.handleWifiQR)
}

func (pm *pairManager) handleStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	st, err := pm.startDirect()
	if err != nil {
		writeAPIError(w, err)
		return
	}
	writeAPIOK(w, map[string]any{"pair": st, "clip": pm.a.clip.snapshot()})
}

func (pm *pairManager) handleStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if err := pm.stop(true); err != nil {
		writeAPIError(w, err)
		return
	}
	writeAPIOK(w, map[string]any{"pair": pm.snapshot()})
}

func (pm *pairManager) handleRegenerate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	st, err := pm.regenerate()
	if err != nil {
		writeAPIError(w, err)
		return
	}
	writeAPIOK(w, map[string]any{"pair": st})
}

// pairQRPayload 返回手机可扫的配对地址；带上一次性配对码，扫码后无需手输。
func (pm *pairManager) pairQRPayload() (string, error) {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	if !pm.active || pm.directURL == "" {
		return "", errors.New("配对码直连尚未开启")
	}
	if pm.code == "" {
		return "", errors.New("配对码已使用或已过期，请重新生成")
	}
	return pm.directURL + "?code=" + pm.code, nil
}

func (pm *pairManager) handleQR(w http.ResponseWriter, r *http.Request) {
	payload, err := pm.pairQRPayload()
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

func (pm *pairManager) handleWifiQR(w http.ResponseWriter, r *http.Request) {
	payload, err := pm.a.hot.qrPayload()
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
