import { useState } from "react";
import { Gauge, RotateCcw, ShieldAlert } from "lucide-react";

import { api, type Snapshot } from "@/lib/api";
import { bytes, cn } from "@/lib/utils";
import {
  Badge,
  Button,
  Card,
  CardHeader,
  EmptyState,
  Metric,
  SectionTitle,
} from "@/components/ui";

interface Props {
  snapshot: Snapshot;
  onRefresh: () => void;
}

export default function Traffic({ snapshot, onRefresh }: Props) {
  const [resetting, setResetting] = useState(false);
  const [message, setMessage] = useState<string | null>(null);
  const { traffic, config, status } = snapshot;

  const current = status.current;
  const currentRow = traffic.by_ssid.find((r) => r.ssid === current);

  const maxDay = Math.max(1, ...traffic.days.map((d) => d.bytes));

  const reset = async () => {
    setResetting(true);
    setMessage(null);
    try {
      await api.trafficReset();
      setMessage("统计已清零");
      onRefresh();
    } catch (e) {
      setMessage(`清零失败：${String(e)}`);
    } finally {
      setResetting(false);
    }
  };

  return (
    <div className="space-y-5">
      <div className="flex items-center justify-between gap-4">
        <SectionTitle hint="按网卡字节计数折算，换网后归属到新网络">流量统计</SectionTitle>
        <Button size="sm" variant="ghost" onClick={reset} loading={resetting}>
          <RotateCcw className="size-3.5" />
          清零
        </Button>
      </div>

      {message && (
        <div>
          <Badge tone={message.includes("失败") ? "danger" : "success"}>{message}</Badge>
        </div>
      )}

      {/* 指标 */}
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
        <Card className="p-5">
          <Metric label="今日" value={bytes(traffic.today_bytes)} sub="所有网络合计" />
        </Card>
        <Card className="p-5">
          <Metric label="本月" value={bytes(traffic.month_bytes)} sub="按自然月统计" />
        </Card>
        <Card className="p-5">
          <Metric
            label="当前网络本月"
            value={bytes(currentRow?.month_bytes ?? 0)}
            sub={current || "未连接"}
          />
        </Card>
      </div>

      {/* 限额 */}
      {config.traffic_quotas.length > 0 && (
        <Card>
          <CardHeader
            title="流量限额"
            description="达到 80% 与 100% 各提醒一次；超额的网络不会自动被选为候选"
          />
          <div className="space-y-3 px-5 pb-5">
            {config.traffic_quotas.map((q) => {
              const row = traffic.by_ssid.find((r) => r.ssid === q.ssid);
              const used = row?.month_bytes ?? 0;
              const limit = q.monthly_gb * 1e9;
              const ratio = limit > 0 ? used / limit : 0;
              const over = ratio >= 1;
              const warn = ratio >= 0.8 && !over;
              return (
                <div key={q.ssid} className="space-y-1.5">
                  <div className="flex items-center justify-between gap-3 text-sm">
                    <span className="truncate font-medium">{q.ssid}</span>
                    <span className="shrink-0 tabular-nums text-zinc-500 dark:text-zinc-400">
                      {bytes(used)} / {q.monthly_gb} GB
                    </span>
                  </div>
                  <div className="h-2 overflow-hidden rounded-full bg-zinc-200/70 dark:bg-zinc-800">
                    <div
                      className={cn(
                        "h-full rounded-full transition-all",
                        over ? "bg-rose-500" : warn ? "bg-amber-500" : "bg-emerald-500",
                      )}
                      style={{ width: `${Math.min(100, ratio * 100)}%` }}
                    />
                  </div>
                  <div className="flex items-center gap-2 text-[11px] text-zinc-500 dark:text-zinc-400">
                    <span>已用 {(ratio * 100).toFixed(1)}%</span>
                    {over && <Badge tone="danger">已超额</Badge>}
                    {warn && <Badge tone="warning">快用完了</Badge>}
                  </div>
                </div>
              );
            })}
          </div>
        </Card>
      )}

      {/* 按网络 */}
      <Card>
        <CardHeader title="按网络" description="本月用量从高到低" />
        {traffic.by_ssid.length === 0 ? (
          <EmptyState
            icon={<Gauge className="size-6" />}
            title="还没有流量记录"
            description="守护线程每次评估都会采一次网卡计数，稍后这里会出现数据。"
          />
        ) : (
          <div className="divide-y divide-zinc-100 dark:divide-zinc-800/70">
            {traffic.by_ssid.map((row) => {
              const quota = row.quota_gb;
              const ratio = quota ? row.month_bytes / (quota * 1e9) : null;
              return (
                <div key={row.ssid} className="flex items-center gap-4 px-5 py-3">
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-2">
                      <span className="truncate text-sm font-medium">{row.ssid}</span>
                      {row.ssid === current && <Badge tone="info">当前</Badge>}
                      {ratio !== null && ratio >= 1 && <Badge tone="danger">已超额</Badge>}
                    </div>
                    <div className="mt-0.5 text-[11px] text-zinc-500 dark:text-zinc-400">
                      历史累计 {bytes(row.total_bytes)}
                      {quota ? ` · 限额 ${quota} GB` : ""}
                    </div>
                  </div>
                  <div className="shrink-0 text-right">
                    <div className="text-sm font-semibold tabular-nums">{bytes(row.month_bytes)}</div>
                    <div className="text-[10px] text-zinc-400">本月</div>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </Card>

      {/* 每日 */}
      <Card>
        <CardHeader title="最近 30 天" description="每天所有网络的合计用量" />
        <div className="px-5 pb-5">
          {traffic.days.length === 0 ? (
            <EmptyState title="还没有每日数据" />
          ) : (
            <>
              <div className="flex h-32 items-end gap-1">
                {traffic.days
                  .slice()
                  .reverse()
                  .map((d) => {
                    const h = Math.max(4, Math.round((d.bytes / maxDay) * 100));
                    return (
                      <div
                        key={d.day}
                        title={`${d.day} · ${bytes(d.bytes)}`}
                        className="flex-1 rounded-sm bg-indigo-500/80 transition-opacity hover:opacity-70"
                        style={{ height: `${h}%` }}
                      />
                    );
                  })}
              </div>
              <div className="mt-2 flex items-center justify-between text-[11px] text-zinc-500 dark:text-zinc-400">
                <span>{traffic.days[traffic.days.length - 1]?.day}</span>
                <span>最高 {bytes(maxDay)}</span>
                <span>{traffic.days[0]?.day}</span>
              </div>
            </>
          )}
        </div>
      </Card>

      <Card className="p-5">
        <div className="flex items-start gap-3">
          <ShieldAlert className="mt-0.5 size-5 shrink-0 text-indigo-500" />
          <div className="space-y-1.5 text-xs leading-relaxed text-zinc-600 dark:text-zinc-300">
            <p className="font-medium text-zinc-900 dark:text-zinc-100">统计口径</p>
            <p>
              数字来自无线网卡的 64 位字节计数器，每次评估读一次并与上次相减。
              换网后这段时间的流量记到新网络上；网卡重置或系统重启导致计数归零时，当前读数整体算作增量。
            </p>
            <p>
              统计的是本机这张无线网卡上的收发流量，不含路由器上其它设备用的部分，
              也不含系统开机之前的历史。
            </p>
          </div>
        </div>
      </Card>
    </div>
  );
}
