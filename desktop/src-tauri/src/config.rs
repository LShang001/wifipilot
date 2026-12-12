//! 配置文件：%AppData%\wifipilot\config.json。
//!
//! 时长用秒或毫秒写进文件，保持可读可手改。写入是原子的（临时文件加重命名），
//! 中途崩溃不会留下半截 JSON。

use std::fs;
use std::path::{Path, PathBuf};
use std::time::Duration;

use serde::{Deserialize, Deserializer, Serialize};

use crate::policy::{self, NetworkPolicy};
use crate::probe::{self, Endpoint};

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct File {
    #[serde(default)]
    pub interface: String,
    #[serde(default = "d_check_interval")]
    pub check_interval_sec: i32,
    #[serde(default = "d_hard_fail")]
    pub hard_fail_threshold: i32,
    #[serde(default = "d_intermittent_threshold")]
    pub intermittent_threshold: i32,
    #[serde(default = "d_intermittent_window")]
    pub intermittent_window: i32,
    #[serde(default = "d_slow_window")]
    pub slow_window_sec: i32,
    #[serde(default = "d_slow_latency")]
    pub slow_latency_ms: i32,
    #[serde(default = "d_cooldown")]
    pub cooldown_sec: i32,
    #[serde(default = "d_min_gap")]
    pub min_switch_gap_sec: i32,
    #[serde(default)]
    pub failback: bool,
    #[serde(default = "d_failback_stable")]
    pub failback_stable_sec: i32,
    #[serde(default = "d_backoff_base")]
    pub backoff_base_sec: i32,
    #[serde(default = "d_backoff_max")]
    pub backoff_max_sec: i32,
    #[serde(default = "d_true")]
    pub exclude_hotspot: bool,
    #[serde(default = "d_true")]
    pub exclude_metered: bool,
    #[serde(default = "d_true")]
    pub recover_disconnected: bool,
    #[serde(default)]
    pub auto_enable_radio: bool,
    #[serde(default = "d_true")]
    pub adaptive_interval: bool,
    #[serde(default = "d_verify_timeout")]
    pub verify_timeout_sec: i32,
    #[serde(default)]
    #[serde(deserialize_with = "null_as_empty")]
    pub networks: Vec<NetworkPolicy>,
    #[serde(default = "d_hotspot_patterns")]
    #[serde(deserialize_with = "null_as_empty")]
    pub hotspot_patterns: Vec<String>,
    #[serde(default)]
    #[serde(deserialize_with = "null_as_empty")]
    pub metered: Vec<String>,
    #[serde(default = "d_probes")]
    #[serde(deserialize_with = "null_as_empty")]
    pub probes: Vec<Endpoint>,
    #[serde(default = "d_probe_timeout")]
    pub probe_timeout_sec: i32,
    #[serde(default)]
    pub log_path: String,
    /// 每个网络每月的流量限额。留空表示不限制。
    #[serde(default)]
    pub traffic_quotas: Vec<NetworkQuota>,
    /// 日限额每天在哪个时刻清零，写成「HH:MM」，按本机时间算。
    /// 运营商或随身 WiFi 的日租不一定从零点起算，这里跟着它对齐。
    #[serde(default = "d_daily_reset_time")]
    pub daily_reset_time: String,
    /// 发现新版本时自动下载、验签、覆盖安装并重启。关掉后只在设置页和通知里提示。
    #[serde(default = "d_true")]
    pub auto_update: bool,
    /// 自动安装允许进行的本地时间段，写成「HH:MM-HH:MM」。
    /// 默认 `00:00-00:00` 表示不限：发现新版本就装。
    /// 想只在自己不用电脑的时候装（例如只在凌晨），把它改成 `01:00-05:00` 之类即可。
    #[serde(default = "d_auto_update_window")]
    pub auto_update_window: String,
    #[serde(flatten)]
    extra: std::collections::BTreeMap<String, serde_json::Value>,
}

/// 某个网络的流量限额。
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct NetworkQuota {
    pub ssid: String,
    /// 每月限额，单位 GB。0 表示不限制这个网络。
    #[serde(default)]
    pub monthly_gb: f64,
    /// 每天限额，单位 GB。0 表示不限制这个网络。
    #[serde(default)]
    pub daily_gb: f64,
}

