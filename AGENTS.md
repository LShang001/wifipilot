# AGENTS.md — wifipilot

Windows 上「WiFi 没网时自动换到另一个可用 WiFi」的工具。仓库里有两套实现：

- `cmd/`、`internal/` — Go 命令行版：单文件产物、零外部依赖，托盘、设置窗口、WLAN 与截图全部用 `syscall` 直连 Win32。
- `desktop/` — 开发主线：Tauri 桌面版，Rust 策略内核与无线层，React + TypeScript + Tailwind 界面。新增功能与策略修复以此为准，Go 版仅保留兼容，不要求双写。

成熟度：原型。策略内核、CLI、托盘、桌面界面都已实现。真机上只跑通了「断网后自动切换」一条路径（2026-12-06 日志里两次切到备用 5G 网络并验证联网），回切与流量超限等场景仍未实测。

本机环境与工具配置（Go 路径、Rust 工具链、镜像源、启动命令）写在仓库根的 `LOCAL_ENV.md` 里。那份文档只在本机存在、不进版本控制，clone 下来的仓库没有它；本机执行命令前先读它（不存在则跳过，不要把本机绝对路径硬编码进通用命令），两边不一致时以 `LOCAL_ENV.md` 为准。

## 核心价值观：第一性原理

第一性原理是我们的核心价值观，请以它为准来思考。你不能总是假设我很清楚自己想要什么、该怎么得到。请保持审慎，从原始需求和问题出发——如果动机或目标不清晰，停下来和我讨论，不要替我补全假设；如果目标清晰、但路径不是最短的那条，直接告诉我，并给出更好的办法。

## 命令

### Go 命令行版

需要 Go 1.24 或更高。`go` 不在 PATH 时用绝对路径调用，并固定缓存目录，避免它去下载 toolchain：

```powershell
$env:GOFLAGS='-mod=mod'; $env:GOTOOLCHAIN='local'
go vet ./...
go test ./internal/... ./cmd/...
go build -o .\bin\wifipilot.exe ./cmd/wifipilot
```

`cmd/wifipilot/main.go` 的 `version` 是 `var version = "dev"`，靠 `-ldflags "-X main.version=X.Y.Z"` 注入，不要手改常量。
只读自测（不会改网络）：`.\bin\wifipilot.exe status`、`scan`、`probe`、`rank`、`once`（不带 `--apply`）、`capabilities`。

### Tauri 桌面版

需要 Node 22+、pnpm、Rust 1.80+、WebView2。

```powershell
cd desktop
pnpm install
pnpm tauri dev                     # 开发
pnpm tauri build --bundles nsis    # 打包（bundle.active=false，不带 --bundles 只编译 exe、不出安装包）
```

一键打包与环境自检：

```powershell
pwsh desktop\scripts\build-installer.ps1          # 补 PATH、读签名密钥、校验三处版本、出 NSIS 包并核对
pwsh desktop\scripts\build-installer.ps1 -NoSign  # 没配更新签名时（产物不能用于自动更新）
pwsh desktop\scripts\doctor.ps1                   # 只读自检：两套实现工具链、WebView2、签名密钥、版本一致性
```

部署到另一台 Windows：`pwsh desktop\scripts\deploy-remote.ps1 -Target <ssh 别名> [-Setup <安装包>]`，经 SSH 静默安装、写 `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` 自启，并用一次性计划任务在交互会话启动（核对属于目标用户的交互会话和同一进程存活，见 pit-015）。

Rust 侧单测与全目标检查（在 `desktop/src-tauri` 下执行，使 `desktop/rust-toolchain.toml` 的 gnu 工具链生效；在仓库根目录直接跑会落到默认 msvc）：

```powershell
cd desktop/src-tauri
cargo test --lib            # 全部离线单测通过、0 failed（live_* 真机测试默认 #[ignore] 跳过）
cargo check --all-targets   # 退出码 0、无编译错误
# 可选：真机只读冒烟测试（不改网络、不扫描，验证 WinRT + opcode 19 免位置链路，输出 WinRT/quality/current 三行结果）
cargo test --lib live_current_without_location -- --ignored --nocapture
```

前端检查（在 `desktop` 下执行）：`pnpm typecheck`（tsc 无错误退出 0）与 `pnpm build`（生产构建成功生成 `dist/`，chunk >500 kB 警告为既有现象）。

