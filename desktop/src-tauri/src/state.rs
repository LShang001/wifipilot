//! 应用状态：把无线层、探测、策略、日志接起来，并跑守护循环。
//!
//! 线程模型：策略控制器不是线程安全的，所以整个进程里只有守护线程会调用
//! `tick`。命令线程通过 channel 请求一次评估，事件通过另一个 channel 汇总后
//! 写日志并广播给前端。

use std::collections::VecDeque;
use std::path::PathBuf;
use std::sync::mpsc::{self, RecvTimeoutError};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use serde::Serialize;
use tauri::{AppHandle, Emitter};

use crate::config;
use crate::logx::Logger;
use crate::netif;
use crate::policy::{self, Action, Controller, Decision, Event, Health, Sample, State};
use crate::probe::{EndpointResult, Prober};
use crate::traffic;
use crate::usage::Usage;
use crate::wifi::{AdapterInfo, Connection, Windows};

/// 前端监听的事件名。
pub const STREAM_EVENT: &str = "wifipilot://stream";

/// 内存里保留多少条策略事件与采样点。
const MAX_EVENTS: usize = 500;
const MAX_SAMPLES: usize = 360;
const ADAPTIVE_HEALTHY_TICKS: u32 = 3;
const QUIET_PROBE_INTERVAL_MS: u64 = 30_000;
const FAILURE_RECHECK_MS: u64 = 3_000;
const USAGE_FLUSH_INTERVAL: Duration = Duration::from_secs(60);

// ------------------------------------------------------------ 平台适配 ---

struct PlatformInner {
    wifi: Windows,
    prober: Mutex<Arc<Prober>>,
    source_ip: Mutex<String>,
    cfg: Mutex<config::File>,
    usage: Mutex<Usage>,
    usage_path: PathBuf,
}

/// 策略层看到的「平台」：读状态、探测、切换、开射频。
#[derive(Clone)]
pub struct Platform {
    inner: Arc<PlatformInner>,
}

impl Platform {
    pub fn new(cfg: config::File, usage_path: PathBuf) -> Result<Platform, String> {
        cfg.validate()?;
        let wifi = Windows::new(&cfg.interface);
        let prober = Prober::new(cfg.probe_options())?;
        let mut usage = Usage::load(&usage_path);
        usage.set_reset_minutes(cfg.daily_reset_minutes());
        Ok(Platform {
            inner: Arc::new(PlatformInner {
                wifi,
                prober: Mutex::new(Arc::new(prober)),
                source_ip: Mutex::new(String::new()),
                cfg: Mutex::new(cfg),
                usage: Mutex::new(usage),
                usage_path,
            }),
        })
    }

    pub fn wifi(&self) -> &Windows {
        &self.inner.wifi
    }

    pub fn config(&self) -> config::File {
        self.inner.cfg.lock().unwrap().clone()
    }

    /// 流量统计的共享句柄，守护线程与命令线程都通过它读写。
    pub fn usage(&self) -> &Mutex<Usage> {
        &self.inner.usage
    }

    pub fn usage_path(&self) -> &PathBuf {
        &self.inner.usage_path
    }

    /// 当前无线网卡的接口 GUID，流量计数按它精确匹配。
    pub fn wireless_guid(&self) -> Option<String> {
        self.inner.wifi.selected_guid().ok()
    }

    /// 某个网络的用量是否已经超出给它设的限额。月限额或日限额任一超了都算。
    pub fn is_over_quota(&self, ssid: &str, now_ms: i64) -> bool {
        let (month_gb, day_gb) = {
            let cfg = self.inner.cfg.lock().unwrap();
            (cfg.quota_gb(ssid), cfg.daily_gb(ssid))
        };
        let usage = self.inner.usage.lock().unwrap();
        if let Some(gb) = month_gb {
            if usage.quota_ratio(ssid, gb, now_ms).map(|r| r >= 1.0).unwrap_or(false) {
                return true;
            }
        }
        if let Some(gb) = day_gb {
            if usage.day_quota_ratio(ssid, gb, now_ms).map(|r| r >= 1.0).unwrap_or(false) {
                return true;
            }
        }
        false
    }

    /// 换配置：策略参数与探测器立即生效，无线网卡匹配需要重启。
    fn save_config(&self, cfg: config::File, path: &std::path::Path) -> Result<(), String> {
        cfg.validate()?;
        let prober = Prober::new(cfg.probe_options())?;
        cfg.save(path)?;
        self.usage().lock().unwrap().set_reset_minutes(cfg.daily_reset_minutes());
        *self.inner.prober.lock().unwrap() = Arc::new(prober);
        *self.inner.cfg.lock().unwrap() = cfg;
        Ok(())
    }

