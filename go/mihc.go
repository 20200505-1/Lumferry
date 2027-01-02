// SPDX-License-Identifier: GPL-3.0-only
//
// mihc.go: 可选内置插件「小米互联」（底层协议引擎为 MIT 开源的 mi-hyperconnect-lite）。
// 插件默认关闭：不释放、不启动协议引擎；用户明确启用后才按需释放无界面后台引擎（--daemon），
// 并通过其本地认证 IPC 把设备发现、扫码登录、文件发送与妙享投屏融合进光埠快传自己的雷达和发送台。
// 引擎基于上游 MIT 源码裁剪重编译（仅保留无界面 daemon），不把它的账号数据写进光埠快传目录，
// 也不再提供或打开它的任何独立窗口；小米设备来文件的接收确认弹窗由光埠快传自己的界面完成。
package main

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

//go:embed assets/mi-hyperconnect-win64.zip
var mihcZipData []byte

const (
	mihcVersion = "2.7.0"
	mihcSource  = "https://github.com/Aurum807/mi-hyperconnect-lite"
	mihcLicense = "MIT"
	// mihcEngineBuild 标识内嵌裁剪引擎的释放版本；旧版释放目录（例如上游 16MB 原版）标记不一致时会被清理并重新释放。
	mihcEngineBuild   = "headless-lite-2.7.0-1"
	mihcEngineMarker  = ".engine-build"
	mihcEngineExeSize = 8775168
)

var mihcMu sync.Mutex

func mihcDir() string {
	return filepath.Join(hwshareDataDir(), "tools", "mi-hyperconnect")
}

func mihcExePath() string {
	return filepath.Join(mihcDir(), "mi-hyperconnect.exe")
}

func mihcEngineMarkerPath(dir string) string {
	return filepath.Join(dir, mihcEngineMarker)
}

func mihcExtractedAt(dir string) bool {
	st, err := os.Stat(filepath.Join(dir, "mi-hyperconnect.exe"))
	if err != nil || st.Size() != mihcEngineExeSize {
		return false
	}
	b, err := os.ReadFile(mihcEngineMarkerPath(dir))
	return err == nil && strings.TrimSpace(string(b)) == mihcEngineBuild
}

func mihcExtracted() bool {
	return mihcExtractedAt(mihcDir())
}

// mihcStaleExtractedAt 判断目录中是否残留旧版/不完整的释放文件（需要先清理再重新释放）。
func mihcStaleExtractedAt(dir string) bool {
	if mihcExtractedAt(dir) {
		return false
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.Name() == "mi-hyperconnect.exe" || e.Name() == mihcEngineMarker {
			return true
		}
	}
	return false
}

func mihcStaleExtracted() bool {
	return mihcStaleExtractedAt(mihcDir())
}

// mihcEnsure 把内嵌 zip 释放到本机工具目录（只释放一次；缺失或损坏时自动重建）。
func mihcEnsure() (string, error) {
	mihcMu.Lock()
	defer mihcMu.Unlock()
	return mihcEnsureAt(mihcDir())
}

// mihcEnsureAt 只解压内嵌包根目录的运行文件（引擎 exe 与许可声明）；内嵌包由构建时精简，
// 仅保留运行必需文件，不再附带上游发行包里的文档、脚本和批处理。
func mihcEnsureAt(dir string) (string, error) {
	exe := filepath.Join(dir, "mi-hyperconnect.exe")
	if mihcExtractedAt(dir) {
		return exe, nil
	}
	// 旧版释放目录（上游原版二进制或旧裁剪构建）必须先清掉，避免继续启动旧引擎。
	if err := os.RemoveAll(dir); err != nil {
		return "", fmt.Errorf("清理旧版组件失败：%w", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(mihcZipData), int64(len(mihcZipData)))
	if err != nil {
		return "", fmt.Errorf("内置组件包损坏：%w", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("创建组件目录失败：%w", err)
	}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || f.Name != filepath.Base(f.Name) || f.Name == "." || f.Name == ".." {
			continue
		}
		if err := mihcExtractFile(f, filepath.Join(dir, f.Name)); err != nil {
			return "", fmt.Errorf("释放组件文件 %s 失败：%w", f.Name, err)
		}
	}
	if st, err := os.Stat(exe); err != nil || st.Size() != mihcEngineExeSize {
		return "", errors.New("组件释放不完整，请重试")
	}
	if err := os.WriteFile(mihcEngineMarkerPath(dir), []byte(mihcEngineBuild+"\n"), 0o644); err != nil {
		return "", fmt.Errorf("写入组件版本标记失败：%w", err)
	}
	return exe, nil
}

func mihcExtractFile(f *zip.File, dest string) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	mode := os.FileMode(0o644)
	if strings.EqualFold(filepath.Ext(dest), ".exe") {
		mode = 0o755
	}
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, rc); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// mihcRemoveExtracted 删除从安装包释放出来的无界面协议引擎文件（账号凭据在独立用户目录，不受影响）。
// 调用前需确保由光埠快传拉起的后台引擎已停止，否则 Windows 会因 exe 被占用而保留旧文件。
func mihcRemoveExtracted() {
	mihcMu.Lock()
	defer mihcMu.Unlock()
	_ = os.RemoveAll(mihcDir())
}

