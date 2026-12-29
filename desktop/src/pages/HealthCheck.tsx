import { useEffect, useState } from "react";
import { Activity, HeartPulse, History, Play, Square, Wifi } from "lucide-react";
import { Badge, Button, Card, CardHeader, Input, Metric, Switch } from "@/components/ui";
import { advice, check, type Report } from "@/lib/health";
import { CheckDetails, delta, ms } from "@/components/CheckDetails";

const stages: Record<string, string> = { local: "正在检查无线、网关与隧道", web: "正在检查 DNS 和服务响应", load: "正在测量上下行与传输延迟" };
const stamp = (r: Report) => new Date(r.time_ms).toLocaleString("zh-CN", { hour12: false });
const quiet = "text-xs leading-relaxed text-zinc-500 dark:text-zinc-400";

interface Props {
  active: boolean;
  stage: string;
  setStage: (name: string) => void;
}

export default function HealthCheck({ active, stage, setStage }: Props) {
  const [history, setHistory] = useState<Report[] | null>(null);
  const [selected, setSelected] = useState(0);
  const [compare, setCompare] = useState(false);
  const [load, setLoad] = useState(false);
  const [remote, setRemote] = useState("");
  const [message, setMessage] = useState("");
  const [cancelling, setCancelling] = useState(false);
  const busy = !!stage;

  useEffect(() => {
    if (!active || history) return;
    let current = true;
    check.history().then((items) => {
      if (current) setHistory(items);
    }).catch((e) => {
      if (current) { setHistory([]); setMessage(String(e)); }
    });
    return () => { current = false; };
  }, [active, history]);

  async function run() {
    setMessage("");
    setStage("local");
    setLoad(false);
    setCompare(false);
    setRemote("");
    try {
      const { report, saved } = await check.run(compare, remote.trim(), load);
      setHistory((items) => [report, ...(items ?? [])].slice(0, 30));
      setSelected(0);
      if (!saved) setMessage("本次结果未能写入磁盘，仅在当前窗口保留。");
    } catch (e) {
      setMessage(String(e));
    } finally {
      setStage("");
      setCancelling(false);
    }
  }

  async function cancel() {
    setCancelling(true);
    try { await check.cancel(); } catch (e) { setMessage(String(e)); setCancelling(false); }
  }

  if (!active) return null;
  const report = history?.[selected];
  const previous = report?.ssid && !report.changed ? history?.slice(selected + 1).find((r) =>
    !r.changed && r.ssid === report.ssid && r.compare === report.compare && r.load_requested === report.load_requested,
  ) : undefined;

  return (
    <div className="space-y-5">
      <Card className="overflow-hidden">
        <div className="flex items-center justify-between gap-4 bg-gradient-to-r from-indigo-500/10 to-transparent px-5 py-4">
          <div className="flex items-center gap-3">
            <div className="rounded-xl bg-indigo-600 p-2.5 text-white"><HeartPulse className="size-5" /></div>
            <div role="status">
              <h2 className="text-base font-semibold">{busy ? stages[stage] : "快速体检"}</h2>
              <p className={quiet}>{busy ? "切换页面不会中断体检，取消后不保存本次结果。" : "检查无线、网关、系统解析和 6 个网站。结果只保存在本机，不触发切网。"}</p>
            </div>
          </div>
          {busy ? (
            <Button className="shrink-0" onClick={cancel} loading={cancelling}><Square className="size-3.5" />取消体检</Button>
          ) : (
            <Button className="shrink-0" variant="primary" disabled={!history} onClick={run}><Play className="size-4" />{load ? "开始体检和测速" : "开始体检"}</Button>
          )}
        </div>
        {busy ? <div className="h-1 animate-pulse bg-indigo-500" /> : (
          <div className="grid grid-cols-3 gap-6 px-5 py-4">
            <div>
              <div className="mb-1.5 flex items-center justify-between text-sm font-medium">代理对照<Switch label="代理对照" checked={compare} onChange={setCompare} /></div>
              <p className={quiet}>额外绕过应用代理访问相同站点，VPN 或 TUN 仍可能生效。</p>
            </div>
            <div>
              <div className="mb-1.5 flex items-center justify-between text-sm font-medium">限量测速<Switch label="限量测速" checked={load} onChange={setLoad} /></div>
              <p className={quiet}>Cloudflare 最多下载 32 MiB、上传 8 MiB，另计协议开销。可能影响通话。</p>
            </div>
            <label className="text-sm font-medium">远端设备 <span className={quiet}>· 可选</span>
              <Input className="mt-2" placeholder="私有 IPv4 地址" autoComplete="off" value={remote} maxLength={15} onChange={(e) => setRemote(e.target.value)} />
            </label>
          </div>
        )}
      </Card>
      {message && <p role="status" className="text-sm text-amber-700 dark:text-amber-300">{message}</p>}
      {report && history ? (
        <>
          <div className="flex items-center justify-between gap-3">
            <h2 className="flex items-center gap-2 text-sm font-semibold"><History className="size-4" />{selected ? "历史报告" : "最近报告"}</h2>
            <select aria-label="查看历史报告" className="focus-ring max-w-[70%] truncate rounded-lg border border-zinc-200 bg-white px-3 py-1.5 text-xs dark:border-zinc-700 dark:bg-zinc-900" value={selected} onChange={(e) => setSelected(Number(e.target.value))}>
              {history.map((r, i) => <option key={r.time_ms} value={i}>{stamp(r)} · {r.ssid || "未知网络"}{r.compare && " · 对照"}{r.load_requested && " · 测速"}</option>)}
            </select>
          </div>
          <Summary report={report} previous={previous} />
          <CheckDetails report={report} previous={previous} />
        </>
      ) : !busy && history && (
        <Card>
          <CardHeader title="首次体检" description="完成后可在这里回看最近 30 份报告，并自动对比同名 Wi-Fi 下的上次结果。" />
          <div className="grid grid-cols-2 gap-6 px-5 pb-5">
            <div><p className="mb-1 flex items-center gap-2 text-sm"><Wifi className="size-4 text-indigo-500" />无线与远程连接</p><p className={quiet}>查看信号、信道、断开记录、网关波动和活动的虚拟网卡。远端地址只用于本次探测，不写入报告。</p></div>
            <div><p className="mb-1 flex items-center gap-2 text-sm"><Activity className="size-4 text-indigo-500" />DNS 与开发服务</p><p className={quiet}>两轮解析，检查百度、GitHub、Hugging Face、PyPI、npm 和 OpenAI API 的响应。无需 API 密钥。</p></div>
          </div>
        </Card>
      )}
    </div>
  );
}

