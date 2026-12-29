//! 策略内核：触发判定、候选打分、切换后验证、指数退避与回切。
//!
//! 这一层不碰任何平台接口，只依赖注入的时钟、状态读取器、探测器、切换器与
//! 射频开关，因此可以在单元测试里用假实现完整驱动。

use std::collections::HashMap;
use std::time::Duration;

use serde::{Deserialize, Serialize};

/// 内部时间用毫秒时间戳，便于注入假时钟做回归测试。
pub type Millis = i64;

/// 时钟：默认用系统时间，测试用假时钟。
pub trait Clock: Send {
    fn now_ms(&self) -> Millis;
}

/// 系统时钟实现。
pub struct SystemClock;

impl Clock for SystemClock {
    fn now_ms(&self) -> Millis {
        chrono::Utc::now().timestamp_millis()
    }
}

// ---------------------------------------------------------------- 类型 ---

/// 一次探测的连通性判定。Unknown 表示拿不到结论（例如下一次探测还在跑），
/// 它永远不算失败。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Health {
    Unknown,
    Healthy,
    Degraded,
    Failed,
}

impl Health {
    pub fn as_str(&self) -> &'static str {
        match self {
            Health::Unknown => "unknown",
            Health::Healthy => "healthy",
            Health::Degraded => "degraded",
            Health::Failed => "failed",
        }
    }
}

/// 解释一次判定的原因。
#[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Hash, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Reason {
    Ok,
    NotAssociated,
    NoAddress,
    DnsFailure,
    TlsFailure,
    CaptivePortal,
    Timeout,
    TransportFailure,
    Slow,
    ProbeBusy,
}

/// 一次连通性观测。
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Sample {
    pub health: Health,
    /// 最快成功端点的耗时，毫秒；没有成功端点时为 0。
    pub latency_ms: u64,
    pub reasons: Vec<Reason>,
}

impl Sample {
    pub fn latency(&self) -> Duration {
        Duration::from_millis(self.latency_ms)
    }
}

/// 一个 SSID 下最强接入点的频段。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Default, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Band {
    #[default]
    Unknown,
    Ghz24,
    Ghz5,
    Ghz6,
}

impl Band {
    pub fn as_str(&self) -> &'static str {
        match self {
            Band::Unknown => "unknown",
            Band::Ghz24 => "2.4GHz",
            Band::Ghz5 => "5GHz",
            Band::Ghz6 => "6GHz",
        }
    }
}

/// 无线层观察到的一个网络。
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Network {
    pub ssid: String,
    /// 信号强度百分比 0..100。
    pub signal: i32,
    pub band: Band,
    /// 系统里是否保存了这个网络的配置。
    pub saved: bool,
    pub connected: bool,
    pub hotspot: bool,
    pub metered: bool,
    /// 本月用量是否已经超出用户给它设的流量限额。
    #[serde(default)]
    pub over_quota: bool,
}

/// 无线层的一次快照。
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct State {
    pub radio_on: bool,
    pub current: String,
    /// false 表示无线层列不出附近网络，只知道已保存的配置。
    pub visible: bool,
    pub networks: Vec<Network>,
}

/// 一次 tick 决定做什么。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Action {
    None,
    RadioOn,
    Switch,
    Failback,
    Suspend,
}

impl Action {
    pub fn as_str(&self) -> &'static str {
        match self {
            Action::None => "none",
            Action::RadioOn => "radio_on",
            Action::Switch => "switch",
            Action::Failback => "failback",
            Action::Suspend => "suspend",
        }
    }
}

/// 为什么要求切换。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Trigger {
    None,
    HardDown,
    Intermittent,
    SustainedSlow,
    Disconnected,
    Failback,
}

impl Trigger {
    pub fn as_str(&self) -> &'static str {
        match self {
            Trigger::None => "",
            Trigger::HardDown => "hard_down",
            Trigger::Intermittent => "intermittent",
            Trigger::SustainedSlow => "sustained_slow",
            Trigger::Disconnected => "disconnected",
            Trigger::Failback => "failback",
        }
    }
}

/// 一个候选网络及其打分拆解。
#[derive(Debug, Clone, Serialize)]
pub struct Scored {
    pub ssid: String,
    pub score: f64,
    pub eligible: bool,
    pub why: String,
    pub parts: HashMap<String, f64>,
}

/// 一次 tick 的结论。
#[derive(Debug, Clone, Serialize)]
pub struct Decision {
    pub action: Action,
    pub target: String,
    pub trigger: Trigger,
    pub reason: String,
    pub sample: Option<Sample>,
    pub candidates: Vec<Scored>,
}

impl Default for Decision {
    fn default() -> Self {
        Decision {
            action: Action::None,
            target: String::new(),
            trigger: Trigger::None,
            reason: String::new(),
            sample: None,
            candidates: Vec::new(),
        }
    }
}

/// 写日志与发通知用的事件。
#[derive(Debug, Clone, Serialize)]
pub struct Event {
    pub time_ms: Millis,
    pub kind: String,
    pub ssid: String,
    pub target: String,
    pub health: Health,
    pub trigger: Trigger,
    pub message: String,
}

// ---------------------------------------------------------------- 配置 ---

