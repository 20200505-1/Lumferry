// SPDX-License-Identifier: GPL-3.0-only
//
// mihc_bridge.go: 光埠快传 ↔ 可选内置插件「小米互联」的本地 IPC 桥。
//
// 插件默认关闭；用户启用后，光埠快传才按需释放并无界面拉起协议引擎（mi-hyperconnect-lite --daemon）：
//
//	hello_init / hello_auth 双向 HMAC-SHA256 挑战应答 → 订阅 DaemonEvent → 下发 DaemonCommand。
//
// 这里把它的发现/登录/发送/投屏状态桥接进光埠快传自己的雷达、发送台和登录弹窗，并把光埠快传的
// 设备名/接收目录同步给它、关掉它的托盘/弹窗/开机自启/右键菜单等独立组件特性；
// 不修改第三方二进制、不读取/解析它的账号凭据文件，也不打开它的任何独立窗口。
package main

import (
	"bufio"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	mihcMaxIPCLine   = 600 << 10
	mihcDialTimeout  = 900 * time.Millisecond
	mihcAuthTimeout  = 4 * time.Second
	mihcLogTailLimit = 36
)

var (
	errMiHCLoginRequired = errors.New("请先扫码登录小米账号")
	errMiHCPluginOff     = errors.New("小米互联插件未启用，请先在「设备与网络 → 小米互联」启用插件")
)

type mihcEndpoint struct {
	Port    int    `json:"port"`
	Token   string `json:"token"`
	Version string `json:"version"`
	PID     int    `json:"pid"`
}

type mihcDevice struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	IP         string `json:"ip"`
	Port       int    `json:"port"`
	DeviceType int    `json:"deviceType"`
	Kind       string `json:"kind"`
}

type mihcTransfer struct {
	Direction   string `json:"direction"`
	Filename    string `json:"filename"`
	Transferred uint64 `json:"transferred"`
	Total       uint64 `json:"total"`
	Status      string `json:"status"`
	Done        bool   `json:"done"`
	Failed      bool   `json:"failed"`
	SpeedBPS    uint64 `json:"speed_bps"`
	ShowPopup   bool   `json:"show_popup"`
	ShowSpeed   bool   `json:"show_speed"`
	ShowSize    bool   `json:"show_size"`
}

// mihcReceiveOffer 是裁剪引擎通过 ReceiveOffer 事件送来的小米设备来文件确认请求。
// 确认结果由光埠快传自己的弹窗通过 AnswerReceiveOffer -> RespondReceiveOffer 回传给引擎。
type mihcOfferFile struct {
	Name string `json:"name"`
	Size uint64 `json:"size"`
}

type mihcReceiveOffer struct {
	ID        string          `json:"id"`
	PeerName  string          `json:"peer_name"`
	Files     []mihcOfferFile `json:"files"`
	Count     int             `json:"count"`
	Total     uint64          `json:"total"`
	ExpiresAt int64           `json:"expires_at"` // Unix 毫秒
}

const (
	mihcReceiveOfferTTL = 55 * time.Second
	mihcReceiveOfferMax = 4
)

type mihcBridge struct {
	mu      sync.Mutex
	wmu     sync.Mutex
	lifeMu  sync.Mutex // 串行化“启动/停止内置引擎”，避免停用插件时与 run() 拉起进程竞态
	started bool
	startAt time.Time
	spawned bool

	// 配置同步：把光埠快传自己的设备名称/接收目录以及安全开关同步给内置引擎。
	cfgSendMu      sync.Mutex
	cfgMu          sync.Mutex
	rawConfig      map[string]any
	desiredName    string
	desiredRecvDir string

	conn   net.Conn
	reader *bufio.Reader

	connected  bool
	lastErr    string
	loggedIn   bool
	account    string
	session    string
	devices    []mihcDevice
	rawDevices map[string]json.RawMessage
	transfer   *mihcTransfer
	offers     []mihcReceiveOffer
	qrActive   bool
	qrStatus   string
	qrImage    string

	mirrorActive     bool
	mirrorConnecting bool
	mirrorDevice     string
	mirrorError      string

	logs []string
}

var mihcBridgeState = &mihcBridge{}

func mihcEndpointFile() string {
	if p := strings.TrimSpace(os.Getenv("LUMFERRY_MIHC_ENDPOINT")); p != "" {
		return p
	}
	if local := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); local != "" {
		return filepath.Join(local, "aurum807", "mi-hyperconnect-lite", "data", "daemon.ipc")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.TempDir()
	}
	return filepath.Join(home, ".mi-hyperconnect-lite", "data", "daemon.ipc")
}

func mihcSpawnAllowed() bool {
	return runtime.GOOS == "windows" && strings.TrimSpace(os.Getenv("LUMFERRY_MIHC_NO_SPAWN")) == ""
}

func (b *mihcBridge) EnsureStarted() {
	if !miHCPluginEnabled() {
		return
	}
	b.mu.Lock()
	if b.started {
		b.mu.Unlock()
		return
	}
	b.started = true
	b.startAt = time.Now()
	b.mu.Unlock()
	go b.run()
}

