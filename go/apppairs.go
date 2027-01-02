// SPDX-License-Identifier: GPL-3.0-only
//
// apppairs.go: 双端协同的配对码认证与持久化信任设备。
//
// 首次连接时电脑生成 6 位一次性配对码并展示在本机页面，手机端在限定时间内
// 输入正确配对码后，电脑签发随机令牌并保存令牌摘要；后续连接携带令牌即可
// 自动重连，不需要重复配对。配对状态只保存在 %LOCALAPPDATA%\Lumferry\app_pairs.json。
package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	appPairCodeTTL     = 2 * time.Minute
	appPairMaxAttempts = 5
)

// appPairDevice 是已配对设备记录（只存令牌摘要，不存明文令牌）。
type appPairDevice struct {
	ID         string `json:"id"`
	ClientID   string `json:"clientId,omitempty"`
	Name       string `json:"name"`
	Model      string `json:"model"`
	Platform   string `json:"platform"`
	Kind       string `json:"kind,omitempty"` // phone / tablet
	LastIP     string `json:"lastIp,omitempty"`
	TokenHash  string `json:"tokenHash"`
	CreatedAt  int64  `json:"createdAt"`
	LastSeenAt int64  `json:"lastSeenAt"`
}

// appPairDeviceInfo 是发给本机页面的脱敏设备信息。
type appPairDeviceInfo struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Model      string `json:"model"`
	Platform   string `json:"platform"`
	Kind       string `json:"kind,omitempty"`
	LastIP     string `json:"lastIp,omitempty"`
	CreatedAt  int64  `json:"createdAt"`
	LastSeenAt int64  `json:"lastSeenAt"`
}

// appPendingPairInfo 是发给本机页面展示的待配对请求（含一次性配对码）。
type appPendingPairInfo struct {
	RID       string `json:"rid"`
	Code      string `json:"code"`
	Name      string `json:"name"`
	Model     string `json:"model"`
	Platform  string `json:"platform"`
	Kind      string `json:"kind,omitempty"`
	ExpiresAt int64  `json:"expiresAt"`
	Attempts  int    `json:"attempts"`
}

type appPendingPair struct {
	RID       string
	ClientID  string
	Code      string
	Name      string
	Model     string
	Platform  string
	Kind      string
	CreatedAt time.Time
	ExpiresAt time.Time
	Attempts  int
	notify    func(reason string)
}

// appPairErr 区分可重试的配对码错误与需要重新发起连接的致命错误。
type appPairErr struct {
	Msg       string
	Fatal     bool
	Remaining int
}

func (e *appPairErr) Error() string { return e.Msg }

type appPairFile struct {
	Version int             `json:"version"`
	Devices []appPairDevice `json:"devices"`
	Updated int64           `json:"updatedAt"`
}

// appPairStore 管理待配对请求与已配对设备；path 为空时只保存在内存（测试用）。
type appPairStore struct {
	mu       sync.Mutex
	path     string
	devices  []appPairDevice
	pending  *appPendingPair
	onChange func()
	timer    *time.Timer
	seq      uint64
}

func newAppPairStore(path string, onChange func()) *appPairStore {
	ps := &appPairStore{path: path, onChange: onChange}
	if path != "" {
		ps.load()
	}
	return ps
}

func appPairStorePath() string {
	return filepath.Join(hwshareDataDir(), "app_pairs.json")
}

func appPairHashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func appPairRandomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		// 极端情况下退化为时间戳，保证配对流程不会因此中断。
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func appPairRandomCode() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%06d", time.Now().UnixNano()%900000+100000)
	}
	v := (uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])) % 900000
	return fmt.Sprintf("%06d", 100000+v)
}

func (ps *appPairStore) load() {
	if ps == nil || ps.path == "" {
		return
	}
	raw, err := os.ReadFile(ps.path)
	if err != nil {
		return
	}
	var f appPairFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return
	}
	for _, d := range f.Devices {
		if strings.TrimSpace(d.ID) == "" || strings.TrimSpace(d.TokenHash) == "" {
			continue
		}
		ps.devices = append(ps.devices, d)
	}
}

