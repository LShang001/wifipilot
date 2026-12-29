use super::*;
use std::collections::HashMap;
use std::sync::atomic::{AtomicI64, Ordering};
use std::sync::{Arc, Mutex};

/// 固定起点，避免测试依赖真实时间。
const BASE_MS: Millis = 1_795_000_000_000;

struct FakeClock(Arc<AtomicI64>);

impl Clock for FakeClock {
    fn now_ms(&self) -> Millis {
        self.0.load(Ordering::SeqCst)
    }
}

struct FakeWifi {
    state: State,
    switches: Vec<String>,
    fail_switch: HashMap<String, String>,
    associate: bool,
}

#[derive(Clone)]
struct Wifi(Arc<Mutex<FakeWifi>>);

fn set_current(state: &mut State, ssid: &str) {
    state.current = ssid.to_string();
    for n in state.networks.iter_mut() {
        n.connected = n.ssid == ssid;
    }
}

impl Wifi {
    fn set_current(&self, ssid: &str) {
        let mut w = self.0.lock().unwrap();
        set_current(&mut w.state, ssid);
    }
    fn set_associate(&self, on: bool) {
        self.0.lock().unwrap().associate = on;
    }
    fn fail_switch(&self, ssid: &str, err: &str) {
        self.0.lock().unwrap().fail_switch.insert(ssid.to_string(), err.to_string());
    }
    fn switches(&self) -> Vec<String> {
        self.0.lock().unwrap().switches.clone()
    }
    fn state(&self) -> State {
        self.0.lock().unwrap().state.clone()
    }
}

impl Reader for Wifi {
    fn read(&self) -> Result<State, String> {
        Ok(self.state())
    }
}

impl Switcher for Wifi {
    fn switch(&self, ssid: &str) -> Result<(), String> {
        let mut w = self.0.lock().unwrap();
        w.switches.push(ssid.to_string());
        if let Some(err) = w.fail_switch.get(ssid) {
            return Err(err.clone());
        }
        if w.associate {
            set_current(&mut w.state, ssid);
        }
        Ok(())
    }
}

struct FakeProbeData {
    seq: Vec<Sample>,
    i: usize,
    current: Sample,
    calls: usize,
}

#[derive(Clone)]
struct Probe(Arc<Mutex<FakeProbeData>>);

impl Prober for Probe {
    fn probe(&self) -> Sample {
        let mut p = self.0.lock().unwrap();
        p.calls += 1;
        if p.i < p.seq.len() {
            let s = p.seq[p.i].clone();
            p.i += 1;
            return s;
        }
        p.current.clone()
    }
}

struct FakeRadio {
    calls: Arc<AtomicI64>,
    err: Option<String>,
}

impl Radio for FakeRadio {
    fn turn_on(&self) -> Result<(), String> {
        self.calls.fetch_add(1, Ordering::SeqCst);
        match &self.err {
            Some(e) => Err(e.clone()),
            None => Ok(()),
        }
    }
}

fn healthy() -> Sample {
    Sample { health: Health::Healthy, latency_ms: 50, reasons: vec![Reason::Ok] }
}

fn degraded() -> Sample {
    Sample { health: Health::Degraded, latency_ms: 3000, reasons: vec![Reason::Slow] }
}

fn failed() -> Sample {
    Sample { health: Health::Failed, latency_ms: 0, reasons: vec![Reason::TransportFailure] }
}

fn unknown() -> Sample {
    Sample { health: Health::Unknown, latency_ms: 0, reasons: vec![Reason::ProbeBusy] }
}

fn net(ssid: &str, signal: i32, band: Band, saved: bool) -> Network {
    Network {
        ssid: ssid.to_string(),
        signal,
        band,
        saved,
        connected: false,
        hotspot: false,
        metered: false,
        over_quota: false,
    }
}

fn state(current: &str, networks: Vec<Network>) -> State {
    let mut st = State { radio_on: true, current: current.to_string(), visible: true, networks };
    if !current.is_empty() {
        set_current(&mut st, current);
    }
    st
}

fn managed(ssids: &[&str]) -> Vec<NetworkPolicy> {
    ssids
        .iter()
        .enumerate()
        .map(|(i, s)| NetworkPolicy { ssid: s.to_string(), priority: i as i32, enabled: true })
        .collect()
}

struct Harness {
    c: Controller,
    clock: Arc<AtomicI64>,
    wifi: Wifi,
    probe: Probe,
    radio_calls: Arc<AtomicI64>,
    events: Arc<Mutex<Vec<Event>>>,
}

