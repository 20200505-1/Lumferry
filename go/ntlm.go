// SPDX-License-Identifier: GPL-3.0-only
//
// ntlm.go: NTLMv2（NTLMSSP）与 SPNEGO 的最小实现，供旧款鸿蒙设备
// “华为分享 → 共享至电脑”（Samba 风格 SMB1 服务）鉴权使用。
//
// 线格式依据 [MS-NLMP] 与 [RFC 4178]，与 impacket 的 ntlm.py / spnego.py
// 逐字段核对过；不依赖任何第三方库（MD4 自带实现，其余用标准库 crypto/md5、
// crypto/hmac、crypto/rand）。
package main

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
	"strings"
	"time"
)

// ---- MD4 (RFC 1320) ----

func md4Sum(data []byte) [16]byte {
	n := len(data)
	buf := make([]byte, 0, n+72)
	buf = append(buf, data...)
	buf = append(buf, 0x80)
	for len(buf)%64 != 56 {
		buf = append(buf, 0)
	}
	var lb [8]byte
	binary.LittleEndian.PutUint64(lb[:], uint64(n)*8)
	buf = append(buf, lb[:]...)

	a0, b0, c0, d0 := uint32(0x67452301), uint32(0xefcdab89), uint32(0x98badcfe), uint32(0x10325476)
	for off := 0; off < len(buf); off += 64 {
		var x [16]uint32
		for j := 0; j < 16; j++ {
			x[j] = binary.LittleEndian.Uint32(buf[off+4*j:])
		}
		a, b, c, d := a0, b0, c0, d0

		// Round 1: F(x,y,z) = (x&y) | (^x&z)
		r1 := [4][4]int{{0, 1, 2, 3}, {4, 5, 6, 7}, {8, 9, 10, 11}, {12, 13, 14, 15}}
		for _, k := range r1 {
			a = bits.RotateLeft32(a+((b&c)|(^b&d))+x[k[0]], 3)
			d = bits.RotateLeft32(d+((a&b)|(^a&c))+x[k[1]], 7)
			c = bits.RotateLeft32(c+((d&a)|(^d&b))+x[k[2]], 11)
			b = bits.RotateLeft32(b+((c&d)|(^c&a))+x[k[3]], 19)
		}
		// Round 2: G(x,y,z) = (x&y) | (x&z) | (y&z), K = 0x5a827999
		r2 := [4][4]int{{0, 4, 8, 12}, {1, 5, 9, 13}, {2, 6, 10, 14}, {3, 7, 11, 15}}
		for _, k := range r2 {
			a = bits.RotateLeft32(a+((b&c)|(b&d)|(c&d))+x[k[0]]+0x5a827999, 3)
			d = bits.RotateLeft32(d+((a&b)|(a&c)|(b&c))+x[k[1]]+0x5a827999, 5)
			c = bits.RotateLeft32(c+((d&a)|(d&b)|(a&b))+x[k[2]]+0x5a827999, 9)
			b = bits.RotateLeft32(b+((c&d)|(c&a)|(d&a))+x[k[3]]+0x5a827999, 13)
		}
		// Round 3: H(x,y,z) = x ^ y ^ z, K = 0x6ed9eba1
		r3 := [4][4]int{{0, 8, 4, 12}, {2, 10, 6, 14}, {1, 9, 5, 13}, {3, 11, 7, 15}}
		for _, k := range r3 {
			a = bits.RotateLeft32(a+(b^c^d)+x[k[0]]+0x6ed9eba1, 3)
			d = bits.RotateLeft32(d+(a^b^c)+x[k[1]]+0x6ed9eba1, 9)
			c = bits.RotateLeft32(c+(d^a^b)+x[k[2]]+0x6ed9eba1, 11)
			b = bits.RotateLeft32(b+(c^d^a)+x[k[3]]+0x6ed9eba1, 15)
		}
		a0 += a
		b0 += b
		c0 += c
		d0 += d
	}
	var out [16]byte
	binary.LittleEndian.PutUint32(out[0:], a0)
	binary.LittleEndian.PutUint32(out[4:], b0)
	binary.LittleEndian.PutUint32(out[8:], c0)
	binary.LittleEndian.PutUint32(out[12:], d0)
	return out
}

