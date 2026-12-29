//! 用户手动触发的网络体检。与守护探测、策略和流量计数器隔离。
mod load;
mod local;
mod services;

use std::fs;
use std::net::Ipv4Addr;
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex};
use std::time::Duration;

use serde::{Deserialize, Serialize};
use tauri::State;
use tokio::sync::watch;
use tokio::time::timeout;

use crate::state::{emit, Platform, Shared};

#[derive(Default)]
pub struct Session {
    active: Mutex<Option<watch::Sender<()>>>,
}

// 收到取消请求后仍持有本次运行权，直到测量 future 被释放。
struct RunGuard<'a>(&'a Session);

impl Session {
    fn start(&self) -> Result<(RunGuard<'_>, watch::Receiver<()>), String> {
        let mut slot = self.active.lock().unwrap();
        if slot.is_some() {
            return Err("已有体检正在进行".into());
        }
        let (tx, rx) = watch::channel(());
        *slot = Some(tx);
        Ok((RunGuard(self), rx))
    }

    fn cancel(&self) {
        if let Some(tx) = self.active.lock().unwrap().as_ref() {
            let _ = tx.send(());
        }
    }
}

impl Drop for RunGuard<'_> {
    fn drop(&mut self) {
        self.0.active.lock().unwrap().take();
    }
}

#[derive(Serialize, Deserialize)]
pub struct Report {
    time_ms: i64,
    ssid: Option<String>,
    changed: bool,
    compare: bool,
    remote_requested: bool,
    load_requested: bool,
    local: Option<local::LocalReport>,
    web: Option<services::ServicesReport>,
    load: Option<load::LoadReport>,
}

#[derive(Serialize)]
pub struct Outcome {
    report: Report,
    saved: bool,
}

fn private_target(input: &str) -> Result<Option<Ipv4Addr>, String> {
    let input = input.trim();
    if input.is_empty() {
        return Ok(None);
    }
    match input.parse::<Ipv4Addr>() {
        Ok(ip) if ip.is_private() && !matches!(ip.octets()[3], 0 | 255) => Ok(Some(ip)),
        _ => Err("请输入单台设备的私有 IPv4 地址，末段须为 1–254".into()),
    }
}

fn directory(shared: &Shared) -> PathBuf {
    shared.platform.usage_path().with_file_name("health")
}

fn save(dir: &Path, report: &Report) -> std::io::Result<()> {
    use std::io::Write;
    fs::create_dir_all(dir)?;
    let bytes = serde_json::to_vec(report)?;
    let path = dir.join(format!("{}.json", report.time_ms));
    let mut file = fs::File::create_new(path)?;
    file.write_all(&bytes)?;
    file.sync_all()
}

fn recent(dir: &Path) -> std::io::Result<Vec<Report>> {
    let entries = match fs::read_dir(dir) {
        Ok(entries) => entries,
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok(vec![]),
        Err(e) => return Err(e),
    };
    let mut times: Vec<i64> = entries
        .flatten()
        .filter_map(|entry| {
            let name = entry.file_name();
            name.to_str()?.strip_suffix(".json")?.parse().ok()
        })
        .collect();
    times.sort_unstable_by(|a, b| b.cmp(a));
    Ok(times
        .into_iter()
        .filter_map(|time| {
            let path = dir.join(format!("{time}.json"));
            if path.metadata().ok()?.len() > 128 * 1024 {
                return None;
            }
            let entry: Report = serde_json::from_slice(&fs::read(path).ok()?).ok()?;
            (entry.time_ms == time).then_some(entry)
        })
        .take(30)
        .collect())
}

#[tauri::command]
pub async fn health_history(state: State<'_, Arc<Shared>>) -> Result<Vec<Report>, String> {
    let dir = directory(&state);
    tokio::task::spawn_blocking(move || recent(&dir))
        .await
        .ok()
        .and_then(Result::ok)
        .ok_or_else(|| "无法读取本机体检记录".into())
}

#[tauri::command]
pub fn health_cancel(session: State<'_, Session>) {
    session.cancel();
}

async fn network(platform: Platform) -> Option<String> {
    timeout(
        Duration::from_secs(4),
        tokio::task::spawn_blocking(move || platform.wifi().current()),
    )
    .await
    .ok()?
    .ok()?
    .ok()
    .filter(|c| c.connected && !c.ssid.is_empty())
    .map(|c| c.ssid)
}

