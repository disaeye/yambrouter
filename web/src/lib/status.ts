import type {
  AccountState,
  GenerationTask,
  Provider,
  ProviderHealthRecord,
} from "../types";

export type Tone = "ok" | "warn" | "danger" | "info" | "brand" | "neutral";

export interface StatusDescriptor {
  label: string;
  tone: Tone;
  description?: string;
}

const PROVIDER_STATUS: Record<string, StatusDescriptor> = {
  active: { label: "启用", tone: "ok", description: "参与调度" },
  disabled: { label: "停用", tone: "neutral", description: "不参与调度" },
  circuit_broken: {
    label: "熔断",
    tone: "danger",
    description: "连续失败后被隔离",
  },
};

export function providerStatus(status?: Provider["status"]): StatusDescriptor {
  if (!status) return { label: "未知", tone: "neutral" };
  return PROVIDER_STATUS[status] ?? { label: status, tone: "neutral" };
}

const HEALTH_STATE: Record<string, StatusDescriptor> = {
  healthy: { label: "健康", tone: "ok" },
  degraded: { label: "降级", tone: "warn", description: "部分探测失败" },
  unhealthy: { label: "不健康", tone: "danger" },
  unknown: { label: "未探测", tone: "neutral" },
};

export function healthState(state?: ProviderHealthRecord["state"]): StatusDescriptor {
  if (!state) return { label: "未探测", tone: "neutral" };
  return HEALTH_STATE[state] ?? { label: state, tone: "neutral" };
}

const CIRCUIT_STATE: Record<string, StatusDescriptor> = {
  closed: { label: "闭合正常", tone: "ok" },
  half_open: { label: "半开试探", tone: "warn" },
  open: { label: "熔断开路", tone: "danger" },
};

export function circuitState(state?: string): StatusDescriptor {
  if (!state) return { label: "无记录", tone: "neutral" };
  return CIRCUIT_STATE[state] ?? { label: state, tone: "neutral" };
}

const ACCOUNT_STATE: Record<string, StatusDescriptor> = {
  ready: { label: "可用", tone: "ok" },
  cooldown: { label: "冷却中", tone: "warn" },
  disabled: { label: "已停用", tone: "neutral" },
  error: { label: "异常", tone: "danger" },
  unknown: { label: "未知", tone: "neutral" },
};

export function accountState(state?: AccountState): StatusDescriptor {
  if (!state) return { label: "未知", tone: "neutral" };
  return ACCOUNT_STATE[state] ?? { label: state, tone: "neutral" };
}

const TASK_STATE: Record<GenerationTask["state"], StatusDescriptor> = {
  submitted: { label: "已提交", tone: "info" },
  running: { label: "运行中", tone: "info" },
  succeeded: { label: "已完成", tone: "ok" },
  failed: { label: "失败", tone: "danger" },
  expired: { label: "已过期", tone: "warn", description: "已停止跟踪" },
  cancelled: { label: "已取消", tone: "neutral" },
};

export function taskState(state: GenerationTask["state"]): StatusDescriptor {
  return TASK_STATE[state] ?? { label: state, tone: "neutral" };
}

export function httpStatus(status?: number, failed?: boolean): StatusDescriptor {
  if (failed || (status !== undefined && status >= 500)) {
    return { label: status ? String(status) : "失败", tone: "danger" };
  }
  if (status === undefined) return { label: "未知", tone: "neutral" };
  if (status >= 400) return { label: String(status), tone: "warn" };
  if (status >= 200 && status < 300) return { label: String(status), tone: "ok" };
  return { label: String(status), tone: "neutral" };
}

export function pricingState(known: boolean): StatusDescriptor {
  return known
    ? { label: "已计价", tone: "ok" }
    : { label: "未定价", tone: "warn", description: "金额未计入合计" };
}

/** Tailwind 类名映射集中在这里，避免每个页面各自拼颜色。 */
export const TONE_CLASS: Record<Tone, { text: string; chip: string; dot: string; bar: string }> = {
  ok: {
    text: "text-ok",
    chip: "border-ok/30 bg-ok/10 text-ok",
    dot: "bg-ok",
    bar: "bg-ok",
  },
  warn: {
    text: "text-warn",
    chip: "border-warn/30 bg-warn/10 text-warn",
    dot: "bg-warn",
    bar: "bg-warn",
  },
  danger: {
    text: "text-danger",
    chip: "border-danger/30 bg-danger/10 text-danger",
    dot: "bg-danger",
    bar: "bg-danger",
  },
  info: {
    text: "text-info",
    chip: "border-info/30 bg-info/10 text-info",
    dot: "bg-info",
    bar: "bg-info",
  },
  brand: {
    text: "text-brand",
    chip: "border-brand/30 bg-brand/10 text-brand",
    dot: "bg-brand",
    bar: "bg-brand",
  },
  neutral: {
    text: "text-ink-2",
    chip: "border-line bg-surface-2 text-ink-2",
    dot: "bg-ink-3",
    bar: "bg-ink-3",
  },
};
