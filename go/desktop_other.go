// SPDX-License-Identifier: GPL-3.0-only

//go:build !windows

package main

import (
	"fmt"
	"os"
)

// 非 Windows 平台没有原生 WebView2 窗口/托盘：双击行为退回本地服务 + 默认浏览器。
func desktopNativeAvailable() bool { return false }

func runUIWindow(url string) int { return 1 }

func runAskWindow(url string) int { return 1 }

func spawnAskPopup(url string) {}

func closeAskPopup() {}

func attachParentConsole() {}

func desktopMain(mode string) int {
	if mode == "tray" {
		fmt.Fprintln(os.Stderr, "-tray 只支持 Windows")
		return 2
	}
	return cmdUI(nil)
}