/// 单个 SSID 的配置。优先级数值越小越优先，0 最高。
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct NetworkPolicy {
    pub ssid: String,
    #[serde(default)]
    pub priority: i32,
    #[serde(default = "default_true")]
    pub enabled: bool,
}

fn default_true() -> bool {
    true
}

/// 故障转移策略的全部可调参数。
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Config {
    /// 调用方多久 tick 一次。
    pub check_interval: Duration,
    /// 当前网络连续多少次硬失败就强制切换。
    pub hard_fail_threshold: i32,
    /// 最近窗口内多少次失败算间歇性故障（即使没有连续失败）。
    pub intermittent_threshold: i32,
    pub intermittent_window: usize,
    /// 降级状态要持续多久才触发切换。
    pub slow_window: Duration,
    /// 探测成功但耗时超过它就记为降级。
    pub slow_latency: Duration,
    /// 软触发（间歇、持续慢、回切）之间的最小间隔；硬失败不受它约束。
    pub cooldown: Duration,
    /// 两次切换请求之间的绝对最小间隔。
    pub min_switch_gap: Duration,
    /// 首选网络恢复后是否自动回切。
    pub failback: bool,
    /// 回切前当前网络需要稳定多久。
    pub failback_stable: Duration,
    /// 验证失败的网络的退避基数与上限。
    pub backoff_base: Duration,
    pub backoff_max: Duration,
    pub exclude_hotspot: bool,
    pub exclude_metered: bool,
    /// 完全没连上时是否自动连回一个已保存网络。
    pub recover_disconnected: bool,
    #[serde(default)]
    pub auto_enable_radio: bool,
    /// 切换后等待关联与首次判定的时间。
    pub verify_timeout: Duration,
    /// 托管列表；为空表示所有已保存网络都是候选，且不使用优先级。
    pub networks: Vec<NetworkPolicy>,
}

impl Default for Config {
    fn default() -> Self {
        Config {
            check_interval: Duration::from_secs(10),
            hard_fail_threshold: 3,
            intermittent_threshold: 6,
            intermittent_window: 20,
            slow_window: Duration::from_secs(120),
            slow_latency: Duration::from_millis(2500),
            cooldown: Duration::from_secs(60),
            min_switch_gap: Duration::from_secs(15),
            failback: false,
            failback_stable: Duration::from_secs(300),
            backoff_base: Duration::from_secs(30),
            backoff_max: Duration::from_secs(1800),
            exclude_hotspot: true,
            exclude_metered: true,
            recover_disconnected: true,
            auto_enable_radio: false,
            verify_timeout: Duration::from_secs(30),
            networks: Vec::new(),
        }
    }
}

fn ms(d: Duration) -> Millis {
    d.as_millis() as Millis
}

impl Config {
    /// 报出无法工作的配置值。
    pub fn validate(&self) -> Result<(), String> {
        if self.check_interval.is_zero() {
            return Err("check_interval 必须为正".into());
        }
        if self.hard_fail_threshold < 1 {
            return Err("hard_fail_threshold 至少为 1".into());
        }
        if self.intermittent_window < 1 {
            return Err("intermittent_window 至少为 1".into());
        }
        if self.intermittent_threshold < 1
            || self.intermittent_threshold as usize > self.intermittent_window
        {
            return Err("intermittent_threshold 必须在 1 到 intermittent_window 之间".into());
        }
        if self.slow_latency.is_zero() {
            return Err("slow_latency 必须为正".into());
        }
        if self.slow_window.is_zero() {
            return Err("slow_window 必须为正".into());
        }
        if self.backoff_base.is_zero() || self.backoff_max < self.backoff_base {
            return Err("backoff_max 不能小于 backoff_base，且两者都必须为正".into());
        }
        if self.verify_timeout.is_zero() {
            return Err("verify_timeout 必须为正".into());
        }
        let mut seen: HashMap<String, ()> = HashMap::new();
        for n in &self.networks {
            if n.ssid.is_empty() {
                return Err("网络名称不能为空".into());
            }
            let key = normalize(&n.ssid);
            if seen.insert(key, ()).is_some() {
                return Err(format!("网络名称重复：{}", n.ssid));
            }
            if n.priority < 0 {
                return Err(format!("网络 {} 的优先级不能为负", n.ssid));
            }
        }
        Ok(())
    }
}

// ---------------------------------------------------------------- 注入接口 ---

/// 读取当前无线状态。
pub trait Reader: Send {
    fn read(&self) -> Result<State, String>;

    /// 只读当前连接、不扫描周边网络的轻量读取（网络正常时后台静默巡检用）。
    /// 默认与 `read` 相同；真实无线层覆盖它以避免扫描和位置敏感接口。
    fn read_current(&self) -> Result<State, String> {
        self.read()
    }
}

/// 产生一次连通性采样。
pub trait Prober: Send {
    fn probe(&self) -> Sample;
}

/// 请求系统关联到一个已保存的配置。返回 Ok 只表示系统接受了请求，
/// 是否真的关联上由策略层后续验证。
pub trait Switcher: Send {
    fn switch(&self, ssid: &str) -> Result<(), String>;
}

/// 打开无线射频。
pub trait Radio: Send {
    fn turn_on(&self) -> Result<(), String>;
}

// ---------------------------------------------------------------- 控制器 ---

