// SPDX-License-Identifier: GPL-3.0-only
//
// webshare.go: LinkBeam 内置的“网页互传”。在本机局域网地址上起一个只对
// 同网段开放的 HTTP 服务，手机 / 平板 / 苹果设备的浏览器扫码（或输入链接）
// 就能打开一个免安装的互传页面：把文件加密后传进电脑的保存目录，也能把
// 电脑保存目录里的文件加密下载到手机。链接里带随机令牌，不知道令牌的
// 局域网设备无法访问接口。
//
// 端到端加密（自研协议 LB-E2E v1）：
//   - 每次开启互传服务，电脑端生成一次性 X25519 密钥对；
//   - 浏览器端也有一次性 X25519 密钥对，双方用 X25519 算出共享密钥，文件内容
//     与文件清单全部用 XSalsa20-Poly1305（NaCl secretbox）加密后才上线；
//   - 握手消息用链接里的随机令牌做 HMAC 认证，防止有人篡改公钥做中间人；
//   - 私钥与共享密钥只在浏览器和电脑内存里，同一 Wi-Fi 下被动抓包只能看到密文。
package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"
	"golang.org/x/crypto/nacl/box"
	"golang.org/x/crypto/nacl/secretbox"
)

const (
	wsChunkMax     = 1 << 20 // 加密分片大小上限：1 MiB（下载按分片取，上传按分片送）
	wsSessTTL      = 2 * time.Hour
	wsMaxSessions  = 32
	wsMaxPendingUp = 8
)

// wsSess 是一次浏览器握手后的加密会话。
type wsSess struct {
	key      [32]byte
	created  time.Time
	lastUsed time.Time
}

// wsUpload 是一个正在上传（逐片解密写入临时文件）的文件。
type wsUpload struct {
	fid     string
	sessID  string
	bkey    string // 批次键（sid|bid）
	bid     string
	name    string
	size    int64
	written int64
	tmp     string
	f       *os.File
	tid     string
	lastUp  time.Time
}

// wsBatch 是一批（同一次点“上传”选中的所有）文件的聚合进度，对应 Dock 里的一张传输卡。
type wsBatch struct {
	tid       string
	total     int
	doneFiles int
	doneSize  uint64
	saved     []string
	failed    bool
}

type webShare struct {
	app *uiApp

	mu        sync.Mutex
	off       bool
	on        bool
	token     string
	port      int
	url       string
	links     []map[string]any // 每张已启用网卡各一条可访问链接（主网卡在第一位）
	ln        net.Listener
	srv       *http.Server
	errText   string
	lastAct   int64
	uploads   int
	downloads int

	// 端到端加密状态（每次 startWebShare 重新生成）
	priv    *[32]byte
	pub     *[32]byte
	sess    map[string]*wsSess
	up      map[string]*wsUpload
	batches map[string]*wsBatch
	outbox  []*wsOutboxItem // 电脑端主动发给网页设备的文件 / 链接
}

func newWebShare(a *uiApp) *webShare {
	return &webShare{
		app: a, off: loadConfig().WebShareOff,
		sess: map[string]*wsSess{}, up: map[string]*wsUpload{}, batches: map[string]*wsBatch{},
	}
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		sum := sha256.Sum256([]byte(fmt.Sprintf("%d-%d", time.Now().UnixNano(), n)))
		return hex.EncodeToString(sum[:n])
	}
	return hex.EncodeToString(b)
}

// ---- lifecycle ----

// buildWebShareLinks 按当前启用的每张网卡生成一条网页互传地址，主网卡排在第一位。
func buildWebShareLinks(lans []*lanInfo, primary *lanInfo, port int, token string) ([]map[string]any, string) {
	var links []map[string]any
	link := ""
	primAddr, primName := "", ""
	if primary != nil {
		primAddr, primName = primary.Address, primary.Name
	}
	for _, l := range lans {
		if l == nil || l.Address == "" {
			continue
		}
		u := fmt.Sprintf("http://%s/w/%s/", net.JoinHostPort(l.Address, strconv.Itoa(port)), token)
		links = append(links, map[string]any{"name": l.Name, "address": l.Address, "url": u})
		if link == "" || l.Address == primAddr {
			link = u
		}
	}
	if link == "" {
		host := primAddr
		if host == "" {
			host = "127.0.0.1"
		}
		link = fmt.Sprintf("http://%s/w/%s/", net.JoinHostPort(host, strconv.Itoa(port)), token)
		links = append(links, map[string]any{"name": primName, "address": host, "url": link})
	}
	return links, link
}

// refreshWebShareLinks 在网卡热更新后重建网页互传链接（不重启 HTTP 服务与加密会话）。
func (a *uiApp) refreshWebShareLinks() {
	ws := a.ws
	if ws == nil {
		return
	}
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if !ws.on || ws.port == 0 || ws.token == "" {
		return
	}
	links, link := buildWebShareLinks(a.activeLANs(), a.primaryLAN(), ws.port, ws.token)
	ws.links, ws.url = links, link
}

