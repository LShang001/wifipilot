//! 自动更新：定时查本仓库 Release 的 latest.json，有新版本就下载、验签、覆盖安装并重启。
//!
//! 校验走 tauri-plugin-updater 的 minisign 签名，公钥编在程序里；
//! 没有签名或签名不对的包一律不装。检查在独立线程里做，失败只记状态不弹窗。
//!
//! 三条入口，行为各不相同：
//! - 周期检查（自动）：只在配置的时间窗内安装（默认 01:00-05:00 本地时间），
//!   时间窗外只提示一次；连续失败 3 次后熔断，24 小时内不再自动尝试。
//! - 「检查更新」：只查不装，发现新版本停在 Available 并提示。
//! - 「立即更新」：不看时间窗、不看自动更新开关、不受熔断影响，直接装。

use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::time::Duration;

use chrono::Timelike;
use serde::Serialize;
use tauri::AppHandle;
use tauri_plugin_updater::{Update, UpdaterExt};

use crate::state::{emit, Shared};

/// 启动后先等一会儿再查，别和开机时的网络协商挤在一起。
const FIRST_CHECK: Duration = Duration::from_secs(90);
/// 两次检查之间的间隔。
const CHECK_EVERY: Duration = Duration::from_secs(6 * 3600);
/// 检查失败后的重试间隔。
const RETRY_AFTER: Duration = Duration::from_secs(30 * 60);
/// 单次网络请求的超时。
const HTTP_TIMEOUT: Duration = Duration::from_secs(60);
/// 连续失败多少次后熔断。
const FAILURE_LIMIT: u32 = 3;
/// 熔断后多久才再试一次自动安装。
const BREAKER_COOLDOWN_MS: i64 = 24 * 3600 * 1000;

/// 更新线程现在在干什么。
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize)]
#[serde(rename_all = "snake_case")]
pub enum Phase {
    #[default]
    Idle,
    Checking,
    UpToDate,
    Available,
    Downloading,
    Installing,
    Failed,
}

/// 给界面看的更新状态。
#[derive(Clone, Debug, Serialize)]
pub struct Status {
    pub phase: Phase,
    pub current_version: String,
    pub available_version: Option<String>,
    pub notes: Option<String>,
    pub checked_at_ms: Option<i64>,
    pub downloaded_bytes: Option<u64>,
    pub total_bytes: Option<u64>,
    pub error: Option<String>,
    /// 连续失败次数，达到上限后自动安装熔断。
    pub consecutive_failures: u32,
    /// 自动安装当前是否被熔断挡住。
    pub breaker_open: bool,
}

impl Status {
    fn new(current_version: String) -> Self {
        Status {
            phase: Phase::Idle,
            current_version,
            available_version: None,
            notes: None,
            checked_at_ms: None,
            downloaded_bytes: None,
            total_bytes: None,
            error: None,
            consecutive_failures: 0,
            breaker_open: false,
        }
    }
}

/// 一次检查之后要做什么。
#[derive(Clone, Copy, PartialEq, Eq)]
enum Mode {
    /// 周期检查：受自动更新开关、时间窗与熔断约束。
    Auto,
    /// 「检查更新」：只查不装。
    CheckOnly,
    /// 「立即更新」：什么都拦不住。
    Install,
}

/// 自动安装的失败账：连续几次、最近一次是什么时候。
#[derive(Default)]
struct Failures {
    consecutive: u32,
    last_ms: i64,
}

/// 「同一时刻只跑一件事」的占用标记。线程里持有，Drop 时自动放开。
struct Busy(Arc<AtomicBool>);

impl Drop for Busy {
    fn drop(&mut self) {
        self.0.store(false, Ordering::SeqCst);
    }
}