fn null_as_empty<'de, D, T>(input: D) -> Result<Vec<T>, D::Error>
where
    D: Deserializer<'de>,
    T: Deserialize<'de>,
{
    Ok(Option::<Vec<T>>::deserialize(input)?.unwrap_or_default())
}

fn d_check_interval() -> i32 { 10 }
fn d_hard_fail() -> i32 { 3 }
fn d_intermittent_threshold() -> i32 { 6 }
fn d_intermittent_window() -> i32 { 20 }
fn d_slow_window() -> i32 { 120 }
fn d_slow_latency() -> i32 { 2500 }
fn d_cooldown() -> i32 { 60 }
fn d_min_gap() -> i32 { 15 }
fn d_failback_stable() -> i32 { 300 }
fn d_backoff_base() -> i32 { 30 }
fn d_backoff_max() -> i32 { 1800 }
fn d_true() -> bool { true }
fn d_verify_timeout() -> i32 { 30 }
fn d_probe_timeout() -> i32 { 5 }
fn d_daily_reset_time() -> String { "00:00".to_string() }
fn d_auto_update_window() -> String { "00:00-00:00".to_string() }

/// 把「HH:MM-HH:MM」解析成两个从零点起的分钟数。格式不对返回 None。
pub fn parse_window(s: &str) -> Option<(u32, u32)> {
    let (start, end) = s.trim().split_once('-')?;
    let start = parse_hhmm(start)?;
    let end = parse_hhmm(end)?;
    Some((start, end))
}

/// 给定「现在多少分钟」，判断是否落在时间窗内。
/// 起止相等视为全天；起点晚于终点表示跨零点（例如 23:00-01:00）。
pub fn in_window(now_minutes: u32, start: u32, end: u32) -> bool {
    if start == end {
        return true;
    }
    if start < end {
        now_minutes >= start && now_minutes < end
    } else {
        now_minutes >= start || now_minutes < end
    }
}

/// 把「HH:MM」解析成从零点起的分钟数。格式不对返回 None。
pub fn parse_hhmm(s: &str) -> Option<u32> {
    let (h, m) = s.trim().split_once(':')?;
    let h: u32 = h.trim().parse().ok()?;
    let m: u32 = m.trim().parse().ok()?;
    if h > 23 || m > 59 {
        return None;
    }
    Some(h * 60 + m)
}

fn d_hotspot_patterns() -> Vec<String> {
    [
        "iPhone", "iPad", "Android", "Hotspot", "热点", "Personal Hotspot", "HUAWEI", "Xiaomi", "Redmi",
        "realme", "OPPO", "vivo", "Galaxy", "Honor", "HONOR", "OnePlus", "Pixel", "P40", "Mate", "NOVA",
    ]
    .iter()
    .map(|s| s.to_string())
    .collect()
}

fn d_probes() -> Vec<Endpoint> {
    probe::default_endpoints()
}

impl Default for File {
    fn default() -> Self {
        File {
            interface: String::new(),
            check_interval_sec: d_check_interval(),
            hard_fail_threshold: d_hard_fail(),
            intermittent_threshold: d_intermittent_threshold(),
            intermittent_window: d_intermittent_window(),
            slow_window_sec: d_slow_window(),
            slow_latency_ms: d_slow_latency(),
            cooldown_sec: d_cooldown(),
            min_switch_gap_sec: d_min_gap(),
            failback: false,
            failback_stable_sec: d_failback_stable(),
            backoff_base_sec: d_backoff_base(),
            backoff_max_sec: d_backoff_max(),
            exclude_hotspot: true,
            exclude_metered: true,
            recover_disconnected: true,
            auto_enable_radio: false,
            adaptive_interval: true,
            verify_timeout_sec: d_verify_timeout(),
            networks: Vec::new(),
            hotspot_patterns: d_hotspot_patterns(),
            metered: Vec::new(),
            probes: d_probes(),
            probe_timeout_sec: d_probe_timeout(),
            log_path: String::new(),
            traffic_quotas: Vec::new(),
            daily_reset_time: d_daily_reset_time(),
            auto_update: true,
            auto_update_window: d_auto_update_window(),
            extra: Default::default(),
        }
    }
}

