import { useCallback, useEffect, useMemo, useState } from "react";
import {
  ChevronDown,
  ChevronRight,
  Lock,
  RefreshCw,
  ShieldAlert,
  Smartphone,
  Wifi,
} from "lucide-react";

import {
  api,
  bandLabel,
  scorePartLabel,
  type Network,
  type RankResult,
  type ScanResult,
  type Scored,
  type Snapshot,
} from "@/lib/api";
import { cn, signalLabel } from "@/lib/utils";
import {
  Badge,
  Button,
  Card,
  CardHeader,
  EmptyState,
  SectionTitle,
  SignalBars,
} from "@/components/ui";

interface Props {
  snapshot: Snapshot;
  onRefresh: () => void;
}

interface Row {
  net: Network;
  scored?: Scored;
}

const partOrder = ["priority", "success", "latency", "signal", "band", "penalty"];

export default function Networks({ snapshot, onRefresh }: Props) {
  const [scan, setScan] = useState<ScanResult | null>(null);
  const [rank, setRank] = useState<RankResult | null>(null);
  const [loading, setLoading] = useState(false);
  const [switching, setSwitching] = useState<string | null>(null);
  const [expanded, setExpanded] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const [s, r] = await Promise.all([api.scan(), api.rank()]);
      setScan(s);
      setRank(r);
      setError(null);
    } catch (e) {
      setError(String(e));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    load();
  }, [load]);

  // 守护线程会自动换网、用户也可能在系统托盘里切：当前网络一变就重新扫一次，
  // 否则列表里的「已连接」标记会一直是挂载时的那一份。
  const currentSsid = snapshot.connection.ssid;
  useEffect(() => {
    load();
  }, [currentSsid, load]);

  const rows: Row[] = useMemo(() => {
    const scoreMap = new Map((rank?.candidates ?? []).map((c) => [c.ssid, c]));
    const list = (scan?.networks ?? []).map((net) => ({ net, scored: scoreMap.get(net.ssid) }));
    return list.sort((a, b) => {
      if (a.net.connected !== b.net.connected) return a.net.connected ? -1 : 1;
      const ea = a.scored?.eligible ?? false;
      const eb = b.scored?.eligible ?? false;
      if (ea !== eb) return ea ? -1 : 1;
      return (b.scored?.score ?? 0) - (a.scored?.score ?? 0);
    });
  }, [scan, rank]);

  // 切换前确认一次：会先断开当前连接，正在下载或开会时点错很难受。
  const [confirmSsid, setConfirmSsid] = useState<string | null>(null);

  const doSwitch = async (ssid: string) => {
    setConfirmSsid(null);
    setSwitching(ssid);
    try {
      await api.switchTo(ssid);
      await load();
      onRefresh();
    } catch (e) {
      setError(String(e));
    } finally {
      setSwitching(null);
    }
  };

  const eligibleCount = rows.filter((r) => r.scored?.eligible).length;

  return (
    <div className="space-y-5">
      <div className="flex items-center justify-between gap-4">
        <SectionTitle hint={`${rows.length} 个可见网络 · ${eligibleCount} 个可作为候选`}>
          附近网络
        </SectionTitle>
        <Button size="sm" onClick={load} loading={loading}>
          <RefreshCw className="size-3.5" />
          重新扫描
        </Button>
      </div>

      {error && (
        <Card className="border-rose-200 px-4 py-3 text-xs text-rose-600 dark:border-rose-900/60 dark:text-rose-300">
          {error}
        </Card>
      )}

      {scan && !scan.visible && (
        <Card className="flex items-start gap-2.5 px-4 py-3 text-xs text-amber-700 dark:text-amber-300">
          <ShieldAlert className="mt-0.5 size-4 shrink-0" />
          <div>
            系统拒绝列出附近网络（通常是定位服务被关闭），这里只显示已保存的配置。
            故障转移只会切到已保存的网络，所以自动换网仍然可用。
          </div>
        </Card>
      )}

      {confirmSsid && (
        <Card className="flex flex-wrap items-center gap-3 border-amber-200 px-4 py-3 text-xs text-amber-800 dark:border-amber-500/30 dark:text-amber-200">
          <div className="flex-1">
            切换到「{confirmSsid}」会先断开当前连接（
            {snapshot.connection.ssid || "未连接"}），正在进行的下载或会议会中断。
          </div>
          <Button size="sm" variant="danger" onClick={() => void doSwitch(confirmSsid)}>
            确认切换
          </Button>
          <Button size="sm" variant="secondary" onClick={() => setConfirmSsid(null)}>
            取消
          </Button>
        </Card>
      )}

      <Card>
        <CardHeader
          title="候选列表"
          description="可用的候选按策略得分排序；不可用的会写明原因。点击一行展开得分拆解。"
        />
        {rows.length === 0 ? (
          <EmptyState
            icon={<Wifi className="size-6" />}
            title="没有扫描到网络"
            description="确认无线网卡已打开，或稍后重试。"
            action={
              <Button size="sm" onClick={load}>
                重新扫描
              </Button>
            }
          />
        ) : (
          <div className="divide-y divide-zinc-100 dark:divide-zinc-800/70">
            {rows.map(({ net, scored }) => {
              const open = expanded === net.ssid;
              const canSwitch = net.saved && !net.connected;
              return (
                <div key={net.ssid} className="px-2">
                  <div
                    className={cn(
                      "flex items-center gap-3 rounded-lg px-3 py-2.5 transition-colors hover:bg-zinc-100/70 dark:hover:bg-zinc-800/40",
                      net.connected && "bg-indigo-50/50 dark:bg-indigo-950/20",
                    )}
                  >
                    <button
                      className="focus-ring flex min-w-0 flex-1 items-center gap-3 text-left"
                      onClick={() => setExpanded(open ? null : net.ssid)}
                    >
                      {open ? (
                        <ChevronDown className="size-4 shrink-0 text-zinc-400" />
                      ) : (
                        <ChevronRight className="size-4 shrink-0 text-zinc-400" />
                      )}
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-2">
                          <span className="truncate text-sm font-medium">{net.ssid}</span>
                          {net.connected && <Badge tone="info">已连接</Badge>}
                          {!net.saved && <Badge tone="neutral">未保存</Badge>}
                          {net.hotspot && (
                            <Badge tone="warning">
                              <Smartphone className="size-3" />
                              热点
                            </Badge>
                          )}
                          {net.metered && <Badge tone="warning">计费</Badge>}
                        </div>
                        <div className="mt-0.5 flex items-center gap-3 text-[11px] text-zinc-500 dark:text-zinc-400">
                          <span>{bandLabel[net.band]}</span>
                          <span>{signalLabel(net.signal)}</span>
                          {scored && !scored.eligible && scored.why && <span>{scored.why}</span>}
                        </div>
                      </div>
                    </button>

                    <div className="flex shrink-0 items-center gap-4">
                      <div className="hidden items-center gap-2 sm:flex">
                        <SignalBars signal={net.signal} />
                        <span className="w-9 text-right text-xs tabular-nums text-zinc-500 dark:text-zinc-400">
                          {net.signal ? `${net.signal}%` : "—"}
                        </span>
                      </div>

                      {scored && (
                        <div className="w-14 text-right">
                          <div
                            className={cn(
                              "text-sm font-semibold tabular-nums",
                              scored.eligible
                                ? "text-zinc-900 dark:text-zinc-100"
                                : "text-zinc-400 dark:text-zinc-600",
                            )}
                          >
                            {scored.score.toFixed(1)}
                          </div>
                          <div className="text-[10px] text-zinc-400">得分</div>
                        </div>
                      )}

                      {canSwitch ? (
                        <Button
                          size="sm"
                          variant="secondary"
                          loading={switching === net.ssid}
                          disabled={switching !== null && switching !== net.ssid}
                          onClick={() => setConfirmSsid(net.ssid)}
                        >
                          连接
                        </Button>
                      ) : (
                        <div className="w-14" />
                      )}
                    </div>
                  </div>

                  {open && scored && (
                    <div className="mb-2 ml-7 rounded-lg border border-zinc-200/70 bg-zinc-50/60 p-3 dark:border-zinc-800/70 dark:bg-zinc-900/40">
                      <div className="mb-2 flex items-center justify-between text-xs">
                        <span className="font-medium">得分拆解</span>
                        <span className="text-zinc-500 dark:text-zinc-400">
                          总分 {scored.score.toFixed(1)}
                        </span>
                      </div>
                      <div className="space-y-1.5">
                        {partOrder.map((key) => {
                          const v = scored.parts[key] ?? 0;
                          const positive = v >= 0;
                          const width = Math.min(100, (Math.abs(v) / 40) * 100);
                          return (
                            <div key={key} className="flex items-center gap-3 text-xs">
                              <span className="w-20 shrink-0 text-zinc-500 dark:text-zinc-400">
                                {scorePartLabel[key] ?? key}
                              </span>
                              <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-zinc-200/70 dark:bg-zinc-800">
                                <div
                                  className={cn(
                                    "h-full rounded-full",
                                    positive ? "bg-indigo-500" : "bg-rose-500",
                                  )}
                                  style={{ width: `${width}%` }}
                                />
                              </div>
                              <span
                                className={cn(
                                  "w-12 shrink-0 text-right tabular-nums",
                                  positive
                                    ? "text-zinc-700 dark:text-zinc-300"
                                    : "text-rose-600 dark:text-rose-400",
                                )}
                              >
                                {v > 0 ? `+${v.toFixed(1)}` : v.toFixed(1)}
                              </span>
                            </div>
                          );
                        })}
                      </div>
                      {!net.saved && (
                        <div className="mt-2.5 flex items-center gap-1.5 text-[11px] text-zinc-500 dark:text-zinc-400">
                          <Lock className="size-3" />
                          没有保存配置，系统不会自动连接，也不会被选为候选。
                        </div>
                      )}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </Card>

      <Card className="p-4">
        <div className="text-xs leading-relaxed text-zinc-500 dark:text-zinc-400">
          得分构成：优先级 40 分（托管列表里数值越小越优先）、历史成功率 25 分、延迟 15 分、
          信号 10 分、频段 10 分，连续失败会按每次 12 分扣分，上限 60 分。
          当前策略：{snapshot.config.networks.length ? `只考虑 ${snapshot.config.networks.length} 个托管网络` : "所有已保存网络都是候选"}
          {snapshot.config.exclude_hotspot && "，排除手机热点"}
          {snapshot.config.exclude_metered && "，排除计费网络"}。
        </div>
      </Card>
    </div>
  );
}
