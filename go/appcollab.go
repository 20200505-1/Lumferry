// SPDX-License-Identifier: GPL-3.0-only
//
// appcollab.go: 双端应用协同（光埠快传手机客户端 ⇄ 电脑客户端）。
// 两台设备都安装光埠快传并处于同一局域网时，手机端主动发现电脑并通过
// /ws/app 建立一条 WebSocket 长连接：手机发 H.264 视频帧、剪贴板、心跳，
// 电脑复用现有投屏页面显示画面并把鼠标/键盘/拖拽文件/剪贴板回传给手机。
//
// 协议与 docs/app-collab-protocol.md 保持一致，Android 与 HarmonyOS 客户端共用。
package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	appCollabProto         = 3
	appCollabDiscoveryPort = 53320
	appCollabDefaultPort   = 53319
	appCollabDiscoveryMsg  = "LUMFERRY_DISCOVER_V1"
	// appCollabSeekMsg 是电脑端主动搜索附近手机 App 的探测包；手机端监听 UDP 53320
	// 收到后立刻用 LUMFERRY_DISCOVER_V1:{t:"lumferry-phone"} 单播回应，电脑据此把手机放入雷达。
	appCollabSeekMsg = "LUMFERRY_PC_SEEK_V1"
	// appCollabInvitePort 是电脑首页拖拽已配对手机后发送低功耗 UDP 邀请的目标端口。
	// 手机端只把邀请当作「回连提示」，真正的连接仍走 /ws/app + E2EE 手持令牌认证。
	appCollabInvitePort = 53321
	appCollabInviteType = "lumferry-invite"

	appCollabMaxFrameSize = 4 << 20
	appCollabFileChunk    = 32 * 1024

	// appNearbyTTL 是「手机端光埠快传 App 正在附近」的存在有效期。
	// 手机 App 在前台约每 3–5 秒广播一次 LUMFERRY_DISCOVER_V1，电脑收到后
	// 立刻把未配对手机放到首页雷达的待配对圆球里；连续两三个周期没收到就下线。
	appNearbyTTL = 12 * time.Second
)

// appNearbyHello 是附近发现广播里携带的信息。旧版 App 用
// "LUMFERRY_DISCOVER_V1:{json}" 携带名称/型号；新版 App 改用匿名协议
// "LUMFERRY_NEARBY_V1:{v,t,tag,e,proto}"，不含设备名、型号、平台等任何可读信息。
type appNearbyHello struct {
	T        string `json:"t"`
	Name     string `json:"name"`
	Model    string `json:"model"`
	Platform string `json:"platform"`
	// Kind 是设备形态（phone / tablet）。匿名协议只在 t 字段里携带这个粗粒度类型，
	// 不携带设备名、型号或硬件标识。
	Kind string `json:"kind,omitempty"`
	W    int    `json:"w"`
	H    int    `json:"h"`
	// Tag 是 10 分钟轮换一次的匿名标签（16 位十六进制），仅在 Near=true 时可信。
	Tag   string `json:"tag"`
	Epoch int64  `json:"e"`
	Proto int    `json:"proto"`
	Near  bool   `json:"-"`
}

// appNearbyDevice 是电脑在当前局域网里刚刚听到的手机 App 存在记录（仅内存，不持久化）。
type appNearbyDevice struct {
	Host     string    `json:"host"`
	Name     string    `json:"name"`
	Model    string    `json:"model"`
	Platform string    `json:"platform"`
	Kind     string    `json:"kind,omitempty"` // phone / tablet / computer / device
	Tag      string    `json:"tag,omitempty"`
	Via      string    `json:"via,omitempty"` // wifi / wifi+ble / ble
	BLERssi  int       `json:"bleRssi,omitempty"`
	Seen     time.Time `json:"-"`
}

type appNearbyInfo struct {
	Host     string `json:"host"`
	Name     string `json:"name"`
	Model    string `json:"model"`
	Platform string `json:"platform"`
	Kind     string `json:"kind,omitempty"`
	Tag      string `json:"tag,omitempty"`
	Via      string `json:"via,omitempty"`
	BLERssi  int    `json:"bleRssi,omitempty"`
	Seen     int64  `json:"seen"`
}

// appBlePeer 是电脑蓝牙扫描到的匿名光埠信标（仅内存，30 秒过期）。
type appBlePeer struct {
	Tag   string `json:"tag"`
	Short string `json:"short"`
	Kind  string `json:"kind,omitempty"`
	RSSI  int    `json:"rssi"`
	Seen  int64  `json:"seen"`
}

var appCollabCaps = []string{"video", "control", "clipboard", "file", "link", "pair", "e2ee"}

// appCollabServer 在局域网监听手机端连接（独立端口，不暴露仅限本机的控制页面），
// 同时监听 UDP 发现请求，让手机端输入同一局域网即可自动找到电脑。
type appCollabServer struct {
	m *mirrorManager

	mu         sync.Mutex
	ln         net.Listener
	udp        *net.UDPConn
	srv        *http.Server
	port       int
	started    bool
	closed     bool
	stop       chan struct{}
	nearby     map[string]*appNearbyDevice
	blePeers   map[string]*appBlePeer
	lastOwnTag string
	// blePublishing/bleStatus 表示蓝牙匿名信标是否正在发布以及最近一次状态说明（只读给本机页面）。
	blePublishing bool
	bleStatus     string
}

func newAppCollabServer(m *mirrorManager) *appCollabServer {
	return &appCollabServer{
		m: m, stop: make(chan struct{}),
		nearby: map[string]*appNearbyDevice{}, blePeers: map[string]*appBlePeer{},
	}
}

func (as *appCollabServer) pcName() string {
	if as.m != nil && as.m.app != nil && strings.TrimSpace(as.m.app.devName) != "" {
		return strings.TrimSpace(as.m.app.devName)
	}
	if h, err := os.Hostname(); err == nil && h != "" {
		return h
	}
	return "Lumferry PC"
}

// handler 组装手机 App 协同端口（默认 53319）上的路由：WebSocket 协同/文件通道与手机端可直接访问的小接口。
// 注意手机端忽略文件接收时请求的是邀请包里的同一端口（本端口），因此 /api/app/decline 必须注册在这里，
// 不能只注册在主界面 API 端口上，否则真实手机点「忽略」会得到 404、电脑端只能干等确认超时。
func (as *appCollabServer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/ws/app", as.m.handleAppWS)
	// /ws/transfer：系统分享面板发起的轻量文件/链接通道，不建立投屏会话、不录制屏幕。
	mux.HandleFunc("/ws/transfer", as.m.handleAppTransferWS)
	mux.HandleFunc("/api/app/decline", as.m.handleAppDecline)
	mux.HandleFunc("/api/app/nearby/invite", as.m.handleAppNearbyInvite)
	mux.HandleFunc("/api/app/ping", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "app": "lumferry", "v": appCollabProto, "name": as.pcName(), "pair": true, "e2ee": true,
		})
	})
	return mux
}

func (as *appCollabServer) start() error {
	if as == nil || as.m == nil {
		return nil
	}
	as.mu.Lock()
	if as.started || as.closed {
		as.mu.Unlock()
		if as.closed {
			return errors.New("协同服务已关闭")
		}
		return nil
	}
	as.mu.Unlock()

	var ln net.Listener
	var port int
	var err error
	for p := appCollabDefaultPort; p < appCollabDefaultPort+20; p++ {
		ln, err = net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", p))
		if err == nil {
			port = p
			break
		}
	}
	if ln == nil {
		return fmt.Errorf("启动应用协同服务失败：%v", err)
	}

	srv := &http.Server{Handler: as.handler()}

	udp, uerr := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: appCollabDiscoveryPort})
	if uerr != nil && as.m.app != nil {
		// UDP 端口偶发被占（另一个实例/防火墙）时仍保留 TCP 协同，手机可用 IP 直连。
		as.m.setLastError("应用协同发现端口不可用，可用 IP 直连：" + uerr.Error())
	}

	as.mu.Lock()
	as.ln = ln
	as.port = port
	as.srv = srv
	as.udp = udp
	as.started = true
	as.mu.Unlock()

	go func() {
		_ = srv.Serve(ln)
	}()
	if udp != nil {
		go as.serveDiscovery(udp)
		go as.activeSeekLoop()
	}
	go as.nearbyJanitor()
	as.startNearbyDiscovery()
	return nil
}

// activeSeekLoop 周期性主动广播搜索包：手机端光埠快传 App 只要打开（或协同后台保活），
// 收到后会单播回报设备信息，无需在手机端先点扫描。
func (as *appCollabServer) activeSeekLoop() {
	as.broadcastSeekOnce()
	t := time.NewTicker(3 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-as.stop:
			return
		case <-t.C:
			as.broadcastSeekOnce()
		}
	}
}

