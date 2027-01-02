// SPDX-License-Identifier: GPL-3.0-only
//
// hwshare-go: 在 Windows 上用 Go 实现“华为分享”局域网协议（发现 / 接收 / 发送）。
// 协议事实与参考实现来源：
//   - anDrop (https://github.com/TakeruF/androp, GPL-3.0-only) 的华为分享协议研究
//   - nekodrop (https://github.com/zheznanohana/nekodrop, GPL-3.0-only) 的 nekodrop-huaweishare (Rust)
//   - NekoDrop 的 Python Windows 桥 (win_compat.py / huaweishare-bridge.py)
//
// 本程序同样以 GPL-3.0-only 发布。
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

type commonFlags struct {
	address  string
	prefix   int
	name     string
	identity string
	debug    bool
}

func addCommon(fs *flag.FlagSet, c *commonFlags) {
	fs.StringVar(&c.address, "address", "", "本机用于分享的 IPv4（默认自动选 Wi-Fi 网卡）")
	fs.IntVar(&c.prefix, "prefix", 0, "子网前缀长度（默认随网卡）")
	fs.StringVar(&c.name, "name", defaultName(), "在手机华为分享里显示的本机名称")
	fs.StringVar(&c.identity, "identity", "", "身份密钥文件（默认 %LOCALAPPDATA%\\Lumferry\\huawei\\identity.pem）")
	fs.BoolVar(&c.debug, "debug", false, "打印调试信息")
}

// resolveLANs 返回本次要启用的网卡列表（第一张为主网卡）。
//   - -address 指定：只用这一张；
//   - 设置里手动选过网卡（config.LANAddress）且仍在线：只用那一张；
//   - 否则：所有在线、带私有 IPv4 的网卡同时启用（电脑移动热点 + 家里 Wi-Fi / 有线），
//     手机连哪个网络都能发现本机；主网卡优先取默认路由所在的网卡。
func (c *commonFlags) resolveLANs() ([]*lanInfo, error) {
	if c.address != "" {
		l, err := lanFromAddress(c.address, c.prefix)
		if err != nil {
			return nil, err
		}
		return []*lanInfo{l}, nil
	}
	all := autoLANs()
	if len(all) == 0 {
		return nil, errors.New("找不到可用的私有 IPv4 网卡，请用 -address 指定")
	}
	if saved := strings.TrimSpace(loadConfig().LANAddress); saved != "" {
		if l := lanByAddress(saved); l != nil {
			if c.prefix != 0 {
				if l2, err := lanFromAddress(l.Address, c.prefix); err == nil {
					l = l2
				}
			}
			return []*lanInfo{l}, nil
		}
	}
	primary := detectLANFrom(all, outboundIPv4())
	if primary == nil {
		primary = all[0]
	}
	out := []*lanInfo{primary}
	for _, l := range all {
		if l.Address != primary.Address {
			out = append(out, l)
		}
	}
	if c.prefix != 0 {
		for i, l := range out {
			if l2, err := lanFromAddress(l.Address, c.prefix); err == nil {
				out[i] = l2
			}
		}
	}
	return out, nil
}

func (c *commonFlags) resolveLAN() (*lanInfo, error) {
	lans, err := c.resolveLANs()
	if err != nil {
		return nil, err
	}
	return lans[0], nil
}

