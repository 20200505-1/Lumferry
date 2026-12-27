// SPDX-License-Identifier: GPL-3.0-only

//go:build windows

package main

import (
	"errors"
	"net"
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

var ssdpGroupV4 = [4]byte{239, 255, 255, 250}

// ssdpListen 创建一个监听 239.255.255.250:1900 的 UDP 套接字，并对每张网卡加入组播组。
// 做法与 mdns_windows.go 一致：Windows 上手工 SO_REUSEADDR + 绑定 0.0.0.0 + 每张网卡
// IP_ADD_MEMBERSHIP，可以和系统 SSDP Discovery 服务（同样占用 1900）共存并都收到组播。
func ssdpListen(ifaceIPs []net.IP) ([]*net.UDPConn, error) {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM, syscall.IPPROTO_UDP)
	if err != nil {
		return nil, err
	}
	h := syscall.Handle(fd)
	if err := syscall.SetsockoptInt(h, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1); err != nil {
		syscall.CloseHandle(h)
		return nil, err
	}
	// 关闭 Windows 的“独占使用地址”行为（若默认开启会阻止共存）。
	_ = syscall.SetsockoptInt(h, syscall.SOL_SOCKET, syscall.SO_BROADCAST, 1)
	sa := &syscall.SockaddrInet4{Port: dlnaSSDPPort}
	if err := syscall.Bind(h, sa); err != nil {
		syscall.CloseHandle(h)
		return nil, err
	}
	joined := 0
	for _, ip := range ifaceIPs {
		v4 := ip.To4()
		if v4 == nil || v4.IsLoopback() {
			continue
		}
		mreq := syscall.IPMreq{Multiaddr: ssdpGroupV4}
		copy(mreq.Interface[:], v4)
		if err := syscall.SetsockoptIPMreq(h, syscall.IPPROTO_IP, syscall.IP_ADD_MEMBERSHIP, &mreq); err == nil {
			joined++
		}
	}
	if joined == 0 {
		mreq := syscall.IPMreq{Multiaddr: ssdpGroupV4}
		if err := syscall.SetsockoptIPMreq(h, syscall.IPPROTO_IP, syscall.IP_ADD_MEMBERSHIP, &mreq); err != nil {
			syscall.CloseHandle(h)
			return nil, err
		}
	}
	f := os.NewFile(uintptr(fd), "ssdp-1900")
	pc, err := net.FilePacketConn(f)
	f.Close() // FilePacketConn 已 dup 出新句柄，关闭原来的
	if err != nil {
		return nil, err
	}
	c, ok := pc.(*net.UDPConn)
	if !ok {
		_ = pc.Close()
		return nil, errors.New("SSDP: 不是 UDP 连接")
	}
	return []*net.UDPConn{c}, nil
}

// ssdpSendMulticast 从指定网卡地址向 239.255.255.250:1900 发送一份 SSDP 公告
// （NOTIFY），用 IP_MULTICAST_IF 指定出口网卡，避免多网卡时只走默认路由。
func ssdpSendMulticast(lanIP net.IP, data []byte) error {
	v4 := lanIP.To4()
	if v4 == nil {
		return errors.New("SSDP: 需要 IPv4 网卡地址")
	}
	var src [4]byte
	copy(src[:], v4)
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM, syscall.IPPROTO_UDP)
	if err != nil {
		return err
	}
	h := syscall.Handle(fd)
	defer syscall.CloseHandle(h)
	// 注意：标准库 syscall 的 Sendto / SetsockoptInet4Addr 在 Windows 上是未实现的
	// 桩函数（返回 EWINDOWS "not supported by windows"），必须用 x/sys/windows 的版本。
	if err := windows.Bind(windows.Handle(h), &windows.SockaddrInet4{Port: 0, Addr: src}); err != nil {
		return err
	}
	// IP_MULTICAST_IF = 9；指定从该网卡发出组播。
	if err := windows.SetsockoptInet4Addr(windows.Handle(h), windows.IPPROTO_IP, windows.IP_MULTICAST_IF, src); err != nil {
		return err
	}
	return windows.Sendto(windows.Handle(h), data, 0, &windows.SockaddrInet4{Port: dlnaSSDPPort, Addr: ssdpGroupV4})
}
