// SPDX-License-Identifier: GPL-3.0-only
//
// localsend.go: LinkBeam 对 LocalSend 协议 v2.x 的兼容实现（“闪传联盟”）。
//
//   - 发现：UDP 多播 224.0.0.167:53317 收发 announce，并用
//     POST /api/localsend/v2/register 互相登记；另有 /24 兜底扫描。
//   - 传输：自签 HTTPS（默认 TCP 53317），指纹 = 证书 DER 的 SHA-256。
//     接收端实现 /register、/prepare-upload、/upload、/cancel、/info；
//     发送端实现 prepare-upload → 逐文件 upload（TLS 指纹校验）。
//   - 收到的文件写入 received 目录并出现在传输动态里；发往 LocalSend
//     设备的任务也走同一套传输卡片与进度。
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	lsMulticastIP   = "224.0.0.167"
	lsMulticastPort = 53317
	lsDefaultPort   = 53317
	lsProtoVersion  = "2.0"
	lsPeerTTL       = 90 * time.Second
	lsAPIPrefix     = "/api/localsend/v2"
)

// lsDevice 是 LocalSend 的设备信息（announce / register / prepare-upload.info 共用）。
type lsDevice struct {
	Alias       string `json:"alias"`
	Version     string `json:"version,omitempty"`
	DeviceModel string `json:"deviceModel,omitempty"`
	DeviceType  string `json:"deviceType,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Port        int    `json:"port,omitempty"`
	Protocol    string `json:"protocol,omitempty"`
	Download    bool   `json:"download,omitempty"`
	Announce    bool   `json:"announce,omitempty"`
}

// lsFileMeta 是 prepare-upload 里的文件元数据（preview / metadata 等字段忽略）。
type lsFileMeta struct {
	ID       string `json:"id"`
	FileName string `json:"fileName"`
	Size     int64  `json:"size"`
	FileType string `json:"fileType,omitempty"`
	SHA256   string `json:"sha256,omitempty"`
}

type lsPeer struct {
	Info     lsDevice
	IP       string
	LastSeen int64
}

type lsSessionFile struct {
	Meta     lsFileMeta
	Token    string
	Received bool
	Saved    string
	Size     int64
}

type lsSession struct {
	ID       string
	PeerIP   string
	PeerName string
	Files    map[string]*lsSessionFile
	XferID   string
	Created  time.Time
}

func (s *lsSession) pending() bool {
	for _, f := range s.Files {
		if !f.Received {
			return true
		}
	}
	return false
}

type localSendService struct {
	app *uiApp

	mu          sync.Mutex
	off         bool
	on          bool
	port        int
	fingerprint string
	cert        tls.Certificate
	srv         *http.Server
	tlsLn       net.Listener
	udpConns    []*net.UDPConn // 每张已启用网卡一个多播监听（热点 + 家里 Wi-Fi 同时收公告）
	stopCh      chan struct{}
	errText     string
	udpErr      string
	peers       map[string]*lsPeer
	sessions    map[string]*lsSession

	// 测试注入：自定义监听端口（如 []int{0}）与关闭 UDP 多播。
	testPorts []int
	noUDP     bool
}

func newLocalSendService(a *uiApp) *localSendService {
	return &localSendService{
		app:      a,
		off:      loadConfig().LocalSendOff,
		peers:    map[string]*lsPeer{},
		sessions: map[string]*lsSession{},
	}
}

func (ls *localSendService) isOff() bool {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	return ls.off
}

// ---- identity (self-signed cert + sha256 fingerprint) ----

func lsIdentityDir() string { return filepath.Join(hwshareDataDir(), "localsend") }

// loadOrCreateLSIdentity 读取或生成自签证书（ECDSA P-256），并返回其 DER 的
// SHA-256 指纹（与 openssl x509 -fingerprint -sha256、LocalSend 的 fingerprint 一致）。
func loadOrCreateLSIdentity(lanIP string) (tls.Certificate, string, error) {
	dir := lsIdentityDir()
	certPath := filepath.Join(dir, "cert.pem")
	keyPath := filepath.Join(dir, "key.pem")
	if certPEM, err := os.ReadFile(certPath); err == nil {
		if keyPEM, err2 := os.ReadFile(keyPath); err2 == nil {
			if cert, err3 := tls.X509KeyPair(certPEM, keyPEM); err3 == nil && len(cert.Certificate) > 0 {
				sum := sha256.Sum256(cert.Certificate[0])
				return cert, hex.EncodeToString(sum[:]), nil
			}
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return tls.Certificate{}, "", fmt.Errorf("无法创建 LocalSend 密钥目录: %v", err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf("生成密钥失败: %v", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		serial = big.NewInt(time.Now().UnixNano())
	}
	ips := []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}
	if ip := net.ParseIP(lanIP); ip != nil {
		ips = append(ips, ip)
	}
	host, _ := os.Hostname()
	dns := []string{"localhost"}
	if host != "" {
		dns = append(dns, host)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "Lumferry LocalSend", Organization: []string{"Lumferry"}},
		NotBefore:             time.Now().Add(-24 * time.Hour),
		NotAfter:              time.Now().AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              dns,
		IPAddresses:           ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf("生成证书失败: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf("导出密钥失败: %v", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(certPath, certPEM, 0o600); err != nil {
		return tls.Certificate{}, "", err
	}
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		return tls.Certificate{}, "", err
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	sum := sha256.Sum256(der)
	return cert, hex.EncodeToString(sum[:]), nil
}

// ---- info payloads ----

func (ls *localSendService) coreInfo() lsDevice {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	return ls.coreInfoLocked()
}

func (ls *localSendService) coreInfoLocked() lsDevice {
	port := ls.port
	if port == 0 {
		port = lsDefaultPort
	}
	return lsDevice{
		Alias:       ls.app.localName(),
		Version:     lsProtoVersion,
		DeviceModel: "光埠快传 Lumferry",
		DeviceType:  "desktop",
		Fingerprint: ls.fingerprint,
		Port:        port,
		Protocol:    "https",
		Download:    false,
	}
}

func (a *uiApp) localSendInfo() map[string]any {
	ls := a.ls
	ls.mu.Lock()
	defer ls.mu.Unlock()
	peerCount := 0
	now := time.Now().UnixMilli()
	for _, p := range ls.peers {
		if now-p.LastSeen <= int64(lsPeerTTL/time.Millisecond) {
			peerCount++
		}
	}
	return map[string]any{
		"enabled":     !ls.off,
		"running":     ls.on,
		"port":        ls.port,
		"fingerprint": ls.fingerprint,
		"error":       ls.errText,
		"udpError":    ls.udpErr,
		"peers":       peerCount,
	}
}

func (a *uiApp) publishLocalSend() {
	a.hub.publish("localsend", a.localSendInfo())
}

// ---- lifecycle ----

func (ls *localSendService) candidatePorts() []int {
	if len(ls.testPorts) > 0 {
		return ls.testPorts
	}
	return []int{lsDefaultPort, lsDefaultPort + 1, lsDefaultPort + 2, lsDefaultPort + 3, lsDefaultPort + 4}
}

func (a *uiApp) startLocalSend() error {
	ls := a.ls
	ls.mu.Lock()
	if ls.on {
		ls.mu.Unlock()
		return nil
	}
	ls.mu.Unlock()

	lsHost := ""
	if p := a.primaryLAN(); p != nil {
		lsHost = p.Address
	}
	cert, fp, err := loadOrCreateLSIdentity(lsHost)
	if err != nil {
		ls.mu.Lock()
		ls.errText = err.Error()
		ls.mu.Unlock()
		a.publishLocalSend()
		return err
	}

	var (
		tcp     net.Listener
		port    int
		lastErr error
	)
	for _, p := range ls.candidatePorts() {
		l, e := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", p))
		if e == nil {
			tcp = l
			port = l.Addr().(*net.TCPAddr).Port
			break
		}
		lastErr = e
	}
	if tcp == nil {
		msg := fmt.Sprintf("监听 TCP %d 失败: %v（可能被其它 LocalSend 程序占用）", lsDefaultPort, lastErr)
		ls.mu.Lock()
		ls.errText = msg
		ls.mu.Unlock()
		a.publishLocalSend()
		return errors.New(msg)
	}

	tlsCfg := &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	tlsLn := tls.NewListener(tcp, tlsCfg)
	srv := &http.Server{Handler: ls.mux(), ReadHeaderTimeout: 15 * time.Second}
	stopCh := make(chan struct{})

	ls.mu.Lock()
	if ls.on {
		ls.mu.Unlock()
		_ = tlsLn.Close()
		return nil
	}
	ls.on = true
	ls.off = false
	ls.port = port
	ls.fingerprint = fp
	ls.cert = cert
	ls.srv = srv
	ls.tlsLn = tlsLn
	ls.stopCh = stopCh
	ls.errText = ""
	ls.udpErr = ""
	ls.mu.Unlock()

	go func() {
		err := srv.Serve(tlsLn)
		if err != nil && !errors.Is(err, http.ErrServerClosed) && a.ctx.Err() == nil {
			ls.mu.Lock()
			if ls.srv == srv {
				ls.on = false
				ls.errText = err.Error()
			}
			ls.mu.Unlock()
			a.publishLocalSend()
		}
	}()

	ls.persist(false)
	if !ls.noUDP {
		go ls.udpLoop(stopCh)
	}
	go ls.announceLoop(stopCh)
	go ls.autoDiscover(stopCh)
	a.publishLocalSend()
	return nil
}

func (ls *localSendService) persist(off bool) {
	configMu.Lock()
	cfg := loadConfigLocked()
	cfg.LocalSendOff = off
	_ = saveConfigLocked(cfg)
	configMu.Unlock()
	ls.mu.Lock()
	ls.off = off
	ls.mu.Unlock()
}

// stopLocalSend 关闭服务；markOff=true 表示用户主动关闭（写入配置），
// 退出程序时用 false 以免把“开机默认开启”改掉。
func (a *uiApp) stopLocalSend(markOff bool) {
	ls := a.ls
	ls.mu.Lock()
	if !ls.on {
		ls.mu.Unlock()
		if markOff {
			ls.persist(true)
		}
		return
	}
	stopCh := ls.stopCh
	srv := ls.srv
	udps := ls.udpConns
	ln := ls.tlsLn
	ls.on = false
	ls.srv = nil
	ls.tlsLn = nil
	ls.udpConns = nil
	ls.stopCh = nil
	ls.port = 0
	ls.peers = map[string]*lsPeer{}
	ls.sessions = map[string]*lsSession{}
	ls.mu.Unlock()
	if stopCh != nil {
		close(stopCh)
	}
	for _, c := range udps {
		if c != nil {
			_ = c.Close()
		}
	}
	if ln != nil {
		_ = ln.Close()
	}
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		_ = srv.Shutdown(ctx)
		cancel()
	}
	if markOff {
		ls.persist(true)
	}
	a.publishLocalSend()
	a.publishDevices()
}

func (a *uiApp) setLocalSendEnabled(on bool) error {
	if !on {
		a.stopLocalSend(true)
		return nil
	}
	return a.startLocalSend()
}

func (a *uiApp) handleLocalSendSwitch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		On *bool `json:"on"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	if req.On == nil {
		writeAPIError(w, errors.New("缺少 on 参数"))
		return
	}
	if err := a.setLocalSendEnabled(*req.On); err != nil {
		writeAPIError(w, err)
		return
	}
	writeAPIOK(w, map[string]any{"localsend": a.localSendInfo()})
}

