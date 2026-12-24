// SPDX-License-Identifier: GPL-3.0-only
//
// desktop_common.go: 与平台无关的桌面外壳小工具。
package main

import (
	"os"
	"path/filepath"
)

// desktopRecvFolderName 是默认的“收到的文件”文件夹名：放在软件（exe）所在目录下。
const desktopRecvFolderName = "光束传送"

// desktopRecvDirBeside 返回 exe 同级的默认接收目录，例如
// D:\Software\LinkBeam\LinkBeam.exe → D:\Software\LinkBeam\光束传送。
func desktopRecvDirBeside(exe string) string {
	return filepath.Join(filepath.Dir(exe), desktopRecvFolderName)
}

// defaultDesktopRecvDir 桌面模式下接收目录放在 exe 旁边的「光束传送」文件夹（自动创建）：
// 托盘/开机自启时工作目录可能是 system32 或空，不能依赖相对路径。
func defaultDesktopRecvDir() string {
	if exe, err := os.Executable(); err == nil && exe != "" {
		d := desktopRecvDirBeside(exe)
		if os.MkdirAll(d, 0o755) == nil {
			return d
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		d := filepath.Join(home, "Downloads", desktopRecvFolderName)
		if os.MkdirAll(d, 0o755) == nil {
			return d
		}
	}
	d := filepath.Join(os.TempDir(), "hwshare-"+desktopRecvFolderName)
	_ = os.MkdirAll(d, 0o755)
	return d
}
