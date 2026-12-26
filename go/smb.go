// SPDX-License-Identifier: GPL-3.0-only
//
// smb.go: 纯 Go 的 SMB1（NT LM 0.12）客户端，供旧款鸿蒙 2/3/4 设备
// “华为分享 → 共享至电脑” 使用。该服务是 Samba 风格的 SMB1 服务
// （端口 TCP 445，扩展安全 / NTLMSSP + NTLMv2），共享名通常为
// “内部存储” 和 “相册”。
//
// 实现范围：NEGOTIATE / SESSION_SETUP_ANDX（SPNEGO + NTLMv2）/
// TREE_CONNECT_ANDX / NT_CREATE_ANDX / READ_ANDX / WRITE_ANDX / CLOSE /
// TRANSACTION2 FIND_FIRST2 / FIND_NEXT2 / FIND_CLOSE2 / CREATE_DIRECTORY /
// TREE_DISCONNECT / LOGOFF_ANDX。线格式对照 impacket smb.py（MS-CIFS）。
package main

import (
	"bufio"
	"crypto/md5"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"strings"
	"time"
)

const (
	smbCmdCreateDirectory = 0x00
	smbCmdClose           = 0x04
	smbCmdTransaction2    = 0x32
	smbCmdFindClose2      = 0x34
	smbCmdTreeDisconnect  = 0x71
	smbCmdNegotiate       = 0x72
	smbCmdSessionSetup    = 0x73
	smbCmdLogoffAndX      = 0x74
	smbCmdTreeConnect     = 0x75
	smbCmdNTCreateAndX    = 0xa2
	smbCmdReadAndX        = 0x2e
	smbCmdWriteAndX       = 0x2f

	smbTrans2FindFirst2 = 0x0001
	smbTrans2FindNext2  = 0x0002

	smbCapUnicode          = 0x0004
	smbCapUseNTErrors      = 0x0040
	smbCapNT_SMBS          = 0x0010
	smbCapLargeReadX       = 0x00004000
	smbCapLargeWriteX      = 0x00008000
	smbCapExtendedSecurity = 0x80000000

	smbFlags1Pathcaseless      = 0x08
	smbFlags1CanonicalizedPath = 0x10
	smbFlags2LongNames         = 0x0001
	smbFlags2SecuritySignature = 0x0004
	smbFlags2ExtendedSecurity  = 0x0800
	smbFlags2NTStatus          = 0x4000
	smbFlags2Unicode           = 0x8000

	smbSecSignaturesRequired = 0x08

	// NTSTATUS
	smbStatusSuccess                = 0x00000000
	smbStatusBufferOverflow         = 0x80000005
	smbStatusMoreProcessingRequired = 0xc0000016
	smbStatusLogonFailure           = 0xc000006d
	smbStatusAccessDenied           = 0xc0000022
	smbStatusObjectNameNotFound     = 0xc0000034
	smbStatusObjectNameCollision    = 0xc0000035
	smbStatusObjectPathNotFound     = 0xc000003a
	smbStatusObjectNameInvalid      = 0xc0000033
	smbStatusInvalidHandle          = 0xc0000008
	smbStatusNotSupported           = 0xc00000bb
	smbStatusNetworkAccessDenied    = 0xc00000ca
	smbStatusBadNetworkName         = 0xc00000cc
	smbStatusDirNotEmpty            = 0xc0000101
	smbStatusNotADirectory          = 0xc0000103
	smbStatusFileIsADirectory       = 0xc00000ba

	// 打开/创建选项
	smbFileReadData    = 0x00000001
	smbFileWriteData   = 0x00000002
	smbFileAppendData  = 0x00000004
	smbFileReadAttrs   = 0x00000080
	smbFileWriteAttrs  = 0x00000100
	smbSync            = 0x00100000
	smbShareRead       = 0x01
	smbShareWrite      = 0x02
	smbShareDelete     = 0x04
	smbDispOpen        = 0x00000001
	smbDispCreate      = 0x00000002
	smbDispOverwriteIf = 0x00000005
	smbOptDirectory    = 0x00000001
	smbOptNonDirectory = 0x00000040
	smbAttrDirectory   = 0x10

	smbFindAttrAll       = 0x0037 // readonly|hidden|system|directory|archive
	smbFindCloseAtEOS    = 0x0002
	smbFindReturnResume  = 0x0004
	smbFindInfoDirectory = 0x0101 // SMB_FIND_FILE_DIRECTORY_INFO
	smbFindInfoBothDir   = 0x0104 // SMB_FIND_FILE_BOTH_DIRECTORY_INFO

	smbFrameMax = 1 << 24
)

func le16(b []byte) uint16 { return binary.LittleEndian.Uint16(b) }
func le32(b []byte) uint32 { return binary.LittleEndian.Uint32(b) }
func le64(b []byte) uint64 { return binary.LittleEndian.Uint64(b) }

func put16(b []byte, v uint16) []byte { return append(b, byte(v), byte(v>>8)) }
func put32(b []byte, v uint32) []byte {
	return append(b, byte(v), byte(v>>8), byte(v>>16), byte(v>>24))
}