    /// 取 WiFi 网卡的 IPv4 地址，用来绑定探测的源地址。
    pub fn refresh_source_ip(&self) -> String {
        let ip = self.compute_source_ip();
        let mut guard = self.inner.source_ip.lock().unwrap();
        if *guard != ip {
            *guard = ip.clone();
        }
        ip
    }

    pub fn source_ip(&self) -> String {
        self.inner.source_ip.lock().unwrap().clone()
    }

    fn compute_source_ip(&self) -> String {
        self.wireless_guid().and_then(|guid| netif::find_by_guid(&guid))
            .filter(|adapter| adapter.up)
            .and_then(|adapter| adapter.ipv4.into_iter().find(|ip| !ip.starts_with("169.254.")))
            .unwrap_or_default()
    }

    pub fn prober(&self) -> Arc<Prober> {
        self.inner.prober.lock().unwrap().clone()
    }

    /// 逐端点探测，诊断页用。
    pub fn probe_endpoints(&self) -> Vec<EndpointResult> {
        let ip = self.refresh_source_ip();
        self.prober().probe_endpoints_sync(&ip)
    }

    pub fn matches_hotspot(&self, ssid: &str) -> bool {
        matches_any(ssid, &self.inner.cfg.lock().unwrap().hotspot_patterns)
    }

    pub fn matches_metered(&self, ssid: &str) -> bool {
        matches_any(ssid, &self.inner.cfg.lock().unwrap().metered)
    }
}

fn matches_any(ssid: &str, patterns: &[String]) -> bool {
    let lower = ssid.to_lowercase();
    patterns.iter().any(|p| !p.is_empty() && lower.contains(&p.to_lowercase()))
}

impl policy::Reader for Platform {
    fn read(&self) -> Result<State, String> {
        // 射频状态读不到就当它是开的，让扫描去暴露真正的问题。
        let radio_on = self.inner.wifi.radio_on().unwrap_or(true);
        if !radio_on {
            return Ok(State::default());
        }
        let scan = self.inner.wifi.scan()?;
        let cur = self.inner.wifi.current().unwrap_or_default();

        let mut st = State {
            radio_on,
            current: cur.ssid.clone(),
            visible: scan.visible,
            networks: Vec::with_capacity(scan.networks.len()),
        };
        let now = chrono::Utc::now().timestamp_millis();
        for mut n in scan.networks {
            n.hotspot = self.matches_hotspot(&n.ssid);
            n.metered = self.matches_metered(&n.ssid);
            n.over_quota = self.is_over_quota(&n.ssid, now);
            if n.connected && st.current.is_empty() {
                st.current = n.ssid.clone();
            }
            st.networks.push(n);
        }
        Ok(st)
    }

    fn read_current(&self) -> Result<State, String> {
        let radio_on = self.inner.wifi.radio_on().unwrap_or(true);
        if !radio_on {
            return Ok(State::default());
        }
        // 免位置轻量查询：不扫描周边 Wi-Fi，避免网络正常时触发系统「位置正在使用中」。
        let cur = self.inner.wifi.current().unwrap_or_default();
        Ok(State {
            radio_on,
            current: cur.ssid,
            visible: false,
            networks: Vec::new(),
        })
    }
}

impl policy::Prober for Platform {
    fn probe(&self) -> Sample {
        let ip = self.refresh_source_ip();
        self.prober().probe_sync(&ip)
    }
}

impl policy::Switcher for Platform {
    fn switch(&self, ssid: &str) -> Result<(), String> {
        if let (Ok(current), Some(guid)) = (self.inner.wifi.current(), self.wireless_guid()) {
            if let Ok(counters) = traffic::read_by_guid(&guid) {
                self.usage().lock().unwrap().update_for_adapter(
                    chrono::Utc::now().timestamp_millis(), &current.ssid, &guid, counters,
                );
            }
        }
        self.inner.wifi.connect(ssid)
    }
}

impl policy::Radio for Platform {
    fn turn_on(&self) -> Result<(), String> {
        self.inner.wifi.turn_on()
    }
}

// ------------------------------------------------------------ 共享状态 ---

/// 一次采样的历史点，仪表盘画延迟曲线与健康时间线用。
#[derive(Debug, Clone, Serialize)]
pub struct SamplePoint {
    pub t: i64,
    pub ssid: String,
    pub health: Health,
    pub latency_ms: u64,
}