// webShareURLForIP 返回经指定本机 IP（例如热点网关 192.168.137.1）访问网页互传的地址；
// 网页互传未运行或没有 IP 时返回空串。
func (a *uiApp) webShareURLForIP(ip string) string {
	ws := a.ws
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if !ws.on || ws.port == 0 || ws.token == "" {
		return ""
	}
	ip = strings.TrimSpace(ip)
	if ip == "" {
		return ws.url
	}
	return fmt.Sprintf("http://%s/w/%s/", net.JoinHostPort(ip, strconv.Itoa(ws.port)), ws.token)
}

func (a *uiApp) webShareEnabled() bool {
	ws := a.ws
	ws.mu.Lock()
	defer ws.mu.Unlock()
	return !ws.off
}

func (a *uiApp) startWebShare() error {
	ws := a.ws
	ws.mu.Lock()
	if ws.on {
		ws.mu.Unlock()
		return nil
	}
	if ws.token == "" {
		ws.token = randomHex(8)
	}
	token := ws.token
	ws.mu.Unlock()

	// 生成一次性 X25519 密钥对：每次开启都是新的会话密钥。
	pub, priv, kerr := box.GenerateKey(rand.Reader)
	if kerr != nil {
		return fmt.Errorf("无法生成加密密钥: %v", kerr)
	}

	// 监听 0.0.0.0：手机连电脑热点还是家里 Wi-Fi 都能打开同一个端口。
	// 链接 / 二维码按每张已启用网卡各生成一条（主网卡排第一，作为默认二维码）。
	var (
		ln     net.Listener
		port   int
		lastEr error
	)
	for _, p := range []int{18653, 18654, 18655, 18656, 18657, 18658, 18659, 0} {
		l, err := net.Listen("tcp4", net.JoinHostPort("0.0.0.0", strconv.Itoa(p)))
		if err == nil {
			ln = l
			port = l.Addr().(*net.TCPAddr).Port
			break
		}
		lastEr = err
	}
	if ln == nil {
		msg := fmt.Sprintf("监听局域网端口失败: %v", lastEr)
		ws.mu.Lock()
		ws.errText = msg
		ws.mu.Unlock()
		a.publishWebShare()
		return errors.New(msg)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/w/"+token+"/", a.handleWebShare)
	if a.pair != nil {
		// 配对码直连：/pair 手机配对页、/pair/ws 低功耗常连、/pair/api/claim 领令牌。
		a.pair.registerOnWebShare(mux)
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "光埠快传 网页互传：请使用二维码或链接中的完整地址访问", http.StatusNotFound)
	})
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	links, link := buildWebShareLinks(a.activeLANs(), a.primaryLAN(), port, token)

	ws.mu.Lock()
	if ws.on { // 并发启动：另一个协程已成功
		ws.mu.Unlock()
		_ = ln.Close()
		return nil
	}
	ws.on = true
	ws.off = false
	ws.ln = ln
	ws.srv = srv
	ws.port = port
	ws.url = link
	ws.links = links
	ws.errText = ""
	ws.pub = pub
	ws.priv = priv
	ws.sess = map[string]*wsSess{}
	ws.up = map[string]*wsUpload{}
	ws.batches = map[string]*wsBatch{}
	ws.outbox = nil
	ws.mu.Unlock()
	if a.hot != nil {
		a.hot.publish()
	}

	go func() {
		err := srv.Serve(ln)
		if err != nil && !errors.Is(err, http.ErrServerClosed) && a.ctx.Err() == nil {
			ws.mu.Lock()
			if ws.srv == srv {
				ws.on = false
				ws.url = ""
				ws.links = nil
				ws.port = 0
				ws.errText = err.Error()
			}
			ws.mu.Unlock()
			a.publishWebShare()
		}
	}()

	a.persistWebShare(false)
	a.publishWebShare()
	return nil
}

func (ws *webShare) isOff() bool {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	return ws.off
}

func (a *uiApp) persistWebShare(off bool) {
	configMu.Lock()
	cfg := loadConfigLocked()
	cfg.WebShareOff = off
	_ = saveConfigLocked(cfg)
	configMu.Unlock()
	ws := a.ws
	ws.mu.Lock()
	ws.off = off
	ws.mu.Unlock()
}

