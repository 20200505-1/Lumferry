// SPDX-License-Identifier: GPL-3.0-only

//go:build windows

// mirror_windows.go: 投屏模块的 Windows 侧系统调用——隐藏子进程控制台窗口、
// 读写系统剪贴板（Win32 API，不引入第三方依赖）。
package main

import (
	"os/exec"
	"syscall"
	"time"
	"unsafe"
)

const (
	cfUnicodeText    = 13
	gmemMoveable     = 0x0002
	createNoWindow   = 0x08000000
	maxClipboardChar = 1 << 20
)

var (
	modMirrorKernel = syscall.NewLazyDLL("kernel32.dll")
	modMirrorUser32 = syscall.NewLazyDLL("user32.dll")

	procOpenClipboard      = modMirrorUser32.NewProc("OpenClipboard")
	procCloseClipboard     = modMirrorUser32.NewProc("CloseClipboard")
	procEmptyClipboard     = modMirrorUser32.NewProc("EmptyClipboard")
	procGetClipboardData   = modMirrorUser32.NewProc("GetClipboardData")
	procSetClipboardData   = modMirrorUser32.NewProc("SetClipboardData")
	procIsClipFmtAvailable = modMirrorUser32.NewProc("IsClipboardFormatAvailable")
	procClipSequenceNumber = modMirrorUser32.NewProc("GetClipboardSequenceNumber")

	procGlobalAlloc  = modMirrorKernel.NewProc("GlobalAlloc")
	procGlobalLock   = modMirrorKernel.NewProc("GlobalLock")
	procGlobalUnlock = modMirrorKernel.NewProc("GlobalUnlock")
)

// hideCmdWindow 让子进程不弹命令框、不占任务栏。
func hideCmdWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}

// clipSequence 返回系统剪贴板的修改序号（变化即说明剪贴板被改过），开销极小。
func clipSequence() uint32 {
	r, _, _ := procClipSequenceNumber.Call()
	return uint32(r)
}

func clipOpen() bool {
	for i := 0; i < 8; i++ {
		if r, _, _ := procOpenClipboard.Call(0); r != 0 {
			return true
		}
		time.Sleep(15 * time.Millisecond)
	}
	return false
}

// sliceHeader16 与 reflect.SliceHeader 同布局（Data → Len → Cap），仅用于把
// Win32 堆内存地址（GlobalLock 的返回值）包成 []uint16 视图。
type sliceHeader16 struct {
	Data uintptr
	Len  int
	Cap  int
}

// u16SliceAt 把 Win32 堆内存地址（GlobalLock 的返回值）包成 []uint16 视图。
// 用自定义头结构中转，既避开 uintptr → unsafe.Pointer 的直接转换，也不触发
// go vet 对 reflect.SliceHeader 的告警。
func u16SliceAt(p uintptr, n int) []uint16 {
	h := sliceHeader16{Data: p, Len: n, Cap: n}
	return *(*[]uint16)(unsafe.Pointer(&h))
}

// winClipboardRead 读取系统剪贴板中的 Unicode 文本（没有则返回空串）。
func winClipboardRead() string {
	if r, _, _ := procIsClipFmtAvailable.Call(cfUnicodeText); r == 0 {
		return ""
	}
	if !clipOpen() {
		return ""
	}
	defer procCloseClipboard.Call()
	h, _, _ := procGetClipboardData.Call(cfUnicodeText)
	if h == 0 {
		return ""
	}
	p, _, _ := procGlobalLock.Call(h)
	if p == 0 {
		return ""
	}
	defer procGlobalUnlock.Call(h)
	u := u16SliceAt(p, maxClipboardChar)
	n := 0
	for n < len(u) && u[n] != 0 {
		n++
	}
	return syscall.UTF16ToString(u[:n])
}

// winClipboardWrite 把文本写入系统剪贴板（CF_UNICODETEXT）。
func winClipboardWrite(s string) bool {
	u16, err := syscall.UTF16FromString(s)
	if err != nil || len(u16) == 0 {
		return false
	}
	if !clipOpen() {
		return false
	}
	defer procCloseClipboard.Call()
	procEmptyClipboard.Call()
	sz := uintptr(len(u16) * 2)
	h, _, _ := procGlobalAlloc.Call(gmemMoveable, sz)
	if h == 0 {
		return false
	}
	p, _, _ := procGlobalLock.Call(h)
	if p == 0 {
		return false
	}
	copy(u16SliceAt(p, len(u16)), u16)
	procGlobalUnlock.Call(h)
	r, _, _ := procSetClipboardData.Call(cfUnicodeText, h)
	return r != 0
}
