import { useState } from "react";
import type { ReactNode } from "react";
import { Check, Copy } from "lucide-react";
import { cn } from "../../lib/cn";
import { TONE_CLASS } from "../../lib/status";
import type { StatusDescriptor, Tone } from "../../lib/status";
import { formatAgo } from "../../lib/format";

export interface MetricProps {
  label: string;
  value: ReactNode;
  unit?: ReactNode;
  hint?: ReactNode;
  tone?: Tone;
  trend?: { direction: "up" | "down" | "flat"; label: string; good?: boolean };
  className?: string;
}

export function Metric({ label, value, unit, hint, tone, trend, className }: MetricProps) {
  return (
    <div className={cn("rounded-[var(--radius-panel)] border border-line bg-surface p-4", className)}>
      <p className="text-[12px] font-medium text-ink-3">{label}</p>
      <div className="mt-1.5 flex items-baseline gap-1.5">
        <span
          className={cn(
            "mono text-[28px] font-semibold leading-9 tracking-tight",
            tone ? TONE_CLASS[tone].text : "text-ink",
          )}
        >
          {value}
        </span>
        {unit && <span className="text-[12px] text-ink-3">{unit}</span>}
      </div>
      {(hint || trend) && (
        <div className="mt-2 flex flex-wrap items-center gap-2 border-t border-line pt-2 text-[12px] text-ink-3">
          {hint}
          {trend && (
            <span
              className={cn(
                "mono inline-flex items-center gap-0.5",
                trend.good === true ? "text-ok" : trend.good === false ? "text-danger" : "text-ink-3",
              )}
            >
              {trend.direction === "up" ? "↑" : trend.direction === "down" ? "↓" : "→"} {trend.label}
            </span>
          )}
        </div>
      )}
    </div>
  );
}

export function StatusBadge({
  status,
  className,
  showDot = true,
}: {
  status: StatusDescriptor;
  className?: string;
  showDot?: boolean;
}) {
  const tone = TONE_CLASS[status.tone];
  return (
    <span
      className={cn(
        "inline-flex h-6 items-center gap-1.5 whitespace-nowrap rounded-full border px-2 text-[12px] font-medium",
        tone.chip,
        className,
      )}
      title={status.description}
    >
      {showDot && <span className={cn("h-1.5 w-1.5 rounded-full", tone.dot)} aria-hidden />}
      {status.label}
    </span>
  );
}

export function HealthIndicator({
  status,
  latencyMs,
  className,
}: {
  status: StatusDescriptor;
  latencyMs?: number;
  className?: string;
}) {
  return (
    <span className={cn("inline-flex items-center gap-2 text-[12px]", className)}>
      <span className={cn("h-2 w-2 rounded-full", TONE_CLASS[status.tone].dot)} aria-hidden />
      <span className="text-ink-2">{status.label}</span>
      {typeof latencyMs === "number" && latencyMs > 0 && (
        <span className="mono text-ink-3">{latencyMs}ms</span>
      )}
    </span>
  );
}

export function FreshnessLabel({
  updatedAt,
  refreshing,
  className,
}: {
  updatedAt?: number | string | Date | null;
  refreshing?: boolean;
  className?: string;
}) {
  return (
    <span className={cn("inline-flex items-center gap-1.5 text-[12px] text-ink-3", className)}>
      <span
        className={cn("h-1.5 w-1.5 rounded-full", refreshing ? "animate-pulse bg-info" : "bg-ok")}
        aria-hidden
      />
      {refreshing ? "正在更新" : `更新于 ${updatedAt ? formatAgo(updatedAt) : "尚未获取"}`}
    </span>
  );
}

export function CopyValue({
  value,
  display,
  label = "复制",
  className,
  mono = true,
}: {
  value: string;
  display?: ReactNode;
  label?: string;
  className?: string;
  mono?: boolean;
}) {
  const [copied, setCopied] = useState(false);

  const copy = async () => {
    await navigator.clipboard.writeText(value);
    setCopied(true);
    setTimeout(() => setCopied(false), 1600);
  };

  return (
    <span className={cn("inline-flex min-w-0 items-center gap-1.5", className)}>
      <span className={cn("min-w-0 truncate", mono && "mono")}>{display ?? value}</span>
      <button
        type="button"
        onClick={() => void copy()}
        aria-label={copied ? "已复制" : `${label} ${value}`}
        className="inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-[4px] text-ink-3 hover:bg-surface-2 hover:text-ink"
      >
        {copied ? <Check className="h-3 w-3 text-ok" /> : <Copy className="h-3 w-3" />}
      </button>
    </span>
  );
}

