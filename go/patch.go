// SPDX-License-Identifier: GPL-3.0-only
//
// patch.go: LBPATCH1 二进制增量补丁（内容定义分块 FastCDC 风格）。
//
// 思路：把旧文件按内容特征切成 128 B–8 KB 的块并建立 SHA-256 索引，再用同样的
// 切块器扫描新文件；能匹配的块输出 COPY(旧偏移,长度)，匹配不上的连续字节输出
// LITERAL。切块边界只取决于块尾部内容，因此插入/删除少量字节后仍能迅速重新对齐，
// 只传输真正变化的区域。补丁头同时记录旧/新文件大小与 SHA-256，应用前校验旧文件、
// 应用后校验新文件，任何不匹配都会拒绝落地。
package main

import (
	"bufio"
	"bytes"
	"compress/flate"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
)

const (
	patchMagic   = "LBPATCH1"
	patchHdrSize = 8 + 8 + 8 + 32 + 32

	cdcMin  = 64
	cdcMax  = 4096
	cdcMask = (1 << 9) - 1 // 平均块大小约 512 B，能贴合 Go 二进制里细碎的函数与数据段

	patchOpEnd     byte = 0
	patchOpCopy    byte = 1
	patchOpLiteral byte = 2

	patchMaxOutput = 512 << 20 // 防御异常补丁：最大 512 MB
)

var cdcGear [256]uint64

func init() {
	// splitmix64 生成固定齿轮表，保证生成端与校验端切块结果完全一致。
	x := uint64(0x4c696e6b4265616d) // "LinkBeam"
	for i := range cdcGear {
		x += 0x9e3779b97f4a7c15
		z := x
		z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
		z = (z ^ (z >> 27)) * 0x94d049bb133111eb
		cdcGear[i] = z ^ (z >> 31)
	}
}

// cdcCut 返回从 data 起点开始的下一个块长度（数据不足时返回剩余长度）。
func cdcCut(data []byte) int {
	n := len(data)
	if n <= cdcMin {
		return n
	}
	limit := n
	if limit > cdcMax {
		limit = cdcMax
	}
	var h uint64
	for i := 0; i < limit; i++ {
		h = (h << 1) + cdcGear[data[i]]
		if i+1 >= cdcMin && ((h>>40)&cdcMask) == 0 {
			return i + 1
		}
	}
	return limit
}

type patchChunkRef struct {
	off uint64
	len uint32
}