/// 配置放在漫游目录：文件小、可手改，跟着用户配置走。
pub fn default_path() -> PathBuf {
    match std::env::var("APPDATA") {
        Ok(dir) => PathBuf::from(dir).join("wifipilot").join("config.json"),
        Err(_) => PathBuf::from("wifipilot.json"),
    }
}

/// 日志目录。原来放在 %LocalAppData%\wifipilot\logs，但桌面版的安装目录也叫
/// %LocalAppData%\WiFiPilot，Windows 路径不分大小写，日志就落进了程序目录，
/// 卸载时容易被一起删掉。挪到 %AppData%\wifipilot\logs，和配置同根。
pub fn default_log_path() -> PathBuf {
    match std::env::var("APPDATA") {
        Ok(dir) => PathBuf::from(dir).join("wifipilot").join("logs").join("wifipilot.jsonl"),
        Err(_) => PathBuf::from("wifipilot.jsonl"),
    }
}

/// 旧版日志路径，只用于把历史日志搬一次。
pub fn legacy_log_path() -> Option<PathBuf> {
    match std::env::var("LOCALAPPDATA") {
        Ok(dir) => Some(PathBuf::from(dir).join("wifipilot").join("logs").join("wifipilot.jsonl")),
        Err(_) => None,
    }
}

/// 把旧位置的日志搬到新位置。新文件已存在时不覆盖；搬完删掉旧文件，
/// 旧目录空了就一并删掉，免得在安装目录里留个空壳。
pub fn migrate_legacy_log() {
    let Some(old) = legacy_log_path() else { return };
    migrate_log_file(&old, &default_log_path());
}

/// 迁移的实际动作。拆出来是为了能在测试里直接喂两个临时路径。
fn migrate_log_file(old: &Path, new: &Path) {
    if new.exists() || !old.exists() {
        return;
    }
    if let Some(dir) = new.parent() {
        if fs::create_dir_all(dir).is_err() {
            return;
        }
    }
    if fs::rename(old, new).is_err() && fs::copy(old, new).is_err() {
        return;
    }
    let _ = fs::remove_file(old);
    if let Some(dir) = old.parent() {
        let _ = fs::remove_dir(dir);
    }
}

impl File {
    /// 读配置。文件不存在时返回默认值。
    pub fn load(path: &Path) -> Result<File, String> {
        let mut f = File::default();
        let bytes = match fs::read(path) {
            Ok(b) => b,
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok(f),
            Err(e) => return Err(format!("读取 {} 失败：{e}", path.display())),
        };
        f = serde_json::from_slice(&bytes).map_err(|e| format!("解析 {} 失败：{e}", path.display()))?;
        Ok(f)
    }

    /// 原子写入配置。
    pub fn save(&self, path: &Path) -> Result<(), String> {
        if let Some(dir) = path.parent() {
            fs::create_dir_all(dir).map_err(|e| format!("创建目录 {} 失败：{e}", dir.display()))?;
        }
        let mut body = serde_json::to_vec_pretty(self).map_err(|e| format!("序列化配置失败：{e}"))?;
        body.push(b'\n');
        // Use a different staging name from the CLI and from other app instances.
        static NEXT_SAVE: std::sync::atomic::AtomicU64 = std::sync::atomic::AtomicU64::new(0);
        let seq = NEXT_SAVE.fetch_add(1, std::sync::atomic::Ordering::Relaxed);
        let tmp = path.with_extension(format!("json.{}.{seq}.tmp", std::process::id()));
        fs::write(&tmp, &body).map_err(|e| format!("写临时文件失败：{e}"))?;
        if let Err(e) = fs::rename(&tmp, path) {
            let _ = fs::remove_file(&tmp);
            return Err(format!("替换 {} 失败：{e}", path.display()));
        }
        Ok(())
    }