只要 exe 不要安装包、直接替换运行中的桌面版时（在 `desktop` 下先 `pnpm build`，再到 `desktop/src-tauri` 下）：

```powershell
cargo build --release --features custom-protocol   # 必须带 custom-protocol，否则界面连 devUrl(localhost:1420)，见 pit-023
```

只跑 `cargo build` / `cargo build --release` 不走安装器、不跑 `beforeBuildCommand`，也不带 `custom-protocol`（`Cargo.toml` 显式定义该 feature）。替换正在运行的桌面版无需安装器：备份原 exe 后停旧进程、覆盖 `wifipilot-desktop.exe` 与同目录 `WebView2Loader.dll`（路径在 `HKCU\...\Run` 的 `WiFiPilot` 自启项里），在用户交互会话（确认与 `explorer.exe` 同一 `SessionId`）直接 `Start-Process` 启动，不建计划任务。

打包签名：`desktop/scripts/sign-windows.ps1`，由 `WIFIPILOT_SIGN_THUMBPRINT` 等环境变量驱动，不设指纹时跳过并照常打包。signCommand 的工作目录是 `desktop/src-tauri`，脚本路径要写成 `..\scripts\sign-windows.ps1`。在 PowerShell 7 的环境里打包时，脚本会剔除 PSModulePath 里的 PowerShell 7 模块目录，否则 Windows PowerShell 5.1 加载不了 `Cert:` 驱动与 `Get-AuthenticodeSignature`。

更新签名：`tauri.conf.json` 的 `createUpdaterArtifacts` 让 Tauri 打包生成签名 `.sig`，需要 minisign 私钥。`latest.json` 由 `.github/workflows/release.yml` 中的 `tauri-action` 生成；本机 `build-installer.ps1` 会核对安装包和签名文件是否生成。打包脚本从环境变量 `TAURI_SIGNING_PRIVATE_KEY` 与 `TAURI_SIGNING_PRIVATE_KEY_PASSWORD` 读（本机路径见 `LOCAL_ENV.md`，CI 走同名 Secret；`desktop/scripts/build-installer.ps1` 会自动从 `~/.tauri/wifipilot.key(.password)` 读入）。两个变量没设且走裸 `pnpm tauri build` 时直接失败，不会产出一个装不上更新的安装包；只跑 `cargo build` 不受影响。

自动构建：`.github/workflows/ci.yml`（push/PR 跑两套实现的测试，另查三处版本一致、`cargo check --all-targets`、前端生产构建与 gofmt）与 `release.yml`（推 `v*` tag 出草稿 Release，传完回读产物清单核对）。runner 上用 MSVC 工具链（`RUSTUP_TOOLCHAIN` 覆盖 `rust-toolchain.toml` 的 gnu），发版前 `tauri.conf.json`、`Cargo.toml`、`package.json` 三处版本要一起改，tag 和 `tauri.conf.json` 不一致会失败。签名证书走三个 Secret（PFX base64、密码、指纹），可选 `WIFIPILOT_SIGN_TIMESTAMP_URL`；这些只在导入证书那一步可见，见 `release.yml` 顶部注释。

宣布完成前：跑完对应实现的三条命令，并确认 `git status` 里没有意外文件。

## 关键路径

