// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func testFreePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func newTestDLNA(t *testing.T) (*uiApp, *dlnaService, string) {
	t.Helper()
	app, _ := newTestUIApp(t)
	d := app.dlna
	d.testPort = testFreePort(t)
	if err := d.start(); err != nil {
		t.Fatalf("dlna start: %v", err)
	}
	t.Cleanup(func() { d.stopForQuit() })
	return app, d, fmt.Sprintf("http://127.0.0.1:%d", d.port)
}

func soapCall(t *testing.T, base, urlPath, svc, action, args string) (int, string) {
	t.Helper()
	body := `<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body><u:` + action + ` xmlns:u="` + svc + `">` + args + `</u:` + action + `></s:Body></s:Envelope>`
	req, err := http.NewRequest(http.MethodPost, base+urlPath, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("SOAPAction", `"`+svc+"#"+action+`"`)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("SOAP %s: %v", action, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestDLNADeviceDescriptionAndProtocolInfo(t *testing.T) {
	_, _, base := newTestDLNA(t)

	resp, err := http.Get(base + "/dlna/desc.xml")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	desc := string(b)
	for _, want := range []string{
		"<deviceType>" + dlnaDeviceType + "</deviceType>",
		"<friendlyName>光埠快传 · Lumferry</friendlyName>",
		"<controlURL>/dlna/avt/control</controlURL>",
		"<controlURL>/dlna/rc/control</controlURL>",
		"<controlURL>/dlna/cms/control</controlURL>",
		"<dlna:X_DLNADOC>DMR-1.50</dlna:X_DLNADOC>",
	} {
		if !strings.Contains(desc, want) {
			t.Fatalf("desc.xml missing %q:\n%s", want, desc)
		}
	}

	code, out := soapCall(t, base, "/dlna/cms/control", dlnaCMS, "GetProtocolInfo", `<Source></Source><Sink></Sink>`)
	if code != 200 || !strings.Contains(out, "video/mp4") || !strings.Contains(out, "audio/mpeg") || !strings.Contains(out, "image/jpeg") {
		t.Fatalf("GetProtocolInfo code=%d out=%s", code, out)
	}
	code, out = soapCall(t, base, "/dlna/cms/control", dlnaCMS, "GetCurrentConnectionIDs", `<ConnectionIDs></ConnectionIDs>`)
	if code != 200 || !strings.Contains(out, "<ConnectionIDs>0</ConnectionIDs>") {
		t.Fatalf("GetCurrentConnectionIDs code=%d out=%s", code, out)
	}
}

func TestDLNAAVTransportLifecycle(t *testing.T) {
	app, d, base := newTestDLNA(t)

	// 1) 初始：没有媒体
	code, out := soapCall(t, base, "/dlna/avt/control", dlnaAVT, "GetTransportInfo", `<InstanceID>0</InstanceID>`)
	if code != 200 || !strings.Contains(out, "<CurrentTransportState>NO_MEDIA_PRESENT</CurrentTransportState>") {
		t.Fatalf("initial transport code=%d out=%s", code, out)
	}

	// 2) 手机投放一个视频：带 DIDL-Lite 元数据（标题、MIME、时长）
	didl := `<DIDL-Lite xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/"><item id="1" parentID="0" restricted="1"><dc:title>周末旅行.mp4</dc:title><upnp:class>object.item.videoItem</upnp:class><res protocolInfo="http-get:*:video/mp4:DLNA.ORG_PN=AVC_MP4_MP_SD_AAC_MULT5" duration="0:02:05.500">http://192.168.1.50/video/周末旅行.mp4</res></item></DIDL-Lite>`
	args := `<InstanceID>0</InstanceID><CurrentURI>http://192.168.1.50/video/%E5%91%A8%E6%9C%AB.mp4</CurrentURI><CurrentURIMetaData>` + xmlEsc(didl) + `</CurrentURIMetaData>`
	code, out = soapCall(t, base, "/dlna/avt/control", dlnaAVT, "SetAVTransportURI", args)
	if code != 200 || !strings.Contains(out, "SetAVTransportURIResponse") {
		t.Fatalf("SetAVTransportURI code=%d out=%s", code, out)
	}
	snap := d.info()
	if snap["title"] != "周末旅行.mp4" || snap["kind"] != "video" || snap["mime"] != "video/mp4" {
		t.Fatalf("after SetAVTransportURI snapshot = %#v", snap)
	}
	if dur, _ := snap["duration"].(float64); dur < 125 || dur > 126 {
		t.Fatalf("duration = %v, want 125.5", snap["duration"])
	}
	if snap["state"] != "stopped" {
		t.Fatalf("state after SetAVTransportURI = %v, want stopped", snap["state"])
	}

	// 3) Play → PLAYING，状态快照变为 playing 且进度在走
	code, out = soapCall(t, base, "/dlna/avt/control", dlnaAVT, "Play", `<InstanceID>0</InstanceID><Speed>1</Speed>`)
	if code != 200 {
		t.Fatalf("Play code=%d out=%s", code, out)
	}
	time.Sleep(80 * time.Millisecond)
	snap = d.info()
	if snap["state"] != "playing" {
		t.Fatalf("state after Play = %v", snap["state"])
	}
	if pos, _ := snap["position"].(float64); pos <= 0 {
		t.Fatalf("position did not advance: %v", snap["position"])
	}
	code, out = soapCall(t, base, "/dlna/avt/control", dlnaAVT, "GetTransportInfo", `<InstanceID>0</InstanceID>`)
	if code != 200 || !strings.Contains(out, "<CurrentTransportState>PLAYING</CurrentTransportState>") {
		t.Fatalf("GetTransportInfo playing code=%d out=%s", code, out)
	}

	// 4) Pause → PAUSED_PLAYBACK，进度冻结
	code, out = soapCall(t, base, "/dlna/avt/control", dlnaAVT, "Pause", `<InstanceID>0</InstanceID>`)
	if code != 200 {
		t.Fatalf("Pause code=%d out=%s", code, out)
	}
	code, out = soapCall(t, base, "/dlna/avt/control", dlnaAVT, "GetTransportInfo", `<InstanceID>0</InstanceID>`)
	if code != 200 || !strings.Contains(out, "<CurrentTransportState>PAUSED_PLAYBACK</CurrentTransportState>") {
		t.Fatalf("GetTransportInfo paused code=%d out=%s", code, out)
	}
	p1, _ := d.info()["position"].(float64)
	time.Sleep(40 * time.Millisecond)
	p2, _ := d.info()["position"].(float64)
	if p2-p1 > 0.01 {
		t.Fatalf("position moved while paused: %v → %v", p1, p2)
	}

	// 5) Seek 到 30 秒，GetPositionInfo 返回 0:00:30
	code, out = soapCall(t, base, "/dlna/avt/control", dlnaAVT, "Seek", `<InstanceID>0</InstanceID><Unit>REL_TIME</Unit><Target>0:00:30</Target>`)
	if code != 200 {
		t.Fatalf("Seek code=%d out=%s", code, out)
	}
	code, out = soapCall(t, base, "/dlna/avt/control", dlnaAVT, "GetPositionInfo", `<InstanceID>0</InstanceID>`)
	if code != 200 || !strings.Contains(out, "<RelTime>0:00:30</RelTime>") || !strings.Contains(out, "<TrackDuration>0:02:06</TrackDuration>") {
		t.Fatalf("GetPositionInfo code=%d out=%s", code, out)
	}
	if seq, _ := d.info()["seekSeq"].(int64); seq == 0 {
		t.Fatalf("seekSeq not bumped: %#v", d.info())
	}

	// 6) GetMediaInfo 返回标题元数据
	code, out = soapCall(t, base, "/dlna/avt/control", dlnaAVT, "GetMediaInfo", `<InstanceID>0</InstanceID>`)
	if code != 200 || !strings.Contains(out, "AVTransportURI") && !strings.Contains(out, "周末旅行") {
		t.Fatalf("GetMediaInfo code=%d out=%s", code, out)
	}

	// 7) Stop → NO_MEDIA_PRESENT，界面回到空状态
	code, out = soapCall(t, base, "/dlna/avt/control", dlnaAVT, "Stop", `<InstanceID>0</InstanceID>`)
	if code != 200 {
		t.Fatalf("Stop code=%d out=%s", code, out)
	}
	code, out = soapCall(t, base, "/dlna/avt/control", dlnaAVT, "GetTransportInfo", `<InstanceID>0</InstanceID>`)
	if code != 200 || !strings.Contains(out, "<CurrentTransportState>NO_MEDIA_PRESENT</CurrentTransportState>") {
		t.Fatalf("GetTransportInfo stopped code=%d out=%s", code, out)
	}
	if uri, _ := d.info()["uri"].(string); uri != "" {
		t.Fatalf("uri after Stop = %q", uri)
	}

	// 8) 非法 URI 返回 UPnP 714 错误
	code, out = soapCall(t, base, "/dlna/avt/control", dlnaAVT, "SetAVTransportURI", `<InstanceID>0</InstanceID><CurrentURI>file:///etc/passwd</CurrentURI><CurrentURIMetaData></CurrentURIMetaData>`)
	if code != 500 || !strings.Contains(out, "<errorCode>714</errorCode>") {
		t.Fatalf("bad URI code=%d out=%s", code, out)
	}
	// 9) 未知动作返回 401
	code, out = soapCall(t, base, "/dlna/avt/control", dlnaAVT, "Frobnicate", `<InstanceID>0</InstanceID>`)
	if code != 500 || !strings.Contains(out, "<errorCode>401</errorCode>") {
		t.Fatalf("unknown action code=%d out=%s", code, out)
	}
	_ = app
}

func TestDLNARenderingControlAndLocalControl(t *testing.T) {
	_, d, base := newTestDLNA(t)

	code, out := soapCall(t, base, "/dlna/rc/control", dlnaRCS, "SetVolume", `<InstanceID>0</InstanceID><Channel>Master</Channel><DesiredVolume>35</DesiredVolume>`)
	if code != 200 {
		t.Fatalf("SetVolume code=%d out=%s", code, out)
	}
	code, out = soapCall(t, base, "/dlna/rc/control", dlnaRCS, "GetVolume", `<InstanceID>0</InstanceID><Channel>Master</Channel>`)
	if code != 200 || !strings.Contains(out, "<CurrentVolume>35</CurrentVolume>") {
		t.Fatalf("GetVolume code=%d out=%s", code, out)
	}
	if _, out = soapCall(t, base, "/dlna/rc/control", dlnaRCS, "SetMute", `<InstanceID>0</InstanceID><Channel>Master</Channel><DesiredMute>1</DesiredMute>`); !strings.Contains(out, "SetMuteResponse") {
		t.Fatalf("SetMute out=%s", out)
	}
	code, out = soapCall(t, base, "/dlna/rc/control", dlnaRCS, "GetMute", `<InstanceID>0</InstanceID><Channel>Master</Channel>`)
	if code != 200 || !strings.Contains(out, "<CurrentMute>1</CurrentMute>") {
		t.Fatalf("GetMute code=%d out=%s", code, out)
	}

	// 手机端已经放下媒体，本机界面按钮：暂停 / 继续 / 音量 / 停止
	_, _ = soapCall(t, base, "/dlna/avt/control", dlnaAVT, "SetAVTransportURI", `<InstanceID>0</InstanceID><CurrentURI>http://192.168.1.50/a.mp3</CurrentURI><CurrentURIMetaData></CurrentURIMetaData>`)
	_, _ = soapCall(t, base, "/dlna/avt/control", dlnaAVT, "Play", `<InstanceID>0</InstanceID><Speed>1</Speed>`)
	if err := d.localControl("pause", 0); err != nil {
		t.Fatal(err)
	}
	if got := d.info()["state"]; got != "paused" {
		t.Fatalf("local pause state = %v", got)
	}
	if err := d.localControl("play", 0); err != nil {
		t.Fatal(err)
	}
	if got := d.info()["state"]; got != "playing" {
		t.Fatalf("local play state = %v", got)
	}
	if err := d.localControl("volume", 42); err != nil {
		t.Fatal(err)
	}
	if got := d.info()["volume"]; got != 42 {
		t.Fatalf("local volume = %v", got)
	}
	// 本机进度回写
	pos := 12.0
	dur := 100.0
	d.localSync(&pos, &dur, "", nil)
	code, out = soapCall(t, base, "/dlna/avt/control", dlnaAVT, "GetPositionInfo", `<InstanceID>0</InstanceID>`)
	if code != 200 || !strings.Contains(out, "<RelTime>0:00:12</RelTime>") || !strings.Contains(out, "<TrackDuration>0:01:40</TrackDuration>") {
		t.Fatalf("GetPositionInfo after local sync code=%d out=%s", code, out)
	}
	if err := d.localControl("stop", 0); err != nil {
		t.Fatal(err)
	}
	if got := d.info()["state"]; got != "stopped" {
		t.Fatalf("local stop state = %v", got)
	}
}

func TestDLNAParseDIDLAndHelpers(t *testing.T) {
	raw := `<DIDL-Lite xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/"><item id="1"><dc:title>晴天 &amp; 海边</dc:title><dc:creator>测试歌手</dc:creator><upnp:album>测试专辑</upnp:album><upnp:class>object.item.audioItem.musicTrack</upnp:class><res protocolInfo="http-get:*:audio/mpeg:DLNA.ORG_PN=MP3" duration="0:04:29.000">http://192.168.1.5/晴天.mp3</res></item></DIDL-Lite>`
	md := parseDIDLMetadata(raw)
	if md.Title != "晴天 & 海边" || md.Artist != "测试歌手" || md.Album != "测试专辑" || md.Mime != "audio/mpeg" || md.Class == "" {
		t.Fatalf("parsed = %+v", md)
	}
	if md.Duration < 268.9 || md.Duration > 269.1 {
		t.Fatalf("duration = %v, want 269", md.Duration)
	}
	if got := dlnaKindFor(normalizeDLNAMime(md.Mime, ""), "", md.Class); got != "audio" {
		t.Fatalf("kind = %q, want audio", got)
	}
	for _, tc := range []struct {
		uri, mime, wantKind, wantMime string
	}{
		{"http://x/a.mp4", "", "video", "video/mp4"},
		{"http://x/a.JPG?x=1", "application/octet-stream", "image", "image/jpeg"},
		{"http://x/stream?id=1", "video/mp4", "video", "video/mp4"},
	} {
		m := normalizeDLNAMime(tc.mime, tc.uri)
		if m != tc.wantMime || dlnaKindFor(m, tc.uri, "") != tc.wantKind {
			t.Fatalf("%s: mime=%q kind=%q", tc.uri, m, dlnaKindFor(m, tc.uri, ""))
		}
	}
	if got := dlnaTitleFromURI("http://x/media/%E5%91%A8%E6%9C%AB%E6%97%85%E8%A1%8C.mp4?token=1"); got != "周末旅行.mp4" {
		t.Fatalf("title from uri = %q", got)
	}
	if s, err := parseDLNATime("1:02:03.5"); err != nil || s != 3723.5 {
		t.Fatalf("parseDLNATime = %v, %v", s, err)
	}
	if got := formatDLNATime(3723.5); got != "1:02:04" {
		t.Fatalf("formatDLNATime = %q", got)
	}
	if _, err := parseDLNATime("bad"); err == nil {
		t.Fatal("parseDLNATime(bad) should fail")
	}
}

func TestDLNASSDPResponses(t *testing.T) {
	_, d, _ := newTestDLNA(t)

	all := d.ssdpMatchTargets("ssdp:all")
	if len(all) != 6 {
		t.Fatalf("ssdp:all targets = %d, want 6", len(all))
	}
	if got := d.ssdpMatchTargets("urn:schemas-upnp-org:device:MediaRenderer:1"); len(got) != 1 || got[0].st != dlnaDeviceType {
		t.Fatalf("MediaRenderer target = %#v", got)
	}
	if got := d.ssdpMatchTargets("urn:something:else"); len(got) != 0 {
		t.Fatalf("unrelated ST should not match: %#v", got)
	}
	msg := d.ssdpNotifyMessage("upnp:rootdevice", "uuid:"+d.uuid+"::upnp:rootdevice", "ssdp:alive", "192.168.1.3", 45678)
	if !strings.Contains(msg, "LOCATION: http://192.168.1.3:45678/dlna/desc.xml") || !strings.Contains(msg, "NTS: ssdp:alive") {
		t.Fatalf("alive message = %q", msg)
	}
	byebye := d.ssdpNotifyMessage("upnp:rootdevice", "uuid:"+d.uuid+"::upnp:rootdevice", "ssdp:byebye", "192.168.1.3", 45678)
	if !strings.Contains(byebye, "NTS: ssdp:byebye") || strings.Contains(byebye, "LOCATION") {
		t.Fatalf("byebye message = %q", byebye)
	}

	// 真实 UDP：模拟手机发 M-SEARCH，确认能收到 200 OK 和所在网段的 LOCATION
	srvConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer srvConn.Close()
	cliConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer cliConn.Close()
	msearch := "M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nMX: 1\r\nST: ssdp:all\r\n\r\n"
	_, _ = cliConn.WriteToUDP([]byte(msearch), srvConn.LocalAddr().(*net.UDPAddr))
	buf := make([]byte, 4096)
	_ = srvConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, src, err := srvConn.ReadFromUDP(buf)
	if err != nil {
		t.Fatal(err)
	}
	d.handleSSDPPacket(srvConn, buf[:n], src)
	_ = cliConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	got := 0
	for {
		n, _, err := cliConn.ReadFromUDP(buf)
		if err != nil {
			break
		}
		text := string(buf[:n])
		if strings.HasPrefix(text, "HTTP/1.1 200 OK") {
			got++
			if !strings.Contains(text, "/dlna/desc.xml") || !strings.Contains(text, "ST: ") || !strings.Contains(text, "USN: uuid:") {
				t.Fatalf("bad SSDP response: %s", text)
			}
			if !strings.Contains(text, "10.20.30.39") && !strings.Contains(text, "127.0.0.1") {
				t.Fatalf("LOCATION host unexpected: %s", text)
			}
		}
		if got >= 6 {
			break
		}
	}
	if got == 0 {
		t.Fatal("no SSDP response received")
	}
}

func TestDLNAAPISwitchPersists(t *testing.T) {
	app, srv := newTestUIApp(t)
	app.dlna.testPort = testFreePort(t) // 测试里不占用真实 1900 端口

	// 初始 /api/state 带 dlna 与 systemcast
	resp, err := http.Get(srv.URL + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	var st map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&st)
	resp.Body.Close()
	if _, ok := st["dlna"].(map[string]any); !ok {
		t.Fatalf("state missing dlna: %#v", st["dlna"])
	}
	if sc, ok := st["systemcast"].(map[string]any); !ok || sc["pcName"] == nil || sc["supported"] == nil {
		t.Fatalf("state systemcast = %#v", st["systemcast"])
	}

	post := func(path string, body string) map[string]any {
		t.Helper()
		r, err := http.Post(srv.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(r.Body).Decode(&out)
		return out
	}
	out := post("/api/dlna", `{"on":true}`)
	if ok, _ := out["ok"].(bool); !ok {
		t.Fatalf("enable dlna failed: %#v", out)
	}
	info := out["dlna"].(map[string]any)
	if info["running"] != true || info["enabled"] != true || info["friendlyName"] != "光埠快传 · Lumferry" {
		t.Fatalf("dlna info after enable = %#v", info)
	}
	if cfg := loadConfig(); cfg.DLNAOff {
		t.Fatal("config.dlnaOff should be false after enabling")
	}
	// 关闭后配置落盘，重启软件仍保持关闭
	out = post("/api/dlna", `{"on":false}`)
	if ok, _ := out["ok"].(bool); !ok {
		t.Fatalf("disable dlna failed: %#v", out)
	}
	info = out["dlna"].(map[string]any)
	if info["running"] != false || info["enabled"] != false {
		t.Fatalf("dlna info after disable = %#v", info)
	}
	if cfg := loadConfig(); !cfg.DLNAOff {
		t.Fatal("config.dlnaOff should be true after disabling")
	}
	// 自定义设备名后 DLNA 名称跟随
	_ = saveConfig(appConfig{DeviceName: "客厅主机", DLNAOff: true})
	if got := app.dlna.friendlyName(); got != "客厅主机" {
		t.Fatalf("friendlyName with custom name = %q", got)
	}

	// 系统投屏状态接口
	r, err := http.Get(srv.URL + "/api/systemcast/status")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	var sc map[string]any
	_ = json.NewDecoder(r.Body).Decode(&sc)
	if ok, _ := sc["ok"].(bool); !ok || sc["systemcast"] == nil {
		t.Fatalf("systemcast status = %#v", sc)
	}
}

func TestSystemCastHelpers(t *testing.T) {
	if got := sysCastDisplayName("  "); got != "Windows 电脑" {
		t.Fatalf("sysCastDisplayName(blank) = %q", got)
	}
	if got := sysCastDisplayName(" DESKTOP-ABC "); got != "DESKTOP-ABC" {
		t.Fatalf("sysCastDisplayName = %q", got)
	}
	app, _ := newTestUIApp(t)
	info := app.systemCast.info()
	for _, k := range []string{"supported", "receiverInstalled", "running", "pcName", "reason", "receiverName"} {
		if _, ok := info[k]; !ok {
			t.Fatalf("systemcast info missing %q: %#v", k, info)
		}
	}
	if info["pcName"] == "" {
		t.Fatal("pcName should not be empty")
	}
	// 运行状态读取走缓存，连续调用应稳定返回且不报错。
	first := app.systemCast.receiverRunning(false)
	if second := app.systemCast.receiverRunning(false); second != first {
		t.Fatalf("cached receiverRunning changed within TTL: %v → %v", first, second)
	}
}
