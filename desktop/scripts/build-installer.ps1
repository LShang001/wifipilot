#requires -Version 5.1
<#
.SYNOPSIS
  一键打包 wifipilot：桌面版 NSIS 安装包（含自动更新签名），可同时编 Go 命令行版。

.DESCRIPTION
  工具链按本机 LOCAL_ENV.md 的约定自动补 PATH（~/.cargo/bin、C:\Strawberry\c\bin）。
  签名密钥优先用环境变量；未设置时自动从 ~/.tauri/wifipilot.key(.password) 读取。
  未配置签名时用 -NoSign 显式跳过（这样产出的包不能用于自动更新）。

.EXAMPLE
  pwsh desktop\scripts\build-installer.ps1
.EXAMPLE
  pwsh desktop\scripts\build-installer.ps1 -NoSign
.EXAMPLE
  pwsh desktop\scripts\build-installer.ps1 -GoCli
#>
param(
  [string[]]$Bundles = @('nsis'),
  [switch]$NoSign,
  [switch]$GoCli,
  [string]$Version = ''
)
$ErrorActionPreference = 'Stop'

function Step($m) { Write-Host "`n==> $m" -ForegroundColor Cyan }
function OK($m) { Write-Host "  [ok]   $m" -ForegroundColor Green }
function Warn($m) { Write-Host "  [warn] $m" -ForegroundColor Yellow }
function Fail($m) { Write-Host "  [FAIL] $m" -ForegroundColor Red; exit 1 }

$repo = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
$tauriConf = Join-Path $repo 'desktop\src-tauri\tauri.conf.json'
$cargoToml = Join-Path $repo 'desktop\src-tauri\Cargo.toml'
$pkgJson = Join-Path $repo 'desktop\package.json'
if (-not (Test-Path $tauriConf)) { Fail "不在仓库布局内：$repo" }

# ---------- 1. 工具链与 PATH ----------
Step '工具链'
$extra = @()
if (Test-Path (Join-Path $env:USERPROFILE '.cargo\bin')) { $extra += (Join-Path $env:USERPROFILE '.cargo\bin') }
if (Test-Path 'C:\Strawberry\c\bin') { $extra += 'C:\Strawberry\c\bin' }
if ($extra.Count) { $env:PATH = ($extra -join ';') + ';' + $env:PATH }

foreach ($tool in 'node', 'pnpm', 'rustc', 'cargo') {
  $c = Get-Command $tool -ErrorAction SilentlyContinue
  if (-not $c) { Fail "找不到 $tool：按 LOCAL_ENV.md 补齐 PATH（Node/pnpm/Rust）后重试" }
  OK ("{0}  {1}" -f $tool, $c.Source)
}
$gcc = Get-Command gcc -ErrorAction SilentlyContinue
if (-not $gcc) {
  $cand = 'C:\Strawberry\c\bin\gcc.exe'
  if (Test-Path $cand) { $gcc = Get-Item $cand } else { Fail '找不到 gcc：gnu 工具链需要 C:\Strawberry\c\bin\gcc.exe（或系统 PATH 里的 gcc）' }
}
OK ("gcc    {0}" -f $gcc.Source)

# ---------- 2. 三处版本一致性 ----------
Step '版本一致性'
$confV = (Get-Content $tauriConf -Raw | ConvertFrom-Json).version
$cargoV = (Select-String -Path $cargoToml -Pattern '^version\s*=\s*"([^"]+)"' | Select-Object -First 1).Matches[0].Groups[1].Value
$pkgV = (Get-Content $pkgJson -Raw | ConvertFrom-Json).version
OK "tauri.conf.json=$confV  Cargo.toml=$cargoV  package.json=$pkgV"
$ver = if ($Version) { $Version } else { $confV }
if ($confV -ne $cargoV -or $confV -ne $pkgV) {
  Fail '三处版本不一致：请同步 tauri.conf.json、Cargo.toml 和 package.json'
}
if ($ver -ne $confV) { Fail "-Version $ver 与桌面包版本 $confV 不一致" }
Write-Host "  本次产物版本：$ver" -ForegroundColor Cyan

# ---------- 3. 更新签名 ----------
Step '自动更新签名'
if (-not $NoSign) {
  if (-not $env:TAURI_SIGNING_PRIVATE_KEY) {
    $keyFile = Join-Path $env:USERPROFILE '.tauri\wifipilot.key'
    if (Test-Path $keyFile) { $env:TAURI_SIGNING_PRIVATE_KEY = (Get-Content $keyFile -Raw).Trim() }
  }
  if (-not $env:TAURI_SIGNING_PRIVATE_KEY_PASSWORD) {
    $pwFile = Join-Path $env:USERPROFILE '.tauri\wifipilot.key.password'
    if (Test-Path $pwFile) { $env:TAURI_SIGNING_PRIVATE_KEY_PASSWORD = (Get-Content $pwFile -Raw).Trim() }
  }
  if (-not $env:TAURI_SIGNING_PRIVATE_KEY) {
    Fail '缺少 TAURI_SIGNING_PRIVATE_KEY：设置环境变量，或把私钥放到 %USERPROFILE%\.tauri\wifipilot.key；只做本地试包请加 -NoSign'
  }
  OK '签名密钥已就绪（不打印内容）'
} else {
  Warn '-NoSign：跳过自动更新签名，产物不能用于自动更新'
}

