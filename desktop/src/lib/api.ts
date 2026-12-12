import { invoke } from "@tauri-apps/api/core";

// ------------------------------------------------------------ 后端类型 ---

export type Health = "unknown" | "healthy" | "degraded" | "failed";

export type Reason =
  | "ok"
  | "not_associated"
  | "no_address"
  | "dns_failure"
  | "tls_failure"
  | "captive_portal"
  | "timeout"
  | "transport_failure"
  | "slow"
  | "probe_busy";

export type Band = "unknown" | "ghz24" | "ghz5" | "ghz6";

export interface Sample {
  health: Health;
  latency_ms: number;
  reasons: Reason[];
}

export interface Network {
  ssid: string;
  signal: number;
  band: Band;
  saved: boolean;
  connected: boolean;
  hotspot: boolean;
  metered: boolean;
}

export interface Scored {
  ssid: string;
  score: number;
  eligible: boolean;
  why: string;
  parts: Record<string, number>;
}

export type Action = "none" | "radio_on" | "switch" | "failback" | "suspend";

export interface Decision {
  action: Action;
  target: string;
  trigger: string;
  reason: string;
  sample: Sample | null;
  candidates: Scored[];
}

export interface PolicyEvent {
  time_ms: number;
  kind: string;
  ssid: string;
  target: string;
  health: Health;
  trigger: string;
  message: string;
}

export interface NetStatus {
  ssid: string;
  fail_streak: number;
  ok_streak: number;
  backoff_until: number | null;
  latency_ema_ms: number | null;
  recent: Health[];
  last_fail: number | null;
  last_ok: number | null;
}

export interface ControllerStatus {
  current: string;
  pending: string;
  suspended: boolean;
  last_switch: number | null;
  networks: NetStatus[];
}

export interface DaemonState {
  running: boolean;
  dry_run: boolean;
  base_interval_ms: number;
  interval_ms: number;
  healthy_streak: number;
  last_decision: Decision | null;
  last_tick_ms: number | null;
}

export interface SamplePoint {
  t: number;
  ssid: string;
  health: Health;
  latency_ms: number;
}

export interface NetworkPolicy {
  ssid: string;
  priority: number;
  enabled: boolean;
}

export interface Endpoint {
  url: string;
  status: number;
  body: string;
}

export interface ConfigFile {
  interface: string;
  check_interval_sec: number;
  hard_fail_threshold: number;
  intermittent_threshold: number;
  intermittent_window: number;
  slow_window_sec: number;
  slow_latency_ms: number;
  cooldown_sec: number;
  min_switch_gap_sec: number;
  failback: boolean;
  failback_stable_sec: number;
  backoff_base_sec: number;
  backoff_max_sec: number;
  exclude_hotspot: boolean;
  exclude_metered: boolean;
  recover_disconnected: boolean;
  auto_enable_radio: boolean;
  adaptive_interval: boolean;
  verify_timeout_sec: number;
  networks: NetworkPolicy[];
  hotspot_patterns: string[];
  metered: string[];
  probes: Endpoint[];
  probe_timeout_sec: number;
  log_path: string;
  traffic_quotas: NetworkQuota[];
  /** 日限额每天清零的时刻，「HH:MM」。 */
  daily_reset_time: string;
  /** 发现新版本时自动下载、验签、覆盖安装并重启。 */
  auto_update: boolean;
  /** 自动安装允许进行的本地时间段，「HH:MM-HH:MM」；00:00-00:00 表示不限。 */
  auto_update_window: string;
}

/** 更新线程现在在干什么。 */
export type UpdatePhase =
  | "idle"
  | "checking"
  | "up_to_date"
  | "available"
  | "downloading"
  | "installing"
  | "failed";

export interface UpdateStatus {
  phase: UpdatePhase;
  current_version: string;
  available_version: string | null;
  notes: string | null;
  checked_at_ms: number | null;
  downloaded_bytes: number | null;
  total_bytes: number | null;
  error: string | null;
  /** 连续失败次数，达到上限后自动安装熔断。 */
  consecutive_failures: number;
  /** 自动安装当前是否被熔断挡住。 */
  breaker_open: boolean;
}

