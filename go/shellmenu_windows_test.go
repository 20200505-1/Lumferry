// SPDX-License-Identifier: GPL-3.0-only

package main

import "testing"

func TestShellMenuIconUsesDedicatedICO(t *testing.T) {
	const exe = `D:\Software\Lumferry\Lumferry.exe`
	regIcon, shortcutIcon := shellMenuIconValue(exe)
	want := desktopIconCurrentIconFile()
	if want == "" || shortcutIcon != want || regIcon != want+",0" {
		t.Fatalf("右键菜单 / 发送到应引用当前品牌专用图标: reg=%q shortcut=%q want=%q", regIcon, shortcutIcon, want)
	}
	if shortcutIcon == exe || regIcon == exe+",0" {
		t.Fatalf("不应再引用 exe 自身图标路径: reg=%q shortcut=%q", regIcon, shortcutIcon)
	}
}