func (ps *appPairStore) saveLocked() error {
	if ps == nil || ps.path == "" {
		return nil
	}
	devices := ps.devices
	if devices == nil {
		devices = []appPairDevice{}
	}
	raw, err := json.MarshalIndent(appPairFile{Version: 1, Devices: devices, Updated: time.Now().UnixMilli()}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(ps.path), 0o700); err != nil {
		return err
	}
	tmp := ps.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, ps.path)
}

func (ps *appPairStore) changed() {
	if ps != nil && ps.onChange != nil {
		ps.onChange()
	}
}

func (ps *appPairStore) updateLastIP(id, ip string) bool {
	id = strings.TrimSpace(id)
	ip = strings.TrimSpace(ip)
	if ps == nil || id == "" || ip == "" {
		return false
	}
	ps.mu.Lock()
	changed := false
	for i := range ps.devices {
		if ps.devices[i].ID != id {
			continue
		}
		if ps.devices[i].LastIP != ip {
			ps.devices[i].LastIP = ip
			changed = true
			_ = ps.saveLocked()
		}
		break
	}
	ps.mu.Unlock()
	if changed {
		ps.changed()
	}
	return changed
}

// appRemoteIP 从 TCP/WebSocket 连接地址提取纯 IP，用于把同一台已配对手机在附近雷达里的匿名圆球去重。
func appRemoteIP(conn net.Conn) string {
	if conn == nil {
		return ""
	}
	addr := conn.RemoteAddr()
	if addr == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(addr.String())
	if err != nil {
		host = addr.String()
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	if ip == nil {
		return ""
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	return ip.String()
}

// updateIdentity 用手机端最新上报的名称 / 型号 / 平台刷新已配对记录（例如用户在手机上改了设备名）。
// 有变化时写盘并在锁外触发 onChange；返回是否发生变化。
func (ps *appPairStore) updateIdentity(id, name, model, platform string) bool {
	return ps.updateIdentityKind(id, name, model, platform, "")
}

// updateIdentityKind 同 updateIdentity，并可同步设备形态（phone / tablet）。
func (ps *appPairStore) updateIdentityKind(id, name, model, platform, kind string) bool {
	if ps == nil || strings.TrimSpace(id) == "" {
		return false
	}
	name = appTextLimit(name, 24)
	model = appTextLimit(model, 64)
	platform = strings.ToLower(strings.TrimSpace(platform))
	if platform != "android" && platform != "harmony" && platform != "ohos" {
		platform = ""
	}
	// 手机端可能把旗舰平板默认上报成 phone；有明确型号/名称证据（如 GOT-W09、MatePad）时以证据为准。
	if strings.TrimSpace(kind) != "" {
		kind = nearbyKindFromIdentity(kind, name, model)
	}
	if kind != "phone" && kind != "tablet" {
		kind = ""
	}
	ps.mu.Lock()
	changed := false
	for i := range ps.devices {
		d := &ps.devices[i]
		if d.ID != id {
			continue
		}
		if name != "" && d.Name != name {
			d.Name = name
			changed = true
		}
		if model != "" && d.Model != model {
			d.Model = model
			changed = true
		}
		if platform != "" && d.Platform != platform {
			d.Platform = platform
			changed = true
		}
		if kind != "" && d.Kind != kind {
			d.Kind = kind
			changed = true
		}
		if changed {
			_ = ps.saveLocked()
		}
		break
	}
	ps.mu.Unlock()
	if changed {
		ps.changed()
	}
	return changed
}

// beginPair 登记一条新的待配对请求；旧请求若存在会被取消并通知其连接。
// clientID 可选，是手机安装实例的稳定标识，用于重新配对时自动替换这台手机的旧记录。
func (ps *appPairStore) beginPair(name, model, platform string, notify func(reason string), clientID ...string) appPendingPair {
	cid := ""
	if len(clientID) > 0 {
		cid = clientID[0]
	}
	return ps.beginPairKind(name, model, platform, nearbyKindFromIdentity("", name, model), notify, cid)
}

// beginPairKind 是 beginPair 的显式设备形态版本（平板不会因默认名被当成手机）。
func (ps *appPairStore) beginPairKind(name, model, platform, kind string, notify func(reason string), clientID string) appPendingPair {
	if ps == nil {
		return appPendingPair{}
	}
	now := time.Now()
	cid := appTextLimit(clientID, 64)
	kind = nearbyKindFromIdentity(kind, name, model)
	ps.mu.Lock()
	ps.seq++
	gen := ps.seq
	old := ps.pending
	if ps.timer != nil {
		ps.timer.Stop()
	}
	p := &appPendingPair{
		RID:       appPairRandomHex(8),
		ClientID:  cid,
		Code:      appPairRandomCode(),
		Name:      name,
		Model:     model,
		Platform:  platform,
		Kind:      kind,
		CreatedAt: now,
		ExpiresAt: now.Add(appPairCodeTTL),
		notify:    notify,
	}
	ps.pending = p
	ps.timer = time.AfterFunc(appPairCodeTTL+200*time.Millisecond, func() { ps.expire(gen) })
	copyP := *p
	ps.mu.Unlock()

	var oldNotify func(string)
	if old != nil && old.RID != p.RID {
		oldNotify = old.notify
	}
	if oldNotify != nil {
		oldNotify("电脑端已收到新的配对请求")
	}
	ps.changed()
	return copyP
}

func (ps *appPairStore) expire(gen uint64) {
	if ps == nil {
		return
	}
	ps.mu.Lock()
	if ps.seq != gen || ps.pending == nil {
		ps.mu.Unlock()
		return
	}
	p := ps.pending
	ps.pending = nil
	ps.seq++
	notify := p.notify
	ps.mu.Unlock()
	if notify != nil {
		notify("配对码已过期，请重新连接")
	}
	ps.changed()
}

// snapshotPending 返回当前待配对请求；过期请求会被清理（不在这里广播，避免锁顺序问题）。
func (ps *appPairStore) snapshotPending() *appPendingPairInfo {
	if ps == nil {
		return nil
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.pending == nil {
		return nil
	}
	if time.Now().After(ps.pending.ExpiresAt) {
		ps.pending = nil
		return nil
	}
	p := ps.pending
	return &appPendingPairInfo{
		RID: p.RID, Code: p.Code, Name: p.Name, Model: p.Model, Platform: p.Platform, Kind: p.Kind,
		ExpiresAt: p.ExpiresAt.UnixMilli(), Attempts: p.Attempts,
	}
}

func (ps *appPairStore) listDevices() []appPairDeviceInfo {
	out := []appPairDeviceInfo{}
	if ps == nil {
		return out
	}
	ps.mu.Lock()
	for _, d := range ps.devices {
		// 旧配对记录里的 kind 可能被默认写成 phone（如 MatePad 被识别成手机），按名称/型号重新校正后再下发。
		kind := nearbyKindFromIdentity(d.Kind, d.Name, d.Model)
		if kind != "phone" && kind != "tablet" {
			kind = "device"
		}
		out = append(out, appPairDeviceInfo{
			ID: d.ID, Name: d.Name, Model: d.Model, Platform: d.Platform, Kind: kind, LastIP: d.LastIP,
			CreatedAt: d.CreatedAt, LastSeenAt: d.LastSeenAt,
		})
	}
	ps.mu.Unlock()
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].LastSeenAt != out[j].LastSeenAt {
			return out[i].LastSeenAt > out[j].LastSeenAt
		}
		return out[i].CreatedAt > out[j].CreatedAt
	})
	return out
}