| 路径 | 为什么必须知道 |
| --- | --- |
| `internal/wifi/wlan_windows.go` | WLAN 结构体偏移是实测值加双布局校验；改前先读 `parse_windows_test.go` |
| `cmd/wifipilot/main.go` | 全部命令、退出码、usage 与 `capabilities` 的唯一来源 |
| `internal/cliout/` | JSON 信封、退出码、字段投影（含点号路径）的唯一实现 |
| `internal/winui/` 与 `internal/configui/` | 设置窗口是自绘的（Canvas 加自定义控件类），布局在 `configui` 的 `layout()` |
| `internal/policy/` | 触发判定与回切逻辑，`policy_test.go` 是回归基准 |
| `internal/mcp/` | stdio 上的 MCP 服务；工具清单在 `main.go` 的 `mcpTools()`，写工具靠 `--allow-write` 暴露 |
| `desktop/src-tauri/src/policy/` | 主线策略内核；健康时只调 `Reader::read_current`（不扫描），确需换网/手动预览才走 `read()`；`tests.rs` 用模拟时钟、网卡和探测器钉住行为 |
| `desktop/src-tauri/src/wifi.rs` | wlanapi 手写 FFI；`scan()` 仍含位置敏感接口，`current()` 已改免位置链路；改当前连接、扫描或频段解析前必读并跑 `parse` 单测 |
| `desktop/src-tauri/src/winrt_wifi.rs` | 纯 FFI WinRT `GetConnectedSsid`（零新增 crate），`current()` 的 SSID 与配置名来源；排查「位置正在使用中」或改 SSID 读取前必读 |
| `desktop/src-tauri/src/traffic.rs` | 网卡字节计数（GetIfTable2），按接口 GUID 精确匹配 |
| `desktop/src-tauri/src/usage.rs` | 流量按网络、按日、按月累计，路由器口径与限额判定；日界由 `reset_minutes` 平移 |
| `desktop/src-tauri/src/state.rs` | 守护循环、事件广播与命令之间的接线 |
| `desktop/src-tauri/src/update.rs` | 自动更新线程：定时查 Release、验签、安装前落盘流量；公钥在 `tauri.conf.json` |
| `desktop/scripts/sign-windows.ps1` | 打包签名脚本，`tauri.conf.json` 的 `signCommand` 调用它 |
| `desktop/scripts/build-installer.ps1` | 本机一键打包入口：补 PATH、读签名密钥、校验三处版本、`--bundles nsis`、核对产物 |
| `desktop/scripts/doctor.ps1` | 只读环境自检（两套实现工具链、WebView2、签名密钥、版本一致性），FAIL 时退出码非零 |
| `desktop/scripts/deploy-remote.ps1` | SSH 部署到另一台 Windows：静默安装、写 Run 自启、交互会话启动，回读 KEY=VALUE 核对 |
| `.github/workflows/` | `ci.yml` 跑测试，`release.yml` 推 tag 出草稿 Release；改版本号要三处同步 |

## 原则

1. **Go 版零外部依赖** — 只用标准库与 `syscall`；需要新能力时先确认 Win32 直接做不到。Rust 版只引 Tauri（含官方插件 notification / autostart / updater）、tokio、reqwest、serde、chrono、png。
2. **只读优先** — 未获用户批准，不运行会改变网络或系统状态的命令（`once --apply`、`switch`、`autostart enable|disable`、`run`、`tray`）。
3. **信任面** — 不做遥测、不读取或传输 WiFi 密码、不删除 MOTW；设置窗口不监听任何端口。自动更新只从本仓库 Release 拉签名包（公钥编在 `tauri.conf.json`，验不过不装），不做别的联网。
4. **改后必验** — 改代码后跑 `vet`/`test`（或 `cargo test --lib` + `cargo check --all-targets`）和前端 `pnpm typecheck` + `pnpm build`；改界面后截图确认（未获准重启或新起 GUI 进程时如实标注截图未跑）。
5. **健康静默与免位置** — 网络正常时后台巡检只读当前连接（WinRT `GetConnectedSsid` + opcode 19）并探测连通性，不调 `WlanScan`、`WlanGetAvailableNetworkList`、`WlanGetNetworkBssList`、`WlanQueryInterface(opcode=7)`。完整扫描只发生在断连恢复、触发切换、验证失败重选、开启回切且稳定期与冷却期都满足，或用户手动扫描/预览/进网络页时。WinRT 继续走手写 FFI，不为此新增 `windows` 等 crate。

## 边界

**绝不修改**：
- `bin/` — 构建产物
- `tmpdebug/` — 历史调试残留，不提交、不引用

**修改前必须确认**：
- 改 WLAN 扫描/BSS 结构体偏移或解析 → 同步更新 Go 版 `parse_windows_test.go` 与 Rust 版 `wifi.rs`，并在真机跑 `scan` 验证
- 改 `current()`、周边扫描或守护巡检读取路径 → 确认健康巡检仍不碰位置敏感 WLAN API，并真机跑 `live_current_without_location` 冒烟测试
- 新增或改名命令、标志、退出码 → 同步 `capabilities`、usage 文本与 README
- 提交或推送 → 先取得用户同意

## 踩坑记录

