// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/nacl/box"
	"golang.org/x/crypto/nacl/secretbox"
)

func newLoopbackTestApp(t *testing.T) *uiApp {
	t.Helper()
	t.Setenv("LOCALAPPDATA", t.TempDir())
	dir := t.TempDir()
	_, ipnet, _ := net.ParseCIDR("127.0.0.0/8")
	lan := &lanInfo{Name: "loopback", Address: "127.0.0.1", Prefix: 8, Network: ipnet, Broadcast: net.ParseIP("127.255.255.255")}
	app := newUIApp(commonFlags{name: "TEST-PC"}, lan, &Identity{}, filepath.Join(dir, "received"), filepath.Join(dir, "outbox"), 0)
	t.Cleanup(func() {
		app.stopWebShare(false)
		app.stopLocalSend(false)
		app.cancel()
	})
	return app
}

// wsTestClient 模拟手机浏览器：自己生成 X25519 密钥、用令牌认证握手，然后用共享密钥加解密所有请求。
type wsTestClient struct {
	t     *testing.T
	base  string
	token string
	priv  *[32]byte
	pub   *[32]byte
	key   [32]byte
	sid   string
}

func wsTestHandshake(t *testing.T, base string) *wsTestClient {
	t.Helper()
	token := base[strings.Index(base, "/w/")+3:]
	token = strings.TrimSuffix(token, "/")
	tkey := wsTokenKey(token)
	pub, priv, err := box.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pkB := base64.StdEncoding.EncodeToString(pub[:])
	mac := base64.StdEncoding.EncodeToString(wsMAC("lb-hs-c1:"+pkB, tkey))
	body, _ := json.Marshal(map[string]string{"pk": pkB, "mac": mac})
	resp, err := http.Post(base+"api/hs", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("handshake: %v", err)
	}
	defer resp.Body.Close()
	var hs struct {
		OK  bool   `json:"ok"`
		SID string `json:"sid"`
		PK  string `json:"pk"`
		MAC string `json:"mac"`
		Err string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&hs); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || !hs.OK || len(hs.SID) < 16 {
		t.Fatalf("handshake failed: status=%d %+v", resp.StatusCode, hs)
	}
	if hs.MAC != base64.StdEncoding.EncodeToString(wsMAC("lb-hs-s1:"+hs.PK, tkey)) {
		t.Fatal("server handshake MAC mismatch")
	}
	spkB, err := base64.StdEncoding.DecodeString(hs.PK)
	if err != nil || len(spkB) != 32 {
		t.Fatalf("bad server pubkey: %v", err)
	}
	var spk [32]byte
	copy(spk[:], spkB)
	c := &wsTestClient{t: t, base: base, token: token, priv: priv, pub: pub, sid: hs.SID}
	box.Precompute(&c.key, &spk, priv)
	return c
}

func (c *wsTestClient) seal(obj any) []byte {
	c.t.Helper()
	plain, err := json.Marshal(obj)
	if err != nil {
		c.t.Fatal(err)
	}
	var nonce [24]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		c.t.Fatal(err)
	}
	sealed := secretbox.Seal(nil, plain, &nonce, &c.key)
	body, _ := json.Marshal(map[string]any{"n": base64.StdEncoding.EncodeToString(nonce[:]), "d": base64.StdEncoding.EncodeToString(sealed)})
	return body
}

// post 发一个加密信封请求；返回原始响应（调用方负责关闭）。
func (c *wsTestClient) post(path string, obj any, sid string) *http.Response {
	c.t.Helper()
	req, err := http.NewRequest(http.MethodPost, c.base+path, bytes.NewReader(c.seal(obj)))
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if sid != "" {
		req.Header.Set("X-LB-Sid", sid)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatalf("POST %s: %v", path, err)
	}
	return resp
}

