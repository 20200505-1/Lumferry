//go:build !windows

// SPDX-License-Identifier: GPL-3.0-only
package main

// defaultGatewayIPs 只在 Windows 上通过系统路由表精确识别网关；其它平台返回空表。
func defaultGatewayIPs() map[string]bool {
	return map[string]bool{}
}
