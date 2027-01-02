// SPDX-License-Identifier: GPL-3.0-only
//
// desktopicon.go: 「桌面图标」守护 —— 在当前用户桌面创建「光埠快传」快捷方式，
// 并在后台持续监测：快捷方式被删除、被改坏、或仍指向旧版本 exe 时自动重建。
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type desktopIconStatus struct {
	Supported   bool   `json:"supported"`
	Enabled     bool   `json:"enabled"`
	Exists      bool   `json:"exists"`
	Healthy     bool   `json:"healthy"`
	State       string `json:"state"` // unsupported|off|ok|missing|stale|invalid|error
	Target      string `json:"target,omitempty"`
	Expected    string `json:"expected,omitempty"`
	Shortcut    string `json:"shortcut,omitempty"`
	Desktop     string `json:"desktop,omitempty"`
	Reason      string `json:"reason,omitempty"`
	LastCheck   int64  `json:"lastCheck,omitempty"`
	LastRepair  int64  `json:"lastRepair,omitempty"`
	AutoRepairs int    `json:"autoRepairs,omitempty"`
	Error       string `json:"error,omitempty"`

	fileSize  int64 `json:"-"`
	fileMod   int64 `json:"-"`
	lastTryMs int64 `json:"-"`
}

var (
	desktopIconMu    sync.Mutex
	desktopIconCache = desktopIconStatus{State: "off"}
)

// desktopIconSnapshot 返回后台监测缓存（供 /api/settings 直接嵌入，不触发 PowerShell）。
func desktopIconSnapshot() desktopIconStatus {
	desktopIconMu.Lock()
	defer desktopIconMu.Unlock()
	return desktopIconCache
}

func desktopIconVisibleEqual(a, b desktopIconStatus) bool {
	return a.Supported == b.Supported && a.Enabled == b.Enabled && a.Exists == b.Exists &&
		a.Healthy == b.Healthy && a.State == b.State && a.Target == b.Target &&
		a.Expected == b.Expected && a.Shortcut == b.Shortcut && a.Desktop == b.Desktop &&
		a.Reason == b.Reason && a.LastRepair == b.LastRepair && a.AutoRepairs == b.AutoRepairs &&
		a.Error == b.Error
}

// storeDesktopIconLocked 写入缓存并返回对界面可见的内容是否发生变化。
func storeDesktopIconLocked(st desktopIconStatus) bool {
	st.LastCheck = time.Now().UnixMilli()
	if st.AutoRepairs == 0 {
		st.AutoRepairs = desktopIconCache.AutoRepairs
	}
	if st.LastRepair == 0 {
		st.LastRepair = desktopIconCache.LastRepair
	}
	st.lastTryMs = desktopIconCache.lastTryMs
	changed := !desktopIconVisibleEqual(desktopIconCache, st)
	desktopIconCache = st
	return changed
}

// baseDesktopIconStatusLocked 组装与当前进程、当前配置对应的基础状态。
func baseDesktopIconStatusLocked(enabled bool) desktopIconStatus {
	exe, _ := os.Executable()
	exe = filepath.Clean(exe)
	st := desktopIconStatus{
		Supported: desktopIconSupported(),
		Enabled:   enabled,
		Expected:  exe,
	}
	if st.Supported {
		st.Shortcut = desktopIconShortcutPath()
		st.Desktop = desktopIconDesktopDir()
	}
	st.AutoRepairs = desktopIconCache.AutoRepairs
	st.LastRepair = desktopIconCache.LastRepair
	return st
}

func sameDesktopPath(a, b string) bool {
	a, b = filepath.Clean(strings.TrimSpace(a)), filepath.Clean(strings.TrimSpace(b))
	if a == "" || b == "" {
		return false
	}
	return strings.EqualFold(a, b)
}

// desktopIconIconFilePath 给当前品牌图标生成带内容哈希的专用 .ico 路径。
// 哈希文件名有两个作用：快捷方式图标不依赖 exe 路径（Explorer 对同名 exe 的旧图标有缓存），
// 且以后图标再更新时文件名随之变化，Windows 会立刻读取新图标而不会显示旧缓存。
func desktopIconIconFilePath(data []byte) string {
	sum := sha256.Sum256(data)
	return filepath.Join(hwshareDataDir(), "desktop-icon-"+hex.EncodeToString(sum[:8])+".ico")
}

var (
	desktopIconIconOnce  sync.Once
	desktopIconIconCache string
)

// desktopIconCurrentIconFile 返回当前内嵌品牌图标对应的 .ico 路径（只计算路径，不写文件）。
func desktopIconCurrentIconFile() string {
	desktopIconIconOnce.Do(func() {
		if data, err := buildAppICO(); err == nil {
			desktopIconIconCache = desktopIconIconFilePath(data)
		}
	})
	return desktopIconIconCache
}