// verifyPair 校验配对码；成功后签发令牌、写入设备并清除待配对请求。
func (ps *appPairStore) verifyPair(rid, code string) (appPairDevice, string, error) {
	if ps == nil {
		return appPairDevice{}, "", &appPairErr{Msg: "配对服务不可用", Fatal: true}
	}
	rid = strings.TrimSpace(rid)
	code = onlyDigits(strings.TrimSpace(code))
	now := time.Now()

	ps.mu.Lock()
	p := ps.pending
	if p == nil {
		ps.mu.Unlock()
		return appPairDevice{}, "", &appPairErr{Msg: "配对请求已失效，请重新发起连接", Fatal: true}
	}
	if rid != "" && rid != p.RID {
		ps.mu.Unlock()
		return appPairDevice{}, "", &appPairErr{Msg: "配对请求已变更，请重新输入电脑上显示的新配对码", Fatal: true}
	}
	if now.After(p.ExpiresAt) {
		ps.pending = nil
		ps.seq++
		notify := p.notify
		ps.mu.Unlock()
		if notify != nil {
			notify("配对码已过期，请重新连接")
		}
		ps.changed()
		return appPairDevice{}, "", &appPairErr{Msg: "配对码已过期，请重新连接", Fatal: true}
	}
	if len(code) != len(p.Code) || subtle.ConstantTimeCompare([]byte(code), []byte(p.Code)) != 1 {
		p.Attempts++
		remaining := appPairMaxAttempts - p.Attempts
		if remaining <= 0 {
			ps.pending = nil
			ps.seq++
			notify := p.notify
			ps.mu.Unlock()
			if notify != nil {
				notify("配对码错误次数过多，请重新连接")
			}
			ps.changed()
			return appPairDevice{}, "", &appPairErr{Msg: "配对码错误次数过多，请重新连接", Fatal: true}
		}
		ps.mu.Unlock()
		return appPairDevice{}, "", &appPairErr{
			Msg:       fmt.Sprintf("配对码不正确，还可尝试 %d 次", remaining),
			Remaining: remaining,
		}
	}

	token := appPairRandomHex(24)
	// 同一台手机重新配对时自动替换它的旧记录（优先按稳定 ClientID 匹配；旧版记录没有 ClientID 时按同名同型号同平台兜底），
	// 避免电脑端留下重复的已配对设备、也无需用户先在电脑上手动解除旧配对。
	if p.ClientID != "" {
		kept := make([]appPairDevice, 0, len(ps.devices))
		for _, d := range ps.devices {
			if d.ClientID == p.ClientID {
				continue
			}
			if d.ClientID == "" && d.Name == p.Name && d.Model == p.Model && d.Platform == p.Platform {
				continue
			}
			kept = append(kept, d)
		}
		ps.devices = kept
	}
	dev := appPairDevice{
		ID:         appPairRandomHex(8),
		ClientID:   p.ClientID,
		Name:       p.Name,
		Model:      p.Model,
		Platform:   p.Platform,
		Kind:       nearbyKindFromIdentity(p.Kind, p.Name, p.Model),
		TokenHash:  appPairHashToken(token),
		CreatedAt:  now.UnixMilli(),
		LastSeenAt: now.UnixMilli(),
	}
	ps.devices = append(ps.devices, dev)
	ps.pending = nil
	ps.seq++
	if ps.timer != nil {
		ps.timer.Stop()
		ps.timer = nil
	}
	_ = ps.saveLocked()
	ps.mu.Unlock()
	ps.changed()
	return dev, token, nil
}

