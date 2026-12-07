import type { ReactNode } from "react";
import * as DialogPrimitive from "@radix-ui/react-dialog";
import { X, AlertTriangle, Loader2 } from "lucide-react";
import { cn } from "../../lib/cn";
import { Button } from "./button";

export interface DialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: ReactNode;
  description?: ReactNode;
  icon?: ReactNode;
  size?: "sm" | "md" | "lg" | "xl";
  footer?: ReactNode;
  children: ReactNode;
  /** 隐藏右上角关闭按钮，由内容自己提供关闭入口。 */
  hideClose?: boolean;
  className?: string;
}

const DIALOG_SIZE = {
  sm: "max-w-md",
  md: "max-w-xl",
  lg: "max-w-3xl",
  xl: "max-w-5xl",
};

export function Dialog({
  open,
  onOpenChange,
  title,
  description,
  icon,
  size = "md",
  footer,
  children,
  hideClose,
  className,
}: DialogProps) {
  return (
    <DialogPrimitive.Root open={open} onOpenChange={onOpenChange}>
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className="overlay-backdrop fixed inset-0 z-50 bg-[var(--overlay)]" />
        <DialogPrimitive.Content
          className={cn(
            "overlay-panel fixed left-1/2 top-1/2 z-50 flex max-h-[88vh] w-[calc(100vw-2rem)] -translate-x-1/2 -translate-y-1/2 flex-col",
            "rounded-[var(--radius-overlay)] border border-line bg-surface shadow-[var(--shadow-overlay)] focus:outline-none",
            DIALOG_SIZE[size],
            className,
          )}
        >
          <header className="flex shrink-0 items-start justify-between gap-3 border-b border-line px-5 py-4">
            <div className="flex min-w-0 items-start gap-2.5">
              {icon && <span className="mt-0.5 shrink-0 text-ink-2">{icon}</span>}
              <div className="min-w-0">
                <DialogPrimitive.Title className="text-[16px] font-semibold text-ink">
                  {title}
                </DialogPrimitive.Title>
                {description && (
                  <DialogPrimitive.Description className="mt-1 text-[12px] leading-relaxed text-ink-2">
                    {description}
                  </DialogPrimitive.Description>
                )}
              </div>
            </div>
            {!hideClose && (
              <DialogPrimitive.Close asChild>
                <button
                  type="button"
                  aria-label="关闭"
                  className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-[var(--radius-control)] text-ink-2 transition-colors hover:bg-surface-2 hover:text-ink"
                >
                  <X className="h-4 w-4" />
                </button>
              </DialogPrimitive.Close>
            )}
          </header>

          <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4">{children}</div>

          {footer && (
            <footer className="flex shrink-0 flex-wrap items-center justify-end gap-2 border-t border-line bg-surface-2/50 px-5 py-3">
              {footer}
            </footer>
          )}
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
    </DialogPrimitive.Root>
  );
}

export interface DrawerProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: ReactNode;
  description?: ReactNode;
  icon?: ReactNode;
  width?: "md" | "lg";
  headerExtra?: ReactNode;
  footer?: ReactNode;
  children: ReactNode;
}

export function Drawer({
  open,
  onOpenChange,
  title,
  description,
  icon,
  width = "md",
  headerExtra,
  footer,
  children,
}: DrawerProps) {
  return (
    <DialogPrimitive.Root open={open} onOpenChange={onOpenChange}>
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className="overlay-backdrop fixed inset-0 z-40 bg-[var(--overlay)]" />
        <DialogPrimitive.Content
          className={cn(
            "drawer-panel fixed inset-y-0 right-0 z-40 flex w-full flex-col border-l border-line bg-surface shadow-[var(--shadow-overlay)] focus:outline-none",
            width === "lg" ? "sm:max-w-[680px]" : "sm:max-w-[520px]",
          )}
        >
          <header className="flex shrink-0 items-start justify-between gap-3 border-b border-line px-5 py-4">
            <div className="flex min-w-0 items-start gap-2.5">
              {icon && <span className="mt-0.5 shrink-0 text-ink-2">{icon}</span>}
              <div className="min-w-0">
                <DialogPrimitive.Title className="truncate text-[15px] font-semibold text-ink">
                  {title}
                </DialogPrimitive.Title>
                {description && (
                  <DialogPrimitive.Description className="mt-0.5 truncate text-[12px] text-ink-3">
                    {description}
                  </DialogPrimitive.Description>
                )}
              </div>
            </div>
            <div className="flex shrink-0 items-center gap-1">
              {headerExtra}
              <DialogPrimitive.Close asChild>
                <button
                  type="button"
                  aria-label="关闭"
                  className="inline-flex h-8 w-8 items-center justify-center rounded-[var(--radius-control)] text-ink-2 transition-colors hover:bg-surface-2 hover:text-ink"
                >
                  <X className="h-4 w-4" />
                </button>
              </DialogPrimitive.Close>
            </div>
          </header>

          <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4">{children}</div>

          {footer && (
            <footer className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-t border-line bg-surface-2/50 px-5 py-3">
              {footer}
            </footer>
          )}
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
    </DialogPrimitive.Root>
  );
}

export interface ConfirmDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  message: ReactNode;
  impact?: string[];
  confirmLabel?: string;
  cancelLabel?: string;
  tone?: "danger" | "warn";
  loading?: boolean;
  onConfirm: () => void | Promise<void>;
}

export function ConfirmDialog({
  open,
  onOpenChange,
  title,
  message,
  impact,
  confirmLabel = "确认",
  cancelLabel = "取消",
  tone = "danger",
  loading,
  onConfirm,
}: ConfirmDialogProps) {
  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title={title}
      icon={<AlertTriangle className={cn("h-4 w-4", tone === "warn" ? "text-warn" : "text-danger")} />}
      size="sm"
      footer={
        <>
          <Button onClick={() => onOpenChange(false)} disabled={loading}>
            {cancelLabel}
          </Button>
          <Button
            variant={tone === "warn" ? "warn" : "danger"}
            onClick={() => void onConfirm()}
            loading={loading}
            icon={loading ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : undefined}
          >
            {confirmLabel}
          </Button>
        </>
      }
    >
      <div className="space-y-3">
        <p className="text-[13px] leading-relaxed text-ink-2">{message}</p>
        {impact && impact.length > 0 && (
          <ul className="space-y-1 rounded-[var(--radius-panel)] border border-line bg-surface-2/60 px-3 py-2.5 text-[12px] text-ink-2">
            {impact.map((line) => (
              <li key={line} className="flex gap-2">
                <span aria-hidden className="text-ink-3">
                  ·
                </span>
                <span>{line}</span>
              </li>
            ))}
          </ul>
        )}
      </div>
    </Dialog>
  );
}