// ---- NTLMSSP ----

const (
	ntlmFlagNegotiateUnicode   = 0x00000001
	ntlmFlagNegotiateOEM       = 0x00000002
	ntlmFlagRequestTarget      = 0x00000004
	ntlmFlagNegotiateNTLM      = 0x00000200
	ntlmFlagNegotiateALWAYSIGN = 0x00008000
	ntlmFlagTargetTypeServer   = 0x00020000
	ntlmFlagTargetTypeDomain   = 0x00010000
	ntlmFlagNegotiateExtSec    = 0x00080000
	ntlmFlagNegotiateSign      = 0x00000010
	ntlmFlagNegotiateSeal      = 0x00000020
	ntlmFlagNegotiateKeyExch   = 0x40000000
	ntlmFlagNegotiate128       = 0x20000000
	ntlmFlagNegotiate56        = 0x80000000
	ntlmFlagTargetInfo         = 0x00800000

	ntlmAVEOL          = 0x0000
	ntlmAVComputerName = 0x0001
	ntlmAVDomainName   = 0x0002
	ntlmAVDnsHostName  = 0x0003
	ntlmAVDnsDomain    = 0x0004
	ntlmAVFlags        = 0x0006
	ntlmAVTimestamp    = 0x0007
	ntlmAVTargetName   = 0x0009

	ntlmMsgNegotiate = 1
	ntlmMsgChallenge = 2
	ntlmMsgAuth      = 3

	ntlmSSPSignature = "NTLMSSP\x00"
)

// ntlmClientFlags 与 impacket getNTLMSSPType1(use_ntlmv2=True, signingRequired=False) 一致。
func ntlmClientFlags() uint32 {
	return ntlmFlagTargetInfo | ntlmFlagNegotiateNTLM | ntlmFlagNegotiateExtSec |
		ntlmFlagNegotiateUnicode | ntlmFlagRequestTarget | ntlmFlagNegotiate128 | ntlmFlagNegotiate56
}

// ntlmType1 构造 NEGOTIATE_MESSAGE（32 字节，无 Domain/Workstation/Version）。
func ntlmType1(flags uint32) []byte {
	out := make([]byte, 32)
	copy(out[0:8], ntlmSSPSignature)
	binary.LittleEndian.PutUint32(out[8:], ntlmMsgNegotiate)
	binary.LittleEndian.PutUint32(out[12:], flags)
	// DomainNameFields(8) 与 WorkstationFields(8) 全 0：长度 0、偏移 0。
	return out
}

type ntlmType2 struct {
	Flags      uint32
	Challenge  [8]byte
	TargetName []byte
	TargetInfo []byte
}

func parseNTLMType2(b []byte) (*ntlmType2, error) {
	if len(b) < 48 || string(b[0:8]) != ntlmSSPSignature {
		return nil, errors.New("NTLM Type2 报文过短或签名不对")
	}
	if typ := binary.LittleEndian.Uint32(b[8:12]); typ != ntlmMsgChallenge {
		return nil, fmt.Errorf("NTLM 报文类型不是 Challenge(2): %d", typ)
	}
	sec := func(field int) ([]byte, error) {
		l := int(binary.LittleEndian.Uint16(b[field : field+2]))
		off := int(binary.LittleEndian.Uint32(b[field+4 : field+8]))
		if off < 0 || l < 0 || off+l > len(b) {
			return nil, errors.New("NTLM Type2 字段越界")
		}
		return b[off : off+l], nil
	}
	t := &ntlmType2{}
	t.Flags = binary.LittleEndian.Uint32(b[20:24])
	copy(t.Challenge[:], b[24:32])
	var err error
	if t.TargetName, err = sec(12); err != nil {
		return nil, err
	}
	if t.TargetInfo, err = sec(40); err != nil {
		return nil, err
	}
	return t, nil
}

// ntlmNTOWFv2 = HMAC_MD5(MD4(UTF16LE(password)), UTF16LE(UPPER(user) + domain))
func ntlmNTOWFv2(user, password, domain string) [16]byte {
	ntHash := md4Sum(utf16le(password))
	mac := hmac.New(md5.New, ntHash[:])
	mac.Write(utf16le(strings.ToUpper(user) + domain))
	var out [16]byte
	copy(out[:], mac.Sum(nil))
	return out
}

