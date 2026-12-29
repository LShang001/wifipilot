import { invoke } from "@tauri-apps/api/core";

export type Reading = number | null;
export interface Ping {
  sent: number;
  received: number;
  avg_ms: Reading;
  p95_ms: Reading;
  jitter_ms: Reading;
  max_ms: Reading;
}

interface Local {
  signal_pct: Reading;
  rx_mbps: Reading;
  tx_mbps: Reading;
  band: string | null;
  channel: Reading;
  same_channel: Reading;
  disconnects_24h: Reading;
  wireguard_active: Reading;
  oray_active: Reading;
  gateway: Ping | null;
  remote: Ping | null;
  remote_route: "wireguard" | "oray" | "other" | null;
}

export interface Probe {
  status: Reading;
  elapsed_ms: number;
  error: "timeout" | "connect" | "request" | "client" | null;
}

interface Web {
  services: { name: string; current: Probe; direct: Probe | null }[];
  dns_rounds: { success: number; failed: number; timeouts: number; median_ms: Reading }[];
  proxy_note: string;
}

export interface Latency {
  status: "ok" | "insufficient" | "failed";
  samples: number;
  failures: number;
  median_ms: Reading;
}

interface Transfer {
  status: Latency["status"];
  bytes: number;
  elapsed_ms: number;
  mbps: Reading;
  latency: Latency;
}

export interface Report {
  time_ms: number;
  ssid: string | null;
  changed: boolean;
  compare: boolean;
  remote_requested: boolean;
  load_requested: boolean;
  local: Local | null;
  web: Web | null;
  load: { idle: Latency; download: Transfer; upload: Transfer } | null;
}

export const check = {
  history: () => invoke<Report[]>("health_history"),
  run: (compare: boolean, remote: string, load: boolean) =>
    invoke<{ report: Report; saved: boolean }>("health_run", { compare, remote, load }),
  cancel: () => invoke<void>("health_cancel"),
};

export function advice(report: Report) {
  const { local, web, changed, load } = report;
  const hints: string[] = [];
  if (changed) return ["体检期间 Wi-Fi 连接发生变化，本次数据可能来自不同网络。请在连接稳定时重测。"];
  if (!report.ssid) hints.push("未识别到 Wi-Fi，服务请求可能使用其他网卡。为避免误耗流量，本次不会测速。");
  if (!local?.gateway) hints.push("未取得无线网关样本，请检查无线连接与系统定位权限。");
  else if (local.gateway.received < local.gateway.sent) hints.push("部分网关请求未收到回应。请复测并确认路由器是否限制 ICMP。");
  if (!web) hints.push("服务检查未完成，请稍后重试。");
  else {
    if (web.dns_rounds.some((r) => r.failed)) hints.push("系统解析存在失败或超时。代理可能另行解析域名，请结合下方服务响应判断。");
    const missing = web.services.filter((s) => s.current.status == null);
    if (missing.length) hints.push(`${missing.map((s) => s.name).join("、")} 在默认路径下未响应。${report.compare ? "请核对两条路径的结果。" : "可开启代理对照复测。"}`);
    const rejected = web.services.filter((s) => (s.current.status ?? 0) >= 400);
    if (rejected.length) {
      const codes = rejected.map((s) => `${s.name} ${s.current.status}`).join("、");
      hints.push(`${codes}。站点有回应，但未接受本次匿名 HEAD 请求或返回了服务错误。`);
    }
    const different = web.services.filter((s) => s.direct && s.direct.status !== s.current.status);
    if (different.length) hints.push(`${different.map((s) => s.name).join("、")} 的两条路径响应不同。建议复测并核对分流规则。`);
  }
  if (report.load_requested && report.ssid && !load) hints.push("限量测速未完成，请检查测速站点是否可达。");
  if (load && [load.download, load.upload].some((t) => t.status !== "ok" || t.latency.status !== "ok" || load.idle.status !== "ok"))
    hints.push("部分测速数据不完整，暂不据此判断满载延迟。");
  if (report.remote_requested && !local?.remote?.received) hints.push("远端未取得有效回应，请核对目标、隧道路由及对端 ICMP 设置。");
  return hints;
}