// cancelPending 取消待配对请求（电脑端点击取消、或连接断开时调用）。
func (ps *appPairStore) cancelPending(rid, reason string) bool {
	if ps == nil {
		return false
	}
	ps.mu.Lock()
	p := ps.pending
	if p == nil || (rid != "" && rid != p.RID) {
		ps.mu.Unlock()
		return false
	}
	ps.pending = nil
	ps.seq++
	if ps.timer != nil {
		ps.timer.Stop()
		ps.timer = nil
	}
	notify := p.notify
	ps.mu.Unlock()
	if notify != nil {
		notify(reason)
	}
	ps.changed()
	return true
}

func (ps *appPairStore) findByToken(token string) (appPairDevice, bool) {
	token = strings.TrimSpace(token)
	if ps == nil || token == "" || len(token) > 256 {
		return appPairDevice{}, false
	}
	hash := appPairHashToken(token)
	ps.mu.Lock()
	defer ps.mu.Unlock()
	for i := range ps.devices {
		if subtle.ConstantTimeCompare([]byte(ps.devices[i].TokenHash), []byte(hash)) == 1 {
			ps.devices[i].LastSeenAt = time.Now().UnixMilli()
			_ = ps.saveLocked()
			return ps.devices[i], true
		}
	}
	return appPairDevice{}, false
}

