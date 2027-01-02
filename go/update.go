// SPDX-License-Identifier: GPL-3.0-only
//
// update.go: 检查更新与自更新。
//
// 更新链路：
//  1. GET 公开静态清单 latest.json（GitHub Raw → GitHub Pages → Gitee 镜像，依次尝试）。
//  2. 前端展示版本说明；用户点击后才下载，优先选择与当前版本匹配的 LBPATCH1 增量补丁，
//     没有对应补丁则下载完整 exe。
//  3. 下载到 %LOCALAPPDATA%\Lumferry\update，校验大小与 SHA-256；补丁在当前 exe 上
//     应用后再次校验目标 SHA-256，写入 LinkBeam.exe.new。
//  4. 用户点击“重启并更新”后，通过一个一次性 PowerShell 脚本等待本程序退出，仅覆盖
//     原安装位置的 LinkBeam.exe，然后重新启动。用户配置、保存目录、身份密钥、工具
//     缓存与已收到的文件均不在更新范围内，保持原样。
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

type updateAsset struct {
	File         string   `json:"file"`
	URL          string   `json:"url"`
	Mirrors      []string `json:"mirrors,omitempty"`
	Size         int64    `json:"size"`
	SHA256       string   `json:"sha256"`
	TargetSHA256 string   `json:"targetSha256,omitempty"`
	TargetSize   int64    `json:"targetSize,omitempty"`
}

type updatePatch struct {
	From string `json:"from"`
	updateAsset
}

type updateManifest struct {
	Version     string        `json:"version"`
	VersionCode int           `json:"version_code,omitempty"`
	Released    string        `json:"released,omitempty"`
	Notes       []string      `json:"notes,omitempty"`
	Full        updateAsset   `json:"full"`
	Patches     []updatePatch `json:"patches,omitempty"`
}

type updateState struct {
	OK             bool        `json:"ok"`
	Phase          string      `json:"phase"` // idle|checking|available|uptodate|downloading|verifying|applying|ready|error
	CurrentVersion string      `json:"currentVersion"`
	LatestVersion  string      `json:"latestVersion,omitempty"`
	HasUpdate      bool        `json:"hasUpdate"`
	Delta          bool        `json:"delta"`
	Asset          updateAsset `json:"asset,omitempty"`
	Notes          []string    `json:"notes,omitempty"`
	Released       string      `json:"released,omitempty"`
	Progress       float64     `json:"progress"`
	Downloaded     int64       `json:"downloaded"`
	Total          int64       `json:"total"`
	Message        string      `json:"message,omitempty"`
	Error          string      `json:"error,omitempty"`
	Source         string      `json:"source,omitempty"`
	CheckedAt      int64       `json:"checkedAt,omitempty"`
}

type updateStore struct {
	mu       sync.Mutex
	state    updateState
	manifest *updateManifest
	baseURL  string
	running  bool
}

var (
	updateManifestClient = &http.Client{Timeout: 8 * time.Second}
	updateDownloadClient = &http.Client{Timeout: 4 * time.Minute}
)

func updateURLOverride() string {
	return strings.TrimSpace(os.Getenv("LINKBEAM_UPDATE_URL"))
}

func updateDir() string {
	return filepath.Join(hwshareDataDir(), "update")
}

func (a *uiApp) updateSnapshot() updateState {
	a.upd.mu.Lock()
	defer a.upd.mu.Unlock()
	st := a.upd.state
	st.CurrentVersion = appVersion
	st.Notes = append([]string(nil), st.Notes...)
	st.Asset.Mirrors = append([]string(nil), st.Asset.Mirrors...)
	if st.Phase != "" && st.Phase != "checking" {
		st.OK = st.Error == ""
	}
	return st
}

func (a *uiApp) setUpdateState(fn func(*updateState)) {
	a.upd.mu.Lock()
	if a.upd.state.CurrentVersion == "" {
		a.upd.state.CurrentVersion = appVersion
	}
	fn(&a.upd.state)
	st := a.upd.state
	st.CurrentVersion = appVersion
	a.upd.mu.Unlock()
	a.hub.publish("update", st)
}

