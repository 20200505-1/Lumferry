// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type mockLSReceiver struct {
	mu        sync.Mutex
	prepared  map[string]any
	files     map[string][]byte
	canceled  bool
	reject    bool
	sessionID string
}

func newMockLSReceiver(t *testing.T) (*httptest.Server, *mockLSReceiver, string) {
	t.Helper()
	st := &mockLSReceiver{files: map[string][]byte{}}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/localsend/v2/prepare-upload":
			var req struct {
				Info  lsDevice              `json:"info"`
				Files map[string]lsFileMeta `json:"files"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, "bad body", 400)
				return
			}
			st.mu.Lock()
			st.prepared = map[string]any{"aliases": req.Info.Alias, "files": len(req.Files)}
			st.reject = false
			st.sessionID = "sess-1"
			st.mu.Unlock()
			tokens := map[string]string{}
			for k := range req.Files {
				tokens[k] = "tok-" + k
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"sessionId": "sess-1", "files": tokens})
		case "/api/localsend/v2/upload":
			q := r.URL.Query()
			if q.Get("sessionId") != "sess-1" || q.Get("token") != "tok-"+q.Get("fileId") {
				http.Error(w, "invalid token", 403)
				return
			}
			b, _ := io.ReadAll(r.Body)
			st.mu.Lock()
			st.files[q.Get("fileId")] = b
			st.mu.Unlock()
			w.WriteHeader(200)
		case "/api/localsend/v2/cancel":
			st.mu.Lock()
			st.canceled = true
			st.mu.Unlock()
			w.WriteHeader(200)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	sum := sha256.Sum256(srv.Certificate().Raw)
	return srv, st, hex.EncodeToString(sum[:])
}

func waitTransfer(t *testing.T, app *uiApp, id string, timeout time.Duration) uiTransfer {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		for _, x := range app.snapshotTransfers() {
			if x.ID == id && (x.State == "done" || x.State == "failed" || x.State == "declined" || x.State == "cancelled") {
				return x
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	for _, x := range app.snapshotTransfers() {
		if x.ID == id {
			t.Fatalf("transfer %s stuck in state %s (%s)", id, x.State, x.Message)
		}
	}
	t.Fatalf("transfer %s not found", id)
	return uiTransfer{}
}

func TestLocalSendSendToPeer(t *testing.T) {
	app := newLoopbackTestApp(t)
	srv, st, fp := newMockLSReceiver(t)
	host, portStr, _ := net.SplitHostPort(srv.Listener.Addr().String())
	port := atoiTest(t, portStr)

	dir := t.TempDir()
	src := filepath.Join(dir, "季度报告.txt")
	content := []byte("hello from LinkBeam over LocalSend protocol")
	if err := os.WriteFile(src, content, 0o644); err != nil {
		t.Fatal(err)
	}
	dev := uiDevice{
		Host: "ls:" + host + ":" + portStr, IP: host, Port: port, Name: "MacBook Pro",
		Protocol: "https", Fingerprint: fp, Source: "localsend",
	}
	id, err := app.ls.sendFiles(dev, []Outgoing{{Path: src, Name: "季度报告.txt", Size: uint64(len(content))}})
	if err != nil {
		t.Fatalf("sendFiles: %v", err)
	}
	tr := waitTransfer(t, app, id, 4*time.Second)
	if tr.State != "done" || tr.Done != uint64(len(content)) {
		t.Fatalf("unexpected transfer: %+v", tr)
	}
	st.mu.Lock()
	got := st.files["0"]
	alias, _ := st.prepared["aliases"].(string)
	st.mu.Unlock()
	if !bytes.Equal(got, content) {
		t.Fatalf("receiver got %q", got)
	}
	if alias != "TEST-PC" {
		t.Fatalf("prepare-upload info.alias = %q, want TEST-PC", alias)
	}

	// 证书指纹不匹配：必须拒绝发送
	devBad := dev
	devBad.Fingerprint = strings.Repeat("0", 64)
	id2, err := app.ls.sendFiles(devBad, []Outgoing{{Path: src, Name: "a.txt", Size: uint64(len(content))}})
	if err != nil {
		t.Fatal(err)
	}
	tr2 := waitTransfer(t, app, id2, 4*time.Second)
	if tr2.State != "failed" || !strings.Contains(tr2.Message, "指纹") && !strings.Contains(tr2.Message, "安全校验") {
		t.Fatalf("fingerprint mismatch should fail safely: %+v", tr2)
	}
}

func TestLocalSendReceiveProtocol(t *testing.T) {
	app := newLoopbackTestApp(t)
	app.ls.testPorts = []int{0}
	app.ls.noUDP = true
	if err := app.startLocalSend(); err != nil {
		t.Fatalf("startLocalSend: %v", err)
	}
	defer app.stopLocalSend(false)
	info := app.localSendInfo()
	if info["running"] != true {
		t.Fatalf("not running: %v", info)
	}
	port := info["port"].(int)
	fp := app.ls.ownFingerprint()
	if len(fp) != 64 {
		t.Fatalf("fingerprint should be sha256 hex, got %q", fp)
	}
	base := fmt.Sprintf("https://127.0.0.1:%d%s", port, lsAPIPrefix)
	client := app.ls.newClient("https", fp, 5*time.Second)

	post := func(path string, v any) (*http.Response, []byte) {
		b, _ := json.Marshal(v)
		resp, err := client.Post(base+path, "application/json", bytes.NewReader(b))
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, body
	}

	// 1) register：iPhone 登记，取回本机信息；雷达上出现 LocalSend 设备
	resp, body := post("/register", lsDevice{
		Alias: "iPhone 16", Version: "2.0", DeviceModel: "iPhone", DeviceType: "mobile",
		Fingerprint: "peer-fingerprint-1", Port: 53317, Protocol: "https",
	})
	if resp.StatusCode != 200 {
		t.Fatalf("register status=%d body=%s", resp.StatusCode, body)
	}
	var me lsDevice
	_ = json.Unmarshal(body, &me)
	if me.Alias != "TEST-PC" || me.Fingerprint != fp || me.Port != port || me.Protocol != "https" {
		t.Fatalf("register response unexpected: %+v", me)
	}
	var radar *uiDevice
	for _, d := range app.snapshotDevices() {
		if d.Source == "localsend" {
			cp := d
			radar = &cp
		}
	}
	if radar == nil || radar.Name != "iPhone 16" || radar.Kind != "phone" || radar.Host != "ls:127.0.0.1:53317" {
		t.Fatalf("localsend device not merged into radar: %+v", radar)
	}
	if app.lsDeviceByHost(radar.Host) == nil {
		t.Fatal("lsDeviceByHost should resolve the synthesized host key")
	}

	// 2) prepare-upload + 错误 token 被拒 + 正确上传保存
	fileContent := []byte("这是从 iPhone 发来的照片说明")
	sum := sha256.Sum256(fileContent)
	prep := map[string]any{
		"info": lsDevice{
			Alias: "iPhone 16", Version: "2.0", DeviceModel: "iPhone", DeviceType: "mobile",
			Fingerprint: "peer-fingerprint-1", Port: 53317, Protocol: "https",
		},
		"files": map[string]lsFileMeta{
			"0": {ID: "0", FileName: "照片 说明.txt", Size: int64(len(fileContent)), FileType: "text/plain", SHA256: hex.EncodeToString(sum[:])},
		},
	}
	resp, body = post("/prepare-upload", prep)
	if resp.StatusCode != 200 {
		t.Fatalf("prepare-upload status=%d body=%s", resp.StatusCode, body)
	}
	var prepResp struct {
		SessionID string            `json:"sessionId"`
		Files     map[string]string `json:"files"`
	}
	_ = json.Unmarshal(body, &prepResp)
	token := prepResp.Files["0"]
	if prepResp.SessionID == "" || token == "" {
		t.Fatalf("bad prepare response: %s", body)
	}

	upURL := func(tok string) string {
		return fmt.Sprintf("%s/upload?sessionId=%s&fileId=0&token=%s", base, prepResp.SessionID, tok)
	}
	bad, err := client.Post(upURL("wrong-token"), "application/octet-stream", bytes.NewReader(fileContent))
	if err != nil {
		t.Fatal(err)
	}
	bad.Body.Close()
	if bad.StatusCode != 403 {
		t.Fatalf("bad token should 403, got %d", bad.StatusCode)
	}
	okResp, err := client.Post(upURL(token), "application/octet-stream", bytes.NewReader(fileContent))
	if err != nil {
		t.Fatal(err)
	}
	okResp.Body.Close()
	if okResp.StatusCode != 200 {
		t.Fatalf("upload status=%d", okResp.StatusCode)
	}
	saved, err := os.ReadFile(filepath.Join(app.recvDir, "照片 说明.txt"))
	if err != nil || !bytes.Equal(saved, fileContent) {
		t.Fatalf("received file mismatch: %v", err)
	}
	var card *uiTransfer
	for _, x := range app.snapshotTransfers() {
		if x.Kind == "localsend" && x.Dir == "recv" {
			cp := x
			card = &cp
		}
	}
	if card == nil || card.State != "done" || card.PeerName != "iPhone 16" || len(card.Saved) != 1 {
		t.Fatalf("localsend receive card unexpected: %+v", card)
	}

	// 3) sha256 不匹配 → 422，文件不落地
	prep["files"] = map[string]lsFileMeta{
		"0": {ID: "0", FileName: "bad.txt", Size: int64(len(fileContent)), SHA256: strings.Repeat("a", 64)},
	}
	resp, body = post("/prepare-upload", prep)
	if resp.StatusCode != 200 {
		t.Fatalf("second prepare failed: %d %s", resp.StatusCode, body)
	}
	prepResp = struct {
		SessionID string            `json:"sessionId"`
		Files     map[string]string `json:"files"`
	}{}
	_ = json.Unmarshal(body, &prepResp)
	badResp, err := client.Post(fmt.Sprintf("%s/upload?sessionId=%s&fileId=0&token=%s", base, prepResp.SessionID, prepResp.Files["0"]), "application/octet-stream", bytes.NewReader(fileContent))
	if err != nil {
		t.Fatal(err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != 422 {
		t.Fatalf("checksum mismatch should 422, got %d", badResp.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(app.recvDir, "bad.txt")); err == nil {
		t.Fatal("checksum-failed file must not be kept")
	}

	// 4) cancel → 200 且卡片标记取消
	resp, body = post("/prepare-upload", prep)
	prepResp = struct {
		SessionID string            `json:"sessionId"`
		Files     map[string]string `json:"files"`
	}{}
	_ = json.Unmarshal(body, &prepResp)
	creq, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/cancel?sessionId=%s", base, prepResp.SessionID), nil)
	cresp, err := client.Do(creq)
	if err != nil {
		t.Fatal(err)
	}
	cresp.Body.Close()
	if cresp.StatusCode != 200 {
		t.Fatalf("cancel status=%d", cresp.StatusCode)
	}
	var lastCard *uiTransfer
	for _, x := range app.snapshotTransfers() {
		if x.Kind == "localsend" && x.Dir == "recv" {
			cp := x
			lastCard = &cp
		}
	}
	if lastCard == nil || lastCard.State != "cancelled" {
		t.Fatalf("cancel should mark card cancelled: %+v", lastCard)
	}
}

// TestLocalSendLoopback 让两个 LinkBeam 实例（A 收、B 发）走真实 HTTPS + 指纹校验互传。
func TestLocalSendLoopback(t *testing.T) {
	appA := newLoopbackTestApp(t)
	appA.ls.testPorts = []int{0}
	appA.ls.noUDP = true
	if err := appA.startLocalSend(); err != nil {
		t.Fatalf("A start: %v", err)
	}
	appB := newLoopbackTestApp(t)
	appB.ls.testPorts = []int{0}
	appB.ls.noUDP = true
	if err := appB.startLocalSend(); err != nil {
		t.Fatalf("B start: %v", err)
	}
	portA := appA.localSendInfo()["port"].(int)
	devA := uiDevice{
		Host: fmt.Sprintf("ls:127.0.0.1:%d", portA), IP: "127.0.0.1", Port: portA,
		Name: "A 的电脑", Protocol: "https", Fingerprint: appA.ls.ownFingerprint(), Source: "localsend",
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "loop.txt")
	content := bytes.Repeat([]byte("linkbeam-loop "), 500)
	if err := os.WriteFile(src, content, 0o644); err != nil {
		t.Fatal(err)
	}
	id, err := appB.ls.sendFiles(devA, []Outgoing{{Path: src, Name: "loop.txt", Size: uint64(len(content))}})
	if err != nil {
		t.Fatal(err)
	}
	tr := waitTransfer(t, appB, id, 5*time.Second)
	if tr.State != "done" {
		t.Fatalf("B send failed: %+v", tr)
	}
	got, err := os.ReadFile(filepath.Join(appA.recvDir, "loop.txt"))
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("A did not receive file correctly: %v", err)
	}
	found := false
	for _, x := range appA.snapshotTransfers() {
		if x.Kind == "localsend" && x.Dir == "recv" && x.State == "done" && len(x.Saved) == 1 {
			found = true
		}
	}
	if !found {
		t.Fatal("A should have a completed localsend receive card")
	}
}

func TestLocalSendToggleAndState(t *testing.T) {
	app := newLoopbackTestApp(t)
	app.ls.testPorts = []int{0}
	app.ls.noUDP = true
	srv := httptest.NewServer(app.routes())
	defer srv.Close()
	post := func(path, payload string) map[string]any {
		r, err := http.Post(srv.URL+path, "application/json", strings.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		return m
	}
	on := post("/api/localsend", `{"on":true}`)
	if on["ok"] != true || on["localsend"].(map[string]any)["running"] != true {
		t.Fatalf("localsend on failed: %v", on)
	}
	off := post("/api/localsend", `{"on":false}`)
	if off["ok"] != true || off["localsend"].(map[string]any)["running"] != false {
		t.Fatalf("localsend off failed: %v", off)
	}
}

func atoiTest(t *testing.T, s string) int {
	t.Helper()
	n := 0
	if _, err := fmt.Sscanf(s, "%d", &n); err != nil || n <= 0 {
		t.Fatalf("bad port %q", s)
	}
	return n
}
