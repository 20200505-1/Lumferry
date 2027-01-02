// SPDX-License-Identifier: GPL-3.0-only
//
// appcollab_test.go: 模拟手机端光埠快传 App 与电脑端联调：
// UDP 发现、/ws/app 握手、视频帧转发到投屏页面、鼠标/键盘/剪贴板回传、拖拽文件分块发送。
package main

import (
	"bufio"
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type testWSClient struct {
	conn net.Conn
	br   *bufio.Reader
}

func dialTestWS(t *testing.T, rawURL, path string) *testWSClient {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}
	conn, err := net.DialTimeout("tcp", u.Host, 3*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	key := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))
	req := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n", path, u.Host, key)
	if _, err := io.WriteString(conn, req); err != nil {
		t.Fatalf("write handshake: %v", err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		t.Fatalf("read handshake: %v", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("handshake status = %d", resp.StatusCode)
	}
	return &testWSClient{conn: conn, br: br}
}

func (c *testWSClient) close() { _ = c.conn.Close() }

func (c *testWSClient) writeFrame(op byte, payload []byte) error {
	n := len(payload)
	hdr := []byte{0x80 | op}
	switch {
	case n < 126:
		hdr = append(hdr, byte(0x80|n))
	case n <= 0xFFFF:
		hdr = append(hdr, 0x80|126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, 0x80|127)
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(n))
		hdr = append(hdr, b[:]...)
	}
	mask := [4]byte{0x12, 0x34, 0x56, 0x78}
	hdr = append(hdr, mask[:]...)
	masked := make([]byte, n)
	for i := range payload {
		masked[i] = payload[i] ^ mask[i&3]
	}
	if _, err := c.conn.Write(append(hdr, masked...)); err != nil {
		return err
	}
	return nil
}

func (c *testWSClient) sendText(s string) error   { return c.writeFrame(0x1, []byte(s)) }
func (c *testWSClient) sendBinary(b []byte) error { return c.writeFrame(0x2, b) }

func (c *testWSClient) readMessage(timeout time.Duration) (byte, []byte, error) {
	_ = c.conn.SetReadDeadline(time.Now().Add(timeout))
	return readTestWSFrame(c.br)
}

func readTestWSFrame(r io.Reader) (byte, []byte, error) {
	var h [2]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return 0, nil, err
	}
	op := h[0] & 0x0F
	n := uint64(h[1] & 0x7F)
	switch n {
	case 126:
		var e [2]byte
		if _, err := io.ReadFull(r, e[:]); err != nil {
			return 0, nil, err
		}
		n = uint64(binary.BigEndian.Uint16(e[:]))
	case 127:
		var e [8]byte
		if _, err := io.ReadFull(r, e[:]); err != nil {
			return 0, nil, err
		}
		n = binary.BigEndian.Uint64(e[:])
	}
	var mask [4]byte
	masked := h[1]&0x80 != 0
	if masked {
		if _, err := io.ReadFull(r, mask[:]); err != nil {
			return 0, nil, err
		}
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(r, data); err != nil {
		return 0, nil, err
	}
	if masked {
		for i := range data {
			data[i] ^= mask[i&3]
		}
	}
	return op, data, nil
}

func (c *testWSClient) readJSON(t *testing.T, timeout time.Duration) map[string]any {
	t.Helper()
	op, data, err := c.readMessage(timeout)
	if err != nil {
		t.Fatalf("read ws: %v", err)
	}
	if op != 0x1 {
		t.Fatalf("expected text frame, got op=%d data=%d", op, len(data))
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("json unmarshal %q: %v", data, err)
	}
	return m
}

// testE2EEPhone 模拟完成端到端加密握手的手机端：sendText/sendBinary 自动加密，readMessage/readJSON 自动解密。
type testE2EEPhone struct {
	*testWSClient
	e2ee *appE2EESession
	sas  string
}

func newTestE2EEPhone(t *testing.T, srvURL string, hello map[string]any) *testE2EEPhone {
	t.Helper()
	return newTestE2EEPhonePath(t, srvURL, "/ws/app", hello)
}

