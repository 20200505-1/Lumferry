// SPDX-License-Identifier: GPL-3.0-only
//
// icon.go: 光埠快传 / Lumferry 的品牌图标（用户提供的浅蓝圆角方块 + 白色纸飞机 + 弧形箭头）。
// 图标 PNG 通过 go:embed 打进可执行文件：
//   - 运行时生成 %LOCALAPPDATA%\Lumferry\app.ico（256/128/64/48/32/16），供托盘与窗口使用；
//   - UI 通过 /assets/icon.png 取图，显示在左上角品牌位与 favicon；
//   - 构建前可用 `Lumferry icon assets/app.ico` 导出 ICO，再用 rsrc 嵌入 exe 文件图标。
package main

import (
	"bytes"
	_ "embed"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

//go:embed assets/icon.png
var appIconPNG []byte

// decodeAppIcon 把内嵌的 1024×1024 品牌图标解成 RGBA。
func decodeAppIcon() (*image.RGBA, error) {
	img, err := png.Decode(bytes.NewReader(appIconPNG))
	if err != nil {
		return nil, err
	}
	if rg, ok := img.(*image.RGBA); ok {
		return rg, nil
	}
	b := img.Bounds()
	rg := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			rg.Set(x-b.Min.X, y-b.Min.Y, img.At(x, y))
		}
	}
	return rg, nil
}

// scaleIconBox 用面积平均（盒式滤波）把 src 缩到 n×n。
// 颜色按 alpha 预乘后求平均、再反预乘，避免透明圆角边缘在缩小时混入黑/白边。
func scaleIconBox(src *image.RGBA, n int) *image.RGBA {
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	if sw == n && sh == n {
		return src
	}
	dst := image.NewRGBA(image.Rect(0, 0, n, n))
	for y := 0; y < n; y++ {
		y0 := y * sh / n
		y1 := (y + 1) * sh / n
		if y1 <= y0 {
			y1 = y0 + 1
		}
		if y1 > sh {
			y1 = sh
		}
		for x := 0; x < n; x++ {
			x0 := x * sw / n
			x1 := (x + 1) * sw / n
			if x1 <= x0 {
				x1 = x0 + 1
			}
			if x1 > sw {
				x1 = sw
			}
			var sr, sg, sb, sa float64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					c := src.RGBAAt(sx, sy)
					af := float64(c.A) / 255
					sr += float64(c.R) * af
					sg += float64(c.G) * af
					sb += float64(c.B) * af
					sa += af
				}
			}
			cnt := float64((y1 - y0) * (x1 - x0))
			alpha := sa / cnt
			var rr, gg, bb uint8
			if sa > 0 {
				rr = uint8(math.Min(255, math.Round(sr/sa)))
				gg = uint8(math.Min(255, math.Round(sg/sa)))
				bb = uint8(math.Min(255, math.Round(sb/sa)))
			}
			dst.SetRGBA(x, y, color.RGBA{
				R: rr, G: gg, B: bb,
				A: uint8(math.Round(alpha * 255)),
			})
		}
	}
	return dst
}

// writeICO 把若干帧（每帧 PNG 编码）写成 PNG-in-ICO。
func writeICO(w *bytes.Buffer, imgs []image.Image) error {
	var pngs [][]byte
	for _, im := range imgs {
		var b bytes.Buffer
		if err := png.Encode(&b, im); err != nil {
			return err
		}
		pngs = append(pngs, b.Bytes())
	}
	// ICONDIR
	w.Write([]byte{0, 0, 1, 0})
	n := len(imgs)
	w.Write([]byte{byte(n), 0})
	offset := uint32(6 + 16*n)
	for i, im := range imgs {
		b := im.Bounds()
		wd, ht := b.Dx(), b.Dy()
		if wd >= 256 {
			wd = 0
		}
		if ht >= 256 {
			ht = 0
		}
		w.Write([]byte{byte(wd), byte(ht), 0, 0, 1, 0, 32, 0})
		_ = writeBin32(w, uint32(len(pngs[i])))
		_ = writeBin32(w, offset)
		offset += uint32(len(pngs[i]))
	}
	for _, p := range pngs {
		w.Write(p)
	}
	return nil
}

func writeBin32(w *bytes.Buffer, v uint32) error {
	_, err := w.Write([]byte{byte(v), byte(v >> 8), byte(v >> 16), byte(v >> 24)})
	return err
}

// buildAppICO 从内嵌品牌图标生成多尺寸 ICO 字节（256/128/64/48/32/16）。
func buildAppICO() ([]byte, error) {
	src, err := decodeAppIcon()
	if err != nil {
		return nil, err
	}
	sizes := []int{256, 128, 64, 48, 32, 16}
	imgs := make([]image.Image, 0, len(sizes))
	for _, s := range sizes {
		imgs = append(imgs, scaleIconBox(src, s))
	}
	var buf bytes.Buffer
	if err := writeICO(&buf, imgs); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// cmdIcon 导出 app.ico（构建前给 rsrc 嵌入 exe 图标用）。
func cmdIcon(args []string) int {
	out := filepath.Join("assets", "app.ico")
	if len(args) > 0 && args[0] != "" {
		out = args[0]
	}
	data, err := buildAppICO()
	if err != nil {
		fmt.Fprintln(os.Stderr, "生成图标失败:", err)
		return 1
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "创建目录失败:", err)
		return 1
	}
	if err := os.WriteFile(out, data, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "写入失败:", err)
		return 1
	}
	fmt.Printf("已导出 %s（%d 字节）\n", out, len(data))
	return 0
}
