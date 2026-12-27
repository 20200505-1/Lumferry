// SPDX-License-Identifier: GPL-3.0-only
//
// systemcast_windows.go: Windows 平台上的自研无线投屏接收端检测与启停。
//
// 自研接收端 LumferryCast.exe 与 Lumferry.exe 同目录部署；它使用系统级
// Miracast 连接能力（Windows.Media.Miracast）在自身进程内接收与解码，
// 不启动 Windows 自带的「无线显示」Receiver.exe。

//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	sysCastShell32          = syscall.NewLazyDLL("shell32.dll")
	sysCastShellExecuteW    = sysCastShell32.NewProc("ShellExecuteW")
	sysCastHelperName       = "LumferryCast.exe"
	sysCastWirelessDispRe   = regexp.MustCompile(`(?mi)(?:Wireless\s+Display\s+Supported|支持的无线显示器|無線顯示器|ワイヤレス\s*ディスプレイ|無線ディスプレイ)\s*[:：]\s*(Yes|No|是|否|はい|いいえ)`)
	sysCastWirelessDriverRe = regexp.MustCompile(`(?mi)(?:Wi-?Fi\s+Driver|WLAN\s*驱动(?:程序)?|WLAN\s+驅動程式|WLAN\s+ドライバー)\s*[:：]\s*(Yes|No|是|否|はい|いいえ)`)
)

// sysCastHelperPath 返回自研投屏接收端 LumferryCast.exe 的完整路径（与主程序同目录）。
func sysCastHelperPath() string {
	exe, err := os.Executable()
	if err == nil && strings.TrimSpace(exe) != "" {
		return filepath.Join(filepath.Dir(exe), sysCastHelperName)
	}
	if wd, err := os.Getwd(); err == nil && wd != "" {
		return filepath.Join(wd, sysCastHelperName)
	}
	return sysCastHelperName
}

func sysCastHelperExists() bool {
	if fi, err := os.Stat(sysCastHelperPath()); err == nil && !fi.IsDir() && fi.Size() > 0 {
		return true
	}
	return false
}

func sysCastProbeStatic() sysCastStaticInfo {
	host, err := os.Hostname()
	if err != nil || strings.TrimSpace(host) == "" {
		host = "Windows-PC"
	}
	st := sysCastStaticInfo{
		PCName:            sysCastDisplayName(host),
		ReceiverInstalled: sysCastHelperExists(),
	}
	supported, wifi, reason := sysCastWifiDisplaySupport()
	st.Supported = supported
	st.WiFi = wifi
	st.Reason = reason
	return st
}

// sysCastWifiDisplaySupport 通过 netsh 查询 Wi-Fi 驱动的 Miracast（Wi-Fi Display）能力。
func sysCastWifiDisplaySupport() (supported bool, wifi bool, reason string) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "netsh", "wlan", "show", "driver")
	hideCmdWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return false, false, "未检测到可用的 Wi-Fi 网卡（系统无线投屏需要支持无线显示的 Wi-Fi 网卡）"
	}
	text := string(out)
	if m := sysCastWirelessDispRe.FindStringSubmatch(text); len(m) == 2 {
		supported = sysCastAffirmative(m[1])
	}
	if m := sysCastWirelessDriverRe.FindStringSubmatch(text); len(m) == 2 {
		wifi = sysCastAffirmative(m[1])
	}
	if supported {
		return true, wifi, ""
	}
	if !wifi {
		return false, false, "当前 Wi-Fi 驱动不支持无线显示（Miracast），无法作为系统无线投屏接收端"
	}
	if sysCastWirelessDispRe.MatchString(text) {
		return false, wifi, "当前显卡驱动或 Wi-Fi 驱动未开启无线显示支持（请在「投影到此电脑」里查看系统提示）"
	}
	return false, wifi, "没有检测到支持无线显示的 Wi-Fi 网卡"
}

// sysCastAffirmative 兼容不同语言的「是 / Yes / はい」。
func sysCastAffirmative(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "yes", "是", "はい":
		return true
	}
	return false
}

// sysCastReceiverRunning 检查自研投屏接收端 LumferryCast.exe 是否在运行。
func sysCastReceiverRunning() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "tasklist", "/FI", "IMAGENAME eq "+sysCastHelperName, "/FO", "CSV", "/NH")
	hideCmdWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	return strings.Contains(strings.ToLower(string(out)), `"lumferrycast.exe"`)
}

// sysCastShellOpen 用 ShellExecuteW 打开协议 / URI / 设置页。
func sysCastShellOpen(target string) error {
	verb, _ := syscall.UTF16PtrFromString("open")
	file, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	r, _, _ := sysCastShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		0, 0,
		uintptr(1), // SW_SHOWNORMAL
	)
	if r <= 32 {
		return fmt.Errorf("ShellExecute 返回 %d", r)
	}
	return nil
}

// sysCastLaunchReceiver 启动自研投屏接收端；已有实例时由单实例互斥把窗口置于前台。
func sysCastLaunchReceiver() error {
	helper := sysCastHelperPath()
	if !sysCastHelperExists() {
		return fmt.Errorf("未找到 %s", helper)
	}
	cmd := exec.Command(helper)
	cmd.Dir = filepath.Dir(helper)
	// 注意：不能给 GUI 接收端设置 HideWindow / SW_HIDE，否则首次创建的主窗口会被隐藏。
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

func sysCastOpenProjectionSettings() error {
	return sysCastShellOpen("ms-settings:project")
}

func sysCastStopReceiver() error {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "taskkill", "/IM", sysCastHelperName, "/F")
	hideCmdWindow(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		lower := strings.ToLower(string(out))
		if strings.Contains(lower, "not found") ||
			strings.Contains(string(out), "没有") || strings.Contains(string(out), "找不到") {
			return nil
		}
		return errors.New("taskkill 取消失败")
	}
	return nil
}