// EnablePlugin 在用户启用可选插件后调用：确保后台线程在运行并立即进入启动状态。
func (b *mihcBridge) EnablePlugin() {
	if !miHCPluginEnabled() {
		return
	}
	b.mu.Lock()
	b.startAt = time.Now()
	b.lastErr = ""
	b.mu.Unlock()
	b.EnsureStarted()
}

func (b *mihcBridge) run() {
	var lastSpawn time.Time
	spawnTried := false
	for {
		// 插件关闭时只让线程静置，不探测 endpoint、不释放文件、不拉起任何进程。
		if !miHCPluginEnabled() {
			lastSpawn = time.Time{}
			spawnTried = false
			time.Sleep(350 * time.Millisecond)
			continue
		}
		// 旧版释放目录（未升级前的上游原版引擎）或旧裁剪构建：先停掉由光埠快传释放并启动的旧进程，
		// 清理旧文件，随后由 spawnDaemon 重新释放当前内嵌的裁剪引擎。
		if mihcStaleExtracted() {
			b.replaceStaleExtractedEngine()
			time.Sleep(120 * time.Millisecond)
			continue
		}
		ep, err := b.readEndpoint()
		if err == nil {
			if b.serve(ep) {
				// 会话正常建立过：断开后稍等再重连，并给退出/重启留出窗口，避免立刻重复拉起后台服务。
				lastSpawn = time.Now()
				time.Sleep(450 * time.Millisecond)
				continue
			}
		}
		if mihcSpawnAllowed() && (lastSpawn.IsZero() || time.Since(lastSpawn) > 6*time.Second) {
			// 首次连接前若已有 endpoint 且进程正在启动，先短等一下，避免重复拉起。
			if err == nil && !spawnTried {
				spawnTried = true
				time.Sleep(700 * time.Millisecond)
				continue
			}
			lastSpawn = time.Now()
			spawnTried = true
			if serr := b.spawnDaemon(); serr != nil && !errors.Is(serr, errMiHCPluginOff) {
				b.mu.Lock()
				b.lastErr = "启动小米互联后台服务失败：" + serr.Error()
				b.mu.Unlock()
			}
		}
		time.Sleep(850 * time.Millisecond)
	}
}

func (b *mihcBridge) readEndpoint() (mihcEndpoint, error) {
	var ep mihcEndpoint
	data, err := os.ReadFile(mihcEndpointFile())
	if err != nil {
		return ep, err
	}
	if err := json.Unmarshal(data, &ep); err != nil {
		return ep, err
	}
	if ep.Port <= 0 || ep.Port > 65535 || strings.TrimSpace(ep.Token) == "" {
		return ep, errors.New("endpoint 无效")
	}
	return ep, nil
}

func (b *mihcBridge) spawnDaemon() error {
	b.lifeMu.Lock()
	defer b.lifeMu.Unlock()
	if !miHCPluginEnabled() {
		return errMiHCPluginOff
	}
	exe, err := mihcEnsure()
	if err != nil {
		return err
	}
	// 释放文件可能耗时，启动前再确认一次插件仍处于启用状态。
	if !miHCPluginEnabled() {
		return errMiHCPluginOff
	}
	if err := launchMiHCDaemon(exe, mihcDir()); err != nil {
		return err
	}
	b.mu.Lock()
	b.spawned = true
	if !b.connected {
		b.startAt = time.Now()
	}
	b.mu.Unlock()
	return nil
}

// DisablePlugin 在用户停用内置插件时调用（配置已置为关闭）：
// 停止由光埠快传拉起的无界面引擎、断开外部实例的本地桥接、清空会话状态并删除释放出来的引擎文件。
// 账号凭据保存在组件自己的用户目录，停用插件不会退出登录或删除账号数据。
// waitUntil 轮询直到 cond 成立或超时，用于等待进程退出、连接断开、文件句柄释放等异步收尾。
func waitUntil(timeout, step time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(step)
	}
}

func (b *mihcBridge) DisablePlugin() {
	b.lifeMu.Lock()
	b.mu.Lock()
	conn := b.conn
	b.mu.Unlock()
	// 应用重启后桥接会接管上一次由光埠快传释放并启动的无界面引擎（此时 b.spawned 为 false）。
	// endpoint 指向释放目录里的引擎进程时同样视为插件引擎，停用时一起停止；不误伤用户单独启动的实例。
	if b.ownsExtractedEngine() {
		if conn != nil {
			_ = b.writeCmd("Shutdown")
		} else {
			_ = b.mihcSendShutdownDirect()
		}
		nextDirect := time.Now().Add(350 * time.Millisecond)
		waitUntil(1800*time.Millisecond, 60*time.Millisecond, func() bool {
			b.mu.Lock()
			done := b.conn == nil && !b.connected
			b.mu.Unlock()
			if done && !mihcEndpointExists() {
				return true
			}
			if time.Now().After(nextDirect) && mihcEndpointExists() {
				_ = b.mihcSendShutdownDirect()
				nextDirect = time.Now().Add(450 * time.Millisecond)
			}
			return false
		})
	} else if conn != nil {
		_ = conn.Close()
	}

	// 等桥接读循环退出，随后强制收尾并清空实时状态。
	waitUntil(900*time.Millisecond, 35*time.Millisecond, func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.conn == nil
	})
	b.mu.Lock()
	if b.conn != nil {
		_ = b.conn.Close()
		b.conn = nil
		b.reader = nil
	}
	b.spawned = false
	b.connected = false
	b.startAt = time.Time{}
	b.lastErr = ""
	b.resetLiveLocked()
	b.mu.Unlock()
	b.cfgMu.Lock()
	b.rawConfig = nil
	b.cfgMu.Unlock()
	b.lifeMu.Unlock()

	// 后台引擎退出后短暂延迟释放文件句柄，短轮询重试删除释放目录与旧版自启项。
	waitUntil(2400*time.Millisecond, 150*time.Millisecond, func() bool {
		mihcRemoveExtracted()
		return !mihcExtracted()
	})
	mihcCleanupLegacyAutostart()
}