func (a *uiApp) handleLocalSendScan(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if !a.ls.isOn() {
		writeAPIError(w, errors.New("LocalSend 兼容服务未开启"))
		return
	}
	go a.ls.sweep()
	writeAPIOK(w, map[string]any{"localsend": a.localSendInfo()})
}

func (ls *localSendService) isOn() bool {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	return ls.on
}

// ---- discovery (UDP multicast + register) ----

// udpLoop 在每张已启用网卡上各开一个多播监听（224.0.0.167:53317），
// 这样手机连电脑热点还是连家里 Wi-Fi，发出的 LocalSend 公告都能收到。
func (ls *localSendService) udpLoop(stopCh chan struct{}) {
	addr := &net.UDPAddr{IP: net.ParseIP(lsMulticastIP).To4(), Port: lsMulticastPort}
	var conns []*net.UDPConn
	seen := map[string]bool{}
	open := func(ifc *net.Interface, key string) {
		if seen[key] {
			return
		}
		seen[key] = true
		c, err := net.ListenMulticastUDP("udp4", ifc, addr)
		if err == nil && c != nil {
			conns = append(conns, c)
		}
	}
	for _, ifc := range ls.lanInterfaces() {
		open(ifc, ifc.Name)
	}
	if len(conns) == 0 {
		open(nil, "")
	}
	if len(conns) == 0 {
		ls.mu.Lock()
		ls.udpErr = "多播监听失败: 没有可用的网络接口"
		ls.mu.Unlock()
		ls.app.publishLocalSend()
		return
	}
	for _, c := range conns {
		_ = c.SetReadBuffer(256 << 10)
	}
	ls.mu.Lock()
	if ls.stopCh != stopCh {
		ls.mu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
		return
	}
	ls.udpConns = conns
	ls.udpErr = ""
	ls.mu.Unlock()
	go func() {
		<-stopCh
		for _, c := range conns {
			_ = c.Close()
		}
	}()
	for _, c := range conns {
		go ls.udpReadLoop(c)
	}
}

