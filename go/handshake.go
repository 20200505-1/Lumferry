// SPDX-License-Identifier: GPL-3.0-only
//
// Ported from nekodrop-huaweishare/src/handshake.rs (GPL-3.0-only).
package main

import (
	"encoding/base64"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"time"
)

const (
	hsStep           = 8 * time.Second
	pkgName          = "ohos.InterConnection.iShare"
	authBus          = "IShareEcologyAuthSession"
	metaInfoMagic    = 0xFFFF0002
	metaAckMagic     = 0xFFFF0008
	channelMagic     = 0xFFFF0004
	metaAckText      = "META_DEVICE_INFO_ACK\x00"
	previewMTU       = uint64(64 << 20)
	maxFiles         = 65535
	maxDFileFileSize = uint64(chunkSize) << 32
)

// object is an object as SoftBus sends it: a C string.
func object(v any) []byte {
	out := jsonASCII(v)
	return append(out, 0)
}

func openingJSON(id string) []byte {
	return object(map[string]any{
		"CODE": 4, "DEVICE_ID": id, "PEER_NETWORK_ID": id, "PKG_NAME": pkgName,
		"SRC_BUS_NAME": authBus, "DST_BUS_NAME": authBus, "REQ_ID": "0",
		"API_VERSION": 2, "MTU_SIZE": 39968, "ROUTE_TYPE": 2,
	})
}

func frameContent(frame *softbusFrame, mode byte) ([]byte, error) {
	env, err := openEnvelope(frame.payload)
	if err != nil {
		return nil, err
	}
	if frame.header.module != 9 || env.mode != mode {
		return nil, bad("unexpected handshake message")
	}
	return env.body, nil
}

// hsConnect is the sender's half of the handshake.
func hsConnect(conn net.Conn, me *Identity) (*session, error) {
	deviceHash := me.deviceHash()
	app := func(mode byte, metadata, body []byte, sequence uint64) []byte {
		return newHeader(9, sequence).pack(envelope(deviceHash, mode, metadata, body))
	}
	hello := newHeader(8, 1).pack(openingJSON(me.senderID()))
	if err := writeAll(conn, hello, 10*time.Second); err != nil {
		return nil, err
	}
	opened, err := readFrame(conn, hsStep, conn.SetReadDeadline)
	if err != nil {
		return nil, err
	}
	if opened.header.module != 8 || opened.header.flags != 1 {
		return nil, bad("the phone did not open a session")
	}
	obj, err := parseJSONObject(opened.payload)
	if err != nil {
		return nil, err
	}
	if code, ok := jsonInt(obj["CODE"]); !ok || code != 4 {
		return nil, bad("the phone did not open a session")
	}
	var fields []byte
	for i, v := range []string{"1", "1.0.0", "15.0", "AMD64"} {
		fields = append(fields, tlv(i+1, []byte(v))...)
	}
	if err := writeAll(conn, app(modePlain, nil, tlv(2, fields), 2), 10*time.Second); err != nil {
		return nil, err
	}
	answerFrame, err := readFrame(conn, hsStep, conn.SetReadDeadline)
	if err != nil {
		return nil, err
	}
	answerBody, err := frameContent(answerFrame, modePlain)
	if err != nil {
		return nil, err
	}
	answer, err := tlvs(answerBody)
	if err != nil {
		return nil, err
	}
	versionRaw := fieldOf(answer, 3)
	if versionRaw == nil {
		busy := false
		for _, f := range answer {
			if stringsContainsFold(f.value, "busy") {
				busy = true
			}
		}
		if busy {
			return nil, bad("the phone is busy")
		}
		return nil, bad("the phone did not answer the capabilities")
	}
	sha1 := false
	vf, err := tlvs(versionRaw)
	if err != nil {
		return nil, err
	}
	if v := fieldOf(vf, 1); len(v) > 0 {
		n := 0
		for _, c := range string(v) {
			if c < '0' || c > '9' {
				return nil, bad("unsupported version")
			}
			n = n*10 + int(c-'0')
		}
		sha1 = n&1 == 1
	}
	if err := writeAll(conn, app(modePlain, nil, tlv(6, tlv(1, me.public)), 3), 10*time.Second); err != nil {
		return nil, err
	}
	answerFrame, err = readFrame(conn, 15*time.Second, conn.SetReadDeadline)
	if err != nil {
		return nil, err
	}
	answerBody, err = frameContent(answerFrame, modePlain)
	if err != nil {
		return nil, err
	}
	outer, err := unwrap(answerBody, 6)
	if err != nil {
		return nil, err
	}
	peerDER, err := unwrap(outer, 2)
	if err != nil {
		return nil, err
	}
	peer, err := peerKey(peerDER)
	if err != nil {
		return nil, err
	}
	nonce := randomBytes(16)
	key := randomKey()
	challenge := tlv(6, tlv(3, append(append([]byte(nil), nonce...), key[:]...)))
	sealed, err := encryptOAEP(peer, challenge, sha1)
	if err != nil {
		return nil, err
	}
	if err := writeAll(conn, app(modeRSA, tlv(1, randomBytes(8)), sealed, 4), 10*time.Second); err != nil {
		return nil, err
	}
	answerFrame, err = readFrame(conn, hsStep, conn.SetReadDeadline)
	if err != nil {
		return nil, err
	}
	answerBody, err = frameContent(answerFrame, modeRSA)
	if err != nil {
		return nil, err
	}
	plain, err := me.decrypt(answerBody, sha1)
	if err != nil {
		return nil, err
	}
	outer, err = unwrap(plain, 6)
	if err != nil {
		return nil, err
	}
	inner, err := unwrap(outer, 4)
	if err != nil {
		return nil, err
	}
	sessionKeyPlain, err := open16(&key, nonce, inner)
	if err != nil {
		return nil, err
	}
	if len(sessionKeyPlain) != 32 {
		return nil, bad("unexpected session key size")
	}
	var k [32]byte
	copy(k[:], sessionKeyPlain)
	return &session{deviceHash: deviceHash, key: k}, nil
}

