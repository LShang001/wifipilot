#requires -Version 5.1
<#
.SYNOPSIS
  本机环境自检：两套实现（Go CLI / Tauri 桌面版）的工具链、签名密钥、运行前置是否齐备。
.DESCRIPTION
  只读检查，不改环境。退出码：0 全部通过（可含 WARN），1 有 FAIL。
.EXAMPLE
  pwsh desktop\scripts\doctor.ps1
#>
$ErrorActionPreference = 'Continue'

$fail = 0
$warn = 0
function Check($name, [scriptblock]$probe, $hint) {
  try {
    $r = & $probe
    if ($r) { Write-Host ("  [PASS] {0}: {1}" -f $name, $r) -ForegroundColor Green }
    else { Write-Host ("  [WARN] {0}{1}" -f $name, $(if ($hint) { " -> $hint" })) -ForegroundColor Yellow; $script:warn++ }
  } catch {
    Write-Host ("  [FAIL] {0}: {1}{2}" -f $name, $_.Exception.Message, $(if ($hint) { " -> $hint" })) -ForegroundColor Red
    $script:fail++
  }
}

Write-Host "== wifipilot 环境自检 ==" -ForegroundColor Cyan

Write-Host "`n[Go 命令行版]" -ForegroundColor Cyan
function Find-Go {
  $c = Get-Command go -ErrorAction SilentlyContinue
  if ($c) { return $c.Source }
  # 本机专用的绝对路径只作为兜底，优先环境变量 WIFIPILOT_GO_DIR（见 LOCAL_ENV.md）。
  foreach ($cand in @($env:WIFIPILOT_GO_DIR, 'D:\gosdk\go\bin')) {
    if (-not $cand) { continue }
    $exe = if ($cand -like '*go.exe') { $cand } else { Join-Path $cand 'go.exe' }
    if (Test-Path $exe) { return $exe }
  }
  return $null
}
Check 'go' {
  $g = Find-Go
  if (-not $g) { return '' }
  if ((Get-Command go -ErrorAction SilentlyContinue)) { $g } else { "$g（不在 PATH，本机按 LOCAL_ENV 用绝对路径）" }
} '按 LOCAL_ENV.md 把 Go bin 加进 PATH'
Check 'Go 版本' {
  $g = Find-Go
  if (-not $g) { throw 'go 不在 PATH 且 D:\gosdk\go\bin 也没有' }
  (& $g version) + $(if ($env:GOCACHE) { "（GOCACHE=$env:GOCACHE）" } else { '' })
} $null
Check 'git' { (Get-Command git -ErrorAction SilentlyContinue).Source } $null

Write-Host "`n[Tauri 桌面版]" -ForegroundColor Cyan
# 只在目录真的存在时才追加 PATH；本文件自称只读检查，不改系统与用户环境。
foreach ($dir in @((Join-Path $env:USERPROFILE '.cargo\bin'), (Join-Path $env:ProgramFiles 'Strawberry\c\bin'), 'C:\Strawberry\c\bin')) {
  if ((Test-Path $dir) -and ($env:PATH -notlike "*$dir*")) { $env:PATH = $dir + ';' + $env:PATH }
}
Check 'node' { (Get-Command node -ErrorAction SilentlyContinue).Source } '装 Node 22+'
Check 'pnpm' { (Get-Command pnpm -ErrorAction SilentlyContinue).Source } 'npm i -g pnpm 或 winget'
Check 'rustc' { (& rustc -V) } '按 rustup + rust-toolchain.toml 装 stable-x86_64-pc-windows-gnu'
Check 'cargo' { (Get-Command cargo -ErrorAction SilentlyContinue).Source } $null
Check 'gcc（gnu 链接器）' {
  $g = Get-Command gcc -ErrorAction SilentlyContinue
  if ($g) { (& $g.Source --version | Select-Object -First 1) } else { '' }
} 'gnu 工具链需要 gcc，本机在 C:\Strawberry\c\bin'
Check 'rust-toolchain 与已装工具链匹配' {
  $tcPath = Join-Path $PSScriptRoot '..\rust-toolchain.toml'
  if (-not (Test-Path $tcPath)) { throw "找不到 $tcPath" }
  $tc = Get-Content $tcPath -Raw
  if ($tc -notmatch 'channel\s*=\s*"([^"]+)"') { throw 'rust-toolchain.toml 没写 channel' }
  $want = $Matches[1]
  $installed = @(& rustup toolchain list 2>&1 | ForEach-Object { ($_ -split '\s+')[0] })
  # 以前这里两条分支都返回非空字符串，永远 PASS：等于没有这项检查。
  if (-not ($installed | Where-Object { $_ -eq $want -or $_ -like "$want-*" })) {
    throw "rust-toolchain.toml 固定 $want，但已装工具链只有：$($installed -join ', ')"
  }
  "固定 $want（已装）"
} 'rustup toolchain install 对应 channel'

Write-Host "`n[运行前置]" -ForegroundColor Cyan
Check 'WebView2 Runtime' {
  $paths = @(
    'HKLM:\SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}',
    'HKLM:\SOFTWARE\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}'
  )
  foreach ($p in $paths) {
    if (Test-Path $p) { $v = (Get-ItemProperty $p).pv; if ($v) { return $v } }
  }
  $c = Get-Command 'C:\Program Files (x86)\Microsoft\EdgeWebView\Application\msedgewebview2.exe' -ErrorAction SilentlyContinue
  if ($c) { return '已安装（exe 存在）' }
  throw '未找到 WebView2 Runtime（Win11 一般自带；缺失时装 Evergreen Runtime）'
} $null

Write-Host "`n[打包/发版]" -ForegroundColor Cyan
Check '自动更新私钥' {
  if ($env:TAURI_SIGNING_PRIVATE_KEY) { '环境变量已设置' }
  elseif (Test-Path (Join-Path $env:USERPROFILE '.tauri\wifipilot.key')) { '文件 %USERPROFILE%\.tauri\wifipilot.key' }
  else { '' }
} '缺私钥时 build-installer.ps1 需加 -NoSign（产物不能用于自动更新）'
Check '签名证书指纹（可选）' { if ($env:WIFIPILOT_SIGN_THUMBPRINT) { '已设置' } else { '' } } '不设则安装包为 NotSigned，属正常'
Check 'gh CLI（发版用）' { (Get-Command gh -ErrorAction SilentlyContinue).Source } '可选'
Check '三处版本一致' {
  $conf = (Get-Content (Join-Path $PSScriptRoot '..\src-tauri\tauri.conf.json') -Raw | ConvertFrom-Json).version
  $cargo = (Select-String -Path (Join-Path $PSScriptRoot '..\src-tauri\Cargo.toml') -Pattern '^version\s*=\s*"([^"]+)"' | Select-Object -First 1).Matches[0].Groups[1].Value
  $pkg = (Get-Content (Join-Path $PSScriptRoot '..\package.json') -Raw | ConvertFrom-Json).version
  if ($conf -eq $cargo -and $conf -eq $pkg) { "全部 $conf" } else { throw "不一致：tauri=$conf Cargo=$cargo package=$pkg" }
} $null

Write-Host ''
if ($fail -gt 0) {
  Write-Host ("结果：FAIL（$fail 项失败，$warn 项警告）") -ForegroundColor Red
  exit 1
}
Write-Host ("结果：PASS（$warn 项警告）") -ForegroundColor Green
exit 0