func (a *uiApp) handleUpdateState(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	st := a.updateSnapshot()
	if st.Phase == "" {
		st.Phase = "idle"
		st.OK = true
	}
	writeJSON(w, st)
}

func (a *uiApp) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		http.Error(w, "GET/POST only", http.StatusMethodNotAllowed)
		return
	}
	st := a.checkForUpdate()
	writeJSON(w, st)
}

// checkForUpdate 拉取清单并比较版本；不下载任何更新内容。
func (a *uiApp) checkForUpdate() updateState {
	st := a.updateSnapshot()
	if st.Phase == "downloading" || st.Phase == "verifying" || st.Phase == "applying" || st.Phase == "ready" {
		return st
	}
	a.setUpdateState(func(s *updateState) {
		*s = updateState{Phase: "checking", CurrentVersion: appVersion, Message: "正在检查更新…", OK: true}
	})
	m, source, err := fetchUpdateManifest(updateManifestURLs(), updateManifestClient)
	if err != nil {
		a.setUpdateState(func(s *updateState) {
			s.Phase = "error"
			s.OK = false
			s.Error = "检查更新失败：" + err.Error()
			s.CheckedAt = time.Now().UnixMilli()
		})
		return a.updateSnapshot()
	}
	asset, delta := chooseUpdateAsset(m, appVersion)
	hasUpdate := compareVersions(m.Version, appVersion) > 0 && asset.URL != ""
	a.upd.mu.Lock()
	a.upd.manifest = &m
	a.upd.baseURL = source
	a.upd.mu.Unlock()
	a.setUpdateState(func(s *updateState) {
		s.Phase = "uptodate"
		s.OK = true
		s.LatestVersion = m.Version
		s.HasUpdate = hasUpdate
		s.Delta = delta
		s.Asset = asset
		s.Notes = append([]string(nil), m.Notes...)
		s.Released = m.Released
		s.Source = source
		s.CheckedAt = time.Now().UnixMilli()
		s.Progress = 0
		s.Downloaded = 0
		s.Total = asset.Size
		if hasUpdate {
			s.Phase = "available"
			s.Message = "发现新版本 " + m.Version
		} else {
			s.Message = "已是最新版本"
		}
	})
	return a.updateSnapshot()
}

func (a *uiApp) handleUpdateApply(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	st := a.updateSnapshot()
	if st.Phase == "downloading" || st.Phase == "verifying" || st.Phase == "applying" || st.Phase == "ready" {
		writeJSON(w, map[string]any{"ok": true, "started": false, "state": st})
		return
	}
	if st.Phase != "available" {
		st = a.checkForUpdate()
		if !st.HasUpdate {
			writeJSON(w, map[string]any{"ok": st.Error == "", "started": false, "state": st})
			return
		}
	}
	a.upd.mu.Lock()
	if a.upd.running {
		a.upd.mu.Unlock()
		writeJSON(w, map[string]any{"ok": true, "started": false, "state": a.updateSnapshot()})
		return
	}
	a.upd.running = true
	a.upd.mu.Unlock()
	go func() {
		defer func() {
			a.upd.mu.Lock()
			a.upd.running = false
			a.upd.mu.Unlock()
		}()
		a.applyUpdateAsync()
	}()
	writeJSON(w, map[string]any{"ok": true, "started": true})
}

func (a *uiApp) applyUpdateAsync() {
	exe, err := os.Executable()
	if err != nil {
		a.setUpdateState(func(s *updateState) {
			s.Phase = "error"
			s.OK = false
			s.Error = "无法定位当前程序：" + err.Error()
		})
		return
	}
	a.applyUpdateTo(updateDir(), exe)
}

