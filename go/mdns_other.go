// SPDX-License-Identifier: GPL-3.0-only

//go:build !windows

package main

import (
	"errors"
	"net"
)

// mdnsListen 在非 Windows 平台上按网卡逐个加入 224.0.0.251:5353 组播组。
func mdnsListen(ifaceIPs []net.IP) ([]*net.UDPConn, error) {
	_ = ifaceIPs
	group := &net.UDPAddr{IP: net.ParseIP(mdnsGroupAddr), Port: mdnsGroupPort}
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var out []*net.UDPConn
	for i := range ifaces {
		ifc := ifaces[i]
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		c, err := net.ListenMulticastUDP("udp4", &ifc, group)
		if err != nil {
			continue
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil, errors.New("mDNS: 没有可用网卡")
	}
	return out, nil
}
