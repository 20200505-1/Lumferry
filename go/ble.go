// SPDX-License-Identifier: GPL-3.0-only
//
// ble.go: 低功耗蓝牙（BLE）广播扫描的数据类型、输出解析与品牌识别（纯逻辑，可单测）。
// Windows 侧的监听在 ble_windows.go 里完成：拉起内嵌的 blewatch.exe（WinRT
// BluetoothLEAdvertisementWatcher），读它逐行输出的 JSON。
//
// BLE 广播只用来“发现/识别”——手机打开互传时会在广播里带上厂商服务 UUID 或
// 设备名；真正的文件传输仍走华为分享（UDP/TCP）、LocalSend 或网页互传。
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// bleDevice 是 blewatch.exe 输出的单条广播记录。
type bleDevice struct {
	Addr        string `json:"addr"` // 12 位大写十六进制，无冒号
	Name        string `json:"name"`
	RSSI        int    `json:"rssi"`
	Connectable bool   `json:"connectable"`
	Count       int    `json:"count"`
	UUIDs       string `json:"uuids"`  // 逗号分隔的 128 位 UUID
	Mfg         string `json:"mfg"`    // 逗号分隔的厂商 Company ID
	MfgHex      string `json:"mfgHex"` // 厂商数据摘要，仅调试/展示用
}

// parseBLEOutput 解析 blewatch.exe 的标准输出：每行一个 JSON 对象。
// 遇到 {"error":"..."}（蓝牙被关闭 / 监听被系统中止）时把它转成 error；
// 空输出（一个广播都没收到）返回 nil, nil。
func parseBLEOutput(out []byte) ([]bleDevice, error) {
	var list []bleDevice
	for _, line := range bytes.Split(out, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var e struct {
			Error string `json:"error"`
		}
		if err := json.Unmarshal(line, &e); err == nil && e.Error != "" {
			return nil, errors.New(e.Error)
		}
		var d bleDevice
		if err := json.Unmarshal(line, &d); err != nil {
			continue // 忽略坏行，不让一行脏数据毁掉整次扫描
		}
		if d.Addr == "" {
			continue
		}
		list = append(list, d)
	}
	return list, nil
}

// bleIdentify 通过 BLE 广播特征推断品牌：
//   - 服务 UUID 0xFCC0：小米互传（旧 ShareMe / 妙享）在 BLE 广播里用的服务；
//   - 服务 UUID 0xFE95：小米 MiBeacon（米家蓝牙设备，如体重秤、温湿度计）；
//   - 否则退回按设备名识别（brand.go）。
//
// 返回品牌 key、中文名以及一句识别说明（没有说明时为空串）。
func bleIdentify(d bleDevice) (key, name, note string) {
	for _, part := range strings.Split(strings.ToLower(d.UUIDs), ",") {
		part = strings.TrimSpace(part)
		switch {
		case strings.HasPrefix(part, "0000fcc0-"):
			return "xiaomi", "小米", "小米互传 · BLE 广播"
		case strings.HasPrefix(part, "0000fe95-"):
			return "xiaomi", "小米", "米家蓝牙设备 · MiBeacon"
		}
	}
	if k, n := detectBrand(d.Name, ""); k != "" {
		return k, n, ""
	}
	return "", "", ""
}

// bleAppleRandomName 判断是不是苹果设备（厂商 ID 0x004C）发出来的随机广播名，
// 形如 "NGMq+03huHqTD5ptEvPdQ9cqE"：没有空格、大小写字母和数字混排、长度 ≥ 12。
// 这类名字用户认不出来，和匿名信标一样只计数不展示；"iPhone"/"AirPods" 这类
// 可读名字要么已被 detectBrand 识别，要么带空格，不受影响。
func bleAppleRandomName(d bleDevice) bool {
	if !strings.Contains(","+d.Mfg+",", ",76,") {
		return false
	}
	n := strings.TrimSpace(d.Name)
	if n == "" || strings.Contains(n, " ") || len(n) < 12 {
		return false
	}
	up, lo, dg := 0, 0, 0
	for _, r := range n {
		switch {
		case r >= 'A' && r <= 'Z':
			up++
		case r >= 'a' && r <= 'z':
			lo++
		case r >= '0' && r <= '9':
			dg++
		}
	}
	return up > 0 && lo > 0 && dg > 0
}

// bleKeepDevice 决定一个 BLE 广播要不要放进蓝牙列表：有品牌/协议识别结果，或有
// 可读名字才保留。纯匿名信标（AirPods 定位广播、手环心律广播等）一次能收到几十个，
// 只计数不展示。
func bleKeepDevice(d bleDevice) bool {
	if k, _, _ := bleIdentify(d); k != "" {
		return true
	}
	if strings.TrimSpace(d.Name) == "" {
		return false
	}
	return !bleAppleRandomName(d)
}

// normalizeBTAddr 把 BLE 的 12 位地址或经典蓝牙的 "AA:BB:CC:DD:EE:FF" 统一成
// 带冒号大写形式，便于两张表按地址去重。
func normalizeBTAddr(a string) string {
	h := strings.ToUpper(strings.NewReplacer(":", "", "-", "", " ", "").Replace(strings.TrimSpace(a)))
	if len(h) != 12 {
		return strings.ToUpper(strings.TrimSpace(a))
	}
	return h[0:2] + ":" + h[2:4] + ":" + h[4:6] + ":" + h[6:8] + ":" + h[8:10] + ":" + h[10:12]
}

// mergeBLEDevices 把一次 BLE 广播扫描的结果合并进经典蓝牙的扫描结果：
//   - 与经典蓝牙同地址的设备跳过（经典结果的名字/连接状态更全）；
//   - 匿名且无品牌的广播只累加到 BLEAnonymous；
//   - 其余设备带 Transport="ble"、RSSI 与识别说明 Note 加入列表；
//   - bleErr 非空时写到 BLEError，不影响经典蓝牙的结果。
func mergeBLEDevices(st *btStatus, ble []bleDevice, bleErr error) {
	if st == nil {
		return
	}
	if bleErr != nil {
		st.BLEError = bleErr.Error()
		return
	}
	seen := make(map[string]bool, len(st.Devices))
	for _, d := range st.Devices {
		seen[normalizeBTAddr(d.Address)] = true
	}
	for _, d := range ble {
		if !bleKeepDevice(d) {
			st.BLEAnonymous++
			continue
		}
		addr := normalizeBTAddr(d.Addr)
		if seen[addr] {
			continue
		}
		seen[addr] = true
		key, name, note := bleIdentify(d)
		if key == "" && d.Name != "" {
			key, name = detectBrand(d.Name, "")
		}
		nm := strings.TrimSpace(d.Name)
		if nm == "" {
			nm = name + "设备"
		}
		st.Devices = append(st.Devices, btDevice{
			Name:      nm,
			Address:   addr,
			Transport: "ble",
			RSSI:      d.RSSI,
			BrandKey:  key,
			BrandName: name,
			Note:      note,
		})
	}
}

// bleSummary 返回给日志/诊断用的一句话摘要。
func bleSummary(list []bleDevice) string {
	kept := 0
	for _, d := range list {
		if bleKeepDevice(d) {
			kept++
		}
	}
	return fmt.Sprintf("ble raw=%d kept=%d", len(list), kept)
}
