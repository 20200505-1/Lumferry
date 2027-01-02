// SPDX-License-Identifier: GPL-3.0-only

//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/jchv/go-webview2/pkg/edge"
)

// ---- Win32 proc 表（复用 ui_windows.go 的 modKernel32 / modUser32） ----

var (
	procAttachConsole       = modKernel32.NewProc("AttachConsole")
	procOpenProcess         = modKernel32.NewProc("OpenProcess")
	procGetExitCodeProcess  = modKernel32.NewProc("GetExitCodeProcess")
	procCloseHandle         = modKernel32.NewProc("CloseHandle")
	procCreateMutexW        = modKernel32.NewProc("CreateMutexW")
	procCreateWindowExW     = modUser32.NewProc("CreateWindowExW")
	procRegisterClassExW    = modUser32.NewProc("RegisterClassExW")
	procDefWindowProcW      = modUser32.NewProc("DefWindowProcW")
	procDestroyWindow       = modUser32.NewProc("DestroyWindow")
	procPostQuitMessage     = modUser32.NewProc("PostQuitMessage")
	procPostMessageW        = modUser32.NewProc("PostMessageW")
	procGetMessageW         = modUser32.NewProc("GetMessageW")
	procTranslateMessage    = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW    = modUser32.NewProc("DispatchMessageW")
	procUpdateWindow        = modUser32.NewProc("UpdateWindow")
	procSetForegroundWindow = modUser32.NewProc("SetForegroundWindow")
	procFindWindowW         = modUser32.NewProc("FindWindowW")
	procLoadImageW          = modUser32.NewProc("LoadImageW")
	procLoadCursorW         = modUser32.NewProc("LoadCursorW")
	procLoadIconW           = modUser32.NewProc("LoadIconW")
	procMessageBoxW         = modUser32.NewProc("MessageBoxW")
	procGetSystemMetrics    = modUser32.NewProc("GetSystemMetrics")
	procCreatePopupMenu     = modUser32.NewProc("CreatePopupMenu")
	procAppendMenuW         = modUser32.NewProc("AppendMenuW")
	procTrackPopupMenu      = modUser32.NewProc("TrackPopupMenu")
	procDestroyMenu         = modUser32.NewProc("DestroyMenu")
	procGetCursorPos        = modUser32.NewProc("GetCursorPos")
	procSetWindowLongPtrW   = modUser32.NewProc("SetWindowLongPtrW")
	procGetWindowLongPtrW   = modUser32.NewProc("GetWindowLongPtrW")
	procSetProcessDPIAware  = modUser32.NewProc("SetProcessDPIAware")
	procReleaseCapture      = modUser32.NewProc("ReleaseCapture")
	procSendMessageW        = modUser32.NewProc("SendMessageW")
	procIsZoomed            = modUser32.NewProc("IsZoomed")
	procAdjustWindowRectEx  = modUser32.NewProc("AdjustWindowRectEx")
	procMonitorFromWindow   = modUser32.NewProc("MonitorFromWindow")
	procGetMonitorInfoW     = modUser32.NewProc("GetMonitorInfoW")
	procCreateSolidBrush    = syscall.NewLazyDLL("gdi32.dll").NewProc("CreateSolidBrush")
	procDwmSetWindowAttr    = syscall.NewLazyDLL("dwmapi.dll").NewProc("DwmSetWindowAttribute")
	procShellNotifyIconW    = syscall.NewLazyDLL("shell32.dll").NewProc("Shell_NotifyIconW")
)

