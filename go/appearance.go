// SPDX-License-Identifier: GPL-3.0-only
//
// appearance.go: 外观设置后端——主题色调色板（主界面与网页互传页共用同一套算法）与
// 自定义背景图片的保存 / 读取 / 删除。背景图片只存本机 %LOCALAPPDATA%\Lumferry\background.jpg。
package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	defaultAccent = "#0a76ff"
	bgModeCover   = "cover"
	bgModeContain = "contain"
	maxBgBytes    = 12 << 20
)

var (
	accentHexRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	bgFileMu    sync.Mutex
)

// cleanAccent 校验用户提交的主题色：空串表示恢复默认；否则必须是 #RRGGBB。
func cleanAccent(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", true
	}
	if !accentHexRe.MatchString(s) {
		return "", false
	}
	return strings.ToLower(s), true
}

type rgbColor struct{ r, g, b float64 }

func hexToRGB(s string) (rgbColor, bool) {
	if len(s) != 7 || s[0] != '#' {
		return rgbColor{}, false
	}
	var v [3]float64
	for i := 0; i < 3; i++ {
		hi := hexNibble(s[1+i*2])
		lo := hexNibble(s[2+i*2])
		if hi < 0 || lo < 0 {
			return rgbColor{}, false
		}
		v[i] = float64(hi*16 + lo)
	}
	return rgbColor{v[0], v[1], v[2]}, true
}

func hexNibble(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}

func (c rgbColor) hex() string {
	return fmt.Sprintf("#%02x%02x%02x", clampByte(c.r), clampByte(c.g), clampByte(c.b))
}

func (c rgbColor) css() string {
	return fmt.Sprintf("%d,%d,%d", clampByte(c.r), clampByte(c.g), clampByte(c.b))
}

func clampByte(v float64) int {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return int(math.Round(v))
}

func mixRGB(a, b rgbColor, t float64) rgbColor {
	return rgbColor{a.r + (b.r-a.r)*t, a.g + (b.g-a.g)*t, a.b + (b.b-a.b)*t}
}

func rgbToHSL(c rgbColor) (h, s, l float64) {
	r, g, b := c.r/255, c.g/255, c.b/255
	mx, mn := math.Max(r, math.Max(g, b)), math.Min(r, math.Min(g, b))
	l = (mx + mn) / 2
	if mx == mn {
		return 0, 0, l
	}
	d := mx - mn
	if l > 0.5 {
		s = d / (2 - mx - mn)
	} else {
		s = d / (mx + mn)
	}
	switch mx {
	case r:
		h = (g - b) / d
		if g < b {
			h += 6
		}
	case g:
		h = (b-r)/d + 2
	default:
		h = (r-g)/d + 4
	}
	return h * 60, s, l
}

func hslToRGB(h, s, l float64) rgbColor {
	h = math.Mod(math.Mod(h, 360)+360, 360)
	if s <= 0 {
		v := l * 255
		return rgbColor{v, v, v}
	}
	c := (1 - math.Abs(2*l-1)) * s
	x := c * (1 - math.Abs(math.Mod(h/60, 2)-1))
	m := l - c/2
	var r, g, b float64
	switch {
	case h < 60:
		r, g, b = c, x, 0
	case h < 120:
		r, g, b = x, c, 0
	case h < 180:
		r, g, b = 0, c, x
	case h < 240:
		r, g, b = 0, x, c
	case h < 300:
		r, g, b = x, 0, c
	default:
		r, g, b = c, 0, x
	}
	return rgbColor{(r + m) * 255, (g + m) * 255, (b + m) * 255}
}

// accentPalette 由用户选择的主题色派生整套界面用色（与 index.html 的 applyAccent 算法逐项一致）。
type accentPalette struct {
	Accent, Hi, Strong, Deep, Acc2   string
	Soft, Tint1, Tint2               string
	Dis1, Dis2, Dis3                 string
	B1, B2, B3, B4                   string
	AccR, HiR, StrongR, DeepR, Acc2R string
}

