// SPDX-License-Identifier: GPL-3.0-only
//
// pickdir_other.go: 非 Windows 平台的占位实现（文件选择框只在 Windows 桌面上提供）。
//go:build !windows

package main

import "errors"

func pickFolderNative(title, initial string) (string, bool, error) {
	return "", false, errors.New("当前系统不支持打开文件夹选择框，请直接填写绝对路径")
}
