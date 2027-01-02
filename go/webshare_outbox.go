// SPDX-License-Identifier: GPL-3.0-only
//
// webshare_outbox.go: 电脑端主动发给「网页互传 / 临时专属通道」设备的发件箱。
// 电脑 UI 通过本机 /api/webshare/outbox/* 把文件或链接放进发件箱，
// 手机浏览器页再通过加密会话（LB-E2E v1）拉取清单、按分片加密下载文件。
package main

import (
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/nacl/secretbox"
)

const (
	wsOutboxMaxItems = 100
	wsOutboxMaxFile  = int64(8) << 30 // 单文件上限 8 GiB
)

type wsOutboxItem struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"` // file | link
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	URL     string `json:"url,omitempty"`
	AddedAt int64  `json:"addedAt"`
	path    string
}

func (a *uiApp) wsOutboxDir() string {
	return filepath.Join(a.stagingDir, "webshare-outbox")
}

// wsOutboxSnapshot 返回发件箱的对外元数据（不含本机路径），新发的排在最前面。
func (a *uiApp) wsOutboxSnapshot() []wsOutboxItem {
	ws := a.ws
	ws.mu.Lock()
	defer ws.mu.Unlock()
	out := make([]wsOutboxItem, 0, len(ws.outbox))
	for _, it := range ws.outbox {
		if it == nil {
			continue
		}
		cp := *it
		cp.path = ""
		out = append(out, cp)
	}
	return out
}

// wsOutboxAddLocked 把条目插到最前面并裁剪到上限；调用方持有 ws.mu。
func (a *uiApp) wsOutboxAddLocked(it *wsOutboxItem) {
	ws := a.ws
	ws.outbox = append([]*wsOutboxItem{it}, ws.outbox...)
	for len(ws.outbox) > wsOutboxMaxItems {
		old := ws.outbox[len(ws.outbox)-1]
		ws.outbox = ws.outbox[:len(ws.outbox)-1]
		if old != nil && old.path != "" {
			_ = os.Remove(old.path)
		}
	}
}

// wsOutboxClear 清空发件箱并删除电脑端临时副本。
func (a *uiApp) wsOutboxClear() {
	ws := a.ws
	ws.mu.Lock()
	items := ws.outbox
	ws.outbox = nil
	ws.mu.Unlock()
	for _, it := range items {
		if it != nil && it.path != "" {
			_ = os.Remove(it.path)
		}
	}
}

func (a *uiApp) wsOutboxFindLocked(id string) *wsOutboxItem {
	for _, it := range a.ws.outbox {
		if it != nil && it.ID == id {
			return it
		}
	}
	return nil
}

func (a *uiApp) wsRequireRunning(w http.ResponseWriter) bool {
	ws := a.ws
	ws.mu.Lock()
	running := ws.on
	ws.mu.Unlock()
	if !running {
		writeAPIError(w, errors.New("网页互传未开启，请先打开网页互传再发送"))
		return false
	}
	return true
}

// handleWebOutboxUpload 接收电脑 UI 选中的文件（请求体为原始文件流），存入发件箱。
func (a *uiApp) handleWebOutboxUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if !a.wsRequireRunning(w) {
		return
	}
	name, ok := wsCleanUploadName(r.URL.Query().Get("name"))
	if !ok {
		writeAPIError(w, errors.New("文件名无效"))
		return
	}
	if r.ContentLength > wsOutboxMaxFile {
		writeAPIError(w, errors.New("文件太大（单文件上限 8 GiB）"))
		return
	}
	dir := a.wsOutboxDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		writeAPIError(w, errors.New("无法创建发件箱目录: "+err.Error()))
		return
	}
	id := randomHex(8)
	tmp := filepath.Join(dir, "."+id+".part")
	f, err := os.Create(tmp)
	if err != nil {
		writeAPIError(w, errors.New("无法写入发件箱: "+err.Error()))
		return
	}
	n, cerr := io.Copy(f, io.LimitReader(r.Body, wsOutboxMaxFile+1))
	if cerr == nil {
		cerr = f.Close()
	} else {
		_ = f.Close()
	}
	if cerr != nil {
		_ = os.Remove(tmp)
		writeAPIError(w, errors.New("保存文件失败: "+cerr.Error()))
		return
	}
	if n > wsOutboxMaxFile {
		_ = os.Remove(tmp)
		writeAPIError(w, errors.New("文件太大（单文件上限 8 GiB）"))
		return
	}
	final := filepath.Join(dir, id+".bin")
	if err := os.Rename(tmp, final); err != nil {
		_ = os.Remove(tmp)
		writeAPIError(w, errors.New("保存文件失败: "+err.Error()))
		return
	}
	it := &wsOutboxItem{
		ID: id, Kind: "file", Name: name, Size: n, AddedAt: time.Now().UnixMilli(), path: final,
	}
	ws := a.ws
	ws.mu.Lock()
	a.wsOutboxAddLocked(it)
	ws.mu.Unlock()
	a.publishWebShare()
	writeAPIOK(w, map[string]any{"item": it.publicCopy(), "webshare": a.webShareInfo()})
}