func hmacMD5(key, data []byte) [16]byte {
	mac := hmac.New(md5.New, key)
	mac.Write(data)
	var out [16]byte
	copy(out[:], mac.Sum(nil))
	return out
}

// filetime 返回自 1601-01-01 起的 100ns 计数（[MS-NLMP] Time 字段）。
func filetimeNow() uint64 {
	const epochDiff = 116444736000000000
	return uint64(time.Now().UnixNano()/100) + epochDiff
}

// ntlmV2ResponseInput 固定输入，便于单测与与 Python 参考交叉校验。
type ntlmV2ResponseInput struct {
	User            string
	Password        string
	Domain          string
	ServerChallenge [8]byte
	ClientChallenge [8]byte
	Time            uint64 // FILETIME
	TargetInfo      []byte // 服务器 Type2 里的 AvPairs 原始字节（可含 EOL）
}

type ntlmV2Response struct {
	ResponseKeyNT   [16]byte
	NTProofStr      [16]byte
	NTChallengeResp []byte
	LMChallengeResp []byte
	SessionBaseKey  [16]byte
	Blob            []byte // NTLMv2 客户端 Blob（temp）
}

// ntlmV2Compute 按 MS-NLMP 3.3.2 计算 NTLMv2 响应。
func ntlmV2Compute(in ntlmV2ResponseInput) ntlmV2Response {
	var out ntlmV2Response
	out.ResponseKeyNT = ntlmNTOWFv2(in.User, in.Password, in.Domain)

	// 客户端 Blob：RespType=1, HiRespType=1, Reserved1(2), Reserved2(4), Time(8),
	// ChallengeFromClient(8), Reserved(4), AvPairs。
	blob := make([]byte, 0, 28+len(in.TargetInfo)+32)
	blob = append(blob, 0x01, 0x01, 0, 0, 0, 0, 0, 0)
	var tb [8]byte
	binary.LittleEndian.PutUint64(tb[:], in.Time)
	blob = append(blob, tb[:]...)
	blob = append(blob, in.ClientChallenge[:]...)
	blob = append(blob, 0, 0, 0, 0)
	blob = append(blob, in.TargetInfo...)
	out.Blob = blob

	proofInput := make([]byte, 0, 8+len(blob))
	proofInput = append(proofInput, in.ServerChallenge[:]...)
	proofInput = append(proofInput, blob...)
	out.NTProofStr = hmacMD5(out.ResponseKeyNT[:], proofInput)

	out.NTChallengeResp = make([]byte, 0, 16+len(blob))
	out.NTChallengeResp = append(out.NTChallengeResp, out.NTProofStr[:]...)
	out.NTChallengeResp = append(out.NTChallengeResp, blob...)

	lmInput := make([]byte, 0, 16)
	lmInput = append(lmInput, in.ServerChallenge[:]...)
	lmInput = append(lmInput, in.ClientChallenge[:]...)
	lm := hmacMD5(out.ResponseKeyNT[:], lmInput)
	out.LMChallengeResp = append(out.LMChallengeResp[:0], lm[:]...)
	out.LMChallengeResp = append(out.LMChallengeResp, in.ClientChallenge[:]...)

	out.SessionBaseKey = hmacMD5(out.ResponseKeyNT[:], out.NTProofStr[:])
	return out
}

