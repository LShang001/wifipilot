import { clsx, type ClassValue } from "clsx";
import { twMerge } from "tailwind-merge";

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs));
}

/** 毫秒时间戳 → 本地时间 HH:mm:ss */
export function clockTime(ms: number): string {
  return new Date(ms).toLocaleTimeString("zh-CN", {
    hour12: false,
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  });
}

/** 毫秒时间戳 → 相对现在多久 */
export function ago(ms: number | null | undefined): string {
  if (!ms) return "从未";
  const diff = Date.now() - ms;
  if (diff < 1000) return "刚刚";
  const s = Math.floor(diff / 1000);
  if (s < 60) return `${s} 秒前`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m} 分钟前`;
  const h = Math.floor(m / 60);
  if (h < 24) return `${h} 小时前`;
  return `${Math.floor(h / 24)} 天前`;
}

/** 毫秒时长 → 友好文本 */
export function duration(ms: number): string {
  if (ms < 1000) return `${Math.round(ms)} ms`;
  if (ms < 60_000) return `${(ms / 1000).toFixed(1)} 秒`;
  if (ms < 3_600_000) return `${Math.round(ms / 60_000)} 分钟`;
  return `${(ms / 3_600_000).toFixed(1)} 小时`;
}

/** kbps → 友好速率 */
export function rate(kbps: number): string {
  if (!kbps) return "—";
  if (kbps >= 1_000_000) return `${(kbps / 1_000_000).toFixed(1)} Gbps`;
  return `${Math.round(kbps / 1000)} Mbps`;
}

export function signalLabel(signal: number): string {
  if (signal >= 80) return "极强";
  if (signal >= 60) return "良好";
  if (signal >= 40) return "一般";
  if (signal > 0) return "较弱";
  return "未知";
}

/**
 * 字节数 → 友好文本。
 * 统一用十进制（1 GB = 1000 MB），跟路由器和运营商后台的写法一致，
 * 这样照着后台抄进来的读数显示出来是同一个数。
 */
export function bytes(n: number): string {
  if (!n) return "0 B";
  if (n < 1000) return `${n} B`;
  if (n < 1000 ** 2) return `${(n / 1000).toFixed(1)} KB`;
  if (n < 1000 ** 3) return `${(n / 1000 ** 2).toFixed(1)} MB`;
  return `${(n / 1000 ** 3).toFixed(2)} GB`;
}
