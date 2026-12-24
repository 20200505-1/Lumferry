// SPDX-License-Identifier: GPL-3.0-only

//go:build windows

package main

import (
	"os/exec"
	"syscall"
	"unsafe"
)

var (
	modKernel32               = syscall.NewLazyDLL("kernel32.dll")
	modUser32                 = syscall.NewLazyDLL("user32.dll")
	procGetConsoleWindow      = modKernel32.NewProc("GetConsoleWindow")
	procGetConsoleProcessList = modKernel32.NewProc("GetConsoleProcessList")
	procShowWindow            = modUser32.NewProc("ShowWindow")
)

// hideOwnConsoleWhenDoubleClicked hides the console window only when this
// process is the sole owner of its console (i.e. launched by double-click).
// When started from an existing terminal, the console is shared and stays.
func hideOwnConsoleWhenDoubleClicked() {
	var pids [8]uint32
	n, _, _ := procGetConsoleProcessList.Call(uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids)))
	if n > 1 {
		return
	}
	hwnd, _, _ := procGetConsoleWindow.Call()
	if hwnd != 0 {
		procShowWindow.Call(hwnd, 0) // SW_HIDE
	}
}

// openBrowser opens url with the user's default browser.
func openBrowser(url string) error {
	if err := exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start(); err == nil {
		return nil
	}
	return exec.Command("cmd", "/c", "start", "", url).Start()
}
