//! 手动体检的本机部分。报告中只保留数值和固定类别。

use std::io::{Read, Write};
use std::net::Ipv4Addr;
use std::os::windows::process::CommandExt;
use std::path::PathBuf;
use std::process::{Child, Command, Stdio};
use std::time::Duration;

use serde::{Deserialize, Serialize};
use tokio::time::{sleep, timeout};

use crate::{netif, wifi};

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct LocalReport {
    pub signal_pct: Option<i32>,
    pub rx_mbps: Option<f64>,
    pub tx_mbps: Option<f64>,
    pub band: Option<String>,
    pub channel: Option<u32>,
    pub same_channel: Option<u32>,
    pub disconnects_24h: Option<u32>,
    pub wireguard_active: Option<u32>,
    pub oray_active: Option<u32>,
    pub gateway: Option<PingStats>,
    pub remote: Option<PingStats>,
    pub remote_route: Option<String>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct PingStats {
    pub sent: u32,
    pub received: u32,
    pub avg_ms: Option<f64>,
    pub p95_ms: Option<f64>,
    pub jitter_ms: Option<f64>,
    pub max_ms: Option<f64>,
}

// 只有实际完成的探测才进入数组。超时是 null，整组执行失败则没有数组。
fn stats(samples: Vec<Option<u32>>) -> Option<PingStats> {
    let sent = samples.len() as u32;
    if sent == 0 {
        return None;
    }
    let mut times: Vec<_> = samples.into_iter().flatten().map(f64::from).collect();
    let n = times.len();
    let mut result = PingStats {
        sent,
        received: n as u32,
        ..Default::default()
    };
    if n > 1 {
        // 按响应先后求相邻成功样本的绝对差均值，排序之后会丢失时间信息。
        let total: f64 = times.windows(2).map(|w| (w[1] - w[0]).abs()).sum();
        result.jitter_ms = Some(total / (n - 1) as f64);
    }
    if n > 0 {
        result.avg_ms = Some(times.iter().sum::<f64>() / n as f64);
        times.sort_unstable_by(f64::total_cmp);
        result.p95_ms = times.get((95 * n).div_ceil(100) - 1).copied();
        result.max_ms = times.last().copied();
    }
    Some(result)
}

// 不依赖 tokio 的 process 特性。超时或外层取消时，随 future 一起终止子进程。
struct Running(Child);

impl Drop for Running {
    fn drop(&mut self) {
        let _ = self.0.kill();
    }
}

async fn capture(exe: &str, args: &[&str], input: &str, seconds: u64) -> Option<Vec<u8>> {
    const CREATE_NO_WINDOW: u32 = 0x0800_0000;
    const LIMIT: u64 = 2 * 1024 * 1024;
    let system = PathBuf::from(std::env::var_os("SystemRoot")?).join("System32");
    let mut child = Running(
        Command::new(system.join(exe))
            .args(args)
            .creation_flags(CREATE_NO_WINDOW)
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::null())
            .spawn()
            .ok()?,
    );
    child.0.stdin.take()?.write_all(input.as_bytes()).ok()?;
    let stdout = child.0.stdout.take()?;
    timeout(Duration::from_secs(seconds), async {
        let data = tokio::task::spawn_blocking(move || {
            let mut buf = Vec::new();
            stdout.take(LIMIT).read_to_end(&mut buf).ok()?;
            (buf.len() < LIMIT as usize).then_some(buf)
        })
        .await
        .ok()??;
        loop {
            if let Some(status) = child.0.try_wait().ok()? {
                return status.success().then_some(data);
            }
            sleep(Duration::from_millis(20)).await;
        }
    })
    .await
    .ok()?
}

#[derive(Default, Deserialize)]
#[serde(default)]
struct Measurements {
    physical: bool,
    disconnects_24h: Option<u32>,
    wireguard_active: Option<u32>,
    oray_active: Option<u32>,
    gateway: Option<Vec<Option<u32>>>,
    remote: Option<Vec<Option<u32>>>,
    remote_route: Option<String>,
}

