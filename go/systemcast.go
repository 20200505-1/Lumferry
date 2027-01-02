// SPDX-License-Identifier: GPL-3.0-only
//
// systemcast.go: 自研系统级无线投屏（Miracast）接收管理器。
//
// 不再唤起 Windows 自带的「无线显示」Receiver.exe（ms-projection:）。
// 光埠快传内置自研接收端 LumferryCast.exe：它在独立进程内通过 XAML Islands
// 取得 CoreApplicationView，再使用系统级 Windows.Media.Miracast 接口直接监听、
// 接收并渲染手机投屏画面，不依赖也不会启动系统接收器；同时通过
// MiracastReceiverStreamControl.SuggestVideoStreamSettings 向手机端建议
// 更高的分辨率/码率与画质档位，以提升连接质量。
// 本文件负责检测能力、启动/停止自研接收端、读取其运行状态并合并给界面。
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// sysCastStaticInfo 是不随进程状态变化的投屏接收能力信息。
type sysCastStaticInfo struct {
	Supported         bool   `json:"supported"`
	ReceiverInstalled bool   `json:"receiverInstalled"`
	PCName            string `json:"pcName"`
	WiFi              bool   `json:"wifi"`
	Reason            string `json:"reason"`
}

// sysCastHelperState 是自研接收端 LumferryCast.exe 写入的实时状态文件格式。
type sysCastHelperState struct {
	PID              int    `json:"pid"`
	State            string `json:"state"`
	PCName           string `json:"pcName"`
	FriendlyName     string `json:"friendlyName"`
	Device           string `json:"device"`
	Pin              string `json:"pin"`
	Quality          string `json:"quality"`
	QualityLabel     string `json:"qualityLabel"`
	Suggested        bool   `json:"suggested"`
	SuggestedW       int    `json:"suggestedW"`
	SuggestedH       int    `json:"suggestedH"`
	SuggestedMbps    int    `json:"suggestedMbps"`
	SuggestedText    string `json:"suggestedText"`
	Preview          string `json:"preview"`
	VideoW           int    `json:"videoW"`
	VideoH           int    `json:"videoH"`
	ControlAvailable bool   `json:"controlAvailable"`
	ControlConnected bool   `json:"controlConnected"`
	ControlTarget    string `json:"controlTarget"`
	ControlModel     string `json:"controlModel"`
	ControlW         int    `json:"controlW"`
	ControlH         int    `json:"controlH"`
	Error            string `json:"error"`
	Updated          int64  `json:"updated"`
}

type systemCastManager struct {
	app *uiApp

	mu         sync.Mutex
	staticAt   time.Time
	static     sysCastStaticInfo
	runAt      time.Time
	runVal     bool
	busy       bool
	lastErr    string
	lastAction time.Time
}

func newSystemCastManager(a *uiApp) *systemCastManager {
	return &systemCastManager{app: a}
}

// sysCastStatePath 返回自研接收端状态文件路径（与 LumferryCast.exe 约定一致）。
func sysCastStatePath() string {
	if d := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); d != "" {
		return filepath.Join(d, "Lumferry", "run", "cast_state.json")
	}
	if d, err := os.UserCacheDir(); err == nil && d != "" {
		return filepath.Join(d, "Lumferry", "run", "cast_state.json")
	}
	return filepath.Join(os.TempDir(), "Lumferry", "run", "cast_state.json")
}

// sysCastActionQuickConnect 是主程序写给自研接收端的「超级终端快速协同」
// 动作指令：接收端读取后会重试已保存的无线调试地址、唤醒 HDC 设备轮询，
// 若短时间内仍没有调试连接则自动弹出连接设置弹窗。
const sysCastActionQuickConnect = "quick-connect"

// sysCastActionOpenControl 让接收端把「连接手机控制」设置弹窗打开（首页协同胶囊 / 超级终端用）。
const sysCastActionOpenControl = "open-control"

