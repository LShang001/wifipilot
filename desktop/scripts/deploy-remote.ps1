# 把桌面包部署到另一台 Windows 机器。
#
# 流程：SSH 传输安装包 -> NSIS 静默安装 -> 校验落地 -> 写开机自启 -> 在已登录的
# 交互会话里启动（ssh 会话是 Session 0，GUI 直接跑不可见）-> 回读验证。
#
# 用法（在仓库根或任意目录）：
#   pwsh -File desktop\scripts\deploy-remote.ps1 -Target magicbook-wg
#   pwsh -File desktop\scripts\deploy-remote.ps1 -Target magicbook-wg -Setup path\to\WiFiPilot_x.y.z_x64-setup.exe
#   pwsh -File desktop\scripts\deploy-remote.ps1 -Target magicbook-wg -NoLaunch -NoAutostart
#
# -Target 是 ~/.ssh/config 里的别名，需已配置免密登录。远端假设登录用户就是装要用的用户。

[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [string]$Target,

    # 不指定时自动取 desktop/src-tauri/target/release/bundle/nsis 下最新的 *-setup.exe
    [string]$Setup,

    # 不写 HKCU 的 Run 键（默认写，等价于应用里「开机自动运行」开关）
    [switch]$NoAutostart,

    # 不在已登录会话里拉起（默认拉起）
    [switch]$NoLaunch,

    # 已经装好、只补自启和启动（调启动逻辑时用，跳过下载与静默安装）
    [switch]$SkipInstall
)

$ErrorActionPreference = 'Stop'

function Fail([string]$msg) {
    Write-Host "[deploy] 失败：$msg" -ForegroundColor Red
    exit 1
}

# ---------- 1. 找安装包 ----------
$expectedVersion = ''
$SetupHash = ''
if (-not $SkipInstall) {
    if (-not $Setup) {
        $nsisDir = Join-Path $PSScriptRoot '..\src-tauri\target\release\bundle\nsis'
        $Setup = Get-ChildItem $nsisDir -Filter '*_x64-setup.exe' -ErrorAction SilentlyContinue |
            Sort-Object LastWriteTime -Descending | Select-Object -First 1 -ExpandProperty FullName
        if (-not $Setup) { Fail "没找到安装包，先跑 desktop\scripts\build-installer.ps1" }
    }
    if (-not (Test-Path $Setup -PathType Leaf)) { Fail "安装包不存在：$Setup" }
    $Setup = (Resolve-Path $Setup).Path
    $SetupName = Split-Path $Setup -Leaf
    if ($SetupName -notmatch '^WiFiPilot_(?<version>\d+\.\d+\.\d+)_x64-setup\.exe$') { Fail "无法从安装包名称读取目标版本：$SetupName" }
    $expectedVersion = $Matches['version']
    $SetupHash = (Get-FileHash $Setup -Algorithm SHA256).Hash
    Write-Host "[deploy] 安装包 $SetupName（SHA256=$($SetupHash.Substring(0,16))...）"
} else {
    $SetupName = '已安装的桌面版'
}

# ---------- 2. 连通性 ----------
Write-Host "[deploy] 检查 SSH：$Target"
$probe = ssh -o ConnectTimeout=10 -o BatchMode=yes $Target 'powershell -NoProfile -Command "$env:COMPUTERNAME"' 2>&1
if ($LASTEXITCODE -ne 0) { Fail "SSH 不通：$probe" }
$remoteHost = ($probe | Select-Object -Last 1).Trim()
Write-Host "[deploy] 远端主机 $remoteHost"

# ---------- 3. 传包 ----------
# 远端临时目录动态取，避免把用户名写死
$remoteTemp = (ssh $Target 'powershell -NoProfile -Command "$env:TEMP"' 2>$null | Select-Object -Last 1)
if ($LASTEXITCODE -ne 0 -or -not $remoteTemp) { Fail '无法读取远端临时目录' }
$remoteTemp = $remoteTemp.Trim() -replace '\\', '/'
$remoteSetup = "$remoteTemp/$SetupName"
# 内插进单引号字符串前先转义单引号，否则路径里的 ' 会把远端脚本截断。
$remoteSetupQuoted = $remoteSetup.Replace("'", "''")
if (-not $SkipInstall) {
    Write-Host "[deploy] 上传到 $remoteSetup"
    scp -q $Setup "${Target}:$remoteSetup" 2>&1 | Out-Null
    if ($LASTEXITCODE -ne 0) { Fail "scp 失败" }
}

