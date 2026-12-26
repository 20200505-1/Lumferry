// SPDX-License-Identifier: GPL-3.0-only

//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type hotspotPSResult struct {
	Ok       bool   `json:"ok"`
	Error    string `json:"error"`
	State    string `json:"state"`
	IP       string `json:"ip"`
	Band     string `json:"band"`
	Clients  int    `json:"clients"`
	PrevSsid string `json:"prevSsid"`
	PrevPass string `json:"prevPass"`
	PrevBand string `json:"prevBand"`
	PrevAuth string `json:"prevAuth"`
}

// hotspotScript 通过 Windows 自带的 Windows PowerShell 5.1 调用 WinRT
// NetworkOperatorTetheringManager（Windows 移动热点），无需管理员权限、不弹窗口。
const hotspotScript = `
$ProgressPreference = 'SilentlyContinue'
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$ErrorActionPreference = 'Stop'
function Emit($o) { $o | ConvertTo-Json -Compress -Depth 5 | Write-Output }
try {
  Add-Type -AssemblyName System.Runtime.WindowsRuntime
  [Windows.Networking.Connectivity.NetworkInformation,Windows.Networking.Connectivity,ContentType=WindowsRuntime] | Out-Null
  [Windows.Networking.NetworkOperators.NetworkOperatorTetheringManager,Windows.Networking.NetworkOperators,ContentType=WindowsRuntime] | Out-Null
  [Windows.Networking.NetworkOperators.TetheringWiFiBand,Windows.Networking.NetworkOperators,ContentType=WindowsRuntime] | Out-Null
  [Windows.Networking.NetworkOperators.TetheringWiFiAuthenticationKind,Windows.Networking.NetworkOperators,ContentType=WindowsRuntime] | Out-Null
  $asTaskGeneric = ([System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object { $_.Name -eq 'AsTask' -and $_.GetParameters().Count -eq 1 -and $_.GetParameters()[0].ParameterType.Name -like 'IAsyncOperation*' -and $_.GetParameters()[0].ParameterType.Name -notlike '*WithProgress*' })[0]
  $asTaskAction = ([System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object { $_.Name -eq 'AsTask' -and $_.GetParameters().Count -eq 1 -and $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncAction' })[0]
  function Await($op, $type) {
    $task = $asTaskGeneric.MakeGenericMethod($type).Invoke($null, @($op))
    $task.Wait(-1) | Out-Null
    return $task.Result
  }
  function AwaitAction($op) {
    $task = $asTaskAction.Invoke($null, @($op))
    $task.Wait(-1) | Out-Null
  }
  $p = [Windows.Networking.Connectivity.NetworkInformation]::GetInternetConnectionProfile()
  if ($null -eq $p) {
    $p = [Windows.Networking.Connectivity.NetworkInformation]::GetConnectionProfiles() | Select-Object -First 1
  }
  if ($null -eq $p) { throw '没有可用的网络连接（请先连接 Wi-Fi 或插入网线）' }
  $m = [Windows.Networking.NetworkOperators.NetworkOperatorTetheringManager]::CreateFromConnectionProfile($p)
  $opType = [Windows.Networking.NetworkOperators.NetworkOperatorTetheringOperationResult]
  $action = $env:LB_ACTION

  function ParseBand([string]$s) {
    switch ($s) {
      'FiveGigahertz' { return [Windows.Networking.NetworkOperators.TetheringWiFiBand]::FiveGigahertz }
      'SixGigahertz'  { return [Windows.Networking.NetworkOperators.TetheringWiFiBand]::SixGigahertz }
      'Auto'          { return [Windows.Networking.NetworkOperators.TetheringWiFiBand]::Auto }
      default         { return $null }
    }
  }
  function ParseAuth([string]$s) {
    switch ($s) {
      'Wpa2'              { return [Windows.Networking.NetworkOperators.TetheringWiFiAuthenticationKind]::Wpa2 }
      'Wpa3'              { return [Windows.Networking.NetworkOperators.TetheringWiFiAuthenticationKind]::Wpa3 }
      'Wpa3TransitionMode'{ return [Windows.Networking.NetworkOperators.TetheringWiFiAuthenticationKind]::Wpa3TransitionMode }
      'Open'              { return [Windows.Networking.NetworkOperators.TetheringWiFiAuthenticationKind]::Open }
      default             { return $null }
    }
  }
  function RestorePrev([bool]$doRestore) {
    if (-not $doRestore) { return }
    if (-not $env:LB_PREV_SSID) { return }
    try {
      $cfg = $m.GetCurrentAccessPointConfiguration()
      $cfg.Ssid = $env:LB_PREV_SSID
      if ($env:LB_PREV_PASS) { $cfg.Passphrase = $env:LB_PREV_PASS }
      $b = ParseBand $env:LB_PREV_BAND
      if ($null -ne $b) { try { $cfg.Band = $b } catch {} }
      $a = ParseAuth $env:LB_PREV_AUTH
      if ($null -ne $a) { try { $cfg.AuthenticationKind = $a } catch {} }
      $null = AwaitAction ($m.ConfigureAccessPointAsync($cfg))
    } catch {}
  }

  if ($action -eq 'cleanup') {
    $st = $m.TetheringOperationalState.ToString()
    $cur = $m.GetCurrentAccessPointConfiguration()
    $ssid = [string]$cur.Ssid
    if ($st -eq 'On' -and $ssid.StartsWith('Lumferry-')) {
      $null = Await ($m.StopTetheringAsync()) $opType
      $st = $m.TetheringOperationalState.ToString()
    }
    Emit @{ ok = $true; state = $st }
    return
  }

  if ($action -eq 'stop') {
    $st = $m.TetheringOperationalState.ToString()
    if ($st -ne 'Off') {
      $r = Await ($m.StopTetheringAsync()) $opType
      if ($r.Status.ToString() -ne 'Success') {
        throw ('关闭移动热点失败：' + $r.Status.ToString() + ' ' + [string]$r.AdditionalErrorMessage)
      }
    }
    RestorePrev $true
    Emit @{ ok = $true; state = $m.TetheringOperationalState.ToString() }
    return
  }

  if ($action -ne 'start') { throw ('未知操作：' + $action) }

  $cur = $m.GetCurrentAccessPointConfiguration()
  $prevSsid = [string]$cur.Ssid
  $prevPass = [string]$cur.Passphrase
  $prevBand = [string]$cur.Band
  $prevAuth = [string]$cur.AuthenticationKind
  $st = $m.TetheringOperationalState.ToString()
  if ($st -eq 'On' -and -not $prevSsid.StartsWith('Lumferry-')) {
    throw '系统移动热点正在使用中（不是光埠快传开的），请先在 Windows「设置 → 网络和 Internet → 移动热点」里关闭它'
  }

  $ssid = $env:LB_SSID
  $pass = $env:LB_PASS
  if (-not $ssid -or -not $pass) { throw '热点名称或密码为空' }

  $cfg = $m.GetCurrentAccessPointConfiguration()
  $cfg.Ssid = $ssid
  $cfg.Passphrase = $pass
  try { $cfg.AuthenticationKind = [Windows.Networking.NetworkOperators.TetheringWiFiAuthenticationKind]::Wpa3TransitionMode } catch {}
  try { $cfg.Band = [Windows.Networking.NetworkOperators.TetheringWiFiBand]::Auto } catch {}
  AwaitAction ($m.ConfigureAccessPointAsync($cfg))
  $r = $m.GetCurrentAccessPointConfiguration()
  if ([string]$r.Ssid -ne $ssid) {
    # 个别网卡不接受 WPA3 过渡模式：退回 WPA2 再试一次
    $cfg2 = $m.GetCurrentAccessPointConfiguration()
    $cfg2.Ssid = $ssid
    $cfg2.Passphrase = $pass
    try { $cfg2.AuthenticationKind = [Windows.Networking.NetworkOperators.TetheringWiFiAuthenticationKind]::Wpa2 } catch {}
    try { $cfg2.Band = [Windows.Networking.NetworkOperators.TetheringWiFiBand]::Auto } catch {}
    AwaitAction ($m.ConfigureAccessPointAsync($cfg2))
    $r = $m.GetCurrentAccessPointConfiguration()
  }
  if ([string]$r.Ssid -ne $ssid) {
    throw '配置移动热点失败：系统没有接受新的热点名称/密码'
  }
  if ($m.TetheringOperationalState.ToString() -ne 'On') {
    Start-Sleep -Milliseconds 900
    $r = Await ($m.StartTetheringAsync()) $opType
    $st = $r.Status.ToString()
    $errMsg = [string]$r.AdditionalErrorMessage
    if ($st -ne 'Success') {
      # 部分无线网卡（实测 Killer Wi-Fi 7）StartTetheringAsync 会返回 WiFiDeviceOff，
      # 但热点实际在 1–3 秒后才异步拉起：轮询真实状态，避免误报失败。
      for ($i = 0; $i -lt 20; $i++) {
        Start-Sleep -Milliseconds 500
        if ($m.TetheringOperationalState.ToString() -eq 'On') { $st = 'Success'; $errMsg = ''; break }
      }
    }
    if ($st -ne 'Success') {
      throw ('开启移动热点失败：' + $st + ' ' + $errMsg)
    }
  }
  Start-Sleep -Milliseconds 800
  $ip = ''
  try {
    $ip = [string](Get-NetIPAddress -AddressFamily IPv4 -ErrorAction SilentlyContinue | Where-Object { $_.IPAddress -like '192.168.137.*' } | Select-Object -First 1).IPAddress
  } catch {}
  if (-not $ip) { $ip = '192.168.137.1' }
  $bandUsed = '自动频段'
  try {
    $ab = [string]$m.GetCurrentAccessPointConfiguration().Band
    if ($ab -eq 'FiveGigahertz') { $bandUsed = '5 GHz' }
    elseif ($ab -eq 'SixGigahertz') { $bandUsed = '6 GHz' }
    elseif ($ab -eq 'Auto') { $bandUsed = '自动频段' }
  } catch {}
  Emit @{
    ok = $true; state = $m.TetheringOperationalState.ToString(); ip = $ip; band = $bandUsed;
    clients = [int]$m.ClientCount;
    prevSsid = $prevSsid; prevPass = $prevPass; prevBand = $prevBand; prevAuth = $prevAuth
  }
} catch {
  Emit @{ ok = $false; error = [string]$_.Exception.Message }
}
`

