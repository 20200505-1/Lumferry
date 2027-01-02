// SPDX-License-Identifier: GPL-3.0-only
//
// settings.go: 用户设置（自定义设备名称、开机自启动）的读写。存放在
// %LOCALAPPDATA%\Lumferry\config.json（与身份密钥同一目录）。
package main

import (
	"encoding/json"
	"fmt"
	"io"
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
	// WebShareOff / LocalSendOff / DLNAOff：网页互传、LocalSend 兼容服务、DLNA 投屏接收的开关（默认开启）。
	WebShareOff  bool `json:"webShareOff,omitempty"`
	LocalSendOff bool `json:"localSendOff,omitempty"`
	DLNAOff      bool `json:"dlnaOff,omitempty"`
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
	// CloseAction：点窗口右上角关闭时的行为（空 = 每次询问；tray = 最小化到托盘后台运行；quit = 彻底退出）。
	CloseAction string `json:"closeAction,omitempty"`
	// ShellMenuOff：关闭资源管理器右键「用光埠快传发送」（默认开启，启动时自动登记）。
	ShellMenuOff bool `json:"shellMenuOff,omitempty"`
	// DesktopIconOn：桌面图标守护已开启（用户点过「添加桌面图标」）。
	// 开启后后台每 3 秒检查一次：快捷方式被删除、被改坏或仍指向旧版本 exe 时自动重建。
	DesktopIconOn bool `json:"desktopIconOn,omitempty"`
	// MiHCPluginOn：可选内置插件「小米互联」已启用。默认关闭：不释放、不启动协议引擎，也不随系统自启；
	// 启用后由光埠快传在后台管理无界面引擎，所有操作都在光埠快传内完成，不打开任何独立窗口。
	MiHCPluginOn bool `json:"mihcPluginOn,omitempty"`
}

var configMu sync.Mutex

const (
	dataDirName       = "Lumferry"
	legacyDataDirName = "hwshare"
)

var dataDirMigrateOnce sync.Once

func dataBaseDir() string {
	if base := os.Getenv("LOCALAPPDATA"); base != "" {
		return base
	}
	if base, err := os.UserCacheDir(); err == nil && base != "" {
		return base
	}
	return os.TempDir()
}

func hwshareDataDir() string {
	base := dataBaseDir()
	dataDirMigrateOnce.Do(func() { migrateLegacyDataDir(base) })
	return filepath.Join(base, dataDirName)
}

// migrateLegacyDataDir 把旧版本 %LOCALAPPDATA%\hwshare 里的用户数据一次性复制到
// %LOCALAPPDATA%\Lumferry：保留设置、身份密钥、LocalSend 证书、自定义背景和工具缓存，
// 跳过可再生的 WebView2 缓存、日志与运行态文件。旧目录保持原样不删除，方便回退。
func migrateLegacyDataDir(base string) {
	oldDir := filepath.Join(base, legacyDataDirName)
	newDir := filepath.Join(base, dataDirName)
	if info, err := os.Stat(oldDir); err != nil || !info.IsDir() {
		return
	}
	for _, name := range []string{"config.json", "background.jpg", "huawei", "localsend", "tools"} {
		copyMissingFile(filepath.Join(oldDir, name), filepath.Join(newDir, name))
	}
}

func copyMissingFile(src, dst string) {
	info, err := os.Stat(src)
	if err != nil {
		return
	}
	if info.IsDir() {
		if err := os.MkdirAll(dst, 0o755); err != nil {
			return
		}
		entries, err := os.ReadDir(src)
		if err != nil {
			return
		}
		for _, e := range entries {
			copyMissingFile(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name()))
		}
		return
	}
	if !info.Mode().IsRegular() {
		return
	}
	if _, err := os.Stat(dst); err == nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return
	}
	in, err := os.Open(src)
	if err != nil {
		return
	}
	defer in.Close()
	tmp := fmt.Sprintf("%s.migrate-%d", dst, os.Getpid())
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return
	}
	_, cpErr := io.Copy(out, in)
	closeErr := out.Close()
	if cpErr != nil || closeErr != nil {
		_ = os.Remove(tmp)
		return
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
	}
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

// miHCPluginEnabled 返回可选内置插件「小米互联」是否已启用（默认关闭）。
func miHCPluginEnabled() bool {
	configMu.Lock()
	defer configMu.Unlock()
	return loadConfigLocked().MiHCPluginOn
}

// setMiHCPluginEnabled 持久化插件启用状态，使其在重开光埠快传后保持。
func setMiHCPluginEnabled(on bool) error {
	configMu.Lock()
	defer configMu.Unlock()
	cfg := loadConfigLocked()
	cfg.MiHCPluginOn = on
	return saveConfigLocked(cfg)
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