func (ls *localSendService) udpReadLoop(conn *net.UDPConn) {
	buf := make([]byte, 64<<10)
	for {
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		var dev lsDevice
		if json.Unmarshal(buf[:n], &dev) != nil || (dev.Alias == "" && dev.Fingerprint == "") {
			continue
		}
		ls.handleAnnounce(&dev, from.IP.String())
	}
}

// lanInterfaces 返回所有已启用网卡对应的 *net.Interface（按 activeLANs 顺序）。
func (ls *localSendService) lanInterfaces() []*net.Interface {
	var out []*net.Interface
	seen := map[string]bool{}
	for _, l := range ls.app.activeLANs() {
		if l == nil || l.Name == "" || seen[l.Name] {
			continue
		}
		seen[l.Name] = true
		if ifc, err := net.InterfaceByName(l.Name); err == nil {
			out = append(out, ifc)
		}
	}
	return out
}

func (ls *localSendService) handleAnnounce(dev *lsDevice, ip string) {
	if dev.Fingerprint != "" && dev.Fingerprint == ls.ownFingerprint() {
		return
	}
	d := *dev
	if d.Port <= 0 {
		d.Port = lsDefaultPort
	}
	if d.Protocol == "" {
		d.Protocol = "https"
	}
	if d.Version == "" {
		d.Version = lsProtoVersion
	}
	announce := d.Announce
	d.Announce = false
	// 本机任意网卡地址发来的公告都属于“同一台电脑”（包括本软件自己、热点网卡
	// 上的回环公告，以及同机安装的其它 LocalSend 兼容程序），不应出现在附近设备里。
	if isLocalHostIP(net.ParseIP(ip)) {
		return
	}
	if changed := ls.addPeer(ip, &d); changed {
		go ls.app.publishDevices()
	}
	if announce {
		// 对方在“公告”，按协议回一个 register 让对方也看到我们。
		go ls.registerPeer(ip, d.Port, d.Protocol, d.Fingerprint)
	}
}

func (ls *localSendService) ownFingerprint() string {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	return ls.fingerprint
}

// addPeer 记录/刷新一个 LocalSend 设备；返回设备信息是否有变化（用于推送雷达）。
func (ls *localSendService) addPeer(ip string, dev *lsDevice) bool {
	if ip == "" || isLocalHostIP(net.ParseIP(ip)) {
		return false
	}
	d := *dev
	d.Port = portOr(d.Port, lsDefaultPort)
	if d.Protocol == "" {
		d.Protocol = "https"
	}
	if d.Version == "" {
		d.Version = lsProtoVersion
	}
	key := d.Fingerprint
	if key == "" {
		key = ip
	}
	now := time.Now().UnixMilli()
	ls.mu.Lock()
	defer ls.mu.Unlock()
	// 同一设备（指纹相同）换了 IP，或同 IP 换了指纹：清掉旧记录
	for k, p := range ls.peers {
		if k == key {
			continue
		}
		if (d.Fingerprint != "" && p.Info.Fingerprint == d.Fingerprint) || (p.IP == ip && p.Info.Port == d.Port) || (d.Fingerprint == "" && p.IP == ip) {
			delete(ls.peers, k)
		}
	}
	old, ok := ls.peers[key]
	changed := !ok || old.IP != ip || old.Info.Alias != d.Alias || old.Info.Port != d.Port ||
		old.Info.Protocol != d.Protocol || old.Info.DeviceType != d.DeviceType || old.Info.DeviceModel != d.DeviceModel
	if !ok && len(ls.peers) >= 64 {
		// 超过 64 个设备时淘汰最久没见到的
		var oldestKey string
		var oldest int64
		for k, p := range ls.peers {
			if oldestKey == "" || p.LastSeen < oldest {
				oldestKey, oldest = k, p.LastSeen
			}
		}
		if oldestKey != "" {
			delete(ls.peers, oldestKey)
		}
	}
	ls.peers[key] = &lsPeer{Info: d, IP: ip, LastSeen: now}
	return changed
}

// localHostIPSet 返回本机所有非回环 IPv4 网卡地址的集合（WLAN、以太网、
// 移动热点、虚拟网卡都算本机）。每次实时枚举，热点开关后无需重启。
func localHostIPSet() map[string]bool {
	out := map[string]bool{}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return out
	}
	for _, a := range addrs {
		var aip net.IP
		switch v := a.(type) {
		case *net.IPNet:
			aip = v.IP
		case *net.IPAddr:
			aip = v.IP
		}
		if a4 := aip.To4(); a4 != nil && !a4.IsLoopback() {
			out[a4.String()] = true
		}
	}
	return out
}

// uiDeviceIP 从 uiDevice 的 IP 字段或 Host（裸 IP / IP:端口 / ls:IP:端口）
// 中提取地址，用于剔除本机自身的设备条目。
func uiDeviceIP(d uiDevice) net.IP {
	if ip := net.ParseIP(strings.TrimSpace(d.IP)); ip != nil {
		return ip
	}
	h := strings.TrimSpace(d.Host)
	h = strings.TrimPrefix(h, "ls:")
	h = strings.TrimPrefix(h, "smb:")
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	return net.ParseIP(strings.Trim(h, "[]"))
}