#[derive(Debug, Clone, Serialize)]
pub struct DaemonState {
    pub running: bool,
    pub dry_run: bool,
    pub base_interval_ms: u64,
    pub interval_ms: u64,
    pub healthy_streak: u32,
    pub last_decision: Option<Decision>,
    pub last_tick_ms: Option<i64>,
}

pub enum Ctl {
    Tick,
    NetworkChanged,
    Reschedule,
    Stop,
}

pub struct Shared {
    pub app: AppHandle,
    pub platform: Platform,
    pub ctl: Mutex<Controller>,
    pub log: Arc<Logger>,
    pub cfg_path: PathBuf,
    pub daemon: Mutex<DaemonState>,
    pub events: Mutex<VecDeque<Event>>,
    pub samples: Mutex<VecDeque<SamplePoint>>,
    pub ctl_tx: mpsc::Sender<Ctl>,
    pub started_ms: i64,
    last_usage_flush: Mutex<Instant>,
}

pub(crate) fn emit(app: &AppHandle, event: &str, data: serde_json::Value) {
    let _ = app.emit(STREAM_EVENT, serde_json::json!({ "event": event, "data": data }));
}

/// 值得弹通知的事件：切换、验证失败、回切退回与错误。
///
/// 同一类同样内容的事件 60 秒内只弹一次：无线状态读不出来时守护线程每 10 秒
/// 就会发一条 error，不限流会变成通知风暴。
fn notify_for(app: &AppHandle, e: &Event) {
    const MIN_GAP_MS: i64 = 60_000;
    static LAST: std::sync::OnceLock<Mutex<std::collections::HashMap<String, i64>>> =
        std::sync::OnceLock::new();

    let title = match e.kind.as_str() {
        "switch" => "正在切换网络",
        "verified" => "网络已恢复",
        "verify" => "切换后仍然没网",
        "failback" => "回切到首选网络",
        "revert" => "回切失败，正在退回",
        "error" => "WiFiPilot 出错",
        _ => return,
    };
    let key = format!("{}|{}|{}", e.kind, e.ssid, e.message);
    let now = chrono::Utc::now().timestamp_millis();
    {
        let mut last = LAST
            .get_or_init(|| Mutex::new(std::collections::HashMap::new()))
            .lock()
            .unwrap();
        if let Some(prev) = last.get(&key) {
            if now - *prev < MIN_GAP_MS {
                return;
            }
        }
        last.insert(key, now);
        // 只保留最近的一批键，别让长期运行的进程无限长。
        if last.len() > 128 {
            let cutoff = now - MIN_GAP_MS;
            last.retain(|_, at| *at >= cutoff);
        }
    }
    let _ = tauri_plugin_notification::NotificationExt::notification(app)
        .builder()
        .title(title)
        .body(&e.message)
        .show();
}

/// 机器本地的数据目录：`%LocalAppData%\wifipilot-data`。
///
/// 不跟配置一起放 `%AppData%`（漫游目录会跨机器同步，机器相关的计数器会互相污染），
/// 也不能用 `%LocalAppData%\wifipilot`：安装目录就是 `%LocalAppData%\WiFiPilot`，
/// Windows 路径不分大小写，会撞车（pit-013）。
fn machine_data_dir() -> PathBuf {
    std::env::var_os("LOCALAPPDATA")
        .map(PathBuf::from)
        .unwrap_or_else(|| PathBuf::from("."))
        .join("wifipilot-data")
}

/// 把旧位置（`%AppData%\wifipilot\traffic.json`）的统计搬一次到本机目录。
fn migrate_usage(old: &std::path::Path, new: &std::path::Path) {
    if new.exists() || !old.exists() {
        return;
    }
    if let Some(dir) = new.parent() {
        let _ = std::fs::create_dir_all(dir);
    }
    if std::fs::rename(old, new).is_err() {
        let _ = std::fs::copy(old, new);
    }
}

