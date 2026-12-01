/** Human-readable byte size (base 1024). */
export function bytes(n: number, digits = 1): string {
  if (!n || n < 0) return "0 B";
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  let i = 0;
  while (n >= 1024 && i < units.length - 1) {
    n /= 1024;
    i++;
  }
  return `${n.toFixed(i === 0 ? 0 : digits)} ${units[i]}`;
}

/** Bits-per-second from bytes-per-second, human-readable (network convention). */
export function bitrate(bps: number): string {
  const bits = bps * 8;
  const units = ["bps", "Kbps", "Mbps", "Gbps"];
  let i = 0;
  let v = bits;
  while (v >= 1000 && i < units.length - 1) {
    v /= 1000;
    i++;
  }
  return `${v.toFixed(i === 0 ? 0 : 1)} ${units[i]}`;
}

/** Compact uptime like "2d 3h 15m". */
export function uptime(seconds: number): string {
  if (!seconds) return "—";
  const d = Math.floor(seconds / 86400);
  const h = Math.floor((seconds % 86400) / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  const parts: string[] = [];
  if (d) parts.push(`${d}d`);
  if (h) parts.push(`${h}h`);
  parts.push(`${m}m`);
  return parts.join(" ");
}

/** Relative time like "2m ago" from a unix-seconds timestamp. */
export function ago(unix: number | null | undefined): string {
  if (!unix) return "never";
  const s = Math.max(0, Math.floor(Date.now() / 1000 - unix));
  if (s < 60) return `${s}s ago`;
  if (s < 3600) return `${Math.floor(s / 60)}m ago`;
  if (s < 86400) return `${Math.floor(s / 3600)}h ago`;
  return `${Math.floor(s / 86400)}d ago`;
}

/** Absolute local time for tooltips. */
export function absTime(unix: number | null | undefined): string {
  if (!unix) return "—";
  return new Date(unix * 1000).toLocaleString();
}

/** Color class for a latency value (green/amber/red thresholds). */
export function delayColor(ms: number | null | undefined): string {
  if (ms == null) return "text-muted";
  if (ms < 150) return "text-ok";
  if (ms < 400) return "text-warn";
  return "text-danger";
}

const FLAG_OFFSET = 127397; // 'A' regional-indicator base
/** Best-effort: strip a leading flag emoji off a server name for compact rows. */
export function nameWithoutFlag(name: string): string {
  return name.replace(/^[\u{1F1E6}-\u{1F1FF}]{2}\s*/u, "").trim() || name;
}
export { FLAG_OFFSET };

/** A byte rate split into number and unit, for big stat values. */
export function rateParts(bytesPerSec: number): { value: string; unit: string } {
  const [value, unit] = bitrate(bytesPerSec).split(" ");
  return { value, unit };
}

/** Short clock time for chart labels, e.g. "14:05". */
export function clock(unix: number): string {
  return new Date(unix * 1000).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hour12: false });
}