func mihcEndpointExists() bool {
	_, err := os.Stat(mihcEndpointFile())
	return err == nil
}

// mihcSendShutdownDirect 直接连接本机 endpoint 并发送 Shutdown，用于停用插件时尚未建立桥接会话的场景。
func (b *mihcBridge) mihcSendShutdownDirect() bool {
	ep, err := b.readEndpoint()
	if err != nil {
		return false
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(ep.Port))
	conn, err := net.DialTimeout("tcp", addr, 350*time.Millisecond)
	if err != nil {
		return false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	br := bufio.NewReaderSize(conn, 64<<10)
	if err := mihcHandshake(conn, br, ep.Token); err != nil {
		return false
	}
	if err := writeIPCLine(conn, "Shutdown"); err != nil {
		return false
	}
	return true
}

func (b *mihcBridge) serve(ep mihcEndpoint) bool {
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(ep.Port))
	conn, err := net.DialTimeout("tcp", addr, mihcDialTimeout)
	if err != nil {
		return false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(mihcAuthTimeout))
	br := bufio.NewReaderSize(conn, 64<<10)
	if err := mihcHandshake(conn, br, ep.Token); err != nil {
		b.mu.Lock()
		if b.connected {
			b.lastErr = ""
		} else {
			b.lastErr = "等待小米互联后台服务就绪…"
		}
		b.mu.Unlock()
		return false
	}
	_ = conn.SetDeadline(time.Time{})

	b.mu.Lock()
	b.conn = conn
	b.reader = br
	b.connected = true
	b.lastErr = ""
	b.mu.Unlock()

	// 连接建立后主动刷新一次局域网发现；同时让桥接层拿到最新 AccountUpdated/DevicesUpdated。
	_ = b.writeCmd("RefreshDevices")
	// 上游的初始事件快照不含 ConfigUpdated，不能等事件才同步：连接后立即下发一次 UpdateConfig，
	// 把光埠快传的设备名/接收目录与“关闭独立自启、托盘、弹窗、右键菜单”等开关写进内置引擎。
	// 引擎会在处理完 UpdateConfig 后回发完整的 ConfigUpdated 作为后续合并基线。
	b.syncMiHCConfig()

	for {
		line, rerr := readIPCLine(br, mihcMaxIPCLine)
		if rerr != nil {
			break
		}
		b.handleEventLine(line)
	}

	b.mu.Lock()
	if b.conn == conn {
		b.conn = nil
		b.reader = nil
	}
	b.connected = false
	b.resetLiveLocked()
	b.mu.Unlock()
	b.cfgMu.Lock()
	b.rawConfig = nil
	b.cfgMu.Unlock()
	return true
}

func (b *mihcBridge) resetLiveLocked() {
	b.loggedIn = false
	b.account = ""
	b.session = ""
	b.devices = nil
	b.rawDevices = nil
	b.transfer = nil
	b.offers = nil
	b.qrActive = false
	b.qrStatus = ""
	b.qrImage = ""
	b.mirrorActive = false
	b.mirrorConnecting = false
	b.mirrorDevice = ""
	b.mirrorError = ""
	b.logs = nil
}

func mihcProof(token, prefix, clientNonce, serverNonce string) string {
	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte(prefix + ":" + clientNonce + ":" + serverNonce))
	return hex.EncodeToString(mac.Sum(nil))
}

func mihcRandomNonce() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(buf)
}

func writeIPCLine(w io.Writer, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	_, err = w.Write(data)
	return err
}

func readIPCLine(r *bufio.Reader, max int) ([]byte, error) {
	var out []byte
	for {
		frag, isPrefix, err := r.ReadLine()
		if err != nil {
			return nil, err
		}
		if len(out)+len(frag) > max {
			return nil, errors.New("小米互联 IPC 数据行过长")
		}
		out = append(out, frag...)
		if !isPrefix {
			return out, nil
		}
	}
}