#[derive(Debug, Clone, Default)]
struct NetStat {
    fail_streak: i32,
    ok_streak: i32,
    last_fail: Option<Millis>,
    last_ok: Option<Millis>,
    backoff_until: Option<Millis>,
    latency_ema: Option<Duration>,
    samples: Vec<Health>,
    degraded_since: Option<Millis>,
    healthy_since: Option<Millis>,
}

#[derive(Debug, Clone)]
struct PendingSwitch {
    target: String,
    previous: String,
    kind: Action,
    deadline: Millis,
    attempts: i32,
}

/// 故障转移控制器。不是线程安全的：只由一个线程持有。
pub struct Controller {
    cfg: Config,
    clock: Box<dyn Clock>,
    reader: Box<dyn Reader>,
    prober: Box<dyn Prober>,
    switcher: Box<dyn Switcher>,
    radio: Option<Box<dyn Radio>>,
    emit: Option<Box<dyn Fn(&Event) + Send>>,

    stats: HashMap<String, NetStat>,
    managed: HashMap<String, NetworkPolicy>,
    has_managed: bool,
    current: String,
    last_switch: Option<Millis>,
    pending: Option<PendingSwitch>,
    suspended: bool,
    force_scan: bool,
}

/// 控制器状态的只读视图。
#[derive(Debug, Clone, Serialize)]
pub struct NetStatus {
    pub ssid: String,
    pub fail_streak: i32,
    pub ok_streak: i32,
    pub backoff_until: Option<Millis>,
    pub latency_ema_ms: Option<u64>,
    pub recent: Vec<Health>,
    pub last_fail: Option<Millis>,
    pub last_ok: Option<Millis>,
}

#[derive(Debug, Clone, Serialize)]
pub struct Status {
    pub current: String,
    pub pending: String,
    pub suspended: bool,
    pub last_switch: Option<Millis>,
    pub networks: Vec<NetStatus>,
}

fn normalize(ssid: &str) -> String {
    ssid.trim().to_lowercase()
}

/// 界面与日志里用的中文状态名。
fn health_cn(h: Health) -> &'static str {
    match h {
        Health::Healthy => "有网",
        Health::Degraded => "很慢",
        Health::Failed => "断网",
        Health::Unknown => "未知",
    }
}

fn clamp01(v: f64) -> f64 {
    if v < 0.0 {
        0.0
    } else if v > 1.0 {
        1.0
    } else {
        v
    }
}

fn band_score(b: Band) -> f64 {
    match b {
        Band::Ghz6 => 1.0,
        Band::Ghz5 => 0.8,
        Band::Ghz24 => 0.4,
        Band::Unknown => 0.6,
    }
}

impl Controller {
    /// 构造控制器。radio 传 None 时，射频关闭只会被报告，不会被打开。
    pub fn new(
        cfg: Config,
        reader: Box<dyn Reader>,
        prober: Box<dyn Prober>,
        switcher: Box<dyn Switcher>,
        radio: Option<Box<dyn Radio>>,
        clock: Box<dyn Clock>,
        emit: Option<Box<dyn Fn(&Event) + Send>>,
    ) -> Controller {
        let mut c = Controller {
            cfg,
            clock,
            reader,
            prober,
            switcher,
            radio,
            emit,
            stats: HashMap::new(),
            managed: HashMap::new(),
            has_managed: false,
            current: String::new(),
            last_switch: None,
            pending: None,
            suspended: false,
            force_scan: false,
        };
        c.reload_managed();
        c
    }

    fn reload_managed(&mut self) {
        self.managed.clear();
        for n in &self.cfg.networks {
            self.managed.insert(normalize(&n.ssid), n.clone());
        }
        self.has_managed = !self.cfg.networks.is_empty();
    }

    /// 替换可调参数，后续 tick 生效。每网络统计与未完成的验证都保留，
    /// 所以运行中改配置不会丢状态。
    pub fn set_config(&mut self, cfg: Config) {
        self.cfg = cfg;
        self.reload_managed();
    }

    /// 替换探测器，后续 tick 生效。
    pub fn set_prober(&mut self, prober: Box<dyn Prober>) {
        self.prober = prober;
    }

    pub fn config(&self) -> &Config {
        &self.cfg
    }

    fn event(&self, now: Millis, kind: &str, ssid: &str, target: &str, health: Health, trigger: Trigger, message: &str) {
        if let Some(emit) = &self.emit {
            emit(&Event {
                time_ms: now,
                kind: kind.to_string(),
                ssid: ssid.to_string(),
                target: target.to_string(),
                health,
                trigger,
                message: message.to_string(),
            });
        }
    }

    fn stat(&mut self, ssid: &str) -> &mut NetStat {
        let key = normalize(ssid);
        self.stats.entry(key).or_default()
    }

    fn is_managed(&self, ssid: &str) -> bool {
        self.managed.contains_key(&normalize(ssid))
    }