type fileOffer struct {
	desktopSender bool
	count         int
	total         uint64
}

// hsAccept is the receiver's half of the handshake, up to the offer.
func hsAccept(conn net.Conn, me *Identity) (sess *session, offer *fileOffer, err error) {
	// 任何一步失败都把首帧摘要写进诊断日志（incoming.log），方便排查“手机连上来
	// 却被拒”的兼容性问题。
	var firstFrame *softbusFrame
	defer func() {
		if err != nil {
			diagIncoming(conn, firstFrame, err)
		}
	}()
	deviceHash := me.deviceHash()
	app := func(mode byte, metadata, body []byte) []byte {
		return newHeader(9, 0).pack(envelope(deviceHash, mode, metadata, body))
	}
	opened, err := readFrame(conn, 4*time.Second, conn.SetReadDeadline)
	if err != nil {
		return nil, nil, err
	}
	firstFrame = opened
	request, err := parseJSONObject(opened.payload)
	if err != nil {
		return nil, nil, err
	}
	if opened.header.module != 8 {
		return nil, nil, bad("unsupported session (module=%d)", opened.header.module)
	}
	if code, ok := jsonInt(request["CODE"]); !ok || code != 4 {
		return nil, nil, bad("unsupported session (CODE=%v)", request["CODE"])
	}
	if dst, _ := jsonStr(request["DST_BUS_NAME"]); dst != authBus {
		return nil, nil, bad("unsupported session (DST_BUS_NAME=%q)", dst)
	}
	hello := newHeader(8, 0)
	hello.flags = 1
	if err := writeAll(conn, hello.pack(openingJSON(strings.ToLower(me.udid()))), 10*time.Second); err != nil {
		return nil, nil, err
	}
	requestFrame, err := readFrame(conn, hsStep, conn.SetReadDeadline)
	if err != nil {
		return nil, nil, err
	}
	body, err := frameContent(requestFrame, modePlain)
	if err != nil {
		return nil, nil, err
	}
	caps, err := unwrap(body, 2)
	if err != nil {
		return nil, nil, err
	}
	desktopSender := false
	if capsFields, err := tlvs(caps); err == nil {
		ver := string(fieldOf(capsFields, 2))
		arch := string(fieldOf(capsFields, 4))
		if ver == "1.0.0" && (arch == "AMD64" || arch == "x86_64" || arch == "arm64" || arch == "ARM64") {
			desktopSender = true
		}
	}
	if err := writeAll(conn, app(modePlain, nil, tlv(3, tlv(1, nil))), 10*time.Second); err != nil {
		return nil, nil, err
	}
	requestFrame, err = readFrame(conn, hsStep, conn.SetReadDeadline)
	if err != nil {
		return nil, nil, err
	}
	body, err = frameContent(requestFrame, modePlain)
	if err != nil {
		return nil, nil, err
	}
	outer, err := unwrap(body, 6)
	if err != nil {
		return nil, nil, err
	}
	peerDER, err := unwrap(outer, 1)
	if err != nil {
		return nil, nil, err
	}
	peer, err := peerKey(peerDER)
	if err != nil {
		return nil, nil, err
	}
	if err := writeAll(conn, app(modePlain, nil, tlv(6, tlv(2, me.public))), 10*time.Second); err != nil {
		return nil, nil, err
	}
	requestFrame, err = readFrame(conn, hsStep, conn.SetReadDeadline)
	if err != nil {
		return nil, nil, err
	}
	body, err = frameContent(requestFrame, modeRSA)
	if err != nil {
		return nil, nil, err
	}
	challenge, err := me.decrypt(body, false)
	if err != nil {
		return nil, nil, err
	}
	outer, err = unwrap(challenge, 6)
	if err != nil {
		return nil, nil, err
	}
	inner, err := unwrap(outer, 3)
	if err != nil {
		return nil, nil, err
	}
	if len(inner) < 16+32 {
		return nil, nil, bad("invalid challenge")
	}
	nonce := inner[:16]
	key := inner[16:48]
	sess = &session{deviceHash: deviceHash, key: randomKey()}
	sealed := tlv(6, tlv(4, seal16((*[32]byte)(key), (*[16]byte)(nonce), sess.key[:])))
	sealedEnc, err := encryptOAEP(peer, sealed, false)
	if err != nil {
		return nil, nil, err
	}
	if err := writeAll(conn, app(modeRSA, tlv(1, randomBytes(8)), sealedEnc), 10*time.Second); err != nil {
		return nil, nil, err
	}
	requestFrame, err = readFrame(conn, hsStep, conn.SetReadDeadline)
	if err != nil {
		return nil, nil, err
	}
	offerBody, err := sess.openMessage(requestFrame.payload)
	if err != nil {
		return nil, nil, err
	}
	offerFieldsRaw, err := unwrap(offerBody, 7)
	if err != nil {
		return nil, nil, err
	}
	offerFields, err := tlvs(offerFieldsRaw)
	if err != nil {
		return nil, nil, err
	}
	number := func(tag int) (uint64, bool) {
		v := fieldOf(offerFields, tag)
		if len(v) == 0 {
			return 0, false
		}
		var n uint64
		for _, c := range string(v) {
			if c < '0' || c > '9' {
				return 0, false
			}
			if n > (^uint64(0)-uint64(c-'0'))/10 {
				return 0, false
			}
			n = n*10 + uint64(c-'0')
		}
		return n, true
	}
	count, ok1 := number(3)
	total, ok2 := number(4)
	if !ok1 || !ok2 {
		return nil, nil, bad("invalid offer")
	}
	if count < 1 || count > maxFiles {
		return nil, nil, bad("unsupported number of files")
	}
	return sess, &fileOffer{desktopSender: desktopSender, count: int(count), total: total}, nil
}

