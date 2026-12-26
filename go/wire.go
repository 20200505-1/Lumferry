// SPDX-License-Identifier: GPL-3.0-only
//
// Ported from nekodrop-huaweishare/src/wire.rs (GPL-3.0-only, nekodrop contributors)
// and anDrop's huawei runtime (GPL-3.0-only, anDrop contributors).
package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
	"unicode/utf16"
)

const (
	softbusMagic uint32 = 0xBABEFACE
	frameHeader         = 24
	frameLimit          = 65536
)

var errTimeout = errors.New("timeout")

func bad(format string, args ...any) error {
	return fmt.Errorf(format, args...)
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

func randomKey() [32]byte {
	var k [32]byte
	copy(k[:], randomBytes(32))
	return k
}

// jsonASCII serializes like Python's json.dumps(ensure_ascii=True): no spaces,
// no HTML escaping, non-ASCII as lowercase \uXXXX (UTF-16).
func jsonASCII(v any) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		panic(err)
	}
	raw := bytes.TrimRight(buf.Bytes(), "\n")
	var out bytes.Buffer
	for _, r := range string(raw) {
		if r < 0x80 {
			out.WriteByte(byte(r))
			continue
		}
		for _, u := range utf16.Encode([]rune{r}) {
			fmt.Fprintf(&out, "\\u%04x", u)
		}
	}
	return out.Bytes()
}

func parseJSONObject(data []byte) (map[string]any, error) {
	end := len(data)
	for end > 0 && data[end-1] == 0 {
		end--
	}
	dec := json.NewDecoder(bytes.NewReader(data[:end]))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, bad("expected a JSON object")
	}
	return obj, nil
}

func jsonStr(v any) (string, bool) {
	s, ok := v.(string)
	return s, ok
}

func jsonInt(v any) (int64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	i, err := n.Int64()
	return i, err == nil
}

func jsonIsNull(v any, ok bool) bool {
	return !ok || v == nil
}

// ---- SoftBus frame header ----

type softbusHeader struct {
	magic    uint32
	module   uint32
	sequence uint64
	flags    uint32
}

func newHeader(module uint32, sequence uint64) softbusHeader {
	return softbusHeader{magic: softbusMagic, module: module, sequence: sequence}
}

func (h softbusHeader) pack(payload []byte) []byte {
	out := make([]byte, frameHeader, frameHeader+len(payload))
	binary.LittleEndian.PutUint32(out[0:], h.magic)
	binary.LittleEndian.PutUint32(out[4:], h.module)
	binary.LittleEndian.PutUint64(out[8:], h.sequence)
	binary.LittleEndian.PutUint32(out[16:], h.flags)
	binary.LittleEndian.PutUint32(out[20:], uint32(len(payload)))
	out = append(out, payload...)
	return out
}

func unpackHeader(data []byte) (softbusHeader, uint32, bool) {
	if len(data) < frameHeader {
		return softbusHeader{}, 0, false
	}
	return softbusHeader{
		magic:    binary.LittleEndian.Uint32(data[0:]),
		module:   binary.LittleEndian.Uint32(data[4:]),
		sequence: binary.LittleEndian.Uint64(data[8:]),
		flags:    binary.LittleEndian.Uint32(data[16:]),
	}, binary.LittleEndian.Uint32(data[20:]), true
}

type softbusFrame struct {
	header  softbusHeader
	payload []byte
}

func readFrame(r io.Reader, wait time.Duration, setDeadline func(time.Time) error) (*softbusFrame, error) {
	if setDeadline != nil {
		_ = setDeadline(time.Now().Add(wait))
	}
	raw := make([]byte, frameHeader)
	if _, err := io.ReadFull(r, raw); err != nil {
		return nil, err
	}
	h, size, ok := unpackHeader(raw)
	if !ok || h.magic != softbusMagic || size > frameLimit {
		return nil, bad("invalid frame header")
	}
	payload := make([]byte, size)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	return &softbusFrame{header: h, payload: payload}, nil
}

func connFrameReader(conn net.Conn) func(time.Duration) (*softbusFrame, error) {
	return func(wait time.Duration) (*softbusFrame, error) {
		return readFrame(conn, wait, conn.SetReadDeadline)
	}
}

func writeAll(conn net.Conn, data []byte, wait time.Duration) error {
	if wait > 0 {
		_ = conn.SetWriteDeadline(time.Now().Add(wait))
	}
	_, err := conn.Write(data)
	return err
}

