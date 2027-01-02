// SPDX-License-Identifier: GPL-3.0-only

//go:build windows

// desktopicon_windows.go: 在 Windows 桌面创建 / 读取 / 删除「光埠快传.lnk」。
// 快捷方式通过系统自带 WScript.Shell COM 生成与读取（与右键「发送到」快捷方式同一套做法），
// 不写注册表、不需要管理员权限；桌面目录用 SHGetFolderPathW(CSIDL_DESKTOPDIRECTORY) 获取，
// 兼容 OneDrive 重定向或用户手动移动过的桌面。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	csidlDesktopDirectory = 0x0010
	desktopIconLnkName    = "光埠快传.lnk"
	desktopIconDesc       = "光埠快传 · Lumferry"
)

type desktopIconLnk struct {
	Target           string `json:"target"`
	Args             string `json:"args"`
	WorkingDirectory string `json:"wd"`
	IconLocation     string `json:"icon"`
	Description      string `json:"desc"`
}

func desktopIconSupported() bool { return true }

var procSHGetFolderPathW = syscall.NewLazyDLL("shell32.dll").NewProc("SHGetFolderPathW")

// desktopIconDesktopDir 返回当前用户真实桌面目录（跟随 OneDrive/文件夹重定向）。
func desktopIconDesktopDir() string {
	buf := make([]uint16, 260)
	if procSHGetFolderPathW.Find() == nil {
		r, _, _ := procSHGetFolderPathW.Call(0, csidlDesktopDirectory, 0, 0, uintptr(unsafe.Pointer(&buf[0])))
		if r == 0 {
			if s := strings.TrimSpace(syscall.UTF16ToString(buf)); s != "" {
				return s
			}
		}
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Desktop")
}

func desktopIconShortcutPath() string {
	dir := desktopIconDesktopDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, desktopIconLnkName)
}

func psQuote(s string) string {
	return strings.ReplaceAll(s, "'", "''")
}

func runHiddenPowerShell(script string, timeout time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-WindowStyle", "Hidden", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.Output()
	if err != nil {
		msg := ""
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			msg = strings.TrimSpace(string(ee.Stderr))
		}
		if msg == "" {
			msg = err.Error()
		}
		// 去掉 PowerShell 的英文 CLIXML 噪声，只保留最后一行可读信息。
		if i := strings.LastIndex(msg, "\n"); i >= 0 {
			msg = strings.TrimSpace(msg[i+1:])
		}
		return out, fmt.Errorf("%s", msg)
	}
	return out, nil
}

// desktopIconWriteShortcut 先生成到同目录临时文件，再原子替换目标 .lnk，避免失败时丢掉原快捷方式。
// iconPath 指向按品牌图标内容哈希生成的专用 .ico，避免 Explorer 复用同名 exe 的旧图标缓存。
func desktopIconWriteShortcut(exePath, iconPath, lnk string) error {
	if strings.TrimSpace(exePath) == "" || strings.TrimSpace(lnk) == "" {
		return errors.New("找不到当前程序路径或桌面目录")
	}
	if strings.TrimSpace(iconPath) == "" {
		iconPath = exePath
	}
	dir := filepath.Dir(lnk)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("无法访问桌面目录：%v", err)
	}
	tmp := filepath.Join(dir, "光埠快传.new.lnk")
	_ = os.Chmod(tmp, 0o666)
	_ = os.Remove(tmp)
	script := "$ErrorActionPreference='Stop';" +
		"$s=(New-Object -ComObject WScript.Shell).CreateShortcut('" + psQuote(tmp) + "');" +
		"$s.TargetPath='" + psQuote(exePath) + "';" +
		"$s.Arguments='';" +
		"$s.WorkingDirectory='" + psQuote(filepath.Dir(exePath)) + "';" +
		"$s.IconLocation='" + psQuote(iconPath) + ",0';" +
		"$s.Description='" + psQuote(desktopIconDesc) + "';" +
		"$s.WindowStyle=1;$s.Save()"
	if out, err := runHiddenPowerShell(script, 15*time.Second); err != nil {
		_ = os.Remove(tmp)
		if s := strings.TrimSpace(string(out)); s != "" {
			return fmt.Errorf("创建桌面快捷方式失败：%s（%v）", err.Error(), s)
		}
		return fmt.Errorf("创建桌面快捷方式失败：%v", err)
	}
	if fi, err := os.Stat(tmp); err != nil || fi.Size() == 0 {
		_ = os.Remove(tmp)
		return errors.New("创建桌面快捷方式失败：快捷方式文件未生成")
	}
	if _, err := os.Stat(lnk); err == nil {
		_ = os.Chmod(lnk, 0o666) // 清掉只读属性，保证能覆盖旧图标
	}
	if err := os.Rename(tmp, lnk); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("写入桌面快捷方式失败：%v", err)
	}
	notifyShellShortcutChanged(lnk)
	return nil
}