const (
	wmDestroy       = 0x0002
	wmSize          = 0x0005
	wmMove          = 0x0003
	wmClose         = 0x0010
	wmGetMinMaxInfo = 0x0024
	wmNCCalcSize    = 0x0083
	wmApp           = 0x8000

	// 无边框窗口（标题栏并入页面顶栏）：WS_POPUP + WS_THICKFRAME 保留系统
	// 不可见的缩放边、圆角与投影，但不画系统标题栏和内容。
	wsPopup         = 0x80000000
	wsThickFrame    = 0x00040000
	wsMinimizeBox   = 0x00020000
	wsMaximizeBox   = 0x00010000
	wsSysMenu       = 0x00080000
	wsExAppWindow   = 0x00040000
	wmNCLButtonDown = 0x00A1
	htCaption       = 2
	htLeft          = 10
	htRight         = 11
	htTop           = 12
	htTopLeft       = 13
	htTopRight      = 14
	htBottom        = 15
	htBottomLeft    = 16
	htBottomRight   = 17
	monitorNearest  = 2
	dwmwaCornerPref = 33
	dwmwcpRound     = 2

	wsOverlappedWindow = 0x00cf0000
	wmUser             = 0x0400
	gwlpUserData       = ^uintptr(15) // GWLP_USERDATA (-21) as uintptr two's complement

	swShow         = 5
	swMinimize     = 6
	swMaximize     = 3
	swRestore      = 9
	imageIcon      = 1
	lrLoadFromFile = 0x000010

	niMessage = 0x00000001
	niIcon    = 0x00000002
	niTip     = 0x00000004
	nimAdd    = 0
	nimDelete = 2

	mfString    = 0x00000000
	mfSeparator = 0x00000800
	tpmRight    = 0x0002
	tpmReturn   = 0x0100

	errorAlreadyExists = 183
)

type wndClassExW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type msgStruct struct {
	Hwnd     uintptr
	Message  uint32
	WParam   uintptr
	LParam   uintptr
	Time     uint32
	PtX      int32
	PtY      int32
	LPrivate uint32
}

type point struct {
	X int32
	Y int32
}

type rect struct {
	Left, Top, Right, Bottom int32
}

type minMaxInfo struct {
	PtReserved     point
	PtMaxSize      point
	PtMaxPosition  point
	PtMinTrackSize point
	PtMaxTrackSize point
}

type monitorInfo struct {
	CbSize    uint32
	RcMonitor rect
	RcWork    rect
	DwFlags   uint32
}

type nccalcSizeParams struct {
	Rgrc  [3]rect
	LpPos uintptr
}

type notifyIconData struct {
	CbSize           uint32
	Hwnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UTimeout         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         [16]byte
	HBalloonIcon     uintptr
}

// ---- 小工具 ----

func u16(s string) *uint16 {
	p, err := syscall.UTF16PtrFromString(s)
	if err != nil {
		p, _ = syscall.UTF16PtrFromString("?")
	}
	return p
}

func copyUTF16(dst []uint16, s string) {
	for i, r := range s {
		if i >= len(dst)-1 {
			break
		}
		dst[i] = uint16(r)
	}
}

func messageBox(text, caption string) {
	procMessageBoxW.Call(0, uintptr(unsafe.Pointer(u16(text))), uintptr(unsafe.Pointer(u16(caption))), 0x10)
}

// attachParentConsole 让 -H=windowsgui 构建的 exe 在命令行里仍能输出文字：
// 附到调用它的终端上，并把标准流接回 CONOUT$ / CONIN$。
func attachParentConsole() {
	if r, _, _ := procAttachConsole.Call(uintptr(0xFFFFFFFF)); r == 0 {
		return
	}
	if out, err := os.OpenFile("CONOUT$", os.O_RDWR, 0); err == nil {
		os.Stdout = out
		os.Stderr = out
	}
	if in, err := os.OpenFile("CONIN$", os.O_RDONLY, 0); err == nil {
		os.Stdin = in
	}
}

// ---- service.json：单实例发现 ----

type serviceState struct {
	PID int    `json:"pid"`
	URL string `json:"url"`
}

func serviceStatePath() string {
	return filepath.Join(hwshareDataDir(), "run", "service.json")
}

func readServiceState() (serviceState, bool) {
	var st serviceState
	data, err := os.ReadFile(serviceStatePath())
	if err != nil {
		return st, false
	}
	if json.Unmarshal(data, &st) != nil || st.PID <= 0 || st.URL == "" {
		return st, false
	}
	return st, true
}

