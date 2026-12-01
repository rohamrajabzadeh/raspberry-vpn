// The panel's UI kit: small, dependency-free primitives that every page is
// built from. Colors come from CSS variables (see index.css), so each
// component works in both themes without theme-specific classes.

import {
  forwardRef,
  type ButtonHTMLAttributes,
  type HTMLAttributes,
  type InputHTMLAttributes,
  type LabelHTMLAttributes,
  type ReactNode,
  type SelectHTMLAttributes,
  type TdHTMLAttributes,
  type TextareaHTMLAttributes,
  type ThHTMLAttributes,
} from "react";
import { ArrowRight, Loader2 } from "lucide-react";
import { cn } from "@/lib/cn";

export type Tone = "neutral" | "accent" | "info" | "ok" | "warn" | "danger";

/* ------------------------------------------------------------------ Card */

export function Card({ className, ...props }: HTMLAttributes<HTMLDivElement>) {
  return <div className={cn("rounded-2xl border border-border bg-surface shadow-card", className)} {...props} />;
}

export function CardHeader({
  title,
  subtitle,
  action,
  divider = true,
  className,
}: {
  title: ReactNode;
  subtitle?: ReactNode;
  action?: ReactNode;
  divider?: boolean;
  className?: string;
}) {
  return (
    <div
      className={cn(
        "flex flex-wrap items-center justify-between gap-x-4 gap-y-2 px-5 py-4",
        divider && "border-b border-border",
        className,
      )}
    >
      <div className="min-w-0">
        <h3 className="text-[15px] font-semibold tracking-[-0.01em] text-fg">{title}</h3>
        {subtitle && <p className="mt-0.5 text-[13px] text-muted">{subtitle}</p>}
      </div>
      {action && <div className="flex shrink-0 items-center gap-2">{action}</div>}
    </div>
  );
}

export function CardBody({ className, ...props }: HTMLAttributes<HTMLDivElement>) {
  return <div className={cn("p-5", className)} {...props} />;
}

/* ---------------------------------------------------------------- Button */

type Variant = "primary" | "secondary" | "ghost" | "danger";
type Size = "sm" | "md" | "icon" | "icon-sm";

interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: Variant;
  size?: Size;
  loading?: boolean;
}

const buttonVariants: Record<Variant, string> = {
  primary: "bg-accent text-accent-fg shadow-xs hover:brightness-110 active:brightness-95",
  secondary: "border border-border bg-surface text-fg shadow-xs hover:bg-elevated",
  ghost: "text-muted hover:bg-elevated hover:text-fg",
  danger: "bg-danger/10 text-danger hover:bg-danger/15",
};

const buttonSizes: Record<Size, string> = {
  sm: "h-9 gap-1.5 rounded-lg px-3 text-[13px]",
  md: "h-10 gap-2 rounded-xl px-4 text-sm",
  icon: "h-10 w-10 rounded-xl",
  "icon-sm": "h-9 w-9 rounded-lg",
};

export const Button = forwardRef<HTMLButtonElement, ButtonProps>(
  ({ className, variant = "primary", size = "md", loading, disabled, children, type = "button", ...props }, ref) => (
    <button
      ref={ref}
      type={type}
      disabled={disabled || loading}
      className={cn(
        "inline-flex shrink-0 select-none items-center justify-center whitespace-nowrap font-medium transition",
        "disabled:pointer-events-none disabled:opacity-50",
        buttonVariants[variant],
        buttonSizes[size],
        className,
      )}
      {...props}
    >
      {loading && <Loader2 className="h-4 w-4 animate-spin" />}
      {children}
    </button>
  ),
);
Button.displayName = "Button";

/** Full-width bordered row used as a card footer link ("View all →"). */
export function LinkRow({ children, onClick, className }: { children: ReactNode; onClick?: () => void; className?: string }) {
  return (
    <button
      type="button"
      onClick={onClick}
      className={cn(
        "group flex h-10 w-full items-center justify-between rounded-xl border border-border bg-surface px-3.5",
        "text-[13px] text-muted shadow-xs transition hover:bg-elevated hover:text-fg",
        className,
      )}
    >
      <span className="truncate">{children}</span>
      <ArrowRight className="h-4 w-4 shrink-0 transition-transform group-hover:translate-x-0.5" />
    </button>
  );
}

/* ----------------------------------------------------------------- Badge */

const badgeTones: Record<Tone, string> = {
  neutral: "bg-elevated text-muted",
  accent: "bg-accent/10 text-accent",
  info: "bg-info/10 text-info",
  ok: "bg-ok/10 text-ok",
  warn: "bg-warn/10 text-warn",
  danger: "bg-danger/10 text-danger",
};