// broadcastSeekOnce 向全局广播与各活动网卡广播地址发送一次 appCollabSeekMsg。
func (as *appCollabServer) broadcastSeekOnce() {
	if as == nil {
		return
	}
	as.mu.Lock()
	udp := as.udp
	port := as.port
	closed := as.closed
	as.mu.Unlock()
	if udp == nil || port <= 0 || closed {
		return
	}
	targets := map[string]bool{fmt.Sprintf("255.255.255.255:%d", appCollabDiscoveryPort): true}
	if as.m != nil && as.m.app != nil {
		for _, l := range as.m.app.activeLANs() {
			if l == nil || l.Broadcast == nil || l.Broadcast.IsUnspecified() {
				continue
			}
			targets[fmt.Sprintf("%s:%d", l.Broadcast.String(), appCollabDiscoveryPort)] = true
		}
	}
	payload := []byte(appCollabSeekMsg)
	for target := range targets {
		addr, err := net.ResolveUDPAddr("udp4", target)
		if err != nil || addr == nil {
			continue
		}
		_ = udp.SetWriteDeadline(time.Now().Add(400 * time.Millisecond))
		_, _ = udp.WriteToUDP(payload, addr)
	}
}

// stop 供关闭/测试调用：关闭 TCP、UDP 与发现循环。
func (as *appCollabServer) stopServer() {
	if as == nil {
		return
	}
	as.mu.Lock()
	if as.closed {
		as.mu.Unlock()
		return
	}
	as.closed = true
	close(as.stop)
	srv, ln, udp := as.srv, as.ln, as.udp
	as.mu.Unlock()
	if srv != nil {
		_ = srv.Close()
	}
	if ln != nil {
		_ = ln.Close()
	}
	if udp != nil {
		_ = udp.Close()
	}
}

func (as *appCollabServer) info() map[string]any {
	if as == nil {
		return nil
	}
	as.mu.Lock()
	ip := ""
	if as.m != nil && as.m.app != nil {
		if pl := as.m.app.primaryLAN(); pl != nil {
			ip = pl.Address
		}
	}
	out := map[string]any{
		"listening":     as.started && !as.closed,
		"port":          as.port,
		"discoveryPort": appCollabDiscoveryPort,
		"address":       ip,
		"proto":         appCollabProto,
		"pairRequired":  true,
		"nearby":        as.nearbyListLocked(time.Now()),
		"ble": map[string]any{
			"publishing": as.blePublishing,
			"status":     as.bleStatus,
			"peers":      as.blePeersListLocked(time.Now()),
		},
	}
	as.mu.Unlock()
	out["identity"] = nearbyIdentitySnapshot()
	if as.m != nil && as.m.pairs != nil {
		out["pairing"] = as.m.pairs.snapshotPending()
		out["paired"] = as.m.pairs.listDevices()
	}
	return out
}

// blePeersListLocked 返回最近 30 秒内听到的匿名蓝牙信标；调用方须持有 as.mu。
func (as *appCollabServer) blePeersListLocked(now time.Time) []appBlePeer {
	out := make([]appBlePeer, 0, len(as.blePeers))
	for _, p := range as.blePeers {
		if p == nil || now.Sub(time.UnixMilli(p.Seen)) > 30*time.Second {
			continue
		}
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].RSSI != out[j].RSSI {
			return out[i].RSSI > out[j].RSSI
		}
		return out[i].Tag < out[j].Tag
	})
	return out
}

// nearbyKindLabel 把设备形态转成统一的 kind 值。
func nearbyKindLabel(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "tablet", "pad", "平板":
		return "tablet"
	case "computer", "pc", "desktop", "windows", "laptop", "电脑":
		return "computer"
	case "tv", "television", "电视", "智慧屏":
		return "tv"
	case "phone", "mobile", "手机":
		return "phone"
	default:
		return ""
	}
}

var (
	// 华为 / 荣耀平板：GOT-W09、WGR-W09、DBY-W09、HEY2-W09、GOT-AL19 等 W09/W19/W29/AL09/AL19 后缀。
	nearbyTabletHuaweiRe = regexp.MustCompile(`\b[a-z0-9]{1,6}-(?:w09|w19|w29|w39|w59|al09|al19|al29|al39)\b`)
	// 三星 Galaxy Tab：SM-T（Tab A/S）、SM-X（Tab S8/S9 等）、SM-P（带 S Pen 的旧款平板）。
	nearbyTabletSamsungRe = regexp.MustCompile(`\bsm-(?:t|x|p)[a-z0-9]{2,8}\b`)
	// 小米 / Redmi 平板：23043RP34C、23073RPBFC、2405CRPFDC、2410CRP4CC 等带 RP 段的型号。
	nearbyTabletXiaomiRe = regexp.MustCompile(`\b\d{4,5}[a-z0-9]{0,4}rp[a-z0-9]{2,5}\b`)
	// 小米平板 5、Redmi Pad 等较早未带 RP 段的型号。
	nearbyTabletXiaomiLegacyRe = regexp.MustCompile(`\b(?:21051191|m2105k81|22081283|1806109)[a-z0-9]{0,5}\b`)
	// OPPO Pad / 一加平板：OPD2101、OPD2201、OPD2203、OPD2506 等。
	nearbyTabletOppoRe = regexp.MustCompile(`\bopd\d{4}\b`)
	// vivo Pad（PA2170 / PA2373）与 iQOO Pad（iPA2375 / iPA2451）。
	nearbyTabletVivoRe = regexp.MustCompile(`\b(?:ipa|pa)\d{4}\b`)
	// realme Pad / 真我平板：RMP2102、RMP2108、RMP2204RU、RMP2402 等。
	nearbyTabletRealmeRe = regexp.MustCompile(`\brmp\d{4}[a-z0-9]{0,3}\b`)
	// 联想小新 / YOGA / 拯救者平板：TB-J606F、TB320FC、TB-9707F、YT3-X90F 等。
	nearbyTabletLenovoRe = regexp.MustCompile(`\btb-?[a-z0-9]{3,7}\b|\byt[a-z0-9]*-[a-z0-9]{2,6}\b`)
	// 亚马逊 Fire HD / Fire Max 平板：KFTRWI、KFMEWI、KFONWI 等。
	nearbyTabletFireRe = regexp.MustCompile(`\bkf[a-z]{2,6}wi\b`)
	nearbyTabletTabRe  = regexp.MustCompile(`\btab[a-z]?\d*\b`)
	nearbyTVWordRe     = regexp.MustCompile(`(^|[^a-z])(tv|television)([^a-z]|$)`)
)

// nearbyKindEvidence 根据设备名称或硬件型号给出强形态证据，覆盖主流厂商的型号命名：
// 平板看 Pad / Tab / 平板 名称与三星 SM-T/X/P、小米 RP 段、OPPO OPD####、vivo/iQOO PA####、
// realme RMP####、联想 TB-/YT-、华为 W09/AL09 系列等；电脑看 MacBook / MateBook / ThinkPad / Surface 等；
// 电视看 TV / 电视 / 智慧屏 / 投影 / Redmi MAX。只在有明确证据时返回，供上层覆盖对端默认上报的 phone。
func nearbyKindEvidence(name, model string) string {
	text := strings.ToLower(strings.TrimSpace(name + " " + model))
	if text == "" {
		return ""
	}
	if strings.Contains(text, "电视") || strings.Contains(text, "智慧屏") || strings.Contains(text, "投影") ||
		strings.Contains(text, "projector") || strings.Contains(text, "redmi max") || nearbyTVWordRe.MatchString(text) {
		return "tv"
	}
	for _, needle := range []string{"macbook", "imac", "mac mini", "mac studio", "mac pro", "macos",
		"redmibook", "xiaomibook", "xiaomi book", "huaweibook", "huawei book", "matebook",
		"magicbook", "honor book", "galaxy book", "chromebook", "pixelbook", "chromebox",
		"thinkpad", "thinkbook", "thinkcentre", "thinkstation", "ideapad",
		"surface pro", "surface go", "surface laptop", "surface book", "surface studio",
		"notebook", "laptop", "desktop", "workstation", "2in1", "二合一", "windows", "linux",
		"电脑", "笔记本", "台式", "工作站", " pc",
		"xps", "inspiron", "latitude", "precision", "alienware", "elitebook", "probook", "spectre", " envy", "pavilion", " omen",
		"zenbook", "vivobook", "expertbook", "rog zephyrus", "rog strix", " aspire", "predator"} {
		if strings.Contains(" "+text, needle) {
			return "computer"
		}
	}
	// “pad” 放在电脑关键词之后判断：ThinkPad 已先归为电脑，MatePad / MagicPad / 小新Pad / iPad / OPPO Pad 等都归为平板。
	if strings.Contains(text, "pad") || strings.Contains(text, "平板") || strings.Contains(text, "tablet") ||
		strings.Contains(text, "kindle") || strings.Contains(text, "fire hd") || strings.Contains(text, "fire max") ||
		strings.Contains(text, "fire tablet") || nearbyTabletTabRe.MatchString(text) ||
		nearbyTabletHuaweiRe.MatchString(text) || nearbyTabletSamsungRe.MatchString(text) ||
		nearbyTabletXiaomiRe.MatchString(text) || nearbyTabletXiaomiLegacyRe.MatchString(text) ||
		nearbyTabletOppoRe.MatchString(text) || nearbyTabletVivoRe.MatchString(text) ||
		nearbyTabletRealmeRe.MatchString(text) || nearbyTabletLenovoRe.MatchString(text) ||
		nearbyTabletFireRe.MatchString(text) {
		return "tablet"
	}
	return ""
}

// nearbyKindFromIdentity 依据显式 kind、名称和型号推断设备形态。
// 明确上报的 tablet / computer / tv 直接采信；手机端默认上报的 phone 若与型号证据冲突
// （例如把旗舰平板默认当成手机），以硬件证据为准。只用于界面图标/文案区分，不写入匿名信标。
func nearbyKindFromIdentity(kind, name, model string) string {
	k := nearbyKindLabel(kind)
	if k == "tablet" || k == "computer" || k == "tv" {
		return k
	}
	if ev := nearbyKindEvidence(name, model); ev != "" {
		return ev
	}
	return "phone"
}

