//! 前端能调用的命令。
//!
//! 会阻塞的命令（探测、扫描、评估）都放到 blocking 线程池里跑，
//! 避免卡住 Tauri 的异步运行时。

use std::sync::Arc;
use std::time::Duration;

use serde::Deserialize;
use tauri::State;

use crate::config;
use crate::state::Shared;
use crate::update::Updater;

type S<'a> = State<'a, Arc<Shared>>;
type U<'a> = State<'a, Arc<Updater>>;

fn blocking<F, T>(f: F) -> std::pin::Pin<Box<dyn std::future::Future<Output = Result<T, String>> + Send>>
where
    F: FnOnce() -> T + Send + 'static,
    T: Send + 'static,
{
    Box::pin(async move {
        tauri::async_runtime::spawn_blocking(f)
            .await
            .map_err(|e| format!("后台任务失败：{e}"))
    })
}

/// 一次性拿到界面需要的全部状态，外加更新线程的状态。
#[tauri::command]
pub async fn snapshot(state: S<'_>, upd: U<'_>) -> Result<serde_json::Value, String> {
    let shared = state.inner().clone();
    let updater = upd.inner().clone();
    blocking(move || {
        let mut snapshot = shared.snapshot();
        snapshot["update"] = serde_json::to_value(updater.status()).unwrap_or_default();
        snapshot
    }).await
}

/// 立刻查一次新版本。只查不装，结果走 `update` 事件和快照回来。
/// 已经有检查或安装在跑时返回 Err，界面据此提示，而不是让按钮点了没反应。
#[tauri::command]
pub async fn update_check(app: tauri::AppHandle, upd: U<'_>) -> Result<(), String> {
    let updater = upd.inner().clone();
    blocking(move || updater.request_check(&app)).await?
}

/// 现在就更新：查、下载、验签、安装、重启，不等周期也不看自动更新开关。
/// 真正的安装在后台线程里跑，命令立刻返回；进度走 `update` 事件。
#[tauri::command]
pub async fn update_install(app: tauri::AppHandle, upd: U<'_>) -> Result<(), String> {
    let updater = upd.inner().clone();
    blocking(move || updater.request_install(&app)).await?
}

/// 当前连接、射频、一次探测、探测源地址与是否有隧道网卡。
#[tauri::command]
pub async fn status(state: S<'_>) -> Result<serde_json::Value, String> {
    let shared = state.inner().clone();
    blocking(move || shared.status_now()).await
}

/// 附近与已保存的网络。
#[tauri::command]
pub async fn scan(state: S<'_>) -> Result<serde_json::Value, String> {
    let shared = state.inner().clone();
    blocking(move || shared.scan_now()).await?
}

/// 按当前策略给候选网络打分。
#[tauri::command]
pub async fn rank(state: S<'_>) -> Result<serde_json::Value, String> {
    let shared = state.inner().clone();
    blocking(move || shared.rank_now()).await?
}

/// 逐端点探测结果。
#[tauri::command]
pub async fn probe_endpoints(state: S<'_>) -> Result<serde_json::Value, String> {
    let shared = state.inner().clone();
    blocking(move || serde_json::json!({ "endpoints": shared.platform.probe_endpoints() })).await
}

/// 立刻评估一次。apply 为假时只报告会做什么。
#[tauri::command]
pub async fn evaluate(state: S<'_>, apply: bool) -> Result<serde_json::Value, String> {
    let shared = state.inner().clone();
    blocking(move || {
        let dec = if apply {
            crate::state::run_tick(&shared).ok_or_else(|| "守护已暂停".to_string())?
        } else {
            shared.preview()
        };
        Ok(serde_json::json!({ "decision": dec }))
    })
    .await?
}

/// 连接到某个已保存的网络。
#[tauri::command]
pub async fn switch(state: S<'_>, ssid: String) -> Result<serde_json::Value, String> {
    let shared = state.inner().clone();
    blocking(move || {
        shared.manual_switch(&ssid)?;
        Ok(serde_json::json!({ "switched_to": ssid }))
    })
    .await?
}

/// 请守护线程立刻评估一次。
#[tauri::command]
pub fn request_tick(state: S) {
    state.request_tick();
}