// stopWebShare 关闭网页互传；markOff=true 表示用户主动关闭（写入配置），
// 程序退出时传 false，避免把“默认开启”改成关闭。
func (a *uiApp) stopWebShare(markOff bool) {
	ws := a.ws
	ws.mu.Lock()
	if !ws.on {
		ws.off = ws.off || markOff
		ws.mu.Unlock()
		if markOff {
			a.persistWebShare(true)
		}
		return
	}
	srv := ws.srv
	ws.on = false
	ws.srv = nil
	ws.ln = nil
	ws.port = 0
	ws.url = ""
	ws.links = nil
	// 清掉加密会话，并中止未完成的上传（删除临时分片文件）
	ws.pub, ws.priv = nil, nil
	ws.sess = map[string]*wsSess{}
	pending := ws.up
	ws.up = map[string]*wsUpload{}
	batches := ws.batches
	ws.batches = map[string]*wsBatch{}
	outbox := ws.outbox
	ws.outbox = nil
	if markOff {
		ws.off = true
	}
	ws.mu.Unlock()
	for _, it := range outbox {
		if it != nil && it.path != "" {
			_ = os.Remove(it.path)
		}
	}
	for _, up := range pending {
		if up.f != nil {
			_ = up.f.Close()
		}
		_ = os.Remove(up.tmp)
		if b := batches[up.bkey]; b != nil && !b.failed {
			b.failed = true
			a.updateTransfer(up.tid, func(x *uiTransfer) {
				x.State = "cancelled"
				x.Message = "网页互传已关闭，传输中止"
				x.Cancelable = false
			})
		}
	}
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Shutdown(ctx)
		cancel()
	}
	if markOff {
		a.persistWebShare(true)
	}
	if a.hot != nil {
		a.hot.publish()
	}
	a.publishWebShare()
}

func (a *uiApp) setWebShareEnabled(on bool) error {
	if !on {
		a.stopWebShare(true)
		return nil
	}
	return a.startWebShare()
}

func (a *uiApp) webShareInfo() map[string]any {
	ws := a.ws
	ws.mu.Lock()
	defer ws.mu.Unlock()
	outbox := make([]wsOutboxItem, 0, len(ws.outbox))
	for _, it := range ws.outbox {
		if it != nil {
			outbox = append(outbox, it.publicCopy())
		}
	}
	return map[string]any{
		"enabled":      !ws.off,
		"running":      ws.on,
		"url":          ws.url,
		"links":        ws.links,
		"port":         ws.port,
		"error":        ws.errText,
		"lastActivity": ws.lastAct,
		"uploads":      ws.uploads,
		"downloads":    ws.downloads,
		"outbox":       outbox,
		"e2e":          true, // 网页互传已启用端到端加密（LB-E2E v1）
	}
}

func (a *uiApp) publishWebShare() {
	a.hub.publish("webshare", a.webShareInfo())
}

func (a *uiApp) handleWebShareSwitch(w http.ResponseWriter, r *http.Request) {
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
	if err := a.setWebShareEnabled(*req.On); err != nil {
		writeAPIError(w, err)
		return
	}
	writeAPIOK(w, map[string]any{"webshare": a.webShareInfo()})
}

