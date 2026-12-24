// SPDX-License-Identifier: GPL-3.0-only
//
// appearance_test.go: 主题色调色板 + 外观设置接口 + 自定义背景上传/读取/删除的单元测试。
package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestAccentPalette(t *testing.T) {
	hexRe := regexp.MustCompile(`^#[0-9a-f]{6}$`)
	def := buildPalette("")
	if def.Accent != defaultAccent {
		t.Fatalf("default accent = %q want %q", def.Accent, defaultAccent)
	}
	if def.Deep == def.Accent || def.Acc2 == def.Accent || def.Hi == def.Accent {
		t.Fatalf("derived colors should differ from base: %+v", def)
	}
	for _, p := range []accentPalette{def, buildPalette("#6d5cf6"), buildPalette("#12a463"), buildPalette("#f26a1b"), buildPalette("not-a-color"), buildPalette("#ffffff"), buildPalette("#000000")} {
		for name, v := range map[string]string{
			"accent": p.Accent, "hi": p.Hi, "strong": p.Strong, "deep": p.Deep, "acc2": p.Acc2,
			"soft": p.Soft, "tint1": p.Tint1, "tint2": p.Tint2, "dis1": p.Dis1, "dis2": p.Dis2, "dis3": p.Dis3,
			"b1": p.B1, "b2": p.B2, "b3": p.B3, "b4": p.B4,
		} {
			if !hexRe.MatchString(v) {
				t.Fatalf("%s = %q is not #rrggbb", name, v)
			}
		}
		css := p.cssVars()
		if !strings.Contains(css, "--acc:"+p.Accent) || strings.ContainsAny(css, "<>\"") {
			t.Fatalf("cssVars bad: %s", css)
		}
	}
	// 非法颜色回退默认；不同预设产生不同主色
	if got := buildPalette("oops").Accent; got != def.Accent {
		t.Fatalf("invalid accent should fall back to default, got %s", got)
	}
	if buildPalette("#6d5cf6").Accent == buildPalette("#12a463").Accent {
		t.Fatal("different presets must produce different accents")
	}
	// 过亮 / 过灰自定义色会被收敛到可读区间（纯白不应还是 #ffffff）
	if buildPalette("#ffffff").Accent == "#ffffff" {
		t.Fatal("pure white accent should be clamped to a readable tone")
	}
}