// applyUpdateTo 是自更新的核心实现，目录与当前 exe 路径可注入以便测试。
func (a *uiApp) applyUpdateTo(dir, exePath string) {
	a.upd.mu.Lock()
	m := a.upd.manifest
	base := a.upd.baseURL
	delta := a.upd.state.Delta
	asset := a.upd.state.Asset
	a.upd.mu.Unlock()
	if m == nil {
		a.setUpdateState(func(s *updateState) { s.Phase = "error"; s.OK = false; s.Error = "尚未检查更新" })
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		a.setUpdateState(func(s *updateState) {
			s.Phase = "error"
			s.OK = false
			s.Error = "无法创建更新目录：" + err.Error()
		})
		return
	}

	fail := func(msg string) {
		a.setUpdateState(func(s *updateState) { s.Phase = "error"; s.OK = false; s.Error = msg; s.Message = "" })
	}
	for {
		data, err := a.downloadUpdateAsset(dir, asset, base)
		if err != nil {
			fail("下载更新失败：" + err.Error())
			return
		}
		a.setUpdateState(func(s *updateState) { s.Phase = "verifying"; s.Message = "正在校验更新包…" })
		if err := verifyAssetBytes(data, asset); err != nil {
			fail("更新包校验失败：" + err.Error())
			return
		}

		var staged []byte
		if delta {
			a.setUpdateState(func(s *updateState) { s.Phase = "applying"; s.Message = "正在应用增量补丁…" })
			oldExe, rerr := os.ReadFile(exePath)
			if rerr != nil {
				fail("读取当前程序失败：" + rerr.Error())
				return
			}
			staged, err = ApplyPatch(oldExe, data)
			if err != nil {
				// 补丁不适用（例如当前 exe 被手动替换过）→ 自动回退完整包一次。
				if m.Full.URL != "" {
					a.setUpdateState(func(s *updateState) {
						s.Message = "增量补丁不适用，正在回退完整安装包…"
					})
					delta = false
					asset = m.Full
					a.upd.mu.Lock()
					a.upd.state.Delta = false
					a.upd.state.Asset = m.Full
					a.upd.mu.Unlock()
					continue
				}
				fail("应用增量补丁失败：" + err.Error())
				return
			}
			if asset.TargetSHA256 != "" {
				if err := verifySHA256(staged, asset.TargetSHA256); err != nil {
					fail("补丁目标文件校验失败：" + err.Error())
					return
				}
			}
			if asset.TargetSize > 0 && int64(len(staged)) != asset.TargetSize {
				fail("补丁目标文件大小不符")
				return
			}
		} else {
			staged = data
		}

		stagedPath := filepath.Join(dir, "LinkBeam.exe.new")
		tmp := stagedPath + ".tmp"
		if err := os.WriteFile(tmp, staged, 0o755); err != nil {
			fail("写入更新文件失败：" + err.Error())
			return
		}
		_ = os.Remove(stagedPath)
		if err := os.Rename(tmp, stagedPath); err != nil {
			fail("保存更新文件失败：" + err.Error())
			return
		}
		meta := map[string]any{
			"version": m.Version, "from": appVersion, "delta": delta,
			"sha256": fmt.Sprintf("%x", sha256.Sum256(staged)), "size": len(staged),
			"stagedAt": time.Now().Unix(),
		}
		if mb, e := json.MarshalIndent(meta, "", "  "); e == nil {
			_ = os.WriteFile(filepath.Join(dir, "staged.json"), mb, 0o644)
		}
		a.setUpdateState(func(s *updateState) {
			s.Phase = "ready"
			s.OK = true
			s.Delta = delta
			s.Asset = asset
			s.Progress = 100
			s.Message = "更新 " + m.Version + " 已就绪，重启后完成安装"
			s.Error = ""
		})
		return
	}
}