// handleWebQR 给主界面输出当前互传链接的二维码 PNG；?addr=<网卡 IP> 可选指定某张网卡的链接。
func (a *uiApp) handleWebQR(w http.ResponseWriter, r *http.Request) {
	ws := a.ws
	want := strings.TrimSpace(r.URL.Query().Get("addr"))
	ws.mu.Lock()
	link := ws.url
	if want != "" {
		for _, lk := range ws.links {
			if s, _ := lk["address"].(string); s == want {
				if u, _ := lk["url"].(string); u != "" {
					link = u
				}
				break
			}
		}
	}
	ws.mu.Unlock()
	if link == "" {
		http.Error(w, "网页互传未开启", http.StatusNotFound)
		return
	}
	png, err := qrcode.Encode(link, qrcode.Medium, 640)
	if err != nil {
		http.Error(w, "二维码生成失败: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(png)
}

// ---- LAN facing handlers ----

func (a *uiApp) wsTouch(up, down int) {
	ws := a.ws
	ws.mu.Lock()
	ws.lastAct = time.Now().UnixMilli()
	ws.uploads += up
	ws.downloads += down
	ws.mu.Unlock()
	a.publishWebShare()
}

func (a *uiApp) wsRemoteAllowed(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	// 本机浏览器 / WebView 用局域网地址访问（源地址即本机任意一张网卡的 IP），
	// 以及任一已启用网卡同网段的手机，都放行。
	if a.onLocalSegment(ip) {
		return true
	}
	if a.lanForIP(ip) != nil {
		return true
	}
	// 临时专属通道（电脑热点 192.168.137.0/24）：手机扫码连上热点后访问接收页，
	// 网卡列表热更新可能稍有延迟，这里直接放行该网段。
	if a.hot != nil && a.hot.active() {
		if v4 := ip.To4(); v4 != nil && v4[0] == 192 && v4[1] == 168 && v4[2] == 137 {
			return true
		}
	}
	return false
}

func writeWSJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func wsFail(w http.ResponseWriter, status int, msg string) {
	writeWSJSON(w, status, map[string]any{"ok": false, "error": msg})
}

func (a *uiApp) handleWebShare(w http.ResponseWriter, r *http.Request) {
	ws := a.ws
	ws.mu.Lock()
	token := ws.token
	ws.mu.Unlock()
	prefix := "/w/" + token + "/"
	if r.URL.Path == "/w/"+token {
		http.Redirect(w, r, prefix, http.StatusFound)
		return
	}
	if !strings.HasPrefix(r.URL.Path, prefix) {
		http.NotFound(w, r)
		return
	}
	if !a.wsRemoteAllowed(r) {
		http.Error(w, "只允许同一局域网内的设备访问", http.StatusForbidden)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, prefix)
	switch rest {
	case "", "/", "index.html":
		if r.Method != http.MethodGet {
			http.Error(w, "GET only", http.StatusMethodNotAllowed)
			return
		}
		a.wsServePage(w, token)
	case "assets/icon.png":
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		_, _ = w.Write(appIconPNG)
	case "api/ping":
		writeWSJSON(w, http.StatusOK, map[string]any{"ok": true, "name": a.localName(), "e2e": true})
	case "api/hs":
		a.wsHandshake(w, r)
	case "api/e2e/list":
		a.wsE2EList(w, r)
	case "api/e2e/dl":
		a.wsE2EDownload(w, r)
	case "api/e2e/outbox/dl":
		a.wsE2EOutboxDownload(w, r)
	case "api/e2e/ul/init":
		a.wsE2EUploadInit(w, r)
	case "api/e2e/ul/chunk":
		a.wsE2EUploadChunk(w, r)
	case "api/e2e/ul/done":
		a.wsE2EUploadDone(w, r)
	case "api/e2e/ul/abort":
		a.wsE2EUploadAbort(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (a *uiApp) wsServePage(w http.ResponseWriter, token string) {
	page := strings.ReplaceAll(webSharePageHTML, "{{TOKEN}}", token)
	page = strings.ReplaceAll(page, "{{NAME}}", html.EscapeString(a.localName()))
	page = strings.ReplaceAll(page, "{{NACL}}", webShareNACLJS)
	// 主题色与主界面保持一致：把当前主题色派生的 CSS 变量注入网页互传页。
	page = strings.ReplaceAll(page, "{{ACCENT_CSS}}", buildPalette(loadConfig().Accent).cssVars())
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.WriteString(w, page)
}

// ---- 端到端加密：握手与加解密工具 ----

// wsTokenKey 从链接令牌派生握手认证密钥（SHA-512 取前 32 字节）。
func wsTokenKey(token string) [32]byte {
	sum := sha512.Sum512([]byte("linkbeam-web-e2e-v1:" + token))
	var k [32]byte
	copy(k[:], sum[:32])
	return k
}

// wsMAC 为 NaCl crypto_auth 风格的握手认证码：HMAC-SHA-512 截断到 32 字节
// （与浏览器端 webshare_page.go 里纯 JS 的 hmacSha512 实现逐字节一致）。
func wsMAC(msg string, key [32]byte) []byte {
	m := hmac.New(sha512.New, key[:])
	_, _ = m.Write([]byte(msg))
	return m.Sum(nil)[:32]
}

// wsHandshake 浏览器提交一次性 X25519 公钥 + 用令牌算出的认证码，电脑端回自己的公钥并建立会话。
func (a *uiApp) wsHandshake(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	ws := a.ws
	ws.mu.Lock()
	pub, priv, token := ws.pub, ws.priv, ws.token
	ws.mu.Unlock()
	if pub == nil || priv == nil {
		wsFail(w, http.StatusServiceUnavailable, "互传服务尚未就绪，请稍后重试")
		return
	}
	var req struct {
		PK  string `json:"pk"`
		MAC string `json:"mac"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		wsFail(w, http.StatusBadRequest, "握手请求格式错误")
		return
	}
	cliPK, err := base64.StdEncoding.DecodeString(req.PK)
	gotMAC, err2 := base64.StdEncoding.DecodeString(req.MAC)
	if err != nil || err2 != nil || len(cliPK) != 32 {
		wsFail(w, http.StatusBadRequest, "握手公钥无效")
		return
	}
	key := wsTokenKey(token)
	want := wsMAC("lb-hs-c1:"+req.PK, key)
	if len(gotMAC) != len(want) || !hmac.Equal(gotMAC, want) {
		wsFail(w, http.StatusForbidden, "握手认证失败（链接令牌不匹配）")
		return
	}
	var cpk, shared [32]byte
	copy(cpk[:], cliPK)
	box.Precompute(&shared, &cpk, priv)

	sid := randomHex(16)
	pubB64 := base64.StdEncoding.EncodeToString(pub[:])
	sMAC := base64.StdEncoding.EncodeToString(wsMAC("lb-hs-s1:"+pubB64, key))
	now := time.Now()
	ws.mu.Lock()
	for id, s := range ws.sess {
		if now.Sub(s.lastUsed) > wsSessTTL {
			delete(ws.sess, id)
		}
	}
	if len(ws.sess) >= wsMaxSessions {
		// 超出上限：踢掉最久没用的会话
		var oldest string
		var oldestT time.Time
		for id, s := range ws.sess {
			if oldest == "" || s.lastUsed.Before(oldestT) {
				oldest, oldestT = id, s.lastUsed
			}
		}
		if oldest != "" {
			delete(ws.sess, oldest)
		}
	}
	ws.sess[sid] = &wsSess{key: shared, created: now, lastUsed: now}
	ws.mu.Unlock()
	writeWSJSON(w, http.StatusOK, map[string]any{"ok": true, "sid": sid, "pk": pubB64, "mac": sMAC})
}

// wsSessFor 取请求头 X-LB-Sid 对应的加密会话（滑动过期）。
func (ws *webShare) wsSessFor(r *http.Request) (string, *wsSess) {
	sid := strings.TrimSpace(r.Header.Get("X-LB-Sid"))
	if sid == "" {
		return "", nil
	}
	ws.mu.Lock()
	defer ws.mu.Unlock()
	s := ws.sess[sid]
	if s == nil {
		return "", nil
	}
	if time.Since(s.lastUsed) > wsSessTTL {
		delete(ws.sess, sid)
		return "", nil
	}
	s.lastUsed = time.Now()
	cp := *s
	return sid, &cp
}

// wsWriteEnc 把结果用会话密钥加密后包成 {ok:true, n:<nonce>, d:<密文>} 返回。
func wsWriteEnc(w http.ResponseWriter, key *[32]byte, v any) {
	plain, err := json.Marshal(v)
	if err != nil {
		wsFail(w, http.StatusInternalServerError, "响应编码失败")
		return
	}
	var nonce [24]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		wsFail(w, http.StatusInternalServerError, "随机数生成失败")
		return
	}
	sealed := secretbox.Seal(nil, plain, &nonce, key)
	writeWSJSON(w, http.StatusOK, map[string]any{
		"ok": true,
		"n":  base64.StdEncoding.EncodeToString(nonce[:]),
		"d":  base64.StdEncoding.EncodeToString(sealed),
	})
}

// wsReadEnc 解开请求体里的 {n,d} 信封到 out。limit 是信封字节数上限。
func wsReadEnc(w http.ResponseWriter, r *http.Request, key *[32]byte, limit int64, out any) bool {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		wsFail(w, http.StatusRequestEntityTooLarge, "请求过大")
		return false
	}
	var env struct {
		N string `json:"n"`
		D string `json:"d"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		wsFail(w, http.StatusBadRequest, "请求格式错误")
		return false
	}
	nonceB, err1 := base64.StdEncoding.DecodeString(env.N)
	ct, err2 := base64.StdEncoding.DecodeString(env.D)
	if err1 != nil || err2 != nil || len(nonceB) != 24 {
		wsFail(w, http.StatusBadRequest, "密文格式错误")
		return false
	}
	var nonce [24]byte
	copy(nonce[:], nonceB)
	plain, ok := secretbox.Open(nil, ct, &nonce, key)
	if !ok {
		wsFail(w, http.StatusBadRequest, "解密失败：会话密钥不匹配或内容被篡改")
		return false
	}
	if err := json.Unmarshal(plain, out); err != nil {
		wsFail(w, http.StatusBadRequest, "请求内容无效")
		return false
	}
	return true
}

func (a *uiApp) wsRequireSess(w http.ResponseWriter, r *http.Request) (string, *wsSess, bool) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return "", nil, false
	}
	sid, sess := a.ws.wsSessFor(r)
	if sess == nil {
		wsFail(w, http.StatusUnauthorized, "加密会话已失效，请刷新页面重新扫码连接")
		return "", nil, false
	}
	return sid, sess, true
}

type wsFileEntry struct {
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	Mtime int64  `json:"mtime"`
}

func (a *uiApp) wsListDir() []wsFileEntry {
	ents, err := os.ReadDir(a.recvDirPath())
	if err != nil {
		return nil
	}
	out := make([]wsFileEntry, 0, len(ents))
	for _, e := range ents {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		out = append(out, wsFileEntry{Name: e.Name(), Size: info.Size(), Mtime: info.ModTime().UnixMilli()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Mtime > out[j].Mtime })
	if len(out) > 200 {
		out = out[:200]
	}
	return out
}

// wsResolveFile 只允许访问保存目录下一层的普通文件，杜绝 ../ 之类的路径穿越。
func (a *uiApp) wsResolveFile(name string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" || name != filepath.Base(name) || strings.ContainsAny(name, `/\`) {
		return "", false
	}
	if name == "." || name == ".." {
		return "", false
	}
	p := filepath.Join(a.recvDirPath(), name)
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() {
		return "", false
	}
	return p, true
}

// wsCleanUploadName 把浏览器送来的文件名规整成安全的单层文件名。
func wsCleanUploadName(raw string) (string, bool) {
	s := strings.ReplaceAll(raw, `\`, "/")
	s = filepath.Base(strings.TrimSpace(s))
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(`<>:"|?*`, r) {
			return '_'
		}
		return r
	}, s)
	s = strings.TrimRight(s, ". ")
	if s == "" || s == "." || s == ".." {
		return "", false
	}
	if len([]rune(s)) > 180 {
		s = string([]rune(s)[:180])
	}
	return s, true
}

// wsE2EList 返回保存目录里的文件清单（整包加密）。
func (a *uiApp) wsE2EList(w http.ResponseWriter, r *http.Request) {
	_, sess, ok := a.wsRequireSess(w, r)
	if !ok {
		return
	}
	files := a.wsListDir()
	if files == nil {
		files = []wsFileEntry{}
	}
	outbox := a.wsOutboxSnapshot()
	wsWriteEnc(w, &sess.key, map[string]any{"name": a.localName(), "files": files, "outbox": outbox})
}

// wsE2EDownload 按分片返回加密后的文件内容：响应体 = nonce(24) || secretbox(明文分片)。
func (a *uiApp) wsE2EDownload(w http.ResponseWriter, r *http.Request) {
	_, sess, ok := a.wsRequireSess(w, r)
	if !ok {
		return
	}
	var req struct {
		Name string `json:"name"`
		Off  int64  `json:"off"`
		Len  int64  `json:"len"`
	}
	if !wsReadEnc(w, r, &sess.key, 8192, &req) {
		return
	}
	p, found := a.wsResolveFile(req.Name)
	if !found {
		wsFail(w, http.StatusNotFound, "文件不存在或已被移走")
		return
	}
	f, err := os.Open(p)
	if err != nil {
		wsFail(w, http.StatusNotFound, "文件无法读取")
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		wsFail(w, http.StatusInternalServerError, "读取文件失败")
		return
	}
	if req.Off < 0 || req.Off > st.Size() {
		wsFail(w, http.StatusBadRequest, "分片偏移无效")
		return
	}
	if req.Len <= 0 || req.Len > wsChunkMax {
		req.Len = wsChunkMax
	}
	if req.Off+req.Len > st.Size() {
		req.Len = st.Size() - req.Off
	}
	buf := make([]byte, req.Len)
	if req.Len > 0 {
		if _, err := f.ReadAt(buf, req.Off); err != nil && !errors.Is(err, io.EOF) {
			wsFail(w, http.StatusInternalServerError, "读取文件失败")
			return
		}
	}
	var nonce [24]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		wsFail(w, http.StatusInternalServerError, "随机数生成失败")
		return
	}
	out := make([]byte, 24, 24+len(buf)+secretbox.Overhead)
	copy(out, nonce[:])
	out = secretbox.Seal(out, buf, &nonce, &sess.key)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
	if req.Off == 0 {
		a.wsTouch(0, 1)
	}
}

