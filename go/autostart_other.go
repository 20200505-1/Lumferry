// SPDX-License-Identifier: GPL-3.0-only

//go:build !windows

package main

import "errors"

func setAutoStart(enabled bool, exePath string) error {
	if enabled {
		return errors.New("开机自启动目前只支持 Windows")
	}
	return nil
}

func isAutoStartEnabled() bool { return false }
