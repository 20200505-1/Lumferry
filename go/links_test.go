// SPDX-License-Identifier: GPL-3.0-only
//
// links_test.go: 网址链接解析、去重与存储测试。
package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func httptestRecorderPost(t *testing.T, fn http.HandlerFunc, body string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	fn(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	return rec.Body.String()
}

func TestNormalizeLinkURL(t *testing.T) {
	good := map[string]string{
		"https://example.com/a?b=1": "https://example.com/a?b=1",
		"http://example.com":        "http://example.com",
		"www.example.com/path":      "https://www.example.com/path",
		"example.com":               "https://example.com",
		"  https://例子.测试/x  ":       "https://例子.测试/x",
	}
	for in, want := range good {
		got, ok := normalizeLinkURL(in)
		if !ok || got != want {
			t.Errorf("normalizeLinkURL(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	bad := []string{"", "ftp://example.com/x", "javascript:alert(1)", "file:///C:/a.txt", "not a url", "http://", "cmd://x"}
	for _, in := range bad {
		if got, ok := normalizeLinkURL(in); ok {
			t.Errorf("normalizeLinkURL(%q) unexpectedly ok: %q", in, got)
		}
	}
}

func TestExtractLinkURLs(t *testing.T) {
	text := "【标题】快看 https://example.com/a?b=1，还可以看 (www.example.org/doc)。\n重复 https://example.com/a?b=1\nsecond.example.net/path\nftp://bad.example.com\n"
	got := extractLinkURLs(text)
	want := []string{"https://example.com/a?b=1", "https://www.example.org/doc", "https://second.example.net/path"}
	if len(got) != len(want) {
		t.Fatalf("extractLinkURLs = %#v; want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("extract[%d] = %q; want %q (all=%#v)", i, got[i], want[i], got)
		}
	}
}

func TestLinkStore(t *testing.T) {
	ls := newLinkStore()
	a, ok := ls.add("https://example.com/1", "", "本机", "out")
	if !ok || a.Title != "example.com" || a.ID == "" {
		t.Fatalf("add a = %+v ok=%v", a, ok)
	}
	b, ok := ls.add("https://example.com/2", "第二条", "Mate", "in")
	if !ok {
		t.Fatalf("add b failed")
	}
	list := ls.list()
	if len(list) != 2 || list[0].ID != b.ID || list[1].ID != a.ID {
		t.Fatalf("list order = %#v", list)
	}
	if it, found := ls.get(b.ID); !found || it.URL != "https://example.com/2" {
		t.Fatalf("get b = %+v found=%v", it, found)
	}
	if _, ok := ls.add("not a link", "x", "本机", "out"); ok {
		t.Fatalf("invalid link accepted")
	}
	for i := 0; i < 80; i++ {
		_, _ = ls.add("https://example.com/fill/"+strings.Repeat("x", i%5), "", "本机", "out")
	}
	if len(ls.list()) != linkHistoryMax {
		t.Fatalf("history not capped: %d", len(ls.list()))
	}
	ls.clear()
	if len(ls.list()) != 0 {
		t.Fatalf("clear failed")
	}
}

func TestLinkSendErrors(t *testing.T) {
	m := newMirrorManager(nil)
	rec := httptestRecorderPost(t, m.handleLinkSend, `{"text":"https://example.com"}`)
	if !strings.Contains(rec, `"ok":false`) || !strings.Contains(rec, "尚未连入") {
		t.Fatalf("no-peer send = %s", rec)
	}
	rec = httptestRecorderPost(t, m.handleLinkSend, `{"text":"ftp://example.com/x"}`)
	if !strings.Contains(rec, `"ok":false`) || !strings.Contains(rec, "没有识别到有效链接") {
		t.Fatalf("invalid url send = %s", rec)
	}
}
