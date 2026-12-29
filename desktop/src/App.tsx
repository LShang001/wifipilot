import { useCallback, useEffect, useMemo, useState } from "react";
import {
  Activity,
  HeartPulse,
  Gauge,
  History,
  LayoutDashboard,
  Moon,
  Pause,
  Play,
  Radar,
  RefreshCw,
  Settings,
  SlidersHorizontal,
  Sun,
  Wifi,
} from "lucide-react";

import { api, healthLabel, type Health, type PolicyEvent, type Snapshot, type UpdateStatus } from "@/lib/api";
import { cn } from "@/lib/utils";
import { useStream } from "@/hooks/useStream";
import { Badge, Button, HealthDot, IconButton, Switch, healthTone } from "@/components/ui";

import Dashboard from "@/pages/Dashboard";
import HealthCheck from "@/pages/HealthCheck";
import Networks from "@/pages/Networks";
import Events from "@/pages/Events";
import Policy from "@/pages/Policy";
import Traffic from "@/pages/Traffic";
import Probes from "@/pages/Probes";
import SettingsPage from "@/pages/Settings";

type Page = "dashboard" | "networks" | "traffic" | "health" | "events" | "policy" | "probes" | "settings";

const nav: { id: Page; label: string; icon: typeof LayoutDashboard }[] = [
  { id: "dashboard", label: "概览", icon: LayoutDashboard },
  { id: "networks", label: "网络", icon: Wifi },
  { id: "traffic", label: "流量", icon: Gauge },
  { id: "health", label: "网络体检", icon: HeartPulse },
  { id: "events", label: "事件", icon: History },
  { id: "policy", label: "策略", icon: SlidersHorizontal },
  { id: "probes", label: "探测", icon: Radar },
  { id: "settings", label: "设置", icon: Settings },
];

const pageTitle: Record<Page, { title: string; hint: string }> = {
  dashboard: { title: "概览", hint: "当前连接、实时健康与最近决策" },
  networks: { title: "网络", hint: "附近网络、候选打分与手动切换" },
  traffic: { title: "流量", hint: "本月用了多少、限额还剩多少" },
  health: { title: "网络体检", hint: "手动检查连接质量，对比历次结果" },
  events: { title: "事件", hint: "策略引擎的每一次动作" },
  policy: { title: "策略", hint: "什么时候判定该换网、换到哪个" },
  probes: { title: "探测", hint: "连通性怎么判、每个端点当前表现" },
  settings: { title: "设置", hint: "启动、通知、主题与配置文件" },
};