func nearbyKindText(kind string) string {
	switch nearbyKindLabel(kind) {
	case "tablet":
		return "平板"
	case "computer":
		return "电脑"
	case "tv":
		return "电视"
	case "phone":
		return "手机"
	default:
		return "设备"
	}
}

// nearbyListLocked 返回当前仍在线的附近设备（Wi-Fi 发现 + 仅蓝牙发现的匿名信标）。
// 调用方须持有 as.mu。
func (as *appCollabServer) nearbyListLocked(now time.Time) []appNearbyInfo {
	out := make([]appNearbyInfo, 0, len(as.nearby))
	seenTags := make(map[string]bool, len(as.nearby))
	for _, n := range as.nearby {
		if n == nil || now.Sub(n.Seen) > appNearbyTTL {
			continue
		}
		kind := nearbyKindFromIdentity(n.Kind, n.Name, n.Model)
		if n.Tag != "" {
			seenTags[n.Tag] = true
		}
		out = append(out, appNearbyInfo{
			Host: n.Host, Name: n.Name, Model: n.Model, Platform: n.Platform, Kind: kind,
			Tag: n.Tag, Via: n.Via, BLERssi: n.BLERssi, Seen: n.Seen.UnixMilli(),
		})
	}
	// 仅通过蓝牙听到、但 Wi-Fi 广播尚未到达（或路由器隔离了广播）的光埠设备：
	// 仍然放入附近列表，界面标为「仅蓝牙发现」，等待 Wi-Fi 到达后再合并成可配对圆球。
	for _, p := range as.blePeers {
		if p == nil || now.Sub(time.UnixMilli(p.Seen)) > 30*time.Second || seenTags[p.Tag] {
			continue
		}
		kind := nearbyKindLabel(p.Kind)
		if kind != "phone" && kind != "tablet" {
			kind = "device"
		}
		out = append(out, appNearbyInfo{
			Host: "", Name: "光埠快传" + nearbyKindText(kind) + " · " + nearbyTagShort(p.Tag),
			Platform: "android", Kind: kind, Tag: p.Tag, Via: "ble", BLERssi: p.RSSI, Seen: p.Seen,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Seen != out[j].Seen {
			return out[i].Seen > out[j].Seen
		}
		if out[i].Host != out[j].Host {
			return out[i].Host < out[j].Host
		}
		return out[i].Tag < out[j].Tag
	})
	return out
}

func (as *appCollabServer) nearbyList() []appNearbyInfo {
	if as == nil {
		return nil
	}
	as.mu.Lock()
	defer as.mu.Unlock()
	return as.nearbyListLocked(time.Now())
}

// parseNearbyHello 从发现探测文本中提取设备信息。
// 支持：
//   - 新版匿名协议 "LUMFERRY_NEARBY_V1:{v,t,tag,e,proto}"，只采信轮换标签，不采信任何名称/型号字段；
//   - 旧版 "LUMFERRY_DISCOVER_V1"（无附带信息）以及 "LUMFERRY_DISCOVER_V1:{t,name,model,platform}"（兼容旧 App）。
func parseNearbyHello(msg string) appNearbyHello {
	s := strings.TrimSpace(msg)
	if strings.HasPrefix(s, nearbyBeaconMsg+":") {
		rest := strings.TrimSpace(strings.TrimPrefix(s, nearbyBeaconMsg+":"))
		if !strings.HasPrefix(rest, "{") {
			return appNearbyHello{}
		}
		var h appNearbyHello
		if err := json.Unmarshal([]byte(rest), &h); err != nil {
			return appNearbyHello{}
		}
		h.Tag = strings.ToLower(strings.TrimSpace(h.Tag))
		if !nearbyValidHex(h.Tag, nearbyTagBytes) {
			return appNearbyHello{}
		}
		h.Near = true
		// 匿名协议不允许携带名称/型号/平台，即使对端硬塞也忽略，避免泄露面扩大。
		h.Name, h.Model, h.Platform = "", "", ""
		// 只保留粗粒度设备形态（phone / tablet）用于图标与名称；旧版没有 kind 时默认手机。
		h.Kind = nearbyKindLabel(h.T)
		if h.Kind != "phone" && h.Kind != "tablet" {
			h.Kind = "phone"
		}
		h.T = h.Kind
		return h
	}
	rest := strings.TrimSpace(strings.TrimPrefix(s, appCollabDiscoveryMsg))
	rest = strings.TrimSpace(strings.TrimPrefix(rest, ":"))
	if rest == "" || !strings.HasPrefix(rest, "{") {
		return appNearbyHello{}
	}
	var h appNearbyHello
	if err := json.Unmarshal([]byte(rest), &h); err != nil {
		return appNearbyHello{}
	}
	h.Name = strings.TrimSpace(h.Name)
	h.Model = strings.TrimSpace(h.Model)
	h.Platform = strings.TrimSpace(h.Platform)
	h.Kind = nearbyKindFromIdentity(h.Kind, h.Name, h.Model)
	if len([]rune(h.Name)) > 40 {
		h.Name = string([]rune(h.Name)[:40])
	}
	if len([]rune(h.Model)) > 40 {
		h.Model = string([]rune(h.Model)[:40])
	}
	if len([]rune(h.Platform)) > 16 {
		h.Platform = string([]rune(h.Platform)[:16])
	}
	return h
}

// noteNearby 记录一台刚发来 App 发现探测的手机，并返回是否需要推送状态刷新。
func (as *appCollabServer) noteNearby(host string, hello appNearbyHello) bool {
	if as == nil || host == "" {
		return false
	}
	now := time.Now()
	changed := false
	as.mu.Lock()
	if as.closed {
		as.mu.Unlock()
		return false
	}
	if as.nearby == nil {
		as.nearby = map[string]*appNearbyDevice{}
	}
	n, existed := as.nearby[host]
	if !existed || n == nil || now.Sub(n.Seen) > appNearbyTTL {
		n = &appNearbyDevice{Host: host, Seen: now}
		as.nearby[host] = n
		existed = false
		changed = true
	}
	if hello.Near {
		// 新版匿名协议：界面只用「光埠快传平板/手机 · 标签指纹」区分，不显示也不接收设备名/型号。
		kind := nearbyKindLabel(hello.Kind)
		if kind != "tablet" {
			kind = "phone"
		}
		name := "光埠快传" + nearbyKindText(kind) + " · " + nearbyTagShort(hello.Tag)
		if n.Name != name {
			n.Name = name
			changed = true
		}
		if n.Kind != kind {
			n.Kind = kind
			changed = true
		}
		if n.Platform != "android" {
			n.Platform = "android"
			changed = true
		}
		if n.Model != "" {
			n.Model = ""
			changed = true
		}
		if n.Tag != hello.Tag {
			n.Tag = hello.Tag
			changed = true
		}
		via, rssi := as.bleViaLocked(hello.Tag, now)
		if n.Via != via {
			n.Via = via
			changed = true
		}
		if n.BLERssi != rssi {
			n.BLERssi = rssi
			changed = true
		}
	} else {
		legacyKind := nearbyKindFromIdentity(hello.Kind, hello.Name, hello.Model)
		if hello.Name != "" && n.Name != hello.Name {
			n.Name = hello.Name
			changed = true
		}
		if n.Kind != legacyKind {
			n.Kind = legacyKind
			changed = true
		}
		if hello.Model != "" && n.Model != hello.Model {
			n.Model = hello.Model
			changed = true
		}
		if hello.Platform != "" && n.Platform != hello.Platform {
			n.Platform = hello.Platform
			changed = true
		}
		if !existed && n.Name == "" {
			// 旧版 App 只发纯文本探测：先用平台默认名，配对成功后会换成真实设备名。
			n.Name = "光埠快传" + nearbyKindText(legacyKind)
		}
		if n.Via != "wifi" {
			n.Via = "wifi"
			changed = true
		}
	}
	n.Seen = now
	as.mu.Unlock()
	if changed && as.m != nil {
		as.m.publish()
	}
	return changed
}

// bleViaLocked 根据最新蓝牙信标判断某匿名标签是否同时被蓝牙听到；调用方须持有 as.mu。
func (as *appCollabServer) bleViaLocked(tag string, now time.Time) (string, int) {
	via, rssi := "wifi", 0
	if tag == "" || as.blePeers == nil {
		return via, rssi
	}
	if p := as.blePeers[tag]; p != nil && now.Sub(time.UnixMilli(p.Seen)) <= 30*time.Second {
		return "wifi+ble", p.RSSI
	}
	return via, rssi
}

// noteBlePeer 记录一次蓝牙扫描听到的光埠匿名标签（rssi 取更强的一次）。
// 如果同一标签已经通过 Wi-Fi 广播出现，就把该设备的发现方式升级为 wifi+ble 并刷新界面。
func (as *appCollabServer) noteBlePeer(tag string, rssi int) {
	as.noteBlePeerKind(tag, rssi, "")
}

// noteBlePeerKind 同 noteBlePeer，并记录信标声明的设备形态（phone / tablet）。
func (as *appCollabServer) noteBlePeerKind(tag string, rssi int, kind string) {
	tag = strings.ToLower(strings.TrimSpace(tag))
	if as == nil || !nearbyValidHex(tag, nearbyTagBytes) {
		return
	}
	now := time.Now()
	if tag == nearbyTagHex() {
		return // 忽略自己（部分蓝牙栈会回环本机广播）
	}
	kind = nearbyKindLabel(kind)
	if kind == "computer" {
		kind = "computer"
	}
	changed := false
	as.mu.Lock()
	if as.closed {
		as.mu.Unlock()
		return
	}
	if as.blePeers == nil {
		as.blePeers = map[string]*appBlePeer{}
	}
	p := as.blePeers[tag]
	if p == nil {
		p = &appBlePeer{Tag: tag, Short: nearbyTagShort(tag), Kind: kind, RSSI: rssi, Seen: now.UnixMilli()}
		as.blePeers[tag] = p
		changed = true
	} else {
		if rssi > p.RSSI {
			p.RSSI = rssi
			changed = true
		}
		if kind != "" && p.Kind != kind {
			p.Kind = kind
			changed = true
		}
		p.Seen = now.UnixMilli()
	}
	for _, n := range as.nearby {
		if n == nil || n.Tag != tag {
			continue
		}
		if n.Via != "wifi+ble" {
			n.Via = "wifi+ble"
			changed = true
		}
		if n.BLERssi != p.RSSI {
			n.BLERssi = p.RSSI
			changed = true
		}
		// 旧版 Wi-Fi 广播没带形态时，可用蓝牙信标里的形态补全（仅限手机/平板）。
		if (kind == "tablet" || kind == "phone") && n.Kind != kind {
			n.Kind = kind
			n.Name = "光埠快传" + nearbyKindText(kind) + " · " + nearbyTagShort(n.Tag)
			changed = true
		}
	}
	as.mu.Unlock()
	if changed && as.m != nil {
		as.m.publish()
	}
}

// setBLEStatus 记录蓝牙匿名信标发布/扫描状态，供本机页面展示。
func (as *appCollabServer) setBLEStatus(text string, publishing bool) {
	if as == nil {
		return
	}
	as.mu.Lock()
	changed := as.bleStatus != text || as.blePublishing != publishing
	as.bleStatus = text
	as.blePublishing = publishing
	as.mu.Unlock()
	if changed && as.m != nil {
		as.m.publish()
	}
}

// nearbyJanitor 周期性清理超过有效期的手机存在记录，让首页雷达上的圆球能自动消失。
func (as *appCollabServer) nearbyJanitor() {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-as.stop:
			return
		case now := <-t.C:
			removed := false
			ownTag := nearbyTagHex()
			as.mu.Lock()
			// 光埠匿名标签按 10 分钟时间片同步轮换：本机标签变化时丢弃旧的蓝牙扫描缓存，
			// 防止上一轮的旧标签残留成「仅蓝牙发现」的幽灵圆球。
			if as.lastOwnTag != "" && as.lastOwnTag != ownTag {
				for tag, p := range as.blePeers {
					if p != nil {
						delete(as.blePeers, tag)
						removed = true
					}
				}
			}
			as.lastOwnTag = ownTag
			for host, n := range as.nearby {
				if n == nil || now.Sub(n.Seen) > appNearbyTTL {
					delete(as.nearby, host)
					removed = true
				}
			}
			for tag, p := range as.blePeers {
				if p == nil || now.Sub(time.UnixMilli(p.Seen)) > 30*time.Second {
					delete(as.blePeers, tag)
					removed = true
				}
			}
			as.mu.Unlock()
			if removed && as.m != nil {
				as.m.publish()
			}
		}
	}
}