export interface NetworkQuota {
  ssid: string;
  monthly_gb: number;
  /** 每天限额（GB），0 表示不限制。 */
  daily_gb: number;
}

export interface TrafficSsid {
  ssid: string;
  total_bytes: number;
  month_bytes: number;
  /** 有效口径：路由器读数加上本机从录入时刻起的新增量。 */
  effective_month_bytes: number;
  /** 其它设备占掉的部分。 */
  other_devices_bytes: number;
  router_bytes: number | null;
  router_set_at_ms: number | null;
  /** 录入读数之后本机又用掉的字节数。 */
  router_growth_bytes: number | null;
  quota_gb: number | null;
  /** 今天本机用掉的字节数。 */
  day_bytes: number;
  /** 今天的有效口径。 */
  effective_day_bytes: number;
  /** 今天其它设备占掉的部分。 */
  day_other_devices_bytes: number;
  router_day_bytes: number | null;
  router_day_set_at_ms: number | null;
  router_day_growth_bytes: number | null;
  daily_quota_gb: number | null;
}

export interface TrafficDay {
  day: string;
  bytes: number;
}

export interface SpeedSample {
  at_ms: number;
  elapsed_ms: number;
  download_bps: number;
  upload_bps: number;
}

export interface Traffic {
  speed_ssid: string | null;
  speeds: SpeedSample[];
  today_bytes: number;
  month_bytes: number;
  /** 日限额每天清零的时刻，「HH:MM」。 */
  daily_reset_time: string;
  /** 日界从零点起的分钟数。 */
  reset_minutes: number;
  by_ssid: TrafficSsid[];
  days: TrafficDay[];
}

export interface Snapshot {
  status: ControllerStatus;
  daemon: DaemonState;
  samples: SamplePoint[];
  events: PolicyEvent[];
  config: ConfigFile;
  config_path: string;
  log_path: string | null;
  source_ip: string;
  connection: Connection;
  radio_on: boolean;
  tunnel_up: boolean;
  traffic: Traffic;
  uptime_ms: number;
  update: UpdateStatus;
}

export interface Connection {
  connected: boolean;
  ssid: string;
  signal: number;
  rx_rate_kbps: number;
  tx_rate_kbps: number;
  profile: string;
  band: Band;
}

export interface StatusNow {
  radio_on: boolean;
  connection: Connection;
  sample: Sample;
  source_ip: string;
  tunnel_up: boolean;
}

export interface ScanResult {
  radio_on: boolean;
  current: string;
  visible: boolean;
  networks: Network[];
}

export interface RankResult {
  current: string;
  candidates: Scored[];
}

export interface EndpointResult {
  url: string;
  ok: boolean;
  status: number;
  latency_ms: number;
  reason: Reason;
  portal: boolean;
}

export interface AdapterInfo {
  description: string;
  guid: string;
  state: number;
}

export interface Diag {
  adapters: AdapterInfo[];
  source_ip: string;
  tunnel_up: boolean;
  config_path: string;
  config_exists: boolean;
  log_path: string | null;
  log_error: string | null;
  version: string;
}

// ------------------------------------------------------------ 调用封装 ---

