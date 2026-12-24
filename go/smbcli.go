// SPDX-License-Identifier: GPL-3.0-only
//
// smbcli.go: “旧款鸿蒙设备”接入命令 —— 通过手机/平板的“华为分享 → 共享至电脑”
// （SMB1 服务，端口 445）做列目录、下载、上传。给 HarmonyOS 2/3/4 等只发
// 旧式发现记录、没有新 LAN 协议端口的设备使用。
package main

import (
	"flag"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type smbFlags struct {
	peer    string
	user    string
	pass    string
	passSet bool
	share   string
	port    int
	debug   bool
}

func addSMBFlags(fs *flag.FlagSet, f *smbFlags) {
	fs.StringVar(&f.peer, "peer", "", "旧款设备（手机/平板）的 IP 地址（见 discover 输出）")
	fs.StringVar(&f.user, "user", "", "手机上“电脑端访问验证”里的用户名")
	fs.StringVar(&f.pass, "pass", "", "手机上“电脑端访问验证”里的密码")
	fs.StringVar(&f.share, "share", "内部存储", "共享名（默认“内部存储”；另有“相册”）")
	fs.IntVar(&f.port, "port", 445, "SMB 端口（默认 445）")
	fs.BoolVar(&f.debug, "debug", false, "打印 SMB 调试信息")
}

func (f *smbFlags) validate() error {
	if strings.TrimSpace(f.peer) == "" {
		return fmt.Errorf("缺少 -peer <设备 IP>")
	}
	if f.user == "" {
		return fmt.Errorf("缺少 -user <用户名>（手机“华为分享 → 共享至电脑 → 电脑端访问验证”里查看）")
	}
	f.passSet = true
	return nil
}

// openSMB 连接并登录，打印一行摘要。
func openSMB(f *smbFlags) (*smbClient, error) {
	c, err := smbDial(f.peer, f.port, f.debug)
	if err != nil {
		return nil, err
	}
	if err := c.login(f.user, f.pass); err != nil {
		_ = c.closeConn()
		return nil, err
	}
	fmt.Printf("已连接 %s:%d  （SMB1 %s，MaxBuffer=%d，%s）\n", f.peer, f.port,
		unicodeOnOff(c.flags2&smbFlags2Unicode != 0), c.maxBuffer, signingText(c))
	return c, nil
}

func unicodeOnOff(on bool) string {
	if on {
		return "Unicode"
	}
	return "OEM"
}

func signingText(c *smbClient) string {
	if c.signActive {
		return "强制签名"
	}
	return "无签名"
}

// ---- smb-shares ----

func cmdSMBShares(args []string) int {
	fs := flag.NewFlagSet("smb-shares", flag.ContinueOnError)
	var f smbFlags
	addSMBFlags(fs, &f)
	var custom multiFlag
	fs.Var(&custom, "try", "额外指定要尝试的共享名（可多次；指定后只试这些名字，不再试默认候选）")
	if !parseFlags(fs, args) {
		return 2
	}
	if err := f.validate(); err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 2
	}
	// 先按默认目标连接（不依赖 share），失败时把常见原因说清楚。
	c, err := smbDial(f.peer, f.port, f.debug)
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 1
	}
	defer c.closeConn()
	if err := c.login(f.user, f.pass); err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		fmt.Fprintln(os.Stderr, "提示: 请确认手机上“华为分享 → 共享至电脑”已打开，且用户名/密码与“电脑端访问验证”里一致。")
		return 1
	}
	fmt.Printf("已连接 %s:%d  （SMB1 %s，MaxBuffer=%d，%s）\n", f.peer, f.port,
		unicodeOnOff(c.flags2&smbFlags2Unicode != 0), c.maxBuffer, signingText(c))

	candidates := []string{"内部存储", "相册", "内部存储卡", "内部共享存储空间", "Huawei Share", "SD卡", "sdcard"}
	if f.share != "" && f.share != "内部存储" {
		candidates = append([]string{f.share}, candidates...)
	}
	if len(custom) > 0 {
		candidates = custom
	}
	type found struct {
		name  string
		items []smbEntry
	}
	var okShares []found
	for _, name := range candidates {
		if err := c.treeConnect(name); err != nil {
			if f.debug {
				fmt.Fprintf(os.Stderr, "  [debug] 共享 %q: %v\n", name, err)
			}
			continue
		}
		items, lerr := c.listDir("")
		if lerr != nil {
			items = nil
		}
		okShares = append(okShares, found{name, items})
		c.treeDisconnect()
	}
	if len(okShares) == 0 {
		fmt.Fprintln(os.Stderr, "没有连上任何已知共享名。")
		fmt.Fprintln(os.Stderr, "请确认: ①手机已打开“共享至电脑”；②与电脑在同一 Wi-Fi；③可用 -share <名字> 手动指定共享名。")
		return 1
	}
	fmt.Printf("\n可访问的共享（%d 个）：\n", len(okShares))
	for _, s := range okShares {
		fmt.Printf("  - %s  （根目录 %d 项）\n", s.name, len(s.items))
		for i, e := range s.items {
			if i >= 6 {
				fmt.Printf("      … 其余 %d 项\n", len(s.items)-i)
				break
			}
			fmt.Printf("      %s\n", entryLine(e))
		}
	}
	fmt.Println("\n接下来: hwshare-go smb-ls / smb-get / smb-put -peer <IP> -user <u> -pass <p> [-share 共享名]")
	return 0
}

