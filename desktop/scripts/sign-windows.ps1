<#
.SYNOPSIS
    给 wifipilot 的 Windows 产物做 Authenticode 签名。

.DESCRIPTION
    证书指纹和时间戳服务器都从环境变量读，不写进仓库：

        WIFIPILOT_SIGN_THUMBPRINT    签名证书的 SHA1 指纹（必填，不设则跳过签名）
        WIFIPILOT_SIGN_TIMESTAMP_URL 时间戳服务器（缺省 http://timestamp.digicert.com）
        WIFIPILOT_SIGNTOOL           signtool.exe 的完整路径（缺省自动找 Windows SDK 里版本最高的）

    没设指纹时直接跳过并返回 0，这样没有证书的人也能照常打包；
    设了指纹就必须签成功，签名或验证失败返回非零，CI 会因此红。

.EXAMPLE
    $env:WIFIPILOT_SIGN_THUMBPRINT = '0123ABCD...'
    .\sign-windows.ps1 -Path ..\src-tauri\target\release\wifipilot-desktop.exe
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [string]$Path,

    [string]$Thumbprint = $env:WIFIPILOT_SIGN_THUMBPRINT,
    [string]$TimestampUrl = $env:WIFIPILOT_SIGN_TIMESTAMP_URL,
    [string]$Digest = 'sha256',
    [string]$Description = 'wifipilot',
    [string]$DescriptionUrl = 'https://github.com/LShang001/wifipilot',
    [int]$Retries = 3
)

$ErrorActionPreference = 'Stop'

# Windows PowerShell 5.1 的 PSModulePath 里如果同时带着 PowerShell 7 的模块目录，
# 加载 Microsoft.PowerShell.Security 会因扩展类型数据冲突而失败（实测报
# 'The member AuditToString is already present'），连带 Cert: 驱动器与
# Get-AuthenticodeSignature 一起不可用。桌面版先把 7 的模块目录摘掉。
if ($PSVersionTable.PSEdition -eq 'Desktop') {
    $kept = @()
    foreach ($entry in ($env:PSModulePath -split ';')) {
        if ([string]::IsNullOrWhiteSpace($entry)) { continue }
        if ($entry -match '(?i)powershell\\7\\modules$') { continue }
        if ($entry -match '(?i)program files\\powershell\\modules$') { continue }
        $kept += $entry
    }
    $env:PSModulePath = ($kept -join ';')
}

if (-not (Test-Path -LiteralPath $Path)) {
    Write-Error "要签名的文件不存在：$Path"
    exit 1
}

if ([string]::IsNullOrWhiteSpace($Thumbprint)) {
    Write-Host "[sign] 未设置 WIFIPILOT_SIGN_THUMBPRINT，跳过签名：$Path"
    exit 0
}

# 指纹统一成大写无空格，signtool 的 /sha1 两种写法都认，但比较证书时要一致。
$Thumbprint = ($Thumbprint -replace '\s', '').ToUpperInvariant()
if ([string]::IsNullOrWhiteSpace($TimestampUrl)) {
    $TimestampUrl = 'http://timestamp.digicert.com'
}

function Resolve-SignTool {
    if ($env:WIFIPILOT_SIGNTOOL -and (Test-Path -LiteralPath $env:WIFIPILOT_SIGNTOOL)) {
        return $env:WIFIPILOT_SIGNTOOL
    }
    $kits = 'C:\Program Files (x86)\Windows Kits\10\bin'
    if (-not (Test-Path -LiteralPath $kits)) {
        return $null
    }
    # 目录名是 SDK 版本号，按版本排序取最新的那个。
    $candidates = Get-ChildItem -LiteralPath $kits -Directory -ErrorAction SilentlyContinue |
        ForEach-Object {
            $exe = Join-Path $_.FullName 'x64\signtool.exe'
            if (Test-Path -LiteralPath $exe) {
                [pscustomobject]@{ Version = $_.Name; Path = $exe }
            }
        } |
        Where-Object { $_ } |
        Sort-Object { [version]($_.Version -replace '[^0-9.]', '') } -Descending
    if ($candidates) { return $candidates[0].Path }
    return $null
}