function Summary({ report, previous }: { report: Report; previous?: Report }) {
  const hints = advice(report);
  const { local, web } = report;
  const prev = previous?.local;
  const count = web?.services.filter((s) => s.current.status != null).length;
  return (
    <Card className="space-y-4 p-5">
      <div className="flex flex-wrap items-center gap-2">
        <Badge tone={hints.length ? "warning" : "success"}>{hints.length ? "需要留意" : "网关和网站均有响应"}</Badge>
        <span className={quiet}>{previous ? `对比同名网络及相同测速、代理选项 · ${stamp(previous)}` : "暂无同名网络、相同选项的更早记录"}</span>
      </div>
      <div className="grid grid-cols-4 gap-3">
        <Metric label="无线信号" value={local?.signal_pct == null ? "—" : `${local.signal_pct}%`} sub={delta(local?.signal_pct, prev?.signal_pct, " 个百分点")} />
        <Metric label="网关平均延迟" value={ms(local?.gateway?.avg_ms)} sub={delta(local?.gateway?.avg_ms, prev?.gateway?.avg_ms)} />
        <Metric label="首轮解析中位数" value={ms(web?.dns_rounds[0].median_ms)} sub={delta(web?.dns_rounds[0].median_ms, previous?.web?.dns_rounds[0].median_ms)} />
        <Metric label="默认路径响应" value={web ? `${count} / ${web.services.length}` : "—"} sub="含 4xx、5xx 响应" />
      </div>
      {hints.length > 0 && <ul className="hairline list-inside list-disc space-y-1 border-t pt-3 text-xs leading-relaxed text-amber-700 dark:text-amber-300">{hints.map((h) => <li key={h}>{h}</li>)}</ul>}
    </Card>
  );
}