# ---------- 4. 远端执行脚本 ----------
$launch = -not $NoLaunch
$autostart = -not $NoAutostart
$skipInstall = [bool]$SkipInstall
$remoteScript = @"
`$ErrorActionPreference = 'Stop'
`$setup = '$remoteSetupQuoted'
`$exe = Join-Path `$env:LOCALAPPDATA 'WiFiPilot\wifipilot-desktop.exe'
function K([string]`$k, `$v) { '{0}={1}' -f `$k, `$v }

'INSTALL_BEGIN'
if ('$skipInstall' -eq 'True') {
    K 'INSTALL_EXIT' 'skipped'
} else {
    # 传过去的包必须和本地那份逐字节一致：scp 中途断了也可能留下一个截断的文件。
    K 'SETUP_SHA256' $(if (Test-Path `$setup) { (Get-FileHash `$setup -Algorithm SHA256).Hash } else { '' })
    # 先停掉正在运行的旧实例：安装器覆盖被占用的 exe 会失败，
    # 验收时也会数到两个进程。
    Get-Process -Name 'wifipilot-desktop' -ErrorAction SilentlyContinue |
        Where-Object { `$_.Path -eq `$exe } |
        Stop-Process -Force -ErrorAction SilentlyContinue
    Start-Sleep -Seconds 2
    `$p = Start-Process -FilePath `$setup -ArgumentList '/S' -PassThru -Wait
    K 'INSTALL_EXIT' `$p.ExitCode
    if (`$p.ExitCode -ne 0) { exit 1 }
}

for (`$i = 0; `$i -lt 60 -and -not (Test-Path `$exe); `$i++) { Start-Sleep -Seconds 1 }
K 'EXE_EXISTS' (Test-Path `$exe)
if (Test-Path `$exe) {
    `$vi = (Get-Item `$exe).VersionInfo
    K 'EXE_VERSION' `$vi.FileVersion
    K 'EXE_SIZE' (Get-Item `$exe).Length
}
`$un = Get-ItemProperty 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\*' -ErrorAction SilentlyContinue |
    Where-Object { `$_.DisplayName -like '*WiFiPilot*' } | Select-Object -First 1