func usage() {
	fmt.Fprint(os.Stderr, `Lumferry（光埠快传）— Windows 上的华为分享（HarmonyOS 6/7 同局域网协议）Go 实现

用法:
  Lumferry                                        双击或直接运行：原生桌面窗口「光埠快传」（WebView2 + 托盘，无命令行黑框）
  Lumferry -tray                                  只驻留后台服务 + 托盘图标（开机自启动用的就是这个）
  Lumferry -ui-child <url>                        内部使用：承载界面的原生窗口子进程
  Lumferry ui       [参数]                        浏览器调试模式（本地服务 + 默认浏览器打开，可带 -port / -no-open / -dir / -linger）
  Lumferry discover [参数]                        搜索局域网里开启“华为分享”的设备
  Lumferry receive  [参数]                        作为接收端，等待手机/平板发来文件
  Lumferry send     -peer <IP|名字> -file <路径>...   向手机/平板发送文件（-file 可多次指定）
  Lumferry selftest                               本机回环自检（接收 + 拒绝两条路径）
  Lumferry identity                               显示本机身份（UDID / SenderID / NodeID / 密钥路径）

通用参数:
  -address <IPv4>   本机用于分享的地址（默认自动选 Wi-Fi 网卡）
  -prefix <N>       子网前缀（默认随网卡）
  -name <名字>      在手机华为分享里显示的本机名称
  -identity <路径>  身份密钥文件
  -debug            打印调试信息

discover 参数: -seconds <秒>（默认 8）
receive  参数: -dir <保存目录>（默认 .\received）、-yes（自动接收）、-seconds <秒，0=一直等>
send     参数: -peer / -to、-file（可多次）、-port（已知端口时跳过搜索）、-find <搜索秒数，默认 6>

旧款鸿蒙设备（HarmonyOS 2/3/4 等，discover 里标“旧式(无端口)”的设备）:
  它们在手机/平板上没有新 LAN 协议端口，走“华为分享 → 共享至电脑”的 SMB1 服务（TCP 445）:
    手机/平板端: 设置 > 更多连接 > 华为分享 → 打开“共享至电脑”，记下“电脑端访问验证”的用户名/密码
  Lumferry smb-shares -peer <IP> -user <用户名> -pass <密码>                     查看可访问的共享（内部存储 / 相册；可用 -try <共享名> 指定只试某个名字）
  Lumferry smb-ls     -peer <IP> -user <用户名> -pass <密码> [-share 内部存储] [-path DCIM]
  Lumferry smb-get    -peer <IP> -user <用户名> -pass <密码> -remote <共享内文件路径> [-out .\received]
  Lumferry smb-put    -peer <IP> -user <用户名> -pass <密码> -file <本地文件>... [-path Download] [-overwrite]
  SMB 命令通用参数: -share（默认 内部存储，另有 相册）、-port（默认 445）、-debug
`)
}

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		// Double-click / plain run: native desktop window (Win32 + WebView2) with a
		// tray kept alive in the service process; closing the window leaves a
		// lightweight tray process. GUI-subsystem build => no console window at all.
		os.Exit(desktopMain(""))
	}
	switch args[0] {
	case "-tray", "--tray":
		os.Exit(desktopMain("tray"))
	case "-ui-child":
		url := ""
		if len(args) > 1 {
			url = args[1]
		}
		os.Exit(runUIWindow(url))
	case "-ask-child":
		url := ""
		if len(args) > 1 {
			url = args[1]
		}
		os.Exit(runAskWindow(url))
	case "-share-child":
		url := ""
		if len(args) > 1 {
			url = args[1]
		}
		os.Exit(runShareWindow(url))
	case "--send", "-send":
		// 资源管理器右键菜单：把选中文件/文件夹加入待发送列表并唤起窗口。
		os.Exit(shellSendMain(args[1:]))
	}
	// CLI paths: a -H=windowsgui build has no console of its own, so attach to the
	// parent terminal and route stdout/stderr there before printing anything.
	attachParentConsole()
	// 兼容阶段 1 的调用方式：hwshare-go -seconds 8
	if strings.HasPrefix(args[0], "-") {
		os.Exit(cmdDiscover(args))
	}
	cmd, rest := args[0], args[1:]
	code := 0
	switch cmd {
	case "ui":
		code = cmdUI(rest)
	case "discover":
		code = cmdDiscover(rest)
	case "receive":
		code = cmdReceive(rest)
	case "send":
		code = cmdSend(rest)
	case "selftest":
		code = cmdSelftest(rest)
	case "identity":
		code = cmdIdentity(rest)
	case "icon":
		code = cmdIcon(rest)
	case "smb-shares":
		code = cmdSMBShares(rest)
	case "smb-ls":
		code = cmdSMBLs(rest)
	case "smb-get":
		code = cmdSMBGet(rest)
	case "smb-put":
		code = cmdSMBPut(rest)
	case "version", "--version", "-version":
		fmt.Printf("%s %s (%s, %s)\n", appEnglishName, appVersion, appLicenseSPDX, runtime.Version())
	case "patch":
		code = cmdMakePatch(rest)
	case "applypatch":
		code = cmdApplyPatch(rest)
	case "help", "-h", "-help", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "未知命令: %s\n\n", cmd)
		usage()
		code = 2
	}
	os.Exit(code)
}

func parseFlags(fs *flag.FlagSet, args []string) bool {
	fs.SetOutput(os.Stderr)
	if err := fs.Parse(args); err != nil {
		return false
	}
	return true
}

// ---- discover ----