- `[pit-001]` `go` 不在 PATH 且需要固定缓存目录 — 设置 `GOFLAGS` 与 `GOTOOLCHAIN` 两个环境变量
- `[pit-002]` 负常量不能直接转 `uintptr` 或 `uint32`（如 `GWL_ID=-12`）— 先赋给 `int32` 变量再转换
- `[pit-003]` 用 JS 模板字符串写 Go 源码会吞掉反斜杠、把 `\t` 变成制表符 — 用 `String.raw`，或写完跑 `gofmt -w`
- `[pit-004]` `configui` 的互斥锁不得跨 Win32 调用持有 — `CreateWindow` 会同步回调 `wndProc` 再取同一把锁
- `[pit-005]` 全局标志必须能放在子命令之前 — `--json status` 与 `status --json` 等价，由 `splitGlobals` 保证
- `[pit-006]` Go 的 map 取缺失键返回零值，Rust 会 panic — 移植时凡是用下标访问 map 的地方都要改成 `get`
- `[pit-007]` 探测器的 `block_on` 不能在另一个 tokio 运行时线程里调用 — 守护循环用阻塞的 `recv_timeout`，不用异步运行时
- `[pit-008]` MinGW 链接器导出 cdylib 时会撞上 `export ordinal too large` — 桌面端只留 `rlib`
- `[pit-009]` 前端快照每 10 秒刷新一次且 `snapshot.config` 每次都是新对象 — `useEffect([snapshot.config])` 会把正在编辑的草稿冲掉；改成 `useMemo(() => JSON.stringify(...))` 后按字符串比较，只在内容真变了时同步
- `[pit-010]` 含中文的 `.ps1` 必须存成 UTF-8 带 BOM — Windows PowerShell 5.1 没有 BOM 时按系统代码页解析，本机 GBK 碰巧能过，CI runner 的 CP1252 直接 `ParserError: MissingArrayIndexExpression`；用 `[IO.File]::WriteAllText($p, $t, [Text.UTF8Encoding]::new($true))` 重写
- `[pit-011]` 命令行版的 `version` 曾是写死的常量，Release 产物叫 v0.3.0 但 `wifipilot version` 报 0.2.0 — 改成 `var version = "dev"` 由 `-ldflags -X` 注入，工作流构建后立刻核对与 tag 一致
- `[pit-012]` 本机 gnu 工具链编出的桌面版动态依赖 `WebView2Loader.dll`（MSVC 是静态链接，CI 产物没这问题）— 从 pwsh 启动能跑是因为环境能解析到它，用 WMI 或开机自启启动时找不到 DLL 就静默退出、无崩溃事件、日志一行不写；本机验证要把 `target\release\WebView2Loader.dll` 一起放到 exe 旁边
- `[pit-013]` 桌面版日志默认路径与安装目录撞车 — 日志写 `%LocalAppData%\wifipilot\logs`，NSIS 把程序装到 `%LocalAppData%\WiFiPilot`，Windows 路径不分大小写，日志直接落进安装目录、卸载时会被连带删掉；0.3.2 起日志改到 `%AppData%\wifipilot\logs`，启动时 `config::migrate_legacy_log()` 搬一次旧日志。改任何 `%LocalAppData%` 下的默认路径前先核对安装目录
- `[pit-014]` `bundle.active=false` 时裸 `pnpm tauri build` 只编译 exe、不出安装包（exit 0，容易误判成功）— 必须 `--bundles nsis`；本机用 `desktop/scripts/build-installer.ps1` 固定这个参数
- `[pit-015]` 远程启动桌面程序若用 SSH 或非交互进程，进程会落在 Session 0（不可见、托盘不出）或直接被回收 — 用一次性计划任务 + `New-ScheduledTaskPrincipal -LogonType Interactive`（`Register-ScheduledTask` **没有** `-LogonType` 参数，写了报「找不到与参数名称匹配」），启动后回读实际交互 SessionId 与同一 PID 存活才算真启动（会话编号可大于 1）
- `[pit-016]` 桌面版日志文件启动后为 0 字节是正常的 — `logx.rs` 只在策略事件时写入；验收运行态看同一进程存活、交互会话编号和工作集，不要拿日志为空当启动失败
- `[pit-017]` 流量统计的采样基线（`Usage.last`）不能落盘 — 网卡计数器是「开机以来」的累计值，跨进程重启后旧基线既不知道中间用过哪个网络、也可能因系统重启而回绕；落盘的后果是把开机以来全部流量都记到重启后连的第一个网络上。它在 `usage.rs` 里标了 `#[serde(skip)]`，重启后第一次采样只记基线（`restarted_process_records_a_new_baseline` 钉住）
- `[pit-018]` 两套实现的默认数据路径要对齐，且不能落在 `%LocalAppData%\wifipilot` — 日志统一 `%AppData%\wifipilot\logs`，流量统一 `%LocalAppData%\wifipilot-data\traffic.json`（机器相关数据不进漫游目录）；命令行的旧日志与旧的 `traffic.json` 都在首次启动时搬一次。改默认路径先看 pit-013
- `[pit-019]` 「自动更新查不到新版」先查 Release 是否已 Publish — `release.yml` 刻意出**草稿** Release（验过再发），而 updater 的 endpoint 是 `releases/latest/download/latest.json`，草稿不参与 `latest`；只有点过 Publish 之后自动更新才拉得到。桌面版是后端驱动 updater（`update.rs` 直接 `updater_builder()`），不经过前端 IPC，所以 `capabilities` 里**不需要** `updater:*` 权限；别再按「前端调 updater」的思路去加权限
- `[pit-020]` 自动更新默认即装（`auto_update_window` 默认 `00:00-00:00` 表示不限）— 真正的保护不是固定时间窗，而是「正在切网/验证中推迟十分钟」（`Shared::switch_in_progress` + `Controller::has_pending`）、连续失败熔断和安装前落盘流量；时间窗只在用户自己指定时才生效
- `[pit-021]` 自动更新拉到的安装包地址必须是 `releases/download`，不能是 `api.github.com/.../assets/<id>` — tauri-action 在**草稿**阶段生成 latest.json 时拿不到 `browser_download_url`，会把 url 写成 API 资产端点，那个地址返回 `application/json`，客户端下载后一定验签失败；`release.yml` 现在会把 url 改写成 `https://github.com/<owner>/<repo>/releases/download/<tag>/WiFiPilot_<ver>_x64-setup.exe` 并用 `gh release upload --clobber` 覆盖，最后回读校验。注意 `releases/latest/download/latest.json` 有 CDN 缓存（本次实测约 5~10 分钟），改完立刻验证会看到旧内容，属正常
- `[pit-022]` Win11 24H2 起「位置正在使用中: WiFiPilot」托盘卡片由 4 个 WLAN API 触发：`WlanScan`、`WlanGetAvailableNetworkList`、`WlanGetNetworkBssList`、`WlanQueryInterface(opcode=7 current_connection)`（不是只有定位 API；托盘状态在内存中，不写入 `ConsentStore` 注册表和 WPN 通知库）。即使只用 `current_connection(7)` 查当前 SSID 也会触发；调用频率高（守护 tick 每次 `scan()`+`current()` 重复拉 BSSID，叠加前端 `snapshot()` 再调 `current()`）会让卡片反复弹出。免位置替代：`current()` 用 WinRT `GetConnectionProfiles` 按网卡 `NetworkAdapterId` 过滤 + `IsWlanConnectionProfile` + `GetConnectedSsid()` 非空取 SSID（已保存未连接的 profile 返回空串，不要只取第一个非空 `ProfileName`；combase.dll 同时导出 Ro* 与 HSTRING 函数，无需 ole32）+ `WlanQueryInterface(opcode=19 realtime_connection_quality)` 取信号/速率/频段（`WLAN_RATE_SET` 是 4+252=256B，链路项步长 **272B**、`linksInfo` 偏移 24；`ulChannelCenterFrequencyMhz` 字段名虽写 Mhz、文档文字写 kHz，**真机实测值是 MHz** 如 5805，解析按 `<100000` 视为 MHz×1000 兼容）。兜底 `netsh wlan show interfaces` 由系统 `netsh.exe` 执行，位置记录落在 `netsh.exe` 而非 WiFiPilot 进程
- `[pit-023]` 直接 `cargo build --release` 不带 `--features custom-protocol` 编出的 exe 内嵌前端为空、运行时去读 `devUrl`（`http://localhost:1420`）— 桌面版照常启动、托盘与后台守护正常，但主窗口白屏报「localhost 拒绝连接 `ERR_CONNECTION_REFUSED`」，编译与 `cargo check` 全部绿灯（2026-12-29 实测踩中）。`Cargo.toml` 的 `custom-protocol = ["tauri/custom-protocol"]` 注释已写明：`pnpm tauri build` 会自动带上，裸 cargo 必须手动加 `--features custom-protocol` 并先跑 `pnpm build`；验收这类 exe 必须实际看窗口截图，不能只看进程存活和 `Responding=True`
