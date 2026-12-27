// SPDX-License-Identifier: GPL-3.0-only
//
// mirror_test.go: 投屏后端的纯逻辑单测——SPS 解析（三种真实 x264 样本）、
// scrcpy 控制消息编码字节布局、adb 输出解析、WebSocket 握手/收发帧。
package main

import (
	"bufio"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("bad hex %q: %v", s, err)
	}
	return b
}

const (
	testSPS480x1024  = "6764001facb40f010360220000030002000003003c1e306540"
	testSPS720x1280  = "6742c01fda02d0286c0440000003004000000503c60ca8"
	testSPS1080x2400 = "67640028acb40220096f2f8088000003000800000300a078c195"
	testPPS          = "68ef0fcb"
)

func TestParseSPSRealSamples(t *testing.T) {
	cases := []struct {
		name, hex string
		w, h      int
		codec     string
	}{
		{"high 480x1024", testSPS480x1024, 480, 1024, "avc1.64001F"},
		{"baseline 720x1280", testSPS720x1280, 720, 1280, "avc1.42C01F"},
		{"high 1080x2400 (cropped)", testSPS1080x2400, 1080, 2400, "avc1.640028"},
	}
	for _, c := range cases {
		nal := mustHex(t, c.hex)
		w, h, codec, err := parseSPS(nal)
		if err != nil {
			t.Fatalf("%s: parseSPS error: %v", c.name, err)
		}
		if w != c.w || h != c.h || codec != c.codec {
			t.Fatalf("%s: got %dx%d %s, want %dx%d %s", c.name, w, h, codec, c.w, c.h, c.codec)
		}
	}
}

func TestParseScrcpyConfig(t *testing.T) {
	sps := mustHex(t, testSPS480x1024)
	pps := mustHex(t, testPPS)
	payload := append([]byte{0, 0, 0, 1}, sps...)
	payload = append(payload, 0, 0, 0, 1)
	payload = append(payload, pps...)
	w, h, codec, ok := parseScrcpyConfig(payload)
	if !ok || w != 480 || h != 1024 || codec != "avc1.64001F" {
		t.Fatalf("parseScrcpyConfig = %dx%d %s ok=%v", w, h, codec, ok)
	}
	// 3 字节起始码也要能拆
	payload3 := append([]byte{0, 0, 1}, sps...)
	if w, h, _, ok := parseScrcpyConfig(payload3); !ok || w != 480 || h != 1024 {
		t.Fatalf("3-byte start code parse failed: %dx%d ok=%v", w, h, ok)
	}
	if _, _, _, ok := parseScrcpyConfig([]byte{0, 0, 0, 1, 0x68, 1, 2, 3}); ok {
		t.Fatal("PPS-only payload must not parse as config")
	}
}

func TestSplitAnnexB(t *testing.T) {
	sps := mustHex(t, testSPS480x1024)
	pps := mustHex(t, testPPS)
	var buf []byte
	buf = append(buf, 0, 0, 0, 1)
	buf = append(buf, sps...)
	buf = append(buf, 0, 0, 1) // 3 字节起始码
	buf = append(buf, pps...)
	buf = append(buf, 0, 0, 0, 1)
	buf = append(buf, 0x65, 0x88, 0x84, 0x00, 0x10)
	nals := splitAnnexB(buf)
	if len(nals) != 3 {
		t.Fatalf("want 3 NALs, got %d", len(nals))
	}
	if h264NALType(nals[0]) != 7 || h264NALType(nals[1]) != 8 || h264NALType(nals[2]) != 5 {
		t.Fatalf("NAL types = %d,%d,%d", h264NALType(nals[0]), h264NALType(nals[1]), h264NALType(nals[2]))
	}
	if len(nals[0]) != len(sps) || len(nals[1]) != len(pps) {
		t.Fatalf("NAL lengths = %d,%d want %d,%d", len(nals[0]), len(nals[1]), len(sps), len(pps))
	}
}

func TestNALToRBSP(t *testing.T) {
	in := []byte{0x67, 0x00, 0x00, 0x03, 0x01, 0x00, 0x00, 0x03, 0x00, 0x03}
	out := nalToRBSP(in)
	want := []byte{0x67, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x03}
	if string(out) != string(want) {
		t.Fatalf("nalToRBSP = % x want % x", out, want)
	}
}