// postEnc 发加密请求并解开加密响应到 out。
func (c *wsTestClient) postEnc(path string, obj any, out any) {
	c.t.Helper()
	resp := c.post(path, obj, c.sid)
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(resp.Body)
		c.t.Fatalf("POST %s: status=%d body=%s", path, resp.StatusCode, b)
	}
	var env struct {
		OK bool   `json:"ok"`
		N  string `json:"n"`
		D  string `json:"d"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		c.t.Fatalf("POST %s: decode envelope: %v", path, err)
	}
	if !env.OK {
		c.t.Fatalf("POST %s: not ok", path)
	}
	nb, _ := base64.StdEncoding.DecodeString(env.N)
	ct, _ := base64.StdEncoding.DecodeString(env.D)
	var nonce [24]byte
	copy(nonce[:], nb)
	plain, ok := secretbox.Open(nil, ct, &nonce, &c.key)
	if !ok {
		c.t.Fatalf("POST %s: response decryption failed", path)
	}
	if out != nil {
		if err := json.Unmarshal(plain, out); err != nil {
			c.t.Fatalf("POST %s: unmarshal plain: %v", path, err)
		}
	}
}

func (c *wsTestClient) putChunk(fid string, off int, plain []byte) int {
	c.t.Helper()
	var nonce [24]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		c.t.Fatal(err)
	}
	body := make([]byte, 24, 24+len(plain)+secretbox.Overhead)
	copy(body, nonce[:])
	body = secretbox.Seal(body, plain, &nonce, &c.key)
	req, err := http.NewRequest(http.MethodPost, c.base+"api/e2e/ul/chunk", bytes.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("X-LB-Sid", c.sid)
	req.Header.Set("X-LB-Fid", fid)
	req.Header.Set("X-LB-Off", strconv.Itoa(off))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatalf("chunk: %v", err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

// upload 按 1 MiB 分片加密上传一个文件，返回服务器最终保存的文件名。
func (c *wsTestClient) upload(bid string, idx, count int, name string, data []byte) string {
	c.t.Helper()
	var init struct {
		Fid string `json:"fid"`
	}
	c.postEnc("api/e2e/ul/init", map[string]any{"bid": bid, "idx": idx, "count": count, "name": name, "size": len(data)}, &init)
	if init.Fid == "" {
		c.t.Fatal("init: empty fid")
	}
	for off := 0; off < len(data); off += wsChunkMax {
		end := off + wsChunkMax
		if end > len(data) {
			end = len(data)
		}
		if st := c.putChunk(init.Fid, off, data[off:end]); st != 200 {
			c.t.Fatalf("chunk at %d: status=%d", off, st)
		}
	}
	var done struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
	}
	c.postEnc("api/e2e/ul/done", map[string]any{"fid": init.Fid}, &done)
	if done.Size != int64(len(data)) {
		c.t.Fatalf("done size=%d want %d", done.Size, len(data))
	}
	return done.Name
}

func TestWebSharePageUploadDownload(t *testing.T) {
	app := newLoopbackTestApp(t)
	if err := app.startWebShare(); err != nil {
		t.Fatalf("startWebShare: %v", err)
	}
	info := app.webShareInfo()
	if info["running"] != true || info["e2e"] != true {
		t.Fatalf("webshare not running/e2e: %v", info)
	}
	base := info["url"].(string)
	if !strings.HasPrefix(base, "http://127.0.0.1:") || !strings.Contains(base, "/w/") || !strings.HasSuffix(base, "/") {
		t.Fatalf("unexpected webshare url: %q", base)
	}

	// 1) 手机打开页面：品牌图标、端到端加密说明、内嵌 nacl，且没有未替换的占位符
	resp, err := http.Get(base)
	if err != nil {
		t.Fatalf("GET page: %v", err)
	}
	pageB, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	page := string(pageB)
	if resp.StatusCode != 200 || !strings.Contains(page, "光埠快传 · 网页互传") || !strings.Contains(page, "TEST-PC") {
		t.Fatalf("unexpected page: status=%d body=%q", resp.StatusCode, page[:min(len(page), 200)])
	}
	for _, want := range []string{`src="assets/icon.png"`, "端到端加密", "不会保存到除本机以外", "nacl", "X25519"} {
		if !strings.Contains(page, want) {
			t.Fatalf("page missing %q", want)
		}
	}
	for _, raw := range []string{"{{TOKEN}}", "{{NAME}}", "{{NACL}}"} {
		if strings.Contains(page, raw) {
			t.Fatalf("page still contains raw placeholder %s", raw)
		}
	}
	// 图标路由：与主界面同一张应用图标
	iconResp, err := http.Get(base + "assets/icon.png")
	if err != nil {
		t.Fatalf("GET icon: %v", err)
	}
	iconB, _ := io.ReadAll(iconResp.Body)
	iconResp.Body.Close()
	if iconResp.StatusCode != 200 || !bytes.Equal(iconB, appIconPNG) {
		t.Fatalf("webshare icon mismatch: status=%d len=%d vs %d", iconResp.StatusCode, len(iconB), len(appIconPNG))
	}

	// 2) 错令牌访问被拒
	if r, err := http.Get(strings.Replace(base, "/w/", "/w/ffffffffffffffff/", 1)); err != nil {
		t.Fatalf("wrong token: %v", err)
	} else {
		r.Body.Close()
		if r.StatusCode != 404 {
			t.Fatalf("wrong token should 404, got %d", r.StatusCode)
		}
	}

	// 3) 没有会话 / 伪造握手被拒
	if r, err := http.Get(base + "api/e2e/list"); err == nil {
		r.Body.Close()
		if r.StatusCode != http.StatusMethodNotAllowed && r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("list without session should be rejected, got %d", r.StatusCode)
		}
	}
	badResp, err := http.Post(base+"api/hs", "application/json", strings.NewReader(`{"pk":"AAAA","mac":"AAAA"}`))
	if err != nil {
		t.Fatal(err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest && badResp.StatusCode != http.StatusForbidden {
		t.Fatalf("bad handshake should be rejected, got %d", badResp.StatusCode)
	}
	// 公钥长度正确但 MAC 是伪造的（不知道链接令牌）→ 403
	pub, _, _ := box.GenerateKey(rand.Reader)
	fakePK := base64.StdEncoding.EncodeToString(pub[:])
	fakeMAC := base64.StdEncoding.EncodeToString(make([]byte, 32))
	fb, _ := json.Marshal(map[string]string{"pk": fakePK, "mac": fakeMAC})
	if r, err := http.Post(base+"api/hs", "application/json", bytes.NewReader(fb)); err != nil || r.StatusCode != http.StatusForbidden {
		if r != nil {
			r.Body.Close()
		}
		t.Fatalf("forged handshake should be 403, got %v %v", r, err)
	}

	// 4) 正常握手 → 建立端到端加密会话
	c := wsTestHandshake(t, base)
	// 错误的会话 ID 被拒
	if r := c.post("api/e2e/list", map[string]any{}, "deadbeef"); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad sid should be 401, got %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	// 密文被篡改 → 400（用会校验请求体的下载接口来验证）
	tampered := c.seal(map[string]any{"name": "x", "off": 0, "len": 1})
	tampered = bytes.Replace(tampered, []byte(`"d":"`), []byte(`"d":"A`), 1)
	req, _ := http.NewRequest(http.MethodPost, base+"api/e2e/dl", bytes.NewReader(tampered))
	req.Header.Set("X-LB-Sid", c.sid)
	if r, err := http.DefaultClient.Do(req); err != nil || r.StatusCode != http.StatusBadRequest {
		if r != nil {
			r.Body.Close()
		}
		t.Fatalf("tampered envelope should be 400, got %v %v", r, err)
	} else {
		r.Body.Close()
	}

	// 5) 加密上传：一批 2 个文件（其中一个 1.5 MiB 跨分片、一个中文名小文件）
	big := make([]byte, wsChunkMax+wsChunkMax/2)
	for i := range big {
		big[i] = byte(i*31 + 7)
	}
	small := []byte("来自手机的照片数据 photo-bytes")
	savedBig := c.upload("batchA", 0, 2, "大视频.bin", big)
	savedSmall := c.upload("batchA", 1, 2, "手机照片.txt", small)
	if savedBig != "大视频.bin" || savedSmall != "手机照片.txt" {
		t.Fatalf("unexpected saved names: %q %q", savedBig, savedSmall)
	}
	for name, want := range map[string][]byte{"大视频.bin": big, "手机照片.txt": small} {
		got, err := os.ReadFile(filepath.Join(app.recvDir, name))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("saved file %s mismatch: err=%v len=%d want=%d", name, err, len(got), len(want))
		}
	}
	// 临时 .part 文件都已清理
	if ents, _ := os.ReadDir(app.recvDir); len(ents) != 2 {
		t.Fatalf("recvDir should hold exactly 2 files, got %d", len(ents))
	}
	// Dock 里出现一张网页互传接收卡：端到端加密、平均速度已算出
	var webCard *uiTransfer
	for _, x := range app.snapshotTransfers() {
		if x.Kind == "web" && x.Dir == "recv" {
			cp := x
			webCard = &cp
		}
	}
	if webCard == nil || webCard.State != "done" || webCard.Count != 2 || len(webCard.Saved) != 2 {
		t.Fatalf("missing web transfer card: %+v", webCard)
	}
	if !webCard.Enc || webCard.Proto == "" || webCard.Message != "已保存 · 端到端加密" {
		t.Fatalf("web card missing proto/enc/message: %+v", webCard)
	}

	// 6) 分片乱序 → 409，服务端中止并删除临时文件、卡片标为失败
	var init struct {
		Fid string `json:"fid"`
	}
	c.postEnc("api/e2e/ul/init", map[string]any{"bid": "batchBad", "idx": 0, "count": 1, "name": "bad.bin", "size": 100}, &init)
	if st := c.putChunk(init.Fid, 10, []byte("hello")); st != http.StatusConflict {
		t.Fatalf("out-of-order chunk should 409, got %d", st)
	}
	// 再传同一 fid → 404（已中止）
	if st := c.putChunk(init.Fid, 0, []byte("hello")); st != http.StatusNotFound {
		t.Fatalf("aborted upload should be gone, got %d", st)
	}
	// 分片内容超出声明大小 → 400 并中止
	c.postEnc("api/e2e/ul/init", map[string]any{"bid": "batchBad2", "idx": 0, "count": 1, "name": "bad2.bin", "size": 2}, &init)
	if st := c.putChunk(init.Fid, 0, []byte("too-large")); st != http.StatusBadRequest {
		t.Fatalf("oversized chunk should 400, got %d", st)
	}
	// 主动取消
	c.postEnc("api/e2e/ul/init", map[string]any{"bid": "batchAbort", "idx": 0, "count": 1, "name": "abort.bin", "size": 10}, &init)
	c.postEnc("api/e2e/ul/abort", map[string]any{"fid": init.Fid}, nil)

	// 7) 加密清单 + 加密分片下载
	var list struct {
		Name  string        `json:"name"`
		Files []wsFileEntry `json:"files"`
	}
	c.postEnc("api/e2e/list", map[string]any{}, &list)
	if len(list.Files) != 2 {
		t.Fatalf("list want 2 files, got %+v", list)
	}
	// 下载小文件（1 片）与大文件（跨 2 片）
	got := c.download(savedBig)
	if !bytes.Equal(got, big) {
		t.Fatalf("download mismatch: got %d bytes want %d", len(got), len(big))
	}
	gotSmall := c.download(savedSmall)
	if !bytes.Equal(gotSmall, small) {
		t.Fatalf("download small mismatch: %q", gotSmall)
	}

	// 路径穿越被拒（即使是合法会话）
	if r := c.post("api/e2e/dl", map[string]any{"name": "../config.json", "off": 0, "len": 16}, c.sid); r.StatusCode != http.StatusNotFound {
		t.Fatalf("traversal should 404, got %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	if _, ok := app.wsResolveFile(`..\x`); ok {
		t.Fatal("backslash path must be rejected")
	}
	// 上传文件名里的路径成分被剥掉（保存名只剩 evil.txt；这里传 0 字节文件并马上取消）
	var evil struct {
		Fid string `json:"fid"`
	}
	c.postEnc("api/e2e/ul/init", map[string]any{"bid": "x", "idx": 0, "count": 1, "name": `..\..\evil.txt`, "size": 0}, &evil)
	if evil.Fid == "" {
		t.Fatal("init with traversal name should be sanitized and accepted")
	}
	c.postEnc("api/e2e/ul/abort", map[string]any{"fid": evil.Fid}, nil)
	if _, err := os.Stat(filepath.Join(app.recvDir, "evil.txt")); err == nil {
		t.Fatal("aborted traversal upload must not create a file")
	}

	// 8) 主界面二维码 PNG
	srv := httptest.NewServer(app.routes())
	defer srv.Close()
	qr, err := http.Get(srv.URL + "/api/web/qr")
	if err != nil {
		t.Fatal(err)
	}
	qb, _ := io.ReadAll(qr.Body)
	qr.Body.Close()
	if qr.StatusCode != 200 || len(qb) < 100 || !bytes.HasPrefix(qb, []byte{0x89, 'P', 'N', 'G'}) {
		t.Fatalf("qr png invalid: status=%d len=%d", qr.StatusCode, len(qb))
	}

	// 9) 开关：关掉后页面/二维码不可用、加密会话清空，打开恢复（且旧会话不认）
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
	off := post("/api/webshare", `{"on":false}`)
	if off["ok"] != true || off["webshare"].(map[string]any)["running"] != false {
		t.Fatalf("webshare off failed: %v", off)
	}
	if r, err := http.Get(srv.URL + "/api/web/qr"); err == nil {
		code := r.StatusCode
		r.Body.Close()
		if code != 404 {
			t.Fatalf("qr should be 404 when off, got %d", code)
		}
	}
	on := post("/api/webshare", `{"on":true}`)
	if on["ok"] != true || on["webshare"].(map[string]any)["running"] != true {
		t.Fatalf("webshare on failed: %v", on)
	}
	_ = time.Now()
}

// download 用加密分片把文件完整取回并在客户端解密拼起来。
func (c *wsTestClient) download(name string) []byte {
	c.t.Helper()
	var out []byte
	off := int64(0)
	for {
		env := c.seal(map[string]any{"name": name, "off": off, "len": wsChunkMax})
		req, _ := http.NewRequest(http.MethodPost, c.base+"api/e2e/dl", bytes.NewReader(env))
		req.Header.Set("X-LB-Sid", c.sid)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			c.t.Fatalf("dl %s: %v", name, err)
		}
		if resp.StatusCode != 200 {
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			c.t.Fatalf("dl %s: status=%d body=%s", name, resp.StatusCode, b)
		}
		data, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if len(data) < 24+secretbox.Overhead {
			c.t.Fatalf("dl %s: short chunk %d", name, len(data))
		}
		var nonce [24]byte
		copy(nonce[:], data[:24])
		pt, ok := secretbox.Open(nil, data[24:], &nonce, &c.key)
		if !ok {
			c.t.Fatalf("dl %s: chunk decryption failed", name)
		}
		out = append(out, pt...)
		off += int64(len(pt))
		if len(pt) == 0 || len(pt) < wsChunkMax {
			break
		}
	}
	return out
}

func TestWebShareStatePayload(t *testing.T) {
	app := newLoopbackTestApp(t)
	srv := httptest.NewServer(app.routes())
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var st map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	ws, _ := st["webshare"].(map[string]any)
	ls, _ := st["localsend"].(map[string]any)
	if ws == nil || ls == nil {
		t.Fatalf("state must carry webshare & localsend: %v", st)
	}
	if ws["enabled"] != true || ls["enabled"] != true {
		t.Fatalf("both services should default to enabled: ws=%v ls=%v", ws, ls)
	}
}
