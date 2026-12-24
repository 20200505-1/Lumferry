// SPDX-License-Identifier: GPL-3.0-only
//
// settings.go: 用户设置（自定义设备名称、开机自启动）的读写。存放在
// %LOCALAPPDATA%\hwshare\config.json（与身份密钥同一目录）。
package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode"
)

type appConfig struct {
	DeviceName string `json:"deviceName,omitempty"`
	AutoStart  bool   `json:"autoStart,omitempty"`
	// ScanOff 为 true 表示用户把雷达“扫描附近设备”的开关关掉了（默认开启）。
	ScanOff bool `json:"scanOff,omitempty"`
	// WebShareOff / LocalSendOff：网页互传、LocalSend 兼容服务的开关（默认开启）。
	WebShareOff  bool `json:"webShareOff,omitempty"`
	LocalSendOff bool `json:"localSendOff,omitempty"`
	// LANAddress：用户在设置里指定的局域网网卡地址（空 = 自动）。改后重启生效。
	LANAddress string `json:"lanAddress,omitempty"`
	// SaveDir：用户自定义的“收到的文件保存位置”（绝对路径；空 = 默认的 received 文件夹）。
	SaveDir string `json:"saveDir,omitempty"`
	// 外观：主题色（#rrggbb；空 = 默认光束蓝）、自定义背景的显示方式（cover/contain；空 = 无背景）、
	// 背景的白色柔化遮罩（0–85 %）和模糊半径（0–24 px）。
	Accent string `json:"accent,omitempty"`
	BgMode string `json:"bgMode,omitempty"`
	BgVeil int    `json:"bgVeil,omitempty"`
	BgBlur int    `json:"bgBlur,omitempty"`
}

var configMu sync.Mutex

func hwshareDataDir() string {
	if base := os.Getenv("LOCALAPPDATA"); base != "" {
		return filepath.Join(base, "hwshare")
	}
	if base, err := os.UserCacheDir(); err == nil && base != "" {
		return filepath.Join(base, "hwshare")
	}
	return filepath.Join(os.TempDir(), "hwshare")
}

func configPath() string {
	return filepath.Join(hwshareDataDir(), "config.json")
}

func loadConfig() appConfig {
	configMu.Lock()
	defer configMu.Unlock()
	return loadConfigLocked()
}

func loadConfigLocked() appConfig {
	var cfg appConfig
	data, err := os.ReadFile(configPath())
	if err != nil {
		return appConfig{}
	}
	_ = json.Unmarshal(data, &cfg)
	return cfg
}

func saveConfig(cfg appConfig) error {
	configMu.Lock()
	defer configMu.Unlock()
	return saveConfigLocked(cfg)
}

func saveConfigLocked(cfg appConfig) error {
	p := configPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	_ = os.Remove(p)
	return os.Rename(tmp, p)
}

// cleanDeviceName 校验并规整用户输入的设备名：去掉首尾空白与控制字符，限 40 字。
func cleanDeviceName(s string) (string, bool) {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	r := []rune(s)
	if len(r) == 0 || len(r) > 40 {
		return "", false
	}
	return s, true
}