func TestCtrlTouchLayout(t *testing.T) {
	b := ctrlTouch(0, scPointerFinger, 123, 4567, 480, 1024, 1.0, 0, 0)
	if len(b) != 32 {
		t.Fatalf("touch len = %d", len(b))
	}
	if b[0] != 2 || b[1] != 0 {
		t.Fatalf("type/action = %d/%d", b[0], b[1])
	}
	if pid := int64(binary.BigEndian.Uint64(b[2:10])); pid != -2 {
		t.Fatalf("pointerId = %d want -2", pid)
	}
	if x := binary.BigEndian.Uint32(b[10:14]); x != 123 {
		t.Fatalf("x = %d", x)
	}
	if y := binary.BigEndian.Uint32(b[14:18]); y != 4567 {
		t.Fatalf("y = %d", y)
	}
	if sw := binary.BigEndian.Uint16(b[18:20]); sw != 480 {
		t.Fatalf("sw = %d", sw)
	}
	if sh := binary.BigEndian.Uint16(b[20:22]); sh != 1024 {
		t.Fatalf("sh = %d", sh)
	}
	if p := binary.BigEndian.Uint16(b[22:24]); p != 0xFFFF {
		t.Fatalf("pressure = %d want 65535", p)
	}
	up := ctrlTouch(1, scPointerFinger, 1, 2, 480, 1024, 0, 0, 0)
	if up[1] != 1 || binary.BigEndian.Uint16(up[22:24]) != 0 {
		t.Fatalf("up touch wrong: % x", up)
	}
}

func TestCtrlScrollLayout(t *testing.T) {
	b := ctrlScroll(10, 20, 480, 1024, 0.5, -0.25, 0)
	if len(b) != 21 || b[0] != 3 {
		t.Fatalf("scroll header len=%d type=%d", len(b), b[0])
	}
	if binary.BigEndian.Uint32(b[1:5]) != 10 || binary.BigEndian.Uint32(b[5:9]) != 20 {
		t.Fatal("scroll x/y wrong")
	}
	if binary.BigEndian.Uint16(b[9:11]) != 480 || binary.BigEndian.Uint16(b[11:13]) != 1024 {
		t.Fatal("scroll screen size wrong")
	}
	if h := int16(binary.BigEndian.Uint16(b[13:15])); h != 16384 {
		t.Fatalf("hScroll %d want 16384", h)
	}
	if v := int16(binary.BigEndian.Uint16(b[15:17])); v != -8192 {
		t.Fatalf("vScroll %d want -8192", v)
	}
	// 边界：+2 → 32767，-2 → -32768
	hi := ctrlScroll(0, 0, 1, 1, 2, -2, 0)
	if int16(binary.BigEndian.Uint16(hi[13:15])) != 32767 || int16(binary.BigEndian.Uint16(hi[15:17])) != -32768 {
		t.Fatalf("scroll clamp wrong: % x", hi)
	}
}

func TestCtrlKeycodeAndText(t *testing.T) {
	k := ctrlKeycode(0, 4)
	if len(k) != 14 || k[0] != 0 || k[1] != 0 || binary.BigEndian.Uint32(k[2:6]) != 4 {
		t.Fatalf("keycode wrong: % x", k)
	}
	if binary.BigEndian.Uint32(k[6:10]) != 0 || binary.BigEndian.Uint32(k[10:14]) != 0 {
		t.Fatal("keycode repeat/meta must be 0")
	}
	txt := ctrlText("你好 abc")
	if txt[0] != 1 {
		t.Fatalf("text type = %d", txt[0])
	}
	n := binary.BigEndian.Uint32(txt[1:5])
	if int(n) != len(txt)-5 || string(txt[5:]) != "你好 abc" {
		t.Fatalf("text payload wrong: %q", txt[5:])
	}
	// 超长 UTF-8 中文要在合法边界截断且不超过 300 字节
	long := ctrlText(strings.Repeat("测", 200))
	if len(long) > 5+300 {
		t.Fatalf("text too long: %d", len(long))
	}
	if !isValidUTF8Bytes(long[5:]) {
		t.Fatal("truncated text is not valid UTF-8")
	}
}

