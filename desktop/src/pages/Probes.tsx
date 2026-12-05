import { useEffect, useMemo, useState } from "react";
import { CheckCircle2, Play, Save, ShieldCheck, XCircle } from "lucide-react";

import {
  api,
  reasonLabel,
  type ConfigFile,
  type Endpoint,
  type EndpointResult,
  type Snapshot,
} from "@/lib/api";
import { Badge, Button, Card, CardHeader, EmptyState, SectionTitle, Textarea } from "@/components/ui";

interface Props {
  snapshot: Snapshot;
}

function formatEndpoints(eps: Endpoint[]): string {
  return eps
    .map((e) => {
      let line = e.url;
      if (e.status || e.body) line += ` | ${e.status}`;
      if (e.body) line += ` | ${e.body}`;
      return line;
    })
    .join("\n");
}

function parseEndpoints(text: string): { ok: true; value: Endpoint[] } | { ok: false; error: string } {
  const out: Endpoint[] = [];
  const lines = text.split("\n");
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i].trim();
    if (!line) continue;
    const parts = line.split("|").map((s) => s.trim());
    if (!parts[0]) return { ok: false, error: `第 ${i + 1} 行缺少地址` };
    const ep: Endpoint = { url: parts[0], status: 0, body: "" };
    if (parts[1]) {
      const st = Number(parts[1]);
      if (!Number.isInteger(st) || st < 0) {
        return { ok: false, error: `第 ${i + 1} 行的状态码需要是非负整数，0 表示接受任意 2xx` };
      }
      ep.status = st;
    }
    if (parts[2]) ep.body = parts[2];
    out.push(ep);
  }
  return { ok: true, value: out };
}

export default function Probes({ snapshot }: Props) {
  const [text, setText] = useState(() => formatEndpoints(snapshot.config.probes));
  const [results, setResults] = useState<EndpointResult[] | null>(null);
  const [testing, setTesting] = useState(false);
  const [saving, setSaving] = useState(false);
  const [message, setMessage] = useState<{ tone: "ok" | "err"; text: string } | null>(null);

  // 快照每 10 秒刷新一次，probes 数组每次都是新引用；只在内容真的变了时才覆盖
  // 文本框，否则正在编辑的未保存内容会被冲掉。
  const probesKey = useMemo(() => JSON.stringify(snapshot.config.probes), [snapshot.config.probes]);
  useEffect(() => {
    setText(formatEndpoints(JSON.parse(probesKey) as Endpoint[]));
  }, [probesKey]);

  const dirty = text !== formatEndpoints(snapshot.config.probes);

  const runTest = async () => {
    setTesting(true);
    setMessage(null);
    try {
      const r = await api.probeEndpoints();
      setResults(r.endpoints);
    } catch (e) {
      setMessage({ tone: "err", text: String(e) });
    } finally {
      setTesting(false);
    }
  };

  const save = async () => {
    const parsed = parseEndpoints(text);
    if (!parsed.ok) {
      setMessage({ tone: "err", text: parsed.error });
      return;
    }
    setSaving(true);
    setMessage(null);
    try {
      const next: ConfigFile = { ...snapshot.config, probes: parsed.value };
      await api.configSave(next);
      setMessage({ tone: "ok", text: "端点已保存并立即生效" });
    } catch (e) {
      setMessage({ tone: "err", text: String(e) });
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="space-y-5">
      <SectionTitle hint={`单次超时 ${snapshot.config.probe_timeout_sec} 秒，超过 ${snapshot.config.slow_latency_ms} 毫秒判为慢`}>
        连通性探测
      </SectionTitle>

      <Card className="p-5">
        <div className="flex items-start gap-3">
          <ShieldCheck className="mt-0.5 size-5 shrink-0 text-indigo-500" />
          <div className="space-y-1.5 text-xs leading-relaxed text-zinc-600 dark:text-zinc-300">
            <p className="font-medium text-zinc-900 dark:text-zinc-100">为什么不用 ping 判断有没有网</p>
            <p>
              ping 通不代表能上网：需要登录认证的公共 WiFi 会放行 ICMP，却把 HTTP 全部劫持到登录页。
              所以每个端点都要校验状态码与正文，只有完全对上才算有网。
            </p>
            <p>
              探测还绑定 WiFi 网卡的源地址（当前{" "}
              <span className="font-mono">{snapshot.source_ip || "未绑定"}</span>），
              避免 VPN 或 TUN 网卡替 WiFi 回答；同时禁用代理与重定向。
            </p>
            <p>
              稳定时只并行探测前 2 个端点，任一通过即判定有网；它们全失败才补测其余端点，
              结论与全量探测一致。
            </p>
          </div>
        </div>
      </Card>

      <Card>
        <CardHeader
          title="探测端点"
          description="每行一个：地址 | 状态码 | 必须出现的正文。状态码与正文可省略，状态码填 0 表示接受任意 2xx。"
          action={
            <div className="flex items-center gap-2">
              <Button size="sm" variant="secondary" onClick={runTest} loading={testing}>
                <Play className="size-3.5" />
                测试全部
              </Button>
              <Button size="sm" variant="primary" onClick={save} loading={saving} disabled={!dirty}>
                <Save className="size-3.5" />
                保存
              </Button>
            </div>
          }
        />
        <div className="px-5 pb-5">
          <Textarea
            rows={8}
            value={text}
            onChange={(e) => setText(e.target.value)}
            spellCheck={false}
            className="font-mono text-xs"
          />
          {message && (
            <div className="mt-2">
              <Badge tone={message.tone === "ok" ? "success" : "danger"}>{message.text}</Badge>
            </div>
          )}
        </div>
      </Card>

      <Card>
        <CardHeader title="测试结果" description="逐个端点的状态码、耗时与失败原因" />
        {!results ? (
          <EmptyState
            title="还没有测试"
            description="点「测试全部」跑一次逐端点探测，结果会列在这里。"
          />
        ) : (
          <div className="divide-y divide-zinc-100 dark:divide-zinc-800/70">
            {results.map((r) => (
              <div key={r.url} className="flex items-center gap-3 px-5 py-3">
                {r.ok ? (
                  <CheckCircle2 className="size-4 shrink-0 text-emerald-500" />
                ) : (
                  <XCircle className="size-4 shrink-0 text-rose-500" />
                )}
                <div className="min-w-0 flex-1">
                  <div className="truncate font-mono text-xs">{r.url}</div>
                  <div className="mt-0.5 flex flex-wrap items-center gap-2 text-[11px] text-zinc-500 dark:text-zinc-400">
                    {r.status > 0 && <span>状态码 {r.status}</span>}
                    <span>{reasonLabel[r.reason] ?? r.reason}</span>
                    {r.portal && <Badge tone="warning">被劫持</Badge>}
                  </div>
                </div>
                <div className="shrink-0 text-right">
                  <div className="text-sm font-semibold tabular-nums">
                    {r.ok ? `${r.latency_ms} ms` : "—"}
                  </div>
                  <div className="text-[10px] text-zinc-400">{r.ok ? "通过" : "失败"}</div>
                </div>
              </div>
            ))}
          </div>
        )}
      </Card>
    </div>
  );
}