func runHotspotPS(action string, extra map[string]string) (hotspotPSResult, error) {
	var res hotspotPSResult
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	ps := filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	if _, err := os.Stat(ps); err != nil {
		return res, errors.New("找不到 Windows PowerShell，无法控制移动热点")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 28*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ps,
		"-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden",
		"-ExecutionPolicy", "Bypass", "-EncodedCommand", encodePSCommand(hotspotScript))
	env := append(os.Environ(), "LB_ACTION="+action)
	for k, v := range extra {
		env = append(env, k+"="+v)
	}
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	text := strings.TrimSpace(string(out))
	if i := strings.Index(text, "{"); i >= 0 {
		if j := strings.LastIndex(text, "}"); j >= i {
			text = text[i : j+1]
		}
	}
	if text == "" || json.Unmarshal([]byte(text), &res) != nil {
		msg := strings.TrimSpace(stderr.String())
		if ctx.Err() == context.DeadlineExceeded {
			return res, errors.New("操作移动热点超时")
		}
		if err != nil && msg != "" {
			return res, errors.New(truncateForUser(msg, 200))
		}
		if err != nil {
			return res, err
		}
		return res, errors.New("移动热点没有返回结果")
	}
	if !res.Ok {
		if res.Error == "" {
			res.Error = "移动热点操作失败"
		}
		return res, errors.New(res.Error)
	}
	return res, nil
}

