package main

import (
	"path/filepath"
	"testing"
)

// 同一台手机重新配对（ClientID 相同）应自动替换电脑端旧记录，不留下重复设备；其他手机记录保留。
func TestAppPairRepairReplacesSameClientID(t *testing.T) {
	ps := newAppPairStore("", nil)
	p1 := ps.beginPair("HUAWEI VOG-AL10", "VOG-AL10", "android", nil, "cid-phone-1")
	d1, tok1, err := ps.verifyPair(p1.RID, p1.Code)
	if err != nil {
		t.Fatalf("first pair: %v", err)
	}
	pOther := ps.beginPair("Other Phone", "OTHER", "android", nil, "cid-phone-2")
	dOther, tokOther, err := ps.verifyPair(pOther.RID, pOther.Code)
	if err != nil {
		t.Fatalf("other pair: %v", err)
	}
	// 模拟旧版本留下的、没有 clientId 的同名同型号同平台记录，也应被本次重新配对替换。
	ps.mu.Lock()
	ps.devices = append(ps.devices, appPairDevice{ID: "legacy0000000001", Name: "HUAWEI VOG-AL10", Model: "VOG-AL10", Platform: "android", TokenHash: appPairHashToken("legacy-token")})
	ps.mu.Unlock()

	p2 := ps.beginPair("HUAWEI VOG-AL10", "VOG-AL10", "android", nil, "cid-phone-1")
	d2, tok2, err := ps.verifyPair(p2.RID, p2.Code)
	if err != nil {
		t.Fatalf("re-pair: %v", err)
	}
	devs := ps.listDevices()
	if len(devs) != 2 {
		t.Fatalf("expected 2 devices after re-pair, got %d: %+v", len(devs), devs)
	}
	if _, ok := ps.getDevice(d1.ID); ok {
		t.Fatalf("old device %s should have been replaced", d1.ID)
	}
	if _, ok := ps.getDevice("legacy0000000001"); ok {
		t.Fatalf("legacy duplicate record should have been replaced")
	}
	if _, ok := ps.getDevice(dOther.ID); !ok {
		t.Fatalf("other phone device %s must be kept", dOther.ID)
	}
	if _, ok := ps.findByToken(tok1); ok {
		t.Fatalf("old token must be invalid after re-pair")
	}
	if got, ok := ps.findByToken(tok2); !ok || got.ID != d2.ID || got.ClientID != "cid-phone-1" {
		t.Fatalf("new token should map to new device with clientId, got %+v ok=%v", got, ok)
	}
	if _, ok := ps.findByToken(tokOther); !ok {
		t.Fatalf("other phone token must remain valid")
	}
}

// 已配对手机的最近来源 IP 要持久化并返回给页面，用于隐藏同一台手机的匿名「待配对 App」重复圆球。
func TestAppPairLastIPTracksAndPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app_pairs.json")
	ps := newAppPairStore(path, nil)
	p := ps.beginPair("HUAWEI VOG-AL10", "VOG-AL10", "android", nil, "cid-phone-lastip")
	d, _, err := ps.verifyPair(p.RID, p.Code)
	if err != nil {
		t.Fatalf("pair: %v", err)
	}
	if !ps.updateLastIP(d.ID, "192.168.3.12") {
		t.Fatalf("首次写入 lastIp 应返回 changed")
	}
	if ps.updateLastIP(d.ID, "192.168.3.12") {
		t.Fatalf("相同 lastIp 不应重复写盘")
	}
	list := ps.listDevices()
	if len(list) != 1 || list[0].LastIP != "192.168.3.12" {
		t.Fatalf("listDevices 应带 lastIp：%+v", list)
	}
	reloaded := newAppPairStore(path, nil)
	got, ok := reloaded.getDevice(d.ID)
	if !ok || got.LastIP != "192.168.3.12" {
		t.Fatalf("重启后 lastIp 应保持：%+v ok=%v", got, ok)
	}
}