    /// 评估一次当前状态。dry_run 为真时控制器绝不碰无线层，只报告会做什么。
    pub fn tick(&mut self, dry_run: bool) -> Decision {
        let now = self.clock.now_ms();
        let read_result = if self.force_scan {
            self.reader.read()
        } else {
            self.reader.read_current()
        };
        let st = match read_result {
            Ok(st) => st,
            Err(err) => {
                let msg = format!("读取无线状态失败：{err}");
                self.event(now, "error", "", "", Health::Unknown, Trigger::None, &msg);
                return Decision { reason: msg, ..Default::default() };
            }
        };

        if dry_run {
            if let Some(pending) = &self.pending {
                return Decision {
                    reason: format!("演练：{} 的自动验证仍待处理", pending.target),
                    ..Default::default()
                };
            }
        }
        let cur = st.current.clone();
        if self.current != cur || !st.radio_on {
            if let Some(previous) = self.stats.get_mut(&normalize(&self.current)) {
                previous.healthy_since = None;
                // 必须连「从什么时候开始慢」一起清：否则回到一个曾经慢过的网络时，
                // 第一个 Degraded 样本就会拿残留的起点立刻触发持续高延迟切换。
                previous.degraded_since = None;
            }
        }
        self.current = cur.clone();

        if !st.radio_on {
            if !self.cfg.auto_enable_radio || !self.cfg.recover_disconnected {
                if !self.suspended {
                    self.event(now, "suspend", &cur, "", Health::Unknown, Trigger::None, "无线射频已关闭，暂停自动连接");
                }
                self.pending = None;
                self.suspended = true;
                return Decision {
                    action: Action::Suspend,
                    reason: "等待用户打开 Wi-Fi".into(),
                    ..Default::default()
                };
            }
            let mut d = Decision {
                action: Action::RadioOn,
                reason: "无线射频已关闭".to_string(),
                ..Default::default()
            };
            if !dry_run {
                match &self.radio {
                    None => d.reason = "无线射频已关闭，且没有可用的射频控制".to_string(),
                    Some(radio) => match radio.turn_on() {
                        Err(err) => {
                            d.reason = format!("无线射频已关闭，打开失败：{err}");
                            self.event(now, "error", "", "", Health::Unknown, Trigger::None, &d.reason.clone());
                        }
                        Ok(()) => {
                            self.event(now, "radio", "", "", Health::Unknown, Trigger::None, "已打开无线射频");
                        }
                    },
                }
            }
            return d;
        }

        if self.pending.is_some() {
            if let Some(d) = self.verify_pending(now, &st, dry_run) {
                return d;
            }
        }

        if cur.is_empty() {
            self.suspended = false;
            if !self.cfg.recover_disconnected {
                return Decision {
                    action: Action::Suspend,
                    reason: "当前没有关联任何网络，且已关闭断线恢复".to_string(),
                    ..Default::default()
                };
            }
            if self.waiting_for_gap(now) {
                return Decision { trigger: Trigger::Disconnected, reason: "等待最小切换间隔".into(), ..Default::default() };
            }
            let mut scanned = st.clone();
            self.scan_candidates(&mut scanned);
            let why = "当前没有关联任何网络".to_string();
            return self.switch_to(now, &scanned, "", Trigger::Disconnected, &why, dry_run);
        }

        if self.has_managed && !self.is_managed(&cur) {
            if !self.suspended {
                self.suspended = true;
                self.event(now, "suspend", &cur, "", Health::Unknown, Trigger::None, "当前在非托管网络上，不干预连接");
            }
            return Decision {
                action: Action::Suspend,
                reason: format!("当前在非托管网络 {cur} 上"),
                ..Default::default()
            };
        }
        self.suspended = false;

        let sample = self.prober.probe();
        if sample.health == Health::Unknown {
            self.stat(&cur).healthy_since = None;
            return Decision {
                sample: Some(sample),
                reason: "探测暂时给不出结论，稍后重试".to_string(),
                ..Default::default()
            };
        }
        self.record(&cur, &sample, now);

        let trigger = self.trigger_for(&cur, &sample, now);
        if trigger == Trigger::None {
            if let Some(d) = self.maybe_failback(now, &st, &cur, &sample, dry_run) {
                return d;
            }
            let candidates = self.rank(&st, &cur, now);
            return Decision {
                sample: Some(sample.clone()),
                reason: format!("网络 {cur} 状态为 {}，保持不动", health_cn(sample.health)),
                candidates,
                ..Default::default()
            };
        }

        if self.waiting_for_gap(now) {
            return Decision {
                sample: Some(sample),
                trigger,
                reason: format!("触发 {}，但还没到两次切换的最小间隔", trigger.as_str()),
                ..Default::default()
            };
        }
        if trigger != Trigger::HardDown && trigger != Trigger::Disconnected {
            if let Some(last) = self.last_switch {
                if now - last < ms(self.cfg.cooldown) {
                    return Decision {
                        sample: Some(sample),
                        trigger,
                        reason: format!("触发 {}，但还在冷却期内", trigger.as_str()),
                        ..Default::default()
                    };
                }
            }
        }
        let why = format!("当前网络 {cur} 触发 {}", trigger.as_str());
        let mut scanned = st.clone();
        self.scan_candidates(&mut scanned);
        self.switch_to(now, &scanned, &cur, trigger, &why, dry_run)
    }

    fn waiting_for_gap(&self, now: Millis) -> bool {
        self.last_switch.is_some_and(|last| now - last < ms(self.cfg.min_switch_gap))
    }

