// SPDX-License-Identifier: GPL-3.0-only
//
// mirror.go: 「投屏」——把安卓 / 鸿蒙 4.0 手机画面实时投到电脑上，并反向注入
// 鼠标、滚轮、按键、文字与剪贴板；支持拖拽文件到画面直接传到手机。
//
// 组成（全部在本项目内自研实现，不调用 scrcpy.exe，也不依赖 FFmpeg）：
//   - 内嵌 Google platform-tools 的 adb.exe 与 Genymobile scrcpy v3.1 的设备端
//     scrcpy-server.jar（首次使用时释放到 %LOCALAPPDATA%\Lumferry\tools\）；
//   - 用 Go 写 scrcpy 客户端协议：adb forward → 视频 socket（dummy 字节 + 设备名
//   - 12 字节 codec 头 + [pts/flags/size + 载荷] 帧流）与控制 socket（触摸 /
//     滚轮 / 按键 / 文本 / 剪贴板消息编码，设备端剪贴板消息解码）；
//   - 自写的最小 WebSocket 服务（ws.go）：把 H.264 Annex-B 帧以二进制推给界面，
//     界面用 WebView2 自带的 WebCodecs 硬解，不落盘、不转码；
//   - h264.go 解析 SPS 得到分辨率与 codec 串，旋转屏幕时自动跟随新尺寸。
//
// 鸿蒙 6/7（NEXT）没有 ADB，本模块不支持其投屏（界面里有明确提示），文件互传仍走
// 华为分享 / LocalSend / 网页互传通道。
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	scrcpyProtoVersion = "3.1"
	mirrorIdleGrace    = 1500 * time.Millisecond
	mirrorMaxClipItems = 40
	mirrorMaxClipBytes = 250 * 1024
	mirrorMaxFrameSize = 8 << 20

	// scrcpy 视频流里的 codec id："h264" 的大端 32 位值
	scrcpyCodecH264 = 0x68323634
	// scrcpy 音频流里的 raw（PCM s16le 48kHz 双声道）codec id："raw" 的大端 32 位值
	scrcpyCodecRaw = 0x00726177

	mirrorAudioRate     = 48000
	mirrorAudioChannels = 2
)

// ---------------------------------------------------------------------------
// 数据模型

type mirrorOptions struct {
	MaxSize    int  `json:"maxSize"`
	NativeSize bool `json:"nativeSize"`
	FPS        int  `json:"fps"`
	BitRate    int  `json:"bitRate"`
	Audio      bool `json:"audio"`
}

func normalizeMirrorOptions(o mirrorOptions) mirrorOptions {
	if o.NativeSize {
		// 原生分辨率：scrcpy 里 max_size=0 表示不限制
		o.MaxSize = 0
	} else {
		if o.MaxSize <= 0 {
			o.MaxSize = 1080
		}
		if o.MaxSize < 480 {
			o.MaxSize = 480
		}
		if o.MaxSize > 2560 {
			o.MaxSize = 2560
		}
		o.MaxSize = o.MaxSize / 8 * 8
	}
	if o.FPS <= 0 {
		o.FPS = 60
	}
	if o.FPS < 10 {
		o.FPS = 10
	}
	if o.FPS > 144 {
		o.FPS = 144
	}
	if o.BitRate <= 0 {
		o.BitRate = 8_000_000
	}
	if o.BitRate < 1_000_000 {
		o.BitRate = 1_000_000
	}
	if o.BitRate > 80_000_000 {
		o.BitRate = 80_000_000
	}
	return o
}

type mirrorDevice struct {
	Serial string `json:"serial"`
	State  string `json:"state"` // device / unauthorized / offline / ...
	Model  string `json:"model"`
	Name   string `json:"name"`
	OS     string `json:"os"`
	Kind   string `json:"kind"` // wifi / usb
	Note   string `json:"note,omitempty"`
}

type clipItem struct {
	ID   int64  `json:"id"`
	Text string `json:"text"`
	Src  string `json:"src"` // phone / pc
	Time int64  `json:"time"`
}

type wsOut struct {
	op   byte // 1 文本 / 2 二进制
	data []byte
}

// ---------------------------------------------------------------------------
// WebSocket 对端（每个打开投屏视图的页面一条）

type wsPeer struct {
	c         *wsConn
	out       chan wsOut
	done      chan struct{}
	closeOnce sync.Once
	dropped   atomic.Int64
}

func (p *wsPeer) send(op byte, data []byte) bool {
	select {
	case <-p.done:
		return false
	default:
	}
	select {
	case p.out <- wsOut{op: op, data: data}:
		return true
	default:
		p.dropped.Add(1)
		return false
	}
}

func (p *wsPeer) sendText(s string) bool { return p.send(1, []byte(s)) }

func (p *wsPeer) writeLoop() {
	for {
		select {
		case <-p.done:
			return
		case out := <-p.out:
			var err error
			if out.op == 1 {
				err = p.c.writeText(string(out.data))
			} else {
				err = p.c.writeBinary(out.data)
			}
			if err != nil {
				// 写失败：关连接让读循环退出
				p.c.close()
				return
			}
		}
	}
}

func (p *wsPeer) close() {
	p.closeOnce.Do(func() {
		close(p.done)
		p.c.close()
	})
}

// ---------------------------------------------------------------------------
// 环形日志（保留子进程最后 ~3KB 输出，出错时作为提示）

type ringLog struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func (l *ringLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.max <= 0 {
		l.max = 3072
	}
	l.buf = append(l.buf, p...)
	if len(l.buf) > l.max {
		l.buf = append([]byte(nil), l.buf[len(l.buf)-l.max:]...)
	}
	return len(p), nil
}

func (l *ringLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return string(l.buf)
}

func lastMeaningfulLine(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r", "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		t := strings.TrimSpace(lines[i])
		if t == "" || strings.HasPrefix(t, "---------") {
			continue
		}
		if r := []rune(t); len(r) > 160 {
			t = string(r[:160]) + "…"
		}
		return t
	}
	return ""
}

// ---------------------------------------------------------------------------
// 管理器

type mirrorManager struct {
	app *uiApp

	mu         sync.Mutex
	sess       *mirrorSession
	lastErr    string
	lastSerial string

	// 设备列表
	devMu      sync.Mutex
	devBusy    bool
	devices    []mirrorDevice
	devErr     string
	devUpdated int64

	// WebSocket 对端
	wsMu     sync.Mutex
	peers    map[*wsPeer]struct{}
	grace    *time.Timer
	pollStop chan struct{}
	watchOn  bool

	// 剪贴板历史
	clipMu   sync.Mutex
	clips    []clipItem
	clipSeq  int64
	lastPC   string
	seenSeq  uint32
	clipStop chan struct{}

	// adb server 生命周期
	adbMu          sync.Mutex
	adbServerKnown bool
	adbStarted     bool

	// 双端应用协同（手机客户端 /ws/app + UDP 发现 + 配对信任设备）
	appCollab *appCollabServer
	pairs     *appPairStore
	// 网址链接互传历史（电脑 ⇄ 手机 App）
	links *linkStore
	// 电脑 → 已配对手机 App 的文件发送任务（手机不在线时先发 UDP 邀请，再经 /ws/transfer 送达）
	fileJobsMu sync.Mutex
	fileJobs   map[string]*appFileJob
}

func newMirrorManager(a *uiApp) *mirrorManager {
	m := &mirrorManager{app: a, peers: map[*wsPeer]struct{}{}, devices: []mirrorDevice{}, links: newLinkStore()}
	pairPath := ""
	if a != nil {
		pairPath = appPairStorePath()
	}
	m.pairs = newAppPairStore(pairPath, func() { m.publish() })
	if a != nil {
		m.appCollab = newAppCollabServer(m)
	}
	return m
}

// startAppCollab 在正式启动界面服务后开启局域网发现与 /ws/app，接受手机客户端连入。
func (m *mirrorManager) startAppCollab() {
	if m == nil || m.appCollab == nil {
		return
	}
	if err := m.appCollab.start(); err != nil {
		m.setLastError(err.Error())
	}
}

func (m *mirrorManager) current() *mirrorSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sess
}

// info 给 /api/state 与 SSE "mirror" 事件用的快照。
func (m *mirrorManager) info() map[string]any {
	m.mu.Lock()
	s, lastErr, lastSerial := m.sess, m.lastErr, m.lastSerial
	m.mu.Unlock()
	out := map[string]any{
		"state":      "idle",
		"serial":     "",
		"name":       "",
		"w":          0,
		"h":          0,
		"codec":      "",
		"err":        "",
		"lastError":  lastErr,
		"lastSerial": lastSerial,
	}
	if s != nil {
		out = s.info()
		out["lastError"] = lastErr
		out["lastSerial"] = lastSerial
	}
	if m.appCollab != nil {
		out["appCollab"] = m.appCollab.info()
	}
	m.devMu.Lock()
	out["devices"] = append([]mirrorDevice{}, m.devices...)
	out["devError"] = m.devErr
	out["devBusy"] = m.devBusy
	out["devUpdated"] = m.devUpdated
	m.devMu.Unlock()
	if m.app != nil && m.app.mdns != nil {
		out["adbDiscovery"] = m.app.mdns.adbEndpoints()
	} else {
		out["adbDiscovery"] = []adbMDNSEndpoint{}
	}
	m.wsMu.Lock()
	out["peers"] = len(m.peers)
	m.wsMu.Unlock()
	return out
}

func (m *mirrorManager) publish() {
	if m.app != nil && m.app.hub != nil {
		m.app.hub.publish("mirror", m.info())
	}
}

func (m *mirrorManager) setLastError(msg string) {
	m.mu.Lock()
	m.lastErr = msg
	m.mu.Unlock()
	m.publish()
}

// ---- WebSocket 对端管理 ----

func (m *mirrorManager) addPeer(p *wsPeer) {
	m.wsMu.Lock()
	m.peers[p] = struct{}{}
	if m.grace != nil {
		m.grace.Stop()
		m.grace = nil
	}
	needWatch := !m.watchOn
	if needWatch {
		m.watchOn = true
		m.pollStop = make(chan struct{})
		stop := m.pollStop
		go m.devicePollLoop(stop)
	}
	m.wsMu.Unlock()
	if needWatch {
		m.startClipWatch()
	}
	m.refreshDevices()
}

func (m *mirrorManager) removePeer(p *wsPeer) {
	m.wsMu.Lock()
	delete(m.peers, p)
	n := len(m.peers)
	if n == 0 {
		if m.grace == nil {
			m.grace = time.AfterFunc(mirrorIdleGrace, m.onNoPeers)
		}
		if m.watchOn {
			m.watchOn = false
			close(m.pollStop)
		}
	}
	m.wsMu.Unlock()
	if n == 0 {
		m.stopClipWatch()
	}
}