// wsE2EUploadInit 开始上传一个文件：解密元数据 → 在保存目录建临时 .part 文件 → 返回上传 ID。
func (a *uiApp) wsE2EUploadInit(w http.ResponseWriter, r *http.Request) {
	sid, sess, ok := a.wsRequireSess(w, r)
	if !ok {
		return
	}
	var req struct {
		Bid   string `json:"bid"`
		Idx   int    `json:"idx"`
		Count int    `json:"count"`
		Name  string `json:"name"`
		Size  int64  `json:"size"`
	}
	if !wsReadEnc(w, r, &sess.key, 16384, &req) {
		return
	}
	name, okName := wsCleanUploadName(req.Name)
	if !okName {
		wsFail(w, http.StatusBadRequest, "文件名无效")
		return
	}
	if req.Size < 0 {
		wsFail(w, http.StatusBadRequest, "文件大小无效")
		return
	}
	if req.Count < 1 || req.Count > 500 || req.Idx < 0 || req.Idx >= req.Count {
		wsFail(w, http.StatusBadRequest, "文件清单无效")
		return
	}
	bid := strings.TrimSpace(req.Bid)
	if bid == "" || len(bid) > 48 {
		bid = randomHex(8)
	}
	dir := a.recvDirPath()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		wsFail(w, http.StatusInternalServerError, "无法创建保存目录: "+err.Error())
		return
	}

	ws := a.ws
	ws.mu.Lock()
	if len(ws.up) >= wsMaxPendingUp {
		ws.mu.Unlock()
		wsFail(w, http.StatusTooManyRequests, "同时上传的文件太多，请等前一批传完")
		return
	}
	ws.mu.Unlock()

	bkey := sid + "|" + bid
	ws.mu.Lock()
	batch := ws.batches[bkey]
	ws.mu.Unlock()
	if batch == nil {
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		peerName := "网页互传"
		if host != "" {
			peerName = "网页互传 · " + host
		}
		t := a.addTransfer(&uiTransfer{
			Dir: "recv", Kind: "web", Peer: host, PeerName: peerName,
			Count: req.Count, Total: uint64(req.Size), State: "receiving",
			Message: "正在接收…（端到端加密）", Proto: "网页互传 · 端到端加密", Enc: true,
		})
		batch = &wsBatch{tid: t.ID, total: req.Count}
		ws.mu.Lock()
		if cur := ws.batches[bkey]; cur != nil {
			batch = cur // 并发：另一个分片已先建好
		} else {
			ws.batches[bkey] = batch
		}
		ws.mu.Unlock()
	} else {
		a.updateTransfer(batch.tid, func(x *uiTransfer) {
			x.Count = req.Count
			x.Total += uint64(req.Size)
		})
	}

	fid := randomHex(12)
	tmp := filepath.Join(dir, ".lbup-"+fid+".part")
	f, err := os.Create(tmp)
	if err != nil {
		wsFail(w, http.StatusInternalServerError, "无法写入保存目录: "+err.Error())
		return
	}
	ws.mu.Lock()
	ws.up[fid] = &wsUpload{
		fid: fid, sessID: sid, bkey: bkey, bid: bid, name: name, size: req.Size,
		tmp: tmp, f: f, tid: batch.tid,
	}
	ws.mu.Unlock()
	wsWriteEnc(w, &sess.key, map[string]any{"fid": fid})
}

