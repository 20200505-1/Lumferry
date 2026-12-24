// SPDX-License-Identifier: GPL-3.0-only

//go:build !windows

package main

import "errors"

// bleScanNow 只在 Windows 上实现（WinRT BluetoothLEAdvertisementWatcher）。
func bleScanNow(secs int) ([]bleDevice, error) {
	return nil, errors.New("BLE 广播扫描目前只支持 Windows")
}
