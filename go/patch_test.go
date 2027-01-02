// SPDX-License-Identifier: GPL-3.0-only
//
// patch_test.go: LBPATCH1 增量补丁的生成/应用/校验单测。
package main

import (
	"bytes"
	"math/rand"
	"testing"
)

func TestPatchRoundTripAndSize(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	oldData := make([]byte, 220*1024)
	rng.Read(oldData)
	// 在中间插入一段、删除一段、翻转几个字节，模拟二进制小版本变化。
	newData := append([]byte{}, oldData[:60*1024]...)
	newData = append(newData, []byte("INSERTED-NEW-BLOCK-")...)
	newData = append(newData, oldData[60*1024:150*1024]...)
	newData = append(newData, oldData[150*1024+300:200*1024]...)
	mod := append([]byte{}, newData[len(newData)-500:]...)
	for i := 0; i < 16; i++ {
		mod[i*7] ^= 0x5a
	}
	newData = append(newData, mod...)

	patch, err := MakePatch(oldData, newData)
	if err != nil {
		t.Fatalf("MakePatch: %v", err)
	}
	if len(patch) >= len(newData)/2 {
		t.Fatalf("增量补丁过大：%d / %d", len(patch), len(newData))
	}
	got, err := ApplyPatch(oldData, patch)
	if err != nil {
		t.Fatalf("ApplyPatch: %v", err)
	}
	if !bytes.Equal(got, newData) {
		t.Fatalf("补丁重建结果与原文件不一致")
	}
}

func TestPatchRejectsMismatch(t *testing.T) {
	oldA := bytes.Repeat([]byte("A-linkbeam-block-"), 4096)
	oldB := bytes.Repeat([]byte("B-linkbeam-block-"), 4096)
	newData := append(append([]byte{}, oldA...), []byte("tail")...)
	patch, err := MakePatch(oldA, newData)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyPatch(oldB, patch); err == nil {
		t.Fatalf("旧文件不匹配时应拒绝应用补丁")
	}
	corrupt := append([]byte{}, patch...)
	corrupt[len(corrupt)-3] ^= 0xff
	if _, err := ApplyPatch(oldA, corrupt); err == nil {
		t.Fatalf("损坏补丁应校验失败")
	}
	if _, err := ApplyPatch(oldA, []byte("not-a-patch")); err == nil {
		t.Fatalf("非法补丁应被拒绝")
	}
}

func TestCompareVersionsAndChooseAsset(t *testing.T) {
	if compareVersions("0.1.1", "0.1.0") <= 0 || compareVersions("0.1.1", "0.1.1") != 0 ||
		compareVersions("v0.2", "0.1.10") <= 0 || compareVersions("0.1.0", "0.1.0-rc1") != 0 {
		t.Fatalf("版本比较结果异常")
	}
	m := updateManifest{
		Version: "0.1.2",
		Full:    updateAsset{URL: "full.exe"},
		Patches: []updatePatch{{From: "0.1.0", updateAsset: updateAsset{URL: "p010.patch"}}, {From: "0.1.1", updateAsset: updateAsset{URL: "p011.patch"}}},
	}
	a, delta := chooseUpdateAsset(m, "0.1.1")
	if !delta || a.URL != "p011.patch" {
		t.Fatalf("应选择 0.1.1 的增量补丁，得到 %+v delta=%v", a, delta)
	}
	a, delta = chooseUpdateAsset(m, "0.0.9")
	if delta || a.URL != "full.exe" {
		t.Fatalf("无匹配补丁时应回退完整包，得到 %+v delta=%v", a, delta)
	}
}

func TestAboutPayload(t *testing.T) {
	a := &uiApp{hub: newEventHub()}
	p := a.aboutPayload()
	if p["version"] != appVersion || p["license"] != "GPL-3.0-only" {
		t.Fatalf("关于信息版本/许可不符: %v %v", p["version"], p["license"])
	}
	langs, ok := p["languages"].([]aboutLanguage)
	if !ok || len(langs) == 0 {
		t.Fatalf("缺少语言成分")
	}
	sum := 0
	for _, l := range langs {
		sum += l.Pct
	}
	if sum != 100 {
		t.Fatalf("语言成分合计应为 100，实际 %d", sum)
	}
	credits, ok := p["credits"].([]aboutCredit)
	if !ok || len(credits) < 6 {
		t.Fatalf("第三方引用清单不完整")
	}
}
