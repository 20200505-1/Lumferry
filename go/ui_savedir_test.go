// SPDX-License-Identifier: GPL-3.0-only
//
// ui_savedir_test.go: 自定义“保存位置”接口 + 传输速度/传输方式字段的单元测试。
package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSettingsSaveDir(t *testing.T) {
	app := newLoopbackTestApp(t)
	srv := httptest.NewServer(app.routes())
	defer srv.Close()
	defaultDir := app.recvDirPath()

	postSettings := func(payload string) (int, map[string]any) {
		r, err := http.Post(srv.URL+"/api/settings", "application/json", strings.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		return r.StatusCode, m
	}

	// 1) 默认：保存位置 = 传入的默认目录，settings 里带 saveDir / defaultSaveDir
	st := app.settingsPayload()
	if st["saveDir"] != defaultDir || st["defaultSaveDir"] != defaultDir {
		t.Fatalf("default saveDir mismatch: %v", st)
	}

	// 2) 相对路径被拒绝（接口约定：HTTP 200 + ok:false + error 文案）
	if _, m := postSettings(`{"saveDir":"relative/dir"}`); m["ok"] == true {
		t.Fatalf("relative saveDir must be rejected: %v", m)
	} else if msg, _ := m["error"].(string); !strings.Contains(msg, "绝对路径") {
		t.Fatalf("relative saveDir error should mention 绝对路径: %v", m)
	}

	// 3) 自定义目录（不存在的子目录会自动创建）
	custom := filepath.Join(t.TempDir(), "我的接收文件")
	code, m := postSettings(`{"saveDir":` + jsonString(custom) + `}`)
	if code != 200 || m["ok"] != true {
		t.Fatalf("saveDir custom failed: %v", m)
	}
	if got, _ := m["recvDir"].(string); got != custom {
		t.Fatalf("response recvDir=%q want %q", got, custom)
	}
	if app.recvDirPath() != custom {
		t.Fatalf("app.recvDir=%q want %q", app.recvDirPath(), custom)
	}
	if fi, err := os.Stat(custom); err != nil || !fi.IsDir() {
		t.Fatalf("custom dir not created: %v", err)
	}
	if cfg := loadConfig(); cfg.SaveDir != custom {
		t.Fatalf("config saveDir=%q want %q", cfg.SaveDir, custom)
	}
	// /api/state 也要跟着变
	resp, err := http.Get(srv.URL + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&state)
	resp.Body.Close()
	if state["recvDir"] != custom {
		t.Fatalf("state recvDir=%v want %q", state["recvDir"], custom)
	}

	// 4) 新收到的文件真的写进自定义目录（网页互传清单读的就是保存位置）
	probe := filepath.Join(custom, "来自自定义目录.txt")
	if err := os.WriteFile(probe, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range app.wsListDir() {
		if f.Name == "来自自定义目录.txt" {
			found = true
		}
	}
	if !found {
		t.Fatal("wsListDir should list files from the custom save dir")
	}

	// 5) 留空 = 恢复默认
	code, m = postSettings(`{"saveDir":""}`)
	if code != 200 || m["ok"] != true {
		t.Fatalf("saveDir reset failed: %v", m)
	}
	if app.recvDirPath() != defaultDir {
		t.Fatalf("after reset recvDir=%q want %q", app.recvDirPath(), defaultDir)
	}
	if cfg := loadConfig(); cfg.SaveDir != "" {
		t.Fatalf("after reset config saveDir=%q want empty", cfg.SaveDir)
	}

	// 6) 新建的 app 启动时会读取配置里的自定义保存位置
	custom2 := filepath.Join(t.TempDir(), "重启后目录")
	if code, m := postSettings(`{"saveDir":` + jsonString(custom2) + `}`); code != 200 || m["ok"] != true {
		t.Fatalf("saveDir custom2 failed: %v", m)
	}
	// LOCALAPPDATA 已由 newLoopbackTestApp 指到临时目录，新 app 会读到同一份 config.json
	app2 := newUIApp(commonFlags{name: "TEST-PC"}, app.lan, &Identity{}, filepath.Join(t.TempDir(), "received"), filepath.Join(t.TempDir(), "outbox"), 0)
	defer app2.cancel()
	if app2.recvDir != custom2 {
		t.Fatalf("new app should adopt saved dir %q, got %q", custom2, app2.recvDir)
	}
}

// 默认保存位置 = 软件（exe）所在目录下新建的「光束传送」文件夹（例如 D:\Software\LinkBeam\光束传送）。
func TestDesktopRecvDirBeside(t *testing.T) {
	if desktopRecvFolderName != "光束传送" {
		t.Fatalf("default folder name = %q want 光束传送", desktopRecvFolderName)
	}
	exe := filepath.Join("D:\\", "Software", "LinkBeam", "LinkBeam.exe")
	want := filepath.Join("D:\\", "Software", "LinkBeam", "光束传送")
	if got := desktopRecvDirBeside(exe); got != want {
		t.Fatalf("desktopRecvDirBeside(%q) = %q want %q", exe, got, want)
	}
	// 默认目录不能落在系统临时目录或用户目录，必须在 exe 旁边
	if filepath.Dir(desktopRecvDirBeside(exe)) != filepath.Dir(exe) {
		t.Fatal("default recv dir must sit next to the executable")
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestTransferSpeedAndProto(t *testing.T) {
	app := newLoopbackTestApp(t)
	tr := app.addTransfer(&uiTransfer{
		Dir: "send", Kind: "lan", Peer: "192.168.1.9", PeerName: "Mate 70", Count: 1, Total: 3000,
		State: "sending", Proto: "华为分享直传",
	})
	time.Sleep(120 * time.Millisecond)
	app.updateTransfer(tr.ID, func(x *uiTransfer) { x.Done = 1000 })
	app.mu.Lock()
	s1 := app.xfers[tr.ID].Speed
	app.mu.Unlock()
	if s1 <= 0 {
		t.Fatalf("speed after first progress should be > 0, got %v", s1)
	}
	time.Sleep(120 * time.Millisecond)
	app.updateTransfer(tr.ID, func(x *uiTransfer) { x.Done = 2000 })
	time.Sleep(120 * time.Millisecond)
	app.updateTransfer(tr.ID, func(x *uiTransfer) {
		x.Done = 3000
		x.State = "done"
		x.Message = "已送达"
	})
	snap := app.snapshotTransfers()[0]
	// 3000 字节分 ~360ms 传完 → 平均速度约 8 KB/s（明显小于 1000/0.12≈8.3KB/s 的同量级）
	if snap.Speed <= 0 || snap.Speed > 3000*1000/300 {
		t.Fatalf("done speed should be average bytes/sec in sane range, got %v", snap.Speed)
	}
	if snap.Proto != "华为分享直传" || snap.Enc {
		t.Fatalf("proto/enc wrong: %+v", snap)
	}
	raw, _ := json.Marshal(snap)
	for _, k := range []string{`"speed":`, `"proto":"华为分享直传"`} {
		if !strings.Contains(string(raw), k) {
			t.Fatalf("transfer json missing %s: %s", k, raw)
		}
	}

	// 失败时速度清零
	tr2 := app.addTransfer(&uiTransfer{Dir: "recv", Kind: "web", Peer: "1.2.3.4", State: "receiving", Proto: "网页互传 · 端到端加密", Enc: true})
	time.Sleep(80 * time.Millisecond)
	app.updateTransfer(tr2.ID, func(x *uiTransfer) { x.Done = 500 })
	app.updateTransfer(tr2.ID, func(x *uiTransfer) { x.State = "failed"; x.Message = "boom" })
	var failed *uiTransfer
	for _, x := range app.snapshotTransfers() {
		if x.ID == tr2.ID {
			cp := x
			failed = &cp
		}
	}
	if failed == nil || failed.Speed != 0 {
		t.Fatalf("failed transfer should clear speed: %+v", failed)
	}
}

func TestWSCleanUploadName(t *testing.T) {
	cases := map[string]string{
		`..\..\evil.txt`:   "evil.txt",
		`C:\Users\x\a.png`: "a.png",
		"photo:1?.jpg":     "photo_1_.jpg",
		"  note.md  ":      "note.md",
		"dir/sub/file.tar": "file.tar",
		"dot.end...":       "dot.end",
		"":                 "",
		"..":               "",
		"a\x00b.txt":       "a_b.txt",
	}
	for in, want := range cases {
		got, ok := wsCleanUploadName(in)
		if want == "" {
			if ok {
				t.Fatalf("wsCleanUploadName(%q) should be rejected, got %q", in, got)
			}
			continue
		}
		if !ok || got != want {
			t.Fatalf("wsCleanUploadName(%q) = %q,%v want %q", in, got, ok, want)
		}
	}
}