func mihcHandshake(conn net.Conn, br *bufio.Reader, token string) error {
	clientNonce := mihcRandomNonce()
	init := map[string]any{"op": "hello_init", "client_nonce": clientNonce}
	if err := writeIPCLine(conn, init); err != nil {
		return err
	}
	line, err := readIPCLine(br, mihcMaxIPCLine)
	if err != nil {
		return err
	}
	var ch struct {
		ServerNonce string `json:"server_nonce"`
		ServerProof string `json:"server_proof"`
	}
	if err := json.Unmarshal(line, &ch); err != nil {
		return err
	}
	if len(ch.ServerNonce) < 16 || len(ch.ServerProof) != 64 {
		return errors.New("挑战格式无效")
	}
	expServer := mihcProof(token, "srv", clientNonce, ch.ServerNonce)
	if subtle.ConstantTimeCompare([]byte(strings.ToLower(ch.ServerProof)), []byte(expServer)) != 1 {
		return errors.New("服务端身份校验失败")
	}
	auth := map[string]any{
		"op":             "hello_auth",
		"client_proof":   mihcProof(token, "cli", clientNonce, ch.ServerNonce),
		"show_only":      false,
		"open_send":      false,
		"is_send_client": false,
		"append_files":   []string{},
	}
	if err := writeIPCLine(conn, auth); err != nil {
		return err
	}
	ackLine, err := readIPCLine(br, mihcMaxIPCLine)
	if err != nil {
		return err
	}
	var ack struct {
		Ok bool `json:"ok"`
	}
	if err := json.Unmarshal(ackLine, &ack); err != nil {
		return err
	}
	if !ack.Ok {
		return errors.New("本地认证被拒绝")
	}
	return nil
}

func (b *mihcBridge) writeCmd(v any) error {
	b.mu.Lock()
	c := b.conn
	b.mu.Unlock()
	if c == nil {
		return errors.New("小米互联后台服务未连接")
	}
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	b.wmu.Lock()
	defer b.wmu.Unlock()
	_ = c.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_, err = c.Write(data)
	_ = c.SetWriteDeadline(time.Time{})
	return err
}

// ownsExtractedEngine 判断当前后台引擎是否属于光埠快传插件：
// 本进程拉起过，或 endpoint 指向释放目录里的引擎进程（应用重启后接管的情况）。
func (b *mihcBridge) ownsExtractedEngine() bool {
	b.mu.Lock()
	owned := b.spawned
	b.mu.Unlock()
	if owned {
		return true
	}
	ep, err := b.readEndpoint()
	return err == nil && ep.PID > 0 && mihcProcessIsExtractedEngine(ep.PID)
}

// ready 确保插件已启用、后台线程已启动且已连接到无界面引擎。
func (b *mihcBridge) ready(timeout time.Duration) error {
	if !miHCPluginEnabled() {
		return errMiHCPluginOff
	}
	b.EnsureStarted()
	return b.waitConnected(timeout)
}

func (b *mihcBridge) runCmd(timeout time.Duration, cmd any) error {
	if err := b.ready(timeout); err != nil {
		return err
	}
	return b.writeCmd(cmd)
}

func (b *mihcBridge) resolveDevice(deviceID string) (json.RawMessage, error) {
	id := strings.TrimSpace(deviceID)
	if id == "" {
		return nil, errors.New("未指定小米设备")
	}
	b.mu.Lock()
	raw := append(json.RawMessage(nil), b.rawDevices[id]...)
	logged := b.loggedIn
	b.mu.Unlock()
	if !logged {
		return nil, errMiHCLoginRequired
	}
	if len(raw) == 0 {
		return nil, errors.New("小米设备已离线，请稍后刷新重试")
	}
	return raw, nil
}

func (b *mihcBridge) waitConnected(timeout time.Duration) error {
	var lastErr string
	if waitUntil(timeout, 120*time.Millisecond, func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		lastErr = b.lastErr
		return b.connected
	}) {
		return nil
	}
	if lastErr == "" {
		lastErr = "小米互联后台服务尚未就绪，请稍后重试"
	}
	return errors.New(lastErr)
}

