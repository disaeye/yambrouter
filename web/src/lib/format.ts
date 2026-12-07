/**
 * 全站显示格式化。所有金额、数量、时间都从这里输出，避免同一数值在不同页面
 * 使用不同精度或单位。
 */

export function formatTokens(n: number): string {
  if (!Number.isFinite(n)) return "—";
  if (n >= 1_000_000_000) return `${(n / 1_000_000_000).toFixed(2)}B`;
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(2)}M`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}K`;
  return String(Math.round(n));
}

export function formatMoney(v: number, currency = "USD"): string {
  const symbol = currency === "CNY" ? "¥" : currency === "USD" ? "$" : "";
  const abs = Math.abs(v);
  const digits = abs === 0 ? 2 : abs < 0.01 ? 6 : abs < 1 ? 4 : 2;
  return `${symbol}${v.toFixed(digits)}${symbol ? "" : ` ${currency}`}`;
}

export function formatNumber(n: number): string {
  return n.toLocaleString("zh-CN");
}

export function formatPercent(value: number, digits = 1): string {
  return `${value.toFixed(digits)}%`;
}

/** 比例输入为 0..1 或 0..100 都可，超过 1 视为百分数。 */
export function formatRate(value: number, digits = 1): string {
  const percent = value <= 1 ? value * 100 : value;
  return formatPercent(percent, digits);
}

export function formatDuration(ms: number): string {
  if (!Number.isFinite(ms) || ms < 0) return "—";
  if (ms >= 60_000) return `${(ms / 60_000).toFixed(2)}min`;
  if (ms >= 1000) return `${(ms / 1000).toFixed(2)}s`;
  return `${Math.round(ms)}ms`;
}

export function formatDateTime(value?: string | number | Date | null): string {
  if (!value) return "—";
  const date = value instanceof Date ? value : new Date(value);
  if (Number.isNaN(date.getTime())) return "—";
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(
    date.getHours(),
  )}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`;
}

export function formatTime(value?: string | number | Date | null): string {
  if (!value) return "—";
  const date = value instanceof Date ? value : new Date(value);
  if (Number.isNaN(date.getTime())) return "—";
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`;
}

export function formatAgo(value?: string | number | Date | null, now = Date.now()): string {
  if (!value) return "—";
  const date = value instanceof Date ? value : new Date(value);
  const diff = Math.max(0, now - date.getTime());
  if (Number.isNaN(diff)) return "—";
  if (diff < 45_000) return "刚刚";
  if (diff < 3_600_000) return `${Math.floor(diff / 60_000)} 分钟前`;
  if (diff < 86_400_000) return `${Math.floor(diff / 3_600_000)} 小时前`;
  return `${Math.floor(diff / 86_400_000)} 天前`;
}

export function formatRemaining(deadline?: string | null, now = Date.now()): string {
  if (!deadline) return "—";
  const target = new Date(deadline).getTime();
  if (Number.isNaN(target)) return "—";
  const diff = target - now;
  if (diff <= 0) return "已到期";
  const seconds = Math.floor(diff / 1000);
  if (seconds < 60) return `${seconds} 秒后`;
  if (seconds < 3600) return `${Math.floor(seconds / 60)} 分钟后`;
  if (seconds < 86_400) return `${Math.floor(seconds / 3600)} 小时后`;
  return `${Math.floor(seconds / 86_400)} 天后`;
}

/** 把时间格式化为本地短时刻。 */
export function formatDeadline(value?: string | null): string {
  if (!value) return "—";
  const parsed = new Date(value);
  if (Number.isNaN(parsed.getTime())) return "—";
  return parsed.toLocaleTimeString("zh-CN", {
    hour12: false,
    hour: "2-digit",
    minute: "2-digit",
  });
}

export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  const index = Math.min(units.length - 1, Math.floor(Math.log(bytes) / Math.log(1024)));
  return `${(bytes / Math.pow(1024, index)).toFixed(index === 0 ? 0 : 1)} ${units[index]}`;
}

/** 把秒数格式化成 1m / 5m / 1h / 1d。 */
export function formatWindow(seconds?: number): string {
  if (!seconds || seconds <= 0) return "不限";
  if (seconds % 86_400 === 0) return `${seconds / 86_400}d`;
  if (seconds % 3600 === 0) return `${seconds / 3600}h`;
  if (seconds % 60 === 0) return `${seconds / 60}m`;
  return `${seconds}s`;
}

/** 时间范围选择器使用的秒数。 */
export const TIME_RANGES = [
  { id: "1h", label: "最近 1 小时", seconds: 3600 },
  { id: "6h", label: "最近 6 小时", seconds: 21_600 },
  { id: "24h", label: "最近 24 小时", seconds: 86_400 },
  { id: "7d", label: "最近 7 天", seconds: 604_800 },
  { id: "30d", label: "最近 30 天", seconds: 2_592_000 },
] as const;

export type TimeRangeId = (typeof TIME_RANGES)[number]["id"];

export function isTimeRangeId(value: string | null): value is TimeRangeId {
  return TIME_RANGES.some((range) => range.id === value);
}

export function rangeStart(id: TimeRangeId, now = Date.now()): Date {
  const range = TIME_RANGES.find((item) => item.id === id) ?? TIME_RANGES[2];
  return new Date(now - range.seconds * 1000);
}

/** 供原生 datetime-local 输入使用的本地时间串。 */
export function toLocalInputValue(value?: string | number | Date | null): string {
  if (!value) return "";
  const date = value instanceof Date ? value : new Date(value);
  if (Number.isNaN(date.getTime())) return "";
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(
    date.getHours(),
  )}:${pad(date.getMinutes())}`;
}

export function truncateMiddle(value: string, head = 10, tail = 6): string {
  if (value.length <= head + tail + 1) return value;
  return `${value.slice(0, head)}…${value.slice(-tail)}`;
}
