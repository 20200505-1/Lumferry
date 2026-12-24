// SPDX-License-Identifier: GPL-3.0-only
//
// diag.go 记录接收端握手失败时的首帧摘要，排查“手机/平板连上来却被拒”的兼容性问题。
// 日志位置：%LOCALAPPDATA%\hwshare\logs\incoming.log（最多保留约 512KB，超出后重写）。

package main

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const diagMaxBytes = 512 << 10

var diagMu sync.Mutex

func diagLogPath() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "hwshare", "logs", "incoming.log")
}

func diagQuote(b []byte, max int) string {
	cut := bytes.TrimRight(b, "\x00")
	if len(cut) > max {
		cut = cut[:max]
	}
	ok := utf8.Valid(cut)
	if ok {
		for _, c := range cut {
			if c < 0x20 && c != '\n' && c != '\r' && c != '\t' {
				ok = false
				break
			}
		}
	}
	if ok {
		return strconv.QuoteToASCII(string(cut))
	}
	return "hex:" + hex.EncodeToString(cut)
}

// diagIncoming 追加一行：“时间 来源 错误 [首帧头 + 载荷摘要]”。
func diagIncoming(conn net.Conn, frame *softbusFrame, err error) {
	if err == nil {
		return
	}
	host := ""
	if conn != nil {
		host, _, _ = net.SplitHostPort(conn.RemoteAddr().String())
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s from=%s err=%s", time.Now().Format("2006-01-02 15:04:05.000"), host, diagQuote([]byte(err.Error()), 300))
	if frame != nil {
		fmt.Fprintf(&b, " magic=%#x module=%d seq=%d flags=%d size=%d payload=%s",
			frame.header.magic, frame.header.module, frame.header.sequence, frame.header.flags, len(frame.payload),
			diagQuote(frame.payload, 1024))
	}
	b.WriteByte('\n')

	diagMu.Lock()
	defer diagMu.Unlock()
	p := diagLogPath()
	if st, e := os.Stat(p); e == nil && st.Size() > diagMaxBytes {
		_ = os.Remove(p)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	_, _ = f.WriteString(b.String())
	_ = f.Close()
}