$signtool = Resolve-SignTool
if (-not $signtool) {
    Write-Error '找不到 signtool.exe。装 Windows SDK，或用 WIFIPILOT_SIGNTOOL 指定路径。'
    exit 1
}

# 证书必须在当前用户或本机存储里，signtool 的 /sha1 只会从这两个地方找。
# 这里用 .NET 的 X509Store 而不是 Get-ChildItem Cert:\ —— 实测在 tauri 启动的签名
# 子进程里，PowerShell 的证书提供程序枚举 CurrentUser\My 会静默返回空（读私钥属性
# 失败），而同一个进程里 X509Store 能正常看到证书。
function Find-SigningCertificate {
    param([string]$Thumbprint)

    foreach ($location in @('CurrentUser', 'LocalMachine')) {
        $store = New-Object System.Security.Cryptography.X509Certificates.X509Store('My', $location)
        try {
            $store.Open('ReadOnly')
            foreach ($candidate in $store.Certificates) {
                if ($candidate.Thumbprint -eq $Thumbprint) {
                    return $candidate
                }
            }
        } catch {
            Write-Verbose "打开 $location\My 失败：$($_.Exception.Message)"
        } finally {
            $store.Close()
        }
    }
    return $null
}

$cert = Find-SigningCertificate -Thumbprint $Thumbprint

if (-not $cert) {
    Write-Error "证书存储里没有指纹为 $Thumbprint 的证书（查过 CurrentUser\My 与 LocalMachine\My）。"
    exit 1
}

$now = Get-Date
if ($cert.NotAfter -le $now) {
    Write-Error "证书已过期：$($cert.Subject) 到期 $($cert.NotAfter)"
    exit 1
}
if ($cert.NotBefore -gt $now) {
    Write-Error "证书还没生效：$($cert.Subject) 生效 $($cert.NotBefore)"
    exit 1
}

Write-Host "[sign] 证书 $($cert.Subject)"
Write-Host "[sign] 指纹 $Thumbprint"
Write-Host "[sign] 时间戳 $TimestampUrl"
Write-Host "[sign] 目标 $Path"

$signArgs = @(
    'sign'
    '/fd', $Digest
    '/tr', $TimestampUrl
    '/td', $Digest
    '/sha1', $Thumbprint
    '/d', $Description
    '/du', $DescriptionUrl
    $Path
)

$ok = $false
for ($i = 1; $i -le $Retries; $i++) {
    & $signtool @signArgs
    if ($LASTEXITCODE -eq 0) {
        $ok = $true
        break
    }
    Write-Warning "[sign] 第 $i 次签名失败（退出码 $LASTEXITCODE）。"
    if ($i -lt $Retries) { Start-Sleep -Seconds (2 * $i) }
}

if (-not $ok) {
    Write-Error "[sign] 签名失败，已重试 $Retries 次。"
    exit 1
}

# 签完必须独立验证一次：签名命令返回 0 不等于签名真的落进了文件。
& $signtool verify /pa /v $Path
if ($LASTEXITCODE -ne 0) {
    Write-Error '[sign] 签名后验证没通过。'
    exit 1
}

# 再用 PowerShell 自己的 Authenticode 检查复核一遍签名者与时间戳。
# 模块万一加载不了（见文件开头 PSModulePath 的说明）就降级为只认 signtool verify，
# 并把降级写进输出，不静默吞掉。
try {
    $sig = Get-AuthenticodeSignature -LiteralPath $Path -ErrorAction Stop
    if ($sig.Status -ne 'Valid') {
        Write-Error "[sign] Get-AuthenticodeSignature 状态为 $($sig.Status)，不是 Valid。"
        exit 1
    }
    Write-Host "[sign] 完成：$($sig.SignerCertificate.Subject)"
    Write-Host "[sign] 时间戳：$($sig.TimeStamperCertificate.Subject)"
} catch {
    Write-Warning "[sign] Get-AuthenticodeSignature 不可用（$($_.Exception.Message)）；已仅凭 signtool verify 通过。"
}
exit 0