func (it *wsOutboxItem) publicCopy() wsOutboxItem {
	if it == nil {
		return wsOutboxItem{}
	}
	cp := *it
	cp.path = ""
	return cp
}

// handleWebOutboxLink 把一条或一段文本里的 http(s) 链接放进发件箱。
func (a *uiApp) handleWebOutboxLink(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if !a.wsRequireRunning(w) {
		return
	}
	var req struct {
		URL string `json:"url"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	raw := strings.TrimSpace(req.URL)
	u, ok := normalizeLinkURL(raw)
	if !ok {
		if list := extractLinkURLs(raw); len(list) > 0 {
			u, ok = normalizeLinkURL(list[0])
		}
	}
	if !ok {
		writeAPIError(w, errors.New("请输入有效的 http / https 链接"))
		return
	}
	title := linkDisplayHost(u)
	now := time.Now().UnixMilli()
	ws := a.ws
	ws.mu.Lock()
	// 同一链接不重复出现：已存在则更新到最前面。
	for i, it := range ws.outbox {
		if it != nil && it.Kind == "link" && it.URL == u {
			ws.outbox = append(ws.outbox[:i], ws.outbox[i+1:]...)
			it.AddedAt = now
			ws.outbox = append([]*wsOutboxItem{it}, ws.outbox...)
			ws.mu.Unlock()
			a.publishWebShare()
			writeAPIOK(w, map[string]any{"item": it.publicCopy(), "webshare": a.webShareInfo()})
			return
		}
	}
	it := &wsOutboxItem{ID: randomHex(8), Kind: "link", Name: title, URL: u, AddedAt: now}
	a.wsOutboxAddLocked(it)
	ws.mu.Unlock()
	a.publishWebShare()
	writeAPIOK(w, map[string]any{"item": it.publicCopy(), "webshare": a.webShareInfo()})
}

func linkDisplayHost(raw string) string {
	p, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	host := strings.TrimPrefix(p.Hostname(), "www.")
	if host == "" {
		return raw
	}
	return host
}

func (a *uiApp) handleWebOutboxDelete(w http.ResponseWriter, r *http.Request) {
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
	ws := a.ws
	var path string
	ws.mu.Lock()
	for i, it := range ws.outbox {
		if it != nil && it.ID == strings.TrimSpace(req.ID) {
			path = it.path
			ws.outbox = append(ws.outbox[:i], ws.outbox[i+1:]...)
			break
		}
	}
	ws.mu.Unlock()
	if path != "" {
		_ = os.Remove(path)
	}
	a.publishWebShare()
	writeAPIOK(w, map[string]any{"webshare": a.webShareInfo()})
}

func (a *uiApp) handleWebOutboxClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	a.wsOutboxClear()
	a.publishWebShare()
	writeAPIOK(w, map[string]any{"webshare": a.webShareInfo()})
}

// wsE2EOutboxDownload 与 wsE2EDownload 相同，只是按发件箱条目 ID 取文件。
func (a *uiApp) wsE2EOutboxDownload(w http.ResponseWriter, r *http.Request) {
	_, sess, ok := a.wsRequireSess(w, r)
	if !ok {
		return
	}
	var req struct {
		ID  string `json:"id"`
		Off int64  `json:"off"`
		Len int64  `json:"len"`
	}
	if !wsReadEnc(w, r, &sess.key, 8192, &req) {
		return
	}
	ws := a.ws
	ws.mu.Lock()
	it := a.wsOutboxFindLocked(strings.TrimSpace(req.ID))
	var p string
	if it != nil && it.Kind == "file" {
		p = it.path
	}
	ws.mu.Unlock()
	if p == "" {
		wsFail(w, http.StatusNotFound, "文件不存在或已被移除")
		return
	}
	f, err := os.Open(p)
	if err != nil {
		wsFail(w, http.StatusNotFound, "文件无法读取")
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		wsFail(w, http.StatusInternalServerError, "读取文件失败")
		return
	}
	if req.Off < 0 || req.Off > st.Size() {
		wsFail(w, http.StatusBadRequest, "分片偏移无效")
		return
	}
	if req.Len <= 0 || req.Len > wsChunkMax {
		req.Len = wsChunkMax
	}
	if req.Off+req.Len > st.Size() {
		req.Len = st.Size() - req.Off
	}
	buf := make([]byte, req.Len)
	if req.Len > 0 {
		if _, err := f.ReadAt(buf, req.Off); err != nil && !errors.Is(err, io.EOF) {
			wsFail(w, http.StatusInternalServerError, "读取文件失败")
			return
		}
	}
	var nonce [24]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		wsFail(w, http.StatusInternalServerError, "随机数生成失败")
		return
	}
	out := make([]byte, 24, 24+len(buf)+secretbox.Overhead)
	copy(out, nonce[:])
	out = secretbox.Seal(out, buf, &nonce, &sess.key)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
	if req.Off == 0 {
		a.wsTouch(0, 1)
	}
}