fn new_harness(cfg: Config, st: State) -> Harness {
    let clock = Arc::new(AtomicI64::new(BASE_MS));
    let wifi = Wifi(Arc::new(Mutex::new(FakeWifi {
        state: st,
        switches: Vec::new(),
        fail_switch: HashMap::new(),
        associate: true,
    })));
    let probe = Probe(Arc::new(Mutex::new(FakeProbeData {
        seq: Vec::new(),
        i: 0,
        current: healthy(),
        calls: 0,
    })));
    let radio_calls = Arc::new(AtomicI64::new(0));
    let radio = FakeRadio { calls: radio_calls.clone(), err: None };
    let events: Arc<Mutex<Vec<Event>>> = Arc::new(Mutex::new(Vec::new()));
    let sink = events.clone();

    let c = Controller::new(
        cfg,
        Box::new(wifi.clone()),
        Box::new(probe.clone()),
        Box::new(wifi.clone()),
        Some(Box::new(radio)),
        Box::new(FakeClock(clock.clone())),
        Some(Box::new(move |e: &Event| sink.lock().unwrap().push(e.clone()))),
    );

    Harness { c, clock, wifi, probe, radio_calls, events }
}

impl Harness {
    fn advance(&self, d: Duration) {
        self.clock.fetch_add(ms(d), Ordering::SeqCst);
    }

    fn now(&self) -> Millis {
        self.clock.load(Ordering::SeqCst)
    }

    /// 与 Go 版一致：每次 tick 前把时钟拨过一个评估间隔。
    fn tick(&mut self) -> Decision {
        let interval = self.c.config().check_interval;
        self.advance(interval);
        self.c.tick(false)
    }

    fn ticks(&mut self, n: usize) -> Decision {
        let mut d = Decision::default();
        for _ in 0..n {
            d = self.tick();
        }
        d
    }

    fn dry_tick(&mut self) -> Decision {
        let interval = self.c.config().check_interval;
        self.advance(interval);
        self.c.tick(true)
    }

    fn set_probe(&self, s: Sample) {
        self.probe.0.lock().unwrap().current = s;
    }

    fn set_probe_seq(&self, seq: Vec<Sample>) {
        let mut p = self.probe.0.lock().unwrap();
        p.seq = seq;
        p.i = 0;
    }

    fn backoff_of(&self, ssid: &str) -> Option<Millis> {
        self.c.stats.get(&normalize(ssid)).and_then(|s| s.backoff_until)
    }

    fn kinds(&self) -> Vec<String> {
        self.events.lock().unwrap().iter().map(|e| e.kind.clone()).collect()
    }
}

// ---------------------------------------------------------------- 用例 ---

#[test]
fn healthy_stays_on_current_network() {
    let mut cfg = Config::default();
    cfg.networks = managed(&["Main", "Backup"]);
    let mut h = new_harness(
        cfg,
        state("Main", vec![net("Main", 90, Band::Ghz5, true), net("Backup", 70, Band::Ghz5, true)]),
    );
    let d = h.ticks(5);
    assert_eq!(d.action, Action::None);
    assert!(h.wifi.switches().is_empty());
}

#[test]
fn hard_down_switches_to_preferred_candidate() {
    let mut cfg = Config::default();
    cfg.networks = managed(&["A", "B"]);
    let mut h = new_harness(cfg, state("A", vec![net("A", 90, Band::Ghz5, true), net("B", 80, Band::Ghz5, true)]));
    h.set_probe(failed());
    let d = h.ticks(3);
    assert_eq!(d.action, Action::Switch);
    assert_eq!(d.target, "B");
    assert_eq!(d.trigger, Trigger::HardDown);
    assert_eq!(h.wifi.switches(), vec!["B".to_string()]);
}

#[test]
fn priority_beats_signal() {
    let mut cfg = Config::default();
    cfg.networks = managed(&["A", "B", "C"]);
    let mut h = new_harness(
        cfg,
        state(
            "A",
            vec![
                net("A", 90, Band::Ghz5, true),
                net("B", 60, Band::Ghz5, true),
                net("C", 99, Band::Ghz5, true),
            ],
        ),
    );
    h.set_probe(failed());
    let d = h.ticks(3);
    // B 优先级更高，虽然信号比 C 差，仍然胜出。
    assert_eq!(d.target, "B");
}

#[test]
fn hotspot_excluded_by_default() {
    let cfg = Config::default();
    let h = new_harness(cfg, state("A", vec![net("A", 90, Band::Ghz5, true)]));
    h.wifi.0.lock().unwrap().state.networks.push(Network {
        hotspot: true,
        ..net("Phone", 95, Band::Ghz5, true)
    });
    let cands = h.c.rank_public(&h.wifi.state(), h.now());
    let phone = cands.iter().find(|s| s.ssid == "Phone").unwrap();
    assert!(!phone.eligible);
    assert!(phone.why.contains("热点"));
}

#[test]
fn hotspot_allowed_when_configured() {
    let mut cfg = Config::default();
    cfg.exclude_hotspot = false;
    let h = new_harness(cfg, state("A", vec![net("A", 90, Band::Ghz5, true)]));
    h.wifi.0.lock().unwrap().state.networks.push(Network {
        hotspot: true,
        ..net("Phone", 95, Band::Ghz5, true)
    });
    let cands = h.c.rank_public(&h.wifi.state(), h.now());
    let phone = cands.iter().find(|s| s.ssid == "Phone").unwrap();
    assert!(phone.eligible);
}

