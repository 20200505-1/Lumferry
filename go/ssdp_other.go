// SPDX-License-Identifier: GPL-3.0-only

//go:build !windows

package main

import (
	"net"
)

func ssdpListen(ifaceIPs []net.IP) ([]*net.UDPConn, error) {
	group := &net.UDPAddr{IP: net.IPv4(239, 255, 255, 250), Port: dlnaSSDPPort}
	c, err := net.ListenMulticastUDP("udp4", nil, group)
	if err != nil {
		return nil, err
	}
	return []*net.UDPConn{c}, nil
}

func ssdpSendMulticast(lanIP net.IP, data []byte) error {
	group := &net.UDPAddr{IP: net.IPv4(239, 255, 255, 250), Port: dlnaSSDPPort}
	conn, err := net.DialUDP("udp4", &net.UDPAddr{IP: lanIP}, group)
	if err != nil {
		return err
	}
	defer conn.Close()
	_, err = conn.Write(data)
	return err
}