var procSHChangeNotify = syscall.NewLazyDLL("shell32.dll").NewProc("SHChangeNotify")

// notifyShellAssocChanged 通知资源管理器文件关联 / 右键菜单图标已变化。
func notifyShellAssocChanged() {
	if procSHChangeNotify.Find() != nil {
		return
	}
	procSHChangeNotify.Call(0x08000000, 0, 0, 0) // SHCNE_ASSOCCHANGED, SHCNF_IDLIST
}

// notifyShellShortcutChanged 通知资源管理器刷新该快捷方式与所在目录的图标缓存。
func notifyShellShortcutChanged(lnk string) {
	if procSHChangeNotify.Find() != nil {
		return
	}
	if p, err := syscall.UTF16PtrFromString(lnk); err == nil {
		// SHCNE_UPDATEITEM (0x00002000), SHCNF_PATHW (0x0005)
		procSHChangeNotify.Call(0x00002000, 0x0005, uintptr(unsafe.Pointer(p)), 0)
	}
	if d, err := syscall.UTF16PtrFromString(filepath.Dir(lnk)); err == nil {
		// SHCNE_UPDATEDIR (0x00001000), SHCNF_PATHW (0x0005)
		procSHChangeNotify.Call(0x00001000, 0x0005, uintptr(unsafe.Pointer(d)), 0)
	}
}

// desktopIconReadShortcut 读取 .lnk 的目标、参数、图标与起始位置。
func desktopIconReadShortcut(lnk string) (desktopIconLnk, error) {
	var info desktopIconLnk
	if _, err := os.Stat(lnk); err != nil {
		return info, err
	}
	script := "[Console]::OutputEncoding=[System.Text.Encoding]::UTF8;" +
		"$ErrorActionPreference='Stop';" +
		"$s=(New-Object -ComObject WScript.Shell).CreateShortcut('" + psQuote(lnk) + "');" +
		"[pscustomobject]@{target=$s.TargetPath;args=$s.Arguments;wd=$s.WorkingDirectory;icon=$s.IconLocation;desc=$s.Description} | ConvertTo-Json -Compress"
	out, err := runHiddenPowerShell(script, 10*time.Second)
	if err != nil {
		return info, fmt.Errorf("读取快捷方式失败：%v", err)
	}
	s := strings.TrimSpace(string(out))
	if i, j := strings.Index(s, "{"), strings.LastIndex(s, "}"); i >= 0 && j > i {
		s = s[i : j+1]
	}
	if err := json.Unmarshal([]byte(s), &info); err != nil {
		return info, fmt.Errorf("解析快捷方式失败：%v", err)
	}
	return info, nil
}

func desktopIconDeleteShortcut(lnk string) error {
	if strings.TrimSpace(lnk) == "" {
		return nil
	}
	if fi, err := os.Stat(lnk); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	} else if fi.IsDir() {
		return errors.New("桌面上的同名项目是文件夹，未删除")
	}
	_ = os.Chmod(lnk, 0o666)
	if err := os.Remove(lnk); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("删除桌面快捷方式失败：%v", err)
	}
	notifyShellShortcutChanged(lnk)
	return nil
}
