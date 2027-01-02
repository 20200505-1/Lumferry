// SPDX-License-Identifier: GPL-3.0-only
//
// links.go: 网址链接互传（电脑 ⇄ 手机 App）。
// 支持从分享文案中提取 http/https 链接、最近互传记录、发送给已连接的手机，
// 以及用系统默认浏览器打开收到的链接。
package main

import (
	"fmt"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	linkHistoryMax = 60
	linkSendMax    = 10
	linkURLMaxLen  = 4096
)

type linkItem struct {
	ID     string `json:"id"`
	URL    string `json:"url"`
	Title  string `json:"title"`
	Source string `json:"source"`
	Dir    string `json:"dir"` // out = 电脑发往手机，in = 手机发来电脑
	Time   int64  `json:"time"`
}

type linkStore struct {
	mu    sync.Mutex
	items []linkItem
	seq   int64
}

func newLinkStore() *linkStore {
	return &linkStore{items: []linkItem{}}
}

func (ls *linkStore) add(rawURL, title, source, dir string) (linkItem, bool) {
	u, ok := normalizeLinkURL(rawURL)
	if !ok {
		return linkItem{}, false
	}
	title = strings.TrimSpace(title)
	if runes := []rune(title); len(runes) > 120 {
		title = string(runes[:120])
	}
	if title == "" {
		if p, err := url.Parse(u); err == nil {
			title = p.Hostname()
		}
	}
	ls.mu.Lock()
	defer ls.mu.Unlock()
	ls.seq++
	item := linkItem{
		ID:     fmt.Sprintf("lnk%d-%d", time.Now().UnixMilli(), ls.seq),
		URL:    u,
		Title:  title,
		Source: source,
		Dir:    dir,
		Time:   time.Now().UnixMilli(),
	}
	ls.items = append([]linkItem{item}, ls.items...)
	if len(ls.items) > linkHistoryMax {
		ls.items = ls.items[:linkHistoryMax]
	}
	return item, true
}

func (ls *linkStore) list() []linkItem {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	out := make([]linkItem, len(ls.items))
	copy(out, ls.items)
	return out
}

func (ls *linkStore) get(id string) (linkItem, bool) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	for _, it := range ls.items {
		if it.ID == id {
			return it, true
		}
	}
	return linkItem{}, false
}

func (ls *linkStore) clear() {
	ls.mu.Lock()
	ls.items = []linkItem{}
	ls.mu.Unlock()
}

// normalizeLinkURL 把一行文本规范成 http/https 链接；只接受网站链接，拒绝其它协议。
func normalizeLinkURL(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > linkURLMaxLen {
		return "", false
	}
	s = strings.Trim(s, "\"'")
	if strings.ContainsAny(s, "\r\n\t") {
		return "", false
	}
	if !strings.Contains(s, "://") {
		if strings.ContainsAny(s, " \u3000") {
			return "", false
		}
		low := strings.ToLower(s)
		if strings.HasPrefix(low, "www.") || (strings.Contains(s, ".") && !strings.ContainsAny(s, "：，。；！？")) {
			s = "https://" + s
		} else {
			return "", false
		}
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Host == "" {
		return "", false
	}
	u.Scheme = scheme
	// Go 的 url.String() 会把中文域名转成百分号编码（浏览器不接受该形式），保留原样中文域名。
	for _, r := range u.Host {
		if r > 127 {
			return s, true
		}
	}
	return u.String(), true
}

var linkURLPattern = regexp.MustCompile(`(?i)(?:https?://|www\.)[^\s<>"'，。；！？、）】》」』]+`)

// extractLinkURLs 从粘贴文本/分享文案中提取所有有效链接（去重、忽略无效行）。
func extractLinkURLs(text string) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(candidate string) {
		u, ok := normalizeLinkURL(candidate)
		if !ok || seen[u] {
			return
		}
		seen[u] = true
		out = append(out, u)
	}
	for _, m := range linkURLPattern.FindAllString(text, -1) {
		add(strings.TrimRight(m, ".,;:!?)]}>\"'，。；：！？、）】》」』"))
	}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !linkURLPattern.MatchString(line) {
			add(strings.TrimRight(line, ".,;:!?)]}>\"'，。；：！？、）】》」』"))
		}
	}
	return out
}

func linkHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return raw
	}
	return u.Host
}

// openSystemURL 用系统默认浏览器打开 http/https 链接（先校验协议，避免注入）。
func openSystemURL(raw string) error {
	u, ok := normalizeLinkURL(raw)
	if !ok {
		return fmt.Errorf("只支持打开 http / https 链接")
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	case "darwin":
		cmd = exec.Command("open", u)
	default:
		cmd = exec.Command("xdg-open", u)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("无法打开浏览器：%v", err)
	}
	return nil
}

