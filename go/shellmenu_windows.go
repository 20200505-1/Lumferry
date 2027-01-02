// SPDX-License-Identifier: GPL-3.0-only

//go:build windows

// shellmenu_windows.go: 在资源管理器右键菜单里登记 / 移除「用光埠快传发送」。
// 只写当前用户（HKCU），不需要管理员权限，也不改动系统级文件关联。
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	reg "golang.org/x/sys/windows/registry"
)

const (
	shellMenuVerb      = "LumferrySend"
	shellMenuLabel     = "用光埠快传发送"
	shellMenuWin11Hint = "Windows 11 位于右键菜单的「显示更多选项」中"
	shellMenuKeyStar   = `Software\Classes\*\shell\` + shellMenuVerb
	shellMenuKeyDir    = `Software\Classes\Directory\shell\` + shellMenuVerb
	shellMenuArg       = "--send"
)

// shellMenuIconValue 返回右键菜单与「发送到」快捷方式应使用的图标：
// 优先用按品牌图标内容哈希生成的专用 .ico（避免资源管理器复用 exe 路径的旧图标缓存），
// 失败时退回 exe 自身图标。regIcon 为注册表 Icon 值，shortcutIcon 为 WScript IconLocation 的文件部分。
func shellMenuIconValue(exePath string) (regIcon, shortcutIcon string) {
	if p, err := desktopIconEnsureIconFile(); err == nil && strings.TrimSpace(p) != "" {
		return p + ",0", p
	}
	if strings.TrimSpace(exePath) == "" {
		return "", ""
	}
	return exePath + ",0", exePath
}

// setShellMenu 登记或移除文件 / 文件夹的右键发送 verb。
func setShellMenu(enabled bool, exePath string) error {
	if !enabled {
		for _, key := range []string{shellMenuKeyStar, shellMenuKeyDir} {
			if err := deleteRegTree(reg.CURRENT_USER, key); err != nil {
				return fmt.Errorf("移除右键菜单失败: %v", err)
			}
		}
		setSendToShortcut(false, "", "")
		notifyShellAssocChanged()
		return nil
	}
	if exePath == "" {
		var err error
		exePath, err = os.Executable()
		if err != nil {
			return fmt.Errorf("找不到程序路径: %v", err)
		}
	}
	regIcon, shortcutIcon := shellMenuIconValue(exePath)
	cmd := `"` + exePath + `" ` + shellMenuArg + ` "%1"`
	for _, key := range []string{shellMenuKeyStar, shellMenuKeyDir} {
		k, _, err := reg.CreateKey(reg.CURRENT_USER, key, reg.WRITE)
		if err != nil {
			return fmt.Errorf("写入右键菜单失败: %v", err)
		}
		_ = k.SetStringValue("MUIVerb", shellMenuLabel)
		_ = k.SetStringValue("Icon", regIcon)
		// Player：选中多个文件时菜单仍然显示，资源管理器为每个文件各调用一次；
		// 后端待发送队列会按路径去重，多选不会重复。
		_ = k.SetStringValue("MultiSelectModel", "Player")
		_ = k.Close()
		ck, _, err := reg.CreateKey(reg.CURRENT_USER, key+`\command`, reg.WRITE)
		if err != nil {
			return fmt.Errorf("写入右键菜单命令失败: %v", err)
		}
		if err := ck.SetStringValue("", cmd); err != nil {
			_ = ck.Close()
			return fmt.Errorf("写入右键菜单命令失败: %v", err)
		}
		_ = ck.Close()
	}
	// 通知资源管理器刷新关联与右键菜单图标（失败不影响功能，下次打开资源管理器即生效）。
	notifyShellAssocChanged()
	// 同时登记「发送到」菜单快捷方式（%APPDATA%\Microsoft\Windows\SendTo\光埠快传.lnk），
	// 资源管理器选中文件 → 右键「发送到 → 光埠快传」即可直接弹出迷你分享窗。
	setSendToShortcut(true, exePath, shortcutIcon)
	return nil
}

// sendToShortcutPath 返回当前用户「发送到」菜单目录里的光埠快传快捷方式路径。
func sendToShortcutPath() string {
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		return ""
	}
	return filepath.Join(dir, "Microsoft", "Windows", "SendTo", "光埠快传.lnk")
}

// setSendToShortcut 创建或删除「发送到」快捷方式（目标：当前 exe，参数 --send）。
// 用系统自带 WScript.Shell COM 生成 .lnk，不引入额外依赖；失败不影响右键菜单。
// shortcutIcon 指向当前品牌图标的专用 .ico；空时自动按 exePath 计算。
func setSendToShortcut(enabled bool, exePath, shortcutIcon string) {
	lnk := sendToShortcutPath()
	if lnk == "" {
		return
	}
	if !enabled {
		_ = os.Remove(lnk)
		notifyShellShortcutChanged(lnk)
		return
	}
	if exePath == "" {
		exePath, _ = os.Executable()
	}
	if exePath == "" {
		return
	}
	if strings.TrimSpace(shortcutIcon) == "" {
		_, shortcutIcon = shellMenuIconValue(exePath)
	}
	if strings.TrimSpace(shortcutIcon) == "" {
		shortcutIcon = exePath
	}
	_ = os.MkdirAll(filepath.Dir(lnk), 0o755)
	quote := func(s string) string { return strings.ReplaceAll(s, "'", "''") }
	script := "$s=(New-Object -ComObject WScript.Shell).CreateShortcut('" + quote(lnk) + "');" +
		"$s.TargetPath='" + quote(exePath) + "';" +
		"$s.Arguments='" + shellMenuArg + "';" +
		"$s.WorkingDirectory='" + quote(filepath.Dir(exePath)) + "';" +
		"$s.IconLocation='" + quote(shortcutIcon) + ",0';" +
		"$s.Description='" + shellMenuLabel + "';" +
		"$s.Save()"
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Run(); err == nil {
		notifyShellShortcutChanged(lnk)
	}
}

func isShellMenuEnabled() bool {
	exePath, err := os.Executable()
	if err != nil {
		return false
	}
	for _, base := range []string{shellMenuKeyStar, shellMenuKeyDir} {
		ck, err := reg.OpenKey(reg.CURRENT_USER, base+`\command`, reg.QUERY_VALUE)
		if err != nil {
			return false
		}
		val, _, err := ck.GetStringValue("")
		_ = ck.Close()
		if err != nil {
			return false
		}
		if !strings.Contains(strings.ToLower(val), strings.ToLower(`"`+exePath+`"`)) {
			return false
		}
	}
	return true
}

func deleteRegTree(root reg.Key, path string) error {
	// 先递归删除子键（command），再删除父键。
	k, err := reg.OpenKey(root, path, reg.QUERY_VALUE|reg.ENUMERATE_SUB_KEYS)
	if err != nil {
		if err == reg.ErrNotExist {
			return nil
		}
		return err
	}
	names, _ := k.ReadSubKeyNames(-1)
	_ = k.Close()
	for _, n := range names {
		_ = reg.DeleteKey(root, path+`\`+n)
	}
	err = reg.DeleteKey(root, path)
	if err == reg.ErrNotExist {
		return nil
	}
	return err
}

// syncShellMenu 在启动时按用户设置同步右键菜单（默认开启；指向当前 exe 路径）。
func syncShellMenu() {
	cfg := loadConfig()
	if err := setShellMenu(!cfg.ShellMenuOff, ""); err != nil {
		fmt.Fprintln(os.Stderr, "[shellmenu]", err)
	}
}