// isLocalHostIP 报告 ip 是否属于本机任意一张网卡（热点/虚拟网卡也算本机）。
// 回环地址不参与过滤：单元测试与同机自测会用 127.0.0.1 模拟远端设备。
func isLocalHostIP(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil || ip4.IsLoopback() {
		return false
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, a := range addrs {
		var aip net.IP
		switch v := a.(type) {
		case *net.IPNet:
			aip = v.IP
		case *net.IPAddr:
			aip = v.IP
		}
		if a4 := aip.To4(); a4 != nil && a4.Equal(ip4) {
			return true
		}
	}
	return false
}

func portOr(p, def int) int {
	if p <= 0 {
		return def
	}
	return p
}

// announceLoop 每 5 秒发一次公告（多播 + 子网广播），清理过期设备，并定期向已知设备 register。
func (ls *localSendService) announceLoop(stopCh chan struct{}) {
	type target struct{ conn *net.UDPConn }
	var targets []target
	for _, addr := range ls.announceTargets() {
		if c := ls.openAnnounceConn(addr); c != nil {
			targets = append(targets, target{conn: c})
		}
	}
	if len(targets) > 0 {
		defer func() {
			for _, t := range targets {
				_ = t.conn.Close()
			}
		}()
	}
	send := func() {
		if len(targets) == 0 {
			return
		}
		info := ls.coreInfo()
		info.Announce = true
		b, err := json.Marshal(info)
		if err != nil {
			return
		}
		for _, t := range targets {
			_, _ = t.conn.Write(b)
		}
	}
	tick := 0
	send()
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-stopCh:
			return
		case <-t.C:
			tick++
			send()
			// 清理超过 TTL 的对端
			now := time.Now().UnixMilli()
			removed := false
			var refresh []*lsPeer
			ls.mu.Lock()
			for k, p := range ls.peers {
				if now-p.LastSeen > int64(lsPeerTTL/time.Millisecond) {
					delete(ls.peers, k)
					removed = true
				} else if tick%3 == 0 {
					cp := *p
					refresh = append(refresh, &cp)
				}
			}
			ls.mu.Unlock()
			if removed {
				ls.app.publishDevices()
			} else if len(refresh) > 0 {
				// 设备列表的“新鲜度”变了，也推一次，避免雷达上过期消失
				ls.app.publishDevices()
			}
			if tick%3 == 0 {
				for _, p := range refresh {
					go ls.registerPeer(p.IP, p.Info.Port, p.Info.Protocol, p.Info.Fingerprint)
				}
			}
		}
	}
}

// announceTargets 返回公告地址：标准多播组 + 子网广播（有些 Windows 热点/路由器不放行多播，
// 广播在局域网内更稳，且官方 LocalSend 监听同一 UDP 端口也能收到）。
func (ls *localSendService) announceTargets() []*net.UDPAddr {
	out := []*net.UDPAddr{{IP: net.ParseIP(lsMulticastIP).To4(), Port: lsMulticastPort}}
	seen := map[string]bool{}
	for _, l := range ls.app.activeLANs() {
		if l == nil || l.Broadcast == nil {
			continue
		}
		b := l.Broadcast.To4()
		if b == nil || seen[b.String()] {
			continue
		}
		seen[b.String()] = true
		out = append(out, &net.UDPAddr{IP: b, Port: lsMulticastPort})
	}
	return out
}

// announceSrcIP 选发送源地址：发往某张网卡的子网广播时用那张网卡的 IP
// （否则 Windows 会按默认路由从另一张网卡发出去，热点上的手机收不到）；组播用主网卡。
func (ls *localSendService) announceSrcIP(dst *net.UDPAddr) net.IP {
	for _, l := range ls.app.activeLANs() {
		if l != nil && dst != nil && l.Broadcast != nil && l.Broadcast.Equal(dst.IP) {
			if ip := net.ParseIP(l.Address).To4(); ip != nil {
				return ip
			}
		}
	}
	if lans := ls.app.activeLANs(); len(lans) > 0 && lans[0] != nil {
		return net.ParseIP(lans[0].Address).To4()
	}
	return nil
}

func (ls *localSendService) openAnnounceConn(dst *net.UDPAddr) *net.UDPConn {
	var src *net.UDPAddr
	if ip := ls.announceSrcIP(dst); ip != nil {
		src = &net.UDPAddr{IP: ip}
	}
	conn, err := net.DialUDP("udp4", src, dst)
	if err != nil {
		conn, err = net.DialUDP("udp4", nil, dst)
	}
	if err != nil {
		return nil
	}
	return conn
}

// autoDiscover 启动后自动做一轮 /24 兜底扫描，此后每 5 分钟一次；
// 这样即使路由器屏蔽了多播/广播，也能和同一局域网里的 LocalSend 设备互相发现。
// 性能：每次扫 3 张网卡 ≈ 760 个地址，且每个地址都做 TLS+HTTP 尝试很费 CPU，
// 所以拉长到 5 分钟，并在 sweep 里先做一次极短的 TCP 预检（见 quickTCPAlive）。
func (ls *localSendService) autoDiscover(stopCh chan struct{}) {
	if ls.noUDP || len(ls.testPorts) > 0 {
		return // 测试注入端口时不扫真实网段
	}
	select {
	case <-stopCh:
		return
	case <-time.After(1500 * time.Millisecond):
	}
	ls.sweep()
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-stopCh:
			return
		case <-t.C:
			ls.sweep()
		}
	}
}