impl Shared {
    /// 构造共享状态并接好事件与守护线程。
    pub fn start(app: AppHandle, cfg_path: PathBuf) -> Result<Arc<Shared>, String> {
        let (cfg, recovered) = config::File::load_or_recover(&cfg_path);
        // 流量统计是机器相关数据，放本机目录；旧位置搬一次。
        let usage_path = machine_data_dir().join("traffic.json");
        if let Some(old) = cfg_path.parent().map(|p| p.join("traffic.json")) {
            migrate_usage(&old, &usage_path);
        }
        let platform = Platform::new(cfg.clone(), usage_path)?;
        // 日志目录建不出来时降级成丢弃写入，而不是让整个程序起不来。
        let (log, log_warning) = match Logger::new(Some(cfg.log_path())) {
            Ok(l) => (Arc::new(l), None),
            Err(e) => (Arc::new(Logger::new(None)?), Some(format!("日志器不可用（{e}），本次运行不写日志"))),
        };

        let (ev_tx, ev_rx) = mpsc::channel::<Event>();
        let emit_fn: Box<dyn Fn(&Event) + Send> = Box::new(move |e| {
            let _ = ev_tx.send(e.clone());
        });

        let ctl = Controller::new(
            cfg.policy(),
            Box::new(platform.clone()),
            Box::new(platform.clone()),
            Box::new(platform.clone()),
            Some(Box::new(platform.clone())),
            Box::new(policy::SystemClock),
            Some(emit_fn),
        );

        let (ctl_tx, ctl_rx) = mpsc::channel::<Ctl>();
        let base = cfg.policy().check_interval;

        let shared = Arc::new(Shared {
            app,
            platform,
            ctl: Mutex::new(ctl),
            log,
            cfg_path,
            daemon: Mutex::new(DaemonState {
                running: true,
                dry_run: false,
                base_interval_ms: base.as_millis() as u64,
                interval_ms: base.as_millis() as u64,
                healthy_streak: 0,
                last_decision: None,
                last_tick_ms: None,
            }),
            events: Mutex::new(VecDeque::new()),
            samples: Mutex::new(VecDeque::new()),
            ctl_tx,
            started_ms: chrono::Utc::now().timestamp_millis(),
            last_usage_flush: Mutex::new(Instant::now()),
        });

        // 事件汇总线程：写日志、存内存历史、广播给前端。
        {
            let s = shared.clone();
            std::thread::Builder::new()
                .name("wifipilot-events".into())
                .spawn(move || {
                    while let Ok(e) = ev_rx.recv() {
                        s.log.event(&e);
                        notify_for(&s.app, &e);
                        {
                            let mut guard = s.events.lock().unwrap();
                            guard.push_back(e.clone());
                            while guard.len() > MAX_EVENTS {
                                guard.pop_front();
                            }
                        }
                        emit(&s.app, "policy_event", serde_json::to_value(&e).unwrap_or_default());
                    }
                })
                .map_err(|e| format!("启动事件线程失败：{e}"))?;
        }

        if let Some(note) = recovered {
            shared.log.write(serde_json::json!({ "kind": "config_error", "message": note }));
        }
        if let Some(note) = log_warning {
            shared.log.write(serde_json::json!({ "kind": "log_error", "message": note }));
        }

        spawn_daemon(shared.clone(), ctl_rx)?;
        Ok(shared)
    }

    pub fn save_config(&self, cfg: config::File) -> Result<(), String> {
        let mut ctl = self.ctl.lock().unwrap();
        let policy = cfg.policy();
        self.platform.save_config(cfg, &self.cfg_path)?;
        let mut daemon = self.daemon.lock().unwrap();
        daemon.base_interval_ms = policy.check_interval.as_millis() as u64;
        daemon.interval_ms = daemon.base_interval_ms;
        daemon.healthy_streak = 0;
        ctl.set_config(policy);
        let _ = self.ctl_tx.send(Ctl::Reschedule);
        Ok(())
    }

    /// 现在能不能安全地覆盖安装。
    ///
    /// 正在切网、或守护线程正占着策略对象跑 tick 时都算「不安全」：
    /// 这时候装会打断验证流程，也可能让新一轮探测摸到半装状态。
    pub fn switch_in_progress(&self) -> bool {
        match self.ctl.try_lock() {
            Ok(ctl) => ctl.has_pending(),
            Err(_) => true,
        }
    }

    pub fn request_tick(&self) {
        let _ = self.ctl_tx.send(Ctl::Tick);
    }

    pub fn shutdown(&self) {
        if self.ctl_tx.send(Ctl::Stop).is_err() {
            self.flush_usage();
            self.app.exit(0);
        }
    }

    /// 手动评估只预览策略，避免改变下一次自动判定的统计和待验证状态。
    pub fn preview(&self) -> Decision {
        self.ctl.lock().unwrap().preview()
    }

    pub fn manual_switch(&self, ssid: &str) -> Result<(), String> {
        let mut ctl = self.ctl.lock().unwrap();
        policy::Switcher::switch(&self.platform, ssid)?;
        ctl.cancel_pending();
        Ok(())
    }