// onNoPeers：界面离开投屏视图（WS 全断开）后，稍等片刻自动结束投屏会话，省资源。
func (m *mirrorManager) onNoPeers() {
	m.wsMu.Lock()
	empty := len(m.peers) == 0
	m.grace = nil
	m.wsMu.Unlock()
	if !empty {
		return
	}
	if s := m.current(); s != nil && s.app == nil {
		s.finish("界面已离开投屏，已自动断开")
	}
}

// devicePollLoop：投屏视图打开期间低频（5 秒）看一眼设备，没有会话时才查 adb。
func (m *mirrorManager) devicePollLoop(stop chan struct{}) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-m.app.ctx.Done():
			return
		case <-t.C:
			if m.current() == nil {
				m.refreshDevices()
			}
		}
	}
}

func (m *mirrorManager) broadcastText(s string) {
	data := []byte(s)
	m.wsMu.Lock()
	peers := make([]*wsPeer, 0, len(m.peers))
	for p := range m.peers {
		peers = append(peers, p)
	}
	m.wsMu.Unlock()
	for _, p := range peers {
		p.send(1, data)
	}
}

func (m *mirrorManager) broadcastFrame(flags byte, ptsMs uint32, payload []byte) {
	buf := make([]byte, 5+len(payload))
	buf[0] = flags
	binary.BigEndian.PutUint32(buf[1:5], ptsMs)
	copy(buf[5:], payload)
	m.wsMu.Lock()
	peers := make([]*wsPeer, 0, len(m.peers))
	for p := range m.peers {
		peers = append(peers, p)
	}
	m.wsMu.Unlock()
	for _, p := range peers {
		// 二进制帧不丢：队列满说明这一路页面已经堵住，断开由页面重连
		select {
		case <-p.done:
		default:
			select {
			case p.out <- wsOut{op: 2, data: buf}:
			default:
				p.dropped.Add(1)
			}
		}
	}
}

// ---------------------------------------------------------------------------
// adb 调用

