import type { ReactNode } from "react";
import * as TabsPrimitive from "@radix-ui/react-tabs";
import { cn } from "../../lib/cn";

export interface TabItem {
  id: string;
  label: ReactNode;
  count?: number;
  disabled?: boolean;
}

export interface TabsProps {
  value: string;
  onValueChange: (value: string) => void;
  items: TabItem[];
  children?: ReactNode;
  className?: string;
  /** 页签内容放在页面其他位置时，可以只渲染页签条。 */
  hidePanels?: boolean;
}

export function Tabs({ value, onValueChange, items, children, className, hidePanels }: TabsProps) {
  // A segmented switch without panels is a group of toggle buttons, not tabs.
  // Rendering Radix tabs here would emit aria-controls pointing at panels that
  // do not exist, which is an accessibility error in its own right.
  if (hidePanels) {
    return (
      <div
        role="group"
        aria-label="视图切换"
        className={cn(
          "inline-flex w-fit max-w-full items-center gap-1 overflow-x-auto rounded-[var(--radius-panel)] border border-line bg-surface-2 p-1",
          className,
        )}
      >
        {items.map((item) => (
          <button
            key={item.id}
            type="button"
            aria-pressed={value === item.id}
            disabled={item.disabled}
            onClick={() => onValueChange(item.id)}
            className={cn(
              "inline-flex h-8 shrink-0 items-center gap-1.5 rounded-[5px] px-3 text-[12px] font-medium text-ink-2 transition-colors",
              "hover:text-ink disabled:opacity-45",
              value === item.id && "bg-surface text-ink shadow-sm",
            )}
          >
            {item.label}
            {item.count !== undefined && (
              <span className="mono rounded-full bg-surface-3 px-1.5 text-[12px] text-ink-2">{item.count}</span>
            )}
          </button>
        ))}
      </div>
    );
  }

  return (
    <TabsPrimitive.Root value={value} onValueChange={onValueChange} className={className}>
      <TabsPrimitive.List
        aria-label="视图切换"
        className="inline-flex w-fit max-w-full items-center gap-1 overflow-x-auto rounded-[var(--radius-panel)] border border-line bg-surface-2 p-1"
      >
        {items.map((item) => (
          <TabsPrimitive.Trigger
            key={item.id}
            value={item.id}
            disabled={item.disabled}
            className={cn(
              "inline-flex h-8 shrink-0 items-center gap-1.5 rounded-[5px] px-3 text-[12px] font-medium text-ink-2 transition-colors",
              "hover:text-ink focus-visible:outline focus-visible:outline-2 focus-visible:outline-brand",
              "data-[state=active]:bg-surface data-[state=active]:text-ink data-[state=active]:shadow-sm",
              "disabled:opacity-45",
            )}
          >
            {item.label}
            {item.count !== undefined && (
              <span className="mono rounded-full bg-surface-3 px-1.5 text-[12px] text-ink-2">{item.count}</span>
            )}
          </TabsPrimitive.Trigger>
        ))}
      </TabsPrimitive.List>
      {children}
    </TabsPrimitive.Root>
  );
}

export function TabPanel({ value, children }: { value: string; children: ReactNode }) {
  return (
    <TabsPrimitive.Content value={value} className="mt-4 focus:outline-none">
      {children}
    </TabsPrimitive.Content>
  );
}
