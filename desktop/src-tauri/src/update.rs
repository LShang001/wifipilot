//! 自动更新：定时查本仓库 Release 的 latest.json，有新版本就下载、验签、覆盖安装并重启。
//!
//! 校验走 tauri-plugin-updater 的 minisign 签名，公钥编在程序里；
//! 没有签名或签名不对的包一律不装。检查在独立线程里做，失败只记状态不弹窗。
//! 自动模式发现新版本直接装；关掉自动更新时只在设置页和通知里提示，等用户点「立即更新」。

use std::sync::mpsc::{channel, Receiver, RecvTimeoutError, Sender};
use std::sync::{Arc, Mutex};
use std::time::{Duration, SystemTime, UNIX_EPOCH};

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
        }
    }
}

/// 更新线程的句柄：状态加上一根能把它从等待里叫醒的管子。
pub struct Updater {
    status: Mutex<Status>,
    in_progress: Mutex<()>,
    trigger: Sender<()>,
    shared: Arc<Shared>,
}

/// 起更新线程，返回给命令层用的句柄。
pub fn start(app: AppHandle, shared: Arc<Shared>) -> Arc<Updater> {
    let current = app.package_info().version.to_string();
    let (tx, rx) = channel::<()>();
    let upd = Arc::new(Updater {
        status: Mutex::new(Status::new(current)),
        in_progress: Mutex::new(()),
        trigger: tx,
        shared,
    });
    let thread_upd = upd.clone();
    std::thread::Builder::new()
        .name("wifipilot-updater".to_string())
        .spawn(move || run(app, thread_upd, rx))
        .expect("起更新线程失败");
    upd
}

/// 等到点或者被叫醒就查一次。装完进程就被替换掉了，不会回到这里。
fn run(app: AppHandle, upd: Arc<Updater>, rx: Receiver<()>) {
    let mut wait = FIRST_CHECK;
    loop {
        match rx.recv_timeout(wait) {
            Ok(()) | Err(RecvTimeoutError::Timeout) => {}
            Err(RecvTimeoutError::Disconnected) => return,
        }
        wait = upd.check_and_maybe_install(&app, true);
    }
}

fn now_ms() -> i64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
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
    /// 让线程立刻查一次，不等下一个周期。
    pub fn trigger(&self) {
        let _ = self.trigger.send(());
    }

    pub fn status(&self) -> Status {
        self.status.lock().unwrap().clone()
    }

    /// 设置页的「立即更新」：不等周期，也不管自动更新开没开，直接查并装。
    /// 在阻塞线程里跑，调用方别在主线程等它。
    pub fn install_now(self: &Arc<Self>, app: &AppHandle) {
        self.check_and_maybe_install(app, false);
    }

    /// 查一次，返回下次该等多久。`respect_auto` 为真时按配置决定装不装。
    fn check_and_maybe_install(self: &Arc<Self>, app: &AppHandle, respect_auto: bool) -> Duration {
        let Ok(_operation) = self.in_progress.try_lock() else {
            return CHECK_EVERY;
        };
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
        if respect_auto && !self.shared.platform.config().auto_update {
            notify(
                app,
                "发现新版本",
                &format!("WiFiPilot {version} 已发布，到设置里更新。"),
            );
            return CHECK_EVERY;
        }
        match self.install(app, update) {
            Ok(()) => CHECK_EVERY,
            Err(e) => {
                self.mark_failed(e);
                RETRY_AFTER
            }
        }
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
        self.edit(|s| {
            s.phase = Phase::Failed;
            s.error = Some(e);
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
