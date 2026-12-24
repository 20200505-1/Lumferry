// SPDX-License-Identifier: GPL-3.0-only
//
// smb_test.go: 纯 Go SMB1/NTLMv2 客户端的本地验证——
//  1. MD4 / NT Hash 的 RFC 1320 与公开 NT 口令哈希向量
//  2. NTLMv2 响应与 Python 参考实现（interop_check.py ntlmv2）逐字段比对
//  3. SPNEGO 编码/解码往返
//  4. 起一个最小 SMB1 服务端（127.0.0.1）跑通 登录→树连接→列目录→下载→上传→覆盖保护
package main

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMD4Vectors(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", "31d6cfe0d16ae931b73c59d7e0c089c0"},
		{"a", "bde52cb31de33e46245e05fbdbd6fb24"},
		{"abc", "a448017aaf21d8525fc10ae87aa6729d"},
		{"message digest", "d9130a8164549fe818874806e1c7014b"},
		{"abcdefghijklmnopqrstuvwxyz", "d79e1c308aa5bbcdeea8ed63df412da9"},
		{"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789", "043f8582f241db351ce627e153e7f0e4"},
		{"12345678901234567890123456789012345678901234567890123456789012345678901234567890", "e33b4ddc9c38f2199c3e7b164fcc0536"},
	}
	for _, c := range cases {
		got := md4Sum([]byte(c.in))
		if hex.EncodeToString(got[:]) != c.want {
			t.Errorf("MD4(%q) = %x, want %s", c.in, got, c.want)
		}
	}
	// 公开的 NT 口令哈希（MD4(UTF-16LE(password))）
	ntCases := map[string]string{
		"password": "8846f7eaee8fb117ad06bdd830b7586c",
		"Password": "a4f49c406510bdcab6824ee7c30fd852",
		"123456":   "32ed87bdb5fdc5e9cba88547376818d4",
	}
	for pw, want := range ntCases {
		h := md4Sum(utf16le(pw))
		if hex.EncodeToString(h[:]) != want {
			t.Errorf("NT-Hash(%q) = %x, want %s", pw, h, want)
		}
	}
}

func TestNTLMv2AgainstPythonReference(t *testing.T) {
	py := filepath.Join("..", ".venv", "Scripts", "python.exe")
	script := filepath.Join("interop", "interop_check.py")
	if _, err := os.Stat(py); err != nil {
		t.Skip("python reference venv not found:", err)
	}
	ntHash := md4Sum(utf16le("P@ssw0rd!"))
	user, domain := "小明", ""
	// 固定输入：服务器 challenge、客户端 challenge、时间、AvPairs
	sc := [8]byte{0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef}
	cc := [8]byte{0xde, 0xad, 0xbe, 0xef, 0xca, 0xfe, 0xba, 0xbe}
	const fixedTime uint64 = 133000000000000000
	var ti []byte
	appendAV := func(id uint16, data []byte) {
		ti = append(ti, byte(id), byte(id>>8), byte(len(data)), byte(len(data)>>8))
		ti = append(ti, data...)
	}
	appendAV(ntlmAVDomainName, utf16le("HUAWEI"))
	appendAV(ntlmAVComputerName, utf16le("SHARE-PC"))
	appendAV(ntlmAVTimestamp, []byte{1, 2, 3, 4, 5, 6, 7, 8})
	ti = append(ti, 0, 0, 0, 0)

	goResp := ntlmV2Compute(ntlmV2ResponseInput{
		User: user, Password: "P@ssw0rd!", Domain: domain,
		ServerChallenge: sc, ClientChallenge: cc, Time: fixedTime, TargetInfo: ti,
	})
	req := map[string]any{
		"nt_hash":          hex.EncodeToString(ntHash[:]),
		"user":             user,
		"domain":           domain,
		"server_challenge": hex.EncodeToString(sc[:]),
		"client_challenge": hex.EncodeToString(cc[:]),
		"time":             fixedTime,
		"target_info":      hex.EncodeToString(ti),
	}
	body, _ := json.Marshal(req)
	cmd := exec.Command(py, script, "ntlmv2")
	cmd.Stdin = strings.NewReader(string(body))
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("python ntlmv2 reference failed: %v", err)
	}
	var pyOut map[string]string
	if err := json.Unmarshal(out, &pyOut); err != nil {
		t.Fatalf("bad python output: %v (%s)", err, out)
	}
	check := func(name string, got []byte) {
		if hex.EncodeToString(got) != pyOut[name] {
			t.Errorf("%s mismatch:\n  go = %x\n  py = %s", name, got, pyOut[name])
		}
	}
	check("response_key_nt", goResp.ResponseKeyNT[:])
	check("nt_proof_str", goResp.NTProofStr[:])
	check("blob", goResp.Blob)
	check("nt_resp", goResp.NTChallengeResp)
	check("lm_resp", goResp.LMChallengeResp)
	check("session_base_key", goResp.SessionBaseKey[:])

	// 规范化 AvPairs：Timestamp 被替换为 now，并追加 cifs/<dns host name>
	var ti2 []byte
	appendAV2 := func(id uint16, data []byte) {
		ti2 = append(ti2, byte(id), byte(id>>8), byte(len(data)), byte(len(data)>>8))
		ti2 = append(ti2, data...)
	}
	appendAV2(ntlmAVDnsHostName, utf16le("share.local"))
	appendAV2(ntlmAVTimestamp, []byte{1, 2, 3, 4, 5, 6, 7, 8})
	ti2 = append(ti2, 0, 0, 0, 0)
	norm := normalizeTargetInfo(ti2, fixedTime+5)
	if len(norm) <= len(ti2) {
		t.Fatalf("normalizeTargetInfo should replace timestamp and append target name, got %d bytes", len(norm))
	}
	if string(norm[len(norm)-4:]) != "\x00\x00\x00\x00" {
		t.Errorf("normalized target info should end with EOL, tail=%x", norm[len(norm)-4:])
	}
	if !strings.Contains(string(norm), string(utf16le("cifs/share.local"))) {
		t.Errorf("normalized target info should carry cifs/<dns host name>")
	}
	// 时间戳被替换为传入的 now
	if !containsHex(norm, fixedTime+5) {
		t.Errorf("timestamp AV pair was not replaced with now")
	}
}

