// SPDX-License-Identifier: GPL-3.0-only
//
// clip.go: 剪贴板同步（电脑 ⇄ 手机网页 / 其他电脑浏览器）。
//
// 极低功耗设计：
//   - 电脑端只用 GetClipboardSequenceNumber() 看“序号有没有变”，每 900ms 一次，
//     不打开剪贴板、不读内容；只有序号变了才真正读取文本；
//   - 手机 / 浏览器端通过一条 WebSocket 常连接收推送，不做轮询；
//     45 秒一次心跳（JSON ping/pong），空闲时几乎不产生流量；
//   - 自己写回剪贴板的内容会被标记忽略，不会来回同步形成死循环。
package main

import (
	"errors"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	clipMaxRunes     = 30000
	clipHistoryMax   = 40
	clipWatchEvery   = 900 * time.Millisecond
	clipSelfWriteTTL = 3 * time.Second
)

type clipEntry struct {
	ID     int64  `json:"id"`
	Text   string `json:"text"`
	Source string `json:"source"` // pc = 电脑剪贴板 / phone = 配对设备 / ui = 本机界面发送
	Device string `json:"device,omitempty"`
	At     int64  `json:"at"`
}

type clipSyncManager struct {
	a *uiApp

	mu          sync.Mutex
	started     bool
	stopCh      chan struct{}
	seq         int64
	history     []clipEntry
	lastSeq     uint32
	ignoreText  string
	ignoreUntil time.Time

	// remotePush 由 pairManager 注入：把新剪贴板广播给除 from 之外的其他已连接设备。
	remotePush func(e clipEntry, from string)
}

func newClipSyncManager(a *uiApp) *clipSyncManager {
	return &clipSyncManager{a: a}
}

func clipCleanText(raw string) string {
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	r := []rune(s)
	if len(r) > clipMaxRunes {
		s = string(r[:clipMaxRunes]) + "\n…（内容过长，已截断）"
	}
	return s
}

func (c *clipSyncManager) start() {
	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		return
	}
	c.started = true
	c.stopCh = make(chan struct{})
	c.lastSeq = clipSequence()
	if runtime.GOOS == "windows" {
		// 启动时把当前剪贴板作为第一条历史（不主动广播给远端，避免一配对就刷屏）。
		if txt := clipCleanText(winClipboardRead()); txt != "" {
			c.seq++
			c.history = append([]clipEntry{{ID: c.seq, Text: txt, Source: "pc", Device: c.a.localName(), At: time.Now().UnixMilli()}}, c.history...)
		}
	}
	stop := c.stopCh
	c.mu.Unlock()
	go c.watchLoop(stop)
}

func (c *clipSyncManager) stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.started {
		return
	}
	c.started = false
	select {
	case <-c.stopCh:
	default:
		close(c.stopCh)
	}
}

func (c *clipSyncManager) watchLoop(stop chan struct{}) {
	t := time.NewTicker(clipWatchEvery)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			c.pollOnce()
		}
	}
}

func (c *clipSyncManager) pollOnce() {
	if runtime.GOOS != "windows" {
		return
	}
	seq := clipSequence()
	c.mu.Lock()
	last := c.lastSeq
	c.mu.Unlock()
	if seq == last || seq == 0 {
		return
	}
	// 先记下新序号，避免同一内容被重复读取。
	c.mu.Lock()
	if seq == c.lastSeq {
		c.mu.Unlock()
		return
	}
	c.lastSeq = seq
	ignored := c.ignoreText
	ignoreUntil := c.ignoreUntil
	c.mu.Unlock()

	text := clipCleanText(winClipboardRead())
	if text == "" {
		return
	}
	c.mu.Lock()
	if ignored != "" && text == ignored && time.Now().Before(ignoreUntil) {
		c.mu.Unlock()
		return
	}
	latestSame := len(c.history) > 0 && c.history[0].Text == text && c.history[0].Source == "pc"
	c.mu.Unlock()
	if latestSame {
		return
	}
	c.record(text, "pc", c.a.localName(), "")
}

func (c *clipSyncManager) markSelfWrite(text string) {
	c.mu.Lock()
	c.lastSeq = clipSequence()
	c.ignoreText = text
	c.ignoreUntil = time.Now().Add(clipSelfWriteTTL)
	c.mu.Unlock()
}

