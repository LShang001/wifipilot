import { useEffect, useMemo, useState } from "react";
import { Plus, RotateCcw, Save, Trash2 } from "lucide-react";

import { api, type ConfigFile, type NetworkPolicy, type NetworkQuota, type Snapshot } from "@/lib/api";
import {
  Badge,
  Button,
  Card,
  CardHeader,
  Field,
  Input,
  NumberField,
  SectionTitle,
  Switch,
  Textarea,
} from "@/components/ui";

interface Props {
  snapshot: Snapshot;
  onRefresh: () => void;
}

export default function Policy({ snapshot, onRefresh }: Props) {
  const [draft, setDraft] = useState<ConfigFile>(snapshot.config);
  const [saving, setSaving] = useState(false);
  // 恢复默认会覆盖托管网络、流量限额、探测端点、热点与计费关键字、日界时刻等
  // 全部自定义项，先让用户确认一次。
  const [confirmReset, setConfirmReset] = useState(false);
  const [message, setMessage] = useState<{ tone: "ok" | "err"; text: string } | null>(null);

  // 外部改了配置（命令行、编辑器）时同步过来。快照每 10 秒刷新一次且每次都是新对象，
  // 所以只在配置内容真的变了时才覆盖草稿，否则正在编辑的未保存修改会被冲掉。
  const configKey = useMemo(() => JSON.stringify(snapshot.config), [snapshot.config]);
  useEffect(() => {
    setDraft(JSON.parse(configKey) as ConfigFile);
  }, [configKey]);

  const dirty = useMemo(
    () => JSON.stringify(draft) !== JSON.stringify(snapshot.config),
    [draft, snapshot.config],
  );

  const set = <K extends keyof ConfigFile>(key: K, value: ConfigFile[K]) =>
    setDraft((d) => ({ ...d, [key]: value }));

  const save = async () => {
    setSaving(true);
    setMessage(null);
    try {
      await api.configSave(draft);
      setMessage({ tone: "ok", text: "已保存并立即生效" });
      onRefresh();
    } catch (e) {
      setMessage({ tone: "err", text: String(e) });
    } finally {
      setSaving(false);
    }
  };

  const reset = async () => {
    setSaving(true);
    setMessage(null);
    try {
      await api.configReset();
      setMessage({ tone: "ok", text: "已恢复默认配置" });
      onRefresh();
    } catch (e) {
      setMessage({ tone: "err", text: String(e) });
    } finally {
      setSaving(false);
    }
  };

  const addNetwork = () =>
    set("networks", [...draft.networks, { ssid: "", priority: draft.networks.length, enabled: true }]);

  const updateNetwork = (i: number, patch: Partial<NetworkPolicy>) => {
    const next = draft.networks.map((n, idx) => (idx === i ? { ...n, ...patch } : n));
    set("networks", next);
  };

  const removeNetwork = (i: number) =>
    set("networks", draft.networks.filter((_, idx) => idx !== i));

  const addQuota = () =>
    set("traffic_quotas", [...draft.traffic_quotas, { ssid: "", monthly_gb: 10, daily_gb: 0 }]);

  const updateQuota = (i: number, patch: Partial<NetworkQuota>) => {
    const next = draft.traffic_quotas.map((q, idx) => (idx === i ? { ...q, ...patch } : q));
    set("traffic_quotas", next);
  };

  const removeQuota = (i: number) =>
    set("traffic_quotas", draft.traffic_quotas.filter((_, idx) => idx !== i));

  return (
    <div className="space-y-5">
      <div className="sticky top-0 z-10 -mx-6 flex items-center justify-between gap-4 border-b border-zinc-200/80 bg-zinc-50/90 px-6 py-3 backdrop-blur dark:border-zinc-800/80 dark:bg-zinc-950/90">
        <div className="flex items-center gap-3">
          <SectionTitle hint="改完点保存，策略与探测器立即生效">策略参数</SectionTitle>
          {dirty && <Badge tone="warning">有未保存的修改</Badge>}
          {message && (message.tone === "err" || !dirty) && (
            <Badge tone={message.tone === "ok" ? "success" : "danger"}>{message.text}</Badge>
          )}
        </div>
        <div className="flex items-center gap-2">
          <Button size="sm" variant="ghost" onClick={() => setConfirmReset(true)} disabled={saving}>
            <RotateCcw className="size-3.5" />
            恢复默认
          </Button>
          <Button size="sm" variant="primary" onClick={save} loading={saving} disabled={!dirty}>
            <Save className="size-3.5" />
            保存
          </Button>
        </div>
      </div>

      {confirmReset && (
        <div className="rounded-lg border border-amber-200 bg-amber-50 px-4 py-3 text-xs text-amber-800 dark:border-amber-500/30 dark:bg-amber-500/10 dark:text-amber-200">
          <div className="mb-2">
            恢复默认会覆盖托管网络列表、流量限额、探测端点、热点与计费关键字、日界时刻等全部自定义项，并立即生效。
          </div>
          <div className="flex gap-2">
            <Button
              size="sm"
              variant="danger"
              loading={saving}
              onClick={() => {
                setConfirmReset(false);
                void reset();
              }}
            >
              确认恢复默认
            </Button>
            <Button size="sm" variant="secondary" onClick={() => setConfirmReset(false)}>
              取消
            </Button>
          </div>
        </div>
      )}

      {/* 触发判定 */}
      <Card>
        <CardHeader title="触发判定" description="什么情况下认为该换网了" />
        <div className="divide-y divide-zinc-100 px-5 pb-2 dark:divide-zinc-800/70">
          <Field
            label="连续硬失败阈值"
            hint="当前网络连续多少次探测判定为断网就强制切换。硬失败不受冷却限制。"
          >
            <NumberField value={draft.hard_fail_threshold} onChange={(v) => set("hard_fail_threshold", v)} min={1} unit="次" />
          </Field>
          <Field
            label="间歇性故障阈值"
            hint="最近窗口里累计多少次失败算间歇性故障，即使没有连续失败。"
          >
            <NumberField value={draft.intermittent_threshold} onChange={(v) => set("intermittent_threshold", v)} min={1} unit="次" />
          </Field>
          <Field label="统计窗口" hint="间歇性故障只看最近这么多次评估。">
            <NumberField value={draft.intermittent_window} onChange={(v) => set("intermittent_window", v)} min={1} unit="次" />
          </Field>
          <Field label="慢判定阈值" hint="探测成功但耗时超过它，记为降级。">
            <NumberField value={draft.slow_latency_ms} onChange={(v) => set("slow_latency_ms", v)} min={100} step={100} unit="毫秒" />
          </Field>
          <Field label="持续慢多久触发" hint="降级状态要连续保持这么久才切换。">
            <NumberField value={draft.slow_window_sec} onChange={(v) => set("slow_window_sec", v)} min={1} unit="秒" />
          </Field>
        </div>
      </Card>

      {/* 节奏 */}
      <Card>
        <CardHeader title="评估节奏与冷却" description="多久评估一次、两次切换之间至少隔多久" />
        <div className="divide-y divide-zinc-100 px-5 pb-2 dark:divide-zinc-800/70">
          <Field label="评估间隔" hint="启动时的基础间隔。关闭自适应后按此间隔评估。">
            <NumberField value={draft.check_interval_sec} onChange={(v) => set("check_interval_sec", v)} min={1} unit="秒" />
          </Field>
          <Field
            label="自适应评估"
            hint="连续 3 次健康后，间隔延长到至少 30 秒。疑似断网时，复查间隔缩短到最多 3 秒。"
          >
            <Switch checked={draft.adaptive_interval} onChange={(v) => set("adaptive_interval", v)} label="自适应评估" />
          </Field>
          <Field label="两次切换最小间隔" hint="所有自动切换请求都受此限制，包括重试和回切失败后的退回。">
            <NumberField value={draft.min_switch_gap_sec} onChange={(v) => set("min_switch_gap_sec", v)} min={0} unit="秒" />
          </Field>
          <Field label="软触发冷却" hint="间歇性故障、持续慢与回切还要再等这么久；硬失败不受它限制。">
            <NumberField value={draft.cooldown_sec} onChange={(v) => set("cooldown_sec", v)} min={0} unit="秒" />
          </Field>
          <Field label="切换后验证时限" hint="切过去后等关联与首次判定最多这么久，超时算失败。">
            <NumberField value={draft.verify_timeout_sec} onChange={(v) => set("verify_timeout_sec", v)} min={1} unit="秒" />
          </Field>
          <Field label="退避基数" hint="验证失败的网络先退避这么久不再尝试。">
            <NumberField value={draft.backoff_base_sec} onChange={(v) => set("backoff_base_sec", v)} min={1} unit="秒" />
          </Field>
          <Field label="退避上限" hint="连续失败时退避时间翻倍增长，但不超过这个值。">
            <NumberField value={draft.backoff_max_sec} onChange={(v) => set("backoff_max_sec", v)} min={1} unit="秒" />
          </Field>
        </div>
      </Card>

      {/* 回切与候选过滤 */}
      <Card>
        <CardHeader title="回切与候选过滤" description="首选网络恢复后是否回去，以及哪些网络不参与" />
        <div className="divide-y divide-zinc-100 px-5 pb-2 dark:divide-zinc-800/70">
          <Field label="自动回切首选网络" hint="首选网络重新可用且当前网络稳定一段时间后切回去；切过去没网会退回并退避。">
            <Switch checked={draft.failback} onChange={(v) => set("failback", v)} label="自动回切" />
          </Field>
          <Field label="回切前需稳定" hint="当前网络至少健康这么久才尝试回切。">
            <NumberField value={draft.failback_stable_sec} onChange={(v) => set("failback_stable_sec", v)} min={0} unit="秒" />
          </Field>
          <Field label="排除手机热点" hint="名称命中关键字的网络不作为候选。">
            <Switch checked={draft.exclude_hotspot} onChange={(v) => set("exclude_hotspot", v)} label="排除手机热点" />
          </Field>
          <Field label="排除计费网络" hint="名称命中计费名单的网络不作为候选。">
            <Switch checked={draft.exclude_metered} onChange={(v) => set("exclude_metered", v)} label="排除计费网络" />
          </Field>
          <Field label="断线自动恢复" hint="完全没有关联任何网络时，自动连回一个已保存的网络。">
            <Switch
              checked={draft.recover_disconnected}
              onChange={(enabled) => setDraft((current) => ({
                ...current,
                recover_disconnected: enabled,
                auto_enable_radio: enabled && current.auto_enable_radio,
              }))}
              label="断线自动恢复"
            />
          </Field>
          <Field label="自动打开 Wi-Fi" hint="默认保持关闭。启用后，即使手动关掉 Wi-Fi，断线恢复也会尝试重新打开。">
            <Switch
              checked={draft.recover_disconnected && draft.auto_enable_radio}
              disabled={!draft.recover_disconnected}
              onChange={(enabled) => set("auto_enable_radio", enabled)}
              label="自动打开 Wi-Fi"
            />
          </Field>
        </div>
      </Card>

      {/* 托管网络 */}
      <Card>
        <CardHeader
          title="托管网络"
          description="留空表示所有已保存网络都是候选；填了之后只有列表里的网络参与，优先级数值越小越优先"
          action={
            <Button size="sm" variant="secondary" onClick={addNetwork}>
              <Plus className="size-3.5" />
              添加
            </Button>
          }
        />
        <div className="px-5 pb-5">
          {draft.networks.length === 0 ? (
            <div className="rounded-lg border border-dashed border-zinc-200 px-4 py-6 text-center text-xs text-zinc-500 dark:border-zinc-800 dark:text-zinc-400">
              当前不限制候选，所有已保存的网络都参与打分。
            </div>
          ) : (
            <div className="space-y-2">
              <div className="grid grid-cols-[1fr_96px_72px_36px] gap-3 px-1 text-[11px] font-medium tracking-wide text-zinc-500 uppercase dark:text-zinc-400">
                <span>网络名称</span>
                <span>优先级</span>
                <span>启用</span>
                <span />
              </div>
              {draft.networks.map((n, i) => (
                <div key={i} className="grid grid-cols-[1fr_96px_72px_36px] items-center gap-3">
                  <Input
                    value={n.ssid}
                    placeholder="SSID"
                    onChange={(e) => updateNetwork(i, { ssid: e.target.value })}
                  />
                  <Input
                    type="number"
                    min={0}
                    value={n.priority}
                    onChange={(e) => updateNetwork(i, { priority: Number(e.target.value) || 0 })}
                    className="text-right tabular-nums"
                  />
                  <div className="flex justify-center">
                    <Switch
                      checked={n.enabled}
                      onChange={(v) => updateNetwork(i, { enabled: v })}
                      label={`启用 ${n.ssid}`}
                    />
                  </div>
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={() => removeNetwork(i)}
                    aria-label="删除"
                  >
                    <Trash2 className="size-4 text-zinc-400" />
                  </Button>
                </div>
              ))}
            </div>
          )}
        </div>
      </Card>

      {/* 流量限额 */}
      <Card>
        <CardHeader
          title="流量限额"
          description="给有限额的设备（随身 WiFi、流量卡）设上限。达到 80% 与 100% 各提醒一次；已超额的网络不会被自动选为候选。写 0 表示不限。"
          action={
            <Button size="sm" variant="secondary" onClick={addQuota}>
              <Plus className="size-3.5" />
              添加
            </Button>
          }
        />
        <div className="space-y-4 px-5 pb-5">
          <Field label="日限额每天清零的时刻" hint="写成 HH:MM，按本机时间算。运营商或设备的日租不一定从零点起算。">
            <Input
              value={draft.daily_reset_time}
              placeholder="00:00"
              onChange={(e) => set("daily_reset_time", e.target.value)}
              className="w-28"
            />
          </Field>
          {draft.traffic_quotas.length === 0 ? (
            <div className="rounded-lg border border-dashed border-zinc-200 px-4 py-6 text-center text-xs text-zinc-500 dark:border-zinc-800 dark:text-zinc-400">
              没有设限额，流量只统计不提醒。
            </div>
          ) : (
            <div className="space-y-2">
              <div className="grid grid-cols-[1fr_120px_120px_36px] gap-3 px-1 text-[11px] font-medium tracking-wide text-zinc-500 uppercase dark:text-zinc-400">
                <span>网络名称</span>
                <span>每月限额（GB）</span>
                <span>每天限额（GB）</span>
                <span />
              </div>
              {draft.traffic_quotas.map((q, i) => (
                <div key={i} className="grid grid-cols-[1fr_120px_120px_36px] items-center gap-3">
                  <Input
                    value={q.ssid}
                    placeholder="SSID"
                    onChange={(e) => updateQuota(i, { ssid: e.target.value })}
                  />
                  <Input
                    type="number"
                    min={0}
                    step={0.5}
                    value={q.monthly_gb}
                    onChange={(e) => updateQuota(i, { monthly_gb: Number(e.target.value) || 0 })}
                    className="text-right tabular-nums"
                  />
                  <Input
                    type="number"
                    min={0}
                    step={0.1}
                    value={q.daily_gb}
                    onChange={(e) => updateQuota(i, { daily_gb: Number(e.target.value) || 0 })}
                    className="text-right tabular-nums"
                  />
                  <Button size="sm" variant="ghost" onClick={() => removeQuota(i)} aria-label="删除">
                    <Trash2 className="size-4 text-zinc-400" />
                  </Button>
                </div>
              ))}
            </div>
          )}
        </div>
      </Card>

      {/* 关键字名单 */}
      <div className="grid gap-4 lg:grid-cols-2">
        <Card>
          <CardHeader title="手机热点关键字" description="每行一个，名称里包含任意一个就判为热点" />
          <div className="px-5 pb-5">
            <Textarea
              rows={6}
              value={draft.hotspot_patterns.join("\n")}
              onChange={(e) =>
                set(
                  "hotspot_patterns",
                  e.target.value
                    .split("\n")
                    .map((s) => s.trim())
                    .filter(Boolean),
                )
              }
            />
          </div>
        </Card>

        <Card>
          <CardHeader title="计费网络名单" description="每行一个关键字，命中的网络不作为候选" />
          <div className="px-5 pb-5">
            <Textarea
              rows={6}
              placeholder="例如：CMCC、ChinaNet"
              value={draft.metered.join("\n")}
              onChange={(e) =>
                set(
                  "metered",
                  e.target.value
                    .split("\n")
                    .map((s) => s.trim())
                    .filter(Boolean),
                )
              }
            />
          </div>
        </Card>
      </div>

      {/* 无线网卡 */}
      <Card>
        <CardHeader title="无线网卡" description="按网卡描述做不区分大小写的子串匹配，留空取第一个无线网卡" />
        <div className="px-5 pb-5">
          <Input
            value={draft.interface}
            placeholder="例如 Intel、Realtek"
            onChange={(e) => set("interface", e.target.value)}
          />
          <p className="mt-2 text-xs text-zinc-500 dark:text-zinc-400">
            修改这一项需要重启应用才会生效。
          </p>
        </div>
      </Card>
    </div>
  );
}