    /// 记一次采样并广播 tick 结果。
    fn record_decision(&self, dec: &Decision, ssid: &str) {
        let now = chrono::Utc::now().timestamp_millis();
        if let Some(sample) = &dec.sample {
            let mut guard = self.samples.lock().unwrap();
            guard.push_back(SamplePoint {
                t: now,
                ssid: ssid.to_string(),
                health: sample.health,
                latency_ms: sample.latency_ms,
            });
            while guard.len() > MAX_SAMPLES {
                guard.pop_front();
            }
        }
        {
            let mut d = self.daemon.lock().unwrap();
            d.last_decision = Some(dec.clone());
            d.last_tick_ms = Some(now);
        }
        let health = dec.sample.as_ref().map(|s| s.health).unwrap_or(Health::Unknown);
        crate::tray::set_health(&self.app, health);

        // 探测样本对应评估时的网络，字节计数则读取采样时实际的连接。
        if let Ok(conn) = self.platform.wifi().current() {
            self.sample_traffic(&conn.ssid, now);
        }

        emit(&self.app, "tick", self.tick_payload(dec));
    }

    /// 采一次网卡流量计数，累计到当前网络名下，并检查限额提醒。
    fn sample_traffic(&self, ssid: &str, now_ms: i64) {
        let Some(guid) = self.platform.wireless_guid() else {
            return;
        };
        let Ok(counters) = traffic::read_by_guid(&guid) else {
            return;
        };

        // 限额只可能被「当前连着的这个网络」触发，所以按真实 SSID 查限额，
        // 不再拿配置里的写法去查按原始 SSID 记录的用量（大小写不一致时提醒会永不触发）。
        let (month_limit, day_limit) = {
            let cfg = self.platform.config();
            (cfg.quota_gb(ssid), cfg.daily_gb(ssid))
        };
        let reset_minutes = self.platform.config().daily_reset_minutes();
        let mut usage = self.platform.usage().lock().unwrap();
        usage.set_reset_minutes(reset_minutes);
        usage.update_for_adapter(now_ms, ssid, &guid, counters);

        // 限额提醒：过 80% 提醒一次，过 100% 再提醒一次。
        // 月限额每个网络每月各一次，日限额每个网络每天各一次。
        if let Some(gb) = month_limit {
            if gb > 0.0 {
                if let Some(ratio) = usage.quota_ratio(ssid, gb, now_ms) {
                    let level = quota_level(ratio);
                    if level > 0 && !usage.warned_this_month(ssid, level, now_ms) {
                        usage.mark_warned(ssid, level, now_ms);
                        let used = usage.month_usage_effective(ssid, now_ms) as f64 / 1_000_000_000.0;
                        let others = usage.other_devices(ssid, now_ms) as f64 / 1_000_000_000.0;
                        let body = quota_body(ssid, "本月", used, others, gb);
                        self.notify_quota(level, &body);
                    }
                }
            }
        }
        if let Some(gb) = day_limit {
            if gb > 0.0 {
                if let Some(ratio) = usage.day_quota_ratio(ssid, gb, now_ms) {
                    let level = quota_level(ratio);
                    if level > 0 && !usage.warned_today(ssid, level, now_ms) {
                        usage.mark_warned_today(ssid, level, now_ms);
                        let used = usage.day_usage_effective(ssid, now_ms) as f64 / 1_000_000_000.0;
                        let others = usage.day_other_devices(ssid, now_ms) as f64 / 1_000_000_000.0;
                        let body = quota_body(ssid, "今天", used, others, gb);
                        self.notify_quota(level, &body);
                    }
                }
            }
        }

        // 每隔一阵落一次盘，避免每次评估都写文件。
        let mut last_flush = self.last_usage_flush.lock().unwrap();
        if last_flush.elapsed() >= USAGE_FLUSH_INTERVAL {
            usage.prune();
            if let Err(e) = usage.save(self.platform.usage_path()) {
                self.log.write(serde_json::json!({
                    "kind": "traffic_error",
                    "message": format!("流量统计落盘失败：{e}"),
                }));
            }
            *last_flush = Instant::now();
        }
    }

    /// 退出或安装更新前把流量统计落盘。
    pub fn flush_usage(&self) {
        let mut usage = self.platform.usage().lock().unwrap();
        usage.prune();
        if let Err(e) = usage.save(self.platform.usage_path()) {
            self.log.write(serde_json::json!({
                "kind": "traffic_error",
                "message": format!("退出前落盘流量统计失败：{e}"),
            }));
        }
    }

    /// 弹一条限额提醒。
    fn notify_quota(&self, level: u32, body: &str) {
        let title = if level >= 100 { "流量已超出限额" } else { "流量快用完了" };
        let _ = tauri_plugin_notification::NotificationExt::notification(&self.app)
            .builder()
            .title(title)
            .body(body)
            .show();
    }