    /// 确需挑选候选时才做一次完整扫描；健康保持分支不会走到这里。
    fn scan_candidates(&self, st: &mut State) {
        if self.force_scan {
            return;
        }
        match self.reader.read() {
            Ok(full) => {
                st.visible = full.visible;
                st.networks = full.networks;
            }
            Err(_) => {
                st.visible = false;
                st.networks.clear();
            }
        }
    }

    fn request_switch(&mut self, target: &str, previous: &str, kind: Action, attempts: i32) -> Result<(), String> {
        let requested = self.clock.now_ms();
        self.last_switch = Some(requested);
        self.switcher.switch(target)?;
        self.pending = Some(PendingSwitch {
            target: target.to_string(),
            previous: previous.to_string(),
            kind,
            deadline: requested + ms(self.cfg.verify_timeout),
            attempts,
        });
        Ok(())
    }

    /// 验证刚切过去的网络。返回 Some 表示这次 tick 被验证完全占用。
    fn verify_pending(&mut self, now: Millis, st: &State, dry_run: bool) -> Option<Decision> {
        let p = self.pending.clone()?;
        let cur = st.current.clone();

        // 用户自己动手了：停止验证，什么都不碰。
        if !cur.is_empty() && cur != p.target && cur != p.previous {
            self.pending = None;
            self.suspended = self.has_managed && !self.is_managed(&cur);
            self.event(now, "suspend", &cur, &p.target, Health::Unknown, Trigger::None, "检测到手动切换，已取消验证");
            return Some(Decision {
                action: Action::Suspend,
                reason: format!("验证期间被手动切换到 {cur}"),
                ..Default::default()
            });
        }

        if cur != p.target {
            if now < p.deadline {
                return Some(Decision {
                    reason: format!("等待关联到 {}", p.target),
                    ..Default::default()
                });
            }
            if self.waiting_for_gap(now) {
                return Some(Decision { reason: "关联超时，等待最小切换间隔".into(), ..Default::default() });
            }
            self.penalize(&p.target, now);
            self.event(now, "verify", &p.previous, &p.target, Health::Failed, Trigger::None, &format!("关联到 {} 超时", p.target));
            return Some(self.after_verify_failure(now, st, &p, dry_run));
        }

        let sample = self.prober.probe();
        let awaiting_address = sample.reasons.contains(&Reason::NoAddress);
        if (sample.health == Health::Unknown || awaiting_address) && self.clock.now_ms() < p.deadline {
            return Some(Decision {
                sample: Some(sample),
                reason: format!("正在验证 {}，探测暂时给不出结论", p.target),
                ..Default::default()
            });
        }
        if matches!(sample.health, Health::Healthy | Health::Degraded) {
            self.pending = None;
            self.record(&p.target, &sample, now);
            let verified = self.clock.now_ms();
            let elapsed = verified.saturating_sub(self.last_switch.unwrap_or(now)).max(0);
            self.event(verified, "verified", &p.target, "", sample.health, Trigger::None, &format!("{} 已确认有网，从连接请求到验证通过耗时 {elapsed} 毫秒", p.target));
            return Some(Decision {
                sample: Some(sample),
                reason: format!("{} 已验证通过", p.target),
                ..Default::default()
            });
        }
        let now = self.clock.now_ms();
        if self.waiting_for_gap(now) {
            return Some(Decision {
                sample: Some(sample),
                reason: format!("{} 暂未通过验证，等待最小切换间隔后复查", p.target),
                ..Default::default()
            });
        }
        self.penalize(&p.target, now);
        let message = if sample.health == Health::Unknown || awaiting_address {
            format!("{} 联网验证超时", p.target)
        } else {
            format!("{} 已关联但没有外网", p.target)
        };
        self.event(now, "verify", &p.previous, &p.target, Health::Failed, Trigger::None, &message);
        Some(self.after_verify_failure(now, st, &p, dry_run))
    }