// smbStatusText 把 NTSTATUS / DOS 错误转成便于排查的文字。
func smbStatusText(st uint32) string {
	if st == 0 {
		return "ok"
	}
	if st&0xE0000000 == 0xE0000000 { // 非 NT 状态：class<<16 | code
		class := byte((st >> 16) & 0xff)
		code := uint16(st & 0xffff)
		return fmt.Sprintf("class=0x%02x code=0x%04x", class, code)
	}
	names := map[uint32]string{
		smbStatusMoreProcessingRequired: "STATUS_MORE_PROCESSING_REQUIRED",
		smbStatusLogonFailure:           "STATUS_LOGON_FAILURE（用户名或密码不对）",
		smbStatusAccessDenied:           "STATUS_ACCESS_DENIED（拒绝访问）",
		smbStatusObjectNameNotFound:     "STATUS_OBJECT_NAME_NOT_FOUND（路径不存在）",
		smbStatusObjectNameCollision:    "STATUS_OBJECT_NAME_COLLISION（目标已存在）",
		smbStatusObjectPathNotFound:     "STATUS_OBJECT_PATH_NOT_FOUND（上级目录不存在）",
		smbStatusObjectNameInvalid:      "STATUS_OBJECT_NAME_INVALID（文件名不合法）",
		smbStatusInvalidHandle:          "STATUS_INVALID_HANDLE（句柄无效）",
		smbStatusNotSupported:           "STATUS_NOT_SUPPORTED（服务端不支持该请求；请确认共享访问已开启）",
		smbStatusNetworkAccessDenied:    "STATUS_NETWORK_ACCESS_DENIED（网络访问被拒绝）",
		smbStatusBadNetworkName:         "STATUS_BAD_NETWORK_NAME（共享名不存在）",
		smbStatusFileIsADirectory:       "STATUS_FILE_IS_A_DIRECTORY（目标是目录）",
		smbStatusNotADirectory:          "STATUS_NOT_A_DIRECTORY（目标不是目录）",
		smbStatusBufferOverflow:         "STATUS_BUFFER_OVERFLOW（数据被截断）",
	}
	if s, ok := names[st]; ok {
		return fmt.Sprintf("%s [0x%08X]", s, st)
	}
	return fmt.Sprintf("NTSTATUS 0x%08X", st)
}

// ---- 连接 ----

type smbClient struct {
	conn    net.Conn
	host    string
	port    int
	debug   bool
	timeout time.Duration

	uid           uint16
	tid           uint16
	mid           uint16
	pid           uint16
	flags2        uint16
	unicodeWanted bool

	maxBuffer  uint32
	maxRaw     uint32
	caps       uint32
	secMode    byte
	serverGUID [16]byte
	serverOS   string
	serverLan  string

	signActive bool
	signKey    []byte
	signSeq    uint32
}

// smbDial 建立到 host:port 的 TCP 连接并完成 NEGOTIATE。
func smbDial(host string, port int, debug bool) (*smbClient, error) {
	return smbDialTimeout(host, port, debug, 8*time.Second, 30*time.Second)
}

