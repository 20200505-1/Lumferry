// SPDX-License-Identifier: GPL-3.0-only
//
// h264.go: 投屏用的最小 H.264 工具——Annex-B 起始码拆分、SPS 解析（拿分辨率
// 与 WebCodecs 需要的 avc1.PPCCLL codec 串）。旋转屏幕时 scrcpy 会重发新的
// SPS/PPS（config 包），客户端靠它更新画面尺寸。
package main

import (
	"errors"
	"fmt"
)

// splitAnnexB 把 Annex-B 字节流拆成 NAL 单元（不含起始码）。
func splitAnnexB(b []byte) [][]byte {
	var out [][]byte
	n := len(b)
	i := 0
	for i+3 <= n {
		if b[i] == 0 && b[i+1] == 0 {
			if b[i+2] == 1 {
				j := i + 3
				k := findAnnexBStart(b, j)
				if k > j {
					out = append(out, b[j:k])
				}
				i = k
				continue
			}
			if i+4 <= n && b[i+2] == 0 && b[i+3] == 1 {
				j := i + 4
				k := findAnnexBStart(b, j)
				if k > j {
					out = append(out, b[j:k])
				}
				i = k
				continue
			}
		}
		i++
	}
	return out
}

// extractAnnexBParamSets 从一帧 Annex-B H.264 中抽出 SPS(7)/PPS(8) 参数集并还原为带 4 字节起始码的字节流。
// 用于关键帧自带参数集（如 MediaCodec 把 SPS/PPS 前置到 IDR）时补存解码配置。
func extractAnnexBParamSets(b []byte) []byte {
	var out []byte
	for _, nal := range splitAnnexB(b) {
		if len(nal) == 0 {
			continue
		}
		t := nal[0] & 0x1F
		if t != 7 && t != 8 {
			continue
		}
		out = append(out, 0, 0, 0, 1)
		out = append(out, nal...)
	}
	return out
}

func findAnnexBStart(b []byte, from int) int {
	for i := from; i+2 < len(b); i++ {
		if b[i] != 0 || b[i+1] != 0 {
			continue
		}
		if b[i+2] == 1 {
			return i
		}
		if b[i+2] == 0 && i+3 < len(b) && b[i+3] == 1 {
			return i
		}
	}
	return len(b)
}