// sysCastActionPath 返回接收端动作指令文件路径（与 LumferryCast.exe 约定一致）。
func sysCastActionPath() string {
	return filepath.Join(filepath.Dir(sysCastStatePath()), "cast_action.txt")
}

// writeSysCastAction 写入一条一次性动作指令；接收端读取后会立即删除该文件。
func writeSysCastAction(action string) error {
	action = strings.TrimSpace(action)
	if action == "" {
		return errors.New("空的接收端动作指令")
	}
	path := sysCastActionPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(action), 0o644); err != nil {
		return err
	}
	var lastErr error
	for i := 0; i < 4; i++ {
		_ = os.Remove(path)
		if err := os.Rename(tmp, path); err == nil {
			return nil
		} else {
			lastErr = err
		}
		time.Sleep(50 * time.Millisecond)
	}
	// 极端情况下改名失败（例如被杀毒软件短暂占用），直接尝试写目标文件。
	if err := os.WriteFile(path, []byte(action), 0o644); err == nil {
		_ = os.Remove(tmp)
		return nil
	}
	_ = os.Remove(tmp)
	if lastErr == nil {
		lastErr = errors.New("写入接收端动作指令失败")
	}
	return lastErr
}

func parseSysCastState(data []byte) sysCastHelperState {
	var st sysCastHelperState
	_ = json.Unmarshal(data, &st)
	return st
}

func readSysCastState() sysCastHelperState {
	data, err := os.ReadFile(sysCastStatePath())
	if err != nil {
		return sysCastHelperState{}
	}
	return parseSysCastState(data)
}

func clearSysCastState() {
	_ = os.Remove(sysCastStatePath())
}

// probeStatic 读取基本能力（Wi-Fi 显示支持、自研接收端是否就绪、电脑名），缓存 20 秒。
func (s *systemCastManager) probeStatic(force bool) sysCastStaticInfo {
	s.mu.Lock()
	if !force && time.Since(s.staticAt) < 20*time.Second && s.static.PCName != "" {
		st := s.static
		s.mu.Unlock()
		return st
	}
	s.mu.Unlock()
	st := sysCastProbeStatic()
	s.mu.Lock()
	s.static = st
	s.staticAt = time.Now()
	s.mu.Unlock()
	return st
}

// receiverRunning 读取自研投屏接收端进程是否在运行，缓存 1.2 秒。
func (s *systemCastManager) receiverRunning(force bool) bool {
	s.mu.Lock()
	if !force && time.Since(s.runAt) < 1200*time.Millisecond {
		v := s.runVal
		s.mu.Unlock()
		return v
	}
	s.mu.Unlock()
	v := sysCastReceiverRunning()
	s.mu.Lock()
	s.runVal = v
	s.runAt = time.Now()
	s.mu.Unlock()
	return v
}

func (s *systemCastManager) setRunning(v bool) {
	s.mu.Lock()
	s.runVal = v
	s.runAt = time.Now()
	s.mu.Unlock()
}