func writeServiceState(url string) {
	p := serviceStatePath()
	if os.MkdirAll(filepath.Dir(p), 0o755) != nil {
		return
	}
	data, _ := json.Marshal(serviceState{PID: os.Getpid(), URL: url})
	_ = os.WriteFile(p, data, 0o600)
}

func processAlive(pid int) bool {
	h, _, _ := procOpenProcess.Call(0x1000, 0, uintptr(pid)) // PROCESS_QUERY_LIMITED_INFORMATION
	if h == 0 {
		return false
	}
	defer procCloseHandle.Call(h)
	var code uint32
	r, _, _ := procGetExitCodeProcess.Call(h, uintptr(unsafe.Pointer(&code)))
	return r != 0 && code == 259 // STILL_ACTIVE
}

// aliveService 返回仍在运行的实例（进程活着 + /api/state 有响应）。
func aliveService() (serviceState, bool) {
	st, ok := readServiceState()
	if !ok || !processAlive(st.PID) {
		return st, false
	}
	client := http.Client{Timeout: 800 * time.Millisecond}
	resp, err := client.Get(strings.TrimRight(st.URL, "/") + "/api/state")
	if err != nil {
		return st, false
	}
	_ = resp.Body.Close()
	return st, resp.StatusCode == http.StatusOK
}

// ---- 图标：由内嵌品牌图标生成 app.ico（256/128/64/48/32/16，PNG-in-ICO） ----

func ensureAppIcon() string {
	path := filepath.Join(hwshareDataDir(), "app.ico")
	if data, err := buildAppICO(); err == nil {
		if os.MkdirAll(filepath.Dir(path), 0o755) == nil {
			_ = os.WriteFile(path, data, 0o644)
		}
	}
	return path
}

// drawAppIcon：蓝紫渐变的圆角方块 + 白色“向右侧扩散的雷达/分享弧线 + 圆点”图案。
func drawAppIcon(size int) *image.RGBA {
	im := image.NewRGBA(image.Rect(0, 0, size, size))
	f := float64(size)
	radius := f * 0.225
	cx, cy := f*0.30, f*0.5
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			px, py := float64(x)+0.5, float64(y)+0.5
			// 圆角矩形的有符号距离
			dx := math.Max(math.Abs(px-f/2)-(f/2-radius), 0)
			dy := math.Max(math.Abs(py-f/2)-(f/2-radius), 0)
			dist := math.Hypot(dx, dy) - radius
			cov := 1 - smooth01(0.5+dist) // 1 在内，0 在外
			if cov <= 0 {
				continue
			}
			// 斜向渐变 #4F8CFF -> #8B5CFF -> #22D3EE
			t := (px + py) / (2 * f)
			r := lerp(lerp(79, 139, t), 34, t*0.55)
			g := lerp(lerp(140, 92, t), 211, t*0.55)
			bl := lerp(lerp(255, 255, t), 238, t*0.55)
			// 顶部高光
			hl := math.Max(0, 1-py/(f*0.5)) * 0.16
			r, g, bl = r+(255-r)*hl, g+(255-g)*hl, bl+(255-bl)*hl
			// 前景：中心圆点 + 两条弧（张角 ±52°）
			a := 0.0
			dd := math.Hypot(px-cx, py-cy)
			if dd <= f*0.072 {
				a = 1
			} else {
				ang := math.Abs(math.Atan2(py-cy, px-cx))
				if ang <= 0.95 {
					for _, rr := range []float64{f * 0.20, f * 0.325} {
						if math.Abs(dd-rr) <= f*0.042 {
							a = 1
							break
						}
					}
				}
			}
			a *= cov
			pr := r*(1-a) + 255*a
			pg := g*(1-a) + 255*a
			pb := bl*(1-a) + 255*a
			im.SetRGBA(x, y, color.RGBA{uint8(clamp01(pr/255) * 255), uint8(clamp01(pg/255) * 255), uint8(clamp01(pb/255) * 255), uint8(cov * 255)})
		}
	}
	return im
}

