// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"golang.org/x/crypto/nacl/secretbox"
)

// downloadOutbox 用加密分片取回电脑发件箱里的文件。
func (c *wsTestClient) downloadOutbox(id string) []byte {
	c.t.Helper()
	var out []byte
	off := int64(0)
	for {
		env := c.seal(map[string]any{"id": id, "off": off, "len": wsChunkMax})
		req, _ := http.NewRequest(http.MethodPost, c.base+"api/e2e/outbox/dl", bytes.NewReader(env))
		req.Header.Set("X-LB-Sid", c.sid)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			c.t.Fatalf("outbox dl %s: %v", id, err)
		}
		if resp.StatusCode != 200 {
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			c.t.Fatalf("outbox dl %s: status=%d body=%s", id, resp.StatusCode, b)
		}
		data, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if len(data) < 24+16 {
			c.t.Fatalf("outbox dl %s: short chunk %d", id, len(data))
		}
		var nonce [24]byte
		copy(nonce[:], data[:24])
		pt, ok := secretbox.Open(nil, data[24:], &nonce, &c.key)
		if !ok {
			c.t.Fatalf("outbox dl %s: chunk decryption failed", id)
		}
		out = append(out, pt...)
		off += int64(len(pt))
		if len(pt) == 0 || len(pt) < wsChunkMax {
			break
		}
	}
	return out
}

func TestWebShareOutboxSendFileAndLink(t *testing.T) {
	app := newLoopbackTestApp(t)
	if err := app.startWebShare(); err != nil {
		t.Fatalf("startWebShare: %v", err)
	}
	info := app.webShareInfo()
	base := info["url"].(string)
	srv := httptest.NewServer(app.routes())
	defer srv.Close()

	postJSON := func(path, payload string) map[string]any {
		r, err := http.Post(srv.URL+path, "application/json", strings.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		return m
	}

	// 1) 电脑上传文件到发件箱（原始流）
	data := bytes.Repeat([]byte("lumferry-outbox-"), 90000) // ~1.5 MiB，跨两个加密分片
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/webshare/outbox/file?name="+url.QueryEscape("电脑资料.bin"), bytes.NewReader(data))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var up struct {
		OK      bool         `json:"ok"`
		Item    wsOutboxItem `json:"item"`
		ErrText string       `json:"error"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&up)
	resp.Body.Close()
	if resp.StatusCode != 200 || !up.OK || up.Item.ID == "" || up.Item.Size != int64(len(data)) || up.Item.Kind != "file" {
		t.Fatalf("outbox upload failed: status=%d %+v", resp.StatusCode, up)
	}

	// 2) 添加链接（含 www 前缀归一），非法链接 / 重复链接处理
	link := postJSON("/api/webshare/outbox/link", `{"url":"https://www.example.com/a?b=1"}`)
	if link["ok"] != true {
		t.Fatalf("outbox link failed: %v", link)
	}
	if item, _ := link["item"].(map[string]any); item == nil || item["kind"] != "link" || item["name"] != "example.com" {
		t.Fatalf("unexpected link item: %v", link)
	}
	again := postJSON("/api/webshare/outbox/link", `{"url":"https://www.example.com/a?b=1"}`)
	if again["ok"] != true {
		t.Fatalf("duplicate link failed: %v", again)
	}
	bad := postJSON("/api/webshare/outbox/link", `{"url":"not-a-url"}`)
	if bad["ok"] == true {
		t.Fatalf("invalid link should fail: %v", bad)
	}
	// 发件箱里的链接不重复
	items, _ := app.webShareInfo()["outbox"].([]wsOutboxItem)
	if len(items) != 2 {
		t.Fatalf("outbox want 2 items (file+link), got %+v", items)
	}
	var fileID, linkID, fileURL string
	for _, it := range items {
		if it.Kind == "file" {
			fileID = it.ID
		} else if it.Kind == "link" {
			linkID = it.ID
			fileURL = it.URL
		}
	}
	if fileID == "" || linkID == "" || fileURL != "https://www.example.com/a?b=1" {
		t.Fatalf("outbox item missing: %+v", items)
	}

	// 3) 手机浏览器加密清单能看到电脑发来的文件与链接
	c := wsTestHandshake(t, base)
	var list struct {
		Outbox []wsOutboxItem `json:"outbox"`
	}
	c.postEnc("api/e2e/list", map[string]any{}, &list)
	if len(list.Outbox) != 2 {
		t.Fatalf("phone outbox list want 2, got %+v", list.Outbox)
	}
	// 4) 加密下载电脑发来的文件
	got := c.downloadOutbox(fileID)
	if !bytes.Equal(got, data) {
		t.Fatalf("outbox download mismatch: got %d want %d", len(got), len(data))
	}
	// 链接条目不能走文件下载
	if r := c.post("api/e2e/outbox/dl", map[string]any{"id": linkID, "off": 0, "len": 1}, c.sid); r.StatusCode != http.StatusNotFound {
		t.Fatalf("link item download should 404, got %d", r.StatusCode)
	} else {
		r.Body.Close()
	}

	// 5) 删除文件条目：列表变 1，电脑端临时文件也被删除
	del := postJSON("/api/webshare/outbox/delete", `{"id":"`+fileID+`"}`)
	if del["ok"] != true {
		t.Fatalf("outbox delete failed: %v", del)
	}
	items, _ = app.webShareInfo()["outbox"].([]wsOutboxItem)
	if len(items) != 1 || items[0].ID != linkID {
		t.Fatalf("outbox after delete want only link, got %+v", items)
	}
	if ents, _ := os.ReadDir(app.wsOutboxDir()); len(ents) != 0 {
		t.Fatalf("outbox dir should be empty after delete, got %d entries", len(ents))
	}

	// 6) 关闭网页互传会清空发件箱和临时文件
	req2, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/webshare/outbox/file?name=x.txt", strings.NewReader("x"))
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil || resp2.StatusCode != 200 {
		t.Fatalf("second upload failed: %v %v", resp2, err)
	}
	resp2.Body.Close()
	off := postJSON("/api/webshare", `{"on":false}`)
	if off["ok"] != true {
		t.Fatalf("webshare off failed: %v", off)
	}
	if items, _ := app.webShareInfo()["outbox"].([]wsOutboxItem); len(items) != 0 {
		t.Fatalf("outbox should be cleared when webshare stops, got %+v", items)
	}
	if ents, _ := os.ReadDir(app.wsOutboxDir()); len(ents) != 0 {
		t.Fatalf("outbox dir should be empty after stop, got %d entries", len(ents))
	}
	// 关闭状态下发送被拒绝
	resp3, _ := http.Post(srv.URL+"/api/webshare/outbox/link", "application/json", strings.NewReader(`{"url":"https://example.com"}`))
	var offResp map[string]any
	_ = json.NewDecoder(resp3.Body).Decode(&offResp)
	resp3.Body.Close()
	if offResp["ok"] == true {
		t.Fatalf("outbox link while off should fail: %v", offResp)
	}

	// 7) 指定 IP 生成网页互传链接（热点接收页用）
	if u := app.webShareURLForIP("192.168.137.1"); u != "" {
		t.Fatalf("webShareURLForIP should be empty while off, got %q", u)
	}
	on := postJSON("/api/webshare", `{"on":true}`)
	if on["ok"] != true {
		t.Fatalf("webshare on failed: %v", on)
	}
	if u := app.webShareURLForIP("192.168.137.1"); !strings.HasPrefix(u, "http://192.168.137.1:") || !strings.Contains(u, "/w/") {
		t.Fatalf("hotspot web url invalid: %q", u)
	}
}
