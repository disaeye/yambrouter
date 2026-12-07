import { cloneElement, forwardRef, isValidElement, useId } from "react";
import type {
  InputHTMLAttributes,
  ReactElement,
  ReactNode,
  SelectHTMLAttributes,
  TextareaHTMLAttributes,
} from "react";
import * as CheckboxPrimitive from "@radix-ui/react-checkbox";
import * as SwitchPrimitive from "@radix-ui/react-switch";
import { Check } from "lucide-react";
import { cn } from "../../lib/cn";

const CONTROL =
  "w-full rounded-[var(--radius-control)] border border-line bg-surface text-ink placeholder:text-ink-3 " +
  "transition-colors hover:border-line-2 focus:border-brand focus:outline-none focus-visible:outline focus-visible:outline-2 focus-visible:outline-brand/40 " +
  "disabled:cursor-not-allowed disabled:bg-surface-2 disabled:text-ink-3";

export const Input = forwardRef<HTMLInputElement, InputHTMLAttributes<HTMLInputElement>>(
  function Input({ className, ...props }, ref) {
    return <input ref={ref} className={cn(CONTROL, "h-9 px-3 text-[13px]", className)} {...props} />;
  },
);

export const Textarea = forwardRef<HTMLTextAreaElement, TextareaHTMLAttributes<HTMLTextAreaElement>>(
  function Textarea({ className, ...props }, ref) {
    return (
      <textarea
        ref={ref}
        className={cn(CONTROL, "min-h-24 px-3 py-2 text-[13px] leading-relaxed", className)}
        {...props}
      />
    );
  },
);

export const Select = forwardRef<HTMLSelectElement, SelectHTMLAttributes<HTMLSelectElement>>(
  function Select({ className, children, ...props }, ref) {
    return (
      <select
        ref={ref}
        className={cn(CONTROL, "h-9 px-2.5 text-[13px] [appearance:auto]", className)}
        {...props}
      >
        {children}
      </select>
    );
  },
);

export interface FormFieldProps {
  label: ReactNode;
  htmlFor?: string;
  required?: boolean;
  hint?: ReactNode;
  error?: ReactNode;
  children: ReactNode;
  className?: string;
}

export function FormField({ label, htmlFor, required, hint, error, children, className }: FormFieldProps) {
  const generated = useId();
  const fieldId = htmlFor ?? generated;
  // Associate the label with the control even when the caller did not pass an
  // id. A label that points at nothing is a real accessibility defect, and
  // every form in the console would otherwise have to repeat the id.
  const control =
    isValidElement(children) && (children.props as { id?: string }).id === undefined
      ? cloneElement(children as ReactElement<{ id?: string; "aria-required"?: boolean }>, {
          id: fieldId,
          ...(required ? { "aria-required": true } : {}),
        })
      : children;

  return (
    <div className={cn("space-y-1.5", className)}>
      <label htmlFor={fieldId} className="block text-[12px] font-medium text-ink-2">
        {label}
        {required && (
          <span aria-hidden="true" className="ml-1 text-danger">
            *
          </span>
        )}
      </label>
      {control}
      {error ? (
        <p className="text-[12px] text-danger" role="alert">
          {error}
        </p>
      ) : hint ? (
        <p className="text-[12px] text-ink-3">{hint}</p>
      ) : null}
    </div>
  );
}

export interface FormSectionProps {
  id?: string;
  title: string;
  description?: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
  className?: string;
}

export function FormSection({ id, title, description, actions, children, className }: FormSectionProps) {
  return (
    <section id={id} className={cn("rounded-[var(--radius-panel)] border border-line bg-surface", className)}>
      <header className="flex flex-wrap items-start justify-between gap-3 border-b border-line px-5 py-3.5">
        <div className="min-w-0">
          <h2 className="text-[16px] font-semibold text-ink">{title}</h2>
          {description && <p className="mt-0.5 text-[12px] text-ink-3">{description}</p>}
        </div>
        {actions}
      </header>
      <div className="space-y-4 p-5">{children}</div>
    </section>
  );
}

export interface CheckboxProps {
  checked: boolean;
  onCheckedChange: (checked: boolean) => void;
  label: ReactNode;
  description?: ReactNode;
  disabled?: boolean;
  id?: string;
  className?: string;
}

export function Checkbox({ checked, onCheckedChange, label, description, disabled, id, className }: CheckboxProps) {
  const generated = useId();
  const fieldId = id ?? generated;
  return (
    <div className={cn("flex items-start gap-2.5", className)}>
      <CheckboxPrimitive.Root
        id={fieldId}
        checked={checked}
        onCheckedChange={(value) => onCheckedChange(value === true)}
        disabled={disabled}
        className={cn(
          "mt-0.5 flex h-4 w-4 shrink-0 items-center justify-center rounded border border-line-2 bg-surface",
          "data-[state=checked]:border-brand data-[state=checked]:bg-brand data-[state=checked]:text-on-brand",
          "focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-brand",
          "disabled:opacity-50",
        )}
      >
        <CheckboxPrimitive.Indicator>
          <Check className="h-3 w-3" strokeWidth={3} />
        </CheckboxPrimitive.Indicator>
      </CheckboxPrimitive.Root>
      <div className="min-w-0">
        <label htmlFor={fieldId} className="block text-[13px] text-ink">
          {label}
        </label>
        {description && <p className="text-[12px] text-ink-3">{description}</p>}
      </div>
    </div>
  );
}

export interface SwitchProps {
  checked: boolean;
  onCheckedChange: (checked: boolean) => void;
  label: string;
  description?: ReactNode;
  disabled?: boolean;
  id?: string;
}

export function Switch({ checked, onCheckedChange, label, description, disabled, id }: SwitchProps) {
  const generated = useId();
  const fieldId = id ?? generated;
  return (
    <div className="flex items-start justify-between gap-4">
      <div className="min-w-0">
        <label htmlFor={fieldId} className="block text-[13px] font-medium text-ink">
          {label}
        </label>
        {description && <p className="mt-0.5 text-[12px] text-ink-3">{description}</p>}
      </div>
      <SwitchPrimitive.Root
        id={fieldId}
        checked={checked}
        onCheckedChange={onCheckedChange}
        disabled={disabled}
        className={cn(
          "relative h-5 w-9 shrink-0 rounded-full border border-line-2 bg-surface-3 transition-colors",
          "data-[state=checked]:border-brand data-[state=checked]:bg-brand",
          "focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-brand",
          "disabled:opacity-50",
        )}
      >
        <SwitchPrimitive.Thumb
          className={cn(
            "block h-3.5 w-3.5 translate-x-[3px] rounded-full bg-white shadow transition-transform",
            "data-[state=checked]:translate-x-[19px] data-[state=checked]:bg-[var(--on-brand)]",
          )}
        />
      </SwitchPrimitive.Root>
    </div>
  );
}
