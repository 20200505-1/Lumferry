// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseSysCastState(t *testing.T) {
	raw := []byte(`{"pid":4321,"state":"streaming","pcName":"PC-1","friendlyName":"PC-1","device":"Mate 70","pin":"1234","quality":"ultra","qualityLabel":"超清 1080P","suggested":true,"suggestedW":1920,"suggestedH":1080,"suggestedMbps":24,"suggestedText":"超清 1080P · 24 Mbps","videoW":1920,"videoH":1080,"error":"","updated":1798377897}`)
	st := parseSysCastState(raw)
	if st.PID != 4321 || st.State != "streaming" || st.Device != "Mate 70" || st.Pin != "1234" {
		t.Fatalf("parseSysCastState basic = %#v", st)
	}
	if !st.Suggested || st.SuggestedW != 1920 || st.SuggestedH != 1080 || st.SuggestedMbps != 24 {
		t.Fatalf("parseSysCastState quality = %#v", st)
	}
	if st.VideoW != 1920 || st.VideoH != 1080 || st.Updated != 1798377897 {
		t.Fatalf("parseSysCastState video = %#v", st)
	}
	empty := parseSysCastState([]byte("not-json"))
	if empty.State != "" || empty.PID != 0 {
		t.Fatalf("parseSysCastState invalid json = %#v", empty)
	}
}

func TestSysCastInfoSelfReceiverFields(t *testing.T) {
	app, _ := newTestUIApp(t)
	info := app.systemCast.info()
	for _, k := range []string{
		"supported", "receiverInstalled", "running", "pcName", "reason", "receiverName",
		"selfReceiver", "state", "connectedDevice", "pin", "quality", "qualityLabel",
		"suggested", "suggestedWidth", "suggestedHeight", "suggestedBitrateMbps",
		"suggestedText", "videoWidth", "videoHeight",
	} {
		if _, ok := info[k]; !ok {
			t.Fatalf("systemcast info missing %q: %#v", k, info)
		}
	}
	if info["selfReceiver"] != true {
		t.Fatalf("selfReceiver = %#v", info["selfReceiver"])
	}
	if info["receiverName"] != "光埠快传 · 自研无线投屏" {
		t.Fatalf("receiverName = %#v", info["receiverName"])
	}
}

func TestSysCastActionFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LOCALAPPDATA", dir)
	want := filepath.Join(dir, "Lumferry", "run", "cast_action.txt")
	if got := sysCastActionPath(); got != want {
		t.Fatalf("sysCastActionPath = %q, want %q", got, want)
	}
	if err := writeSysCastAction(" quick-connect "); err != nil {
		t.Fatalf("writeSysCastAction: %v", err)
	}
	raw, err := os.ReadFile(want)
	if err != nil {
		t.Fatalf("read action file: %v", err)
	}
	if strings.TrimSpace(string(raw)) != sysCastActionQuickConnect {
		t.Fatalf("action file = %q", string(raw))
	}
	// 覆盖已存在的动作文件也必须成功。
	if err := writeSysCastAction("quick-connect"); err != nil {
		t.Fatalf("overwrite action file: %v", err)
	}
	if _, err := os.Stat(want + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("tmp action file should be cleaned up, stat err=%v", err)
	}
	if err := writeSysCastAction("   "); err == nil {
		t.Fatal("empty action should be rejected")
	}
}