func cmdDiscover(args []string) int {
	fs := flag.NewFlagSet("discover", flag.ContinueOnError)
	var c commonFlags
	addCommon(fs, &c)
	seconds := fs.Float64("seconds", 8, "发现持续时间（秒）")
	if !parseFlags(fs, args) {
		return 2
	}
	lans, err := c.resolveLANs()
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 2
	}
	for _, lan := range lans {
		fmt.Printf("使用网卡: %s %s/%d  广播地址 %s\n", lan.Name, lan.Address, lan.Prefix, lan.Broadcast)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	peers, err := scanLAN(ctx, lans, c.name, *seconds, c.debug, func(p *peer) bool {
		mark := "新式(LAN)"
		if p.Old {
			mark = "旧式(无端口)"
		}
		fmt.Printf("发现 [%s] %s  (%s %s)  %s:%d  版本=%s  caps=%v\n", mark, p.Name, p.Brand, kindName(p.Kind), p.Host, p.Port, p.Version, p.Caps)
		return false
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 2
	}
	fmt.Printf("\n共发现 %d 台设备：\n", len(peers))
	for i, p := range peers {
		mark := "新式"
		if p.Old {
			mark = "旧式"
		}
		fmt.Printf("  [%d] %s (%s %s) %s:%d  %s hicomversion=%s caps=%v\n", i+1, p.Name, p.Brand, kindName(p.Kind), p.Host, p.Port, mark, p.Version, p.Caps)
	}
	if len(peers) == 0 {
		fmt.Println("（请确认手机/平板与电脑在同一 Wi-Fi，并打开“华为分享”，必要时设为“所有人可见”）")
		return 1
	}
	for _, p := range peers {
		if p.Old {
			fmt.Printf("注：“旧式(无端口)”设备是 HarmonyOS 2/3/4 一脉的老式发现记录，手机端没有新 LAN 协议端口，send/receive 的直传协议用不了；\n")
			fmt.Printf("    但可以把它们接进来：在设备上打开“华为分享 → 共享至电脑”，然后执行\n")
			fmt.Printf("    Lumferry smb-shares -peer %s -user <用户名> -pass <密码>   （详见 Lumferry help）\n", p.Host)
			break
		}
	}
	return 0
}

// ---- receive ----

var stdin = bufio.NewReader(os.Stdin)

func readYes() bool {
	line, err := stdin.ReadString('\n')
	if err != nil && line == "" {
		return false
	}
	s := strings.ToLower(strings.TrimSpace(line))
	return s == "y" || s == "yes"
}

func humanBytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func cmdReceive(args []string) int {
	fs := flag.NewFlagSet("receive", flag.ContinueOnError)
	var c commonFlags
	addCommon(fs, &c)
	dir := fs.String("dir", "", `接收文件保存目录（默认 .\received）`)
	yes := fs.Bool("yes", false, "自动接受所有传输请求")
	seconds := fs.Float64("seconds", 0, "运行时长（秒），0 表示一直等到 Ctrl+C")
	if !parseFlags(fs, args) {
		return 2
	}
	lans, err := c.resolveLANs()
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 2
	}
	folder := *dir
	if folder == "" {
		folder = filepath.Join(".", "received")
	}
	abs, err := filepath.Abs(folder)
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 2
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 2
	}
	me, err := loadIdentity(c.identity)
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误: 身份密钥:", err)
		return 2
	}
	ln, err := listenTCP("") // 监听 0.0.0.0：所有网段（热点 / 家里 Wi-Fi / 有线）的手机都能连进来
	if err != nil {
		fmt.Fprintf(os.Stderr, "监听 TCP 端口 %d..%d 失败: %v\n", rxPortStart, rxPortEnd, err)
		return 2
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	ann, err := startAnnouncer(lans, c.name, port, me.udid(), c.debug)
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 2
	}
	defer ann.stop()

	fmt.Printf("华为分享接收端已启动\n")
	for _, lan := range lans {
		fmt.Printf("  网卡: %s  %s/%d\n", lan.Name, lan.Address, lan.Prefix)
	}
	fmt.Printf("  名称: %s\n  端口: UDP %d / TCP %d\n  保存: %s\n", c.name, coapPort, port, abs)
	fmt.Printf("  身份: UDID=%s  NodeID=%s...\n", me.udid(), me.nodeID()[:16])
	fmt.Println("在鸿蒙手机/平板的“华为分享”里选择本机发送即可；按 Ctrl+C 结束。")

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if *seconds > 0 {
		go func() {
			select {
			case <-time.After(time.Duration(*seconds * float64(time.Second))):
				cancel()
			case <-ctx.Done():
			}
		}()
	}

	connCh := make(chan *net.TCPConn)
	go func() {
		defer close(connCh)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			tc, ok := conn.(*net.TCPConn)
			if !ok {
				_ = conn.Close()
				continue
			}
			select {
			case connCh <- tc:
			case <-ctx.Done():
				_ = tc.Close()
				return
			}
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return 0
		case conn, ok := <-connCh:
			if !ok {
				return 0
			}
			host, _, _ := net.SplitHostPort(conn.RemoteAddr().String())
			peerLAN := lanForIP(lans, net.ParseIP(host))
			if peerLAN == nil {
				_ = conn.Close()
				continue
			}
			sender := ann.peerName(host)
			fmt.Printf("\n收到来自 %s (%s) 的连接，正在握手…\n", sender, host)
			job := &rxJob{me: me, name: c.name, local: peerLAN.Address, phone: host, folder: abs}
			ask := func(count int, total uint64) bool {
				if *yes {
					return true
				}
				fmt.Printf("→ %s (%s) 想发送 %d 个文件（共 %s）。是否接收？[y/N] ", sender, host, count, humanBytes(total))
				return readYes()
			}
			var last time.Time
			progress := func(done, total uint64) {
				if done != total && time.Since(last) < 300*time.Millisecond {
					return
				}
				last = time.Now()
				pct := uint64(0)
				if total > 0 {
					pct = done * 100 / total
				}
				fmt.Printf("\r  接收中: %s / %s (%d%%)", humanBytes(done), humanBytes(total), pct)
			}
			stored, err := receiveOne(job, conn, ctx.Done(), ask, progress)
			if err != nil {
				fmt.Printf("\n  传输失败: %v\n", err)
				continue
			}
			if stored == nil {
				fmt.Println("\n  已拒绝或对方已取消。")
				continue
			}
			fmt.Printf("\n  已保存 %d 个文件：\n", len(stored))
			for _, p := range stored {
				fmt.Println("   ", p)
			}
		}
	}
}

