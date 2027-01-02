// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEvaluateDesktopIcon(t *testing.T) {
	const exe = `D:\Software\Lumferry\Lumferry.exe`
	curIcon := desktopIconCurrentIconFile()
	if curIcon == "" {
		t.Fatalf("无法计算当前品牌图标路径")
	}
	healthy, state, _, _ := evaluateDesktopIcon(desktopIconLnk{Target: exe, IconLocation: curIcon + ",0"}, exe)
	if !healthy || state != "ok" {
		t.Fatalf("指向当前 exe 且使用当前品牌图标应健康: healthy=%v state=%s", healthy, state)
	}
	// 旧版本快捷方式把图标指向 exe（Explorer 会对同名 exe 复用旧图标缓存），现在必须判为失效并重建。
	if healthy, state, _, _ := evaluateDesktopIcon(desktopIconLnk{Target: exe, IconLocation: exe + ",0"}, exe); healthy || state != "stale" {
		t.Fatalf("图标指向 exe 旧缓存应为 stale: healthy=%v state=%s", healthy, state)
	}
	if healthy, state, _, _ := evaluateDesktopIcon(desktopIconLnk{Target: exe}, exe); healthy || state != "stale" {
		t.Fatalf("图标留空应为 stale: healthy=%v state=%s", healthy, state)
	}
	if healthy, state, _, _ := evaluateDesktopIcon(desktopIconLnk{Target: `E:\Old\Lumferry.exe`, IconLocation: curIcon + ",0"}, exe); healthy || state != "stale" {
		t.Fatalf("指向旧 exe 应为 stale: healthy=%v state=%s", healthy, state)
	}
	if healthy, state, _, _ := evaluateDesktopIcon(desktopIconLnk{Target: exe, IconLocation: curIcon + ",0", Args: "--antivirus"}, exe); healthy || state != "stale" {
		t.Fatalf("带参数应为 stale: healthy=%v state=%s", healthy, state)
	}
	if healthy, state, _, _ := evaluateDesktopIcon(desktopIconLnk{Target: exe, IconLocation: `E:\Old\old.ico`}, exe); healthy || state != "stale" {
		t.Fatalf("图标指向旧文件应为 stale: healthy=%v state=%s", healthy, state)
	}
	if healthy, state, _, _ := evaluateDesktopIcon(desktopIconLnk{Target: exe, IconLocation: curIcon + ",0", WorkingDirectory: `E:\Old`}, exe); healthy || state != "stale" {
		t.Fatalf("工作目录指向旧目录应为 stale: healthy=%v state=%s", healthy, state)
	}
}

func TestDesktopIconEnsureIconFile(t *testing.T) {
	path, err := desktopIconEnsureIconFile()
	if err != nil {
		t.Fatalf("生成快捷方式专用图标失败: %v", err)
	}
	if path != desktopIconCurrentIconFile() {
		t.Fatalf("专用图标路径不一致: ensure=%q current=%q", path, desktopIconCurrentIconFile())
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Size() == 0 {
		t.Fatalf("专用图标文件未落盘: %v", err)
	}
	head, err := os.ReadFile(path)
	if err != nil || len(head) < 6 || head[0] != 0 || head[1] != 0 || head[2] != 1 || head[3] != 0 {
		t.Fatalf("专用图标不是有效 ICO: %v", err)
	}
	if !strings.Contains(filepath.Base(path), "desktop-icon-") {
		t.Fatalf("专用图标文件名应带内容哈希: %s", path)
	}
}

func TestDesktopIconShortcutRoundTrip(t *testing.T) {
	if !desktopIconSupported() {
		t.Skip("当前平台不支持桌面快捷方式")
	}
	dir := t.TempDir()
	lnk := filepath.Join(dir, "光埠快传.lnk")
	const exe = `D:\Software\Lumferry\Lumferry.exe`
	iconPath, err := desktopIconEnsureIconFile()
	if err != nil {
		t.Fatalf("生成快捷方式专用图标: %v", err)
	}
	if err := desktopIconWriteShortcut(exe, iconPath, lnk); err != nil {
		t.Fatalf("写入快捷方式: %v", err)
	}
	defer func() { _ = desktopIconDeleteShortcut(lnk) }()
	info, err := desktopIconReadShortcut(lnk)
	if err != nil {
		t.Fatalf("读取快捷方式: %v", err)
	}
	if !sameDesktopPath(info.Target, exe) {
		t.Fatalf("Target=%q 期望 %q", info.Target, exe)
	}
	if !sameDesktopPath(strings.TrimSuffix(info.IconLocation, ",0"), iconPath) {
		t.Fatalf("IconLocation=%q 期望 %q", info.IconLocation, iconPath+",0")
	}
	if info.Args != "" || !strings.HasPrefix(info.Description, "光埠快传") {
		t.Fatalf("快捷方式属性异常: %+v", info)
	}
	if healthy, state, _, _ := evaluateDesktopIcon(info, exe); !healthy || state != "ok" {
		t.Fatalf("新建快捷方式应健康: healthy=%v state=%s info=%+v", healthy, state, info)
	}
	// 改坏（指向旧位置）后应判为失效，供自动修复使用。
	if err := desktopIconWriteShortcut(`E:\Old\Lumferry.exe`, iconPath, lnk); err != nil {
		t.Fatalf("写入旧位置快捷方式: %v", err)
	}
	info, err = desktopIconReadShortcut(lnk)
	if err != nil {
		t.Fatalf("读取旧位置快捷方式: %v", err)
	}
	if healthy, state, _, _ := evaluateDesktopIcon(info, exe); healthy || state != "stale" {
		t.Fatalf("指向旧位置应为 stale: healthy=%v state=%s", healthy, state)
	}
	if err := desktopIconDeleteShortcut(lnk); err != nil {
		t.Fatalf("删除快捷方式: %v", err)
	}
}
