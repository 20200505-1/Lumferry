// SPDX-License-Identifier: GPL-3.0-only
//
// mirror_assets.go: 首次使用「投屏」时把内嵌的投屏组件解压到
// %LOCALAPPDATA%\Lumferry\tools\：
//   - adb.exe / AdbWinApi.dll / AdbWinUsbApi.dll：Google platform-tools（Android 调试桥）
//   - scrcpy-server.jar：Genymobile scrcpy v3.1 的设备端服务（Apache-2.0）
//
// 进程内只解压一次；目标文件大小一致时跳过重写，避免每次启动都写盘。
package main

import (
	"bytes"
	"compress/gzip"
	"embed"
	"io"
	"os"
	"path/filepath"
	"sync"
)

//go:embed assets/mirror/adb.exe.gz assets/mirror/AdbWinApi.dll.gz assets/mirror/AdbWinUsbApi.dll.gz assets/mirror/scrcpy-server.jar.gz
var mirrorAssets embed.FS

type mirrorTools struct {
	adb       string
	serverJar string
}

var (
	mirrorToolsOnce sync.Once
	mirrorToolsVal  mirrorTools
	mirrorToolsErr  error
)

func ensureMirrorTools() (mirrorTools, error) {
	mirrorToolsOnce.Do(func() {
		dir := filepath.Join(hwshareDataDir(), "tools")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			mirrorToolsErr = err
			return
		}
		for _, name := range []string{"adb.exe", "AdbWinApi.dll", "AdbWinUsbApi.dll", "scrcpy-server.jar"} {
			dst := filepath.Join(dir, name)
			raw, err := mirrorAssets.ReadFile("assets/mirror/" + name + ".gz")
			if err != nil {
				mirrorToolsErr = err
				return
			}
			zr, err := gzip.NewReader(bytes.NewReader(raw))
			if err != nil {
				mirrorToolsErr = err
				return
			}
			data, err := io.ReadAll(zr)
			_ = zr.Close()
			if err != nil {
				mirrorToolsErr = err
				return
			}
			if st, err := os.Stat(dst); err == nil && st.Size() == int64(len(data)) {
				continue
			}
			if err := writeFileAtomic(dst, data); err != nil {
				mirrorToolsErr = err
				return
			}
		}
		mirrorToolsVal = mirrorTools{
			adb:       filepath.Join(dir, "adb.exe"),
			serverJar: filepath.Join(dir, "scrcpy-server.jar"),
		}
	})
	return mirrorToolsVal, mirrorToolsErr
}

func writeFileAtomic(dst string, data []byte) error {
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, 0o755); err != nil {
		return err
	}
	_ = os.Remove(dst)
	return os.Rename(tmp, dst)
}