// adbPath 返回 adb 可执行文件路径。环境变量 LINKBEAM_ADB 仅供开发自测时
// 指向桩程序，正常使用不会设置。
func (m *mirrorManager) adbPath() (string, error) {
	if p := strings.TrimSpace(os.Getenv("LINKBEAM_ADB")); p != "" {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	t, err := ensureMirrorTools()
	if err != nil {
		return "", fmt.Errorf("释放投屏组件失败：%v", err)
	}
	return t.adb, nil
}

// noteAdbStart：第一次调 adb 前先看 5037 端口有没有被别的 adb server 占着，
// 没有就记下“server 由本次启动”，退出时好顺手关掉。
func (m *mirrorManager) noteAdbStart() {
	m.adbMu.Lock()
	if m.adbServerKnown {
		m.adbMu.Unlock()
		return
	}
	m.adbServerKnown = true
	m.adbMu.Unlock()
	if c, err := net.DialTimeout("tcp", "127.0.0.1:5037", 150*time.Millisecond); err == nil {
		_ = c.Close()
		return
	}
	m.adbMu.Lock()
	m.adbStarted = true
	m.adbMu.Unlock()
}

// adbCombined 跑一条 adb 命令（隐藏窗口），返回合并的 stdout+stderr 文本。
func (m *mirrorManager) adbCombined(timeout time.Duration, args ...string) (string, error) {
	adb, err := m.adbPath()
	if err != nil {
		return "", err
	}
	m.noteAdbStart()
	ctx, cancel := context.WithTimeout(m.app.ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, adb, args...)
	hideCmdWindow(cmd)
	var buf limitedBuffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	runErr := cmd.Run()
	out := strings.TrimSpace(buf.String())
	if ctx.Err() == context.DeadlineExceeded {
		if out != "" {
			out += "\n"
		}
		return out, fmt.Errorf("adb 命令超时（%s）", timeout)
	}
	return out, runErr
}

func (m *mirrorManager) adbSerial(timeout time.Duration, serial string, args ...string) (string, error) {
	full := append([]string{"-s", serial}, args...)
	return m.adbCombined(timeout, full...)
}

type limitedBuffer struct {
	buf bytes.Buffer
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len() < 64<<10 {
		rest := 64<<10 - b.buf.Len()
		if len(p) > rest {
			b.buf.Write(p[:rest])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string { return b.buf.String() }

func adbErrText(out string, err error) string {
	line := lastMeaningfulLine(out)
	if line == "" && err != nil {
		line = err.Error()
	}
	if strings.Contains(strings.ToLower(out), "not found") || strings.Contains(out, "no devices") {
		if line == "" {
			line = "未找到设备"
		}
	}
	return line
}

// validSerial 校验 adb 设备序列号 / 无线地址，避免被当成 adb 选项。
func validSerial(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for i, r := range s {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
			r == '.' || r == ':' || r == '_' || r == '-'
		if !ok {
			return false
		}
		if i == 0 && r == '-' {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// 设备发现

func (m *mirrorManager) refreshDevices() {
	m.devMu.Lock()
	if m.devBusy {
		m.devMu.Unlock()
		return
	}
	m.devBusy = true
	m.devMu.Unlock()
	go func() {
		list, errMsg := m.listDevices()
		m.devMu.Lock()
		m.devBusy = false
		m.devUpdated = time.Now().UnixMilli()
		if errMsg != "" {
			m.devErr = errMsg
			if list == nil {
				list = m.devices
			}
		} else {
			m.devErr = ""
		}
		if list != nil {
			m.devices = list
		}
		m.devMu.Unlock()
		m.publish()
	}()
}

var ipv4Re = regexp.MustCompile(`\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}`)

// parseAdbDevices 解析 `adb devices -l` 的输出。
func parseAdbDevices(out string) []mirrorDevice {
	var list []mirrorDevice
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "*") || strings.HasPrefix(line, "List of devices") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		serial, state := fields[0], fields[1]
		switch state {
		case "device", "unauthorized", "offline", "authorizing", "connecting", "recovery", "sideload", "bootloader", "no":
		default:
			continue
		}
		d := mirrorDevice{Serial: serial, State: state, Kind: "usb"}
		if strings.Contains(serial, ":") {
			d.Kind = "wifi"
		}
		for _, f := range fields[2:] {
			if strings.HasPrefix(f, "model:") {
				d.Model = strings.ReplaceAll(strings.TrimPrefix(f, "model:"), "_", " ")
			}
		}
		if d.Model != "" {
			d.Name = d.Model
		} else {
			d.Name = serial
		}
		switch state {
		case "unauthorized":
			d.Note = "请在手机上勾选「一律允许使用这台计算机进行调试」并点「允许」"
		case "offline", "connecting", "authorizing":
			d.Note = "设备离线：请重新插拔数据线，或在手机上重新确认调试授权"
		case "no":
			d.Note = "Windows 未装好该设备的 USB 驱动（通常是驱动缺失）"
		}
		list = append(list, d)
	}
	return list
}

// buildMirrorOS 拼一个简短的系统说明（鸿蒙 4.0 底层仍是 Android，所以一起显示）。
func buildMirrorOS(harmony, emui, androidRel string) string {
	harmony = strings.TrimSpace(harmony)
	emui = strings.TrimSpace(emui)
	androidRel = strings.TrimSpace(androidRel)
	switch {
	case harmony != "" && androidRel != "":
		return "鸿蒙 " + harmony + " · Android " + androidRel
	case harmony != "":
		return "鸿蒙 " + harmony
	case emui != "" && androidRel != "":
		return "HarmonyOS/EMUI · Android " + androidRel
	case androidRel != "":
		return "Android " + androidRel
	}
	return ""
}

func parsePropsOut(out string) (model, harmony, emui, androidRel string) {
	out = strings.ReplaceAll(out, "\r\n", "\n")
	lines := strings.Split(strings.ReplaceAll(out, "\r", "\n"), "\n")
	get := func(i int) string {
		if i < len(lines) {
			return strings.TrimSpace(lines[i])
		}
		return ""
	}
	return get(0), get(4), get(5), get(2)
}

func (m *mirrorManager) listDevices() ([]mirrorDevice, string) {
	out, err := m.adbCombined(10*time.Second, "devices", "-l")
	if err != nil && len(parseAdbDevices(out)) == 0 {
		return nil, "无法启动 adb：" + adbErrText(out, err)
	}
	list := parseAdbDevices(out)
	for i := range list {
		d := &list[i]
		if d.State != "device" {
			continue
		}
		ser := d.Serial
		// 并行查属性太吵，这里只对刚插入的设备串行查；单台 ~150ms
		props, err := m.adbSerial(4*time.Second, ser, "shell",
			"getprop ro.product.model; getprop ro.product.manufacturer; getprop ro.build.version.release; getprop ro.build.version.sdk; getprop hw_sc.build.platform.version; getprop ro.build.version.emui")
		if err == nil {
			model, harmony, emui, rel := parsePropsOut(props)
			if model != "" {
				d.Model = model
				d.Name = model
			}
			d.OS = buildMirrorOS(harmony, emui, rel)
		}
	}
	sort.SliceStable(list, func(i, j int) bool {
		// 可用设备排前面，其次无线设备
		ri, rj := deviceRank(list[i]), deviceRank(list[j])
		if ri != rj {
			return ri < rj
		}
		return list[i].Serial < list[j].Serial
	})
	return list, ""
}

func deviceRank(d mirrorDevice) int {
	if d.State == "device" {
		if d.Kind == "wifi" {
			return 1
		}
		return 0
	}
	return 2
}

// ---------------------------------------------------------------------------
// 会话：一条投屏连接

type mirrorSession struct {
	m      *mirrorManager
	serial string
	scid   string
	port   int
	opts   mirrorOptions

	mu         sync.Mutex
	state      string // connecting / streaming / stopped
	name       string
	w, h       int
	codec      string
	err        string
	frames     int64
	bytesIn    int64
	since      time.Time
	audioState string // off / pending / on / unsupported
	vidCfg     []byte // 最近一次 SPS/PPS 配置帧，供新接入/重连的页面立即重放

	cmd    *exec.Cmd
	logs   ringLog
	video  net.Conn
	audio  net.Conn
	ctrl   net.Conn
	ctrlMu sync.Mutex
	seq    atomic.Int64

	cmdDone chan struct{}
	done    chan struct{}
	once    sync.Once

	// app != nil 表示这是手机端光埠快传 App 主动连入的协同会话（非 adb/scrcpy）
	app *appCollabConn
}

func newMirrorSession(m *mirrorManager, serial string, opts mirrorOptions) *mirrorSession {
	var rb [4]byte
	_, _ = rand.Read(rb[:])
	scid := binary.BigEndian.Uint32(rb[:]) & 0x7FFFFFFE
	if scid == 0 {
		scid = 0x1A2B3C4D
	}
	audioState := "off"
	if opts.Audio {
		audioState = "pending"
	}
	return &mirrorSession{
		m: m, serial: serial, opts: opts,
		scid:       fmt.Sprintf("%08x", scid),
		state:      "connecting",
		audioState: audioState,
		since:      time.Now(),
		cmdDone:    make(chan struct{}),
		done:       make(chan struct{}),
	}
}

func (s *mirrorSession) info() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]any{
		"state":      s.state,
		"serial":     s.serial,
		"name":       s.name,
		"w":          s.w,
		"h":          s.h,
		"codec":      s.codec,
		"audio":      s.audioState,
		"maxSize":    s.opts.MaxSize,
		"nativeSize": s.opts.NativeSize,
		"fps":        s.opts.FPS,
		"bitRate":    s.opts.BitRate,
		"err":        s.err,
		"frames":     s.frames,
		"bytes":      s.bytesIn,
		"since":      s.since.UnixMilli(),
		"wireless":   strings.Contains(s.serial, ":"),
	}
	if s.app != nil {
		out["app"] = true
		out["platform"] = s.app.platform
		out["deviceId"] = s.app.deviceID
		if s.app.e2eeEnabled() {
			out["e2ee"] = true
			out["e2eeAlg"] = appE2EEAlg
			if s.app.sec != nil && s.app.sec.e2ee != nil {
				out["sas"] = s.app.sec.e2ee.sas
			}
		}
		controlReady, controlHint := s.app.controlState()
		out["controlReady"] = controlReady
		if controlHint != "" {
			out["controlHint"] = controlHint
		}
	}
	return out
}

func (s *mirrorSession) isStopped() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state == "stopped"
}

func (s *mirrorSession) setState(st, errMsg string) {
	s.mu.Lock()
	if s.state != "stopped" {
		s.state = st
		if errMsg != "" {
			s.err = errMsg
		}
	}
	s.mu.Unlock()
	s.m.publish()
}

// storeVideoConfig 缓存 H.264 参数集（SPS/PPS，Annex-B）。含 SPS(NAL 7) 时整体替换，
// 只含 PPS(NAL 8) 或其它配置时追加以避免重复。双端 App 协同（appcollab）和 ADB 投屏共用，
// 供 resync 时给新接入/重连的网页立即补发解码配置，避免 WebCodecs 只收到裸 IDR 关键帧报错。
func (s *mirrorSession) storeVideoConfig(payload []byte) bool {
	if len(payload) == 0 {
		return false
	}
	hasSPS := false
	for _, nal := range splitAnnexB(payload) {
		if len(nal) > 0 && nal[0]&0x1F == 7 {
			hasSPS = true
			break
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if hasSPS {
		s.vidCfg = append([]byte(nil), payload...)
		return true
	}
	if len(s.vidCfg) == 0 {
		s.vidCfg = append([]byte(nil), payload...)
	} else if !bytes.Contains(s.vidCfg, payload) {
		s.vidCfg = append(s.vidCfg, payload...)
	}
	return true
}

// setVideoSize 更新分辨率与 codec 串；返回是否有变化。
func (s *mirrorSession) setVideoSize(w, h int, codec string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := s.w != w || s.h != h || s.codec != codec
	s.w, s.h, s.codec = w, h, codec
	return changed
}

func (s *mirrorSession) videoSize() (w, h int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w, s.h
}

// finish 结束会话（幂等）：关连接、杀服务进程、撤端口转发、通知界面。
func (s *mirrorSession) finish(reason string) {
	s.once.Do(func() {
		s.mu.Lock()
		s.state = "stopped"
		if s.err == "" {
			s.err = reason
		}
		video, audio, ctrl, cmd := s.video, s.audio, s.ctrl, s.cmd
		port, app := s.port, s.app
		s.mu.Unlock()
		if app != nil {
			// 先给手机端发一条端到端加密的 end（忽略错误：手机已离线时写入有 6 秒超时），
			// 手机端收到后立即停止共享并进入“已停止”状态，不再自动重连；然后关闭连接。
			if app.sec != nil {
				_ = app.sec.writeText(mustJSON(map[string]any{"t": "end", "reason": reason}))
			}
			app.closeSocket()
		}
		if video != nil {
			_ = video.Close()
		}
		if audio != nil {
			_ = audio.Close()
		}
		if ctrl != nil {
			_ = ctrl.Close()
		}
		if cmd != nil && cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		if port > 0 {
			_, _ = s.m.adbSerial(2500*time.Millisecond, s.serial, "forward", "--remove", "tcp:"+strconv.Itoa(port))
		}
		m := s.m
		finalMsg := s.finalErr()
		m.mu.Lock()
		if m.sess == s {
			m.sess = nil
			if mirrorBenignStop(finalMsg) {
				m.lastErr = ""
			} else {
				m.lastErr = finalMsg
			}
			m.lastSerial = s.serial
		}
		m.mu.Unlock()
		m.broadcastText(mustJSON(map[string]any{"t": "end", "msg": finalMsg, "serial": s.serial, "benign": mirrorBenignStop(finalMsg)}))
		m.publish()
		close(s.done)
	})
}

// mirrorBenignStop 判断会话结束原因是不是“正常收尾”（用户主动断开、切设备、
// 离开界面等），这类原因不应当作错误展示在界面上。
func mirrorBenignStop(reason string) bool {
	if reason == "" || reason == "程序退出" || reason == "已取消" {
		return true
	}
	return strings.HasPrefix(reason, "已断开") || strings.HasPrefix(reason, "界面已离开") || strings.HasPrefix(reason, "已切换") || strings.HasPrefix(reason, "已重新开始")
}

// setCmd / setVideo / setCtrl / setPort 在持有锁时登记资源；若会话已被停止，
// 新登记的资源会立刻释放，避免“刚启动就断开”泄露进程或连接。
func (s *mirrorSession) setCmd(cmd *exec.Cmd) bool {
	s.mu.Lock()
	s.cmd = cmd
	stopped := s.state == "stopped"
	s.mu.Unlock()
	if stopped && cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	return !stopped
}

func (s *mirrorSession) setVideo(c net.Conn) bool {
	s.mu.Lock()
	s.video = c
	stopped := s.state == "stopped"
	s.mu.Unlock()
	if stopped && c != nil {
		_ = c.Close()
	}
	return !stopped
}

func (s *mirrorSession) setAudio(c net.Conn) bool {
	s.mu.Lock()
	s.audio = c
	stopped := s.state == "stopped"
	s.mu.Unlock()
	if stopped && c != nil {
		_ = c.Close()
	}
	return !stopped
}

func (s *mirrorSession) setAudioState(st string) {
	s.mu.Lock()
	s.audioState = st
	s.mu.Unlock()
	s.m.publish()
}

func (s *mirrorSession) setCtrl(c net.Conn) bool {
	s.mu.Lock()
	s.ctrl = c
	stopped := s.state == "stopped"
	s.mu.Unlock()
	if stopped && c != nil {
		_ = c.Close()
	}
	return !stopped
}

func (s *mirrorSession) setPort(p int) bool {
	s.mu.Lock()
	s.port = p
	stopped := s.state == "stopped"
	s.mu.Unlock()
	return !stopped
}

func (s *mirrorSession) finalErr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

func (s *mirrorSession) sendCtrl(b []byte) bool {
	s.mu.Lock()
	ctrl := s.ctrl
	app := s.app
	s.mu.Unlock()
	if app != nil {
		return app.sendScrcpyCtrl(b)
	}
	if ctrl == nil {
		return false
	}
	s.ctrlMu.Lock()
	defer s.ctrlMu.Unlock()
	_ = ctrl.SetWriteDeadline(time.Now().Add(3 * time.Second))
	_, err := ctrl.Write(b)
	return err == nil
}

func (s *mirrorSession) nextSeq() int64 {
	return s.seq.Add(1)
}

func (s *mirrorSession) sendClipboard(text string, paste bool) bool {
	if len(text) > mirrorMaxClipBytes {
		text = text[:mirrorMaxClipBytes]
		for len(text) > 0 && !utf8.ValidString(text) {
			text = text[:len(text)-1]
		}
	}
	return s.sendCtrl(ctrlSetClipboard(s.nextSeq(), paste, text))
}

// run 是会话主流程（在独立 goroutine 里跑）。
func (s *mirrorSession) run() {
	defer func() {
		if r := recover(); r != nil {
			s.finish(fmt.Sprintf("投屏内部错误：%v", r))
		}
	}()
	adb, err := s.m.adbPath()
	if err != nil {
		s.finish(err.Error())
		return
	}
	tools, err := ensureMirrorTools()
	if err != nil {
		s.finish(fmt.Sprintf("释放投屏组件失败：%v", err))
		return
	}

	// 1) 确认设备在线且已授权
	out, err := s.m.adbSerial(8*time.Second, s.serial, "get-state")
	if err != nil || strings.TrimSpace(out) != "device" {
		st := strings.TrimSpace(out)
		msg := "手机尚未授权 USB 调试"
		if strings.Contains(st, "unauthorized") || strings.Contains(out, "unauthorized") {
			msg = "手机还没允许调试：请在手机上点「允许」（勾选「一律允许」）后重试"
		} else if err != nil {
			msg = "手机未连接或已离线：" + adbErrText(out, err)
		}
		s.finish(msg)
		return
	}
	if s.isStopped() {
		return
	}

	// 2) 推送设备端 scrcpy-server
	remoteJar := "/data/local/tmp/scrcpy-server.jar"
	if out, err = s.m.adbSerial(30*time.Second, s.serial, "push", tools.serverJar, remoteJar); err != nil {
		s.finish("推送投屏服务到手机失败：" + adbErrText(out, err))
		return
	}
	if s.isStopped() {
		return
	}

	// 3) 端口转发 tcp:0（系统分配空闲端口）
	out, err = s.m.adbSerial(8*time.Second, s.serial, "forward", "tcp:0", "localabstract:scrcpy_"+s.scid)
	if err != nil {
		s.finish("建立端口转发失败：" + adbErrText(out, err))
		return
	}
	port := 0
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r", "\n"), "\n") {
		if p, e := strconv.Atoi(strings.TrimSpace(line)); e == nil && p > 0 && p < 65536 {
			port = p
		}
	}
	if port == 0 {
		s.finish("建立端口转发失败：adb 没有返回端口")
		return
	}
	if !s.setPort(port) {
		_, _ = s.m.adbSerial(2500*time.Millisecond, s.serial, "forward", "--remove", "tcp:"+strconv.Itoa(port))
		return
	}
	if s.isStopped() {
		return
	}

	// 4) 启动手机端服务
	args := []string{"-s", s.serial, "shell",
		"CLASSPATH=" + remoteJar, "app_process", "/", "com.genymobile.scrcpy.Server", scrcpyProtoVersion,
		"scid=" + s.scid,
		"log_level=info",
		"video=true",
		"video_codec=h264",
		"max_size=" + strconv.Itoa(s.opts.MaxSize),
		"video_bit_rate=" + strconv.Itoa(s.opts.BitRate),
		"max_fps=" + strconv.Itoa(s.opts.FPS),
		"tunnel_forward=true",
		"control=true",
		"clipboard_autosync=true",
		"cleanup=true",
		"power_on=true",
		"send_dummy_byte=true",
	}
	if s.opts.Audio {
		// raw = 未压缩 PCM（s16le, 48kHz, 双声道），浏览器 Web Audio 可直接播放，不需要 Opus 解码器
		args = append(args, "audio=true", "audio_codec=raw", "audio_source=output")
	} else {
		args = append(args, "audio=false")
	}
	s.m.noteAdbStart()
	cmd := exec.Command(adb, args...)
	hideCmdWindow(cmd)
	cmd.Stdout = &s.logs
	cmd.Stderr = &s.logs
	if err = cmd.Start(); err != nil {
		s.finish("启动手机端投屏服务失败：" + err.Error())
		return
	}
	go s.waitCmd(cmd)
	if !s.setCmd(cmd) {
		return
	}

	// 5) 连视频 socket（先到）：等服务端启动并回 dummy 字节。
	//    scrcpy 3.x 的 tunnel_forward=true 会按「视频 → 音频（若开启）→ 控制」顺序依次
	//    accept 三个本地 socket，全部接上之后才会发设备名与编码参数；所以这里必须先
	//    把音频/控制 socket 也连上，再读视频握手的 64 字节设备名 + 12 字节 codec 头。
	video, err := s.dialServer(port, 22*time.Second, true)
	if err != nil {
		s.finish(err.Error())
		return
	}
	if !s.setVideo(video) {
		return
	}

	// 6) 连音频 socket（仅开启声音时）：排在视频之后、控制之前，不带 dummy。
	var audioConn net.Conn
	if s.opts.Audio {
		ac, aerr := s.dialServer(port, 5*time.Second, false)
		if aerr != nil {
			s.setAudioState("unsupported")
		} else if !s.setAudio(ac) {
			return
		} else {
			audioConn = ac
		}
	}

	// 7) 连控制 socket（音频之后；不带 dummy）
	ctrl, err := s.dialServer(port, 5*time.Second, false)
	if err != nil {
		s.finish("连接控制通道失败：" + err.Error())
		return
	}
	if !s.setCtrl(ctrl) {
		return
	}

	// 8) 读 64 字节设备名 + 12 字节 video codec 头（设备端软件编码启动较慢时多等一会）
	_ = video.SetReadDeadline(time.Now().Add(10 * time.Second))
	var devName [64]byte
	if _, err = io.ReadFull(video, devName[:]); err != nil {
		s.finish("读取设备端握手失败：" + err.Error())
		return
	}
	var meta [12]byte
	if _, err = io.ReadFull(video, meta[:]); err != nil {
		s.finish("读取视频参数失败：" + err.Error())
		return
	}
	_ = video.SetReadDeadline(time.Time{})
	codecID := binary.BigEndian.Uint32(meta[0:4])
	mw := int(binary.BigEndian.Uint32(meta[4:8]))
	mh := int(binary.BigEndian.Uint32(meta[8:12]))
	if codecID != scrcpyCodecH264 {
		s.finish(fmt.Sprintf("手机没有输出 H.264 画面（codec=0x%08x，可能屏幕被安全策略禁止录制）", codecID))
		return
	}
	nm := strings.TrimRight(string(bytes.TrimRight(devName[:], "\x00")), " \t\r\n")
	s.mu.Lock()
	if nm != "" {
		s.name = nm
	} else if s.name == "" {
		s.name = s.serial
	}
	s.w, s.h = mw, mh
	s.mu.Unlock()

	// 9) 校验音频 codec 头（raw PCM）：老系统（Android 10 及以下）不支持内录会回 0，此时继续只投画面。
	if audioConn != nil {
		_ = audioConn.SetReadDeadline(time.Now().Add(5 * time.Second))
		var ah [4]byte
		_, rerr := io.ReadFull(audioConn, ah[:])
		aid := binary.BigEndian.Uint32(ah[:])
		if rerr == nil && aid == scrcpyCodecRaw {
			_ = audioConn.SetReadDeadline(time.Time{})
			s.setAudioState("on")
		} else {
			_ = audioConn.Close()
			s.setAudio(nil)
			s.setAudioState("unsupported")
			audioConn = nil
		}
	}

	if s.isStopped() {
		return
	}
	s.setState("streaming", "")
	// 先给一次开始事件（codec 串要等 SPS 到达后再发）
	s.mu.Lock()
	readyName, readyW, readyH, readyAudio := s.name, s.w, s.h, s.audioState
	s.mu.Unlock()
	s.m.broadcastText(mustJSON(map[string]any{"t": "start", "serial": s.serial, "name": readyName, "w": readyW, "h": readyH, "audio": readyAudio}))

	if audioConn != nil {
		go s.audioLoop(audioConn)
	}
	go s.videoLoop()
	go s.ctrlLoop()
}

// dialServer 反复拨 127.0.0.1:port。expectDummy 为 true 时（视频 socket）读取
// 服务端在握手前发的 1 字节 dummy（0x00）来确认对端真的就绪。
func (s *mirrorSession) dialServer(port int, timeout time.Duration, expectDummy bool) (net.Conn, error) {
	addr := "127.0.0.1:" + strconv.Itoa(port)
	deadline := time.Now().Add(timeout)
	for {
		if s.isStopped() {
			return nil, errors.New("已取消")
		}
		if time.Now().After(deadline) {
			extra := lastMeaningfulLine(s.logs.String())
			msg := "手机端投屏服务没有响应"
			if extra != "" {
				msg += "（" + extra + "）"
			}
			return nil, errors.New(msg)
		}
		conn, err := net.DialTimeout("tcp", addr, 400*time.Millisecond)
		if err == nil {
			if !expectDummy {
				return conn, nil
			}
			_ = conn.SetReadDeadline(time.Now().Add(1500 * time.Millisecond))
			var b [1]byte
			if _, rerr := io.ReadFull(conn, b[:]); rerr == nil && b[0] == 0 {
				_ = conn.SetReadDeadline(time.Time{})
				return conn, nil
			}
			_ = conn.Close()
		}
		select {
		case <-s.cmdDone:
			extra := lastMeaningfulLine(s.logs.String())
			msg := "手机端投屏服务启动失败"
			if extra != "" {
				msg += "：" + extra
			}
			return nil, errors.New(msg)
		case <-s.done:
			return nil, errors.New("已取消")
		case <-time.After(180 * time.Millisecond):
		}
	}
}

func (s *mirrorSession) waitCmd(cmd *exec.Cmd) {
	_ = cmd.Wait()
	select {
	case <-s.cmdDone:
	default:
		close(s.cmdDone)
	}
	if !s.isStopped() {
		extra := lastMeaningfulLine(s.logs.String())
		msg := "手机端投屏服务已退出"
		if extra != "" {
			msg += "：" + extra
		}
		s.finish(msg)
	}
}

// videoLoop 读 scrcpy 视频流并转发给界面。
func (s *mirrorSession) videoLoop() {
	br := bufio.NewReaderSize(s.video, 1<<16)
	hdr := make([]byte, 12)
	statT := time.Now()
	var statBytes int64
	for {
		if _, err := io.ReadFull(br, hdr); err != nil {
			if !s.isStopped() {
				s.finish("投屏画面流已中断（" + err.Error() + "）")
			}
			return
		}
		ptsFlags := binary.BigEndian.Uint64(hdr[0:8])
		size := binary.BigEndian.Uint32(hdr[8:12])
		if size > mirrorMaxFrameSize {
			s.finish("投屏数据异常（单帧过大）")
			return
		}
		payload := make([]byte, size)
		if _, err := io.ReadFull(br, payload); err != nil {
			if !s.isStopped() {
				s.finish("投屏画面流已中断（" + err.Error() + "）")
			}
			return
		}
		const flagConfig = uint64(1) << 63
		const flagKey = uint64(1) << 62
		isConfig := ptsFlags&flagConfig != 0
		isKey := ptsFlags&flagKey != 0
		pts := ptsFlags & ((uint64(1) << 62) - 1)

		if isConfig {
			cfgW, cfgH, cfgCodec, cfgOK := parseScrcpyConfig(payload)
			s.mu.Lock()
			if cfgOK {
				// 新的 SPS：重置配置缓存（可能和 PPS 合在一包，也可能分成两包到达）
				s.vidCfg = append([]byte(nil), payload...)
			} else {
				s.vidCfg = append(s.vidCfg, payload...)
			}
			s.mu.Unlock()
			if cfgOK {
				if s.setVideoSize(cfgW, cfgH, cfgCodec) {
					s.m.broadcastText(mustJSON(map[string]any{"t": "size", "w": cfgW, "h": cfgH, "codec": cfgCodec}))
				}
			}
		}
		var flags byte
		if isConfig {
			flags |= 1
		}
		if isKey {
			flags |= 2
		}
		s.mu.Lock()
		s.frames++
		s.bytesIn += int64(len(payload))
		s.mu.Unlock()
		s.m.broadcastFrame(flags, uint32(pts/1000), payload)

		// 每秒给界面报一次码率，用于舞台上的实时状态条
		statBytes += int64(len(payload))
		if elapsed := time.Since(statT); elapsed >= time.Second {
			s.m.broadcastText(mustJSON(map[string]any{"t": "stats", "bps": float64(statBytes) * 8 / elapsed.Seconds()}))
			statT = time.Now()
			statBytes = 0
		}
	}
}

// audioLoop 读设备端 raw PCM 音频（12 字节包头 + PCM s16le 48kHz 双声道），
// 以 flags=0x80 标记的二进制帧推给界面，由 Web Audio 直接播放。
func (s *mirrorSession) audioLoop(conn net.Conn) {
	br := bufio.NewReaderSize(conn, 1<<14)
	hdr := make([]byte, 12)
	for {
		if _, err := io.ReadFull(br, hdr); err != nil {
			if !s.isStopped() {
				s.setAudioState("unsupported")
			}
			return
		}
		ptsFlags := binary.BigEndian.Uint64(hdr[0:8])
		size := binary.BigEndian.Uint32(hdr[8:12])
		if size == 0 {
			continue
		}
		if size > 1<<20 {
			if !s.isStopped() {
				s.setAudioState("unsupported")
			}
			return
		}
		payload := make([]byte, size)
		if _, err := io.ReadFull(br, payload); err != nil {
			if !s.isStopped() {
				s.setAudioState("unsupported")
			}
			return
		}
		pts := (ptsFlags & ((uint64(1) << 62) - 1)) / 1000
		s.m.broadcastFrame(0x80, uint32(pts), payload)
	}
}

// ctrlLoop 读设备端消息（目前只有剪贴板同步与 ACK）。
func (s *mirrorSession) ctrlLoop() {
	br := bufio.NewReaderSize(s.ctrl, 8192)
	for {
		typ, err := br.ReadByte()
		if err != nil {
			if !s.isStopped() {
				s.finish("与手机的控制通道已断开")
			}
			return
		}
		switch typ {
		case 0: // CLIPBOARD: len(4) + utf8
			var lb [4]byte
			if _, err := io.ReadFull(br, lb[:]); err != nil {
				return
			}
			n := binary.BigEndian.Uint32(lb[:])
			if n > 4<<20 {
				s.finish("手机端剪贴板数据异常")
				return
			}
			buf := make([]byte, n)
			if _, err := io.ReadFull(br, buf); err != nil {
				return
			}
			s.m.onPhoneClipboard(string(buf))
		case 1: // ACK_CLIPBOARD: seq(8)
			var q [8]byte
			if _, err := io.ReadFull(br, q[:]); err != nil {
				return
			}
		case 2: // UHID_OUTPUT: id(2) + size(2) + data
			var h [4]byte
			if _, err := io.ReadFull(br, h[:]); err != nil {
				return
			}
			n := binary.BigEndian.Uint16(h[2:4])
			if n > 0 {
				buf := make([]byte, n)
				if _, err := io.ReadFull(br, buf); err != nil {
					return
				}
			}
		default:
			s.finish(fmt.Sprintf("收到未知的设备消息类型 %d", typ))
			return
		}
	}
}

// ---------------------------------------------------------------------------
// 控制消息编码（scrcpy v3.1 ControlMessage，大端）

func scFloatToU16FP(f float64) uint16 {
	if f <= 0 {
		return 0
	}
	if f >= 1 {
		return 0xFFFF
	}
	return uint16(f * 65536)
}

func scFloatToI16FP(f float64) int16 {
	if f <= -1 {
		return -32768
	}
	if f >= 1 {
		return 32767
	}
	return int16(f * 32768)
}

func scU16(v int) uint16 {
	if v < 0 {
		return 0
	}
	if v > 0xFFFF {
		return 0xFFFF
	}
	return uint16(v)
}

// ctrlTouch INJECT_TOUCH 32 字节：type(1) action(1) pointerId(8) x(4) y(4)
// screenW(2) screenH(2) pressure(2, u16fp) actionButton(4) buttons(4)
func ctrlTouch(action int, pointerID int64, x, y, sw, sh int, pressure float64, actionButton, buttons uint32) []byte {
	b := make([]byte, 32)
	b[0] = 2
	b[1] = byte(action)
	binary.BigEndian.PutUint64(b[2:10], uint64(pointerID))
	binary.BigEndian.PutUint32(b[10:14], uint32(int32(x)))
	binary.BigEndian.PutUint32(b[14:18], uint32(int32(y)))
	binary.BigEndian.PutUint16(b[18:20], scU16(sw))
	binary.BigEndian.PutUint16(b[20:22], scU16(sh))
	binary.BigEndian.PutUint16(b[22:24], scFloatToU16FP(pressure))
	binary.BigEndian.PutUint32(b[24:28], actionButton)
	binary.BigEndian.PutUint32(b[28:32], buttons)
	return b
}

// ctrlScroll INJECT_SCROLL 21 字节：type(1) pos(12) hScroll(2) vScroll(2) buttons(4)
func ctrlScroll(x, y, sw, sh int, h, v float64, buttons uint32) []byte {
	b := make([]byte, 21)
	b[0] = 3
	binary.BigEndian.PutUint32(b[1:5], uint32(int32(x)))
	binary.BigEndian.PutUint32(b[5:9], uint32(int32(y)))
	binary.BigEndian.PutUint16(b[9:11], scU16(sw))
	binary.BigEndian.PutUint16(b[11:13], scU16(sh))
	binary.BigEndian.PutUint16(b[13:15], uint16(scFloatToI16FP(h)))
	binary.BigEndian.PutUint16(b[15:17], uint16(scFloatToI16FP(v)))
	binary.BigEndian.PutUint32(b[17:21], buttons)
	return b
}

// ctrlKeycode INJECT_KEYCODE 14 字节：type(1) action(1) keycode(4) repeat(4) meta(4)
func ctrlKeycode(action, keycode int) []byte {
	b := make([]byte, 14)
	b[0] = 0
	b[1] = byte(action)
	binary.BigEndian.PutUint32(b[2:6], uint32(int32(keycode)))
	return b
}

// ctrlText INJECT_TEXT：type(1) len(4) utf8；scrcpy 限制单条 ≤ 300 字节
func ctrlText(text string) []byte {
	data := []byte(text)
	if len(data) > 300 {
		data = data[:300]
		for len(data) > 0 && !utf8.Valid(data) {
			data = data[:len(data)-1]
		}
	}
	b := make([]byte, 5+len(data))
	b[0] = 1
	binary.BigEndian.PutUint32(b[1:5], uint32(len(data)))
	copy(b[5:], data)
	return b
}

// ctrlSetClipboard SET_CLIPBOARD：type(1) sequence(8) paste(1) len(4) utf8
func ctrlSetClipboard(seq int64, paste bool, text string) []byte {
	data := []byte(text)
	b := make([]byte, 14+len(data))
	b[0] = 9
	binary.BigEndian.PutUint64(b[1:9], uint64(seq))
	if paste {
		b[9] = 1
	}
	binary.BigEndian.PutUint32(b[10:14], uint32(len(data)))
	copy(b[14:], data)
	return b
}

// ctrlSingle 只带 1 字节 action 的消息：BACK_OR_SCREEN_ON(4) / 展开面板(5) /
// 展开设置(6) / 收起面板(7) / 旋转(11) / RESET_VIDEO(17)
func ctrlSingle(typ byte, action byte) []byte {
	if typ == 4 {
		return []byte{typ, action}
	}
	return []byte{typ}
}

func ctrlSetDisplayPower(on bool) []byte {
	if on {
		return []byte{10, 1}
	}
	return []byte{10, 0}
}

func ctrlGetClipboard(copyKey bool) []byte {
	if copyKey {
		return []byte{8, 1}
	}
	return []byte{8, 0}
}

// scrcpy 的 pointerId 约定：鼠标 = -1（VIRTUAL_FINGER? 实际 MOUSE=-1），手指 = -2
const (
	scPointerMouse  int64 = -1
	scPointerFinger int64 = -2
)

// 安卓按键码
var mirrorKeycodes = map[string]int{
	"back":       4,
	"home":       3,
	"recents":    187,
	"power":      26,
	"volup":      24,
	"voldown":    25,
	"enter":      66,
	"del":        67,
	"menu":       82,
	"wakeup":     224,
	"screenshot": 120, // KEYCODE_SYSRQ
	"tab":        61,
	"space":      62,
	"escape":     111,
	"fdel":       112,
	"arrowup":    19,
	"arrowdown":  20,
	"arrowleft":  21,
	"arrowright": 22,
	"movehome":   122,
	"moveend":    123,
	"pageup":     92,
	"pagedown":   93,
}

// ---------------------------------------------------------------------------
// 连接到设备（HTTP 入口调用）

func (m *mirrorManager) connect(serial string, opts mirrorOptions, force bool) error {
	serial = strings.TrimSpace(serial)
	if serial == "" {
		return errors.New("请先在设备列表里选择一台手机")
	}
	if !validSerial(serial) {
		return errors.New("设备标识不合法")
	}
	if _, err := ensureMirrorTools(); err != nil {
		return fmt.Errorf("释放投屏组件失败：%v", err)
	}
	opts = normalizeMirrorOptions(opts)

	m.mu.Lock()
	old := m.sess
	m.mu.Unlock()
	if old != nil {
		oldState := old.info()["state"]
		if old.serial == serial && (oldState == "streaming" || oldState == "connecting") && old.opts == opts && !force {
			return nil // 同一台设备、同样的参数，已经在投了
		}
		reason := "已切换到另一台设备"
		if old.serial == serial {
			reason = "已重新开始投屏"
		}
		old.finish(reason)
	}
	s := newMirrorSession(m, serial, opts)
	m.mu.Lock()
	m.sess = s
	m.lastErr = ""
	m.lastSerial = serial
	m.mu.Unlock()
	m.publish()
	go s.run()
	return nil
}

func (m *mirrorManager) stop(reason string) {
	if s := m.current(); s != nil {
		s.finish(reason)
	}
}

// shutdown 退出时调用：停会话、断对端、停轮询，必要时关掉本次启动的 adb server。
func (m *mirrorManager) shutdown() {
	if m.appCollab != nil {
		m.appCollab.stopServer()
	}
	m.wsMu.Lock()
	if m.grace != nil {
		m.grace.Stop()
		m.grace = nil
	}
	peers := make([]*wsPeer, 0, len(m.peers))
	for p := range m.peers {
		peers = append(peers, p)
	}
	m.wsMu.Unlock()
	for _, p := range peers {
		p.close()
	}
	m.stopClipWatch()
	m.mu.Lock()
	s := m.sess
	m.mu.Unlock()
	if s != nil {
		s.finish("程序退出")
	}
	m.adbMu.Lock()
	started := m.adbStarted
	m.adbMu.Unlock()
	if started {
		if adb, err := m.adbPath(); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
			cmd := exec.CommandContext(ctx, adb, "kill-server")
			hideCmdWindow(cmd)
			_ = cmd.Run()
			cancel()
		}
	}
}

// ---------------------------------------------------------------------------
// 剪贴板：手机 → 电脑、电脑 → 手机、历史列表

func (m *mirrorManager) clipSnapshot() []clipItem {
	m.clipMu.Lock()
	defer m.clipMu.Unlock()
	out := make([]clipItem, len(m.clips))
	copy(out, m.clips)
	return out
}

func (m *mirrorManager) addClip(text, src string) {
	text = strings.ReplaceAll(text, "\x00", "")
	if strings.TrimSpace(text) == "" || len(text) > 256*1024 {
		return
	}
	m.clipMu.Lock()
	for i, c := range m.clips {
		if c.Text == text {
			m.clips = append(m.clips[:i], m.clips[i+1:]...)
			break
		}
	}
	m.clipSeq++
	item := clipItem{ID: m.clipSeq, Text: text, Src: src, Time: time.Now().UnixMilli()}
	head := make([]clipItem, 0, len(m.clips)+1)
	head = append(head, item)
	m.clips = append(head, m.clips...)
	if len(m.clips) > mirrorMaxClipItems {
		m.clips = m.clips[:mirrorMaxClipItems]
	}
	list := make([]clipItem, len(m.clips))
	copy(list, m.clips)
	m.clipMu.Unlock()
	m.broadcastText(mustJSON(map[string]any{"t": "clips", "items": list}))
	m.publish()
}

func (m *mirrorManager) clipByID(id int64) (clipItem, bool) {
	m.clipMu.Lock()
	defer m.clipMu.Unlock()
	for _, c := range m.clips {
		if c.ID == id {
			return c, true
		}
	}
	return clipItem{}, false
}

func (m *mirrorManager) removeClip(id int64) {
	m.clipMu.Lock()
	idx := -1
	for i, c := range m.clips {
		if c.ID == id {
			idx = i
			break
		}
	}
	if idx >= 0 {
		m.clips = append(m.clips[:idx], m.clips[idx+1:]...)
	}
	list := make([]clipItem, len(m.clips))
	copy(list, m.clips)
	m.clipMu.Unlock()
	m.broadcastText(mustJSON(map[string]any{"t": "clips", "items": list}))
	m.publish()
}

func (m *mirrorManager) clearClips() {
	m.clipMu.Lock()
	m.clips = nil
	m.clipMu.Unlock()
	m.broadcastText(mustJSON(map[string]any{"t": "clips", "items": []clipItem{}}))
	m.publish()
}

// onPhoneClipboard：手机端复制了内容（scrcpy clipboard_autosync）→ 写进电脑
// 剪贴板并记入历史。
func (m *mirrorManager) onPhoneClipboard(text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	ok := winClipboardWrite(text)
	m.clipMu.Lock()
	m.lastPC = text
	if ok {
		m.seenSeq = clipSequence()
	}
	m.clipMu.Unlock()
	m.addClip(text, "phone")
	m.broadcastText(mustJSON(map[string]any{"t": "toast", "text": "已把手机复制的内容同步到电脑剪贴板"}))
}

// copyClipToPC：把某条历史复制到电脑剪贴板。
func (m *mirrorManager) copyClipToPC(id int64) bool {
	c, ok := m.clipByID(id)
	if !ok {
		return false
	}
	wrote := winClipboardWrite(c.Text)
	m.clipMu.Lock()
	m.lastPC = c.Text
	if wrote {
		m.seenSeq = clipSequence()
	}
	m.clipMu.Unlock()
	return wrote
}

// startClipWatch：投屏视图打开期间，低频检查电脑剪贴板变化（只是读一个系统
// 计数，几乎零开销；变化了才读内容），记入历史并推给页面。
func (m *mirrorManager) startClipWatch() {
	m.clipMu.Lock()
	if m.clipStop != nil {
		m.clipMu.Unlock()
		return
	}
	stop := make(chan struct{})
	m.clipStop = stop
	m.seenSeq = clipSequence()
	m.lastPC = winClipboardRead()
	m.clipMu.Unlock()
	go func() {
		t := time.NewTicker(800 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				seq := clipSequence()
				if seq == 0 {
					continue
				}
				m.clipMu.Lock()
				same := seq == m.seenSeq
				if !same {
					m.seenSeq = seq
				}
				lastPC := m.lastPC
				m.clipMu.Unlock()
				if same {
					continue
				}
				txt := winClipboardRead()
				if strings.TrimSpace(txt) == "" || txt == lastPC {
					continue
				}
				// 投屏/协同会话在线时，电脑新复制的文字自动写入手机剪贴板；
				// 与手机 → 电脑的 clipboard_autosync 一起构成双向自动同步。
				if s := m.current(); s != nil && s.info()["state"] == "streaming" {
					s.sendClipboard(txt, false)
				}
				m.addClip(txt, "pc")
			}
		}
	}()
}

func (m *mirrorManager) stopClipWatch() {
	m.clipMu.Lock()
	if m.clipStop != nil {
		close(m.clipStop)
		m.clipStop = nil
	}
	m.clipMu.Unlock()
}

// ---------------------------------------------------------------------------
// 无线调试

// wireless 把 USB 连接的设备切到无线调试（tcpip 5555），返回手机地址。
func (m *mirrorManager) wireless(serial string) (string, error) {
	if !validSerial(serial) {
		return "", errors.New("设备标识不合法")
	}
	if strings.Contains(serial, ":") {
		return serial, nil
	}
	out, err := m.adbSerial(10*time.Second, serial, "tcpip", "5555")
	if err != nil && !strings.Contains(out, "restarting in TCP mode") {
		return "", fmt.Errorf("开启无线调试失败：%s", adbErrText(out, err))
	}
	// adbd 重启需要一点时间，轮询取 Wi-Fi IP
	var ip string
	for i := 0; i < 6 && ip == ""; i++ {
		time.Sleep(900 * time.Millisecond)
		out, err = m.adbSerial(6*time.Second, serial, "shell", "ip -f inet addr show wlan0; ip -f inet addr show wlan1; ip -f inet addr show wlan2")
		if err != nil {
			continue
		}
		for _, line := range strings.Split(strings.ReplaceAll(out, "\r", "\n"), "\n") {
			if !strings.Contains(line, "inet ") {
				continue
			}
			mm := ipv4Re.FindString(line)
			if mm != "" && !strings.HasPrefix(mm, "127.") {
				ip = mm
				break
			}
		}
	}
	if ip == "" {
		return "", errors.New("已开启无线调试，但没取到手机 Wi-Fi IP：请连上同一 Wi-Fi 后在手机上查看 IP，手动输入「IP:5555」连接")
	}
	addr := ip + ":5555"
	// 尝试直接连一下（本机与手机同网段时立刻可用）
	_, _ = m.adbCombined(8*time.Second, "connect", addr)
	m.refreshDevices()
	return addr, nil
}

func normalizeWifiAddr(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New("请输入手机的无线调试地址，例如 192.168.3.50:5555")
	}
	if !strings.Contains(s, ":") {
		s += ":5555"
	}
	if !validSerial(s) {
		return "", errors.New("地址格式不对，应为「IP:端口」，例如 192.168.3.50:5555")
	}
	return s, nil
}