// normalizeTargetInfo 把服务器 AvPairs 整理成客户端要回显的形态：
// 保留服务器发来的全部 AV 对（顺序不变），把 MsvAvTimestamp 换成当前时间，
// 缺 Timestamp 时补一个；没有 MsvAvTargetName 且服务器给出了 DnsHostName 时
// 追加 cifs/<host>（与 impacket computeResponseNTLMv2 相同）。
func normalizeTargetInfo(ti []byte, now uint64) []byte {
	type av struct {
		id   uint16
		data []byte
	}
	var avs []av
	for p := 0; p+4 <= len(ti); {
		id := binary.LittleEndian.Uint16(ti[p : p+2])
		l := int(binary.LittleEndian.Uint16(ti[p+2 : p+4]))
		p += 4
		if p+l > len(ti) {
			break
		}
		if id == ntlmAVEOL {
			break
		}
		avs = append(avs, av{id, ti[p : p+l]})
		p += l
	}
	var ts [8]byte
	binary.LittleEndian.PutUint64(ts[:], now)
	hasTS, hasTarget, dnsHost := false, false, []byte(nil)
	for i := range avs {
		switch avs[i].id {
		case ntlmAVTimestamp:
			avs[i].data = ts[:]
			hasTS = true
		case ntlmAVTargetName:
			hasTarget = true
		case ntlmAVDnsHostName:
			dnsHost = avs[i].data
		}
	}
	if !hasTS {
		avs = append(avs, av{ntlmAVTimestamp, ts[:]})
	}
	if !hasTarget && len(dnsHost) > 0 {
		tn := append(utf16le("cifs/"), dnsHost...)
		avs = append(avs, av{ntlmAVTargetName, tn})
	}
	var out []byte
	for _, a := range avs {
		var h [4]byte
		binary.LittleEndian.PutUint16(h[0:2], a.id)
		binary.LittleEndian.PutUint16(h[2:4], uint16(len(a.data)))
		out = append(out, h[:]...)
		out = append(out, a.data...)
	}
	return append(out, 0, 0, 0, 0)
}

// buildNTLMType3 组装 AUTHENTICATE_MESSAGE（无 Version / MIC 字段，64 字节头）。
func buildNTLMType3(user, domain, workstation string, type1Flags uint32, t2 *ntlmType2, resp ntlmV2Response, flags uint32) []byte {
	domainB := utf16le(domain)
	userB := utf16le(user)
	wsB := utf16le(workstation)
	lmB := resp.LMChallengeResp
	ntB := resp.NTChallengeResp

	payload := make([]byte, 0, len(domainB)+len(userB)+len(wsB)+len(lmB)+len(ntB))
	put := func(b []byte) (off uint32, l uint16) {
		off = uint32(64 + len(payload))
		l = uint16(len(b))
		payload = append(payload, b...)
		return
	}
	lmOff, lmL := put(lmB)
	ntOff, ntL := put(ntB)
	domOff, domL := put(domainB)
	usrOff, usrL := put(userB)
	wsOff, wsL := put(wsB)

	out := make([]byte, 64, 64+len(payload))
	copy(out[0:8], ntlmSSPSignature)
	binary.LittleEndian.PutUint32(out[8:], ntlmMsgAuth)
	fields := []struct {
		at  int
		off uint32
		l   uint16
	}{
		{12, lmOff, lmL},                   // LmChallengeResponseFields
		{20, ntOff, ntL},                   // NtChallengeResponseFields
		{28, domOff, domL},                 // DomainNameFields
		{36, usrOff, usrL},                 // UserNameFields
		{44, wsOff, wsL},                   // WorkstationFields
		{52, 64 + uint32(len(payload)), 0}, // EncryptedRandomSessionKeyFields（空）
	}
	for _, f := range fields {
		binary.LittleEndian.PutUint16(out[f.at:f.at+2], f.l)
		binary.LittleEndian.PutUint16(out[f.at+2:f.at+4], f.l)
		binary.LittleEndian.PutUint32(out[f.at+4:f.at+8], f.off)
	}
	binary.LittleEndian.PutUint32(out[60:64], flags)
	out = append(out, payload...)
	return out
}

// ntlmAuthState 串联 Type1 → Type2 → Type3 的会话状态。
type ntlmAuthState struct {
	User      string
	Password  string
	Domain    string
	Type1     []byte
	Type1Flag uint32
	Host      string
}

func newNTLMAuthState(user, password, host string) *ntlmAuthState {
	flags := ntlmClientFlags()
	return &ntlmAuthState{User: user, Password: password, Type1: ntlmType1(flags), Type1Flag: flags, Host: host}
}

