import { useEffect, useState } from "react";
import { ArrowDown, ArrowUp } from "lucide-react";
import { CartesianGrid, Line, LineChart, ResponsiveContainer, Tooltip, XAxis, YAxis } from "recharts";
import type { Snapshot, SpeedSample } from "@/lib/api";
import { bytes, clockTime, cn } from "@/lib/utils";
import { Card, CardHeader, EmptyState } from "@/components/ui";

const directions = [
  { key: "download_bps", label: "下载", color: "#6366f1", Icon: ArrowDown },
  { key: "upload_bps", label: "上传", color: "#0d9488", Icon: ArrowUp },
] as const;

function speed(value: number) {
  return `${bytes(Math.round(value))}/s`;
}

function summarize(samples: SpeedSample[], start: number) {
  const points = samples.filter((point) => point.at_ms > start);
  const stats = directions.map((direction) => {
    let total = 0;
    let duration = 0;
    let peak = 0;
    for (const point of points) {
      const weight = Math.min(point.elapsed_ms, point.at_ms - start);
      total += point[direction.key] * weight;
      duration += weight;
      peak = Math.max(peak, point[direction.key]);
    }
    return { ...direction, average: duration ? total / duration : 0, peak };
  });
  return { points, stats };
}

export default function SpeedHistory({ snapshot }: { snapshot: Snapshot }) {
  const [minutes, setMinutes] = useState(15);
  const [clock, setClock] = useState(Date.now);
  useEffect(() => {
    const timer = window.setInterval(() => setClock(Date.now()), 10_000);
    return () => window.clearInterval(timer);
  }, []);
  const { traffic, connection, daemon } = snapshot;
  const ssid = connection.ssid;
  const samples = ssid && ssid === traffic.speed_ssid ? traffic.speeds : [];
  const now = Math.max(clock, samples.at(-1)?.at_ms ?? 0);
  const start = now - minutes * 60_000;
  const { points, stats } = summarize(samples, start);
  const latest = points.at(-1);
  const series = points.flatMap((point, index) => {
    const from = Math.max(start, point.at_ms - point.elapsed_ms);
    const previous = points[index - 1];
    if (previous && previous.at_ms === from) return [point];
    const segment = [{ ...point, at_ms: from }, point];
    return previous ? [{ at_ms: from, download_bps: null, upload_bps: null }, ...segment] : segment;
  });

  return (
    <Card>
      <CardHeader
        title="最近网速"
        description={latest ? `${ssid} · 本机收发 · 最近采样 ${clockTime(latest.at_ms)}${daemon.running ? "" : " · 已暂停"}` : "本机 Wi-Fi 收发速率"}
        action={
          <div className="flex shrink-0 gap-1 rounded-lg bg-zinc-100 p-1 dark:bg-zinc-800" role="group" aria-label="网速统计时段">
            {[5, 15, 60].map((range) => (
              <button
                key={range}
                type="button"
                aria-pressed={minutes === range}
                onClick={() => setMinutes(range)}
                className={cn("focus-ring rounded-md px-2.5 py-1 text-xs tabular-nums", minutes === range
                  ? "bg-white font-medium text-zinc-900 shadow-sm dark:bg-zinc-700 dark:text-white"
                  : "text-zinc-500 hover:text-zinc-900 dark:text-zinc-400 dark:hover:text-white")}
              >{range} 分钟</button>
            ))}
          </div>
        }
      />
      {!latest ? (
        <EmptyState title={!ssid ? "Wi-Fi 未连接" : !daemon.running ? "采样已暂停" : samples.length ? "所选时段暂无网速数据" : "等待当前网络的两次有效采样"} />
      ) : (
        <div className="px-5 pb-4">
          <div className="mb-4 grid grid-cols-2 gap-5">
            {stats.map(({ key, Icon, color, label, average, peak }) => (
              <div key={key} className="space-y-1 tabular-nums">
                <div className="flex items-center gap-2">
                  <span className="inline-flex items-center gap-1 text-xs font-medium" style={{ color }}><Icon className="size-4" />{label}</span>
                  <span className="text-lg font-semibold">{speed(latest[key])}</span>
                </div>
                <div className="flex flex-wrap gap-x-4 text-xs text-zinc-500 dark:text-zinc-400">
                  <span>均速 {speed(average)}</span><span>峰值 {speed(peak)}</span>
                </div>
              </div>
            ))}
          </div>
          <div className="h-40 text-xs text-zinc-500 dark:text-zinc-400">
            <ResponsiveContainer width="100%" height="100%">
              <LineChart data={series} margin={{ top: 6, right: 26, bottom: 0, left: 0 }}>
                <CartesianGrid vertical={false} stroke="currentColor" strokeOpacity={0.16} strokeDasharray="3 3" />
                <XAxis type="number" dataKey="at_ms" domain={[start, now]} ticks={[0, 1, 2, 3, 4].map((step) => start + step * (now - start) / 4)} tickFormatter={clockTime} tickLine={false} axisLine={false} />
                <YAxis width={86} tickFormatter={speed} tickLine={false} axisLine={false} domain={[0, (max: number) => Math.max(1, max)]} />
                <Tooltip labelFormatter={(time) => clockTime(Number(time))} formatter={(value) => speed(Number(value))} contentStyle={{ background: "#18181b", border: 0, borderRadius: 8, color: "white" }} />
                {directions.map(({ key, label, color }) => (
                  <Line key={key} type="stepBefore" dataKey={key} name={label} stroke={color} strokeWidth={2} dot={false} isAnimationActive={false} />
                ))}
              </LineChart>
            </ResponsiveContainer>
          </div>
        </div>
      )}
    </Card>
  );
}
