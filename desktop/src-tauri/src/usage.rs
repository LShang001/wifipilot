//! 流量累计与限额。
//!
//! 网卡给的是「开机以来」的累计字节数，这里把它折成按网络、按日、按月的用量：
//! 每次采样与上一次相减得增量，增量记到当前关联的网络名下。计数器回绕（网卡重置或
//! 系统重启）时把当前读数整体算作增量；第一次采样只记基线，不把开机以来的历史算进来。

use std::collections::{BTreeMap, HashMap, VecDeque};
use std::fs;
use std::path::Path;

use serde::{Deserialize, Serialize};

use crate::traffic::Counters;

const SPEED_WINDOW_MS: i64 = 3_600_000;

#[derive(Debug, Clone, Serialize)]
pub struct SpeedSample {
    pub at_ms: i64,
    pub elapsed_ms: i64,
    pub download_bps: f64,
    pub upload_bps: f64,
}

/// 上一次采样的原始读数，用来算增量。
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct LastSample {
    pub ssid: String,
    pub in_bytes: u64,
    pub out_bytes: u64,
    pub at_ms: i64,
    #[serde(default)]
    pub adapter_guid: String,
}

/// 用户从路由器或随身 WiFi 后台抄来的本月已用总量。
///
/// 路由器的读数含这台路由器下所有设备，通常比本机实测大。记录时一并存下当时的
/// 本机累计，之后的有效口径 = 路由器读数 + 本机从那一刻起的新增量，这样读数不会
/// 随时间变旧，也不用每次都去后台重抄。
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct RouterReading {
    /// 路由器口径的已用字节数。
    pub bytes: u64,
    /// 录入时本机该网络本月已累计的字节数。
    pub local_at_set: u64,
    /// 录入时刻。
    pub set_at_ms: i64,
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
    /// 每日每个网络的用量，键是「YYYY-MM-DD|网络名」。
    #[serde(default)]
    pub day_by_ssid: HashMap<String, u64>,
    /// 上一次采样的原始读数，用来算增量。
    ///
    /// 只在一个进程里有效，不落盘：网卡计数器是「开机以来」的，跨进程重启后
    /// 旧的基线既不知道中间用过哪个网络，也可能已经因为系统重启而回绕。
    #[serde(skip)]
    pub last: Option<LastSample>,
    #[serde(skip)]
    pub speeds: VecDeque<SpeedSample>,
    /// 已经提醒过的额度档位，避免每次评估都弹一遍。
    #[serde(default)]
    pub warned: HashMap<String, String>,
    /// 手动录入的路由器口径月度读数，键是「YYYY-MM|网络名」。
    #[serde(default)]
    pub router: HashMap<String, RouterReading>,
    /// 手动录入的路由器口径今日读数，键是「YYYY-MM-DD|网络名」。
    #[serde(default)]
    pub router_day: HashMap<String, RouterReading>,
    /// 日界从零点起的分钟数：日限额每天在这个时刻清零。
    #[serde(default)]
    pub reset_minutes: u32,
}

fn local_date(ms: i64) -> Option<chrono::DateTime<chrono::Local>> {
    chrono::DateTime::from_timestamp_millis(ms).map(|dt| dt.with_timezone(&chrono::Local))
}

pub fn day_key(ms: i64) -> String {
    day_key_at(ms, 0)
}

/// 按给定重置时刻算「哪一天」。重置时刻之前的流量算前一天，
/// 这样日租从凌晨四点起算时，凌晨三点用的流量不会算到新的一天里。
pub fn day_key_at(ms: i64, reset_minutes: u32) -> String {
    let shifted = ms - (reset_minutes.min(24 * 60) as i64) * 60_000;
    local_date(shifted)
        .map(|d| d.format("%Y-%m-%d").to_string())
        .unwrap_or_default()
}

pub fn month_key(ms: i64) -> String {
    month_key_at(ms, 0)
}

/// 按日界平移后的「哪个月」：与 day_key_at 用同一个平移量，
/// 这样「本月」和按日汇总在月初凌晨（日界不是零点时）不会各算各的。
pub fn month_key_at(ms: i64, reset_minutes: u32) -> String {
    let shifted = ms - (reset_minutes.min(24 * 60) as i64) * 60_000;
    local_date(shifted)
        .map(|d| d.format("%Y-%m").to_string())
        .unwrap_or_default()
}