// downloadUpdateAsset 依次尝试主地址与镜像，把文件写入磁盘并汇报进度。
func (a *uiApp) downloadUpdateAsset(dir string, asset updateAsset, base string) ([]byte, error) {
	urls := assetURLs(asset, base)
	if len(urls) == 0 {
		return nil, errors.New("清单未提供下载地址")
	}
	var lastErr error
	for _, raw := range urls {
		u, err := url.Parse(raw)
		if err != nil || !allowedUpdateURL(u) {
			lastErr = fmt.Errorf("不安全的更新地址：%s", raw)
			continue
		}
		data, err := a.downloadURL(u.String(), asset.Size)
		if err == nil {
			return data, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("没有可用的下载地址")
	}
	return nil, lastErr
}

func (a *uiApp) downloadURL(raw string, expectSize int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Lumferry/"+appVersion)
	req.Header.Set("Accept", "application/octet-stream")
	resp, err := updateDownloadClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	limit := int64(128 << 20)
	if expectSize > 0 && expectSize < limit {
		limit = expectSize + (1 << 20)
	}
	total := resp.ContentLength
	if total <= 0 {
		total = expectSize
	}
	a.setUpdateState(func(s *updateState) {
		s.Phase = "downloading"
		s.OK = true
		s.Progress = 0
		s.Downloaded = 0
		s.Total = total
		s.Message = "正在下载更新…"
		s.Error = ""
	})
	buf := make([]byte, 64*1024)
	var out []byte
	lastPush := time.Now()
	var lastN int
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			out = append(out, buf[:n]...)
			if int64(len(out)) > limit {
				return nil, errors.New("更新文件超出预期大小")
			}
			if time.Since(lastPush) > 120*time.Millisecond {
				lastPush = time.Now()
				lastN = len(out)
				a.pushDownloadProgress(lastN, total)
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				break
			}
			return nil, rerr
		}
	}
	a.pushDownloadProgress(len(out), total)
	if expectSize > 0 && int64(len(out)) != expectSize {
		return nil, fmt.Errorf("大小不符（期望 %d，实际 %d）", expectSize, len(out))
	}
	return out, nil
}

func (a *uiApp) pushDownloadProgress(n int, total int64) {
	var pct float64
	if total > 0 {
		pct = float64(n) * 100 / float64(total)
		if pct > 99.9 {
			pct = 99.9
		}
	}
	a.setUpdateState(func(s *updateState) {
		s.Phase = "downloading"
		s.OK = true
		s.Downloaded = int64(n)
		if total > 0 {
			s.Total = total
		}
		s.Progress = pct
		s.Message = "正在下载更新…"
	})
}

func assetURLs(asset updateAsset, base string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		if base != "" {
			if b, err := url.Parse(base); err == nil {
				if r, err := url.Parse(raw); err == nil {
					raw = b.ResolveReference(r).String()
				}
			}
		}
		if !seen[raw] {
			seen[raw] = true
			out = append(out, raw)
		}
	}
	add(asset.URL)
	for _, m := range asset.Mirrors {
		add(m)
	}
	return out
}

func allowedUpdateURL(u *url.URL) bool {
	if u == nil || u.Host == "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	if u.Scheme == "http" {
		host := u.Hostname()
		if host == "localhost" || host == "127.0.0.1" || host == "::1" || net.ParseIP(host).IsLoopback() {
			return true
		}
		// 开发/测试显式覆盖清单地址时允许其同源 HTTP。
		if updateURLOverride() != "" {
			return true
		}
	}
	return false
}

func verifySHA256(data []byte, want string) error {
	want = strings.ToLower(strings.TrimSpace(want))
	if want == "" {
		return nil
	}
	got := sha256.Sum256(data)
	if hex.EncodeToString(got[:]) != want {
		return errors.New("SHA-256 不匹配")
	}
	return nil
}

func verifyAssetBytes(data []byte, asset updateAsset) error {
	if asset.Size > 0 && int64(len(data)) != asset.Size {
		return fmt.Errorf("大小不符（期望 %d，实际 %d）", asset.Size, len(data))
	}
	if asset.SHA256 == "" {
		return errors.New("清单缺少 SHA-256 校验值")
	}
	if err := verifySHA256(data, asset.SHA256); err != nil {
		return err
	}
	return nil
}