func newTestE2EEPhonePath(t *testing.T, srvURL, path string, hello map[string]any) *testE2EEPhone {
	t.Helper()
	c := dialTestWS(t, srvURL, path)
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		c.close()
		t.Fatalf("generate phone ecdh key: %v", err)
	}
	der, err := x509.MarshalPKIXPublicKey(priv.PublicKey())
	if err != nil {
		c.close()
		t.Fatalf("marshal phone pub: %v", err)
	}
	if hello == nil {
		hello = map[string]any{
			"t": "hello", "name": "MateTest", "model": "Test Phone",
			"platform": "android", "w": 1080, "h": 2400, "fps": 30, "codec": "avc1.42E01E",
		}
	}
	hello["t"] = "hello"
	hello["v"] = appCollabProto
	hello["pub"] = base64.StdEncoding.EncodeToString(der)
	rawHello, _ := json.Marshal(hello)
	if err := c.sendText(string(rawHello)); err != nil {
		c.close()
		t.Fatalf("send hello: %v", err)
	}
	op, data, err := c.readMessage(3 * time.Second)
	if err != nil || op != 0x1 {
		c.close()
		t.Fatalf("read e2ee handshake op=%d err=%v data=%q", op, err, data)
	}
	var hs map[string]any
	if err := json.Unmarshal(data, &hs); err != nil || hs["t"] != "e2ee" {
		c.close()
		t.Fatalf("e2ee handshake reply = %q err=%v", data, err)
	}
	if hs["alg"] != appE2EEAlg || hs["pub"] == "" || hs["sas"] == "" {
		c.close()
		t.Fatalf("e2ee handshake fields = %#v", hs)
	}
	pubStr, _ := hs["pub"].(string)
	session, err := appE2EEPhoneSession(priv, der, pubStr)
	if err != nil {
		c.close()
		t.Fatalf("phone derive session: %v", err)
	}
	if hs["sas"] != session.sas {
		c.close()
		t.Fatalf("sas mismatch phone=%s pc=%v", session.sas, hs["sas"])
	}
	return &testE2EEPhone{testWSClient: c, e2ee: session, sas: session.sas}
}

func (p *testE2EEPhone) sendEncJSON(t *testing.T, v any) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal enc json: %v", err)
	}
	if err := p.sendText(string(raw)); err != nil {
		t.Fatalf("send enc json: %v", err)
	}
}

func (p *testE2EEPhone) sendEncAuth(t *testing.T, token string) {
	t.Helper()
	m := map[string]any{"t": "auth"}
	if token != "" {
		m["token"] = token
	}
	p.sendEncJSON(t, m)
}

func (p *testE2EEPhone) sendText(s string) error {
	env, err := p.e2ee.seal(appE2EEKindText, []byte(s))
	if err != nil {
		return err
	}
	return p.testWSClient.sendBinary(env)
}

func (p *testE2EEPhone) sendBinary(b []byte) error {
	env, err := p.e2ee.seal(appE2EEKindBinary, b)
	if err != nil {
		return err
	}
	return p.testWSClient.sendBinary(env)
}

// readMessage 返回解密后的业务消息：0x1=JSON 文本，0x2=二进制业务帧。
func (p *testE2EEPhone) readMessage(timeout time.Duration) (byte, []byte, error) {
	op, raw, err := p.testWSClient.readMessage(timeout)
	if err != nil {
		return 0, nil, err
	}
	if op != 0x2 {
		return op, raw, nil
	}
	kind, plain, err := p.e2ee.open(raw)
	if err != nil {
		return 0, nil, err
	}
	if kind == appE2EEKindText {
		return 0x1, plain, nil
	}
	if kind == appE2EEKindBinary {
		return 0x2, plain, nil
	}
	return 0, nil, fmt.Errorf("unknown kind %d", kind)
}

func (p *testE2EEPhone) readJSON(t *testing.T, timeout time.Duration) map[string]any {
	t.Helper()
	op, data, err := p.readMessage(timeout)
	if err != nil {
		t.Fatalf("read encrypted ws: %v", err)
	}
	if op != 0x1 {
		t.Fatalf("expected decrypted text frame, got op=%d data=%d", op, len(data))
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("json unmarshal %q: %v", data, err)
	}
	return m
}

type testJSONReader interface {
	readJSON(t *testing.T, timeout time.Duration) map[string]any
}

func waitJSONType(t *testing.T, c testJSONReader, typ string, timeout time.Duration) map[string]any {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		m := c.readJSON(t, time.Until(deadline))
		if m["t"] == typ {
			return m
		}
	}
	t.Fatalf("timeout waiting for json type %q", typ)
	return nil
}

// newTestMirrorPeer 用 net.Pipe 模拟一个已打开的电脑端投屏页面，直接接入广播队列。
func newTestMirrorPeer(t *testing.T, m *mirrorManager) (*wsPeer, *bufio.Reader, net.Conn) {
	t.Helper()
	srvConn, cliConn := net.Pipe()
	wc := &wsConn{conn: srvConn, br: bufio.NewReader(srvConn)}
	p := &wsPeer{c: wc, out: make(chan wsOut, 128), done: make(chan struct{})}
	m.wsMu.Lock()
	m.peers[p] = struct{}{}
	m.wsMu.Unlock()
	go p.writeLoop()
	return p, bufio.NewReader(cliConn), cliConn
}

