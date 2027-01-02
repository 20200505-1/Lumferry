// SPDX-License-Identifier: GPL-3.0-only
//
// appe2ee.go: 双端应用协同的端到端加密（v3）。
//
// 握手：手机端在 hello 中携带一次性 ECDH P-256 公钥，电脑端生成临时密钥对并回复
// e2ee 消息（含电脑公钥与 6 位 SAS 安全校验码）。双方用 ECDH 共享密钥 + HKDF-SHA256
// 派生两条方向独立的 AES-256-GCM 会话密钥；之后所有文本（配对码、令牌、控制、
// 剪贴板、链接、文件元数据）与二进制（视频帧、文件分块）都装在加密信封中传输。
//
// 加密信封（WebSocket 二进制帧）：
//
//	byte 0    信封版本 0x01
//	byte 1    明文类型 0x01=文本(JSON) 0x02=二进制业务帧
//	byte 2..13 随机 12 字节 nonce
//	byte 14..  AES-256-GCM 密文 + 16 字节认证标签（AAD = byte0..1）
package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const (
	appE2EEVersion         = 1
	appE2EEAlg             = "P256-HKDF-SHA256-AES256GCM"
	appE2EEEnvelopeVersion = 1
	appE2EEKindText        = 1
	appE2EEKindBinary      = 2
	appE2EENonceLen        = 12
	appE2EEKeyLen          = 32
)

// appE2EESession 保存一条连接的方向性会话密钥（电脑端与手机端方向相反）。
type appE2EESession struct {
	send cipher.AEAD
	recv cipher.AEAD
	sas  string
}

func appHKDFSHA256(secret, salt []byte, info string) []byte {
	mac := hmac.New(sha256.New, salt)
	_, _ = mac.Write(secret)
	prk := mac.Sum(nil)
	mac = hmac.New(sha256.New, prk)
	_, _ = mac.Write([]byte(info))
	_, _ = mac.Write([]byte{1})
	return mac.Sum(nil)
}

func appE2EEDerive(shared, phoneDER, pcDER []byte) (phoneToPC, pcToPhone []byte, sas string, err error) {
	if len(shared) != 32 {
		return nil, nil, "", errors.New("无效的 ECDH 共享密钥")
	}
	saltHash := sha256.New()
	_, _ = saltHash.Write([]byte("lumferry-e2ee-v3"))
	_, _ = saltHash.Write(phoneDER)
	_, _ = saltHash.Write(pcDER)
	salt := saltHash.Sum(nil)

	phoneToPC = appHKDFSHA256(shared, salt, "lumferry-e2ee-v3-phone-to-pc")
	pcToPhone = appHKDFSHA256(shared, salt, "lumferry-e2ee-v3-pc-to-phone")

	sasHash := sha256.New()
	_, _ = sasHash.Write([]byte("lumferry-sas-v3"))
	_, _ = sasHash.Write(phoneDER)
	_, _ = sasHash.Write(pcDER)
	_, _ = sasHash.Write(shared)
	sum := sasHash.Sum(nil)
	n := binary.BigEndian.Uint32(sum[:4]) % 1000000
	sas = fmt.Sprintf("%06d", n)
	return phoneToPC, pcToPhone, sas, nil
}

func appNewGCM(key []byte) (cipher.AEAD, error) {
	if len(key) != appE2EEKeyLen {
		return nil, errors.New("会话密钥长度错误")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func appE2EEParsePublicKey(der []byte) (*ecdh.PublicKey, error) {
	anyKey, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, err
	}
	ecPub, ok := anyKey.(*ecdsa.PublicKey)
	if !ok || ecPub.Curve == nil || ecPub.Curve.Params().Name != "P-256" {
		return nil, errors.New("仅支持 P-256 公钥")
	}
	return ecPub.ECDH()
}

// appE2EEServerHandshake 在电脑端处理手机 hello 里的公钥，生成电脑临时密钥对并派生会话。
// 返回会话与电脑端公钥（DER，base64 标准编码），由调用方放进 e2ee 消息发给手机。
func appE2EEServerHandshake(phonePubB64 string) (*appE2EESession, string, error) {
	phoneDER, err := base64.StdEncoding.DecodeString(strings.TrimSpace(phonePubB64))
	if err != nil || len(phoneDER) == 0 {
		return nil, "", errors.New("手机端公钥格式错误")
	}
	phonePub, err := appE2EEParsePublicKey(phoneDER)
	if err != nil {
		return nil, "", errors.New("手机端公钥无效")
	}
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, "", err
	}
	shared, err := priv.ECDH(phonePub)
	if err != nil {
		return nil, "", errors.New("ECDH 协商失败")
	}
	pcDER, err := x509.MarshalPKIXPublicKey(priv.PublicKey())
	if err != nil {
		return nil, "", err
	}
	phoneToPC, pcToPhone, sas, err := appE2EEDerive(shared, phoneDER, pcDER)
	if err != nil {
		return nil, "", err
	}
	sendAEAD, err := appNewGCM(pcToPhone)
	if err != nil {
		return nil, "", err
	}
	recvAEAD, err := appNewGCM(phoneToPC)
	if err != nil {
		return nil, "", err
	}
	return &appE2EESession{send: sendAEAD, recv: recvAEAD, sas: sas}, base64.StdEncoding.EncodeToString(pcDER), nil
}

