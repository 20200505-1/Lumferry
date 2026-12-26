// SPDX-License-Identifier: GPL-3.0-only
//
// smbscan.go: 旧款鸿蒙设备（HarmonyOS 2/3/4）在“共享至电脑”模式下不会一直
// 应答华为分享的 UDP 探测，雷达上容易空着。它们这时必定在 TCP 445 上跑
// SMB1（NT LM 0.12）服务，所以这里对局域网做一次轻量的 SMB1 协商探测：
// 命中者就是能走“共享至电脑”通道的旧式设备，结果并进设备表，雷达上以
// 琥珀色“旧 · 共享”光球出现，点它即可跳到共享浏览页。
package main

import (
	"context"
	"fmt"
	"net"
	"sort"
	"sync"
)

// filterSMBHosts 过滤掉网关地址（路由器/光猫也可能开着 SMB1，但绝不是
// 旧款鸿蒙设备的“共享至电脑”），同时按字典序去重输出。
func filterSMBHosts(hosts []string, skip map[string]bool) []string {
	seen := make(map[string]bool, len(hosts))
	out := make([]string, 0, len(hosts))
	for _, h := range hosts {
		if h == "" || seen[h] || skip[h] {
			continue
		}
		seen[h] = true
		out = append(out, h)
	}
	sort.Strings(out)
	return out
}

// scanSMB1Hosts 并发探测本机所在 /24 网段内所有主机的 445 端口（仅接受
// SMB1 + 扩展安全的应答）。最坏耗时约 4 轮 * 450ms，对局域网几乎无负担。
func scanSMB1Hosts(ctx context.Context, lan *lanInfo) []string {
	if lan == nil {
		return nil
	}
	ip4 := net.ParseIP(lan.Address).To4()
	if ip4 == nil {
		return nil
	}
	skip := defaultGatewayIPs()
	hosts := make([]string, 0, 254)
	for i := 1; i <= 254; i++ {
		h := fmt.Sprintf("%d.%d.%d.%d", ip4[0], ip4[1], ip4[2], i)
		if h == lan.Address || skip[h] {
			continue
		}
		hosts = append(hosts, h)
	}

	const workers = 64
	sem := make(chan struct{}, workers)
	var mu sync.Mutex
	var found []string
	var wg sync.WaitGroup
	for _, h := range hosts {
		if ctx.Err() != nil {
			break
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(host string) {
			defer wg.Done()
			defer func() { <-sem }()
			if smbProbeSMB1(host) {
				mu.Lock()
				found = append(found, host)
				mu.Unlock()
			}
		}(h)
	}
	wg.Wait()
	return filterSMBHosts(found, skip)
}