func mihcStatusInfo() map[string]any {
	exe := mihcExePath()
	enabled := miHCPluginEnabled()
	return map[string]any{
		"available":       len(mihcZipData) > 0,
		"extracted":       mihcExtracted(),
		"pluginEnabled":   enabled,
		"pluginInstalled": mihcExtracted(),
		"version":         mihcVersion,
		"license":         mihcLicense,
		"source":          mihcSource,
		"dir":             mihcDir(),
		"exe":             exe,
		"standalone":      false,
		"fused":           true,
		"note":            "可选内置插件「小米互联」：默认关闭，不释放、不启动协议引擎。启用后由光埠快传在后台管理裁剪重编译的无界面引擎（基于 mi-hyperconnect-lite 2.7.0 MIT 源码，仅保留后台服务），把附近小米设备的发现、扫码登录、文件发送、接收确认与妙享投屏接入光埠快传自己的界面；不打开任何独立软件窗口，设备名称与接收目录沿用光埠快传设置，账号凭据加密保存在该组件自己的本机用户目录。",
	}
}

func mihcStatusPayload() map[string]any {
	out := mihcStatusInfo()
	b := mihcBridgeState.Snapshot()
	for k, v := range b {
		out[k] = v
	}
	out["pluginEnabled"] = miHCPluginEnabled()
	out["pluginInstalled"] = mihcExtracted()
	return out
}

func (a *uiApp) handleMiHCStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAPIError(w, fmt.Errorf("method not allowed"))
		return
	}
	// 插件默认关闭：未启用时不释放、不启动、不连接任何后台引擎。
	if !miHCPluginEnabled() {
		writeJSON(w, mihcStatusPayload())
		return
	}
	// 已启用：把光埠快传自己的设备名与接收目录同步给内置引擎，并确保无界面引擎在运行。
	mihcBridgeState.SetDesired(a.localName(), a.recvDirPath())
	mihcBridgeState.EnsureStarted()
	writeJSON(w, mihcStatusPayload())
}

// handleMiHCSend 统一处理融合后的全部小米互联动作（启用/停用插件、扫码登录 / 发送文件 / 妙享投屏 / 刷新 / 退出登录）。
// 不再提供打开小米互联轻量版独立窗口的动作（settings / send-ui 已移除）。
func (a *uiApp) handleMiHCSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, fmt.Errorf("method not allowed"))
		return
	}
	var req struct {
		Action string   `json:"action"`
		Device string   `json:"device"`
		Files  []string `json:"files"`
		ID     string   `json:"id"`
		Accept bool     `json:"accept"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, fmt.Errorf("参数错误：%v", err))
		return
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	fail := func(err error) {
		writeJSON(w, map[string]any{
			"ok":        false,
			"error":     err.Error(),
			"needLogin": errors.Is(err, errMiHCLoginRequired),
		})
	}
	switch action {
	case "plugin_enable":
		if len(mihcZipData) == 0 {
			fail(errors.New("安装包缺少小米互联插件资源"))
			return
		}
		if err := setMiHCPluginEnabled(true); err != nil {
			fail(fmt.Errorf("保存插件状态失败：%v", err))
			return
		}
		mihcCleanupLegacyAutostart()
		mihcBridgeState.SetDesired(a.localName(), a.recvDirPath())
		mihcBridgeState.EnablePlugin()
		writeAPIOK(w, map[string]any{"enabled": true, "message": "已启用小米互联插件：协议引擎在后台运行，不打开独立窗口"})
		return
	case "plugin_disable":
		if err := setMiHCPluginEnabled(false); err != nil {
			fail(fmt.Errorf("保存插件状态失败：%v", err))
			return
		}
		mihcBridgeState.DisablePlugin()
		writeAPIOK(w, map[string]any{"enabled": false, "message": "已停用小米互联插件：后台引擎已停止，不再随光埠快传启动"})
		return
	case "qr_cancel":
		mihcBridgeState.CancelQR()
		writeAPIOK(w, map[string]any{"cancelled": true})
		return
	}
	if !miHCPluginEnabled() {
		fail(errMiHCPluginOff)
		return
	}
	mihcBridgeState.SetDesired(a.localName(), a.recvDirPath())
	switch action {
	case "send":
		if err := mihcBridgeState.SendFiles(req.Device, req.Files); err != nil {
			fail(err)
			return
		}
		writeAPIOK(w, map[string]any{
			"sent":    true,
			"count":   len(req.Files),
			"message": fmt.Sprintf("已交给小米澎湃互联发送 %d 个文件，等待对方确认…", len(req.Files)),
		})
	case "receive_answer":
		if err := mihcBridgeState.AnswerReceiveOffer(req.ID, req.Accept); err != nil {
			fail(err)
			return
		}
		writeAPIOK(w, map[string]any{"answered": true, "accepted": req.Accept})
	case "mirror":
		if err := mihcBridgeState.StartMirror(req.Device); err != nil {
			fail(err)
			return
		}
		writeAPIOK(w, map[string]any{"started": true, "message": "正在启动小米妙享投屏…"})
	case "qr_start":
		if err := mihcBridgeState.StartQR(); err != nil {
			fail(err)
			return
		}
		writeAPIOK(w, map[string]any{"started": true, "message": "正在申请小米账号登录二维码…"})
	case "logout":
		if err := mihcBridgeState.Logout(); err != nil {
			fail(err)
			return
		}
		writeAPIOK(w, map[string]any{"message": "已退出小米账号"})
	case "refresh":
		if err := mihcBridgeState.RefreshDevices(); err != nil {
			fail(err)
			return
		}
		writeAPIOK(w, map[string]any{"message": "正在刷新附近小米设备…"})
	default:
		writeAPIError(w, fmt.Errorf("未知的小米互联动作：%s（独立窗口入口已移除）", action))
	}
}
