//! 连通性探测：不把「ping 通」当在线。
//!
//! 每个端点都要校验状态码与正文，因为 captive portal 会用登录页回答 HTTP；
//! 探测还绑定 WiFi 网卡的源地址，VPN 或 TUN 网卡就没法替 WiFi 回答。

use std::net::IpAddr;
use std::sync::Mutex;
use std::time::{Duration, Instant};

use serde::{Deserialize, Serialize};

use crate::policy::{Health, Reason, Sample};

/// 一个探测端点。status 是必须回来的状态码（0 表示接受任意 2xx），
/// body 是必须出现在响应正文里的片段。
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Endpoint {
    pub url: String,
    #[serde(default)]
    pub status: u16,
    #[serde(default)]
    pub body: String,
}

/// 默认端点：大陆可达，且 captive portal 伪造不了。
pub fn default_endpoints() -> Vec<Endpoint> {
    vec![
        Endpoint { url: "http://connect.rom.miui.com/generate_204".into(), status: 204, body: String::new() },
        Endpoint { url: "http://wifi.vivo.com.cn/generate_204".into(), status: 204, body: String::new() },
        Endpoint { url: "http://connectivitycheck.platform.hicloud.com/generate_204".into(), status: 204, body: String::new() },
        Endpoint {
            url: "http://www.msftconnecttest.com/connecttest.txt".into(),
            status: 200,
            body: "Microsoft Connect Test".into(),
        },
        Endpoint { url: "http://captive.apple.com/hotspot-detect.html".into(), status: 200, body: "Success".into() },
        Endpoint { url: "https://cp.cloudflare.com/generate_204".into(), status: 204, body: String::new() },
    ]
}

#[derive(Debug, Clone)]
pub struct Options {
    pub endpoints: Vec<Endpoint>,
    pub timeout: Duration,
    pub slow_latency: Duration,
    /// 先试前几个端点。任一通过就判定有网，剩下的跳过。
    /// 0 表示默认值 2；负值（用 usize::MAX 表示）关掉快路径，全量探测。
    pub fast_endpoints: usize,
}

impl Default for Options {
    fn default() -> Self {
        Options {
            endpoints: default_endpoints(),
            timeout: Duration::from_secs(5),
            slow_latency: Duration::from_millis(2500),
            fast_endpoints: 2,
        }
    }
}

#[derive(Debug, Clone, Serialize)]
pub struct EndpointResult {
    pub url: String,
    pub ok: bool,
    pub status: u16,
    pub latency_ms: u64,
    pub reason: Reason,
    pub portal: bool,
}

struct Result0 {
    ok: bool,
    latency: Duration,
    reason: Reason,
    portal: bool,
    status: u16,
}

pub struct Prober {
    opts: Options,
    rt: tokio::runtime::Runtime,
    /// 源地址会随换网变化，所以按地址缓存客户端。
    cache: Mutex<Option<(String, reqwest::Client)>>,
}

impl Prober {
    pub fn new(opts: Options) -> Result<Prober, String> {
        let rt = tokio::runtime::Builder::new_current_thread()
            .enable_all()
            .build()
            .map_err(|e| format!("创建探测运行时失败：{e}"))?;
        Ok(Prober { opts, rt, cache: Mutex::new(None) })
    }

    pub fn endpoints(&self) -> &[Endpoint] {
        &self.opts.endpoints
    }

    fn client_for(&self, source_ip: &str) -> Result<reqwest::Client, Reason> {
        let mut guard = self.cache.lock().unwrap();
        if let Some((ip, client)) = guard.as_ref() {
            if ip == source_ip {
                return Ok(client.clone());
            }
        }
        let ip = source_ip.parse::<IpAddr>().map_err(|_| Reason::NoAddress)?;
        let client = reqwest::Client::builder()
            // 不走代理：代理会让断网的链路看起来在线。
            .no_proxy()
            .redirect(reqwest::redirect::Policy::none())
            .timeout(self.opts.timeout)
            .pool_max_idle_per_host(0)
            .user_agent("wifipilot-probe/1")
            .local_address(ip)
            .build().map_err(|_| Reason::TransportFailure)?;
        *guard = Some((source_ip.to_string(), client.clone()));
        Ok(client)
    }

