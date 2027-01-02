//go:build windows

package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
	winreg "golang.org/x/sys/windows/registry"
)

// mihcProcessIsExtractedEngine 判断给定 PID 是否就是光埠快传释放目录里的无界面协议引擎。
// 用于应用重启后接管上一次启动的插件引擎时，停用插件仍能可靠停止它（不误伤第三方独立实例）。
func mihcProcessIsExtractedEngine(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 1024)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return false
	}
	got := filepath.Clean(windows.UTF16ToString(buf[:n]))
	want := filepath.Clean(mihcExePath())
	return strings.EqualFold(got, want)
}

// launchMiHCDaemon 只以无界面后台守护模式启动内置协议引擎（--daemon）。
// 不再支持也不会打开小米互联轻量版的设置中心或发送窗口（--settings / --send-ui）。
func launchMiHCDaemon(exe, dir string) error {
	cmd := exec.Command(exe, "--daemon")
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000008} // DETACHED_PROCESS
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

// mihcCleanupLegacyAutostart 删除旧版本可能写入 HKCU Run 的 MiHyperConnectLite 启动项，
// 避免系统登录时单独拉起小米互联轻量版；兼容层内部也强制 auto_start=false。
func mihcCleanupLegacyAutostart() {
	k, err := winreg.OpenKey(winreg.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Run`, winreg.SET_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	_ = k.DeleteValue("MiHyperConnectLite")
}