    /// 流量统计的界面数据。
    fn traffic_payload(&self, now_ms: i64) -> serde_json::Value {
        let cfg = self.platform.config();
        let usage = self.platform.usage().lock().unwrap();
        let reset_minutes = cfg.daily_reset_minutes();

        // 录过路由器读数但本机还没连过的网络也要列出来，否则界面上看不到刚录入的值。
        let month = crate::usage::month_key_at(now_ms, reset_minutes);
        let day = crate::usage::day_key_at(now_ms, reset_minutes);
        let mut ssids: Vec<String> = usage.total_by_ssid.keys().cloned().collect();
        for map in [&usage.router, &usage.router_day] {
            for key in map.keys() {
                if let Some((period, name)) = key.split_once('|') {
                    if (period == month || period == day) && !ssids.iter().any(|s| s == name) {
                        ssids.push(name.to_string());
                    }
                }
            }
        }

        let mut by_ssid: Vec<serde_json::Value> = ssids
            .iter()
            .map(|ssid| {
                let reading = usage.router_reading(ssid, now_ms);
                let month_bytes = usage.month_usage(ssid, now_ms);
                let day_reading = usage.router_day_reading(ssid, now_ms);
                let day_bytes = usage.day_usage(ssid, now_ms);
                serde_json::json!({
                    "ssid": ssid,
                    "total_bytes": usage.total_by_ssid.get(ssid).copied().unwrap_or(0),
                    "month_bytes": month_bytes,
                    "effective_month_bytes": usage.month_usage_effective(ssid, now_ms),
                    "other_devices_bytes": usage.other_devices(ssid, now_ms),
                    "router_bytes": reading.map(|r| r.bytes),
                    "router_set_at_ms": reading.map(|r| r.set_at_ms),
                    "router_growth_bytes": reading.map(|r| month_bytes.saturating_sub(r.local_at_set)),
                    "quota_gb": cfg.quota_gb(ssid),
                    "day_bytes": day_bytes,
                    "effective_day_bytes": usage.day_usage_effective(ssid, now_ms),
                    "day_other_devices_bytes": usage.day_other_devices(ssid, now_ms),
                    "router_day_bytes": day_reading.map(|r| r.bytes),
                    "router_day_set_at_ms": day_reading.map(|r| r.set_at_ms),
                    "router_day_growth_bytes": day_reading.map(|r| day_bytes.saturating_sub(r.local_at_set)),
                    "daily_quota_gb": cfg.daily_gb(ssid),
                })
            })
            .collect();
        by_ssid.sort_by(|a, b| {
            b["effective_month_bytes"]
                .as_u64()
                .unwrap_or(0)
                .cmp(&a["effective_month_bytes"].as_u64().unwrap_or(0))
        });

        let days: Vec<serde_json::Value> = usage
            .days
            .iter()
            .rev()
            .take(30)
            .map(|(day, bytes)| serde_json::json!({ "day": day, "bytes": bytes }))
            .collect();

        serde_json::json!({
            "today_bytes": usage.today_usage(now_ms),
            "month_bytes": usage.month_total(now_ms),
            "daily_reset_time": cfg.daily_reset_time,
            "reset_minutes": reset_minutes,
            "by_ssid": by_ssid,
            "speed_ssid": usage.last.as_ref().map(|sample| sample.ssid.as_str()),
            "speeds": usage.speeds,
            "days": days,
        })
    }

    fn tick_payload(&self, dec: &Decision) -> serde_json::Value {
        let status = self.ctl.lock().unwrap().status();
        let d = self.daemon.lock().unwrap().clone();
        serde_json::json!({
            "decision": dec,
            "status": status,
            "daemon": d,
        })
    }

    fn step_interval(&self, dec: &Decision) {
        let adaptive = self.platform.config().adaptive_interval;
        let mut daemon = self.daemon.lock().unwrap();
        step_interval(&mut daemon, adaptive, dec);
    }