// ---- 7-bit varint (low first, top bit marks the last byte) ----

func appendVarint(out []byte, value int) []byte {
	for value >= 128 {
		out = append(out, byte(value&127))
		value >>= 7
	}
	out = append(out, byte(value)|128)
	return out
}

func readVarint(data *[]byte) (int, error) {
	value := 0
	for shift := 0; shift < 28; shift += 7 {
		if len(*data) == 0 {
			return 0, bad("truncated varint")
		}
		b := (*data)[0]
		*data = (*data)[1:]
		value |= int(b&127) << shift
		if b&128 != 0 {
			return value, nil
		}
	}
	return 0, bad("oversized varint")
}

func readSized(data *[]byte) ([]byte, error) {
	size, err := readVarint(data)
	if err != nil {
		return nil, err
	}
	if size > len(*data) {
		return nil, bad("truncated field")
	}
	v := (*data)[:size]
	*data = (*data)[size:]
	return v, nil
}

func tlv(tag int, value []byte) []byte {
	out := appendVarint(nil, tag)
	out = appendVarint(out, len(value))
	return append(out, value...)
}

type tlvField struct {
	tag   int
	value []byte
}

func tlvs(data []byte) ([]tlvField, error) {
	var out []tlvField
	for len(data) > 0 {
		if len(out) >= 32 {
			return nil, bad("too many fields")
		}
		tag, err := readVarint(&data)
		if err != nil {
			return nil, err
		}
		value, err := readSized(&data)
		if err != nil {
			return nil, err
		}
		out = append(out, tlvField{tag: tag, value: value})
	}
	return out, nil
}

func fieldOf(fields []tlvField, tag int) []byte {
	for _, f := range fields {
		if f.tag == tag {
			return f.value
		}
	}
	return nil
}

func fieldPresent(fields []tlvField, tag int) bool {
	for _, f := range fields {
		if f.tag == tag {
			return true
		}
	}
	return false
}

// unwrap returns the value of the only field, which must have this tag.
func unwrap(data []byte, tag int) ([]byte, error) {
	fields, err := tlvs(data)
	if err != nil {
		return nil, err
	}
	if len(fields) != 1 || fields[0].tag != tag {
		return nil, bad("unexpected field")
	}
	return fields[0].value, nil
}

// ---- envelopes ----

const (
	modePlain byte = 0
	modeAES   byte = 2
	modeRSA   byte = 3
)

func envelope(deviceHash [16]byte, mode byte, metadata, body []byte) []byte {
	out := append([]byte(nil), deviceHash[:]...)
	out = append(out, 0x81, 0xe5, 0x80|mode) // varint 1, varint 101, mode
	out = appendVarint(out, len(metadata))
	out = append(out, metadata...)
	out = appendVarint(out, len(body))
	out = append(out, body...)
	return out
}

type openedEnvelope struct {
	mode     byte
	metadata []byte
	body     []byte
}

func openEnvelope(payload []byte) (*openedEnvelope, error) {
	if len(payload) < 16 {
		return nil, bad("truncated envelope")
	}
	rest := append([]byte(nil), payload[16:]...)
	v1, err := readVarint(&rest)
	if err != nil {
		return nil, err
	}
	v2, err := readVarint(&rest)
	if err != nil {
		return nil, err
	}
	if v1 != 1 || v2 != 101 {
		return nil, bad("unsupported envelope")
	}
	mode, err := readVarint(&rest)
	if err != nil {
		return nil, err
	}
	metadata, err := readSized(&rest)
	if err != nil {
		return nil, err
	}
	body, err := readSized(&rest)
	if err != nil {
		return nil, err
	}
	if len(rest) != 0 {
		return nil, bad("invalid envelope length")
	}
	return &openedEnvelope{mode: byte(mode), metadata: metadata, body: body}, nil
}

// ---- AES-GCM helpers ----

func gcmFor(key, nonce []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	if len(nonce) == 12 {
		return cipher.NewGCM(block)
	}
	// The handshake uses 16-byte nonces: GCM derives J0 with GHASH (SP 800-38D).
	return cipher.NewGCMWithNonceSize(block, len(nonce))
}

func sealGCM(key, nonce, aad, data []byte) []byte {
	gcm, err := gcmFor(key, nonce)
	if err != nil {
		panic(err)
	}
	return gcm.Seal(nil, nonce, data, aad)
}

