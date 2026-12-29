# wifipilot

Windows 上的 WiFi 断网自救工具：当前网络连不上外网时，自动切到另一个已保存的可用网络，切完还会验证一遍，没网就换下一个。

它解决的是一个具体麻烦。公共 WiFi 常常「连上了但没网」，要么卡在登录页，要么 DNS 被人劫持，要么信号满格却丢包。手动处理要断开、挑网络、等待、验证，几十秒过去了，人还得回来重连。wifipilot 把这件事做成后台常驻：盯着当前网络，不行就换，换完告诉你结果。

## 两套实现

| 目录 | 实现 | 形态 |
| --- | --- | --- |
| `cmd/`、`internal/` | Go 1.24，只用标准库与 `syscall` | 单文件命令行 + 托盘 + 自绘设置窗口 + stdio MCP 服务 |
| `desktop/` | Tauri 2（Rust）+ React + TypeScript + Tailwind | 桌面应用，策略内核与无线层用 Rust 重写 |

从 0.3.5 起，Rust/Tauri 桌面版是开发主线。Go 版保留为兼容工具，提供原有 CLI、托盘和 MCP 能力，不执行桌面版流量限额，也不包含新版的射频保护、重试间隔修正和快速复查。请只运行一个守护程序，避免两个控制器同时切网。下文策略和流量说明以桌面版为准。

## 怎么判断「没网」

不用 ping。ping 通不代表能上网：需要登录认证的公共 WiFi 会放行 ICMP，却把 HTTP 全部劫持到登录页。

- **校验状态码与正文**。每个探测端点都要对上预期的状态码和正文片段，被劫持返回登录页时判为「需要登录认证」，不算有网。
- **绑定 WiFi 网卡的源地址**。探测走无线网卡自己的 IPv4，VPN 或 TUN 网卡没法替 WiFi 回答。
- **不用代理、不跟重定向**。代理会让断网的链路看起来在线。
- **稳定时减少请求**。先并行探前两个端点。任一通过且达到健康延迟阈值时结束本轮，只有慢响应或失败时才补测其余端点。
- **自适应评估**。默认间隔 10 秒，连续 3 次健康后延长到至少 30 秒。Windows 报告 IPv4 网卡或地址变化时可提前评估。探测失败但尚未触发切换时，下一轮等待时间取基础间隔和 3 秒中的较小值，不含探测本身的耗时。关闭「自适应评估」后按基础间隔运行。

## 什么时候换网

三类触发：

- **连续断网**：当前网络连续 3 次探测判为断网。
- **间歇断网**：最近 20 次评估里累计 6 次失败，即使没有连续失败。
- **持续高延迟**：延迟超过 2500 毫秒的状态连续保持 120 秒。

硬失败（连续断网、完全没关联）不受软触发冷却限制。两次自动连接请求默认至少隔 15 秒，从发出请求时算起，包括被系统拒绝、验证失败改试其他网络、回切失败退回。间隔内保留验证状态，若目标恢复联网就不再重试。软触发另受 60 秒冷却限制。

手动关掉 Wi-Fi 后，桌面版默认取消待验证任务并暂停自动连接，重新开启后继续值守。旧配置升级也采用此默认值。需要无人值守时，可在「策略」同时启用「断线自动恢复」和「自动打开 Wi-Fi」（`auto_enable_radio`）。

切换之后先等系统关联和取得地址，再验证外网。验证通过事件记录从发出该次连接请求到确认联网的耗时，包含等待评估的时间，不等于整个断网时长。未取得地址或验证一直没有结论时按验证期限处理。失败会给目标加指数退避（30 秒起，翻倍到 30 分钟封顶），再尝试其它候选。回切要求现有网络连续健康达到设定时长，并对首选网络执行相同的候选过滤。

回切失败时，若仍连接原网络，只复查联网状态，不重复连接。否则重新检查原网络的限额、托管、禁用和退避等条件，仍合格时优先退回；不合格则记录原因，改试其它合格候选，没有候选就停止本轮切换。

## 候选怎么打分

总分 100 分左右：优先级 40、历史成功率 25、延迟 15、信号 10、频段 10；连续失败每次扣 12 分，最多扣 60。

默认排除手机热点和计费网络（按名称关键字识别）。托管列表留空时所有已保存网络都是候选；填了之后只有列表里的网络参与，优先级数值越小越优先。

## 流量统计与限额

桌面版「流量 → 最近网速」显示本机当前 Wi-Fi 连接最近 5、15 或 60 分钟的下载和上传速度。每次评估用网卡收发字节增量除以实际采样时长，均速按窗口内有效时长加权，峰值是最高的区间均速。包含局域网流量，不是宽带测速或 Wi-Fi 协商速率。历史只保存在内存，切换网络或网卡、清零统计、退出程序后重新采集。

