import type { ReactNode } from "react";
import { AlertTriangle, CheckCircle2, Inbox, Info, RefreshCw, ShieldAlert } from "lucide-react";
import { cn } from "../../lib/cn";
import { Button } from "./button";

export interface InlineAlertProps {
  tone?: "info" | "warn" | "danger" | "success";
  title?: ReactNode;
  children?: ReactNode;
  action?: ReactNode;
  className?: string;
}

export function InlineAlert({ tone = "info", title, children, action, className }: InlineAlertProps) {
  const toneClass =
    tone === "danger"
      ? "border-danger/30 bg-danger/8 text-danger"
      : tone === "warn"
        ? "border-warn/30 bg-warn/8 text-warn"
        : tone === "success"
          ? "border-ok/30 bg-ok/8 text-ok"
          : "border-info/30 bg-info/8 text-info";
  const Icon =
    tone === "danger"
      ? ShieldAlert
      : tone === "warn"
        ? AlertTriangle
        : tone === "success"
          ? CheckCircle2
          : Info;

  return (
    <div
      role={tone === "danger" ? "alert" : "status"}
      className={cn("flex flex-wrap items-start gap-3 rounded-[var(--radius-panel)] border px-3.5 py-3", toneClass, className)}
    >
      <Icon className="mt-0.5 h-4 w-4 shrink-0" />
      <div className="min-w-0 flex-1">
        {title && <p className="text-[13px] font-semibold">{title}</p>}
        {children && <div className={cn("text-[12px] leading-relaxed text-ink-2", title && "mt-0.5")}>{children}</div>}
      </div>
      {action && <div className="shrink-0">{action}</div>}
    </div>
  );
}

export interface PageErrorProps {
  title?: string;
  message: string;
  onRetry?: () => void;
  embedded?: boolean;
  className?: string;
}

export function PageError({ title = "数据加载失败", message, onRetry, embedded, className }: PageErrorProps) {
  return (
    <div
      className={cn(
        "flex flex-col items-center gap-3 text-center",
        embedded
          ? "px-4 py-8"
          : "rounded-[var(--radius-panel)] border border-danger/30 bg-danger/5 px-6 py-10",
        className,
      )}
    >
      <ShieldAlert className="h-6 w-6 text-danger" />
      <div>
        <p className="text-[14px] font-semibold text-ink">{title}</p>
        <p className="mt-1 max-w-lg break-words text-[12px] leading-relaxed text-ink-2">{message}</p>
      </div>
      {onRetry && (
        <Button size="sm" onClick={onRetry} icon={<RefreshCw className="h-3.5 w-3.5" />}>
          重试
        </Button>
      )}
    </div>
  );
}

export interface EmptyStateProps {
  title: string;
  description?: ReactNode;
  action?: ReactNode;
  filtered?: boolean;
  className?: string;
}

export function EmptyState({ title, description, action, filtered, className }: EmptyStateProps) {
  return (
    <div className={cn("flex flex-col items-center gap-2 px-6 py-12 text-center", className)}>
      <span className="flex h-10 w-10 items-center justify-center rounded-[var(--radius-panel)] border border-line bg-surface-2 text-ink-3">
        <Inbox className="h-5 w-5" />
      </span>
      <p className="text-[14px] font-semibold text-ink">{title}</p>
      {description && <p className="max-w-md text-[12px] leading-relaxed text-ink-2">{description}</p>}
      {filtered && <p className="text-[12px] text-ink-3">当前筛选条件下没有匹配结果。</p>}
      {action && <div className="mt-2">{action}</div>}
    </div>
  );
}

export function Skeleton({ className }: { className?: string }) {
  return <div aria-hidden className={cn("animate-pulse rounded-[5px] bg-surface-3/60", className)} />;
}

export function SkeletonTable({ rows = 5, columns = 5 }: { rows?: number; columns?: number }) {
  return (
    <div className="divide-y divide-line" aria-busy="true" aria-label="正在加载">
      {Array.from({ length: rows }, (_, row) => (
        <div key={row} className="flex items-center gap-4 px-4 py-3">
          {Array.from({ length: columns }, (_, column) => (
            <Skeleton
              key={column}
              className={cn("h-4", column === 0 ? "w-[22%]" : column === columns - 1 ? "ml-auto w-16" : "w-[12%]")}
            />
          ))}
        </div>
      ))}
    </div>
  );
}

export function SkeletonCards({ count = 3 }: { count?: number }) {
  return (
    <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-4" aria-busy="true" aria-label="正在加载">
      {Array.from({ length: count }, (_, index) => (
        <div key={index} className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
          <Skeleton className="h-3 w-20" />
          <Skeleton className="mt-3 h-7 w-28" />
          <Skeleton className="mt-3 h-3 w-32" />
        </div>
      ))}
    </div>
  );
}