func (s *systemCastManager) info() map[string]any {
	st := s.probeStatic(false)
	running := false
	if st.Supported && st.ReceiverInstalled {
		running = s.receiverRunning(false)
	}
	var hs sysCastHelperState
	if running {
		hs = readSysCastState()
		if hs.State == "stopped" {
			running = false
			hs = sysCastHelperState{}
			s.setRunning(false)
		}
	}
	s.mu.Lock()
	busy, lastErr := s.busy, s.lastErr
	s.mu.Unlock()

	msg := ""
	if !st.Supported {
		msg = st.Reason
		if msg == "" {
			msg = "这台电脑的无线网卡或显卡驱动不支持系统无线投屏"
		}
	} else if !st.ReceiverInstalled {
		msg = "未找到内置投屏接收组件 LumferryCast.exe，请重新下载或完整解压光埠快传"
	}

	errMsg := lastErr
	if errMsg == "" && running && hs.State == "error" && hs.Error != "" {
		errMsg = hs.Error
	}
	state := ""
	if running {
		state = hs.State
		if state == "" {
			state = "listening"
		}
	}
	pcName := st.PCName
	if running {
		if n := sysCastDisplayName(hs.FriendlyName); n != "" && n != "Windows 电脑" {
			pcName = n
		} else if n := sysCastDisplayName(hs.PCName); n != "" && n != "Windows 电脑" {
			pcName = n
		}
	}
	return map[string]any{
		"supported":            st.Supported,
		"receiverInstalled":    st.ReceiverInstalled,
		"running":              running,
		"pcName":               pcName,
		"wifi":                 st.WiFi,
		"reason":               msg,
		"error":                errMsg,
		"busy":                 busy,
		"receiverName":         "光埠快传 · 自研无线投屏",
		"selfReceiver":         true,
		"state":                state,
		"connectedDevice":      hs.Device,
		"pin":                  hs.Pin,
		"quality":              hs.Quality,
		"qualityLabel":         hs.QualityLabel,
		"suggested":            hs.Suggested,
		"suggestedWidth":       hs.SuggestedW,
		"suggestedHeight":      hs.SuggestedH,
		"suggestedBitrateMbps": hs.SuggestedMbps,
		"suggestedText":        hs.SuggestedText,
		"videoWidth":           hs.VideoW,
		"videoHeight":          hs.VideoH,
		"preview":              hs.Preview,
		"controlAvailable":     hs.ControlAvailable,
		"controlConnected":     hs.ControlConnected,
		"controlTarget":        hs.ControlTarget,
		"controlModel":         hs.ControlModel,
		"controlWidth":         hs.ControlW,
		"controlHeight":        hs.ControlH,
	}
}

func (s *systemCastManager) publish() {
	if s.app != nil && s.app.hub != nil {
		s.app.hub.publish("systemcast", s.info())
	}
}

// start 启动自研 Miracast 接收端 LumferryCast.exe（已在运行时会把它调到前台）。
func (s *systemCastManager) start() (map[string]any, error) {
	st := s.probeStatic(true)
	if !st.Supported {
		msg := st.Reason
		if msg == "" {
			msg = "这台电脑不支持系统无线投屏（需要支持无线显示的 Wi-Fi 网卡）"
		}
		return s.info(), errors.New(msg)
	}
	if !st.ReceiverInstalled {
		return s.info(), errors.New("未找到内置投屏接收组件 LumferryCast.exe，请重新下载或完整解压光埠快传")
	}
	s.mu.Lock()
	if s.busy {
		s.mu.Unlock()
		return s.info(), nil
	}
	s.busy = true
	s.lastErr = ""
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.busy = false
		s.lastAction = time.Now()
		s.mu.Unlock()
	}()

	alreadyRunning := s.receiverRunning(true)
	if !alreadyRunning {
		clearSysCastState()
	}
	// 若接收端已在运行，再次启动会在单实例互斥下把已有窗口调到前台。
	if err := sysCastLaunchReceiver(); err != nil {
		msg := "无法启动自研投屏接收器：" + err.Error()
		s.mu.Lock()
		s.lastErr = msg
		s.mu.Unlock()
		s.publish()
		return s.info(), errors.New(msg)
	}
	// 等自研接收端进程出现并写入初始状态（首次启动含 XAML Islands 初始化，约 1–4 秒）。
	deadline := time.Now().Add(8 * time.Second)
	var hs sysCastHelperState
	running := false
	for time.Now().Before(deadline) {
		running = s.receiverRunning(true)
		if running {
			hs = readSysCastState()
			if hs.State != "" {
				break
			}
		}
		time.Sleep(180 * time.Millisecond)
	}
	if !s.receiverRunning(true) {
		msg := "已请求启动自研投屏接收器，但没有检测到 LumferryCast.exe 运行；请重新下载完整安装包后再试"
		s.mu.Lock()
		s.lastErr = msg
		s.mu.Unlock()
		s.publish()
		return s.info(), errors.New(msg)
	}
	if hs.State == "error" && strings.TrimSpace(hs.Error) != "" {
		msg := hs.Error
		s.mu.Lock()
		s.lastErr = msg
		s.mu.Unlock()
		s.publish()
		return s.info(), errors.New(msg)
	}
	s.mu.Lock()
	s.lastErr = ""
	s.mu.Unlock()
	s.publish()
	return s.info(), nil
}