    pub fn snapshot(&self) -> serde_json::Value {
        let status = self.ctl.lock().unwrap().status();
        let daemon = self.daemon.lock().unwrap().clone();
        let samples: Vec<SamplePoint> = self.samples.lock().unwrap().iter().cloned().collect();
        let events: Vec<Event> = self.events.lock().unwrap().iter().cloned().collect();
        // 当前连接只做一次轻量查询，不触发扫描。
        let connection = self.platform.wifi().current().unwrap_or_default();
        let radio_on = self.platform.wifi().radio_on().unwrap_or(true);
        let now = chrono::Utc::now().timestamp_millis();
        serde_json::json!({
            "status": status,
            "daemon": daemon,
            "samples": samples,
            "events": events,
            "config": self.platform.config(),
            "config_path": self.cfg_path.display().to_string(),
            "log_path": self.log.path().map(|p| p.display().to_string()),
            "source_ip": self.platform.source_ip(),
            "connection": connection,
            "radio_on": radio_on,
            "tunnel_up": netif::any_tunnel_up(),
            "traffic": self.traffic_payload(now),
            "uptime_ms": now - self.started_ms,
        })
    }

    /// 当前连接加一次探测，供仪表盘顶部卡片用。
    pub fn status_now(&self) -> serde_json::Value {
        let radio = self.platform.wifi().radio_on().unwrap_or(true);
        let conn: Connection = self.platform.wifi().current().unwrap_or_default();
        let ip = self.platform.refresh_source_ip();
        let sample = self.platform.prober().probe_sync(&ip);
        serde_json::json!({
            "radio_on": radio,
            "connection": conn,
            "sample": sample,
            "source_ip": ip,
            "tunnel_up": netif::any_tunnel_up(),
        })
    }

    pub fn scan_now(&self) -> Result<serde_json::Value, String> {
        let st = policy::Reader::read(&self.platform)?;
        Ok(serde_json::json!({
            "radio_on": st.radio_on,
            "current": st.current,
            "visible": st.visible,
            "networks": st.networks,
        }))
    }

    pub fn rank_now(&self) -> Result<serde_json::Value, String> {
        let st = policy::Reader::read(&self.platform)?;
        let now = chrono::Utc::now().timestamp_millis();
        let cands = self.ctl.lock().unwrap().rank_public(&st, now);
        Ok(serde_json::json!({
            "current": st.current,
            "candidates": cands,
        }))
    }

    pub fn adapters(&self) -> Vec<AdapterInfo> {
        self.platform.wifi().adapters().unwrap_or_default()
    }
}

// ------------------------------------------------------------ 守护循环 ---

/// 用量占比落到哪个提醒档位：过 100% 是 100，过 80% 是 80，都不到是 0。
fn quota_level(ratio: f64) -> u32 {
    if ratio >= 1.0 {
        100
    } else if ratio >= 0.8 {
        80
    } else {
        0
    }
}

/// 限额提醒的正文。period 写「本月」或「今天」。
fn quota_body(ssid: &str, period: &str, used_gb: f64, others_gb: f64, limit_gb: f64) -> String {
    let mut body = format!("{ssid} {period}已用 {used_gb:.2} GB，限额 {limit_gb:.1} GB");
    if others_gb > 0.0 {
        body.push_str(&format!("（其中其它设备 {others_gb:.2} GB）"));
    }
    body
}

/// 守护线程故意不用 tokio 运行时：探测器内部会 `block_on` 自己的运行时，
/// 在另一个运行时的线程里调用会 panic。这里用阻塞的 recv_timeout 等间隔。
fn spawn_daemon(shared: Arc<Shared>, rx: mpsc::Receiver<Ctl>) -> Result<(), String> {
    std::thread::Builder::new()
        .name("wifipilot-daemon".into())
        .spawn(move || {
            let pending_change = Arc::new(AtomicBool::new(false));
            let changed = pending_change.clone();
            let tx = shared.ctl_tx.clone();
            let _watch = netif::ChangeWatch::new(move || {
                if !changed.swap(true, Ordering::AcqRel) {
                    let _ = tx.send(Ctl::NetworkChanged);
                }
            });
            let mut last_tick = Instant::now();
            let mut next_tick = last_tick;
            loop {
                match rx.recv_timeout(next_tick.saturating_duration_since(Instant::now())) {
                    Ok(Ctl::Stop) => {
                        if let Ok(conn) = shared.platform.wifi().current() {
                            shared.sample_traffic(&conn.ssid, chrono::Utc::now().timestamp_millis());
                        }
                        shared.flush_usage();
                        shared.log.close();
                        shared.app.exit(0);
                        break;
                    }
                    Ok(Ctl::NetworkChanged) => {
                        pending_change.store(false, Ordering::Release);
                        let d = shared.daemon.lock().unwrap();
                        if d.running && d.interval_ms > d.base_interval_ms {
                            next_tick = next_tick.min(last_tick + Duration::from_millis(d.base_interval_ms));
                        }
                        continue;
                    }
                    Ok(Ctl::Reschedule) => {
                        let d = shared.daemon.lock().unwrap();
                        next_tick = last_tick + Duration::from_millis(d.interval_ms);
                        continue;
                    }
                    Ok(Ctl::Tick) | Err(RecvTimeoutError::Timeout) => { run_tick(&shared); }
                    Err(RecvTimeoutError::Disconnected) => break,
                }
                last_tick = Instant::now();
                let wait_ms = shared.daemon.lock().unwrap().interval_ms;
                next_tick = last_tick + Duration::from_millis(wait_ms);
            }
        })
        .map(|_| ())
        .map_err(|e| format!("启动守护线程失败：{e}"))
}