// respond 根据服务器 Type2 生成 Type3 报文与会话密钥（会话密钥为 sessionBaseKey）。
func (s *ntlmAuthState) respond(t2 *ntlmType2) ([]byte, [16]byte, error) {
	var cc [8]byte
	if _, err := rand.Read(cc[:]); err != nil {
		return nil, [16]byte{}, err
	}
	in := ntlmV2ResponseInput{
		User: s.User, Password: s.Password, Domain: s.Domain,
		ServerChallenge: t2.Challenge, ClientChallenge: cc,
		Time: filetimeNow(),
	}
	// EOL 结尾的 AvPairs 原样带入
	if len(t2.TargetInfo) > 0 {
		ti := make([]byte, len(t2.TargetInfo))
		copy(ti, t2.TargetInfo)
		in.TargetInfo = normalizeTargetInfo(ti, in.Time)
	} else {
		in.TargetInfo = normalizeTargetInfo(nil, in.Time)
	}
	resp := ntlmV2Compute(in)

	// 回显标志：沿用 Type1 的标志，并去掉服务器 Type2 未表态的位（同 impacket）。
	flags := s.Type1Flag
	drop := func(bit uint32) {
		if t2.Flags&bit == 0 {
			flags &^= bit
		}
	}
	drop(ntlmFlagNegotiateExtSec)
	drop(ntlmFlagNegotiate128)
	drop(ntlmFlagNegotiateKeyExch)
	drop(ntlmFlagNegotiateSeal)
	drop(ntlmFlagNegotiateSign)
	drop(ntlmFlagNegotiateALWAYSIGN)
	flags &^= ntlmFlagNegotiateKeyExch // 不做密钥交换：导出会话密钥即 SessionBaseKey
	msg := buildNTLMType3(s.User, s.Domain, "", s.Type1Flag, t2, resp, flags)
	return msg, resp.SessionBaseKey, nil
}

// ---- SPNEGO (RFC 4178) ----

var (
	spnegoOID         = []byte{0x2b, 0x06, 0x01, 0x05, 0x05, 0x02}                         // 1.3.6.1.5.5.2
	ntlmSSPOID        = []byte{0x2b, 0x06, 0x01, 0x04, 0x01, 0x82, 0x37, 0x02, 0x02, 0x0a} // 1.3.6.1.4.1.311.2.2.10
	spnegoNegSt  byte = 0xa0                                                               // [0] NegTokenInit
	spnegoNegRsp byte = 0xa1                                                               // [1] NegTokenResp
)