func (ps *appPairStore) getDevice(id string) (appPairDevice, bool) {
	if ps == nil {
		return appPairDevice{}, false
	}
	id = strings.TrimSpace(id)
	ps.mu.Lock()
	defer ps.mu.Unlock()
	for _, d := range ps.devices {
		if d.ID == id {
			return d, true
		}
	}
	return appPairDevice{}, false
}

func (ps *appPairStore) revoke(id string) (appPairDevice, bool) {
	if ps == nil {
		return appPairDevice{}, false
	}
	id = strings.TrimSpace(id)
	ps.mu.Lock()
	var removed appPairDevice
	found := false
	for i := range ps.devices {
		if ps.devices[i].ID == id {
			removed = ps.devices[i]
			ps.devices = append(ps.devices[:i], ps.devices[i+1:]...)
			found = true
			break
		}
	}
	if found {
		_ = ps.saveLocked()
	}
	ps.mu.Unlock()
	if found {
		ps.changed()
	}
	return removed, found
}

func onlyDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

var errAppPairCancelled = errors.New("pairing cancelled")

// ---------------------------------------------------------------------------
// 本机页面 API：查看待配对码 / 已配对设备，取消配对，解除配对

func (m *mirrorManager) handleAppPairs(w http.ResponseWriter, r *http.Request) {
	if m == nil || m.pairs == nil {
		writeAPIError(w, errors.New("配对服务不可用"))
		return
	}
	if m.appCollab != nil {
		go m.appCollab.broadcastSeekOnce()
	}
	writeAPIOK(w, map[string]any{
		"pairing": m.pairs.snapshotPending(),
		"paired":  m.pairs.listDevices(),
	})
}

func (m *mirrorManager) handleAppPairCancel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		RID string `json:"rid"`
	}
	_ = readJSON(r, &req)
	ok := false
	if m != nil && m.pairs != nil {
		ok = m.pairs.cancelPending(strings.TrimSpace(req.RID), "电脑端已取消配对")
	}
	writeAPIOK(w, map[string]any{"cancelled": ok})
}

// handleAppInvite 处理电脑首页「把已配对手机拖到本机」发起的协同邀请：
// 校验设备仍在信任列表中后，向局域网广播低功耗 UDP 邀请包；手机端收到后凭
// 已保存的令牌自动连回 /ws/app（仍走完整 E2EE 握手与令牌认证，不绕过配对）。
func (m *mirrorManager) handleAppInvite(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	id := strings.TrimSpace(req.ID)
	if m == nil || m.pairs == nil || id == "" {
		writeAPIError(w, errors.New("缺少已配对设备 ID"))
		return
	}
	dev, ok := m.pairs.getDevice(id)
	if !ok {
		writeAPIError(w, errors.New("设备未配对或已解除配对"))
		return
	}
	sent := 0
	if m.appCollab != nil {
		sent = m.appCollab.sendInvite(dev)
	}
	name := dev.Name
	if name == "" {
		name = "手机"
	}
	writeAPIOK(w, map[string]any{"invited": id, "name": name, "sent": sent})
}