func readPeerJSON(t *testing.T, br *bufio.Reader, cli net.Conn, typ string, timeout time.Duration) map[string]any {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		_ = cli.SetReadDeadline(deadline)
		op, data, err := readTestWSFrame(br)
		if err != nil {
			t.Fatalf("peer read ws: %v", err)
		}
		if op != 0x1 {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatalf("peer json: %v", err)
		}
		if m["t"] == typ {
			return m
		}
	}
	t.Fatalf("peer timeout waiting %q", typ)
	return nil
}

func readPeerBinary(t *testing.T, br *bufio.Reader, cli net.Conn, timeout time.Duration) []byte {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		_ = cli.SetReadDeadline(deadline)
		op, data, err := readTestWSFrame(br)
		if err != nil {
			t.Fatalf("peer binary read: %v", err)
		}
		if op == 0x2 {
			return data
		}
	}
	t.Fatalf("peer timeout waiting binary")
	return nil
}

func TestAppCollabDiscoveryReply(t *testing.T) {
	m := newMirrorManager(nil)
	as := newAppCollabServer(m)
	as.port = 53319
	as.started = true

	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("listen udp: %v", err)
	}
	as.udp = udp
	go as.serveDiscovery(udp)
	defer as.stopServer()

	cli, err := net.DialUDP("udp4", nil, udp.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatalf("dial udp: %v", err)
	}
	defer cli.Close()
	if _, err := cli.Write([]byte(appCollabDiscoveryMsg)); err != nil {
		t.Fatalf("write discovery: %v", err)
	}
	_ = cli.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 1024)
	n, err := cli.Read(buf)
	if err != nil {
		t.Fatalf("read discovery reply: %v", err)
	}
	var rep map[string]any
	if err := json.Unmarshal(buf[:n], &rep); err != nil {
		t.Fatalf("reply json: %v", err)
	}
	if rep["t"] != "lumferry-pc" || rep["port"] != float64(53319) || rep["v"] != float64(appCollabProto) {
		t.Fatalf("unexpected reply: %#v", rep)
	}
	if rep["name"] == "" || rep["ws"] != "/ws/app" {
		t.Fatalf("reply missing name/ws: %#v", rep)
	}
}

