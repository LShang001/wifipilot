import { useEffect, useState } from "react";
import { enable, disable, isEnabled } from "@tauri-apps/plugin-autostart";
import {
  isPermissionGranted,
  requestPermission,
  sendNotification,
} from "@tauri-apps/plugin-notification";
import { Bell, Copy, Download, FolderOpen, Moon, Power, Sun, Upload } from "lucide-react";

import { api, type ConfigFile, type Snapshot } from "@/lib/api";
import { Badge, Button, Card, CardHeader, Field, SegmentedControl, Textarea } from "@/components/ui";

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

  const testNotify = async () => {
    try {
      let granted = await isPermissionGranted();
      if (!granted) granted = (await requestPermission()) === "granted";
      setNotifyOk(granted);
      if (!granted) {
        setMessage({ tone: "err", text: "系统没有授予通知权限" });
        return;
      }
      sendNotification({ title: "WiFiPilot", body: "通知通道正常" });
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
          WiFiPilot 只在本机运行：不联网遥测、不自动更新、不读取或传输 WiFi 密码，
          设置界面也不监听任何端口。切换网络用的是系统已保存的配置。
        </div>
      </Card>
    </div>
  );
}
