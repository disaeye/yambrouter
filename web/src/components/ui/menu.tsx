import type { ReactNode } from "react";
import * as DropdownMenuPrimitive from "@radix-ui/react-dropdown-menu";
import * as TooltipPrimitive from "@radix-ui/react-tooltip";
import { MoreHorizontal } from "lucide-react";
import { cn } from "../../lib/cn";

export interface MenuItem {
  id: string;
  label: string;
  icon?: ReactNode;
  tone?: "default" | "danger" | "warn";
  disabled?: boolean;
  onSelect: () => void;
}

export interface DropdownMenuProps {
  items: MenuItem[];
  label?: string;
  align?: "start" | "end";
  trigger?: ReactNode;
}

export function DropdownMenu({
  items,
  label = "更多操作",
  align = "end",
  trigger,
}: DropdownMenuProps) {
  if (items.length === 0) return null;

  return (
    <DropdownMenuPrimitive.Root>
      <DropdownMenuPrimitive.Trigger asChild>
        {trigger ?? (
          <button
            type="button"
            aria-label={label}
            className="inline-flex h-8 w-8 items-center justify-center rounded-[var(--radius-control)] text-ink-2 transition-colors hover:bg-surface-2 hover:text-ink"
          >
            <MoreHorizontal className="h-4 w-4" />
          </button>
        )}
      </DropdownMenuPrimitive.Trigger>
      <DropdownMenuPrimitive.Portal>
        <DropdownMenuPrimitive.Content
          align={align}
          sideOffset={4}
          className="menu-surface z-50 min-w-[168px] rounded-[var(--radius-panel)] border border-line bg-surface p-1 shadow-[var(--shadow-menu)]"
        >
          {items.map((item) => (
            <DropdownMenuPrimitive.Item
              key={item.id}
              disabled={item.disabled}
              onSelect={item.onSelect}
              className={cn(
                "flex cursor-pointer select-none items-center gap-2 rounded-[5px] px-2.5 py-2 text-[13px] outline-none",
                "data-[highlighted]:bg-surface-2 data-[disabled]:cursor-not-allowed data-[disabled]:opacity-45",
                item.tone === "danger"
                  ? "text-danger"
                  : item.tone === "warn"
                    ? "text-warn"
                    : "text-ink-2 data-[highlighted]:text-ink",
              )}
            >
              {item.icon}
              <span className="truncate">{item.label}</span>
            </DropdownMenuPrimitive.Item>
          ))}
        </DropdownMenuPrimitive.Content>
      </DropdownMenuPrimitive.Portal>
    </DropdownMenuPrimitive.Root>
  );
}

export function TooltipProvider({ children }: { children: ReactNode }) {
  return (
    <TooltipPrimitive.Provider delayDuration={250} skipDelayDuration={120}>
      {children}
    </TooltipPrimitive.Provider>
  );
}

export interface TooltipProps {
  content: ReactNode;
  children: ReactNode;
  side?: "top" | "right" | "bottom" | "left";
}

export function Tooltip({ content, children, side = "top" }: TooltipProps) {
  return (
    <TooltipPrimitive.Root>
      <TooltipPrimitive.Trigger asChild>{children}</TooltipPrimitive.Trigger>
      <TooltipPrimitive.Portal>
        <TooltipPrimitive.Content
          side={side}
          sideOffset={6}
          className="z-50 max-w-[280px] rounded-[var(--radius-control)] border border-line bg-surface px-2.5 py-1.5 text-[12px] leading-relaxed text-ink shadow-[var(--shadow-menu)]"
        >
          {content}
          <TooltipPrimitive.Arrow className="fill-[var(--surface)]" />
        </TooltipPrimitive.Content>
      </TooltipPrimitive.Portal>
    </TooltipPrimitive.Root>
  );
}