// quickConnect 是「华为终端 / 超级终端」拖拽连接的入口：先确保自研接收端已启动，
// 再通知接收端立即进入协同准备状态（重试已保存的无线调试地址、唤醒 HDC 轮询；
// 若仍未连上会在几秒后自动弹出连接设置）。
func (s *systemCastManager) quickConnect() (map[string]any, bool, error) {
	if _, err := s.start(); err != nil {
		// start() 返回的 map 是在 defer 清除 busy 之前生成的，这里重新取最新快照，
		// 避免前端拿到 busy=true 误显示“正在停止 / 正在准备”。
		return s.info(), false, err
	}
	if werr := writeSysCastAction(sysCastActionQuickConnect); werr != nil {
		return s.info(), false, nil
	}
	return s.info(), true, nil
}

func (s *systemCastManager) stop() (map[string]any, error) {
	s.mu.Lock()
	if s.busy {
		s.mu.Unlock()
		return s.info(), nil
	}
	s.busy = true
	s.lastErr = ""
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.busy = false
		s.lastAction = time.Now()
		s.mu.Unlock()
	}()
	if !s.receiverRunning(true) {
		clearSysCastState()
		s.publish()
		return s.info(), nil
	}
	_ = sysCastStopReceiver()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !s.receiverRunning(true) {
			break
		}
		time.Sleep(120 * time.Millisecond)
	}
	if s.receiverRunning(true) {
		msg := "没能关闭自研投屏接收器，请在接收窗口右上角手动关闭"
		s.mu.Lock()
		s.lastErr = msg
		s.mu.Unlock()
		s.publish()
		return s.info(), errors.New(msg)
	}
	clearSysCastState()
	s.publish()
	return s.info(), nil
}

// stopForQuit 在光埠快传退出时关闭自研接收端，避免留下独立窗口和投屏会话。
func (s *systemCastManager) stopForQuit() {
	if !sysCastReceiverRunning() {
		clearSysCastState()
		return
	}
	_ = sysCastStopReceiver()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !sysCastReceiverRunning() {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	clearSysCastState()
	s.setRunning(false)
}

func (s *systemCastManager) openSettings() error {
	return sysCastOpenProjectionSettings()
}

func (s *systemCastManager) routes(mux *http.ServeMux) {
	mux.HandleFunc("/api/systemcast/status", s.handleStatus)
	mux.HandleFunc("/api/systemcast/start", s.handleStart)
	mux.HandleFunc("/api/systemcast/quickconnect", s.handleQuickConnect)
	mux.HandleFunc("/api/systemcast/stop", s.handleStop)
	mux.HandleFunc("/api/systemcast/settings", s.handleSettings)
}

func (s *systemCastManager) handleQuickConnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	info, queued, err := s.quickConnect()
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "systemcast": info})
		return
	}
	writeAPIOK(w, map[string]any{"systemcast": info, "quickConnect": true, "actionQueued": queued})
}

func (s *systemCastManager) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	writeAPIOK(w, map[string]any{"systemcast": s.info()})
}

func (s *systemCastManager) handleStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	info, err := s.start()
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "systemcast": info})
		return
	}
	writeAPIOK(w, map[string]any{"systemcast": info})
}

func (s *systemCastManager) handleStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	info, err := s.stop()
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "systemcast": info})
		return
	}
	writeAPIOK(w, map[string]any{"systemcast": info})
}

func (s *systemCastManager) handleSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if err := s.openSettings(); err != nil {
		writeAPIError(w, fmt.Errorf("无法打开 Windows 投影设置：%v", err))
		return
	}
	writeAPIOK(w, map[string]any{})
}

// sysCastDisplayName 把电脑名规整成手机投屏列表里通常显示的字样（去掉空白）。
func sysCastDisplayName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "Windows 电脑"
	}
	return name
}
