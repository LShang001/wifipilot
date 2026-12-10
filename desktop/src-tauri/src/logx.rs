//! JSON Lines 日志：追加写、按大小轮转、文件不可用时重试并如实记账。
//!
//! 只写调用方给的字段，不写响应正文、请求头或任何凭据。

use std::fs::{self, File, OpenOptions};
use std::io::Write;
use std::path::{Path, PathBuf};
use std::sync::Mutex;
use std::time::{Duration, Instant};

use crate::policy;

/// 轮转阈值。测试会临时调小。
static MAX_SIZE: Mutex<u64> = Mutex::new(5 << 20);
const REOPEN_INTERVAL: Duration = Duration::from_secs(1);

pub fn set_max_size_for_test(bytes: u64) {
    *MAX_SIZE.lock().unwrap() = bytes;
}

struct Inner {
    path: Option<PathBuf>,
    file: Option<File>,
    size: u64,
    closed: bool,
    last_err: Option<String>,
    dropped: u64,
    last_try: Option<Instant>,
    /// 上一次轮转失败的时间；失败后一分钟内不再重试。
    rotate_blocked: Option<Instant>,
}

pub struct Logger {
    inner: Mutex<Inner>,
}

impl Logger {
    /// 打开日志文件。路径为空时返回一个丢弃写入的日志器。
    pub fn new(path: Option<PathBuf>) -> Result<Logger, String> {
        let mut inner = Inner {
            path: path.clone(),
            file: None,
            size: 0,
            closed: false,
            last_err: None,
            dropped: 0,
            last_try: None,
            rotate_blocked: None,
        };
        if let Some(p) = &path {
            if let Some(dir) = p.parent() {
                fs::create_dir_all(dir).map_err(|e| format!("创建日志目录 {} 失败：{e}", dir.display()))?;
            }
            let f = open_append(p)?;
            inner.size = f.metadata().map(|m| m.len()).unwrap_or(0);
            inner.file = Some(f);
        }
        Ok(Logger { inner: Mutex::new(inner) })
    }

    pub fn path(&self) -> Option<PathBuf> {
        self.inner.lock().unwrap().path.clone()
    }

    /// 追加一条记录。文件不可用时按节流间隔重试，期间丢掉的条数在恢复后补记。
    pub fn write(&self, mut rec: serde_json::Value) {
        let mut g = self.inner.lock().unwrap();
        if g.path.is_none() || g.closed {
            return;
        }
        if g.file.is_none() {
            if !reopen(&mut g) {
                g.dropped += 1;
                return;
            }
            report_recovered(&mut g);
            if g.file.is_none() {
                g.dropped += 1;
                return;
            }
        }
        append(&mut g, &mut rec);
    }

    /// 记一条策略事件。
    pub fn event(&self, e: &policy::Event) {
        self.write(serde_json::json!({
            "time": policy::fmt_ms(e.time_ms),
            "kind": e.kind,
            "ssid": e.ssid,
            "target": e.target,
            "health": e.health.as_str(),
            "trigger": e.trigger.as_str(),
            "message": e.message,
        }));
    }

    /// 当前阻碍写日志的错误，没有则返回 None。
    pub fn err(&self) -> Option<String> {
        self.inner.lock().unwrap().last_err.clone()
    }

    pub fn close(&self) {
        let mut g = self.inner.lock().unwrap();
        g.closed = true;
        g.file = None;
    }
}

fn open_append(path: &Path) -> Result<File, String> {
    OpenOptions::new()
        .create(true)
        .append(true)
        .open(path)
        .map_err(|e| format!("打开日志 {} 失败：{e}", path.display()))
}

fn append(g: &mut Inner, rec: &mut serde_json::Value) {
    let Some(f) = g.file.as_mut() else {
        return;
    };
    if let Some(obj) = rec.as_object_mut() {
        obj.insert(
            "time".to_string(),
            serde_json::Value::String(chrono::Utc::now().to_rfc3339_opts(chrono::SecondsFormat::Nanos, true)),
        );
    }
    let Ok(mut line) = serde_json::to_vec(rec) else {
        return;
    };
    line.push(b'\n');
    match f.write_all(&line) {
        Ok(()) => {
            g.size += line.len() as u64;
            if g.size > *MAX_SIZE.lock().unwrap() {
                // 轮转被拒（文件被占用）后一分钟内不再重试，免得每条记录都开关一次句柄。
                let blocked = g.rotate_blocked.is_some_and(|t| t.elapsed() < Duration::from_secs(60));
                if !blocked {
                    rotate(g);
                }
            }
        }
        Err(e) => {
            // 写失败（磁盘满、句柄失效）不能静默：丢掉句柄，下一次写入会走重开路径；
            // 丢一条记一条，恢复后在日志里补记丢了多少条。
            g.file = None;
            g.dropped += 1;
            g.last_err = Some(format!("写入日志失败：{e}"));
        }
    }
}

