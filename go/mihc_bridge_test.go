package main

import (
	"bufio"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeMiHCIPC struct {
	t      *testing.T
	token  string
	ln     net.Listener
	mu     sync.Mutex
	conn   net.Conn
	cmds   chan string
	authCh chan map[string]any
}

func (f *fakeMiHCIPC) proof(prefix, cn, sn string) string {
	m := hmac.New(sha256.New, []byte(f.token))
	m.Write([]byte(prefix + ":" + cn + ":" + sn))
	return hex.EncodeToString(m.Sum(nil))
}

func (f *fakeMiHCIPC) sendLine(v any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, _ := json.Marshal(v)
	_, _ = f.conn.Write(append(data, '\n'))
}

func (f *fakeMiHCIPC) start() {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		f.t.Fatalf("listen: %v", err)
	}
	f.ln = ln
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		f.mu.Lock()
		f.conn = conn
		f.mu.Unlock()
		br := bufio.NewReader(conn)
		line, err := readIPCLine(br, mihcMaxIPCLine)
		if err != nil {
			return
		}
		var init map[string]any
		_ = json.Unmarshal(line, &init)
		cn, _ := init["client_nonce"].(string)
		sn := "0123456789abcdef0123456789abcdef"
		_ = writeIPCLine(conn, map[string]any{
			"server_nonce": sn,
			"server_proof": f.proof("srv", cn, sn),
		})
		line, err = readIPCLine(br, mihcMaxIPCLine)
		if err != nil {
			return
		}
		var auth map[string]any
		_ = json.Unmarshal(line, &auth)
		f.authCh <- auth
		if auth["client_proof"] != f.proof("cli", cn, sn) {
			return
		}
		_, _ = conn.Write([]byte("{\"ok\":true}\n"))
		f.sendLine(map[string]any{"AccountUpdated": nil})
		f.sendLine(map[string]any{"DevicesUpdated": []map[string]any{{
			"local_ip": "192.168.1.2", "ip": "192.168.1.50", "port": 34886,
			"name": "Xiaomi 15", "device_type": 1, "instance": "mihc-demo._lyra-mdns._udp.local.",
		}}})
		f.sendLine(map[string]any{"SessionState": "后台服务运行中，正在监听局域网设备…"})
		for {
			line, err := readIPCLine(br, mihcMaxIPCLine)
			if err != nil {
				return
			}
			f.cmds <- string(line)
		}
	}()
}

func (f *fakeMiHCIPC) waitConn() {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		c := f.conn
		f.mu.Unlock()
		if c != nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	f.t.Fatal("fake IPC 未建立连接")
}

func TestMiHCDeviceKindMapping(t *testing.T) {
	cases := []struct {
		dt   int
		name string
		want string
	}{
		{1, "Xiaomi 15", "phone"},
		{1, "Xiaomi Pad 7", "phone"}, // 官方 device_type 优先，不被名称误导
		{2, "Xiaomi Pad 7", "tablet"},
		{2, "23073RPBFC", "tablet"}, // 无 Pad 字样的平板型号仍按 device_type 判定
		{3, "Redmi MAX 86", "tv"},
		{4, "DESKTOP-ABC", "computer"},
		{21, "Linux Workstation", "computer"},
		{0, "RedmiBook Pro 16", "computer"},
		{0, "Xiaomi Book Air", "computer"},
		{0, "Xiaomi TV Box", "tv"},
		{0, "Redmi Pad Pro", "tablet"},
		{0, "Xiaomi 14", "phone"},
		{0, "未知设备", "device"},
	}
	for _, c := range cases {
		if got := mihcDeviceKind(c.dt, c.name); got != c.want {
			t.Errorf("mihcDeviceKind(%d,%q)=%q want %q", c.dt, c.name, got, c.want)
		}
	}
}

