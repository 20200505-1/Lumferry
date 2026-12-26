// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestAskPopupPageAndState(t *testing.T) {
	app, srv := newTestUIApp(t)

	app.showAsk(&rxAsk{ID: "ask1", Peer: "192.168.3.4", PeerName: "Mate 70 Pro", Count: 2, Total: 6503 * 1024 * 1024})

	// /api/state must expose the pending request so a freshly spawned popup can render it.
	resp, err := http.Get(srv.URL + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	var st struct {
		Ask *rxAsk `json:"ask"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if st.Ask == nil || st.Ask.ID != "ask1" || st.Ask.PeerName != "Mate 70 Pro" || st.Ask.Count != 2 {
		t.Fatalf("state.ask mismatch: %+v", st.Ask)
	}

	// Popup page carries the current accent and has no leftover template marker.
	pageResp, err := http.Get(srv.URL + "/ask-popup")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(pageResp.Body)
	pageResp.Body.Close()
	html := string(raw)
	if pageResp.StatusCode != 200 || !strings.Contains(html, "收到传输请求") || !strings.Contains(html, "askAccept") || !strings.Contains(html, "askDecline") {
		t.Fatalf("ask popup page malformed: status=%d", pageResp.StatusCode)
	}
	if !strings.Contains(html, "/api/events?surface=popup") {
		t.Fatal("ask popup page must identify its popup SSE surface")
	}
	if strings.Contains(html, "{{ACCENT_CSS}}") || !strings.Contains(html, "--acc:#0a76ff") {
		t.Fatal("ask popup page must embed the resolved accent palette")
	}

	// Stale clear must not drop a newer request; matching clear publishes null and state clears.
	app.showAsk(&rxAsk{ID: "ask2", Peer: "192.168.3.5", PeerName: "Pad", Count: 1, Total: 10})
	app.clearAsk("ask1")
	if cur := app.currentAsk(); cur == nil || cur.ID != "ask2" {
		t.Fatalf("stale clearAsk removed newer request: %+v", cur)
	}
	app.clearAsk("ask2")
	if cur := app.currentAsk(); cur != nil {
		t.Fatalf("clearAsk left request behind: %+v", cur)
	}
	stateResp, err := http.Get(srv.URL + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	var st2 map[string]any
	_ = json.NewDecoder(stateResp.Body).Decode(&st2)
	stateResp.Body.Close()
	if st2["ask"] != nil {
		t.Fatalf("state.ask should be null after clearing, got %v", st2["ask"])
	}

	// GET-only route.
	postResp, err := http.Post(srv.URL+"/ask-popup", "text/plain", strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	postResp.Body.Close()
	if postResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST /ask-popup status = %d, want 405", postResp.StatusCode)
	}
}

func TestAskDesktopCallback(t *testing.T) {
	app, _ := newTestUIApp(t)
	events := make(chan *rxAsk, 2)
	app.onAskChange = func(q *rxAsk) { events <- q }
	app.showAsk(&rxAsk{ID: "cb1", Peer: "10.0.0.9", PeerName: "Phone", Count: 1, Total: 1})
	select {
	case q := <-events:
		if q == nil || q.ID != "cb1" {
			t.Fatalf("desktop popup callback got %+v, want cb1", q)
		}
	case <-time.After(time.Second):
		t.Fatal("desktop popup callback was not invoked on showAsk")
	}
	app.clearAsk("cb1")
	select {
	case q := <-events:
		if q != nil {
			t.Fatalf("desktop popup callback on clear got %+v, want nil", q)
		}
	case <-time.After(time.Second):
		t.Fatal("desktop popup callback was not invoked on clearAsk")
	}
}

func TestAskPopupSurfaceLifecycle(t *testing.T) {
	app, srv := newTestUIApp(t)
	flags := func() (bool, bool) {
		resp, err := http.Get(srv.URL + "/api/state")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var st struct {
			Expected bool `json:"askPopupExpected"`
			Online   bool `json:"askPopupOnline"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
			t.Fatal(err)
		}
		return st.Expected, st.Online
	}

	if exp, on := flags(); exp || on {
		t.Fatalf("fresh app flags = expected:%v online:%v, want false/false", exp, on)
	}
	app.setAskPopupExpected(true)
	if exp, on := flags(); !exp || on {
		t.Fatalf("desktop expected flags = %v/%v, want true/false", exp, on)
	}
	app.showAsk(&rxAsk{ID: "ask-surface", Peer: "192.168.3.4", PeerName: "Mate 70 Pro", Count: 1, Total: 1024})

	// 全局提醒窗口连接自己的事件流后，主界面应看到在线，从而隐藏重复的内置确认弹窗。
	resp, err := http.Get(srv.URL + "/api/events?surface=popup")
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	closeBody := func() {
		if !closed {
			closed = true
			resp.Body.Close()
		}
	}
	defer closeBody()
	wait := func(want bool) bool {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if exp, on := app.askPopupStatus(); exp && on == want {
				return true
			}
			time.Sleep(15 * time.Millisecond)
		}
		return false
	}
	if !wait(true) {
		exp, on := app.askPopupStatus()
		t.Fatalf("popup SSE did not mark popup online: expected=%v online=%v", exp, on)
	}
	if exp, on := flags(); !exp || !on {
		t.Fatalf("state while popup online = %v/%v, want true/true", exp, on)
	}

	// 提醒窗口被关闭（连接断开）后应恢复离线，主界面才能回退显示内置弹窗。
	closeBody()
	if !wait(false) {
		exp, on := app.askPopupStatus()
		t.Fatalf("closing popup SSE did not mark popup offline: expected=%v online=%v", exp, on)
	}
	if exp, on := flags(); !exp || on {
		t.Fatalf("state after popup closed = %v/%v, want true/false", exp, on)
	}
	app.clearAsk("ask-surface")
}