func (as *appCollabServer) serveDiscovery(udp *net.UDPConn) {
	buf := make([]byte, 1024)
	for {
		select {
		case <-as.stop:
			return
		default:
		}
		_ = udp.SetReadDeadline(time.Now().Add(15 * time.Second))
		n, addr, err := udp.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-as.stop:
				return
			default:
				if ne, ok := err.(net.Error); ok && ne.Timeout() {
					continue
				}
				return
			}
		}
		msg := strings.TrimSpace(string(buf[:n]))
		isNearby := strings.HasPrefix(msg, nearbyBeaconMsg+":")
		if !isNearby && msg != appCollabDiscoveryMsg && !strings.HasPrefix(msg, appCollabDiscoveryMsg+":") {
			continue
		}
		as.mu.Lock()
		port := as.port
		closed := as.closed
		as.mu.Unlock()
		if closed || port <= 0 {
			continue
		}
		hello := parseNearbyHello(msg)
		if isNearby && (hello.Tag == "" || hello.T == "lumferry-pc") {
			continue // 无效/伪造的匿名信标不回复，避免被用来放大流量或探测
		}
		// 旧版 App 会用带名称的 LUMFERRY_DISCOVER_V1:{json} 广播；裸探测和新版匿名协议
		// 都不带设备名，电脑端也只回匿名握手字段，不在局域网广播电脑名。
		legacyNamed := !isNearby && hello.T != "lumferry-pc" && (hello.Name != "" || hello.Model != "" || hello.Platform != "")
		if hello.T != "lumferry-pc" {
			as.noteNearby(addr.IP.String(), hello)
		}
		var reply map[string]any
		if legacyNamed {
			reply = map[string]any{
				"t": "lumferry-pc", "v": appCollabProto, "name": as.pcName(),
				"port": port, "ws": "/ws/app", "platform": "windows",
				"caps": appCollabCaps, "e2ee": true, "pair": true,
			}
		} else {
			pcTag := nearbyTagHex()
			if pcTag == "" {
				continue
			}
			reply = map[string]any{
				"t": "lumferry-pc", "v": appCollabProto, "port": port, "ws": "/ws/app",
				"proto": nearbyIdentityVersion, "tag": pcTag, "e": nearbyTagEpoch(),
				"e2ee": true, "pair": true, "nearby": true,
			}
		}
		payload, _ := json.Marshal(reply)
		// 发现 socket 与主动搜索循环共用：搜索循环会设置 400ms 写超时，这里每次回复前
		// 必须重新设置一个新鲜的写超时，否则过了 400ms 后所有单播回复都会直接 i/o timeout。
		_ = udp.SetWriteDeadline(time.Now().Add(300 * time.Millisecond))
		_, _ = udp.WriteToUDP(payload, addr)
	}
}

// appInvitePacket 构造发往已配对手机的 UDP 协同邀请（只含提示信息，无令牌/密钥）。
func appInvitePacket(deviceID, pcName string, port int, nonce string) []byte {
	return appInvitePacketWith(deviceID, pcName, "/ws/app", port, nonce, nil)
}

// appInvitePacketWith 在基础邀请上附加用途字段（如发送文件时的 purpose/job，或指定 /ws/transfer）。
func appInvitePacketWith(deviceID, pcName, wsPath string, port int, nonce string, extra map[string]any) []byte {
	if strings.TrimSpace(wsPath) == "" {
		wsPath = "/ws/app"
	}
	msg := map[string]any{
		"t": appCollabInviteType, "v": 1, "deviceId": deviceID, "name": pcName,
		"port": port, "ws": wsPath, "nonce": nonce, "e2ee": true,
	}
	for k, v := range extra {
		if k == "t" || k == "deviceId" || k == "port" {
			continue
		}
		msg[k] = v
	}
	payload, _ := json.Marshal(msg)
	return payload
}

// sendInvite 向局域网广播已配对手机可识别的 UDP 邀请包，返回成功发出的份数。
// 不建立连接、不传令牌：手机端匹配到自己的配对令牌后才主动回连 /ws/app。
func (as *appCollabServer) sendInvite(dev appPairDevice) int {
	return as.sendInviteExtra(dev, "/ws/app", nil)
}

// sendInviteExtra 发送带附加用途字段的邀请（例如 purpose:"files" 让已配对手机在不共享屏幕的情况下回连 /ws/transfer 收文件）。
func (as *appCollabServer) sendInviteExtra(dev appPairDevice, wsPath string, extra map[string]any) int {
	if as == nil || strings.TrimSpace(dev.ID) == "" {
		return 0
	}
	as.mu.Lock()
	port := as.port
	closed := as.closed
	as.mu.Unlock()
	if closed || port <= 0 {
		return 0
	}
	payload := appInvitePacketWith(dev.ID, as.pcName(), wsPath, port, appPairRandomHex(8), extra)
	targets := map[string]bool{fmt.Sprintf("255.255.255.255:%d", appCollabInvitePort): true}
	if as.m != nil && as.m.app != nil {
		for _, l := range as.m.app.activeLANs() {
			if l == nil || l.Broadcast == nil || l.Broadcast.IsUnspecified() {
				continue
			}
			targets[fmt.Sprintf("%s:%d", l.Broadcast.String(), appCollabInvitePort)] = true
		}
	}
	sent := 0
	for round := 0; round < 2; round++ {
		for target := range targets {
			conn, err := net.DialTimeout("udp4", target, 400*time.Millisecond)
			if err != nil {
				continue
			}
			_ = conn.SetWriteDeadline(time.Now().Add(500 * time.Millisecond))
			if _, werr := conn.Write(payload); werr == nil {
				sent++
			}
			_ = conn.Close()
		}
	}
	return sent
}

