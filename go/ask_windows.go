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

// 全局传输请求提醒：独立的无边框置顶小窗（WebView2），由后台服务在收到
// 需要确认的传输请求时拉起；即使主窗口已关闭到托盘/被其它程序遮挡，也会
// 显示在当前鼠标所在屏幕的中央，并在所有窗口上方等待用户点击接收或拒绝。

const (
	askClassName = "LinkBeamAskPopup"

	wsExTopmost    = 0x00000008
	wsExToolWindow = 0x00000080
	csDropShadow   = 0x00020000

	swShowNoActivate = 4
	swpNoSize        = 0x0001
	swpNoMove        = 0x0002
	swpShowWindow    = 0x0040

	mbIconAsterisk = 0x00000040
)

var (
	hwndTopmost          = ^uintptr(0)
	procGetDpiForSystem  = modUser32.NewProc("GetDpiForSystem")
	procMonitorFromPoint = modUser32.NewProc("MonitorFromPoint")
	procSetWindowPos     = modUser32.NewProc("SetWindowPos")
	procMessageBeep      = modUser32.NewProc("MessageBeep")
	askHost              *uiWindowHost
	askWndProcPtr        = syscall.NewCallback(askWndProc)
)

// spawnAskPopup 在收到传输请求时拉起全局置顶提醒窗口。
func spawnAskPopup(url string) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	u := strings.TrimRight(url, "/") + "/ask-popup"
	cmd := exec.Command(exe, "-ask-child", u)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Start()
}

// closeAskPopup 关闭可能仍在显示的全局提醒窗口（退出服务时调用）。
func closeAskPopup() {
	h, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(u16(askClassName))), 0)
	if h != 0 {
		procPostMessageW.Call(h, wmClose, 0, 0)
	}
}

func acquireSingleAskWindow() bool {
	h, _, lastErr := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(u16(`Local\LinkBeamAskPopup`))))
	if h == 0 {
		return true
	}
	// 互斥量句柄故意不关：进程退出时由系统回收，避免 TOCTOU。
	return !errors.Is(lastErr, syscall.Errno(errorAlreadyExists))
}

func bringAskToFront(hwnd uintptr) {
	procShowWindow.Call(hwnd, swShowNoActivate)
	procSetWindowPos.Call(hwnd, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpShowWindow)
	procSetForegroundWindow.Call(hwnd)
	procMessageBeep.Call(mbIconAsterisk)
}

func askWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmNCCalcSize:
		// 客户区铺满整窗，页面自己画圆角内容；保留 WS_THICKFRAME 给系统投影与缩放动画。
		return 0
	case wmSize:
		if askHost != nil && askHost.chromium != nil {
			askHost.chromium.Resize()
		}
		return 0
	case wmMove:
		if askHost != nil && askHost.chromium != nil {
			_ = askHost.chromium.NotifyParentWindowPositionChanged()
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

func handleAskMessage(hwnd uintptr, raw string) {
	var m struct {
		Type   string `json:"type"`
		Action string `json:"action"`
	}
	if err := json.Unmarshal([]byte(raw), &m); err != nil || m.Type != "askwin" {
		return
	}
	switch m.Action {
	case "close":
		procPostMessageW.Call(hwnd, wmClose, 0, 0)
	case "drag":
		procReleaseCapture.Call()
		procSendMessageW.Call(hwnd, wmNCLButtonDown, htCaption, 0)
	case "attention":
		procMessageBeep.Call(mbIconAsterisk)
		procSetWindowPos.Call(hwnd, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpShowWindow)
		procShowWindow.Call(hwnd, swShowNoActivate)
		procSetForegroundWindow.Call(hwnd)
	}
}

func askSystemDPI() int {
	if r, _, _ := procGetDpiForSystem.Call(); r >= 96 && r <= 480 {
		return int(r)
	}
	return 96
}

// askPopupOrigin 把弹窗放在当前鼠标所在显示器的可工作区中央。
func askPopupOrigin(ww, wh int) (int, int) {
	var pt point
	if r, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); r != 0 {
		// POINT{int32,int32} 按值传入 64 位寄存器：低 32 位 X，高 32 位 Y。
		ptVal := uintptr(uint32(pt.X)) | uintptr(uint32(pt.Y))<<32
		if mon, _, _ := procMonitorFromPoint.Call(ptVal, monitorNearest); mon != 0 {
			mi := monitorInfo{CbSize: uint32(unsafe.Sizeof(monitorInfo{}))}
			if r, _, _ := procGetMonitorInfoW.Call(mon, uintptr(unsafe.Pointer(&mi))); r != 0 {
				left, top := int(mi.RcWork.Left), int(mi.RcWork.Top)
				right, bottom := int(mi.RcWork.Right), int(mi.RcWork.Bottom)
				x := left + (right-left-ww)/2
				y := top + (bottom-top-wh)/2
				if x < left {
					x = left
				}
				if y < top {
					y = top
				}
				if x+ww > right {
					x = right - ww
				}
				if y+wh > bottom {
					y = bottom - wh
				}
				if x < 0 {
					x = 0
				}
				if y < 0 {
					y = 0
				}
				return x, y
			}
		}
	}
	sw, _, _ := procGetSystemMetrics.Call(0)
	sh, _, _ := procGetSystemMetrics.Call(1)
	x := (int(sw) - ww) / 2
	y := (int(sh) - wh) / 2
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	return x, y
}

