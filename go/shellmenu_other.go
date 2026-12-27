// SPDX-License-Identifier: GPL-3.0-only

//go:build !windows

package main

import "errors"

func setShellMenu(enabled bool, exePath string) error {
	if enabled {
		return errors.New("右键菜单发送目前只支持 Windows")
	}
	return nil
}

func isShellMenuEnabled() bool { return false }

func syncShellMenu() {}