    /// 转成策略层的配置。
    pub fn policy(&self) -> policy::Config {
        policy::Config {
            check_interval: Duration::from_secs(self.check_interval_sec.max(1) as u64),
            hard_fail_threshold: self.hard_fail_threshold,
            intermittent_threshold: self.intermittent_threshold,
            intermittent_window: self.intermittent_window.max(1) as usize,
            slow_window: Duration::from_secs(self.slow_window_sec.max(1) as u64),
            slow_latency: Duration::from_millis(self.slow_latency_ms.max(1) as u64),
            cooldown: Duration::from_secs(self.cooldown_sec.max(0) as u64),
            min_switch_gap: Duration::from_secs(self.min_switch_gap_sec.max(0) as u64),
            failback: self.failback,
            failback_stable: Duration::from_secs(self.failback_stable_sec.max(0) as u64),
            backoff_base: Duration::from_secs(self.backoff_base_sec.max(1) as u64),
            backoff_max: Duration::from_secs(self.backoff_max_sec.max(1) as u64),
            exclude_hotspot: self.exclude_hotspot,
            exclude_metered: self.exclude_metered,
            recover_disconnected: self.recover_disconnected,
            auto_enable_radio: self.auto_enable_radio,
            verify_timeout: Duration::from_secs(self.verify_timeout_sec.max(1) as u64),
            networks: self.networks.clone(),
        }
    }

    /// 读配置。文件坏了不静默丢配置：改名留底后用默认值继续跑，返回一条可写进日志的说明。
    /// 返回值第二项非空表示发生过恢复，调用方应把它记进日志。
    pub fn load_or_recover(path: &Path) -> (File, Option<String>) {
        match File::load(path) {
            Ok(f) => (f, None),
            Err(e) => {
                let backup = path.with_extension(format!(
                    "json.bad-{}",
                    chrono::Local::now().format("%Y%m%d%H%M%S%f")
                ));
                let moved = std::fs::rename(path, &backup).is_ok();
                let mut note = format!("配置读取失败（{e}），已按默认配置启动");
                if moved {
                    note.push_str(&format!("，原文件留底在 {}", backup.display()));
                }
                (File::default(), Some(note))
            }
        }
    }