func fetchUpdateManifest(urls []string, client *http.Client) (updateManifest, string, error) {
	type result struct {
		src string
		man updateManifest
		err string
	}
	ch := make(chan result, len(urls))
	for _, raw := range urls {
		go func(raw string) {
			u, err := url.Parse(raw)
			if err != nil || !allowedUpdateURL(u) {
				ch <- result{err: "地址无效 " + raw}
				return
			}
			req, err := http.NewRequest(http.MethodGet, u.String(), nil)
			if err != nil {
				ch <- result{err: err.Error()}
				return
			}
			req.Header.Set("User-Agent", "Lumferry/"+appVersion)
			req.Header.Set("Accept", "application/json")
			req.Header.Set("Cache-Control", "no-cache")
			resp, err := client.Do(req)
			if err != nil {
				ch <- result{err: err.Error()}
				return
			}
			body, rerr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			_ = resp.Body.Close()
			if rerr != nil {
				ch <- result{err: rerr.Error()}
				return
			}
			if resp.StatusCode != http.StatusOK {
				ch <- result{err: fmt.Sprintf("HTTP %d", resp.StatusCode)}
				return
			}
			var m updateManifest
			if err := json.Unmarshal(body, &m); err != nil {
				ch <- result{err: "清单格式无效"}
				return
			}
			if strings.TrimSpace(m.Version) == "" || (m.Full.URL == "" && len(m.Patches) == 0) {
				ch <- result{err: "清单内容不完整"}
				return
			}
			ch <- result{src: u.String(), man: m}
		}(raw)
	}
	var errs []string
	for range urls {
		r := <-ch
		if r.err == "" {
			return r.man, r.src, nil
		}
		errs = append(errs, r.err)
	}
	if len(errs) > 3 {
		errs = errs[:3]
	}
	return updateManifest{}, "", errors.New(strings.Join(errs, "；"))
}

// chooseUpdateAsset 优先选择从当前版本出发的增量补丁，否则退回完整包。
func chooseUpdateAsset(m updateManifest, current string) (updateAsset, bool) {
	for _, p := range m.Patches {
		if compareVersions(strings.TrimPrefix(p.From, "v"), strings.TrimPrefix(current, "v")) == 0 && p.URL != "" {
			return p.updateAsset, true
		}
	}
	return m.Full, false
}

// compareVersions 比较点分数字版本号：a>b 返回 1，相等返回 0，a<b 返回 -1。
func compareVersions(a, b string) int {
	norm := func(s string) []int {
		s = strings.TrimPrefix(strings.TrimSpace(s), "v")
		if i := strings.IndexAny(s, "-+"); i >= 0 {
			s = s[:i]
		}
		parts := strings.Split(s, ".")
		out := make([]int, len(parts))
		for i, p := range parts {
			n := 0
			for _, r := range p {
				if r < '0' || r > '9' {
					break
				}
				n = n*10 + int(r-'0')
			}
			out[i] = n
		}
		return out
	}
	pa, pb := norm(a), norm(b)
	max := len(pa)
	if len(pb) > max {
		max = len(pb)
	}
	for i := 0; i < max; i++ {
		var x, y int
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		if x > y {
			return 1
		}
		if x < y {
			return -1
		}
	}
	return 0
}

func (a *uiApp) handleUpdateRestart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	st := a.updateSnapshot()
	if st.Phase != "ready" {
		writeJSON(w, map[string]any{"ok": false, "error": "更新尚未准备好，请先下载更新"})
		return
	}
	staged := filepath.Join(updateDir(), "LinkBeam.exe.new")
	if _, err := os.Stat(staged); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "更新文件不存在，请重新下载"})
		return
	}
	if runtime.GOOS != "windows" {
		writeJSON(w, map[string]any{"ok": false, "error": "自更新仅支持 Windows"})
		return
	}
	exe, err := os.Executable()
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "无法定位当前程序"})
		return
	}
	script, err := writeUpdateScript(updateDir(), exe, staged)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "准备更新脚本失败：" + err.Error()})
		return
	}
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-WindowStyle", "Hidden", "-File", script)
	if err := cmd.Start(); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "启动更新脚本失败：" + err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "restarting": true, "message": "正在重启并完成更新…"})
	go func() {
		time.Sleep(450 * time.Millisecond)
		if a.onQuit != nil {
			a.onQuit()
			return
		}
		a.shutdown()
		os.Exit(0)
	}()
}

