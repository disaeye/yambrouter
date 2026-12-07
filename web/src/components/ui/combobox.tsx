import { useMemo, useState } from "react";
import * as PopoverPrimitive from "@radix-ui/react-popover";
import { Check, ChevronsUpDown, Search } from "lucide-react";
import { cn } from "../../lib/cn";

export interface ComboboxOption {
  value: string;
  label: string;
  hint?: string;
}

export interface ComboboxProps {
  value: string;
  onChange: (value: string) => void;
  options: ComboboxOption[];
  /** 可访问名称，同时用于触发按钮的提示。 */
  label: string;
  placeholder?: string;
  emptyText?: string;
  className?: string;
  disabled?: boolean;
}

/**
 * 可搜索的单选下拉。选项来自服务端数据，筛选只在已加载的选项内进行；
 * 键盘支持方向键、Home/End、Enter 与 Escape。
 */
export function Combobox({
  value,
  onChange,
  options,
  label,
  placeholder = "请选择",
  emptyText = "没有匹配的选项",
  className,
  disabled,
}: ComboboxProps) {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [activeIndex, setActiveIndex] = useState(0);

  const selected = options.find((option) => option.value === value);
  const filtered = useMemo(() => {
    const needle = query.trim().toLowerCase();
    if (!needle) return options;
    return options.filter((option) => `${option.label} ${option.hint ?? ""}`.toLowerCase().includes(needle));
  }, [options, query]);

  const commit = (next: string) => {
    onChange(next);
    setOpen(false);
    setQuery("");
    setActiveIndex(0);
  };

  return (
    <PopoverPrimitive.Root
      open={open}
      onOpenChange={(next) => {
        setOpen(next);
        if (!next) {
          setQuery("");
          setActiveIndex(0);
        }
      }}
    >
      <PopoverPrimitive.Trigger asChild>
        <button
          type="button"
          role="combobox"
          aria-label={label}
          aria-expanded={open}
          aria-haspopup="listbox"
          disabled={disabled}
          className={cn(
            "inline-flex h-9 min-w-[150px] max-w-[260px] items-center justify-between gap-2 rounded-[var(--radius-control)] border border-line bg-surface px-2.5 text-[13px] text-ink",
            "hover:border-line-2 focus-visible:outline focus-visible:outline-2 focus-visible:outline-brand disabled:opacity-50",
            className,
          )}
        >
          <span className={cn("truncate", !selected && "text-ink-3")}>{selected?.label ?? placeholder}</span>
          <ChevronsUpDown className="h-3.5 w-3.5 shrink-0 text-ink-3" aria-hidden />
        </button>
      </PopoverPrimitive.Trigger>
      <PopoverPrimitive.Portal>
        <PopoverPrimitive.Content
          align="start"
          sideOffset={4}
          className="z-50 w-[260px] rounded-[var(--radius-panel)] border border-line bg-surface p-1 shadow-[var(--shadow-menu)]"
        >
          <div className="relative border-b border-line px-1 pb-1.5">
            <Search className="pointer-events-none absolute left-2 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-ink-3" />
            <input
              autoFocus
              value={query}
              onChange={(event) => {
                setQuery(event.target.value);
                setActiveIndex(0);
              }}
              onKeyDown={(event) => {
                if (event.key === "ArrowDown") {
                  event.preventDefault();
                  setActiveIndex((index) => Math.min(filtered.length - 1, index + 1));
                } else if (event.key === "ArrowUp") {
                  event.preventDefault();
                  setActiveIndex((index) => Math.max(0, index - 1));
                } else if (event.key === "Home") {
                  event.preventDefault();
                  setActiveIndex(0);
                } else if (event.key === "End") {
                  event.preventDefault();
                  setActiveIndex(Math.max(0, filtered.length - 1));
                } else if (event.key === "Enter") {
                  event.preventDefault();
                  const option = filtered[activeIndex];
                  if (option) commit(option.value);
                }
              }}
              placeholder="搜索选项"
              aria-label={`搜索${label}`}
              className="h-8 w-full rounded-[5px] border border-line bg-canvas pl-7 pr-2 text-[12px] text-ink placeholder:text-ink-3 focus:border-brand focus:outline-none"
            />
          </div>
          <ul role="listbox" aria-label={label} className="max-h-56 overflow-y-auto py-1">
            {filtered.length === 0 && <li className="px-2.5 py-3 text-[12px] text-ink-3">{emptyText}</li>}
            {filtered.map((option, index) => (
              <li key={option.value || "all"} role="option" aria-selected={option.value === value}>
                <button
                  type="button"
                  onMouseMove={() => setActiveIndex(index)}
                  onClick={() => commit(option.value)}
                  className={cn(
                    "flex w-full items-center gap-2 rounded-[5px] px-2.5 py-1.5 text-left text-[13px]",
                    index === activeIndex ? "bg-surface-2 text-ink" : "text-ink-2",
                  )}
                >
                  <span className="min-w-0 flex-1 truncate">{option.label}</span>
                  {option.hint && <span className="mono shrink-0 text-[11px] text-ink-3">{option.hint}</span>}
                  {option.value === value && <Check className="h-3.5 w-3.5 shrink-0 text-brand" />}
                </button>
              </li>
            ))}
          </ul>
        </PopoverPrimitive.Content>
      </PopoverPrimitive.Portal>
    </PopoverPrimitive.Root>
  );
}