随身 WiFi 和流量卡都有月限额或日限额，超了会限速或断网。wifipilot 读无线网卡的 64 位字节计数器（`GetIfTable2`），每次评估采一次并与上次相减，把增量记到当前关联的网络名下。

- 按网络、按日、按月分别累计，落盘到 `%LocalAppData%\wifipilot-data\traffic.json`。
- 第一次采样只记基线，不把开机以来的历史算进某个网络。
- 换网后这段时间的流量记到新网络上；网卡重置或系统重启导致计数归零时，当前读数整体算作增量。
- 可以给每个网络设月限额和日限额（GB，写 0 表示不限）。达到 80% 与 100% 各提醒一次，月或日任一超额的网络不会被自动选为候选。当前已连接的网络超额时继续值守并发出提醒，是否主动断开由用户决定。
- 日限额每天清零的时刻可以配置（`daily_reset_time`，默认 `00:00`），运营商的日租不一定从零点起算。

网卡只算得到这台电脑自己收发的流量，同一台路由器下其它设备用的部分看不到。要按整个路由器的额度管，在「流量 → 路由器口径」里把路由器后台的本月读数和今日读数各抄一次：有效口径 = 路由器读数 + 本机从录入时刻起的新增量，且不小于本机实测（抄小了不会让用量比实测还少）。限额判定和超额候选都按这个口径算。容量一律按十进制显示，1 GB = 1000 MB，与路由器和运营商后台的写法一致。

## 桌面版界面

- **概览**：当前网络、信号、频段、协商速率、探测延迟曲线、健康时间线、最近决策与候选、今日与本月流量。
- **网络**：附近网络列表、信号与频段、得分拆解、一键连接。
- **流量**：今日、本月、当前网络用量，月限额与日限额进度，按网络排行，最近 30 天柱状图，路由器口径录入。
- **事件**：切换、验证、回切与异常的时间线，可按类型过滤和搜索。
- **策略**：全部阈值、冷却、退避、回切、排除规则、托管网络与流量限额，改完立即生效。
- **探测**：端点列表、逐端点测试、失败原因（超时、域名解析失败、被劫持等）。
- **网络体检**：手动测无线链路、网关、DNS 和网站响应，按需对照代理路径、测试远端和上下行。
- **设置**：开机自启、通知、主题、软件更新、配置文件与日志位置、配置导入导出。

托盘图标按健康状态显示四态，右键菜单可以显示窗口、立即评估、退出。关闭窗口只是收起，进程继续在托盘里值守。

### 手动网络体检

选择「网络体检 → 开始体检」。体检与值守策略独立，切换页面后仍继续，取消时不写入历史。原有自动值守继续按配置工作。

- 快速体检会读取当前无线接口、附近接入点缓存和过去 24 小时断开事件（含主动断开），对网关发送 6 次 ICMP 请求。可选填一台私有 IPv4 设备，查看到它的路由类型和响应情况。
- 对百度、GitHub、Hugging Face、PyPI、npm 和 OpenAI API 做两轮系统解析与 HTTPS HEAD 请求。不清缓存，不带业务密钥。401、403 等只表示收到响应。默认路径使用环境变量和 Windows 静态代理设置，不执行 PAC。勾选「代理对照」会额外绕过应用代理请求相同站点，系统隧道仍可能生效。
- 「限量测速」单独勾选后访问 speed.cloudflare.com，测试正文最多下载 32 MiB、上传 8 MiB 零填充数据，协议开销和重传另计。与其他流量共用带宽，可能影响通话和流量限额。比较传输前、下载和上传期间的小请求延迟，短测不保证占满带宽。
- 每次完成后在 `%LocalAppData%/wifipilot-data/health/` 保存一份 JSON，含时间、Wi-Fi 名称和测量结果，不保存远端地址、代理地址或密码。界面展示最近 30 份，按同名网络和相同代理对照、测速选项比较。更早的文件保留在磁盘。

## 命令行版

```
scan          附近与已保存网络（信号、频段、是否已保存、是否已连接）
status        当前连接、射频状态、一次探测、探测源 IP、是否有隧道网卡
probe         只跑一次连通性探测
rank          按当前策略给候选网络打分
history       从本地日志读出最近的策略事件
once          评估一次策略；默认 dry-run，加 --apply 才真的切
switch <ssid> 连接到一个已保存的网络
run           常驻循环评估；--dry-run 只报告不切
tray          常驻 + 托盘图标 + 切换通知 + 设置窗口
watch         以 JSON Lines 流式输出策略事件
config        读写配置
autostart     当前用户的开机自启
ui            调试界面：枚举窗口与控件、截图、导出图标
capabilities  本 CLI 的机器可读自描述
mcp           以 stdio 提供 Model Context Protocol 服务
version       打印版本号
help          打印用法
```