// desktopIconEnsureIconFile 把当前品牌图标写成多尺寸 .ico（256/128/64/48/32/16），供桌面快捷方式引用。
func desktopIconEnsureIconFile() (string, error) {
	data, err := buildAppICO()
	if err != nil {
		return "", fmt.Errorf("生成桌面图标失败：%v", err)
	}
	path := desktopIconIconFilePath(data)
	if fi, err := os.Stat(path); err == nil && fi.Size() == int64(len(data)) {
		return path, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", fmt.Errorf("创建桌面图标目录失败：%v", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return "", fmt.Errorf("写入桌面图标失败：%v", err)
	}
	_ = os.Remove(path)
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("写入桌面图标失败：%v", err)
	}
	return path, nil
}

// evaluateDesktopIcon 判断快捷方式是否正指向当前 exe，且参数、图标与起始位置都正确。
func evaluateDesktopIcon(info desktopIconLnk, exe string) (healthy bool, state, reason, target string) {
	target = strings.TrimSpace(info.Target)
	if target == "" {
		return false, "invalid", "快捷方式已损坏：读取不到目标路径", target
	}
	if !sameDesktopPath(target, exe) {
		return false, "stale", "快捷方式仍指向旧位置：" + target, target
	}
	if strings.TrimSpace(info.Args) != "" {
		return false, "stale", "快捷方式带有额外启动参数，需要重建", target
	}
	icon := strings.TrimSpace(info.IconLocation)
	if icon == "" {
		return false, "stale", "快捷方式未使用当前版本图标，需要重建", target
	}
	p := icon
	if i := strings.LastIndex(p, ","); i > 0 {
		p = p[:i]
	}
	p = strings.Trim(strings.TrimSpace(p), `"`)
	if want := desktopIconCurrentIconFile(); want == "" || !sameDesktopPath(p, want) {
		return false, "stale", "快捷方式图标与当前版本不一致，需要重建", target
	}
	if wd := strings.TrimSpace(info.WorkingDirectory); wd != "" && !sameDesktopPath(wd, filepath.Dir(exe)) {
		return false, "stale", "快捷方式起始位置仍指向旧位置：" + wd, target
	}
	return true, "ok", "", target
}

func statShortcut(path string) (exists bool, size, mod int64) {
	if path == "" {
		return false, 0, 0
	}
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		return false, 0, 0
	}
	return true, fi.Size(), fi.ModTime().UnixNano()
}

// persistDesktopIconEnabled 把守护开关写入用户配置（失败只影响下次启动是否自动开启，不影响本次）。
func persistDesktopIconEnabled(on bool) {
	configMu.Lock()
	defer configMu.Unlock()
	cfg := loadConfigLocked()
	if cfg.DesktopIconOn == on {
		return
	}
	cfg.DesktopIconOn = on
	_ = saveConfigLocked(cfg)
}

// repairDesktopIconLocked 重建桌面快捷方式（调用方需持有 desktopIconMu）。
// auto=true 表示由后台监测触发，会计入自动修复次数并更新文案。
func repairDesktopIconLocked(st desktopIconStatus, auto bool) (desktopIconStatus, error) {
	st.Enabled = true
	st.LastCheck = time.Now().UnixMilli()
	st.lastTryMs = st.LastCheck
	st.AutoRepairs = desktopIconCache.AutoRepairs
	st.LastRepair = desktopIconCache.LastRepair
	iconPath, err := desktopIconEnsureIconFile()
	if err == nil {
		err = desktopIconWriteShortcut(st.Expected, iconPath, st.Shortcut)
	}
	if err != nil {
		st.Exists = false
		st.Healthy = false
		st.State = "error"
		st.Error = err.Error()
		if auto {
			st.Reason = "自动修复桌面图标失败：" + err.Error()
		} else {
			st.Reason = "创建桌面图标失败：" + err.Error()
		}
		desktopIconCache = st
		return st, err
	}
	exists, size, mod := statShortcut(st.Shortcut)
	now := time.Now().UnixMilli()
	st.Exists = exists
	st.Healthy = exists
	st.Target = st.Expected
	st.fileSize, st.fileMod = size, mod
	st.Error = ""
	st.LastRepair = now
	if auto {
		st.AutoRepairs++
		st.Reason = "已自动修复桌面图标：快捷方式曾被删除或失效，现已重新指向当前程序"
	} else {
		st.Reason = "桌面图标已就绪：指向当前程序位置，后台每 3 秒监测一次"
	}
	if exists {
		st.State = "ok"
	} else {
		st.Healthy = false
		st.State = "error"
		st.Error = "快捷方式写入后未找到文件"
		st.Reason = st.Error
	}
	desktopIconCache = st
	persistDesktopIconEnabled(true)
	return st, nil
}