func (m *mirrorManager) connectWifi(addr string) (string, error) {
	addr, err := normalizeWifiAddr(addr)
	if err != nil {
		return "", err
	}
	out, err := m.adbCombined(9*time.Second, "connect", addr)
	m.refreshDevices()
	if err != nil || (!strings.Contains(out, "connected to") && !strings.Contains(out, "already connected")) {
		return "", fmt.Errorf("连接 %s 失败：%s", addr, adbErrText(out, err))
	}
	return addr, nil
}

// normalizePairAddr 校验无线调试「配对地址」（它是手机配对弹窗里单独显示的 IP:端口，
// 与后面真正用来连接的无线调试端口不是同一个，所以必须带端口）。
func normalizePairAddr(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New("请输入手机「使用配对码配对设备」弹窗里的 IP:端口")
	}
	host, portStr, err := net.SplitHostPort(s)
	if err != nil || net.ParseIP(host) == nil || net.ParseIP(host).To4() == nil {
		return "", errors.New("配对地址格式不对，应为手机弹窗里的「IP:端口」，例如 192.168.3.50:37123")
	}
	if p, err := strconv.Atoi(portStr); err != nil || p < 1 || p > 65535 || !validSerial(s) {
		return "", errors.New("配对端口不合法，请照抄手机弹窗里的完整「IP:端口」")
	}
	return s, nil
}

