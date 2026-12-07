import type { ReactNode } from "react";
import { ArrowDown, ArrowUp, ChevronLeft, ChevronRight } from "lucide-react";
import { cn } from "../../lib/cn";
import { Button } from "../ui/button";
import { EmptyState, PageError, SkeletonTable } from "../ui/feedback";

export interface SortState {
  id: string;
  direction: "asc" | "desc";
}

export interface Column<T> {
  id: string;
  header: ReactNode;
  cell: (row: T) => ReactNode;
  sortable?: boolean;
  align?: "left" | "right";
  className?: string;
  headerClassName?: string;
  /** 小屏幕摘要中隐藏该列。 */
  hideOnMobile?: boolean;
}

export interface DataTableProps<T> {
  columns: Column<T>[];
  rows: T[];
  rowKey: (row: T) => string;
  loading?: boolean;
  error?: Error | null;
  errorTitle?: string;
  onRetry?: () => void;
  empty?: ReactNode;
  onRowClick?: (row: T) => void;
  sort?: SortState;
  onSortChange?: (sort: SortState) => void;
  selectedKeys?: Set<string>;
  onSelectedChange?: (keys: Set<string>) => void;
  caption?: string;
  className?: string;
  /** 小屏幕摘要行；未提供时表格保留横向滚动。 */
  renderMobileRow?: (row: T) => ReactNode;
}

export function SortHeader({
  id,
  label,
  sort,
  onSortChange,
  align,
}: {
  id: string;
  label: ReactNode;
  sort?: SortState;
  onSortChange?: (sort: SortState) => void;
  align?: "left" | "right";
}) {
  const active = sort?.id === id;
  return (
    <button
      type="button"
      onClick={() =>
        onSortChange?.({
          id,
          direction: active && sort?.direction === "desc" ? "asc" : "desc",
        })
      }
      className={cn(
        "inline-flex items-center gap-1 text-[12px] font-medium text-ink-2 hover:text-ink",
        align === "right" && "flex-row-reverse",
      )}
    >
      {label}
      {active ? (
        sort?.direction === "desc" ? (
          <ArrowDown className="h-3 w-3" />
        ) : (
          <ArrowUp className="h-3 w-3" />
        )
      ) : (
        <span className="h-3 w-3" aria-hidden />
      )}
    </button>
  );
}