    /// 同步入口。只在非异步运行时线程里调用（守护线程或 spawn_blocking）。
    pub fn probe_sync(&self, source_ip: &str) -> Sample {
        self.rt.block_on(self.probe_async(source_ip))
    }

    /// 逐端点结果，诊断页用。
    pub fn probe_endpoints_sync(&self, source_ip: &str) -> Vec<EndpointResult> {
        self.rt.block_on(self.probe_all_detail(source_ip))
    }

    pub async fn probe_async(&self, source_ip: &str) -> Sample {
        if source_ip.parse::<IpAddr>().is_err() {
            return Sample { health: Health::Failed, latency_ms: 0, reasons: vec![Reason::NoAddress] };
        }
        let eps = &self.opts.endpoints;
        let fast = self.opts.fast_endpoints;
        if fast == usize::MAX || fast >= eps.len() {
            return self.aggregate(self.probe_all(source_ip, eps).await);
        }
        let head = self.probe_all(source_ip, &eps[..fast]).await;
        if head.iter().any(|r| r.ok && r.latency <= self.opts.slow_latency) {
            return self.aggregate(head);
        }
        let tail = self.probe_all(source_ip, &eps[fast..]).await;
        let mut merged = head;
        merged.extend(tail);
        self.aggregate(merged)
    }

    async fn probe_all_detail(&self, source_ip: &str) -> Vec<EndpointResult> {
        let results = self.probe_all(source_ip, &self.opts.endpoints).await;
        self.opts
            .endpoints
            .iter()
            .zip(results)
            .map(|(ep, r)| EndpointResult {
                url: ep.url.clone(),
                ok: r.ok,
                status: r.status,
                latency_ms: r.latency.as_millis() as u64,
                reason: r.reason,
                portal: r.portal,
            })
            .collect()
    }

    async fn probe_all(&self, source_ip: &str, eps: &[Endpoint]) -> Vec<Result0> {
        let client = match self.client_for(source_ip) {
            Ok(client) => client,
            Err(reason) => return eps.iter().map(|_| Result0 {
                ok: false, latency: Duration::ZERO, reason, portal: false, status: 0,
            }).collect(),
        };
        let mut handles = Vec::with_capacity(eps.len());
        for ep in eps {
            let client = client.clone();
            let ep = ep.clone();
            handles.push(tokio::spawn(async move { probe_one(&client, &ep).await }));
        }
        let mut out = Vec::with_capacity(handles.len());
        for h in handles {
            out.push(h.await.unwrap_or(Result0 {
                ok: false,
                latency: Duration::ZERO,
                reason: Reason::TransportFailure,
                portal: false,
                status: 0,
            }));
        }
        out
    }

    /// 折叠各端点结果：任一成功即在线，最快的成功决定延迟；
    /// 只有全失败时失败原因才有意义。
    fn aggregate(&self, results: Vec<Result0>) -> Sample {
        let mut best = Duration::ZERO;
        let mut ok = false;
        let mut reasons: Vec<Reason> = Vec::new();
        let mut portal = false;
        for r in results {
            if r.ok {
                ok = true;
                if best.is_zero() || r.latency < best {
                    best = r.latency;
                }
                continue;
            }
            if !reasons.contains(&r.reason) {
                reasons.push(r.reason);
            }
            if r.portal {
                portal = true;
            }
        }
        if ok {
            if best > self.opts.slow_latency {
                return Sample {
                    health: Health::Degraded,
                    latency_ms: best.as_millis() as u64,
                    reasons: vec![Reason::Slow],
                };
            }
            return Sample {
                health: Health::Healthy,
                latency_ms: best.as_millis() as u64,
                reasons: vec![Reason::Ok],
            };
        }
        if portal && !reasons.contains(&Reason::CaptivePortal) {
            reasons.push(Reason::CaptivePortal);
        }
        reasons.sort();
        Sample { health: Health::Failed, latency_ms: 0, reasons }
    }
}