    fn after_verify_failure(&mut self, now: Millis, st: &State, p: &PendingSwitch, dry_run: bool) -> Decision {
        self.pending = None;
        let cur = st.current.clone();
        let mut scanned = st.clone();
        self.scan_candidates(&mut scanned);
        let st = &scanned;

        let cands = self.rank(st, &cur, now);
        let reverting = p.kind == Action::Failback && !p.previous.is_empty();
        if reverting && cur == p.previous {
            let sample = self.prober.probe();
            if sample.health != Health::Unknown {
                self.record(&cur, &sample, self.clock.now_ms());
            }
            let reason = format!("回切未完成，仍连接 {cur}，复查结果：{}", health_cn(sample.health));
            self.event(self.clock.now_ms(), "status", &cur, "", sample.health, Trigger::Failback, &reason);
            return Decision { sample: Some(sample), trigger: Trigger::Failback, reason, candidates: cands, ..Default::default() };
        }
        if reverting && cands.iter().any(|candidate| candidate.eligible && candidate.ssid == p.previous) {
            if let Err(err) = self.request_switch(&p.previous, &cur, Action::Switch, 1) {
                self.penalize(&p.previous, now);
                self.event(now, "error", &cur, &p.previous, Health::Failed, Trigger::Failback, &format!("退回 {} 失败：{err}", p.previous));
                return Decision {
                    trigger: Trigger::Failback,
                    reason: format!("回切失败，退回 {} 也失败：{err}", p.previous),
                    ..Default::default()
                };
            }
            self.event(now, "revert", &p.target, &p.previous, Health::Failed, Trigger::Failback, &format!("回切到 {} 失败，正在验证能否退回 {}", p.target, p.previous));
            return Decision {
                action: Action::Switch,
                target: p.previous.clone(),
                trigger: Trigger::Failback,
                reason: format!("回切失败，正在验证能否退回 {}", p.previous),
                ..Default::default()
            };
        }

        if reverting {
            let why = cands.iter().find(|candidate| candidate.ssid == p.previous)
                .map(|candidate| candidate.why.as_str()).unwrap_or("不在候选列表中");
            self.event(now, "status", &cur, &p.previous, Health::Failed, Trigger::Failback, &format!("跳过退回 {}：{why}", p.previous));
        }
        let Some(best) = first_eligible(&cands) else {
            self.event(now, "status", &cur, "", Health::Failed, Trigger::None, "验证失败，且已经没有可用候选");
            return Decision {
                reason: "验证失败，且已经没有可用候选".to_string(),
                candidates: cands,
                ..Default::default()
            };
        };
        if dry_run {
            return Decision {
                action: Action::Switch,
                target: best.ssid.clone(),
                reason: format!("演练：接下来会尝试 {}", best.ssid),
                candidates: cands,
                ..Default::default()
            };
        }
        if let Err(err) = self.request_switch(&best.ssid, &cur, Action::Switch, p.attempts + 1) {
            self.penalize(&best.ssid, now);
            self.event(now, "error", &cur, &best.ssid, Health::Failed, Trigger::None, &format!("切换到 {} 失败：{err}", best.ssid));
            return Decision {
                reason: format!("切换到 {} 失败：{err}", best.ssid),
                candidates: cands,
                ..Default::default()
            };
        }
        self.event(now, "switch", &cur, &best.ssid, Health::Failed, Trigger::None, &format!("改试下一个候选 {}", best.ssid));
        Decision {
            action: Action::Switch,
            target: best.ssid.clone(),
            reason: "验证失败，改试下一个候选".to_string(),
            candidates: cands,
            ..Default::default()
        }
    }

    fn switch_to(&mut self, now: Millis, st: &State, cur: &str, trigger: Trigger, why: &str, dry_run: bool) -> Decision {
        let cands = self.rank(st, cur, now);
        let Some(best) = first_eligible(&cands) else {
            self.event(now, "status", cur, "", Health::Failed, trigger, &format!("没有可用候选（{why}）"));
            return Decision {
                trigger,
                reason: format!("没有可用候选（{why}）"),
                candidates: cands,
                ..Default::default()
            };
        };
        if dry_run {
            return Decision {
                action: Action::Switch,
                target: best.ssid.clone(),
                trigger,
                reason: format!("演练：会切换到 {}（{why}）", best.ssid),
                candidates: cands,
                ..Default::default()
            };
        }
        if let Err(err) = self.request_switch(&best.ssid, cur, Action::Switch, 1) {
            self.penalize(&best.ssid, now);
            self.event(now, "error", cur, &best.ssid, Health::Failed, trigger, &format!("切换到 {} 失败：{err}", best.ssid));
            return Decision {
                trigger,
                reason: format!("切换到 {} 失败：{err}", best.ssid),
                candidates: cands,
                ..Default::default()
            };
        }
        self.event(now, "switch", cur, &best.ssid, Health::Failed, trigger, &format!("切换到 {}（{why}）", best.ssid));
        Decision {
            action: Action::Switch,
            target: best.ssid.clone(),
            trigger,
            reason: why.to_string(),
            sample: None,
            candidates: cands,
        }
    }

    fn maybe_failback(&mut self, now: Millis, st: &State, cur: &str, sample: &Sample, dry_run: bool) -> Option<Decision> {
        if !self.cfg.failback || !self.has_managed || sample.health != Health::Healthy {
            return None;
        }
        let healthy_since = self.stats.get(&normalize(cur))?.healthy_since?;
        if now - healthy_since < ms(self.cfg.failback_stable) {
            return None;
        }
        let gap = self.cfg.min_switch_gap.max(self.cfg.cooldown);
        if self.last_switch.is_some_and(|last| now - last < ms(gap)) {
            return None;
        }
        let mut scanned = st.clone();
        self.scan_candidates(&mut scanned);
        if !scanned.visible {
            return None;
        }
        let preferred = normalize(&self.preferred()?);
        let pref = self.rank(&scanned, cur, now).into_iter()
            .find(|candidate| candidate.eligible && normalize(&candidate.ssid) == preferred)?.ssid;
        let mut d = Decision {
            action: Action::Failback,
            target: pref.clone(),
            trigger: Trigger::Failback,
            reason: format!("首选网络 {pref} 又可用了"),
            ..Default::default()
        };
        if dry_run {
            d.reason = format!("演练：会回切到 {pref}");
            return Some(d);
        }
        if let Err(err) = self.request_switch(&pref, cur, Action::Failback, 1) {
            self.penalize(&pref, now);
            self.event(now, "error", cur, &pref, sample.health, Trigger::Failback, &format!("回切失败：{err}"));
            d.action = Action::None;
            d.reason = format!("回切到 {pref} 失败：{err}");
            return Some(d);
        }
        self.event(now, "failback", cur, &pref, sample.health, Trigger::Failback, &format!("回切到首选网络 {pref}"));
        Some(d)
    }