#[test]
fn unsaved_network_is_never_a_candidate() {
    let cfg = Config::default();
    let h = new_harness(cfg, state("A", vec![net("A", 90, Band::Ghz5, true)]));
    h.wifi.0.lock().unwrap().state.networks.push(net("Guest", 99, Band::Ghz5, false));
    let cands = h.c.rank_public(&h.wifi.state(), h.now());
    let guest = cands.iter().find(|s| s.ssid == "Guest").unwrap();
    assert!(!guest.eligible);
    assert!(guest.why.contains("保存"));
}

#[test]
fn verification_failure_tries_next_candidate() {
    let mut cfg = Config::default();
    cfg.networks = managed(&["A", "B", "C"]);
    let mut h = new_harness(
        cfg,
        state(
            "A",
            vec![
                net("A", 90, Band::Ghz5, true),
                net("B", 80, Band::Ghz5, true),
                net("C", 70, Band::Ghz5, true),
            ],
        ),
    );
    h.set_probe(failed());
    h.ticks(3); // 切到 B
    h.set_probe(healthy());
    let d = h.tick(); // B 验证通过
    assert!(d.reason.contains("验证通过"), "实际：{}", d.reason);
    assert_eq!(h.wifi.switches(), vec!["B".to_string()]);
}

#[test]
fn verification_failure_moves_to_next_candidate() {
    let mut cfg = Config::default();
    cfg.networks = managed(&["A", "B", "C"]);
    let mut h = new_harness(
        cfg,
        state(
            "A",
            vec![
                net("A", 90, Band::Ghz5, true),
                net("B", 80, Band::Ghz5, true),
                net("C", 70, Band::Ghz5, true),
            ],
        ),
    );
    h.set_probe(failed());
    h.ticks(3); // 切到 B
    assert_eq!(h.tick().action, Action::None);
    assert_eq!(h.c.status().pending, "B");
    h.advance(Duration::from_millis(4999));
    assert_eq!(h.c.tick(false).action, Action::None);
    assert_eq!(h.wifi.switches(), vec!["B"]);
    h.advance(Duration::from_millis(1));
    let d = h.c.tick(false);
    assert_eq!(d.action, Action::Switch);
    assert_eq!(d.target, "C");
    assert_eq!(h.wifi.switches(), vec!["B".to_string(), "C".to_string()]);
}

#[test]
fn backoff_excludes_candidate_until_it_expires() {
    let mut cfg = Config::default();
    cfg.backoff_base = Duration::from_secs(30);
    cfg.networks = managed(&["A", "B"]);
    let mut h = new_harness(cfg, state("A", vec![net("A", 90, Band::Ghz5, true), net("B", 80, Band::Ghz5, true)]));
    let now = h.now();
    h.c.penalize("B", now);

    let cands = h.c.rank(&h.wifi.state(), "A", now);
    assert!(!cands.iter().find(|s| s.ssid == "B").unwrap().eligible);

    h.advance(Duration::from_secs(31));
    let cands = h.c.rank(&h.wifi.state(), "A", h.now());
    assert!(cands.iter().find(|s| s.ssid == "B").unwrap().eligible);
}

#[test]
fn backoff_grows_exponentially() {
    let mut cfg = Config::default();
    cfg.backoff_base = Duration::from_secs(30);
    cfg.backoff_max = Duration::from_secs(300);
    let mut h = new_harness(cfg, State { radio_on: true, ..Default::default() });
    let now = h.now();

    h.c.penalize("B", now);
    assert_eq!(h.backoff_of("B").unwrap() - now, ms(Duration::from_secs(30)));

    h.c.penalize("B", now);
    assert_eq!(h.backoff_of("B").unwrap() - now, ms(Duration::from_secs(60)));

    for _ in 0..10 {
        h.c.penalize("B", now);
    }
    assert_eq!(h.backoff_of("B").unwrap() - now, ms(Duration::from_secs(300)));
}

#[test]
fn cooldown_blocks_soft_trigger() {
    let mut cfg = Config::default();
    cfg.cooldown = Duration::from_secs(300);
    cfg.networks = managed(&["A", "B"]);
    let mut h = new_harness(cfg, state("A", vec![net("A", 90, Band::Ghz5, true), net("B", 80, Band::Ghz5, true)]));
    h.set_probe(failed());
    h.ticks(3);
    h.set_probe(healthy());
    h.tick();

    h.set_probe(degraded());
    let d = h.ticks(13); // 刚过 120 秒慢窗口
    assert_eq!(d.action, Action::None);
    assert!(d.reason.contains("冷却"), "实际：{}", d.reason);

    h.advance(Duration::from_secs(200));
    let d = h.tick();
    assert_eq!(d.action, Action::Switch);
    assert_eq!(d.trigger, Trigger::SustainedSlow);
}

