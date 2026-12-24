// SPDX-License-Identifier: GPL-3.0-only

//go:build !windows

package main

func btScanNow() btStatus {
	return btStatus{Supported: false, Error: "蓝牙发现目前只支持 Windows"}
}
