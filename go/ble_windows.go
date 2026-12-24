// SPDX-License-Identifier: GPL-3.0-only

//go:build windows

// ble_windows.go: Windows 上的 BLE 广播扫描——把内嵌的 blewatch.exe（WinRT
// BluetoothLEAdvertisementWatcher 的 .NET Framework 小工具，源码见
// notes/tools/blewatch）解压到 %LOCALAPPDATA%\Lumferry\tools\ 后拉起，
// 无窗口运行，读它逐行输出的 JSON。只在用户点“扫描蓝牙”时执行。
package main

import (
	"bytes"
	"compress/gzip"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed assets/ble/blewatch.exe.gz
var bleHelperGz []byte

var (
	bleHelperOnce sync.Once
	bleHelperVal  string
	bleHelperErr  error
)

// ensureBleHelper 首次使用时把内嵌的 blewatch.exe 解压到 tools 目录；
// 目标文件大小一致时跳过重写。
func ensureBleHelper() (string, error) {
	bleHelperOnce.Do(func() {
		dir := filepath.Join(hwshareDataDir(), "tools")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			bleHelperErr = err
			return
		}
		zr, err := gzip.NewReader(bytes.NewReader(bleHelperGz))
		if err != nil {
			bleHelperErr = err
			return
		}
		data, err := io.ReadAll(zr)
		_ = zr.Close()
		if err != nil {
			bleHelperErr = err
			return
		}
		dst := filepath.Join(dir, "blewatch.exe")
		if st, err := os.Stat(dst); err != nil || st.Size() != int64(len(data)) {
			if err := writeFileAtomic(dst, data); err != nil {
				bleHelperErr = err
				return
			}
		}
		bleHelperVal = dst
	})
	return bleHelperVal, bleHelperErr
}

// bleScanNow 监听 BLE 广播 secs 秒并返回解析后的设备列表。
// 错误只用于“没有蓝牙适配器 / 蓝牙已关闭 / 监听被中止”这类真正的失败；
// 没听到任何广播时返回空列表、nil。
func bleScanNow(secs int) ([]bleDevice, error) {
	exe, err := ensureBleHelper()
	if err != nil {
		return nil, fmt.Errorf("准备 BLE 监听组件失败: %v", err)
	}
	if secs < 2 {
		secs = 2
	}
	if secs > 30 {
		secs = 30
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(secs+25)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, strconv.Itoa(secs))
	hideCmdWindow(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	// helper 出错时会先打印 {"error":"..."} 再以非 0 退出；优先采用它给出的原因。
	if list, perr := parseBLEOutput(stdout.Bytes()); perr != nil {
		return nil, perr
	} else if runErr == nil {
		return list, nil
	}
	if ctx.Err() == context.DeadlineExceeded {
		return nil, errors.New("BLE 监听超时")
	}
	msg := strings.TrimSpace(stderr.String())
	if msg == "" {
		msg = runErr.Error()
	}
	return nil, fmt.Errorf("BLE 监听组件异常退出: %s", msg)
}