// ---- messages ----

var photoExtensions = map[string]bool{
	".jpg": true, ".jpeg": true, ".jpe": true, ".png": true, ".heic": true, ".heif": true,
	".avif": true, ".webp": true, ".gif": true, ".bmp": true, ".tif": true, ".tiff": true,
}

func extension(name string) string {
	dot := strings.LastIndexByte(name, '.')
	if dot <= 0 || dot+1 >= len(name) {
		return ""
	}
	return strings.ToLower(name[dot:])
}

// offer: type 1 is shown as pictures, 3 as files; field 7 counts extensions.
func buildOffer(files []Outgoing, name string) []byte {
	types := map[string]int{}
	total := uint64(0)
	for _, f := range files {
		types[extension(f.Name)]++
		total += f.Size
	}
	photos := true
	for ext := range types {
		if !photoExtensions[ext] {
			photos = false
			break
		}
	}
	kind := "3"
	if photos {
		kind = "1"
	}
	count := itoa(len(files))
	var fields []byte
	fields = append(fields, tlv(1, []byte(kind))...)
	fields = append(fields, tlv(2, []byte(name))...)
	fields = append(fields, tlv(3, []byte(count))...)
	fields = append(fields, tlv(4, []byte(utoa(total)))...)
	fields = append(fields, tlv(5, []byte("0"))...)
	fields = append(fields, tlv(6, []byte(count))...)
	fields = append(fields, tlv(7, jsonASCII(types))...)
	fields = append(fields, tlv(16, []byte("0"))...)
	return tlv(7, fields)
}