#[test]
fn has_pending_tracks_the_verification_window() {
    // 自动更新靠它判断「现在能不能安全覆盖安装」：切换中途装会打断验证。
    let mut cfg = Config::default();
    cfg.networks = managed(&["A", "B"]);
    let mut h = new_harness(
        cfg,
        state("A", vec![net("A", 90, Band::Ghz5, true), net("B", 80, Band::Ghz5, true)]),
    );
    assert!(!h.c.has_pending(), "刚开始不该有待验证的切换");

    h.set_probe(failed());
    h.ticks(3);
    assert!(h.c.has_pending(), "发起切换后应处于待验证状态，自动更新要推迟");

    h.set_probe(healthy());
    h.tick();
    assert!(!h.c.has_pending(), "验证通过后应解除，自动更新可以继续");
}

#[test]
fn hard_down_ignores_cooldown_but_respects_min_gap() {
    let mut cfg = Config::default();
    cfg.cooldown = Duration::from_secs(300);
    // 把最小间隔设得比冷却更长，才能把「最小间隔」这条分支真正走到：
    // 原来的 15 秒在上一次切换后 30 秒就过期了，那段断言其实是空断言。
    cfg.min_switch_gap = Duration::from_secs(60);
    cfg.networks = managed(&["A", "B"]);
    let mut h = new_harness(cfg, state("A", vec![net("A", 90, Band::Ghz5, true), net("B", 80, Band::Ghz5, true)]));
    h.set_probe(failed());
    h.ticks(3);
    h.set_probe(healthy());
    h.tick();

    h.set_probe(failed());
    let d = h.ticks(3);
    assert_eq!(d.action, Action::None, "hard_down 也要等最小切换间隔");
    assert!(d.reason.contains("最小间隔"), "reason={}", d.reason);

    h.advance(Duration::from_secs(60));
    let d = h.tick();
    assert_eq!(d.action, Action::Switch);
    assert_eq!(d.trigger, Trigger::HardDown);
}

#[test]
fn intermittent_trigger() {
    let mut cfg = Config::default();
    cfg.networks = managed(&["A", "B"]);
    let mut h = new_harness(cfg, state("A", vec![net("A", 90, Band::Ghz5, true), net("B", 80, Band::Ghz5, true)]));
    let mut seq = Vec::new();
    for _ in 0..6 {
        seq.push(failed());
        seq.push(healthy());
    }
    h.set_probe_seq(seq);
    // 第 11 次评估时窗口内已累计 6 次失败，间歇性故障就在这一次触发。
    let d = h.ticks(11);
    assert_eq!(d.action, Action::Switch);
    assert_eq!(d.trigger, Trigger::Intermittent);
}

#[test]
fn sustained_slow_trigger() {
    let mut cfg = Config::default();
    cfg.networks = managed(&["A", "B"]);
    let mut h = new_harness(cfg, state("A", vec![net("A", 90, Band::Ghz5, true), net("B", 80, Band::Ghz5, true)]));
    h.set_probe(degraded());
    let d = h.ticks(13);
    assert_eq!(d.action, Action::Switch);
    assert_eq!(d.trigger, Trigger::SustainedSlow);
}

#[test]
fn unmanaged_network_suspends() {
    let mut cfg = Config::default();
    cfg.networks = managed(&["A", "B"]);
    let mut h = new_harness(
        cfg,
        state(
            "Guest",
            vec![net("A", 90, Band::Ghz5, true), net("B", 80, Band::Ghz5, true), net("Guest", 60, Band::Ghz5, true)],
        ),
    );
    let d = h.tick();
    assert_eq!(d.action, Action::Suspend);
    assert!(h.wifi.switches().is_empty());
}

#[test]
fn disconnected_recovery() {
    let mut cfg = Config::default();
    cfg.networks = managed(&["A", "B"]);
    let mut h = new_harness(cfg, state("", vec![net("A", 90, Band::Ghz5, true), net("B", 80, Band::Ghz5, true)]));
    let d = h.tick();
    assert_eq!(d.action, Action::Switch);
    assert_eq!(d.trigger, Trigger::Disconnected);
    assert_eq!(d.target, "A");
}

#[test]
fn disconnected_recovery_can_be_disabled() {
    let mut cfg = Config::default();
    cfg.recover_disconnected = false;
    cfg.networks = managed(&["A", "B"]);
    let mut h = new_harness(cfg, state("", vec![net("A", 90, Band::Ghz5, true)]));
    let d = h.tick();
    assert_eq!(d.action, Action::Suspend);
}

#[test]
fn radio_off_suspends_and_cancels_pending_verification() {
    let cfg = Config::default();
    let mut h = new_harness(cfg, state("", vec![net("A", 80, Band::Ghz5, true)]));
    assert_eq!(h.tick().action, Action::Switch);
    h.wifi.0.lock().unwrap().state.radio_on = false;
    assert_eq!(h.tick().action, Action::Suspend);
    assert!(!h.c.has_pending());
    assert_eq!(h.radio_calls.load(Ordering::SeqCst), 0);
    assert!(h.backoff_of("A").is_none());
    h.wifi.0.lock().unwrap().state.radio_on = true;
    assert_eq!(h.tick().sample.unwrap().health, Health::Healthy);
}

