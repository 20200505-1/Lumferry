// SPDX-License-Identifier: GPL-3.0-only
//
// appcollab_extra_test.go: 回归测试——App 协同的 SPS/PPS 配置缓存与 resync 补发、
// 手机改名同步已配对记录、电脑端断开时向手机下发加密 end。
package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func TestStoreVideoConfigAndExtractParamSets(t *testing.T) {
	s := &mirrorSession{}
	sps := append([]byte{0, 0, 0, 1}, mustHex(t, testSPS720x1280)...)
	pps := []byte{0, 0, 0, 1, 0x68, 0xCE, 0x3C, 0x80}
	// 先到 SPS，再到 PPS：PPS 追加而不是覆盖 SPS。
	if !s.storeVideoConfig(sps) || !s.storeVideoConfig(pps) {
		t.Fatalf("storeVideoConfig should accept non-empty payload")
	}
	if !bytes.Equal(s.vidCfg, append(append([]byte{}, sps...), pps...)) {
		t.Fatalf("vidCfg = %x, want SPS+PPS", s.vidCfg)
	}
	// 重复 PPS 不应重复追加。
	s.storeVideoConfig(pps)
	if len(s.vidCfg) != len(sps)+len(pps) {
		t.Fatalf("duplicate PPS appended: len=%d", len(s.vidCfg))
	}
	// 新 SPS 整体替换旧配置。
	sps2 := append([]byte{0, 0, 0, 1}, mustHex(t, testSPS720x1280)...)
	sps2[len(sps2)-1] ^= 0x01
	s.storeVideoConfig(sps2)
	if !bytes.Equal(s.vidCfg, sps2) {
		t.Fatalf("new SPS should replace old config")
	}

	// 关键帧自带 SPS+PPS+IDR：只抽取参数集，供后续页面 resync 使用。
	idr := []byte{0, 0, 0, 1, 0x65, 0x88, 0x84, 0x00}
	key := append(append(append([]byte{}, sps...), pps...), idr...)
	cfg := extractAnnexBParamSets(key)
	if !bytes.Equal(cfg, append(append([]byte{}, sps...), pps...)) {
		t.Fatalf("extractAnnexBParamSets = %x", cfg)
	}
}

func TestAppPairUpdateIdentityPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app_pairs.json")
	ps := newAppPairStore(path, nil)
	ps.mu.Lock()
	ps.devices = []appPairDevice{{ID: "d1", Name: "OldName", Model: "M1", Platform: "android", TokenHash: "h1"}}
	ps.mu.Unlock()
	if ps.updateIdentity("d1", "新手机名", "M2", "harmony") != true {
		t.Fatalf("updateIdentity should report change")
	}
	info, ok := ps.getDevice("d1")
	if !ok || info.Name != "新手机名" || info.Model != "M2" || info.Platform != "harmony" {
		t.Fatalf("device after rename = %+v ok=%v", info, ok)
	}
	// 同样内容再更新不应报告变化；持久化到磁盘后重载应保留新名称。
	if ps.updateIdentity("d1", "新手机名", "M2", "harmony") {
		t.Fatalf("same identity should not report change")
	}
	reloaded := newAppPairStore(path, nil)
	got, ok := reloaded.getDevice("d1")
	if !ok || got.Name != "新手机名" {
		t.Fatalf("reloaded device = %+v ok=%v", got, ok)
	}
}

