import { useMemo, useState } from "react";
import {
  Activity,
  ArrowRight,
  Clock,
  Cpu,
  Radio,
  ShieldAlert,
  TrendingUp,
  Wifi,
  WifiOff,
} from "lucide-react";
import {
  Area,
  AreaChart,
  CartesianGrid,
  ResponsiveContainer,
  Tooltip as RTooltip,
  XAxis,
  YAxis,
} from "recharts";

import {
  actionLabel,
  api,
  bandLabel,
  eventKindLabel,
  healthLabel,
  reasonLabel,
  triggerLabel,
  type Health,
  type Scored,
  type Snapshot,
} from "@/lib/api";
import { ago, bytes, clockTime, cn, duration, rate, signalLabel } from "@/lib/utils";
import {
  Badge,
  Button,
  Card,
  CardHeader,
  EmptyState,
  HealthDot,
  Metric,
  SectionTitle,
  SignalBars,
  healthDot,
  healthText,
  healthTone,
} from "@/components/ui";

interface Props {
  snapshot: Snapshot;
  onRefresh: () => void;
}

const healthFill: Record<Health, string> = {
  healthy: "#10b981",
  degraded: "#f59e0b",
  failed: "#f43f5e",
  unknown: "#71717a",
};

export default function Dashboard({ snapshot, onRefresh }: Props) {
  const { daemon, status, samples, events, connection, config } = snapshot;
  const decision = daemon.last_decision;
  const health: Health = decision?.sample?.health ?? "unknown";
  const current = connection.ssid || "未连接";

  const recent = useMemo(() => samples.slice(-60), [samples]);

  const chartData = useMemo(
    () =>
      recent.map((p) => ({
        time: clockTime(p.t),
        ms: p.latency_ms,
        health: p.health,
        ssid: p.ssid,
      })),
    [recent],
  );

  const stats = useMemo(() => {
    const ok = recent.filter((p) => p.health === "healthy" || p.health === "degraded");
    const avg = ok.length ? ok.reduce((a, p) => a + p.latency_ms, 0) / ok.length : 0;
    const worst = ok.reduce((a, p) => Math.max(a, p.latency_ms), 0);
    const failed = recent.filter((p) => p.health === "failed").length;
    return { avg, worst, failed, total: recent.length, okCount: ok.length };
  }, [recent]);

  const decisionCandidates = useMemo(
    () => (decision?.candidates ?? []).filter((c) => c.eligible).slice(0, 3),
    [decision],
  );
  const [manualCandidates, setManualCandidates] = useState<Scored[] | null>(null);
  const [scanningCandidates, setScanningCandidates] = useState(false);
  const [scanCandidatesError, setScanCandidatesError] = useState<string | null>(null);

  const topCandidates = decisionCandidates.length > 0 ? decisionCandidates : (manualCandidates ?? []);
  const quietIdle =
    topCandidates.length === 0 &&
    manualCandidates === null &&
    decision?.trigger === "none" &&
    health === "healthy";

  const handleScanCandidates = async () => {
    setScanningCandidates(true);
    setScanCandidatesError(null);
    try {
      const res = await api.rank();
      setManualCandidates(res.candidates.filter((c) => c.eligible).slice(0, 3));
    } catch (err) {
      setScanCandidatesError(String(err));
    } finally {
      setScanningCandidates(false);
    }
  };

  const netStat = useMemo(
    () => status.networks.find((n) => n.ssid.toLowerCase() === current.toLowerCase()),
    [status.networks, current],
  );

  return (
    <div className="space-y-6">
      {/* 当前连接主卡 */}
      <Card className="relative overflow-hidden">
        <div
          className="pointer-events-none absolute -top-24 -right-24 size-72 rounded-full opacity-20 blur-3xl"
          style={{ background: healthFill[health] }}
        />
        <div className="relative flex flex-col gap-6 p-6 lg:flex-row lg:items-center lg:justify-between">
          <div className="min-w-0 space-y-3">
            <div className="flex items-center gap-2.5">
              <Badge tone={healthTone[health]}>
                <HealthDot health={health} />
                {healthLabel[health]}
              </Badge>
              {status.suspended && <Badge tone="info">非托管网络，不干预</Badge>}
              {status.pending && <Badge tone="warning">正在验证 {status.pending}</Badge>}
              {daemon.dry_run && <Badge tone="neutral">演练模式</Badge>}
              {!snapshot.radio_on && <Badge tone="danger">射频已关闭</Badge>}
            </div>

            <div className="flex items-center gap-3">
              {snapshot.radio_on ? (
                <Wifi className={cn("size-7 shrink-0", healthText[health])} />
              ) : (
                <WifiOff className="size-7 shrink-0 text-zinc-400" />
              )}
              <h2 className="truncate text-2xl font-semibold tracking-tight">{current}</h2>
            </div>

            <p className="max-w-2xl text-sm leading-relaxed text-zinc-500 dark:text-zinc-400">
              {decision?.reason ?? "还没有评估记录，守护线程会在下一个周期给出结论。"}
            </p>

            {decision?.sample?.reasons?.length ? (
              <div className="flex flex-wrap gap-1.5">
                {decision.sample.reasons.map((r) => (
                  <Badge key={r} tone="neutral">
                    {reasonLabel[r] ?? r}
                  </Badge>
                ))}
              </div>
            ) : null}
          </div>

          <div className="grid shrink-0 grid-cols-2 gap-x-8 gap-y-4 sm:grid-cols-4 lg:grid-cols-2 lg:gap-x-10">
            <Metric
              label="信号"
              value={
                <span className="flex items-center gap-2">
                  {connection.signal ? `${connection.signal}%` : "—"}
                  <SignalBars signal={connection.signal} />
                </span>
              }
              sub={signalLabel(connection.signal)}
            />
            <Metric label="频段" value={bandLabel[connection.band]} sub="最强接入点" />
            <Metric
              label="协商速率"
              value={rate(Math.max(connection.rx_rate_kbps, connection.tx_rate_kbps))}
              sub={`↓ ${rate(connection.rx_rate_kbps)} · ↑ ${rate(connection.tx_rate_kbps)}`}
            />
            <Metric
              label="延迟"
              value={decision?.sample?.latency_ms ? `${decision.sample.latency_ms} ms` : "—"}
              sub={netStat?.latency_ema_ms ? `均值 ${Math.round(netStat.latency_ema_ms)} ms` : "最快成功端点"}
            />
          </div>
        </div>
      </Card>

      {/* 指标行 */}
      <div className="grid grid-cols-2 gap-4 lg:grid-cols-4">
        <Card className="p-4">
          <div className="flex items-center gap-2 text-xs text-zinc-500 dark:text-zinc-400">
            <Clock className="size-3.5" />
            评估间隔
          </div>
          <div className="mt-2 text-lg font-semibold tabular-nums">
            {duration(daemon.interval_ms)}
          </div>
          <div className="mt-0.5 text-xs text-zinc-500 dark:text-zinc-400">
            基准 {duration(daemon.base_interval_ms)}
            {daemon.interval_ms > daemon.base_interval_ms && " · 稳定后已放缓"}
          </div>
        </Card>

        <Card className="p-4">
          <div className="flex items-center gap-2 text-xs text-zinc-500 dark:text-zinc-400">
            <TrendingUp className="size-3.5" />
            连续健康
          </div>
          <div className="mt-2 text-lg font-semibold tabular-nums">{daemon.healthy_streak} 次</div>
          <div className="mt-0.5 text-xs text-zinc-500 dark:text-zinc-400">
            连续 3 次健康后至少每隔 30 秒评估
          </div>
        </Card>

        <Card className="p-4">
          <div className="flex items-center gap-2 text-xs text-zinc-500 dark:text-zinc-400">
            <Activity className="size-3.5" />
            上次切换
          </div>
          <div className="mt-2 text-lg font-semibold">{ago(status.last_switch)}</div>
          <div className="mt-0.5 text-xs text-zinc-500 dark:text-zinc-400">
            最小间隔 {config.min_switch_gap_sec} 秒
          </div>
        </Card>

        <Card className="p-4">
          <div className="flex items-center gap-2 text-xs text-zinc-500 dark:text-zinc-400">
            <Radio className="size-3.5" />
            探测源地址
          </div>
          <div className="mt-2 truncate text-lg font-semibold tabular-nums">
            {snapshot.source_ip || "未绑定"}
          </div>
          <div className="mt-0.5 text-xs text-zinc-500 dark:text-zinc-400">
            {snapshot.source_ip ? "绑定 WiFi 网卡" : "等待 WiFi 网卡地址"}
          </div>
        </Card>
      </div>

      {/* 延迟曲线 + 健康时间线 */}
      <div className="grid gap-4 lg:grid-cols-3">
        <Card className="lg:col-span-2">
          <CardHeader
            title="探测延迟"
            description="每次评估取最快成功端点的耗时；红色与琥珀色表示当次判定为断网或过慢"
            action={
              <div className="flex items-center gap-4 text-xs text-zinc-500 dark:text-zinc-400">
                {/* 一次成功样本都没有时不能显示「均值 0 ms」：那看着像网络极快。 */}
                {stats.okCount > 0 ? (
                  <>
                    <span>均值 {Math.round(stats.avg)} ms</span>
                    <span>最差 {Math.round(stats.worst)} ms</span>
                  </>
                ) : (
                  <span>均值 — · 最差 —</span>
                )}
              </div>
            }
          />
          <div className="h-52 px-2 pb-4">
            {chartData.length === 0 ? (
              <EmptyState title="还没有采样" description="守护线程评估一次后这里会出现曲线。" />
            ) : (
              <ResponsiveContainer width="100%" height="100%">
                <AreaChart data={chartData} margin={{ top: 8, right: 12, left: 0, bottom: 0 }}>
                  <defs>
                    <linearGradient id="latencyFill" x1="0" y1="0" x2="0" y2="1">
                      <stop offset="0%" stopColor="#6366f1" stopOpacity={0.35} />
                      <stop offset="100%" stopColor="#6366f1" stopOpacity={0} />
                    </linearGradient>
                  </defs>
                  <CartesianGrid strokeDasharray="3 3" stroke="currentColor" className="text-zinc-200 dark:text-zinc-800" vertical={false} />
                  <XAxis
                    dataKey="time"
                    tick={{ fontSize: 11 }}
                    stroke="currentColor"
                    className="text-zinc-400"
                    minTickGap={28}
                  />
                  <YAxis
                    tick={{ fontSize: 11 }}
                    stroke="currentColor"
                    className="text-zinc-400"
                    width={44}
                    unit=" ms"
                  />
                  <RTooltip
                    content={({ active, payload }) => {
                      if (!active || !payload?.length) return null;
                      const p = payload[0].payload as (typeof chartData)[number];
                      return (
                        <div className="rounded-lg border border-zinc-200 bg-white/95 px-3 py-2 text-xs shadow-lg backdrop-blur dark:border-zinc-700 dark:bg-zinc-900/95">
                          <div className="font-medium">{p.time}</div>
                          <div className="mt-1 flex items-center gap-1.5">
                            <HealthDot health={p.health} />
                            {healthLabel[p.health]} · {p.ms} ms
                          </div>
                          {p.ssid && <div className="mt-0.5 text-zinc-500">{p.ssid}</div>}
                        </div>
                      );
                    }}
                  />
                  <Area
                    type="monotone"
                    dataKey="ms"
                    stroke="#6366f1"
                    strokeWidth={2}
                    fill="url(#latencyFill)"
                    isAnimationActive={false}
                    dot={(props) => {
                      const { cx, cy, payload, index } = props as {
                        cx: number;
                        cy: number;
                        payload: (typeof chartData)[number];
                        index: number;
                      };
                      if (payload.health === "healthy") return <g key={index} />;
                      return (
                        <circle
                          key={index}
                          cx={cx}
                          cy={cy}
                          r={3}
                          fill={healthFill[payload.health]}
                          stroke="currentColor"
                          className="text-white dark:text-zinc-950"
                          strokeWidth={1.5}
                        />
                      );
                    }}
                  />
                </AreaChart>
              </ResponsiveContainer>
            )}
          </div>
        </Card>

        <Card>
          <CardHeader title="健康时间线" description="最近 60 次评估的判定" />
          <div className="px-5 pb-5">
            {recent.length === 0 ? (
              <EmptyState title="还没有采样" />
            ) : (
              <>
                <div className="flex h-24 items-end gap-[2px]">
                  {recent.map((p, i) => {
                    const h =
                      p.health === "healthy"
                        ? Math.max(18, Math.min(96, 100 - p.latency_ms / 60))
                        : p.health === "degraded"
                          ? 46
                          : 22;
                    return (
                      <div
                        key={p.t + "-" + i}
                        title={`${clockTime(p.t)} · ${healthLabel[p.health]} · ${p.latency_ms} ms`}
                        className={cn(
                          "flex-1 rounded-sm transition-opacity hover:opacity-80",
                          healthDot[p.health],
                        )}
                        style={{ height: `${h}%` }}
                      />
                    );
                  })}
                </div>
                <div className="mt-3 flex items-center justify-between text-[11px] text-zinc-500 dark:text-zinc-400">
                  <span>{clockTime(recent[0].t)}</span>
                  <span>
                    断网 {stats.failed} / {stats.total}
                  </span>
                  <span>{clockTime(recent[recent.length - 1].t)}</span>
                </div>
              </>
            )}
          </div>
        </Card>
      </div>

      {/* 最近决策 + 候选 + 事件 */}
      <div className="grid gap-4 lg:grid-cols-3">
        <Card>
          <CardHeader title="最近决策" description="策略引擎上一次评估的结论" />
          <div className="space-y-3 px-5 pb-5">
            {decision ? (
              <>
                <div className="flex items-center gap-2">
                  <Badge tone={decision.action === "none" ? "neutral" : "info"}>
                    {actionLabel[decision.action]}
                  </Badge>
                  {decision.trigger !== "none" && decision.trigger !== "" && (
                    <Badge tone="warning">{triggerLabel[decision.trigger] ?? decision.trigger}</Badge>
                  )}
                </div>
                {decision.target && (
                  <div className="flex items-center gap-2 text-sm">
                    <span className="truncate text-zinc-500 dark:text-zinc-400">{current}</span>
                    <ArrowRight className="size-3.5 shrink-0 text-zinc-400" />
                    <span className="truncate font-medium">{decision.target}</span>
                  </div>
                )}
                <p className="text-xs leading-relaxed text-zinc-500 dark:text-zinc-400">{decision.reason}</p>
                <div className="text-[11px] text-zinc-400 dark:text-zinc-500">
                  {daemon.last_tick_ms ? `评估于 ${clockTime(daemon.last_tick_ms)}` : ""}
                </div>
              </>
            ) : (
              <EmptyState title="还没有决策" />
            )}
          </div>
        </Card>

        <Card>
          <CardHeader
            title="可用候选"
            description={quietIdle ? "静默期不主动扫描，需要时再扫" : "按当前策略打分排名前列"}
            action={
              <div className="flex items-center gap-1.5">
                <Button size="sm" variant="ghost" onClick={onRefresh}>
                  刷新
                </Button>
                <Button size="sm" variant="ghost" onClick={handleScanCandidates} loading={scanningCandidates}>
                  扫描候选
                </Button>
              </div>
            }
          />
          <div className="space-y-2 px-5 pb-5">
            {topCandidates.length === 0 ? (
              scanCandidatesError ? (
                <EmptyState
                  icon={<ShieldAlert className="size-5" />}
                  title="扫描失败"
                  description={scanCandidatesError}
                />
              ) : quietIdle ? (
                <EmptyState
                  icon={<Wifi className="size-5" />}
                  title="后台静默运行中"
                  description="网络正常时不扫描周边 Wi-Fi、不触发系统位置提示；断网或需要换网时会自动扫描。"
                  action={
                    <Button size="sm" variant="secondary" onClick={handleScanCandidates} loading={scanningCandidates}>
                      立即扫描候选
                    </Button>
                  }
                />
              ) : (
                <EmptyState
                  icon={<ShieldAlert className="size-5" />}
                  title="没有可用候选"
                  description="可能都已退避、被排除，或附近只有当前网络。"
                />
              )
            ) : (
              topCandidates.map((c) => (
                <div
                  key={c.ssid}
                  className="flex items-center justify-between gap-3 rounded-lg border border-zinc-200/70 px-3 py-2 dark:border-zinc-800/70"
                >
                  <div className="min-w-0">
                    <div className="truncate text-sm font-medium">{c.ssid}</div>
                    <div className="mt-0.5 text-[11px] text-zinc-500 dark:text-zinc-400">
                      优先级 {Math.round(c.parts.priority ?? 0)} · 信号 {Math.round(c.parts.signal ?? 0)}
                    </div>
                  </div>
                  <div className="shrink-0 text-right">
                    <div className="text-sm font-semibold tabular-nums">{c.score.toFixed(1)}</div>
                    <div className="text-[11px] text-zinc-400">分</div>
                  </div>
                </div>
              ))
            )}
          </div>
        </Card>

        <Card>
          <CardHeader title="最近事件" description="切换、验证与异常" />
          <div className="space-y-1 px-3 pb-4">
            {events.length === 0 ? (
              <EmptyState title="还没有事件" />
            ) : (
              events
                .slice(-6)
                .reverse()
                .map((e, i) => (
                  <div
                    key={`${e.time_ms}-${i}`}
                    className="flex items-start gap-2.5 rounded-lg px-2 py-1.5 hover:bg-zinc-100/70 dark:hover:bg-zinc-800/50"
                  >
                    <HealthDot health={e.health} />
                    <div className="min-w-0 flex-1">
                      <div className="flex items-center gap-2">
                        <span className="text-xs font-medium">
                          {eventKindLabel[e.kind] ?? e.kind}
                        </span>
                        <span className="text-[11px] text-zinc-400">{clockTime(e.time_ms)}</span>
                      </div>
                      <div className="truncate text-xs text-zinc-500 dark:text-zinc-400">{e.message}</div>
                    </div>
                  </div>
                ))
            )}
          </div>
        </Card>
      </div>

      {/* 流量 */}
      <div>
        <SectionTitle hint="按网卡字节计数折算">流量</SectionTitle>
        <Card className="p-5">
          <div className="grid grid-cols-1 gap-6 sm:grid-cols-3">
            <Metric label="今日" value={bytes(snapshot.traffic.today_bytes)} sub="所有网络合计" />
            <Metric label="本月" value={bytes(snapshot.traffic.month_bytes)} sub="按自然月统计" />
            <Metric
              label="当前网络本月"
              value={bytes(
                snapshot.traffic.by_ssid.find((r) => r.ssid.toLowerCase() === current.toLowerCase())
                  ?.effective_month_bytes ?? 0,
              )}
              sub={current || "未连接"}
            />
          </div>

          {config.traffic_quotas.map((q) => {
            // 限额与后端 is_over_quota 用同一口径（有效值，含路由器上其它设备），
            // 否则概览页会显示「未超额」而策略其实已经把这个网络排除掉了。
            const row = snapshot.traffic.by_ssid.find(
              (r) => r.ssid.toLowerCase() === q.ssid.toLowerCase(),
            );
            const used = row?.effective_month_bytes ?? 0;
            const limit = q.monthly_gb * 1e9;
            if (limit <= 0) return null;
            const ratio = used / limit;
            const over = ratio >= 1;
            return (
              <div key={q.ssid} className="mt-4 space-y-1.5">
                <div className="flex items-center justify-between gap-3 text-xs">
                  <span className="truncate font-medium">{q.ssid}</span>
                  <span className="shrink-0 tabular-nums text-zinc-500 dark:text-zinc-400">
                    {bytes(used)} / {q.monthly_gb} GB
                  </span>
                </div>
                <div className="h-1.5 overflow-hidden rounded-full bg-zinc-200/70 dark:bg-zinc-800">
                  <div
                    className={cn(
                      "h-full rounded-full",
                      over ? "bg-rose-500" : ratio >= 0.8 ? "bg-amber-500" : "bg-emerald-500",
                    )}
                    style={{ width: `${Math.min(100, ratio * 100)}%` }}
                  />
                </div>
              </div>
            );
          })}
        </Card>
      </div>

      {/* 运行信息 */}
      <div>
        <SectionTitle hint="用于判断当前环境的健康程度">运行信息</SectionTitle>
        <Card className="grid grid-cols-2 gap-6 p-5 lg:grid-cols-4">
          <Metric label="配置档" value={config.networks.length ? `${config.networks.length} 个托管网络` : "全部已保存网络"} sub={`回切 ${config.failback ? "开启" : "关闭"}`} />
          <Metric label="触发阈值" value={`连续 ${config.hard_fail_threshold} 次`} sub={`窗口 ${config.intermittent_window} 次内 ${config.intermittent_threshold} 次`} />
          <Metric label="慢判定" value={`${config.slow_latency_ms} ms`} sub={`持续 ${config.slow_window_sec} 秒`} />
          <Metric label="运行时长" value={duration(snapshot.uptime_ms)} sub={<span className="inline-flex items-center gap-1"><Cpu className="size-3" />纯本地运行</span>} />
        </Card>
      </div>
    </div>
  );
}