// writeUpdateScript 生成「先清旧版再覆盖」更新脚本：按当前 exe 文件名动态等待退出并强制结束残留进程，
// 删除原安装的 exe 后再写入新版，并清理历史备份/旧程序名残留；不改动同目录其他工具与用户文件，
// 也不触碰 %LOCALAPPDATA%\Lumferry 下的配置、身份、保存目录设置和已收到文件。
func writeUpdateScript(dir, exe, staged string) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	logPath := filepath.Join(dir, "apply.log")
	scriptPath := filepath.Join(dir, "apply_update.ps1")
	q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	workdir := filepath.Dir(exe)
	script := `$ErrorActionPreference = 'Stop'
$exe = ` + q(exe) + `
$staged = ` + q(staged) + `
$log = ` + q(logPath) + `
$wd = ` + q(workdir) + `
$name = [IO.Path]::GetFileName($exe)
function Write-UpdateLog([string]$m) {
  try { Add-Content -LiteralPath $log -Value ("[{0}] {1}" -f (Get-Date -Format 'yyyy-MM-dd HH:mm:ss'), $m) -Encoding UTF8 } catch {}
}
function Get-Running {
  $safe = $name.Replace("'", "''")
  return @(Get-CimInstance Win32_Process -Filter ("Name='" + $safe + "'") -ErrorAction SilentlyContinue | Where-Object { $_.ExecutablePath -and ($_.ExecutablePath -ieq $exe) })
}
Write-UpdateLog ("update helper started: " + $name)
$deadline = (Get-Date).AddSeconds(25)
while ((Get-Date) -lt $deadline) {
  if ((Get-Running).Count -eq 0) { break }
  Start-Sleep -Milliseconds 250
}
foreach ($p in (Get-Running)) {
  try { Stop-Process -Id $p.ProcessId -Force -ErrorAction SilentlyContinue; Write-UpdateLog ("stopped pid " + $p.ProcessId) } catch {}
}
Start-Sleep -Milliseconds 500

# 1) 先删除原安装的旧版本 exe；被占用时退化为改名到 .old 后继续覆盖。
$removed = $false
for ($i = 0; $i -lt 20; $i++) {
  try {
    if (Test-Path -LiteralPath $exe) { Remove-Item -LiteralPath $exe -Force -ErrorAction Stop }
    $removed = $true
    Write-UpdateLog ("removed old " + $name)
    break
  } catch {
    Write-UpdateLog ("remove retry " + $i + ": " + $_.Exception.Message)
    Start-Sleep -Milliseconds 300
  }
}
if (-not $removed) {
  try {
    Move-Item -LiteralPath $exe -Destination ($exe + '.old') -Force -ErrorAction Stop
    Write-UpdateLog ("old " + $name + " moved aside")
  } catch {
    Write-UpdateLog ("move aside skipped: " + $_.Exception.Message)
  }
}

# 2) 写入新版 exe 并校验大小。
$ok = $false
for ($i = 0; $i -lt 20; $i++) {
  try {
    Copy-Item -LiteralPath $staged -Destination $exe -Force -ErrorAction Stop
    $ok = $true
    break
  } catch {
    Write-UpdateLog ("copy retry " + $i + ": " + $_.Exception.Message)
    Start-Sleep -Milliseconds 300
  }
}
if (-not $ok) {
  Write-UpdateLog "update FAILED: could not replace exe"
  if (-not (Test-Path -LiteralPath $exe) -and (Test-Path -LiteralPath ($exe + '.old'))) {
    try { Move-Item -LiteralPath ($exe + '.old') -Destination $exe -Force -ErrorAction Stop; Write-UpdateLog "restored previous exe" } catch {}
  }
  exit 1
}
Remove-Item -LiteralPath $staged -Force -ErrorAction SilentlyContinue

# 3) 清理旧备份、被挪开的旧版以及迁移前的旧程序名残留（不删除当前 exe 与其他工具）。
$stale = @(($name + '.bak'), ($name + '.old'), 'LinkBeam.exe.bak', 'LinkBeam.exe.old', 'Lumferry.exe.bak')
if ($name -ine 'LinkBeam.exe') { $stale += 'LinkBeam.exe' }
foreach ($f in $stale) {
  $p = Join-Path $wd $f
  if (($p -ine $exe) -and (Test-Path -LiteralPath $p)) {
    try {
      Remove-Item -LiteralPath $p -Force -ErrorAction Stop
      Write-UpdateLog ("removed stale: " + $f)
    } catch {
      Write-UpdateLog ("stale cleanup skipped (" + $f + "): " + $_.Exception.Message)
    }
  }
}
Write-UpdateLog ("replaced " + $name + "; launching")
Start-Process -FilePath $exe -WorkingDirectory $wd
exit 0
`
	if err := os.WriteFile(scriptPath, []byte(script), 0o600); err != nil {
		return "", err
	}
	return scriptPath, nil
}