const dotTones: Record<Tone, string> = {
  neutral: "bg-subtle",
  accent: "bg-accent",
  info: "bg-info",
  ok: "bg-ok",
  warn: "bg-warn",
  danger: "bg-danger",
};

export function Badge({
  tone = "neutral",
  dot,
  children,
  className,
}: {
  tone?: Tone;
  dot?: boolean;
  children: ReactNode;
  className?: string;
}) {
  return (
    <span
      className={cn(
        "inline-flex items-center gap-1.5 whitespace-nowrap rounded-full px-2 py-0.5 text-[11.5px] font-medium",
        badgeTones[tone],
        className,
      )}
    >
      {dot && <span className={cn("h-1.5 w-1.5 rounded-full", dotTones[tone])} />}
      {children}
    </span>
  );
}

export function Dot({ tone = "neutral", pulse, className }: { tone?: Tone; pulse?: boolean; className?: string }) {
  return (
    <span className={cn("relative inline-flex h-2 w-2", className)}>
      {pulse && <span className={cn("absolute inline-flex h-full w-full animate-ping rounded-full opacity-60", dotTones[tone])} />}
      <span className={cn("relative inline-flex h-2 w-2 rounded-full", dotTones[tone])} />
    </span>
  );
}

/* ----------------------------------------------------------------- Forms */

const fieldBase =
  "w-full rounded-xl border border-border bg-surface px-3 text-sm text-fg shadow-xs transition " +
  "placeholder:text-subtle hover:border-subtle/60 focus:border-accent/60 focus:outline-none " +
  "focus:ring-4 focus:ring-accent/10 disabled:cursor-not-allowed disabled:opacity-60";

export const Input = forwardRef<HTMLInputElement, InputHTMLAttributes<HTMLInputElement>>(
  ({ className, ...props }, ref) => <input ref={ref} className={cn(fieldBase, "h-10", className)} {...props} />,
);
Input.displayName = "Input";

export const Textarea = forwardRef<HTMLTextAreaElement, TextareaHTMLAttributes<HTMLTextAreaElement>>(
  ({ className, ...props }, ref) => (
    <textarea ref={ref} className={cn(fieldBase, "resize-none py-2.5 leading-relaxed", className)} {...props} />
  ),
);
Textarea.displayName = "Textarea";

export const Select = forwardRef<HTMLSelectElement, SelectHTMLAttributes<HTMLSelectElement>>(
  ({ className, children, ...props }, ref) => (
    <select
      ref={ref}
      className={cn(
        fieldBase,
        "h-10 appearance-none bg-[length:16px] bg-[right_0.7rem_center] bg-no-repeat pr-9",
        "bg-[url('data:image/svg+xml;utf8,<svg%20xmlns=%22http://www.w3.org/2000/svg%22%20viewBox=%220%200%2024%2024%22%20fill=%22none%22%20stroke=%22%238b8fa3%22%20stroke-width=%222%22%20stroke-linecap=%22round%22%20stroke-linejoin=%22round%22><path%20d=%22m6%209%206%206%206-6%22/></svg>')]",
        className,
      )}
      {...props}
    >
      {children}
    </select>
  ),
);
Select.displayName = "Select";

export function Label({ className, ...props }: LabelHTMLAttributes<HTMLLabelElement>) {
  return <label className={cn("mb-1.5 block text-[13px] font-medium text-fg", className)} {...props} />;
}

/**
 * Label + control + optional hint/error, so pages don't hand-roll spacing.
 * Pass `group` when the control is not a single input (a segmented switch, a
 * read-only value): a <label> would forward clicks on its text to the first
 * button inside.
 */
export function Field({
  label,
  hint,
  error,
  children,
  className,
  group,
}: {
  label: ReactNode;
  hint?: ReactNode;
  error?: ReactNode;
  children: ReactNode;
  className?: string;
  group?: boolean;
}) {
  const Wrap = group ? "div" : "label";
  return (
    <Wrap className={cn("block", className)}>
      <span className="mb-1.5 block text-[13px] font-medium text-fg">{label}</span>
      {children}
      {error ? (
        <span className="mt-1.5 block text-xs text-danger">{error}</span>
      ) : (
        hint && <span className="mt-1.5 block text-xs text-muted">{hint}</span>
      )}
    </Wrap>
  );
}

export function Switch({
  checked,
  onChange,
  disabled,
  label,
}: {
  checked: boolean;
  onChange: (v: boolean) => void;
  disabled?: boolean;
  label?: string;
}) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      aria-label={label}
      disabled={disabled}
      onClick={() => onChange(!checked)}
      className={cn(
        "relative inline-flex h-6 w-10 shrink-0 items-center rounded-full transition-colors",
        // Invisible padding widens the touch target to 36px without changing the look.
        "before:absolute before:-inset-1.5 before:content-['']",
        "disabled:cursor-not-allowed disabled:opacity-50",
        checked ? "bg-accent" : "bg-border",
      )}
    >
      <span
        className={cn(
          "inline-block h-[18px] w-[18px] rounded-full bg-white shadow-sm transition-transform",
          checked ? "translate-x-[19px]" : "translate-x-[3px]",
        )}
      />
    </button>
  );
}

