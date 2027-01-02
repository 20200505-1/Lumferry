// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestSharePopupPageServesMiniSheet(t *testing.T) {
	a := &uiApp{}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/share-popup", nil)
	a.handleSharePopup(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /share-popup status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"发送到手机", "/api/send/share-pending", "/api/send/share-ack", "/api/state", "/api/send", "sharewin", "端到端加密"} {
		if !strings.Contains(body, want) {
			t.Errorf("share popup page missing %q", want)
		}
	}
	if strings.Contains(body, "{{ACCENT_CSS}}") {
		t.Errorf("accent css placeholder was not replaced")
	}
}

func TestSharePopupRejectsPost(t *testing.T) {
	a := &uiApp{}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/share-popup", strings.NewReader(""))
	a.handleSharePopup(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /share-popup status = %d, want 405", rec.Code)
	}
}

func TestShareQueueIsolatedFromMainPending(t *testing.T) {
	dir := t.TempDir()
	f := dir + string(os.PathSeparator) + "示例.txt"
	if err := os.WriteFile(f, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	popupShareSend.ack([]string{})
	popupShareSend.mu.Lock()
	popupShareSend.items = nil
	popupShareSend.mu.Unlock()

	items, _ := resolveShellSendPaths([]string{f}, 10)
	if len(items) != 1 {
		t.Fatalf("resolved items = %d, want 1", len(items))
	}
	if n := popupShareSend.add(items); n != 1 {
		t.Fatalf("popupShareSend.add = %d, want 1", n)
	}
	list := popupShareSend.list()
	if len(list) != 1 || list[0].Name != "示例.txt" {
		t.Fatalf("popupShareSend.list = %+v", list)
	}
	if got := (&uiApp{}).pendingSend.list(); len(got) != 0 {
		t.Fatalf("main pendingSend should stay empty, got %+v", got)
	}
	popupShareSend.ack([]string{list[0].ID})
	if got := popupShareSend.list(); len(got) != 0 {
		t.Fatalf("popupShareSend should be empty after ack, got %+v", got)
	}
}

func TestSendToShortcutPath(t *testing.T) {
	p := sendToShortcutPath()
	if p == "" || !strings.Contains(p, "SendTo") || !strings.HasSuffix(p, "光埠快传.lnk") {
		t.Fatalf("unexpected SendTo shortcut path: %q", p)
	}
}