// runAskWindow 是 -ask-child <url> 的入口：独立的置顶提醒窗口，关闭即退出。
func runAskWindow(url string) int {
	lockOSThread()
	procSetProcessDPIAware.Call()

	// 已有提醒窗口：拉到最前并重新提醒，避免一次请求开出多个弹窗。
	if !acquireSingleAskWindow() {
		old, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(u16(askClassName))), 0)
		if old != 0 {
			bringAskToFront(old)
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
	cursor, _, _ := procLoadCursorW.Call(0, 32512)         // IDC_ARROW
	bgBrush, _, _ := procCreateSolidBrush.Call(0x00FFF5EE) // #EEF5FF
	className := u16(askClassName)
	wc := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		Style:         csDropShadow,
		LpfnWndProc:   askWndProcPtr,
		HInstance:     hInst,
		HIcon:         icon,
		HCursor:       cursor,
		HbrBackground: bgBrush,
		LpszClassName: className,
		HIconSm:       iconSm,
	}
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	dpi := askSystemDPI()
	ww := 440 * dpi / 96
	wh := 540 * dpi / 96
	x, y := askPopupOrigin(ww, wh)
	const frameStyle = wsPopup | wsThickFrame
	const exStyle = wsExTopmost | wsExToolWindow
	hwnd, _, _ := procCreateWindowExW.Call(
		exStyle, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(u16("光埠快传 · 收到传输请求"))),
		frameStyle, uintptr(x), uintptr(y), uintptr(ww), uintptr(wh), 0, 0, hInst, 0)
	if hwnd == 0 {
		return 1
	}
	corner := int32(dwmwcpRound)
	procDwmSetWindowAttr.Call(hwnd, dwmwaCornerPref, uintptr(unsafe.Pointer(&corner)), 4)

	host := &uiWindowHost{hwnd: hwnd, icon: icon, iconSm: iconSm, chromium: edge.NewChromium()}
	host.chromium.MessageCallback = func(msg string) { handleAskMessage(hwnd, msg) }
	askHost = host
	host.chromium.DataPath = filepath.Join(hwshareDataDir(), "webview2-ask")
	_ = os.MkdirAll(host.chromium.DataPath, 0o755)

	procShowWindow.Call(hwnd, swShowNoActivate)
	procUpdateWindow.Call(hwnd)

	if !host.chromium.Embed(hwnd) {
		// WebView2 不可用时也要让用户知道有请求：用系统消息框兜底。
		messageBox("收到传输请求，但桌面提醒窗口无法启动（WebView2 运行时不可用）。请打开光埠快传主窗口处理。", "光埠快传")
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