func (b *mihcBridge) handleEventLine(line []byte) {
	var ev map[string]json.RawMessage
	if err := json.Unmarshal(line, &ev); err != nil {
		return
	}
	for name, raw := range ev {
		switch name {
		case "AccountUpdated":
			b.applyAccountEvent(raw)
		case "DevicesUpdated":
			b.applyDevicesEvent(raw)
		case "TransferUpdated":
			b.applyTransferEvent(raw)
		case "ReceiveOffer":
			b.applyReceiveOfferEvent(raw)
		case "QrReady":
			b.applyQrReady(raw)
		case "QrStatus":
			var s string
			if json.Unmarshal(raw, &s) == nil {
				b.mu.Lock()
				b.qrStatus = s
				b.qrActive = true
				if strings.Contains(s, "过期") || strings.Contains(s, "失效") || strings.Contains(s, "失败") || strings.Contains(s, "取消") {
					b.qrActive = false
					b.qrImage = ""
				}
				b.mu.Unlock()
			}
		case "SessionState":
			var s string
			if json.Unmarshal(raw, &s) == nil {
				b.mu.Lock()
				b.session = s
				b.mu.Unlock()
			}
		case "MirrorStateChanged":
			var m struct {
				Active         bool    `json:"active"`
				DeviceName     *string `json:"device_name"`
				DeviceInstance *string `json:"device_instance"`
				Connecting     bool    `json:"connecting"`
			}
			if json.Unmarshal(raw, &m) == nil {
				b.mu.Lock()
				b.mirrorActive = m.Active
				b.mirrorConnecting = m.Connecting
				dev := ""
				if m.DeviceInstance != nil {
					dev = strings.TrimSpace(*m.DeviceInstance)
				}
				if dev == "" && m.DeviceName != nil {
					dev = strings.TrimSpace(*m.DeviceName)
				}
				if dev != "" {
					b.mirrorDevice = dev
				}
				if m.Active || m.Connecting {
					b.mirrorError = ""
				}
				if !m.Active && !m.Connecting {
					b.mirrorDevice = ""
				}
				b.mu.Unlock()
			}
		case "MirrorUnavailable":
			var s string
			if json.Unmarshal(raw, &s) == nil {
				b.mu.Lock()
				b.mirrorError = s
				b.mirrorActive = false
				b.mirrorConnecting = false
				b.mu.Unlock()
			}
		case "ConfigUpdated":
			b.applyConfigEvent(raw)
		case "Log":
			var s string
			if json.Unmarshal(raw, &s) == nil {
				s = strings.TrimSpace(s)
				if s != "" {
					if len([]rune(s)) > 240 {
						s = string([]rune(s)[:240]) + "…"
					}
					b.mu.Lock()
					b.logs = append(b.logs, s)
					if len(b.logs) > mihcLogTailLimit {
						b.logs = b.logs[len(b.logs)-mihcLogTailLimit:]
					}
					b.mu.Unlock()
				}
			}
		}
	}
}

// SetDesired 记录光埠快传自己的设备名称与接收目录；用户改设置后立即同步给已连接的内置引擎。
func (b *mihcBridge) SetDesired(name, recvDir string) {
	name = strings.TrimSpace(name)
	recvDir = strings.TrimSpace(recvDir)
	b.cfgMu.Lock()
	changed := b.desiredName != name || b.desiredRecvDir != recvDir
	if changed {
		b.desiredName = name
		b.desiredRecvDir = recvDir
	}
	b.cfgMu.Unlock()
	if changed {
		go b.syncMiHCConfig()
	}
}

func (b *mihcBridge) applyConfigEvent(raw json.RawMessage) {
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil || cfg == nil {
		return
	}
	// 保存引擎回发的完整配置作为后续 UpdateConfig 的合并基线；不在这里再触发同步，
	// 避免引擎规范化路径（如末尾斜杠）后回包又触发再次同步的死循环。
	b.cfgMu.Lock()
	b.rawConfig = cfg
	b.cfgMu.Unlock()
}

func mihcConfigFile() string {
	if p := strings.TrimSpace(os.Getenv("LUMFERRY_MIHC_CONFIG")); p != "" {
		return p
	}
	if appdata := strings.TrimSpace(os.Getenv("APPDATA")); appdata != "" {
		return filepath.Join(appdata, "aurum807", "mi-hyperconnect-lite", "config", "config.json")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.TempDir()
	}
	return filepath.Join(home, ".config", "aurum807", "mi-hyperconnect-lite", "config", "config.json")
}

// readMiHCConfigFile 读取上游已保存的完整配置作为合并基线（可能不存在或为空，此时发送部分字段，
// 由上游 AppConfig 的 serde(default) 补齐默认值，不覆盖用户此前保存的其它设置）。
func readMiHCConfigFile() map[string]any {
	data, err := os.ReadFile(mihcConfigFile())
	if err != nil {
		return nil
	}
	var cfg map[string]any
	if json.Unmarshal(data, &cfg) != nil || cfg == nil {
		return nil
	}
	return cfg
}

func mihcConfigValEqual(a, b any) bool {
	switch want := b.(type) {
	case bool:
		cur, ok := a.(bool)
		return ok && cur == want
	case string:
		cur, ok := a.(string)
		return ok && cur == want
	}
	return false
}