pub async fn run(remote: Option<Ipv4Addr>, interface_match: String) -> LocalReport {
    let selection = tokio::task::spawn_blocking(move || {
        wifi::Windows::new(&interface_match).selected_guid().ok()
    });
    let guid = timeout(Duration::from_secs(2), selection)
        .await
        .ok()
        .and_then(Result::ok)
        .flatten()
        .unwrap_or_default();
    let address = remote.filter(|ip| ip.is_private() && !matches!(ip.octets()[3], 0 | 255));
    // GUID 和用户指定的目标只经匿名管道传递，不出现在命令行或日志里。
    let input = format!(
        "{guid}\n{}\n",
        address.map(|ip| ip.to_string()).unwrap_or_default()
    );
    let (data, link, nearby) = tokio::join!(
        capture(
            r"WindowsPowerShell\v1.0\powershell.exe",
            &["-NoProfile", "-NonInteractive", "-Command", MEASURE],
            &input,
            12,
        ),
        wlan(&guid, &["wlan", "show", "interfaces"]),
        wlan(&guid, &["wlan", "show", "networks", "mode=bssid"]),
    );
    let m: Measurements = data
        .and_then(|bytes| serde_json::from_slice(&bytes).ok())
        .unwrap_or_default();
    let mut report = LocalReport {
        disconnects_24h: m.disconnects_24h,
        wireguard_active: m.wireguard_active,
        oray_active: m.oray_active,
        gateway: m.gateway.and_then(stats),
        remote: m.remote.and_then(stats),
        remote_route: m
            .remote_route
            .filter(|s| matches!(s.as_str(), "wireguard" | "oray" | "other")),
        ..Default::default()
    };
    if m.physical {
        if let Some(text) = link {
            update_link(&mut report, &guid, &text, nearby.as_deref());
        }
    }
    report
}

// 只用系统自带的 PowerShell 5.1 和 .NET。事件 8003 包括主动断开。
const MEASURE: &str = r#"
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$guid = [Console]::ReadLine() -as [guid]
$target = [Console]::ReadLine()
$result = @{}

function AdapterKind($adapter) {
    $desc = $adapter.InterfaceDescription
    if (!$desc) { return }
    if ($desc -match 'WireGuard') { return 'wireguard' }
    if ($desc -match 'Oray.*(VPN|Tun|Virtual)|PgyVPN|蒲公英') { return 'oray' }
    return 'other'
}

function RouteIndex($address) {
    $routes = @(Find-NetRoute -RemoteIPAddress $address | Where-Object {
        $_.CimClass.CimClassName -eq 'MSFT_NetRoute'
    })
    if ($routes.Count -eq 1) { return $routes[0].InterfaceIndex }
}

function MeasureTarget($key, $address, $index) {
    $ping = [System.Net.NetworkInformation.Ping]::new()
    try {
        $samples = @()
        for ($i = 0; $i -lt 6; $i++) {
            if ($i) { Start-Sleep -Milliseconds 100 }
            $reply = $ping.Send([ipaddress]$address, 450)
            if ($reply.Status -eq 'Success' -and $reply.Address.Equals([ipaddress]$address)) {
                $samples += $reply.RoundtripTime
            } elseif ($reply.Status -eq 'TimedOut') {
                $samples += $null
            } else {
                return
            }
        }
        if ((RouteIndex $address) -eq $index) { $result[$key] = $samples }
        elseif ($key -eq 'remote') { $result.Remove('remote_route') }
    } finally { $ping.Dispose() }
}

function DisconnectCount($id) {
    $log = 'Microsoft-Windows-WLAN-AutoConfig/Operational'
    if (!(Get-WinEvent -ListLog $log).IsEnabled) { return }
    $lo = $id.ToString('B')
    $hi = $lo.ToUpperInvariant()
    $window = "TimeCreated[timediff(@SystemTime) >= 0 and timediff(@SystemTime) <= 86400000]"
    $device = "Data[@Name='InterfaceGuid']='$lo' or Data[@Name='InterfaceGuid']='$hi'"
    $filter = "*[System[EventID=8003 and $window] and EventData[$device]]"
    $query = [System.Diagnostics.Eventing.Reader.EventLogQuery]::new($log, 'LogName', $filter)
    $reader = [System.Diagnostics.Eventing.Reader.EventLogReader]::new($query)
    try {
        $count = 0
        while ($eventRecord = $reader.ReadEvent()) { $eventRecord.Dispose(); $count++ }
        return $count
    } finally { $reader.Dispose() }
}

try {
    $all = @(Get-NetAdapter)
    $active = @($all | Where-Object { $_.Status -eq 'Up' })
    $kinds = @($active | ForEach-Object { AdapterKind $_ })
    if ($all.Count -gt 0 -and $active.Count -eq $kinds.Count) {
        $result.wireguard_active = @($kinds -eq 'wireguard').Count
        $result.oray_active = @($kinds -eq 'oray').Count
    }
    $physical = @($all | Where-Object {
        $_.HardwareInterface -and $_.InterfaceType -eq 71 -and
        $guid -and $guid -eq $_.InterfaceGuid
    })
    if ($physical.Count -eq 1) { $wifi = $physical[0] }
} catch {}