// sweep 主动搜一遍：发公告 + 对每张已启用网卡的 /24 网段逐个尝试 register（兜底多播被禁的情况）。
func (ls *localSendService) sweep() {
	info := ls.coreInfo()
	info.Announce = true
	if b, err := json.Marshal(info); err == nil {
		for _, addr := range ls.announceTargets() {
			if conn := ls.openAnnounceConn(addr); conn != nil {
				_, _ = conn.Write(b)
				_ = conn.Close()
			}
		}
	}
	seenNet := map[string]bool{}
	sem := make(chan struct{}, 32)
	var wg sync.WaitGroup
	for _, l := range ls.app.activeLANs() {
		if l == nil {
			continue
		}
		ip4 := net.ParseIP(l.Address).To4()
		if ip4 == nil {
			continue
		}
		prefix := l.Prefix
		if prefix <= 0 || prefix > 30 {
			prefix = 24
		}
		key := fmt.Sprintf("%d.%d.%d/%d", ip4[0], ip4[1], ip4[2], prefix)
		if prefix == 24 {
			if seenNet[key] {
				continue
			}
			seenNet[key] = true
			for i := 1; i <= 254; i++ {
				host := fmt.Sprintf("%d.%d.%d.%d", ip4[0], ip4[1], ip4[2], i)
				sem <- struct{}{}
				wg.Add(1)
				go func(h string) {
					defer wg.Done()
					defer func() { <-sem }()
					if !quickTCPAlive(h, lsDefaultPort) {
						return
					}
					ls.registerSmart(h, lsDefaultPort)
				}(host)
			}
			continue
		}
		// 非 /24：只扫同子网里本机附近的一段（最多 254 个地址）。
		mask := net.CIDRMask(prefix, 32)
		netIP := ip4.Mask(mask)
		ones, _ := mask.Size()
		size := 1 << (32 - ones)
		if size > 256 {
			size = 256
		}
		for off := 1; off < size; off++ {
			b := []byte{netIP[0], netIP[1], netIP[2], netIP[3]}
			v := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
			v += uint32(off)
			host := fmt.Sprintf("%d.%d.%d.%d", byte(v>>24), byte(v>>16), byte(v>>8), byte(v))
			sem <- struct{}{}
			wg.Add(1)
			go func(h string) {
				defer wg.Done()
				defer func() { <-sem }()
				if !quickTCPAlive(h, lsDefaultPort) {
					return
				}
				ls.registerSmart(h, lsDefaultPort)
			}(host)
		}
	}
	wg.Wait()
	ls.app.publishDevices()
}

// quickTCPAlive 用很短的 TCP 连接预检对方 LocalSend 端口是否真的在监听。
// /24 兜底扫描里绝大多数地址是空的：裸 TCP 连接失败即退出，省掉对空地址做
// TLS 握手 + HTTP 请求（失败还会换 http 再试一次）的大量 socket/TLS 分配与后台 CPU。
func quickTCPAlive(ip string, port int) bool {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(ip, strconv.Itoa(port)), 350*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// registerSmart 不知道对方说 http 还是 https 时：先试 https，握手失败再试 http。
func (ls *localSendService) registerSmart(ip string, port int) {
	ls.registerPeer(ip, port, "https", "")
}

// registerPeer 向对端 POST /api/localsend/v2/register 登记自己并取回对方信息。
func (ls *localSendService) registerPeer(ip string, port int, protocol, fingerprint string) {
	if ip == "" {
		return
	}
	port = portOr(port, lsDefaultPort)
	if protocol == "" {
		protocol = "https"
	}
	info := ls.coreInfo()
	body, err := json.Marshal(info)
	if err != nil {
		return
	}
	do := func(proto string) (*lsDevice, error) {
		u := fmt.Sprintf("%s://%s%s/register", proto, net.JoinHostPort(ip, strconv.Itoa(port)), lsAPIPrefix)
		client := ls.newClient(proto, fingerprint, 3*time.Second)
		resp, err := client.Post(u, "application/json", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("register HTTP %d", resp.StatusCode)
		}
		var dev lsDevice
		if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&dev); err != nil {
			return nil, err
		}
		return &dev, nil
	}
	dev, err := do(protocol)
	if err != nil && protocol == "https" && fingerprint == "" {
		if dev2, err2 := do("http"); err2 == nil {
			dev, err = dev2, nil
			protocol = "http"
		}
	}
	if err != nil || dev == nil {
		return
	}
	dev.Port = port
	dev.Protocol = protocol
	dev.Announce = false
	if dev.Fingerprint == "" && protocol == "http" {
		dev.Fingerprint = ""
	}
	if dev.Fingerprint != "" && dev.Fingerprint == ls.ownFingerprint() {
		return
	}
	if changed := ls.addPeer(ip, dev); changed {
		ls.app.publishDevices()
	}
}

// ---- device list integration ----

func lsKind(deviceType, model string) string {
	switch strings.ToLower(deviceType) {
	case "mobile":
		// 手机端的 deviceModel 常填厂商/型号（如 GOT-W09、MatePad Pro），统一按同一套形态证据识别平板。
		if ev := nearbyKindEvidence("", model); ev == "tablet" {
			return "tablet"
		}
		return "phone"
	case "desktop", "headless", "server":
		return "computer"
	default:
		return "device"
	}
}

// deviceSnapshots 把当前新鲜的 LocalSend 设备转成雷达设备（Host 用 ls:<ip>:<port> 避免和华为设备撞 key）。
func (ls *localSendService) deviceSnapshots() []uiDevice {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if !ls.on || ls.off {
		return nil
	}
	now := time.Now().UnixMilli()
	out := make([]uiDevice, 0, len(ls.peers))
	for _, p := range ls.peers {
		if now-p.LastSeen > int64(lsPeerTTL/time.Millisecond) {
			continue
		}
		if isLocalHostIP(net.ParseIP(p.IP)) {
			continue // 网卡热切换后再次兜底过滤本机来源
		}
		port := portOr(p.Info.Port, lsDefaultPort)
		proto := p.Info.Protocol
		if proto == "" {
			proto = "https"
		}
		out = append(out, uiDevice{
			Host:        fmt.Sprintf("ls:%s:%d", p.IP, port),
			IP:          p.IP,
			Port:        port,
			Name:        p.Info.Alias,
			Brand:       "LocalSend",
			Kind:        lsKind(p.Info.DeviceType, p.Info.DeviceModel+" "+p.Info.Alias),
			Version:     p.Info.Version,
			Source:      "localsend",
			Fingerprint: p.Info.Fingerprint,
			Protocol:    proto,
			LastSeen:    p.LastSeen,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (a *uiApp) lsDeviceByHost(host string) *uiDevice {
	if a.ls == nil || !strings.HasPrefix(host, "ls:") {
		return nil
	}
	for _, d := range a.ls.deviceSnapshots() {
		if d.Host == host {
			cp := d
			return &cp
		}
	}
	return nil
}

// ---- TLS / HTTP client helpers ----

func (ls *localSendService) newClient(protocol, fingerprint string, timeout time.Duration) *http.Client {
	fp := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(fingerprint), ":", ""))
	// 协议规范写明：fingerprint 在 HTTPS 模式下可以是随机串（极光妙传等用 UUID），
	// 只有对方给的是 64 位 SHA-256 hex（官方 LocalSend）时才与证书 DER 指纹比对。
	pinCert := isSHA256Hex(fp)
	tr := &http.Transport{
		DisableKeepAlives: false,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
			// 自签证书：用证书 DER 的 SHA-256 指纹（LocalSend 约定）代替 CA 校验
			InsecureSkipVerify: true,
			VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
				if protocol == "http" {
					return nil
				}
				if len(rawCerts) == 0 {
					return errors.New("对方没有提供 TLS 证书")
				}
				if fp == "" || !pinCert {
					return nil
				}
				sum := sha256.Sum256(rawCerts[0])
				got := hex.EncodeToString(sum[:])
				if subtle.ConstantTimeCompare([]byte(got), []byte(fp)) != 1 {
					return errors.New("对方证书指纹不匹配，可能不是同一台设备")
				}
				return nil
			},
		},
	}
	return &http.Client{Transport: tr, Timeout: timeout}
}

