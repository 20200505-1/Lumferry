#requires -Version 7.0
<#
.SYNOPSIS
    构建光埠快传 Lumferry 0.1.12 免安装单文件可执行程序。

.DESCRIPTION
    在仓库根目录运行：
        pwsh -File scripts/build.ps1

    输出：go/Lumferry.exe、go/LumferryCast.exe（自研 Miracast 投屏接收端）
    需要：Go 1.26+ 工具链（开发使用 Go 1.27.4），不需要 C 编译器（CGO_ENABLED=0）；
          .NET Framework 4.x 的 csc.exe（Windows 自带）用于编译投屏接收端。
#>
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$goDir = Join-Path $root 'go'
if (-not (Test-Path (Join-Path $goDir 'go.mod'))) {
    throw "未找到 go/go.mod，请在 光埠快传 Lumferry 仓库根目录运行本脚本。"
}
$env:CGO_ENABLED = '0'
if (-not $env:GOPROXY) { $env:GOPROXY = 'https://goproxy.cn,direct' }
Push-Location $goDir
try {
    Write-Host '正在构建 Lumferry.exe ...'
    & go build -trimpath -ldflags '-s -w -H=windowsgui' -o Lumferry.exe .
    if ($LASTEXITCODE -ne 0) { throw "go build 失败（退出码 $LASTEXITCODE）" }
    $exe = Join-Path $goDir 'Lumferry.exe'
    $info = Get-Item $exe
    $hash = (Get-FileHash $exe -Algorithm SHA256).Hash.ToLowerInvariant()
    Write-Host ("构建完成：{0}（{1} 字节）" -f $exe, $info.Length)
    Write-Host ("SHA-256：{0}" -f $hash)
    Write-Host '正在构建自研投屏接收端 LumferryCast.exe ...'
    & (Join-Path $PSScriptRoot 'build-cast.ps1')
    if ($LASTEXITCODE -ne 0) { throw "build-cast.ps1 失败（退出码 $LASTEXITCODE）" }
} finally {
    Pop-Location
}