func buildPalette(accent string) accentPalette {
	hex, ok := cleanAccent(accent)
	if !ok || hex == "" {
		hex = defaultAccent
	}
	c, ok := hexToRGB(hex)
	if !ok {
		c, _ = hexToRGB(defaultAccent)
	}
	h, s, l := rgbToHSL(c)
	// 把过亮 / 过暗 / 过灰的自定义色收敛到能撑起白色文字、白底可读的区间。
	if l > 0.58 {
		l = 0.56
	}
	if l < 0.34 {
		l = 0.38
	}
	if s > 0.05 && s < 0.45 {
		s = 0.45
	}
	acc := hslToRGB(h, s, l)
	hi := hslToRGB(h, s, math.Min(0.72, l+0.08))
	strong := hslToRGB(h, s, math.Max(0.16, l-0.12))
	acc2 := hslToRGB(h+32, s*0.95, math.Max(0.20, math.Min(0.70, l-0.03)))
	deep := mixRGB(acc, rgbColor{11, 28, 58}, 0.62)
	white := rgbColor{255, 255, 255}
	soft := mixRGB(acc, white, 0.86)
	tint1 := mixRGB(acc, white, 0.90)
	tint2 := mixRGB(acc, white, 0.80)
	dis1 := mixRGB(acc, rgbColor{219, 231, 251}, 0.42)
	dis2 := mixRGB(acc, white, 0.26)
	dis3 := mixRGB(acc2, white, 0.28)
	b1 := hslToRGB(h, math.Min(1, s*0.95), 0.72)
	b2 := hslToRGB(h+48, 0.85, 0.72)
	b3 := hslToRGB(h-40, 0.75, 0.70)
	b4 := hslToRGB(h+110, 0.80, 0.74)
	return accentPalette{
		Accent: acc.hex(), Hi: hi.hex(), Strong: strong.hex(), Deep: deep.hex(), Acc2: acc2.hex(),
		Soft: soft.hex(), Tint1: tint1.hex(), Tint2: tint2.hex(),
		Dis1: dis1.hex(), Dis2: dis2.hex(), Dis3: dis3.hex(),
		B1: b1.hex(), B2: b2.hex(), B3: b3.hex(), B4: b4.hex(),
		AccR: acc.css(), HiR: hi.css(), StrongR: strong.css(), DeepR: deep.css(), Acc2R: acc2.css(),
	}
}

// cssVars 生成网页互传页用的 CSS 变量块（只包含颜色字面量，无用户输入）。
func (p accentPalette) cssVars() string {
	return fmt.Sprintf(":root{--acc:%s;--acc-hi:%s;--acc-strong:%s;--acc-deep:%s;--acc-2:%s;--acc-soft:%s;"+
		"--tint1:%s;--tint2:%s;--dis1:%s;--dis2:%s;--dis3:%s;--b1c:%s;--b2c:%s;--b3c:%s;--b4c:%s;"+
		"--acc-rgb:%s;--acc-hi-rgb:%s;--acc-strong-rgb:%s;--acc-deep-rgb:%s;--acc-2-rgb:%s}",
		p.Accent, p.Hi, p.Strong, p.Deep, p.Acc2, p.Soft,
		p.Tint1, p.Tint2, p.Dis1, p.Dis2, p.Dis3, p.B1, p.B2, p.B3, p.B4,
		p.AccR, p.HiR, p.StrongR, p.DeepR, p.Acc2R)
}

// ---- 自定义背景图片 ----

func backgroundPath() string {
	return filepath.Join(hwshareDataDir(), "background.jpg")
}

func backgroundState() (exists bool, ver int64) {
	st, err := os.Stat(backgroundPath())
	if err != nil || st.IsDir() || st.Size() == 0 {
		return false, 0
	}
	return true, st.ModTime().UnixMilli()
}

func backgroundURL() string {
	if ok, ver := backgroundState(); ok {
		return fmt.Sprintf("/api/background?v=%d", ver)
	}
	return ""
}

func (a *uiApp) handleBackground(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		ok, _ := backgroundState()
		if !ok {
			http.NotFound(w, r)
			return
		}
		data, err := os.ReadFile(backgroundPath())
		if err != nil {
			http.NotFound(w, r)
			return
		}
		ct := http.DetectContentType(data)
		if !strings.HasPrefix(ct, "image/") {
			ct = "image/jpeg"
		}
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Method == http.MethodHead {
			return
		}
		_, _ = w.Write(data)
	case http.MethodPost:
		a.handleBackgroundUpload(w, r)
	case http.MethodDelete:
		a.handleBackgroundDelete(w)
	default:
		http.Error(w, "GET/POST/DELETE only", http.StatusMethodNotAllowed)
	}
}