fn router_key(ssid: &str, ms: i64, reset_minutes: u32) -> String {
    format!("{}|{}", month_key_at(ms, reset_minutes), ssid)
}

fn router_day_key(ssid: &str, ms: i64, reset_minutes: u32) -> String {
    format!("{}|{}", day_key_at(ms, reset_minutes), ssid)
}

/// 文件名里的时间戳（到纳秒），用于给坏文件留底。
fn now_stamp() -> String {
    chrono::Local::now().format("%Y%m%d%H%M%S%f").to_string()
}

/// 只保留最近 keep 天的条目。键形如「日期|网络名」，按日期段判断新旧。
fn retain_recent_days<V>(map: &mut HashMap<String, V>, keep: usize) {
    let mut dates: Vec<String> = map
        .keys()
        .filter_map(|k| k.split('|').next().map(|s| s.to_string()))
        .collect();
    dates.sort();
    dates.dedup();
    if dates.len() > keep {
        let drop: Vec<String> = dates[..dates.len() - keep].to_vec();
        map.retain(|k, _| {
            k.split('|')
                .next()
                .map(|d| !drop.contains(&d.to_string()))
                .unwrap_or(true)
        });
    }
}

impl Usage {
    /// 读用量文件。文件坏了不静默清空：先改名留底，再从空账开始，用户还能找回原文件。
    pub fn load(path: &Path) -> Usage {
        match fs::read(path) {
            Ok(bytes) => match serde_json::from_slice(&bytes) {
                Ok(usage) => usage,
                Err(_) => {
                    let backup = path.with_extension(format!("json.bad-{}", now_stamp()));
                    let _ = fs::rename(path, &backup);
                    Usage::default()
                }
            },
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
    #[cfg(test)]
    fn update(&mut self, now_ms: i64, ssid: &str, c: Counters) -> u64 {
        self.update_for_adapter(now_ms, ssid, "test-guid", c)
    }

    pub fn update_for_adapter(&mut self, now_ms: i64, ssid: &str, guid: &str, c: Counters) -> u64 {
        self.record_speed(now_ms, ssid, guid, c);
        let delta = match &self.last {
            // 第一次采样只记基线，不把开机以来的流量算进某个网络。
            None => 0,
            Some(last) if last.adapter_guid != guid => 0,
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
            adapter_guid: guid.to_string(),
        });

        if delta > 0 && !ssid.is_empty() {
            let day = day_key_at(now_ms, self.reset_minutes);
            *self.total_by_ssid.entry(ssid.to_string()).or_insert(0) += delta;
            *self
                .month_by_ssid
                .entry(format!("{}|{}", month_key_at(now_ms, self.reset_minutes), ssid))
                .or_insert(0) += delta;
            *self.days.entry(day.clone()).or_insert(0) += delta;
            *self.day_by_ssid.entry(format!("{day}|{ssid}")).or_insert(0) += delta;
        }
        delta
    }

    fn record_speed(&mut self, now_ms: i64, ssid: &str, guid: &str, counters: Counters) {
        let Some(last) = &self.last else { return };
        let elapsed_ms = now_ms.saturating_sub(last.at_ms);
        if ssid.is_empty() || ssid != last.ssid || guid != last.adapter_guid || elapsed_ms <= 0 {
            self.speeds.clear();
            return;
        }
        while self.speeds.front().is_some_and(|point| point.at_ms <= now_ms - SPEED_WINDOW_MS) {
            self.speeds.pop_front();
        }
        if !(1_000..=SPEED_WINDOW_MS).contains(&elapsed_ms)
            || counters.in_bytes < last.in_bytes || counters.out_bytes < last.out_bytes {
            return;
        }
        let seconds = elapsed_ms as f64 / 1000.0;
        self.speeds.push_back(SpeedSample {
            at_ms: now_ms,
            elapsed_ms,
            download_bps: (counters.in_bytes - last.in_bytes) as f64 / seconds,
            upload_bps: (counters.out_bytes - last.out_bytes) as f64 / seconds,
        });
    }

    /// 某个网络本月的用量（只算本机这张网卡）。
    pub fn month_usage(&self, ssid: &str, now_ms: i64) -> u64 {
        let key = format!("{}|{}", month_key_at(now_ms, self.reset_minutes), ssid);
        self.month_by_ssid.get(&key).copied().unwrap_or(0)
    }

    /// 某个网络本月的路由器读数。
    pub fn router_reading(&self, ssid: &str, now_ms: i64) -> Option<&RouterReading> {
        self.router.get(&router_key(ssid, now_ms, self.reset_minutes))
    }

    /// 录入路由器口径的本月读数，同时记下此刻本机已累计多少。
    pub fn set_router(&mut self, ssid: &str, bytes: u64, now_ms: i64) {
        let local_at_set = self.month_usage(ssid, now_ms);
        self.router.insert(
            router_key(ssid, now_ms, self.reset_minutes),
            RouterReading { bytes, local_at_set, set_at_ms: now_ms },
        );
    }

    /// 清掉某个网络本月的路由器读数，返回原来有没有。
    pub fn clear_router(&mut self, ssid: &str, now_ms: i64) -> bool {
        self.router.remove(&router_key(ssid, now_ms, self.reset_minutes)).is_some()
    }

    /// 某个网络本月的有效用量：路由器读数加上本机从录入时刻起的新增量。
    /// 没录过路由器读数时就是本机实测；读数抄小了也不会让用量低于本机实测。
    pub fn month_usage_effective(&self, ssid: &str, now_ms: i64) -> u64 {
        let local = self.month_usage(ssid, now_ms);
        match self.router_reading(ssid, now_ms) {
            // 用饱和加法：路由器读数是没有上限的用户输入，回绕会让超额判定失效。
            Some(r) => r.bytes.saturating_add(local.saturating_sub(r.local_at_set)).max(local),
            None => local,
        }
    }

    /// 其它设备占掉的部分：有效口径减去本机实测，录错导致更小时按零算。
    pub fn other_devices(&self, ssid: &str, now_ms: i64) -> u64 {
        self.month_usage_effective(ssid, now_ms).saturating_sub(self.month_usage(ssid, now_ms))
    }

    /// 今天所有网络的总用量。
    pub fn today_usage(&self, now_ms: i64) -> u64 {
        self.days.get(&day_key_at(now_ms, self.reset_minutes)).copied().unwrap_or(0)
    }

    /// 某个网络今天（按重置时刻划界）本机用掉的流量。
    pub fn day_usage(&self, ssid: &str, now_ms: i64) -> u64 {
        let key = router_day_key(ssid, now_ms, self.reset_minutes);
        self.day_by_ssid.get(&key).copied().unwrap_or(0)
    }

    /// 某个网络今天的路由器读数。
    pub fn router_day_reading(&self, ssid: &str, now_ms: i64) -> Option<&RouterReading> {
        self.router_day.get(&router_day_key(ssid, now_ms, self.reset_minutes))
    }

    /// 录入路由器口径的今日读数，同时记下此刻本机今天已累计多少。
    pub fn set_router_day(&mut self, ssid: &str, bytes: u64, now_ms: i64) {
        let local_at_set = self.day_usage(ssid, now_ms);
        self.router_day.insert(
            router_day_key(ssid, now_ms, self.reset_minutes),
            RouterReading { bytes, local_at_set, set_at_ms: now_ms },
        );
    }

    /// 清掉某个网络今天的路由器读数，返回原来有没有。
    pub fn clear_router_day(&mut self, ssid: &str, now_ms: i64) -> bool {
        self.router_day
            .remove(&router_day_key(ssid, now_ms, self.reset_minutes))
            .is_some()
    }

    /// 某个网络今天的有效用量：路由器今日读数加上本机从录入时刻起的新增量。
    /// 没录过就是本机实测；读数抄小了也不会让用量低于本机实测。
    pub fn day_usage_effective(&self, ssid: &str, now_ms: i64) -> u64 {
        let local = self.day_usage(ssid, now_ms);
        match self.router_day_reading(ssid, now_ms) {
            Some(r) => r.bytes.saturating_add(local.saturating_sub(r.local_at_set)).max(local),
            None => local,
        }
    }

    /// 今天其它设备占掉的部分。
    pub fn day_other_devices(&self, ssid: &str, now_ms: i64) -> u64 {
        self.day_usage_effective(ssid, now_ms)
            .saturating_sub(self.day_usage(ssid, now_ms))
    }

    /// 某个网络今天用量占日限额的比例。没有设日限额时返回 None。
    pub fn day_quota_ratio(&self, ssid: &str, daily_gb: f64, now_ms: i64) -> Option<f64> {
        if daily_gb <= 0.0 {
            return None;
        }
        let limit = daily_gb * 1_000_000_000.0;
        Some(self.day_usage_effective(ssid, now_ms) as f64 / limit)
    }

    /// 今天这个档位提醒过了没有。档位用百分比整数表示（80、100）。
    pub fn warned_today(&self, ssid: &str, level: u32, now_ms: i64) -> bool {
        let key = format!("{}|{}|{}", day_key_at(now_ms, self.reset_minutes), ssid, level);
        self.warned.contains_key(&key)
    }

    pub fn mark_warned_today(&mut self, ssid: &str, level: u32, now_ms: i64) {
        let key = format!("{}|{}|{}", day_key_at(now_ms, self.reset_minutes), ssid, level);
        self.warned.insert(key, String::new());
    }

    /// 改日界时刻。改完只影响之后的归属，历史条目保留原来的键。
    pub fn set_reset_minutes(&mut self, minutes: u32) {
        self.reset_minutes = minutes.min(24 * 60);
    }

    /// 本月所有网络的总用量。
    pub fn month_total(&self, now_ms: i64) -> u64 {
        let prefix = month_key_at(now_ms, self.reset_minutes);
        self.month_by_ssid
            .iter()
            .filter(|(k, _)| k.starts_with(&format!("{prefix}|")))
            .map(|(_, v)| *v)
            .sum()
    }

    /// 某个网络本月用量占限额的比例。没有设限额时返回 None。
    /// 用有效口径算，所以路由器上其它设备用掉的也算在限额里。
    pub fn quota_ratio(&self, ssid: &str, quota_gb: f64, now_ms: i64) -> Option<f64> {
        if quota_gb <= 0.0 {
            return None;
        }
        let limit = quota_gb * 1_000_000_000.0;
        Some(self.month_usage_effective(ssid, now_ms) as f64 / limit)
    }

    /// 这个月这个档位提醒过了没有。档位用百分比整数表示（80、100）。
    pub fn warned_this_month(&self, ssid: &str, level: u32, now_ms: i64) -> bool {
        let key = format!("{}|{}|{}", month_key_at(now_ms, self.reset_minutes), ssid, level);
        self.warned.contains_key(&key)
    }

    pub fn mark_warned(&mut self, ssid: &str, level: u32, now_ms: i64) {
        let key = format!("{}|{}|{}", month_key_at(now_ms, self.reset_minutes), ssid, level);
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

        // 按日按网络的明细和路由器今日读数同样只留 60 天。
        retain_recent_days(&mut self.day_by_ssid, KEEP_DAYS);
        retain_recent_days(&mut self.router_day, KEEP_DAYS);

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

        // 提醒记录跟着周期走：月档留三个月，日档留 60 天。
        // 月键形如「YYYY-MM|网络|档位」，日键形如「YYYY-MM-DD|网络|档位」，靠日期段长度区分。
        let mut warned_months: Vec<String> = Vec::new();
        let mut warned_days: Vec<String> = Vec::new();
        for k in self.warned.keys() {
            if let Some(head) = k.split('|').next() {
                match head.len() {
                    7 => warned_months.push(head.to_string()),
                    10 => warned_days.push(head.to_string()),
                    _ => {}
                }
            }
        }
        warned_months.sort();
        warned_months.dedup();
        if warned_months.len() > 3 {
            let drop: Vec<String> = warned_months[..warned_months.len() - 3].to_vec();
            self.warned.retain(|k, _| {
                k.split('|')
                    .next()
                    .map(|m| m.len() != 7 || !drop.contains(&m.to_string()))
                    .unwrap_or(true)
            });
        }
        warned_days.sort();
        warned_days.dedup();
        if warned_days.len() > KEEP_DAYS {
            let drop: Vec<String> = warned_days[..warned_days.len() - KEEP_DAYS].to_vec();
            self.warned.retain(|k, _| {
                k.split('|')
                    .next()
                    .map(|d| d.len() != 10 || !drop.contains(&d.to_string()))
                    .unwrap_or(true)
            });
        }

        // 路由器月度读数同样只留最近 12 个月。
        let mut router_months: Vec<String> = self
            .router
            .keys()
            .filter_map(|k| k.split('|').next().map(|s| s.to_string()))
            .collect();
        router_months.sort();
        router_months.dedup();
        if router_months.len() > KEEP_MONTHS {
            let drop: Vec<String> = router_months[..router_months.len() - KEEP_MONTHS].to_vec();
            self.router
                .retain(|k, _| k.split('|').next().map(|m| !drop.contains(&m.to_string())).unwrap_or(true));
        }
    }
}

#[cfg(test)]
mod tests {
    #[test]
    fn speed_uses_elapsed_time_and_never_persists() {
        let mut usage = Usage::default();
        let start = base_ms();
        usage.update(start, "A", counters(100_000, 200_000));
        assert!(usage.speeds.is_empty());
        usage.update(start + 2500, "A", counters(105_000, 201_000));
        usage.update(start + 32_500, "A", counters(105_000, 201_000));
        assert_eq!(usage.speeds.len(), 2);
        assert_eq!(usage.speeds[0].download_bps, 2000.0);
        assert_eq!(usage.speeds[0].upload_bps, 400.0);
        assert_eq!(usage.speeds[1].download_bps, 0.0);
        assert_eq!(usage.speeds[1].elapsed_ms, 30_000);
        assert_eq!(usage.today_usage(start), 6000);
        assert!(serde_json::to_value(&usage).unwrap().get("speeds").is_none());
    }

