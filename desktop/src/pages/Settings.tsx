import { useEffect, useState } from "react";
import { enable, disable, isEnabled } from "@tauri-apps/plugin-autostart";
import {
  isPermissionGranted,
  requestPermission,
  sendNotification,
} from "@tauri-apps/plugin-notification";
import { Bell, Copy, Download, FolderOpen, Moon, Power, RefreshCw, Sun, Upload } from "lucide-react";

import {
  api,
  type ConfigFile,
  type Snapshot,
  type UpdateStatus,
  updatePhaseLabel,
} from "@/lib/api";
import { Badge, Button, Card, CardHeader, Field, SegmentedControl, Textarea } from "@/components/ui";

/** 把字节数写成 MB，给下载进度用。 */
function mb(bytes: number | null): string {
  return bytes === null ? "?" : `${(bytes / 1_000_000).toFixed(1)} MB`;
}

/** 更新状态一行说明。 */
function updateSummary(u: UpdateStatus): string {
  const checked = u.checked_at_ms
    ? new Date(u.checked_at_ms).toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit" })
    : "";
  switch (u.phase) {
    case "idle":
      // 上次检查时间能证明线程确实在跑，别让用户猜「它到底查没查」。
      return checked ? `上次检查 ${checked}；之后每六小时一次` : "启动一分半后自动检查，之后每六小时一次";
    case "checking":
      return "正在向 GitHub 查询…";
    case "up_to_date":
      return `已是最新（${checked} 检查过）`;
    case "available":
      return `发现 v${u.available_version}`;
    case "downloading":
      return `正在下载 v${u.available_version}：${mb(u.downloaded_bytes)} / ${mb(u.total_bytes)}`;
    case "installing":
      return `正在安装 v${u.available_version}，完成后自动重启`;
    case "failed":
      // 熔断打开时不要再写「三十分钟后重试」：那是错的，恢复要看熔断窗口。
      if (u.breaker_open) {
        return `${u.error ?? "未知错误"}；连续失败 ${u.consecutive_failures} 次，24 小时内不再自动尝试`;
      }
      return `${u.error ?? "未知错误"}；三十分钟后重试`;
    default:
      return "状态未知";
  }
}

interface Props {
  snapshot: Snapshot;
  onRefresh: () => void;
  theme: "dark" | "light";
  onTheme: (t: "dark" | "light") => void;
}