func TestAppCollabFullFlow(t *testing.T) {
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
		"name": "MateTest", "model": "Test Phone",
		"platform": "android", "w": 1080, "h": 2400, "fps": 30, "codec": "avc1.42E01E",
	}
	phone := newTestE2EEPhone(t, srv.URL, hello)
	defer phone.close()
	// v3：端到端加密握手后发送加密 auth；首次连接再输入电脑端展示的 6 位配对码。
	phone.sendEncAuth(t, "")
	reqPair := phone.readJSON(t, 3*time.Second)
	if reqPair["t"] != "pair-required" || reqPair["rid"] == "" {
		t.Fatalf("pair-required = %#v", reqPair)
	}
	pend := m.pairs.snapshotPending()
	if pend == nil || len(pend.Code) != 6 {
		t.Fatalf("pending pair = %#v", pend)
	}
	pairMsg, _ := json.Marshal(map[string]any{"t": "pair", "rid": pend.RID, "code": pend.Code})
	if err := phone.sendText(string(pairMsg)); err != nil {
		t.Fatalf("send pair: %v", err)
	}
	pairedMsg := phone.readJSON(t, 3*time.Second)
	if pairedMsg["t"] != "paired" || pairedMsg["ok"] != true || pairedMsg["token"] == "" || pairedMsg["deviceId"] == "" {
		t.Fatalf("paired = %#v", pairedMsg)
	}
	welcome := phone.readJSON(t, 3*time.Second)
	if welcome["t"] != "welcome" || welcome["v"] != float64(appCollabProto) || welcome["paired"] != true {
		t.Fatalf("welcome = %#v", welcome)
	}
	if welcome["e2ee"] != true || welcome["e2eeAlg"] != appE2EEAlg || welcome["sas"] != phone.sas {
		t.Fatalf("welcome e2ee fields = %#v (phone sas=%s)", welcome, phone.sas)
	}

	// 电脑端投屏页面会先收到尺寸和 start 文本，再收到二进制视频帧。
	sizeMsg := readPeerJSON(t, peerBR, peerConn, "size", 3*time.Second)
	if sizeMsg["w"] != float64(1080) || sizeMsg["h"] != float64(2400) {
		t.Fatalf("initial size = %#v", sizeMsg)
	}
	_ = readPeerJSON(t, peerBR, peerConn, "start", 3*time.Second)

	sps := mustHex(t, testSPS720x1280)
	configPayload := append([]byte{0, 0, 0, 1}, sps...)
	configFrame := make([]byte, 5+len(configPayload))
	configFrame[0] = 1 // config
	binary.BigEndian.PutUint32(configFrame[1:5], 0)
	copy(configFrame[5:], configPayload)
	if err := phone.sendBinary(configFrame); err != nil {
		t.Fatalf("send config: %v", err)
	}

	// 页面先收到 SPS 解析后的 codec 尺寸消息，再收到相同 flags/pts 的配置帧。
	spsSize := readPeerJSON(t, peerBR, peerConn, "size", 3*time.Second)
	if spsSize["w"] != float64(720) || spsSize["h"] != float64(1280) || spsSize["codec"] != "avc1.42C01F" {
		t.Fatalf("sps size msg = %#v", spsSize)
	}
	gotCfg := readPeerBinary(t, peerBR, peerConn, 3*time.Second)
	if len(gotCfg) != len(configFrame) || gotCfg[0] != 1 || !bytes.Equal(gotCfg[5:], configPayload) {
		t.Fatalf("forwarded config frame mismatch: len=%d flags=%d", len(gotCfg), gotCfg[0])
	}

	keyPayload := []byte{0, 0, 0, 1, 0x65, 0x88, 0x84, 0x00}
	keyFrame := make([]byte, 5+len(keyPayload))
	keyFrame[0] = 2 // keyframe
	binary.BigEndian.PutUint32(keyFrame[1:5], 33)
	copy(keyFrame[5:], keyPayload)
	if err := phone.sendBinary(keyFrame); err != nil {
		t.Fatalf("send key: %v", err)
	}
	gotKey := readPeerBinary(t, peerBR, peerConn, 3*time.Second)
	if gotKey[0] != 2 || binary.BigEndian.Uint32(gotKey[1:5]) != 33 || !bytes.Equal(gotKey[5:], keyPayload) {
		t.Fatalf("forwarded key frame mismatch: %#v", gotKey)
	}

	// 模拟电脑端投屏页面发控制消息 → 手机端应收到 JSON。
	uiPeer := &wsPeer{out: make(chan wsOut, 8), done: make(chan struct{})}
	uiSend := func(v any) {
		b, _ := json.Marshal(v)
		m.handleClientMsg(uiPeer, b)
	}
	uiSend(map[string]any{"t": "touch", "act": "down", "x": 100, "y": 200})
	touch := waitJSONType(t, phone, "touch", 3*time.Second)
	if touch["act"] != "down" || touch["x"] != float64(100) || touch["y"] != float64(200) || touch["w"] != float64(720) || touch["h"] != float64(1280) {
		t.Fatalf("touch msg = %#v", touch)
	}
	uiSend(map[string]any{"t": "touch", "act": "move", "x": 110, "y": 210})
	if mv := waitJSONType(t, phone, "touch", 3*time.Second); mv["act"] != "move" {
		t.Fatalf("move msg = %#v", mv)
	}
	uiSend(map[string]any{"t": "touch", "act": "up", "x": 110, "y": 210})
	if up := waitJSONType(t, phone, "touch", 3*time.Second); up["act"] != "up" {
		t.Fatalf("up msg = %#v", up)
	}
	uiSend(map[string]any{"t": "scroll", "x": 100, "y": 100, "h": 0.0, "v": -0.5})
	scroll := waitJSONType(t, phone, "scroll", 3*time.Second)
	if scroll["vs"] == float64(0) {
		t.Fatalf("scroll msg = %#v", scroll)
	}
	uiSend(map[string]any{"t": "key", "key": "back"})
	key := waitJSONType(t, phone, "key", 3*time.Second)
	if key["key"] != "back" || key["keycode"] != float64(4) {
		t.Fatalf("key msg = %#v", key)
	}
	uiSend(map[string]any{"t": "text", "text": "你好 Lumferry"})
	txt := waitJSONType(t, phone, "text", 3*time.Second)
	if txt["text"] != "你好 Lumferry" {
		t.Fatalf("text msg = %#v", txt)
	}
	uiSend(map[string]any{"t": "clipset", "text": "PC 剪贴板内容"})
	clip := waitJSONType(t, phone, "clipboard", 3*time.Second)
	if clip["text"] != "PC 剪贴板内容" || clip["paste"] != false {
		t.Fatalf("clipboard msg = %#v", clip)
	}

	// 网址链接互传：电脑 → 手机；手机分享文案 → 电脑。
	linkReq := httptest.NewRequest(http.MethodPost, "/api/links/send", strings.NewReader(`{"text":"https://example.com/news?id=7","title":"示例新闻"}`))
	linkRec := httptest.NewRecorder()
	m.handleLinkSend(linkRec, linkReq)
	if linkRec.Code != http.StatusOK || !strings.Contains(linkRec.Body.String(), `"ok":true`) {
		t.Fatalf("link send status=%d body=%s", linkRec.Code, linkRec.Body.String())
	}
	pcLink := waitJSONType(t, phone, "link", 3*time.Second)
	if pcLink["url"] != "https://example.com/news?id=7" || pcLink["title"] != "示例新闻" {
		t.Fatalf("pc link msg = %#v", pcLink)
	}

	if err := phone.sendText(`{"t":"link","url":"快看这篇 https://example.org/post/9，很有意思"}`); err != nil {
		t.Fatalf("send phone link: %v", err)
	}
	linkResult := waitJSONType(t, phone, "link-result", 3*time.Second)
	if linkResult["ok"] != true || linkResult["url"] != "https://example.org/post/9" {
		t.Fatalf("link-result = %#v", linkResult)
	}
	linksResp := httptest.NewRecorder()
	m.handleLinks(linksResp, httptest.NewRequest(http.MethodGet, "/api/links", nil))
	var linksJSON struct {
		OK        bool       `json:"ok"`
		Connected bool       `json:"connected"`
		Peer      string     `json:"peer"`
		Links     []linkItem `json:"links"`
	}
	if err := json.Unmarshal(linksResp.Body.Bytes(), &linksJSON); err != nil {
		t.Fatalf("links json: %v body=%s", err, linksResp.Body.String())
	}
	if !linksJSON.OK || !linksJSON.Connected || linksJSON.Peer != "MateTest" || len(linksJSON.Links) != 2 {
		t.Fatalf("links payload = %+v", linksJSON)
	}
	if linksJSON.Links[0].Dir != "in" || linksJSON.Links[0].Source != "MateTest" || linksJSON.Links[0].URL != "https://example.org/post/9" {
		t.Fatalf("incoming link item = %+v", linksJSON.Links[0])
	}
	if linksJSON.Links[1].Dir != "out" || linksJSON.Links[1].Source != "本机" {
		t.Fatalf("outgoing link item = %+v", linksJSON.Links[1])
	}

	// 拖拽文件：POST /api/mirror/push → 手机收到 file-begin + 二进制块 + file-end。
	fileBody := bytes.Repeat([]byte("Lumferry-collab-file-"), 400) // 约 8.8KB
	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	fw, err := mw.CreateFormFile("file", "测试文档.txt")
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	_, _ = fw.Write(fileBody)
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/mirror/push", &mp)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	m.handlePush(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("push status=%d body=%s", rec.Code, rec.Body.String())
	}

	begin := waitJSONType(t, phone, "file-begin", 3*time.Second)
	if begin["name"] != "测试文档.txt" || int(begin["size"].(float64)) != len(fileBody) {
		t.Fatalf("file-begin = %#v", begin)
	}
	var got bytes.Buffer
	for got.Len() < len(fileBody) {
		op, data, err := phone.readMessage(3 * time.Second)
		if err != nil {
			t.Fatalf("read file chunk: %v", err)
		}
		if op == 0x1 {
			var jm map[string]any
			_ = json.Unmarshal(data, &jm)
			if jm["t"] == "file-end" {
				break
			}
			continue
		}
		if op != 0x2 || len(data) < 5 || data[0] != 0x40 {
			t.Fatalf("unexpected file frame op=%d head=%v", op, data[:minInt(len(data), 5)])
		}
		got.Write(data[5:])
	}
	if !bytes.Equal(got.Bytes(), fileBody) {
		t.Fatalf("received file bytes mismatch: got %d want %d", got.Len(), len(fileBody))
	}

	// 手机端主动退出，电脑端会话收尾并通知页面。
	if err := phone.sendText(`{"t":"bye"}`); err != nil {
		t.Fatalf("send bye: %v", err)
	}
	end := readPeerJSON(t, peerBR, peerConn, "end", 3*time.Second)
	if end["msg"] == "" {
		t.Fatalf("end msg = %#v", end)
	}
	waitFor(t, 2*time.Second, func() bool { return m.current() == nil })
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func waitFor(t *testing.T, timeout time.Duration, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("condition not met within %v", timeout)
}