// desktopIconRefresh 做一次完整检查（需要时调用 PowerShell 读取 .lnk 的真实目标）。
// autoRepair=true 时，已开启守护且图标缺失/失效会立即修复。
func desktopIconRefresh(autoRepair bool) desktopIconStatus {
	desktopIconMu.Lock()
	defer desktopIconMu.Unlock()
	cfg := loadConfig()
	st := baseDesktopIconStatusLocked(cfg.DesktopIconOn)
	st.LastCheck = time.Now().UnixMilli()
	if !st.Supported {
		st.State = "unsupported"
		st.Reason = "桌面图标添加、监测与修复目前只支持 Windows"
		storeDesktopIconLocked(st)
		desktopIconCache.State = "unsupported"
		desktopIconCache.Reason = st.Reason
		return desktopIconCache
	}
	exists, size, mod := statShortcut(st.Shortcut)
	st.Exists = exists
	st.fileSize, st.fileMod = size, mod
	if !exists {
		if st.Enabled && autoRepair {
			// 自动修复带 10 秒节流，避免连续失败时反复弹 PowerShell。
			if desktopIconCache.State == "error" && desktopIconCache.lastTryMs > 0 && time.Now().UnixMilli()-desktopIconCache.lastTryMs < 10000 && sameDesktopPath(desktopIconCache.Expected, st.Expected) {
				return desktopIconCache
			}
			out, _ := repairDesktopIconLocked(st, true)
			return out
		}
		st.Healthy = false
		if st.Enabled {
			st.State = "missing"
			st.Reason = "桌面图标已被删除或移走，等待修复"
		} else {
			st.State = "off"
			st.Reason = "尚未添加桌面图标：点「添加桌面图标」即可在桌面创建"
		}
		storeDesktopIconLocked(st)
		return desktopIconCache
	}
	info, rerr := desktopIconReadShortcut(st.Shortcut)
	if rerr != nil {
		st.Error = rerr.Error()
		st.Healthy = false
		st.Target = ""
		if st.Enabled && autoRepair {
			return repairOrErrorLocked(st, autoRepair, true)
		}
		st.State = "invalid"
		st.Reason = "无法读取桌面快捷方式：" + rerr.Error()
		storeDesktopIconLocked(st)
		return desktopIconCache
	}
	healthy, state, reason, target := evaluateDesktopIcon(info, st.Expected)
	st.Healthy = healthy
	st.Target = target
	if healthy {
		if st.Enabled {
			st.State = "ok"
			st.Reason = "运行正常：桌面快捷方式指向当前程序，后台每 3 秒监测"
		} else {
			st.State = "off"
			st.Reason = "桌面上已有「光埠快传」快捷方式，但未开启自动监测；点「立即修复」可重建并开启守护"
		}
		storeDesktopIconLocked(st)
		return desktopIconCache
	}
	if st.Enabled && autoRepair {
		st.State = state
		st.Reason = reason
		return repairOrErrorLocked(st, autoRepair, false)
	}
	st.State = state
	if st.Enabled {
		st.Reason = reason + "；后台监测将在稍后自动修复"
	} else {
		st.Reason = reason + "；点「立即修复」可重建并开启守护"
	}
	storeDesktopIconLocked(st)
	return desktopIconCache
}

func repairOrErrorLocked(st desktopIconStatus, auto bool, fromReadError bool) desktopIconStatus {
	prevState, prevReason := st.State, st.Reason
	out, err := repairDesktopIconLocked(st, auto)
	if err == nil {
		return out
	}
	if fromReadError {
		out.State = "invalid"
	}
	if prevState == "stale" || prevState == "invalid" {
		out.State = prevState
	}
	if prevReason != "" {
		out.Reason = prevReason + "；自动修复失败：" + err.Error()
	}
	desktopIconCache = out
	return out
}