async fn measure(shared: &Shared, compare: bool, remote: Option<Ipv4Addr>, load: bool) -> Report {
    let stage = |name: &str| emit(&shared.app, "health_stage", serde_json::json!(name));
    let time_ms = chrono::Utc::now().timestamp_millis();
    stage("local");
    let ssid = network(shared.platform.clone()).await;
    let local = timeout(
        Duration::from_secs(30),
        local::run(remote, shared.platform.config().interface),
    )
    .await
    .ok();
    stage("web");
    let web = timeout(Duration::from_secs(30), services::run(compare))
        .await
        .ok();
    let mut changed = ssid != network(shared.platform.clone()).await;
    let transfer = if load && !changed && ssid.is_some() {
        stage("load");
        let result = timeout(Duration::from_secs(35), load::run()).await.ok();
        changed |= ssid != network(shared.platform.clone()).await;
        result
    } else {
        None
    };
    Report {
        time_ms,
        ssid,
        changed,
        compare,
        remote_requested: remote.is_some(),
        load_requested: load,
        local,
        web,
        load: transfer,
    }
}

#[tauri::command]
pub async fn health_run(
    state: State<'_, Arc<Shared>>,
    session: State<'_, Session>,
    compare: bool,
    remote: String,
    load: bool,
) -> Result<Outcome, String> {
    let remote = private_target(&remote)?;
    let (_guard, mut cancel) = session.start()?;
    let report = tokio::select! {
        biased;
        _ = cancel.changed() => return Err("已取消体检，本次未写入历史".into()),
        report = measure(&state, compare, remote, load) => report,
    };
    let dir = directory(&state);
    tokio::task::spawn_blocking(move || Outcome {
        saved: save(&dir, &report).is_ok(),
        report,
    })
    .await
    .map_err(|_| "体检结果处理失败".into())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test]
    #[ignore = "访问本机网关与六个公开网站，仅在联网验收时手动运行"]
    async fn live_quick_check() {
        let local = local::run(None, String::new()).await;
        let web = services::run(false).await;
        println!("{local:?} {web:?}");
        assert!(local.signal_pct.is_some() && local.gateway.is_some());
        assert_eq!(web.services.len(), 6);
        assert!(web.services.iter().all(|s| s.direct.is_none()));
    }

    #[test]
    fn history_skips_broken_reports_and_never_replaces_a_run() {
        let dir = std::env::temp_dir().join(format!(
            "wifipilot-health-{}-{}",
            std::process::id(),
            chrono::Utc::now().timestamp_millis()
        ));
        assert!(recent(&dir).unwrap().is_empty());
        fs::create_dir(&dir).unwrap();
        fs::write(dir.join("999.json"), b"{").unwrap();
        let mut report = Report {
            time_ms: 0,
            ssid: Some("test".into()),
            changed: false,
            compare: false,
            remote_requested: false,
            load_requested: false,
            local: None,
            web: None,
            load: None,
        };
        for n in 1..=31 {
            report.time_ms = n;
            save(&dir, &report).unwrap();
        }
        assert!(save(&dir, &report).is_err());
        let rows = recent(&dir).unwrap();
        assert_eq!((rows.len(), rows[0].time_ms, rows[29].time_ms), (30, 31, 2));
        fs::remove_dir_all(dir).unwrap();
    }

    #[test]
    fn remote_must_be_a_single_private_host() {
        assert_eq!(private_target(" ").unwrap(), None);
        assert!(private_target(" 10.1.2.3 ").unwrap().is_some());
        for bad in ["host", "127.0.0.1", "1.1.1.1", "10.1.1.255", "10.0.0.1/8"] {
            assert!(private_target(bad).is_err());
        }
    }

    #[tokio::test]
    async fn cancellation_does_not_leak_to_next_run() {
        let state = Session::default();
        let (guard, mut cancelled) = state.start().unwrap();
        state.cancel();
        assert!(cancelled.changed().await.is_ok());
        assert!(state.start().is_err());
        drop(guard);
        let (_guard, next) = state.start().unwrap();
        assert!(!next.has_changed().unwrap());
    }
}