#[derive(Debug, Deserialize)]
pub struct DaemonPatch {
    pub running: Option<bool>,
    pub dry_run: Option<bool>,
}

/// 改守护状态：暂停或恢复、演练或真实切换。
#[tauri::command]
pub async fn set_daemon(state: S<'_>, patch: DaemonPatch) -> Result<crate::state::DaemonState, String> {
    let shared = state.inner().clone();
    blocking(move || {
        let _policy = shared.ctl.lock().unwrap();
        let mut d = shared.daemon.lock().unwrap();
        if let Some(running) = patch.running {
            d.running = running;
        }
        if let Some(dry) = patch.dry_run {
            d.dry_run = dry;
        }
        d.interval_ms = d.base_interval_ms;
        d.healthy_streak = 0;
        let _ = shared.ctl_tx.send(crate::state::Ctl::Reschedule);
        d.clone()
    }).await
}

/// 读配置与它的路径。
#[tauri::command]
pub fn config_get(state: S) -> serde_json::Value {
    let cfg = state.platform.config();
    serde_json::json!({
        "config": cfg,
        "path": state.cfg_path.display().to_string(),
        "exists": state.cfg_path.exists(),
    })
}

/// 保存配置并让策略与探测器立即生效。
#[tauri::command]
pub async fn config_save(state: S<'_>, config: config::File) -> Result<serde_json::Value, String> {
    let shared = state.inner().clone();
    blocking(move || {
        shared.save_config(config)?;
        Ok(serde_json::json!({ "saved": true }))
    })
    .await?
}

/// 恢复默认配置并写盘。
#[tauri::command]
pub async fn config_reset(state: S<'_>) -> Result<serde_json::Value, String> {
    let shared = state.inner().clone();
    blocking(move || {
        shared.save_config(config::File::default())?;
        Ok(serde_json::json!({ "reset": true }))
    })
    .await?
}

/// 内存里的最近事件，可按类型与时间过滤。
#[tauri::command]
pub fn history(state: S, limit: Option<usize>, kinds: Option<Vec<String>>, since_ms: Option<i64>) -> serde_json::Value {
    let events = state.events.lock().unwrap();
    let want: Option<Vec<String>> = kinds.map(|k| k.iter().map(|s| s.to_lowercase()).collect());
    let cutoff = since_ms.unwrap_or(0);
    let mut out: Vec<_> = events
        .iter()
        .filter(|e| e.time_ms >= cutoff)
        .filter(|e| match &want {
            Some(w) => w.contains(&e.kind.to_lowercase()),
            None => true,
        })
        .cloned()
        .collect();
    if let Some(n) = limit {
        if out.len() > n {
            out.drain(0..out.len() - n);
        }
    }
    serde_json::json!({ "events": out })
}

/// 诊断信息：网卡、源地址、隧道、路径。
#[tauri::command]
pub fn diag(state: S) -> serde_json::Value {
    let adapters = state.adapters();
    let ip = state.platform.refresh_source_ip();
    serde_json::json!({
        "adapters": adapters,
        "source_ip": ip,
        "tunnel_up": crate::netif::any_tunnel_up(),
        "config_path": state.cfg_path.display().to_string(),
        "config_exists": state.cfg_path.exists(),
        "log_path": state.log.path().map(|p| p.display().to_string()),
        "log_error": state.log.err(),
        "version": env!("CARGO_PKG_VERSION"),
    })
}

/// 探测超时与慢阈值，界面做说明用。
#[tauri::command]
pub fn probe_settings(state: S) -> serde_json::Value {
    let cfg = state.platform.config();
    serde_json::json!({
        "timeout_ms": Duration::from_secs(cfg.probe_timeout_sec.max(1) as u64).as_millis() as u64,
        "slow_latency_ms": cfg.slow_latency_ms,
        "endpoints": cfg.probes,
    })
}

/// 清空流量统计并落盘。限额提醒记录和路由器读数也一并清掉。
#[tauri::command]
pub async fn traffic_reset(state: S<'_>) -> Result<serde_json::Value, String> {
    let shared = state.inner().clone();
    blocking(move || {
        let reset = shared.platform.config().daily_reset_minutes();
        let mut usage = shared.platform.usage().lock().unwrap();
        *usage = crate::usage::Usage::default();
        // 复位后要把日界时刻装回去，否则下一次采样前「今天」会按零点算。
        usage.set_reset_minutes(reset);
        usage.save(shared.platform.usage_path())?;
        Ok(serde_json::json!({ "reset": true }))
    })
    .await?
}