// ---- send ----

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func cmdSend(args []string) int {
	fs := flag.NewFlagSet("send", flag.ContinueOnError)
	var c commonFlags
	addCommon(fs, &c)
	peerQ := fs.String("peer", "", "目标：手机/平板的 IP 或发现列表里的名字")
	fs.StringVar(peerQ, "to", "", "同 -peer")
	var fileArgs multiFlag
	fs.Var(&fileArgs, "file", "要发送的文件（可多次指定）")
	portFlag := fs.Int("port", 0, "目标端口（已知时使用，跳过搜索）")
	find := fs.Float64("find", 6, "按名字或 IP 搜索设备的秒数")
	if !parseFlags(fs, args) {
		return 2
	}
	target := strings.TrimSpace(*peerQ)
	if target == "" || len(fileArgs) == 0 {
		fmt.Fprintln(os.Stderr, "用法: hwshare-go send -peer <IP|名字> -file <路径> [-file <路径> ...]")
		return 2
	}
	items, err := outgoing(fileArgs)
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 2
	}
	lans, err := c.resolveLANs()
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 2
	}
	lan := lans[0]
	me, err := loadIdentity(c.identity)
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误: 身份密钥:", err)
		return 2
	}

	var toIP net.IP
	toPort := *portFlag
	if ip := net.ParseIP(target).To4(); ip != nil && toPort != 0 {
		toIP = ip
	} else {
		fmt.Printf("正在局域网搜索 “%s”（%.0f 秒）…\n", target, *find)
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
		peers, err := scanLAN(ctx, lans, c.name, *find, c.debug, nil)
		cancel()
		if err != nil {
			fmt.Fprintln(os.Stderr, "错误:", err)
			return 2
		}
		var chosen *peer
		var oldSeen *peer
		for _, p := range peers {
			byIP := strings.EqualFold(p.Host, target)
			byName := strings.EqualFold(p.Name, target) || strings.Contains(strings.ToLower(p.Name), strings.ToLower(target))
			if !byIP && !byName {
				continue
			}
			if p.Port <= 0 {
				if oldSeen == nil {
					oldSeen = p
				}
				continue
			}
			chosen = p
			break
		}
		if chosen == nil {
			if oldSeen != nil {
				fmt.Fprintf(os.Stderr, "找到 %s (%s)，但它是旧式记录（hicomversion=%s，没有 LAN 协议端口）。\n", oldSeen.Name, oldSeen.Host, oldSeen.Version)
				fmt.Fprintln(os.Stderr, "这类 HarmonyOS 2/3/4 设备不能走新 LAN 协议，但可以用 SMB 通道：")
				fmt.Fprintf(os.Stderr, "  1) 在设备上：设置 > 更多连接 > 华为分享 → 打开“共享至电脑”，记下用户名/密码\n")
				fmt.Fprintf(os.Stderr, "  2) 在电脑上：Lumferry smb-put -peer %s -user <用户名> -pass <密码> -file <文件>\n", oldSeen.Host)
				fmt.Fprintf(os.Stderr, "  查看目录：Lumferry smb-ls -peer %s -user <用户名> -pass <密码>\n", oldSeen.Host)
				return 1
			}
			fmt.Fprintf(os.Stderr, "没有在 %.0f 秒内找到 “%s”。请确认手机已打开“华为分享”（所有人可见），或直接用 IP 加 -port 指定。\n", *find, target)
			return 1
		}
		toIP = net.ParseIP(chosen.Host).To4()
		toPort = chosen.Port
		fmt.Printf("目标: %s (%s %s) %s:%d\n", chosen.Name, chosen.Brand, kindName(chosen.Kind), chosen.Host, chosen.Port)
	}
	if toIP == nil || toPort <= 0 {
		fmt.Fprintln(os.Stderr, "错误: 目标无效")
		return 2
	}

	var total uint64
	for _, f := range items {
		total += f.Size
	}
	fmt.Printf("准备向 %s:%d 发送 %d 个文件（共 %s）：\n", toIP, toPort, len(items), humanBytes(total))
	for _, f := range items {
		fmt.Printf("  - %s (%s)\n", f.Name, humanBytes(f.Size))
	}
	fmt.Println("等待手机端确认…")

	stop := make(chan struct{})
	var once sync.Once
	stopNow := func() { once.Do(func() { close(stop) }) }
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	go func() {
		<-ctx.Done()
		stopNow()
	}()

	var last time.Time
	report := func(done uint64) {
		if done != total && time.Since(last) < 300*time.Millisecond {
			return
		}
		last = time.Now()
		pct := uint64(0)
		if total > 0 {
			pct = done * 100 / total
		}
		fmt.Printf("\r  已发送: %s / %s (%d%%)", humanBytes(done), humanBytes(total), pct)
	}
	srcLAN := lanForIP(lans, toIP)
	if srcLAN == nil {
		srcLAN = lan
	}
	job := &sendJob{
		me: me, name: c.name, local: net.ParseIP(srcLAN.Address).To4(),
		toIP: toIP, toPort: toPort, files: items,
	}
	sent, err := sendOnce(job, stop, report)
	fmt.Println()
	if err != nil {
		fmt.Fprintln(os.Stderr, "发送失败:", err)
		return 1
	}
	fmt.Printf("发送结果: %s\n", sent)
	if sent != SentDelivered {
		return 1
	}
	return 0
}

// ---- selftest / identity ----

func cmdSelftest(args []string) int {
	fs := flag.NewFlagSet("selftest", flag.ContinueOnError)
	if !parseFlags(fs, args) {
		return 2
	}
	fmt.Println("正在运行本机回环自检（接收 + 拒绝两条路径）…")
	if err := selftestRun(); err != nil {
		fmt.Fprintln(os.Stderr, "自检失败:", err)
		return 1
	}
	fmt.Println(`{"huaweishare_selftest":"passed"}`)
	return 0
}

func cmdIdentity(args []string) int {
	fs := flag.NewFlagSet("identity", flag.ContinueOnError)
	var c commonFlags
	addCommon(fs, &c)
	if !parseFlags(fs, args) {
		return 2
	}
	path := c.identity
	if path == "" {
		path = defaultIdentityPath()
	}
	me, err := loadIdentity(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 2
	}
	fmt.Println("密钥文件:", path)
	fmt.Println("UDID:    ", me.udid())
	fmt.Println("SenderID:", me.senderID())
	fmt.Println("NodeID:  ", me.nodeID())
	dh := me.deviceHash()
	fmt.Printf("DeviceHash: %s\n", string(dh[:]))
	return 0
}