export interface DescriptionItem {
  label: string;
  value: ReactNode;
  mono?: boolean;
  fullWidth?: boolean;
}

export function DescriptionList({
  items,
  columns = 2,
  className,
}: {
  items: DescriptionItem[];
  columns?: 1 | 2 | 3;
  className?: string;
}) {
  return (
    <dl
      className={cn(
        "grid gap-x-6 gap-y-3",
        columns === 1 ? "grid-cols-1" : columns === 2 ? "sm:grid-cols-2" : "sm:grid-cols-3",
        className,
      )}
    >
      {items.map((item) => (
        <div key={item.label} className={cn("min-w-0", item.fullWidth && "sm:col-span-full")}>
          <dt className="text-[12px] text-ink-3">{item.label}</dt>
          <dd className={cn("mt-0.5 break-words text-[13px] text-ink", item.mono && "mono")}>{item.value}</dd>
        </div>
      ))}
    </dl>
  );
}

export function CodeBlock({
  code,
  label,
  maxHeight = 320,
  className,
}: {
  code: string;
  label?: string;
  maxHeight?: number;
  className?: string;
}) {
  return (
    <div className={cn("overflow-hidden rounded-[var(--radius-panel)] border border-line bg-canvas", className)}>
      {label && (
        <div className="flex items-center justify-between border-b border-line px-3 py-1.5">
          <span className="text-[12px] font-medium text-ink-3">{label}</span>
          <CopyValue value={code} label="复制代码" />
        </div>
      )}
      <pre
        tabIndex={0}
        aria-label={label ?? "代码内容"}
        className="mono overflow-auto whitespace-pre-wrap break-all px-3 py-2.5 text-[12px] leading-relaxed text-ink-2"
        style={{ maxHeight }}
      >
        {code}
      </pre>
    </div>
  );
}

export function ProgressMeter({
  value,
  tone = "brand",
  label,
  showValue = true,
  className,
}: {
  value: number;
  tone?: Tone;
  label?: ReactNode;
  showValue?: boolean;
  className?: string;
}) {
  const clamped = Math.max(0, Math.min(100, value));
  return (
    <div className={cn("space-y-1", className)}>
      {(label || showValue) && (
        <div className="flex items-center justify-between gap-2 text-[12px] text-ink-3">
          <span className="truncate">{label}</span>
          {showValue && <span className="mono">{clamped.toFixed(1)}%</span>}
        </div>
      )}
      <div
        className="h-1.5 w-full overflow-hidden rounded-full bg-surface-3"
        role="progressbar"
        aria-valuenow={Math.round(clamped)}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-label={typeof label === "string" ? label : "进度"}
      >
        <div
          className={cn("h-full rounded-full transition-[width] duration-300", TONE_CLASS[tone].bar)}
          style={{ width: `${clamped}%` }}
        />
      </div>
    </div>
  );
}

export interface TimelineItem {
  id: string;
  title: ReactNode;
  detail?: ReactNode;
  time?: ReactNode;
  tone?: Tone;
}

export function Timeline({ items, className }: { items: TimelineItem[]; className?: string }) {
  return (
    <ol className={cn("space-y-0", className)}>
      {items.map((item, index) => (
        <li key={item.id} className="relative flex gap-3 pb-4 last:pb-0">
          {index < items.length - 1 && (
            <span className="absolute left-[5px] top-3 h-full w-px bg-line" aria-hidden />
          )}
          <span
            className={cn("relative mt-1.5 h-2.5 w-2.5 shrink-0 rounded-full border-2 border-surface", TONE_CLASS[item.tone ?? "neutral"].dot)}
            aria-hidden
          />
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
              <span className="text-[13px] font-medium text-ink">{item.title}</span>
              {item.time && <span className="mono text-[12px] text-ink-3">{item.time}</span>}
            </div>
            {item.detail && <div className="mt-0.5 text-[12px] leading-relaxed text-ink-2">{item.detail}</div>}
          </div>
        </li>
      ))}
    </ol>
  );
}