func truncateForUser(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func hotspotPlatformStart(ssid, pass string) (hotspotStartInfo, error) {
	res, err := runHotspotPS("start", map[string]string{"LB_SSID": ssid, "LB_PASS": pass})
	if err != nil {
		return hotspotStartInfo{}, err
	}
	return hotspotStartInfo{
		IP: res.IP, Band: res.Band, Clients: res.Clients,
		PrevSsid: res.PrevSsid, PrevPass: res.PrevPass, PrevBand: res.PrevBand, PrevAuth: res.PrevAuth,
	}, nil
}

func hotspotPlatformStop(prevSsid, prevPass, prevBand, prevAuth string) error {
	extra := map[string]string{}
	if prevSsid != "" {
		extra["LB_PREV_SSID"] = prevSsid
		extra["LB_PREV_PASS"] = prevPass
		extra["LB_PREV_BAND"] = prevBand
		extra["LB_PREV_AUTH"] = prevAuth
	}
	_, err := runHotspotPS("stop", extra)
	return err
}

// hotspotPlatformCleanup 启动时清理上一次异常退出遗留的“光埠快传”热点。
func hotspotPlatformCleanup() bool {
	res, err := runHotspotPS("cleanup", nil)
	return err == nil && res.State != "" && res.State != "On"
}