// wsUploadFailLocked 中止一次上传：关文件、删临时分片、把传输卡标为失败/取消。调用方需持有 ws.mu。
func (a *uiApp) wsUploadFailLocked(up *wsUpload, state, msg string) {
	delete(a.ws.up, up.fid)
	if up.f != nil {
		_ = up.f.Close()
		up.f = nil
	}
	_ = os.Remove(up.tmp)
	if b := a.ws.batches[up.bkey]; b != nil && !b.failed {
		b.failed = true
		delete(a.ws.batches, up.bkey)
		a.updateTransfer(up.tid, func(x *uiTransfer) {
			x.State = state
			x.Message = msg
			x.Cancelable = false
		})
	}
}

// wsE2EUploadChunk 接收一个加密分片：nonce(24) || secretbox(明文) → 解密 → 顺序追加到临时文件。
func (a *uiApp) wsE2EUploadChunk(w http.ResponseWriter, r *http.Request) {
	sid, sess, ok := a.wsRequireSess(w, r)
	if !ok {
		return
	}
	fid := strings.TrimSpace(r.Header.Get("X-LB-Fid"))
	off, err := strconv.ParseInt(strings.TrimSpace(r.Header.Get("X-LB-Off")), 10, 64)
	if fid == "" || err != nil || off < 0 {
		wsFail(w, http.StatusBadRequest, "分片请求头无效")
		return
	}
	const maxBody = wsChunkMax + 24 + secretbox.Overhead
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		wsFail(w, http.StatusRequestEntityTooLarge, "分片过大")
		return
	}
	if len(body) < 24+secretbox.Overhead {
		wsFail(w, http.StatusBadRequest, "分片内容无效")
		return
	}
	var nonce [24]byte
	copy(nonce[:], body[:24])
	plain, okOpen := secretbox.Open(nil, body[24:], &nonce, &sess.key)
	if !okOpen {
		wsFail(w, http.StatusBadRequest, "分片解密失败：内容被篡改或密钥不匹配")
		return
	}

	ws := a.ws
	ws.mu.Lock()
	up := ws.up[fid]
	if up == nil || up.sessID != sid {
		ws.mu.Unlock()
		wsFail(w, http.StatusNotFound, "上传会话不存在或已结束")
		return
	}
	if off != up.written {
		a.wsUploadFailLocked(up, "failed", "分片顺序错误，传输已中止")
		ws.mu.Unlock()
		wsFail(w, http.StatusConflict, "分片顺序错误")
		return
	}
	if up.written+int64(len(plain)) > up.size {
		a.wsUploadFailLocked(up, "failed", "上传内容超出声明大小，已中止")
		ws.mu.Unlock()
		wsFail(w, http.StatusBadRequest, "上传内容超出声明大小")
		return
	}
	n, werr := up.f.Write(plain)
	if werr != nil {
		a.wsUploadFailLocked(up, "failed", "写入磁盘失败: "+werr.Error())
		ws.mu.Unlock()
		wsFail(w, http.StatusInternalServerError, "写入磁盘失败")
		return
	}
	up.written += int64(n)
	written, bkey := up.written, up.bkey
	size := up.size
	report := time.Since(up.lastUp) >= 150*time.Millisecond || written == size
	if report {
		up.lastUp = time.Now()
	}
	var baseDone uint64
	var tid string
	if b := ws.batches[bkey]; b != nil {
		baseDone = b.doneSize
	}
	tid = up.tid
	ws.mu.Unlock()

	if report {
		a.updateTransfer(tid, func(x *uiTransfer) {
			x.Done = baseDone + uint64(written)
			if x.Total < x.Done {
				x.Total = x.Done
			}
		})
	}
	writeWSJSON(w, http.StatusOK, map[string]any{"ok": true, "got": written})
}

