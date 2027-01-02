// SPDX-License-Identifier: GPL-3.0-only
//
// ui_settings.go: 设置接口（自定义设备名称 / 开机自启动）与蓝牙发现接口。
package main

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func (a *uiApp) localName() string {
	a.nameMu.Lock()
	defer a.nameMu.Unlock()
	return a.devName
}

// setDeviceName 更新内存中的设备名，并让正在运行的接收端立即用新名字广播。
func (a *uiApp) setDeviceName(name string) {
	a.nameMu.Lock()
	a.devName = name
	a.nameMu.Unlock()
	if ann := a.runningAnnouncer(); ann != nil {
		ann.setName(name)
	}
	if a.dlna != nil {
		a.dlna.identityChanged()
	}
}

func (a *uiApp) settingsPayload() map[string]any {
	cfg := loadConfig()
	name := a.localName()
	active := map[string]bool{}
	for _, l := range a.activeLANs() {
		if l != nil {
			active[l.Address] = true
		}
	}
	lans := listLANs()
	if a.hot == nil || !a.hot.active() {
		kept := lans[:0]
		for _, l := range lans {
			if l != nil && strings.HasPrefix(l.Address, "192.168.137.") {
				continue
			}
			kept = append(kept, l)
		}
		lans = kept
	}
	lanItems := make([]map[string]any, 0, len(lans))
	for _, l := range lans {
		lanItems = append(lanItems, map[string]any{
			"name": l.Name, "address": l.Address, "prefix": l.Prefix,
			"current": active[l.Address],
		})
	}
	// 手动选过某张网卡、但本次运行并不是“只用那一张”→ 需要重启生效。
	pending := false
	if cfg.LANAddress != "" {
		cur := a.activeLANs()
		pending = !(len(cur) == 1 && cur[0] != nil && cur[0].Address == cfg.LANAddress)
	}
	accent := cfg.Accent
	if accent == "" {
		accent = defaultAccent
	}
	bgExists, _ := backgroundState()
	primary := a.primaryLAN()
	lanName, lanAddress := "", ""
	if primary != nil {
		lanName, lanAddress = primary.Name, primary.Address
	}
	return map[string]any{
		"accent":             accent, // 生效中的主题色（默认光束蓝）
		"accentCustom":       cfg.Accent != "",
		"bgMode":             cfg.BgMode,
		"bgVeil":             cfg.BgVeil,
		"bgBlur":             cfg.BgBlur,
		"bgExists":           bgExists,
		"bgUrl":              backgroundURL(),
		"deviceName":         name,
		"autoStart":          cfg.AutoStart,
		"autoStartSupported": runtime.GOOS == "windows",
		"autoStartActive":    isAutoStartEnabled(),
		"nativeWindow":       desktopNativeAvailable(),
		"lanName":            lanName,
		"lanAddress":         lanAddress,
		"lanSelected":        cfg.LANAddress, // "" = 自动（全部在线网卡同时启用）
		"lanList":            lanItems,
		"lanPending":         pending,
		"lanMode":            a.lanMode(),
		"saveDir":            a.recvDirPath(),  // 当前“收到的文件”保存位置
		"defaultSaveDir":     a.defaultRecvDir, // 默认保存位置（恢复默认用）
		"closeAction":        cfg.CloseAction,  // 关闭按钮行为："" 每次询问 / tray 托盘运行 / quit 彻底退出
		"shellMenu":          !cfg.ShellMenuOff,
		"shellMenuActive":    isShellMenuEnabled(),
		"shellMenuSupported": runtime.GOOS == "windows",
		"desktopIcon":        desktopIconSnapshot(),
		"pair":               a.pair.snapshot(),
		"clip":               a.clip.snapshot(),
	}
}

