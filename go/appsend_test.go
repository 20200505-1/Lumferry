// SPDX-License-Identifier: GPL-3.0-only
//
// appsend_test.go: 验证「电脑 → 已配对手机 App」文件发送：登记任务后手机回连 /ws/transfer 收文件。
package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHandleAppSendDeliversViaTransferWS(t *testing.T) {
	recvDir := t.TempDir()
	app := &uiApp{hub: newEventHub(), xfers: map[string]*uiTransfer{}, recvDir: recvDir}
	m := newMirrorManager(app)
	ps := newAppPairStore(t.TempDir(), func() {})
	pend := ps.beginPair("Mate 70", "Mate 70", "harmony", nil)
	dev, token, err := ps.verifyPair(pend.RID, pend.Code)
	if err != nil || token == "" {
		t.Fatalf("verifyPair: token=%q err=%v", token, err)
	}
	m.pairs = ps

	mux := http.NewServeMux()
	mux.HandleFunc("/api/app/send", m.handleAppSend)
	mux.HandleFunc("/ws/transfer", m.handleAppTransferWS)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	payload := bytes.Repeat([]byte("lumferry-app-send-"), 2000)
	srcDir := t.TempDir()
	srcPath := filepath.Join(srcDir, "手机测试包.bin")
	if err := os.WriteFile(srcPath, payload, 0o600); err != nil {
		t.Fatalf("write src: %v", err)
	}

	body, _ := json.Marshal(map[string]any{"id": dev.ID, "files": []string{srcPath}})
	rr := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		req := httptest.NewRequest(http.MethodPost, "/api/app/send", bytes.NewReader(body))
		m.handleAppSend(rr, req)
		close(done)
	}()

	// 等待任务登记并拿到 job（说明手机还没连上，走邀请 + /ws/transfer 路径）。
	deadline := time.Now().Add(2 * time.Second)
	var jobID string
	for time.Now().Before(deadline) {
		m.fileJobsMu.Lock()
		for id := range m.fileJobs {
			jobID = id
		}
		m.fileJobsMu.Unlock()
		if jobID != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if jobID == "" {
		t.Fatalf("file job not registered")
	}

	phone := newTestE2EEPhonePath(t, srv.URL, "/ws/transfer", map[string]any{
		"name": "Mate 70", "model": "Mate 70", "platform": "harmony",
	})
	defer phone.close()
	phone.sendEncAuth(t, token)
	welcome := phone.readJSON(t, 3*time.Second)
	if welcome["t"] != "welcome" || welcome["mode"] != "transfer" {
		t.Fatalf("welcome = %#v", welcome)
	}

	begin := phone.readJSON(t, 3*time.Second)
	if begin["t"] != "file-begin" || begin["name"] != "手机测试包.bin" || begin["size"] != float64(len(payload)) {
		t.Fatalf("file-begin = %#v", begin)
	}
	fid := uint32(begin["id"].(float64))
	got := make([]byte, 0, len(payload))
	for len(got) < len(payload) {
		op, data, err := phone.readMessage(5 * time.Second)
		if err != nil {
			t.Fatalf("read file chunk: %v", err)
		}
		if op != 0x2 || len(data) < 5 || data[0] != 0x40 || uint32(data[1])<<24|uint32(data[2])<<16|uint32(data[3])<<8|uint32(data[4]) != fid {
			t.Fatalf("unexpected chunk op=%d len=%d", op, len(data))
		}
		got = append(got, data[5:]...)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("payload mismatch: got %d bytes want %d", len(got), len(payload))
	}
	end := phone.readJSON(t, 3*time.Second)
	if end["t"] != "file-end" || uint32(end["id"].(float64)) != fid {
		t.Fatalf("file-end = %#v", end)
	}
	fin := phone.readJSON(t, 3*time.Second)
	if fin["t"] != "files-done" || fin["count"] != float64(1) {
		t.Fatalf("files-done = %#v", fin)
	}

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("handleAppSend did not finish")
	}
	var resp map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response json: %v body=%s", err, rr.Body.String())
	}
	if resp["ok"] != true || resp["count"] != float64(1) || resp["via"] != "invite" {
		t.Fatalf("response = %#v", resp)
	}
}

