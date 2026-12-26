//go:build windows

// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"net"
	"unsafe"

	"golang.org/x/sys/windows"
)

// defaultGatewayIPs 返回当前 IPv4 默认路由的下一跳地址（通常是路由器/光猫）。
// “共享至电脑”的旧款鸿蒙设备不可能是网关本身；SMB1 探测命中网关时要过滤掉，
// 否则带 Samba 的路由器会被误显示成“旧·共享”设备。
func defaultGatewayIPs() map[string]bool {
	out := map[string]bool{}
	var table *windows.MibIpForwardTable2
	if err := windows.GetIpForwardTable2(windows.AF_INET, &table); err != nil || table == nil {
		return out
	}
	defer windows.FreeMibTable(unsafe.Pointer(table))
	for _, row := range table.Rows() {
		if row.DestinationPrefix.Prefix.Family != windows.AF_INET || row.DestinationPrefix.PrefixLength != 0 {
			continue
		}
		if row.NextHop.Family != windows.AF_INET {
			continue
		}
		sa4 := (*windows.RawSockaddrInet4)(unsafe.Pointer(&row.NextHop))
		ip := net.IPv4(sa4.Addr[0], sa4.Addr[1], sa4.Addr[2], sa4.Addr[3])
		if ip.IsLoopback() || ip.IsUnspecified() || !ip.IsPrivate() {
			continue
		}
		out[ip.String()] = true
	}
	return out
}