#[test]
fn disabled_recovery_leaves_radio_off() {
    let cfg = Config { recover_disconnected: false, auto_enable_radio: true, ..Config::default() };
    let mut h = new_harness(cfg, State::default());
    assert_eq!(h.tick().action, Action::Suspend);
    assert_eq!(h.radio_calls.load(Ordering::SeqCst), 0);
}

#[test]
fn failed_verification_can_recover_before_the_gap_expires() {
    let mut h = new_harness(Config::default(), state("", vec![net("A", 80, Band::Ghz5, true), net("B", 30, Band::Ghz5, true)]));
    assert_eq!(h.tick().target, "A");
    h.set_probe(failed());
    assert_eq!(h.tick().action, Action::None);
    h.set_probe(healthy());
    assert_eq!(h.tick().sample.unwrap().health, Health::Healthy);
    assert_eq!(h.wifi.switches(), vec!["A"]);
    assert!(!h.c.has_pending());
    assert!(h.backoff_of("A").is_none());
}

#[test]
fn failed_request_respects_gap_even_when_disconnected() {
    let mut h = new_harness(Config::default(), state("", vec![net("A", 80, Band::Ghz5, true), net("B", 30, Band::Ghz5, true)]));
    h.wifi.fail_switch("A", "busy");
    h.tick();
    assert_eq!(h.tick().action, Action::None);
    assert_eq!(h.wifi.switches(), vec!["A"]);
    assert_eq!(h.tick().target, "B");
}

#[test]
fn failback_revert_waits_for_gap() {
    let cfg = Config { failback: true, failback_stable: Duration::ZERO, networks: managed(&["A", "B"]), ..Config::default() };
    let mut h = new_harness(cfg, state("B", vec![net("A", 90, Band::Ghz5, true), net("B", 80, Band::Ghz5, true)]));
    assert_eq!(h.tick().action, Action::Failback);
    h.set_probe(failed());
    assert_eq!(h.tick().action, Action::None);
    assert_eq!(h.wifi.switches(), vec!["A"]);
    h.advance(Duration::from_secs(5));
    assert_eq!(h.c.tick(false).target, "B");
}

#[test]
fn association_timeout_does_not_bypass_gap() {
    let cfg = Config { verify_timeout: Duration::from_secs(5), ..Config::default() };
    let mut h = new_harness(cfg, state("", vec![net("A", 80, Band::Ghz5, true), net("B", 30, Band::Ghz5, true)]));
    h.wifi.set_associate(false);
    assert_eq!(h.tick().target, "A");
    assert_eq!(h.tick().action, Action::None);
    assert_eq!(h.wifi.switches(), vec!["A"]);
    assert_eq!(h.tick().target, "B");
}

#[test]
fn radio_off_is_turned_on() {
    let cfg = Config { auto_enable_radio: true, ..Config::default() };
    let mut h = new_harness(cfg, State::default());
    let d = h.tick();
    assert_eq!(d.action, Action::RadioOn);
    assert_eq!(h.radio_calls.load(Ordering::SeqCst), 1);
}

#[test]
fn failback_disabled_by_default() {
    let mut cfg = Config::default();
    cfg.networks = managed(&["A", "B"]);
    let mut h = new_harness(cfg, state("B", vec![net("A", 90, Band::Ghz5, true), net("B", 80, Band::Ghz5, true)]));
    let d = h.ticks(3);
    assert_eq!(d.action, Action::None);
    assert!(h.wifi.switches().is_empty());
}

#[test]
fn failback_verifies_preferred_network() {
    let mut cfg = Config::default();
    cfg.failback = true;
    cfg.failback_stable = Duration::from_secs(1);
    cfg.networks = managed(&["A", "B"]);
    let mut h = new_harness(cfg, state("B", vec![net("A", 90, Band::Ghz5, true), net("B", 80, Band::Ghz5, true)]));
    assert_eq!(h.tick().action, Action::None);
    let d = h.tick();
    assert_eq!(d.action, Action::Failback);
    assert_eq!(d.target, "A");
    let d = h.tick();
    assert!(d.reason.contains("验证通过"), "实际：{}", d.reason);
    assert_eq!(h.c.status().current, "A");
    assert_eq!(h.c.status().pending, "");
}