// syncMiHCConfig 把光埠快传的设备名称、接收目录和安全开关通过 UpdateConfig 写进内置协议引擎：
//   - 设备名称/接收目录沿用光埠快传设置，不再出现第二套设置界面；
//   - auto_start=false：绝不注册独立开机自启（同时清理旧版 HKCU Run 项）；
//   - show_tray_icon/show_transfer_popup/show_clipboard_popup/show_shell_menu/auto_open_folder_on_receive=false：
//     不产生独立托盘、弹窗、右键菜单或自动打开的资源管理器，所有交互只留在光埠快传界面内。
func (b *mihcBridge) syncMiHCConfig() {
	b.mu.Lock()
	connected := b.connected && b.conn != nil
	b.mu.Unlock()
	if !connected {
		return
	}
	b.cfgSendMu.Lock()
	defer b.cfgSendMu.Unlock()
	b.cfgMu.Lock()
	raw := b.rawConfig
	name := b.desiredName
	dir := b.desiredRecvDir
	b.cfgMu.Unlock()
	base := raw
	if base == nil {
		// 上游初始事件快照不含 ConfigUpdated；首次连接或首次同步以磁盘配置为基线（没有则发部分字段）。
		base = readMiHCConfigFile()
	}
	next := make(map[string]any, len(base)+10)
	for k, v := range base {
		next[k] = v
	}
	if dir != "" {
		next["receive_dir"] = dir
	}
	if name != "" {
		next["device_name"] = name
	}
	for k, v := range map[string]any{
		"auto_start":                  false,
		"auto_accept_incoming":        false,
		"show_tray_icon":              false,
		"setup_completed":             true,
		"show_transfer_popup":         false,
		"show_clipboard_popup":        false,
		"auto_open_folder_on_receive": false,
		"show_shell_menu":             false,
	} {
		next[k] = v
	}
	if raw != nil {
		changed := false
		for k, want := range next {
			if !mihcConfigValEqual(raw[k], want) {
				changed = true
				break
			}
		}
		if !changed {
			return
		}
	}
	if err := b.writeCmd(map[string]any{"UpdateConfig": next}); err != nil {
		// 写入失败时丢弃旧基线，下次连接/设置变更时会重新按磁盘配置构建并下发。
		b.cfgMu.Lock()
		b.rawConfig = nil
		b.cfgMu.Unlock()
	}
}

func (b *mihcBridge) applyAccountEvent(raw json.RawMessage) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		b.mu.Lock()
		b.loggedIn = false
		b.account = ""
		b.mu.Unlock()
		return
	}
	var rec struct {
		Label string `json:"label"`
	}
	_ = json.Unmarshal(raw, &rec)
	label := strings.TrimSpace(rec.Label)
	if label == "" {
		label = "小米账号"
	}
	b.mu.Lock()
	b.loggedIn = true
	b.account = label
	b.qrActive = false
	b.qrStatus = ""
	b.qrImage = ""
	b.mu.Unlock()
}

// 小米澎湃互联（Lyra）设备类型与上游 mi-hyperconnect-lite 的判定保持一致：
// 1=手机，2=平板，3=电视，4=PC，21=其他 PC；0 及其他未知值再按设备名称兜底。
func mihcDeviceKind(deviceType int, name string) string {
	switch deviceType {
	case 1:
		return "phone"
	case 2:
		return "tablet"
	case 3:
		return "tv"
	case 4, 21:
		return "computer"
	}
	text := strings.ToLower(strings.TrimSpace(name))
	if text == "" {
		return "device"
	}
	if strings.Contains(text, "tv") || strings.Contains(text, "电视") || strings.Contains(text, "盒子") ||
		strings.Contains(text, "projector") || strings.Contains(text, "投影") {
		return "tv"
	}
	for _, kw := range []string{"pc", "windows", "linux", "laptop", "notebook", "desktop", "workstation",
		"book", "电脑", "笔记本", "台式", "工作站"} {
		if strings.Contains(text, kw) {
			return "computer"
		}
	}
	for _, kw := range []string{"pad", "tab", "平板", "matepad", "mediapad"} {
		if strings.Contains(text, kw) {
			return "tablet"
		}
	}
	if strings.Contains(text, "xiaomi") || strings.Contains(text, "redmi") || strings.Contains(text, "mi ") ||
		strings.Contains(text, "小米") || strings.Contains(text, "红米") {
		return "phone"
	}
	return "device"
}

func (b *mihcBridge) applyDevicesEvent(raw json.RawMessage) {
	var raws []json.RawMessage
	if err := json.Unmarshal(raw, &raws); err != nil {
		return
	}
	type parsed struct {
		IP         string `json:"ip"`
		Port       int    `json:"port"`
		Name       string `json:"name"`
		DeviceType int    `json:"device_type"`
		Instance   string `json:"instance"`
	}
	devs := make([]mihcDevice, 0, len(raws))
	rawMap := make(map[string]json.RawMessage, len(raws))
	for _, r := range raws {
		var p parsed
		if err := json.Unmarshal(r, &p); err != nil {
			continue
		}
		name := strings.TrimSpace(p.Name)
		if name == "" {
			name = p.IP
		}
		id := strings.TrimSpace(p.Instance)
		if id == "" {
			id = fmt.Sprintf("%s:%d", p.IP, p.Port)
		}
		if id == "" || p.IP == "" {
			continue
		}
		if _, dup := rawMap[id]; dup {
			continue
		}
		devs = append(devs, mihcDevice{
			ID: id, Name: name, IP: p.IP, Port: p.Port,
			DeviceType: p.DeviceType, Kind: mihcDeviceKind(p.DeviceType, name),
		})
		rawMap[id] = append(json.RawMessage(nil), r...)
	}
	sort.SliceStable(devs, func(i, j int) bool {
		if devs[i].Name != devs[j].Name {
			return devs[i].Name < devs[j].Name
		}
		return devs[i].ID < devs[j].ID
	})
	b.mu.Lock()
	b.devices = devs
	b.rawDevices = rawMap
	b.mu.Unlock()
}

