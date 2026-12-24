// SPDX-License-Identifier: GPL-3.0-only

//go:build !windows

// mirror_other.go: 非 Windows 平台的空实现（投屏本体只面向 Windows 桌面版）。
package main

import "os/exec"

func hideCmdWindow(cmd *exec.Cmd) {}

func clipSequence() uint32 { return 0 }

func winClipboardRead() string { return "" }

func winClipboardWrite(s string) bool { return false }