func lsScheme(protocol string) string {
	if protocol == "http" {
		return "http"
	}
	return "https"
}

func isSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func writeLSJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

// ---- server (receiver) ----

func (ls *localSendService) mux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc(lsAPIPrefix+"/register", ls.handleRegister)
	mux.HandleFunc(lsAPIPrefix+"/info", ls.handleInfo)
	mux.HandleFunc(lsAPIPrefix+"/prepare-upload", ls.handlePrepareUpload)
	mux.HandleFunc(lsAPIPrefix+"/upload", ls.handleUpload)
	mux.HandleFunc(lsAPIPrefix+"/cancel", ls.handleCancel)
	mux.HandleFunc(lsAPIPrefix+"/prepare-download", ls.handleNoDownload)
	mux.HandleFunc(lsAPIPrefix+"/download", ls.handleNoDownload)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	return mux
}

func (ls *localSendService) handleNoDownload(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "download API not enabled", http.StatusForbidden)
}

func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (ls *localSendService) handleInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	writeLSJSON(w, http.StatusOK, ls.coreInfo())
}

func (ls *localSendService) handleRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var dev lsDevice
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&dev); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	if dev.Port <= 0 {
		dev.Port = lsDefaultPort
	}
	if dev.Protocol == "" {
		dev.Protocol = "https"
	}
	dev.Announce = false
	ip := remoteIP(r)
	if dev.Fingerprint != "" && dev.Fingerprint == ls.ownFingerprint() {
		writeLSJSON(w, http.StatusOK, ls.coreInfo())
		return
	}
	if changed := ls.addPeer(ip, &dev); changed {
		go ls.app.publishDevices()
	}
	writeLSJSON(w, http.StatusOK, ls.coreInfo())
}

