import { forwardRef } from "react";
import type { ButtonHTMLAttributes, ReactNode } from "react";
import { Loader2 } from "lucide-react";
import { cn } from "../../lib/cn";

type Variant = "primary" | "secondary" | "ghost" | "danger" | "warn" | "link";
type Size = "sm" | "md" | "lg" | "icon" | "icon-sm";

const VARIANT: Record<Variant, string> = {
  primary:
    "border border-brand bg-brand text-on-brand hover:bg-brand/90 active:bg-brand/85",
  secondary:
    "border border-line bg-surface text-ink hover:border-line-2 hover:bg-surface-2",
  ghost:
    "border border-transparent bg-transparent text-ink-2 hover:bg-surface-2 hover:text-ink",
  danger:
    "border border-danger/35 bg-danger/10 text-danger hover:bg-danger/16",
  warn: "border border-warn/35 bg-warn/10 text-warn hover:bg-warn/16",
  link: "border border-transparent bg-transparent px-0 text-brand hover:underline",
};

const SIZE: Record<Size, string> = {
  sm: "h-8 px-2.5 text-[12px] gap-1.5",
  md: "h-9 px-3 text-[13px] gap-2",
  lg: "h-10 px-4 text-[14px] gap-2",
  icon: "h-9 w-9 justify-center",
  "icon-sm": "h-8 w-8 justify-center",
};

export interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: Variant;
  size?: Size;
  loading?: boolean;
  icon?: ReactNode;
}

export const Button = forwardRef<HTMLButtonElement, ButtonProps>(function Button(
  { className, variant = "secondary", size = "md", loading, icon, children, disabled, ...props },
  ref,
) {
  return (
    <button
      ref={ref}
      type={props.type ?? "button"}
      disabled={disabled || loading}
      className={cn(
        "inline-flex shrink-0 items-center rounded-[var(--radius-control)] font-medium transition-colors",
        "disabled:cursor-not-allowed disabled:opacity-50",
        VARIANT[variant],
        SIZE[size],
        className,
      )}
      {...props}
    >
      {loading ? <Loader2 className="h-4 w-4 animate-spin" aria-hidden /> : icon}
      {children}
    </button>
  );
});

export interface IconButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  label: string;
  variant?: Variant;
  size?: "sm" | "md";
  icon: ReactNode;
}

export const IconButton = forwardRef<HTMLButtonElement, IconButtonProps>(
  function IconButton({ label, variant = "ghost", size = "md", icon, className, ...props }, ref) {
    return (
      <button
        ref={ref}
        type={props.type ?? "button"}
        aria-label={label}
        title={label}
        className={cn(
          "inline-flex shrink-0 items-center justify-center rounded-[var(--radius-control)] border font-medium transition-colors",
          "disabled:cursor-not-allowed disabled:opacity-50",
          VARIANT[variant],
          size === "md" ? "h-9 w-9" : "h-8 w-8",
          className,
        )}
        {...props}
      >
        {icon}
      </button>
    );
  },
);
