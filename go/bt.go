// SPDX-License-Identifier: GPL-3.0-only
//
// bt.go: 蓝牙发现其他设备的公共数据类型（Windows 实现在 bt_windows.go）。
// 说明：华为分享的新 LAN 协议本身走 Wi-Fi/UDP 5684；蓝牙查询只是补充能力——
// 列出附近处于可检测状态的蓝牙设备（耳机/手表/平板等），不在分享协议链路里。
package main

import (
	"sort"
	"strings"
)

type btDevice struct {
	Name          string `json:"name"`
	Address       string `json:"address"`
	Connected     bool   `json:"connected,omitempty"`
	Remembered    bool   `json:"remembered,omitempty"`
	Authenticated bool   `json:"authenticated,omitempty"`
	// 品牌识别（brand.go）：按蓝牙设备名推断，例如 vivo X100 / Redmi K70 / HONOR Magic6
	BrandKey  string `json:"brandKey,omitempty"`
	BrandName string `json:"brandName,omitempty"`

	// Transport：空/classic = 经典蓝牙查询；ble = BLE 广播扫描（ble.go）。
	Transport string `json:"transport,omitempty"`
	RSSI      int    `json:"rssi,omitempty"` // 仅 BLE 设备：最强信号 dBm
	Note      string `json:"note,omitempty"` // 识别说明，如「小米互传 · BLE 广播」
}

type btStatus struct {
	Supported bool       `json:"supported"`
	Available bool       `json:"available"`
	Radio     string     `json:"radio,omitempty"`
	Scanning  bool       `json:"scanning"`
	Devices   []btDevice `json:"devices,omitempty"`
	Error     string     `json:"error,omitempty"`
	ScannedAt int64      `json:"scannedAt,omitempty"`

	// BLE 广播扫描的附带信息：错误原因；匿名信标（无名字也无品牌，只计数不展示）。
	BLEError     string `json:"bleError,omitempty"`
	BLEAnonymous int    `json:"bleAnonymous,omitempty"`
}

// sortBTDevices：已连接优先，其次有品牌信息的，最后按名称。
func sortBTDevices(list []btDevice) {
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Connected != list[j].Connected {
			return list[i].Connected
		}
		bi, bj := list[i].BrandKey != "", list[j].BrandKey != ""
		if bi != bj {
			return bi
		}
		return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name)
	})
}