// handleBackgroundUpload 接收前端裁剪后的 JPEG / PNG（data URL），校验后原子写入本机数据目录。
func (a *uiApp) handleBackgroundUpload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 24<<20)
	var req struct {
		Data string `json:"data"`
		Mode string `json:"mode"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, errors.New("背景图片数据无效（可能超过 20 MB 上限）"))
		return
	}
	raw := strings.TrimSpace(req.Data)
	comma := strings.IndexByte(raw, ',')
	if comma < 0 || !strings.HasPrefix(raw, "data:image/") || !strings.Contains(raw[:comma], ";base64") {
		writeAPIError(w, errors.New("背景图片需要是 base64 编码的 JPEG / PNG"))
		return
	}
	img, err := base64.StdEncoding.DecodeString(raw[comma+1:])
	if err != nil {
		writeAPIError(w, errors.New("背景图片解码失败，请重新选择图片"))
		return
	}
	if len(img) < 64 {
		writeAPIError(w, errors.New("图片内容为空，请重新选择图片"))
		return
	}
	if len(img) > maxBgBytes {
		writeAPIError(w, errors.New("图片过大（超过 12 MB），请换一张小一点的图片"))
		return
	}
	cfgImg, format, err := image.DecodeConfig(bytes.NewReader(img))
	if err != nil || (format != "jpeg" && format != "png") {
		writeAPIError(w, errors.New("仅支持 JPEG / PNG 背景图片"))
		return
	}
	if cfgImg.Width < 64 || cfgImg.Height < 64 {
		writeAPIError(w, errors.New("图片尺寸太小（至少 64×64）"))
		return
	}
	if cfgImg.Width > 8192 || cfgImg.Height > 8192 {
		writeAPIError(w, errors.New("图片尺寸过大（最大 8192×8192）"))
		return
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode != "" && mode != bgModeCover && mode != bgModeContain {
		writeAPIError(w, errors.New("背景显示方式只能是铺满窗口或完整适应"))
		return
	}
	configMu.Lock()
	cfg := loadConfigLocked()
	configMu.Unlock()
	if mode != "" {
		cfg.BgMode = mode
	} else if cfg.BgMode == "" {
		cfg.BgMode = bgModeCover
	}
	p := backgroundPath()
	bgFileMu.Lock()
	err = os.MkdirAll(filepath.Dir(p), 0o755)
	var tmp string
	if err == nil {
		tmp = fmt.Sprintf("%s.tmp%d", p, time.Now().UnixNano())
		err = os.WriteFile(tmp, img, 0o600)
	}
	if err == nil {
		_ = os.Remove(p)
		err = os.Rename(tmp, p)
	}
	if err != nil && tmp != "" {
		_ = os.Remove(tmp)
	}
	bgFileMu.Unlock()
	if err != nil {
		writeAPIError(w, errors.New("保存背景失败："+err.Error()))
		return
	}
	if err := saveConfig(cfg); err != nil {
		writeAPIError(w, errors.New("保存设置失败："+err.Error()))
		return
	}
	a.hub.publish("settings", a.settingsPayload())
	writeAPIOK(w, map[string]any{"settings": a.settingsPayload()})
}

func (a *uiApp) handleBackgroundDelete(w http.ResponseWriter) {
	bgFileMu.Lock()
	_ = os.Remove(backgroundPath())
	bgFileMu.Unlock()
	configMu.Lock()
	cfg := loadConfigLocked()
	configMu.Unlock()
	cfg.BgMode, cfg.BgVeil, cfg.BgBlur = "", 0, 0
	if err := saveConfig(cfg); err != nil {
		writeAPIError(w, errors.New("保存设置失败："+err.Error()))
		return
	}
	a.hub.publish("settings", a.settingsPayload())
	writeAPIOK(w, map[string]any{"settings": a.settingsPayload()})
}
