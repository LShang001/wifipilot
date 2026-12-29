//! 仅由用户单独勾选后调用。测量限量 HTTP 传输的有效吞吐，不推断链路饱和。

use reqwest::{header, Client, Response};
use serde::{Deserialize, Serialize};
use std::time::{Duration, Instant};
use tokio::sync::Notify;
use tokio::time::{sleep, timeout};

const DOWN: &str = "https://speed.cloudflare.com/__down";
const UP: &str = "https://speed.cloudflare.com/__up";
const MIB: usize = 1024 * 1024;
const UPLOAD_PARTS: [usize; 9] = [MIB / 4, MIB * 3 / 4, MIB, MIB, MIB, MIB, MIB, MIB, MIB];
const ACK_LIMIT: usize = 4096;
// 探测请求的正文为零。给每次上传回包留出空间，预算不含协议头及重传。
const DOWNLOAD_BYTES: usize = 32 * MIB - UPLOAD_PARTS.len() * ACK_LIMIT;
const PHASE_LIMIT: Duration = Duration::from_secs(8);
const PROBE_LIMIT: Duration = Duration::from_millis(1500);

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum LoadStatus {
    Ok,
    Insufficient,
    #[default]
    Failed,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct LoadLatency {
    pub status: LoadStatus,
    pub samples: u32,
    pub failures: u32,
    pub median_ms: Option<f64>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct LoadTransfer {
    pub status: LoadStatus,
    pub bytes: u64,
    pub elapsed_ms: u64,
    pub mbps: Option<f64>,
    pub latency: LoadLatency,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct LoadReport {
    pub idle: LoadLatency,
    pub download: LoadTransfer,
    pub upload: LoadTransfer,
}

pub async fn run() -> LoadReport {
    // 沿用默认代理路径。禁止跳转或重放，所有请求均随调用方的 future 一起取消。
    let Ok(client) = Client::builder()
        .https_only(true)
        .http1_only()
        .redirect(reqwest::redirect::Policy::none())
        .retry(reqwest::retry::never())
        .connect_timeout(Duration::from_secs(4))
        .timeout(PHASE_LIMIT + Duration::from_secs(1))
        .build()
    else {
        return LoadReport::default();
    };

    let mut idle = Samples::default();
    let _ = timeout(PHASE_LIMIT, idle.collect(&client, 5)).await;
    LoadReport {
        idle: idle.report(),
        download: measure(&client, Direction::Download).await,
        upload: measure(&client, Direction::Upload).await,
    }
}

#[derive(Default)]
struct Samples {
    ms: Vec<f64>,
    failures: u32,
}

impl Samples {
    async fn collect(&mut self, client: &Client, count: usize) {
        for i in 0..count {
            if i > 0 {
                sleep(Duration::from_millis(150)).await;
            }
            let start = Instant::now();
            if matches!(timeout(PROBE_LIMIT, probe(client)).await, Ok(Some(()))) {
                self.ms.push(start.elapsed().as_secs_f64() * 1000.0);
            } else {
                self.failures += 1;
            }
        }
    }

    fn report(mut self) -> LoadLatency {
        self.ms.sort_unstable_by(f64::total_cmp);
        let n = self.ms.len();
        LoadLatency {
            status: match n {
                0 if self.failures > 0 => LoadStatus::Failed,
                0..=2 => LoadStatus::Insufficient,
                _ => LoadStatus::Ok,
            },
            samples: n as u32,
            failures: self.failures,
            median_ms: (n > 0).then(|| (self.ms[(n - 1) / 2] + self.ms[n / 2]) / 2.0),
        }
    }
}

fn get(client: &Client, bytes: usize) -> reqwest::RequestBuilder {
    client
        .get(DOWN)
        .query(&[("bytes", bytes)])
        .header(header::CACHE_CONTROL, "no-cache, no-store")
        .header(header::ACCEPT_ENCODING, "identity")
}

async fn probe(client: &Client) -> Option<()> {
    let response = get(client, 0).send().await.ok()?;
    check_reply(response, 0).await
}

async fn check_reply(mut response: Response, mut remaining: usize) -> Option<()> {
    if !response.status().is_success()
        || response
            .content_length()
            .is_some_and(|n| n > remaining as u64)
    {
        return None;
    }
    while let Some(chunk) = response.chunk().await.ok()? {
        remaining = remaining.checked_sub(chunk.len())?;
    }
    Some(())
}

enum Direction {
    Download,
    Upload,
}

async fn measure(client: &Client, direction: Direction) -> LoadTransfer {
    let active = Notify::new();
    let mut bytes = 0;
    let mut samples = Samples::default();
    let start = Instant::now();
    let result = {
        let transfer = async {
            match direction {
                Direction::Download => download(client, &mut bytes, &active).await,
                Direction::Upload => upload(client, &mut bytes, &active).await,
            }
        };
        let bounded = timeout(PHASE_LIMIT, transfer);
        tokio::pin!(bounded);
        // 首块数据到达或首笔上传确认后才采样。传输先结束时丢弃尚未完成的探测。
        tokio::select! {
            biased;
            result = &mut bounded => result,
            () = async {
                active.notified().await;
                samples.collect(client, 32).await;
            } => bounded.await,
        }
    };
    let elapsed = start.elapsed();
    let status = match result {
        Ok(Some(())) => LoadStatus::Ok,
        Err(_) if bytes > 0 => LoadStatus::Insufficient,
        _ => LoadStatus::Failed,
    };
    summarize(status, bytes, elapsed, samples)
}

fn summarize(
    status: LoadStatus,
    bytes: usize,
    elapsed: Duration,
    samples: Samples,
) -> LoadTransfer {
    LoadTransfer {
        status,
        bytes: bytes as u64,
        elapsed_ms: elapsed.as_millis() as u64,
        mbps: (bytes > 0 && !elapsed.is_zero() && status != LoadStatus::Failed)
            .then(|| bytes as f64 * 8.0 / elapsed.as_secs_f64() / 1_000_000.0),
        latency: samples.report(),
    }
}

async fn download(client: &Client, bytes: &mut usize, active: &Notify) -> Option<()> {
    let mut response = get(client, DOWNLOAD_BYTES).send().await.ok()?;
    if response.status() != reqwest::StatusCode::OK
        || response
            .content_length()
            .is_some_and(|n| n != DOWNLOAD_BYTES as u64)
    {
        return None;
    }
    while *bytes < DOWNLOAD_BYTES {
        let chunk = response.chunk().await.ok()??;
        if chunk.len() > DOWNLOAD_BYTES - *bytes {
            return None;
        }
        if *bytes == 0 && !chunk.is_empty() {
            active.notify_one();
        }
        *bytes += chunk.len();
    }
    Some(())
}

async fn upload(client: &Client, bytes: &mut usize, active: &Notify) -> Option<()> {
    // 只计已收到成功响应的完整分块，超时或取消时不推算在途字节。
    for size in UPLOAD_PARTS {
        let response = client
            .post(UP)
            .header(header::CONTENT_TYPE, "application/octet-stream")
            .body(vec![0u8; size])
            .send()
            .await
            .ok()?;
        check_reply(response, ACK_LIMIT).await?;
        if *bytes == 0 {
            active.notify_one();
        }
        *bytes += size;
    }
    Some(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn payload_budget_includes_all_upload_replies() {
        assert_eq!(UPLOAD_PARTS.iter().sum::<usize>(), 8 * MIB);
        assert_eq!(DOWNLOAD_BYTES + UPLOAD_PARTS.len() * ACK_LIMIT, 32 * MIB);
        assert_eq!(DOWN, "https://speed.cloudflare.com/__down");
        assert_eq!(UP, "https://speed.cloudflare.com/__up");
    }

    #[test]
    fn no_completed_probe_differs_from_failed_probe() {
        assert_eq!(Samples::default().report().status, LoadStatus::Insufficient);
        let report = Samples {
            failures: 2,
            ..Samples::default()
        }
        .report();
        assert_eq!(report.status, LoadStatus::Failed);
        assert_eq!(report.failures, 2);
        assert_eq!(report.median_ms, None);
    }

    #[test]
    fn median_excludes_failures_and_requires_three_successes_for_ok() {
        let short = Samples {
            ms: vec![45.0, 5.0],
            failures: 1,
        }
        .report();
        assert_eq!(short.status, LoadStatus::Insufficient);
        assert_eq!(short.median_ms, Some(25.0));
        let enough = Samples {
            ms: vec![45.0, 5.0, 11.0],
            failures: 1,
        }
        .report();
        assert_eq!(enough.status, LoadStatus::Ok);
        assert_eq!(enough.samples, 3);
        assert_eq!(enough.median_ms, Some(11.0));
    }

    #[test]
    fn rate_uses_observed_bytes_even_for_partial_transfers() {
        let report = summarize(
            LoadStatus::Insufficient,
            1_000_000,
            Duration::from_millis(500),
            Samples::default(),
        );
        assert_eq!(report.elapsed_ms, 500);
        assert_eq!(report.mbps, Some(16.0));
        assert_eq!(report.latency.status, LoadStatus::Insufficient);
        let failed = summarize(LoadStatus::Failed, MIB, PHASE_LIMIT, Samples::default());
        assert_eq!(failed.mbps, None);
    }

    #[test]
    fn report_round_trips_without_raw_errors() {
        let value = serde_json::to_value(LoadReport::default()).unwrap();
        assert_eq!(value["upload"]["status"], "failed");
        assert!(value["download"]["latency"]["median_ms"].is_null());
        let report: LoadReport = serde_json::from_value(value).unwrap();
        assert_eq!(report.idle.status, LoadStatus::Failed);
    }
}