// nalToRBSP 去掉防竞争字节（00 00 03 → 00 00）。
func nalToRBSP(b []byte) []byte {
	out := make([]byte, 0, len(b))
	zeros := 0
	for _, c := range b {
		if zeros >= 2 && c == 3 {
			zeros = 0
			continue
		}
		out = append(out, c)
		if c == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return out
}

type bitReader struct {
	b   []byte
	pos int // 已读位数
}

func (r *bitReader) bit() (uint, bool) {
	if r.pos >= len(r.b)*8 {
		return 0, false
	}
	v := uint(r.b[r.pos>>3]>>(7-uint(r.pos&7))) & 1
	r.pos++
	return v, true
}

func (r *bitReader) bits(n int) (uint, bool) {
	if n <= 0 || n > 32 {
		return 0, n == 0
	}
	var v uint
	for i := 0; i < n; i++ {
		x, ok := r.bit()
		if !ok {
			return 0, false
		}
		v = v<<1 | x
	}
	return v, true
}

func (r *bitReader) ue() (uint, bool) {
	lz := 0
	for {
		x, ok := r.bit()
		if !ok {
			return 0, false
		}
		if x == 1 {
			break
		}
		lz++
		if lz > 31 {
			return 0, false
		}
	}
	var v uint
	if lz > 0 {
		x, ok := r.bits(lz)
		if !ok {
			return 0, false
		}
		v = x
	}
	return (1 << uint(lz)) - 1 + v, true
}

func (r *bitReader) se() (int, bool) {
	u, ok := r.ue()
	if !ok {
		return 0, false
	}
	if u&1 == 1 {
		return int(u+1) / 2, true
	}
	return -int(u / 2), true
}

// parseSPS 解析 H.264 SPS NAL（含 1 字节 NAL 头），返回可见宽高、codec 串。
func parseSPS(nal []byte) (w, h int, codec string, err error) {
	if len(nal) < 5 || nal[0]&0x1F != 7 {
		return 0, 0, "", errors.New("not an SPS NAL")
	}
	codec = fmt.Sprintf("avc1.%02X%02X%02X", nal[1], nal[2], nal[3])
	r := &bitReader{b: nalToRBSP(nal[1:])}
	profile, ok := r.bits(8)
	if !ok {
		return 0, 0, "", errors.New("short SPS")
	}
	if _, ok = r.bits(8); !ok {
		return 0, 0, "", errors.New("short SPS")
	}
	if _, ok = r.bits(8); !ok {
		return 0, 0, "", errors.New("short SPS")
	}
	if _, ok = r.ue(); !ok { // seq_parameter_set_id
		return 0, 0, "", errors.New("bad SPS")
	}
	chroma := uint(1) // 4:2:0
	separate := false
	switch profile {
	case 100, 110, 122, 244, 44, 83, 86, 118, 128, 138, 139, 134, 135:
		c, ok := r.ue()
		if !ok {
			return 0, 0, "", errors.New("bad SPS")
		}
		chroma = c
		if chroma == 3 {
			x, ok := r.bit()
			if !ok {
				return 0, 0, "", errors.New("bad SPS")
			}
			separate = x == 1
		}
		if _, ok = r.ue(); !ok { // bit_depth_luma_minus8
			return 0, 0, "", errors.New("bad SPS")
		}
		if _, ok = r.ue(); !ok { // bit_depth_chroma_minus8
			return 0, 0, "", errors.New("bad SPS")
		}
		if _, ok = r.bit(); !ok { // qpprime_y_zero_transform_bypass_flag
			return 0, 0, "", errors.New("bad SPS")
		}
		scaling, ok := r.bit()
		if !ok {
			return 0, 0, "", errors.New("bad SPS")
		}
		if scaling == 1 {
			cnt := 8
			if chroma == 3 {
				cnt = 12
			}
			for i := 0; i < cnt; i++ {
				present, ok := r.bit()
				if !ok {
					return 0, 0, "", errors.New("bad SPS")
				}
				if present == 0 {
					continue
				}
				size := 16
				if i >= 6 {
					size = 64
				}
				last, next := 8, 8
				for j := 0; j < size; j++ {
					if next != 0 {
						d, ok := r.se()
						if !ok {
							return 0, 0, "", errors.New("bad SPS")
						}
						next = (last + d + 256) % 256
					}
					if next != 0 {
						last = next
					}
				}
			}
		}
	}
	if _, ok = r.ue(); !ok { // log2_max_frame_num_minus4
		return 0, 0, "", errors.New("bad SPS")
	}
	pocType, ok := r.ue()
	if !ok {
		return 0, 0, "", errors.New("bad SPS")
	}
	if pocType == 0 {
		if _, ok = r.ue(); !ok {
			return 0, 0, "", errors.New("bad SPS")
		}
	} else if pocType == 1 {
		if _, ok = r.bit(); !ok {
			return 0, 0, "", errors.New("bad SPS")
		}
		if _, ok = r.se(); !ok {
			return 0, 0, "", errors.New("bad SPS")
		}
		if _, ok = r.se(); !ok {
			return 0, 0, "", errors.New("bad SPS")
		}
		n, ok := r.ue()
		if !ok || n > 255 {
			return 0, 0, "", errors.New("bad SPS")
		}
		for i := uint(0); i < n; i++ {
			if _, ok = r.se(); !ok {
				return 0, 0, "", errors.New("bad SPS")
			}
		}
	}
	if _, ok = r.ue(); !ok { // max_num_ref_frames
		return 0, 0, "", errors.New("bad SPS")
	}
	if _, ok = r.bit(); !ok { // gaps_in_frame_num_value_allowed_flag
		return 0, 0, "", errors.New("bad SPS")
	}
	wMbs, ok := r.ue()
	if !ok {
		return 0, 0, "", errors.New("bad SPS")
	}
	hMbs, ok := r.ue()
	if !ok {
		return 0, 0, "", errors.New("bad SPS")
	}
	frameOnly, ok := r.bit()
	if !ok {
		return 0, 0, "", errors.New("bad SPS")
	}
	if frameOnly == 0 {
		if _, ok = r.bit(); !ok { // mb_adaptive_frame_field_flag
			return 0, 0, "", errors.New("bad SPS")
		}
	}
	if _, ok = r.bit(); !ok { // direct_8x8_inference_flag
		return 0, 0, "", errors.New("bad SPS")
	}
	var cl, cr, ct, cb uint
	crop, ok := r.bit()
	if !ok {
		return 0, 0, "", errors.New("bad SPS")
	}
	if crop == 1 {
		if cl, ok = r.ue(); !ok {
			return 0, 0, "", errors.New("bad SPS")
		}
		if cr, ok = r.ue(); !ok {
			return 0, 0, "", errors.New("bad SPS")
		}
		if ct, ok = r.ue(); !ok {
			return 0, 0, "", errors.New("bad SPS")
		}
		if cb, ok = r.ue(); !ok {
			return 0, 0, "", errors.New("bad SPS")
		}
	}
	subW, subH := 1, 1
	if !separate {
		switch chroma {
		case 1:
			subW, subH = 2, 2
		case 2:
			subW, subH = 2, 1
		}
	}
	factor := int(2 - frameOnly)
	w = int(wMbs+1)*16 - int(cl+cr)*subW
	h = factor*(int(hMbs+1)*16) - int(ct+cb)*subH*factor
	if w < 16 || h < 16 || w > 8192 || h > 8192 {
		return 0, 0, "", errors.New("SPS dimensions out of range")
	}
	return w, h, codec, nil
}

// parseScrcpyConfig 从 scrcpy 的 config 包（SPS[+PPS]）解析画面尺寸与 codec 串。
func parseScrcpyConfig(payload []byte) (w, h int, codec string, ok bool) {
	for _, nal := range splitAnnexB(payload) {
		if len(nal) < 5 || nal[0]&0x1F != 7 {
			continue
		}
		aw, ah, ac, err := parseSPS(nal)
		if err == nil {
			return aw, ah, ac, true
		}
	}
	return 0, 0, "", false
}

// h264NALType 返回 NAL 单元类型（1 非 IDR 切片、5 IDR、7 SPS、8 PPS…）。
func h264NALType(nal []byte) byte {
	if len(nal) == 0 {
		return 0
	}
	return nal[0] & 0x1F
}
