// SPDX-License-Identifier: GPL-3.0-only
//
// brand.go: 按设备名 / 型号关键字推断手机品牌（华为、荣耀、小米、OPPO、vivo、
// 三星、苹果等）。纯字符串推断，不发任何网络请求；用于：
//   - 雷达 orb 上的品牌徽标；
//   - 蓝牙列表里的品牌标签；
//   - 判断设备属于哪家“互传”体系（华为分享 / 互传联盟 MTA / 其他）。
package main

import "strings"

// brandInfo 是一个可识别的厂商品牌。
type brandInfo struct {
	Key   string // 稳定英文 key，前端按它取配色：huawei / honor / xiaomi / oppo / vivo ...
	Name  string // 中文品牌名
	Group string // 互传体系：huawei（华为分享）/ mta（互传联盟）/ apple / other
}

// brandTable 的顺序就是匹配优先级：荣耀要排在华为前面（老荣耀设备走华为分享，
// 但名字里带 HONOR 时应显示为荣耀），一加 / realme 排在 OPPO 前面（都归 OPPO 体系
// 但保留各自品牌名）。
var brandTable = []struct {
	info  brandInfo
	words []string
}{
	{brandInfo{"honor", "荣耀", "mta"}, []string{"honor", "荣耀", "magicring"}},
	{brandInfo{"huawei", "华为", "huawei"}, []string{
		"huawei", "华为", "harmonyos", "鸿蒙", "hisilicon", "海思",
		"mate ", "matepad", "matebook", "pura", "nova", "畅享", "麦芒", "enjoy ",
	}},
	{brandInfo{"oneplus", "一加", "mta"}, []string{"oneplus", "一加", "oplus"}},
	{brandInfo{"realme", "realme", "mta"}, []string{"realme", "真我"}},
	{brandInfo{"oppo", "OPPO", "mta"}, []string{"oppo", "欧珀", "reno", "find x", "find n", "coloros"}},
	{brandInfo{"xiaomi", "小米", "mta"}, []string{"xiaomi", "小米", "redmi", "红米", "poco", "hyperos", "澎湃", "mijia", "米家"}},
	{brandInfo{"vivo", "vivo", "mta"}, []string{"vivo", "iqoo", "originos"}},
	{brandInfo{"samsung", "三星", "mta"}, []string{"samsung", "galaxy", "三星"}},
	{brandInfo{"apple", "苹果", ""}, []string{"iphone", "ipad", "ipod", "macbook", "imac", "apple", "苹果", "mac "}},
	{brandInfo{"meizu", "魅族", "mta"}, []string{"meizu", "魅族", "flyme"}},
	{brandInfo{"zte", "中兴", "mta"}, []string{"zte", "中兴", "nubia", "努比亚", "redmagic", "红魔"}},
	{brandInfo{"lenovo", "联想", "mta"}, []string{"lenovo", "联想", "motorola", "moto "}},
	{brandInfo{"google", "谷歌", ""}, []string{"pixel", "google"}},
	{brandInfo{"nothing", "Nothing", ""}, []string{"nothing phone", "nothing("}},
}

// matchBrandName 只看设备名/型号，返回命中的品牌。
func matchBrandName(name string) (brandInfo, bool) {
	s := strings.ToLower(strings.TrimSpace(name))
	if s == "" {
		return brandInfo{}, false
	}
	for _, row := range brandTable {
		for _, w := range row.words {
			if strings.Contains(s, w) {
				return row.info, true
			}
		}
	}
	return brandInfo{}, false
}

// detectBrand 返回品牌 key 与中文名；识别不出来时返回空串。
// hint 是发现通道给的品牌线索（华为分享里 "Huawei"/"Apple"、LocalSend 里
// "LocalSend"），仅当设备名没有命中任何关键字时作为兜底。
func detectBrand(name, hint string) (key, label string) {
	if b, ok := matchBrandName(name); ok {
		return b.Key, b.Name
	}
	switch strings.ToLower(strings.TrimSpace(hint)) {
	case "huawei":
		return "huawei", "华为"
	case "apple":
		return "apple", "苹果"
	}
	return "", ""
}

// brandByKey 按 key 取品牌信息（测试与文案用）。
func brandByKey(key string) (brandInfo, bool) {
	for _, row := range brandTable {
		if row.info.Key == key {
			return row.info, true
		}
	}
	return brandInfo{}, false
}