var pairCodeRe = regexp.MustCompile(`^[0-9]{6}$`)

// pair 用手机「无线调试 › 使用配对码配对设备」里的 IP:端口 + 6 位配对码完成配对。
func (m *mirrorManager) pair(addr, code string) error {
	addr, err := normalizePairAddr(addr)
	if err != nil {
		return err
	}
	code = strings.TrimSpace(code)
	if !pairCodeRe.MatchString(code) {
		return errors.New("请输入手机上显示的 6 位数字配对码")
	}
	out, err := m.adbCombined(45*time.Second, "pair", addr, code)
	low := strings.ToLower(out)
	if err == nil && strings.Contains(low, "successfully paired") {
		m.refreshDevices()
		return nil
	}
	detail := adbErrText(out, err)
	if strings.Contains(low, "wrong") || strings.Contains(low, "password") || strings.Contains(low, "protocol fault") {
		detail = "配对码不正确或已过期，请在手机上重新点开配对码再试"
	} else if strings.Contains(low, "failed") && strings.Contains(low, "connect") {
		detail = "连不上手机配对端口：请确认手机和电脑在同一 Wi-Fi，并照抄手机弹窗里的地址"
	}
	if detail == "" {
		detail = "请确认手机和电脑在同一 Wi-Fi，且配对地址/配对码与手机弹窗一致"
	}
	return fmt.Errorf("配对失败：%s", detail)
}

