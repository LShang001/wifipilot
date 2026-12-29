//! 手动体检。先测两轮系统解析，再计时到 HTTPS 响应头，不读取正文。

use std::future::Future;
use std::net::ToSocketAddrs;
use std::time::{Duration, Instant};

use reqwest::Client;
use serde::{Deserialize, Serialize};
use tokio::sync::Semaphore;
use tokio::time::timeout;

const DNS_TIMEOUT: Duration = Duration::from_millis(1500);
const HTTP_TIMEOUT: Duration = Duration::from_secs(4);
static DNS_SLOTS: Semaphore = Semaphore::const_new(3);

// 名称、主机、路径均固定。每批三个，解析和 HTTP 按同一顺序采样。
type Target = (&'static str, &'static str, &'static str);
const TARGETS: [[Target; 3]; 2] = [
    [
        ("百度", "www.baidu.com", "/"),
        ("GitHub", "github.com", "/"),
        ("Hugging Face", "huggingface.co", "/"),
    ],
    [
        ("PyPI", "pypi.org", "/"),
        ("npm", "registry.npmjs.org", "/"),
        ("OpenAI API", "api.openai.com", "/v1/models"),
    ],
];

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ServicesReport {
    pub services: Vec<ServiceResult>,
    pub dns_rounds: [DnsRound; 2],
    pub proxy_note: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ServiceResult {
    pub name: String,
    pub current: HttpProbe,
    pub direct: Option<HttpProbe>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct HttpProbe {
    pub status: Option<u16>,
    pub elapsed_ms: u64,
    pub error: Option<String>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct DnsRound {
    pub success: usize,
    pub failed: usize,
    /// 超时已计入 failed。
    pub timeouts: usize,
    /// 仅统计成功的解析，保留亚毫秒精度。
    pub median_ms: Option<f64>,
}

pub async fn run(compare: bool) -> ServicesReport {
    // 不清缓存，首轮也可能命中缓存。HTTP 请求不与两轮解析交错。
    let dns_rounds = [dns_round().await, dns_round().await];
    let current = client(false);
    let direct = if compare { client(true) } else { None };
    let services =
        in_batches(|target| service(target, current.as_ref(), direct.as_ref(), compare)).await;
    let mut proxy_note = String::from(
        "当前路径按环境变量和 Windows 静态代理设置连接，不执行 PAC，无法确认实际出口。",
    );
    if compare {
        proxy_note.push_str("对照仅关闭本应用的代理，仍可能经过 VPN 或 TUN。");
    }
    ServicesReport {
        services,
        dns_rounds,
        proxy_note,
    }
}

// join! 直接轮询子 future。外层取消时一并释放，不留下独立的 HTTP 任务。
async fn in_batches<T, F: Future<Output = T>>(probe: impl Fn(Target) -> F) -> Vec<T> {
    let mut results = Vec::new();
    for [a, b, c] in TARGETS {
        let (x, y, z) = tokio::join!(probe(a), probe(b), probe(c));
        results.extend([x, y, z]);
    }
    results
}

fn client(direct: bool) -> Option<Client> {
    let mut builder = Client::builder()
        .https_only(true)
        .redirect(reqwest::redirect::Policy::none())
        .retry(reqwest::retry::never())
        .pool_max_idle_per_host(0)
        .timeout(HTTP_TIMEOUT);
    if direct {
        builder = builder.no_proxy();
    }
    builder.build().ok()
}

async fn service(
    (name, host, path): Target,
    current: Option<&Client>,
    direct: Option<&Client>,
    compare: bool,
) -> ServiceResult {
    let url = format!("https://{host}{path}");
    ServiceResult {
        name: name.into(),
        current: head(current, &url).await,
        direct: if compare {
            Some(head(direct, &url).await)
        } else {
            None
        },
    }
}

async fn head(client: Option<&Client>, url: &str) -> HttpProbe {
    let start = Instant::now();
    let result = match client {
        None => Err("client"),
        Some(client) => match client.head(url).send().await {
            // 401、403、405 等也证明收到了响应，不推断登录或业务可用性。
            Ok(response) => Ok(response.status().as_u16()),
            Err(e) if e.is_timeout() => Err("timeout"),
            Err(e) if e.is_connect() => Err("connect"),
            Err(_) => Err("request"),
        },
    };
    http_result(result, start.elapsed())
}

fn http_result(result: Result<u16, &'static str>, elapsed: Duration) -> HttpProbe {
    HttpProbe {
        status: result.ok(),
        elapsed_ms: elapsed.as_millis() as u64,
        error: result.err().map(String::from),
    }
}

enum DnsSample {
    Success(Duration),
    Failed,
    Timeout,
}

async fn dns_round() -> DnsRound {
    summarize(in_batches(|(_, host, _)| resolve(host)).await)
}

async fn resolve(host: &'static str) -> DnsSample {
    let lookup = async {
        // 系统解析一旦进入阻塞调用就无法取消。许可随闭包释放，超时或取消后
        // 尚未结束的查询仍占用名额，下一轮等待名额也受同一超时限制。
        let Ok(permit) = DNS_SLOTS.acquire().await else {
            return DnsSample::Failed;
        };
        tokio::task::spawn_blocking(move || {
            let _permit = permit;
            let start = Instant::now();
            if (host, 443)
                .to_socket_addrs()
                .is_ok_and(|mut addresses| addresses.next().is_some())
            {
                DnsSample::Success(start.elapsed())
            } else {
                DnsSample::Failed
            }
        })
        .await
        .unwrap_or(DnsSample::Failed)
    };
    timeout(DNS_TIMEOUT, lookup)
        .await
        .unwrap_or(DnsSample::Timeout)
}

fn summarize(samples: Vec<DnsSample>) -> DnsRound {
    let count = samples.len();
    let mut times = Vec::new();
    let mut timeouts = 0;
    for sample in samples {
        match sample {
            DnsSample::Success(elapsed) => times.push(elapsed),
            DnsSample::Timeout => timeouts += 1,
            DnsSample::Failed => {}
        }
    }
    times.sort_unstable();
    let success = times.len();
    let median_ms = (success > 0).then(|| {
        let lower = times[(success - 1) / 2].as_secs_f64();
        let upper = times[success / 2].as_secs_f64();
        (lower + upper) * 500.0
    });
    DnsRound {
        success,
        failed: count - success,
        timeouts,
        median_ms,
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use DnsSample::*;

    #[test]
    fn http_responses_keep_their_status_even_for_rejected_requests() {
        for code in [200, 302, 401, 403, 405, 429, 503] {
            let probe = http_result(Ok(code), Duration::from_millis(17));
            assert_eq!(probe.status, Some(code));
            assert_eq!(probe.elapsed_ms, 17);
            assert!(probe.error.is_none());
        }
        let probe = http_result(Err("timeout"), HTTP_TIMEOUT);
        assert!(probe.status.is_none());
        assert_eq!(probe.error.as_deref(), Some("timeout"));
    }

    #[tokio::test]
    async fn comparison_requires_opt_in_and_client_failures_are_sanitized() {
        let target = TARGETS[0][0];
        let normal = service(target, None, None, false).await;
        assert!(normal.direct.is_none());
        assert_eq!(normal.current.error.as_deref(), Some("client"));
        let compared = service(target, None, None, true).await;
        let json = serde_json::to_value(compared).unwrap();
        assert_eq!(json["direct"]["error"], "client");
        assert!(json["direct"]["status"].is_null());
        assert!(!json.to_string().contains(target.1));
    }

    #[tokio::test]
    async fn one_failed_probe_preserves_other_results_in_target_order() {
        let results = in_batches(|(name, _, _)| async move {
            if name == "GitHub" {
                Err("timeout")
            } else {
                tokio::task::yield_now().await;
                Ok(name)
            }
        })
        .await;
        assert_eq!(
            results,
            [
                Ok("百度"),
                Err("timeout"),
                Ok("Hugging Face"),
                Ok("PyPI"),
                Ok("npm"),
                Ok("OpenAI API"),
            ]
        );
    }

    #[test]
    fn dns_median_uses_only_successes_and_counts_timeouts_once() {
        let round = summarize(vec![
            Success(Duration::from_micros(750)),
            Failed,
            Timeout,
            Success(Duration::from_micros(250)),
        ]);
        assert_eq!((round.success, round.failed, round.timeouts), (2, 2, 1));
        assert_eq!(round.median_ms, Some(0.5));
        let odd = summarize(vec![
            Success(Duration::from_millis(9)),
            Success(Duration::from_millis(1)),
            Success(Duration::from_millis(3)),
        ]);
        assert_eq!(odd.median_ms, Some(3.0));
        let empty = summarize(vec![Timeout, Failed]);
        assert_eq!((empty.success, empty.failed, empty.timeouts), (0, 2, 1));
        assert_eq!(empty.median_ms, None);
    }
}