    /// 返回已启用且优先级数值最小的托管网络。
    fn preferred(&self) -> Option<String> {
        let mut best: Option<&NetworkPolicy> = None;
        for n in &self.cfg.networks {
            if !n.enabled {
                continue;
            }
            match best {
                None => best = Some(n),
                Some(b) if n.priority < b.priority => best = Some(n),
                _ => {}
            }
        }
        best.map(|n| n.ssid.clone())
    }

    /// 给 CLI 与界面用的候选打分入口。
    pub fn rank_public(&self, st: &State, now: Millis) -> Vec<Scored> {
        self.rank(st, &st.current, now)
    }

    /// 给每个可见网络打分。可用的候选排前面并按分数降序，不可用的跟在后面并带原因。
    fn rank(&self, st: &State, cur: &str, now: Millis) -> Vec<Scored> {
        let mut out: Vec<Scored> = Vec::with_capacity(st.networks.len());
        for n in &st.networks {
            let mut s = Scored {
                ssid: n.ssid.clone(),
                score: 0.0,
                eligible: true,
                why: String::new(),
                parts: HashMap::new(),
            };
            if normalize(&n.ssid) == normalize(cur) {
                s.eligible = false;
                s.why = "当前网络".into();
            } else if !n.saved {
                s.eligible = false;
                s.why = "没有保存配置".into();
            } else if self.has_managed && !self.is_managed(&n.ssid) {
                s.eligible = false;
                s.why = "不在托管列表里".into();
            } else if self.has_managed && !self.managed[&normalize(&n.ssid)].enabled {
                s.eligible = false;
                s.why = "配置里已禁用".into();
            } else if self.cfg.exclude_hotspot && n.hotspot {
                s.eligible = false;
                s.why = "已排除手机热点".into();
            } else if self.cfg.exclude_metered && n.metered {
                s.eligible = false;
                s.why = "已排除计费网络".into();
            } else if n.over_quota {
                s.eligible = false;
                s.why = "流量已超出限额".into();
            }
            if s.eligible {
                if let Some(stat) = self.stats.get(&normalize(&n.ssid)) {
                    if let Some(until) = stat.backoff_until {
                        if now < until {
                            s.eligible = false;
                            s.why = format!("退避中，直到 {}", fmt_ms(until));
                        }
                    }
                }
            }
            s.parts = self.score_parts(n);
            s.score = s.parts.values().sum();
            out.push(s);
        }
        out.sort_by(|a, b| {
            if a.eligible != b.eligible {
                return b.eligible.cmp(&a.eligible);
            }
            if a.score != b.score {
                return b.score.partial_cmp(&a.score).unwrap_or(std::cmp::Ordering::Equal);
            }
            a.ssid.cmp(&b.ssid)
        });
        out
    }

    fn score_parts(&self, n: &Network) -> HashMap<String, f64> {
        let mut parts = HashMap::new();

        let mut priority = 0.5;
        if self.has_managed {
            // 不在托管列表里的网络（当前网络、非托管网络）没有优先级，按 0 处理，
            // 不能用下标访问，否则会 panic。
            let p = self
                .managed
                .get(&normalize(&n.ssid))
                .map(|m| m.priority.max(0))
                .unwrap_or(0);
            priority = 1.0 / (1.0 + p as f64);
        }
        parts.insert("priority".to_string(), 40.0 * priority);

        let mut success = 0.5;
        let mut latency = 0.5;
        let mut penalty = 0.0;
        if let Some(st) = self.stats.get(&normalize(&n.ssid)) {
            if !st.samples.is_empty() {
                let good = st
                    .samples
                    .iter()
                    .filter(|h| **h == Health::Healthy || **h == Health::Degraded)
                    .count();
                success = good as f64 / st.samples.len() as f64;
            }
            if let Some(ema) = st.latency_ema {
                if !self.cfg.slow_latency.is_zero() {
                    let mut r = ema.as_secs_f64() / self.cfg.slow_latency.as_secs_f64();
                    if r > 1.0 {
                        r = 1.0;
                    }
                    latency = 1.0 - r;
                }
            }
            if st.fail_streak > 0 {
                penalty = 12.0 * st.fail_streak as f64;
                if penalty > 60.0 {
                    penalty = 60.0;
                }
            }
        }
        parts.insert("success".to_string(), 25.0 * success);
        parts.insert("latency".to_string(), 15.0 * latency);
        parts.insert("signal".to_string(), 10.0 * clamp01(n.signal as f64 / 100.0));
        parts.insert("band".to_string(), 10.0 * band_score(n.band));
        parts.insert("penalty".to_string(), -penalty);
        parts
    }

