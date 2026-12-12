# 贡献指南

## 先说清楚边界

这个项目会改你的网络连接。提交涉及切换逻辑的改动前，先确认它不会在用户没网时把人切到一个更糟的地方。

## 两套实现改哪套

- 命令行、托盘、自绘设置窗口、MCP 服务 → `cmd/`、`internal/`（Go）
- 桌面应用界面与 Rust 内核 → `desktop/`

Rust/Tauri 是开发主线。新策略和修复在 `desktop/` 实现并补 Rust 回归测试；Go 版保留兼容，不要求逐项移植。共享配置变更需验证旧文件可读，避免破坏另一端现有字段。

## 改代码前后

Go 版：

```powershell
$env:GOFLAGS='-mod=mod'; $env:GOTOOLCHAIN='local'
go vet ./...
go test ./internal/... ./cmd/...
```

桌面版（两条命令各自独立，第二条先回到仓库根再执行）：

```powershell
cd desktop/src-tauri && cargo test --lib
```

```powershell
cd desktop && pnpm typecheck
```

改界面后请截图确认，不要只靠「应该没问题」。

## 几条硬规矩

1. **无线结构体偏移不要凭印象改**。`internal/wifi/wlan_windows.go` 与 `desktop/src-tauri/src/wifi.rs` 里的偏移是实测值，改动要同步对应的解析测试，并在真机跑一次 `scan`。
2. **不要引入会让「断网」看起来像「在线」的东西**。探测不用代理、不跟重定向、不用 ping 判断。
3. **不要读取或传输 WiFi 密码**。切换只用系统已保存的配置。
4. **不要加遥测**。自动更新只允许走本仓库 Release 的签名包链路，不得引入其它联网行为。
5. **新增命令、标志或退出码**要同步 `capabilities`、usage 文本与 README。

## 提交信息

用中文写清楚改了什么、为什么改。一条提交只做一件事。