export default function App() {
  const [page, setPage] = useState<Page>("dashboard");
  const [snapshot, setSnapshot] = useState<Snapshot | null>(null);
  const [theme, setTheme] = useState<"dark" | "light">(() => {
    try {
      return localStorage.getItem("wifipilot-theme") === "light" ? "light" : "dark";
    } catch {
      return "dark";
    }
  });
  const [busy, setBusy] = useState(false);
  const [stage, setStage] = useState("");
  const [preview, setPreview] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    document.documentElement.classList.toggle("dark", theme === "dark");
    try {
      localStorage.setItem("wifipilot-theme", theme);
    } catch {
      // 隐私模式下写不进去就算了，主题仍然在本次会话内生效。
    }
  }, [theme]);

  const refresh = useCallback(async () => {
    try {
      const s = await api.snapshot();
      setSnapshot(s);
      setError(null);
    } catch (e) {
      setError(String(e));
    }
  }, []);

  useEffect(() => {
    refresh();
  }, [refresh]);

  useStream(
    ({ event, data }) => {
      if (event === "tick") {
        // 快照只读内存，不会触发扫描，tick 后整体刷新一次最省事。
        refresh();
      } else if (event === "health_stage") {
        setStage((current) => current ? String(data) : "");
      } else if (event === "policy_event") {
        const e = data as PolicyEvent;
        setSnapshot((prev) => {
          if (!prev) return prev;
          const events = [...prev.events, e].slice(-500);
          return { ...prev, events };
        });
      } else if (event === "update") {
        // 更新线程每变一次状态就推一份完整的 UpdateStatus，直接替换即可。
        const update = data as UpdateStatus;
        setSnapshot((prev) => (prev ? { ...prev, update } : prev));
      }
    },
    // 事件流订阅失败时用它兜底。
    refresh,
  );

  const health: Health = snapshot?.daemon.last_decision?.sample?.health ?? "unknown";
  const daemon = snapshot?.daemon;
  const current = snapshot?.connection.ssid || "未连接";

  const evaluateNow = async () => {
    setPreview(null);
    setBusy(true);
    try {
      const { decision } = await api.evaluate(false);
      setPreview(decision.reason);
      setError(null);
    } catch (e) {
      setError(String(e));
    } finally {
      setBusy(false);
    }
  };

  const toggleDaemon = async (running: boolean) => {
    try {
      await api.setDaemon({ running });
      await refresh();
    } catch (e) {
      setError(String(e));
    }
  };

  const toggleDryRun = async (dry: boolean) => {
    try {
      await api.setDaemon({ dry_run: dry });
      await refresh();
    } catch (e) {
      setError(String(e));
    }
  };

  const body = useMemo(() => {
    if (!snapshot) {
      return (
        <div className="flex h-full items-center justify-center">
          <div className="flex items-center gap-2 text-sm text-zinc-500 dark:text-zinc-400">
            <RefreshCw className="size-4 animate-spin" />
            正在读取状态…
          </div>
        </div>
      );
    }
    switch (page) {
      case "dashboard":
        return <Dashboard snapshot={snapshot} onRefresh={refresh} />;
      case "health":
        return null;
      case "networks":
        return <Networks snapshot={snapshot} onRefresh={refresh} />;
      case "traffic":
        return <Traffic snapshot={snapshot} onRefresh={refresh} />;
      case "events":
        return <Events snapshot={snapshot} />;
      case "policy":
        return <Policy snapshot={snapshot} onRefresh={refresh} />;
      case "probes":
        return <Probes snapshot={snapshot} />;
      case "settings":
        return <SettingsPage snapshot={snapshot} onRefresh={refresh} theme={theme} onTheme={setTheme} />;
    }
  }, [page, snapshot, refresh, theme]);

  return (
    <div className="flex h-full overflow-hidden bg-zinc-50 dark:bg-zinc-950">
      {/* 侧边栏 */}
      <aside className="flex w-56 shrink-0 flex-col border-r border-zinc-200/80 bg-white/70 backdrop-blur-xl dark:border-zinc-800/80 dark:bg-zinc-900/40">
        <div className="flex h-14 items-center gap-2.5 px-4">
          <div className="flex size-7 items-center justify-center rounded-lg bg-gradient-to-br from-indigo-500 to-violet-600 text-white shadow-sm">
            <Wifi className="size-4" />
          </div>
          <div className="min-w-0">
            <div className="truncate text-sm font-semibold tracking-tight">WiFiPilot</div>
          </div>
        </div>

        <nav className="min-h-0 flex-1 space-y-0.5 overflow-y-auto px-2.5 py-2">
          {nav.map((item) => {
            const Icon = item.icon;
            const active = page === item.id;
            return (
              <button
                key={item.id}
                onClick={() => setPage(item.id)}
                className={cn(
                  "focus-ring flex w-full items-center gap-2.5 rounded-lg px-2.5 py-2 text-sm transition-colors",
                  active
                    ? "bg-zinc-100 font-medium text-zinc-900 dark:bg-zinc-800/80 dark:text-zinc-100"
                    : "text-zinc-500 hover:bg-zinc-100/70 hover:text-zinc-800 dark:text-zinc-400 dark:hover:bg-zinc-800/50 dark:hover:text-zinc-200",
                )}
              >
                <Icon className={cn("size-4", active && "text-indigo-600 dark:text-indigo-400")} />
                {item.label}
                {item.id === "health" && stage && <RefreshCw className="ml-auto size-3.5 animate-spin" />}
              </button>
            );
          })}
        </nav>

        {/* 守护状态卡 */}
        <div className="m-2.5 rounded-xl border border-zinc-200/80 bg-white p-3 dark:border-zinc-800/80 dark:bg-zinc-900/70">
          <div className="flex items-center justify-between">
            <div className="flex items-center gap-2">
              <HealthDot health={daemon?.running ? health : "unknown"} pulse={daemon?.running} />
              <span className="text-xs font-medium">
                {daemon?.running ? (daemon.dry_run ? "演练中" : "自动值守") : "已暂停"}
              </span>
            </div>
            <Switch
              checked={daemon?.running ?? false}
              onChange={toggleDaemon}
              label="自动值守开关"
            />
          </div>
          <div className="mt-2.5 flex items-center justify-between border-t border-zinc-100 pt-2.5 dark:border-zinc-800/80">
            <span className="text-[11px] text-zinc-500 dark:text-zinc-400">只报告不切换</span>
            <Switch
              checked={daemon?.dry_run ?? false}
              onChange={toggleDryRun}
              disabled={!daemon?.running}
              label="演练模式"
            />
          </div>
        </div>
      </aside>

      {/* 主区 */}
      <div className="flex min-w-0 flex-1 flex-col">
        <header className="flex h-14 shrink-0 items-center justify-between gap-4 border-b border-zinc-200/80 px-6 dark:border-zinc-800/80">
          <div className="min-w-0">
            <div className="flex items-baseline gap-2">
              <h1 className="text-sm font-semibold tracking-tight">{pageTitle[page].title}</h1>
              <span className="hidden truncate text-xs text-zinc-500 sm:inline dark:text-zinc-400">
                {pageTitle[page].hint}
              </span>
            </div>
          </div>

          <div className="flex shrink-0 items-center gap-2">
            <div className="flex items-center gap-2 rounded-full border border-zinc-200/80 bg-white px-2.5 py-1 dark:border-zinc-800/80 dark:bg-zinc-900/70">
              <HealthDot health={health} />
              <span className="max-w-36 truncate text-xs font-medium">{current}</span>
              <Badge tone={healthTone[health]}>{healthLabel[health]}</Badge>
            </div>

            <Button size="sm" variant="secondary" onClick={evaluateNow} loading={busy}>
              <Activity className="size-3.5" />
              立即评估
            </Button>

            <IconButton
              label={daemon?.running ? "暂停值守" : "恢复值守"}
              onClick={() => toggleDaemon(!daemon?.running)}
            >
              {daemon?.running ? <Pause className="size-4" /> : <Play className="size-4" />}
            </IconButton>

            <IconButton
              label={theme === "dark" ? "切到浅色" : "切到深色"}
              onClick={() => setTheme(theme === "dark" ? "light" : "dark")}
            >
              {theme === "dark" ? <Sun className="size-4" /> : <Moon className="size-4" />}
            </IconButton>
          </div>
        </header>

        {error && (
          <div className="border-b border-rose-200 bg-rose-50 px-6 py-2 text-xs text-rose-700 dark:border-rose-900/60 dark:bg-rose-950/40 dark:text-rose-300">
            {error}
          </div>
        )}

        {preview && (
          <div role="status" className="flex items-center justify-between gap-4 border-b border-zinc-200 px-6 py-2 text-xs dark:border-zinc-800">
            <span>手动评估 · {preview}</span>
            <button type="button" className="shrink-0 text-zinc-500 hover:underline dark:text-zinc-400" onClick={() => setPreview(null)}>
              关闭
            </button>
          </div>
        )}

        <main className="min-h-0 flex-1 overflow-y-auto">
          <div className="mx-auto max-w-6xl px-6 py-6">
            {body}
            {/* 切到其他页面时仍能接收结果，也保留取消入口。 */}
            {snapshot && <HealthCheck active={page === "health"} stage={stage} setStage={setStage} />}
          </div>
        </main>
      </div>
    </div>
  );
}