// derTLV 生成 tag + DER 长度 + 内容。
func derTLV(tag byte, parts ...[]byte) []byte {
	n := 0
	for _, p := range parts {
		n += len(p)
	}
	out := make([]byte, 0, 1+5+n)
	out = append(out, tag)
	switch {
	case n < 0x80:
		out = append(out, byte(n))
	case n <= 0xff:
		out = append(out, 0x81, byte(n))
	case n <= 0xffff:
		out = append(out, 0x82, byte(n>>8), byte(n))
	default:
		out = append(out, 0x83, byte(n>>16), byte(n>>8), byte(n))
	}
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func derSeq(parts ...[]byte) []byte         { return derTLV(0x30, parts...) }
func derOctet(b []byte) []byte              { return derTLV(0x04, b) }
func derOID(oid []byte) []byte              { return derTLV(0x06, oid) }
func derCtx(n byte, parts ...[]byte) []byte { return derTLV(0xa0|n, parts...) }

// spnegoNegTokenInit 生成 GSS-API 包装的 NegTokenInit（NTLMSSP 作为唯一机制）。
func spnegoNegTokenInit(mechToken []byte) []byte {
	mechTypes := derSeq(derOID(ntlmSSPOID))
	mechList := derTLV(0xa0, mechTypes)     // [0] MechTypeList (SEQUENCE OF OID)
	token := derCtx(2, derOctet(mechToken)) // [2] mechToken
	init := derTLV(0xa0, derSeq(mechList, token))
	return derTLV(0x60, derOID(spnegoOID), init)
}

// spnegoNegTokenResp 生成客户端第二轮的 NegTokenResp（只带 responseToken）。
func spnegoNegTokenResp(mechToken []byte) []byte {
	return derTLV(0xa1, derSeq(derCtx(2, derOctet(mechToken))))
}

// derParse 解析一个 DER TLV，返回 tag、内容与已消耗字节数。
func derParse(b []byte) (tag byte, content []byte, n int, err error) {
	if len(b) < 2 {
		return 0, nil, 0, errors.New("DER 数据过短")
	}
	tag = b[0]
	l := int(b[1])
	pos := 2
	if l&0x80 != 0 {
		nb := l & 0x7f
		if nb == 0 || nb > 4 || len(b) < 2+nb {
			return 0, nil, 0, errors.New("DER 长度不合法")
		}
		l = 0
		for i := 0; i < nb; i++ {
			l = l<<8 | int(b[2+i])
		}
		pos = 2 + nb
	}
	if l < 0 || pos+l > len(b) {
		return 0, nil, 0, errors.New("DER 长度越界")
	}
	return tag, b[pos : pos+l], pos + l, nil
}

// extractSPNEGOFromNTLM 从服务器返回的 SecurityBlob（可能是 SPNEGO NegTokenResp，
// 也可能是裸 NTLMSSP）里取出 NTLMSSP 报文。
func extractSPNEGOFromNTLM(blob []byte) ([]byte, error) {
	if len(blob) >= 8 && string(blob[:8]) == ntlmSSPSignature {
		return blob, nil
	}
	// 可选 GSS-API 0x60 外壳
	if len(blob) > 0 && blob[0] == 0x60 {
		_, inner, _, err := derParse(blob)
		if err != nil {
			return nil, err
		}
		// inner = OID SPNEGO + negToken
		_, _, n, err := derParse(inner)
		if err != nil {
			return nil, err
		}
		blob = inner[n:]
	}
	if len(blob) == 0 || blob[0] != spnegoNegRsp {
		return nil, fmt.Errorf("不认识的 SPNEGO 外层标签 0x%02x", firstByte(blob))
	}
	_, seq, _, err := derParse(blob)
	if err != nil {
		return nil, err
	}
	if len(seq) == 0 || seq[0] != 0x30 {
		return nil, errors.New("SPNEGO NegTokenResp 缺少 SEQUENCE")
	}
	_, body, _, err := derParse(seq)
	if err != nil {
		return nil, err
	}
	for len(body) > 0 {
		tag, content, n, err := derParse(body)
		if err != nil {
			return nil, err
		}
		if tag == 0xa2 { // responseToken [2] OCTET STRING
			if len(content) == 0 || content[0] != 0x04 {
				return nil, errors.New("SPNEGO responseToken 缺少 OCTET STRING")
			}
			_, tok, _, err := derParse(content)
			if err != nil {
				return nil, err
			}
			return tok, nil
		}
		body = body[n:]
	}
	return nil, errors.New("SPNEGO NegTokenResp 里没有 responseToken")
}

func firstByte(b []byte) byte {
	if len(b) == 0 {
		return 0
	}
	return b[0]
}

// utf16le 把字符串编码成 UTF-16LE（不追加 NUL）。代理对按码点处理。
func utf16le(s string) []byte {
	u := utf16Encode(s)
	out := make([]byte, 0, len(u)*2)
	for _, c := range u {
		out = append(out, byte(c), byte(c>>8))
	}
	return out
}

func utf16Encode(s string) []uint16 {
	var out []uint16
	for _, r := range s {
		if r < 0x10000 {
			out = append(out, uint16(r))
		} else {
			r -= 0x10000
			out = append(out, uint16(0xd800+(r>>10)), uint16(0xdc00+(r&0x3ff)))
		}
	}
	return out
}

// decodeUTF16LE 把 UTF-16LE 字节解码为字符串（容忍奇数长度，截掉残缺尾字节）。
func decodeUTF16LE(b []byte) string {
	n := len(b) / 2
	u := make([]uint16, n)
	for i := 0; i < n; i++ {
		u[i] = uint16(b[2*i]) | uint16(b[2*i+1])<<8
	}
	var sb strings.Builder
	for i := 0; i < len(u); i++ {
		c := u[i]
		switch {
		case c >= 0xd800 && c < 0xdc00 && i+1 < len(u) && u[i+1] >= 0xdc00 && u[i+1] < 0xe000:
			r := 0x10000 + (rune(c-0xd800) << 10) + rune(u[i+1]-0xdc00)
			sb.WriteRune(r)
			i++
		case c >= 0xd800 && c < 0xe000:
			sb.WriteRune(0xfffd)
		default:
			sb.WriteRune(rune(c))
		}
	}
	return sb.String()
}