// desktopIconWatchTick 是后台每 3 秒执行一次的轻量监测：
// 正常情况下只做一次 os.Stat；只有文件变化、缺失/失效或 exe 路径变化时才读取或重建快捷方式。
func desktopIconWatchTick() (desktopIconStatus, bool) {
	desktopIconMu.Lock()
	defer desktopIconMu.Unlock()
	cfg := loadConfig()
	st := baseDesktopIconStatusLocked(cfg.DesktopIconOn)
	st.LastCheck = time.Now().UnixMilli()
	if !st.Supported {
		st.State = "unsupported"
		st.Reason = "桌面图标添加、监测与修复目前只支持 Windows"
		changed := storeDesktopIconLocked(st)
		return desktopIconCache, changed
	}
	exists, size, mod := statShortcut(st.Shortcut)
	st.Exists = exists
	if !st.Enabled {
		st.Healthy = false
		st.State = "off"
		st.Target = ""
		st.Reason = "尚未添加桌面图标：点「添加桌面图标」即可在桌面创建"
		if exists {
			st.Reason = "桌面上已有「光埠快传」快捷方式（未开启自动监测）；点「立即修复」可重建并开启守护"
		}
		changed := storeDesktopIconLocked(st)
		return desktopIconCache, changed
	}
	if !exists {
		// 删除后立即自动修复；若上次修复失败则 10 秒内不重复尝试。
		if desktopIconCache.State == "error" && desktopIconCache.lastTryMs > 0 && time.Now().UnixMilli()-desktopIconCache.lastTryMs < 10000 && sameDesktopPath(desktopIconCache.Expected, st.Expected) {
			return desktopIconCache, false
		}
		out, _ := repairDesktopIconLocked(st, true)
		return out, true
	}
	// 文件存在且自上次健康检查以来未变化、exe 路径也未变 → 无需任何额外动作。
	if desktopIconCache.Enabled && desktopIconCache.Healthy && desktopIconCache.Exists &&
		sameDesktopPath(desktopIconCache.Expected, st.Expected) &&
		desktopIconCache.fileSize == size && desktopIconCache.fileMod == mod {
		desktopIconCache.LastCheck = st.LastCheck
		return desktopIconCache, false
	}
	info, rerr := desktopIconReadShortcut(st.Shortcut)
	if rerr != nil {
		st.Error = rerr.Error()
		st.Healthy = false
		st.fileSize, st.fileMod = size, mod
		st.State = "invalid"
		st.Reason = "无法读取桌面快捷方式：" + rerr.Error()
		return repairOrErrorLocked(st, true, true), true
	}
	healthy, state, reason, target := evaluateDesktopIcon(info, st.Expected)
	st.Target = target
	st.fileSize, st.fileMod = size, mod
	if healthy {
		st.Healthy = true
		st.State = "ok"
		st.Reason = "运行正常：桌面快捷方式指向当前程序，后台每 3 秒监测"
		changed := storeDesktopIconLocked(st)
		return desktopIconCache, changed
	}
	st.Healthy = false
	st.State = state
	st.Reason = reason
	return repairOrErrorLocked(st, true, false), true
}

// desktopIconInstall 手动添加 / 立即修复桌面图标：总是把快捷方式重建为指向当前 exe，并开启守护。
func desktopIconInstall() (desktopIconStatus, error) {
	desktopIconMu.Lock()
	defer desktopIconMu.Unlock()
	st := baseDesktopIconStatusLocked(true)
	if !st.Supported {
		return st, errors.New("桌面图标添加、监测与修复目前只支持 Windows")
	}
	out, err := repairDesktopIconLocked(st, false)
	return out, err
}

// desktopIconRemove 移除桌面快捷方式并关闭守护（不会删除 exe 或其他数据）。
func desktopIconRemove() (desktopIconStatus, error) {
	desktopIconMu.Lock()
	defer desktopIconMu.Unlock()
	st := baseDesktopIconStatusLocked(false)
	if !st.Supported {
		return st, errors.New("桌面图标添加、监测与修复目前只支持 Windows")
	}
	if err := desktopIconDeleteShortcut(st.Shortcut); err != nil {
		st.State = "error"
		st.Error = err.Error()
		st.Reason = "移除桌面图标失败：" + err.Error()
		storeDesktopIconLocked(st)
		return desktopIconCache, err
	}
	persistDesktopIconEnabled(false)
	st.Exists = false
	st.Healthy = false
	st.State = "off"
	st.Target = ""
	st.Reason = "已移除桌面图标，自动监测已关闭"
	storeDesktopIconLocked(st)
	return desktopIconCache, nil
}

// startDesktopIconWatcher 在桌面端后台每 3 秒监测一次桌面图标；状态变化时通过 SSE 推给界面。
func startDesktopIconWatcher(app *uiApp, quit <-chan struct{}) {
	go func() {
		publish := func() {
			st, changed := desktopIconWatchTick()
			if changed {
				app.hub.publish("desktopIcon", st)
			}
		}
		publish()
		t := time.NewTicker(3 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-quit:
				return
			case <-t.C:
				publish()
			}
		}
	}()
}

func (a *uiApp) handleDesktopIcon(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		st := desktopIconRefresh(false)
		writeJSON(w, map[string]any{"ok": true, "desktopIcon": st})
		return
	case http.MethodPost:
	default:
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Action string `json:"action"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	var (
		st  desktopIconStatus
		err error
	)
	switch action {
	case "add", "repair":
		st, err = desktopIconInstall()
	case "remove":
		st, err = desktopIconRemove()
	case "check":
		st = desktopIconRefresh(true)
	default:
		err = errors.New("未知的桌面图标操作")
	}
	st = desktopIconSnapshot()
	a.hub.publish("desktopIcon", st)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	writeAPIOK(w, map[string]any{"desktopIcon": st, "settings": a.settingsPayload()})
}
