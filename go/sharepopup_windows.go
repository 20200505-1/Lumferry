// SPDX-License-Identifier: GPL-3.0-only

//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"github.com/jchv/go-webview2/pkg/edge"
)

// 紧凑「发送到手机」迷你分享窗：资源管理器右键 / 发送到 调用 --send 后弹出，
// 只展示待发送文件与可选设备，点一下即发送；与主界面共享同一套发送后端。

const shareWinClassName = "LinkBeamSharePopup"

var (
	shareHost      *uiWindowHost
	shareWndProcPt = syscall.NewCallback(shareWndProc)
)

func spawnSharePopup(url string) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	u := strings.TrimRight(url, "/") + "/share-popup"
	cmd := exec.Command(exe, "-share-child", u)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Start()
}

func closeSharePopup() {
	h, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(u16(shareWinClassName))), 0)
	if h != 0 {
		procPostMessageW.Call(h, wmClose, 0, 0)
	}
}

func acquireSingleShareWindow() bool {
	h, _, lastErr := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(u16(`Local\LinkBeamSharePopup`))))
	if h == 0 {
		return true
	}
	return !errors.Is(lastErr, syscall.Errno(errorAlreadyExists))
}

func shareWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmNCCalcSize:
		return 0
	case wmSize:
		if shareHost != nil && shareHost.chromium != nil {
			shareHost.chromium.Resize()
		}
		return 0
	case wmMove:
		if shareHost != nil && shareHost.chromium != nil {
			_ = shareHost.chromium.NotifyParentWindowPositionChanged()
		}
		return 0
	case wmClose:
		procDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

func handleShareWinMessage(hwnd uintptr, raw string) {
	var m struct {
		Type   string `json:"type"`
		Action string `json:"action"`
	}
	if err := json.Unmarshal([]byte(raw), &m); err != nil || m.Type != "sharewin" {
		return
	}
	switch m.Action {
	case "close":
		procPostMessageW.Call(hwnd, wmClose, 0, 0)
	case "drag":
		procReleaseCapture.Call()
		procSendMessageW.Call(hwnd, wmNCLButtonDown, htCaption, 0)
	}
}

func runShareWindow(url string) int {
	lockOSThread()
	procSetProcessDPIAware.Call()

	if !acquireSingleShareWindow() {
		old, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(u16(shareWinClassName))), 0)
		if old != 0 {
			procShowWindow.Call(old, swRestore)
			procSetForegroundWindow.Call(old)
		}
		return 0
	}

	hInst, _, _ := procGetModuleHandleW.Call(0)
	iconPath := ensureAppIcon()
	icon, _, _ := procLoadImageW.Call(0, uintptr(unsafe.Pointer(u16(iconPath))), imageIcon, 0, 0, lrLoadFromFile)
	iconSm, _, _ := procLoadImageW.Call(0, uintptr(unsafe.Pointer(u16(iconPath))), imageIcon, 16, 16, lrLoadFromFile)
	if icon == 0 {
		icon, _, _ = procLoadIconW.Call(0, 32512)
	}
	cursor, _, _ := procLoadCursorW.Call(0, 32512)
	bgBrush, _, _ := procCreateSolidBrush.Call(0x00FFF5EE)
	className := u16(shareWinClassName)
	wc := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		Style:         csDropShadow,
		LpfnWndProc:   shareWndProcPt,
		HInstance:     hInst,
		HIcon:         icon,
		HCursor:       cursor,
		HbrBackground: bgBrush,
		LpszClassName: className,
		HIconSm:       iconSm,
	}
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	dpi := askSystemDPI()
	ww := 432 * dpi / 96
	wh := 604 * dpi / 96
	x, y := askPopupOrigin(ww, wh)
	const frameStyle = wsPopup | wsThickFrame
	const exStyle = wsExTopmost | wsExToolWindow
	hwnd, _, _ := procCreateWindowExW.Call(
		exStyle, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(u16("光埠快传 · 发送到手机"))),
		frameStyle, uintptr(x), uintptr(y), uintptr(ww), uintptr(wh), 0, 0, hInst, 0)
	if hwnd == 0 {
		return 1
	}
	corner := int32(dwmwcpRound)
	procDwmSetWindowAttr.Call(hwnd, dwmwaCornerPref, uintptr(unsafe.Pointer(&corner)), 4)

	host := &uiWindowHost{hwnd: hwnd, icon: icon, iconSm: iconSm, chromium: edge.NewChromium()}
	host.chromium.MessageCallback = func(msg string) { handleShareWinMessage(hwnd, msg) }
	shareHost = host
	host.chromium.DataPath = filepath.Join(hwshareDataDir(), "webview2-share")
	_ = os.MkdirAll(host.chromium.DataPath, 0o755)

	procShowWindow.Call(hwnd, swShowNoActivate)
	procUpdateWindow.Call(hwnd)

	if !host.chromium.Embed(hwnd) {
		messageBox("「发送到手机」窗口无法启动（WebView2 运行时不可用）。请改为打开光埠快传主窗口发送文件。", "光埠快传")
		procDestroyWindow.Call(hwnd)
		return 1
	}
	if st, err := host.chromium.GetSettings(); err == nil && st != nil {
		_ = st.PutAreDefaultContextMenusEnabled(false)
		_ = st.PutAreDevToolsEnabled(false)
		_ = st.PutIsZoomControlEnabled(false)
		_ = st.PutIsStatusBarEnabled(false)
		_ = st.PutIsBuiltInErrorPageEnabled(true)
	}
	host.chromium.Resize()
	host.chromium.Navigate(url)
	_ = host.chromium.Show()
	procSetWindowPos.Call(hwnd, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpShowWindow)
	procSetForegroundWindow.Call(hwnd)
	host.chromium.Focus()

	var m msgStruct
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	return 0
}