`scan`、`status`、`probe`、`rank`、`history`、`once`（不带 `--apply`）都是只读的。

全局参数：`--config PATH`、`--log PATH`、`--format text|json|jsonl`、`--json`、`--color`、`--fields a,b`、`--quiet`、`--timeout DUR`。全局参数可以写在子命令之前或之后。

JSON 输出是稳定信封：`{"ok":true,"data":…}` 或 `{"ok":false,"error":{"code","message","exit"}}`。退出码：0 成功、1 运行错误、2 用法错误、3 未找到、4 超时、5 值无效、6 无候选、20 降级、21 不健康。

## 构建

### 命令行版

需要 Go 1.24 或更高。

```powershell
$env:GOFLAGS='-mod=mod'; $env:GOTOOLCHAIN='local'
go vet ./...
go test ./internal/... ./cmd/...
go build -o .\bin\wifipilot.exe ./cmd/wifipilot
```

产物是 `bin\wifipilot.exe`，没有运行时依赖。覆盖正在运行的 exe 会终止托盘进程，重建前先停掉它。本地构建的 `wifipilot version` 显示 `dev`；版本号在打包时由 tag 注入，见下面的「自动构建与发布」。

### 桌面版

需要 Node 22+、pnpm、Rust 1.80+、WebView2。

```powershell
cd desktop
pnpm install
pnpm tauri dev                     # 开发
pnpm tauri build --bundles nsis    # 出安装包
```

`tauri.conf.json` 里 `bundle.active=false`，不带 `--bundles` 时只编译 exe、不出安装包，容易误以为打包失败。

仓库里 `desktop/scripts/build-installer.ps1` 把工具链路径、自动更新签名密钥、三处版本一致性检查和产物核对都包好了，一条命令：

```powershell
pwsh desktop\scripts\build-installer.ps1          # 桌面版安装包（含更新签名）
pwsh desktop\scripts\build-installer.ps1 -NoSign  # 没配签名密钥时（产物不能用于自动更新）
pwsh desktop\scripts\build-installer.ps1 -GoCli   # 同时编命令行版
```

环境自检：`pwsh desktop\scripts\doctor.ps1`，只读检查两套实现的工具链、WebView2、签名密钥与版本一致性，有 FAIL 时退出码非零。

MSVC 工具链缺 `link.exe` 的机器（只装了 BuildTools）可以改用 gnu 目标：在 `desktop/` 放一个 `rust-toolchain.toml` 指定 `stable-x86_64-pc-windows-gnu`，并保证 PATH 里有 MinGW gcc。

gnu 产物动态依赖 `WebView2Loader.dll`（cargo 会复制到 `target\release\`），单独拿 exe 换目录跑时要带上它；NSIS 安装包会把 dll 一起打进去，装完不缺。

打包时可以顺带做代码签名。`tauri.conf.json` 的 `bundle.windows.signCommand` 已经指向 `desktop/scripts/sign-windows.ps1`，由环境变量驱动：

| 变量 | 作用 |
| --- | --- |
| `WIFIPILOT_SIGN_THUMBPRINT` | 证书指纹。不设或为空时脚本直接跳过，打包照常成功 |
| `WIFIPILOT_SIGN_TIMESTAMP_URL` | RFC 3161 时间戳地址，默认 `http://timestamp.digicert.com` |
| `WIFIPILOT_SIGNTOOL` | 指定 signtool 路径；不设时在 Windows Kits 目录里找最新版本 |

证书按指纹在 `CurrentUser\My` 与 `LocalMachine\My` 里找。脚本对每个待签文件（主程序、WebView2Loader.dll、NSIS 插件、安装包）签名后用 `signtool verify /pa` 复核，失败即中止打包。没有正式证书时不要设指纹，产物就是未签名的，功能不受影响。

### 自动构建与发布

仓库带两个 GitHub Actions 工作流，都在 Windows runner 上跑，用 MSVC 工具链：

- `.github/workflows/ci.yml`：push 到 main 和每个 PR 跑两套实现的测试（Rust 单测、前端类型检查、`go vet` 与 `go test`），不打包。
- `.github/workflows/release.yml`：推一个 `v*` 的 tag 就出一次 Release。先跑全部测试，再打桌面包和命令行版，挂到草稿 Release 上，验过再在页面上点 Publish。

发版本的步骤：

1. 把 `desktop/src-tauri/tauri.conf.json`、`desktop/src-tauri/Cargo.toml`、`desktop/package.json` 三处的 `version` 改成新版本。命令行版的版本号不用手改，工作流把 tag 写进二进制，构建后立刻核对 `wifipilot version` 与 tag 一致。
2. 提交，打 tag：`git tag vX.Y.Z && git push origin main vX.Y.Z`。tag 和 `tauri.conf.json` 的版本对不上会直接失败。
3. 到仓库的 Actions 页看运行，完了在 Releases 页检查产物，没问题再 Publish。