// sendLink 把电脑端链接发给当前协同手机。
func (ac *appCollabConn) sendLink(rawURL, title string) bool {
	if ac == nil || ac.sec == nil {
		return false
	}
	u, ok := normalizeLinkURL(rawURL)
	if !ok {
		return false
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = linkHost(u)
	}
	if runes := []rune(title); len(runes) > 120 {
		title = string(runes[:120])
	}
	return ac.sendJSON(map[string]any{
		"t": "link", "url": u, "title": title, "from": ac.m.appPCName(),
		"ts": time.Now().UnixMilli(),
	})
}

func (m *mirrorManager) activeAppConn() (*mirrorSession, *appCollabConn) {
	if m == nil {
		return nil, nil
	}
	s := m.current()
	if s == nil || s.app == nil || s.isStopped() {
		return nil, nil
	}
	return s, s.app
}

func (m *mirrorManager) publishLink(action string, item linkItem) {
	if m == nil || m.app == nil || m.app.hub == nil {
		return
	}
	m.app.hub.publish("link", map[string]any{"action": action, "item": item})
}

func (m *mirrorManager) linkPayload() map[string]any {
	connected := false
	peer := ""
	if _, ac := m.activeAppConn(); ac != nil {
		connected = true
		peer = ac.displayName()
	}
	return map[string]any{
		"links":     m.links.list(),
		"connected": connected,
		"peer":      peer,
	}
}

func (m *mirrorManager) handleLinks(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	writeAPIOK(w, m.linkPayload())
}

func (m *mirrorManager) handleLinkSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Text  string `json:"text"`
		URL   string `json:"url"`
		Title string `json:"title"`
	}
	if err := readJSON(r, &body); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	raw := strings.TrimSpace(body.Text)
	if raw == "" {
		raw = strings.TrimSpace(body.URL)
	}
	urls := extractLinkURLs(raw)
	if len(urls) == 0 {
		writeJSON(w, map[string]any{"ok": false, "error": "没有识别到有效链接（仅支持 http / https 网址）"})
		return
	}
	if len(urls) > linkSendMax {
		urls = urls[:linkSendMax]
	}
	_, ac := m.activeAppConn()
	if ac == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "手机端尚未连入：请在手机「光埠快传」点「开始协同」，连上后再发送链接"})
		return
	}
	title := strings.TrimSpace(body.Title)
	sent := make([]linkItem, 0, len(urls))
	for _, u := range urls {
		if !ac.sendLink(u, title) {
			writeJSON(w, map[string]any{"ok": false, "error": "手机连接已断开，链接未发送", "sent": sent})
			return
		}
		if item, ok := m.links.add(u, title, "本机", "out"); ok {
			sent = append(sent, item)
		}
	}
	if len(sent) > 0 {
		m.publishLink("out", sent[0])
	}
	payload := m.linkPayload()
	payload["ok"] = true
	payload["sent"] = sent
	writeJSON(w, payload)
}

func (m *mirrorManager) handleLinkOpen(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ID  string `json:"id"`
		URL string `json:"url"`
	}
	if err := readJSON(r, &body); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	raw := strings.TrimSpace(body.URL)
	if raw == "" && strings.TrimSpace(body.ID) != "" {
		if it, ok := m.links.get(strings.TrimSpace(body.ID)); ok {
			raw = it.URL
		}
	}
	if raw == "" {
		writeJSON(w, map[string]any{"ok": false, "error": "链接不存在"})
		return
	}
	if err := openSystemURL(raw); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeAPIOK(w, nil)
}

func (m *mirrorManager) handleLinkClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	m.links.clear()
	writeAPIOK(w, m.linkPayload())
}

// handleIncomingLink 处理手机端发来的 link 消息。
func (ac *appCollabConn) handleIncomingLink(m map[string]any) {
	raw, _ := m["url"].(string)
	if strings.TrimSpace(raw) == "" {
		raw, _ = m["text"].(string)
	}
	urls := extractLinkURLs(raw)
	if len(urls) == 0 {
		ac.sendJSON(map[string]any{"t": "link-result", "ok": false, "error": "无效的链接"})
		return
	}
	title, _ := m["title"].(string)
	item, ok := ac.m.links.add(urls[0], title, ac.displayName(), "in")
	if !ok {
		ac.sendJSON(map[string]any{"t": "link-result", "ok": false, "error": "无效的链接"})
		return
	}
	ac.sendJSON(map[string]any{"t": "link-result", "ok": true, "id": item.ID, "url": item.URL})
	ac.m.publishLink("in", item)
}
