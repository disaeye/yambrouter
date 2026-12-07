import type { ReactNode } from "react";
import { Link } from "react-router-dom";
import { ChevronRight, RefreshCw, X } from "lucide-react";
import { cn } from "../../lib/cn";
import { Button } from "../ui/button";
import { TIME_RANGES } from "../../lib/format";
import type { TimeRangeId } from "../../lib/format";

export interface Breadcrumb {
  label: string;
  to?: string;
}

export interface PageHeaderProps {
  title: ReactNode;
  description?: ReactNode;
  breadcrumbs?: Breadcrumb[];
  actions?: ReactNode;
  meta?: ReactNode;
  className?: string;
}

export function PageHeader({ title, description, breadcrumbs, actions, meta, className }: PageHeaderProps) {
  return (
    <header className={cn("flex flex-wrap items-start justify-between gap-x-6 gap-y-3", className)}>
      <div className="min-w-0">
        {breadcrumbs && breadcrumbs.length > 0 && (
          <nav aria-label="面包屑" className="mb-1.5 flex flex-wrap items-center gap-1 text-[12px] text-ink-3">
            {breadcrumbs.map((crumb, index) => (
              <span key={`${crumb.label}-${index}`} className="flex items-center gap-1">
                {index > 0 && <ChevronRight className="h-3 w-3" aria-hidden />}
                {crumb.to ? (
                  <Link to={crumb.to} className="hover:text-ink">
                    {crumb.label}
                  </Link>
                ) : (
                  <span className={index === breadcrumbs.length - 1 ? "text-ink-2" : ""}>{crumb.label}</span>
                )}
              </span>
            ))}
          </nav>
        )}
        <h1 className="text-[24px] font-semibold leading-8 tracking-tight text-ink">{title}</h1>
        {description && <p className="mt-1 max-w-3xl text-[13px] leading-relaxed text-ink-2">{description}</p>}
        {meta && <div className="mt-2 flex flex-wrap items-center gap-x-4 gap-y-1 text-[12px] text-ink-3">{meta}</div>}
      </div>
      {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
    </header>
  );
}

export interface FilterBarProps {
  children: ReactNode;
  actions?: ReactNode;
  className?: string;
}

export function FilterBar({ children, actions, className }: FilterBarProps) {
  return (
    <div className={cn("flex flex-wrap items-center gap-2 rounded-[var(--radius-panel)] border border-line bg-surface px-3 py-2.5", className)}>
      <div className="flex flex-1 flex-wrap items-center gap-2">{children}</div>
      {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
    </div>
  );
}

export interface ActiveFilter {
  id: string;
  label: string;
  onRemove: () => void;
}

export function ActiveFilters({ items, onClear }: { items: ActiveFilter[]; onClear?: () => void }) {
  if (items.length === 0) return null;
  return (
    <div className="flex flex-wrap items-center gap-1.5" aria-label="已生效筛选">
      {items.map((item) => (
        <span
          key={item.id}
          className="inline-flex h-7 items-center gap-1 rounded-full border border-brand/25 bg-brand/8 pl-2.5 pr-1 text-[12px] text-brand"
        >
          <span className="max-w-[220px] truncate">{item.label}</span>
          <button
            type="button"
            onClick={item.onRemove}
            aria-label={`移除筛选 ${item.label}`}
            className="inline-flex h-5 w-5 items-center justify-center rounded-full hover:bg-brand/15"
          >
            <X className="h-3 w-3" />
          </button>
        </span>
      ))}
      {onClear && (
        <button type="button" onClick={onClear} className="ml-1 text-[12px] text-ink-3 hover:text-ink">
          清除全部
        </button>
      )}
    </div>
  );
}

export interface TimeRangePickerProps {
  value: TimeRangeId;
  onChange: (value: TimeRangeId) => void;
  className?: string;
}

export function TimeRangePicker({ value, onChange, className }: TimeRangePickerProps) {
  return (
    <div className={cn("inline-flex items-center rounded-[var(--radius-control)] border border-line bg-surface p-0.5", className)} role="group" aria-label="时间范围">
      {TIME_RANGES.map((range) => (
        <button
          key={range.id}
          type="button"
          onClick={() => onChange(range.id)}
          aria-pressed={value === range.id}
          className={cn(
            "h-7 rounded-[5px] px-2.5 text-[12px] font-medium transition-colors",
            value === range.id ? "bg-brand text-on-brand" : "text-ink-2 hover:bg-surface-2 hover:text-ink",
          )}
        >
          {range.label.replace("最近 ", "")}
        </button>
      ))}
    </div>
  );
}

export interface RefreshButtonProps {
  refreshing?: boolean;
  onRefresh: () => void;
  label?: string;
}

export function RefreshButton({ refreshing, onRefresh, label = "刷新" }: RefreshButtonProps) {
  return (
    <Button
      size="sm"
      onClick={onRefresh}
      icon={<RefreshCw className={cn("h-3.5 w-3.5", refreshing && "animate-spin")} />}
    >
      {label}
    </Button>
  );
}
