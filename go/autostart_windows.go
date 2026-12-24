// SPDX-License-Identifier: GPL-3.0-only

//go:build windows

package main

import (
	"fmt"
	"os"
	"strings"

	reg "golang.org/x/sys/windows/registry"
)

// autoStartValueName 是 LinkBeam（光束传送）在 Run 键下的名字；
// legacyAutoStartValueName 是改名前的旧值（隔空闪传 / AirFlash），开关时顺手清掉。
const (
	autoStartValueName       = "LinkBeam"
	legacyAutoStartValueName = "AirFlash"
)

// setAutoStart 在 HKCU\...\Run 下登记 / 移除开机自启动项：`"<exe>" -tray`。
// -tray 模式只起后台服务 + 托盘图标，不创建 WebView2 窗口，占用很小。
func setAutoStart(enabled bool, exePath string) error {
	key, _, err := reg.CreateKey(reg.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Run`, reg.SET_VALUE|reg.QUERY_VALUE)
	if err != nil {
		return fmt.Errorf("打开注册表启动项失败: %v", err)
	}
	defer key.Close()
	if !enabled {
		for _, name := range []string{autoStartValueName, legacyAutoStartValueName} {
			if err := key.DeleteValue(name); err != nil && err != reg.ErrNotExist {
				return fmt.Errorf("移除开机自启动失败: %v", err)
			}
		}
		return nil
	}
	// 删掉改名前的旧启动项，避免两条同时存在。
	_ = key.DeleteValue(legacyAutoStartValueName)
	if exePath == "" {
		exePath, err = os.Executable()
		if err != nil {
			return fmt.Errorf("找不到程序路径: %v", err)
		}
	}
	cmd := `"` + exePath + `" -tray`
	if err := key.SetStringValue(autoStartValueName, cmd); err != nil {
		return fmt.Errorf("写入开机自启动失败: %v", err)
	}
	return nil
}

// isAutoStartEnabled 只认指向当前 exe 的启动项（用户挪动 exe 后旧路径不算）。
func isAutoStartEnabled() bool {
	key, err := reg.OpenKey(reg.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Run`, reg.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer key.Close()
	val, _, err := key.GetStringValue(autoStartValueName)
	if err != nil || val == "" {
		return false
	}
	exe, err := os.Executable()
	if err != nil {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(strings.SplitN(val, " -tray", 2)[0]), `"`+exe+`"`)
}