if ($wifi) {
    try { $result.disconnects_24h = DisconnectCount $guid } catch {}
    if ($wifi.Status -eq 'Up') {
        $result.physical = $true
        try {
            $idx = $wifi.InterfaceIndex
            $routes = @(Get-NetRoute -AddressFamily IPv4 -InterfaceIndex $idx -DestinationPrefix '0.0.0.0/0' |
                Where-Object { $_.NextHop -ne '0.0.0.0' } | Sort-Object RouteMetric)
            if ($routes.Count -eq 1 -or ($routes.Count -gt 1 -and $routes[0].RouteMetric -lt $routes[1].RouteMetric)) {
                $gw = $routes[0].NextHop
                if ((RouteIndex $gw) -eq $idx) { MeasureTarget 'gateway' $gw $idx }
            }
        } catch {}
    }
}
if ($target) {
    try {
        $index = RouteIndex $target
        if ($index) {
            $via = @($active | Where-Object { $_.InterfaceIndex -eq $index })
            if ($via.Count -eq 1) { $result.remote_route = AdapterKind $via[0] }
            MeasureTarget 'remote' $target $index
        }
    } catch {}
}
[Console]::WriteLine(($result | ConvertTo-Json -Compress))
"#;

async fn wlan(guid: &str, args: &[&str]) -> Option<String> {
    if guid.is_empty() {
        return None;
    }
    let bytes = capture("netsh.exe", args, "", 4).await?;
    if let Ok(text) = std::str::from_utf8(&bytes) {
        return Some(text.to_owned());
    }
    // 无控制台时，旧版 netsh 可能按系统 OEM 代码页输出。
    #[link(name = "kernel32")]
    extern "system" {
        fn MultiByteToWideChar(
            page: u32,
            flags: u32,
            src: *const u8,
            len: i32,
            dst: *mut u16,
            capacity: i32,
        ) -> i32;
    }
    let mut wide = vec![0u16; bytes.len()];
    // SAFETY: capture 限制为 2 MiB，输入、输出长度分别以字节和 UTF-16 单元计。
    let n = unsafe {
        MultiByteToWideChar(
            1,
            0,
            bytes.as_ptr(),
            bytes.len() as i32,
            wide.as_mut_ptr(),
            wide.len() as i32,
        )
    };
    (n > 0).then(|| String::from_utf16_lossy(&wide[..n as usize]))
}

fn fields(text: &str) -> impl Iterator<Item = (String, &str)> {
    text.lines().filter_map(|line| {
        let (key, value) = line.split_once(':')?;
        let key = key.trim().replace(' ', "").to_ascii_lowercase();
        Some((key, value.trim()))
    })
}

fn band(value: &str) -> Option<&'static str> {
    let normalized = value
        .replace(' ', "")
        .replace(',', ".")
        .to_ascii_lowercase();
    match normalized.as_str() {
        "2.4ghz" => Some("2.4GHz"),
        "5ghz" => Some("5GHz"),
        "6ghz" => Some("6GHz"),
        _ => None,
    }
}

fn channel(value: &str) -> Option<u32> {
    value.parse().ok().filter(|n| (1..=233).contains(n))
}

fn rate(value: &str) -> Option<f64> {
    value
        .replace(',', ".")
        .parse::<f64>()
        .ok()
        .filter(|n| n.is_finite() && *n > 0.0)
}

// 同名双频的最强接入点未必是当前接入点，按 GUID 取当前关联块。
fn update_link(report: &mut LocalReport, guid: &str, text: &str, nearby: Option<&str>) {
    use std::collections::HashMap;

    let want = netif::normalize_guid(guid);
    let mut link = HashMap::new();
    let mut matched = false;
    for (key, value) in fields(text) {
        if matches!(key.as_str(), "name" | "名称") {
            if matched {
                break;
            }
            link.clear();
        }
        if key == "guid" {
            matched = !want.is_empty() && netif::normalize_guid(value) == want;
        }
        link.insert(key, value);
    }
    if !matched {
        return;
    }
    let get = |keys: &[&str]| keys.iter().find_map(|k| link.get(*k).copied());
    report.signal_pct = get(&["signal", "信号"])
        .and_then(|s| s.strip_suffix('%'))
        .and_then(|s| s.trim().parse().ok())
        .filter(|n| (0..=100).contains(n));
    report.rx_mbps = get(&["receiverate(mbps)", "接收速率(mbps)"]).and_then(rate);
    report.tx_mbps =
        get(&["transmitrate(mbps)", "传输速率(mbps)", "发送速率(mbps)"]).and_then(rate);
    report.channel = get(&["channel", "信道", "频道"]).and_then(channel);
    report.band = get(&["band", "频段", "频带", "波段"])
        .and_then(band)
        .map(str::to_owned);
    if let (Some(name), Some(ap), Some(b), Some(ch), Some(list)) = (
        get(&["name", "名称"]),
        get(&["apbssid", "bssid"]),
        report.band.as_deref(),
        report.channel,
        nearby,
    ) {
        report.same_channel = count_nearby(list, name, ap, b, ch);
    }
}