/** A setting row: title + description on the left, a control on the right. */
export function SettingRow({
  title,
  description,
  children,
  className,
}: {
  title: ReactNode;
  description?: ReactNode;
  children: ReactNode;
  className?: string;
}) {
  return (
    <div className={cn("flex items-center justify-between gap-4 py-3.5", className)}>
      <div className="min-w-0">
        <div className="text-sm font-medium text-fg">{title}</div>
        {description && <div className="mt-0.5 text-[13px] leading-snug text-muted">{description}</div>}
      </div>
      <div className="shrink-0">{children}</div>
    </div>
  );
}

export function Segmented<T extends string>({
  value,
  onChange,
  options,
  className,
}: {
  value: T;
  onChange: (v: T) => void;
  options: { value: T; label: ReactNode }[];
  className?: string;
}) {
  return (
    <div className={cn("inline-flex max-w-full overflow-x-auto rounded-xl border border-border bg-elevated p-1", className)}>
      {options.map((o) => (
        <button
          key={o.value}
          type="button"
          onClick={() => onChange(o.value)}
          aria-pressed={value === o.value}
          className={cn(
            "whitespace-nowrap rounded-lg px-3.5 py-1.5 text-[13px] font-medium transition",
            value === o.value ? "bg-surface text-fg shadow-xs" : "text-muted hover:text-fg",
          )}
        >
          {o.label}
        </button>
      ))}
    </div>
  );
}

/* -------------------------------------------------------------- Feedback */

export function Spinner({ className }: { className?: string }) {
  return <Loader2 className={cn("h-5 w-5 animate-spin text-muted", className)} />;
}

export function PageLoader() {
  return (
    <div className="flex h-64 items-center justify-center">
      <Spinner className="h-6 w-6" />
    </div>
  );
}

export function EmptyState({
  icon,
  title,
  description,
  action,
  className,
}: {
  icon?: ReactNode;
  title: string;
  description?: string;
  action?: ReactNode;
  className?: string;
}) {
  return (
    <div className={cn("flex flex-col items-center justify-center px-4 py-10 text-center", className)}>
      {icon && (
        <div className="mb-3 flex h-11 w-11 items-center justify-center rounded-2xl border border-border bg-elevated text-muted">
          {icon}
        </div>
      )}
      <p className="text-sm font-medium text-fg">{title}</p>
      {description && <p className="mt-1 max-w-sm text-[13px] text-muted">{description}</p>}
      {action && <div className="mt-4">{action}</div>}
    </div>
  );
}

const noticeTones: Record<Tone, string> = {
  neutral: "border-border bg-elevated text-muted",
  accent: "border-accent/20 bg-accent/5 text-accent",
  info: "border-info/20 bg-info/5 text-info",
  ok: "border-ok/20 bg-ok/5 text-ok",
  warn: "border-warn/25 bg-warn/5 text-warn",
  danger: "border-danger/25 bg-danger/5 text-danger",
};

export function Notice({ tone = "neutral", icon, children }: { tone?: Tone; icon?: ReactNode; children: ReactNode }) {
  return (
    <div className={cn("flex items-start gap-2.5 rounded-xl border px-3.5 py-3 text-[13px] leading-snug", noticeTones[tone])}>
      {icon && <span className="mt-px shrink-0">{icon}</span>}
      <div className="min-w-0 text-fg/90">{children}</div>
    </div>
  );
}

const barTones: Record<Tone, string> = {
  neutral: "bg-subtle",
  accent: "bg-accent",
  info: "bg-info",
  ok: "bg-ok",
  warn: "bg-warn",
  danger: "bg-danger",
};

export function Progress({ value, tone = "info", className }: { value: number; tone?: Tone; className?: string }) {
  const pct = Math.max(0, Math.min(100, Number.isFinite(value) ? value : 0));
  return (
    <div
      className={cn("h-1.5 w-full overflow-hidden rounded-full bg-elevated", className)}
      role="progressbar"
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={Math.round(pct)}
    >
      <div className={cn("h-full rounded-full transition-[width] duration-500", barTones[tone])} style={{ width: `${pct}%` }} />
    </div>
  );
}

/* ------------------------------------------------------------- Bits/bobs */

