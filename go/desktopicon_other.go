// SPDX-License-Identifier: GPL-3.0-only

//go:build !windows

// desktopicon_other.go: 非 Windows 平台的桌面图标占位实现。
package main

import "errors"

type desktopIconLnk struct {
	Target           string `json:"target"`
	Args             string `json:"args"`
	WorkingDirectory string `json:"wd"`
	IconLocation     string `json:"icon"`
	Description      string `json:"desc"`
}

func desktopIconSupported() bool { return false }

func desktopIconDesktopDir() string { return "" }

func desktopIconShortcutPath() string { return "" }

func desktopIconWriteShortcut(exePath, iconPath, lnk string) error {
	return errors.New("桌面图标添加、监测与修复目前只支持 Windows")
}

func desktopIconReadShortcut(lnk string) (desktopIconLnk, error) {
	return desktopIconLnk{}, errors.New("桌面图标添加、监测与修复目前只支持 Windows")
}

func desktopIconDeleteShortcut(lnk string) error { return nil }
