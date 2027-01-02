// SPDX-License-Identifier: GPL-3.0-only
//
// shellsend.go: 资源管理器右键「用光埠快传发送」的待发送队列与 /api/send/*
// 入口。右键菜单会为每个选中项调用一次 `Lumferry.exe --send "<路径>"`；
// 这里把路径（文件夹递归展开为其中的文件）放进内存队列，界面取走后进入
// 现有的待发送列表，用户选好目标设备点发送即可。
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type pendingSendItem struct {
	ID   string `json:"id"`
	Path string `json:"path"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type pendingSendStore struct {
	mu    sync.Mutex
	seq   int64
	items []pendingSendItem
}

// pendingShellSend 保存“服务尚未启动时”由 --send 传入的条目，desktopMain
// 启动完服务后会交给它的 pendingSendStore，再打开窗口。
var pendingShellSend []pendingSendItem

// popupShareSend 是 Windows 迷你分享窗专用队列：--send / 发送到 传进来的文件
// 只给分享浮窗消费，不进入主界面待发送队列，避免主界面轮询抢先取走。
var popupShareSend pendingSendStore

func (s *pendingSendStore) add(items []pendingSendItem) int {
	if s == nil || len(items) == 0 {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	seen := make(map[string]bool, len(s.items))
	for _, it := range s.items {
		seen[strings.ToLower(filepath.Clean(it.Path))] = true
	}
	n := 0
	for _, it := range items {
		key := strings.ToLower(filepath.Clean(it.Path))
		if it.Path == "" || seen[key] {
			continue
		}
		seen[key] = true
		s.seq++
		it.ID = fmt.Sprintf("s%d-%d", s.seq, time.Now().UnixNano())
		s.items = append(s.items, it)
		n++
	}
	return n
}

func (s *pendingSendStore) list() []pendingSendItem {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.items) == 0 {
		return nil
	}
	out := make([]pendingSendItem, len(s.items))
	copy(out, s.items)
	return out
}

func (s *pendingSendStore) ack(ids []string) {
	if s == nil || len(ids) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	drop := make(map[string]bool, len(ids))
	for _, id := range ids {
		drop[id] = true
	}
	kept := s.items[:0]
	for _, it := range s.items {
		if !drop[it.ID] {
			kept = append(kept, it)
		}
	}
	s.items = kept
}

// resolveShellSendPaths 把右键菜单传来的文件 / 文件夹规整为可发送的文件列表。
// 文件夹递归展开为其中的普通文件（跳过回收站等系统目录与符号链接目录）。
func resolveShellSendPaths(paths []string, maxItems int) ([]pendingSendItem, []string) {
	if maxItems <= 0 {
		maxItems = 3000
	}
	var out []pendingSendItem
	var skipped []string
	seen := map[string]bool{}
	for _, raw := range paths {
		p := strings.Trim(strings.TrimSpace(raw), `"`)
		if p == "" {
			continue
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			abs = p
		}
		st, err := os.Stat(abs)
		if err != nil {
			skipped = append(skipped, filepath.Base(abs)+"（不存在）")
			continue
		}
		if !st.IsDir() {
			if !st.Mode().IsRegular() {
				skipped = append(skipped, filepath.Base(abs)+"（不是普通文件）")
				continue
			}
			key := strings.ToLower(filepath.Clean(abs))
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, pendingSendItem{Path: abs, Name: st.Name(), Size: st.Size()})
			continue
		}
		count := 0
		_ = filepath.WalkDir(abs, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				name := strings.ToLower(d.Name())
				if path != abs && (name == "$recycle.bin" || name == "system volume information" || name == ".git") {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			if len(out) >= maxItems {
				return filepath.SkipAll
			}
			info, ierr := d.Info()
			if ierr != nil {
				return nil
			}
			key := strings.ToLower(filepath.Clean(path))
			if seen[key] {
				return nil
			}
			seen[key] = true
			out = append(out, pendingSendItem{Path: path, Name: info.Name(), Size: info.Size()})
			count++
			return nil
		})
		if count == 0 {
			skipped = append(skipped, st.Name()+"（文件夹里没有可发送的文件）")
		}
	}
	return out, skipped
}

// shellSendMain 是 `Lumferry.exe --send "<路径>"...` 的入口：
// 已有后台服务 → 直接投递到待发送队列并唤醒窗口；否则带着条目启动服务。
func shellSendMain(args []string) int {
	raw := make([]string, 0, len(args))
	for _, a := range args {
		a = strings.Trim(strings.TrimSpace(a), `"`)
		if a != "" {
			raw = append(raw, a)
		}
	}
	if len(raw) == 0 {
		return 2
	}
	if st, ok := aliveService(); ok {
		body, _ := json.Marshal(map[string]any{"paths": raw})
		client := http.Client{Timeout: 12 * time.Second}
		resp, err := client.Post(strings.TrimRight(st.URL, "/")+"/api/send/share-enqueue", "application/json", bytes.NewReader(body))
		if err != nil {
			messageBox("无法把文件加入待发送列表："+err.Error(), "光埠快传")
			return 1
		}
		data, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		var j struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &j)
		if !j.OK {
			msg := j.Error
			if msg == "" {
				msg = "服务返回错误"
			}
			messageBox("无法把文件加入待发送列表："+msg, "光埠快传")
			return 1
		}
		spawnSharePopup(st.URL)
		return 0
	}
	items, skipped := resolveShellSendPaths(raw, 3000)
	if len(items) == 0 {
		msg := "没有可发送的文件"
		if len(skipped) > 0 {
			msg += "：" + strings.Join(skipped, "、")
		}
		messageBox(msg, "光埠快传")
		return 1
	}
	pendingShellSend = items
	return desktopMain("")
}

func (a *uiApp) handleSendEnqueue(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Paths []string `json:"paths"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	items, skipped := resolveShellSendPaths(req.Paths, 3000)
	if len(items) == 0 {
		msg := "没有可发送的文件"
		if len(skipped) > 0 {
			msg += "：" + strings.Join(skipped, "、")
		}
		writeAPIError(w, errors.New(msg))
		return
	}
	n := a.pendingSend.add(items)
	a.hub.publish("pending", map[string]any{"added": n})
	writeAPIOK(w, map[string]any{"count": len(items), "added": n, "skipped": skipped})
}

func (a *uiApp) handlePendingSend(w http.ResponseWriter, r *http.Request) {
	writeAPIOK(w, map[string]any{"items": a.pendingSend.list()})
}

// handleShareEnqueue 是迷你分享窗的入队入口（与主界面待发送队列隔离）。
func (a *uiApp) handleShareEnqueue(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Paths []string `json:"paths"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	items, skipped := resolveShellSendPaths(req.Paths, 3000)
	if len(items) == 0 {
		msg := "没有可发送的文件"
		if len(skipped) > 0 {
			msg += "：" + strings.Join(skipped, "、")
		}
		writeAPIError(w, errors.New(msg))
		return
	}
	n := popupShareSend.add(items)
	writeAPIOK(w, map[string]any{"count": len(items), "added": n, "skipped": skipped})
}

func (a *uiApp) handleSharePending(w http.ResponseWriter, r *http.Request) {
	writeAPIOK(w, map[string]any{"items": popupShareSend.list()})
}

func (a *uiApp) handleShareAck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	popupShareSend.ack(req.IDs)
	writeAPIOK(w, nil)
}

func (a *uiApp) handlePendingAck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	a.pendingSend.ack(req.IDs)
	writeAPIOK(w, nil)
}