export const api = {
  snapshot: () => invoke<Snapshot>("snapshot"),
  status: () => invoke<StatusNow>("status"),
  scan: () => invoke<ScanResult>("scan"),
  rank: () => invoke<RankResult>("rank"),
  probeEndpoints: () => invoke<{ endpoints: EndpointResult[] }>("probe_endpoints"),
  evaluate: (apply: boolean) => invoke<{ decision: Decision }>("evaluate", { apply }),
  switchTo: (ssid: string) => invoke<{ switched_to: string }>("switch", { ssid }),
  requestTick: () => invoke<void>("request_tick"),
  setDaemon: (patch: { running?: boolean; dry_run?: boolean }) =>
    invoke<DaemonState>("set_daemon", { patch }),
  configGet: () => invoke<{ config: ConfigFile; path: string; exists: boolean }>("config_get"),
  configSave: (config: ConfigFile) => invoke<{ saved: boolean }>("config_save", { config }),
  configReset: () => invoke<{ reset: boolean }>("config_reset"),
  history: (args: { limit?: number; kinds?: string[]; sinceMs?: number }) =>
    invoke<{ events: PolicyEvent[] }>("history", {
      limit: args.limit,
      kinds: args.kinds,
      sinceMs: args.sinceMs,
    }),
  diag: () => invoke<Diag>("diag"),
  probeSettings: () =>
    invoke<{ timeout_ms: number; slow_latency_ms: number; endpoints: Endpoint[] }>("probe_settings"),
  trafficReset: () => invoke<{ reset: boolean }>("traffic_reset"),
  trafficSetRouter: (ssid: string, bytes: number) =>
    invoke<{ ssid: string; bytes: number; effective_month_bytes: number }>("traffic_set_router", {
      ssid,
      bytes,
    }),
  trafficClearRouter: (ssid: string) =>
    invoke<{ ssid: string; removed: boolean }>("traffic_clear_router", { ssid }),
  trafficSetRouterDay: (ssid: string, bytes: number) =>
    invoke<{ ssid: string; bytes: number; effective_day_bytes: number }>("traffic_set_router_day", {
      ssid,
      bytes,
    }),
  trafficClearRouterDay: (ssid: string) =>
    invoke<{ ssid: string; removed: boolean }>("traffic_clear_router_day", { ssid }),
  /** 只查不装：发现新版本停在 available 并提示；已有检查在跑时 reject。 */
  updateCheck: () => invoke<void>("update_check"),
  /** 查、下载、验签、安装、重启一条龙，不等周期也不看自动更新开关；被拒绝时 reject。 */
  updateInstall: () => invoke<void>("update_install"),
};

// ------------------------------------------------------------ 显示映射 ---

export const healthLabel: Record<Health, string> = {
  healthy: "有网",
  degraded: "很慢",
  failed: "断网",
  unknown: "未知",
};

export const reasonLabel: Record<Reason, string> = {
  ok: "正常",
  not_associated: "未关联",
  no_address: "没有地址",
  dns_failure: "域名解析失败",
  tls_failure: "证书或 TLS 失败",
  captive_portal: "需要登录认证",
  timeout: "超时",
  transport_failure: "连接失败",
  slow: "响应过慢",
  probe_busy: "探测进行中",
};

export const bandLabel: Record<Band, string> = {
  unknown: "未知",
  ghz24: "2.4 GHz",
  ghz5: "5 GHz",
  ghz6: "6 GHz",
};

export const actionLabel: Record<Action, string> = {
  none: "保持不动",
  radio_on: "打开射频",
  switch: "切换网络",
  failback: "回切首选",
  suspend: "暂停干预",
};

export const triggerLabel: Record<string, string> = {
  "": "无",
  none: "无",
  hard_down: "连续断网",
  intermittent: "间歇断网",
  sustained_slow: "持续高延迟",
  disconnected: "没有关联",
  failback: "回切",
};

export const eventKindLabel: Record<string, string> = {
  switch: "切换",
  verified: "验证通过",
  verify: "验证失败",
  failback: "回切",
  revert: "退回",
  suspend: "暂停",
  radio: "射频",
  status: "状态",
  error: "错误",
};

export const scorePartLabel: Record<string, string> = {
  priority: "优先级",
  success: "历史成功率",
  latency: "延迟",
  signal: "信号",
  band: "频段",
  penalty: "失败惩罚",
};

export const updatePhaseLabel: Record<UpdatePhase, string> = {
  idle: "等待首次检查",
  checking: "正在检查",
  up_to_date: "已是最新",
  available: "有新版本",
  downloading: "正在下载",
  installing: "正在安装",
  failed: "检查失败",
};