// smbDialTimeout 是 smbDial 的可调超时版本：局域网快速探测（SMB1 端口扫描）时
// 用几百毫秒的连接超时，避免对不在线的主机长时间空等。
func smbDialTimeout(host string, port int, debug bool, dialTimeout, ioTimeout time.Duration) (*smbClient, error) {
	if port == 0 {
		port = 445
	}
	addr := net.JoinHostPort(host, fmt.Sprintf("%d", port))
	conn, err := net.DialTimeout("tcp", addr, dialTimeout)
	if err != nil {
		return nil, fmt.Errorf("连接 %s 失败: %v（请确认设备已开启“华为分享 → 共享至电脑”并在同一 Wi-Fi）", addr, err)
	}
	c := &smbClient{
		conn: conn, host: host, port: port, debug: debug, timeout: ioTimeout,
		pid:    uint16(os.Getpid() & 0xffff),
		flags2: smbFlags2ExtendedSecurity | smbFlags2NTStatus | smbFlags2LongNames,
	}
	if err := c.negotiate(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return c, nil
}

// smbProbeSMB1 判断 host:445 是否是一台只讲 SMB1（NT LM 0.12）且支持扩展安全
// 的共享服务 —— 华为/荣耀手机、平板（HarmonyOS 2/3/4）的“共享至电脑”正是这种，
// 而 Windows 10/11 默认关掉 SMB1，会被这里的协商直接拒绝，因此能有效区分。
func smbProbeSMB1(host string) bool {
	return smbProbeSMB1At(host, 445)
}

// smbProbeSMB1At 测试用：可指定端口（正式扫描固定 445）。
func smbProbeSMB1At(host string, port int) bool {
	c, err := smbDialTimeout(host, port, false, 450*time.Millisecond, 1500*time.Millisecond)
	if err != nil {
		return false
	}
	_ = c.closeConn()
	return true
}

func (c *smbClient) closeConn() error {
	if c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

func (c *smbClient) debugf(format string, args ...any) {
	if c.debug {
		fmt.Fprintf(os.Stderr, "[smb] "+format+"\n", args...)
	}
}

// smbReply 是解析后的 SMB1 响应报文。
type smbReply struct {
	raw       []byte
	cmd       byte
	status    uint32 // NTSTATUS（当 flags2 含 NT_STATUS）或合成的 DOS 状态
	ntStatus  bool
	flags1    byte
	flags2    uint16
	tid, uid  uint16
	pid, mid  uint16
	wcnt      int
	params    []byte
	data      []byte
	dataStart int // data 在 raw 里的起始偏移
}

// netbiosRead 读取一个 NetBIOS 会话消息（4 字节头 + 载荷）。
func netbiosRead(r io.Reader) ([]byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	if hdr[0] != 0x00 {
		return nil, fmt.Errorf("非 NetBIOS 会话消息（type=0x%02x）", hdr[0])
	}
	n := int(hdr[1])<<16 | int(hdr[2])<<8 | int(hdr[3])
	if n <= 0 || n > smbFrameMax {
		return nil, fmt.Errorf("NetBIOS 帧长度不合法: %d", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func netbiosWrite(w io.Writer, payload []byte) error {
	n := len(payload)
	if n > 0xffffff {
		return fmt.Errorf("SMB 报文过长: %d", n)
	}
	hdr := [4]byte{0x00, byte(n >> 16), byte(n >> 8), byte(n)}
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

func (c *smbClient) signPacket(pkt []byte) {
	if !c.signActive {
		return
	}
	binary.LittleEndian.PutUint32(pkt[14:18], c.signSeq)
	pkt[18], pkt[19], pkt[20], pkt[21] = 0, 0, 0, 0
	h := md5.New()
	h.Write(c.signKey)
	h.Write(pkt)
	sum := h.Sum(nil)
	copy(pkt[14:22], sum[:8])
	c.signSeq++
}

// roundTrip 发送一条 SMB（WordCount + Params + ByteCount + Data）请求并读回响应。
func (c *smbClient) roundTrip(cmd byte, params, data []byte) (*smbReply, error) {
	if len(params)%2 != 0 {
		return nil, fmt.Errorf("参数长度必须是 2 的倍数: %d", len(params))
	}
	if len(data) > 0xffff {
		return nil, fmt.Errorf("SMB1 数据段超过 65535 字节: %d", len(data))
	}
	total := 32 + 1 + len(params) + 2 + len(data)
	pkt := make([]byte, total)
	copy(pkt[0:4], []byte{0xff, 'S', 'M', 'B'})
	pkt[4] = cmd
	// 5..9 status = 0
	pkt[9] = smbFlags1Pathcaseless | smbFlags1CanonicalizedPath
	flags2 := c.flags2
	if c.signActive {
		flags2 |= smbFlags2SecuritySignature
	}
	binary.LittleEndian.PutUint16(pkt[10:12], flags2)
	// 12..14 pidHigh
	// 14..22 signature (zeros / signing)
	// 22..24 reserved
	binary.LittleEndian.PutUint16(pkt[24:26], c.tid)
	binary.LittleEndian.PutUint16(pkt[26:28], c.pid)
	binary.LittleEndian.PutUint16(pkt[28:30], c.uid)
	binary.LittleEndian.PutUint16(pkt[30:32], c.mid)
	c.mid++
	pkt[32] = byte(len(params) / 2)
	copy(pkt[33:], params)
	bc := 33 + len(params)
	binary.LittleEndian.PutUint16(pkt[bc:bc+2], uint16(len(data)))
	copy(pkt[bc+2:], data)
	c.signPacket(pkt)

	_ = c.conn.SetDeadline(time.Now().Add(c.timeout))
	c.debugf("-> cmd=0x%02x tid=%d uid=%d mid=%d len=%d params=%d data=%d", cmd, c.tid, c.uid, c.mid-1, len(pkt), len(params), len(data))
	if err := netbiosWrite(c.conn, pkt); err != nil {
		return nil, fmt.Errorf("发送 SMB 请求失败: %v", err)
	}
	for {
		raw, err := netbiosRead(c.conn)
		if err != nil {
			return nil, fmt.Errorf("读取 SMB 响应失败: %v", err)
		}
		r, err := parseSMBReply(raw)
		if err != nil {
			return nil, err
		}
		c.debugf("<- cmd=0x%02x status=0x%08x tid=%d uid=%d flags2=0x%04x wcnt=%d data=%d", r.cmd, r.status, r.tid, r.uid, r.flags2, r.wcnt, len(r.data))
		if r.cmd == 0x21 { // 少数服务端会插入 LOCKING_ANDX 异步通知：跳过
			continue
		}
		if r.cmd != cmd {
			return nil, fmt.Errorf("SMB 响应命令不匹配: 期望 0x%02x 实际 0x%02x", cmd, r.cmd)
		}
		return r, nil
	}
}

func parseSMBReply(raw []byte) (*smbReply, error) {
	if len(raw) < 35 || raw[0] != 0xff || raw[1] != 'S' || raw[2] != 'M' || raw[3] != 'B' {
		return nil, errors.New("响应不是 SMB1 报文（可能对端只支持 SMB2/3）")
	}
	r := &smbReply{raw: raw}
	r.cmd = raw[4]
	r.flags1 = raw[9]
	r.flags2 = binary.LittleEndian.Uint16(raw[10:12])
	r.tid = binary.LittleEndian.Uint16(raw[24:26])
	r.pid = binary.LittleEndian.Uint16(raw[26:28])
	r.uid = binary.LittleEndian.Uint16(raw[28:30])
	r.mid = binary.LittleEndian.Uint16(raw[30:32])
	if r.flags2&smbFlags2NTStatus != 0 {
		r.status = binary.LittleEndian.Uint32(raw[5:9])
		r.ntStatus = true
	} else {
		class := raw[5]
		code := binary.LittleEndian.Uint16(raw[7:9])
		if class == 0 && code == 0 {
			r.status = 0
		} else {
			r.status = 0xE0000000 | uint32(class)<<16 | uint32(code)
		}
	}
	r.wcnt = int(raw[32])
	pEnd := 33 + 2*r.wcnt
	if pEnd+2 > len(raw) {
		return nil, fmt.Errorf("SMB 响应参数区越界（wcnt=%d len=%d）", r.wcnt, len(raw))
	}
	r.params = raw[33:pEnd]
	bc := int(binary.LittleEndian.Uint16(raw[pEnd : pEnd+2]))
	dStart := pEnd + 2
	dEnd := dStart + bc
	if dEnd > len(raw) {
		// 容错：ByteCount 比实际长时截到报文尾
		dEnd = len(raw)
	}
	r.data = raw[dStart:dEnd]
	r.dataStart = dStart
	return r, nil
}

func (r *smbReply) ok() bool { return r.status == smbStatusSuccess }

// ---- NEGOTIATE ----

func (c *smbClient) negotiate() error {
	dialects := append([]byte{0x02}, []byte("NT LM 0.12\x00")...)
	r, err := c.roundTrip(smbCmdNegotiate, nil, dialects)
	if err != nil {
		return err
	}
	if r.status != 0 {
		return fmt.Errorf("SMB 协商失败: %s", smbStatusText(r.status))
	}
	if r.wcnt < 17 {
		return fmt.Errorf("SMB 协商响应参数过短（WordCount=%d）", r.wcnt)
	}
	p := r.params
	dialect := le16(p[0:2])
	if dialect == 0xffff {
		return errors.New("设备不接受 NT LM 0.12（可能只支持 SMB2/3，或共享服务未开启）")
	}
	c.secMode = p[2]
	c.maxBuffer = le32(p[7:11])
	c.maxRaw = le32(p[11:15])
	c.caps = le32(p[19:23])
	c.unicodeWanted = r.flags2&smbFlags2Unicode != 0
	if c.caps&smbCapExtendedSecurity == 0 {
		return errors.New("设备未启用扩展安全（NTLMSSP），本工具的 SMB 通道只实现扩展安全 + NTLMv2")
	}
	if len(r.data) < 16 {
		return errors.New("SMB 协商响应的安全数据过短（缺少 ServerGUID / SPNEGO）")
	}
	copy(c.serverGUID[:], r.data[:16])
	c.debugf("negotiate: dialect=0x%04x secMode=0x%02x maxBuffer=%d maxRaw=%d caps=0x%08x unicode=%v", dialect, c.secMode, c.maxBuffer, c.maxRaw, c.caps, c.unicodeWanted)
	return nil
}

// ---- SESSION_SETUP_ANDX ----

func (c *smbClient) sessionSetupRequest(blob []byte) (*smbReply, error) {
	params := make([]byte, 24)
	params[0] = 0xff // AndXCommand: none
	// AndXReserved, AndXOffset = 0
	binary.LittleEndian.PutUint16(params[4:6], 61440) // MaxBufferSize
	binary.LittleEndian.PutUint16(params[6:8], 2)     // MaxMpxCount
	binary.LittleEndian.PutUint16(params[8:10], 1)    // VcNumber
	// SessionKey = 0
	binary.LittleEndian.PutUint16(params[14:16], uint16(len(blob))) // SecurityBlobLength
	// Reserved = 0
	binary.LittleEndian.PutUint32(params[20:24],
		smbCapExtendedSecurity|smbCapUseNTErrors|smbCapUnicode|smbCapLargeReadX|smbCapLargeWriteX)
	data := make([]byte, 0, len(blob)+11)
	data = append(data, blob...)
	data = append(data, "Unix\x00Samba\x00"...)
	return c.roundTrip(smbCmdSessionSetup, params, data)
}

// login 做 NTLMv2（SPNEGO 包装）两轮会话建立。
func (c *smbClient) login(user, password string) error {
	auth := newNTLMAuthState(user, password, c.host)
	r, err := c.sessionSetupRequest(spnegoNegTokenInit(auth.Type1))
	if err != nil {
		return err
	}
	if r.status == 0 { // 匿名/访客直接通过
		c.uid = r.uid
		c.finishLogin(nil)
		return nil
	}
	if r.status != smbStatusMoreProcessingRequired {
		return fmt.Errorf("NTLM 协商失败: %s", smbStatusText(r.status))
	}
	c.uid = r.uid
	if r.wcnt < 4 {
		return errors.New("SESSION_SETUP 响应缺少安全数据")
	}
	blobLen := int(binary.LittleEndian.Uint16(r.params[6:8]))
	if blobLen <= 0 || blobLen > len(r.data) {
		blobLen = len(r.data)
	}
	chanMsg, err := extractSPNEGOFromNTLM(r.data[:blobLen])
	if err != nil {
		return fmt.Errorf("解析服务器 NTLM 挑战失败: %v", err)
	}
	t2, err := parseNTLMType2(chanMsg)
	if err != nil {
		return err
	}
	type3, key, err := auth.respond(t2)
	if err != nil {
		return err
	}
	r2, err := c.sessionSetupRequest(spnegoNegTokenResp(type3))
	if err != nil {
		return err
	}
	if r2.status != 0 {
		return fmt.Errorf("登录失败: %s", smbStatusText(r2.status))
	}
	c.uid = r2.uid
	// 解析响应里的 NativeOS / NativeLanMan（可选，用于显示）
	c.finishLogin(key[:])
	return nil
}

func (c *smbClient) finishLogin(sessionKey []byte) {
	if c.unicodeWanted {
		c.flags2 |= smbFlags2Unicode
	}
	if c.secMode&smbSecSignaturesRequired != 0 && len(sessionKey) == 16 {
		c.signActive = true
		c.signKey = append([]byte(nil), sessionKey...)
		c.signSeq = 1
	}
}

// ---- TREE_CONNECT_ANDX / 断开 ----

func (c *smbClient) treeConnect(share string) error {
	sharePath := `\\` + c.host + `\` + share
	params := []byte{0xff, 0x00, 0x00, 0x00} // AndXCommand none, reserved, offset
	params = put16(params, 0)                // Flags
	params = put16(params, 1)                // PasswordLength: 扩展安全下固定 1（一个 0 字节）
	data := []byte{0x00}                     // Password
	if c.flags2&smbFlags2Unicode != 0 {
		data = append(data, utf16le(sharePath)...)
		data = append(data, 0, 0)
	} else {
		data = append(data, sharePath...)
		data = append(data, 0)
	}
	data = append(data, "?????\x00"...)
	r, err := c.roundTrip(smbCmdTreeConnect, params, data)
	if err != nil {
		return err
	}
	if r.status != 0 {
		return fmt.Errorf("连接共享 \\\\%s\\%s 失败: %s", c.host, share, smbStatusText(r.status))
	}
	c.tid = r.tid
	c.debugf("treeConnect ok: share=%s tid=%d", share, c.tid)
	return nil
}

func (c *smbClient) treeDisconnect() {
	if c.tid == 0 {
		return
	}
	_, _ = c.roundTrip(smbCmdTreeDisconnect, nil, nil)
	c.tid = 0
}

func (c *smbClient) logoff() {
	_, _ = c.roundTrip(smbCmdLogoffAndX, []byte{0xff, 0x00, 0x00, 0x00}, nil)
	c.uid = 0
}

// ---- 文件操作 ----

// ntCreate 打开/创建文件或目录，返回 FID、是否目录、文件大小。
func (c *smbClient) ntCreate(remotePath string, access, disposition, options uint32) (fid uint16, isDir bool, size int64, err error) {
	remotePath = strings.ReplaceAll(remotePath, "/", `\`)
	remotePath = strings.TrimPrefix(remotePath, `\`)
	unicode := c.flags2&smbFlags2Unicode != 0
	var nameBytes []byte
	// 末尾带一个 NUL 终止符并计入 FileNameLength（与 Windows 客户端一致，Samba 侧
	// 解析 NT_CREATE 路径时按 STR_TERMINATE 处理，带 NUL 最稳妥）。
	if unicode {
		nameBytes = append(utf16le(remotePath), 0, 0)
	} else {
		nameBytes = append([]byte(remotePath), 0)
	}
	params := []byte{0xff, 0x00, 0x00, 0x00}       // AndXCommand none
	params = append(params, 0x00)                  // Reserved
	params = put16(params, uint16(len(nameBytes))) // FileNameLength
	params = put32(params, 0)                      // CreateFlags
	params = put32(params, 0)                      // RootFid
	params = put32(params, access)                 // AccessMask
	params = put32(params, 0)                      // AllocationSize lo
	params = put32(params, 0)                      // AllocationSize hi
	params = put32(params, 0)                      // FileAttributes
	params = put32(params, smbShareRead|smbShareWrite|smbShareDelete)
	params = put32(params, disposition)
	params = put32(params, options)
	params = put32(params, 2)  // Impersonation: Impersonation
	params = append(params, 3) // SecurityFlags
	if len(params) != 48 {
		return 0, false, 0, fmt.Errorf("内部错误: NT_CREATE 参数长度 %d", len(params))
	}
	var data []byte
	if unicode {
		data = append(data, 0x00) // 对齐到偶地址
	} else {
		data = append(data, 0x00) // BufferFormat 0x00
	}
	data = append(data, nameBytes...)
	r, err := c.roundTrip(smbCmdNTCreateAndX, params, data)
	if err != nil {
		return 0, false, 0, err
	}
	if r.status != 0 {
		return 0, false, 0, &smbError{op: "打开 " + remotePath, status: r.status}
	}
	if r.wcnt < 34 {
		return 0, false, 0, fmt.Errorf("NT_CREATE 响应过短（WordCount=%d）", r.wcnt)
	}
	p := r.params
	fid = le16(p[5:7])
	isDir = p[67] != 0
	size = int64(le64(p[55:63]))
	return fid, isDir, size, nil
}

// smbError 携带状态码，便于调用方区分“已存在”“不存在”等。
type smbError struct {
	op     string
	status uint32
}

func (e *smbError) Error() string { return e.op + ": " + smbStatusText(e.status) }

func smbErrStatus(err error) uint32 {
	var se *smbError
	if errors.As(err, &se) {
		return se.status
	}
	return 0xffffffff
}

// smbErrIsCollision / smbErrIsMissing 同时识别 NTSTATUS 与 DOS 风格状态码。
func smbErrIsCollision(err error) bool {
	st := smbErrStatus(err)
	return st == smbStatusObjectNameCollision || st == 0xE0010000|80 // ERRDOS ERRfilexists
}

func smbErrIsMissing(err error) bool {
	st := smbErrStatus(err)
	switch st {
	case smbStatusObjectNameNotFound, smbStatusObjectPathNotFound,
		0xE0010000 | 2,  // ERRDOS ERRbadfile
		0xE0010000 | 3,  // ERRDOS ERRbadpath
		0xE0010000 | 18: // ERRDOS ERRnofiles
		return true
	}
	return false
}

// chunkSize 返回单次 READ/WRITE 的数据块大小（不超过协商的 MaxBufferSize）。
func (c *smbClient) chunkSize() int {
	sz := int(c.maxBuffer)
	if sz <= 0 || sz > 60000 {
		sz = 60000
	}
	if sz < 4096 {
		sz = 4096
	}
	return sz
}

func (c *smbClient) readAndX(fid uint16, off uint64, max int) ([]byte, error) {
	if max > 0xffff {
		max = 0xffff
	}
	params := []byte{0xff, 0x00, 0x00, 0x00}
	params = put16(params, fid)
	params = put32(params, uint32(off))
	params = put16(params, uint16(max)) // MaxCount
	params = put16(params, uint16(max)) // MinCount
	params = put32(params, 0)           // Reserved
	params = put16(params, uint16(max)) // Remaining
	params = put32(params, uint32(off>>32))
	r, err := c.roundTrip(smbCmdReadAndX, params, nil)
	if err != nil {
		return nil, err
	}
	if r.status != 0 {
		return nil, &smbError{op: "读取", status: r.status}
	}
	if r.wcnt < 12 {
		return nil, fmt.Errorf("READ_ANDX 响应过短（WordCount=%d）", r.wcnt)
	}
	p := r.params
	dataCount := int(le16(p[10:12]))
	dataOffset := int(le16(p[12:14]))
	dataHi := uint64(le32(p[14:18]))
	n := uint64(dataCount) + (dataHi << 16)
	if n == 0 {
		return nil, nil
	}
	if dataOffset < 0 || uint64(dataOffset)+n > uint64(len(r.raw)) {
		return nil, fmt.Errorf("READ_ANDX 数据越界: off=%d n=%d len=%d", dataOffset, n, len(r.raw))
	}
	out := make([]byte, n)
	copy(out, r.raw[dataOffset:dataOffset+int(n)])
	return out, nil
}

func (c *smbClient) writeAndX(fid uint16, off uint64, chunk []byte) (int, error) {
	if len(chunk) > 0xffff {
		return 0, fmt.Errorf("单次写入块过大: %d", len(chunk))
	}
	params := []byte{0xff, 0x00, 0x00, 0x00}
	params = put16(params, fid)
	params = put32(params, uint32(off))
	params = put32(params, 0x000000ff)         // Reserved（与 impacket 一致）
	params = put16(params, 0)                  // WriteMode
	params = put16(params, uint16(len(chunk))) // Remaining
	params = put16(params, 0)                  // DataLength_Hi
	params = put16(params, uint16(len(chunk))) // DataLength
	// 数据区起点 = 32 头 + 1 WordCount + 28 参数 + 2 ByteCount = 63；补 1 字节对齐到 64。
	dataOffset := 32 + 1 + 28 + 2
	pad := 0
	if dataOffset%2 != 0 {
		pad = 1
	}
	params = put16(params, uint16(dataOffset+pad)) // DataOffset
	params = put32(params, uint32(off>>32))        // HighOffset
	if len(params) != 28 {
		return 0, fmt.Errorf("内部错误: WRITE_ANDX 参数长度 %d", len(params))
	}
	data := make([]byte, pad+len(chunk))
	copy(data[pad:], chunk)
	r, err := c.roundTrip(smbCmdWriteAndX, params, data)
	if err != nil {
		return 0, err
	}
	if r.status != 0 {
		return 0, &smbError{op: "写入", status: r.status}
	}
	if r.wcnt < 6 {
		return 0, fmt.Errorf("WRITE_ANDX 响应过短（WordCount=%d）", r.wcnt)
	}
	return int(le16(r.params[4:6])), nil
}

func (c *smbClient) closeFid(fid uint16) error {
	params := put16(nil, fid)
	params = put32(params, 0)
	r, err := c.roundTrip(smbCmdClose, params, nil)
	if err != nil {
		return err
	}
	if r.status != 0 {
		return &smbError{op: "关闭句柄", status: r.status}
	}
	return nil
}

// createDir 创建单个目录（SMB_COM_CREATE_DIRECTORY）。已存在时返回 nil。
func (c *smbClient) createDir(remotePath string) error {
	remotePath = strings.Trim(strings.ReplaceAll(remotePath, "/", `\`), `\`)
	if remotePath == "" {
		return nil
	}
	data := []byte{0x04}
	if c.flags2&smbFlags2Unicode != 0 {
		data = append(data, utf16le(remotePath)...)
		data = append(data, 0, 0)
	} else {
		data = append(data, remotePath...)
		data = append(data, 0)
	}
	r, err := c.roundTrip(smbCmdCreateDirectory, nil, data)
	if err != nil {
		return err
	}
	if r.status == 0 || r.status == smbStatusObjectNameCollision {
		return nil
	}
	return &smbError{op: "创建目录 " + remotePath, status: r.status}
}

// mkdirAll 逐级创建目录。
func (c *smbClient) mkdirAll(dir string) error {
	dir = strings.Trim(strings.ReplaceAll(dir, "/", `\`), `\`)
	if dir == "" {
		return nil
	}
	parts := strings.Split(dir, `\`)
	cur := ""
	for _, part := range parts {
		if part == "" {
			continue
		}
		if cur == "" {
			cur = part
		} else {
			cur += `\` + part
		}
		if err := c.createDir(cur); err != nil {
			return err
		}
	}
	return nil
}

// ---- TRANSACTION2 / 列目录 ----

// trans2 发送一个 TRANSACTION2 请求，返回解析后的响应参数块与数据块。
func (c *smbClient) trans2(setup uint16, pblock, dblock []byte) (*smbReply, []byte, []byte, error) {
	maxData := int(c.maxBuffer)
	if maxData > 65504 {
		maxData = 65504
	}
	if maxData < 8192 {
		maxData = 8192
	}
	params := make([]byte, 0, 32)
	params = put16(params, uint16(len(pblock))) // TotalParameterCount
	params = put16(params, uint16(len(dblock))) // TotalDataCount
	params = put16(params, 1024)                // MaxParameterCount
	params = put16(params, uint16(maxData))     // MaxDataCount
	params = append(params, 0, 0)               // MaxSetupCount, Reserved1
	params = put16(params, 0)                   // Flags
	params = put32(params, 0)                   // Timeout
	params = put16(params, 0)                   // Reserved2
	params = put16(params, uint16(len(pblock))) // ParameterCount
	params = put16(params, 0)                   // ParameterOffset（下面回填）
	params = put16(params, uint16(len(dblock))) // DataCount
	params = put16(params, 0)                   // DataOffset（下面回填）
	params = append(params, 1, 0)               // SetupCount=1, Reserved3
	params = put16(params, setup)               // Setup[0]（TRANS2 子命令，1 个字）
	if len(params) != 30 {
		return nil, nil, nil, fmt.Errorf("内部错误: TRANS2 参数长度 %d", len(params))
	}
	// 偏移都从 SMB 报文头（0xFF 'S' 'M' 'B'）算起：32 字节头 + 1 字节 WordCount +
	// 30 字节参数 + 2 字节 ByteCount = 65 → Name(1 字节 0x00) 后为 66，再补齐到 4 字节边界。
	nameLen := 1
	headerFixed := 32 + 1 + len(params) + 2 + nameLen // = 66
	pad1 := (4 - headerFixed%4) % 4                   // = 2
	paramOff := headerFixed + pad1                    // = 68
	// 注意：ByteCount(2) 在 params 之后、Name 之前
	headerFixed = 32 + 1 + len(params) + 2 + nameLen
	binary.LittleEndian.PutUint16(params[20:22], uint16(paramOff))
	pad2 := (4 - (paramOff+len(pblock))%4) % 4
	dataOff := paramOff + len(pblock) + pad2
	binary.LittleEndian.PutUint16(params[24:26], uint16(dataOff))
	data := make([]byte, 0, nameLen+pad1+len(pblock)+pad2+len(dblock))
	data = append(data, 0x00)
	for i := 0; i < pad1; i++ {
		data = append(data, 0xff)
	}
	data = append(data, pblock...)
	if len(dblock) > 0 {
		for i := 0; i < pad2; i++ {
			data = append(data, 0xff)
		}
		data = append(data, dblock...)
	}
	r, err := c.roundTrip(smbCmdTransaction2, params, data)
	if err != nil {
		return nil, nil, nil, err
	}
	if r.status != 0 && r.status != smbStatusBufferOverflow {
		return r, nil, nil, &smbError{op: "TRANSACTION2", status: r.status}
	}
	if r.wcnt < 10 {
		return r, nil, nil, fmt.Errorf("TRANSACTION2 响应过短（WordCount=%d）", r.wcnt)
	}
	rp := r.params
	paramCount := int(le16(rp[6:8]))
	paramOffset := int(le16(rp[8:10]))
	dataCount := int(le16(rp[12:14]))
	dataOffset := int(le16(rp[14:16]))
	var outP, outD []byte
	if paramCount > 0 {
		if paramOffset < 0 || paramOffset+paramCount > len(r.raw) {
			return r, nil, nil, fmt.Errorf("TRANSACTION2 参数越界: off=%d n=%d len=%d", paramOffset, paramCount, len(r.raw))
		}
		outP = r.raw[paramOffset : paramOffset+paramCount]
	}
	if dataCount > 0 {
		if dataOffset < 0 || dataOffset+dataCount > len(r.raw) {
			return r, nil, nil, fmt.Errorf("TRANSACTION2 数据越界: off=%d n=%d len=%d", dataOffset, dataCount, len(r.raw))
		}
		outD = r.raw[dataOffset : dataOffset+dataCount]
	}
	return r, outP, outD, nil
}

type smbEntry struct {
	Name    string
	IsDir   bool
	Size    int64
	ModTime time.Time
}

func filetimeToTime(ft uint64) time.Time {
	if ft == 0 {
		return time.Time{}
	}
	const epochDiff = 116444736000000000
	if ft < epochDiff {
		return time.Time{}
	}
	return time.Unix(0, int64(ft-epochDiff)*100)
}

// parseFindEntries 解析 FIND_FIRST2/FIND_NEXT2 返回的目录项数组。
func parseFindEntries(data []byte, level uint16) []smbEntry {
	var out []smbEntry
	// 0x104 SMB_FIND_FILE_BOTH_DIRECTORY_INFO 固定头 94 字节；
	// 0x101 SMB_FIND_FILE_DIRECTORY_INFO 固定头 64 字节。
	// 两者 EndOfFile 都在 40..48、文件属性 56..60、FileNameLength 60..64。
	minHdr := 94
	if level == smbFindInfoDirectory {
		minHdr = 64
	}
	for len(data) >= minHdr {
		next := int(le32(data[0:4]))
		recLen := next
		if recLen == 0 {
			recLen = len(data)
		}
		if recLen < minHdr || recLen > len(data) {
			break
		}
		rec := data[:recLen]
		size := int64(le64(rec[40:48]))
		attrs := le32(rec[56:60])
		nameLen := int(le32(rec[60:64]))
		nameOff := minHdr
		if nameOff+nameLen > len(rec) {
			nameLen = len(rec) - nameOff
		}
		name := decodeUTF16LE(rec[nameOff : nameOff+nameLen])
		if name != "" && name != "." && name != ".." {
			out = append(out, smbEntry{
				Name:    name,
				IsDir:   attrs&smbAttrDirectory != 0,
				Size:    size,
				ModTime: filetimeToTime(le64(rec[24:32])), // LastWriteTime
			})
		}
		if next == 0 || next >= len(data) {
			break
		}
		data = data[next:]
	}
	return out
}

// listDir 列出共享内目录（dir 为空或 "." 表示共享根）。
func (c *smbClient) listDir(dir string) ([]smbEntry, error) {
	dir = strings.Trim(strings.ReplaceAll(dir, "/", `\`), `\`)
	pattern := "*"
	if dir != "" && dir != "." {
		pattern = dir + `\*`
	}
	entries, err := c.listDirLevel(pattern, smbFindInfoBothDir)
	if err != nil {
		// 少数精简 SMB 服务端不支持 0x104，退回更基础的 0x101 再试一次。
		if e2, err2 := c.listDirLevel(pattern, smbFindInfoDirectory); err2 == nil {
			return e2, nil
		}
		return nil, err
	}
	return entries, nil
}

func (c *smbClient) listDirLevel(pattern string, level uint16) ([]smbEntry, error) {
	searchCount := c.chunkSize() / 700
	if searchCount < 4 {
		searchCount = 4
	}
	if searchCount > 64 {
		searchCount = 64
	}
	pblock := make([]byte, 0, 12+2*len(pattern)+2)
	pblock = put16(pblock, smbFindAttrAll)
	pblock = put16(pblock, uint16(searchCount))
	pblock = put16(pblock, smbFindCloseAtEOS|smbFindReturnResume)
	pblock = put16(pblock, level)
	pblock = put32(pblock, 0) // SearchStorageType
	pblock = append(pblock, utf16le(pattern)...)
	pblock = append(pblock, 0, 0)

	_, rp, data, err := c.trans2(smbTrans2FindFirst2, pblock, nil)
	if err != nil {
		return nil, err
	}
	if len(rp) < 10 {
		return nil, errors.New("FIND_FIRST2 响应参数过短")
	}
	sid := le16(rp[0:2])
	searchCnt := int(le16(rp[2:4]))
	endOfSearch := le16(rp[4:6])
	var out []smbEntry
	out = append(out, parseFindEntries(data, level)...)

	rounds := 0
	for endOfSearch == 0 && searchCnt > 0 {
		rounds++
		if rounds > 100000 {
			return out, errors.New("目录项过多，已停止")
		}
		nextParams := make([]byte, 0, 14)
		nextParams = put16(nextParams, sid)
		nextParams = put16(nextParams, uint16(searchCount))
		nextParams = put16(nextParams, level)
		nextParams = put32(nextParams, 0) // ResumeKey
		nextParams = put16(nextParams, smbFindCloseAtEOS)
		nextParams = append(nextParams, 0, 0) // FileName: 空 UTF-16 串
		_, npar, ndata, err := c.trans2(smbTrans2FindNext2, nextParams, nil)
		if err != nil {
			// 到末尾时个别服务端会用 ERRnofiles 之类返回；已有结果则忽略
			if len(out) > 0 {
				break
			}
			return nil, err
		}
		if len(npar) < 8 {
			break
		}
		searchCnt = int(le16(npar[0:2]))
		endOfSearch = le16(npar[2:4])
		out = append(out, parseFindEntries(ndata, level)...)
		if searchCnt == 0 {
			break
		}
	}
	// 收尾：若服务端未因 CLOSE_AT_EOS 关闭搜索句柄，这里补一刀（失败无妨）。
	_, _ = c.roundTrip(smbCmdFindClose2, put16(nil, sid), nil)
	return out, nil
}

// ---- 高层收发 ----

func smbProgress(done, total uint64, last *time.Time) {
	if total > 0 && done != total && time.Since(*last) < 300*time.Millisecond {
		return
	}
	*last = time.Now()
	pct := uint64(0)
	if total > 0 {
		pct = done * 100 / total
	}
	fmt.Printf("\r  传输中: %s / %s (%d%%)", humanBytes(done), humanBytes(total), pct)
}

// smbGet 下载共享内的一个文件到本地文件 localPath（先写 .part 再改名）。
func (c *smbClient) smbGet(remotePath, localPath string, progress func(done, total uint64)) error {
	fid, isDir, size, err := c.ntCreate(remotePath, smbFileReadData|smbFileReadAttrs|smbSync, smbDispOpen, smbOptNonDirectory)
	if err != nil {
		return err
	}
	if isDir {
		_ = c.closeFid(fid)
		return fmt.Errorf("%s 是目录，不能当文件下载", remotePath)
	}
	defer c.closeFid(fid)

	if err := os.MkdirAll(filepathDir(localPath), 0o755); err != nil {
		return err
	}
	tmp := localPath + ".hws-part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	bw := bufio.NewWriterSize(f, 1<<20)
	ok := false
	defer func() {
		_ = f.Close()
		if !ok {
			_ = os.Remove(tmp)
		}
	}()
	var off uint64
	chunk := c.chunkSize()
	total := uint64(size)
	for {
		part, err := c.readAndX(fid, off, chunk)
		if err != nil {
			return err
		}
		if len(part) == 0 {
			break
		}
		if _, err := bw.Write(part); err != nil {
			return err
		}
		off += uint64(len(part))
		if progress != nil {
			if total < off {
				total = off
			}
			progress(off, total)
		}
		if len(part) < chunk {
			break
		}
	}
	if err := bw.Flush(); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, localPath); err != nil {
		return err
	}
	ok = true
	return nil
}

// smbPut 上传本地文件 localPath 到共享内 remotePath。
func (c *smbClient) smbPut(localPath, remotePath string, overwrite bool, progress func(done, total uint64)) error {
	f, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if st.IsDir() {
		return fmt.Errorf("%s 是目录，请用 -file 指定具体文件（smb-put 不上传目录树）", localPath)
	}
	disp := uint32(smbDispCreate)
	if overwrite {
		disp = smbDispOverwriteIf
	}
	fid, isDir, _, err := c.ntCreate(remotePath, smbFileWriteData|smbFileReadAttrs|smbFileWriteAttrs|smbSync, disp, smbOptNonDirectory)
	if err != nil {
		if smbErrIsCollision(err) {
			return fmt.Errorf("手机里已存在 %s（加 -overwrite 覆盖）", remotePath)
		}
		return err
	}
	if isDir {
		_ = c.closeFid(fid)
		return fmt.Errorf("手机里的 %s 是目录", remotePath)
	}
	closed := false
	defer func() {
		if !closed {
			_ = c.closeFid(fid)
		}
	}()
	chunk := c.chunkSize()
	buf := make([]byte, chunk)
	total := uint64(st.Size())
	var off uint64
	for {
		n, rerr := io.ReadFull(f, buf)
		if rerr == io.EOF {
			break
		}
		if rerr != nil && rerr != io.ErrUnexpectedEOF {
			return rerr
		}
		if n > 0 {
			written, werr := c.writeAndX(fid, off, buf[:n])
			if werr != nil {
				return werr
			}
			if written != n {
				return fmt.Errorf("写入不完整: %d/%d", written, n)
			}
			off += uint64(written)
			if progress != nil {
				progress(off, total)
			}
		}
		if rerr == io.ErrUnexpectedEOF {
			break
		}
	}
	closed = true
	if err := c.closeFid(fid); err != nil {
		return err
	}
	if off != total {
		return fmt.Errorf("上传字节数不一致: 已写 %d，本地 %d", off, total)
	}
	return nil
}

func filepathDir(p string) string {
	d := path.Dir(strings.ReplaceAll(p, `\`, "/"))
	if d == "." {
		return "."
	}
	return d
}