func TestAppCollabRejectBadHandshake(t *testing.T) {
	m := newMirrorManager(nil)
	srv := httptest.NewServer(http.HandlerFunc(m.handleAppWS))
	defer srv.Close()
	c := dialTestWS(t, srv.URL, "/ws/app")
	defer c.close()
	_ = c.sendText(`{"t":"hello","v":99}`)
	op, data, err := c.readMessage(2 * time.Second)
	if err != nil || op != 1 || !strings.Contains(string(data), "协议不匹配") {
		t.Fatalf("reject reply op=%d data=%q err=%v", op, data, err)
	}
}

func TestAppCollabPairRetryTokenReuseAndUnpair(t *testing.T) {
	m := newMirrorManager(nil)
	srv := httptest.NewServer(http.HandlerFunc(m.handleAppWS))
	defer srv.Close()

	// 首次连接：错误配对码可重试，正确配对码通过后签发 token（全程加密）。
	phone := newTestE2EEPhone(t, srv.URL, nil)
	defer phone.close()
	phone.sendEncAuth(t, "")
	reqPair := phone.readJSON(t, 3*time.Second)
	if reqPair["t"] != "pair-required" || reqPair["rid"] == "" {
		t.Fatalf("pair-required = %#v", reqPair)
	}
	pend := m.pairs.snapshotPending()
	if pend == nil || len(pend.Code) != 6 {
		t.Fatalf("pending = %#v", pend)
	}
	wrong := "000000"
	if pend.Code == wrong {
		wrong = "111111"
	}
	badMsg, _ := json.Marshal(map[string]any{"t": "pair", "rid": pend.RID, "code": wrong})
	_ = phone.sendText(string(badMsg))
	badRes := phone.readJSON(t, 3*time.Second)
	if badRes["t"] != "pair-result" || badRes["ok"] != false || badRes["fatal"] != false || badRes["remaining"] != float64(appPairMaxAttempts-1) {
		t.Fatalf("bad pair-result = %#v", badRes)
	}
	okMsg, _ := json.Marshal(map[string]any{"t": "pair", "rid": pend.RID, "code": pend.Code})
	_ = phone.sendText(string(okMsg))
	paired := phone.readJSON(t, 3*time.Second)
	if paired["t"] != "paired" || paired["ok"] != true || paired["token"] == "" {
		t.Fatalf("paired = %#v", paired)
	}
	token, _ := paired["token"].(string)
	deviceID, _ := paired["deviceId"].(string)
	welcome := phone.readJSON(t, 3*time.Second)
	if welcome["t"] != "welcome" || welcome["paired"] != true || welcome["deviceId"] != deviceID {
		t.Fatalf("welcome = %#v", welcome)
	}
	if cur := m.current(); cur == nil || cur.app == nil || cur.app.deviceID != deviceID {
		t.Fatalf("session device = %#v", cur)
	}
	_ = phone.sendText(`{"t":"bye"}`)
	waitFor(t, 2*time.Second, func() bool { return m.current() == nil })

	// 再次连接携带 token（放在加密 auth 消息内）：不再需要配对码，直接 welcome。
	phone2 := newTestE2EEPhone(t, srv.URL, nil)
	defer phone2.close()
	phone2.sendEncAuth(t, token)
	welcome2 := phone2.readJSON(t, 3*time.Second)
	if welcome2["t"] != "welcome" || welcome2["paired"] != true || welcome2["deviceId"] != deviceID {
		t.Fatalf("token reconnect welcome = %#v", welcome2)
	}
	if cur := m.current(); cur == nil || cur.serial != "app:"+deviceID {
		t.Fatalf("reconnect session serial = %#v", cur)
	}

	// /api/app/pairs 应能看到已配对设备，解除配对后当前会话结束且 token 失效。
	pairsRec := httptest.NewRecorder()
	m.handleAppPairs(pairsRec, httptest.NewRequest(http.MethodGet, "/api/app/pairs", nil))
	var pairsBody struct {
		OK      bool                `json:"ok"`
		Pairing *appPendingPairInfo `json:"pairing"`
		Paired  []appPairDeviceInfo `json:"paired"`
	}
	if err := json.Unmarshal(pairsRec.Body.Bytes(), &pairsBody); err != nil {
		t.Fatalf("pairs json: %v body=%s", err, pairsRec.Body.String())
	}
	if !pairsBody.OK || pairsBody.Pairing != nil || len(pairsBody.Paired) != 1 || pairsBody.Paired[0].ID != deviceID {
		t.Fatalf("pairs body = %+v", pairsBody)
	}
	unpairRec := httptest.NewRecorder()
	unpairReq := httptest.NewRequest(http.MethodPost, "/api/app/pair/unpair", strings.NewReader(fmt.Sprintf(`{"id":%q}`, deviceID)))
	m.handleAppUnpair(unpairRec, unpairReq)
	if unpairRec.Code != http.StatusOK || !strings.Contains(unpairRec.Body.String(), `"ok":true`) {
		t.Fatalf("unpair status=%d body=%s", unpairRec.Code, unpairRec.Body.String())
	}
	unpaired := waitJSONType(t, phone2, "unpaired", 3*time.Second)
	if unpaired["reason"] == "" {
		t.Fatalf("unpaired msg = %#v", unpaired)
	}
	waitFor(t, 2*time.Second, func() bool { return m.current() == nil })

	phone3 := newTestE2EEPhone(t, srv.URL, nil)
	defer phone3.close()
	phone3.sendEncAuth(t, token)
	again := phone3.readJSON(t, 3*time.Second)
	if again["t"] != "pair-required" {
		t.Fatalf("revoked token should require pairing, got %#v", again)
	}
}