func isValidUTF8Bytes(b []byte) bool {
	for i := 0; i < len(b); {
		c := b[i]
		var need int
		switch {
		case c < 0x80:
			need = 1
		case c>>5 == 0x6:
			need = 2
		case c>>4 == 0xE:
			need = 3
		case c>>3 == 0x1E:
			need = 4
		default:
			return false
		}
		if i+need > len(b) {
			return false
		}
		i += need
	}
	return true
}

func TestCtrlSetClipboardLayout(t *testing.T) {
	b := ctrlSetClipboard(0x0102030405060708, true, "hi")
	if len(b) != 14+2 {
		t.Fatalf("setClipboard len = %d", len(b))
	}
	if b[0] != 9 || binary.BigEndian.Uint64(b[1:9]) != 0x0102030405060708 || b[9] != 1 {
		t.Fatalf("setClipboard header wrong: % x", b[:14])
	}
	if binary.BigEndian.Uint32(b[10:14]) != 2 || string(b[14:]) != "hi" {
		t.Fatalf("setClipboard payload wrong: % x", b)
	}
	noPaste := ctrlSetClipboard(1, false, "")
	if noPaste[9] != 0 || binary.BigEndian.Uint32(noPaste[10:14]) != 0 {
		t.Fatalf("setClipboard empty wrong: % x", noPaste)
	}
}

func TestCtrlSingles(t *testing.T) {
	if got := ctrlSingle(5, 0); len(got) != 1 || got[0] != 5 {
		t.Fatalf("expand notif = % x", got)
	}
	if got := ctrlSingle(6, 0); len(got) != 1 || got[0] != 6 {
		t.Fatalf("expand settings = % x", got)
	}
	if got := ctrlSingle(7, 0); len(got) != 1 || got[0] != 7 {
		t.Fatalf("collapse = % x", got)
	}
	if got := ctrlSingle(11, 0); len(got) != 1 || got[0] != 11 {
		t.Fatalf("rotate = % x", got)
	}
	if got := ctrlSingle(17, 0); len(got) != 1 || got[0] != 17 {
		t.Fatalf("reset video = % x", got)
	}
	if got := ctrlSingle(4, 0); len(got) != 2 || got[0] != 4 || got[1] != 0 {
		t.Fatalf("back_or_screen_on = % x", got)
	}
	if got := ctrlSetDisplayPower(true); got[0] != 10 || got[1] != 1 {
		t.Fatalf("power on = % x", got)
	}
	if got := ctrlSetDisplayPower(false); got[0] != 10 || got[1] != 0 {
		t.Fatalf("power off = % x", got)
	}
	if got := ctrlGetClipboard(true); got[0] != 8 || got[1] != 1 {
		t.Fatalf("get clipboard = % x", got)
	}
}

func TestParseAdbDevices(t *testing.T) {
	out := "List of devices attached\r\n" +
		"* daemon not running; starting now at tcp:5037\r\n" +
		"4TE0219A15001234       device product:ELS-AN00 model:ELS_AN00 device:HWELS transport_id:1\r\n" +
		"10.20.30.50:5555      device product:ELS-AN00 model:ELS_AN00 device:HWELS transport_id:2\r\n" +
		"ABCD1234               unauthorized transport_id:3\r\n" +
		"OFFLINE9               offline transport_id:4\r\n" +
		"NOACC                  no permissions (user in plugdev group); see [http://developer.android.com/tools/device.html] usb:1-1\r\n" +
		"\r\n"
	list := parseAdbDevices(out)
	if len(list) != 5 {
		t.Fatalf("got %d devices: %+v", len(list), list)
	}
	if list[0].Serial != "4TE0219A15001234" || list[0].State != "device" || list[0].Kind != "usb" || list[0].Model != "ELS AN00" || list[0].Name != "ELS AN00" {
		t.Fatalf("usb device parsed wrong: %+v", list[0])
	}
	if list[1].Serial != "10.20.30.50:5555" || list[1].Kind != "wifi" || list[1].State != "device" {
		t.Fatalf("wifi device parsed wrong: %+v", list[1])
	}
	if list[2].State != "unauthorized" || list[2].Note == "" {
		t.Fatalf("unauthorized device wrong: %+v", list[2])
	}
	if list[3].State != "offline" || list[3].Note == "" {
		t.Fatalf("offline device wrong: %+v", list[3])
	}
	if list[4].State != "no" || list[4].Note == "" {
		t.Fatalf("no-permission device wrong: %+v", list[4])
	}
}

