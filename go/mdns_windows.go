// SPDX-License-Identifier: GPL-3.0-only

//go:build windows

package main

import (
	"errors"
	"net"
	"os"
	"syscall"
)

// mdnsListen 创建一个监听 224.0.0.251:5353 的 UDP 套接字，并对每张网卡加入组播组。
//
// Windows 上不用 Go 标准库的 net.ListenMulticastUDP：本机实测它绑定的套接字收不到
// 组播（其他进程发到 224.0.0.251:5353 的包不会投递给它），而手工按 Python 的做法
// —— SO_REUSEADDR + 绑定 0.0.0.0:5353 + 每张网卡 IP_ADD_MEMBERSHIP —— 三张网卡都能收到，
// 还能和系统 mDNS（svchost）、adb.exe、豆包等同样占用 5353 的进程共存。
func mdnsListen(ifaceIPs []net.IP) ([]*net.UDPConn, error) {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM, syscall.IPPROTO_UDP)
	if err != nil {
		return nil, err
	}
	h := syscall.Handle(fd)
	if err := syscall.SetsockoptInt(h, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1); err != nil {
		syscall.CloseHandle(h)
		return nil, err
	}
	sa := &syscall.SockaddrInet4{Port: mdnsGroupPort}
	if err := syscall.Bind(h, sa); err != nil {
		syscall.CloseHandle(h)
		return nil, err
	}
	group := [4]byte{224, 0, 0, 251}
	joined := 0
	for _, ip := range ifaceIPs {
		v4 := ip.To4()
		if v4 == nil {
			continue
		}
		mreq := syscall.IPMreq{Multiaddr: group}
		copy(mreq.Interface[:], v4)
		if err := syscall.SetsockoptIPMreq(h, syscall.IPPROTO_IP, syscall.IP_ADD_MEMBERSHIP, &mreq); err == nil {
			joined++
		}
	}
	if joined == 0 {
		// 没有给出网卡地址时交给系统选默认网卡（Interface 全 0）
		mreq := syscall.IPMreq{Multiaddr: group}
		if err := syscall.SetsockoptIPMreq(h, syscall.IPPROTO_IP, syscall.IP_ADD_MEMBERSHIP, &mreq); err != nil {
			syscall.CloseHandle(h)
			return nil, err
		}
	}
	f := os.NewFile(uintptr(fd), "mdns-5353")
	pc, err := net.FilePacketConn(f)
	f.Close() // FilePacketConn 已 dup 出新的句柄，关闭原来的
	if err != nil {
		return nil, err
	}
	c, ok := pc.(*net.UDPConn)
	if !ok {
		_ = pc.Close()
		return nil, errors.New("mDNS: 不是 UDP 连接")
	}
	return []*net.UDPConn{c}, nil
}
