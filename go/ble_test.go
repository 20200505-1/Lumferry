// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"errors"
	"reflect"
	"testing"
)

func TestParseBLEOutput(t *testing.T) {
	out := []byte("{\"addr\":\"A1B2C3D4E5F6\",\"name\":\"SampleBLE01\",\"rssi\":-82,\"connectable\":true,\"count\":10,\"uuids\":\"0000ffe0-0000-1000-8000-00805f9b34fb\",\"mfg\":\"34631\",\"mfgHex\":\"a1b2:c3d4e5f6\"}\n" +
		"\n" +
		"{\"addr\":\"B2C3D4E5F6A7\",\"name\":\"Mijia Scale S400 0001\",\"rssi\":-72,\"connectable\":true,\"count\":7,\"uuids\":\"\",\"mfg\":\"\",\"mfgHex\":\"\"}\n")
	list, err := parseBLEOutput(out)
	if err != nil {
		t.Fatalf("parseBLEOutput err = %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("len = %d, want 2", len(list))
	}
	if list[0].Addr != "A1B2C3D4E5F6" || list[0].Name != "SampleBLE01" || list[0].RSSI != -82 || list[0].Count != 10 {
		t.Errorf("list[0] = %+v", list[0])
	}
	if list[1].Addr != "B2C3D4E5F6A7" || list[1].Name != "Mijia Scale S400 0001" {
		t.Errorf("list[1] = %+v", list[1])
	}

	// 空输出（一个广播都没收到）不是错误
	if l, err := parseBLEOutput(nil); err != nil || len(l) != 0 {
		t.Errorf("empty output = (%v, %v), want (nil, nil)", l, err)
	}

	// helper 的 {"error":...} 行要变成 error
	if _, err := parseBLEOutput([]byte("{\"error\":\"蓝牙已关闭\"}\n")); err == nil || err.Error() != "蓝牙已关闭" {
		t.Errorf("error line = %v, want 蓝牙已关闭", err)
	}

	// 坏行忽略，不影响其它行
	list, err = parseBLEOutput([]byte("not json\n{\"addr\":\"AABBCCDDEEFF\",\"name\":\"X\"}\n"))
	if err != nil || len(list) != 1 || list[0].Name != "X" {
		t.Errorf("dirty line handling = (%+v, %v)", list, err)
	}
}

func TestBLEIdentify(t *testing.T) {
	cases := []struct {
		name     string
		d        bleDevice
		wantKey  string
		wantName string
		wantNote string
		wantKeep bool
	}{
		{"小米互传广播", bleDevice{UUIDs: "0000fcc0-0000-1000-8000-00805f9b34fb"}, "xiaomi", "小米", "小米互传 · BLE 广播", true},
		{"米家体重秤", bleDevice{Name: "Mijia Scale S400 0001", UUIDs: "0000fe95-0000-1000-8000-00805f9b34fb"}, "xiaomi", "小米", "米家蓝牙设备 · MiBeacon", true},
		{"米家设备名识别", bleDevice{Name: "Mijia Scale S400 0001"}, "xiaomi", "小米", "", true},
		{"vivo 手机名", bleDevice{Name: "vivo X100 Pro"}, "vivo", "vivo", "", true},
		{"荣耀手机名", bleDevice{Name: "HONOR Magic6"}, "honor", "荣耀", "", true},
		{"OPPO 手机名", bleDevice{Name: "OPPO Reno 12"}, "oppo", "OPPO", "", true},
		{"有名无品牌", bleDevice{Name: "SampleBLE01"}, "", "", "", true},
		{"苹果可读名字", bleDevice{Name: "AirPods Pro", Mfg: "76"}, "", "", "", true},
		{"苹果随机广播名", bleDevice{Name: "RandomBLE0001", Mfg: "76"}, "", "", "", false},
		{"匿名信标", bleDevice{Addr: "5A5A5A5A5A97"}, "", "", "", false},
		{"匿名但带厂商数据", bleDevice{Mfg: "76", MfgHex: "004c:10060a1d05c0b048"}, "", "", "", false},
	}
	for _, c := range cases {
		k, n, note := bleIdentify(c.d)
		if k != c.wantKey || n != c.wantName || note != c.wantNote {
			t.Errorf("%s: bleIdentify = (%q, %q, %q), want (%q, %q, %q)", c.name, k, n, note, c.wantKey, c.wantName, c.wantNote)
		}
		if got := bleKeepDevice(c.d); got != c.wantKeep {
			t.Errorf("%s: bleKeepDevice = %v, want %v", c.name, got, c.wantKeep)
		}
	}
}

func TestNormalizeBTAddr(t *testing.T) {
	for _, a := range []string{"A1B2C3D4E5F6", "A1:B2:C3:D4:E5:F6", "A1-B2-C3-D4-E5-F6"} {
		if got := normalizeBTAddr(a); got != "A1:B2:C3:D4:E5:F6" {
			t.Errorf("normalizeBTAddr(%q) = %q", a, got)
		}
	}
	if got := normalizeBTAddr("weird"); got != "WEIRD" {
		t.Errorf("normalizeBTAddr(weird) = %q", got)
	}
}

func TestMergeBLEDevices(t *testing.T) {
	st := &btStatus{
		Supported: true,
		Available: true,
		Devices: []btDevice{
			{Name: "HUAWEI FreeBuds 5", Address: "AA:AA:AA:AA:AA:01", Connected: true, BrandKey: "huawei", BrandName: "华为"},
		},
	}
	ble := []bleDevice{
		// 与经典蓝牙同地址：跳过
		{Addr: "AAAAAAAAAA01", Name: "HUAWEI FreeBuds 5"},
		// 匿名信标：只计数
		{Addr: "5A5A5A5A5A97"},
		{Addr: "5A5A5A5A5A98", Mfg: "76"},
		// 小米互传广播（无名字，靠 UUID 识别）
		{Addr: "112233445566", UUIDs: "0000fcc0-0000-1000-8000-00805f9b34fb", RSSI: -55},
		// 带名字的小米设备
		{Addr: "778899AABBCC", Name: "Mijia Scale S400 0001", UUIDs: "0000fe95-0000-1000-8000-00805f9b34fb", RSSI: -72},
		// 带名字的 vivo 设备
		{Addr: "DDEEDDEE0001", Name: "vivo X100 Pro", RSSI: -61},
	}
	mergeBLEDevices(st, ble, nil)

	if st.BLEError != "" {
		t.Errorf("BLEError = %q, want empty", st.BLEError)
	}
	if st.BLEAnonymous != 2 {
		t.Errorf("BLEAnonymous = %d, want 2", st.BLEAnonymous)
	}
	if len(st.Devices) != 4 {
		t.Fatalf("devices = %d, want 4: %+v", len(st.Devices), st.Devices)
	}
	byAddr := map[string]btDevice{}
	for _, d := range st.Devices {
		byAddr[d.Address] = d
	}
	if _, ok := byAddr["11:22:33:44:55:66"]; !ok {
		t.Errorf("missing xiaomi fcc0 device")
	} else {
		d := byAddr["11:22:33:44:55:66"]
		if d.Transport != "ble" || d.BrandKey != "xiaomi" || d.BrandName != "小米" || d.Name != "小米设备" || d.Note != "小米互传 · BLE 广播" || d.RSSI != -55 {
			t.Errorf("xiaomi fcc0 device = %+v", d)
		}
	}
	if d := byAddr["77:88:99:AA:BB:CC"]; d.BrandKey != "xiaomi" || d.Note != "米家蓝牙设备 · MiBeacon" || d.Name != "Mijia Scale S400 0001" {
		t.Errorf("mijia device = %+v", d)
	}
	if d := byAddr["DD:EE:DD:EE:00:01"]; d.BrandKey != "vivo" || d.BrandName != "vivo" || d.Transport != "ble" {
		t.Errorf("vivo device = %+v", d)
	}
	if d := byAddr["AA:AA:AA:AA:AA:01"]; d.Transport != "" || d.Connected != true {
		t.Errorf("classic device should be untouched: %+v", d)
	}

	// 同名再扫一次不应重复追加（同一 st 上重复 merge 会按地址去重）
	mergeBLEDevices(st, ble, nil)
	if len(st.Devices) != 4 {
		t.Errorf("second merge duplicated devices: %d", len(st.Devices))
	}
	if st.BLEAnonymous != 4 {
		t.Errorf("BLEAnonymous after second merge = %d, want 4", st.BLEAnonymous)
	}
}

func TestMergeBLEDevicesError(t *testing.T) {
	st := &btStatus{Supported: true, Devices: []btDevice{{Name: "JBL Charge 5", Address: "AA:BB:CC:DD:EE:01"}}}
	mergeBLEDevices(st, nil, errors.New("未找到蓝牙适配器"))
	if st.BLEError != "未找到蓝牙适配器" {
		t.Errorf("BLEError = %q", st.BLEError)
	}
	if len(st.Devices) != 1 || st.Devices[0].Name != "JBL Charge 5" {
		t.Errorf("classic devices must stay intact: %+v", st.Devices)
	}
}

func TestSortBTDevices(t *testing.T) {
	list := []btDevice{
		{Name: "SampleBLE01", Transport: "ble"},
		{Name: "vivo X100 Pro", BrandKey: "vivo", Transport: "ble"},
		{Name: "JBL Charge 5", Connected: true},
		{Name: "Mijia Scale", BrandKey: "xiaomi", Transport: "ble"},
	}
	sortBTDevices(list)
	got := []string{list[0].Name, list[1].Name, list[2].Name, list[3].Name}
	want := []string{"JBL Charge 5", "Mijia Scale", "vivo X100 Pro", "SampleBLE01"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("sorted = %v, want %v", got, want)
	}
}