pub(crate) fn run_tick(shared: &Shared) -> Option<Decision> {
    let (dec, ssid) = {
        let mut ctl = shared.ctl.lock().unwrap();
        let (running, dry_run) = {
            let d = shared.daemon.lock().unwrap();
            (d.running, d.dry_run)
        };
        if !running {
            return None;
        }
        let dec = ctl.tick(dry_run);
        shared.step_interval(&dec);
        (dec, ctl.current().to_string())
    };
    shared.record_decision(&dec, &ssid);
    Some(dec)
}

fn step_interval(daemon: &mut DaemonState, adaptive: bool, dec: &Decision) {
    let health = dec.sample.as_ref().map(|sample| sample.health);
    daemon.interval_ms = daemon.base_interval_ms;
    if !adaptive || dec.action != Action::None || dec.trigger != policy::Trigger::None {
        daemon.healthy_streak = 0;
        return;
    }
    if health != Some(Health::Healthy) {
        daemon.healthy_streak = 0;
        if health == Some(Health::Failed) {
            daemon.interval_ms = daemon.base_interval_ms.min(FAILURE_RECHECK_MS);
        }
        return;
    }
    daemon.healthy_streak = (daemon.healthy_streak + 1).min(ADAPTIVE_HEALTHY_TICKS);
    if daemon.healthy_streak == ADAPTIVE_HEALTHY_TICKS {
        daemon.interval_ms = daemon.base_interval_ms.max(QUIET_PROBE_INTERVAL_MS);
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn stable_policy_uses_quiet_interval_and_failures_restore_base() {
        let mut daemon = DaemonState {
            running: true, dry_run: false, base_interval_ms: 10_000, interval_ms: 10_000,
            healthy_streak: 0, last_decision: None, last_tick_ms: None,
        };
        let healthy = Decision { sample: Some(Sample { health: Health::Healthy, latency_ms: 30, reasons: vec![] }), ..Default::default() };
        for _ in 0..ADAPTIVE_HEALTHY_TICKS {
            step_interval(&mut daemon, false, &healthy);
        }
        assert_eq!(daemon.interval_ms, 10_000);
        for _ in 0..ADAPTIVE_HEALTHY_TICKS {
            step_interval(&mut daemon, true, &healthy);
        }
        assert_eq!(daemon.interval_ms, QUIET_PROBE_INTERVAL_MS);
        step_interval(&mut daemon, true, &Decision::default());
        assert_eq!((daemon.interval_ms, daemon.healthy_streak), (10_000, 0));
    }

    #[test]
    fn adaptive_rechecks_only_unconfirmed_failures() {
        let mut daemon = DaemonState {
            running: true, dry_run: false, base_interval_ms: 10_000, interval_ms: 30_000,
            healthy_streak: 3, last_decision: None, last_tick_ms: None,
        };
        let mut decision = Decision {
            sample: Some(Sample { health: Health::Failed, latency_ms: 0, reasons: vec![] }),
            ..Default::default()
        };
        step_interval(&mut daemon, true, &decision);
        assert_eq!((daemon.interval_ms, daemon.healthy_streak), (3000, 0));
        step_interval(&mut daemon, false, &decision);
        assert_eq!(daemon.interval_ms, 10_000);
        decision.trigger = policy::Trigger::HardDown;
        step_interval(&mut daemon, true, &decision);
        assert_eq!(daemon.interval_ms, 10_000);
        decision.trigger = policy::Trigger::None;
        daemon.base_interval_ms = 2000;
        step_interval(&mut daemon, true, &decision);
        assert_eq!(daemon.interval_ms, 2000);
    }

    #[test]
    fn matches_any_is_case_insensitive_substring() {
        let patterns = vec!["iPhone".to_string(), "热点".to_string()];
        assert!(matches_any("My iPhone 15", &patterns));
        assert!(matches_any("我的热点", &patterns));
        assert!(!matches_any("HomeWiFi", &patterns));
        assert!(!matches_any("HomeWiFi", &[]));
    }
}