// wsE2EUploadDone 结束一个文件的上传：校验大小 → 原子改名到最终文件名 → 更新传输卡。
func (a *uiApp) wsE2EUploadDone(w http.ResponseWriter, r *http.Request) {
	sid, sess, ok := a.wsRequireSess(w, r)
	if !ok {
		return
	}
	var req struct {
		Fid string `json:"fid"`
	}
	if !wsReadEnc(w, r, &sess.key, 8192, &req) {
		return
	}
	ws := a.ws
	ws.mu.Lock()
	up := ws.up[req.Fid]
	if up == nil || up.sessID != sid {
		ws.mu.Unlock()
		wsFail(w, http.StatusNotFound, "上传会话不存在或已结束")
		return
	}
	if up.written != up.size {
		a.wsUploadFailLocked(up, "failed", "文件不完整，传输已中止")
		ws.mu.Unlock()
		wsFail(w, http.StatusBadRequest, "文件尚未传完")
		return
	}
	if up.f != nil {
		cerr := up.f.Close()
		up.f = nil
		if cerr != nil {
			a.wsUploadFailLocked(up, "failed", "写入磁盘失败: "+cerr.Error())
			ws.mu.Unlock()
			wsFail(w, http.StatusInternalServerError, "写入磁盘失败")
			return
		}
	}
	ws.mu.Unlock()

	dest := uiUniquePath(a.recvDirPath(), up.name)
	if err := os.Rename(up.tmp, dest); err != nil {
		// 临时文件建好之后用户改过保存位置（跨盘）→ 复制过去再删临时文件
		if cerr := copyFileForWeb(up.tmp, dest); cerr != nil {
			ws.mu.Lock()
			a.wsUploadFailLocked(up, "failed", "保存文件失败: "+cerr.Error())
			ws.mu.Unlock()
			wsFail(w, http.StatusInternalServerError, "保存文件失败: "+cerr.Error())
			return
		}
		_ = os.Remove(up.tmp)
	}

	ws.mu.Lock()
	delete(ws.up, up.fid)
	b := ws.batches[up.bkey]
	var finished, total int
	var doneSize uint64
	var saved []string
	var tid string
	if b != nil {
		b.doneFiles++
		b.doneSize += uint64(up.size)
		b.saved = append(b.saved, dest)
		finished = b.doneFiles
		total = b.total
		doneSize = b.doneSize
		saved = append([]string(nil), b.saved...)
		tid = b.tid
		if b.doneFiles >= b.total {
			delete(ws.batches, up.bkey)
		}
	} else {
		tid = up.tid
	}
	ws.mu.Unlock()

	a.wsTouch(1, 0)
	base := filepath.Base(dest)
	if b == nil || finished >= total {
		a.updateTransfer(tid, func(x *uiTransfer) {
			x.State = "done"
			if doneSize > 0 {
				x.Done = doneSize
				x.Total = doneSize
			}
			if len(saved) > 0 {
				x.Saved = saved
			}
			x.Message = "已保存 · 端到端加密"
			x.Cancelable = false
		})
	} else {
		a.updateTransfer(tid, func(x *uiTransfer) {
			x.Done = doneSize
			x.Saved = saved
			x.Message = fmt.Sprintf("正在接收…（%d/%d 个文件）", finished, total)
		})
	}
	wsWriteEnc(w, &sess.key, map[string]any{"name": base, "size": up.size})
}

// wsE2EUploadAbort 浏览器主动取消一个文件的上传。
func (a *uiApp) wsE2EUploadAbort(w http.ResponseWriter, r *http.Request) {
	sid, sess, ok := a.wsRequireSess(w, r)
	if !ok {
		return
	}
	var req struct {
		Fid string `json:"fid"`
	}
	if !wsReadEnc(w, r, &sess.key, 8192, &req) {
		return
	}
	ws := a.ws
	ws.mu.Lock()
	if up := ws.up[req.Fid]; up != nil && up.sessID == sid {
		a.wsUploadFailLocked(up, "cancelled", "已取消")
	}
	ws.mu.Unlock()
	wsWriteEnc(w, &sess.key, map[string]any{"cancelled": true})
}

func copyFileForWeb(src, dst string) error {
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
	if err := out.Close(); err != nil {
		_ = os.Remove(dst)
		return err
	}
	return nil
}