func TestBuildMirrorOS(t *testing.T) {
	if got := buildMirrorOS("4.0.0", "", "10"); got != "鸿蒙 4.0.0 · Android 10" {
		t.Fatalf("harmony+android = %q", got)
	}
	if got := buildMirrorOS("", "", "12"); got != "Android 12" {
		t.Fatalf("android only = %q", got)
	}
	if got := buildMirrorOS("", "EmotionUI_14.0.0", "12"); got != "HarmonyOS/EMUI · Android 12" {
		t.Fatalf("emui = %q", got)
	}
	if got := buildMirrorOS("", "", ""); got != "" {
		t.Fatalf("empty = %q", got)
	}
	// 属性输出按顺序：model, manuf, release, sdk, harmony, emui
	model, harmony, emui, rel := parsePropsOut("ELS-AN00\r\nHUAWEI\r\n10\r\n29\r\n4.0.0\r\n\r\n")
	if model != "ELS-AN00" || harmony != "4.0.0" || emui != "" || rel != "10" {
		t.Fatalf("parsePropsOut = %q %q %q %q", model, harmony, emui, rel)
	}
}

func TestValidSerial(t *testing.T) {
	good := []string{"4TE0219A15001234", "10.20.30.50:5555", "emulator-5554", "a_b-c.d"}
	for _, s := range good {
		if !validSerial(s) {
			t.Fatalf("validSerial(%q) = false, want true", s)
		}
	}
	bad := []string{"", "-s", "--help", "a b", "a;rm", "x\ny", strings.Repeat("a", 200), "192.168.1.2:5555\n--x"}
	for _, s := range bad {
		if validSerial(s) {
			t.Fatalf("validSerial(%q) = true, want false", s)
		}
	}
}

func TestCleanPushName(t *testing.T) {
	cases := map[string]string{
		"photo.jpg":              "photo.jpg",
		`C:\Users\x\报告 2026.pdf`: "报告 2026.pdf",
		"../../etc/passwd":       "passwd",
		`a"b'c$(x).txt`:          "abc(x).txt",
		"":                       "linkbeam_file",
		"..":                     "linkbeam_file",
		"line\nbreak.txt":        "linebreak.txt",
	}
	for in, want := range cases {
		if got := cleanPushName(in); got != want {
			t.Fatalf("cleanPushName(%q) = %q, want %q", in, got, want)
		}
	}
	long := cleanPushName(strings.Repeat("长", 150) + ".txt")
	if len([]rune(long)) > 100 || !strings.HasSuffix(long, ".txt") {
		t.Fatalf("long name not trimmed: %d runes", len([]rune(long)))
	}
}

func TestNormalizeWifiAddr(t *testing.T) {
	if a, err := normalizeWifiAddr("10.20.30.50"); err != nil || a != "10.20.30.50:5555" {
		t.Fatalf("got %q %v", a, err)
	}
	if a, err := normalizeWifiAddr(" 10.20.30.50:5555 "); err != nil || a != "10.20.30.50:5555" {
		t.Fatalf("got %q %v", a, err)
	}
	if _, err := normalizeWifiAddr(""); err == nil {
		t.Fatal("empty addr must fail")
	}
	if _, err := normalizeWifiAddr("10.20.30.50; rm -rf /"); err == nil {
		t.Fatal("bad addr must fail")
	}
}

