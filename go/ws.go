// SPDX-License-Identifier: GPL-3.0-only
//
// ws.go: 极简 WebSocket（RFC 6455）服务端实现，只给本机界面用：
// 握手 + 单帧/分片读取 + 文本/二进制/关闭/心跳帧发送。省去第三方依赖。
package main

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

type wsConn struct {
	conn   net.Conn
	br     *bufio.Reader
	wmu    sync.Mutex
	closed bool
}

// wsUpgrade 完成 HTTP → WebSocket 升级握手。
func wsUpgrade(w http.ResponseWriter, r *http.Request) (*wsConn, error) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		http.Error(w, "websocket upgrade required", http.StatusUpgradeRequired)
		return nil, errors.New("not a websocket request")
	}
	key := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))
	if key == "" {
		http.Error(w, "missing Sec-WebSocket-Key", http.StatusBadRequest)
		return nil, errors.New("missing key")
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijack unsupported", http.StatusInternalServerError)
		return nil, errors.New("hijack unsupported")
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return nil, err
	}
	sum := sha1.Sum([]byte(key + wsGUID))
	accept := base64.StdEncoding.EncodeToString(sum[:])
	_ = conn.SetDeadline(time.Time{})
	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"
	if _, err := conn.Write([]byte(resp)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return &wsConn{conn: conn, br: rw.Reader}, nil
}

func (c *wsConn) writeFrameLocked(opcode byte, payload []byte) error {
	hdr := make([]byte, 0, 10)
	hdr = append(hdr, 0x80|opcode)
	n := len(payload)
	switch {
	case n < 126:
		hdr = append(hdr, byte(n))
	case n <= 0xFFFF:
		hdr = append(hdr, 126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, 127)
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(n))
		hdr = append(hdr, b[:]...)
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(6 * time.Second))
	if _, err := c.conn.Write(hdr); err != nil {
		return err
	}
	if n > 0 {
		if _, err := c.conn.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

// writeFrame 发送一帧（服务端 → 客户端，不加掩码）。
func (c *wsConn) writeFrame(opcode byte, payload []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.closed {
		return errors.New("ws closed")
	}
	return c.writeFrameLocked(opcode, payload)
}

func (c *wsConn) writeText(s string) error   { return c.writeFrame(0x1, []byte(s)) }
func (c *wsConn) writeBinary(b []byte) error { return c.writeFrame(0x2, b) }

// close 发关闭帧（尽力而为）并关闭底层连接。
func (c *wsConn) close() {
	c.wmu.Lock()
	if !c.closed {
		c.closed = true
		_ = c.writeFrameLocked(0x8, []byte{0x03, 0xE8})
	}
	c.wmu.Unlock()
	_ = c.conn.Close()
}

// readMessage 读取一条完整的文本/二进制消息；自动处理 ping/pong 和分片。
func (c *wsConn) readMessage() (opcode byte, data []byte, err error) {
	var msgOp byte
	var buf []byte
	for {
		var h [2]byte
		if _, err = io.ReadFull(c.br, h[:]); err != nil {
			return 0, nil, err
		}
		fin := h[0]&0x80 != 0
		op := h[0] & 0x0F
		masked := h[1]&0x80 != 0
		n := uint64(h[1] & 0x7F)
		switch n {
		case 126:
			var e [2]byte
			if _, err = io.ReadFull(c.br, e[:]); err != nil {
				return 0, nil, err
			}
			n = uint64(binary.BigEndian.Uint16(e[:]))
		case 127:
			var e [8]byte
			if _, err = io.ReadFull(c.br, e[:]); err != nil {
				return 0, nil, err
			}
			n = binary.BigEndian.Uint64(e[:])
		}
		if n > 4<<20 {
			return 0, nil, errors.New("ws frame too large")
		}
		var mask [4]byte
		if masked {
			if _, err = io.ReadFull(c.br, mask[:]); err != nil {
				return 0, nil, err
			}
		}
		p := make([]byte, n)
		if n > 0 {
			if _, err = io.ReadFull(c.br, p); err != nil {
				return 0, nil, err
			}
		}
		if masked {
			for i := range p {
				p[i] ^= mask[i&3]
			}
		}
		switch op {
		case 0x8: // close
			return 0x8, p, nil
		case 0x9: // ping → pong
			_ = c.writeFrame(0xA, p)
			continue
		case 0xA: // pong
			continue
		case 0x0: // continuation
			buf = append(buf, p...)
			if fin {
				return msgOp, buf, nil
			}
		default: // text / binary
			msgOp = op
			buf = append(buf[:0], p...)
			if fin {
				return msgOp, buf, nil
			}
		}
	}
}