func containsHex(hay []byte, v uint64) bool {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], v)
	for i := 0; i+8 <= len(hay); i++ {
		if string(hay[i:i+8]) == string(b[:]) {
			return true
		}
	}
	return false
}

// ---- SPNEGO ----

func TestSPNEGORoundTrip(t *testing.T) {
	t1 := ntlmType1(ntlmClientFlags())
	init := spnegoNegTokenInit(t1)
	if init[0] != 0x60 {
		t.Fatalf("NegTokenInit should start with GSS-API 0x60, got 0x%02x", init[0])
	}
	if !strings.Contains(string(init), string(t1)) {
		t.Fatal("NegTokenInit does not embed the NTLM Type1 token")
	}
	// 服务端侧：用 SPNEGO NegTokenResp 包一个 NTLMSSP Type2，应能被原样解出
	t2raw := buildMockType2([8]byte{1, 2, 3, 4, 5, 6, 7, 8}, []byte{0, 0, 0, 0}, 0x00888205)
	resp := derTLV(0xa1, derSeq(
		derCtx(0, derTLV(0x0a, []byte{0x01})),
		derCtx(2, derOctet(t2raw)),
	))
	got, err := extractSPNEGOFromNTLM(resp)
	if err != nil {
		t.Fatalf("extractSPNEGOFromNTLM: %v", err)
	}
	if string(got) != string(t2raw) {
		t.Fatal("extracted NTLM token differs from the original Type2 message")
	}
	// 裸 NTLMSSP 与 GSS-API 外壳两种变体也要认
	if got2, err := extractSPNEGOFromNTLM(t2raw); err != nil || string(got2) != string(t2raw) {
		t.Fatalf("raw NTLMSSP passthrough failed: %v", err)
	}
	wrapped := derTLV(0x60, derOID(spnegoOID), resp)
	if got3, err := extractSPNEGOFromNTLM(wrapped); err != nil || string(got3) != string(t2raw) {
		t.Fatalf("GSS-wrapped NegTokenResp failed: %v", err)
	}
	// Type3 侧：我们发出的 NegTokenResp 同样能解出 Type3
	auth := newNTLMAuthState("user", "pass", "host")
	t2, err := parseNTLMType2(t2raw)
	if err != nil {
		t.Fatalf("parseNTLMType2: %v", err)
	}
	t3, key, err := auth.respond(t2)
	if err != nil {
		t.Fatalf("respond: %v", err)
	}
	clientResp := spnegoNegTokenResp(t3)
	if clientResp[0] != 0xa1 {
		t.Fatalf("client token should be NegTokenResp(0xA1), got 0x%02x", clientResp[0])
	}
	back, err := extractSPNEGOFromNTLM(clientResp)
	if err != nil || string(back) != string(t3) {
		t.Fatalf("client NegTokenResp round trip failed: %v", err)
	}
	if len(key) != 16 {
		t.Fatalf("session key should be 16 bytes, got %d", len(key))
	}
	// Type3 内部字段自洽性：User 字段为 UTF-16LE、NtChallengeResponse 以 NTProofStr 开头
	t3info := parseType3ForTest(t, t3)
	if t3info.user != "user" || t3info.domain != "" {
		t.Errorf("type3 user/domain = %q/%q", t3info.user, t3info.domain)
	}
	if len(t3info.ntResp) < 16+28 || binary.LittleEndian.Uint32(t3info.ntResp[16:20]) != 0x00000101 {
		t.Errorf("type3 NtChallengeResponse blob malformed: %x", t3info.ntResp[:min(len(t3info.ntResp), 32)])
	}
	// 独立重算：用同一客户端 challenge 重算 HMAC 应等于报文里的 NTProofStr
	cc := t3info.ntResp[16+16 : 16+24]
	sc := t2.Challenge
	in := ntlmV2ResponseInput{User: "user", Password: "pass", ServerChallenge: sc, Time: binary.LittleEndian.Uint64(t3info.ntResp[16+8 : 16+16])}
	copy(in.ClientChallenge[:], cc)
	in.TargetInfo = t3info.ntResp[16+28:]
	re := ntlmV2Compute(in)
	if string(re.NTProofStr[:]) != string(t3info.ntResp[:16]) {
		t.Error("NTProofStr in Type3 does not match independent recomputation")
	}
}