fn rotate(g: &mut Inner) {
    let Some(path) = g.path.clone() else {
        return;
    };
    g.file = None;
    for i in (1..3).rev() {
        let _ = fs::rename(suffixed(&path, i), suffixed(&path, i + 1));
    }
    if fs::rename(&path, suffixed(&path, 1)).is_err() {
        // Windows 上日志文件被别的进程占着时 rename 会失败。继续往原文件追加，
        // 记下错误并节流一分钟，否则每条记录都会走一遍「关句柄→改名→重开」。
        g.rotate_blocked = Some(Instant::now());
        match open_append(&path) {
            Ok(f) => {
                g.size = f.metadata().map(|m| m.len()).unwrap_or(0);
                g.file = Some(f);
                g.last_err = Some("日志轮转失败：文件被占用，稍后重试".to_string());
            }
            Err(e) => g.last_err = Some(e),
        }
        return;
    }
    g.rotate_blocked = None;
    g.size = 0;
    g.last_try = Some(Instant::now());
    match open_append(&path) {
        Ok(f) => {
            g.size = f.metadata().map(|m| m.len()).unwrap_or(0);
            g.file = Some(f);
            g.last_err = None;
        }
        Err(e) => g.last_err = Some(e),
    }
}

fn suffixed(path: &Path, n: u32) -> PathBuf {
    let mut s = path.as_os_str().to_os_string();
    s.push(format!(".{n}"));
    PathBuf::from(s)
}

/// 重开日志文件。返回文件是否可用。
fn reopen(g: &mut Inner) -> bool {
    let Some(path) = g.path.clone() else {
        return false;
    };
    if g.closed {
        return false;
    }
    if let Some(last) = g.last_try {
        if last.elapsed() < REOPEN_INTERVAL {
            return false;
        }
    }
    g.last_try = Some(Instant::now());
    match open_append(&path) {
        Ok(f) => {
            g.size = f.metadata().map(|m| m.len()).unwrap_or(0);
            g.file = Some(f);
            true
        }
        Err(e) => {
            g.last_err = Some(e);
            false
        }
    }
}

/// 恢复后补记一条：说明期间丢了多少条、原因是什么。
fn report_recovered(g: &mut Inner) {
    let Some(err) = g.last_err.take() else {
        g.dropped = 0;
        return;
    };
    let dropped = g.dropped;
    g.dropped = 0;
    let mut rec = serde_json::json!({
        "kind": "log_error",
        "message": format!("日志重开失败，期间丢了 {dropped} 条记录：{err}"),
    });
    append(g, &mut rec);
}

#[cfg(test)]
mod tests {
    use super::*;

    fn tmp(name: &str) -> PathBuf {
        let dir = std::env::temp_dir().join("wifipilot-logx-test");
        fs::create_dir_all(&dir).unwrap();
        dir.join(name)
    }

    #[test]
    fn writes_json_lines() {
        let p = tmp("basic.jsonl");
        let _ = fs::remove_file(&p);
        let log = Logger::new(Some(p.clone())).unwrap();
        log.write(serde_json::json!({"kind": "a"}));
        log.write(serde_json::json!({"kind": "b"}));
        log.close();
        let text = fs::read_to_string(&p).unwrap();
        let lines: Vec<&str> = text.lines().collect();
        assert_eq!(lines.len(), 2);
        let first: serde_json::Value = serde_json::from_str(lines[0]).unwrap();
        assert_eq!(first["kind"], "a");
        assert!(first["time"].is_string());
        let _ = fs::remove_file(&p);
    }

    #[test]
    fn rotates_and_keeps_three_generations() {
        let p = tmp("rotate.jsonl");
        for suffix in ["", ".1", ".2", ".3"] {
            let _ = fs::remove_file(format!("{}{}", p.display(), suffix));
        }
        set_max_size_for_test(256);
        let log = Logger::new(Some(p.clone())).unwrap();
        for i in 0..40 {
            log.write(serde_json::json!({"kind": "x", "i": i, "pad": "0123456789012345678901234567890"}));
        }
        log.close();
        set_max_size_for_test(5 << 20);
        assert!(suffixed(&p, 1).exists());
        assert!(suffixed(&p, 2).exists());
        for suffix in ["", ".1", ".2", ".3"] {
            let _ = fs::remove_file(format!("{}{}", p.display(), suffix));
        }
    }

    #[test]
    fn nil_path_discards_writes() {
        let log = Logger::new(None).unwrap();
        log.write(serde_json::json!({"kind": "a"}));
        assert!(log.err().is_none());
    }

    #[test]
    fn policy_event_is_recorded_with_all_fields() {
        let p = tmp("event.jsonl");
        let _ = fs::remove_file(&p);
        let log = Logger::new(Some(p.clone())).unwrap();
        log.event(&policy::Event {
            time_ms: 1_795_000_000_000,
            kind: "switch".into(),
            ssid: "A".into(),
            target: "B".into(),
            health: policy::Health::Failed,
            trigger: policy::Trigger::HardDown,
            message: "切换到 B".into(),
        });
        log.close();
        let text = fs::read_to_string(&p).unwrap();
        let v: serde_json::Value = serde_json::from_str(text.lines().next().unwrap()).unwrap();
        assert_eq!(v["kind"], "switch");
        assert_eq!(v["ssid"], "A");
        assert_eq!(v["target"], "B");
        assert_eq!(v["health"], "failed");
        assert_eq!(v["trigger"], "hard_down");
        let _ = fs::remove_file(&p);
    }
}