func (b *mihcBridge) applyTransferEvent(raw json.RawMessage) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		b.mu.Lock()
		b.transfer = nil
		b.mu.Unlock()
		return
	}
	var snap mihcTransfer
	if err := json.Unmarshal(raw, &snap); err != nil {
		return
	}
	// 用户拒绝或确认超时不是“接收失败”：引擎会把它作为失败事件上报，这里直接清空传输快照，不弹错误提示。
	if snap.Done && snap.Failed && strings.HasPrefix(snap.Direction, "来自 ") {
		low := strings.ToLower(snap.Status)
		if strings.Contains(low, "declined by user") || strings.Contains(low, "timed out") {
			b.mu.Lock()
			b.transfer = nil
			b.mu.Unlock()
			return
		}
	}
	b.mu.Lock()
	b.transfer = &snap
	b.mu.Unlock()
}

func (b *mihcBridge) pruneOffersLocked(now time.Time) {
	if len(b.offers) == 0 {
		return
	}
	keep := b.offers[:0]
	nowMs := now.UnixMilli()
	for _, o := range b.offers {
		if o.ExpiresAt > nowMs {
			keep = append(keep, o)
		}
	}
	b.offers = keep
}

func (b *mihcBridge) applyReceiveOfferEvent(raw json.RawMessage) {
	var ev struct {
		ID       string `json:"id"`
		PeerName string `json:"peer_name"`
		Files    []struct {
			Name string `json:"name"`
			Size uint64 `json:"size"`
		} `json:"files"`
	}
	if err := json.Unmarshal(raw, &ev); err != nil {
		return
	}
	id := strings.TrimSpace(ev.ID)
	if id == "" || len(ev.Files) == 0 || len(ev.Files) > 500 {
		return
	}
	now := time.Now()
	offer := mihcReceiveOffer{
		ID:        id,
		PeerName:  strings.TrimSpace(ev.PeerName),
		Files:     make([]mihcOfferFile, 0, len(ev.Files)),
		Count:     len(ev.Files),
		ExpiresAt: now.Add(mihcReceiveOfferTTL).UnixMilli(),
	}
	if offer.PeerName == "" {
		offer.PeerName = "小米设备"
	}
	for _, f := range ev.Files {
		offer.Total += f.Size
		if len(offer.Files) < 60 {
			offer.Files = append(offer.Files, mihcOfferFile{Name: strings.TrimSpace(f.Name), Size: f.Size})
		}
	}
	b.mu.Lock()
	b.pruneOffersLocked(now)
	dup := false
	for _, o := range b.offers {
		if o.ID == offer.ID {
			dup = true
			break
		}
	}
	if !dup {
		if len(b.offers) >= mihcReceiveOfferMax {
			b.offers = b.offers[len(b.offers)-mihcReceiveOfferMax+1:]
		}
		b.offers = append(b.offers, offer)
		line := fmt.Sprintf("小米互联：收到来自 %s 的 %d 个文件传输请求，等待本机确认", offer.PeerName, offer.Count)
		b.logs = append(b.logs, line)
		if len(b.logs) > mihcLogTailLimit {
			b.logs = b.logs[len(b.logs)-mihcLogTailLimit:]
		}
	}
	b.mu.Unlock()
}

// AnswerReceiveOffer 把光埠快传自有确认弹窗的选择（接收/拒绝）回传给裁剪引擎。
func (b *mihcBridge) AnswerReceiveOffer(id string, accept bool) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("缺少接收确认请求标识")
	}
	if !miHCPluginEnabled() {
		return errMiHCPluginOff
	}
	if err := b.ready(4 * time.Second); err != nil {
		return err
	}
	if err := b.writeCmd(map[string]any{
		"RespondReceiveOffer": map[string]any{"id": id, "accept": accept},
	}); err != nil {
		return fmt.Errorf("回传接收确认结果失败：%w", err)
	}
	b.mu.Lock()
	b.pruneOffersLocked(time.Now())
	keep := b.offers[:0]
	for _, o := range b.offers {
		if o.ID != id {
			keep = append(keep, o)
		}
	}
	b.offers = keep
	b.mu.Unlock()
	return nil
}

// replaceStaleExtractedEngine 停止旧版由光埠快传释放的引擎并清理旧释放目录；
// 若旧进程未响应 Shutdown，则保留旧目录让下一轮继续重试，不会误启动旧引擎。
func (b *mihcBridge) replaceStaleExtractedEngine() {
	if b.ownsExtractedEngine() {
		_ = b.mihcSendShutdownDirect()
		waitUntil(1500*time.Millisecond, 60*time.Millisecond, func() bool {
			return !mihcEndpointExists()
		})
		if mihcEndpointExists() {
			// 仍占用端口时不要强行删除或拉起新进程，稍后重试。
			return
		}
	}
	waitUntil(2400*time.Millisecond, 150*time.Millisecond, func() bool {
		mihcRemoveExtracted()
		return !mihcStaleExtracted()
	})
}
func (b *mihcBridge) applyQrReady(raw json.RawMessage) {
	var q struct {
		PngBytes []int `json:"png_bytes"`
	}
	if err := json.Unmarshal(raw, &q); err != nil || len(q.PngBytes) < 32 {
		return
	}
	if len(q.PngBytes) > 4<<20 {
		return
	}
	png := make([]byte, 0, len(q.PngBytes))
	for _, n := range q.PngBytes {
		if n < 0 || n > 255 {
			return
		}
		png = append(png, byte(n))
	}
	img := "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
	b.mu.Lock()
	b.qrActive = true
	b.qrImage = img
	if strings.TrimSpace(b.qrStatus) == "" {
		b.qrStatus = "请使用小米手机 / 平板扫码并确认登录"
	}
	b.mu.Unlock()
}