func smooth01(x float64) float64 {
	if x < 0 {
		return 0
	}
	if x > 1 {
		return 1
	}
	return x * x * (3 - 2*x)
}

func lerp(a, b, t float64) float64 { return a + (b-a)*t }

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// resizeIcon：256 源图的双线性缩放到小尺寸（只用于 16/32/48 的 ICO 帧）。
func resizeIcon(src *image.RGBA, n int) image.Image {
	if n == src.Bounds().Dx() {
		return src
	}
	dst := image.NewRGBA(image.Rect(0, 0, n, n))
	scale := float64(src.Bounds().Dx()) / float64(n)
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			// 2x2 超采样平均
			var r, g, b, a float64
			for sy := 0; sy < 2; sy++ {
				for sx := 0; sx < 2; sx++ {
					fx := (float64(x)+0.25+0.5*float64(sx))*scale - 0.5
					fy := (float64(y)+0.25+0.5*float64(sy))*scale - 0.5
					x0, y0 := int(math.Floor(fx)), int(math.Floor(fy))
					tx, ty := fx-float64(x0), fy-float64(y0)
					sample := func(ix, iy int) color.RGBA {
						if ix < 0 {
							ix = 0
						}
						if iy < 0 {
							iy = 0
						}
						if ix >= src.Bounds().Dx() {
							ix = src.Bounds().Dx() - 1
						}
						if iy >= src.Bounds().Dy() {
							iy = src.Bounds().Dy() - 1
						}
						return src.RGBAAt(ix, iy)
					}
					c00, c10, c01, c11 := sample(x0, y0), sample(x0+1, y0), sample(x0, y0+1), sample(x0+1, y0+1)
					mix := func(p, q, u, v float64) float64 { return (p*(1-tx)+q*tx)*(1-ty) + (u*(1-tx)+v*tx)*ty }
					r += mix(float64(c00.R), float64(c10.R), float64(c01.R), float64(c11.R))
					g += mix(float64(c00.G), float64(c10.G), float64(c01.G), float64(c11.G))
					b += mix(float64(c00.B), float64(c10.B), float64(c01.B), float64(c11.B))
					a += mix(float64(c00.A), float64(c10.A), float64(c01.A), float64(c11.A))
				}
			}
			dst.SetRGBA(x, y, color.RGBA{uint8(r / 4), uint8(g / 4), uint8(b / 4), uint8(a / 4)})
		}
	}
	return dst
}

// ---- 入口：desktopMain / runUIWindow ----

// desktopNativeAvailable 报告当前平台是否能起原生 WebView2 窗口。
func desktopNativeAvailable() bool { return true }

func lockOSThread() { runtime.LockOSThread() }

var (
	uiHost    *uiWindowHost
	trayURL   string
	trayHwnd  uintptr
	trayReady bool
	trayQuit  func()
	trayIcon  uintptr
)

type uiWindowHost struct {
	chromium *edge.Chromium
	icon     uintptr
	iconSm   uintptr
	hwnd     uintptr
}