func TestAppCollabCancelPairing(t *testing.T) {
	m := newMirrorManager(nil)
	srv := httptest.NewServer(http.HandlerFunc(m.handleAppWS))
	defer srv.Close()
	phone := newTestE2EEPhone(t, srv.URL, nil)
	defer phone.close()
	phone.sendEncAuth(t, "")
	reqPair := phone.readJSON(t, 3*time.Second)
	if reqPair["t"] != "pair-required" {
		t.Fatalf("pair-required = %#v", reqPair)
	}
	rid, _ := reqPair["rid"].(string)
	cancelRec := httptest.NewRecorder()
	cancelReq := httptest.NewRequest(http.MethodPost, "/api/app/pair/cancel", strings.NewReader(fmt.Sprintf(`{"rid":%q}`, rid)))
	m.handleAppPairCancel(cancelRec, cancelReq)
	if cancelRec.Code != http.StatusOK || !strings.Contains(cancelRec.Body.String(), `"cancelled":true`) {
		t.Fatalf("cancel status=%d body=%s", cancelRec.Code, cancelRec.Body.String())
	}
	cancelled := phone.readJSON(t, 3*time.Second)
	if cancelled["t"] != "pair-cancelled" || cancelled["reason"] == "" {
		t.Fatalf("pair-cancelled = %#v", cancelled)
	}
	if m.pairs.snapshotPending() != nil {
		t.Fatalf("pending should be cleared")
	}
}

func TestAppPairStorePersistsAcrossReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app_pairs.json")
	ps := newAppPairStore(path, nil)
	pend := ps.beginPair("Mate 70", "Mate 70 Pro", "harmony", nil)
	if pend.RID == "" || len(pend.Code) != 6 {
		t.Fatalf("pending = %+v", pend)
	}
	dev, token, err := ps.verifyPair(pend.RID, pend.Code)
	if err != nil || token == "" || dev.ID == "" {
		t.Fatalf("verify: dev=%+v token=%q err=%v", dev, token, err)
	}
	reloaded := newAppPairStore(path, nil)
	got, ok := reloaded.findByToken(token)
	if !ok || got.ID != dev.ID || got.Name != "Mate 70" {
		t.Fatalf("reloaded device = %+v ok=%v", got, ok)
	}
	if _, _, err := reloaded.verifyPair(pend.RID, pend.Code); err == nil {
		t.Fatalf("used pairing code should not verify again")
	}
	if _, ok := reloaded.revoke(dev.ID); !ok {
		t.Fatalf("revoke missing device")
	}
	after := newAppPairStore(path, nil)
	if _, ok := after.findByToken(token); ok {
		t.Fatalf("revoked token should be gone after reload")
	}
}

func TestAppE2EESessionRoundTripAndTamper(t *testing.T) {
	phonePriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("gen phone key: %v", err)
	}
	phoneDER, _ := x509.MarshalPKIXPublicKey(phonePriv.PublicKey())
	pc, pcPubB64, err := appE2EEServerHandshake(base64.StdEncoding.EncodeToString(phoneDER))
	if err != nil {
		t.Fatalf("server handshake: %v", err)
	}
	phone, err := appE2EEPhoneSession(phonePriv, phoneDER, pcPubB64)
	if err != nil {
		t.Fatalf("phone handshake: %v", err)
	}
	if pc.sas == "" || pc.sas != phone.sas || len(pc.sas) != 6 {
		t.Fatalf("sas mismatch pc=%q phone=%q", pc.sas, phone.sas)
	}
	plain := []byte(`{"t":"clipboard","text":"端到端加密测试 secret"}`)
	env, err := phone.seal(appE2EEKindText, plain)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	if bytes.Contains(env, []byte("端到端")) || bytes.Contains(env, []byte("clipboard")) {
		t.Fatalf("ciphertext leaks plaintext")
	}
	kind, got, err := pc.open(env)
	if err != nil || kind != appE2EEKindText || !bytes.Equal(got, plain) {
		t.Fatalf("open got kind=%d data=%q err=%v", kind, got, err)
	}
	// 篡改密文或 nonce 必须认证失败。
	tampered := append([]byte(nil), env...)
	tampered[len(tampered)-1] ^= 0x01
	if _, _, err := pc.open(tampered); err == nil {
		t.Fatalf("tampered ciphertext accepted")
	}
	badNonce := append([]byte(nil), env...)
	badNonce[3] ^= 0x80
	if _, _, err := pc.open(badNonce); err == nil {
		t.Fatalf("tampered nonce accepted")
	}
	// 方向密钥独立：手机把发给电脑的密文用自己的 recv 解不开。
	if _, _, err := phone.open(env); err == nil {
		t.Fatalf("direction key misuse accepted")
	}
	// 不同会话（不同电脑临时密钥）不能解密。
	_, pcPub2, _ := appE2EEServerHandshake(base64.StdEncoding.EncodeToString(phoneDER))
	phone2, _ := appE2EEPhoneSession(phonePriv, phoneDER, pcPub2)
	if _, _, err := phone2.open(env); err == nil {
		t.Fatalf("cross-session decrypt accepted")
	}
}