func TestAppCollabResyncConfigRenameAndDesktopEnd(t *testing.T) {
	m := newMirrorManager(nil)
	srv := httptest.NewServer(http.HandlerFunc(m.handleAppWS))
	defer srv.Close()

	peer, peerBR, peerConn := newTestMirrorPeer(t, m)
	defer func() {
		m.wsMu.Lock()
		delete(m.peers, peer)
		m.wsMu.Unlock()
		peer.close()
		_ = peerConn.Close()
		m.stopClipWatch()
	}()

	hello := map[string]any{
		"name": "OldPhone", "model": "Test Phone",
		"platform": "android", "w": 1080, "h": 2400, "fps": 30, "codec": "avc1.42E01E",
	}
	phone := newTestE2EEPhone(t, srv.URL, hello)
	defer phone.close()
	phone.sendEncAuth(t, "")
	reqPair := phone.readJSON(t, 3*time.Second)
	if reqPair["t"] != "pair-required" {
		t.Fatalf("pair-required = %#v", reqPair)
	}
	pend := m.pairs.snapshotPending()
	pairMsg, _ := json.Marshal(map[string]any{"t": "pair", "rid": pend.RID, "code": pend.Code})
	if err := phone.sendText(string(pairMsg)); err != nil {
		t.Fatalf("send pair: %v", err)
	}
	if msg := phone.readJSON(t, 3*time.Second); msg["t"] != "paired" {
		t.Fatalf("paired = %#v", msg)
	}
	if msg := phone.readJSON(t, 3*time.Second); msg["t"] != "welcome" {
		t.Fatalf("welcome = %#v", msg)
	}
	_ = readPeerJSON(t, peerBR, peerConn, "size", 3*time.Second)
	_ = readPeerJSON(t, peerBR, peerConn, "start", 3*time.Second)

	sps := append([]byte{0, 0, 0, 1}, mustHex(t, testSPS720x1280)...)
	configFrame := make([]byte, 5+len(sps))
	configFrame[0] = 1
	binary.BigEndian.PutUint32(configFrame[1:5], 0)
	copy(configFrame[5:], sps)
	if err := phone.sendBinary(configFrame); err != nil {
		t.Fatalf("send config: %v", err)
	}
	_ = readPeerJSON(t, peerBR, peerConn, "size", 3*time.Second)
	_ = readPeerBinary(t, peerBR, peerConn, 3*time.Second)

	// 1) 新打开的投屏页面（第二个 peer）发 resync：必须立刻收到缓存的 SPS/PPS 配置帧。
	peer2, peer2BR, peer2Conn := newTestMirrorPeer(t, m)
	defer func() {
		m.wsMu.Lock()
		delete(m.peers, peer2)
		m.wsMu.Unlock()
		peer2.close()
		_ = peer2Conn.Close()
	}()
	m.handleClientMsg(peer2, []byte(`{"t":"resync"}`))
	_ = readPeerJSON(t, peer2BR, peer2Conn, "size", 3*time.Second)
	replayed := readPeerBinary(t, peer2BR, peer2Conn, 3*time.Second)
	if len(replayed) != len(configFrame) || replayed[0] != 1 || !bytes.Equal(replayed[5:], sps) {
		t.Fatalf("resync replayed config mismatch: len=%d flags=%d", len(replayed), replayed[0])
	}

	// 2) 手机端改名：当前会话名称、已配对记录和 peer 通知都要同步。
	if err := phone.sendText(`{"t":"rename","name":"我的新手机"}`); err != nil {
		t.Fatalf("send rename: %v", err)
	}
	waitFor(t, 2*time.Second, func() bool {
		cur := m.current()
		if cur == nil {
			return false
		}
		return cur.info()["name"] == "我的新手机"
	})
	devs := m.pairs.listDevices()
	if len(devs) != 1 || devs[0].Name != "我的新手机" {
		t.Fatalf("paired device after rename = %+v", devs)
	}
	if nm := readPeerJSON(t, peer2BR, peer2Conn, "name", 3*time.Second); nm["name"] != "我的新手机" {
		t.Fatalf("name broadcast = %#v", nm)
	}

	// 3) 电脑端断开：手机端应收到加密 end 消息（reason 为断开原因），随后会话结束。
	m.stop("已断开投屏")
	deadline := time.Now().Add(3 * time.Second)
	gotEnd := false
	for time.Now().Before(deadline) {
		op, data, err := phone.readMessage(time.Until(deadline))
		if err != nil {
			break
		}
		if op != 0x1 {
			continue // 跳过 resync 触发的 resetvideo 控制二进制帧
		}
		var msg map[string]any
		if json.Unmarshal(data, &msg) == nil && msg["t"] == "end" {
			gotEnd = true
			if msg["reason"] != "已断开投屏" {
				t.Fatalf("end reason = %#v", msg["reason"])
			}
			break
		}
	}
	if !gotEnd {
		t.Fatalf("phone did not receive encrypted end message after desktop disconnect")
	}
	waitFor(t, 2*time.Second, func() bool { return m.current() == nil })
}
