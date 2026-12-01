// Charts drawn with plain elements: hatched bars with one highlighted bar, a
// stacked breakdown bar, and a sparkline. No chart library — the panel ships
// inside a single small binary.

import { useState, type ReactNode } from "react";
import { cn } from "@/lib/cn";
import type { Tone } from "./kit";

export interface BarDatum {
  label: string;
  value: number;
  /** Shown in the chip above the bar; defaults to format(value). */
  tip?: ReactNode;
}

/** Round a maximum up to a "nice" axis ceiling (1/2/2.5/5 × 10^n). */
function niceMax(v: number): number {
  if (!(v > 0)) return 1;
  const exp = Math.pow(10, Math.floor(Math.log10(v)));
  const f = v / exp;
  const step = f <= 1 ? 1 : f <= 2 ? 2 : f <= 2.5 ? 2.5 : f <= 5 ? 5 : 10;
  return step * exp;
}

/**
 * Bar chart in the dashboard style: muted hatched bars, with the focused bar
 * (hovered, else `highlight`) solid and labelled. `labelEvery` thins x labels
 * when there are many bars.
 */
export function HatchBars({
  data,
  format = (n) => String(n),
  highlight = "max",
  height = 260,
  ticks = 4,
  labelEvery = 1,
  empty = "No data yet",
}: {
  data: BarDatum[];
  format?: (n: number) => string;
  highlight?: "max" | "last" | number;
  height?: number;
  ticks?: number;
  labelEvery?: number;
  empty?: string;
}) {
  const [hover, setHover] = useState<number | null>(null);

  const peak = data.reduce((m, d) => Math.max(m, d.value), 0);
  if (data.length === 0 || peak <= 0) {
    return (
      <div className="flex items-center justify-center text-sm text-muted" style={{ height }}>
        {empty}
      </div>
    );
  }

  const max = niceMax(peak);
  const auto =
    highlight === "last"
      ? data.length - 1
      : highlight === "max"
        ? data.reduce((best, d, i) => (d.value > data[best].value ? i : best), 0)
        : highlight;
  const focus = hover ?? auto;
  const tickValues = Array.from({ length: ticks + 1 }, (_, i) => (max * (ticks - i)) / ticks);
  // Many bars need tighter gaps, or the bars themselves become slivers.
  const gap = data.length > 14 ? "gap-[1.2%]" : "gap-[3%]";

  return (
    <div className="flex gap-3" style={{ height }}>
      {/* y axis */}
      <div className="flex shrink-0 flex-col justify-between pb-7 text-right text-xs text-muted tabular-nums">
        {tickValues.map((t, i) => (
          <span key={i} className="leading-none">
            {format(t)}
          </span>
        ))}
      </div>

      <div className="relative min-w-0 flex-1">
        {/* grid lines */}
        <div className="absolute inset-x-0 bottom-7 top-0 flex flex-col justify-between">
          {tickValues.map((_, i) => (
            <div key={i} className="border-t border-border/70" />
          ))}
        </div>

        {/* bars */}
        <div className={cn("absolute inset-x-0 bottom-7 top-0 flex items-end", gap)} onMouseLeave={() => setHover(null)}>
          {data.map((d, i) => {
            const on = i === focus;
            const pct = Math.max(d.value > 0 ? 2 : 0, (d.value / max) * 100);
            return (
              <div
                key={i}
                className="relative flex h-full min-w-0 flex-1 items-end"
                onMouseEnter={() => setHover(i)}
              >
                <div
                  className={cn(
                    "relative w-full transition-all duration-300",
                    data.length > 14 ? "rounded-md" : "rounded-[10px]",
                    on ? "bg-accent shadow-glow" : "hatch",
                  )}
                  style={{ height: `${pct}%` }}
                >
                  {on && (
                    <div
                      className={cn(
                        "pointer-events-none absolute bottom-full z-10 mb-2 whitespace-nowrap rounded-lg bg-fg px-2.5 py-1.5 text-xs font-medium text-surface shadow-pop",
                        // Anchor to the chart's edge for the outer bars so the
                        // chip never hangs past it (and widens the page).
                        i < data.length * 0.25 ? "left-0" : i >= data.length * 0.75 ? "right-0" : "left-1/2 -translate-x-1/2",
                      )}
                    >
                      {d.tip ?? format(d.value)}
                    </div>
                  )}
                </div>
              </div>
            );
          })}
        </div>

        {/* x labels: centred under their bar and allowed to be wider than it */}
        <div className={cn("absolute inset-x-0 bottom-0 flex h-5 text-xs text-muted", gap)}>
          {data.map((d, i) => {
            const show = d.label !== "" && (i === focus || (i % labelEvery === 0 && Math.abs(i - focus) >= labelEvery / 2));
            return (
              <div key={i} className="relative min-w-0 flex-1">
                {show && (
                  <span
                    className={cn(
                      "absolute whitespace-nowrap",
                      i === 0 ? "left-0" : i === data.length - 1 ? "right-0" : "left-1/2 -translate-x-1/2",
                      i === focus && "font-medium text-fg",
                    )}
                  >
                    {d.label}
                  </span>
                )}
              </div>
            );
          })}
        </div>
      </div>
    </div>
  );
}

