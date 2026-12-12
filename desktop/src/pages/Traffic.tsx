import { useEffect, useState } from "react";
import { Gauge, Router, RotateCcw, ShieldAlert, Trash2 } from "lucide-react";

import { api, type Snapshot } from "@/lib/api";
import { ago, bytes, cn } from "@/lib/utils";
import SpeedHistory from "@/components/SpeedHistory";
import {
  Badge,
  Button,
  Card,
  CardHeader,
  EmptyState,
  Field,
  Input,
  Metric,
  NumberField,
  SectionTitle,
} from "@/components/ui";

interface Props {
  snapshot: Snapshot;
  onRefresh: () => void;
}

export default function Traffic({ snapshot, onRefresh }: Props) {
  const [resetting, setResetting] = useState(false);
  // 清零是破坏性操作：先问一句再动，误点一次会把整月统计和路由器读数一起清掉。
  const [confirmReset, setConfirmReset] = useState(false);
  const [message, setMessage] = useState<string | null>(null);
  const [routerSsid, setRouterSsid] = useState("");
  const [routerGb, setRouterGb] = useState(0);
  const [saving, setSaving] = useState(false);
  const [clearing, setClearing] = useState<string | null>(null);
  const [daySsid, setDaySsid] = useState("");
  const [dayGb, setDayGb] = useState(0);
  const [savingDay, setSavingDay] = useState(false);
  const [clearingDay, setClearingDay] = useState<string | null>(null);
  const { traffic, config, status } = snapshot;

  const current = status.current;
  const currentRow = traffic.by_ssid.find((r) => r.ssid === current);

  // 当前网络变了就把录入框默认指到它，省得每次手打。
  useEffect(() => {
    if (current) {
      setRouterSsid(current);
      setDaySsid(current);
    }
  }, [current]);

  const maxDay = Math.max(1, ...traffic.days.map((d) => d.bytes));

  const routerRows = traffic.by_ssid.filter((r) => r.router_bytes !== null);
  const routerDayRows = traffic.by_ssid.filter((r) => r.router_day_bytes !== null);
  const resetTime = traffic.daily_reset_time || "00:00";
  const resetHint = resetTime === "00:00" ? "每天零点清零" : `每天 ${resetTime} 清零`;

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

  const saveRouter = async () => {
    const ssid = routerSsid.trim();
    if (!ssid) {
      setMessage("先填网络名");
      return;
    }
    if (!(routerGb > 0)) {
      setMessage("已用流量要大于 0");
      return;
    }
    setSaving(true);
    setMessage(null);
    try {
      await api.trafficSetRouter(ssid, Math.round(routerGb * 1e9));
      setMessage(`已记录 ${ssid} 的路由器本月读数`);
      onRefresh();
    } catch (e) {
      setMessage(`记录失败：${String(e)}`);
    } finally {
      setSaving(false);
    }
  };

  const clearRouter = async (ssid: string) => {
    setClearing(ssid);
    setMessage(null);
    try {
      await api.trafficClearRouter(ssid);
      setMessage(`已清掉 ${ssid} 的路由器本月读数`);
      onRefresh();
    } catch (e) {
      setMessage(`清除失败：${String(e)}`);
    } finally {
      setClearing(null);
    }
  };

  const saveRouterDay = async () => {
    const ssid = daySsid.trim();
    if (!ssid) {
      setMessage("先填网络名");
      return;
    }
    if (!(dayGb > 0)) {
      setMessage("今日已用流量要大于 0");
      return;
    }
    setSavingDay(true);
    setMessage(null);
    try {
      await api.trafficSetRouterDay(ssid, Math.round(dayGb * 1e9));
      setMessage(`已记录 ${ssid} 的路由器今日读数`);
      onRefresh();
    } catch (e) {
      setMessage(`记录失败：${String(e)}`);
    } finally {
      setSavingDay(false);
    }
  };

  const clearRouterDay = async (ssid: string) => {
    setClearingDay(ssid);
    setMessage(null);
    try {
      await api.trafficClearRouterDay(ssid);
      setMessage(`已清掉 ${ssid} 的路由器今日读数`);
      onRefresh();
    } catch (e) {
      setMessage(`清除失败：${String(e)}`);
    } finally {
      setClearingDay(null);
    }
  };

  return (
    <div className="space-y-5">
      <div className="flex items-center justify-between gap-4">
        <SectionTitle hint="按网卡字节计数折算，换网后归属到新网络">流量统计</SectionTitle>
        <Button size="sm" variant="ghost" onClick={() => setConfirmReset(true)} loading={resetting}>
          <RotateCcw className="size-3.5" />
          清零
        </Button>
      </div>

      {confirmReset && (
        <div className="rounded-lg border border-amber-200 bg-amber-50 px-4 py-3 text-xs text-amber-800 dark:border-amber-500/30 dark:bg-amber-500/10 dark:text-amber-200">
          <div className="mb-2">
            清零会删掉全部按网络、按日、按月的累计，已录入的路由器本月与今日读数，以及限额提醒记录。这一步不能撤销。
          </div>
          <div className="flex gap-2">
            <Button
              size="sm"
              variant="danger"
              loading={resetting}
              onClick={() => {
                setConfirmReset(false);
                void reset();
              }}
            >
              确认清零
            </Button>
            <Button size="sm" variant="secondary" onClick={() => setConfirmReset(false)}>
              取消
            </Button>
          </div>
        </div>
      )}

      {message && (
        <div>
          {/* 成功提示都以「已」开头；「先填网络名」「已用流量要大于 0」这类校验
              以前不含「失败」两个字，会被染成成功色。 */}
          <Badge tone={message.startsWith("已") ? "success" : "danger"}>{message}</Badge>
        </div>
      )}

      {/* 指标 */}
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
        <Card className="p-5">
          <Metric label="今日" value={bytes(traffic.today_bytes)} sub={`所有网络合计 · ${resetHint}`} />
        </Card>
        <Card className="p-5">
          <Metric label="本月" value={bytes(traffic.month_bytes)} sub="按自然月统计" />
        </Card>
        <Card className="p-5">
          <Metric
            label="当前网络今日"
            value={bytes(currentRow?.effective_day_bytes ?? 0)}
            sub={
              current
                ? currentRow && currentRow.day_other_devices_bytes > 0
                  ? `${current} · 含其它设备 ${bytes(currentRow.day_other_devices_bytes)}`
                  : current
                : "未连接"
            }
          />
        </Card>
        <Card className="p-5">
          <Metric
            label="当前网络本月"
            value={bytes(currentRow?.effective_month_bytes ?? 0)}
            sub={
              current
                ? currentRow && currentRow.other_devices_bytes > 0
                  ? `${current} · 含其它设备 ${bytes(currentRow.other_devices_bytes)}`
                  : current
                : "未连接"
            }
          />
        </Card>
      </div>

      <SpeedHistory snapshot={snapshot} />

      {/* 限额 */}
      {config.traffic_quotas.length > 0 && (
        <Card>
          <CardHeader
            title="流量限额"
            description="达到 80% 与 100% 各提醒一次；超额的网络不会自动被选为候选"
          />
          <div className="space-y-4 px-5 pb-5">
            {config.traffic_quotas.map((q) => {
              const row = traffic.by_ssid.find((r) => r.ssid === q.ssid);
              const bars = [
                {
                  key: "month",
                  label: "本月",
                  used: row?.effective_month_bytes ?? 0,
                  others: row?.other_devices_bytes ?? 0,
                  limitGb: q.monthly_gb,
                },
                {
                  key: "day",
                  label: "今天",
                  used: row?.effective_day_bytes ?? 0,
                  others: row?.day_other_devices_bytes ?? 0,
                  limitGb: q.daily_gb,
                },
              ].filter((b) => b.limitGb > 0);

              if (bars.length === 0) {
                return (
                  <div key={q.ssid} className="flex items-center justify-between gap-3 text-sm">
                    <span className="truncate font-medium">{q.ssid}</span>
                    <span className="shrink-0 text-[11px] text-zinc-500 dark:text-zinc-400">
                      没设限额
                    </span>
                  </div>
                );
              }

              return (
                <div key={q.ssid} className="space-y-2">
                  <div className="truncate text-sm font-medium">{q.ssid}</div>
                  {bars.map((bar) => {
                    const ratio = bar.used / (bar.limitGb * 1e9);
                    const over = ratio >= 1;
                    const warn = ratio >= 0.8 && !over;
                    return (
                      <div key={bar.key} className="space-y-1.5">
                        <div className="flex items-center justify-between gap-3 text-xs">
                          <span className="text-zinc-500 dark:text-zinc-400">{bar.label}</span>
                          <span className="shrink-0 tabular-nums text-zinc-500 dark:text-zinc-400">
                            {bytes(bar.used)} / {bar.limitGb} GB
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
                          {bar.others > 0 && <span>· 其中其它设备 {bytes(bar.others)}</span>}
                          {over && <Badge tone="danger">已超额</Badge>}
                          {warn && <Badge tone="warning">快用完了</Badge>}
                        </div>
                      </div>
                    );
                  })}
                </div>
              );
            })}
          </div>
        </Card>
      )}

      {/* 路由器口径 */}
      <Card>
        <CardHeader
          title="路由器口径"
          description="本机只看得到自己这张网卡的流量；把路由器后台的读数抄进来，限额就按含其它设备的口径算"
        />
        <div className="space-y-4 px-5 pb-5">
          <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
            <div className="space-y-3 rounded-lg border border-zinc-200/70 p-4 dark:border-zinc-800">
              <div className="text-xs font-medium text-zinc-500 dark:text-zinc-400">本月读数</div>
              <Field label="网络名" hint="读数归属到这个网络，限额也按它算">
                <Input
                  value={routerSsid}
                  onChange={(e) => setRouterSsid(e.target.value)}
                  placeholder="例如 ZTE_U60Pro_5G"
                  className="w-56"
                />
              </Field>
              <Field label="路由器显示的本月已用" hint="十进制 GB，1 GB = 1000 MB">
                <NumberField value={routerGb} onChange={setRouterGb} unit="GB" min={0} step={0.1} />
              </Field>
              <div className="flex justify-end">
                <Button size="sm" onClick={saveRouter} loading={saving}>
                  <Router className="size-3.5" />
                  记录本月读数
                </Button>
              </div>
            </div>

            <div className="space-y-3 rounded-lg border border-zinc-200/70 p-4 dark:border-zinc-800">
              <div className="text-xs font-medium text-zinc-500 dark:text-zinc-400">
                今日读数 · {resetHint}
              </div>
              <Field label="网络名" hint="跟本月读数分开录，过了日界自动失效">
                <Input
                  value={daySsid}
                  onChange={(e) => setDaySsid(e.target.value)}
                  placeholder="例如 ZTE_U60Pro_5G"
                  className="w-56"
                />
              </Field>
              <Field label="路由器显示的今日已用" hint="十进制 GB，1 GB = 1000 MB">
                <NumberField value={dayGb} onChange={setDayGb} unit="GB" min={0} step={0.1} />
              </Field>
              <div className="flex justify-end">
                <Button size="sm" onClick={saveRouterDay} loading={savingDay}>
                  <Router className="size-3.5" />
                  记录今日读数
                </Button>
              </div>
            </div>
          </div>

          {routerRows.length > 0 && (
            <div className="space-y-1.5">
              <div className="text-xs font-medium text-zinc-500 dark:text-zinc-400">已录入的本月读数</div>
              <div className="divide-y divide-zinc-100 rounded-lg border border-zinc-200/70 dark:divide-zinc-800/70 dark:border-zinc-800">
                {routerRows.map((row) => {
                  const growth = row.router_growth_bytes ?? 0;
                  return (
                    <div key={row.ssid} className="flex items-center gap-4 px-4 py-3">
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-2">
                          <span className="truncate text-sm font-medium">{row.ssid}</span>
                          {row.ssid === current && <Badge tone="info">当前</Badge>}
                        </div>
                        <div className="mt-0.5 text-[11px] text-zinc-500 dark:text-zinc-400">
                          路由器 {bytes(row.router_bytes ?? 0)} · 记录于 {ago(row.router_set_at_ms)}
                          {growth > 0 ? ` · 之后本机新增 ${bytes(growth)}` : ""}
                        </div>
                      </div>
                      <div className="shrink-0 text-right">
                        <div className="text-sm font-semibold tabular-nums">
                          {bytes(row.effective_month_bytes)}
                        </div>
                        <div className="text-[10px] text-zinc-400">
                          其它设备 {bytes(row.other_devices_bytes)}
                        </div>
                      </div>
                      <Button
                        size="sm"
                        variant="ghost"
                        onClick={() => clearRouter(row.ssid)}
                        loading={clearing === row.ssid}
                        title="清掉这条读数，回到只看本机网卡"
                      >
                        <Trash2 className="size-3.5" />
                      </Button>
                    </div>
                  );
                })}
              </div>
            </div>
          )}

          {routerDayRows.length > 0 && (
            <div className="space-y-1.5">
              <div className="text-xs font-medium text-zinc-500 dark:text-zinc-400">已录入的今日读数</div>
              <div className="divide-y divide-zinc-100 rounded-lg border border-zinc-200/70 dark:divide-zinc-800/70 dark:border-zinc-800">
                {routerDayRows.map((row) => {
                  const growth = row.router_day_growth_bytes ?? 0;
                  return (
                    <div key={row.ssid} className="flex items-center gap-4 px-4 py-3">
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-2">
                          <span className="truncate text-sm font-medium">{row.ssid}</span>
                          {row.ssid === current && <Badge tone="info">当前</Badge>}
                        </div>
                        <div className="mt-0.5 text-[11px] text-zinc-500 dark:text-zinc-400">
                          路由器 {bytes(row.router_day_bytes ?? 0)} · 记录于 {ago(row.router_day_set_at_ms)}
                          {growth > 0 ? ` · 之后本机新增 ${bytes(growth)}` : ""}
                        </div>
                      </div>
                      <div className="shrink-0 text-right">
                        <div className="text-sm font-semibold tabular-nums">
                          {bytes(row.effective_day_bytes)}
                        </div>
                        <div className="text-[10px] text-zinc-400">
                          其它设备 {bytes(row.day_other_devices_bytes)}
                        </div>
                      </div>
                      <Button
                        size="sm"
                        variant="ghost"
                        onClick={() => clearRouterDay(row.ssid)}
                        loading={clearingDay === row.ssid}
                        title="清掉这条今日读数"
                      >
                        <Trash2 className="size-3.5" />
                      </Button>
                    </div>
                  );
                })}
              </div>
            </div>
          )}
        </div>
      </Card>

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
              const ratio = quota ? row.effective_month_bytes / (quota * 1e9) : null;
              const dayQuota = row.daily_quota_gb;
              const dayRatio = dayQuota ? row.effective_day_bytes / (dayQuota * 1e9) : null;
              return (
                <div key={row.ssid} className="flex items-center gap-4 px-5 py-3">
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-2">
                      <span className="truncate text-sm font-medium">{row.ssid}</span>
                      {row.ssid === current && <Badge tone="info">当前</Badge>}
                      {ratio !== null && ratio >= 1 && <Badge tone="danger">本月超额</Badge>}
                      {dayRatio !== null && dayRatio >= 1 && <Badge tone="danger">今日超额</Badge>}
                    </div>
                    <div className="mt-0.5 text-[11px] text-zinc-500 dark:text-zinc-400">
                      本机 {bytes(row.month_bytes)} · 今天 {bytes(row.day_bytes)} · 历史累计{" "}
                      {bytes(row.total_bytes)}
                      {quota ? ` · 月限额 ${quota} GB` : ""}
                      {dayQuota ? ` · 日限额 ${dayQuota} GB` : ""}
                    </div>
                  </div>
                  <div className="shrink-0 text-right">
                    <div className="text-sm font-semibold tabular-nums">
                      {bytes(row.effective_month_bytes)}
                    </div>
                    <div className="text-[10px] text-zinc-400">
                      {row.other_devices_bytes > 0
                        ? `本月 · 其它设备 ${bytes(row.other_devices_bytes)}`
                        : "本月"}
                    </div>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </Card>

      {/* 每日 */}
      <Card>
        <CardHeader title="最近 30 天" description={`每天所有网络的合计用量 · ${resetHint}`} />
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
              网卡只算这台电脑自己收发的那部分，不含同一台路由器下其它设备用的流量。
              要按整个路由器的额度管，就在「路由器口径」里抄一次后台读数：
              有效口径 = 路由器读数 + 本机从录入时刻起的新增量，限额判定和超额候选都按这个口径算。
              抄小了不会让用量低于本机实测。
            </p>
            <p>
              「今天」按日界时刻划界（{resetHint}），日界之前的流量算前一天。
              改了日界只影响之后的归属，已经记下的历史按原来的日期保留。
            </p>
            <p>
              容量一律按十进制显示：1 GB = 1000 MB，1 MB = 1000 KB，跟路由器和运营商后台的写法一致。
            </p>
            <p>不含系统开机之前的历史；换网期间落在两个网络之间的那几秒也算在切换后的网络上。</p>
          </div>
        </div>
      </Card>
    </div>
  );
}