/// 录入路由器或随身 WiFi 后台显示的本月已用总量（字节）。
///
/// 有效口径 = 这个读数加上本机从录入时刻起的新增量，所以不用反复去后台重抄。
#[tauri::command]
pub async fn traffic_set_router(state: S<'_>, ssid: String, bytes: u64) -> Result<serde_json::Value, String> {
    let shared = state.inner().clone();
    blocking(move || {
        let ssid = ssid.trim().to_string();
        if ssid.is_empty() {
            return Err("网络名不能为空".to_string());
        }
        // 上限 1 PB：路由后台不会更大，超了多半是手滑或单位看错；
        // 也避免离谱读数在后续累加里把 u64 顶到边界。
        const MAX_BYTES: u64 = 1_000_000_000_000_000;
        if bytes > MAX_BYTES {
            return Err(format!("读数 {bytes} 字节超出合理范围（最多 1 PB）"));
        }
        let now = chrono::Utc::now().timestamp_millis();
        let mut usage = shared.platform.usage().lock().unwrap();
        usage.set_router(&ssid, bytes, now);
        usage.save(shared.platform.usage_path())?;
        Ok(serde_json::json!({
            "ssid": ssid,
            "bytes": bytes,
            "effective_month_bytes": usage.month_usage_effective(&ssid, now),
        }))
    })
    .await?
}

/// 清掉某个网络本月的路由器读数，回到只看本机网卡的口径。
#[tauri::command]
pub async fn traffic_clear_router(state: S<'_>, ssid: String) -> Result<serde_json::Value, String> {
    let shared = state.inner().clone();
    blocking(move || {
        let ssid = ssid.trim().to_string();
        if ssid.is_empty() {
            return Err("网络名不能为空".to_string());
        }
        let now = chrono::Utc::now().timestamp_millis();
        let mut usage = shared.platform.usage().lock().unwrap();
        let removed = usage.clear_router(&ssid, now);
        usage.save(shared.platform.usage_path())?;
        Ok(serde_json::json!({ "ssid": ssid, "removed": removed }))
    })
    .await?
}

/// 录入路由器或随身 WiFi 后台显示的今天已用总量（字节）。
///
/// 「今天」按配置里的日界时刻划界，所以录入前先把日界同步进用量记录。
#[tauri::command]
pub async fn traffic_set_router_day(
    state: S<'_>,
    ssid: String,
    bytes: u64,
) -> Result<serde_json::Value, String> {
    let shared = state.inner().clone();
    blocking(move || {
        let ssid = ssid.trim().to_string();
        if ssid.is_empty() {
            return Err("网络名不能为空".to_string());
        }
        let now = chrono::Utc::now().timestamp_millis();
        let reset = shared.platform.config().daily_reset_minutes();
        let mut usage = shared.platform.usage().lock().unwrap();
        usage.set_reset_minutes(reset);
        usage.set_router_day(&ssid, bytes, now);
        usage.save(shared.platform.usage_path())?;
        Ok(serde_json::json!({
            "ssid": ssid,
            "bytes": bytes,
            "effective_day_bytes": usage.day_usage_effective(&ssid, now),
        }))
    })
    .await?
}

/// 清掉某个网络今天的路由器读数。
#[tauri::command]
pub async fn traffic_clear_router_day(
    state: S<'_>,
    ssid: String,
) -> Result<serde_json::Value, String> {
    let shared = state.inner().clone();
    blocking(move || {
        let ssid = ssid.trim().to_string();
        if ssid.is_empty() {
            return Err("网络名不能为空".to_string());
        }
        let now = chrono::Utc::now().timestamp_millis();
        let reset = shared.platform.config().daily_reset_minutes();
        let mut usage = shared.platform.usage().lock().unwrap();
        usage.set_reset_minutes(reset);
        let removed = usage.clear_router_day(&ssid, now);
        usage.save(shared.platform.usage_path())?;
        Ok(serde_json::json!({ "ssid": ssid, "removed": removed }))
    })
    .await?
}