// desktopMain 是双击（mode=""）与开机自启（mode="tray"）的统一入口：
// 本进程 = 后台服务（Go HTTP + 接收端 + 托盘），另起子进程 -ui-child 承载
// WebView2 原生窗口；窗口关掉后 WebView2 进程随之退出，只留很小的服务+托盘。
func desktopMain(mode string) int {
	lockOSThread()
	procSetProcessDPIAware.Call()

	if st, ok := aliveService(); ok {
		if mode != "tray" {
			spawnUIWindow(st.URL)
		}
		return 0
	}

	// 清理上一次异常退出的残留（如果 PID 已不在）
	_ = os.Remove(serviceStatePath())
	ensureAppIcon()
	syncShellMenu()

	var c commonFlags
	sv, err := startUIServing(c, uiServeOptions{port: 0, dir: "", linger: 0, desktop: true})
	if err != nil {
		messageBox("启动失败："+err.Error(), "光埠快传")
		return 2
	}
	writeServiceState(sv.url)
	defer os.Remove(serviceStatePath())
	// 右键菜单在服务尚未运行时传入的文件：服务起来后立刻放进待发送队列。
	openedForShare := false
	if len(pendingShellSend) > 0 {
		popupShareSend.add(pendingShellSend)
		pendingShellSend = nil
		openedForShare = true
	}

	quitCh := make(chan struct{})
	var quitOnce sync.Once
	requestQuit := func() {
		quitOnce.Do(func() { close(quitCh) })
	}
	sv.app.onQuit = requestQuit
	// 桌面图标守护：后台每 3 秒检查桌面快捷方式，被删除 / 改坏 / 指向旧版本 exe 时自动重建。
	startDesktopIconWatcher(sv.app, quitCh)
	// 收到需要确认的传输请求时，拉起独立于主窗口的全局置顶提醒。
	sv.app.onAskChange = func(q *rxAsk) {
		if q != nil {
			spawnAskPopup(sv.url)
		}
	}
	sv.app.setAskPopupExpected(true)

	// 退出流程：先停服务与接收端，关掉界面窗口与全局提醒，再让托盘主循环退出。
	go func() {
		<-quitCh
		sv.app.shutdown()
		_ = sv.srv.Close()
		closeUIWindow()
		closeAskPopup()
		closeSharePopup()
		postTrayQuit()
	}()

	// 后台常驻时把 Go 堆里已用不着的内存尽快还给系统（托盘/自启模式占用更小）。
	go func() {
		debug.FreeOSMemory()
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-quitCh:
				return
			case <-t.C:
				debug.FreeOSMemory()
			}
		}
	}()

	if mode != "tray" {
		if openedForShare {
			spawnSharePopup(sv.url)
		} else {
			spawnUIWindow(sv.url)
		}
	}
	if !runTray(sv.url, requestQuit) {
		// 托盘窗口创建失败（极少见）：退化为阻塞等待退出请求
		<-quitCh
	}
	return 0
}

// spawnUIWindow 启动界面子进程（-ui-child <url>），由它创建 Win32 窗口 + WebView2。
func spawnUIWindow(url string) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	cmd := exec.Command(exe, "-ui-child", url)
	_ = cmd.Start()
}

func selfExe() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return exe
}

// ---- 托盘图标（服务进程的主线程消息循环） ----

var trayWndProcPtr = syscall.NewCallback(trayWndProc)

func trayWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmApp + 1:
		switch lParam & 0xffff {
		case 0x0202, 0x0203: // WM_LBUTTONUP / WM_LBUTTONDBLCLK
			if trayURL != "" {
				spawnUIWindow(trayURL)
			}
		case 0x0205: // WM_RBUTTONUP
			showTrayMenu(hwnd)
		}
		return 0
	case wmApp + 2: // 退出请求（来自 /api/quit、菜单或信号）
		if trayReady {
			removeTrayIcon(hwnd)
			trayReady = false
		}
		procDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		if trayReady {
			removeTrayIcon(hwnd)
			trayReady = false
		}
		procPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

// closeUIWindow 通知界面窗口子进程自行关闭（服务退出时一并把它收掉，不留孤儿窗口）。
func closeUIWindow() {
	cls := u16("LinkBeamWebViewHost")
	h, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(cls)), 0)
	if h != 0 {
		procPostMessageW.Call(h, wmClose, 0, 0)
	}
}

func postTrayQuit() {
	if trayHwnd != 0 {
		procPostMessageW.Call(trayHwnd, wmApp+2, 0, 0)
	}
}

func removeTrayIcon(hwnd uintptr) {
	var nid notifyIconData
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.Hwnd = hwnd
	nid.UID = 1
	procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
}