func TestSettingsAppearance(t *testing.T) {
	app := newLoopbackTestApp(t)
	srv := httptest.NewServer(app.routes())
	defer srv.Close()
	post := func(payload string) map[string]any {
		r, err := http.Post(srv.URL+"/api/settings", "application/json", strings.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		return m
	}

	// 默认外观
	st := app.settingsPayload()
	if st["accent"] != defaultAccent || st["accentCustom"] != false || st["bgExists"] != false || st["bgUrl"] != "" {
		t.Fatalf("default appearance mismatch: %v", st)
	}

	// 非法颜色 / 非法模式 / 越界滑杆全部拒绝
	for _, bad := range []string{
		`{"accent":"red"}`,
		`{"accent":"#12345"}`,
		`{"bgMode":"stretch"}`,
		`{"bgVeil":120}`,
		`{"bgBlur":-1}`,
	} {
		if m := post(bad); m["ok"] == true {
			t.Fatalf("payload %s should be rejected: %v", bad, m)
		}
	}
	if cfg := loadConfig(); cfg.Accent != "" || cfg.BgMode != "" || cfg.BgVeil != 0 || cfg.BgBlur != 0 {
		t.Fatalf("rejected payloads must not persist: %+v", cfg)
	}

	// 设置主题色（大小写规整）+ 背景特效参数
	m := post(`{"accent":"#6D5CF6","bgMode":"contain","bgVeil":35,"bgBlur":8}`)
	if m["ok"] != true {
		t.Fatalf("save appearance failed: %v", m)
	}
	st = app.settingsPayload()
	if st["accent"] != "#6d5cf6" || st["accentCustom"] != true || st["bgMode"] != "contain" || st["bgVeil"] != 35 || st["bgBlur"] != 8 {
		t.Fatalf("appearance not applied: %v", st)
	}
	if cfg := loadConfig(); cfg.Accent != "#6d5cf6" || cfg.BgMode != "contain" || cfg.BgVeil != 35 || cfg.BgBlur != 8 {
		t.Fatalf("config not persisted: %+v", cfg)
	}
	// 恢复默认蓝
	if m := post(`{"accent":""}`); m["ok"] != true {
		t.Fatalf("reset accent failed: %v", m)
	}
	if st := app.settingsPayload(); st["accent"] != defaultAccent || st["accentCustom"] != false {
		t.Fatalf("accent reset mismatch: %v", st)
	}
}

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 255 / w), uint8(y * 255 / h), 180, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestBackgroundUpload(t *testing.T) {
	app := newLoopbackTestApp(t)
	srv := httptest.NewServer(app.routes())
	defer srv.Close()
	postUpload := func(dataURL, mode string) map[string]any {
		body, _ := json.Marshal(map[string]string{"data": dataURL, "mode": mode})
		r, err := http.Post(srv.URL+"/api/background", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		return m
	}

	pngBytes := makeTestPNG(t, 96, 96)
	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)

	// 非法输入
	if m := postUpload("not-a-data-url", "cover"); m["ok"] == true {
		t.Fatalf("bad data url should be rejected: %v", m)
	}
	if m := postUpload("data:image/png;base64,"+base64.StdEncoding.EncodeToString([]byte("tiny")), "cover"); m["ok"] == true {
		t.Fatalf("tiny payload should be rejected: %v", m)
	}
	if m := postUpload(dataURL, "stretch"); m["ok"] == true {
		t.Fatalf("bad mode should be rejected: %v", m)
	}
	// 96×96 太小：应提示尺寸太小（至少 64×64 是通过的，所以这里验证 8×8 被拒）
	small := "data:image/png;base64," + base64.StdEncoding.EncodeToString(makeTestPNG(t, 16, 16))
	if m := postUpload(small, "cover"); m["ok"] == true {
		t.Fatalf("16x16 image should be rejected: %v", m)
	}
	if ok, _ := backgroundState(); ok {
		t.Fatal("failed uploads must not create a background file")
	}

	// 正常上传（contain）
	m := postUpload(dataURL, "contain")
	if m["ok"] != true {
		t.Fatalf("upload failed: %v", m)
	}
	st := app.settingsPayload()
	if st["bgExists"] != true || st["bgMode"] != "contain" {
		t.Fatalf("settings after upload mismatch: %v", st)
	}
	bgURL, _ := st["bgUrl"].(string)
	if !strings.HasPrefix(bgURL, "/api/background?v=") {
		t.Fatalf("bgUrl = %q", bgURL)
	}
	if _, err := os.Stat(backgroundPath()); err != nil {
		t.Fatalf("background file missing: %v", err)
	}
	// GET 读回同样的字节
	resp, err := http.Get(srv.URL + "/api/background")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !bytes.Equal(got, pngBytes) {
		t.Fatalf("GET background status=%d len=%d want %d", resp.StatusCode, len(got), len(pngBytes))
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "image/png") {
		t.Fatalf("background content-type = %q", ct)
	}

	// 再上传一次（cover 覆盖）：版本号（mtime）变化让前端缓存失效，模式更新为 cover
	m2 := postUpload(dataURL, "cover")
	if m2["ok"] != true {
		t.Fatalf("second upload failed: %v", m2)
	}
	if st2 := app.settingsPayload(); st2["bgMode"] != "cover" {
		t.Fatalf("mode should switch to cover: %v", st2)
	}

	// 网页互传页注入主题色变量（跟随设置里的主题色）
	r0, err := http.Post(srv.URL+"/api/settings", "application/json", strings.NewReader(`{"accent":"#12a463"}`))
	if err != nil {
		t.Fatal(err)
	}
	r0.Body.Close()
	rec := httptest.NewRecorder()
	app.wsServePage(rec, "tok123")
	page := rec.Body.String()
	if strings.Contains(page, "{{ACCENT_CSS}}") || !strings.Contains(page, "--acc:#12a463") {
		t.Fatal("webshare page should embed accent CSS variables without leftover placeholder")
	}

	// DELETE 移除背景并清空外观参数
	req, _ := http.NewRequest(http.MethodDelete, srv.URL+"/api/background", nil)
	dresp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var dm map[string]any
	_ = json.NewDecoder(dresp.Body).Decode(&dm)
	dresp.Body.Close()
	if dm["ok"] != true {
		t.Fatalf("delete background failed: %v", dm)
	}
	if ok, _ := backgroundState(); ok {
		t.Fatal("background file should be removed")
	}
	st = app.settingsPayload()
	if st["bgExists"] != false || st["bgUrl"] != "" || st["bgMode"] != "" || st["bgVeil"] != 0 || st["bgBlur"] != 0 {
		t.Fatalf("settings after delete mismatch: %v", st)
	}
	if resp, _ := http.Get(srv.URL + "/api/background"); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET removed background status=%d want 404", resp.StatusCode)
	}
}