func buildPreview(files []Outgoing) []byte {
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = f.Name
	}
	unknown := make([]int, len(files))
	times := make([]string, len(files))
	for i := range unknown {
		unknown[i] = -1
	}
	dates := map[string]any{"date_added": unknown, "date_taken": unknown, "detail_time": times}
	body := tlv(11, []byte(strings.Join(names, "|")))
	body = append(body, tlv(13, jsonASCII(dates))...)
	return tlv(8, body)
}

func word(tag int, text string) []byte {
	return tlv(1, tlv(tag, []byte(text)))
}

func refused(body []byte) bool {
	return refusalWord(body) != ""
}

// refusalWord names what the other side said to give up, or "".
func refusalWord(body []byte) string {
	commands, err := tlvs(body)
	if err != nil {
		return ""
	}
	for _, f := range commands {
		if f.tag != 1 {
			continue
		}
		sub, err := tlvs(f.value)
		if err != nil {
			continue
		}
		for _, item := range sub {
			switch string(item.value) {
			case "user_reject", "receiverCancel", "senderCancel":
				return string(item.value)
			}
		}
	}
	return ""
}

func logical(address net.IP) []byte {
	return tlv(10, tlv(1, []byte(address.String())))
}

func metaJSON(name, nodeID string) []byte {
	return jsonASCII(map[string]any{
		"DEVICE_NAME": name, "DEVICE_TYPE_ID": 12, "META_NODE_ID": nodeID, "FLAG": 100,
	})
}

func verifyLan(address net.IP, port int) []byte {
	return object(map[string]any{
		"CODE": 3, "P2P_IP": address.String(), "P2P_PORT": port, "PROTOCOL_TYPE": 4,
	})
}

func portFromValue(value map[string]any) (uint16, error) {
	v, ok := value["P2P_PORT"]
	if !ok {
		return 0, bad("invalid channel port")
	}
	n, ok := jsonInt(v)
	if !ok || n <= 0 || n > 65535 {
		return 0, bad("invalid channel port")
	}
	return uint16(n), nil
}

func channelKeyFromValue(value map[string]any) ([32]byte, error) {
	var key [32]byte
	s, ok := jsonStr(value["SESSION_KEY"])
	if !ok {
		return key, bad("invalid channel key")
	}
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(raw) != 32 {
		return key, bad("invalid channel key")
	}
	copy(key[:], raw)
	return key, nil
}

// bytesFrame is the byte channel's shorter frame header.
func bytesFrame(key *[32]byte, plain []byte) []byte {
	return bytesFrameSeq(key, 0, plain)
}

// bytesFrameSeq frames a byte-channel payload with an explicit sequence. The
// receiver echoes the sequence in both the frame header and the AES-GCM nonce.
func bytesFrameSeq(key *[32]byte, seq uint32, plain []byte) []byte {
	var nonce [12]byte
	copy(nonce[:], randomBytes(12))
	binary.LittleEndian.PutUint32(nonce[:4], seq)
	sealed := seal12(key, nonce, plain)
	out := make([]byte, 16, 16+len(sealed))
	binary.LittleEndian.PutUint32(out[0:], softbusMagic)
	binary.LittleEndian.PutUint32(out[4:], seq)
	// out[8:12] stays zero
	binary.LittleEndian.PutUint32(out[12:], uint32(len(sealed)))
	return append(out, sealed...)
}

func readBytesFrame(r io.Reader, key *[32]byte, setDeadline func(time.Time) error, wait time.Duration) ([]byte, error) {
	if setDeadline != nil {
		_ = setDeadline(time.Now().Add(wait))
	}
	head := make([]byte, 16)
	if _, err := io.ReadFull(r, head); err != nil {
		return nil, err
	}
	size := uint64(binary.LittleEndian.Uint32(head[12:]))
	if binary.LittleEndian.Uint32(head[0:]) != softbusMagic || binary.LittleEndian.Uint32(head[8:]) != 0 || size > previewMTU+28 {
		return nil, bad("invalid byte channel frame")
	}
	sealed := make([]byte, size)
	if _, err := io.ReadFull(r, sealed); err != nil {
		return nil, err
	}
	return open12(key, sealed)
}

// small local integer formatting helpers (kept here to avoid extra imports)
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func utoa(n uint64) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