export default function SettingsPage({ snapshot, onRefresh, theme, onTheme }: Props) {
  const [autostart, setAutostart] = useState(false);
  const [notifyOk, setNotifyOk] = useState(false);
  const [importText, setImportText] = useState("");
  const [message, setMessage] = useState<{ tone: "ok" | "err"; text: string } | null>(null);
  // 开关与时间窗各自一个 pending：写盘期间禁用按钮，避免连点写乱配置。
  const [autoUpdatePending, setAutoUpdatePending] = useState(false);
  const [updateWindow, setUpdateWindow] = useState(snapshot.config.auto_update_window ?? "00:00-00:00");
  const [updateWindowPending, setUpdateWindowPending] = useState(false);
  const update = snapshot.update;
  // 这几个阶段里别再点按钮，线程正忙着。
  const updateBusy =
    update.phase === "checking" || update.phase === "downloading" || update.phase === "installing";

  useEffect(() => {
    isEnabled()
      .then(setAutostart)
      .catch(() => setAutostart(false));
    isPermissionGranted()
      .then(setNotifyOk)
      .catch(() => setNotifyOk(false));
  }, []);

  const toggleAutostart = async (on: boolean) => {
    try {
      if (on) await enable();
      else await disable();
      setAutostart(await isEnabled());
      setMessage({ tone: "ok", text: on ? "已设置开机自启" : "已取消开机自启" });
    } catch (e) {
      setMessage({ tone: "err", text: String(e) });
    }
  };

  /** 自动更新开关落在配置文件里，下次检查时生效。 */
  const toggleAutoUpdate = async (on: boolean) => {
    setAutoUpdatePending(true);
    try {
      await api.configSave({ ...snapshot.config, auto_update: on });
      setMessage({ tone: "ok", text: on ? "已开启自动更新" : "已关闭自动更新，发现新版本只提示" });
      onRefresh();
    } catch (e) {
      setMessage({ tone: "err", text: String(e) });
    } finally {
      setAutoUpdatePending(false);
    }
  };

  /** 自动安装时间窗：写在配置里，形如 01:00-05:00；00:00-00:00 表示不限。 */
  const saveUpdateWindow = async () => {
    const window = updateWindow.trim();
    if (!/^\d{1,2}:\d{2}-\d{1,2}:\d{2}$/.test(window)) {
      setMessage({ tone: "err", text: "时间段要写成 HH:MM-HH:MM，例如 01:00-05:00" });
      return;
    }
    setUpdateWindowPending(true);
    try {
      await api.configSave({ ...snapshot.config, auto_update_window: window });
      setMessage({ tone: "ok", text: `自动安装时间窗已设为 ${window}` });
      onRefresh();
    } catch (e) {
      setMessage({ tone: "err", text: String(e) });
    } finally {
      setUpdateWindowPending(false);
    }
  };

  /** 只查不装：结果由 update 事件推回来，这里只负责把「点不动」的原因说出来。 */
  const checkUpdate = async () => {
    try {
      await api.updateCheck();
      setMessage({ tone: "ok", text: "已开始检查更新，发现新版本会提示" });
    } catch (e) {
      setMessage({ tone: "err", text: String(e) });
    }
  };

  const installUpdate = async () => {
    try {
      await api.updateInstall();
      setMessage({ tone: "ok", text: "已开始下载并安装，装完会自动重启" });
    } catch (e) {
      setMessage({ tone: "err", text: String(e) });
    }
  };

  const testNotify = async () => {
    try {
      let granted = await isPermissionGranted();
      if (!granted) granted = (await requestPermission()) === "granted";
      setNotifyOk(granted);
      if (!granted) {
        setMessage({ tone: "err", text: "系统没有授予通知权限" });
        return;
      }
      await sendNotification({ title: "WiFiPilot", body: "通知通道正常" });
      setMessage({ tone: "ok", text: "已发送一条测试通知" });
    } catch (e) {
      setMessage({ tone: "err", text: String(e) });
    }
  };

  const copy = async (text: string, what: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setMessage({ tone: "ok", text: `${what}已复制到剪贴板` });
    } catch (e) {
      setMessage({ tone: "err", text: String(e) });
    }
  };

  const exportConfig = () => copy(JSON.stringify(snapshot.config, null, 2), "配置 JSON ");

  const importConfig = async () => {
    try {
      const parsed = JSON.parse(importText) as ConfigFile;
      await api.configSave(parsed);
      setMessage({ tone: "ok", text: "配置已导入并生效" });
      setImportText("");
      onRefresh();
    } catch (e) {
      setMessage({ tone: "err", text: `导入失败：${String(e)}` });
    }
  };

  return (
    <div className="space-y-5">
      {message && (
        <div>
          <Badge tone={message.tone === "ok" ? "success" : "danger"}>{message.text}</Badge>
        </div>
      )}

      <Card>
        <CardHeader title="启动与外观" description="开机自动运行、通知与主题" />
        <div className="divide-y divide-zinc-100 px-5 pb-2 dark:divide-zinc-800/70">
          <Field label="开机自动运行" hint="登录后自动启动并开始值守。">
            <Button
              size="sm"
              variant={autostart ? "secondary" : "primary"}
              onClick={() => toggleAutostart(!autostart)}
            >
              <Power className="size-3.5" />
              {autostart ? "已开启" : "开启"}
            </Button>
          </Field>
          <Field label="切换通知" hint="发生切换、验证失败与异常时弹出系统通知。">
            <Button size="sm" variant="secondary" onClick={testNotify}>
              <Bell className="size-3.5" />
              {notifyOk ? "发送测试通知" : "授权并测试"}
            </Button>
          </Field>
          <Field label="主题" hint="深色适合长时间挂着看，浅色适合白天。">
            <SegmentedControl
              value={theme}
              onChange={onTheme}
              options={[
                {
                  value: "dark",
                  label: (
                    <span className="flex items-center gap-1">
                      <Moon className="size-3" />
                      深色
                    </span>
                  ),
                },
                {
                  value: "light",
                  label: (
                    <span className="flex items-center gap-1">
                      <Sun className="size-3" />
                      浅色
                    </span>
                  ),
                },
              ]}
            />
          </Field>
        </div>
      </Card>

      <Card>
        <CardHeader title="软件更新" description="只从本项目的 GitHub Release 拉签名包，签名不对不装" />
        <div className="divide-y divide-zinc-100 px-5 pb-2 dark:divide-zinc-800/70">
          <Field label="自动更新" hint="发现新版本就下载、验签、覆盖安装，装完自动重启。关掉后只提示，等你手动点。">
            <Button
              size="sm"
              variant={snapshot.config.auto_update ? "secondary" : "primary"}
              onClick={() => toggleAutoUpdate(!snapshot.config.auto_update)}
              disabled={autoUpdatePending}
            >
              <RefreshCw className="size-3.5" />
              {snapshot.config.auto_update ? "已开启" : "开启"}
            </Button>
          </Field>
          <Field
            label="自动安装时间窗"
            hint="默认 00:00-00:00 不限：发现新版本就下载安装，装完自动重启。想只在不用电脑时装，填 01:00-05:00 之类；窗外只提示一次。切网或验证进行中会自动推迟，连续失败会熔断 24 小时。"
          >
            <div className="flex gap-2">
              <input
                value={updateWindow}
                onChange={(e) => setUpdateWindow(e.target.value)}
                placeholder="00:00-00:00"
                className="w-28 rounded-md border border-zinc-200 bg-white px-2 py-1 text-xs text-zinc-700 outline-none focus:border-zinc-400 dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-200"
              />
              <Button size="sm" variant="secondary" onClick={saveUpdateWindow} disabled={updateWindowPending}>
                保存
              </Button>
            </div>
          </Field>
          <Field
            label={`当前版本 v${update.current_version}`}
            hint={`${updatePhaseLabel[update.phase]}：${updateSummary(update)}`}
          >
            <div className="flex gap-2">
              {update.phase === "available" && (
                <Button size="sm" variant="primary" onClick={installUpdate} disabled={updateBusy}>
                  <Download className="size-3.5" />
                  更新到 v{update.available_version}
                </Button>
              )}
              <Button size="sm" variant="secondary" onClick={checkUpdate} disabled={updateBusy}>
                <RefreshCw className={`size-3.5 ${update.phase === "checking" ? "animate-spin" : ""}`} />
                检查更新
              </Button>
            </div>
          </Field>
          {update.phase === "available" && update.notes && (
            <div className="py-3 text-xs leading-relaxed whitespace-pre-wrap text-zinc-500 dark:text-zinc-400">
              {update.notes}
            </div>
          )}
        </div>
      </Card>

      <Card>
        <CardHeader title="文件位置" description="配置与日志都在本机，不上传任何数据" />
        <div className="space-y-3 px-5 pb-5">
          <div className="flex items-center justify-between gap-4 rounded-lg border border-zinc-200/70 px-3 py-2.5 dark:border-zinc-800/70">
            <div className="min-w-0">
              <div className="flex items-center gap-1.5 text-xs font-medium">
                <FolderOpen className="size-3.5 text-zinc-400" />
                配置文件
              </div>
              <div className="mt-0.5 truncate font-mono text-xs text-zinc-500 dark:text-zinc-400">
                {snapshot.config_path}
              </div>
            </div>
            <Button size="sm" variant="ghost" onClick={() => copy(snapshot.config_path, "配置路径")}>
              <Copy className="size-3.5" />
            </Button>
          </div>

          <div className="flex items-center justify-between gap-4 rounded-lg border border-zinc-200/70 px-3 py-2.5 dark:border-zinc-800/70">
            <div className="min-w-0">
              <div className="flex items-center gap-1.5 text-xs font-medium">
                <FolderOpen className="size-3.5 text-zinc-400" />
                日志文件
              </div>
              <div className="mt-0.5 truncate font-mono text-xs text-zinc-500 dark:text-zinc-400">
                {snapshot.log_path ?? "未启用"}
              </div>
            </div>
            {snapshot.log_path && (
              <Button size="sm" variant="ghost" onClick={() => copy(snapshot.log_path!, "日志路径")}>
                <Copy className="size-3.5" />
              </Button>
            )}
          </div>
        </div>
      </Card>

      <Card>
        <CardHeader
          title="配置导入导出"
          description="导出的是完整配置 JSON，可以贴到另一台机器导入"
          action={
            <Button size="sm" variant="secondary" onClick={exportConfig}>
              <Download className="size-3.5" />
              复制当前配置
            </Button>
          }
        />
        <div className="space-y-3 px-5 pb-5">
          <Textarea
            rows={6}
            value={importText}
            onChange={(e) => setImportText(e.target.value)}
            placeholder="把导出的配置 JSON 贴在这里"
            className="font-mono text-xs"
          />
          <Button size="sm" variant="primary" onClick={importConfig} disabled={!importText.trim()}>
            <Upload className="size-3.5" />
            导入并生效
          </Button>
        </div>
      </Card>

      <Card className="p-5">
        <div className="text-xs leading-relaxed text-zinc-500 dark:text-zinc-400">
          WiFiPilot 只在本机运行：不联网遥测、不读取或传输 WiFi 密码，设置界面也不监听任何端口。
          唯一的外部请求是查本项目的 GitHub Release 有没有新版本，更新包带签名，验不过不装。
          切换网络用的是系统已保存的配置。
        </div>
      </Card>
    </div>
  );
}
