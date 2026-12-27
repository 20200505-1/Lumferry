param(
    [string]$OutFile
)
$ErrorActionPreference = 'Stop'
$here = Split-Path -Parent $MyInvocation.MyCommand.Path
$root = Split-Path -Parent $here
$goDir = Join-Path $root 'go'
$castDir = Join-Path $goDir 'cast'
if (-not $OutFile) { $OutFile = Join-Path $goDir 'LumferryCast.exe' }

$cscCandidates = @(
    (Join-Path $env:WINDIR 'Microsoft.NET\Framework64\v4.0.30319\csc.exe'),
    (Join-Path $env:WINDIR 'Microsoft.NET\Framework\v4.0.30319\csc.exe')
)
$csc = $cscCandidates | Where-Object { Test-Path -LiteralPath $_ } | Select-Object -First 1
if (-not $csc) { throw '未找到 .NET Framework 4.x 的 csc.exe，无法编译投屏接收组件' }

$fw = Split-Path -Parent $csc
$winmd = Join-Path $env:WINDIR 'System32\WinMetadata'
$refs = @(
    (Join-Path $fw 'System.Windows.Forms.dll'),
    (Join-Path $fw 'System.Drawing.dll'),
    (Join-Path $fw 'System.dll'),
    (Join-Path $fw 'System.Core.dll'),
    (Join-Path $fw 'System.Runtime.dll'),
    (Join-Path $fw 'System.Threading.Tasks.dll'),
    (Join-Path $fw 'System.Runtime.WindowsRuntime.dll'),
    (Join-Path $fw 'System.Runtime.InteropServices.WindowsRuntime.dll'),
    (Join-Path $winmd 'Windows.Foundation.winmd'),
    (Join-Path $winmd 'Windows.UI.winmd'),
    (Join-Path $winmd 'Windows.UI.Xaml.winmd'),
    (Join-Path $winmd 'Windows.ApplicationModel.winmd'),
    (Join-Path $winmd 'Windows.Media.winmd'),
    (Join-Path $winmd 'Windows.Graphics.winmd'),
    (Join-Path $winmd 'Windows.Storage.winmd'),
    (Join-Path $winmd 'Windows.Data.winmd')
)
foreach ($r in $refs) { if (-not (Test-Path -LiteralPath $r)) { throw "缺少编译引用: $r" } }

$src = Join-Path $castDir 'LumferryCast.cs'
$manifest = Join-Path $castDir 'app.manifest'
$icon = Join-Path $goDir 'assets\app.ico'
$args = @(
    '/nologo', '/target:winexe', '/optimize+', '/platform:anycpu',
    "/win32manifest:$manifest",
    "/out:$OutFile"
)
if (Test-Path -LiteralPath $icon) { $args += "/win32icon:$icon" }
foreach ($r in $refs) { $args += "/r:`"$r`"" }
$args += "`"$src`""

$psi = New-Object System.Diagnostics.ProcessStartInfo
$psi.FileName = $csc
$psi.Arguments = ($args -join ' ')
$psi.UseShellExecute = $false
$psi.RedirectStandardOutput = $true
$psi.RedirectStandardError = $true
$p = [System.Diagnostics.Process]::Start($psi)
$stdout = $p.StandardOutput.ReadToEnd()
$stderr = $p.StandardError.ReadToEnd()
$p.WaitForExit()
if ($stdout.Trim()) { Write-Output $stdout.Trim() }
if ($stderr.Trim()) { Write-Output $stderr.Trim() }
if ($p.ExitCode -ne 0) { throw "投屏接收组件编译失败（exit $($p.ExitCode)）" }
$hash = (Get-FileHash -LiteralPath $OutFile -Algorithm SHA256).Hash
Write-Output "LumferryCast.exe => $OutFile"
Write-Output "SHA256: $hash"