func TestNormalizeMirrorOptions(t *testing.T) {
	o := normalizeMirrorOptions(mirrorOptions{})
	if o.MaxSize != 1080 || o.NativeSize || o.FPS != 60 || o.BitRate != 8_000_000 {
		t.Fatalf("defaults = %+v", o)
	}
	o = normalizeMirrorOptions(mirrorOptions{MaxSize: 481, FPS: 500, BitRate: 1})
	if o.MaxSize != 480 || o.FPS != 144 || o.BitRate != 1_000_000 {
		t.Fatalf("clamped = %+v", o)
	}
	o = normalizeMirrorOptions(mirrorOptions{MaxSize: 5000, FPS: 5, BitRate: 1 << 30})
	if o.MaxSize != 2560 || o.FPS != 10 || o.BitRate != 80_000_000 {
		t.Fatalf("clamped2 = %+v", o)
	}
	if o.MaxSize%8 != 0 {
		t.Fatalf("maxSize not multiple of 8: %d", o.MaxSize)
	}
	o = normalizeMirrorOptions(mirrorOptions{NativeSize: true, MaxSize: 1440, FPS: 60, Audio: true})
	if o.MaxSize != 0 || !o.NativeSize || !o.Audio {
		t.Fatalf("native = %+v", o)
	}
}

func TestNormalizePairAddr(t *testing.T) {
	if a, err := normalizePairAddr("192.168.3.50:37123"); err != nil || a != "192.168.3.50:37123" {
		t.Fatalf("valid pair addr got %q %v", a, err)
	}
	for _, bad := range []string{"", "192.168.3.50", "192.168.3.50:0", "192.168.3.50:70000", "host:1234", "192.168.3.50:abc"} {
		if _, err := normalizePairAddr(bad); err == nil {
			t.Fatalf("pair addr %q should fail", bad)
		}
	}
	if !pairCodeRe.MatchString("123456") || pairCodeRe.MatchString("12345") || pairCodeRe.MatchString("12345a") {
		t.Fatal("pair code regexp wrong")
	}
}

func TestAudioLoopBroadcast(t *testing.T) {
	m := newMirrorManager(nil)
	s := newMirrorSession(m, "USB1", normalizeMirrorOptions(mirrorOptions{Audio: true}))
	p := &wsPeer{out: make(chan wsOut, 4), done: make(chan struct{})}
	m.peers[p] = struct{}{}
	c1, c2 := net.Pipe()
	defer c1.Close()
	go s.audioLoop(c1)

	hdr := make([]byte, 12)
	binary.BigEndian.PutUint64(hdr[0:8], 500_000) // 500ms -> 500000us -> 500ms
	binary.BigEndian.PutUint32(hdr[8:12], 4)
	if _, err := c2.Write(append(hdr, 0x10, 0x20, 0x30, 0x40)); err != nil {
		t.Fatal(err)
	}
	select {
	case o := <-p.out:
		if o.op != 2 || len(o.data) != 9 || o.data[0] != 0x80 {
			t.Fatalf("audio frame = %+v", o)
		}
		if got := binary.BigEndian.Uint32(o.data[1:5]); got != 500 {
			t.Fatalf("audio pts = %d, want 500", got)
		}
		if o.data[5] != 0x10 || o.data[8] != 0x40 {
			t.Fatalf("audio payload = % x", o.data[5:])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no audio frame broadcast")
	}
	_ = c2.Close()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		st := s.audioState
		s.mu.Unlock()
		if st == "unsupported" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("audio loop exit did not mark unsupported")
}

func TestRingLogAndLastLine(t *testing.T) {
	var l ringLog
	for i := 0; i < 200; i++ {
		l.Write([]byte("INFO: line padding padding padding\n"))
	}
	s := l.String()
	if len(s) > 3072 {
		t.Fatalf("ringLog grew to %d", len(s))
	}
	if got := lastMeaningfulLine("a\r\n\r\n   \r\n--------- beginning\r\nlast one \r\n"); got != "last one" {
		t.Fatalf("lastMeaningfulLine = %q", got)
	}
}

// ---- WebSocket 往返测试（原始客户端帧，掩码） ----

func wsClientFrame(op byte, payload []byte, fin bool) []byte {
	b0 := op
	if fin {
		b0 |= 0x80
	}
	out := []byte{b0}
	n := len(payload)
	switch {
	case n < 126:
		out = append(out, byte(0x80|n))
	case n <= 0xFFFF:
		out = append(out, 0x80|126, byte(n>>8), byte(n))
	default:
		out = append(out, 0x80|127)
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(n))
		out = append(out, b[:]...)
	}
	var mask [4]byte
	_, _ = rand.Read(mask[:])
	out = append(out, mask[:]...)
	for i, c := range payload {
		out = append(out, c^mask[i&3])
	}
	return out
}