func (c *clipSyncManager) record(text, source, device, fromConn string) clipEntry {
	now := time.Now().UnixMilli()
	c.mu.Lock()
	// 同一条内容连续出现（例如电脑复制后又被 UI 发送）只更新时间，不重复堆历史。
	if len(c.history) > 0 && c.history[0].Text == text && c.history[0].Source == source {
		c.history[0].At = now
		c.history[0].Device = device
		e := c.history[0]
		c.mu.Unlock()
		c.pushNotify(e, fromConn)
		return e
	}
	c.seq++
	e := clipEntry{ID: c.seq, Text: text, Source: source, Device: device, At: now}
	c.history = append([]clipEntry{e}, c.history...)
	if len(c.history) > clipHistoryMax {
		c.history = c.history[:clipHistoryMax]
	}
	c.mu.Unlock()
	c.pushNotify(e, fromConn)
	return e
}

func (c *clipSyncManager) pushNotify(e clipEntry, fromConn string) {
	if c.a != nil && c.a.hub != nil {
		c.a.hub.publish("clip", c.snapshot())
	}
	if c.remotePush != nil {
		c.remotePush(e, fromConn)
	}
}

func (c *clipSyncManager) snapshot() map[string]any {
	c.mu.Lock()
	hist := make([]clipEntry, len(c.history))
	copy(hist, c.history)
	c.mu.Unlock()
	return map[string]any{
		"entries":      hist,
		"heartbeatSec": 45,
		"lowPower":     true,
	}
}

func (c *clipSyncManager) latest() *clipEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.history) == 0 {
		return nil
	}
	e := c.history[0]
	return &e
}

// fromRemote 接收已配对设备发来的文本：写到 Windows 剪贴板，记入历史并广播给其他设备。
func (c *clipSyncManager) fromRemote(raw, device, fromConn string) (clipEntry, error) {
	text := clipCleanText(raw)
	if text == "" {
		return clipEntry{}, errors.New("剪贴板文本为空")
	}
	if runtime.GOOS == "windows" {
		if !winClipboardWrite(text) {
			return clipEntry{}, errors.New("电脑剪贴板正忙，请稍后重试")
		}
	}
	c.markSelfWrite(text)
	return c.record(text, "phone", device, fromConn), nil
}

// pushFromUI 是电脑界面「发送到已连接设备」：同步写入本机剪贴板并推送。
func (c *clipSyncManager) pushFromUI(raw string) (clipEntry, error) {
	text := clipCleanText(raw)
	if text == "" {
		return clipEntry{}, errors.New("请输入要发送的文本")
	}
	if runtime.GOOS == "windows" {
		if !winClipboardWrite(text) {
			return clipEntry{}, errors.New("无法写入系统剪贴板，请稍后重试")
		}
	}
	c.markSelfWrite(text)
	return c.record(text, "ui", c.a.localName(), ""), nil
}

func (c *clipSyncManager) copyEntry(id int64) (string, error) {
	c.mu.Lock()
	var found string
	for _, e := range c.history {
		if e.ID == id {
			found = e.Text
			break
		}
	}
	c.mu.Unlock()
	if found == "" {
		return "", errors.New("这条历史记录已不存在")
	}
	if runtime.GOOS == "windows" && !winClipboardWrite(found) {
		return "", errors.New("无法写入系统剪贴板，请稍后重试")
	}
	c.markSelfWrite(found)
	return found, nil
}

func (c *clipSyncManager) clearHistory() {
	c.mu.Lock()
	c.history = nil
	c.mu.Unlock()
	if c.a != nil && c.a.hub != nil {
		c.a.hub.publish("clip", c.snapshot())
	}
}

func (c *clipSyncManager) routes(mux *http.ServeMux) {
	mux.HandleFunc("/api/clip/send", c.handleSend)
	mux.HandleFunc("/api/clip/copy", c.handleCopy)
	mux.HandleFunc("/api/clip/clear", c.handleClear)
}

func (c *clipSyncManager) handleSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Text string `json:"text"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	e, err := c.pushFromUI(req.Text)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	writeAPIOK(w, map[string]any{"entry": e, "clip": c.snapshot(), "pair": c.a.pair.snapshot()})
}

func (c *clipSyncManager) handleCopy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ID int64 `json:"id"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	txt, err := c.copyEntry(req.ID)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	writeAPIOK(w, map[string]any{"text": txt, "clip": c.snapshot()})
}

func (c *clipSyncManager) handleClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	c.clearHistory()
	writeAPIOK(w, map[string]any{"clip": c.snapshot()})
}
