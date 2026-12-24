// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newTestUIApp(t *testing.T) (*uiApp, *httptest.Server) {
	t.Helper()
	// 隔离用户配置：测试不该读到本机真实的 %LOCALAPPDATA%\Lumferry\config.json
	//（比如用户关掉了扫描开关 scanOff=true，会让依赖发现结果的用例误报）。
	t.Setenv("LOCALAPPDATA", t.TempDir())
	dir := t.TempDir()
	_, ipnet, err := net.ParseCIDR("10.20.30.0/24")
	if err != nil {
		t.Fatal(err)
	}
	lan := &lanInfo{Name: "test", Address: "10.20.30.39", Prefix: 24, Network: ipnet, Broadcast: net.ParseIP("10.20.30.255")}
	app := newUIApp(commonFlags{name: "TEST-PC"}, lan, &Identity{}, filepath.Join(dir, "received"), filepath.Join(dir, "outbox"), 0)
	t.Cleanup(func() { app.cancel() })
	srv := httptest.NewServer(app.routes())
	t.Cleanup(srv.Close)
	return app, srv
}

func TestUIIndexAndState(t *testing.T) {
	_, srv := newTestUIApp(t)
	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("index status = %d", resp.StatusCode)
	}
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	html := buf.String()
	if !strings.Contains(html, "光埠快传") || !strings.Contains(html, "LUMFERRY") {
		t.Fatal("index html is missing the embedded console page")
	}

	resp2, err := http.Get(srv.URL + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	var st map[string]any
	if err := json.NewDecoder(resp2.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	me, _ := st["me"].(map[string]any)
	if me == nil || me["name"] != "TEST-PC" || me["ip"] != "10.20.30.39" {
		t.Fatalf("unexpected me payload: %v", st["me"])
	}
	if st["devices"] == nil || st["transfers"] == nil || st["receive"] == nil {
		t.Fatal("state must always carry devices, transfers and receive")
	}
}

func TestUIUploadAndStat(t *testing.T) {
	_, srv := newTestUIApp(t)
	body := bytes.Repeat([]byte("liquid glass "), 200)
	req, _ := http.NewRequest("POST", srv.URL+"/api/upload?name="+url.QueryEscape("夜游 成都.txt"), bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var up struct {
		OK   bool   `json:"ok"`
		Path string `json:"path"`
		Name string `json:"name"`
		Size int64  `json:"size"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&up); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if !up.OK || up.Size != int64(len(body)) || up.Name != "夜游 成都.txt" {
		t.Fatalf("upload failed: %+v", up)
	}
	if _, err := os.Stat(up.Path); err != nil {
		t.Fatalf("staged file missing: %v", err)
	}

	r2, err := http.Get(srv.URL + "/api/stat?path=" + url.QueryEscape(up.Path))
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Body.Close()
	var st struct {
		OK   bool   `json:"ok"`
		Name string `json:"name"`
		Size int64  `json:"size"`
	}
	if err := json.NewDecoder(r2.Body).Decode(&st); err != nil || !st.OK || st.Size != int64(len(body)) {
		t.Fatalf("stat: %+v err=%v", st, err)
	}

	dirReq, _ := http.Get(srv.URL + "/api/stat?path=" + url.QueryEscape(filepath.Dir(up.Path)))
	var dirResp struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	_ = json.NewDecoder(dirReq.Body).Decode(&dirResp)
	dirReq.Body.Close()
	if dirResp.OK || !strings.Contains(dirResp.Error, "文件夹") {
		t.Fatalf("directory should be refused: %+v", dirResp)
	}
}

func TestUISendValidation(t *testing.T) {
	app, srv := newTestUIApp(t)
	now := time.Now()
	app.mergePeers([]*peer{
		{Host: "10.20.30.5", Name: "MatePad Pro 11", Kind: "tablet", Old: true, Version: "3.1.0.0", LastSeen: now, Mode: 1},
		{Host: "10.20.30.4", Name: "Mate 70 Pro", Kind: "phone", Version: "", LastSeen: now, Mode: 10},
	})
	// searching-only devices (no port, no version) are ignored
	app.mergePeers([]*peer{
		{Host: "10.20.30.9", Name: "searcher", Kind: "phone", Mode: 1, LastSeen: now},
	})
	devs := app.snapshotDevices()
	if len(devs) != 2 {
		t.Fatalf("expected 2 usable devices, got %d: %+v", len(devs), devs)
	}
	if devs[0].Old || devs[0].Host != "10.20.30.4" {
		t.Fatalf("direct devices should sort first: %+v", devs)
	}

	tmp := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(tmp, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	postSend := func(payload map[string]any) (ok bool, errText, id string) {
		b, _ := json.Marshal(payload)
		resp, err := http.Post(srv.URL+"/api/send", "application/json", bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var r struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
			ID    string `json:"id"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&r)
		return r.OK, r.Error, r.ID
	}
	if ok, errText, _ := postSend(map[string]any{"peer": "10.20.30.5", "files": []string{tmp}}); ok || !strings.Contains(errText, "没有直传端口") {
		t.Fatalf("old device send should be refused, got ok=%v err=%q", ok, errText)
	}
	if ok, errText, _ := postSend(map[string]any{"peer": "10.20.30.4", "port": 34233, "files": []string{filepath.Join(t.TempDir(), "nope.txt")}}); ok || errText == "" {
		t.Fatalf("missing file should fail, got ok=%v err=%q", ok, errText)
	}
	if ok, errText, _ := postSend(map[string]any{"peer": "10.20.30.4", "port": 34233, "files": []string{}}); ok || !strings.Contains(errText, "添加") {
		t.Fatalf("empty file list should fail, got ok=%v err=%q", ok, errText)
	}
}

func TestUITransferBookkeeping(t *testing.T) {
	app, srv := newTestUIApp(t)
	t1 := app.addTransfer(&uiTransfer{Dir: "recv", Kind: "lan", Peer: "10.20.30.4", PeerName: "Mate 70 Pro", Count: 1, Total: 10, State: "done", Message: "已保存"})
	app.addTransfer(&uiTransfer{Dir: "send", Kind: "lan", Peer: "10.20.30.4", PeerName: "Mate 70 Pro", Count: 1, Total: 10, State: "sending", Cancelable: true})
	if n := len(app.snapshotTransfers()); n != 2 {
		t.Fatalf("want 2 transfers, got %d", n)
	}
	resp, _ := http.Post(srv.URL+"/api/transfer/clear", "application/json", strings.NewReader("{}"))
	resp.Body.Close()
	left := app.snapshotTransfers()
	if len(left) != 1 || left[0].State != "sending" {
		t.Fatalf("clear should keep active transfers, got %+v", left)
	}
	if left[0].ID == t1.ID {
		t.Fatal("done transfer should have been removed")
	}
	resp3, err := http.Post(srv.URL+"/api/receive/answer", "application/json", strings.NewReader(`{"id":"ask404","accept":true}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp3.Body.Close()
	var r3 struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	_ = json.NewDecoder(resp3.Body).Decode(&r3)
	if r3.OK || r3.Error == "" {
		t.Fatalf("unknown ask should fail: %+v", r3)
	}
}

func TestUIAskAnswer(t *testing.T) {
	app, _ := newTestUIApp(t)
	id := app.newAsk()
	go func() {
		time.Sleep(20 * time.Millisecond)
		app.answerAsk(id, true)
	}()
	select {
	case ok := <-app.asks[id]:
		if !ok {
			t.Fatal("expected accept")
		}
	case <-time.After(time.Second):
		t.Fatal("ask was not answered in time")
	}
	app.finishAsk(id)
	if app.answerAsk(id, false) {
		t.Fatal("finished ask must not accept answers")
	}
}

func TestUIEventsHub(t *testing.T) {
	hub := newEventHub()
	if hub.shouldExit(time.Millisecond) {
		t.Fatal("a hub that never had clients must not ask to exit")
	}
	first := hub.subscribe()
	second := hub.subscribe()
	hub.publish("devices", []int{1, 2})
	for _, ch := range []chan []byte{first, second} {
		select {
		case msg := <-ch:
			if !strings.Contains(string(msg), `"type":"devices"`) {
				t.Fatalf("unexpected event %s", msg)
			}
		case <-time.After(time.Second):
			t.Fatal("event not delivered")
		}
	}
	hub.unsubscribe(first)
	if hub.shouldExit(time.Nanosecond) {
		t.Fatal("must not exit while a client is still attached")
	}
	hub.unsubscribe(second)
	time.Sleep(2 * time.Millisecond)
	if !hub.shouldExit(time.Millisecond) {
		t.Fatal("hub should request exit once every client has gone")
	}
	hub.closeAll()
	hub.unsubscribe(first) // must not panic or re-close
}

func TestSMBPutRequiresFiles(t *testing.T) {
	_, srv := newTestUIApp(t)
	body, _ := json.Marshal(map[string]any{"peer": "10.20.30.5", "files": []string{}})
	resp, err := http.Post(srv.URL+"/api/smb/put", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var r struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&r)
	if r.OK || r.Error == "" {
		t.Fatalf("empty put should fail cleanly: %+v", r)
	}
}
func TestUISnapshotDevicesIncludesSMB(t *testing.T) {
	app, _ := newTestUIApp(t)
	now := time.Now().UnixMilli()
	// 旧平板：UDP 记录 + SMB 端口扫描都命中同一 IP，应合并为一条并带上 smb 标记
	app.devices["10.20.30.5"] = &uiDevice{Host: "10.20.30.5", Name: "MatePad Pro 11", Old: true, Version: "3.1.0.0", Caps: []uint32{71}, LastSeen: now}
	app.smbMu.Lock()
	app.smbSeen["10.20.30.5"] = now
	app.smbSeen["10.20.30.157"] = now // 只在 445 上扫到（共享至电脑开着，华为分享没开）
	app.smbMu.Unlock()
	got := app.snapshotDevices()
	if len(got) != 2 {
		t.Fatalf("want 2 devices, got %+v", got)
	}
	byHost := map[string]uiDevice{}
	for _, d := range got {
		byHost[d.Host] = d
	}
	if d := byHost["10.20.30.5"]; !d.Old || !d.SMB || d.Name != "MatePad Pro 11" {
		t.Fatalf("merged device has wrong flags: %+v", d)
	}
	if d := byHost["10.20.30.157"]; !d.Old || !d.SMB || d.Name != "共享至电脑设备" {
		t.Fatalf("smb-only device has wrong flags: %+v", d)
	}
}

func TestUISettingsDeviceName(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	app, srv := newTestUIApp(t)
	post := func(body string) map[string]any {
		t.Helper()
		resp, err := http.Post(srv.URL+"/api/settings", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	out := post(`{"deviceName":"小赵的电脑 · Lumferry"}`)
	if out["ok"] != true {
		t.Fatalf("settings POST failed: %+v", out)
	}
	if app.localName() != "小赵的电脑 · Lumferry" {
		t.Fatalf("localName = %q", app.localName())
	}
	st := app.statePayload()
	me, _ := st["me"].(map[string]any)
	if me == nil || me["name"] != "小赵的电脑 · Lumferry" {
		t.Fatalf("state me.name not updated: %+v", st["me"])
	}
	if cfg := loadConfig(); cfg.DeviceName != "小赵的电脑 · Lumferry" {
		t.Fatalf("config not persisted: %+v", cfg)
	}
	// 留空保存 = 恢复默认名称
	post(`{"deviceName":""}`)
	if app.localName() != defaultName() || loadConfig().DeviceName != "" {
		t.Fatalf("reset to default failed: %q cfg=%+v", app.localName(), loadConfig())
	}
	// 留白等同恢复默认；超过 40 字的名字必须被拒绝
	if out := post(`{"deviceName":"   "}`); out["ok"] != true {
		t.Fatalf("blank resets, should be ok: %+v", out)
	}
	if out := post(`{"deviceName":"` + strings.Repeat("长", 41) + `"}`); out["ok"] == true {
		t.Fatalf("41-char name must be rejected: %+v", out)
	}
}

func TestUIRecvHandshakeFailureDeduped(t *testing.T) {
	app, _ := newTestUIApp(t)
	for i := 0; i < 5; i++ {
		app.noteRecvHandshakeFailure("10.20.30.4", "Huawei", recvHandshakeErrText(bad("unsupported session (CODE=1)")))
		app.noteRecvHandshakeFailure("10.20.30.4", "Mate 70 Pro", recvHandshakeErrText(bad("unsupported session (CODE=1)")))
	}
	list := app.snapshotTransfers()
	if len(list) != 1 {
		t.Fatalf("repeated handshake failures from one host must collapse into one card, got %d: %+v", len(list), list)
	}
	got := list[0]
	if got.State != "failed" || got.Count != 0 || !strings.Contains(got.Message, "不兼容") || got.PeerName != "Mate 70 Pro" {
		t.Fatalf("unexpected placeholder card: %+v", got)
	}
	app.noteRecvHandshakeFailure("10.20.30.5", "MatePad Pro 11", "对方没有完成握手（等待超时）")
	if n := len(app.snapshotTransfers()); n != 2 {
		t.Fatalf("a second host should get its own card, got %d", n)
	}
}

func TestRecvHandshakeErrText(t *testing.T) {
	cases := map[string]string{
		"unsupported session (module=9)": "不兼容",
		"i/o timeout":                    "超时",
		"EOF":                            "断开",
	}
	for in, want := range cases {
		if got := recvHandshakeErrText(errors.New(in)); !strings.Contains(got, want) {
			t.Fatalf("recvHandshakeErrText(%q) = %q, want substring %q", in, got, want)
		}
	}
	if got := recvHandshakeErrText(errors.New("boom")); !strings.Contains(got, "boom") {
		t.Fatalf("unknown error should be kept: %q", got)
	}
}

func TestHSAcceptRejectsForeignOpening(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	me, err := generateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	opened := make(chan struct{})
	go func() {
		payload := []byte(`{"CODE":1,"DST_BUS_NAME":"OtherBus"}` + "\x00")
		_, _ = client.Write(newHeader(8, 0).pack(payload))
		close(opened)
		time.Sleep(300 * time.Millisecond)
	}()
	_, _, err = hsAccept(server, me)
	if err == nil || !strings.Contains(err.Error(), "unsupported session (CODE=1)") {
		t.Fatalf("expected descriptive rejection, got %v", err)
	}
	<-opened
	data, e := os.ReadFile(diagLogPath())
	if e != nil {
		t.Fatalf("diagnostic log missing: %v", e)
	}
	log := string(data)
	if !strings.Contains(log, "OtherBus") || !strings.Contains(log, "module=8") || !strings.Contains(log, "from=") {
		t.Fatalf("diagnostic log lacks opening frame details: %s", log)
	}
}

func TestUIScanSwitch(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	app, srv := newTestUIApp(t)
	post := func(body string) map[string]any {
		t.Helper()
		resp, err := http.Post(srv.URL+"/api/scan", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if !app.scanEnabled() || app.statePayload()["scanEnabled"] != true {
		t.Fatalf("scan should default to on")
	}
	// 缺参数必须报错
	if out := post(`{}`); out["ok"] == true {
		t.Fatalf("missing on must fail: %+v", out)
	}
	// 先塞一台设备与一条 SMB 记录，关闭扫描后都要清空
	app.mergePeers([]*peer{{Host: "10.20.30.50", Port: 40001, Name: "Mate 70", Mode: 10}})
	app.smbMu.Lock()
	app.smbSeen["10.20.30.60"] = time.Now().UnixMilli()
	app.smbMu.Unlock()
	if len(app.snapshotDevices()) != 2 {
		t.Fatalf("expected 2 devices before switching scan off: %+v", app.snapshotDevices())
	}
	out := post(`{"on":false}`)
	if out["ok"] != true || out["scanEnabled"] != false {
		t.Fatalf("scan off failed: %+v", out)
	}
	if app.scanEnabled() || app.statePayload()["scanEnabled"] != false {
		t.Fatalf("state should report scanEnabled=false")
	}
	if n := len(app.snapshotDevices()); n != 0 {
		t.Fatalf("devices must be cleared when scan is off, got %d", n)
	}
	if app.mergePeers([]*peer{{Host: "10.20.30.51", Port: 40002, Name: "Late", Mode: 10}}) {
		t.Fatalf("mergePeers must be ignored while scan is off")
	}
	if !loadConfig().ScanOff {
		t.Fatalf("scan-off setting not persisted: %+v", loadConfig())
	}
	// 重新打开
	out = post(`{"on":true}`)
	if out["ok"] != true || out["scanEnabled"] != true || !app.scanEnabled() {
		t.Fatalf("scan on failed: %+v", out)
	}
	if loadConfig().ScanOff {
		t.Fatalf("scan-on setting not persisted: %+v", loadConfig())
	}
	if !app.mergePeers([]*peer{{Host: "10.20.30.52", Port: 40003, Name: "Mate 80", Mode: 10}}) {
		t.Fatalf("mergePeers should work again after scan is back on")
	}
	// 新实例读取持久化的开关（ScanOff=true → 关闭）
	if err := saveConfig(appConfig{ScanOff: true}); err != nil {
		t.Fatal(err)
	}
	app2 := newUIApp(commonFlags{name: "TEST-PC"}, app.lan, &Identity{}, t.TempDir(), t.TempDir(), 0)
	if app2.scanEnabled() {
		t.Fatalf("new instance should honour persisted scanOff")
	}
}

// 网页互传 / 闪传联盟入口与面板应真实存在于页面中（不再是“明日”占位）。
func TestUIPhase8EntriesAndPanels(t *testing.T) {
	app, srv := newTestUIApp(t)
	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	resp.Body.Close()
	html := buf.String()
	for _, want := range []string{
		`id="entryWebShare"`, `id="entryLocalSend"`,
		`id="webModal"`, `id="webQr"`, `id="webSwitch"`, `id="webUrl"`, `id="webCopy"`,
		`id="lsModal"`, `id="lsSwitch"`, `id="lsList"`, `id="lsScanBtn"`, `id="lsFp"`,
		`id="webFabBadge"`, `id="lsFabBadge"`,
		"闪传联盟 · LocalSend", "openWebModal", "toggleWebShare", "toggleLocalSend",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.html is missing %q", want)
		}
	}
	if strings.Contains(html, "明日") || strings.Contains(html, "data-soon") || strings.Contains(html, "功能将在明天接入") {
		t.Fatal("placeholder '明日' text should be gone after phase 8")
	}
	if strings.Count(html, `id="viewLan"`) != 1 || strings.Count(html, `id="viewSmb"`) != 1 {
		t.Fatal("view sections duplicated or broken")
	}
	st := app.statePayload()
	if st["webshare"] == nil || st["localsend"] == nil {
		t.Fatalf("state payload missing webshare/localsend: %v", st)
	}
}

// 设置里的“网络网卡”切换：校验、持久化到 config，重启后 resolveLAN 采用保存的网卡。
func TestUILANInterfaceSetting(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	app, srv := newTestUIApp(t)
	post := func(body string) map[string]any {
		t.Helper()
		resp, err := http.Post(srv.URL+"/api/settings", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	payload := app.settingsPayload()
	if payload["lanAddress"] != "10.20.30.39" || payload["lanName"] != "test" {
		t.Fatalf("settingsPayload lan fields: %+v", payload)
	}
	if _, ok := payload["lanList"].([]map[string]any); !ok {
		t.Fatalf("lanList missing from settings payload: %+v", payload)
	}
	if out := post(`{"lanAddress":"203.0.113.9"}`); out["ok"] == true {
		t.Fatalf("offline lan address must be rejected: %+v", out)
	}
	var picked *lanInfo
	for _, l := range listLANs() {
		if l.Address != app.lan.Address {
			picked = l
			break
		}
	}
	if picked == nil {
		t.Skip("no second online LAN interface to switch to")
	}
	out := post(`{"lanAddress":"` + picked.Address + `"}`)
	if out["ok"] != true || out["restartNeeded"] != true {
		t.Fatalf("switching lan should require restart: %+v", out)
	}
	if cfg := loadConfig(); cfg.LANAddress != picked.Address {
		t.Fatalf("lanAddress not persisted: %+v", cfg)
	}
	if app.lan.Address == picked.Address {
		t.Fatal("running interface must not change before restart")
	}
	if lan, err := (&commonFlags{}).resolveLAN(); err != nil || lan.Address != picked.Address {
		t.Fatalf("resolveLAN after save = %+v, %v", lan, err)
	}
	if out := post(`{"lanAddress":""}`); out["ok"] != true {
		t.Fatalf("reset to auto failed: %+v", out)
	}
	if cfg := loadConfig(); cfg.LANAddress != "" {
		t.Fatalf("lanAddress should be cleared: %+v", cfg)
	}
}

// 主界面右上角的本机胶囊应可直接编辑名称，复用 /api/settings 并支持恢复默认。
func TestHostChipQuickRenameUI(t *testing.T) {
	app, srv := newTestUIApp(t)
	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	resp.Body.Close()
	html := buf.String()
	for _, want := range []string{
		`<button type="button" class="host-chip" id="hostChip"`,
		`class="host-edit-ic"`,
		`<div class="host-pop hidden" id="hostPop"`,
		`id="hostNameInput"`, `id="hostNameSave"`, `id="hostNameReset"`, `id="hostNameCancel"`,
		`function openHostNameEditor()`, `function saveHostName(reset)`, `initHostNameEditor();`,
		`post('/api/settings', { deviceName: name })`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.html is missing quick rename hook %q", want)
		}
	}
	out := map[string]any{}
	for _, body := range []string{`{"deviceName":"书房主机"}`, `{"deviceName":""}`} {
		r, err := http.Post(srv.URL+"/api/settings", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		err = json.NewDecoder(r.Body).Decode(&out)
		r.Body.Close()
		if err != nil || out["ok"] != true {
			t.Fatalf("settings POST %s failed: %v %+v", body, err, out)
		}
		if body == `{"deviceName":"书房主机"}` {
			if app.localName() != "书房主机" || app.settingsPayload()["deviceName"] != "书房主机" {
				t.Fatalf("rename via settings API not applied: %+v", app.settingsPayload())
			}
		} else if app.localName() != defaultName() {
			t.Fatalf("empty deviceName should restore default, got %q", app.localName())
		}
	}
}

// 重新扫描按钮应位于雷达头部扫描开关旁，电源按钮已与窗口关闭合并；
// 关闭行为首启提示与「下次不再提醒」通过 /api/settings closeAction 持久化。
func TestCloseBehaviorAndRescanPlacementUI(t *testing.T) {
	app, srv := newTestUIApp(t)
	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	resp.Body.Close()
	html := buf.String()
	scanWrap := strings.Index(html, `id="scanToggleWrap"`)
	rescan := strings.Index(html, `class="rescan-btn" id="btnScan"`)
	scanChip := strings.Index(html, `id="scanChip"`)
	if scanWrap < 0 || rescan < 0 || scanChip < 0 || !(scanWrap < rescan && rescan < scanChip) {
		t.Fatalf("rescan button should sit between scan toggle and scan status chip: wrap=%d rescan=%d chip=%d", scanWrap, rescan, scanChip)
	}
	for _, banned := range []string{`id="btnQuit"`, `id="quitConfirm"`} {
		if strings.Contains(html, banned) {
			t.Fatalf("index.html should no longer contain standalone %s", banned)
		}
	}
	for _, want := range []string{
		`<div class="modal-backdrop hidden" id="closeModal">`,
		`data-close-act="tray"`, `data-close-act="quit"`,
		`id="closeRemember"`, `id="closeConfirm"`,
		`id="closeModes"`, `data-close-mode="ask"`, `data-close-mode="tray"`, `data-close-mode="quit"`,
		`function requestCloseWindow()`, `function confirmCloseChoice()`, `function renderCloseMode()`,
		`$('#winClose').addEventListener('click', requestCloseWindow);`,
		`post('/api/settings', { closeAction: act })`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.html is missing close-behavior hook %q", want)
		}
	}

	post := func(body string) map[string]any {
		t.Helper()
		r, err := http.Post(srv.URL+"/api/settings", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(r.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := app.settingsPayload()["closeAction"]; got != "" {
		t.Fatalf("default closeAction should be empty (ask every time), got %v", got)
	}
	if out := post(`{"closeAction":"tray"}`); out["ok"] != true {
		t.Fatalf("closeAction tray failed: %+v", out)
	}
	if loadConfig().CloseAction != "tray" || app.settingsPayload()["closeAction"] != "tray" {
		t.Fatalf("tray not persisted: cfg=%+v payload=%+v", loadConfig(), app.settingsPayload())
	}
	if out := post(`{"closeAction":"quit"}`); out["ok"] != true {
		t.Fatalf("closeAction quit failed: %+v", out)
	}
	if loadConfig().CloseAction != "quit" {
		t.Fatalf("quit not persisted: %+v", loadConfig())
	}
	if out := post(`{"closeAction":"sleep"}`); out["ok"] == true {
		t.Fatalf("invalid closeAction must be rejected: %+v", out)
	}
	if loadConfig().CloseAction != "quit" {
		t.Fatalf("invalid closeAction must not overwrite saved value: %+v", loadConfig())
	}
	if out := post(`{"closeAction":""}`); out["ok"] != true {
		t.Fatalf("reset closeAction failed: %+v", out)
	}
	if loadConfig().CloseAction != "" || app.settingsPayload()["closeAction"] != "" {
		t.Fatalf("closeAction reset failed: cfg=%+v payload=%+v", loadConfig(), app.settingsPayload())
	}
}