// scanWifi 扫当前网段里开着 :5555 无线调试（或之前开过 tcpip）的设备，逐个 connect。
// 同时优先接入 mDNS 发现的 Android 11+ 无线调试连接端口（_adb-tls-connect._tcp）。
func (m *mirrorManager) scanWifi() []string {
	seen := map[string]bool{}
	var hosts []string
	var mdnsOut []string
	// 先试 mDNS 发现的无线调试端口（随机端口，端口探测 5555 扫不到）
	if m.app != nil && m.app.mdns != nil {
		for _, ep := range m.app.mdns.adbEndpoints() {
			if ep.Kind != "connect" || ep.Addr == "" || seen[ep.Addr] {
				continue
			}
			seen[ep.Addr] = true
			if o, e := m.adbCombined(7*time.Second, "connect", ep.Addr); e == nil && (strings.Contains(o, "connected to") || strings.Contains(o, "already connected")) {
				mdnsOut = append(mdnsOut, ep.Addr)
			}
		}
	}
	own := map[string]bool{}
	for _, l := range m.app.activeLANs() {
		if l == nil || l.Network == nil {
			continue
		}
		own[l.Address] = true
	}
	for _, l := range m.app.activeLANs() {
		if l == nil || l.Network == nil {
			continue
		}
		ip4 := l.Network.IP.To4()
		if ip4 == nil {
			continue
		}
		mask := l.Network.Mask
		if len(mask) != 4 {
			continue
		}
		base := binary.BigEndian.Uint32(ip4) & binary.BigEndian.Uint32(mask)
		ones, bits := mask.Size()
		if bits != 32 || ones < 22 || ones > 30 {
			continue // 只扫合理的局域网段（/22 ~ /30），避免 /16 扫爆
		}
		total := uint32(1) << uint(32-ones)
		for i := uint32(1); i < total-1; i++ {
			u := base + i
			ip := net.IPv4(byte(u>>24), byte(u>>16), byte(u>>8), byte(u)).String()
			if own[ip] || seen[ip] {
				continue
			}
			seen[ip] = true
			hosts = append(hosts, ip)
		}
	}
	if len(hosts) == 0 {
		if mdnsOut == nil {
			mdnsOut = []string{}
		}
		m.refreshDevices()
		return mdnsOut
	}
	sem := make(chan struct{}, 64)
	var mu sync.Mutex
	var found []string
	var wg sync.WaitGroup
	for _, h := range hosts {
		wg.Add(1)
		sem <- struct{}{}
		go func(ip string) {
			defer wg.Done()
			defer func() { <-sem }()
			c, err := net.DialTimeout("tcp", net.JoinHostPort(ip, "5555"), 280*time.Millisecond)
			if err != nil {
				return
			}
			_ = c.Close()
			mu.Lock()
			found = append(found, ip)
			mu.Unlock()
		}(h)
	}
	wg.Wait()
	sort.Strings(found)
	out := append([]string{}, mdnsOut...)
	for i, ip := range found {
		if i >= 8 {
			break
		}
		addr := ip + ":5555"
		if o, e := m.adbCombined(7*time.Second, "connect", addr); e == nil && (strings.Contains(o, "connected to") || strings.Contains(o, "already connected")) {
			out = append(out, addr)
		}
	}
	if out == nil {
		out = []string{}
	}
	m.refreshDevices()
	return out
}

