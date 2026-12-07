import { useEffect, useId, useRef, useState } from "react";
import { cn } from "../../lib/cn";

export interface TrendPoint {
  label: string;
  value: number;
  secondary?: number;
  /** Optional machine-readable time for drill-down. */
  at?: string;
}

export interface TrendChartProps {
  title: string;
  points: TrendPoint[];
  valueLabel?: string;
  secondaryLabel?: string;
  height?: number;
  tone?: "brand" | "ok" | "warn" | "danger";
  formatValue?: (value: number) => string;
  onSelect?: (point: TrendPoint, index: number) => void;
  className?: string;
}

const STROKE = {
  brand: "var(--brand)",
  ok: "var(--ok)",
  warn: "var(--warn)",
  danger: "var(--danger)",
};

/**
 * 趋势图使用单条折线与面积填充。没有悬停交互时也能读到最大值、最小值与
 * 最后一个点，并提供可访问的文本摘要。
 */
export function TrendChart({
  title,
  points,
  valueLabel = "数值",
  secondaryLabel,
  height = 180,
  tone = "brand",
  formatValue = (value) => String(value),
  onSelect,
  className,
}: TrendChartProps) {
  const gradientId = useId().replace(/:/g, "");
  const [activeIndex, setActiveIndex] = useState(() => Math.max(0, points.length - 1));
  const [focusedOrHovered, setFocusedOrHovered] = useState<number | null>(null);
  const hitRefs = useRef<(SVGRectElement | null)[]>([]);

  useEffect(() => {
    setActiveIndex((prev) => Math.min(prev, Math.max(0, points.length - 1)));
  }, [points.length]);

  if (points.length === 0) {
    return (
      <div className={cn("flex items-center justify-center rounded-[var(--radius-panel)] border border-dashed border-line text-[12px] text-ink-3", className)} style={{ height }}>
        暂无趋势数据
      </div>
    );
  }

  const width = 720;
  const padding = { top: 12, right: 12, bottom: 26, left: 12 };
  const innerWidth = width - padding.left - padding.right;
  const innerHeight = height - padding.top - padding.bottom;
  const max = Math.max(1, ...points.map((point) => Math.max(point.value, point.secondary ?? 0)));
  const x = (index: number) => padding.left + (points.length === 1 ? innerWidth / 2 : (index / (points.length - 1)) * innerWidth);
  const y = (value: number) => padding.top + innerHeight - (value / max) * innerHeight;

  const line = points.map((point, index) => `${index === 0 ? "M" : "L"}${x(index)},${y(point.value)}`).join(" ");
  const area = `${line} L${x(points.length - 1)},${padding.top + innerHeight} L${x(0)},${padding.top + innerHeight} Z`;
  const secondaryLine =
    secondaryLabel && points.some((point) => point.secondary !== undefined)
      ? points.map((point, index) => `${index === 0 ? "M" : "L"}${x(index)},${y(point.secondary ?? 0)}`).join(" ")
      : null;
  const last = points[points.length - 1];
  const inspectPoint = focusedOrHovered !== null ? points[focusedOrHovered] : undefined;

  const moveFocus = (next: number) => {
    const clamped = Math.max(0, Math.min(points.length - 1, next));
    setActiveIndex(clamped);
    setFocusedOrHovered(clamped);
    hitRefs.current[clamped]?.focus();
  };

  return (
    <figure className={cn("min-w-0", className)}>
      <figcaption className="mb-2 flex flex-wrap items-center justify-between gap-2">
        <span className="text-[13px] font-medium text-ink">{title}</span>
        <span className="flex flex-wrap items-center gap-3 text-[12px] text-ink-3">
          {inspectPoint && (
            <span className="mono text-ink">
              {inspectPoint.label} · {formatValue(inspectPoint.value)}
            </span>
          )}
          <span className="inline-flex items-center gap-1.5">
            <span className="h-1.5 w-4 rounded-full" style={{ background: STROKE[tone] }} aria-hidden />
            {valueLabel}
          </span>
          {secondaryLine && (
            <span className="inline-flex items-center gap-1.5">
              <span className="h-1.5 w-4 rounded-full bg-ink-3" aria-hidden />
              {secondaryLabel}
            </span>
          )}
          <span className="mono">峰值 {formatValue(max)}</span>
        </span>
      </figcaption>
      <svg
        viewBox={`0 0 ${width} ${height}`}
        className="h-auto w-full"
        role={onSelect ? "group" : "img"}
        aria-label={`${title}：${points.length} 个时间点，最后一个值 ${formatValue(last.value)}，峰值 ${formatValue(max)}`}
      >
        <defs>
          <linearGradient id={`trend-${gradientId}`} x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor={STROKE[tone]} stopOpacity="0.24" />
            <stop offset="100%" stopColor={STROKE[tone]} stopOpacity="0" />
          </linearGradient>
        </defs>
        {[0, 0.5, 1].map((ratio) => (
          <line
            key={ratio}
            x1={padding.left}
            x2={width - padding.right}
            y1={padding.top + innerHeight * ratio}
            y2={padding.top + innerHeight * ratio}
            stroke="var(--line)"
            strokeDasharray="3 4"
          />
        ))}
        <path d={area} fill={`url(#trend-${gradientId})`} />
        <path d={line} fill="none" stroke={STROKE[tone]} strokeWidth="2" strokeLinejoin="round" />
        {onSelect &&
          points.map((point, index) => {
            const slot = innerWidth / Math.max(1, points.length - 1);
            const left = Math.max(padding.left, x(index) - slot / 2);
            const hitWidth = Math.min(slot, width - padding.right - left);
            const highlighted = focusedOrHovered === index;
            return (
              <rect
                key={`hit-${index}`}
                ref={(el) => {
                  hitRefs.current[index] = el;
                }}
                x={left}
                y={padding.top}
                width={hitWidth}
                height={innerHeight}
                fill={highlighted ? "var(--brand)" : "transparent"}
                fillOpacity={highlighted ? 0.14 : 0}
                stroke={highlighted ? "var(--brand)" : "none"}
                strokeWidth={highlighted ? 1 : 0}
                role="button"
                tabIndex={index === activeIndex ? 0 : -1}
                aria-label={`查看 ${point.label}（${formatValue(point.value)}）的请求`}
                className="cursor-pointer focus:outline-none"
                onMouseEnter={() => setFocusedOrHovered(index)}
                onMouseLeave={() => setFocusedOrHovered((curr) => (curr === index ? null : curr))}
                onFocus={() => {
                  setActiveIndex(index);
                  setFocusedOrHovered(index);
                }}
                onBlur={() => setFocusedOrHovered((curr) => (curr === index ? null : curr))}
                onClick={() => {
                  setActiveIndex(index);
                  onSelect(point, index);
                }}
                onKeyDown={(event) => {
                  if (event.key === "ArrowLeft") {
                    event.preventDefault();
                    moveFocus(index - 1);
                  } else if (event.key === "ArrowRight") {
                    event.preventDefault();
                    moveFocus(index + 1);
                  } else if (event.key === "Home") {
                    event.preventDefault();
                    moveFocus(0);
                  } else if (event.key === "End") {
                    event.preventDefault();
                    moveFocus(points.length - 1);
                  } else if (event.key === "Enter" || event.key === " ") {
                    event.preventDefault();
                    onSelect(point, index);
                  }
                }}
              />
            );
          })}
        {secondaryLine && (
          <path d={secondaryLine} fill="none" stroke="var(--ink-3)" strokeWidth="1.5" strokeDasharray="4 4" />
        )}
        <circle cx={x(points.length - 1)} cy={y(last.value)} r="3" fill={STROKE[tone]} />
        <text x={padding.left} y={height - 6} className="fill-[var(--ink-3)] text-[12px]">
          {points[0].label}
        </text>
        <text x={width - padding.right} y={height - 6} textAnchor="end" className="fill-[var(--ink-3)] text-[12px]">
          {last.label}
        </text>
      </svg>
    </figure>
  );
}