func (b *mihcBridge) Snapshot() map[string]any {
	enabled := miHCPluginEnabled()
	b.mu.Lock()
	defer b.mu.Unlock()
	devs := make([]mihcDevice, len(b.devices))
	copy(devs, b.devices)
	var transfer any
	if b.transfer != nil {
		cp := *b.transfer
		transfer = &cp
	}
	logs := make([]string, len(b.logs))
	copy(logs, b.logs)
	now := time.Now()
	b.pruneOffersLocked(now)
	offers := make([]mihcReceiveOffer, len(b.offers))
	for i, o := range b.offers {
		cp := o
		cp.Files = append([]mihcOfferFile(nil), o.Files...)
		offers[i] = cp
	}
	starting := enabled && b.started && !b.connected && !b.startAt.IsZero() && time.Since(b.startAt) < 12*time.Second
	return map[string]any{
		"bridge":        true,
		"pluginEnabled": enabled,
		"connected":     b.connected,
		"starting":      starting,
		"loggedIn":      b.loggedIn,
		"account":       b.account,
		"devices":       devs,
		"transfer":      transfer,
		"receiveOffers": offers,
		"qr":            map[string]any{"active": b.qrActive, "status": b.qrStatus, "image": b.qrImage},
		"mirror":        map[string]any{"active": b.mirrorActive, "connecting": b.mirrorConnecting, "device": b.mirrorDevice, "error": b.mirrorError},
		"sessionState":  b.session,
		"lastError":     b.lastErr,
		"logs":          logs,
	}
}

// StartQR 让内置后台服务申请一张小米账号登录二维码；二维码 PNG 通过事件回传。
func (b *mihcBridge) StartQR() error {
	if err := b.ready(4 * time.Second); err != nil {
		return err
	}
	b.mu.Lock()
	b.qrActive = true
	b.qrStatus = "正在向小米账号服务申请二维码…"
	b.qrImage = ""
	b.mu.Unlock()
	if err := b.writeCmd("StartQrLogin"); err != nil {
		b.mu.Lock()
		b.qrActive = false
		b.mu.Unlock()
		return err
	}
	return nil
}

func (b *mihcBridge) CancelQR() {
	b.mu.Lock()
	b.qrActive = false
	b.qrStatus = ""
	b.qrImage = ""
	connected := b.connected
	b.mu.Unlock()
	if connected {
		_ = b.writeCmd("CancelQrLogin")
	}
}

func (b *mihcBridge) Logout() error {
	return b.runCmd(3*time.Second, "Logout")
}

func (b *mihcBridge) RefreshDevices() error {
	return b.runCmd(3*time.Second, "RefreshDevices")
}

func (b *mihcBridge) SendFiles(deviceID string, files []string) error {
	if err := b.ready(4 * time.Second); err != nil {
		return err
	}
	raw, err := b.resolveDevice(deviceID)
	if err != nil {
		return err
	}
	clean := make([]string, 0, len(files))
	seen := map[string]bool{}
	for _, f := range files {
		p := strings.TrimSpace(f)
		if p == "" || seen[p] {
			continue
		}
		if _, err := os.Stat(p); err != nil {
			continue
		}
		seen[p] = true
		clean = append(clean, filepath.Clean(p))
		if len(clean) >= 200 {
			break
		}
	}
	if len(clean) == 0 {
		return errors.New("没有可发送的文件")
	}
	return b.writeCmd(map[string]any{"SendFiles": []any{json.RawMessage(raw), clean}})
}

func (b *mihcBridge) StartMirror(deviceID string) error {
	if err := b.ready(4 * time.Second); err != nil {
		return err
	}
	raw, err := b.resolveDevice(deviceID)
	if err != nil {
		return err
	}
	b.mu.Lock()
	b.mirrorError = ""
	b.mirrorConnecting = true
	b.mu.Unlock()
	if err := b.writeCmd(map[string]any{"StartMirror": json.RawMessage(raw)}); err != nil {
		b.mu.Lock()
		b.mirrorConnecting = false
		b.mu.Unlock()
		return err
	}
	return nil
}

// ShutdownIfOwned 退出光埠快传时，关闭由本进程拉起的无界面协议引擎（不影响用户自己启动的实例）。
func mihcShutdownIfOwned(timeout time.Duration) {
	b := mihcBridgeState
	if !b.ownsExtractedEngine() {
		return
	}
	b.mu.Lock()
	conn := b.conn
	b.mu.Unlock()
	if conn == nil {
		_ = b.mihcSendShutdownDirect()
		return
	}
	_ = b.writeCmd("Shutdown")
	waitUntil(timeout, 40*time.Millisecond, func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.conn == nil
	})
}