func parseNearbyInviteHost(host string) net.IP {
	ip := net.ParseIP(strings.TrimSpace(host))
	if ip == nil || ip.To4() == nil || !ip.IsPrivate() {
		return nil
	}
	return ip
}

// handleAppDiscover 供首页「重新扫描」按钮主动搜索附近的手机 App。
func (m *mirrorManager) handleAppDiscover(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if m == nil || m.appCollab == nil {
		writeAPIError(w, errors.New("App 协同服务未启动"))
		return
	}
	go m.appCollab.broadcastSeekOnce()
	writeAPIOK(w, map[string]any{"searching": true, "nearby": m.appCollab.nearbyList()})
}

// handleAppNearbyInvite 供首页雷达上的「待配对 App」圆球点击/拖拽时调用：
// 只向刚刚广播过存在感的手机 IP 发送一条 UDP 协同邀请（无令牌、无密钥），
// 新版手机 App 收到后会立刻打开配对流程并回连 /ws/app；旧版 App 则按界面提示手动点「开始协同」。
func (m *mirrorManager) handleAppNearbyInvite(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Host string `json:"host"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	host := strings.TrimSpace(req.Host)
	if parseNearbyInviteHost(host) == nil {
		writeAPIError(w, errors.New("设备地址无效"))
		return
	}
	if m == nil || m.appCollab == nil {
		writeAPIError(w, errors.New("App 协同服务未启动"))
		return
	}
	as := m.appCollab
	now := time.Now()
	as.mu.Lock()
	n, ok := as.nearby[host]
	found := ok && n != nil && now.Sub(n.Seen) <= appNearbyTTL
	port := as.port
	closed := as.closed
	name := ""
	if found {
		name = n.Name
	}
	as.mu.Unlock()
	if closed || port <= 0 {
		writeAPIError(w, errors.New("App 协同服务未就绪"))
		return
	}
	if !found {
		writeAPIError(w, errors.New("这台设备刚刚离线了，请确认设备端光埠快传 App 在前台且与电脑在同一 Wi-Fi"))
		return
	}
	payload, _ := json.Marshal(map[string]any{
		"t": appCollabInviteType, "v": 1, "name": as.pcName(), "port": port,
		"ws": "/ws/app", "start": true, "nearby": true, "e2ee": true,
	})
	target := net.JoinHostPort(host, strconv.Itoa(appCollabInvitePort))
	sent := 0
	for round := 0; round < 2; round++ {
		conn, err := net.DialTimeout("udp4", target, 400*time.Millisecond)
		if err != nil {
			continue
		}
		_ = conn.SetWriteDeadline(time.Now().Add(500 * time.Millisecond))
		if _, werr := conn.Write(payload); werr == nil {
			sent++
		}
		_ = conn.Close()
	}
	if sent == 0 {
		writeAPIError(w, fmt.Errorf("向设备 %s 发送协同邀请失败", host))
		return
	}
	writeAPIOK(w, map[string]any{"host": host, "name": name, "sent": sent})
}

// appCollabHello 是手机端连接后的第一条明文文本消息（只携带端到端加密公钥与设备信息）。
type appCollabHello struct {
	T        string `json:"t"`
	V        int    `json:"v"`
	Name     string `json:"name"`
	Model    string `json:"model"`
	Platform string `json:"platform"`
	Kind     string `json:"kind,omitempty"` // phone / tablet；旧版客户端没有该字段
	// ClientID 是手机安装实例的稳定标识（随机生成、不含隐私），重新配对时用于替换电脑端这台手机的旧记录。
	ClientID string `json:"clientId,omitempty"`
	W        int    `json:"w"`
	H        int    `json:"h"`
	FPS      int    `json:"fps"`
	Codec    string `json:"codec"`
	// Pub 是手机端本次连接的临时 ECDH P-256 公钥（X.509 DER 的标准 base64）。
	// 令牌不再放在明文 hello 中，改为加密通道建立后的 auth 消息内发送。
	Pub string `json:"pub"`
}

// appCollabConn 表示一条来自手机客户端的协同连接。
type appCollabConn struct {
	m   *mirrorManager
	sec *appSecureChannel

	id       string
	deviceID string
	name     string
	model    string
	platform string
	kind     string
	session  *mirrorSession

	mu            sync.Mutex
	w, h          int
	codec         string
	lastClipboard string
	closed        bool

	fileSeq atomic.Uint32

	// transferOnly 表示这条连接来自 /ws/transfer（系统分享面板发文件/链接）：
	// 不参与投屏，只接收文件与链接；收到的二进制帧只按 0x40 文件块处理。
	transferOnly bool
	// controlReady / hint 表示手机端是否已开启无障碍远程控制；由手机端 control 消息更新。
	controlReady bool
	controlHint  string

	// recvFiles 仅由连接读循环访问：手机端发来的文件流（file-begin → 0x40 块 → file-end）。
	recvFiles map[uint32]*appIncomingFile
}

func (ac *appCollabConn) controlState() (bool, string) {
	ac.mu.Lock()
	defer ac.mu.Unlock()
	return ac.controlReady, ac.controlHint
}

// appIncomingFile 表示手机端正在发给电脑的一个文件。
type appIncomingFile struct {
	id         uint32
	name       string
	path       string
	file       *os.File
	size       int64
	written    int64
	transferID string
	lastPub    time.Time
}

func appTextLimit(s string, max int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if utf8Len := len([]rune(s)); utf8Len > max {
		s = string([]rune(s)[:max])
	}
	return s
}

func (ac *appCollabConn) displayName() string {
	ac.mu.Lock()
	name, model, platform := ac.name, ac.model, ac.platform
	ac.mu.Unlock()
	if name != "" {
		return name
	}
	if model != "" {
		return model
	}
	if platform == "harmony" {
		return "鸿蒙设备"
	}
	return "手机"
}

// rename 处理手机端改名消息：同步更新当前会话、已配对设备记录，并通知所有投屏页面与首页刷新。
func (ac *appCollabConn) rename(raw string) {
	name := appTextLimit(raw, 24)
	if name == "" {
		return
	}
	ac.mu.Lock()
	if ac.name == name {
		ac.mu.Unlock()
		return
	}
	ac.name = name
	model, platform, kind := ac.model, ac.platform, ac.kind
	ac.mu.Unlock()
	// 先更新已配对记录，再更新当前会话名称：页面/测试看到新名称时配对记录一定已经同步。
	if ac.m != nil && ac.deviceID != "" && ac.m.pairs != nil {
		ac.m.pairs.updateIdentityKind(ac.deviceID, name, model, platform, kind)
	}
	if s := ac.session; s != nil {
		s.mu.Lock()
		s.name = name
		s.mu.Unlock()
	}
	if ac.m != nil {
		ac.m.broadcastText(mustJSON(map[string]any{"t": "name", "name": name, "deviceId": ac.deviceID}))
		ac.m.publish()
	}
}

func (ac *appCollabConn) sendJSON(v any) bool {
	raw, err := json.Marshal(v)
	if err != nil || ac.sec == nil {
		return false
	}
	return ac.sec.writeText(string(raw)) == nil
}

// e2eeEnabled 表示当前协同会话已启用端到端加密。
func (ac *appCollabConn) e2eeEnabled() bool {
	return ac != nil && ac.sec != nil && ac.sec.e2ee != nil
}

func (ac *appCollabConn) sendVideoSize(w, h int, codec string) {
	ac.m.broadcastText(mustJSON(map[string]any{"t": "size", "w": w, "h": h, "codec": codec}))
}

// handleAppWS 是 /ws/app 的 WebSocket 处理入口：手机端连接、握手、接收视频/控制/剪贴板。
func (m *mirrorManager) handleAppWS(w http.ResponseWriter, r *http.Request) {
	c, err := wsUpgrade(w, r)
	if err != nil {
		return
	}

	_ = c.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	op, data, err := c.readMessage()
	_ = c.conn.SetReadDeadline(time.Time{})
	if err != nil || op != 0x1 {
		_ = c.writeText(mustJSON(map[string]any{"t": "reject", "reason": "需要先发送 hello 握手消息"}))
		c.close()
		return
	}
	var hello appCollabHello
	if err := json.Unmarshal(data, &hello); err != nil || hello.T != "hello" {
		_ = c.writeText(mustJSON(map[string]any{"t": "reject", "reason": "握手消息格式错误"}))
		c.close()
		return
	}
	if hello.V != appCollabProto {
		_ = c.writeText(mustJSON(map[string]any{
			"t":      "reject",
			"reason": fmt.Sprintf("手机端 App 版本过旧或协议不匹配（电脑为 v%d），请更新手机端 App 后重试", appCollabProto),
			"code":   "version",
		}))
		c.close()
		return
	}
	platform := strings.ToLower(strings.TrimSpace(hello.Platform))
	if platform != "android" && platform != "harmony" && platform != "ohos" {
		platform = "android"
	}
	name := appTextLimit(hello.Name, 48)
	if name == "" {
		name = appTextLimit(hello.Model, 48)
	}
	if name == "" {
		name = "手机"
	}
	model := appTextLimit(hello.Model, 64)
	kind := nearbyKindFromIdentity(hello.Kind, name, model)
	w0, h0 := hello.W, hello.H
	if w0 <= 0 || h0 <= 0 {
		w0, h0 = 720, 1280
	}
	codec0 := strings.ToLower(strings.TrimSpace(hello.Codec))
	if codec0 == "" {
		codec0 = "avc1.42E01E"
	}
	fps := hello.FPS
	if fps <= 0 {
		fps = 30
	}

	// 端到端加密握手（协议 v3 强制）：手机 hello 携带临时 ECDH 公钥，电脑回 e2ee 消息，
	// 之后所有消息都必须走 AES-256-GCM 加密信封，明文消息一律拒绝。
	if strings.TrimSpace(hello.Pub) == "" {
		_ = c.writeText(mustJSON(map[string]any{"t": "reject", "code": "e2ee", "reason": "缺少端到端加密公钥，请更新手机端 App 后重试"}))
		c.close()
		return
	}
	e2ee, pcPubB64, eerr := appE2EEServerHandshake(hello.Pub)
	if eerr != nil {
		_ = c.writeText(mustJSON(map[string]any{"t": "reject", "code": "e2ee", "reason": "端到端加密握手失败：" + eerr.Error()}))
		c.close()
		return
	}
	if err := c.writeText(mustJSON(map[string]any{
		"t": "e2ee", "v": appE2EEVersion, "alg": appE2EEAlg, "pub": pcPubB64, "sas": e2ee.sas,
	})); err != nil {
		c.close()
		return
	}
	sec := newAppSecureChannel(c, e2ee)

	// 手机端收到 e2ee 后先发一条加密的 auth 消息（携带可选令牌）。
	_ = c.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	authKind, authRaw, aerr := sec.readPlain()
	_ = c.conn.SetReadDeadline(time.Time{})
	if aerr != nil || authKind != appE2EEKindText {
		if aerr == nil {
			_ = sec.writeText(mustJSON(map[string]any{"t": "reject", "reason": "端到端加密握手后需要先发送 auth 认证消息"}))
		}
		c.close()
		return
	}
	var authMsg struct {
		T     string `json:"t"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal(authRaw, &authMsg); err != nil || authMsg.T != "auth" {
		_ = sec.writeText(mustJSON(map[string]any{"t": "reject", "reason": "认证消息格式错误"}))
		c.close()
		return
	}

	// 配对认证：携带有效令牌直接放行；否则生成 6 位配对码等待手机端输入。
	// 兼容旧测试（m.pairs 为空时创建内存 store）。
	pairs := m.pairs
	if pairs == nil {
		pairs = newAppPairStore("", func() { m.publish() })
		m.pairs = pairs
	}
	var dev appPairDevice
	authed := false
	tokenPresent := strings.TrimSpace(authMsg.Token) != ""
	if tokenPresent {
		if d, ok := pairs.findByToken(authMsg.Token); ok {
			dev = d
			authed = true
		}
	}
	if !authed {
		d, _, ok := appCollabAuthWait(sec, pairs, hello, name, model, platform, appTextLimit(hello.ClientID, 64), m.appPCName(), func() { m.publish() })
		if !ok {
			c.close()
			return
		}
		dev = d
	}
	if ip := appRemoteIP(c.conn); ip != "" && dev.ID != "" {
		pairs.updateLastIP(dev.ID, ip)
		dev.LastIP = ip
	}

	id := dev.ID
	if id == "" {
		id = fmt.Sprintf("%d", time.Now().UnixNano())
	}
	// 手机端可能已在设置里改过本机名称：每次连接都用 hello 中的最新名称 / 型号刷新配对记录。
	if strings.TrimSpace(name) != "" && dev.ID != "" {
		pairs.updateIdentityKind(dev.ID, name, model, platform, kind)
		dev.Name = name
		if model != "" {
			dev.Model = model
		}
		if platform != "" {
			dev.Platform = platform
		}
		dev.Kind = kind
	}
	ac := &appCollabConn{
		m: m, sec: sec, id: id, deviceID: dev.ID, name: name, model: model, platform: platform, kind: kind,
		w: w0, h: h0, codec: codec0,
	}

	// 同一时间只保留一个协同会话；切换设备时先收尾旧会话。
	if old := m.current(); old != nil {
		old.finish("已切换投屏设备")
	}

	s := &mirrorSession{
		m: m, serial: "app:" + id, state: "streaming", name: name,
		w: w0, h: h0, codec: codec0, since: time.Now(),
		audioState: "off",
		opts:       normalizeMirrorOptions(mirrorOptions{MaxSize: 720, FPS: fps, BitRate: 8_000_000}),
		cmdDone:    make(chan struct{}),
		done:       make(chan struct{}),
		app:        ac,
	}
	ac.session = s

	m.mu.Lock()
	m.sess = s
	m.lastErr = ""
	m.lastSerial = s.serial
	m.mu.Unlock()
	m.startClipWatch()
	m.publish()

	ac.sendJSON(map[string]any{
		"t": "welcome", "v": appCollabProto, "name": m.appPCName(),
		"pair": true, "paired": true, "deviceId": dev.ID,
		"e2ee": true, "e2eeAlg": appE2EEAlg, "sas": e2ee.sas,
		"caps": appCollabCaps,
	})
	m.broadcastText(mustJSON(map[string]any{"t": "size", "w": w0, "h": h0, "codec": codec0}))
	m.broadcastText(mustJSON(map[string]any{"t": "start"}))

	defer func() {
		c.close()
		ac.mu.Lock()
		wasClosed := ac.closed
		ac.closed = true
		ac.mu.Unlock()
		if !wasClosed {
			s.finish("已断开协同（手机端）")
		}
		m.wsMu.Lock()
		noPeers := len(m.peers) == 0
		m.wsMu.Unlock()
		if noPeers {
			m.stopClipWatch()
		}
	}()

	statT := time.Now()
	var statBytes int64
	for {
		kind, data, err := sec.readPlain()
		if err != nil {
			break
		}
		switch kind {
		case appE2EEKindText:
			if !ac.handleText(data) {
				return
			}
		case appE2EEKindBinary:
			ac.handleBinary(data, &statBytes, &statT)
		}
	}
}

