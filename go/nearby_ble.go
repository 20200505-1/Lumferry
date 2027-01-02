// SPDX-License-Identifier: GPL-3.0-only
//
// nearby_ble.go: 光埠快传匿名 BLE 信标的厂商数据解析（纯逻辑，可单测）。
//
// 广播格式（传统 BLE 广播 31 字节内的厂商数据段）：
//   Company ID 0xFFFF（测试用途） + 4C 46（"LF" 魔数） + 01（协议版本） + 8 字节匿名标签
//   + 可选 1 字节设备形态（01 手机 / 02 平板 / 03 电脑）；旧版没有这一字节。
// 在 blewatch.exe 的输出里表现为：mfgHex = "ffff:4c4601<16位十六进制标签>[形态]"。 
package main

import (
	"fmt"
	"strings"
)

// nearbyBeaconKindLabel 解析 BLE 厂商数据末尾的可选设备形态字节。
func nearbyBeaconKindLabel(b byte) string {
	switch b {
	case 0x01:
		return "phone"
	case 0x02:
		return "tablet"
	case 0x03:
		return "computer"
	default:
		return ""
	}
}

// parseLumferryBeaconMfgInfo 从 blewatch 的 mfgHex 字段里提取光埠快传匿名标签与设备形态。
// 该字段可能包含多条以逗号分隔的 "companyId:data" 摘要，只认 0xFFFF + 4c4601 前缀。
func parseLumferryBeaconMfgInfo(mfgHex string) (tag, kind string, ok bool) {
	for _, part := range strings.Split(strings.ToLower(strings.TrimSpace(mfgHex)), ",") {
		part = strings.TrimSpace(part)
		idx := strings.IndexByte(part, ':')
		if idx <= 0 {
			continue
		}
		company := strings.TrimSpace(part[:idx])
		data := strings.TrimSpace(part[idx+1:])
		// blewatch 输出的 Company ID 是 4 位十六进制，0xFFFF 即 "ffff"。
		if company != "ffff" {
			continue
		}
		if !strings.HasPrefix(data, nearbyBLEMagic) || len(data) < len(nearbyBLEMagic)+nearbyTagBytes*2 {
			continue
		}
		tag = data[len(nearbyBLEMagic) : len(nearbyBLEMagic)+nearbyTagBytes*2]
		if !nearbyValidHex(tag, nearbyTagBytes) {
			continue
		}
		kind = ""
		rest := data[len(nearbyBLEMagic)+nearbyTagBytes*2:]
		if len(rest) >= 2 && nearbyValidHex(rest[:2], 1) {
			var b byte
			if _, err := fmt.Sscanf(rest[:2], "%02x", &b); err == nil {
				kind = nearbyBeaconKindLabel(b)
			}
		}
		return tag, kind, true
	}
	return "", "", false
}

// parseLumferryBeaconMfg 从 blewatch 的 mfgHex 字段里提取光埠快传匿名标签。
func parseLumferryBeaconMfg(mfgHex string) (tag string, ok bool) {
	tag, _, ok = parseLumferryBeaconMfgInfo(mfgHex)
	return tag, ok
}

// bleLumferryKinds 提取一次扫描结果里每个匿名标签对应的设备形态。
// 同一标签出现多条广播时，优先保留带形态字段的较新格式。
func bleLumferryKinds(list []bleDevice) map[string]string {
	out := map[string]string{}
	for _, d := range list {
		tag, kind, ok := parseLumferryBeaconMfgInfo(d.MfgHex)
		if !ok || tag == "" {
			continue
		}
		if kind != "" || out[tag] == "" {
			out[tag] = kind
		}
	}
	return out
}

// bleLumferryTags 从一次 BLE 扫描结果中提取所有光埠匿名信标（同一标签保留最强 RSSI）。
func bleLumferryTags(list []bleDevice) map[string]int {
	out := map[string]int{}
	for _, d := range list {
		tag, ok := parseLumferryBeaconMfg(d.MfgHex)
		if !ok {
			continue
		}
		if old, exists := out[tag]; !exists || d.RSSI > old {
			out[tag] = d.RSSI
		}
	}
	return out
}