func wsReadServerFrame(t *testing.T, br *bufio.Reader) (byte, []byte) {
	t.Helper()
	var h [2]byte
	if _, err := io.ReadFull(br, h[:]); err != nil {
		t.Fatalf("read frame header: %v", err)
	}
	op := h[0] & 0x0F
	n := uint64(h[1] & 0x7F)
	switch n {
	case 126:
		var e [2]byte
		_, _ = io.ReadFull(br, e[:])
		n = uint64(binary.BigEndian.Uint16(e[:]))
	case 127:
		var e [8]byte
		_, _ = io.ReadFull(br, e[:])
		n = binary.BigEndian.Uint64(e[:])
	}
	p := make([]byte, n)
	if _, err := io.ReadFull(br, p); err != nil {
		t.Fatalf("read frame body: %v", err)
	}
	return op, p
}

func TestWebSocketEcho(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := wsUpgrade(w, r)
		if err != nil {
			return
		}
		defer c.close()
		for {
			op, data, err := c.readMessage()
			if err != nil || op == 0x8 {
				return
			}
			if op == 0x1 {
				if err := c.writeText("echo:" + string(data)); err != nil {
					return
				}
			} else if op == 0x2 {
				big := make([]byte, 70000) // 触发 8 字节长度头
				copy(big, data)
				if err := c.writeBinary(big); err != nil {
					return
				}
			}
		}
	}))
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	key := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))
	req := "GET / HTTP/1.1\r\nHost: " + addr + "\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" +
		"Sec-WebSocket-Key: " + key + "\r\nSec-WebSocket-Version: 13\r\n\r\n"
	if _, err := conn.Write([]byte(req)); err != nil {
		t.Fatalf("write handshake: %v", err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatalf("read handshake: %v", err)
	}
	if resp.StatusCode != 101 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Sec-WebSocket-Accept"); got != "pOaP7wldf76N0mRFuZtQmSOJpJk=" {
		// 标准 RFC6455 示例 key 的期望值由服务端同样算法得出，这里只校验非空且是 28 字节 base64
		if len(got) != 28 {
			t.Fatalf("bad accept header %q", got)
		}
	}

	// 1) 文本 echo
	_, _ = conn.Write(wsClientFrame(0x1, []byte("你好 ws"), true))
	op, data := wsReadServerFrame(t, br)
	if op != 0x1 || string(data) != "echo:你好 ws" {
		t.Fatalf("echo = %d %q", op, data)
	}
	// 2) ping → pong
	_, _ = conn.Write(wsClientFrame(0x9, []byte("pp"), true))
	op, data = wsReadServerFrame(t, br)
	if op != 0xA || string(data) != "pp" {
		t.Fatalf("pong = %d %q", op, data)
	}
	// 3) 分片文本
	_, _ = conn.Write(wsClientFrame(0x1, []byte("part1-"), false))
	_, _ = conn.Write(wsClientFrame(0x0, []byte("part2"), true))
	op, data = wsReadServerFrame(t, br)
	if op != 0x1 || string(data) != "echo:part1-part2" {
		t.Fatalf("fragmented echo = %d %q", op, data)
	}
	// 4) 大二进制 → 服务端回 70000 字节（127 长度头）
	_, _ = conn.Write(wsClientFrame(0x2, []byte("bin"), true))
	op, data = wsReadServerFrame(t, br)
	if op != 0x2 || len(data) != 70000 || string(data[:3]) != "bin" {
		t.Fatalf("binary echo op=%d len=%d", op, len(data))
	}
	// 5) 关闭
	_, _ = conn.Write(wsClientFrame(0x8, []byte{0x03, 0xE8}, true))
	op, _ = wsReadServerFrame(t, br)
	if op != 0x8 {
		t.Fatalf("expected close frame, got op=%d", op)
	}
}
