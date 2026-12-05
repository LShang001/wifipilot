//! 流量累计与限额。
//!
//! 网卡给的是「开机以来」的累计字节数，这里把它折成按网络、按日、按月的用量：
//! 每次采样与上一次相减得增量，增量记到当前关联的网络名下。计数器回绕（网卡重置或
//! 系统重启）时把当前读数整体算作增量；第一次采样只记基线，不把开机以来的历史算进来。

use std::collections::{BTreeMap, HashMap};
use std::fs;
use std::path::Path;

use serde::{Deserialize, Serialize};

use crate::traffic::Counters;

/// 上一次采样的原始读数，用来算增量。
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct LastSample {
    pub ssid: String,
    pub in_bytes: u64,
    pub out_bytes: u64,
    pub at_ms: i64,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct Usage {
    /// 每个网络的历史总量。
    #[serde(default)]
    pub total_by_ssid: HashMap<String, u64>,
    /// 每月每个网络的用量，键是「YYYY-MM|网络名」。
    #[serde(default)]
    pub month_by_ssid: HashMap<String, u64>,
    /// 每日总用量，键是「YYYY-MM-DD」。
    #[serde(default)]
    pub days: BTreeMap<String, u64>,
    #[serde(default)]
    pub last: Option<LastSample>,
    /// 已经提醒过的额度档位，避免每次评估都弹一遍。
    #[serde(default)]
    pub warned: HashMap<String, String>,
}

fn local_date(ms: i64) -> Option<chrono::DateTime<chrono::Local>> {
    chrono::DateTime::from_timestamp_millis(ms).map(|dt| dt.with_timezone(&chrono::Local))
}

pub fn day_key(ms: i64) -> String {
    local_date(ms)
        .map(|d| d.format("%Y-%m-%d").to_string())
        .unwrap_or_default()
}

pub fn month_key(ms: i64) -> String {
    local_date(ms)
        .map(|d| d.format("%Y-%m").to_string())
        .unwrap_or_default()
}

impl Usage {
    pub fn load(path: &Path) -> Usage {
        match fs::read(path) {
            Ok(bytes) => serde_json::from_slice(&bytes).unwrap_or_default(),
            Err(_) => Usage::default(),
        }
    }

    /// 原子写入：先写临时文件再改名，中途崩溃不会留下半截 JSON。
    pub fn save(&self, path: &Path) -> Result<(), String> {
        if let Some(dir) = path.parent() {
            fs::create_dir_all(dir).map_err(|e| format!("创建目录 {} 失败：{e}", dir.display()))?;
        }
        let mut body = serde_json::to_vec_pretty(self).map_err(|e| format!("序列化用量失败：{e}"))?;
        body.push(b'\n');
        let tmp = path.with_extension("json.tmp");
        fs::write(&tmp, &body).map_err(|e| format!("写临时文件失败：{e}"))?;
        if let Err(e) = fs::rename(&tmp, path) {
            let _ = fs::remove_file(&tmp);
            return Err(format!("替换 {} 失败：{e}", path.display()));
        }
        Ok(())
    }

    /// 记一次采样，返回这次算出来的增量字节数。
    pub fn update(&mut self, now_ms: i64, ssid: &str, c: Counters) -> u64 {
        let delta = match &self.last {
            // 第一次采样只记基线，不把开机以来的流量算进某个网络。
            None => 0,
            Some(last) => {
                if c.in_bytes >= last.in_bytes && c.out_bytes >= last.out_bytes {
                    (c.in_bytes - last.in_bytes) + (c.out_bytes - last.out_bytes)
                } else {
                    // 计数器回绕：网卡重置或系统重启，当前读数整体算增量。
                    c.total()
                }
            }
        };

        self.last = Some(LastSample {
            ssid: ssid.to_string(),
            in_bytes: c.in_bytes,
            out_bytes: c.out_bytes,
            at_ms: now_ms,
        });

        if delta > 0 && !ssid.is_empty() {
            *self.total_by_ssid.entry(ssid.to_string()).or_insert(0) += delta;
            *self
                .month_by_ssid
                .entry(format!("{}|{}", month_key(now_ms), ssid))
                .or_insert(0) += delta;
            *self.days.entry(day_key(now_ms)).or_insert(0) += delta;
        }
        delta
    }

    /// 某个网络本月的用量。
    pub fn month_usage(&self, ssid: &str, now_ms: i64) -> u64 {
        let key = format!("{}|{}", month_key(now_ms), ssid);
        self.month_by_ssid.get(&key).copied().unwrap_or(0)
    }

    /// 今天所有网络的总用量。
    pub fn today_usage(&self, now_ms: i64) -> u64 {
        self.days.get(&day_key(now_ms)).copied().unwrap_or(0)
    }

    /// 本月所有网络的总用量。
    pub fn month_total(&self, now_ms: i64) -> u64 {
        let prefix = month_key(now_ms);
        self.month_by_ssid
            .iter()
            .filter(|(k, _)| k.starts_with(&format!("{prefix}|")))
            .map(|(_, v)| *v)
            .sum()
    }

    /// 某个网络本月用量占限额的比例。没有设限额时返回 None。
    pub fn quota_ratio(&self, ssid: &str, quota_gb: f64, now_ms: i64) -> Option<f64> {
        if quota_gb <= 0.0 {
            return None;
        }
        let limit = quota_gb * 1_000_000_000.0;
        Some(self.month_usage(ssid, now_ms) as f64 / limit)
    }

    /// 这个月这个档位提醒过了没有。档位用百分比整数表示（80、100）。
    pub fn warned_this_month(&self, ssid: &str, level: u32, now_ms: i64) -> bool {
        let key = format!("{}|{}|{}", month_key(now_ms), ssid, level);
        self.warned.contains_key(&key)
    }

    pub fn mark_warned(&mut self, ssid: &str, level: u32, now_ms: i64) {
        let key = format!("{}|{}|{}", month_key(now_ms), ssid, level);
        self.warned.insert(key, String::new());
    }

    /// 丢掉太久的数据：每日明细留 60 天，每月汇总留 12 个月。
    pub fn prune(&mut self) {
        const KEEP_DAYS: usize = 60;
        const KEEP_MONTHS: usize = 12;

        while self.days.len() > KEEP_DAYS {
            let oldest = self.days.keys().next().cloned();
            match oldest {
                Some(k) => {
                    self.days.remove(&k);
                }
                None => break,
            }
        }

        let mut months: Vec<String> = self
            .month_by_ssid
            .keys()
            .filter_map(|k| k.split('|').next().map(|s| s.to_string()))
            .collect();
        months.sort();
        months.dedup();
        if months.len() > KEEP_MONTHS {
            let drop: Vec<String> = months[..months.len() - KEEP_MONTHS].to_vec();
            self.month_by_ssid.retain(|k, _| {
                k.split('|').next().map(|m| !drop.contains(&m.to_string())).unwrap_or(true)
            });
        }

        // 提醒记录跟着月份走，超过三个月的清掉。
        let mut warned_months: Vec<String> = self
            .warned
            .keys()
            .filter_map(|k| k.split('|').next().map(|s| s.to_string()))
            .collect();
        warned_months.sort();
        warned_months.dedup();
        if warned_months.len() > 3 {
            let drop: Vec<String> = warned_months[..warned_months.len() - 3].to_vec();
            self.warned
                .retain(|k, _| k.split('|').next().map(|m| !drop.contains(&m.to_string())).unwrap_or(true));
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn counters(in_b: u64, out_b: u64) -> Counters {
        Counters { in_bytes: in_b, out_bytes: out_b }
    }

    /// 2026-12-06 12:00 本地时间。
    fn base_ms() -> i64 {
        chrono::NaiveDate::from_ymd_opt(2026, 12, 6)
            .unwrap()
            .and_hms_opt(12, 0, 0)
            .unwrap()
            .and_local_timezone(chrono::Local)
            .earliest()
            .unwrap()
            .timestamp_millis()
    }

    #[test]
    fn first_sample_only_records_baseline() {
        let mut u = Usage::default();
        let delta = u.update(base_ms(), "Home", counters(2_000_000_000, 1_000_000_000));
        assert_eq!(delta, 0);
        assert!(u.total_by_ssid.is_empty());
        assert!(u.last.is_some());
    }

    #[test]
    fn subsequent_samples_accumulate_the_difference() {
        let mut u = Usage::default();
        u.update(base_ms(), "Home", counters(1_000, 500));
        let delta = u.update(base_ms() + 10_000, "Home", counters(1_200, 700));
        assert_eq!(delta, 400);
        assert_eq!(u.total_by_ssid["Home"], 400);
        assert_eq!(u.today_usage(base_ms()), 400);
    }

    #[test]
    fn counter_wrap_counts_the_whole_reading() {
        let mut u = Usage::default();
        u.update(base_ms(), "Home", counters(5_000_000, 4_000_000));
        // 网卡重置后计数归零重新开始。
        let delta = u.update(base_ms() + 10_000, "Home", counters(300, 200));
        assert_eq!(delta, 500);
        assert_eq!(u.total_by_ssid["Home"], 500);
    }

    #[test]
    fn switching_network_attributes_the_delta_to_the_new_one() {
        let mut u = Usage::default();
        u.update(base_ms(), "Home", counters(1_000, 1_000));
        u.update(base_ms() + 10_000, "Home", counters(1_100, 1_100));
        u.update(base_ms() + 20_000, "Backup", counters(1_300, 1_200));
        assert_eq!(u.total_by_ssid["Home"], 200);
        assert_eq!(u.total_by_ssid["Backup"], 300);
    }

    #[test]
    fn usage_is_split_across_days_and_months() {
        let mut u = Usage::default();
        let day1 = base_ms();
        let day2 = day1 + 24 * 3600 * 1000;
        u.update(day1, "Home", counters(0, 0));
        u.update(day1 + 1_000, "Home", counters(1_000, 0));
        u.update(day2, "Home", counters(2_000, 0));
        u.update(day2 + 1_000, "Home", counters(3_000, 0));

        assert_eq!(u.days.len(), 2);
        assert_eq!(u.total_by_ssid["Home"], 3_000);
        assert_eq!(u.month_usage("Home", day1), 3_000);
    }

    #[test]
    fn quota_ratio_and_warn_dedup() {
        let mut u = Usage::default();
        let now = base_ms();
        u.update(now, "Home", counters(0, 0));
        // 0.8 GB
        u.update(now + 1_000, "Home", counters(800_000_000, 0));

        let ratio = u.quota_ratio("Home", 1.0, now).unwrap();
        assert!((ratio - 0.8).abs() < 1e-9, "实际 {ratio}");

        assert!(!u.warned_this_month("Home", 80, now));
        u.mark_warned("Home", 80, now);
        assert!(u.warned_this_month("Home", 80, now));
        assert!(!u.warned_this_month("Home", 100, now));
    }

    #[test]
    fn no_quota_means_no_ratio() {
        let u = Usage::default();
        assert!(u.quota_ratio("Home", 0.0, base_ms()).is_none());
    }

    #[test]
    fn month_total_sums_every_network() {
        let mut u = Usage::default();
        let now = base_ms();
        u.update(now, "Home", counters(0, 0));
        u.update(now + 1_000, "Home", counters(1_000, 0));
        u.update(now + 2_000, "Backup", counters(1_500, 0));
        u.update(now + 3_000, "Backup", counters(2_000, 0));
        assert_eq!(u.month_total(now), 2_000);
        assert_eq!(u.month_usage("Home", now), 1_000);
        assert_eq!(u.month_usage("Backup", now), 1_000);
    }

    #[test]
    fn prune_keeps_recent_entries() {
        let mut u = Usage::default();
        for i in 0..80 {
            let day = format!("2026-{:02}-{:02}", (i / 28) + 1, (i % 28) + 1);
            u.days.insert(day, i as u64);
        }
        for i in 0..20 {
            u.month_by_ssid.insert(format!("2026-{i:02}|Home"), 1);
        }
        u.prune();
        assert!(u.days.len() <= 60);
        assert!(u.month_by_ssid.len() <= 12 * 1 + 1);
    }

    #[test]
    fn save_and_load_round_trip() {
        let dir = std::env::temp_dir().join("wifipilot-usage-test");
        fs::create_dir_all(&dir).unwrap();
        let path = dir.join("traffic.json");

        let mut u = Usage::default();
        u.update(base_ms(), "Home", counters(0, 0));
        u.update(base_ms() + 1_000, "Home", counters(1_234, 567));
        u.save(&path).unwrap();

        let back = Usage::load(&path);
        assert_eq!(back.total_by_ssid["Home"], 1_801);
        assert!(back.last.is_some());
        let _ = fs::remove_file(&path);
    }

    #[test]
    fn missing_file_yields_empty_usage() {
        let u = Usage::load(Path::new("Z:/definitely/not/here.json"));
        assert!(u.total_by_ssid.is_empty());
        assert!(u.last.is_none());
    }
}