func TestHandleAppDeclineAbortsPendingSend(t *testing.T) {
	app := &uiApp{hub: newEventHub(), xfers: map[string]*uiTransfer{}, recvDir: t.TempDir()}
	m := newMirrorManager(app)
	ps := newAppPairStore(t.TempDir(), func() {})
	pend := ps.beginPair("Mate 70", "Mate 70", "harmony", nil)
	dev, _, err := ps.verifyPair(pend.RID, pend.Code)
	if err != nil {
		t.Fatalf("verifyPair: %v", err)
	}
	m.pairs = ps
	// 用测试桩替换 appCollab：port 为 0 时 sendInviteExtra 直接返回 0，不触发真实 UDP 广播。
	m.appCollab = &appCollabServer{port: 0, m: m}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/app/send", m.handleAppSend)
	mux.HandleFunc("/api/app/decline", m.handleAppDecline)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	src := filepath.Join(t.TempDir(), "big.bin")
	if err := os.WriteFile(src, bytes.Repeat([]byte("x"), 4096), 0o600); err != nil {
		t.Fatalf("write src: %v", err)
	}
	body, _ := json.Marshal(map[string]any{"id": dev.ID, "files": []string{src}})
	rr := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		req := httptest.NewRequest(http.MethodPost, "/api/app/send", bytes.NewReader(body))
		m.handleAppSend(rr, req)
		close(done)
	}()

	deadline := time.Now().Add(2 * time.Second)
	var jobID string
	for time.Now().Before(deadline) {
		m.fileJobsMu.Lock()
		for id := range m.fileJobs {
			jobID = id
		}
		m.fileJobsMu.Unlock()
		if jobID != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if jobID == "" {
		t.Fatalf("file job not registered")
	}

	declineBody, _ := json.Marshal(map[string]any{"job": jobID})
	resp, err := http.Post(srv.URL+"/api/app/decline", "application/json", bytes.NewReader(declineBody))
	if err != nil {
		t.Fatalf("decline request: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("decline status = %d", resp.StatusCode)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("handleAppSend did not finish after decline")
	}
	var out map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("response json: %v body=%s", err, rr.Body.String())
	}
	if out["ok"] == true || !strings.Contains(rr.Body.String(), "手机已忽略本次接收") {
		t.Fatalf("expected decline error, got %s", rr.Body.String())
	}
}

// 手机端把忽略请求发到邀请包里的协同端口（不是主界面 API 端口），这里验证协同端口确实暴露了 /api/app/decline。
func TestAppCollabMuxExposesDecline(t *testing.T) {
	m := newMirrorManager(nil)
	job := &appFileJob{ID: "j-route", DeviceID: "dev-route", Done: make(chan struct{}), Started: make(chan struct{})}
	m.fileJobs = map[string]*appFileJob{job.ID: job}
	as := newAppCollabServer(m)
	srv := httptest.NewServer(as.handler())
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/api/app/decline", "application/json", strings.NewReader(`{"job":"j-route"}`))
	if err != nil {
		t.Fatalf("decline request: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("decline via app collab port status = %d (路由未注册到协同端口)", resp.StatusCode)
	}
	select {
	case <-job.Done:
	case <-time.After(2 * time.Second):
		t.Fatalf("decline did not complete pending job")
	}
	job.mu.Lock()
	errMsg := job.Error
	job.mu.Unlock()
	if errMsg != "手机已忽略本次接收" {
		t.Fatalf("job error = %q, want 手机已忽略本次接收", errMsg)
	}
}

func TestHandleAppSendRejectsUnpaired(t *testing.T) {
	app := &uiApp{hub: newEventHub(), xfers: map[string]*uiTransfer{}, recvDir: t.TempDir()}
	m := newMirrorManager(app)
	m.pairs = newAppPairStore(t.TempDir(), func() {})
	src := filepath.Join(t.TempDir(), "a.txt")
	_ = os.WriteFile(src, []byte("x"), 0o600)
	body, _ := json.Marshal(map[string]any{"id": "no-such-device", "files": []string{src}})
	req := httptest.NewRequest(http.MethodPost, "/api/app/send", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	m.handleAppSend(rr, req)
	var resp map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)
	if resp["ok"] == true {
		t.Fatalf("expected reject, got %s", rr.Body.String())
	}
}
