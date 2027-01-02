// SPDX-License-Identifier: GPL-3.0-only
//
// hdc_auto.go: 首页拖拽协同时的「无线调试自动发现」。
//
// 华为手机（HarmonyOS NEXT / 鸿蒙 4 及以上）开启「开发者选项 → 无线调试」后，
// 手机内部会监听一个随机 TCP 端口。这里在后台依次尝试：
//  1. 已连接/已保存的无线调试地址；
//  2. `hdc discover` 局域网广播发现的地址；
//  3. 对目标手机做一次快速端口探测，把开放端口逐个交给 `hdc tconn` 验证。
//
// 连接成功后，自研接收端里的 HDC 控制通道会自动接管鼠标键盘、拖拽上传；
// 失败则不影响投屏画面，界面会明确提示需要开启手机无线调试才能反键鼠控制。
package main

import (
	"bytes"
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

var hdcAddrRE = regexp.MustCompile(`(\d{1,3}(?:\.\d{1,3}){3}):(\d{2,5})`)

// hdcExePath 查找随软件分发的 hdc.exe（与接收端 HdcBridge 的候选路径一致）。
func hdcExePath() string {
	var candidates []string
	if exe, err := os.Executable(); err == nil && exe != "" {
		base := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(base, "hdc", "hdc.exe"),
			filepath.Join(base, "tools", "hdc", "hdc.exe"),
			filepath.Join(base, "hdc.exe"),
		)
	}
	if wd, err := os.Getwd(); err == nil && wd != "" {
		candidates = append(candidates,
			filepath.Join(wd, "hdc", "hdc.exe"),
			filepath.Join(wd, "tools", "hdc", "hdc.exe"),
		)
	}
	for _, p := range candidates {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	return ""
}

func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

// runHdc 执行一次 hdc 命令并返回合并输出；超时会杀掉进程并返回已收集到的输出。
func runHdc(timeout time.Duration, args ...string) string {
	exe := hdcExePath()
	if exe == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	hideWindow(cmd)
	cmd.Dir = filepath.Dir(exe)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	_ = cmd.Run()
	return buf.String()
}

func hdcTargets() []string {
	out := runHdc(4*time.Second, "list", "targets")
	var list []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "[") {
			continue
		}
		f := strings.Fields(line)
		if len(f) == 0 || f[0] == "" || f[0] == "[Empty]" {
			continue
		}
		list = append(list, f[0])
	}
	return list
}

func hdcTargetForIP(ip string) string {
	prefix := ip + ":"
	for _, t := range hdcTargets() {
		if strings.HasPrefix(t, prefix) && len(t) > len(prefix) {
			return t
		}
	}
	return ""
}

func hdcConnect(addr string) bool {
	if addr == "" {
		return false
	}
	out := runHdc(3*time.Second, "tconn", addr)
	if strings.Contains(strings.ToLower(out), "connect ok") {
		return true
	}
	for _, t := range hdcTargets() {
		if t == addr {
			return true
		}
	}
	return false
}

// hdcSavedAddr 读取上次接收端保存的无线调试地址（cast_hdc.txt）。
func hdcSavedAddr() string {
	dir := filepath.Dir(sysCastStatePath())
	data, err := os.ReadFile(filepath.Join(dir, "cast_hdc.txt"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// hdcDiscoverAddrs 运行一次 `hdc discover`（按超时截断输出），解析发现的 IP:端口。
func hdcDiscoverAddrs(timeout time.Duration) []string {
	out := runHdc(timeout, "discover")
	seen := map[string]bool{}
	var list []string
	for _, m := range hdcAddrRE.FindAllStringSubmatch(out, -1) {
		addr := m[1] + ":" + m[2]
		if !seen[addr] {
			seen[addr] = true
			list = append(list, addr)
		}
	}
	sort.Strings(list)
	return list
}

// scanTCPPorts 对指定手机做一次快速 TCP 端口探测，只返回开放端口。
func scanTCPPorts(ctx context.Context, ip string, workers int) []int {
	if workers <= 0 {
		workers = 400
	}
	const maxPort = 65535
	var mu sync.Mutex
	var open []int
	var wg sync.WaitGroup
	jobs := make(chan int, 1024)
	go func() {
		defer close(jobs)
		for p := 1; p <= maxPort; p++ {
			select {
			case <-ctx.Done():
				return
			case jobs <- p:
			}
		}
	}()
	addrIP := net.ParseIP(ip)
	if addrIP == nil {
		return nil
	}
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dialer := net.Dialer{Timeout: 180 * time.Millisecond}
			for p := range jobs {
				if ctx.Err() != nil {
					return
				}
				conn, err := dialer.DialContext(ctx, "tcp4", net.JoinHostPort(ip, strconv.Itoa(p)))
				if err == nil {
					_ = conn.Close()
					mu.Lock()
					open = append(open, p)
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	sort.Ints(open)
	return open
}

// nonHdcServicePorts 是手机常见的非调试服务端口，避免对它们执行 tconn 造成多余等待。
var nonHdcServicePorts = map[int]bool{
	80: true, 139: true, 443: true, 445: true, 1900: true, 5000: true, 5353: true,
	7000: true, 8000: true, 8080: true, 53317: true, // 53317: LocalSend
}

func hdcPortLooksLikeDebug(p int) bool {
	if p <= 0 || p > 65535 {
		return false
	}
	return !nonHdcServicePorts[p]
}

// autoConnectHDC 在后台为拖入的手机寻找可用无线调试通道；返回是否已连上。
func autoConnectHDC(ip string) bool {
	ip = strings.TrimSpace(ip)
	if ip == "" || net.ParseIP(ip) == nil || hdcExePath() == "" {
		return false
	}
	// 已经有在线 HDC 设备（无线同 IP 或 USB 直连）时直接返回。
	if hdcTargetForIP(ip) != "" {
		return true
	}
	if targets := hdcTargets(); len(targets) > 0 {
		return true
	}
	// 1) 上次保存过的地址（必须是同一台手机 IP）
	if saved := hdcSavedAddr(); saved != "" && strings.HasPrefix(saved, ip+":") && hdcConnect(saved) {
		return true
	}
	// 2) hdc 局域网广播发现（部分网络被防火墙拦截 UDP 时会为空）
	for _, addr := range hdcDiscoverAddrs(2200 * time.Millisecond) {
		if strings.HasPrefix(addr, ip+":") && hdcConnect(addr) {
			return true
		}
	}
	// 3) 兜底：快速探测手机开放端口，逐个验证是否为 HDC 无线调试端口。
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
	defer cancel()
	for _, p := range scanTCPPorts(ctx, ip, 450) {
		if ctx.Err() != nil {
			return false
		}
		if p == 34135 || p == 53317 { // 华为分享 / LocalSend 已知端口
			continue
		}
		if !hdcPortLooksLikeDebug(p) {
			continue
		}
		addr := ip + ":" + strconv.Itoa(p)
		if hdcConnect(addr) {
			return true
		}
	}
	return false
}