// handleAppTransferWS 是 /ws/transfer 的 WebSocket 处理入口：供手机端系统分享面板
// 直接发送文件/链接/文字到电脑，不建立投屏会话、不要求录屏授权、不影响正在进行的协同。
func (m *mirrorManager) handleAppTransferWS(w http.ResponseWriter, r *http.Request) {
	c, err := wsUpgrade(w, r)
	if err != nil {
		return
	}
	rejectPlain := func(reason, code string) {
		_ = c.writeText(mustJSON(map[string]any{"t": "reject", "reason": reason, "code": code}))
		c.close()
	}

	_ = c.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	op, data, err := c.readMessage()
	_ = c.conn.SetReadDeadline(time.Time{})
	if err != nil || op != 0x1 {
		rejectPlain("需要先发送 hello 握手消息", "hello")
		return
	}
	var hello appCollabHello
	if err := json.Unmarshal(data, &hello); err != nil || hello.T != "hello" {
		rejectPlain("握手消息格式错误", "hello")
		return
	}
	if hello.V != appCollabProto {
		rejectPlain(fmt.Sprintf("手机端 App 版本过旧或协议不匹配（电脑为 v%d），请更新手机端 App 后重试", appCollabProto), "version")
		return
	}
	if strings.TrimSpace(hello.Pub) == "" {
		rejectPlain("缺少端到端加密公钥，请更新手机端 App 后重试", "e2ee")
		return
	}
	e2ee, pcPubB64, eerr := appE2EEServerHandshake(hello.Pub)
	if eerr != nil {
		rejectPlain("端到端加密握手失败："+eerr.Error(), "e2ee")
		return
	}
	if err := c.writeText(mustJSON(map[string]any{
		"t": "e2ee", "v": appE2EEVersion, "alg": appE2EEAlg, "pub": pcPubB64, "sas": e2ee.sas,
	})); err != nil {
		c.close()
		return
	}
	sec := newAppSecureChannel(c, e2ee)

	_ = c.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	authKind, authRaw, aerr := sec.readPlain()
	_ = c.conn.SetReadDeadline(time.Time{})
	if aerr != nil || authKind != appE2EEKindText {
		if aerr == nil {
			_ = sec.writeText(mustJSON(map[string]any{"t": "reject", "reason": "端到端加密握手后需要先发送 auth 认证消息"}))
		}
		c.close()
		return
	}
	var authMsg struct {
		T     string `json:"t"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal(authRaw, &authMsg); err != nil || authMsg.T != "auth" {
		_ = sec.writeText(mustJSON(map[string]any{"t": "reject", "reason": "认证消息格式错误"}))
		c.close()
		return
	}
	if m.pairs == nil {
		_ = sec.writeText(mustJSON(map[string]any{
			"t": "reject", "code": "pair",
			"reason": "请先在光埠快传 App 中与电脑完成配对，再使用系统分享发送",
		}))
		c.close()
		return
	}
	dev, ok := m.pairs.findByToken(strings.TrimSpace(authMsg.Token))
	if !ok || strings.TrimSpace(authMsg.Token) == "" {
		_ = sec.writeText(mustJSON(map[string]any{
			"t": "reject", "code": "pair",
			"reason": "请先在光埠快传 App 中与电脑完成配对，再使用系统分享发送",
		}))
		c.close()
		return
	}
	platform := strings.ToLower(strings.TrimSpace(hello.Platform))
	if platform != "android" && platform != "harmony" && platform != "ohos" {
		platform = "android"
	}
	name := appTextLimit(hello.Name, 48)
	if name == "" {
		name = appTextLimit(hello.Model, 48)
	}
	if name == "" {
		name = "手机"
	}
	model := appTextLimit(hello.Model, 64)
	kind := nearbyKindFromIdentity(hello.Kind, name, model)
	if strings.TrimSpace(name) != "" && dev.ID != "" {
		m.pairs.updateIdentityKind(dev.ID, name, model, platform, kind)
	}
	if ip := appRemoteIP(c.conn); ip != "" && dev.ID != "" {
		m.pairs.updateLastIP(dev.ID, ip)
	}
	ac := &appCollabConn{
		m: m, sec: sec, id: dev.ID, deviceID: dev.ID, name: name, model: model, platform: platform, kind: kind,
		transferOnly: true, recvFiles: map[uint32]*appIncomingFile{},
	}
	if !ac.sendJSON(map[string]any{
		"t": "welcome", "v": appCollabProto, "name": m.appPCName(),
		"pair": true, "paired": true, "mode": "transfer", "deviceId": dev.ID,
		"e2ee": true, "e2eeAlg": appE2EEAlg, "sas": e2ee.sas,
	}) {
		c.close()
		return
	}
	// 电脑端发起的文件发送：手机凭令牌回连 /ws/transfer 后，立即通过加密通道把文件发给它。
	m.dispatchAppFileJob(dev.ID, ac)
	defer func() {
		ac.abortIncomingFiles("连接已中断")
		c.close()
	}()

	statT := time.Now()
	var statBytes int64
	for {
		kind, data, err := sec.readPlain()
		if err != nil {
			break
		}
		switch kind {
		case appE2EEKindText:
			if !ac.handleText(data) {
				return
			}
		case appE2EEKindBinary:
			ac.handleBinary(data, &statBytes, &statT)
		}
	}
}

func (m *mirrorManager) appPCName() string {
	if m != nil && m.app != nil && strings.TrimSpace(m.app.devName) != "" {
		return strings.TrimSpace(m.app.devName)
	}
	if h, err := os.Hostname(); err == nil && h != "" {
		return h
	}
	return "Lumferry PC"
}

// handleText 处理手机端发来的文本控制/剪贴板消息；返回 false 表示主动结束会话。
func (ac *appCollabConn) handleText(raw []byte) bool {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return true
	}
	typ, _ := m["t"].(string)
	switch typ {
	case "hello":
		return true
	case "ping":
		ac.sendJSON(map[string]any{"t": "pong"})
	case "bye", "end":
		return false
	case "rename":
		name, _ := m["name"].(string)
		ac.rename(name)
	case "clipboard":
		text, _ := m["text"].(string)
		if strings.TrimSpace(text) == "" {
			return true
		}
		ac.mu.Lock()
		same := text == ac.lastClipboard
		if !same {
			ac.lastClipboard = text
		}
		ac.mu.Unlock()
		if same {
			return true
		}
		ac.m.onPhoneClipboard(text)
	case "link":
		ac.handleIncomingLink(m)
	case "control":
		ready, _ := m["ready"].(bool)
		hint, _ := m["hint"].(string)
		ac.mu.Lock()
		changed := ac.controlReady != ready || ac.controlHint != hint
		ac.controlReady = ready
		ac.controlHint = hint
		ac.mu.Unlock()
		if changed {
			if ac.session != nil {
				ac.session.m.publish()
			}
			ac.m.broadcastText(mustJSON(map[string]any{"t": "control", "ready": ready, "hint": hint}))
		}
	case "file-begin":
		ac.beginIncomingFile(m)
	case "file-end":
		ac.finishIncomingFile(m)
	case "size":
		w := intFromAny(m["w"])
		h := intFromAny(m["h"])
		if w > 0 && h > 0 {
			ac.mu.Lock()
			ac.w, ac.h = w, h
			ac.mu.Unlock()
			if ac.session != nil && ac.session.setVideoSize(w, h, ac.codec) {
				ac.sendVideoSize(w, h, ac.codec)
			}
		}
	}
	return true
}

func intFromAny(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case json.Number:
		i, _ := x.Int64()
		return int(i)
	}
	return 0
}

// handleBinary 处理手机端二进制视频帧：
// byte0 flags（bit0 config、bit1 keyframe）、bytes1-4 毫秒 PTS、payload 为 Annex-B H.264。
func (ac *appCollabConn) handleBinary(data []byte, statBytes *int64, statT *time.Time) {
	if len(data) < 6 {
		return
	}
	flags := data[0]
	// 0x40 文件块：[0x40][4 字节大端文件 id][数据]；手机端发来的文件在 /ws/app 与 /ws/transfer 都接收。
	if flags == 0x40 {
		ac.writeIncomingFileChunk(data)
		return
	}
	if flags&0xF0 != 0 {
		// 保留给后续音频等扩展帧，当前版本忽略未知类型。
		return
	}
	if ac.transferOnly {
		return
	}
	pts := binary.BigEndian.Uint32(data[1:5])
	payload := data[5:]
	if len(payload) > appCollabMaxFrameSize {
		return
	}
	s := ac.session
	if s == nil || s.isStopped() {
		return
	}

	// 配置帧直接缓存；关键帧自带 SPS/PPS 时抽取参数集缓存。
	// 之后新打开 / 刷新 / 重连的投屏页面发 resync 时，resync 会补发配置帧，WebCodecs 才能解码关键帧。
	if flags&1 != 0 {
		s.storeVideoConfig(payload)
	} else if flags&2 != 0 {
		if cfg := extractAnnexBParamSets(payload); len(cfg) > 0 {
			s.storeVideoConfig(cfg)
		}
	}

	// 配置帧或关键帧里带 SPS 时解析真实分辨率与 WebCodecs 需要的 codec 串。
	if flags&3 != 0 {
		for _, nal := range splitAnnexB(payload) {
			if len(nal) > 0 && nal[0]&0x1F == 7 {
				if w, h, codec, err := parseSPS(nal); err == nil && w > 0 && h > 0 {
					ac.mu.Lock()
					changed := ac.w != w || ac.h != h || ac.codec != codec
					ac.w, ac.h, ac.codec = w, h, codec
					ac.mu.Unlock()
					if s.setVideoSize(w, h, codec) && changed {
						ac.sendVideoSize(w, h, codec)
					}
				}
				break
			}
		}
	}

	s.mu.Lock()
	s.frames++
	s.bytesIn += int64(len(payload))
	s.mu.Unlock()
	ac.m.broadcastFrame(flags&3, pts, payload)

	*statBytes += int64(len(payload))
	if elapsed := time.Since(*statT); elapsed >= time.Second {
		ac.m.broadcastText(mustJSON(map[string]any{"t": "stats", "bps": float64(*statBytes) * 8 / elapsed.Seconds()}))
		*statT = time.Now()
		*statBytes = 0
	}
}

func appIncomingFileName(raw string) string {
	raw = strings.ReplaceAll(raw, "\\", "/")
	if i := strings.LastIndex(raw, "/"); i >= 0 {
		raw = raw[i+1:]
	}
	raw = strings.TrimSpace(raw)
	raw = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, raw)
	if raw == "" || raw == "." || raw == ".." {
		raw = "分享文件"
	}
	if rr := []rune(raw); len(rr) > 180 {
		raw = string(rr[:180])
	}
	return raw
}

func (ac *appCollabConn) sendFileResult(id uint32, ok bool, name string, size int64, path, errMsg string) {
	msg := map[string]any{"t": "file-result", "id": id, "ok": ok, "name": name, "size": size}
	if path != "" {
		msg["path"] = path
	}
	if errMsg != "" {
		msg["error"] = errMsg
	}
	ac.sendJSON(msg)
}

// beginIncomingFile 处理手机端发来的 file-begin，创建保存文件与传输动态。
func (ac *appCollabConn) beginIncomingFile(m map[string]any) {
	id := uint32(intFromAny(m["id"]))
	name, _ := m["name"].(string)
	name = appIncomingFileName(name)
	size := int64(intFromAny(m["size"]))
	if size < 0 {
		size = 0
	}
	if id == 0 {
		ac.sendFileResult(0, false, name, 0, "", "无效的文件编号")
		return
	}
	if ac.recvFiles == nil {
		ac.recvFiles = map[uint32]*appIncomingFile{}
	}
	if old := ac.recvFiles[id]; old != nil {
		if old.file != nil {
			_ = old.file.Close()
		}
		_ = os.Remove(old.path)
		if ac.m != nil && ac.m.app != nil && old.transferID != "" {
			ac.m.app.updateTransfer(old.transferID, func(t *uiTransfer) {
				t.State = "failed"
				t.Message = "已被新文件替换"
			})
		}
		delete(ac.recvFiles, id)
	}
	dir := ""
	if ac.m != nil && ac.m.app != nil {
		dir = ac.m.app.recvDirPath()
	}
	if strings.TrimSpace(dir) == "" {
		dir = filepath.Join(os.TempDir(), "Lumferry")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		ac.sendFileResult(id, false, name, 0, "", "无法创建保存目录："+err.Error())
		return
	}
	dest := uiUniquePath(dir, name)
	f, err := os.Create(dest)
	if err != nil {
		ac.sendFileResult(id, false, name, 0, "", "无法保存文件："+err.Error())
		return
	}
	transferID := ""
	if ac.m != nil && ac.m.app != nil {
		t := ac.m.app.addTransfer(&uiTransfer{
			Dir: "recv", Kind: "lan", Peer: "app:" + ac.id, PeerName: ac.displayName(), Count: 1,
			Total: uint64(size), State: "receiving", Message: "正在接收「" + name + "」",
			Proto: "光埠快传 App · 端到端加密", Enc: true,
		})
		if t != nil {
			transferID = t.ID
		}
	}
	ac.recvFiles[id] = &appIncomingFile{
		id: id, name: name, path: dest, file: f, size: size, transferID: transferID, lastPub: time.Now(),
	}
}

// writeIncomingFileChunk 把 0x40 文件块写入对应文件并节流刷新传输进度。
func (ac *appCollabConn) writeIncomingFileChunk(data []byte) {
	if len(data) < 6 {
		return
	}
	id := binary.BigEndian.Uint32(data[1:5])
	rec := ac.recvFiles[id]
	if rec == nil || rec.file == nil {
		return
	}
	n, err := rec.file.Write(data[5:])
	if n > 0 {
		rec.written += int64(n)
	}
	if err != nil {
		ac.failIncomingFile(rec, "写入文件失败："+err.Error())
		return
	}
	now := time.Now()
	if ac.m != nil && ac.m.app != nil && rec.transferID != "" && now.Sub(rec.lastPub) >= 120*time.Millisecond {
		rec.lastPub = now
		done := uint64(rec.written)
		ac.m.app.updateTransfer(rec.transferID, func(t *uiTransfer) {
			t.Done = done
		})
	}
}

// finishIncomingFile 处理 file-end：落盘、更新传输动态并回 file-result 确认。
func (ac *appCollabConn) finishIncomingFile(m map[string]any) {
	id := uint32(intFromAny(m["id"]))
	rec := ac.recvFiles[id]
	if rec == nil {
		ac.sendFileResult(id, false, "", 0, "", "文件传输状态丢失")
		return
	}
	delete(ac.recvFiles, id)
	closeErr := rec.file.Close()
	rec.file = nil
	if closeErr != nil {
		_ = os.Remove(rec.path)
		if ac.m != nil && ac.m.app != nil && rec.transferID != "" {
			ac.m.app.updateTransfer(rec.transferID, func(t *uiTransfer) {
				t.State = "failed"
				t.Message = "保存文件失败：" + closeErr.Error()
			})
		}
		ac.sendFileResult(id, false, rec.name, rec.written, "", "保存文件失败："+closeErr.Error())
		return
	}
	if ac.m != nil && ac.m.app != nil && rec.transferID != "" {
		done := uint64(rec.written)
		path := rec.path
		ac.m.app.updateTransfer(rec.transferID, func(t *uiTransfer) {
			t.Done = done
			t.Total = done
			t.State = "done"
			t.Saved = []string{path}
			t.Message = "已保存到 " + path
		})
	}
	ac.sendFileResult(id, true, rec.name, rec.written, rec.path, "")
}

func (ac *appCollabConn) failIncomingFile(rec *appIncomingFile, reason string) {
	if rec == nil {
		return
	}
	if rec.file != nil {
		_ = rec.file.Close()
		rec.file = nil
	}
	delete(ac.recvFiles, rec.id)
	_ = os.Remove(rec.path)
	if ac.m != nil && ac.m.app != nil && rec.transferID != "" {
		ac.m.app.updateTransfer(rec.transferID, func(t *uiTransfer) {
			t.State = "failed"
			t.Message = reason
		})
	}
	ac.sendFileResult(rec.id, false, rec.name, rec.written, "", reason)
}

func (ac *appCollabConn) abortIncomingFiles(reason string) {
	for id, rec := range ac.recvFiles {
		if rec.file != nil {
			_ = rec.file.Close()
			rec.file = nil
		}
		_ = os.Remove(rec.path)
		if ac.m != nil && ac.m.app != nil && rec.transferID != "" {
			ac.m.app.updateTransfer(rec.transferID, func(t *uiTransfer) {
				t.State = "failed"
				t.Message = reason
			})
		}
		delete(ac.recvFiles, id)
	}
}

// sendFile 把电脑拖入的文件按块发给手机客户端；手机端保存到「下载/Lumferry」。
func (ac *appCollabConn) sendFile(name string, size int64, r io.Reader) (int64, error) {
	if ac == nil || ac.sec == nil {
		return 0, errors.New("手机协同连接不可用")
	}
	id := ac.fileSeq.Add(1)
	if !ac.sendJSON(map[string]any{"t": "file-begin", "id": id, "name": name, "size": size}) {
		return 0, errors.New("手机连接已断开")
	}
	buf := make([]byte, appCollabFileChunk)
	var total int64
	for {
		n, err := r.Read(buf)
		if n > 0 {
			frame := make([]byte, 5+n)
			frame[0] = 0x40
			binary.BigEndian.PutUint32(frame[1:5], id)
			copy(frame[5:], buf[:n])
			if werr := ac.sec.writeBinary(frame); werr != nil {
				return total, fmt.Errorf("发送文件失败：%v", werr)
			}
			total += int64(n)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return total, err
		}
	}
	if !ac.sendJSON(map[string]any{"t": "file-end", "id": id}) {
		return total, errors.New("手机连接已断开")
	}
	return total, nil
}

func appKeyName(keycode uint32) string {
	for name, code := range mirrorKeycodes {
		if uint32(code) == keycode {
			return name
		}
	}
	return ""
}

// sendScrcpyCtrl 把浏览器投屏页/控制逻辑产生的 scrcpy 控制消息翻译成手机端 JSON。
// 复用既有投屏页的鼠标、键盘、剪贴板和拖拽上传逻辑，手机端只需实现一套 JSON 协议。
func (ac *appCollabConn) sendScrcpyCtrl(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	switch b[0] {
	case 0: // INJECT_KEYCODE
		if len(b) < 6 || b[1] != 0 { // 只在按下时发一次，避免手机端重复触发
			return true
		}
		kc := binary.BigEndian.Uint32(b[2:6])
		msg := map[string]any{"t": "key", "keycode": kc}
		if k := appKeyName(kc); k != "" {
			msg["key"] = k
		}
		return ac.sendJSON(msg)
	case 1: // INJECT_TEXT
		if len(b) < 5 {
			return false
		}
		n := int(binary.BigEndian.Uint32(b[1:5]))
		if n < 0 || 5+n > len(b) {
			return false
		}
		return ac.sendJSON(map[string]any{"t": "text", "text": string(b[5 : 5+n])})
	case 2: // INJECT_TOUCH
		if len(b) < 32 {
			return false
		}
		act := "move"
		switch b[1] {
		case 0:
			act = "down"
		case 1:
			act = "up"
		}
		x := int(int32(binary.BigEndian.Uint32(b[10:14])))
		y := int(int32(binary.BigEndian.Uint32(b[14:18])))
		w := int(binary.BigEndian.Uint16(b[18:20]))
		h := int(binary.BigEndian.Uint16(b[20:22]))
		return ac.sendJSON(map[string]any{"t": "touch", "act": act, "x": x, "y": y, "w": w, "h": h})
	case 3: // INJECT_SCROLL
		if len(b) < 21 {
			return false
		}
		x := int(int32(binary.BigEndian.Uint32(b[1:5])))
		y := int(int32(binary.BigEndian.Uint32(b[5:9])))
		w := int(binary.BigEndian.Uint16(b[9:11]))
		h := int(binary.BigEndian.Uint16(b[11:13]))
		hs := float64(int16(binary.BigEndian.Uint16(b[13:15]))) / 32768.0
		vs := float64(int16(binary.BigEndian.Uint16(b[15:17]))) / 32768.0
		return ac.sendJSON(map[string]any{"t": "scroll", "x": x, "y": y, "w": w, "h": h, "hs": hs, "vs": vs})
	case 4: // BACK_OR_SCREEN_ON
		return ac.sendJSON(map[string]any{"t": "key", "key": "back", "keycode": 4})
	case 5, 6, 7, 11:
		keys := map[byte]string{5: "notif", 6: "settings", 7: "collapse", 11: "rotate"}
		return ac.sendJSON(map[string]any{"t": "key", "key": keys[b[0]]})
	case 8: // GET_CLIPBOARD
		return ac.sendJSON(map[string]any{"t": "getclipboard"})
	case 9: // SET_CLIPBOARD
		if len(b) < 14 {
			return false
		}
		paste := b[9] != 0
		n := int(binary.BigEndian.Uint32(b[10:14]))
		if n < 0 || 14+n > len(b) {
			return false
		}
		text := string(b[14 : 14+n])
		ac.mu.Lock()
		ac.lastClipboard = text
		ac.mu.Unlock()
		return ac.sendJSON(map[string]any{"t": "clipboard", "text": text, "paste": paste})
	case 10: // SET_DISPLAY_POWER
		on := len(b) > 1 && b[1] != 0
		return ac.sendJSON(map[string]any{"t": "power", "on": on})
	case 17: // RESET_VIDEO
		return ac.sendJSON(map[string]any{"t": "resetvideo"})
	}
	return true
}

func (ac *appCollabConn) closeSocket() {
	ac.mu.Lock()
	already := ac.closed
	ac.closed = true
	sec := ac.sec
	ac.mu.Unlock()
	if !already && sec != nil && sec.wc != nil {
		sec.wc.close()
	}
}