func openGCM(key, nonce, aad, data []byte) ([]byte, error) {
	gcm, err := gcmFor(key, nonce)
	if err != nil {
		return nil, err
	}
	plain, err := gcm.Open(nil, nonce, data, aad)
	if err != nil {
		return nil, bad("integrity check failed")
	}
	return plain, nil
}

func seal16(key *[32]byte, nonce *[16]byte, data []byte) []byte {
	return sealGCM(key[:], nonce[:], nil, data)
}

func open16(key *[32]byte, nonce, data []byte) ([]byte, error) {
	if len(nonce) != 16 {
		return nil, bad("unexpected nonce size")
	}
	return openGCM(key[:], nonce, nil, data)
}

// seal12 puts the 12-byte nonce first.
func seal12(key *[32]byte, nonce [12]byte, data []byte) []byte {
	out := append([]byte(nil), nonce[:]...)
	return append(out, sealGCM(key[:], nonce[:], nil, data)...)
}

func open12(key *[32]byte, data []byte) ([]byte, error) {
	if len(data) < 12 {
		return nil, bad("truncated channel frame")
	}
	return openGCM(key[:], data[:12], nil, data[12:])
}

// DFile uses the first half of its key, AES-128-GCM, AAD = 64 'A', nonce last.
var dfileAAD = bytes.Repeat([]byte{'A'}, 64)

// dfileGCM builds the AES-128-GCM AEAD once per transfer instead of rebuilding
// the cipher and GHASH tables for every 1422-byte chunk.
func dfileGCM(key *[32]byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key[:16])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func sealDFile(key *[32]byte, data []byte) []byte {
	gcm, err := dfileGCM(key)
	if err != nil {
		panic(err)
	}
	nonce := randomBytes(12)
	out := gcm.Seal(nil, nonce, data, dfileAAD)
	return append(out, nonce...)
}

func openDFile(key *[32]byte, data []byte) ([]byte, error) {
	if len(data) < 12+16 {
		return nil, bad("truncated DFile frame")
	}
	gcm, err := dfileGCM(key)
	if err != nil {
		return nil, err
	}
	sealed, nonce := data[:len(data)-12], data[len(data)-12:]
	plain, err := gcm.Open(nil, nonce, sealed, dfileAAD)
	if err != nil {
		return nil, bad("integrity check failed")
	}
	return plain, nil
}

// ---- session ----

type session struct {
	deviceHash [16]byte
	key        [32]byte
}

func (s *session) message(body []byte) []byte {
	nonce := randomBytes(16)
	sealed := sealGCM(s.key[:], nonce, nil, body)
	return envelope(s.deviceHash, modeAES, tlv(1, nonce), sealed)
}

func (s *session) openMessage(payload []byte) ([]byte, error) {
	env, err := openEnvelope(payload)
	if err != nil {
		return nil, err
	}
	if env.mode != modeAES {
		return nil, bad("expected an encrypted message")
	}
	nonce, err := unwrap(env.metadata, 1)
	if err != nil {
		return nil, err
	}
	if len(nonce) == 16 {
		return openGCM(s.key[:], nonce, nil, env.body)
	}
	if len(nonce) == 12 {
		data := append(append([]byte(nil), nonce...), env.body...)
		return open12(&s.key, data)
	}
	return nil, bad("unexpected nonce size")
}

func (s *session) app(body []byte, sequence uint64) []byte {
	return newHeader(9, sequence).pack(s.message(body))
}

func (s *session) inner(header softbusHeader, plain []byte) []byte {
	var nonce [12]byte
	copy(nonce[:], randomBytes(12))
	return header.pack(seal12(&s.key, nonce, plain))
}

func (s *session) channel(header softbusHeader, plain []byte, sequence uint64) []byte {
	return newHeader(21, sequence).pack(s.inner(header, plain))
}

func (s *session) openInner(data []byte) (softbusHeader, []byte, error) {
	h, size, ok := unpackHeader(data)
	if !ok || int(size) != len(data)-frameHeader {
		return softbusHeader{}, nil, bad("truncated channel frame")
	}
	plain, err := open12(&s.key, data[frameHeader:])
	if err != nil {
		return softbusHeader{}, nil, err
	}
	return h, plain, nil
}

func truncatedRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func stringsContainsFold(haystack []byte, needle string) bool {
	return strings.Contains(strings.ToLower(string(haystack)), needle)
}