type type3info struct {
	user, domain   string
	ntResp, lmResp []byte
}

func parseType3ForTest(t *testing.T, b []byte) type3info {
	t.Helper()
	rd := func(at int) (uint16, uint32) {
		l := binary.LittleEndian.Uint16(b[at : at+2])
		o := binary.LittleEndian.Uint32(b[at+4 : at+8])
		return l, o
	}
	lmL, lmO := rd(12)
	ntL, ntO := rd(20)
	domL, domO := rd(28)
	usrL, usrO := rd(36)
	wsL, wsO := rd(44)
	if int(lmO)+int(lmL) > len(b) || int(ntO)+int(ntL) > len(b) || int(domO)+int(domL) > len(b) || int(usrO)+int(usrL) > len(b) || int(wsO)+int(wsL) > len(b) {
		t.Fatalf("type3 fields out of range")
	}
	return type3info{
		user:   decodeUTF16LE(b[usrO : usrO+uint32(usrL)]),
		domain: decodeUTF16LE(b[domO : domO+uint32(domL)]),
		ntResp: b[ntO : ntO+uint32(ntL)],
		lmResp: b[lmO : lmO+uint32(lmL)],
	}
}

// ---- 本地模拟 SMB1 服务端 ----

func buildMockType2(challenge [8]byte, ti []byte, flags uint32) []byte {
	b := make([]byte, 48, 48+len(ti))
	copy(b[0:8], ntlmSSPSignature)
	binary.LittleEndian.PutUint32(b[8:12], ntlmMsgChallenge)
	binary.LittleEndian.PutUint32(b[20:24], flags)
	copy(b[24:32], challenge[:])
	binary.LittleEndian.PutUint16(b[40:42], uint16(len(ti)))
	binary.LittleEndian.PutUint16(b[42:44], uint16(len(ti)))
	binary.LittleEndian.PutUint32(b[44:48], 48)
	return append(b, ti...)
}

type mockNode struct {
	isDir bool
	data  []byte
}

type mockSMB struct {
	t         *testing.T
	ln        net.Listener
	user      string
	pass      string
	domain    string
	challenge [8]byte
	ntHash    [16]byte

	files    map[string]*mockNode // key: 共享名\路径
	fids     map[uint16]string
	fidIsDir map[uint16]bool
	nextFid  uint16
	uid      uint16
	tid      uint16
	nextTid  uint16
	sid      uint16

	setupRounds    int
	authed         bool
	closed         bool
	done           chan struct{}
	lastTargetInfo []byte
}

func (m *mockSMB) flags2() uint16 {
	if m.authed {
		return smbFlags2NTStatus | smbFlags2LongNames | smbFlags2Unicode
	}
	return smbFlags2NTStatus | smbFlags2LongNames
}