签名密钥不在仓库里。买了证书后在仓库 Settings → Secrets and variables → Actions 里加三个 Secret：`WIFIPILOT_SIGN_PFX_BASE64`（PFX 文件的 base64）、`WIFIPILOT_SIGN_PFX_PASSWORD`、`WIFIPILOT_SIGN_THUMBPRINT`（指纹）。PFX 转 base64：`[Convert]::ToBase64String([IO.File]::ReadAllBytes('cert.pfx'))`。下一次打 tag 就会自动导入证书并签名；三个都没设就不签。

### 自动更新

桌面版自己会升级。启动一分半后查一次，之后每六小时查一次，地址是本仓库 Release 的 `latest.json`。发现新版本默认就下载安装包、验签、覆盖安装并自动重启，装完接着值守（重启前会把流量统计落盘）。为不打断使用，正在切网或等验证结果时会推迟十分钟再装；连续失败 3 次后熔断，24 小时内不再自动尝试。想只在不用电脑时装，把 `auto_update_window` 设成 `01:00-05:00` 之类（默认 `00:00-00:00` 表示不限），窗外只提示一次。关掉自动更新后只弹一条通知，到「设置 → 软件更新」里点「更新到 vX.Y.Z」才装；「检查更新」只查不装。

注意：Release 默认出的是草稿，草稿不会被 `releases/latest` 命中，**在 GitHub 上点过 Publish 之后**自动更新才拉得到新版。

安装包用 tauri 的 minisign 密钥签，公钥编在 `desktop/src-tauri/tauri.conf.json` 的 `plugins.updater.pubkey` 里，没有签名或签名不对的包一律不装。私钥和密码放在仓库的两个 Secret：`TAURI_SIGNING_PRIVATE_KEY`（私钥文件内容）和 `TAURI_SIGNING_PRIVATE_KEY_PASSWORD`。这两个 Secret 是必需的，没有它们打包直接失败，不会产出一个装不上更新的安装包。私钥丢了就再也发不出旧版能接受的更新，只能换密钥并让所有人手动重装，务必另行备份。

Publish 草稿 Release 之前，`releases/latest/download/latest.json` 拿不到，旧版不会发现新版本；Publish 之后几分钟内生效。

## 配置与日志

- 配置：`%AppData%\wifipilot\config.json`，缺失时用内置默认值，首次运行不会自动生成；只有显式保存才会写出。文件损坏时改名留底为 `config.json.bad-<时间戳>`，程序按默认值继续跑。
- 流量统计：`%LocalAppData%\wifipilot-data\traffic.json`，每日明细留 60 天，每月汇总留 12 个月，路由器读数随对应周期一起清理。放在本机目录而不是漫游的 `%AppData%`：机器相关的计数器不该跟着域漫游配置跨机器同步；也不能用 `%LocalAppData%\wifipilot`，那是安装目录。老位置的 `traffic.json` 会在首次启动时搬一次。
- 日志：两套实现都是 `%AppData%\wifipilot\logs\wifipilot.jsonl`，JSON Lines，5 MB 轮转，保留 `.1`~`.3`。命令行版早期写在 `%LocalAppData%\wifipilot\logs`（与桌面版安装目录撞车），桌面版 0.3.2 起从 LocalAppData 挪到 AppData；两处的历史日志都会在首次启动时自动搬过去。
- 写配置是原子的（临时文件加重命名），中途崩溃不会留下半截 JSON。
- 改配置后托盘会重载，只有无线网卡匹配需要重启。

## 信任面

- 不做遥测，不上传体检报告。用户手动测速时仅发送零填充的测试正文。
- 自动更新只从本仓库 Release 拉带签名的安装包，公钥编在程序里，验不过不装；正在切网时推迟安装，连续失败会熔断；可以在设置里关掉，也可以限定自动安装的时间段。
- 不读取、不传输 WiFi 密码；切换用的是系统已保存的配置。
- 设置窗口不监听任何端口；MCP 服务只在 stdio 上说话。

## 已知限制

- 真实切换只在真机上跑通了「断网后自动切换」这一条路径：2026-12-06 本机断网时自动切到一个备用 5G 网络，13 秒内验证联网，前后两次都成功。回切、流量超限切换等场景还没有真机记录。策略内核、探测、配置与界面都有测试或截图验证，但 wlanapi 的实际关联行为只在真机上跑得出来。
- 可执行文件没有代码签名，Windows SmartScreen 会提示未知发布者。
- WLAN 结构体布局按实测偏移解析并带合理性校验；校验不过时退回 `netsh` 或已保存配置列表。
- 需要登录认证的网络（captive portal）会被判为没网并触发切换，但不会替你登录。

## 许可证

MIT，见 [LICENSE](LICENSE)。
