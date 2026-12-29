import { Badge, Card, CardHeader, Metric } from "@/components/ui";
import type { Latency, Ping, Probe, Reading, Report } from "@/lib/health";
import { bytes } from "@/lib/utils";

const quiet = "text-xs leading-relaxed text-zinc-500 dark:text-zinc-400";
const row = "hairline flex items-center justify-between gap-2 border-t py-2.5 text-xs tabular-nums";
const speed = (n: Reading | undefined) => n == null ? "—" : `${+n.toFixed(1)} Mbps`;
export const ms = (n: Reading | undefined) => n == null ? "—" : n > 0 && n < 0.1 ? "<0.1 ms" : `${+n.toFixed(1)} ms`;

export function delta(value: Reading | undefined, base: Reading | undefined, unit = " ms") {
  if (value == null || base == null) return null;
  const d = +(value - base).toFixed(1);
  return d === 0 ? "持平" : `${d > 0 ? "+" : ""}${d}${unit}`;
}

function PingRow({ title, ping }: { title: string; ping?: Ping | null }) {
  return (
    <div className="hairline space-y-2 border-t py-3">
      <div className="flex justify-between gap-3 text-xs"><strong>{title}</strong>
        <span>{ping ? `${ping.received}/${ping.sent} 响应 · ${ping.sent - ping.received} 未响应` : "无样本"}</span>
      </div>
      {ping && <div className="grid grid-cols-4 gap-2 text-xs tabular-nums">
        {([ ["平均", ping.avg_ms], ["P95", ping.p95_ms], ["最大", ping.max_ms], ["抖动", ping.jitter_ms] ] as const).map(([label, value]) =>
          <div key={label}><div className={quiet}>{label}</div>{ms(value)}</div>)}
      </div>}
    </div>
  );
}

function Response({ probe }: { probe: Probe | null }) {
  if (!probe) return <>—</>;
  const status = probe.status;
  const failures = { timeout: "超时", connect: "连接失败", request: "请求失败", client: "客户端异常" };
  return (
    <div className="flex items-center justify-end gap-2 whitespace-nowrap">
      {ms(probe.elapsed_ms)}
      <Badge tone={status == null ? "danger" : status >= 400 ? "warning" : "success"}>{status ?? failures[probe.error ?? "request"]}</Badge>
    </div>
  );
}

function latencyText(l: Latency) {
  const label = l.status === "failed" ? "未响应" : l.status === "insufficient" ? "样本不足" : ms(l.median_ms);
  return `${label} · ${l.samples} 次成功 / ${l.failures} 次失败`;
}

function TransferResults({ load, previous }: { load: NonNullable<Report["load"]>; previous?: Report }) {
  return (
    <Card>
      <CardHeader title="限量测速" description="Cloudflare 默认路径 · 延迟取小请求响应时间中位数，少于 3 次成功不做比较。短时传输可能未占满带宽。" />
      <div className="space-y-3 px-5 pb-4">
        <p className="text-sm">传输前　{latencyText(load.idle)}</p>
        <div className="hairline grid grid-cols-2 gap-6 border-t pt-3">
          {(["download", "upload"] as const).map((key) => {
            const t = load[key];
            const old = previous?.load?.[key];
            const diff = load.idle.status === "ok" && t.latency.status === "ok" && t.status === "ok" ? delta(t.latency.median_ms, load.idle.median_ms) : null;
            return (
              <div key={key} className="space-y-2">
                <Metric label={key === "download" ? "下载" : "上传"} value={speed(t.mbps)} sub={`${bytes(t.bytes)} · ${ms(t.elapsed_ms)} · ${t.status === "failed" ? "传输失败" : t.status === "insufficient" ? "超时，仅部分传输" : "传输完成"}`} />
                <p className="text-xs">传输中　{latencyText(t.latency)}</p>
                {diff && <p className={quiet}>相对传输前　{diff}</p>}
                {old?.status === "ok" && t.status === "ok" && <p className={quiet}>相对上次吞吐　{delta(t.mbps, old.mbps, " Mbps")}</p>}
              </div>
            );
          })}
        </div>
      </div>
    </Card>
  );
}

export function CheckDetails({ report, previous }: { report: Report; previous?: Report }) {
  const { local, web, load } = report;
  const route = local?.remote_route ? { wireguard: "WireGuard", oray: "蒲公英", other: "其他网卡" }[local.remote_route] : "路由未知";
  return (
    <>
      {load && <TransferResults load={load} previous={previous} />}
      <div className="grid items-start gap-4 lg:grid-cols-2">
        <Card>
          <CardHeader title="无线链路" description="协商速率不代表下载速度，同信道数量仅作参考。" />
          <div className="px-5 pb-4">
            <div className={row}><span>频段 / 信道</span><span>{local?.band ?? "—"} / {local?.channel ?? "—"}</span></div>
            <div className={row}><span>接收 / 发送</span><span>{speed(local?.rx_mbps)} / {speed(local?.tx_mbps)}</span></div>
            <div className={row}><span>其他同信道接入点</span>{local?.same_channel ?? "—"}</div>
            <div className={row}><span>24 小时断开次数（含主动断开）</span>{local?.disconnects_24h ?? "—"}</div>
            <PingRow title="无线网关" ping={local?.gateway} />
            <div className={row}><span>活动网卡</span><span>WireGuard　{local?.wireguard_active ?? "—"}　·　蒲公英　{local?.oray_active ?? "—"}</span></div>
            {report.remote_requested && <PingRow title={`远端 · ${route}`} ping={local?.remote} />}
            <p className={quiet}>抖动为相邻成功响应的延迟差绝对值均值。破折号表示未取得数据。</p>
          </div>
        </Card>
        <Card>
          <CardHeader title="系统 DNS" description="未清空缓存，两轮差异可能来自缓存预热。" />
          <div className="px-5 pb-4">
            {web?.dns_rounds.map((r, i) => <div key={i} className={row}><span>{i ? "重复" : "首轮"} · {ms(r.median_ms)}</span><span>{r.success} 成功 / {r.failed} 失败（含 {r.timeouts} 超时）</span></div>)}
            <h3 className="mb-1 mt-3 text-sm font-semibold">HTTPS 响应</h3>
            <p className={quiet}>计时到响应头。401、403 等表示服务有回应，未验证登录或业务功能。</p>
            {web && <table className="mt-2 w-full text-right text-xs tabular-nums">
              <thead className="text-zinc-500 dark:text-zinc-400"><tr><th className="py-2 text-left">站点</th><th>默认路径</th>{report.compare && <th>无应用代理</th>}</tr></thead>
              <tbody>{web.services.map((s) => <tr key={s.name} className="hairline border-t">
                <td className="py-2 text-left">{s.name}</td><td><Response probe={s.current} /></td>
                {report.compare && <td><Response probe={s.direct} /></td>}
              </tr>)}</tbody>
            </table>}
            <p className={quiet}>{web?.proxy_note ?? "无服务样本"}</p>
          </div>
        </Card>
      </div>
    </>
  );
}