func showTrayMenu(hwnd uintptr) {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)
	procAppendMenuW.Call(menu, mfString, 1, uintptr(unsafe.Pointer(u16("打开光埠快传"))))
	procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	procAppendMenuW.Call(menu, mfString, 2, uintptr(unsafe.Pointer(u16("退出"))))
	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForegroundWindow.Call(hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(menu, tpmReturn|tpmRight, uintptr(pt.X), uintptr(pt.Y), 0, hwnd, 0)
	procPostMessageW.Call(hwnd, 0, 0, 0)
	switch cmd {
	case 1:
		if trayURL != "" {
			spawnUIWindow(trayURL)
		}
	case 2:
		if trayQuit != nil {
			trayQuit()
		}
	}
}

func runTray(url string, requestQuit func()) bool {
	trayURL = url
	trayQuit = requestQuit
	hInst, _, _ := procGetModuleHandleW.Call(0)
	iconPath := ensureAppIcon()
	icon, _, _ := procLoadImageW.Call(0, uintptr(unsafe.Pointer(u16(iconPath))), imageIcon, 32, 32, lrLoadFromFile)
	if icon == 0 {
		icon, _, _ = procLoadIconW.Call(0, 32512) // IDI_APPLICATION
	}
	trayIcon = icon
	className := u16("LinkBeamTrayWnd")
	wc := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		LpfnWndProc:   trayWndProcPtr,
		HInstance:     hInst,
		HIcon:         icon,
		LpszClassName: className,
	}
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	hwnd, _, _ := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(u16("光埠快传"))), 0, 0, 0, 0, 0, 0, 0, hInst, 0)
	if hwnd == 0 {
		return false
	}
	trayHwnd = hwnd
	addTrayIcon(hwnd, icon)
	// 消息循环
	var m msgStruct
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	return true
}

func addTrayIcon(hwnd, icon uintptr) {
	var nid notifyIconData
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.Hwnd = hwnd
	nid.UID = 1
	nid.UFlags = niMessage | niIcon | niTip
	nid.UCallbackMessage = wmApp + 1
	nid.HIcon = icon
	copyUTF16(nid.SzTip[:], "光埠快传 Lumferry · 点击打开")
	r, _, _ := procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
	trayReady = r != 0
}

// ---- 窗口子进程：Win32 窗口 + WebView2 ----

var uiWndProcPtr = syscall.NewCallback(uiWndProc)
var uiBgBrush uintptr

func uiWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmNCCalcSize:
		// 客户区铺满整个窗口矩形：去掉 WS_THICKFRAME 在顶部留下的 7px 系统非客户区白条。
		// 最大化时让客户区等于显示器工作区，避免顶栏/底部超出屏幕。
		if wParam != 0 {
			params := *(**nccalcSizeParams)(unsafe.Pointer(&lParam))
			if params != nil {
				if z, _, _ := procIsZoomed.Call(hwnd); z != 0 {
					if mon, _, _ := procMonitorFromWindow.Call(hwnd, monitorNearest); mon != 0 {
						mi := monitorInfo{CbSize: uint32(unsafe.Sizeof(monitorInfo{}))}
						if r, _, _ := procGetMonitorInfoW.Call(mon, uintptr(unsafe.Pointer(&mi))); r != 0 {
							params.Rgrc[0] = mi.RcWork
						}
					}
				}
			}
		}
		return 0
	case wmGetMinMaxInfo:
		// lParam 是 Win32 传进来的 MINMAXINFO*；经局部 uintptr 变量取址转成指针，
		// 既绕开 uintptr→unsafe.Pointer 的 vet 误报，也保持指针值不变。
		mmi := *(**minMaxInfo)(unsafe.Pointer(&lParam))
		mmi.PtMinTrackSize = point{X: 1160, Y: 660}
		return 0
	case wmSize:
		if uiHost != nil && uiHost.chromium != nil {
			uiHost.chromium.Resize()
		}
		syncWinState(hwnd)
		return 0
	case wmMove:
		if uiHost != nil && uiHost.chromium != nil {
			_ = uiHost.chromium.NotifyParentWindowPositionChanged()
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

// uiWebReady 在 WebView2 初始化完成后置真，之前不能往页面 Eval 脚本。
var uiWebReady bool

// syncWinState 把「窗口是否最大化」推给页面，页面上顶栏的自绘最大化/还原按钮据此换图标。
func syncWinState(hwnd uintptr) {
	if !uiWebReady || uiHost == nil || uiHost.chromium == nil {
		return
	}
	z, _, _ := procIsZoomed.Call(hwnd)
	maxed := z != 0
	uiHost.chromium.Eval(fmt.Sprintf("window.__winState&&window.__winState(%t)", maxed))
}

// handleUIMessage 处理页面通过 chrome.webview.postMessage 发来的窗口控制指令
// （最小化 / 最大化还原 / 关闭到托盘 / 按住顶栏拖动窗口）。
func handleUIMessage(hwnd uintptr, raw string) {
	var m struct {
		Type   string `json:"type"`
		Action string `json:"action"`
		Edge   string `json:"edge"`
	}
	if err := json.Unmarshal([]byte(raw), &m); err != nil || m.Type != "win" {
		return
	}
	switch m.Action {
	case "min":
		procShowWindow.Call(hwnd, swMinimize)
	case "max":
		if z, _, _ := procIsZoomed.Call(hwnd); z != 0 {
			procShowWindow.Call(hwnd, swRestore)
		} else {
			procShowWindow.Call(hwnd, swMaximize)
		}
		syncWinState(hwnd)
	case "close":
		procPostMessageW.Call(hwnd, wmClose, 0, 0)
	case "drag":
		// 让系统自己接管拖动：进入原生移动循环，保留贴边分屏 / 双击最大化语义。
		procReleaseCapture.Call()
		procSendMessageW.Call(hwnd, wmNCLButtonDown, htCaption, 0)
	case "resize":
		// 客户区铺满整窗后没有系统缩放边（WebView2 子窗覆盖了边缘），
		// 由页面在窗口边缘按下时发指令，交给系统原生缩放循环。
		ht := uintptr(0)
		switch m.Edge {
		case "left":
			ht = htLeft
		case "right":
			ht = htRight
		case "top":
			ht = htTop
		case "bottom":
			ht = htBottom
		case "topleft":
			ht = htTopLeft
		case "topright":
			ht = htTopRight
		case "bottomleft":
			ht = htBottomLeft
		case "bottomright":
			ht = htBottomRight
		}
		if ht == 0 {
			return
		}
		if z, _, _ := procIsZoomed.Call(hwnd); z != 0 {
			return
		}
		procReleaseCapture.Call()
		var pt point
		procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
		lp := uintptr(uint16(pt.X)) | uintptr(uint16(pt.Y))<<16
		procSendMessageW.Call(hwnd, wmNCLButtonDown, ht, lp)
	}
}

// runUIWindow 是 -ui-child <url> 的入口：单实例窗口，关闭即退出。
func runUIWindow(url string) int {
	lockOSThread()
	procSetProcessDPIAware.Call()

	// 已有界面窗口：把它带到前台后退出（避免双击多次开出一堆窗口）
	if !acquireSingleUIWindow() {
		cls := u16("LinkBeamWebViewHost")
		old, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(cls)), 0)
		if old != 0 {
			procShowWindow.Call(old, swRestore)
			procSetForegroundWindow.Call(old)
		}
		return 0
	}

	hInst, _, _ := procGetModuleHandleW.Call(0)
	className := u16("LinkBeamWebViewHost")
	iconPath := ensureAppIcon()
	icon, _, _ := procLoadImageW.Call(0, uintptr(unsafe.Pointer(u16(iconPath))), imageIcon, 0, 0, lrLoadFromFile)
	iconSm, _, _ := procLoadImageW.Call(0, uintptr(unsafe.Pointer(u16(iconPath))), imageIcon, 16, 16, lrLoadFromFile)
	if icon == 0 {
		icon, _, _ = procLoadIconW.Call(0, 32512)
	}
	cursor, _, _ := procLoadCursorW.Call(0, 32512) // IDC_ARROW

	// 客户区铺满整窗后按外框尺寸建窗；背景刷用页面底色，等 WebView 出来的瞬间不闪白/黑。
	if uiBgBrush == 0 {
		uiBgBrush, _, _ = procCreateSolidBrush.Call(0x00FBF3EE) // #EEF3FB
	}
	wc := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		LpfnWndProc:   uiWndProcPtr,
		HInstance:     hInst,
		HIcon:         icon,
		HCursor:       cursor,
		HbrBackground: uiBgBrush,
		LpszClassName: className,
		HIconSm:       iconSm,
	}
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	sw, _, _ := procGetSystemMetrics.Call(0)
	sh, _, _ := procGetSystemMetrics.Call(1)
	const w, h = 1280, 860
	// 无系统标题栏：WS_POPUP | WS_THICKFRAME | WS_MINIMIZEBOX | WS_MAXIMIZEBOX | WS_SYSMENU，
	// 页面顶栏就是窗口顶栏（放自绘的最小化/最大化/关闭与拖动区），系统的圆角与投影照常保留。
	// WM_NCCALCSIZE 让客户区等于整窗矩形，因此这里直接按 1280×860 建窗。
	const frameStyle = wsPopup | wsThickFrame | wsMinimizeBox | wsMaximizeBox | wsSysMenu
	ww, wh := w, h
	x := (int(sw) - ww) / 2
	y := (int(sh) - wh) / 2
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	hwnd, _, _ := procCreateWindowExW.Call(
		wsExAppWindow, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(u16("光埠快传"))),
		frameStyle, uintptr(x), uintptr(y), uintptr(ww), uintptr(wh), 0, 0, hInst, 0)
	if hwnd == 0 {
		return 1
	}
	// Win11：圆角（Win10 上该属性未知，调用失败忽略）。
	corner := int32(dwmwcpRound)
	procDwmSetWindowAttr.Call(hwnd, dwmwaCornerPref, uintptr(unsafe.Pointer(&corner)), 4)
	host := &uiWindowHost{hwnd: hwnd, icon: icon, iconSm: iconSm, chromium: edge.NewChromium()}
	host.chromium.MessageCallback = func(msg string) { handleUIMessage(hwnd, msg) }
	host.chromium.NavigationCompletedCallback = func(*edge.ICoreWebView2, *edge.ICoreWebView2NavigationCompletedEventArgs) {
		syncWinState(hwnd)
	}
	uiHost = host
	host.chromium.DataPath = filepath.Join(hwshareDataDir(), "webview2")
	_ = os.MkdirAll(host.chromium.DataPath, 0o755)

	procShowWindow.Call(hwnd, swShow)
	procUpdateWindow.Call(hwnd)

	if !host.chromium.Embed(hwnd) {
		// WebView2 运行时缺失/初始化失败：退回默认浏览器打开同一地址，消息框说明。
		if url != "" {
			_ = openBrowser(url)
		}
		messageBox("无法启动内置窗口（WebView2 运行时不可用）。已改用默认浏览器打开界面。\n可从微软官网安装 “Microsoft Edge WebView2 Runtime” 后再试。", "光埠快传")
		procDestroyWindow.Call(hwnd)
		return 1
	}
	uiWebReady = true
	syncWinState(hwnd)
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

// acquireSingleUIWindow 用命名互斥量保证同一时刻只有一个界面窗口进程。
func acquireSingleUIWindow() bool {
	h, _, lastErr := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(u16(`Local\LinkBeamUIWindow`))))
	if h == 0 {
		return true
	}
	// 互斥量句柄故意不关：进程退出时由系统回收，避免 TOCTOU。
	return !errors.Is(lastErr, syscall.Errno(errorAlreadyExists))
}

// procGetModuleHandleW 单独声明，避免和别的文件里的 proc 表撞名。
var procGetModuleHandleW = modKernel32.NewProc("GetModuleHandleW")

// 引用 time 以免未来裁剪 import 时遗漏（quitChanFor 使用）。
var _ = time.Second
