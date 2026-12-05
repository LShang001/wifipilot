//! 配置文件：%AppData%\wifipilot\config.json。
//!
//! 时长用秒或毫秒写进文件，保持可读可手改。写入是原子的（临时文件加重命名），
//! 中途崩溃不会留下半截 JSON。

use std::fs;
use std::path::{Path, PathBuf};
use std::time::Duration;

use serde::{Deserialize, Serialize};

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
    #[serde(default = "d_true")]
    pub adaptive_interval: bool,
    #[serde(default = "d_verify_timeout")]
    pub verify_timeout_sec: i32,
    #[serde(default)]
    pub networks: Vec<NetworkPolicy>,
    #[serde(default = "d_hotspot_patterns")]
    pub hotspot_patterns: Vec<String>,
    #[serde(default)]
    pub metered: Vec<String>,
    #[serde(default = "d_probes")]
    pub probes: Vec<Endpoint>,
    #[serde(default = "d_probe_timeout")]
    pub probe_timeout_sec: i32,
    #[serde(default)]
    pub log_path: String,
    /// 每个网络每月的流量限额。留空表示不限制。
    #[serde(default)]
    pub traffic_quotas: Vec<NetworkQuota>,
}

/// 某个网络的月流量限额。
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct NetworkQuota {
    pub ssid: String,
    /// 每月限额，单位 GB。0 表示不限制这个网络。
    #[serde(default)]
    pub monthly_gb: f64,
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
            adaptive_interval: true,
            verify_timeout_sec: d_verify_timeout(),
            networks: Vec::new(),
            hotspot_patterns: d_hotspot_patterns(),
            metered: Vec::new(),
            probes: d_probes(),
            probe_timeout_sec: d_probe_timeout(),
            log_path: String::new(),
            traffic_quotas: Vec::new(),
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

/// 日志放在本地目录：机器相关且不断增长，不该跟着漫游目录同步到别的机器。
pub fn default_log_path() -> PathBuf {
    match std::env::var("LOCALAPPDATA") {
        Ok(dir) => PathBuf::from(dir).join("wifipilot").join("logs").join("wifipilot.jsonl"),
        Err(_) => PathBuf::from("wifipilot.jsonl"),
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
        let tmp = path.with_extension("json.tmp");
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
            verify_timeout: Duration::from_secs(self.verify_timeout_sec.max(1) as u64),
            networks: self.networks.clone(),
        }
    }

    /// 同时校验文件字段与推导出的策略配置。
    pub fn validate(&self) -> Result<(), String> {
        if self.probe_timeout_sec <= 0 {
            return Err("probe_timeout_sec 必须为正".into());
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
                return Err(format!("网络 {} 的流量限额不能为负", q.ssid));
            }
            if seen.insert(q.ssid.to_lowercase(), ()).is_some() {
                return Err(format!("网络 {} 的流量限额重复", q.ssid));
            }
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
    fn default_config_is_valid() {
        let f = File::default();
        assert!(f.validate().is_ok());
        assert_eq!(f.policy().hard_fail_threshold, 3);
        assert!(f.policy().exclude_hotspot);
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
            NetworkQuota { ssid: "Home".into(), monthly_gb: 20.0 },
            NetworkQuota { ssid: "Backup".into(), monthly_gb: 0.0 },
        ];
        assert_eq!(f.quota_gb("home"), Some(20.0));
        assert_eq!(f.quota_gb("Home"), Some(20.0));
        // 限额写 0 等于不限制。
        assert_eq!(f.quota_gb("Backup"), None);
        assert_eq!(f.quota_gb("Other"), None);
    }

    #[test]
    fn negative_and_duplicate_quotas_are_rejected() {
        let mut f = File::default();
        f.traffic_quotas = vec![NetworkQuota { ssid: "Home".into(), monthly_gb: -1.0 }];
        assert!(f.validate().is_err());

        let mut f = File::default();
        f.traffic_quotas = vec![
            NetworkQuota { ssid: "Home".into(), monthly_gb: 10.0 },
            NetworkQuota { ssid: "home".into(), monthly_gb: 20.0 },
        ];
        assert!(f.validate().is_err());
    }
}
