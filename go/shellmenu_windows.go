// SPDX-License-Identifier: GPL-3.0-only

//go:build windows

// shellmenu_windows.go: 在资源管理器右键菜单里登记 / 移除「用光埠快传发送」。
// 只写当前用户（HKCU），不需要管理员权限，也不改动系统级文件关联。
package main

import (
	"fmt"
	"os"
	"strings"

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

// setShellMenu 登记或移除文件 / 文件夹的右键发送 verb。
func setShellMenu(enabled bool, exePath string) error {
	if !enabled {
		for _, key := range []string{shellMenuKeyStar, shellMenuKeyDir} {
			if err := deleteRegTree(reg.CURRENT_USER, key); err != nil {
				return fmt.Errorf("移除右键菜单失败: %v", err)
			}
		}
		return nil
	}
	if exePath == "" {
		var err error
		exePath, err = os.Executable()
		if err != nil {
			return fmt.Errorf("找不到程序路径: %v", err)
		}
	}
	cmd := `"` + exePath + `" ` + shellMenuArg + ` "%1"`
	for _, key := range []string{shellMenuKeyStar, shellMenuKeyDir} {
		k, _, err := reg.CreateKey(reg.CURRENT_USER, key, reg.WRITE)
		if err != nil {
			return fmt.Errorf("写入右键菜单失败: %v", err)
		}
		_ = k.SetStringValue("MUIVerb", shellMenuLabel)
		_ = k.SetStringValue("Icon", exePath)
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
	// 通知资源管理器刷新关联（失败不影响功能，下次打开资源管理器即生效）。
	_, _ = reg.OpenKey(reg.CURRENT_USER, `Software\Classes\*\shell`, reg.QUERY_VALUE)
	return nil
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