// ---- smb-ls ----

func entryLine(e smbEntry) string {
	if e.IsDir {
		return e.Name + string(os.PathSeparator)
	}
	mt := ""
	if !e.ModTime.IsZero() {
		mt = "  " + e.ModTime.Format("2006-01-02 15:04")
	}
	return fmt.Sprintf("%-10s  %s%s", humanBytes(uint64(e.Size)), e.Name, mt)
}

func cmdSMBLs(args []string) int {
	fs := flag.NewFlagSet("smb-ls", flag.ContinueOnError)
	var f smbFlags
	addSMBFlags(fs, &f)
	dir := fs.String("path", "", "共享内的子目录（默认共享根目录，例如 DCIM、Download）")
	if !parseFlags(fs, args) {
		return 2
	}
	if err := f.validate(); err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 2
	}
	c, err := openSMB(&f)
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 1
	}
	defer c.closeConn()
	if err := c.treeConnect(f.share); err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 1
	}
	items, err := c.listDir(*dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "列目录失败: %v\n", err)
		return 1
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].IsDir != items[j].IsDir {
			return items[i].IsDir
		}
		return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
	})
	where := f.share
	if strings.Trim(*dir, `\/`) != "" {
		where += `\` + strings.Trim(*dir, `\/`)
	}
	if len(items) == 0 {
		fmt.Printf("%s：空目录\n", where)
		return 0
	}
	fmt.Printf("%s（%d 项）：\n", where, len(items))
	for _, e := range items {
		fmt.Println("  " + entryLine(e))
	}
	return 0
}

// ---- smb-get ----

func smbUniquePath(dir, base string) string {
	cand := filepath.Join(dir, base)
	if _, err := os.Stat(cand); os.IsNotExist(err) {
		return cand
	}
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	for n := 1; n < 10000; n++ {
		cand = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, n, ext))
		if _, err := os.Stat(cand); os.IsNotExist(err) {
			return cand
		}
	}
	return cand
}

func cmdSMBGet(args []string) int {
	fs := flag.NewFlagSet("smb-get", flag.ContinueOnError)
	var f smbFlags
	addSMBFlags(fs, &f)
	remote := fs.String("remote", "", `共享内要下载的文件路径（例如 "DCIM/Camera/IMG_0001.jpg"）`)
	out := fs.String("out", "", `保存目录（默认 .\received）`)
	overwrite := fs.Bool("overwrite", false, "同名文件已存在时覆盖")
	if !parseFlags(fs, args) {
		return 2
	}
	if err := f.validate(); err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 2
	}
	remotePath := strings.Trim(strings.ReplaceAll(strings.TrimSpace(*remote), "/", `\`), `\`)
	if remotePath == "" {
		fmt.Fprintln(os.Stderr, "用法: hwshare-go smb-get -peer <IP> -user <u> -pass <p> [-share 内部存储] -remote <共享内文件路径> [-out <目录>]")
		return 2
	}
	outDir := *out
	if outDir == "" {
		outDir = filepath.Join(".", "received")
	}
	absDir, err := filepath.Abs(outDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 2
	}
	if err := os.MkdirAll(absDir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 2
	}
	base := path.Base(strings.ReplaceAll(remotePath, `\`, "/"))
	if base == "" || base == "." || base == `\` {
		fmt.Fprintln(os.Stderr, "错误: -remote 需要指向一个文件")
		return 2
	}
	dest := filepath.Join(absDir, base)
	if _, err := os.Stat(dest); err == nil {
		if !*overwrite {
			dest = smbUniquePath(absDir, base)
		}
	}

	c, err := openSMB(&f)
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 1
	}
	defer c.closeConn()
	if err := c.treeConnect(f.share); err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 1
	}
	fmt.Printf("下载 \\\\%s\\%s\\%s → %s\n", f.peer, f.share, remotePath, dest)
	var last time.Time
	start := time.Now()
	if err := c.smbGet(remotePath, dest, func(done, total uint64) { smbProgress(done, total, &last) }); err != nil {
		fmt.Println()
		fmt.Fprintln(os.Stderr, "下载失败:", err)
		return 1
	}
	fmt.Println()
	st, _ := os.Stat(dest)
	var sz uint64
	if st != nil {
		sz = uint64(st.Size())
	}
	fmt.Printf("已保存: %s（%s，用时 %.1fs）\n", dest, humanBytes(sz), time.Since(start).Seconds())
	return 0
}

// ---- smb-put ----

func cmdSMBPut(args []string) int {
	fs := flag.NewFlagSet("smb-put", flag.ContinueOnError)
	var f smbFlags
	addSMBFlags(fs, &f)
	dir := fs.String("path", "Download", `手机共享内的目标目录（默认 Download；留空 "" 表示共享根目录）`)
	overwrite := fs.Bool("overwrite", false, "手机里已有同名文件时覆盖")
	var fileArgs multiFlag
	fs.Var(&fileArgs, "file", "要上传到手机的本地文件（可多次指定）")
	if !parseFlags(fs, args) {
		return 2
	}
	if err := f.validate(); err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 2
	}
	if len(fileArgs) == 0 {
		fmt.Fprintln(os.Stderr, "用法: hwshare-go smb-put -peer <IP> -user <u> -pass <p> [-share 内部存储] [-path Download] -file <本地文件> [-file ...]")
		return 2
	}
	var total uint64
	type job struct {
		local string
		name  string
		size  uint64
	}
	var jobs []job
	for _, p := range fileArgs {
		st, err := os.Stat(p)
		if err != nil {
			fmt.Fprintln(os.Stderr, "错误:", err)
			return 2
		}
		if st.IsDir() {
			fmt.Fprintf(os.Stderr, "错误: %s 是目录；smb-put 一次上传一个或多个具体文件（可用通配符由 shell 展开）\n", p)
			return 2
		}
		jobs = append(jobs, job{p, filepath.Base(p), uint64(st.Size())})
		total += uint64(st.Size())
	}

	c, err := openSMB(&f)
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 1
	}
	defer c.closeConn()
	if err := c.treeConnect(f.share); err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 1
	}
	targetDir := strings.Trim(strings.ReplaceAll(strings.TrimSpace(*dir), "/", `\`), `\`)
	if targetDir != "" {
		if err := c.mkdirAll(targetDir); err != nil {
			fmt.Fprintf(os.Stderr, "创建目录 %s 失败: %v\n", targetDir, err)
			return 1
		}
	}
	fmt.Printf("上传 %d 个文件（共 %s）→ \\\\%s\\%s%s\n", len(jobs), humanBytes(total), f.peer, f.share,
		func() string {
			if targetDir == "" {
				return ""
			}
			return `\` + targetDir
		}())
	failed := 0
	for _, j := range jobs {
		remote := j.name
		if targetDir != "" {
			remote = targetDir + `\` + j.name
		}
		fmt.Printf("\n  - %s (%s)\n", j.name, humanBytes(j.size))
		var last time.Time
		start := time.Now()
		err := c.smbPut(j.local, remote, *overwrite, func(done, tot uint64) { smbProgress(done, tot, &last) })
		fmt.Println()
		if err != nil {
			fmt.Printf("    失败: %v\n", err)
			failed++
			continue
		}
		fmt.Printf("    完成（%.1fs）\n", time.Since(start).Seconds())
	}
	if failed > 0 {
		fmt.Printf("\n共 %d 个文件，成功 %d，失败 %d。\n", len(jobs), len(jobs)-failed, failed)
		return 1
	}
	fmt.Printf("\n全部上传完成。手机上可在“文件管理”里查看：%s\n", func() string {
		if targetDir == "" {
			return f.share
		}
		return targetDir
	}())
	return 0
}