// ---------------------------------------------------------------------------
// 文件推送（拖到投屏画面上的文件）

func cleanPushName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '"' || r == '\'' || r == '`' || r == '$' || r == ';' || r == '|' || r == '&' || r == '<' || r == '>' {
			return -1
		}
		return r
	}, strings.TrimSpace(name))
	if name == "" || name == "." || name == ".." {
		return "linkbeam_file"
	}
	if r := []rune(name); len(r) > 100 {
		ext := filepath.Ext(name)
		if len(ext) > 16 {
			ext = ""
		}
		name = string(r[:100-len([]rune(ext))]) + ext
	}
	return name
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ---------------------------------------------------------------------------
// WS 客户端消息

type mirrorClientMsg struct {
	T     string  `json:"t"`
	Act   string  `json:"act,omitempty"`
	X     float64 `json:"x,omitempty"`
	Y     float64 `json:"y,omitempty"`
	H     float64 `json:"h,omitempty"`
	V     float64 `json:"v,omitempty"`
	Key   string  `json:"key,omitempty"`
	Text  string  `json:"text,omitempty"`
	Paste bool    `json:"paste,omitempty"`
	On    bool    `json:"on,omitempty"`
	ID    int64   `json:"id,omitempty"`
	Name  string  `json:"name,omitempty"`
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clampFloat(v, lo, hi float64) float64 {
	if math.IsNaN(v) {
		return 0
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (m *mirrorManager) handleClientMsg(p *wsPeer, raw []byte) {
	var msg mirrorClientMsg
	if err := json.Unmarshal(raw, &msg); err != nil {
		return
	}
	switch msg.T {
	case "touch":
		s := m.current()
		if s == nil {
			return
		}
		w, h := s.videoSize()
		if w <= 0 || h <= 0 {
			return
		}
		action := 2
		pressure := 1.0
		switch msg.Act {
		case "down":
			action = 0
		case "up", "cancel":
			action = 1
			pressure = 0
		default:
			action = 2
		}
		x := clampInt(int(math.Round(msg.X)), 0, w-1)
		y := clampInt(int(math.Round(msg.Y)), 0, h-1)
		s.sendCtrl(ctrlTouch(action, scPointerFinger, x, y, w, h, pressure, 0, 0))
	case "scroll":
		s := m.current()
		if s == nil {
			return
		}
		w, h := s.videoSize()
		if w <= 0 || h <= 0 {
			return
		}
		x := clampInt(int(math.Round(msg.X)), 0, w-1)
		y := clampInt(int(math.Round(msg.Y)), 0, h-1)
		hh := clampFloat(msg.H, -1, 1)
		vv := clampFloat(msg.V, -1, 1)
		s.sendCtrl(ctrlScroll(x, y, w, h, hh, vv, 0))
	case "key":
		s := m.current()
		if s == nil {
			return
		}
		if msg.Key == "notif" {
			s.sendCtrl(ctrlSingle(5, 0))
			return
		}
		if msg.Key == "settings" {
			s.sendCtrl(ctrlSingle(6, 0))
			return
		}
		if msg.Key == "collapse" {
			s.sendCtrl(ctrlSingle(7, 0))
			return
		}
		if msg.Key == "rotate" {
			s.sendCtrl(ctrlSingle(11, 0))
			return
		}
		if kc, ok := mirrorKeycodes[msg.Key]; ok {
			s.sendCtrl(ctrlKeycode(0, kc))
			s.sendCtrl(ctrlKeycode(1, kc))
		}
	case "text":
		s := m.current()
		if s == nil || msg.Text == "" {
			return
		}
		s.sendCtrl(ctrlText(msg.Text))
	case "resetvideo":
		if s := m.current(); s != nil {
			s.sendCtrl(ctrlSingle(17, 0))
		}
	case "resync":
		// 页面刚接上 WS（或重新进入投屏视图）：把当前尺寸/编码发过去，并请手机
		// 重发一帧关键帧，保证立刻能出画面。
		s := m.current()
		if s == nil || s.info()["state"] != "streaming" {
			return
		}
		s.mu.Lock()
		w, h, codec := s.w, s.h, s.codec
		cfg := append([]byte(nil), s.vidCfg...)
		s.mu.Unlock()
		if codec != "" {
			p.sendText(mustJSON(map[string]any{"t": "size", "w": w, "h": h, "codec": codec}))
		}
		if len(cfg) > 0 {
			// 新页面/重连的页面错过了开头的 SPS/PPS 配置帧：这里补发一份，否则关键帧无法解码
			buf := make([]byte, 5+len(cfg))
			buf[0] = 1
			copy(buf[5:], cfg)
			p.send(2, buf)
		}
		s.sendCtrl(ctrlSingle(17, 0))
	case "power":
		if s := m.current(); s != nil {
			s.sendCtrl(ctrlSetDisplayPower(msg.On))
		}
	case "clipcopy":
		if _, ok := m.clipByID(msg.ID); !ok {
			return
		}
		if m.copyClipToPC(msg.ID) {
			p.sendText(mustJSON(map[string]any{"t": "toast", "text": "已复制到电脑剪贴板"}))
		} else {
			p.sendText(mustJSON(map[string]any{"t": "toast", "text": "写入电脑剪贴板失败"}))
		}
	case "clipsend", "clippaste":
		c, ok := m.clipByID(msg.ID)
		if !ok {
			return
		}
		s := m.current()
		if s == nil {
			p.sendText(mustJSON(map[string]any{"t": "toast", "text": "请先连接手机投屏"}))
			return
		}
		if s.sendClipboard(c.Text, msg.T == "clippaste") {
			if msg.T == "clippaste" {
				p.sendText(mustJSON(map[string]any{"t": "toast", "text": "已粘贴到手机"}))
			} else {
				p.sendText(mustJSON(map[string]any{"t": "toast", "text": "已发送到手机剪贴板"}))
			}
		}
	case "clipdel":
		m.removeClip(msg.ID)
	case "clipclear":
		m.clearClips()
	case "clipset":
		// 页面直接把一段文字设到手机剪贴板（不经过历史）
		if s := m.current(); s != nil && msg.Text != "" {
			if s.sendClipboard(msg.Text, msg.Paste) {
				p.sendText(mustJSON(map[string]any{"t": "toast", "text": "已发送到手机"}))
			}
		}
	case "rescan":
		m.refreshDevices()
	}
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// ---------------------------------------------------------------------------
// HTTP / WS 入口

// mirrorRoutes 注册投屏相关路由（由 ui.go routes() 调用）。
func (a *uiApp) mirrorRoutes(mux *http.ServeMux) {
	m := a.mirror
	mux.HandleFunc("/api/mirror/devices", m.handleDevices)
	mux.HandleFunc("/api/mirror/connect", m.handleConnect)
	mux.HandleFunc("/api/mirror/disconnect", m.handleDisconnect)
	mux.HandleFunc("/api/mirror/push", m.handlePush)
	mux.HandleFunc("/api/mirror/push-device", m.handlePushDevice)
	mux.HandleFunc("/api/mirror/wireless", m.handleWireless)
	mux.HandleFunc("/api/mirror/connect-wifi", m.handleConnectWifi)
	mux.HandleFunc("/api/mirror/pair", m.handlePair)
	mux.HandleFunc("/api/mirror/scan-wifi", m.handleScanWifi)
	mux.HandleFunc("/api/app/pairs", m.handleAppPairs)
	mux.HandleFunc("/api/app/discover", m.handleAppDiscover)
	mux.HandleFunc("/api/app/pair/cancel", m.handleAppPairCancel)
	mux.HandleFunc("/api/app/pair/unpair", m.handleAppUnpair)
	mux.HandleFunc("/api/app/invite", m.handleAppInvite)
	mux.HandleFunc("/api/app/send", m.handleAppSend)
	mux.HandleFunc("/api/app/decline", m.handleAppDecline)
	mux.HandleFunc("/api/app/nearby/invite", m.handleAppNearbyInvite)
	mux.HandleFunc("/api/links", m.handleLinks)
	mux.HandleFunc("/api/links/send", m.handleLinkSend)
	mux.HandleFunc("/api/links/open", m.handleLinkOpen)
	mux.HandleFunc("/api/links/clear", m.handleLinkClear)
	mux.HandleFunc("/ws/mirror", m.handleWS)
}

func (m *mirrorManager) handleDevices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.Method == http.MethodPost {
		var req struct {
			Refresh bool `json:"refresh"`
		}
		_ = readJSON(r, &req)
	}
	m.refreshDevices()
	// 等刷新完成（最多 6 秒），让页面一次拿到最新列表
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		m.devMu.Lock()
		busy, upd := m.devBusy, m.devUpdated
		m.devMu.Unlock()
		if !busy && upd > 0 {
			break
		}
		time.Sleep(60 * time.Millisecond)
	}
	info := m.info()
	writeAPIOK(w, map[string]any{
		"devices":  info["devices"],
		"devError": info["devError"],
		"devBusy":  info["devBusy"],
	})
}

func (m *mirrorManager) handleConnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Serial     string `json:"serial"`
		MaxSize    int    `json:"maxSize"`
		NativeSize bool   `json:"nativeSize"`
		FPS        int    `json:"fps"`
		BitRate    int    `json:"bitRate"`
		Audio      bool   `json:"audio"`
		Restart    bool   `json:"restart"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	err := m.connect(req.Serial, mirrorOptions{
		MaxSize:    req.MaxSize,
		NativeSize: req.NativeSize,
		FPS:        req.FPS,
		BitRate:    req.BitRate,
		Audio:      req.Audio,
	}, req.Restart)
	if err != nil {
		m.setLastError(err.Error())
		writeAPIError(w, err)
		return
	}
	writeAPIOK(w, nil)
}

func (m *mirrorManager) handleDisconnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	_, _ = io.Copy(io.Discard, r.Body)
	m.stop("已断开投屏")
	writeAPIOK(w, nil)
}

func (m *mirrorManager) handlePush(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s := m.current()
	if s == nil || s.info()["state"] != "streaming" {
		writeAPIError(w, errors.New("请先连接手机并开始投屏，再把文件拖到画面上"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2<<30)
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		writeAPIError(w, fmt.Errorf("上传数据格式错误：%v", err))
		return
	}
	f, fh, err := r.FormFile("file")
	if err != nil {
		writeAPIError(w, errors.New("没有收到文件"))
		return
	}
	defer f.Close()
	name := cleanPushName(fh.Filename)

	// 手机端光埠快传 App 直连会话：不经过 adb，按自定义协议把文件分块发给手机保存。
	if s.app != nil {
		n, err := s.app.sendFile(name, fh.Size, f)
		if err != nil {
			msg := "发送到手机失败：" + err.Error()
			m.broadcastText(mustJSON(map[string]any{"t": "push", "ok": false, "kind": "file", "name": name, "error": msg}))
			writeAPIError(w, errors.New(msg))
			return
		}
		m.broadcastText(mustJSON(map[string]any{"t": "push", "ok": true, "kind": "file", "name": name, "dest": "手机「下载/Lumferry」", "size": n}))
		writeAPIOK(w, map[string]any{"name": name, "kind": "file", "dest": "手机「下载/Lumferry」", "size": n})
		return
	}

	tmp, err := os.CreateTemp("", "lb-mirror-push-*")
	if err != nil {
		writeAPIError(w, fmt.Errorf("创建临时文件失败：%v", err))
		return
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	n, err := io.Copy(tmp, f)
	_ = tmp.Close()
	if err != nil {
		writeAPIError(w, fmt.Errorf("保存上传文件失败：%v", err))
		return
	}
	serial := s.serial

	// APK 直接安装；安装失败则退回到保存到手机下载目录，免得文件白传
	if strings.HasSuffix(strings.ToLower(name), ".apk") {
		out, ierr := m.adbSerial(10*time.Minute, serial, "install", "-r", tmpPath)
		low := strings.ToLower(out)
		if ierr == nil && strings.Contains(low, "success") {
			m.broadcastText(mustJSON(map[string]any{"t": "push", "ok": true, "kind": "apk", "installed": true, "name": name, "size": n}))
			writeAPIOK(w, map[string]any{"name": name, "kind": "apk", "installed": true, "size": n})
			return
		}
		detail := adbErrText(out, ierr)
		if detail == "" {
			detail = "手机拒绝了安装"
		}
		dest := "/sdcard/Download/" + name
		if _, perr := m.adbSerial(10*time.Minute, serial, "push", tmpPath, dest); perr == nil {
			note := "自动安装失败（" + detail + "），已保存到手机「下载」目录"
			go m.adbSerial(15*time.Second, serial, "shell", "am broadcast -a android.intent.action.MEDIA_SCANNER_SCAN_FILE -d "+shellSingleQuote("file://"+dest))
			m.broadcastText(mustJSON(map[string]any{"t": "push", "ok": true, "kind": "file", "installed": false, "name": name, "dest": dest, "size": n, "note": note}))
			writeAPIOK(w, map[string]any{"name": name, "kind": "file", "installed": false, "dest": dest, "size": n, "note": note})
			return
		}
		msg := fmt.Sprintf("安装 APK 失败：%s", detail)
		m.broadcastText(mustJSON(map[string]any{"t": "push", "ok": false, "kind": "apk", "name": name, "error": msg}))
		writeAPIError(w, errors.New(msg))
		return
	}

	dest := "/sdcard/Download/" + name
	if _, err := m.adbSerial(30*time.Minute, serial, "push", tmpPath, dest); err != nil {
		msg := fmt.Sprintf("发送到手机失败：%s", err.Error())
		m.broadcastText(mustJSON(map[string]any{"t": "push", "ok": false, "kind": "file", "name": name, "error": msg}))
		writeAPIError(w, errors.New(msg))
		return
	}
	go m.adbSerial(15*time.Second, serial, "shell", "am broadcast -a android.intent.action.MEDIA_SCANNER_SCAN_FILE -d "+shellSingleQuote("file://"+dest))
	m.broadcastText(mustJSON(map[string]any{"t": "push", "ok": true, "kind": "file", "name": name, "dest": dest, "size": n}))
	writeAPIOK(w, map[string]any{"name": name, "kind": "file", "dest": dest, "size": n})
}

// pushLocalFileToDevice 把本机一个已暂存文件推送到 ADB 设备「下载」目录；APK 先尝试安装。
func (m *mirrorManager) pushLocalFileToDevice(serial, localPath, name string) (map[string]any, error) {
	st, err := os.Stat(localPath)
	if err != nil {
		return nil, fmt.Errorf("找不到文件：%v", err)
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("只能发送具体文件，不能发送文件夹")
	}
	name = cleanPushName(name)
	low := strings.ToLower(name)
	if strings.HasSuffix(low, ".apk") {
		out, ierr := m.adbSerial(10*time.Minute, serial, "install", "-r", localPath)
		olow := strings.ToLower(out)
		if ierr == nil && strings.Contains(olow, "success") {
			return map[string]any{"name": name, "kind": "apk", "installed": true, "size": st.Size()}, nil
		}
		detail := adbErrText(out, ierr)
		if detail == "" {
			detail = "手机拒绝了安装"
		}
		dest := "/sdcard/Download/" + name
		if _, perr := m.adbSerial(10*time.Minute, serial, "push", localPath, dest); perr == nil {
			note := "自动安装失败（" + detail + "），已保存到手机「下载」目录"
			go m.adbSerial(15*time.Second, serial, "shell", "am broadcast -a android.intent.action.MEDIA_SCANNER_SCAN_FILE -d "+shellSingleQuote("file://"+dest))
			return map[string]any{"name": name, "kind": "file", "installed": false, "dest": dest, "size": st.Size(), "note": note}, nil
		}
		return nil, fmt.Errorf("安装 APK 失败：%s", detail)
	}
	dest := "/sdcard/Download/" + name
	if _, err := m.adbSerial(30*time.Minute, serial, "push", localPath, dest); err != nil {
		return nil, fmt.Errorf("发送到手机失败：%s", adbErrText("", err))
	}
	go m.adbSerial(15*time.Second, serial, "shell", "am broadcast -a android.intent.action.MEDIA_SCANNER_SCAN_FILE -d "+shellSingleQuote("file://"+dest))
	return map[string]any{"name": name, "kind": "file", "dest": dest, "size": st.Size()}, nil
}

// handlePushDevice 从首页雷达直接给某台已授权 ADB 设备发送文件（不要求先打开投屏）。
// 支持两种请求：
//   - multipart/form-data：serial + file（拖拽/单文件上传）
//   - application/json：{serial, files:[本机暂存路径]}（发送台已上传队列，避免二次传输）
func (m *mirrorManager) handlePushDevice(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		var req struct {
			Serial string   `json:"serial"`
			Files  []string `json:"files"`
		}
		if err := readJSON(r, &req); err != nil {
			writeAPIError(w, err)
			return
		}
		serial := strings.TrimSpace(req.Serial)
		if !validSerial(serial) {
			writeAPIError(w, errors.New("设备标识不合法，请重新扫描设备"))
			return
		}
		if len(req.Files) == 0 {
			writeAPIError(w, errors.New("没有要发送的文件"))
			return
		}
		if len(req.Files) > 200 {
			writeAPIError(w, errors.New("一次最多发送 200 个文件"))
			return
		}
		results := make([]map[string]any, 0, len(req.Files))
		failed := 0
		firstErr := ""
		for _, p := range req.Files {
			base := filepath.Base(p)
			res, err := m.pushLocalFileToDevice(serial, p, base)
			if err != nil {
				failed++
				if firstErr == "" {
					firstErr = err.Error()
				}
				results = append(results, map[string]any{"name": base, "ok": false, "error": err.Error()})
				continue
			}
			res["ok"] = true
			results = append(results, res)
		}
		if failed > 0 {
			writeJSON(w, map[string]any{"ok": false, "error": fmt.Sprintf("%d 个文件发送失败：%s", failed, firstErr), "results": results, "failed": failed})
			return
		}
		writeAPIOK(w, map[string]any{"results": results, "count": len(results), "dest": "/sdcard/Download/"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2<<30)
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		writeAPIError(w, fmt.Errorf("上传数据格式错误：%v", err))
		return
	}
	serial := strings.TrimSpace(r.FormValue("serial"))
	if !validSerial(serial) {
		writeAPIError(w, errors.New("设备标识不合法，请重新扫描设备"))
		return
	}
	f, fh, err := r.FormFile("file")
	if err != nil {
		writeAPIError(w, errors.New("没有收到文件"))
		return
	}
	defer f.Close()
	name := cleanPushName(fh.Filename)
	tmp, err := os.CreateTemp("", "lb-device-push-*")
	if err != nil {
		writeAPIError(w, fmt.Errorf("创建临时文件失败：%v", err))
		return
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := io.Copy(tmp, f); err != nil {
		_ = tmp.Close()
		writeAPIError(w, fmt.Errorf("保存上传文件失败：%v", err))
		return
	}
	_ = tmp.Close()
	res, err := m.pushLocalFileToDevice(serial, tmpPath, name)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	writeAPIOK(w, res)
}

func (m *mirrorManager) handleWireless(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Serial string `json:"serial"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	addr, err := m.wireless(req.Serial)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	writeAPIOK(w, map[string]any{"addr": addr})
}

func (m *mirrorManager) handleConnectWifi(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Addr string `json:"addr"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	addr, err := m.connectWifi(req.Addr)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	writeAPIOK(w, map[string]any{"addr": addr})
}

func (m *mirrorManager) handlePair(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Addr string `json:"addr"`
		Code string `json:"code"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	if err := m.pair(req.Addr, req.Code); err != nil {
		writeAPIError(w, err)
		return
	}
	writeAPIOK(w, map[string]any{"paired": true})
}

func (m *mirrorManager) handleScanWifi(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	_, _ = io.Copy(io.Discard, r.Body)
	found := m.scanWifi()
	pairing := []string{}
	if m.app != nil && m.app.mdns != nil {
		for _, ep := range m.app.mdns.adbEndpoints() {
			if ep.Kind == "pairing" && ep.Addr != "" {
				pairing = append(pairing, ep.Addr)
			}
		}
	}
	writeAPIOK(w, map[string]any{"found": found, "pairing": pairing})
}

func (m *mirrorManager) handleWS(w http.ResponseWriter, r *http.Request) {
	c, err := wsUpgrade(w, r)
	if err != nil {
		return
	}
	p := &wsPeer{c: c, out: make(chan wsOut, 256), done: make(chan struct{})}
	m.addPeer(p)
	go p.writeLoop()

	// 初始快照
	p.sendText(mustJSON(map[string]any{"t": "state", "mirror": m.info()}))
	p.sendText(mustJSON(map[string]any{"t": "clips", "items": m.clipSnapshot()}))

	for {
		op, data, err := c.readMessage()
		if err != nil || op == 0x8 {
			break
		}
		if op != 0x1 {
			continue
		}
		m.handleClientMsg(p, data)
	}
	m.removePeer(p)
	p.close()
}
