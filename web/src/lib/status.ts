import type { ConnState } from "./types";
import type { Tone } from "@/ui/kit";

/** How each connection state reads to the user, in one place. */
const table: Record<ConnState, { label: string; tone: Tone; detail: string }> = {
  connected: { label: "Protected", tone: "ok", detail: "WiFi traffic is going through the tunnel." },
  direct: { label: "Direct", tone: "warn", detail: "No VPN: traffic uses your normal connection." },
  degraded: { label: "Degraded", tone: "warn", detail: "The engine is up but the tunnel is not answering." },
  down: { label: "Down", tone: "danger", detail: "The engine stopped unexpectedly and is restarting." },
  stopped: { label: "Stopped", tone: "neutral", detail: "The engine is stopped." },
};

export const connLabel = (s: ConnState) => table[s]?.label ?? s;
export const connTone = (s: ConnState): Tone => table[s]?.tone ?? "neutral";
export const connDetail = (s: ConnState) => table[s]?.detail ?? "";

/** Tone for a latency in milliseconds (null = never measured). */
export function delayTone(ms: number | null | undefined): Tone {
  if (ms == null) return "neutral";
  if (ms < 400) return "ok";
  if (ms < 1200) return "warn";
  return "danger";
}
