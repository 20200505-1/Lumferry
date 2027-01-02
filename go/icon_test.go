// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"bytes"
	"image/png"
	"testing"
)

// 新版品牌图标（2026-12-24）：1024×1024 浅蓝渐变圆角方块 + 白色纸飞机与环绕弧箭头，
// 四角透明、内容区不透明；内嵌资源与运行时 ICO 都由它生成。
func TestEmbeddedBrandIconNew(t *testing.T) {
	img, err := png.DecodeConfig(bytes.NewReader(appIconPNG))
	if err != nil {
		t.Fatalf("内嵌图标不是有效 PNG: %v", err)
	}
	if img.Width != 1024 || img.Height != 1024 {
		t.Fatalf("内嵌图标尺寸=%dx%d，期望 1024x1024", img.Width, img.Height)
	}
	rgba, err := decodeAppIcon()
	if err != nil {
		t.Fatalf("decodeAppIcon: %v", err)
	}
	if a := rgba.RGBAAt(0, 0).A; a != 0 {
		t.Fatalf("图标左上角应透明，alpha=%d", a)
	}
	if a := rgba.RGBAAt(1023, 1023).A; a != 0 {
		t.Fatalf("图标右下角应透明，alpha=%d", a)
	}
	if c := rgba.RGBAAt(512, 2); c.A != 255 {
		t.Fatalf("图标顶部中心应不透明，alpha=%d", c.A)
	}
	// 加深后的天青蓝品牌底（旧版浅蓝 R≈158）：保持天青蓝相，但蓝通道高、红通道适中、不过亮
	c := rgba.RGBAAt(512, 512)
	if c.A != 255 || c.R > 125 || c.G < 120 || c.G > 190 || c.B < 200 {
		t.Fatalf("图标中心颜色不像加深后的天青蓝渐变: %+v", c)
	}
}

func TestAppICOScalesWithAlpha(t *testing.T) {
	ico, err := buildAppICO()
	if err != nil {
		t.Fatalf("buildAppICO: %v", err)
	}
	if len(ico) < 50000 || !bytes.HasPrefix(ico, []byte{0, 0, 1, 0, 6, 0}) {
		t.Fatalf("ICO 头部或大小异常: len=%d", len(ico))
	}
	src, err := decodeAppIcon()
	if err != nil {
		t.Fatalf("decodeAppIcon: %v", err)
	}
	small := scaleIconBox(src, 16)
	if small.Bounds().Dx() != 16 || small.Bounds().Dy() != 16 {
		t.Fatalf("缩放尺寸异常: %v", small.Bounds())
	}
	if a := small.RGBAAt(0, 0).A; a >= 128 {
		t.Fatalf("16px 缩略图圆角应保留透明，alpha=%d", a)
	}
	if c := small.RGBAAt(8, 8); c.A != 255 {
		t.Fatalf("16px 缩略图中心应不透明，alpha=%d", c.A)
	}
}