    #[test]
    fn speed_excludes_discontinuities_and_expires_old_data() {
        let mut usage = Usage::default();
        let start = base_ms();
        usage.update(start, "A", counters(10, 20));
        usage.update(start + 1000, "A", counters(100, 200));
        usage.update(start + 2000, "A", counters(5, 10));
        assert_eq!(usage.speeds.len(), 1);
        usage.update(start + 3000, "B", counters(1000, 2000));
        assert!(usage.speeds.is_empty());
        usage.update(start + 4000, "B", counters(2000, 3000));
        usage.update_for_adapter(start + 5000, "B", "other", counters(3000, 4000));
        assert!(usage.speeds.is_empty());
        usage.update(start + 6000, "B", counters(3001, 4001));
        usage.update(start + 7000, "B", counters(3002, 4002));
        assert_eq!(usage.speeds.len(), 1);
        usage.update(start + 3_607_001, "B", counters(9000, 9000));
        assert!(usage.speeds.is_empty());
    }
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
    fn changing_adapters_rebaselines_counters() {
        let mut usage = Usage::default();
        let now = chrono::Utc::now().timestamp_millis();
        let a = Counters { in_bytes: 100, out_bytes: 10 };
        let b = Counters { in_bytes: 50_000, out_bytes: 400 };
        assert_eq!(usage.update_for_adapter(now, "A", "adapter-a", a), 0);
        assert_eq!(usage.update_for_adapter(now + 1, "A", "adapter-b", b), 0);
        assert_eq!(usage.month_usage("A", now), 0);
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
        // 采样基线不落盘：跨进程重启后旧的基线可能属于别的网络，也可能已经回绕。
        assert!(back.last.is_none());
        let _ = fs::remove_file(&path);
    }