async fn probe_one(client: &reqwest::Client, ep: &Endpoint) -> Result0 {
    let start = Instant::now();
    let resp = match client.get(&ep.url).send().await {
        Ok(r) => r,
        Err(err) => {
            return Result0 {
                ok: false,
                latency: start.elapsed(),
                reason: classify(&err),
                portal: false,
                status: 0,
            }
        }
    };
    let status = resp.status().as_u16();
    let body = match resp.text().await {
        Ok(t) => t,
        Err(_) => String::new(),
    };
    let latency = start.elapsed();

    let mut status_ok = (200..300).contains(&status);
    if ep.status > 0 {
        status_ok = status == ep.status;
    }
    let body_ok = ep.body.is_empty() || body.contains(&ep.body);
    if status_ok && body_ok {
        return Result0 { ok: true, latency, reason: Reason::Ok, portal: false, status };
    }
    // 有东西应答了，但不是我们要的端点：captive portal 或中间盒在劫持。
    Result0 { ok: false, latency, reason: Reason::CaptivePortal, portal: true, status }
}

fn classify(err: &reqwest::Error) -> Reason {
    if err.is_timeout() {
        return Reason::Timeout;
    }
    let msg = err.to_string().to_lowercase();
    if msg.contains("dns") || msg.contains("name resolution") || msg.contains("nodename") {
        return Reason::DnsFailure;
    }
    if msg.contains("certificate") || msg.contains("tls") || msg.contains("ssl") {
        return Reason::TlsFailure;
    }
    Reason::TransportFailure
}

#[cfg(test)]
mod tests {
    use super::*;

    fn ok(latency_ms: u64) -> Result0 {
        Result0 { ok: true, latency: Duration::from_millis(latency_ms), reason: Reason::Ok, portal: false, status: 204 }
    }

    fn bad(reason: Reason) -> Result0 {
        Result0 { ok: false, latency: Duration::ZERO, reason, portal: false, status: 0 }
    }

    fn prober() -> Prober {
        Prober::new(Options::default()).unwrap()
    }

    #[test]
    fn any_success_means_online_and_fastest_wins() {
        let p = prober();
        let s = p.aggregate(vec![ok(300), ok(80), bad(Reason::Timeout)]);
        assert_eq!(s.health, Health::Healthy);
        assert_eq!(s.latency_ms, 80);
    }

    #[test]
    fn empty_source_address_cannot_verify_internet() {
        let prober = prober();
        let sample = prober.probe_sync("");
        assert_eq!(sample.health, Health::Failed);
        assert_eq!(sample.reasons, vec![Reason::NoAddress]);
        assert!(prober.probe_endpoints_sync("").iter().all(|r| !r.ok && r.reason == Reason::NoAddress));
    }

    #[test]
    fn slow_success_is_degraded() {
        let p = prober();
        let s = p.aggregate(vec![ok(3000)]);
        assert_eq!(s.health, Health::Degraded);
        assert_eq!(s.reasons, vec![Reason::Slow]);
    }

    #[test]
    fn all_failures_report_reasons() {
        let p = prober();
        let s = p.aggregate(vec![bad(Reason::Timeout), bad(Reason::DnsFailure), bad(Reason::Timeout)]);
        assert_eq!(s.health, Health::Failed);
        assert_eq!(s.reasons, vec![Reason::DnsFailure, Reason::Timeout]);
    }

    #[test]
    fn portal_is_reported_when_nothing_answered_correctly() {
        let p = prober();
        let s = p.aggregate(vec![Result0 {
            ok: false,
            latency: Duration::ZERO,
            reason: Reason::CaptivePortal,
            portal: true,
            status: 302,
        }]);
        assert_eq!(s.health, Health::Failed);
        assert!(s.reasons.contains(&Reason::CaptivePortal));
    }
}
