// SPDX-License-Identifier: GPL-3.0-only
//
// apptransfer_test.go: 验证系统分享面板轻量通道 /ws/transfer（不建立投屏会话）：
// 令牌认证、发送链接、分块发送中文名文件、确认结果与传输动态落盘。
package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAppTransferWSRejectsUnpaired(t *testing.T) {
	m := newMirrorManager(nil)
	m.pairs = newAppPairStore(t.TempDir(), func() {})
	mux := http.NewServeMux()
	mux.HandleFunc("/ws/transfer", m.handleAppTransferWS)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	phone := newTestE2EEPhonePath(t, srv.URL, "/ws/transfer", map[string]any{
		"name": "Unpaired", "model": "Phone", "platform": "harmony",
	})
	defer phone.close()
	phone.sendEncAuth(t, "not-a-valid-token")
	rep := phone.readJSON(t, 3*time.Second)
	if rep["t"] != "reject" || rep["code"] != "pair" {
		t.Fatalf("reject = %#v", rep)
	}
	if m.current() != nil {
		t.Fatalf("transfer connection must not create a mirror session")
	}
}

func TestAppTransferWSFileAndLink(t *testing.T) {
	recvDir := t.TempDir()
	app := &uiApp{hub: newEventHub(), xfers: map[string]*uiTransfer{}, recvDir: recvDir}
	m := newMirrorManager(app)
	ps := newAppPairStore(t.TempDir(), func() {})
	pend := ps.beginPair("Mate 70", "Mate 70", "harmony", nil)
	_, token, err := ps.verifyPair(pend.RID, pend.Code)
	if err != nil || token == "" {
		t.Fatalf("verifyPair: token=%q err=%v", token, err)
	}
	m.pairs = ps

	mux := http.NewServeMux()
	mux.HandleFunc("/ws/transfer", m.handleAppTransferWS)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	phone := newTestE2EEPhonePath(t, srv.URL, "/ws/transfer", map[string]any{
		"name": "Mate 70", "model": "Mate 70", "platform": "harmony",
	})
	defer phone.close()
	phone.sendEncAuth(t, token)
	welcome := phone.readJSON(t, 3*time.Second)
	if welcome["t"] != "welcome" || welcome["mode"] != "transfer" || welcome["paired"] != true || welcome["e2ee"] != true {
		t.Fatalf("welcome = %#v", welcome)
	}
	if m.current() != nil {
		t.Fatalf("transfer connection must not create a mirror session")
	}

	// 链接分享：收到 link-result 确认且进入链接互传记录。
	phone.sendEncJSON(t, map[string]any{"t": "link", "url": "https://example.com/shared?id=3", "title": "分享的链接"})
	linkRes := phone.readJSON(t, 3*time.Second)
	if linkRes["t"] != "link-result" || linkRes["ok"] != true || linkRes["url"] != "https://example.com/shared?id=3" {
		t.Fatalf("link-result = %#v", linkRes)
	}

	// 文件分享：file-begin → 多个 0x40 分块 → file-end → file-result。
	payload := bytes.Repeat([]byte("lumferry-share-"), 3000) // 45KB，跨多个分块
	const fileID = uint32(7)
	name := "我的照片.bin"
	phone.sendEncJSON(t, map[string]any{"t": "file-begin", "id": fileID, "name": name, "size": len(payload)})
	chunkSize := 16 * 1024
	for off := 0; off < len(payload); off += chunkSize {
		end := off + chunkSize
		if end > len(payload) {
			end = len(payload)
		}
		frame := make([]byte, 5+end-off)
		frame[0] = 0x40
		frame[1] = byte(fileID >> 24)
		frame[2] = byte(fileID >> 16)
		frame[3] = byte(fileID >> 8)
		frame[4] = byte(fileID)
		copy(frame[5:], payload[off:end])
		if err := phone.sendBinary(frame); err != nil {
			t.Fatalf("send chunk: %v", err)
		}
	}
	phone.sendEncJSON(t, map[string]any{"t": "file-end", "id": fileID})
	res := phone.readJSON(t, 5*time.Second)
	if res["t"] != "file-result" || res["ok"] != true || res["id"] != float64(fileID) || res["name"] != name || res["size"] != float64(len(payload)) {
		t.Fatalf("file-result = %#v", res)
	}
	saved := filepath.Join(recvDir, name)
	got, err := os.ReadFile(saved)
	if err != nil {
		t.Fatalf("read saved file: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("saved payload mismatch: got %d bytes want %d", len(got), len(payload))
	}

	// 传输动态：接收记录应为 done 且保存路径正确。
	app.mu.Lock()
	var found *uiTransfer
	for _, tr := range app.xfers {
		if tr.Dir == "recv" && tr.State == "done" {
			found = tr
			break
		}
	}
	app.mu.Unlock()
	if found == nil {
		t.Fatalf("missing done transfer record")
	}
	if found.Done != uint64(len(payload)) || found.Total != uint64(len(payload)) || len(found.Saved) != 1 || found.Saved[0] != saved {
		t.Fatalf("transfer record = %#v", found)
	}
	if found.PeerName != "Mate 70" || !found.Enc || found.Proto == "" {
		t.Fatalf("transfer metadata = %#v", found)
	}

	// 同名文件再次分享应生成不覆盖旧文件的副本。
	phone.sendEncJSON(t, map[string]any{"t": "file-begin", "id": uint32(8), "name": name, "size": 4})
	frame := []byte{0x40, 0, 0, 0, 8, 'a', 'b', 'c', 'd'}
	if err := phone.sendBinary(frame); err != nil {
		t.Fatalf("send dup chunk: %v", err)
	}
	phone.sendEncJSON(t, map[string]any{"t": "file-end", "id": uint32(8)})
	res2 := phone.readJSON(t, 3*time.Second)
	if res2["ok"] != true || res2["path"] == saved {
		t.Fatalf("duplicate result = %#v", res2)
	}
	if _, err := os.Stat(fmt.Sprint(res2["path"])); err != nil {
		t.Fatalf("duplicate saved file missing: %v", err)
	}
	if b, _ := os.ReadFile(saved); !bytes.Equal(b, payload) {
		t.Fatalf("original file was overwritten")
	}
}