/// 更新线程的句柄：状态、占用标记、失败账。
pub struct Updater {
    status: Mutex<Status>,
    busy: Arc<AtomicBool>,
    failures: Mutex<Failures>,
    /// 时间窗外已经提示过哪个版本，避免每个周期都弹一遍。
    notified: Mutex<Option<String>>,
    shared: Arc<Shared>,
}

/// 起更新线程，返回给命令层用的句柄。
pub fn start(app: AppHandle, shared: Arc<Shared>) -> Arc<Updater> {
    let current = app.package_info().version.to_string();
    let upd = Arc::new(Updater {
        status: Mutex::new(Status::new(current)),
        busy: Arc::new(AtomicBool::new(false)),
        failures: Mutex::new(Failures::default()),
        notified: Mutex::new(None),
        shared,
    });
    let thread_upd = upd.clone();
    std::thread::Builder::new()
        .name("wifipilot-updater".to_string())
        .spawn(move || run(app, thread_upd))
        .expect("起更新线程失败");
    upd
}

/// 到点就查一次。装完进程就被替换掉了，不会回到这里。
fn run(app: AppHandle, upd: Arc<Updater>) {
    let mut wait = FIRST_CHECK;
    loop {
        std::thread::sleep(wait);
        let Some(busy) = upd.begin() else {
            // 界面上有人正在查或正在装，这一轮跳过。
            wait = CHECK_EVERY;
            continue;
        };
        wait = upd.cycle(&app, Mode::Auto);
        drop(busy);
    }
}

fn now_ms() -> i64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_millis() as i64)
        .unwrap_or(0)
}

fn notify(app: &AppHandle, title: &str, body: &str) {
    let _ = tauri_plugin_notification::NotificationExt::notification(app)
        .builder()
        .title(title)
        .body(body)
        .show();
}

impl Updater {
    pub fn status(&self) -> Status {
        let mut s = self.status.lock().unwrap().clone();
        s.breaker_open = self.breaker_open();
        s
    }

    /// 「检查更新」：只查不装。抢不到锁就立刻回报，命令层好把原因显示给用户。
    pub fn request_check(self: &Arc<Self>, app: &AppHandle) -> Result<(), String> {
        self.spawn(app, Mode::CheckOnly, "wifipilot-update-check")
    }

    /// 「立即更新」：不看时间窗、不看开关、不受熔断影响，直接查并装。
    pub fn request_install(self: &Arc<Self>, app: &AppHandle) -> Result<(), String> {
        self.spawn(app, Mode::Install, "wifipilot-update-install")
    }

    /// 在调用线程里抢占用标记，再把实际工作丢给后台线程，这样「正在忙」能当场返回。
    fn spawn(self: &Arc<Self>, app: &AppHandle, mode: Mode, name: &str) -> Result<(), String> {
        let Some(busy) = self.begin() else {
            return Err("已有更新检查或安装在进行".to_string());
        };
        let upd = self.clone();
        let app = app.clone();
        match std::thread::Builder::new().name(name.to_string()).spawn(move || {
            // 占用标记随线程走：这一轮没跑完之前，下一次请求会被拒绝。
            let _busy = busy;
            upd.cycle(&app, mode);
        }) {
            Ok(_) => Ok(()),
            Err(e) => Err(format!("起更新线程失败：{e}")),
        }
    }

    /// 抢占占用标记。失败时标记已被自动放开（Busy 的 Drop），不会泄漏。
    fn begin(&self) -> Option<Busy> {
        if self.busy.compare_exchange(false, true, Ordering::SeqCst, Ordering::SeqCst).is_ok() {
            Some(Busy(self.busy.clone()))
        } else {
            None
        }
    }