export function DataTable<T>({
  columns,
  rows,
  rowKey,
  loading,
  error,
  errorTitle,
  onRetry,
  empty,
  onRowClick,
  sort,
  onSortChange,
  selectedKeys,
  onSelectedChange,
  caption,
  className,
  renderMobileRow,
}: DataTableProps<T>) {
  if (loading) return <SkeletonTable rows={5} columns={Math.min(6, columns.length)} />;
  if (error) return <PageError embedded title={errorTitle} message={error.message} onRetry={onRetry} />;
  if (rows.length === 0) {
    return <>{empty ?? <EmptyState title="暂无数据" />}</>;
  }

  const allSelected = selectedKeys ? rows.every((row) => selectedKeys.has(rowKey(row))) : false;

  return (
    <div className={cn("w-full", className)}>
      {renderMobileRow && (
        <div className="divide-y divide-line md:hidden">
          {rows.map((row) =>
            onRowClick ? (
              <button
                key={rowKey(row)}
                type="button"
                onClick={() => onRowClick(row)}
                className="block w-full px-3 py-3 text-left transition-colors hover:bg-surface-2/60 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-brand"
              >
                {renderMobileRow(row)}
              </button>
            ) : (
              <div key={rowKey(row)} className="px-3 py-3">
                {renderMobileRow(row)}
              </div>
            ),
          )}
        </div>
      )}
      <div className={cn("w-full overflow-x-auto", renderMobileRow && "hidden md:block")}>
        <table className="w-full border-collapse">
          {caption && <caption className="sr-only">{caption}</caption>}
          <thead>
            <tr className="border-b border-line">
              {selectedKeys && onSelectedChange && (
                <th scope="col" className="w-10 px-3 py-2.5">
                  <input
                    type="checkbox"
                    aria-label="选择全部行"
                    checked={allSelected}
                    onChange={(event) => {
                      const next = new Set(selectedKeys);
                      for (const row of rows) {
                        if (event.target.checked) next.add(rowKey(row));
                        else next.delete(rowKey(row));
                      }
                      onSelectedChange(next);
                    }}
                    className="h-3.5 w-3.5 accent-[var(--brand)]"
                  />
                </th>
              )}
              {columns.map((column) => (
                <th
                  key={column.id}
                  scope="col"
                  className={cn(
                    "relative whitespace-nowrap px-3 py-2.5 text-left text-[12px] font-medium text-ink-3",
                    column.align === "right" && "text-right",
                    column.headerClassName,
                  )}
                >
                  {column.sortable ? (
                    <SortHeader
                      id={column.id}
                      label={column.header}
                      sort={sort}
                      onSortChange={onSortChange}
                      align={column.align}
                    />
                  ) : (
                    column.header
                  )}
                </th>
              ))}
            </tr>
          </thead>
          <tbody className="divide-y divide-line">
            {rows.map((row) => {
              const key = rowKey(row);
              return (
                <tr
                  key={key}
                  tabIndex={onRowClick ? 0 : undefined}
                  onKeyDown={(event) => {
                    if (!onRowClick) return;
                    if (event.key === "Enter" || event.key === " ") {
                      event.preventDefault();
                      onRowClick(row);
                      return;
                    }
                    if (event.key === "ArrowDown" || event.key === "ArrowUp") {
                      event.preventDefault();
                      const siblings = Array.from(
                        event.currentTarget.parentElement?.querySelectorAll("tr") ?? [],
                      );
                      const index = siblings.indexOf(event.currentTarget);
                      const next = siblings[index + (event.key === "ArrowDown" ? 1 : -1)];
                      (next as HTMLElement | undefined)?.focus();
                    }
                  }}
                  onClick={onRowClick ? () => onRowClick(row) : undefined}
                  className={cn(
                    "align-middle transition-colors",
                    onRowClick &&
                      "cursor-pointer hover:bg-surface-2/60 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-brand",
                  )}
                >
                  {selectedKeys && onSelectedChange && (
                    <td className="px-3 py-2.5" onClick={(event) => event.stopPropagation()}>
                      <input
                        type="checkbox"
                        aria-label="选择该行"
                        checked={selectedKeys.has(key)}
                        onChange={(event) => {
                          const next = new Set(selectedKeys);
                          if (event.target.checked) next.add(key);
                          else next.delete(key);
                          onSelectedChange(next);
                        }}
                        className="h-3.5 w-3.5 accent-[var(--brand)]"
                      />
                    </td>
                  )}
                  {columns.map((column) => (
                    <td
                      key={column.id}
                      className={cn(
                        "px-3 py-2.5 text-[13px] text-ink-2",
                        column.align === "right" && "text-right tabular",
                        column.className,
                      )}
                    >
                      {column.cell(row)}
                    </td>
                  ))}
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
    </div>
  );
}

export interface PaginationProps {
  page: number;
  pageSize: number;
  total: number;
  onPageChange: (page: number) => void;
  onPageSizeChange?: (pageSize: number) => void;
  pageSizes?: number[];
}

export function Pagination({
  page,
  pageSize,
  total,
  onPageChange,
  onPageSizeChange,
  pageSizes = [20, 50, 100],
}: PaginationProps) {
  const pageCount = Math.max(1, Math.ceil(total / pageSize));
  const start = total === 0 ? 0 : (page - 1) * pageSize + 1;
  const end = Math.min(total, page * pageSize);

  return (
    <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line px-3 py-2.5">
      <p className="text-[12px] text-ink-3">
        第 {start}–{end} 条，共 {total} 条
      </p>
      <div className="flex items-center gap-2">
        {onPageSizeChange && (
          <label className="flex items-center gap-1.5 text-[12px] text-ink-3">
            每页
            <select
              value={pageSize}
              onChange={(event) => onPageSizeChange(Number(event.target.value))}
              className="h-8 rounded-[5px] border border-line bg-surface px-1.5 text-[12px] text-ink"
            >
              {pageSizes.map((size) => (
                <option key={size} value={size}>
                  {size}
                </option>
              ))}
            </select>
          </label>
        )}
        <Button
          size="sm"
          onClick={() => onPageChange(page - 1)}
          disabled={page <= 1}
          icon={<ChevronLeft className="h-3.5 w-3.5" />}
          aria-label="上一页"
        />
        <span className="mono text-[12px] text-ink-2">
          {page} / {pageCount}
        </span>
        <Button
          size="sm"
          onClick={() => onPageChange(page + 1)}
          disabled={page >= pageCount}
          icon={<ChevronRight className="h-3.5 w-3.5" />}
          aria-label="下一页"
        />
      </div>
    </div>
  );
}