#[test]
fn failback_reverts_when_preferred_has_no_internet() {
    let mut cfg = Config::default();
    cfg.failback = true;
    cfg.failback_stable = Duration::from_secs(1);
    cfg.networks = managed(&["A", "B"]);
    let mut h = new_harness(cfg, state("B", vec![net("A", 90, Band::Ghz5, true), net("B", 80, Band::Ghz5, true)]));
    h.ticks(2); // B 满足稳定时长后回切到 A
    h.set_probe(failed());
    h.dry_tick();
    assert_eq!(h.wifi.switches(), vec!["A"]);
    assert_eq!(h.c.status().pending, "A");
    let d = h.tick(); // A 没有外网，退回 B
    assert_eq!(d.action, Action::Switch);
    assert_eq!(d.target, "B");
    assert_eq!(h.wifi.switches(), vec!["A".to_string(), "B".to_string()]);
    assert!(h.backoff_of("A").is_some());
    assert_eq!(h.c.status().pending, "B");
    h.set_probe(healthy());
    assert!(h.tick().reason.contains("验证通过"));
    assert_eq!(h.c.status().current, "B");
}

#[test]
fn failback_rechecks_previous_network_before_reverting() {
    for blocked in ["quota", "disabled", "missing", "metered"] {
        let mut cfg = Config {
            failback: true, failback_stable: Duration::ZERO,
            networks: managed(&["A", "B", "C"]), ..Config::default()
        };
        let mut harness = new_harness(cfg.clone(), state("B", vec![
            net("A", 90, Band::Ghz5, true), net("B", 80, Band::Ghz5, true), net("C", 70, Band::Ghz5, true),
        ]));
        assert_eq!(harness.tick().action, Action::Failback);
        match blocked {
            "quota" => harness.wifi.0.lock().unwrap().state.networks[1].over_quota = true,
            "disabled" => {
                cfg.networks[1].enabled = false;
                harness.c.set_config(cfg);
            }
            "missing" => { harness.wifi.0.lock().unwrap().state.networks.remove(1); }
            _ => harness.wifi.0.lock().unwrap().state.networks[1].metered = true,
        }
        harness.set_probe(failed());
        assert_eq!(harness.ticks(2).target, "C", "{blocked}");
        assert_eq!(harness.wifi.switches(), vec!["A", "C"]);
        assert!(!harness.kinds().contains(&"revert".to_string()));
    }
}

#[test]
fn failback_without_an_eligible_fallback_stops() {
    let cfg = Config { failback: true, failback_stable: Duration::ZERO, networks: managed(&["A", "B"]), ..Config::default() };
    let mut harness = new_harness(cfg, state("B", vec![net("A", 90, Band::Ghz5, true), net("B", 80, Band::Ghz5, true)]));
    assert_eq!(harness.tick().action, Action::Failback);
    harness.wifi.0.lock().unwrap().state.networks[1].over_quota = true;
    harness.set_probe(failed());
    assert_eq!(harness.ticks(2).action, Action::None);
    assert_eq!(harness.wifi.switches(), vec!["A"]);
    assert!(!harness.c.has_pending());
}

#[test]
fn failback_timeout_rechecks_instead_of_reconnecting_current_network() {
    let cfg = Config { failback: true, failback_stable: Duration::ZERO, networks: managed(&["A", "B"]), ..Config::default() };
    let mut harness = new_harness(cfg, state("B", vec![net("A", 90, Band::Ghz5, true), net("B", 80, Band::Ghz5, true)]));
    harness.wifi.set_associate(false);
    assert_eq!(harness.tick().action, Action::Failback);
    let decision = harness.ticks(3);
    assert_eq!(decision.action, Action::None);
    assert_eq!(decision.sample.unwrap().health, Health::Healthy);
    assert!(!harness.c.has_pending());
    assert_eq!(harness.wifi.switches(), vec!["A"]);
}

#[test]
fn verified_event_reports_request_to_confirmation_time() {
    let mut harness = new_harness(Config::default(), state("", vec![net("A", 80, Band::Ghz5, true)]));
    harness.tick();
    harness.advance(Duration::from_millis(1234));
    harness.c.tick(false);
    let events = harness.events.lock().unwrap();
    let verified = events.iter().find(|event| event.kind == "verified").unwrap();
    assert!(verified.message.contains("1234 毫秒"));
}

#[test]
fn failback_excludes_an_over_quota_preferred_network() {
    let mut cfg = Config::default();
    cfg.failback = true;
    cfg.failback_stable = Duration::ZERO;
    cfg.networks = managed(&["A", "B"]);
    let preferred = Network { over_quota: true, ..net("A", 90, Band::Ghz5, true) };
    let mut h = new_harness(cfg, state("B", vec![preferred, net("B", 80, Band::Ghz5, true)]));
    assert_eq!(h.tick().action, Action::None);
    assert!(h.wifi.switches().is_empty());
}

#[test]
fn verification_waits_for_address_and_expires() {
    let mut cfg = Config::default();
    cfg.hard_fail_threshold = 1;
    let timeout = cfg.verify_timeout;
    let mut h = new_harness(cfg, state("A", vec![net("A", 70, Band::Ghz5, true), net("B", 90, Band::Ghz5, true)]));
    h.set_probe(failed());
    assert_eq!(h.tick().target, "B");
    h.set_probe(Sample { health: Health::Failed, latency_ms: 0, reasons: vec![Reason::NoAddress] });
    h.tick();
    assert_eq!(h.c.status().pending, "B");
    assert_eq!(h.wifi.switches(), vec!["B"]);
    h.set_probe(unknown());
    h.advance(timeout);
    h.tick();
    assert_ne!(h.c.status().pending, "B");
    assert!(h.backoff_of("B").is_some());
}