export interface DistributionRow {
  id: string;
  label: string;
  value: number;
  secondary?: string;
  hint?: string;
  tone?: "brand" | "ok" | "warn" | "danger" | "info";
}

const BAR = {
  brand: "bg-brand",
  ok: "bg-ok",
  warn: "bg-warn",
  danger: "bg-danger",
  info: "bg-info",
};

export function DistributionBars({
  rows,
  totalLabel = "合计",
  formatValue = (value) => String(value),
  emptyText = "暂无可分配数据",
  className,
}: {
  rows: DistributionRow[];
  totalLabel?: string;
  formatValue?: (value: number) => string;
  emptyText?: string;
  className?: string;
}) {
  const total = rows.reduce((sum, row) => sum + Math.max(0, row.value), 0);
  if (rows.length === 0) {
    return <p className="py-6 text-center text-[12px] text-ink-3">{emptyText}</p>;
  }
  const sorted = [...rows].sort((a, b) => b.value - a.value);

  return (
    <div className={cn("space-y-2.5", className)}>
      {sorted.map((row) => {
        const share = total > 0 ? (Math.max(0, row.value) / total) * 100 : 0;
        return (
          <div key={row.id} className="space-y-1">
            <div className="flex items-baseline justify-between gap-3 text-[12px]">
              <span className="min-w-0 truncate text-ink-2">{row.label}</span>
              <span className="shrink-0 text-ink-3">
                {row.hint && <span className="mr-2">{row.hint}</span>}
                <span className="mono text-ink">{formatValue(row.value)}</span>
                <span className="mono ml-2 inline-block w-12 text-right">{share.toFixed(1)}%</span>
              </span>
            </div>
            <div className="h-1.5 overflow-hidden rounded-full bg-surface-3">
              <div
                className={cn("h-full rounded-full", BAR[row.tone ?? "brand"])}
                style={{ width: `${share}%` }}
              />
            </div>
            {row.secondary && <p className="text-[12px] text-ink-3">{row.secondary}</p>}
          </div>
        );
      })}
      <p className="flex justify-between border-t border-line pt-2 text-[12px] text-ink-3">
        <span>{totalLabel}</span>
        <span className="mono text-ink">{formatValue(total)}</span>
      </p>
    </div>
  );
}