export function IconChip({ children, tone = "neutral", className }: { children: ReactNode; tone?: Tone; className?: string }) {
  const tones: Record<Tone, string> = {
    neutral: "border-border bg-surface text-fg",
    accent: "border-accent/20 bg-accent/10 text-accent",
    info: "border-info/20 bg-info/10 text-info",
    ok: "border-ok/20 bg-ok/10 text-ok",
    warn: "border-warn/20 bg-warn/10 text-warn",
    danger: "border-danger/20 bg-danger/10 text-danger",
  };
  return (
    <span className={cn("flex h-9 w-9 shrink-0 items-center justify-center rounded-xl border shadow-xs", tones[tone], className)}>
      {children}
    </span>
  );
}

/** Two-letter chip for a named thing (a client, a server) — like an avatar. */
export function Initials({ name, online, className }: { name: string; online?: boolean; className?: string }) {
  const letters =
    name
      .replace(/[^\p{L}\p{N}\s-]/gu, " ")
      .trim()
      .split(/[\s-]+/)
      .filter(Boolean)
      .slice(0, 2)
      .map((w) => w[0])
      .join("")
      .toUpperCase() || "?";
  return (
    <span
      className={cn(
        "relative flex h-10 w-10 shrink-0 items-center justify-center rounded-full bg-elevated text-[13px] font-semibold text-fg",
        className,
      )}
    >
      {letters.length === 1 ? letters : letters.slice(0, 2)}
      {online !== undefined && (
        <span
          className={cn(
            "absolute bottom-0 right-0 h-2.5 w-2.5 rounded-full border-2 border-surface",
            online ? "bg-ok" : "bg-subtle",
          )}
        />
      )}
    </span>
  );
}

export function Kbd({ children }: { children: ReactNode }) {
  return (
    <kbd className="inline-flex h-6 min-w-6 items-center justify-center rounded-md border border-border bg-elevated px-1.5 font-sans text-[11px] font-medium text-muted">
      {children}
    </kbd>
  );
}

export function PageHeader({ title, description, actions }: { title: ReactNode; description?: ReactNode; actions?: ReactNode }) {
  return (
    <div className="flex flex-wrap items-end justify-between gap-3">
      <div className="min-w-0">
        <h1 className="text-xl font-semibold tracking-[-0.02em] text-fg">{title}</h1>
        {description && <p className="mt-1 text-sm text-muted">{description}</p>}
      </div>
      {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
    </div>
  );
}

/** The dashboard-style stat card: icon chip + label, big value, a footer. */
export function StatCard({
  icon,
  label,
  badge,
  value,
  unit,
  footer,
  className,
}: {
  icon: ReactNode;
  label: string;
  badge?: ReactNode;
  value: ReactNode;
  unit?: ReactNode;
  footer?: ReactNode;
  className?: string;
}) {
  return (
    <Card className={cn("flex flex-col gap-4 p-5", className)}>
      <div className="flex items-center gap-3">
        <IconChip>{icon}</IconChip>
        <span className="min-w-0 truncate text-sm font-medium text-muted">{label}</span>
        {badge && <span className="ml-auto shrink-0">{badge}</span>}
      </div>
      <div className="flex min-w-0 items-baseline gap-1.5">
        <span className="truncate text-[2rem] font-semibold leading-none tracking-[-0.03em] text-fg tabular-nums">{value}</span>
        {unit && <span className="shrink-0 text-sm font-medium text-muted">{unit}</span>}
      </div>
      {footer && <div className="mt-auto">{footer}</div>}
    </Card>
  );
}

/* ----------------------------------------------------------------- Table */

export function Table({ className, children }: { className?: string; children: ReactNode }) {
  return (
    <div className={cn("scroll-thin overflow-x-auto", className)}>
      <table className="w-full border-separate border-spacing-0 text-sm">{children}</table>
    </div>
  );
}

export function Th({ className, ...props }: ThHTMLAttributes<HTMLTableCellElement>) {
  return (
    <th
      className={cn(
        "sticky top-0 z-10 whitespace-nowrap bg-elevated px-3 py-2.5 text-left text-[13px] font-medium text-muted",
        "first:rounded-l-xl first:pl-4 last:rounded-r-xl last:pr-4",
        className,
      )}
      {...props}
    />
  );
}

export function Td({ className, ...props }: TdHTMLAttributes<HTMLTableCellElement>) {
  return (
    <td
      className={cn("border-b border-border px-3 py-3 align-middle first:pl-4 last:pr-4 group-last:border-b-0", className)}
      {...props}
    />
  );
}

export function Tr({ className, active, ...props }: HTMLAttributes<HTMLTableRowElement> & { active?: boolean }) {
  return <tr className={cn("group transition-colors hover:bg-elevated/50", active && "bg-accent/5", className)} {...props} />;
}