func (ls *localSendService) handlePrepareUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Info  lsDevice              `json:"info"`
		Files map[string]lsFileMeta `json:"files"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&req); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	if len(req.Files) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	ip := remoteIP(r)
	// 记录发送方（顺带让对方出现在雷达 / 面板里）
	info := req.Info
	if info.Port <= 0 {
		info.Port = lsDefaultPort
	}
	if info.Protocol == "" {
		info.Protocol = "https"
	}
	info.Announce = false
	if info.Fingerprint == "" || info.Fingerprint != ls.ownFingerprint() {
		if ls.addPeer(ip, &info) {
			go ls.app.publishDevices()
		}
	}

	// 别的设备正在传输中 → 409
	ls.mu.Lock()
	for _, s := range ls.sessions {
		if s.PeerIP != ip && s.pending() && time.Since(s.Created) < 90*time.Second {
			ls.mu.Unlock()
			http.Error(w, "blocked by another session", http.StatusConflict)
			return
		}
	}
	ls.mu.Unlock()

	sid := randomHex(8)
	sess := &lsSession{ID: sid, PeerIP: ip, PeerName: info.Alias, Files: map[string]*lsSessionFile{}, Created: time.Now()}
	if sess.PeerName == "" {
		sess.PeerName = ip
	}
	respFiles := make(map[string]string, len(req.Files))
	var total uint64
	for key, meta := range req.Files {
		if meta.ID == "" {
			meta.ID = key
		}
		token := randomHex(4)
		sess.Files[key] = &lsSessionFile{Meta: meta, Token: token}
		respFiles[key] = token
		if meta.Size > 0 {
			total += uint64(meta.Size)
		}
	}

	// 建传输卡片（在 ls.mu 外调用 addTransfer，避免锁顺序问题）
	ls.mu.Lock()
	ls.sessions[sid] = sess
	ls.mu.Unlock()

	tr := &uiTransfer{
		Dir: "recv", Kind: "localsend", Peer: "ls:" + ip + ":" + strconv.Itoa(info.Port), PeerName: sess.PeerName,
		Count: len(sess.Files), Total: total, State: "receiving",
		Message: "正在接收…（LocalSend）", Cancelable: true,
		Proto: "闪传联盟 · LocalSend v2", Enc: true,
	}
	tr.cancel = func() { ls.cancelSession(sid, "已取消") }
	tr = ls.app.addTransfer(tr)
	ls.mu.Lock()
	if cur, ok := ls.sessions[sid]; ok {
		cur.XferID = tr.ID
	}
	ls.mu.Unlock()

	writeLSJSON(w, http.StatusOK, map[string]any{"sessionId": sid, "files": respFiles})
}

func (ls *localSendService) handleUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	sid, fid, token := q.Get("sessionId"), q.Get("fileId"), q.Get("token")
	if sid == "" || fid == "" || token == "" {
		http.Error(w, "missing parameters", http.StatusBadRequest)
		return
	}
	ip := remoteIP(r)

	ls.mu.Lock()
	sess := ls.sessions[sid]
	if sess == nil {
		ls.mu.Unlock()
		http.Error(w, "unknown session", http.StatusForbidden)
		return
	}
	if sess.PeerIP != ip {
		ls.mu.Unlock()
		http.Error(w, "ip mismatch", http.StatusForbidden)
		return
	}
	sf := sess.Files[fid]
	if sf == nil || subtle.ConstantTimeCompare([]byte(sf.Token), []byte(token)) != 1 {
		ls.mu.Unlock()
		http.Error(w, "invalid token", http.StatusForbidden)
		return
	}
	if sf.Received {
		ls.mu.Unlock()
		http.Error(w, "already received", http.StatusConflict)
		return
	}
	meta := sf.Meta
	xferID := sess.XferID
	ls.mu.Unlock()

	dir := ls.app.recvDirPath()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		http.Error(w, "receiver io error", http.StatusInternalServerError)
		return
	}
	tmp := filepath.Join(dir, fmt.Sprintf(".ls-%s-%s.part", sid, randomHex(4)))
	f, err := os.Create(tmp)
	if err != nil {
		http.Error(w, "receiver io error", http.StatusInternalServerError)
		return
	}
	wantHash := strings.ToLower(strings.TrimSpace(meta.SHA256))
	var hasher io.Writer = io.Discard
	var h = sha256.New()
	if wantHash != "" {
		hasher = h
	}
	bw := bufio.NewWriterSize(f, 1<<20)
	n, copyErr := io.Copy(io.MultiWriter(bw, hasher), r.Body)
	if copyErr == nil {
		copyErr = bw.Flush()
	}
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(tmp)
		ls.failSession(sid, xferID, "接收中断：连接被对方断开")
		http.Error(w, "receiver io error", http.StatusInternalServerError)
		return
	}
	if wantHash != "" {
		got := hex.EncodeToString(h.Sum(nil))
		if got != wantHash {
			_ = os.Remove(tmp)
			ls.failSession(sid, xferID, "文件校验失败（sha256 不匹配）")
			http.Error(w, "checksum mismatch", http.StatusUnprocessableEntity)
			return
		}
	}
	name := meta.FileName
	if strings.TrimSpace(name) == "" {
		name = "localsend-file"
	}
	dest := uiUniquePath(dir, name)
	if err := os.Rename(tmp, dest); err != nil {
		// 跨盘或占用时退回复制
		if err2 := copyFileSimple(tmp, dest); err2 != nil {
			_ = os.Remove(tmp)
			ls.failSession(sid, xferID, "保存失败："+err.Error())
			http.Error(w, "receiver io error", http.StatusInternalServerError)
			return
		}
		_ = os.Remove(tmp)
	}

	ls.mu.Lock()
	sess = ls.sessions[sid]
	if sess == nil {
		ls.mu.Unlock()
		http.Error(w, "unknown session", http.StatusForbidden)
		return
	}
	sf = sess.Files[fid]
	var doneCount int
	var allDone bool
	var sumDone uint64
	var saved []string
	if sf != nil {
		sf.Received = true
		sf.Saved = dest
		sf.Size = n
	}
	allDone = !sess.pending()
	for _, x := range sess.Files {
		if x.Received {
			doneCount++
			sumDone += uint64(x.Size)
			saved = append(saved, x.Saved)
		}
	}
	if allDone {
		delete(ls.sessions, sid)
	}
	ls.mu.Unlock()

	if xferID != "" {
		ls.app.updateTransfer(xferID, func(x *uiTransfer) {
			x.Done = sumDone
			if sumDone > x.Total {
				x.Total = sumDone
			}
			x.Saved = append([]string(nil), saved...)
			x.State = "receiving"
			x.Message = fmt.Sprintf("正在接收… %d/%d", doneCount, x.Count)
			if allDone {
				x.State = "done"
				x.Message = "已保存"
				x.Cancelable = false
			}
		})
	}
	w.WriteHeader(http.StatusOK)
}

// copyFileSimple 是 os.Rename 失败时的兜底复制。
func copyFileSimple(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := copyBuffered(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	return out.Close()
}

func (ls *localSendService) handleCancel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	sid := r.URL.Query().Get("sessionId")
	if sid == "" {
		http.Error(w, "missing parameters", http.StatusBadRequest)
		return
	}
	ls.mu.Lock()
	sess := ls.sessions[sid]
	var xferID string
	if sess != nil {
		if sess.PeerIP != remoteIP(r) {
			ls.mu.Unlock()
			http.Error(w, "ip mismatch", http.StatusForbidden)
			return
		}
		xferID = sess.XferID
		delete(ls.sessions, sid)
	}
	ls.mu.Unlock()
	if xferID != "" {
		ls.app.updateTransfer(xferID, func(x *uiTransfer) {
			x.State = "cancelled"
			x.Message = "对方已取消"
			x.Cancelable = false
		})
	}
	w.WriteHeader(http.StatusOK)
}

// cancelSession 本地点“取消”时结束会话并通知对方。
func (ls *localSendService) cancelSession(sid, msg string) {
	ls.mu.Lock()
	sess := ls.sessions[sid]
	var xferID string
	if sess != nil {
		xferID = sess.XferID
		delete(ls.sessions, sid)
	}
	ls.mu.Unlock()
	if xferID != "" {
		ls.app.updateTransfer(xferID, func(x *uiTransfer) {
			if x.State == "done" || x.State == "failed" || x.State == "cancelled" {
				return
			}
			x.State = "cancelled"
			x.Message = msg
			x.Cancelable = false
		})
	}
}

func (ls *localSendService) failSession(sid, xferID, msg string) {
	ls.mu.Lock()
	delete(ls.sessions, sid)
	ls.mu.Unlock()
	if xferID != "" {
		ls.app.updateTransfer(xferID, func(x *uiTransfer) {
			x.State = "failed"
			x.Message = msg
			x.Cancelable = false
		})
	}
}

// ---- client (sender) ----

func (ls *localSendService) sendFiles(dev uiDevice, files []Outgoing) (string, error) {
	if len(files) == 0 {
		return "", errors.New("请先添加要发送的文件")
	}
	if dev.IP == "" {
		return "", errors.New("设备地址无效")
	}
	stopCh := make(chan struct{})
	var once sync.Once
	var total uint64
	for _, f := range files {
		total += f.Size
	}
	t := &uiTransfer{
		Dir: "send", Kind: "localsend", Peer: dev.Host, PeerName: dev.Name,
		Count: len(files), Total: total, State: "waiting_confirm",
		Message: "等待对方确认…（在 LocalSend 里点“接收”）", Cancelable: true,
		Proto: "闪传联盟 · LocalSend v2", Enc: true,
	}
	t.cancel = func() { once.Do(func() { close(stopCh) }) }
	t = ls.app.addTransfer(t)
	go ls.runSend(t.ID, dev, files, total, stopCh)
	return t.ID, nil
}

func (ls *localSendService) runSend(xferID string, dev uiDevice, files []Outgoing, total uint64, stopCh chan struct{}) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-stopCh:
			cancel()
		case <-ctx.Done():
		}
	}()
	fail := func(msg string) {
		ls.app.updateTransfer(xferID, func(x *uiTransfer) {
			x.State = "failed"
			x.Message = msg
			x.Cancelable = false
		})
	}
	cancelled := func() {
		ls.app.updateTransfer(xferID, func(x *uiTransfer) {
			x.State = "cancelled"
			x.Message = "已取消"
			x.Cancelable = false
		})
	}

	proto := dev.Protocol
	if proto == "" {
		proto = "https"
	}
	scheme := lsScheme(proto)
	base := fmt.Sprintf("%s://%s%s", scheme, net.JoinHostPort(dev.IP, strconv.Itoa(portOr(dev.Port, lsDefaultPort))), lsAPIPrefix)
	client := ls.newClient(proto, dev.Fingerprint, 0)

	type metaItem struct {
		key  string
		file Outgoing
	}
	items := make([]metaItem, 0, len(files))
	metas := make(map[string]lsFileMeta, len(files))
	for i, f := range files {
		key := strconv.Itoa(i)
		name := f.Name
		if name == "" {
			name = filepath.Base(f.Path)
		}
		ft := mime.TypeByExtension(filepath.Ext(name))
		if ft == "" {
			ft = "application/octet-stream"
		}
		metas[key] = lsFileMeta{ID: key, FileName: name, Size: int64(f.Size), FileType: ft}
		items = append(items, metaItem{key: key, file: f})
	}

	// 1) prepare-upload（对方设备上会弹出接收确认，可能要等一会儿）
	prepCtx, prepCancel := context.WithTimeout(ctx, 3*time.Minute)
	defer prepCancel()
	body, _ := json.Marshal(map[string]any{"info": ls.coreInfo(), "files": metas})
	req, err := http.NewRequestWithContext(prepCtx, http.MethodPost, base+"/prepare-upload", bytes.NewReader(body))
	if err != nil {
		fail("构造请求失败：" + err.Error())
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			cancelled()
			return
		}
		fail(lsNetErrText(err, prepCtx))
		return
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNoContent:
		ls.app.updateTransfer(xferID, func(x *uiTransfer) {
			x.State = "done"
			x.Message = "对方无需接收这些文件"
			x.Cancelable = false
		})
		return
	case http.StatusUnauthorized:
		fail("对方开启了 PIN 校验：请在对方的 LocalSend 里关闭 PIN 后重试")
		return
	case http.StatusForbidden:
		ls.app.updateTransfer(xferID, func(x *uiTransfer) {
			x.State = "declined"
			x.Message = "对方拒绝了接收"
			x.Cancelable = false
		})
		return
	case http.StatusConflict:
		fail("对方正在接收其它传输，请稍后再试")
		return
	case http.StatusTooManyRequests:
		fail("对方拒绝：请求过于频繁，请稍后再试")
		return
	default:
		fail(fmt.Sprintf("对方返回错误（HTTP %d）", resp.StatusCode))
		return
	}
	var prep struct {
		SessionID string            `json:"sessionId"`
		Files     map[string]string `json:"files"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&prep); err != nil || prep.SessionID == "" {
		fail("对方返回的数据无法解析")
		return
	}
	ls.app.updateTransfer(xferID, func(x *uiTransfer) {
		x.State = "sending"
		x.Message = "正在发送…"
	})

	// 2) 逐文件 upload
	var done uint64
	for _, it := range items {
		token := prep.Files[it.key]
		if token == "" {
			ls.abortSend(ctx, client, base, prep.SessionID)
			fail("对方没有为文件分配接收令牌")
			return
		}
		f, err := os.Open(it.file.Path)
		if err != nil {
			ls.abortSend(ctx, client, base, prep.SessionID)
			fail("读取文件失败：" + err.Error())
			return
		}
		upURL := fmt.Sprintf("%s/upload?sessionId=%s&fileId=%s&token=%s", base,
			url.QueryEscape(prep.SessionID), url.QueryEscape(it.key), url.QueryEscape(token))
		ureq, err := http.NewRequestWithContext(ctx, http.MethodPost, upURL, f)
		if err != nil {
			_ = f.Close()
			ls.abortSend(ctx, client, base, prep.SessionID)
			fail("构造上传请求失败：" + err.Error())
			return
		}
		ureq.ContentLength = int64(it.file.Size)
		ureq.Header.Set("Content-Type", "application/octet-stream")
		uresp, uerr := client.Do(ureq)
		_ = f.Close()
		if uerr != nil {
			ls.abortSend(context.Background(), client, base, prep.SessionID)
			if ctx.Err() != nil {
				cancelled()
				return
			}
			fail("发送中断：" + uerr.Error())
			return
		}
		_, _ = io.Copy(io.Discard, uresp.Body)
		uresp.Body.Close()
		if uresp.StatusCode != http.StatusOK {
			fail(fmt.Sprintf("对方拒收文件（HTTP %d）", uresp.StatusCode))
			return
		}
		done += it.file.Size
		ls.app.updateTransfer(xferID, func(x *uiTransfer) {
			x.State = "sending"
			x.Message = "正在发送…"
			x.Done = done
		})
	}
	ls.app.updateTransfer(xferID, func(x *uiTransfer) {
		x.State = "done"
		x.Done = total
		x.Message = "已送达"
		x.Cancelable = false
	})
}

func (ls *localSendService) abortSend(ctx context.Context, client *http.Client, base, sid string) {
	if sid == "" {
		return
	}
	cctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	u := fmt.Sprintf("%s/cancel?sessionId=%s", base, url.QueryEscape(sid))
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, u, nil)
	if err != nil {
		return
	}
	resp, err := client.Do(req)
	if err == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	_ = ctx
}

func lsNetErrText(err error, ctx context.Context) string {
	if ctx.Err() == context.DeadlineExceeded {
		return "等待对方确认超时（对方可能没有打开 LocalSend，或不在同一网络）"
	}
	s := err.Error()
	switch {
	case strings.Contains(s, "certificate") || strings.Contains(s, "证书") || strings.Contains(s, "tls:"):
		return "安全校验失败：" + s
	case strings.Contains(s, "connection refused") || strings.Contains(s, "积极拒绝"):
		return "对方没有在监听 LocalSend 端口（确认对方已打开 LocalSend 且在同一 Wi-Fi）"
	case strings.Contains(s, "timeout") || strings.Contains(s, "超时"):
		return "连接对方超时（确认在同一 Wi-Fi、防火墙已允许光埠快传）"
	}
	return "无法连接对方：" + s
}