    /// 查一次并按模式决定装不装，返回下次该等多久。调用方必须已经持有 `in_progress`。
    fn cycle(self: &Arc<Self>, app: &AppHandle, mode: Mode) -> Duration {
        self.edit(|s| {
            s.phase = Phase::Checking;
            s.error = None;
        });
        let update = match check(app, &self.shared) {
            Ok(u) => u,
            Err(e) => {
                self.mark_failed(e);
                return RETRY_AFTER;
            }
        };
        let update = match update {
            None => {
                self.shared.log.write(serde_json::json!({ "kind": "update", "message": "已是最新" }));
                self.clear_failures();
                self.edit(|s| {
                    s.phase = Phase::UpToDate;
                    s.checked_at_ms = Some(now_ms());
                    s.available_version = None;
                    s.notes = None;
                });
                return CHECK_EVERY;
            }
            Some(u) => u,
        };
        let version = update.version.clone();
        self.shared.log.write(serde_json::json!({
            "kind": "update",
            "message": format!("发现新版本 {version}"),
        }));
        self.edit(|s| {
            s.phase = Phase::Available;
            s.checked_at_ms = Some(now_ms());
            s.available_version = Some(version.clone());
            s.notes = update.body.clone();
        });

        match mode {
            Mode::CheckOnly => {
                notify(
                    app,
                    "发现新版本",
                    &format!("WiFiPilot {version} 已发布，到设置里更新。"),
                );
                CHECK_EVERY
            }
            Mode::Install => match self.install(app, update) {
                Ok(()) => {
                    self.clear_failures();
                    CHECK_EVERY
                }
                Err(e) => {
                    self.mark_failed(e);
                    RETRY_AFTER
                }
            },
            Mode::Auto => {
                let cfg = self.shared.platform.config();
                if !cfg.auto_update {
                    notify(
                        app,
                        "发现新版本",
                        &format!("WiFiPilot {version} 已发布，到设置里更新。"),
                    );
                    return CHECK_EVERY;
                }
                // 默认不限时间（00:00-00:00）：发现就装。只有用户自己在配置里
                // 指定了时间窗（例如 01:00-05:00）时，窗外才降级为只提示。
                if !window_open(&cfg) {
                    self.notify_once(app, &version, "不在自动安装的时间窗内");
                    return CHECK_EVERY;
                }
                // 正在切网或验证时推迟：覆盖安装会把一次切换验证打断，
                // 用户看到的是「正在换网 → 程序突然重启」。十分钟后再试。
                if self.shared.switch_in_progress() {
                    self.shared.log.write(serde_json::json!({
                        "kind": "update",
                        "message": format!("正在切换网络，推迟安装 {version}"),
                    }));
                    return RETRY_AFTER;
                }
                if self.breaker_open() {
                    self.shared.log.write(serde_json::json!({
                        "kind": "update",
                        "message": format!("自动更新已熔断，暂不安装 {version}"),
                    }));
                    return CHECK_EVERY;
                }
                match self.install(app, update) {
                    Ok(()) => {
                        self.clear_failures();
                        CHECK_EVERY
                    }
                    Err(e) => {
                        self.mark_failed(e);
                        if self.breaker_open() {
                            self.shared.log.write(serde_json::json!({
                                "kind": "update",
                                "message": "自动更新连续失败，已熔断，24 小时内不再自动尝试",
                            }));
                            CHECK_EVERY
                        } else {
                            RETRY_AFTER
                        }
                    }
                }
            }
        }
    }

    /// 时间窗外每个版本只提示一次，别每个周期都弹。
    fn notify_once(&self, app: &AppHandle, version: &str, why: &str) {
        {
            let mut seen = self.notified.lock().unwrap();
            if seen.as_deref() == Some(version) {
                return;
            }
            *seen = Some(version.to_string());
        }
        self.shared.log.write(serde_json::json!({
            "kind": "update",
            "message": format!("发现新版本 {version}，{why}，只提示不安装"),
        }));
        notify(
            app,
            "发现新版本",
            &format!("WiFiPilot {version} 已发布，到设置里更新。"),
        );
    }