func TestMiHCBridgeHandshakeEventsAndSend(t *testing.T) {
	fake := &fakeMiHCIPC{token: "unit-test-token-0123456789abcdef", cmds: make(chan string, 16), authCh: make(chan map[string]any, 1)}
	fake.start()
	defer fake.ln.Close()
	endpointFile := filepath.Join(t.TempDir(), "daemon.ipc")
	epData, _ := json.Marshal(map[string]any{"port": fake.ln.Addr().(*net.TCPAddr).Port, "token": fake.token, "version": "2.7.0", "pid": os.Getpid()})
	if err := os.WriteFile(endpointFile, epData, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LUMFERRY_MIHC_ENDPOINT", endpointFile)
	t.Setenv("LUMFERRY_MIHC_NO_SPAWN", "1")
	t.Setenv("LOCALAPPDATA", t.TempDir())
	// 真实 daemon 的初始快照不包含 ConfigUpdated；这里模拟磁盘上已存在的上游配置作为合并基线。
	diskCfgPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(diskCfgPath, []byte(`{
		"device_name":"OLD-HOST","receive_dir":"C:\\old-dir","auto_start":true,
		"show_tray_icon":true,"clipboard_sync_enabled":true,"high_speed_transfer":true,
		"setup_completed":false,"auto_accept_incoming":true,"show_transfer_popup":true,"show_clipboard_popup":true,
		"auto_open_folder_on_receive":true,"show_shell_menu":true
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LUMFERRY_MIHC_CONFIG", diskCfgPath)
	if err := setMiHCPluginEnabled(true); err != nil {
		t.Fatalf("启用插件配置失败: %v", err)
	}

	b := &mihcBridge{}
	b.SetDesired("Lumferry-Test", `D:\recv-test`)
	b.EnsureStarted()
	if err := b.waitConnected(3 * time.Second); err != nil {
		t.Fatalf("桥接未连接: %v", err)
	}
	auth := <-fake.authCh
	if auth["op"] != "hello_auth" || auth["show_only"] != false || auth["open_send"] != false {
		t.Fatalf("认证消息异常: %+v", auth)
	}
	// RefreshDevices 是连接建立后的第一帧。
	if got := <-fake.cmds; got != `"RefreshDevices"` {
		t.Fatalf("首帧应为 RefreshDevices，得到 %s", got)
	}
	// 即使 daemon 的初始事件里没有 ConfigUpdated，连接建立后也必须立即主动下发 UpdateConfig：
	// 把光埠快传的设备名/接收目录同步过去，强制关闭独立自启/托盘/弹窗/右键菜单，并保留其它已有设置。
	var updateRaw string
	select {
	case updateRaw = <-fake.cmds:
	case <-time.After(2 * time.Second):
		t.Fatal("未收到 UpdateConfig 同步命令")
	}
	var updateCmd struct {
		UpdateConfig map[string]any `json:"UpdateConfig"`
	}
	if err := json.Unmarshal([]byte(updateRaw), &updateCmd); err != nil || updateCmd.UpdateConfig == nil {
		t.Fatalf("应收到 UpdateConfig 命令，得到 %s", updateRaw)
	}
	uc := updateCmd.UpdateConfig
	checks := map[string]any{
		"device_name":                 "Lumferry-Test",
		"receive_dir":                 `D:\recv-test`,
		"auto_start":                  false,
		"auto_accept_incoming":        false,
		"show_tray_icon":              false,
		"setup_completed":             true,
		"show_transfer_popup":         false,
		"show_clipboard_popup":        false,
		"auto_open_folder_on_receive": false,
		"show_shell_menu":             false,
		"clipboard_sync_enabled":      true,
		"high_speed_transfer":         true,
	}
	for k, want := range checks {
		if got, ok := uc[k]; !ok || got != want {
			t.Errorf("同步配置 %s=%v，期望 %v（完整命令 %s）", k, got, want, updateRaw)
		}
	}
	// 引擎回包（即使路径被规范化）不应触发重复 UpdateConfig 死循环。
	fake.sendLine(map[string]any{"ConfigUpdated": map[string]any{
		"device_name": "Lumferry-Test", "receive_dir": `D:\recv-test\`, "auto_start": false,
		"show_tray_icon": false, "auto_accept_incoming": false, "clipboard_sync_enabled": true, "high_speed_transfer": true, "setup_completed": true,
		"show_transfer_popup": false, "show_clipboard_popup": false,
		"auto_open_folder_on_receive": false, "show_shell_menu": false,
	}})
	select {
	case extra := <-fake.cmds:
		t.Fatalf("配置回包不应触发重复同步，收到 %s", extra)
	case <-time.After(300 * time.Millisecond):
	}
	// 用户之后在光埠快传修改设备名/接收目录时，以回包完整配置为基线再同步，其它设置不丢失。
	b.SetDesired("Lumferry-Renamed", `D:\recv-new`)
	var renameRaw string
	select {
	case renameRaw = <-fake.cmds:
	case <-time.After(2 * time.Second):
		t.Fatal("修改设备名/接收目录后未收到 UpdateConfig")
	}
	var renameCmd struct {
		UpdateConfig map[string]any `json:"UpdateConfig"`
	}
	if err := json.Unmarshal([]byte(renameRaw), &renameCmd); err != nil || renameCmd.UpdateConfig == nil {
		t.Fatalf("应收到 UpdateConfig 命令，得到 %s", renameRaw)
	}
	for k, want := range map[string]any{
		"device_name": "Lumferry-Renamed", "receive_dir": `D:\recv-new`,
		"clipboard_sync_enabled": true, "high_speed_transfer": true, "auto_start": false,
	} {
		if got, ok := renameCmd.UpdateConfig[k]; !ok || got != want {
			t.Errorf("改名同步配置 %s=%v，期望 %v（完整命令 %s）", k, got, want, renameRaw)
		}
	}
	// 等初始事件全部被处理。
	deadline := time.Now().Add(2 * time.Second)
	var snap map[string]any
	for time.Now().Before(deadline) {
		snap = b.Snapshot()
		if len(snap["devices"].([]mihcDevice)) == 1 && snap["sessionState"] != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	devs := snap["devices"].([]mihcDevice)
	if len(devs) != 1 || devs[0].Name != "Xiaomi 15" || devs[0].Kind != "phone" || devs[0].IP != "192.168.1.50" {
		t.Fatalf("设备事件解析异常: %+v", devs)
	}
	if snap["loggedIn"] != false {
		t.Fatalf("初始应为未登录: %+v", snap)
	}

	tmp := filepath.Join(t.TempDir(), "hello.txt")
	_ = os.WriteFile(tmp, []byte("hi"), 0o600)
	if err := b.SendFiles(devs[0].ID, []string{tmp}); err != errMiHCLoginRequired {
		t.Fatalf("未登录发送应返回 needLogin，得到 %v", err)
	}

	fake.sendLine(map[string]any{"AccountUpdated": map[string]any{"id": "acc", "user_id": "10001", "label": "测试小米账号", "profile": "Pc"}})
	for time.Now().Before(deadline) {
		if b.Snapshot()["loggedIn"] == true {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if b.Snapshot()["account"] != "测试小米账号" {
		t.Fatalf("账号事件解析异常: %+v", b.Snapshot()["account"])
	}

	if err := b.SendFiles(devs[0].ID, []string{tmp}); err != nil {
		t.Fatalf("发送命令失败: %v", err)
	}
	got := <-fake.cmds
	var cmd map[string]json.RawMessage
	if err := json.Unmarshal([]byte(got), &cmd); err != nil {
		t.Fatalf("发送命令不是合法 JSON: %v / %s", err, got)
	}
	var sendArgs []json.RawMessage
	if err := json.Unmarshal(cmd["SendFiles"], &sendArgs); err != nil || len(sendArgs) != 2 {
		t.Fatalf("SendFiles 命令结构异常: %s", got)
	}
	var back struct {
		IP       string `json:"ip"`
		Name     string `json:"name"`
		Instance string `json:"instance"`
	}
	_ = json.Unmarshal(sendArgs[0], &back)
	if back.IP != "192.168.1.50" || back.Name != "Xiaomi 15" || back.Instance != "mihc-demo._lyra-mdns._udp.local." {
		t.Fatalf("SendFiles 设备对象未原样转发: %s", sendArgs[0])
	}
	var paths []string
	_ = json.Unmarshal(sendArgs[1], &paths)
	if len(paths) != 1 || paths[0] != filepath.Clean(tmp) {
		t.Fatalf("SendFiles 路径异常: %+v", paths)
	}

	// 扫码登录：StartQrLogin 命令 + QrReady 事件 → data URL。
	if err := b.StartQR(); err != nil {
		t.Fatalf("StartQR 失败: %v", err)
	}
	if got := <-fake.cmds; got != `"StartQrLogin"` {
		t.Fatalf("应发送 StartQrLogin，得到 %s", got)
	}
	png := make([]int, 64)
	for i := range png {
		png[i] = i
	}
	fake.sendLine(map[string]any{"QrReady": map[string]any{"png_bytes": png}})
	for time.Now().Before(deadline) {
		q := b.Snapshot()["qr"].(map[string]any)
		if strings.HasPrefix(q["image"].(string), "data:image/png;base64,") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if q := b.Snapshot()["qr"].(map[string]any); !strings.HasPrefix(q["image"].(string), "data:image/png;base64,") || q["active"] != true {
		t.Fatalf("二维码事件未转为图片: %+v", q)
	}

	// 投屏命令 + MirrorUnavailable 事件。
	if err := b.StartMirror(devs[0].ID); err != nil {
		t.Fatalf("StartMirror 失败: %v", err)
	}
	if got := <-fake.cmds; !strings.Contains(got, `"StartMirror"`) || !strings.Contains(got, `"Xiaomi 15"`) {
		t.Fatalf("StartMirror 命令异常: %s", got)
	}
	fake.sendLine(map[string]any{"MirrorUnavailable": "妙享桌面模块未安装"})
	for time.Now().Before(deadline) {
		m := b.Snapshot()["mirror"].(map[string]any)
		if m["error"] == "妙享桌面模块未安装" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if m := b.Snapshot()["mirror"].(map[string]any); m["error"] != "妙享桌面模块未安装" {
		t.Fatalf("投屏错误事件解析异常: %+v", m)
	}

	// 传输进度事件。
	fake.sendLine(map[string]any{"TransferUpdated": map[string]any{
		"direction": "发送 → Xiaomi 15", "filename": "hello.txt", "transferred": 50,
		"total": 100, "status": "正在传输 (1/1)", "done": false, "failed": false,
		"speed_bps": 1024, "show_popup": true, "show_speed": true, "show_size": true,
	}})
	for time.Now().Before(deadline) {
		if b.Snapshot()["transfer"] != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	tr, ok := b.Snapshot()["transfer"].(*mihcTransfer)
	if !ok || tr == nil || tr.Transferred != 50 || tr.Total != 100 || tr.SpeedBPS != 1024 || tr.Status != "正在传输 (1/1)" {
		t.Fatalf("传输事件解析异常: %+v", tr)
	}
}

func TestMiHCPluginDisabledByDefault(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Setenv("LUMFERRY_MIHC_ENDPOINT", filepath.Join(t.TempDir(), "missing.ipc"))
	t.Setenv("LUMFERRY_MIHC_NO_SPAWN", "1")
	b := &mihcBridge{}
	snap := b.Snapshot()
	if snap["pluginEnabled"] != false {
		t.Fatalf("插件默认应为关闭: %+v", snap["pluginEnabled"])
	}
	if err := b.StartQR(); !errors.Is(err, errMiHCPluginOff) {
		t.Fatalf("未启用时扫码应返回插件未启用，得到 %v", err)
	}
	if err := b.SendFiles("dev", []string{"x"}); !errors.Is(err, errMiHCPluginOff) {
		t.Fatalf("未启用时发送应返回插件未启用，得到 %v", err)
	}
	if err := b.StartMirror("dev"); !errors.Is(err, errMiHCPluginOff) {
		t.Fatalf("未启用时投屏应返回插件未启用，得到 %v", err)
	}
	if err := b.RefreshDevices(); !errors.Is(err, errMiHCPluginOff) {
		t.Fatalf("未启用时刷新应返回插件未启用，得到 %v", err)
	}
	if err := b.Logout(); !errors.Is(err, errMiHCPluginOff) {
		t.Fatalf("未启用时退出登录应返回插件未启用，得到 %v", err)
	}
	b.EnsureStarted()
	b.mu.Lock()
	started := b.started
	b.mu.Unlock()
	if started {
		t.Fatal("未启用插件时不应启动后台线程/引擎")
	}
	if err := setMiHCPluginEnabled(true); err != nil {
		t.Fatal(err)
	}
	if !miHCPluginEnabled() {
		t.Fatal("启用插件状态未持久化")
	}
	if err := setMiHCPluginEnabled(false); err != nil {
		t.Fatal(err)
	}
	if miHCPluginEnabled() {
		t.Fatal("停用插件状态未持久化")
	}
}

func TestMiHCBridgeReceiveOfferConfirm(t *testing.T) {
	fake := &fakeMiHCIPC{token: "unit-test-token-0123456789abcdef", cmds: make(chan string, 32), authCh: make(chan map[string]any, 1)}
	fake.start()
	defer fake.ln.Close()
	defer func() {
		fake.mu.Lock()
		if fake.conn != nil {
			_ = fake.conn.Close()
		}
		fake.mu.Unlock()
	}()
	endpointFile := filepath.Join(t.TempDir(), "daemon.ipc")
	epData, _ := json.Marshal(map[string]any{"port": fake.ln.Addr().(*net.TCPAddr).Port, "token": fake.token, "version": "2.7.0", "pid": os.Getpid()})
	if err := os.WriteFile(endpointFile, epData, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LUMFERRY_MIHC_ENDPOINT", endpointFile)
	t.Setenv("LUMFERRY_MIHC_NO_SPAWN", "1")
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Setenv("LUMFERRY_MIHC_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	if err := setMiHCPluginEnabled(true); err != nil {
		t.Fatalf("启用插件配置失败: %v", err)
	}
	defer func() { _ = setMiHCPluginEnabled(false) }()

	b := &mihcBridge{}
	b.SetDesired("Lumferry-Test", `D:\recv-test`)
	b.EnsureStarted()
	if err := b.waitConnected(3 * time.Second); err != nil {
		t.Fatalf("桥接未连接: %v", err)
	}
	// 消耗连接建立后的 RefreshDevices 与 UpdateConfig。
	seenRefresh, seenUpdate := false, false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && (!seenRefresh || !seenUpdate) {
		select {
		case raw := <-fake.cmds:
			if raw == `"RefreshDevices"` {
				seenRefresh = true
			} else if strings.Contains(raw, `"UpdateConfig"`) {
				seenUpdate = true
			}
		case <-time.After(40 * time.Millisecond):
		}
	}
	if !seenRefresh || !seenUpdate {
		t.Fatalf("连接初始化命令不完整: refresh=%v update=%v", seenRefresh, seenUpdate)
	}

	// 裁剪引擎转发小米设备来文件确认请求 → 桥接快照出现 receiveOffers。
	fake.sendLine(map[string]any{"ReceiveOffer": map[string]any{
		"id":        "offer-1",
		"peer_name": "Xiaomi 15",
		"files": []map[string]any{
			{"name": "photo.jpg", "size": 1234, "id": "f1", "hash": "h1", "mime_type": "image/jpeg"},
			{"name": "clip.mp4", "size": 5678, "id": "f2", "hash": "h2", "mime_type": "video/mp4"},
		},
	}})
	deadline = time.Now().Add(2 * time.Second)
	var offers []mihcReceiveOffer
	for time.Now().Before(deadline) {
		offers, _ = b.Snapshot()["receiveOffers"].([]mihcReceiveOffer)
		if len(offers) == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(offers) != 1 {
		t.Fatalf("未收到接收确认请求: %+v", offers)
	}
	o := offers[0]
	if o.ID != "offer-1" || o.PeerName != "Xiaomi 15" || o.Count != 2 || o.Total != 6912 || len(o.Files) != 2 || o.Files[0].Name != "photo.jpg" {
		t.Fatalf("接收确认请求解析异常: %+v", o)
	}
	if o.ExpiresAt <= time.Now().UnixMilli() {
		t.Fatalf("接收确认请求过期时间异常: %+v", o)
	}

	// 自有弹窗选择“接收” → 向引擎发送 RespondReceiveOffer { id, accept:true }，并移除队列项。
	if err := b.AnswerReceiveOffer("offer-1", true); err != nil {
		t.Fatalf("回传接收确认失败: %v", err)
	}
	var cmdRaw string
	select {
	case cmdRaw = <-fake.cmds:
	case <-time.After(2 * time.Second):
		t.Fatal("未收到 RespondReceiveOffer 命令")
	}
	var cmd struct {
		RespondReceiveOffer *struct {
			ID     string `json:"id"`
			Accept bool   `json:"accept"`
		} `json:"RespondReceiveOffer"`
	}
	if err := json.Unmarshal([]byte(cmdRaw), &cmd); err != nil || cmd.RespondReceiveOffer == nil {
		t.Fatalf("接收确认命令格式异常: %s err=%v", cmdRaw, err)
	}
	if cmd.RespondReceiveOffer.ID != "offer-1" || !cmd.RespondReceiveOffer.Accept {
		t.Fatalf("接收确认命令内容异常: %+v", cmd.RespondReceiveOffer)
	}
	if offers, _ := b.Snapshot()["receiveOffers"].([]mihcReceiveOffer); len(offers) != 0 {
		t.Fatalf("确认后应移除待确认请求: %+v", offers)
	}
	if err := b.AnswerReceiveOffer("  ", true); err == nil {
		t.Fatal("缺少请求 ID 时应报错")
	}
	// 用户拒绝/确认超时后，裁剪引擎会把接收任务的失败事件转发出来；桥接不应把它当作“接收失败”展示。
	fake.sendLine(map[string]any{"TransferUpdated": map[string]any{
		"direction":   "来自 Xiaomi 15",
		"status":      "incoming transfer declined by user or timed out",
		"done":        true,
		"failed":      true,
		"transferred": 0,
		"total":       0,
	}})
	deadline = time.Now().Add(2 * time.Second)
	for {
		if tr, ok := b.Snapshot()["transfer"]; !ok || tr == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("用户拒绝后的失败事件不应保留在传输快照中: %+v", b.Snapshot()["transfer"])
		}
		time.Sleep(20 * time.Millisecond)
	}
}