#[test]
fn manual_intervention_cancels_verification() {
    let mut cfg = Config::default();
    cfg.networks = managed(&["A", "B"]);
    let mut h = new_harness(
        cfg,
        state(
            "A",
            vec![
                net("A", 90, Band::Ghz5, true),
                net("B", 80, Band::Ghz5, true),
                net("Guest", 60, Band::Ghz5, true),
            ],
        ),
    );
    h.set_probe(failed());
    h.ticks(3);
    h.wifi.set_current("Guest");
    let d = h.tick();
    assert_eq!(d.action, Action::Suspend);
    assert_eq!(h.c.status().pending, "");
    assert_eq!(h.wifi.switches().len(), 1);
}

#[test]
fn association_timeout_penalises_target() {
    let mut cfg = Config::default();
    cfg.networks = managed(&["A", "B"]);
    let mut h = new_harness(cfg, state("A", vec![net("A", 90, Band::Ghz5, true), net("B", 80, Band::Ghz5, true)]));
    h.wifi.set_associate(false);
    h.set_probe(failed());
    h.ticks(3);
    let timeout = h.c.config().verify_timeout + Duration::from_secs(1);
    h.advance(timeout);
    let d = h.tick();
    assert!(d.reason.contains("没有可用候选"), "实际：{}", d.reason);
    assert!(h.backoff_of("B").is_some());
}

#[test]
fn unknown_probe_does_not_change_state() {
    let mut cfg = Config::default();
    cfg.networks = managed(&["A", "B"]);
    let mut h = new_harness(cfg, state("A", vec![net("A", 90, Band::Ghz5, true), net("B", 80, Band::Ghz5, true)]));
    h.set_probe(unknown());
    let d = h.ticks(5);
    assert_eq!(d.action, Action::None);
    assert!(d.reason.contains("结论"), "实际：{}", d.reason);
    let recorded = h.c.stats.get("a").map(|s| (s.fail_streak, s.samples.len())).unwrap_or((0, 0));
    assert_eq!(recorded, (0, 0));
}

#[test]
fn dry_run_never_switches() {
    let mut cfg = Config::default();
    cfg.networks = managed(&["A", "B"]);
    let mut h = new_harness(cfg, state("A", vec![net("A", 90, Band::Ghz5, true), net("B", 80, Band::Ghz5, true)]));
    h.set_probe(failed());
    let mut d = Decision::default();
    for _ in 0..3 {
        d = h.dry_tick();
    }
    assert_eq!(d.action, Action::Switch);
    assert_eq!(d.target, "B");
    assert!(h.wifi.switches().is_empty());
    assert_eq!(h.c.status().pending, "");
}

#[test]
fn switch_error_penalises_target() {
    let mut cfg = Config::default();
    cfg.networks = managed(&["A", "B"]);
    let mut h = new_harness(cfg, state("A", vec![net("A", 90, Band::Ghz5, true), net("B", 80, Band::Ghz5, true)]));
    h.wifi.fail_switch("B", "access denied");
    h.set_probe(failed());
    let d = h.ticks(3);
    assert_eq!(d.action, Action::None);
    assert!(d.reason.contains("access denied"), "实际：{}", d.reason);
    assert!(h.backoff_of("B").is_some());
}

#[test]
fn rank_puts_eligible_first() {
    let mut cfg = Config::default();
    cfg.networks = managed(&["A", "B", "C"]);
    let h = new_harness(
        cfg,
        state(
            "A",
            vec![
                net("A", 90, Band::Ghz5, true),
                net("B", 80, Band::Ghz5, true),
                net("C", 99, Band::Ghz5, false),
            ],
        ),
    );
    let cands = h.c.rank_public(&h.wifi.state(), h.now());
    assert_eq!(cands[0].ssid, "B");
    assert!(cands[0].eligible);
    assert!(!cands.iter().find(|s| s.ssid == "C").unwrap().eligible);
}

#[test]
fn events_are_emitted_for_switch_and_verify() {
    let mut cfg = Config::default();
    cfg.networks = managed(&["A", "B"]);
    let mut h = new_harness(cfg, state("A", vec![net("A", 90, Band::Ghz5, true), net("B", 80, Band::Ghz5, true)]));
    h.set_probe(failed());
    h.ticks(3);
    h.set_probe(healthy());
    h.tick();
    let kinds = h.kinds();
    assert!(kinds.contains(&"switch".to_string()));
    assert!(kinds.contains(&"verified".to_string()));
}