func TestAppCollabEncryptedWireAndPlaintextRejected(t *testing.T) {
	m := newMirrorManager(nil)
	srv := httptest.NewServer(http.HandlerFunc(m.handleAppWS))
	defer srv.Close()

	// 1) 配对码帧必须是加密二进制帧，密文里不能出现明文关键字或配对码。
	phone := newTestE2EEPhone(t, srv.URL, nil)
	defer phone.close()
	phone.sendEncAuth(t, "")
	op, raw, err := phone.testWSClient.readMessage(3 * time.Second)
	if err != nil || op != 0x2 {
		t.Fatalf("expected encrypted binary frame, op=%d err=%v data=%q", op, err, raw)
	}
	if bytes.Contains(raw, []byte("pair-required")) || bytes.Contains(raw, []byte("首次连接")) {
		t.Fatalf("wire frame leaks plaintext: %q", raw)
	}
	kind, plain, err := phone.e2ee.open(raw)
	if err != nil || kind != appE2EEKindText || !bytes.Contains(plain, []byte("pair-required")) {
		t.Fatalf("decrypt pair-required kind=%d plain=%q err=%v", kind, plain, err)
	}
	phone.close()
	if pend := m.pairs.snapshotPending(); pend != nil {
		m.pairs.cancelPending(pend.RID, "")
	}

	// 2) 握手后发送明文文本必须被拒绝并断开，不能触发配对或认证。
	p2 := newTestE2EEPhone(t, srv.URL, nil)
	defer p2.close()
	if err := p2.testWSClient.sendText(`{"t":"auth"}`); err != nil {
		t.Fatalf("send plaintext auth: %v", err)
	}
	op2, data2, err2 := p2.testWSClient.readMessage(2 * time.Second)
	if err2 == nil && op2 != 0x8 {
		t.Fatalf("plaintext auth after handshake should close connection, got op=%d data=%q", op2, data2)
	}
	if pend := m.pairs.snapshotPending(); pend != nil {
		t.Fatalf("plaintext auth should not create pairing request: %#v", pend)
	}

	// 3) 篡改加密帧必须被拒绝并断开。
	p3 := newTestE2EEPhone(t, srv.URL, nil)
	defer p3.close()
	authEnv, _ := p3.e2ee.seal(appE2EEKindText, []byte(`{"t":"auth"}`))
	authEnv[len(authEnv)-1] ^= 0x7F
	if err := p3.testWSClient.sendBinary(authEnv); err != nil {
		t.Fatalf("send tampered auth: %v", err)
	}
	op3, data3, err3 := p3.testWSClient.readMessage(2 * time.Second)
	if err3 == nil && op3 != 0x8 {
		t.Fatalf("tampered auth should close connection, got op=%d data=%q", op3, data3)
	}
	if pend := m.pairs.snapshotPending(); pend != nil {
		t.Fatalf("tampered auth should not create pairing request: %#v", pend)
	}
}

func TestAppPairWrongCodeLocksAfterMaxAttempts(t *testing.T) {
	ps := newAppPairStore("", nil)
	pend := ps.beginPair("Phone", "Model", "android", nil)
	wrong := "000000"
	if pend.Code == wrong {
		wrong = "111111"
	}
	for i := 0; i < appPairMaxAttempts; i++ {
		_, _, err := ps.verifyPair(pend.RID, wrong)
		if err == nil {
			t.Fatalf("wrong code accepted")
		}
		pe, ok := err.(*appPairErr)
		if !ok {
			t.Fatalf("err type = %T", err)
		}
		wantFatal := i == appPairMaxAttempts-1
		if pe.Fatal != wantFatal {
			t.Fatalf("attempt %d fatal=%v want=%v (%s)", i, pe.Fatal, wantFatal, pe.Msg)
		}
	}
	if ps.snapshotPending() != nil {
		t.Fatalf("pending should be cleared after max attempts")
	}
	// 即便后来拿到原配对码，请求也已作废。
	if _, _, err := ps.verifyPair(pend.RID, pend.Code); err == nil {
		t.Fatalf("expired request should not verify")
	}
}