K 'UNINSTALL_NAME' `$un.DisplayName
K 'UNINSTALL_VERSION' `$un.DisplayVersion
if ('$skipInstall' -ne 'True' -and `$un.DisplayVersion -ne '$expectedVersion') { exit 1 }

`$runKey = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run'
if ('$autostart' -eq 'True' -and (Test-Path `$exe)) {
    New-ItemProperty -Path `$runKey -Name 'WiFiPilot' -Value ('"' + `$exe + '"') -PropertyType String -Force | Out-Null
}
K 'AUTOSTART_OK' ((Get-ItemProperty `$runKey -ErrorAction SilentlyContinue).WiFiPilot -eq ('"' + `$exe + '"'))

if ('$launch' -eq 'True' -and (Test-Path `$exe)) {
    # 任务名带随机后缀：并发部署或上一次中断残留的任务不会互相覆盖。
    `$task = 'WiFiPilotLaunchOnce-' + [guid]::NewGuid().ToString('N').Substring(0, 8)
    `$method = 'none'
    try {
        `$a = New-ScheduledTaskAction -Execute `$exe
        `$t = New-ScheduledTaskTrigger -Once -At (Get-Date).AddMinutes(2)
        # 注意：Register-ScheduledTask 没有 -LogonType 参数，登录类型属于 Principal
        `$principal = New-ScheduledTaskPrincipal -UserId (`$env:USERNAME) -LogonType Interactive -RunLevel Limited
        Register-ScheduledTask -TaskName `$task -Action `$a -Trigger `$t -Principal `$principal -Force -ErrorAction Stop | Out-Null
        Start-ScheduledTask -TaskName `$task -ErrorAction Stop
        `$method = 'schtask'
    } catch {
        K 'LAUNCH_ERROR' (`$_.Exception.Message -replace '[\r\n]+', ' ')
    }
    Start-Sleep -Seconds 10
    # 只有注册成功才注销，且要等任务真的起来之后再注销（删定义可能连带影响正在跑的实例）。
    if (`$method -eq 'schtask') {
        Unregister-ScheduledTask -TaskName `$task -Confirm:`$false -ErrorAction SilentlyContinue
    }
    `$proc = @(Get-Process -Name 'wifipilot-desktop' -ErrorAction SilentlyContinue | Where-Object { `$_.Path -eq `$exe -and `$_.SessionId -gt 0 })
    K 'LAUNCH_METHOD' `$method
    K 'PROC_COUNT' `$proc.Count
    if (`$proc.Count -eq 1) {
        K 'PROC_SESSION' `$proc[0].SessionId
        K 'PROC_ID' `$proc[0].Id
        `$started = `$proc[0].StartTime
        Start-Sleep -Seconds 5
        `$same = Get-Process -Id `$proc[0].Id -ErrorAction SilentlyContinue
        K 'PROC_STABLE' (`$null -ne `$same -and `$same.StartTime -eq `$started)
    }
}

`$log = Join-Path `$env:APPDATA 'wifipilot\logs\wifipilot.jsonl'
K 'LOG_EXISTS' (Test-Path `$log)
if (Test-Path `$log) {
    K 'LOG_SIZE' (Get-Item `$log).Length
    K 'LOG_MTIME' (Get-Item `$log).LastWriteTime.ToString('yyyy-MM-dd HH:mm:ss')
}
K 'WEBVIEW2' ((Get-ItemProperty 'HKLM:\SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}' -ErrorAction SilentlyContinue).pv)
'INSTALL_END'
"@

$localScript = Join-Path $env:TEMP ("wifipilot-remote-deploy-{0}.ps1" -f [guid]::NewGuid().ToString('N'))
[IO.File]::WriteAllText($localScript, $remoteScript, [Text.UTF8Encoding]::new($true))
$remoteScriptName = Split-Path $localScript -Leaf
$remoteScriptPath = "$remoteTemp/$remoteScriptName"
scp -q $localScript "${Target}:$remoteScriptPath" 2>&1 | Out-Null
if ($LASTEXITCODE -ne 0) { Fail "上传远端脚本失败" }

Write-Host "[deploy] 开始安装并启动"
$out = ssh $Target "powershell -NoProfile -ExecutionPolicy Bypass -File `"$remoteScriptPath`"" 2>&1
$remoteExit = $LASTEXITCODE
$out | ForEach-Object { Write-Host "  $_" }

$cleanup = @($remoteScriptPath)
if (-not $SkipInstall) { $cleanup += $remoteSetup }
$quotedCleanup = ($cleanup | ForEach-Object { "'" + $_.Replace("'", "''") + "'" }) -join ','
ssh $Target "powershell -NoProfile -Command `"Remove-Item -LiteralPath $quotedCleanup -ErrorAction SilentlyContinue`"" 2>&1 | Out-Null
Remove-Item $localScript -ErrorAction SilentlyContinue

# ---------- 5. 判定 ----------
$fields = @{}
foreach ($line in $out) {
    if ($line -match '^([A-Z0-9_]+)=(.*)$') { $fields[$matches[1]] = $matches[2].Trim() }
}

if ($remoteExit -ne 0 -or $out -notcontains 'INSTALL_END') { Fail "远端执行未完成，退出码 $remoteExit，安装器退出码 $($fields['INSTALL_EXIT'])" }
if ($fields['EXE_EXISTS'] -ne 'True') { Fail '程序未落地' }
if (-not $SkipInstall) {
    if ($fields['INSTALL_EXIT'] -ne '0') { Fail "安装器退出码 $($fields['INSTALL_EXIT'])" }
    # scp 中途断了也可能留下一个截断的文件，装之前必须核对哈希。
    if ($SetupHash -and $fields['SETUP_SHA256'] -ne $SetupHash) {
        Fail "远端安装包哈希不一致：本地 $SetupHash，远端 $($fields['SETUP_SHA256'])"
    }
    if ($fields['UNINSTALL_VERSION'] -ne $expectedVersion) { Fail "目标版本 $expectedVersion，远端版本 $($fields['UNINSTALL_VERSION'])" }
    $actualVersion = $null
    if (-not [version]::TryParse($fields['EXE_VERSION'], [ref]$actualVersion) -or
        $actualVersion.Build -lt 0 -or $actualVersion.ToString(3) -ne $expectedVersion) {
        Fail "目标版本 $expectedVersion，exe 版本 $($fields['EXE_VERSION'])"
    }
}
if ($autostart -and $fields['AUTOSTART_OK'] -ne 'True') { Fail '开机自启未指向已安装程序' }
if ($launch) {
    if ($fields['LAUNCH_METHOD'] -ne 'schtask' -or $fields['PROC_COUNT'] -ne '1' -or
        [int]$fields['PROC_SESSION'] -le 0 -or $fields['PROC_STABLE'] -ne 'True') {
        Fail "程序未在交互会话稳定运行：$($fields['LAUNCH_ERROR'])"
    }
    Write-Host "[deploy] 进程 $($fields['PROC_ID']) 在交互会话 $($fields['PROC_SESSION']) 持续运行"
}
Write-Host "[deploy] 完成：$remoteHost，版本 $($fields['UNINSTALL_VERSION'])" -ForegroundColor Green