#[test]
fn over_quota_network_is_not_a_candidate() {
    let cfg = Config::default();
    let h = new_harness(cfg, state("A", vec![net("A", 90, Band::Ghz5, true)]));
    h.wifi.0.lock().unwrap().state.networks.push(Network {
        over_quota: true,
        ..net("Phone", 95, Band::Ghz5, true)
    });
    let cands = h.c.rank_public(&h.wifi.state(), h.now());
    let phone = cands.iter().find(|s| s.ssid == "Phone").unwrap();
    assert!(!phone.eligible);
    assert!(phone.why.contains("限额"), "实际：{}", phone.why);
}

#[test]
fn validate_rejects_broken_configs() {
    let mut cfg = Config::default();
    assert!(cfg.validate().is_ok());

    cfg.hard_fail_threshold = 0;
    assert!(cfg.validate().is_err());

    let mut cfg = Config::default();
    cfg.intermittent_threshold = 30;
    cfg.intermittent_window = 20;
    assert!(cfg.validate().is_err());

    let mut cfg = Config::default();
    cfg.backoff_base = Duration::from_secs(60);
    cfg.backoff_max = Duration::from_secs(30);
    assert!(cfg.validate().is_err());

    let mut cfg = Config::default();
    cfg.networks = vec![
        NetworkPolicy { ssid: "A".into(), priority: 0, enabled: true },
        NetworkPolicy { ssid: "a".into(), priority: 1, enabled: true },
    ];
    assert!(cfg.validate().is_err());
}

// ------------------------------------------------------------ 健康静默测试 ---

struct StaticProbe(Sample);

impl Prober for StaticProbe {
    fn probe(&self) -> Sample {
        self.0.clone()
    }
}

struct QuietReader {
    full: State,
    full_reads: Arc<AtomicI64>,
}

impl Reader for QuietReader {
    fn read(&self) -> Result<State, String> {
        self.full_reads.fetch_add(1, Ordering::SeqCst);
        Ok(self.full.clone())
    }

    fn read_current(&self) -> Result<State, String> {
        Ok(State {
            radio_on: self.full.radio_on,
            current: self.full.current.clone(),
            visible: false,
            networks: Vec::new(),
        })
    }
}

struct QuietSwitch(Arc<Mutex<Vec<String>>>);

impl Switcher for QuietSwitch {
    fn switch(&self, ssid: &str) -> Result<(), String> {
        self.0.lock().unwrap().push(ssid.to_string());
        Ok(())
    }
}

fn quiet_controller(
    sample: Sample,
    current: &str,
    full_reads: Arc<AtomicI64>,
    switched: Arc<Mutex<Vec<String>>>,
) -> Controller {
    let networks = vec![
        net(current, 60, Band::Ghz5, true),
        net("Backup5G", 90, Band::Ghz5, true),
    ];
    let full = state(current, networks);
    let cfg = Config { networks: managed(&[current, "Backup5G"]), ..Config::default() };
    Controller::new(
        cfg,
        Box::new(QuietReader { full, full_reads }),
        Box::new(StaticProbe(sample)),
        Box::new(QuietSwitch(switched)),
        None,
        Box::new(FakeClock(Arc::new(AtomicI64::new(BASE_MS)))),
        None,
    )
}

#[test]
fn healthy_ticks_stay_quiet_without_full_scan() {
    let full_reads = Arc::new(AtomicI64::new(0));
    let switched = Arc::new(Mutex::new(Vec::new()));
    let mut c = quiet_controller(healthy(), "Home5G", full_reads.clone(), switched.clone());

    for _ in 0..5 {
        let d = c.tick(false);
        assert_eq!(d.action, Action::None);
        assert_eq!(d.trigger, Trigger::None);
        assert!(d.candidates.is_empty(), "静默期不应扫描出候选列表");
    }
    assert_eq!(full_reads.load(Ordering::SeqCst), 0, "健康巡检不应触发完整扫描");
    assert!(switched.lock().unwrap().is_empty());

    // 手动预览（如点「评估」）应当立即扫描一次，并在结束后恢复静默。
    c.preview();
    assert_eq!(full_reads.load(Ordering::SeqCst), 1, "手动预览应做一次完整扫描");
    let d = c.tick(false);
    assert_eq!(d.action, Action::None);
    assert_eq!(full_reads.load(Ordering::SeqCst), 1, "预览后应恢复静默巡检");
}

#[test]
fn hard_failure_scans_candidates_and_switches() {
    let full_reads = Arc::new(AtomicI64::new(0));
    let switched = Arc::new(Mutex::new(Vec::new()));
    let mut c = quiet_controller(failed(), "Home5G", full_reads.clone(), switched.clone());

    let mut switched_to = String::new();
    for _ in 0..5 {
        let d = c.tick(false);
        if d.action == Action::Switch {
            switched_to = d.target.clone();
            break;
        }
        assert_eq!(
            full_reads.load(Ordering::SeqCst),
            0,
            "尚未达到切换触发条件前不应扫描周边网络"
        );
    }
    assert_eq!(switched_to, "Backup5G", "触发硬断线后应扫描并切到可用候选");
    assert!(full_reads.load(Ordering::SeqCst) >= 1, "触发切换时应已做过完整扫描");
}
