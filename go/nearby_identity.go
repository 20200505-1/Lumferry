// SPDX-License-Identifier: GPL-3.0-only
//
// nearby_identity.go: 光埠快传「附近发现」的本机匿名身份。
//
// 设计目标：
//   - 每台设备第一次开启附近发现时，只在本机生成 16 字节随机 ID 与 32 字节随机密钥，
//     不读取/不派生任何硬件标识（不取 MAC、序列号、账号、手机号），也不上传服务器；
//   - 文件只保存在本机应用数据目录（Windows 为 %LOCALAPPDATA%\Lumferry\nearby\identity.json，
//     Android 为应用私有 SharedPreferences），卸载应用即随应用数据一起删除；
//   - 蓝牙与 Wi-Fi 信标里只广播「匿名标签」= HMAC-SHA256(secret, "lumferry-nearby-v1:<10分钟时间片>")
//     的前 8 字节，每 10 分钟自动轮换。同一时间片内，Wi-Fi 与蓝牙用同一个标签便于本机合并
//     同一台设备；时间片一过就无法被外部继续关联。设备名、型号、稳定 ID 都不进信标；
//   - 只有双方都在运行光埠快传、并通过 6 位配对码建立端到端加密连接后，才在加密通道内
//     交换稳定 ID（后续版本启用）；对局域网里的其他设备始终保持匿名。
package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	nearbyIdentityVersion = 1
	nearbyEpochSeconds    = 600
	nearbyTagBytes        = 8
	nearbyTagContext      = "lumferry-nearby-v1"
	nearbyBeaconMsg       = "LUMFERRY_NEARBY_V1"
	nearbyCompanyID       = 0xFFFF
	nearbyBLEMagic        = "4c4601" // "LF" + 协议版本 1
)

type nearbyIdentity struct {
	Version   int    `json:"version"`
	ID        string `json:"id"`     // 32 位十六进制（16 字节随机），仅存本机
	Secret    string `json:"secret"` // 64 位十六进制（32 字节随机），仅用于轮换标签
	CreatedAt int64  `json:"createdAt"`
}

var (
	nearbyIDMu   sync.Mutex
	nearbyIDVal  *nearbyIdentity
	nearbyIDPath string
)

// nearbyIdentityFile 返回本机附近身份文件路径；测试可通过 nearbyIdentityPathOverride 指定临时路径。
var nearbyIdentityPathOverride string

func nearbyIdentityFilePath() string {
	if nearbyIdentityPathOverride != "" {
		return nearbyIdentityPathOverride
	}
	return filepath.Join(hwshareDataDir(), "nearby", "identity.json")
}

func nearbyRandomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func nearbyValidHex(s string, bytesLen int) bool {
	if len(s) != bytesLen*2 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func nearbyNewIdentity() (*nearbyIdentity, error) {
	id, err := nearbyRandomHex(16)
	if err != nil {
		return nil, err
	}
	secret, err := nearbyRandomHex(32)
	if err != nil {
		return nil, err
	}
	return &nearbyIdentity{Version: nearbyIdentityVersion, ID: id, Secret: secret, CreatedAt: time.Now().UnixMilli()}, nil
}

func nearbyLoadIdentityLocked() (*nearbyIdentity, error) {
	path := nearbyIdentityFilePath()
	if nearbyIDVal != nil && nearbyIDPath == path {
		return nearbyIDVal, nil
	}
	if data, err := os.ReadFile(path); err == nil {
		var ident nearbyIdentity
		if json.Unmarshal(data, &ident) == nil && nearbyValidHex(ident.ID, 16) && nearbyValidHex(ident.Secret, 32) {
			ident.ID = strings.ToLower(ident.ID)
			ident.Secret = strings.ToLower(ident.Secret)
			nearbyIDVal = &ident
			nearbyIDPath = path
			return nearbyIDVal, nil
		}
	}
	ident, err := nearbyNewIdentity()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	data, _ := json.MarshalIndent(ident, "", "  ")
	if err := writeFileAtomic(path, data); err != nil {
		return nil, err
	}
	_ = os.Chmod(path, 0o600)
	nearbyIDVal = ident
	nearbyIDPath = path
	return ident, nil
}

func nearbyIdentityLoad() (*nearbyIdentity, error) {
	nearbyIDMu.Lock()
	defer nearbyIDMu.Unlock()
	return nearbyLoadIdentityLocked()
}

// nearbyTagFor 生成指定时间的匿名轮换标签（16 位小写十六进制）。
func nearbyTagFor(ident *nearbyIdentity, t time.Time) string {
	if ident == nil || !nearbyValidHex(ident.Secret, 32) {
		return ""
	}
	secret, _ := hex.DecodeString(ident.Secret)
	epoch := t.Unix() / nearbyEpochSeconds
	mac := hmac.New(sha256.New, secret)
	_, _ = fmt.Fprintf(mac, "%s:%d", nearbyTagContext, epoch)
	sum := mac.Sum(nil)
	return hex.EncodeToString(sum[:nearbyTagBytes])
}

// nearbyTagHex 返回当前时间片的匿名标签；身份读取失败时返回空串（调用方跳过广播）。
func nearbyTagHex() string {
	ident, err := nearbyIdentityLoad()
	if err != nil || ident == nil {
		return ""
	}
	return nearbyTagFor(ident, time.Now())
}

// nearbyTagEpoch 返回当前时间片编号。
func nearbyTagEpoch() int64 {
	return time.Now().Unix() / nearbyEpochSeconds
}

// nearbyIDHex 返回本机稳定匿名 ID（32 位小写十六进制），只在本机界面展示/加密通道内使用。
func nearbyIDHex() string {
	ident, err := nearbyIdentityLoad()
	if err != nil || ident == nil {
		return ""
	}
	return ident.ID
}

// nearbyShortID 把本机 16 字节 ID 的前 8 位格式化成易读的「LF-XXXX-XXXX」。
func nearbyShortID() string {
	id := strings.ToUpper(nearbyIDHex())
	if len(id) < 8 {
		return "LF-????-????"
	}
	return "LF-" + id[0:4] + "-" + id[4:8]
}

// nearbyTagShort 把 16 位轮换标签缩成 4 位大写指纹，用于界面上区分附近的匿名设备。
func nearbyTagShort(tag string) string {
	tag = strings.ToUpper(strings.TrimSpace(tag))
	if len(tag) < 4 {
		return "????"
	}
	return tag[:4]
}

// nearbyIdentitySnapshot 是给本机页面展示的身份与隐私状态（不含 secret，也不直接暴露完整 ID 以外的敏感信息）。
func nearbyIdentitySnapshot() map[string]any {
	ident, err := nearbyIdentityLoad()
	ok := err == nil && ident != nil
	out := map[string]any{
		"ready":   ok,
		"shortId": nearbyShortID(),
		"storage": "仅保存在本机应用数据目录，卸载即删除",
		"rotates": "发现标签每 10 分钟自动轮换，不含设备名、型号或硬件标识",
		"proto":   nearbyIdentityVersion,
	}
	if !ok && err != nil {
		out["error"] = err.Error()
	}
	return out
}

var errNearbyIdentityUnavailable = errors.New("本机附近身份尚未初始化")

// nearbyIdentityResetCacheForTest 清理内存缓存，供单测切换临时文件。
func nearbyIdentityResetCacheForTest() {
	nearbyIDMu.Lock()
	defer nearbyIDMu.Unlock()
	nearbyIDVal = nil
	nearbyIDPath = ""
}
