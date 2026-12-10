import { useMemo, useState } from "react";
import { Search } from "lucide-react";

import { eventKindLabel, healthLabel, triggerLabel, type PolicyEvent, type Snapshot } from "@/lib/api";
import { clockTime, cn } from "@/lib/utils";
import {
  Badge,
  Card,
  EmptyState,
  HealthDot,
  Input,
  SectionTitle,
  healthTone,
} from "@/components/ui";

interface Props {
  snapshot: Snapshot;
}

const filters = [
  { id: "all", label: "全部" },
  { id: "switch", label: "切换" },
  { id: "verified", label: "验证通过" },
  { id: "verify", label: "验证失败" },
  { id: "failback", label: "回切" },
  { id: "revert", label: "回退" },
  { id: "suspend", label: "暂停" },
  { id: "radio", label: "射频" },
  { id: "status", label: "状态" },
  { id: "error", label: "错误" },
];

export default function Events({ snapshot }: Props) {
  const [filter, setFilter] = useState("all");
  const [query, setQuery] = useState("");

  const events = useMemo(() => {
    const q = query.trim().toLowerCase();
    return snapshot.events
      .filter((e) => (filter === "all" ? true : e.kind === filter))
      .filter((e) =>
        q
          ? e.message.toLowerCase().includes(q) ||
            e.ssid.toLowerCase().includes(q) ||
            e.target.toLowerCase().includes(q)
          : true,
      )
      .slice()
      .reverse();
  }, [snapshot.events, filter, query]);

  const grouped = useMemo(() => {
    const out: { day: string; items: PolicyEvent[] }[] = [];
    for (const e of events) {
      const day = new Date(e.time_ms).toLocaleDateString("zh-CN", {
        month: "long",
        day: "numeric",
        weekday: "short",
      });
      const last = out[out.length - 1];
      if (last && last.day === day) last.items.push(e);
      else out.push({ day, items: [e] });
    }
    return out;
  }, [events]);

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <SectionTitle hint={`${events.length} 条记录`}>事件时间线</SectionTitle>
        <div className="relative w-64">
          <Search className="pointer-events-none absolute top-1/2 left-3 size-3.5 -translate-y-1/2 text-zinc-400" />
          <Input
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="搜索网络或消息"
            className="pl-8"
          />
        </div>
      </div>

      <div className="flex flex-wrap gap-1.5">
        {filters.map((f) => (
          <button
            key={f.id}
            onClick={() => setFilter(f.id)}
            className={cn(
              "focus-ring rounded-full px-3 py-1 text-xs font-medium transition-colors",
              filter === f.id
                ? "bg-zinc-900 text-white dark:bg-zinc-100 dark:text-zinc-900"
                : "bg-zinc-100 text-zinc-600 hover:bg-zinc-200/70 dark:bg-zinc-800/70 dark:text-zinc-300 dark:hover:bg-zinc-800",
            )}
          >
            {f.label}
          </button>
        ))}
      </div>

      {grouped.length === 0 ? (
        <Card>
          <EmptyState
            title="没有匹配的事件"
            description="策略引擎每次切换、验证与异常都会在这里留下记录。"
          />
        </Card>
      ) : (
        <div className="space-y-5">
          {grouped.map((g) => (
            <div key={g.day}>
              <div className="mb-2 text-xs font-medium text-zinc-500 dark:text-zinc-400">{g.day}</div>
              <Card className="divide-y divide-zinc-100 dark:divide-zinc-800/70">
                {g.items.map((e, i) => (
                  <div key={`${e.time_ms}-${i}`} className="flex items-start gap-3 px-4 py-3">
                    <div className="mt-1">
                      <HealthDot health={e.health} />
                    </div>
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-sm font-medium">
                          {eventKindLabel[e.kind] ?? e.kind}
                        </span>
                        {e.trigger && e.trigger !== "none" && (
                          <Badge tone="warning">{triggerLabel[e.trigger] ?? e.trigger}</Badge>
                        )}
                        {e.ssid && (
                          <span className="text-xs text-zinc-500 dark:text-zinc-400">{e.ssid}</span>
                        )}
                        {e.target && (
                          <span className="text-xs text-zinc-500 dark:text-zinc-400">→ {e.target}</span>
                        )}
                      </div>
                      <p className="mt-0.5 text-xs leading-relaxed text-zinc-600 dark:text-zinc-300">
                        {e.message}
                      </p>
                    </div>
                    <div className="shrink-0 text-right">
                      <div className="text-xs tabular-nums text-zinc-500 dark:text-zinc-400">
                        {clockTime(e.time_ms)}
                      </div>
                      <Badge tone={healthTone[e.health]} className="mt-1">
                        {healthLabel[e.health]}
                      </Badge>
                    </div>
                  </div>
                ))}
              </Card>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