func (m *mirrorManager) handleAppUnpair(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	id := strings.TrimSpace(req.ID)
	if m == nil || m.pairs == nil || id == "" {
		writeAPIError(w, errors.New("缺少设备 ID"))
		return
	}
	removed, ok := m.pairs.revoke(id)
	if !ok {
		writeAPIError(w, errors.New("设备不存在或已解除"))
		return
	}
	if s := m.current(); s != nil && s.app != nil && s.app.deviceID == id {
		_ = s.app.sendJSON(map[string]any{"t": "unpaired", "reason": "电脑端已解除配对"})
		s.finish("已解除该设备配对")
	}
	name := removed.Name
	if name == "" {
		name = "手机"
	}
	writeAPIOK(w, map[string]any{"removed": id, "name": name})
}

// appCollabAuthWait 是等待手机端输入配对码的循环；成功返回设备与明文令牌。
// 所有出入消息均通过已建立的端到端加密通道（appSecureChannel）传输，配对码与令牌不再明文出现在局域网中。
func appCollabAuthWait(sec *appSecureChannel, ps *appPairStore, hello appCollabHello, name, model, platform, clientID, pcName string, onPublish func()) (appPairDevice, string, bool) {
	if ps == nil || sec == nil || sec.wc == nil {
		return appPairDevice{}, "", false
	}
	if strings.TrimSpace(pcName) == "" {
		pcName = "光埠快传"
	}
	pend := ps.beginPairKind(name, model, platform, hello.Kind, func(reason string) {
		_ = sec.writeText(mustJSON(map[string]any{"t": "pair-cancelled", "reason": reason}))
		sec.wc.close()
	}, clientID)
	if err := sec.writeText(mustJSON(map[string]any{
		"t": "pair-required", "v": appCollabProto, "rid": pend.RID,
		"expiresIn": int(appPairCodeTTL.Seconds()),
		"name":      pcName, "reason": "首次连接需要配对",
	})); err != nil {
		ps.cancelPending(pend.RID, "")
		return appPairDevice{}, "", false
	}
	if onPublish != nil {
		onPublish()
	}

	for {
		_ = sec.wc.conn.SetReadDeadline(pend.ExpiresAt.Add(2 * time.Second))
		kind, data, err := sec.readPlain()
		if err != nil {
			// 超时/断开：若仍在等待本请求则清理，让电脑端页面收起配对码。
			ps.cancelPending(pend.RID, "")
			return appPairDevice{}, "", false
		}
		if kind != appE2EEKindText {
			continue
		}
		var pm struct {
			T    string `json:"t"`
			RID  string `json:"rid"`
			Code string `json:"code"`
		}
		if err := json.Unmarshal(data, &pm); err != nil {
			continue
		}
		switch pm.T {
		case "ping":
			_ = sec.writeText(mustJSON(map[string]any{"t": "pong"}))
		case "bye":
			ps.cancelPending(pend.RID, "")
			return appPairDevice{}, "", false
		case "pair":
			dev, token, verr := ps.verifyPair(firstNonEmpty(pm.RID, pend.RID), pm.Code)
			if verr != nil {
				var pe *appPairErr
				if errors.As(verr, &pe) {
					_ = sec.writeText(mustJSON(map[string]any{
						"t": "pair-result", "ok": false, "rid": pend.RID,
						"error": pe.Msg, "fatal": pe.Fatal, "remaining": pe.Remaining,
					}))
					if pe.Fatal {
						return appPairDevice{}, "", false
					}
					continue
				}
				_ = sec.writeText(mustJSON(map[string]any{"t": "pair-result", "ok": false, "rid": pend.RID, "error": "配对失败，请重试"}))
				continue
			}
			_ = sec.writeText(mustJSON(map[string]any{
				"t": "paired", "ok": true, "v": appCollabProto, "rid": pend.RID,
				"deviceId": dev.ID, "name": name, "token": token,
			}))
			return dev, token, true
		}
	}
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return strings.TrimSpace(a)
	}
	return strings.TrimSpace(b)
}