const segTones: Record<Tone, string> = {
  neutral: "bg-subtle",
  accent: "bg-accent",
  info: "bg-info",
  ok: "bg-ok",
  warn: "bg-warn",
  danger: "bg-danger",
};

export interface Segment {
  label: string;
  value: number;
  tone?: Tone;
  /** Renders hatched instead of solid (for "remaining"/"unknown"). */
  hatch?: boolean;
}

/** One tall stacked bar with a legend underneath. */
export function StackBar({ segments, empty = "Nothing to show yet" }: { segments: Segment[]; empty?: string }) {
  const total = segments.reduce((s, x) => s + Math.max(0, x.value), 0);
  if (total <= 0) return <p className="py-6 text-center text-sm text-muted">{empty}</p>;
  return (
    <div>
      <div className="flex h-12 w-full gap-0.5 overflow-hidden rounded-xl">
        {segments
          .filter((s) => s.value > 0)
          .map((s) => (
            <div
              key={s.label}
              title={`${s.label}: ${s.value}`}
              className={cn("h-full min-w-[6px] transition-all duration-500", s.hatch ? "hatch" : segTones[s.tone ?? "accent"])}
              style={{ width: `${(s.value / total) * 100}%` }}
            />
          ))}
      </div>
      <div className="mt-3.5 flex flex-wrap gap-x-4 gap-y-1.5">
        {segments.map((s) => (
          <span key={s.label} className="flex items-center gap-1.5 text-[13px] text-fg">
            <span className={cn("h-2.5 w-2.5 rounded-[3px]", s.hatch ? "hatch border border-border" : segTones[s.tone ?? "accent"])} />
            {s.label}
            <span className="text-muted tabular-nums">{s.value}</span>
          </span>
        ))}
      </div>
    </div>
  );
}

/** Tiny trend line for stat cards. */
export function Sparkline({ values, tone = "accent", className }: { values: number[]; tone?: Tone; className?: string }) {
  if (values.length < 2) return <div className={cn("h-8", className)} />;
  const w = 120;
  const h = 32;
  const min = Math.min(...values);
  const max = Math.max(...values);
  const span = max - min || 1;
  const pts = values.map((v, i) => `${(i / (values.length - 1)) * w},${h - 3 - ((v - min) / span) * (h - 6)}`);
  const stroke: Record<Tone, string> = {
    neutral: "rgb(var(--subtle))",
    accent: "rgb(var(--accent))",
    info: "rgb(var(--info))",
    ok: "rgb(var(--ok))",
    warn: "rgb(var(--warn))",
    danger: "rgb(var(--danger))",
  };
  return (
    <svg viewBox={`0 0 ${w} ${h}`} preserveAspectRatio="none" className={cn("h-8 w-full", className)} aria-hidden>
      <polyline
        points={pts.join(" ")}
        fill="none"
        stroke={stroke[tone]}
        strokeWidth="1.75"
        strokeLinecap="round"
        strokeLinejoin="round"
        vectorEffect="non-scaling-stroke"
      />
    </svg>
  );
}