// applySaveDir 切换“收到的文件保存位置”：更新内存目录；若华为分享接收端正在运行，
// 用当前开关状态在新目录上重启接收端，保证之后收到的文件写到新位置。
func (a *uiApp) applySaveDir(dir string) {
	if dir == "" {
		dir = a.defaultRecvDir
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	_ = os.MkdirAll(dir, 0o755)
	a.setRecvDir(dir)
	a.rxMu.Lock()
	a.rxDir = dir
	running, auto := a.rxRunning, a.rxAuto
	a.rxMu.Unlock()
	if running {
		a.stopReceiveQuiet()
		_ = a.startReceive(auto, dir) // 成功/失败都会通过 publishRx 推送状态
	}
	a.publishRx()
}

// handlePickSaveDir 弹出系统原生的“选择文件夹”对话框，返回用户选中的目录（不落盘、不保存设置）。
func (a *uiApp) handlePickSaveDir(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	dir, cancelled, err := pickFolderNative("选择「收到的文件」保存位置", a.recvDirPath())
	if err != nil {
		writeAPIError(w, errors.New("无法打开文件夹选择框："+err.Error()))
		return
	}
	if cancelled || strings.TrimSpace(dir) == "" {
		writeAPIOK(w, map[string]any{"cancelled": true})
		return
	}
	writeAPIOK(w, map[string]any{"path": dir})
}

// lanMode 描述当前实际启用方式：all = 所有在线网卡同时广播；single = 只用某一张网卡。
func (a *uiApp) lanMode() string {
	lans := a.activeLANs()
	if len(lans) > 1 {
		return "all"
	}
	if loadConfig().LANAddress == "" {
		return "all"
	}
	return "single"
}

func (a *uiApp) handleSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, a.settingsPayload())
		return
	case http.MethodPost:
	default:
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		DeviceName  *string `json:"deviceName"`
		AutoStart   *bool   `json:"autoStart"`
		LANAddress  *string `json:"lanAddress"`
		SaveDir     *string `json:"saveDir"`
		Accent      *string `json:"accent"`
		BgMode      *string `json:"bgMode"`
		BgVeil      *int    `json:"bgVeil"`
		BgBlur      *int    `json:"bgBlur"`
		CloseAction *string `json:"closeAction"`
		ShellMenu   *bool   `json:"shellMenu"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	configMu.Lock()
	cfg := loadConfigLocked()
	configMu.Unlock()
	// 外观：主题色 + 背景显示方式 / 遮罩 / 模糊（先校验，全部通过后才落盘）。
	if req.Accent != nil {
		v, ok := cleanAccent(*req.Accent)
		if !ok {
			writeAPIError(w, errors.New("主题颜色格式应为 #RRGGBB"))
			return
		}
		cfg.Accent = v
	}
	if req.BgMode != nil {
		v := strings.ToLower(strings.TrimSpace(*req.BgMode))
		if v != "" && v != bgModeCover && v != bgModeContain {
			writeAPIError(w, errors.New("背景显示方式只能是铺满窗口或完整适应"))
			return
		}
		cfg.BgMode = v
	}
	if req.BgVeil != nil {
		if *req.BgVeil < 0 || *req.BgVeil > 85 {
			writeAPIError(w, errors.New("背景遮罩需在 0–85 之间"))
			return
		}
		cfg.BgVeil = *req.BgVeil
	}
	if req.BgBlur != nil {
		if *req.BgBlur < 0 || *req.BgBlur > 24 {
			writeAPIError(w, errors.New("背景模糊需在 0–24 之间"))
			return
		}
		cfg.BgBlur = *req.BgBlur
	}
	newName := ""
	if req.CloseAction != nil {
		v := strings.ToLower(strings.TrimSpace(*req.CloseAction))
		if v != "" && v != "tray" && v != "quit" {
			writeAPIError(w, errors.New("关闭按钮行为只能是每次询问、最小化到托盘或彻底退出"))
			return
		}
		cfg.CloseAction = v
	}
	if req.DeviceName != nil {
		raw := strings.TrimSpace(*req.DeviceName)
		if raw == "" {
			// 留空 = 恢复默认名称（主机名-PC）
			cfg.DeviceName = ""
			newName = defaultName()
		} else {
			name, ok := cleanDeviceName(raw)
			if !ok {
				writeAPIError(w, errors.New("设备名称需为 1–40 个字符，且不能包含控制字符"))
				return
			}
			cfg.DeviceName = name
			newName = name
		}
	}
	if req.AutoStart != nil {
		if *req.AutoStart && runtime.GOOS != "windows" {
			writeAPIError(w, errors.New("开机自启动目前只支持 Windows"))
			return
		}
		if err := setAutoStart(*req.AutoStart, ""); err != nil {
			writeAPIError(w, err)
			return
		}
		cfg.AutoStart = *req.AutoStart
	}
	if req.ShellMenu != nil {
		if *req.ShellMenu && runtime.GOOS != "windows" {
			writeAPIError(w, errors.New("右键菜单发送目前只支持 Windows"))
			return
		}
		if err := setShellMenu(*req.ShellMenu, ""); err != nil {
			writeAPIError(w, err)
			return
		}
		cfg.ShellMenuOff = !*req.ShellMenu
	}
	restartNeeded := false
	if req.LANAddress != nil {
		want := strings.TrimSpace(*req.LANAddress)
		cur := a.activeLANs()
		if want == "" {
			// 空 = 自动：所有在线网卡同时启用（主网卡走默认路由那张）
			cfg.LANAddress = ""
			all := autoLANs()
			prim := detectLANFrom(all, outboundIPv4())
			same := len(all) == len(cur)
			if same {
				have := map[string]bool{}
				for _, l := range cur {
					if l != nil {
						have[l.Address] = true
					}
				}
				for _, l := range all {
					if !have[l.Address] {
						same = false
						break
					}
				}
			}
			if same && prim != nil {
				if curPrim := a.primaryLAN(); curPrim == nil || prim.Address != curPrim.Address {
					same = false
				}
			}
			restartNeeded = !same
		} else {
			l := lanByAddress(want)
			if l == nil {
				writeAPIError(w, errors.New("所选网卡当前不在线，请重新打开设置后再试"))
				return
			}
			cfg.LANAddress = l.Address
			// 当前已经只用这一张网卡 → 无需重启
			restartNeeded = !(len(cur) == 1 && cur[0] != nil && cur[0].Address == l.Address)
		}
	}
	// 自定义“收到的文件保存位置”：空 = 恢复默认；否则必须是可创建/可访问的绝对路径。
	applyDir := ""
	if req.SaveDir != nil {
		want := strings.TrimSpace(*req.SaveDir)
		if want == "" {
			cfg.SaveDir = ""
			applyDir = a.defaultRecvDir
		} else {
			if strings.ContainsAny(want, "\x00\n\r") || !filepath.IsAbs(want) {
				writeAPIError(w, errors.New(`保存位置需要填写完整的绝对路径，例如 D:\LumferryFiles`))
				return
			}
			if abs, err := filepath.Abs(want); err == nil {
				want = abs
			}
			if err := os.MkdirAll(want, 0o755); err != nil {
				writeAPIError(w, errors.New("无法创建该文件夹: "+err.Error()))
				return
			}
			if st, err := os.Stat(want); err != nil || !st.IsDir() {
				writeAPIError(w, errors.New("所选路径不是文件夹"))
				return
			}
			applyDir = want
			if filepath.Clean(want) == filepath.Clean(a.defaultRecvDir) {
				cfg.SaveDir = ""
			} else {
				cfg.SaveDir = want
			}
		}
	}
	if err := saveConfig(cfg); err != nil {
		writeAPIError(w, errors.New("保存设置失败: "+err.Error()))
		return
	}
	if req.DeviceName != nil {
		a.setDeviceName(newName)
	}
	if req.SaveDir != nil {
		a.applySaveDir(applyDir)
	}
	a.hub.publish("settings", a.settingsPayload())
	a.hub.publish("devices", a.snapshotDevices())
	writeAPIOK(w, map[string]any{
		"settings": a.settingsPayload(), "bt": a.btPayload(), "restartNeeded": restartNeeded,
		"recvDir": a.recvDirPath(),
	})
}

// ---- 蓝牙发现 ----

func (a *uiApp) btPayload() btStatus {
	a.btMu.Lock()
	defer a.btMu.Unlock()
	cp := a.bt
	cp.Devices = append([]btDevice(nil), a.bt.Devices...)
	return cp
}

func (a *uiApp) handleBT(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, a.btPayload())
}

func (a *uiApp) handleBTScan(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	a.btMu.Lock()
	if a.bt.Scanning {
		cur := a.bt
		a.btMu.Unlock()
		writeAPIOK(w, map[string]any{"bt": cur})
		return
	}
	if !a.bt.Supported {
		a.btMu.Unlock()
		writeAPIError(w, errors.New("蓝牙发现目前只支持 Windows"))
		return
	}
	a.bt.Scanning = true
	a.bt.Error = ""
	cur := a.bt
	a.btMu.Unlock()
	a.hub.publish("bt", cur)
	go func() {
		res := btScanNow()
		res.ScannedAt = time.Now().UnixMilli()
		a.btMu.Lock()
		a.bt = res
		a.btMu.Unlock()
		a.hub.publish("bt", res)
	}()
	writeAPIOK(w, map[string]any{"bt": cur})
}