# ---------- 4. 构建桌面版 ----------
Step ("构建桌面版（--bundles " + ($Bundles -join ',') + "）")
Push-Location (Join-Path $repo 'desktop')
try {
  $buildArgs = @('tauri', 'build', '--bundles', ($Bundles -join ','))
  $override = $null
  if ($NoSign) {
    $override = Join-Path ([IO.Path]::GetTempPath()) ("wifipilot-build-{0}.json" -f [guid]::NewGuid())
    [IO.File]::WriteAllText($override, '{"bundle":{"createUpdaterArtifacts":false}}')
    $buildArgs += @('--config', $override)
  }
  $buildStarted = [DateTime]::UtcNow
  & pnpm @buildArgs
  if ($LASTEXITCODE -ne 0) { Fail "pnpm tauri build 失败（exit $LASTEXITCODE）" }
} finally {
  if ($override) { Remove-Item -LiteralPath $override -ErrorAction SilentlyContinue }
  Pop-Location
}
OK '桌面版构建完成'

# ---------- 5. Go 命令行版（可选） ----------
if ($GoCli) {
  Step '构建 Go 命令行版'
  $go = (Get-Command go -ErrorAction SilentlyContinue).Source
  if (-not $go) { if (Test-Path 'D:\gosdk\go\bin\go.exe') { $go = 'D:\gosdk\go\bin\go.exe' } else { Fail '找不到 go' } }
  $env:GOFLAGS = '-mod=mod'
  $env:GOTOOLCHAIN = 'local'
  Push-Location $repo
  try {
    & $go build -trimpath -ldflags "-s -w -X main.version=$ver" -o (Join-Path $repo 'bin\wifipilot.exe') ./cmd/wifipilot
    if ($LASTEXITCODE -ne 0) { Fail "go build 失败（exit $LASTEXITCODE）" }
  } finally { Pop-Location }
  OK "bin\wifipilot.exe（版本 $ver）"
}

# ---------- 6. 产物核对 ----------
Step '产物'
$bundleDir = Join-Path $repo 'desktop\src-tauri\target\release\bundle'
$found = @()
foreach ($b in $Bundles) {
  $dir = Join-Path $bundleDir $b
  $packages = @(Get-ChildItem -LiteralPath $dir -File -ErrorAction SilentlyContinue | Where-Object {
    $_.Extension -in '.exe', '.msi' -and $_.Name.Contains("_${ver}_") -and $_.LastWriteTimeUtc -ge $buildStarted
  })
  if (-not $packages) { Fail "本次构建未生成 $b $ver 安装包：$dir" }
  foreach ($package in $packages) {
    if ($NoSign) {
      $unsignedDir = Join-Path $bundleDir 'local-unsigned'
      New-Item -ItemType Directory -Path $unsignedDir -Force | Out-Null
      $unsignedPath = Join-Path $unsignedDir ($package.BaseName + '-no-update-signature' + $package.Extension)
      Move-Item -LiteralPath $package.FullName -Destination $unsignedPath -Force
      $found += Get-Item -LiteralPath $unsignedPath
    } else {
      $found += $package
      $signature = Get-Item -LiteralPath ($package.FullName + '.sig') -ErrorAction SilentlyContinue
      if (-not $signature -or $signature.LastWriteTimeUtc -lt $buildStarted) { Fail "缺少本次构建的更新签名：$($package.Name)" }
      $found += $signature
    }
  }
}
if (-not $found) { Fail "没有找到安装包：检查 bundle.active 与 --bundles 参数（$bundleDir）" }
foreach ($f in $found) {
  $hash = (Get-FileHash $f.FullName -Algorithm SHA256).Hash
  $verInfo = if ($f.Extension -eq '.exe') { (Get-Item $f.FullName).VersionInfo.FileVersion } else { '' }
  Write-Host ("  {0}" -f $f.FullName)
  Write-Host ("    {0:N0} B  {1}" -f $f.Length, $hash)
  if ($verInfo) { Write-Host ("    FileVersion {0}" -f $verInfo) }
}

Write-Host "`n完成。" -ForegroundColor Green
Write-Host "本机验收：pwsh desktop\scripts\doctor.ps1；远端部署：pwsh desktop\scripts\deploy-remote.ps1 -Target magicbook-wg"