    #[test]
    fn restarted_process_records_a_new_baseline() {
        // 模拟「进程退出后用户换了网络用了流量，再重新启动」：
        // 重启后的第一次采样只能记基线，不能把这段时间的流量算到当前网络。
        let mut u = Usage::default();
        u.update(base_ms(), "Home", counters(1_000, 1_000));
        u.update(base_ms() + 1_000, "Home", counters(2_000, 2_000));
        assert!(u.last.is_some());

        let mut restarted = Usage::default();
        let delta = restarted.update_for_adapter(base_ms() + 600_000, "Office", "test-guid", counters(9_000, 9_000));
        assert_eq!(delta, 0, "重启后第一次采样必须是基线，不能算增量");
        assert_eq!(restarted.total_by_ssid.get("Office").copied().unwrap_or(0), 0);
    }

    #[test]
    fn corrupt_file_is_kept_as_backup() {
        let dir = std::env::temp_dir().join("wifipilot-usage-corrupt");
        fs::create_dir_all(&dir).unwrap();
        let path = dir.join("traffic-broken.json");
        fs::write(&path, b"{not json").unwrap();

        let u = Usage::load(&path);
        assert!(u.total_by_ssid.is_empty(), "坏文件按空账处理，程序要能起来");
        assert!(!path.exists(), "坏文件会被改名留底");
        let backups: Vec<_> = fs::read_dir(&dir)
            .unwrap()
            .filter_map(|e| e.ok())
            .filter(|e| e.file_name().to_string_lossy().contains("traffic-broken.json.bad-"))
            .collect();
        assert_eq!(backups.len(), 1, "坏文件要留一份备份");
        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn missing_file_yields_empty_usage() {
        let u = Usage::load(Path::new("Z:/definitely/not/here.json"));
        assert!(u.total_by_ssid.is_empty());
        assert!(u.last.is_none());
    }

    #[test]
    fn router_reading_adds_local_growth_after_it_was_recorded() {
        let mut u = Usage::default();
        let now = base_ms();
        u.update(now, "Home", counters(0, 0));
        u.update(now + 1_000, "Home", counters(1_000_000_000, 0)); // 本机 1 GB

        // 路由器后台显示 5 GB，含其它设备。
        u.set_router("Home", 5_000_000_000, now + 2_000);
        assert_eq!(u.month_usage_effective("Home", now + 2_000), 5_000_000_000);
        assert_eq!(u.other_devices("Home", now + 2_000), 4_000_000_000);

        // 之后本机又用了 0.5 GB。
        u.update(now + 3_000, "Home", counters(1_500_000_000, 0));
        assert_eq!(u.month_usage("Home", now + 3_000), 1_500_000_000);
        assert_eq!(u.month_usage_effective("Home", now + 3_000), 5_500_000_000);
    }

    #[test]
    fn effective_usage_falls_back_to_local_without_router_reading() {
        let mut u = Usage::default();
        let now = base_ms();
        u.update(now, "Home", counters(0, 0));
        u.update(now + 1_000, "Home", counters(700, 300));
        assert_eq!(u.month_usage_effective("Home", now + 1_000), 1_000);
        assert_eq!(u.other_devices("Home", now + 1_000), 0);
    }

    #[test]
    fn quota_ratio_counts_other_devices() {
        let mut u = Usage::default();
        let now = base_ms();
        u.update(now, "Home", counters(0, 0));
        u.update(now + 1_000, "Home", counters(1_000_000_000, 0));
        // 只看本机 1 GB、限额 10 GB 时离 80% 还远。
        assert!(u.quota_ratio("Home", 10.0, now + 1_000).unwrap() < 0.8);
        // 路由器口径 9 GB 时已经过线。
        u.set_router("Home", 9_000_000_000, now + 2_000);
        let ratio = u.quota_ratio("Home", 10.0, now + 2_000).unwrap();
        assert!((ratio - 0.9).abs() < 1e-9, "实际 {ratio}");
    }

    #[test]
    fn router_reading_smaller_than_local_keeps_local_usage() {
        let mut u = Usage::default();
        let now = base_ms();
        u.update(now, "Home", counters(0, 0));
        u.update(now + 1_000, "Home", counters(3_000_000_000, 0));
        // 抄错了：路由器读数比本机实测还小，有效口径不能跟着变小。
        u.set_router("Home", 1_000_000_000, now + 2_000);
        assert_eq!(u.month_usage_effective("Home", now + 2_000), 3_000_000_000);
        assert_eq!(u.other_devices("Home", now + 2_000), 0);
    }

    #[test]
    fn clear_router_removes_the_reading() {
        let mut u = Usage::default();
        let now = base_ms();
        u.set_router("Home", 5_000_000_000, now);
        assert!(u.router_reading("Home", now).is_some());
        assert!(u.clear_router("Home", now));
        assert!(u.router_reading("Home", now).is_none());
        assert!(!u.clear_router("Home", now));
    }

    #[test]
    fn router_reading_survives_save_and_load() {
        let dir = std::env::temp_dir().join("wifipilot-usage-router-test");
        fs::create_dir_all(&dir).unwrap();
        let path = dir.join("traffic.json");

        let mut u = Usage::default();
        let now = base_ms();
        u.update(now, "Home", counters(0, 0));
        u.update(now + 1_000, "Home", counters(1_000, 0));
        u.set_router("Home", 8_000_000_000, now + 2_000);
        u.save(&path).unwrap();

        let back = Usage::load(&path);
        let r = back.router_reading("Home", now).unwrap();
        assert_eq!(r.bytes, 8_000_000_000);
        assert_eq!(r.local_at_set, 1_000);
        assert_eq!(back.month_usage_effective("Home", now), 8_000_000_000);
        let _ = fs::remove_file(&path);
    }

    /// 2026-12-06 指定钟点（本地时间）。
    fn at(h: u32, m: u32) -> i64 {
        chrono::NaiveDate::from_ymd_opt(2026, 12, 6)
            .unwrap()
            .and_hms_opt(h, m, 0)
            .unwrap()
            .and_local_timezone(chrono::Local)
            .earliest()
            .unwrap()
            .timestamp_millis()
    }

    #[test]
    fn day_usage_is_tracked_per_network() {
        let mut u = Usage::default();
        let now = base_ms();
        u.update(now, "Home", counters(0, 0));
        u.update(now + 1_000, "Home", counters(1_000, 0));
        u.update(now + 2_000, "Backup", counters(1_500, 0));
        u.update(now + 3_000, "Backup", counters(2_500, 0));

        assert_eq!(u.day_usage("Home", now), 1_000);
        assert_eq!(u.day_usage("Backup", now), 1_500);
        assert_eq!(u.today_usage(now), 2_500);
        assert_eq!(u.day_usage("Other", now), 0);
    }

    #[test]
    fn daily_reset_time_moves_the_day_boundary() {
        let mut u = Usage::default();
        u.set_reset_minutes(4 * 60); // 每天 04:00 清零

        // 03:00 还在前一天的账上。
        u.update(at(2, 0), "Home", counters(0, 0));
        u.update(at(3, 0), "Home", counters(1_000, 0));
        assert_eq!(u.day_usage("Home", at(3, 0)), 1_000);
        assert_eq!(day_key_at(at(3, 0), 240), day_key_at(at(2, 0), 240));

        // 04:00 之后是新的一天。
        u.update(at(4, 30), "Home", counters(1_600, 0));
        assert_eq!(u.day_usage("Home", at(4, 30)), 600);
        assert_ne!(day_key_at(at(4, 30), 240), day_key_at(at(3, 0), 240));
        assert_eq!(u.today_usage(at(4, 30)), 600);

        // 零点重置时行为不变。
        assert_eq!(day_key_at(at(3, 0), 0), day_key_at(at(3, 0), 0));
        assert_eq!(day_key_at(at(3, 0), 0), "2026-12-06".to_string());
    }

    #[test]
    fn day_quota_ratio_uses_the_daily_limit() {
        let mut u = Usage::default();
        let now = base_ms();
        u.update(now, "Home", counters(0, 0));
        u.update(now + 1_000, "Home", counters(800_000_000, 0)); // 0.8 GB

        let ratio = u.day_quota_ratio("Home", 1.0, now).unwrap();
        assert!((ratio - 0.8).abs() < 1e-9, "实际 {ratio}");
        assert!(u.day_quota_ratio("Home", 0.0, now).is_none());
    }

    #[test]
    fn router_day_reading_adds_local_growth_and_never_shrinks() {
        let mut u = Usage::default();
        let now = base_ms();
        u.update(now, "Home", counters(0, 0));
        u.update(now + 1_000, "Home", counters(1_000_000_000, 0)); // 本机今日 1 GB

        // 路由器后台显示今天 5 GB，含其它设备。
        u.set_router_day("Home", 5_000_000_000, now + 2_000);
        assert_eq!(u.day_usage_effective("Home", now + 2_000), 5_000_000_000);
        assert_eq!(u.day_other_devices("Home", now + 2_000), 4_000_000_000);

        // 之后本机又用了 0.5 GB。
        u.update(now + 3_000, "Home", counters(1_500_000_000, 0));
        assert_eq!(u.day_usage_effective("Home", now + 3_000), 5_500_000_000);

        // 抄小了：有效口径不能低于本机实测。
        u.set_router_day("Home", 1_000_000_000, now + 4_000);
        assert_eq!(u.day_usage_effective("Home", now + 4_000), 1_500_000_000);
        assert_eq!(u.day_other_devices("Home", now + 4_000), 0);

        assert!(u.clear_router_day("Home", now + 4_000));
        assert_eq!(u.day_usage_effective("Home", now + 4_000), 1_500_000_000);
        assert!(!u.clear_router_day("Home", now + 4_000));
    }

    #[test]
    fn router_day_reading_expires_with_the_day() {
        let mut u = Usage::default();
        let now = base_ms();
        u.update(now, "Home", counters(0, 0));
        u.update(now + 1_000, "Home", counters(1_000, 0));
        u.set_router_day("Home", 5_000_000_000, now + 2_000);

        // 第二天没有再录，读数不该继续生效。
        let tomorrow = now + 24 * 3600 * 1000;
        assert!(u.router_day_reading("Home", tomorrow).is_none());
        assert_eq!(u.day_usage_effective("Home", tomorrow), 0);
        // 月度读数不受影响。
        assert!(u.router_reading("Home", tomorrow).is_none());
    }

    #[test]
    fn day_quota_ratio_counts_other_devices() {
        let mut u = Usage::default();
        let now = base_ms();
        u.update(now, "Home", counters(0, 0));
        u.update(now + 1_000, "Home", counters(1_000_000_000, 0));
        assert!(u.day_quota_ratio("Home", 10.0, now + 1_000).unwrap() < 0.8);
        u.set_router_day("Home", 9_000_000_000, now + 2_000);
        let ratio = u.day_quota_ratio("Home", 10.0, now + 2_000).unwrap();
        assert!((ratio - 0.9).abs() < 1e-9, "实际 {ratio}");
    }

    #[test]
    fn daily_warning_dedups_per_day_and_resets_next_day() {
        let mut u = Usage::default();
        let now = base_ms();
        assert!(!u.warned_today("Home", 80, now));
        u.mark_warned_today("Home", 80, now);
        assert!(u.warned_today("Home", 80, now));
        assert!(!u.warned_today("Home", 100, now));
        // 同一天提醒过就不要再弹。
        assert!(u.warned_today("Home", 80, now + 3_600_000));

        // 第二天重新开始。
        let tomorrow = now + 24 * 3600 * 1000;
        assert!(!u.warned_today("Home", 80, tomorrow));
        // 月度提醒记录与日提醒互不干扰。
        assert!(!u.warned_this_month("Home", 80, now));
    }

    #[test]
    fn daily_warning_follows_the_reset_time() {
        let mut u = Usage::default();
        u.set_reset_minutes(4 * 60);
        u.mark_warned_today("Home", 80, at(3, 0));
        // 还在同一个计费日里。
        assert!(u.warned_today("Home", 80, at(3, 30)));
        // 过了 04:00 就是新的一天。
        assert!(!u.warned_today("Home", 80, at(4, 1)));
    }

    #[test]
    fn prune_drops_old_daily_detail() {
        let mut u = Usage::default();
        for i in 0..80 {
            let day = format!("2026-{:02}-{:02}", (i / 28) + 1, (i % 28) + 1);
            u.day_by_ssid.insert(format!("{day}|Home"), i as u64);
            u.router_day.insert(
                format!("{day}|Home"),
                RouterReading { bytes: 1, local_at_set: 0, set_at_ms: 0 },
            );
            u.warned.insert(format!("{day}|Home|80"), String::new());
        }
        u.prune();
        assert!(u.day_by_ssid.len() <= 60);
        assert!(u.router_day.len() <= 60);
        assert!(u.warned.len() <= 60);
    }

    #[test]
    fn reset_minutes_survives_save_and_load() {
        let dir = std::env::temp_dir().join("wifipilot-usage-reset-test");
        fs::create_dir_all(&dir).unwrap();
        let path = dir.join("traffic.json");

        let mut u = Usage::default();
        u.set_reset_minutes(270);
        u.save(&path).unwrap();
        let back = Usage::load(&path);
        assert_eq!(back.reset_minutes, 270);
        let _ = fs::remove_file(&path);
    }
}