    /// 同时校验文件字段与推导出的策略配置。
    ///
    /// 数值一律「拒绝」而不是悄悄夹到边界：写错一个 0 被改成 1 秒，
    /// 会退化成每秒一次全量扫描，比直接报错难查得多。
    pub fn validate(&self) -> Result<(), String> {
        if !(1..=3600).contains(&self.check_interval_sec) {
            return Err(format!("check_interval_sec 必须在 1 到 3600 之间，现在是 {}", self.check_interval_sec));
        }
        if !(1..=100).contains(&self.hard_fail_threshold) {
            return Err(format!("hard_fail_threshold 必须在 1 到 100 之间，现在是 {}", self.hard_fail_threshold));
        }
        if !(1..=200).contains(&self.intermittent_window) {
            return Err(format!("intermittent_window 必须在 1 到 200 之间，现在是 {}", self.intermittent_window));
        }
        if self.intermittent_threshold < 1 || self.intermittent_threshold > self.intermittent_window {
            return Err("intermittent_threshold 必须在 1 到 intermittent_window 之间".into());
        }
        if !(1..=86_400).contains(&self.slow_window_sec) {
            return Err(format!("slow_window_sec 必须在 1 到 86400 之间，现在是 {}", self.slow_window_sec));
        }
        if !(1..=60_000).contains(&self.slow_latency_ms) {
            return Err(format!("slow_latency_ms 必须在 1 到 60000 之间，现在是 {}", self.slow_latency_ms));
        }
        if !(0..=86_400).contains(&self.cooldown_sec) {
            return Err(format!("cooldown_sec 必须在 0 到 86400 之间，现在是 {}", self.cooldown_sec));
        }
        if !(0..=3600).contains(&self.min_switch_gap_sec) {
            return Err(format!("min_switch_gap_sec 必须在 0 到 3600 之间，现在是 {}", self.min_switch_gap_sec));
        }
        if !(0..=86_400).contains(&self.failback_stable_sec) {
            return Err(format!("failback_stable_sec 必须在 0 到 86400 之间，现在是 {}", self.failback_stable_sec));
        }
        if !(1..=3600).contains(&self.backoff_base_sec) {
            return Err(format!("backoff_base_sec 必须在 1 到 3600 之间，现在是 {}", self.backoff_base_sec));
        }
        if self.backoff_max_sec < self.backoff_base_sec || self.backoff_max_sec > 86_400 {
            return Err(format!(
                "backoff_max_sec 必须在 {} 到 86400 之间，现在是 {}",
                self.backoff_base_sec, self.backoff_max_sec
            ));
        }
        if !(1..=600).contains(&self.verify_timeout_sec) {
            return Err(format!("verify_timeout_sec 必须在 1 到 600 之间，现在是 {}", self.verify_timeout_sec));
        }
        if !(1..=60).contains(&self.probe_timeout_sec) {
            return Err(format!("probe_timeout_sec 必须在 1 到 60 之间，现在是 {}", self.probe_timeout_sec));
        }
        for p in &self.probes {
            if p.url.is_empty() {
                return Err("探测端点地址不能为空".into());
            }
        }
        let mut seen: std::collections::HashMap<String, ()> = std::collections::HashMap::new();
        for q in &self.traffic_quotas {
            if q.ssid.is_empty() {
                return Err("流量限额的网络名称不能为空".into());
            }
            if q.monthly_gb < 0.0 {
                return Err(format!("网络 {} 的月流量限额不能为负", q.ssid));
            }
            if q.daily_gb < 0.0 {
                return Err(format!("网络 {} 的日流量限额不能为负", q.ssid));
            }
            if seen.insert(q.ssid.to_lowercase(), ()).is_some() {
                return Err(format!("网络 {} 的流量限额重复", q.ssid));
            }
        }
        if parse_hhmm(&self.daily_reset_time).is_none() {
            return Err(format!(
                "daily_reset_time 要写成「HH:MM」（00:00 到 23:59），现在是 {}",
                self.daily_reset_time
            ));
        }
        if parse_window(&self.auto_update_window).is_none() {
            return Err(format!(
                "auto_update_window 要写成「HH:MM-HH:MM」，现在是 {}",
                self.auto_update_window
            ));
        }
        self.policy().validate()
    }

    /// 某个网络设的月流量限额（GB）。没设返回 None。
    pub fn quota_gb(&self, ssid: &str) -> Option<f64> {
        self.traffic_quotas
            .iter()
            .find(|q| q.ssid.eq_ignore_ascii_case(ssid) || q.ssid == ssid)
            .map(|q| q.monthly_gb)
            .filter(|gb| *gb > 0.0)
    }

    /// 某个网络设的日流量限额（GB）。没设返回 None。
    pub fn daily_gb(&self, ssid: &str) -> Option<f64> {
        self.traffic_quotas
            .iter()
            .find(|q| q.ssid.eq_ignore_ascii_case(ssid) || q.ssid == ssid)
            .map(|q| q.daily_gb)
            .filter(|gb| *gb > 0.0)
    }

    /// 日限额每天清零的时刻，从零点起的分钟数。写坏了按零点算。
    pub fn daily_reset_minutes(&self) -> u32 {
        parse_hhmm(&self.daily_reset_time).unwrap_or(0)
    }

    /// 自动安装时间窗，两个从零点起的分钟数。写坏了返回 None（调用方按不自动安装处理）。
    pub fn auto_update_window_minutes(&self) -> Option<(u32, u32)> {
        parse_window(&self.auto_update_window)
    }

    pub fn probe_options(&self) -> probe::Options {
        probe::Options {
            endpoints: if self.probes.is_empty() { probe::default_endpoints() } else { self.probes.clone() },
            timeout: Duration::from_secs(self.probe_timeout_sec.max(1) as u64),
            slow_latency: Duration::from_millis(self.slow_latency_ms.max(1) as u64),
            fast_endpoints: 2,
        }
    }