func (m *mockSMB) mkdir(p string) {
	parts := strings.Split(p, `\`)
	cur := ""
	for _, part := range parts {
		if cur == "" {
			cur = part
		} else {
			cur += `\` + part
		}
		if _, ok := m.files[cur]; !ok {
			m.files[cur] = &mockNode{isDir: true}
		}
	}
}

func newMockSMB(t *testing.T) *mockSMB {
	m := &mockSMB{
		t: t, user: "小明", pass: "P@ssw0rd!", domain: "",
		challenge: [8]byte{0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88},
		files:     map[string]*mockNode{},
		fids:      map[uint16]string{},
		fidIsDir:  map[uint16]bool{},
		nextFid:   0x4000, nextTid: 0x0100, sid: 0x2222,
		done: make(chan struct{}),
	}
	m.ntHash = md4Sum(utf16le(m.pass))
	m.mkdir(`内部存储`)
	m.mkdir(`内部存储\DCIM`)
	m.mkdir(`内部存储\DCIM\Camera`)
	m.files[`内部存储\照片 1.jpg`] = &mockNode{data: []byte("hello huawei share smb1")}
	m.files[`内部存储\DCIM\Camera\IMG_0001.txt`] = &mockNode{data: []byte("0123456789")}
	m.mkdir(`相册`)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	m.ln = ln
	go m.serve()
	return m
}

func (m *mockSMB) addr() (string, int) {
	a := m.ln.Addr().(*net.TCPAddr)
	return "127.0.0.1", a.Port
}

func (m *mockSMB) stop() {
	if !m.closed {
		m.closed = true
		m.ln.Close()
	}
}

func (m *mockSMB) serve() {
	defer close(m.done)
	for {
		conn, err := m.ln.Accept()
		if err != nil {
			return
		}
		m.setupRounds = 0
		m.authed = false
		m.handleConn(conn)
	}
}

func (m *mockSMB) handleConn(conn net.Conn) {
	defer conn.Close()
	for {
		raw, err := netbiosRead(conn)
		if err != nil {
			return
		}
		r, err := parseSMBReply(raw)
		if err != nil {
			m.t.Logf("mock: bad request: %v", err)
			return
		}
		reply := m.handle(r)
		if reply == nil {
			return
		}
		if err := netbiosWrite(conn, reply); err != nil {
			return
		}
	}
}

func (m *mockSMB) reply(r *smbReply, status uint32, params, data []byte) []byte {
	return m.replyF(r, m.flags2(), status, params, data)
}

func (m *mockSMB) replyF(r *smbReply, flags2 uint16, status uint32, params, data []byte) []byte {
	total := 32 + 1 + len(params) + 2 + len(data)
	p := make([]byte, total)
	copy(p[0:4], []byte{0xff, 'S', 'M', 'B'})
	p[4] = r.cmd
	binary.LittleEndian.PutUint32(p[5:9], status)
	p[9] = 0x98 // SMB_FLAGS_REPLY | ...
	binary.LittleEndian.PutUint16(p[10:12], flags2)
	binary.LittleEndian.PutUint16(p[24:26], m.tid)
	binary.LittleEndian.PutUint16(p[26:28], 0)
	binary.LittleEndian.PutUint16(p[28:30], m.uid)
	binary.LittleEndian.PutUint16(p[30:32], r.mid)
	p[32] = byte(len(params) / 2)
	copy(p[33:], params)
	binary.LittleEndian.PutUint16(p[33+len(params):33+len(params)+2], uint16(len(data)))
	copy(p[35+len(params):], data)
	return p
}

func (m *mockSMB) handle(r *smbReply) []byte {
	switch r.cmd {
	case smbCmdNegotiate:
		if len(r.data) < 12 || r.data[0] != 0x02 || !strings.HasPrefix(string(r.data[1:]), "NT LM 0.12") {
			m.t.Errorf("mock: unexpected negotiate dialects: %x", r.data)
			return m.reply(r, smbStatusNotSupported, make([]byte, 34), nil)
		}
		params := make([]byte, 34)
		binary.LittleEndian.PutUint16(params[0:2], 0)      // DialectIndex: NT LM 0.12
		params[2] = 0x03                                   // SecurityMode: user-level | encrypted passwords
		binary.LittleEndian.PutUint16(params[3:5], 50)     // MaxMpxCount
		binary.LittleEndian.PutUint16(params[5:7], 1)      // MaxNumberVcs
		binary.LittleEndian.PutUint32(params[7:11], 16644) // MaxBufferSize
		binary.LittleEndian.PutUint32(params[11:15], 65536)
		binary.LittleEndian.PutUint32(params[19:23], 0x8000C054) // caps
		binary.LittleEndian.PutUint32(params[23:27], 0x00000000)
		binary.LittleEndian.PutUint32(params[27:31], 0x01D00000)
		binary.LittleEndian.PutUint16(params[31:33], 0)
		params[33] = 0 // ChallengeLength
		// 服务器 AvPairs
		var ti []byte
		addAV := func(id uint16, data []byte) {
			ti = append(ti, byte(id), byte(id>>8), byte(len(data)), byte(len(data)>>8))
			ti = append(ti, data...)
		}
		addAV(ntlmAVDomainName, utf16le("HUAWEI"))
		addAV(ntlmAVComputerName, utf16le("SHARE-PC"))
		addAV(ntlmAVDnsHostName, utf16le("share.local"))
		addAV(ntlmAVTimestamp, []byte{9, 9, 9, 9, 9, 9, 9, 9})
		ti = append(ti, 0, 0, 0, 0)
		t2 := buildMockType2(m.challenge, ti, 0xA08A8205)
		blob := spnegoNegTokenInit(t2)
		data := make([]byte, 16, 16+len(blob))
		copy(data, []byte("0123456789ABCDEF"))
		data = append(data, blob...)
		// 协商响应里即声明 UNICODE 支持（与 Samba 一致）；登录期间客户端会暂时关掉该位。
		return m.replyF(r, 0x4801|smbFlags2Unicode, 0, params, data)

	case smbCmdSessionSetup:
		return m.handleSessionSetup(r)

	case smbCmdTreeConnect:
		share := m.parseTreePath(r)
		if share == "内部存储" || share == "相册" {
			m.tid = m.nextTid
			m.nextTid++
			params := []byte{0xff, 0, 0, 0, 0x01, 0x00} // AndX none + OptionalSupport DISK
			return m.reply(r, 0, params, nil)
		}
		return m.reply(r, smbStatusBadNetworkName, []byte{0xff, 0, 0, 0, 0, 0}, nil)

	case smbCmdNTCreateAndX:
		return m.handleNTCreate(r)

	case smbCmdReadAndX:
		fid := le16(r.params[4:6])
		off := uint64(le32(r.params[6:10])) | uint64(le32(r.params[20:24]))<<32
		max := int(le16(r.params[10:12]))
		path, ok := m.fids[fid]
		if !ok || m.fidIsDir[fid] {
			return m.reply(r, smbStatusInvalidHandle, make([]byte, 24), nil)
		}
		node := m.files[path]
		var chunk []byte
		if node != nil && off < uint64(len(node.data)) {
			end := int(off) + max
			if end > len(node.data) {
				end = len(node.data)
			}
			chunk = node.data[off:end]
		}
		params := make([]byte, 24)
		params[0] = 0xff
		binary.LittleEndian.PutUint16(params[10:12], uint16(len(chunk)))
		binary.LittleEndian.PutUint16(params[12:14], uint16(32+1+24+2)) // DataOffset
		return m.reply(r, 0, params, chunk)

	case smbCmdWriteAndX:
		fid := le16(r.params[4:6])
		off := uint64(le32(r.params[6:10])) | uint64(le32(r.params[24:28]))<<32
		dlen := int(le16(r.params[20:22]))
		doff := int(le16(r.params[22:24]))
		path, ok := m.fids[fid]
		if !ok {
			return m.reply(r, smbStatusInvalidHandle, make([]byte, 12), nil)
		}
		if doff < 0 || doff+dlen > len(r.raw) {
			m.t.Errorf("mock: write data out of range: off=%d len=%d raw=%d", doff, dlen, len(r.raw))
			return m.reply(r, smbStatusInvalidParameter(), make([]byte, 12), nil)
		}
		chunk := r.raw[doff : doff+dlen]
		node := m.files[path]
		if node == nil {
			node = &mockNode{}
			m.files[path] = node
		}
		need := int(off) + len(chunk)
		if len(node.data) < need {
			grown := make([]byte, need)
			copy(grown, node.data)
			node.data = grown
		}
		copy(node.data[off:], chunk)
		params := make([]byte, 12)
		params[0] = 0xff
		binary.LittleEndian.PutUint16(params[4:6], uint16(len(chunk)))
		return m.reply(r, 0, params, nil)

	case smbCmdClose:
		fid := le16(r.params[0:2])
		delete(m.fids, fid)
		delete(m.fidIsDir, fid)
		return m.reply(r, 0, nil, nil)

	case smbCmdTransaction2:
		return m.handleTrans2(r)

	case smbCmdFindClose2:
		return m.reply(r, 0, nil, nil)

	case smbCmdCreateDirectory:
		name := m.parseCreateDirName(r)
		m.mkdir(name)
		return m.reply(r, 0, nil, nil)

	case smbCmdTreeDisconnect:
		m.tid = 0
		return m.reply(r, 0, nil, nil)

	case smbCmdLogoffAndX:
		m.uid = 0
		m.authed = false
		return m.reply(r, 0, []byte{0xff, 0, 0, 0}, nil)

	default:
		m.t.Errorf("mock: unhandled command 0x%02x", r.cmd)
		return m.reply(r, smbStatusNotSupported, nil, nil)
	}
}

func smbStatusInvalidParameter() uint32 { return 0xc000000d }

func (m *mockSMB) parseTreePath(r *smbReply) string {
	d := r.data
	if len(d) > 0 && d[0] == 0 {
		d = d[1:]
	}
	if r.flags2&smbFlags2Unicode != 0 {
		s := decodeUTF16LE(d)
		if i := strings.IndexByte(s, 0); i >= 0 {
			s = s[:i]
		}
		parts := strings.Split(s, `\`)
		if len(parts) < 4 || parts[2] != "127.0.0.1" {
			m.t.Errorf("mock: unexpected tree path %q", s)
		}
		return parts[len(parts)-1]
	}
	s := string(d)
	if i := strings.IndexByte(s, 0); i >= 0 {
		s = s[:i]
	}
	parts := strings.Split(s, `\`)
	return parts[len(parts)-1]
}

func (m *mockSMB) handleSessionSetup(r *smbReply) []byte {
	m.setupRounds++
	if m.setupRounds == 1 {
		if len(r.data) < 8 || !strings.Contains(string(r.data), "NTLMSSP\x00") {
			m.t.Errorf("mock: session setup #1 has no NTLMSSP type1: %x", r.data[:min(len(r.data), 16)])
		}
		// 构造 SPNEGO NegTokenResp 包 NTLM Type2
		var ti []byte
		addAV := func(id uint16, data []byte) {
			ti = append(ti, byte(id), byte(id>>8), byte(len(data)), byte(len(data)>>8))
			ti = append(ti, data...)
		}
		addAV(ntlmAVDomainName, utf16le("HUAWEI"))
		addAV(ntlmAVComputerName, utf16le("SHARE-PC"))
		addAV(ntlmAVDnsHostName, utf16le("share.local"))
		addAV(ntlmAVTimestamp, []byte{9, 9, 9, 9, 9, 9, 9, 9})
		ti = append(ti, 0, 0, 0, 0)
		m.lastTargetInfo = ti
		t2 := buildMockType2(m.challenge, ti, 0xA08A8205)
		blob := derTLV(0xa1, derSeq(
			derCtx(0, derTLV(0x0a, []byte{0x01})),
			derCtx(2, derOctet(t2)),
		))
		m.uid = 0x1234
		params := make([]byte, 8)
		params[0] = 0xff
		binary.LittleEndian.PutUint16(params[6:8], uint16(len(blob)))
		data := append([]byte{}, blob...)
		data = append(data, "SHARE-PC\x00HUAWEI\x00"...)
		return m.reply(r, smbStatusMoreProcessingRequired, params, data)
	}
	// 第二轮：解析 Type3，校验 NTLMv2 证明
	tok, err := extractSPNEGOFromNTLM(r.data)
	if err != nil {
		m.t.Errorf("mock: session setup #2 token: %v", err)
		return m.reply(r, smbStatusLogonFailure, make([]byte, 8), nil)
	}
	info := parseType3ForTest(m.t, tok)
	ok := info.user == m.user && len(info.ntResp) > 16+28
	if ok {
		blob := info.ntResp[16:]
		// blob: 0101 00000000 0000 | time(8) | clientChallenge(8) | 0000 | AvPairs
		clientChallenge := blob[16:24]
		timeVal := binary.LittleEndian.Uint64(blob[8:16])
		avPairs := blob[28:]
		// 校验服务器下发的 AvPairs 原样带回（Timestamp 被替换，末尾可能追加 TargetName）
		if len(avPairs) < len(m.lastTargetInfo) {
			m.t.Logf("mock: AvPairs shorter than server's: %d < %d", len(avPairs), len(m.lastTargetInfo))
			ok = false
		}
		var cc [8]byte
		copy(cc[:], clientChallenge)
		in := ntlmV2ResponseInput{User: m.user, Password: m.pass, Domain: m.domain,
			ServerChallenge: m.challenge, ClientChallenge: cc, Time: timeVal, TargetInfo: avPairs}
		re := ntlmV2Compute(in)
		if string(re.NTProofStr[:]) != string(info.ntResp[:16]) {
			m.t.Logf("mock: NTProofStr mismatch (expected for wrong password)")
			ok = false
		}
	}
	if !ok {
		return m.reply(r, smbStatusLogonFailure, make([]byte, 8), nil)
	}
	m.authed = true
	params := make([]byte, 8)
	params[0] = 0xff
	return m.reply(r, 0, params, nil)
}

func (m *mockSMB) handleNTCreate(r *smbReply) []byte {
	if !m.authed {
		return m.reply(r, smbStatusAccessDenied, make([]byte, 68), nil)
	}
	fnLen := int(le16(r.params[5:7]))
	disp := le32(r.params[35:39])
	options := le32(r.params[39:43])
	var name string
	if r.flags2&smbFlags2Unicode != 0 {
		name = decodeUTF16LE(r.data[1 : 1+fnLen])
	} else {
		name = string(r.data[1 : 1+fnLen])
	}
	name = strings.TrimRight(name, "\x00")
	full := "内部存储\\" + name
	if m.tid == 0 || m.tid == 0x0101 {
		full = "相册\\" + name
	}
	fail := func(st uint32) []byte {
		return m.reply(r, st, make([]byte, 68), nil)
	}
	existing, exists := m.files[full]
	switch disp {
	case smbDispOpen:
		if !exists {
			return fail(smbStatusObjectNameNotFound)
		}
	case smbDispCreate:
		if exists {
			return fail(smbStatusObjectNameCollision)
		}
		parent := full[:strings.LastIndex(full, `\`)]
		if _, ok := m.files[parent]; !ok {
			return fail(smbStatusObjectPathNotFound)
		}
		m.files[full] = &mockNode{}
		existing = m.files[full]
	case smbDispOverwriteIf:
		if exists && existing.isDir {
			return fail(smbStatusFileIsADirectory)
		}
		if !exists {
			parent := full[:strings.LastIndex(full, `\`)]
			if _, ok := m.files[parent]; !ok {
				return fail(smbStatusObjectPathNotFound)
			}
			existing = &mockNode{}
			m.files[full] = existing
		} else {
			existing.data = nil // 就地截断（保留节点指针）
		}
	}
	isDir := existing.isDir
	if (options&smbOptDirectory != 0) && !isDir {
		return fail(smbStatusNotADirectory)
	}
	if (options&smbOptNonDirectory != 0) && isDir {
		return fail(smbStatusFileIsADirectory)
	}
	fid := m.nextFid
	m.nextFid++
	m.fids[fid] = full
	m.fidIsDir[fid] = isDir

	p := make([]byte, 68)
	p[0] = 0xff
	binary.LittleEndian.PutUint16(p[5:7], fid)
	binary.LittleEndian.PutUint32(p[7:11], 1) // CreateAction=FILE_OPENED/CREATED
	binary.LittleEndian.PutUint32(p[43:47], 0x20)
	binary.LittleEndian.PutUint64(p[55:63], uint64(len(existing.data)))
	if isDir {
		p[67] = 1
	}
	return m.reply(r, 0, p, nil)
}

func encodeFindEntry(name string, isDir bool, size int64, level uint16, last bool) []byte {
	fixed := 64
	if level == smbFindInfoBothDir {
		fixed = 94
	}
	nameB := utf16le(name)
	recLen := fixed + len(nameB)
	var rec []byte
	if last {
		rec = make([]byte, recLen)
	} else {
		pad := (4 - recLen%4) % 4
		rec = make([]byte, recLen+pad)
		binary.LittleEndian.PutUint32(rec[0:4], uint32(len(rec)))
	}
	// FileIndex
	binary.LittleEndian.PutUint32(rec[4:8], 0)
	// LastWriteTime at 24..32 (FILETIME)
	binary.LittleEndian.PutUint64(rec[24:32], 0x01D0000000000000)
	binary.LittleEndian.PutUint64(rec[40:48], uint64(size))
	attrs := uint32(0x20)
	if isDir {
		attrs = 0x10
	}
	binary.LittleEndian.PutUint32(rec[56:60], attrs)
	binary.LittleEndian.PutUint32(rec[60:64], uint32(len(nameB)))
	copy(rec[fixed:], nameB)
	return rec
}

func (m *mockSMB) handleTrans2(r *smbReply) []byte {
	setup := le16(r.params[28:30])
	pCount := int(le16(r.params[18:20]))
	pOff := int(le16(r.params[20:22]))
	if pOff < 0 || pOff+pCount > len(r.raw) {
		m.t.Errorf("mock: trans2 params out of range off=%d n=%d raw=%d", pOff, pCount, len(r.raw))
		return m.reply(r, smbStatusInvalidParameter(), make([]byte, 20), nil)
	}
	pb := r.raw[pOff : pOff+pCount]
	switch setup {
	case smbTrans2FindFirst2:
		level := le16(pb[6:8])
		pattern := decodeUTF16LE(pb[12:])
		if i := strings.IndexByte(pattern, 0); i >= 0 {
			pattern = pattern[:i]
		}
		dir := strings.TrimSuffix(pattern, `\*`)
		if dir == "*" {
			dir = ""
		}
		prefix := "内部存储\\"
		if m.tid != 0x0100 {
			prefix = "相册\\"
		}
		var names []string
		if dir == "" {
			names = []string{"照片 1.jpg", "DCIM"}
		} else if dir == "DCIM" {
			names = []string{"Camera", "说明.txt"}
		} else {
			names = nil
		}
		var data []byte
		for i, nm := range names {
			path := prefix + dir
			if dir != "" {
				path += `\`
			}
			path += nm
			node := m.files[path]
			var nodeData []byte
			isDir := false
			if node != nil {
				nodeData = node.data
				isDir = node.isDir
			}
			data = append(data, encodeFindEntry(nm, isDir, int64(len(nodeData)), level, i == len(names)-1)...)
		}
		return m.trans2Reply(r, data, 0x2222, uint16(len(names)), 1)

	case smbTrans2FindNext2:
		return m.trans2Reply(r, nil, 0, 0, 1)
	}
	return m.reply(r, smbStatusNotSupported, make([]byte, 20), nil)
}

func (m *mockSMB) trans2Reply(r *smbReply, entries []byte, sid uint16, searchCnt uint16, endOfSearch uint16) []byte {
	// TRANSACTION2 响应：参数块 = FIND_FIRST2/NEXT2 结果参数（10 字节），数据块 = 目录项数组。
	const base = 32 + 1 + 20 + 2 // = 55
	pOff := base
	dp := make([]byte, 10)
	binary.LittleEndian.PutUint16(dp[0:2], sid)
	binary.LittleEndian.PutUint16(dp[2:4], searchCnt)
	binary.LittleEndian.PutUint16(dp[4:6], endOfSearch)
	pad := (4 - (pOff+len(dp))%4) % 4
	dOff := pOff + len(dp) + pad

	sp := make([]byte, 20)                                         // 10 words
	binary.LittleEndian.PutUint16(sp[0:2], uint16(len(dp)))        // TotalParameterCount
	binary.LittleEndian.PutUint16(sp[2:4], uint16(len(entries)))   // TotalDataCount
	binary.LittleEndian.PutUint16(sp[6:8], uint16(len(dp)))        // ParameterCount
	binary.LittleEndian.PutUint16(sp[8:10], uint16(pOff))          // ParameterOffset
	binary.LittleEndian.PutUint16(sp[12:14], uint16(len(entries))) // DataCount
	binary.LittleEndian.PutUint16(sp[14:16], uint16(dOff))         // DataOffset

	data := make([]byte, 0, pad+len(dp)+len(entries))
	data = append(data, dp...)
	for i := 0; i < pad; i++ {
		data = append(data, 0)
	}
	data = append(data, entries...)
	return m.reply(r, 0, sp, data)
}

func (m *mockSMB) parseCreateDirName(r *smbReply) string {
	d := r.data
	if len(d) > 0 && d[0] == 0x04 {
		d = d[1:]
	}
	s := decodeUTF16LE(d)
	if i := strings.IndexByte(s, 0); i >= 0 {
		s = s[:i]
	}
	return "内部存储\\" + s
}

// TestSMBCliAgainstMockServer 走完整链路。
func TestSMBCliAgainstMockServer(t *testing.T) {
	m := newMockSMB(t)
	defer m.stop()
	host, port := m.addr()

	c, err := smbDial(host, port, testing.Verbose())
	if err != nil {
		t.Fatalf("smbDial: %v", err)
	}
	defer c.closeConn()
	if err := c.login(m.user, "wrong-password"); err == nil || !strings.Contains(err.Error(), "登录失败") {
		t.Fatalf("wrong password should fail with 登录失败, got: %v", err)
	}
	// 错误口令后重新拨号（mock 的连接已消耗两轮 setup）
	c.closeConn()
	c, err = smbDial(host, port, testing.Verbose())
	if err != nil {
		t.Fatalf("smbDial #2: %v", err)
	}
	defer c.closeConn()
	if err := c.login(m.user, m.pass); err != nil {
		t.Fatalf("login: %v", err)
	}
	if err := c.treeConnect("内部存储"); err != nil {
		t.Fatalf("treeConnect: %v", err)
	}
	entries, err := c.listDir("")
	if err != nil {
		t.Fatalf("listDir root: %v", err)
	}
	if len(entries) != 2 || entries[0].Name != "照片 1.jpg" || entries[0].IsDir || entries[0].Size != int64(len("hello huawei share smb1")) || !entries[1].IsDir || entries[1].Name != "DCIM" {
		t.Fatalf("unexpected root entries: %+v", entries)
	}
	entries, err = c.listDir("DCIM")
	if err != nil {
		t.Fatalf("listDir DCIM: %v", err)
	}
	if len(entries) != 2 || entries[0].Name != "Camera" || !entries[0].IsDir || entries[1].Name != "说明.txt" {
		t.Fatalf("unexpected DCIM entries: %+v", entries)
	}

	dir := t.TempDir()
	// 下载中文名文件
	dl := filepath.Join(dir, "照片 1.jpg")
	if err := c.smbGet(`照片 1.jpg`, dl, nil); err != nil {
		t.Fatalf("smbGet: %v", err)
	}
	got, _ := os.ReadFile(dl)
	if string(got) != "hello huawei share smb1" {
		t.Fatalf("downloaded content mismatch: %q", got)
	}
	// 下载不存在的文件
	if err := c.smbGet(`不存在.bin`, filepath.Join(dir, "x.bin"), nil); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("missing file should report not found, got: %v", err)
	}

	// 上传：先建目录，再传 200KB 的多块文件，验证 byte-for-byte；再验证覆盖保护
	if err := c.mkdirAll(`Download\子目录`); err != nil {
		t.Fatalf("mkdirAll: %v", err)
	}
	big := make([]byte, 200000)
	for i := range big {
		big[i] = byte(i*7 + i>>8)
	}
	src := filepath.Join(dir, "上传 测试.bin")
	if err := os.WriteFile(src, big, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := c.smbPut(src, `Download\子目录\上传 测试.bin`, false, nil); err != nil {
		t.Fatalf("smbPut: %v", err)
	}
	node := m.files[`内部存储\Download\子目录\上传 测试.bin`]
	if node == nil {
		t.Fatalf("mock server did not receive the file; files=%v", keysOf(m.files))
	}
	if len(node.data) != len(big) {
		t.Fatalf("uploaded size %d != %d", len(node.data), len(big))
	}
	for i := range big {
		if node.data[i] != big[i] {
			t.Fatalf("uploaded byte %d differs: %d != %d", i, node.data[i], big[i])
		}
	}
	// 不带 -overwrite 再传同名文件应被拒绝
	if err := c.smbPut(src, `Download\子目录\上传 测试.bin`, false, nil); err == nil || !strings.Contains(err.Error(), "已存在") {
		t.Fatalf("duplicate put should fail with 已存在, got: %v", err)
	}
	// -overwrite 覆盖成更短的内容
	small := filepath.Join(dir, "small.bin")
	if err := os.WriteFile(small, []byte("tiny"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := c.smbPut(small, `Download\子目录\上传 测试.bin`, true, nil); err != nil {
		t.Fatalf("overwrite smbPut: %v", err)
	}
	if string(node.data) != "tiny" {
		t.Fatalf("overwrite did not truncate: %q", node.data)
	}
	// 上传到不存在的目录（未 mkdir）应报路径不存在
	if err := c.smbPut(small, `NoSuchDir\x.bin`, false, nil); err == nil {
		t.Fatalf("put into missing dir should fail")
	}

	c.treeDisconnect()
	c.logoff()
}

func keysOf(m map[string]*mockNode) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

// TestSMBCommandLine 验证四个 CLI 子命令的参数解析与端到端流程（对着本地模拟服务端）。
func TestSMBCommandLine(t *testing.T) {
	m := newMockSMB(t)
	defer m.stop()
	host, port := m.addr()
	portS := strconvItoa(port)
	base := []string{"-peer", host, "-port", portS, "-user", m.user, "-pass", m.pass}

	if code := cmdSMBShares(base); code != 0 {
		t.Fatalf("cmdSMBShares exit=%d", code)
	}
	if code := cmdSMBLs(append(append([]string{}, base...), "-path", "DCIM")); code != 0 {
		t.Fatalf("cmdSMBLs exit=%d", code)
	}
	tmp := t.TempDir()
	if code := cmdSMBGet(append(append([]string{}, base...), "-remote", `DCIM\Camera\IMG_0001.txt`, "-out", tmp)); code != 0 {
		t.Fatalf("cmdSMBGet exit=%d", code)
	}
	if b, err := os.ReadFile(filepath.Join(tmp, "IMG_0001.txt")); err != nil || string(b) != "0123456789" {
		t.Fatalf("cmdSMBGet result: %v %q", err, b)
	}
	src := filepath.Join(tmp, "to-phone.txt")
	if err := os.WriteFile(src, []byte("cli upload payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := cmdSMBPut(append(append([]string{}, base...), "-path", "Download/CLI", "-file", src)); code != 0 {
		t.Fatalf("cmdSMBPut exit=%d", code)
	}
	if n := m.files[`内部存储\Download\CLI\to-phone.txt`]; n == nil || string(n.data) != "cli upload payload" {
		t.Fatalf("cmdSMBPut did not land on mock: %v", keysOf(m.files))
	}
}

func strconvItoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
func TestSMBProbeSMB1Mock(t *testing.T) {
	m := newMockSMB(t)
	defer m.stop()
	host, port := m.addr()
	if !smbProbeSMB1At(host, port) {
		t.Fatal("SMB1-only mock server should be detected by the probe")
	}
}

func TestSMBProbeRejectsPlainTCP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close() // 连上就断：不是 SMB1 服务
		}
	}()
	addr := ln.Addr().(*net.TCPAddr)
	if smbProbeSMB1At("127.0.0.1", addr.Port) {
		t.Fatal("plain TCP listener must not be reported as SMB1 host")
	}
}