fn count_nearby(text: &str, name: &str, ap: &str, current_band: &str, ch: u32) -> Option<u32> {
    let mut seen = std::collections::HashSet::new();
    let mut selected = false;
    let mut entry = None;
    let mut frequency = None;
    for (key, value) in fields(text) {
        match key.as_str() {
            "interfacename" | "接口名称" => {
                selected = value == name;
                entry = None;
            }
            k if selected && k.starts_with("bssid") => {
                entry = Some(value);
                frequency = None;
            }
            "band" | "频段" | "频带" | "波段" if selected => frequency = band(value),
            "channel" | "信道" | "频道" if selected => {
                let addr = entry.take()?;
                if channel(value)? == ch && frequency? == current_band {
                    seen.insert(addr.to_ascii_lowercase());
                }
            }
            _ => {}
        }
    }
    // 缓存中没有当前 AP，不能把空列表当作没有同信道邻居。
    seen.remove(&ap.to_ascii_lowercase())
        .then_some(seen.len() as u32)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn jitter_preserves_order_and_percentile_uses_nearest_rank() {
        let p = stats(vec![Some(1), None, Some(10), Some(4)]).unwrap();
        assert_eq!((p.sent, p.received), (4, 3));
        assert_eq!(p.avg_ms, Some(5.0));
        assert_eq!(p.jitter_ms, Some(7.5));
        let p = stats((1..=20).map(Some).collect()).unwrap();
        assert_eq!(p.p95_ms, Some(19.0));
        assert_eq!(p.max_ms, Some(20.0));
    }

    #[test]
    fn unavailable_timeout_and_zero_ms_are_distinct() {
        assert!(stats(vec![]).is_none());
        let p = stats(vec![None, None]).unwrap();
        assert_eq!((p.sent, p.received), (2, 0));
        assert!(p.avg_ms.is_none() && p.p95_ms.is_none() && p.max_ms.is_none());
        let p = stats(vec![Some(0), None]).unwrap();
        assert_eq!(p.avg_ms, Some(0.0));
        assert_eq!(p.jitter_ms, None);
    }

    #[test]
    fn only_matching_interface_and_distinct_neighbors_in_the_same_band_count() {
        let link = "Name: second\nGUID: ef\nSignal: 1%\n\
                    Name: chosen\nGUID: AB\nSignal: 86%\nAP BSSID: first\n\
                    Band: 2.4 GHz\nChannel: 5\nReceive rate (Mbps): 144.4\n\
                    Transmit rate (Mbps): 72,2\nName: third\nGUID: cd\nSignal: 9%";
        let list = "Interface name: chosen\n\
                    BSSID 1: FIRST\nBand: 2.4 GHz\nChannel: 5\n\
                    BSSID 2: neighbor\nBand: 2.4 GHz\nChannel: 5\n\
                    BSSID 3: neighbor\nBand: 2.4 GHz\nChannel: 5\n\
                    BSSID 4: other-band\nBand: 6 GHz\nChannel: 5\n\
                    Interface name: second\nBSSID 1: unrelated\nBand: 2.4 GHz\nChannel: 5";
        let mut report = LocalReport::default();
        update_link(&mut report, "{ab}", link, Some(list));
        assert_eq!(report.signal_pct, Some(86));
        assert_eq!((report.rx_mbps, report.tx_mbps), (Some(144.4), Some(72.2)));
        assert_eq!(report.band.as_deref(), Some("2.4GHz"));
        assert_eq!(report.channel, Some(5));
        assert_eq!(report.same_channel, Some(1));
        let json = serde_json::to_string(&report).unwrap();
        assert!(!json.contains("chosen") && !json.contains("first"));
    }

    #[test]
    fn missing_cache_and_missing_interface_do_not_fall_back_to_another_network() {
        let text = "名称: 无线\nGUID: abc\nAP BSSID: here\n频带: 5 GHz\n信道: 36\n\
                    接收速率 (Mbps): 0\n传输速率 (Mbps): 1201\n信号: 110%";
        let list = "接口名称: 无线\nBSSID 1: other\n频带: 5 GHz\n信道: 36";
        let mut report = LocalReport::default();
        update_link(&mut report, "other", text, Some(list));
        assert!(report.tx_mbps.is_none());
        update_link(&mut report, "abc", text, Some(list));
        assert_eq!(report.band.as_deref(), Some("5GHz"));
        assert_eq!(report.tx_mbps, Some(1201.0));
        assert!(report.rx_mbps.is_none() && report.signal_pct.is_none());
        assert!(report.same_channel.is_none());
        assert_eq!(count_nearby(list, "无线", "other", "5GHz", 36), Some(0));
    }
}