// appE2EEPhoneSession 是手机端握手逻辑的参考实现（供测试与协议回归使用）。
func appE2EEPhoneSession(phonePriv *ecdh.PrivateKey, phoneDER []byte, pcPubB64 string) (*appE2EESession, error) {
	if phonePriv == nil || len(phoneDER) == 0 {
		return nil, errors.New("缺少手机端密钥")
	}
	pcDER, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pcPubB64))
	if err != nil || len(pcDER) == 0 {
		return nil, errors.New("电脑端公钥格式错误")
	}
	pcPub, err := appE2EEParsePublicKey(pcDER)
	if err != nil {
		return nil, errors.New("电脑端公钥无效")
	}
	shared, err := phonePriv.ECDH(pcPub)
	if err != nil {
		return nil, errors.New("ECDH 协商失败")
	}
	phoneToPC, pcToPhone, sas, err := appE2EEDerive(shared, phoneDER, pcDER)
	if err != nil {
		return nil, err
	}
	sendAEAD, err := appNewGCM(phoneToPC)
	if err != nil {
		return nil, err
	}
	recvAEAD, err := appNewGCM(pcToPhone)
	if err != nil {
		return nil, err
	}
	return &appE2EESession{send: sendAEAD, recv: recvAEAD, sas: sas}, nil
}

// seal 加密一条业务消息，返回可直接作为 WebSocket 二进制帧发送的信封。
func (e *appE2EESession) seal(kind byte, plain []byte) ([]byte, error) {
	if e == nil || e.send == nil {
		return nil, errors.New("加密通道尚未建立")
	}
	if kind != appE2EEKindText && kind != appE2EEKindBinary {
		return nil, errors.New("未知的加密消息类型")
	}
	env := make([]byte, 2+appE2EENonceLen, 2+appE2EENonceLen+len(plain)+e.send.Overhead())
	env[0] = appE2EEEnvelopeVersion
	env[1] = kind
	if _, err := rand.Read(env[2 : 2+appE2EENonceLen]); err != nil {
		return nil, err
	}
	var nonce [appE2EENonceLen]byte
	copy(nonce[:], env[2:2+appE2EENonceLen])
	return e.send.Seal(env, nonce[:], plain, env[:2]), nil
}

// open 解密并校验一条 WebSocket 二进制信封，返回明文类型与明文。
func (e *appE2EESession) open(env []byte) (byte, []byte, error) {
	if e == nil || e.recv == nil {
		return 0, nil, errors.New("加密通道尚未建立")
	}
	minLen := 2 + appE2EENonceLen + e.recv.Overhead()
	if len(env) < minLen {
		return 0, nil, errors.New("加密消息长度不足")
	}
	if env[0] != appE2EEEnvelopeVersion {
		return 0, nil, errors.New("不支持的加密信封版本")
	}
	kind := env[1]
	if kind != appE2EEKindText && kind != appE2EEKindBinary {
		return 0, nil, errors.New("未知的加密消息类型")
	}
	var nonce [appE2EENonceLen]byte
	copy(nonce[:], env[2:2+appE2EENonceLen])
	plain, err := e.recv.Open(nil, nonce[:], env[2+appE2EENonceLen:], env[:2])
	if err != nil {
		return 0, nil, errors.New("加密消息认证失败（密钥不匹配或内容被篡改）")
	}
	return kind, plain, nil
}

// appSecureChannel 把 appE2EESession 接到 wsConn 上：writeText/writeBinary 始终发出加密二进制帧，
// readPlain 只接受加密信封并返回解密后的业务消息。
type appSecureChannel struct {
	wc   *wsConn
	e2ee *appE2EESession
}

func newAppSecureChannel(wc *wsConn, e2ee *appE2EESession) *appSecureChannel {
	return &appSecureChannel{wc: wc, e2ee: e2ee}
}

func (sc *appSecureChannel) writeText(s string) error {
	if sc == nil || sc.wc == nil || sc.e2ee == nil {
		return errors.New("加密通道不可用")
	}
	env, err := sc.e2ee.seal(appE2EEKindText, []byte(s))
	if err != nil {
		return err
	}
	return sc.wc.writeBinary(env)
}

func (sc *appSecureChannel) writeBinary(payload []byte) error {
	if sc == nil || sc.wc == nil || sc.e2ee == nil {
		return errors.New("加密通道不可用")
	}
	env, err := sc.e2ee.seal(appE2EEKindBinary, payload)
	if err != nil {
		return err
	}
	return sc.wc.writeBinary(env)
}

// readPlain 读取并解密一条业务消息；忽略 WebSocket ping/pong 与非加密帧。
// 加密通道建立后收到明文文本会直接报错，防止降级/注入。
func (sc *appSecureChannel) readPlain() (byte, []byte, error) {
	if sc == nil || sc.wc == nil || sc.e2ee == nil {
		return 0, nil, errors.New("加密通道不可用")
	}
	for {
		op, raw, err := sc.wc.readMessage()
		if err != nil {
			return 0, nil, err
		}
		if op == 0x8 {
			return 0, nil, errors.New("对端已关闭连接")
		}
		if op == 0x1 {
			return 0, nil, errors.New("加密通道建立后禁止明文字符串消息")
		}
		if op != 0x2 {
			continue
		}
		return sc.e2ee.open(raw)
	}
}

// appSASDisplay 把 6 位校验码格式化为「123 456」便于用户核对。
func appSASDisplay(sas string) string {
	if len(sas) == 6 {
		return sas[:3] + " " + sas[3:]
	}
	return sas
}

// appParseSASNumber 可在测试/日志中把校验码转回数字；
func appParseSASNumber(sas string) int {
	n, _ := strconv.Atoi(strings.ReplaceAll(sas, " ", ""))
	return n
}