    /// 把一次采样折进每网络统计。
    fn record(&mut self, ssid: &str, s: &Sample, now: Millis) {
        let window = self.cfg.intermittent_window;
        let st = self.stat(ssid);
        st.samples.push(s.health);
        if window > 0 && st.samples.len() > window {
            let drop = st.samples.len() - window;
            st.samples.drain(0..drop);
        }
        if s.latency_ms > 0 {
            let lat = s.latency();
            st.latency_ema = Some(match st.latency_ema {
                Some(ema) => Duration::from_secs_f64(ema.as_secs_f64() * 0.7 + lat.as_secs_f64() * 0.3),
                None => lat,
            });
        }
        match s.health {
            Health::Healthy => {
                st.fail_streak = 0;
                st.ok_streak += 1;
                st.last_ok = Some(now);
                st.degraded_since = None;
                st.backoff_until = None;
                if st.healthy_since.is_none() {
                    st.healthy_since = Some(now);
                }
            }
            Health::Degraded => {
                st.fail_streak = 0;
                st.ok_streak = 0;
                st.healthy_since = None;
                if st.degraded_since.is_none() {
                    st.degraded_since = Some(now);
                }
            }
            Health::Failed => {
                st.fail_streak += 1;
                st.ok_streak = 0;
                st.last_fail = Some(now);
                st.healthy_since = None;
                st.degraded_since = None;
            }
            Health::Unknown => {}
        }
    }

    /// 给验证失败的网络加指数退避。
    fn penalize(&mut self, ssid: &str, now: Millis) {
        let base = if self.cfg.backoff_base.is_zero() {
            Duration::from_secs(30)
        } else {
            self.cfg.backoff_base
        };
        let max = self.cfg.backoff_max;
        let st = self.stat(ssid);
        st.fail_streak += 1;
        st.ok_streak = 0;
        st.last_fail = Some(now);

        let mut d = base;
        let mut i = 1;
        while i < st.fail_streak {
            if !max.is_zero() && d >= max {
                break;
            }
            // 饱和乘法：退避上限被配成 0 时这行以前可能溢出 panic（守护线程跟着死）。
            d = d.saturating_mul(2);
            i += 1;
        }
        if !max.is_zero() && d > max {
            d = max;
        }
        st.backoff_until = Some(now + ms(d));
    }

    fn trigger_for(&self, ssid: &str, s: &Sample, now: Millis) -> Trigger {
        let Some(st) = self.stats.get(&normalize(ssid)) else {
            return Trigger::None;
        };
        if st.fail_streak >= self.cfg.hard_fail_threshold {
            return Trigger::HardDown;
        }
        if self.cfg.intermittent_threshold > 0
            && st.samples.len() >= self.cfg.intermittent_threshold as usize
        {
            let failed = st.samples.iter().filter(|h| **h == Health::Failed).count();
            // 只有当前这次也不健康时才按间歇故障处理：网络刚恢复健康，
            // 不该因为窗口里还留着几次历史失败就被换走。
            if failed >= self.cfg.intermittent_threshold as usize && s.health != Health::Healthy {
                return Trigger::Intermittent;
            }
        }
        if s.health == Health::Degraded {
            if let Some(since) = st.degraded_since {
                if now - since >= ms(self.cfg.slow_window) {
                    return Trigger::SustainedSlow;
                }
            }
        }
        Trigger::None
    }

    pub(crate) fn current(&self) -> &str {
        &self.current
    }

    pub(crate) fn cancel_pending(&mut self) {
        self.pending = None;
        self.last_switch = Some(self.clock.now_ms());
    }

    pub(crate) fn preview(&mut self) -> Decision {
        let stats = self.stats.clone();
        let current = self.current.clone();
        let suspended = self.suspended;
        let force_scan = self.force_scan;
        self.force_scan = true;
        let emit = self.emit.take();
        let decision = self.tick(true);
        self.stats = stats;
        self.current = current;
        self.suspended = suspended;
        self.force_scan = force_scan;
        self.emit = emit;
        decision
    }

    /// 是否有一次切换还在等验证结果。
    ///
    /// 自动更新在安装前要问这个：切换中途覆盖安装会打断验证，
    /// 用户看到的是「正在换网 → 程序突然重启」，比晚几分钟装更糟。
    pub fn has_pending(&self) -> bool {
        self.pending.is_some()
    }

    /// 当前统计的只读视图。
    pub fn status(&self) -> Status {
        let mut out = Status {
            current: self.current.clone(),
            pending: self.pending.as_ref().map(|p| p.target.clone()).unwrap_or_default(),
            suspended: self.suspended,
            last_switch: self.last_switch,
            networks: Vec::new(),
        };
        let mut keys: Vec<&String> = self.stats.keys().collect();
        keys.sort();
        for k in keys {
            let s = &self.stats[k];
            out.networks.push(NetStatus {
                ssid: k.clone(),
                fail_streak: s.fail_streak,
                ok_streak: s.ok_streak,
                backoff_until: s.backoff_until,
                latency_ema_ms: s.latency_ema.map(|d| d.as_millis() as u64),
                recent: s.samples.clone(),
                last_fail: s.last_fail,
                last_ok: s.last_ok,
            });
        }
        out
    }
}

fn first_eligible(cands: &[Scored]) -> Option<Scored> {
    cands.iter().find(|s| s.eligible).cloned()
}

/// 把毫秒时间戳格式化成 RFC3339，用于界面与日志。
pub fn fmt_ms(t: Millis) -> String {
    chrono::DateTime::from_timestamp_millis(t)
        .map(|dt| dt.to_rfc3339_opts(chrono::SecondsFormat::Secs, true))
        .unwrap_or_default()
}

#[cfg(test)]
mod tests;
