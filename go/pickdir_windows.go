// SPDX-License-Identifier: GPL-3.0-only
//
// pickdir_windows.go: 调起 Windows 自带的“选择文件夹”对话框（System.Windows.Forms.FolderBrowserDialog），
// 让用户给“收到的文件保存位置”挑目录。用 -EncodedCommand 传参、base64 回传结果，中文路径不会乱码；
// 子进程隐藏窗口，不弹命令框。
//go:build windows

package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"os/exec"
	"strings"
	"syscall"
	"unicode/utf16"
)

func psB64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func encodePSCommand(ps string) string {
	u := utf16.Encode([]rune(ps))
	b := make([]byte, len(u)*2)
	for i, v := range u {
		b[i*2] = byte(v)
		b[i*2+1] = byte(v >> 8)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// pickFolderNative 弹出系统“选择文件夹”对话框。返回 (选中目录, 是否取消, 错误)。
func pickFolderNative(title, initial string) (string, bool, error) {
	ps := `Add-Type -AssemblyName System.Windows.Forms | Out-Null
$d = New-Object System.Windows.Forms.FolderBrowserDialog
$d.Description = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('` + psB64(title) + `'))
$d.ShowNewFolderButton = $true
$init = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('` + psB64(initial) + `'))
if ($init -and (Test-Path -LiteralPath $init)) { $d.SelectedPath = $init }
$r = $d.ShowDialog()
if ($r -eq [System.Windows.Forms.DialogResult]::OK -and $d.SelectedPath) {
  [Console]::Out.Write('OK:' + [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($d.SelectedPath)))
} else {
  [Console]::Out.Write('CANCEL')
}`
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-STA", "-ExecutionPolicy", "Bypass", "-EncodedCommand", encodePSCommand(ps))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", false, errors.New(msg)
	}
	s := strings.TrimSpace(out.String())
	if strings.HasPrefix(s, "OK:") {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(s, "OK:"))
		if err != nil {
			return "", false, err
		}
		p := string(raw)
		if p == "" {
			return "", true, nil
		}
		return p, false, nil
	}
	return "", true, nil
}