    pub fn log_path(&self) -> PathBuf {
        if self.log_path.is_empty() {
            default_log_path()
        } else {
            PathBuf::from(&self.log_path)
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn reads_legacy_cli_null_lists_and_keeps_extra_fields() {
        let fixture = r#"{"networks":null,"metered":null,"traffic_quotas":[{"ssid":"A","monthly_gb":7}],"auto_update":false,"future_option":true}"#;
        let file: File = serde_json::from_str(fixture).unwrap();
        assert!(file.networks.is_empty() && file.metered.is_empty());
        assert_eq!(file.quota_gb("A"), Some(7.0));
        assert!(!file.auto_update);
        let saved = serde_json::to_value(&file).unwrap();
        assert_eq!(saved["future_option"], true);
        assert_eq!(saved["networks"], serde_json::json!([]));
    }

    #[test]
    fn radio_recovery_requires_explicit_opt_in() {
        let old: File = serde_json::from_str(r#"{"recover_disconnected":true}"#).unwrap();
        assert!(!old.policy().auto_enable_radio);
        let enabled: File = serde_json::from_str(r#"{"auto_enable_radio":true}"#).unwrap();
        assert!(enabled.policy().auto_enable_radio);
    }

    #[test]
    fn default_config_is_valid() {
        let f = File::default();
        assert!(f.validate().is_ok());
        assert_eq!(f.policy().hard_fail_threshold, 3);
        assert!(f.policy().exclude_hotspot);
        assert_eq!(f.auto_update_window, "00:00-00:00");
        assert!(f.auto_update);
    }

    #[test]
    fn update_window_parses_and_wraps_midnight() {
        assert_eq!(parse_window("01:00-05:00"), Some((60, 300)));
        assert_eq!(parse_window(" 23:30 - 01:15 "), Some((1410, 75)));
        assert_eq!(parse_window("00:00-00:00"), Some((0, 0)));
        assert_eq!(parse_window("25:00-05:00"), None);
        assert_eq!(parse_window("01:00"), None);
        assert_eq!(parse_window(""), None);
    }

    #[test]
    fn update_window_boundaries() {
        // 起止相等表示全天。
        assert!(in_window(0, 0, 0));
        assert!(in_window(1439, 0, 0));
        // 普通区间含起点、不含终点。
        assert!(in_window(60, 60, 300));
        assert!(!in_window(59, 60, 300));
        assert!(!in_window(300, 60, 300));
        // 跨零点。
        assert!(in_window(1430, 1410, 75));
        assert!(in_window(10, 1410, 75));
        assert!(!in_window(600, 1410, 75));
    }

    #[test]
    fn validate_rejects_zero_and_out_of_range_instead_of_clamping() {
        // 桌面版以前会把这些值静默夹到 1，结果 1 秒一次全量扫描。
        let cases: Vec<(&str, Box<dyn Fn(&mut File)>)> = vec![
            ("check_interval_sec", Box::new(|f: &mut File| f.check_interval_sec = 0)),
            ("hard_fail_threshold", Box::new(|f: &mut File| f.hard_fail_threshold = 0)),
            ("intermittent_window", Box::new(|f: &mut File| f.intermittent_window = 0)),
            ("slow_window_sec", Box::new(|f: &mut File| f.slow_window_sec = 0)),
            ("slow_latency_ms", Box::new(|f: &mut File| f.slow_latency_ms = 0)),
            ("backoff_base_sec", Box::new(|f: &mut File| f.backoff_base_sec = 0)),
            ("verify_timeout_sec", Box::new(|f: &mut File| f.verify_timeout_sec = 0)),
            ("probe_timeout_sec", Box::new(|f: &mut File| f.probe_timeout_sec = 0)),
            ("check_interval_sec 上限", Box::new(|f: &mut File| f.check_interval_sec = 100_000)),
            ("auto_update_window", Box::new(|f: &mut File| f.auto_update_window = "晚上".into())),
        ];
        for (name, mutate) in cases {
            let mut f = File::default();
            mutate(&mut f);
            assert!(f.validate().is_err(), "{name} 非法时 validate 必须报错");
        }
    }

    #[test]
    fn load_or_recover_keeps_the_broken_file() {
        let dir = std::env::temp_dir().join("wifipilot-config-recover");
        let _ = fs::remove_dir_all(&dir);
        fs::create_dir_all(&dir).unwrap();
        let path = dir.join("config.json");
        fs::write(&path, b"{broken").unwrap();

        let (f, note) = File::load_or_recover(&path);
        assert_eq!(f.check_interval_sec, File::default().check_interval_sec);
        assert!(note.is_some(), "恢复时要给出一条可写日志的说明");
        assert!(!path.exists(), "坏文件应改名留底");
        let backups: Vec<_> = fs::read_dir(&dir)
            .unwrap()
            .filter_map(|e| e.ok())
            .filter(|e| e.file_name().to_string_lossy().contains("config.json.bad-"))
            .collect();
        assert_eq!(backups.len(), 1);
        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn missing_file_yields_defaults() {
        let f = File::load(Path::new("Z:/definitely/not/here.json")).unwrap();
        assert_eq!(f.check_interval_sec, 10);
    }

    #[test]
    fn partial_json_keeps_defaults_for_missing_fields() {
        let dir = std::env::temp_dir().join("wifipilot-cfg-test");
        fs::create_dir_all(&dir).unwrap();
        let path = dir.join("partial.json");
        fs::write(&path, br#"{"hard_fail_threshold": 5}"#).unwrap();
        let f = File::load(&path).unwrap();
        assert_eq!(f.hard_fail_threshold, 5);
        assert_eq!(f.check_interval_sec, 10);
        assert!(f.exclude_hotspot);
        let _ = fs::remove_file(&path);
    }

    #[test]
    fn save_and_load_round_trip() {
        let dir = std::env::temp_dir().join("wifipilot-cfg-test");
        fs::create_dir_all(&dir).unwrap();
        let path = dir.join("roundtrip.json");
        let mut f = File::default();
        f.hard_fail_threshold = 7;
        f.networks = vec![NetworkPolicy { ssid: "Main".into(), priority: 0, enabled: true }];
        f.save(&path).unwrap();
        let back = File::load(&path).unwrap();
        assert_eq!(back.hard_fail_threshold, 7);
        assert_eq!(back.networks.len(), 1);
        assert_eq!(back.networks[0].ssid, "Main");
        let _ = fs::remove_file(&path);
    }

    #[test]
    fn invalid_values_are_rejected() {
        let mut f = File::default();
        f.probe_timeout_sec = 0;
        assert!(f.validate().is_err());

        let mut f = File::default();
        f.hard_fail_threshold = 0;
        assert!(f.validate().is_err());

        let mut f = File::default();
        f.probes = vec![Endpoint { url: String::new(), status: 0, body: String::new() }];
        assert!(f.validate().is_err());
    }

    #[test]
    fn quota_lookup_is_case_insensitive_and_skips_zero() {
        let mut f = File::default();
        f.traffic_quotas = vec![
            NetworkQuota { ssid: "Home".into(), monthly_gb: 20.0, daily_gb: 2.0 },
            NetworkQuota { ssid: "Backup".into(), monthly_gb: 0.0, daily_gb: 0.0 },
        ];
        assert_eq!(f.quota_gb("home"), Some(20.0));
        assert_eq!(f.quota_gb("Home"), Some(20.0));
        assert_eq!(f.daily_gb("home"), Some(2.0));
        assert_eq!(f.daily_gb("Home"), Some(2.0));
        // 限额写 0 等于不限制。
        assert_eq!(f.quota_gb("Backup"), None);
        assert_eq!(f.daily_gb("Backup"), None);
        assert_eq!(f.quota_gb("Other"), None);
        assert_eq!(f.daily_gb("Other"), None);
    }

    #[test]
    fn negative_and_duplicate_quotas_are_rejected() {
        let mut f = File::default();
        f.traffic_quotas = vec![NetworkQuota { ssid: "Home".into(), monthly_gb: -1.0, daily_gb: 0.0 }];
        assert!(f.validate().is_err());

        let mut f = File::default();
        f.traffic_quotas = vec![NetworkQuota { ssid: "Home".into(), monthly_gb: 10.0, daily_gb: -0.5 }];
        assert!(f.validate().is_err());

        let mut f = File::default();
        f.traffic_quotas = vec![
            NetworkQuota { ssid: "Home".into(), monthly_gb: 10.0, daily_gb: 1.0 },
            NetworkQuota { ssid: "home".into(), monthly_gb: 20.0, daily_gb: 2.0 },
        ];
        assert!(f.validate().is_err());
    }

    #[test]
    fn daily_reset_time_is_parsed_and_validated() {
        assert_eq!(parse_hhmm("00:00"), Some(0));
        assert_eq!(parse_hhmm("04:30"), Some(270));
        assert_eq!(parse_hhmm(" 23:59 "), Some(23 * 60 + 59));
        assert_eq!(parse_hhmm("24:00"), None);
        assert_eq!(parse_hhmm("4:60"), None);
        assert_eq!(parse_hhmm("凌晨"), None);
        assert_eq!(parse_hhmm(""), None);

        let mut f = File::default();
        assert_eq!(f.daily_reset_minutes(), 0);
        f.daily_reset_time = "04:00".into();
        assert_eq!(f.daily_reset_minutes(), 240);
        assert!(f.validate().is_ok());

        f.daily_reset_time = "25:00".into();
        assert!(f.validate().is_err());
        // 写坏了也不能把日界算歪，按零点兜底。
        assert_eq!(f.daily_reset_minutes(), 0);
    }

    #[test]
    fn daily_reset_time_defaults_when_missing_from_json() {
        let dir = std::env::temp_dir().join("wifipilot-cfg-reset-test");
        fs::create_dir_all(&dir).unwrap();
        let path = dir.join("noreset.json");
        fs::write(&path, br#"{"hard_fail_threshold": 4}"#).unwrap();
        let f = File::load(&path).unwrap();
        assert_eq!(f.daily_reset_time, "00:00");
        assert_eq!(f.daily_reset_minutes(), 0);
        let _ = fs::remove_file(&path);
    }

    #[test]
    fn migrates_legacy_log_and_removes_empty_dir() {
        let root = std::env::temp_dir().join("wifipilot-log-migrate");
        let _ = fs::remove_dir_all(&root);
        let old_dir = root.join("local").join("logs");
        let new_path = root.join("roaming").join("logs").join("wifipilot.jsonl");
        fs::create_dir_all(&old_dir).unwrap();
        let old_path = old_dir.join("wifipilot.jsonl");
        fs::write(&old_path, b"{\"kind\":\"update\"}\n").unwrap();

        migrate_log_file(&old_path, &new_path);

        assert_eq!(fs::read(&new_path).unwrap(), b"{\"kind\":\"update\"}\n");
        assert!(!old_path.exists());
        assert!(!old_dir.exists(), "旧目录空了要一起删掉");
        let _ = fs::remove_dir_all(&root);
    }

    #[test]
    fn migrate_keeps_existing_new_log_untouched() {
        let root = std::env::temp_dir().join("wifipilot-log-migrate-keep");
        let _ = fs::remove_dir_all(&root);
        let old_path = root.join("local").join("wifipilot.jsonl");
        let new_path = root.join("roaming").join("wifipilot.jsonl");
        fs::create_dir_all(old_path.parent().unwrap()).unwrap();
        fs::create_dir_all(new_path.parent().unwrap()).unwrap();
        fs::write(&old_path, b"old\n").unwrap();
        fs::write(&new_path, b"new\n").unwrap();

        migrate_log_file(&old_path, &new_path);

        assert_eq!(fs::read(&new_path).unwrap(), b"new\n", "不能覆盖已有日志");
        assert_eq!(fs::read(&old_path).unwrap(), b"old\n", "旧文件也不动");
        let _ = fs::remove_dir_all(&root);
    }

    #[test]
    fn migrate_does_nothing_when_legacy_missing() {
        let root = std::env::temp_dir().join("wifipilot-log-migrate-none");
        let _ = fs::remove_dir_all(&root);
        let old_path = root.join("local").join("wifipilot.jsonl");
        let new_path = root.join("roaming").join("logs").join("wifipilot.jsonl");

        migrate_log_file(&old_path, &new_path);

        assert!(!new_path.exists(), "没有旧日志就别建空文件");
        assert!(!new_path.parent().unwrap().exists(), "也别建空目录");
        let _ = fs::remove_dir_all(&root);
    }
}
