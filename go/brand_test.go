// SPDX-License-Identifier: GPL-3.0-only

package main

import "testing"

func TestDetectBrand(t *testing.T) {
	cases := []struct {
		name, hint string
		wantKey    string
		wantName   string
	}{
		{"HUAWEI Mate 60 Pro", "", "huawei", "华为"},
		{"HONOR Magic6 Pro", "Huawei", "honor", "荣耀"}, // 老荣耀走华为分享协议，但名字带 HONOR 时按荣耀显示
		{"荣耀 MagicBook 14", "", "honor", "荣耀"},
		{"Xiaomi 14 Ultra", "", "xiaomi", "小米"},
		{"Redmi K70", "", "xiaomi", "小米"},
		{"POCO F6", "", "xiaomi", "小米"},
		{"Matthew的Redmi K50", "", "xiaomi", "小米"},
		{"OPPO Find X7", "", "oppo", "OPPO"},
		{"OnePlus 12", "", "oneplus", "一加"},
		{"realme GT5", "", "realme", "realme"},
		{"vivo X100 Pro", "", "vivo", "vivo"},
		{"iQOO 12", "", "vivo", "vivo"},
		{"Samsung Galaxy S24", "", "samsung", "三星"},
		{"iPhone 15 Pro", "", "apple", "苹果"},
		{"My Laptop", "Apple", "apple", "苹果"},
		{"HarmonyOS Pad", "", "huawei", "华为"},
		{"Pixel 8", "", "google", "谷歌"},
		{"MatePad Pro", "", "huawei", "华为"},
		{"DESKTOP-ABC123", "", "", ""},
		{"", "LocalSend", "", ""},
		{"", "Huawei", "huawei", "华为"},
		{"", "", "", ""},
	}
	for _, c := range cases {
		k, n := detectBrand(c.name, c.hint)
		if k != c.wantKey || n != c.wantName {
			t.Errorf("detectBrand(%q, %q) = (%q, %q), want (%q, %q)", c.name, c.hint, k, n, c.wantKey, c.wantName)
		}
	}
}

func TestBrandByKeyGroups(t *testing.T) {
	// 互传联盟（MTA）成员：小米 / OPPO / vivo / 荣耀（含一加、realme）
	for _, key := range []string{"xiaomi", "oppo", "vivo", "honor", "oneplus", "realme", "samsung"} {
		b, ok := brandByKey(key)
		if !ok {
			t.Fatalf("brandByKey(%q) 未找到", key)
		}
		if b.Group != "mta" {
			t.Errorf("%s group = %q, want mta", key, b.Group)
		}
	}
	if b, _ := brandByKey("huawei"); b.Group != "huawei" {
		t.Errorf("huawei group = %q, want huawei", b.Group)
	}
}