    /// 自动安装是否被熔断挡住：连续失败够多次，且还在冷却期内。
    fn breaker_open(&self) -> bool {
        let f = self.failures.lock().unwrap();
        f.consecutive >= FAILURE_LIMIT && now_ms() - f.last_ms < BREAKER_COOLDOWN_MS
    }

    fn clear_failures(&self) {
        {
            let mut f = self.failures.lock().unwrap();
            f.consecutive = 0;
            f.last_ms = 0;
        }
        // 先放掉 failures 锁再改状态：status() 是先拿状态锁再拿 failures 锁，顺序不能反。
        self.edit(|s| {
            s.consecutive_failures = 0;
            s.breaker_open = false;
        });
    }

    /// 下载、验签、启动安装器。Windows 上安装器一起来本进程就退出，正常不返回。
    fn install(self: &Arc<Self>, app: &AppHandle, update: Update) -> Result<(), String> {
        let version = update.version.clone();
        self.edit(|s| s.phase = Phase::Installing);
        notify(
            app,
            "正在更新",
            &format!("正在安装 WiFiPilot {version}，完成后自动重启。"),
        );
        self.shared.log.write(serde_json::json!({
            "kind": "update",
            "message": format!("开始安装 {version}（当前 {}）", update.current_version),
        }));

        let progress = self.clone();
        let on_chunk = move |downloaded: usize, total: Option<u64>| {
            progress.edit(|s| {
                s.phase = Phase::Downloading;
                s.downloaded_bytes = Some(downloaded as u64);
                s.total_bytes = total;
            });
        };
        let result = tauri::async_runtime::block_on(update.download_and_install(on_chunk, || {}));
        match result {
            Ok(()) => {
                // 到这里说明安装器已经起来但进程没退（非 Windows 才会这样），照退出处理。
                std::process::exit(0);
            }
            Err(e) => Err(e.to_string()),
        }
    }

    fn mark_failed(&self, e: String) {
        self.shared.log.write(serde_json::json!({
            "kind": "update_error",
            "message": e,
        }));
        let (consecutive, last_ms) = {
            let mut f = self.failures.lock().unwrap();
            f.consecutive += 1;
            f.last_ms = now_ms();
            (f.consecutive, f.last_ms)
        };
        self.edit(|s| {
            s.phase = Phase::Failed;
            s.error = Some(e);
            s.consecutive_failures = consecutive;
            s.breaker_open = consecutive >= FAILURE_LIMIT
                && now_ms() - last_ms < BREAKER_COOLDOWN_MS;
        });
    }

    /// 改状态并推给界面。
    fn edit(&self, f: impl FnOnce(&mut Status)) {
        {
            let mut s = self.status.lock().unwrap();
            f(&mut s);
        }
        let status = serde_json::to_value(self.status()).unwrap_or_default();
        emit(&self.shared.app, "update", status);
    }
}

/// 向 GitHub 要 latest.json，有比当前新的版本就返回它。
/// 进程退出前的钩子也在这里挂：把流量统计落盘、记一条日志。
fn check(app: &AppHandle, shared: &Arc<Shared>) -> Result<Option<Update>, String> {
    let before = shared.clone();
    let updater = app
        .updater_builder()
        .timeout(HTTP_TIMEOUT)
        .on_before_exit(move || {
            before.flush_usage();
            before.log.write(serde_json::json!({
                "kind": "update",
                "message": "安装器已启动，进程退出",
            }));
            before.log.close();
        })
        .build()
        .map_err(|e| e.to_string())?;
    tauri::async_runtime::block_on(updater.check()).map_err(|e| e.to_string())
}

/// 现在是否落在自动安装的时间窗内。配置写坏时按「不自动安装」处理，交给手动更新。
fn window_open(cfg: &crate::config::File) -> bool {
    let Some((start, end)) = cfg.auto_update_window_minutes() else {
        return false;
    };
    let now = chrono::Local::now();
    let minutes = now.hour() * 60 + now.minute();
    crate::config::in_window(minutes, start, end)
}
