import { create } from "zustand";
import type { MetricsFrame } from "@/lib/types";

// A rolling window of live metrics frames for the dashboard chart and
// sparklines, fed by the /ws/metrics subscription mounted once in AppShell.

const MAX_POINTS = 60;

interface LiveState {
  latest: MetricsFrame | null;
  history: MetricsFrame[];
  push: (f: MetricsFrame) => void;
  reset: () => void;
}

export const useLive = create<LiveState>((set) => ({
  latest: null,
  history: [],
  push: (f) =>
    set((s) => {
      const history = [...s.history, f];
      if (history.length > MAX_POINTS) history.shift();
      return { latest: f, history };
    }),
  reset: () => set({ latest: null, history: [] }),
}));

/** One interface's rx/tx rate over the live window (bytes per second). */
export function ratesSeries(history: MetricsFrame[], iface: string) {
  return history.map((f) => {
    const r = f.metrics.rates?.[iface];
    return { ts: f.ts, rx: r?.rx_bps ?? 0, tx: r?.tx_bps ?? 0 };
  });
}
