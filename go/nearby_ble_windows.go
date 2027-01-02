// SPDX-License-Identifier: GPL-3.0-only

//go:build windows

// nearby_ble_windows.go: Windows 上的「蓝牙匿名附近发现」。
//
// 两件事：
//  1. 发布：把内嵌的 blebeacon.exe（WinRT BluetoothLEAdvertisementPublisher）
//     解压到 %LOCALAPPDATA%\Lumferry\tools\ 后拉起，广播本机每 10 分钟轮换的匿名标签；
//     标签到时间片边界时自动重启子进程换新标签，软件退出/关闭时一并结束子进程。
//  2. 搜索：周期性复用 blewatch.exe 做 3 秒 BLE 扫描，解析厂商数据里的光埠匿名标签，
//     交给 noteBlePeer 与 Wi-Fi 发现结果按标签合并（同一台手机显示为 wifi+ble）。
package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

//go:embed assets/ble/blebeacon.exe.gz
var nearbyBeaconGz []byte

var (
	nearbyBeaconOnce sync.Once
	nearbyBeaconVal  string
	nearbyBeaconErr  error
)

func ensureNearbyBeaconHelper() (string, error) {
	nearbyBeaconOnce.Do(func() {
		dir := filepath.Join(hwshareDataDir(), "tools")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			nearbyBeaconErr = err
			return
		}
		zr, err := gzip.NewReader(bytes.NewReader(nearbyBeaconGz))
		if err != nil {
			nearbyBeaconErr = err
			return
		}
		data, err := io.ReadAll(zr)
		_ = zr.Close()
		if err != nil {
			nearbyBeaconErr = err
			return
		}
		dst := filepath.Join(dir, "blebeacon.exe")
		if st, err := os.Stat(dst); err != nil || st.Size() != int64(len(data)) {
			if err := writeFileAtomic(dst, data); err != nil {
				nearbyBeaconErr = err
				return
			}
		}
		nearbyBeaconVal = dst
	})
	return nearbyBeaconVal, nearbyBeaconErr
}

// cleanupStaleNearbyBeacons 结束上次异常退出（崩溃/被强制结束）遗留的蓝牙信标子进程，
// 避免旧时间片的标签继续广播、多个信标进程同时占用蓝牙发布器。
func cleanupStaleNearbyBeacons() {
	cmd := exec.Command("taskkill", "/F", "/IM", "blebeacon.exe")
	hideCmdWindow(cmd)
	_ = cmd.Run()
}

// startNearbyDiscovery 启动蓝牙发布与扫描循环；只由 appCollabServer.start 调用一次。
func (as *appCollabServer) startNearbyDiscovery() {
	if as == nil {
		return
	}
	cleanupStaleNearbyBeacons()
	go as.nearbyBlePublishLoop()
	go as.nearbyBleScanLoop()
}

type beaconStartResult struct {
	OK     bool   `json:"ok"`
	Status string `json:"status"`
	Error  string `json:"error"`
}

// startBeaconProcess 启动一次 blebeacon.exe，等它打印启动结果后返回进程句柄。
func startBeaconProcess(exe, tag string) (*exec.Cmd, error) {
	cmd := exec.Command(exe, tag)
	hideCmdWindow(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	lineCh := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		if sc.Scan() {
			lineCh <- strings.TrimSpace(sc.Text())
		} else {
			lineCh <- ""
			return
		}
		// stdout 继续读走，避免子进程后续写错误行时把管道写满阻塞。
		for sc.Scan() {
		}
	}()
	var line string
	select {
	case line = <-lineCh:
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, errors.New("蓝牙信标组件启动超时")
	}
	var res beaconStartResult
	_ = json.Unmarshal([]byte(line), &res)
	if !res.OK || res.Error != "" {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if res.Error != "" {
			return nil, errors.New(res.Error)
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = "蓝牙信标组件启动失败"
		}
		return nil, errors.New(msg)
	}
	return cmd, nil
}

// nearbyBlePublishLoop 维护匿名信标发布：每到一个新的 10 分钟时间片就换新标签重启。
func (as *appCollabServer) nearbyBlePublishLoop() {
	exe, err := ensureNearbyBeaconHelper()
	if err != nil {
		as.setBLEStatus("蓝牙信标组件不可用 · 仅 Wi-Fi 发现", false)
		return
	}
	for {
		select {
		case <-as.stop:
			return
		default:
		}
		tag := nearbyTagHex()
		if tag == "" {
			as.setBLEStatus("本机匿名身份未就绪 · 仅 Wi-Fi 发现", false)
			select {
			case <-as.stop:
				return
			case <-time.After(5 * time.Second):
			}
			continue
		}
		cmd, err := startBeaconProcess(exe, tag)
		if err != nil {
			as.setBLEStatus("蓝牙不可用 · 仅 Wi-Fi 发现（"+err.Error()+"）", false)
			select {
			case <-as.stop:
				return
			case <-time.After(25 * time.Second):
			}
			continue
		}
		as.setBLEStatus("蓝牙与 Wi-Fi 匿名发现中", true)
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		// 等下一个时间片边界后再换标签；提前 ±1 秒避免与对端时间片错位。
		now := time.Now()
		nextBoundary := time.Unix((now.Unix()/nearbyEpochSeconds+1)*nearbyEpochSeconds, 0)
		wait := time.Until(nextBoundary) + 1500*time.Millisecond
		if wait < 5*time.Second {
			wait = 5 * time.Second
		}
		timer := time.NewTimer(wait)
		stopping := false
		select {
		case <-as.stop:
			stopping = true
		case <-done:
			// 子进程提前退出（蓝牙被关闭、被系统停掉等），稍后重试。
			_ = timer.Stop()
			if !stopping {
				as.setBLEStatus("蓝牙信标已停止 · 仅 Wi-Fi 发现，稍后重试", false)
				select {
				case <-as.stop:
					return
				case <-time.After(15 * time.Second):
				}
			}
			continue
		case <-timer.C:
		}
		_ = timer.Stop()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
		if stopping {
			return
		}
	}
}

// nearbyBleScanLoop 周期性扫描 BLE 广播，把光埠匿名标签合并进 nearby 列表。
func (as *appCollabServer) nearbyBleScanLoop() {
	select {
	case <-as.stop:
		return
	case <-time.After(3 * time.Second):
	}
	for {
		list, err := bleScanNow(3)
		if err == nil {
			own := nearbyTagHex()
			kinds := bleLumferryKinds(list)
			for tag, rssi := range bleLumferryTags(list) {
				if tag != "" && tag != own {
					as.noteBlePeerKind(tag, rssi, kinds[tag])
				}
			}
		}
		select {
		case <-as.stop:
			return
		case <-time.After(12 * time.Second):
		}
	}
}
