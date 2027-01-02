// SPDX-License-Identifier: GPL-3.0-only

//go:build !windows

// nearby_ble_other.go: 非 Windows 平台暂不启用 Windows WinRT 蓝牙信标，
// 保持纯 Wi-Fi 发现，并把状态显示在页面上。
package main

func (as *appCollabServer) startNearbyDiscovery() {
	if as == nil {
		return
	}
	as.setBLEStatus("当前平台仅启用 Wi-Fi 匿名发现", false)
}
