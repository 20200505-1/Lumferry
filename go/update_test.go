// SPDX-License-Identifier: GPL-3.0-only
//
// update_test.go: 更新清单获取、增量/完整下载校验、失败回退与关于接口测试。
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func shaHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestUpdateCheckAndApplyDelta(t *testing.T) {
	oldExe := make([]byte, 160*1024)
	for i := range oldExe {
		oldExe[i] = byte(i * 31)
	}
	newExe := append(append([]byte{}, oldExe[:50*1024]...), []byte("new-version-payload-0.1.10")...)
	newExe = append(newExe, oldExe[50*1024+200:]...)
	patch, err := MakePatch(oldExe, newExe)
	if err != nil {
		t.Fatal(err)
	}

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest.json":
			m := updateManifest{
				Version: "0.2.0",
				Notes:   []string{"test note"},
				Full: updateAsset{
					File: "Lumferry-0.2.0.exe", URL: srv.URL + "/full.exe",
					Size: int64(len(newExe)), SHA256: shaHex(newExe),
				},
				Patches: []updatePatch{{
					From: appVersion,
					updateAsset: updateAsset{
						File: "Lumferry-0.1.12-to-0.2.0.patch", URL: "/delta.patch",
						Size: int64(len(patch)), SHA256: shaHex(patch),
						TargetSHA256: shaHex(newExe), TargetSize: int64(len(newExe)),
					},
				}},
			}
			_ = json.NewEncoder(w).Encode(m)
		case "/delta.patch":
			_, _ = w.Write(patch)
		case "/full.exe":
			_, _ = w.Write(newExe)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("LINKBEAM_UPDATE_URL", srv.URL+"/latest.json")
	a := &uiApp{hub: newEventHub()}
	st := a.checkForUpdate()
	if st.Error != "" || !st.HasUpdate || !st.Delta || st.LatestVersion != "0.2.0" {
		t.Fatalf("检查更新结果异常: %+v", st)
	}
	if st.Asset.URL == "" || st.Asset.Size != int64(len(patch)) {
		t.Fatalf("增量资产解析异常: %+v", st.Asset)
	}

	dir := t.TempDir()
	exePath := filepath.Join(dir, "LinkBeam.exe")
	if err := os.WriteFile(exePath, oldExe, 0o755); err != nil {
		t.Fatal(err)
	}
	updDir := filepath.Join(dir, "update")
	a.applyUpdateTo(updDir, exePath)
	st = a.updateSnapshot()
	if st.Phase != "ready" || st.Error != "" || !st.Delta || st.Progress != 100 {
		t.Fatalf("增量更新未就绪: %+v", st)
	}
	got, err := os.ReadFile(filepath.Join(updDir, "LinkBeam.exe.new"))
	if err != nil {
		t.Fatal(err)
	}
	if shaHex(got) != shaHex(newExe) {
		t.Fatalf("增量更新产物与目标文件不一致")
	}
	if _, err := os.Stat(filepath.Join(updDir, "staged.json")); err != nil {
		t.Fatalf("缺少 staged.json: %v", err)
	}
}

func TestUpdateFallbackToFullWhenPatchMismatch(t *testing.T) {
	full := []byte("FULL-NEW-BINARY-0.1.5-xxxxxxxx")
	badPatch := []byte("LBPATCH1-broken-patch-from-other-version")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/full":
			_, _ = w.Write(full)
		case "/bad.patch":
			_, _ = w.Write(badPatch)
		}
	}))
	defer srv.Close()

	a := &uiApp{hub: newEventHub()}
	m := updateManifest{
		Version: "0.1.5",
		Full:    updateAsset{URL: srv.URL + "/full", Size: int64(len(full)), SHA256: shaHex(full)},
		Patches: []updatePatch{{From: "0.1.4", updateAsset: updateAsset{URL: "/bad.patch", Size: int64(len(badPatch)), SHA256: shaHex(badPatch)}}},
	}
	a.upd.manifest = &m
	a.upd.baseURL = srv.URL + "/latest.json"
	a.upd.state = updateState{Phase: "available", HasUpdate: true, Delta: true, Asset: m.Patches[0].updateAsset}

	dir := t.TempDir()
	exePath := filepath.Join(dir, "LinkBeam.exe")
	if err := os.WriteFile(exePath, []byte("old-exe-content"), 0o755); err != nil {
		t.Fatal(err)
	}
	updDir := filepath.Join(dir, "update")
	a.applyUpdateTo(updDir, exePath)
	st := a.updateSnapshot()
	if st.Phase != "ready" || st.Error != "" || st.Delta {
		t.Fatalf("补丁失败后应回退完整包成功: %+v", st)
	}
	got, _ := os.ReadFile(filepath.Join(updDir, "LinkBeam.exe.new"))
	if string(got) != string(full) {
		t.Fatalf("回退完整包内容不符")
	}
}

func TestUpdateRejectsBadHash(t *testing.T) {
	full := []byte("FULL-BINARY")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(full)
	}))
	defer srv.Close()
	a := &uiApp{hub: newEventHub()}
	m := updateManifest{Version: "0.1.5", Full: updateAsset{URL: srv.URL + "/full", Size: int64(len(full)), SHA256: "deadbeef"}}
	a.upd.manifest = &m
	a.upd.baseURL = srv.URL
	a.upd.state = updateState{Phase: "available", HasUpdate: true, Asset: m.Full}
	dir := t.TempDir()
	exePath := filepath.Join(dir, "LinkBeam.exe")
	_ = os.WriteFile(exePath, []byte("old"), 0o755)
	a.applyUpdateTo(filepath.Join(dir, "update"), exePath)
	st := a.updateSnapshot()
	if st.Phase != "error" || st.OK {
		t.Fatalf("摘要错误应拒绝安装: %+v", st)
	}
	if _, err := os.Stat(filepath.Join(dir, "update", "LinkBeam.exe.new")); err == nil {
		t.Fatalf("校验失败不应留下暂存 exe")
	}
}

func TestAboutEndpoint(t *testing.T) {
	a := &uiApp{hub: newEventHub()}
	req := httptest.NewRequest(http.MethodGet, "/api/about", nil)
	rec := httptest.NewRecorder()
	a.handleAbout(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status=%d", rec.Code)
	}
	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["version"] != appVersion {
		t.Fatalf("version=%v", payload["version"])
	}
	donate, ok := payload["donate"].(map[string]any)
	if !ok || donate["title"] == "" || donate["alipayURL"] == "" || donate["wechatURL"] == "" || donate["feedbackURL"] == "" {
		t.Fatalf("donate payload missing fields: %+v", payload["donate"])
	}
}

func TestAboutDonateAssets(t *testing.T) {
	a := &uiApp{hub: newEventHub()}
	h := a.routes()
	for _, tc := range []struct {
		path, ctype string
	}{
		{"/assets/donate-alipay.jpg", "image/jpeg"},
		{"/assets/donate-wechat.png", "image/png"},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 200 || rec.Body.Len() < 10000 {
			t.Fatalf("%s status=%d len=%d", tc.path, rec.Code, rec.Body.Len())
		}
		if ct := rec.Header().Get("Content-Type"); ct != tc.ctype {
			t.Fatalf("%s content-type=%q", tc.path, ct)
		}
	}
}
