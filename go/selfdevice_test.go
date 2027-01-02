package main

import (
	"net"
	"testing"
)

// TestLocalHostIPFilter 验证本机多网卡地址识别与设备地址提取：本机任意网卡
// （含热点/虚拟网卡）上的设备都不应作为附近设备展示，公网/对端地址不受影响。
func TestLocalHostIPFilter(t *testing.T) {
	if isLocalHostIP(net.ParseIP("203.0.113.55")) {
		t.Fatal("公网测试地址不应被误判为本机地址")
	}
	if isLocalHostIP(net.ParseIP("127.0.0.1")) {
		t.Fatal("回环地址保留给单元测试模拟远端，不应判为本机")
	}
	for s := range localHostIPSet() {
		ip := net.ParseIP(s)
		if !isLocalHostIP(ip) {
			t.Fatalf("本机网卡地址 %s 未被识别为本机", s)
		}
		for _, host := range []string{s, s + ":445", "ls:" + s + ":53317"} {
			d := uiDevice{Host: host}
			if got := uiDeviceIP(d); got == nil || got.String() != s {
				t.Fatalf("Host=%q 提取地址失败，得到 %v，期望 %s", host, got, s)
			}
		}
	}
	cases := []struct {
		d    uiDevice
		want string
	}{
		{uiDevice{IP: "192.168.3.4", Host: "whatever"}, "192.168.3.4"},
		{uiDevice{Host: "ls:192.168.3.5:53317"}, "192.168.3.5"},
		{uiDevice{Host: "192.168.3.109:445"}, "192.168.3.109"},
		{uiDevice{Host: "192.168.3.7"}, "192.168.3.7"},
	}
	for _, c := range cases {
		if got := uiDeviceIP(c.d); got == nil || got.String() != c.want {
			t.Fatalf("uiDeviceIP(%+v)=%v, want %s", c.d, got, c.want)
		}
	}
}