// MakePatch 生成把 oldData 变为 newData 的 LBPATCH1 补丁。
func MakePatch(oldData, newData []byte) ([]byte, error) {
	if uint64(len(newData)) > patchMaxOutput {
		return nil, fmt.Errorf("新文件过大：%d 字节", len(newData))
	}
	index := make(map[[32]byte]patchChunkRef, len(oldData)/(cdcMin*4)+1)
	for off := 0; off < len(oldData); {
		n := cdcCut(oldData[off:])
		sum := sha256.Sum256(oldData[off : off+n])
		if _, exists := index[sum]; !exists {
			index[sum] = patchChunkRef{off: uint64(off), len: uint32(n)}
		}
		off += n
	}

	var ops bytes.Buffer
	ops.Grow(len(newData)/8 + 4096)

	var lit []byte
	var pendingCopy *struct {
		src uint64
		len uint32
	}
	flushLiteral := func() {
		if len(lit) == 0 {
			return
		}
		ops.WriteByte(patchOpLiteral)
		writeU32(&ops, uint32(len(lit)))
		ops.Write(lit)
		lit = lit[:0]
	}
	flushCopy := func() {
		if pendingCopy == nil {
			return
		}
		ops.WriteByte(patchOpCopy)
		writeU64(&ops, pendingCopy.src)
		writeU32(&ops, pendingCopy.len)
		pendingCopy = nil
	}

	for off := 0; off < len(newData); {
		n := cdcCut(newData[off:])
		chunk := newData[off : off+n]
		sum := sha256.Sum256(chunk)
		if ref, ok := index[sum]; ok && int(ref.len) == n {
			flushLiteral()
			// 与上一段 COPY 在旧文件和新文件里都连续 → 合并成一段。
			if pendingCopy != nil && pendingCopy.src+uint64(pendingCopy.len) == ref.off {
				pendingCopy.len += uint32(n)
			} else {
				flushCopy()
				pendingCopy = &struct {
					src uint64
					len uint32
				}{src: ref.off, len: uint32(n)}
			}
		} else {
			flushCopy()
			lit = append(lit, chunk...)
		}
		off += n
	}
	flushLiteral()
	flushCopy()
	ops.WriteByte(patchOpEnd)

	var out bytes.Buffer
	out.Grow(patchHdrSize + ops.Len()/2 + 1024)
	out.WriteString(patchMagic)
	writeU64(&out, uint64(len(oldData)))
	writeU64(&out, uint64(len(newData)))
	oldSum := sha256.Sum256(oldData)
	newSum := sha256.Sum256(newData)
	out.Write(oldSum[:])
	out.Write(newSum[:])
	// 操作流用 deflate 压缩：大量 COPY 描述符与零填充/对齐字节可显著瘦身。
	zw, err := flate.NewWriter(&out, flate.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := zw.Write(ops.Bytes()); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// ApplyPatch 校验补丁头、旧文件摘要，重建新文件并校验新文件摘要。
func ApplyPatch(oldData, patch []byte) ([]byte, error) {
	if len(patch) < patchHdrSize+1 {
		return nil, errors.New("补丁文件过短或已损坏")
	}
	if string(patch[:8]) != patchMagic {
		return nil, errors.New("不是有效的 LBPATCH1 补丁")
	}
	oldSize := binary.LittleEndian.Uint64(patch[8:16])
	newSize := binary.LittleEndian.Uint64(patch[16:24])
	wantOld := patch[24:56]
	wantNew := patch[56:88]
	if oldSize != uint64(len(oldData)) {
		return nil, fmt.Errorf("当前版本文件大小不匹配（期望 %d，实际 %d），可能不是同一版本", oldSize, len(oldData))
	}
	if newSize > patchMaxOutput {
		return nil, fmt.Errorf("补丁目标大小异常：%d 字节", newSize)
	}
	gotOld := sha256.Sum256(oldData)
	if !bytes.Equal(gotOld[:], wantOld) {
		return nil, errors.New("当前程序校验失败：补丁与已安装版本不匹配，请改用完整安装包")
	}

	out := make([]byte, 0, int(newSize))
	zr := flate.NewReader(bytes.NewReader(patch[patchHdrSize:]))
	defer zr.Close()
	r := bufio.NewReader(zr)
	for {
		op, err := r.ReadByte()
		if err != nil {
			if err == io.EOF {
				return nil, errors.New("补丁数据不完整")
			}
			return nil, errors.New("补丁数据损坏：" + err.Error())
		}
		switch op {
		case patchOpEnd:
			if _, err := r.ReadByte(); err != io.EOF {
				return nil, errors.New("补丁尾部存在多余数据")
			}
			if uint64(len(out)) != newSize {
				return nil, fmt.Errorf("补丁输出大小不符（期望 %d，实际 %d）", newSize, len(out))
			}
			gotNew := sha256.Sum256(out)
			if !bytes.Equal(gotNew[:], wantNew) {
				return nil, errors.New("更新后的程序校验失败，已中止安装")
			}
			return out, nil
		case patchOpCopy:
			var hdr [12]byte
			if _, err := io.ReadFull(r, hdr[:]); err != nil {
				return nil, errors.New("补丁 COPY 段损坏")
			}
			src := binary.LittleEndian.Uint64(hdr[0:8])
			n := uint64(binary.LittleEndian.Uint32(hdr[8:12]))
			if n == 0 || n > oldSize || src+n > oldSize || uint64(len(out))+n > newSize {
				return nil, errors.New("补丁 COPY 段越界")
			}
			out = append(out, oldData[src:src+n]...)
		case patchOpLiteral:
			var hdr [4]byte
			if _, err := io.ReadFull(r, hdr[:]); err != nil {
				return nil, errors.New("补丁 LITERAL 段损坏")
			}
			n := uint64(binary.LittleEndian.Uint32(hdr[:]))
			if n == 0 || n > patchMaxOutput || uint64(len(out))+n > newSize {
				return nil, errors.New("补丁 LITERAL 段越界")
			}
			buf := make([]byte, n)
			if _, err := io.ReadFull(r, buf); err != nil {
				return nil, errors.New("补丁 LITERAL 段不完整")
			}
			out = append(out, buf...)
		default:
			return nil, fmt.Errorf("未知补丁操作码 0x%02x", op)
		}
	}
}

func writeU32(w *bytes.Buffer, v uint32) {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	w.Write(b[:])
}

func writeU64(w *bytes.Buffer, v uint64) {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], v)
	w.Write(b[:])
}

func cmdMakePatch(args []string) int {
	if len(args) != 3 {
		fmt.Fprintln(os.Stderr, "用法: Lumferry patch <旧exe> <新exe> <输出.patch>")
		return 2
	}
	oldData, err := os.ReadFile(args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, "读取旧文件失败:", err)
		return 1
	}
	newData, err := os.ReadFile(args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, "读取新文件失败:", err)
		return 1
	}
	p, err := MakePatch(oldData, newData)
	if err != nil {
		fmt.Fprintln(os.Stderr, "生成补丁失败:", err)
		return 1
	}
	if err := os.WriteFile(args[2], p, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "写入补丁失败:", err)
		return 1
	}
	fmt.Printf("补丁已生成：%s（%d 字节，为新文件的 %.1f%%）\n", args[2], len(p), float64(len(p))*100/float64(len(newData)))
	return 0
}

func cmdApplyPatch(args []string) int {
	if len(args) != 3 {
		fmt.Fprintln(os.Stderr, "用法: Lumferry applypatch <旧exe> <补丁> <输出exe>")
		return 2
	}
	oldData, err := os.ReadFile(args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, "读取旧文件失败:", err)
		return 1
	}
	p, err := os.ReadFile(args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, "读取补丁失败:", err)
		return 1
	}
	out, err := ApplyPatch(oldData, p)
	if err != nil {
		fmt.Fprintln(os.Stderr, "应用补丁失败:", err)
		return 1
	}
	if err := os.WriteFile(args[2], out, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "写入新文件失败:", err)
		return 1
	}
	fmt.Printf("补丁应用成功：%s（%d 字节）\n", args[2], len(out))
	return 0
}
