import { useMemo, useState } from "react";
import { useNavigate } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { ArrowDownUp, ArrowLeftRight, Cpu, Play, Power, RotateCw, ShieldCheck, Users } from "lucide-react";
import { api } from "@/lib/api";
import { useLive, ratesSeries } from "@/store/live";
import { ago, bitrate, bytes, clock, rateParts, uptime } from "@/lib/format";
import { eventLabel } from "@/lib/events";
import { connDetail, connLabel, connTone, delayTone } from "@/lib/status";
import {
  Badge,
  Button,
  Card,
  CardBody,
  CardHeader,
  EmptyState,
  Initials,
  LinkRow,
  Progress,
  Segmented,
  StatCard,
  Table,
  Td,
  Th,
  Tr,
  type Tone,
} from "@/ui/kit";
import { HatchBars, Sparkline, StackBar, type BarDatum } from "@/ui/charts";
import { useToast } from "@/ui/overlay";
import type { Server } from "@/lib/types";

type Range = "live" | "1" | "24";

export default function Dashboard() {
  const navigate = useNavigate();
  const { toast } = useToast();
  const latest = useLive((s) => s.latest);
  const history = useLive((s) => s.history);
  const [range, setRange] = useState<Range>("live");
  const [busy, setBusy] = useState("");

  const conn = useQuery({ queryKey: ["connection"], queryFn: api.connection, refetchInterval: 5000 });
  const servers = useQuery({ queryKey: ["servers"], queryFn: () => api.listServers(), refetchInterval: 30_000 });
  const chain = useQuery({ queryKey: ["chain"], queryFn: api.getChain, refetchInterval: 10_000 });
  const clients = useQuery({ queryKey: ["wifiClients"], queryFn: api.wifiClients, refetchInterval: 5000 });
  const events = useQuery({ queryKey: ["events", 7], queryFn: () => api.events(7), refetchInterval: 8000 });
  const past = useQuery({
    queryKey: ["metricsHistory", range],
    queryFn: () => api.metricsHistory(Number(range)),
    enabled: range !== "live",
    refetchInterval: 60_000,
  });

  const m = latest?.metrics;
  const state = latest?.state ?? conn.data?.status.state ?? "stopped";
  const activeTag = latest?.active_tag ?? conn.data?.status.active_tag ?? "";
  const tun = ratesSeries(history, "tun0");
  const now = tun[tun.length - 1];
  const down = rateParts(now?.rx ?? 0);

  const run = async (key: string, fn: () => Promise<unknown>, ok: string) => {
    setBusy(key);
    try {
      await fn();
      toast("success", ok);
      conn.refetch();
    } catch (e) {
      toast("error", (e as Error).message);
    } finally {
      setBusy("");
    }
  };

  const list = servers.data ?? [];
  const hops = useMemo(() => routeHops(activeTag, list, chain.data), [activeTag, list, chain.data]);
  const health = useMemo(() => serverHealth(list), [list]);

  const bars: BarDatum[] = useMemo(() => {
    if (range === "live") {
      // 60 one-second frames → 20 bars of 3 s each.
      const out: BarDatum[] = [];
      for (let i = 0; i < tun.length; i += 3) {
        const chunk = tun.slice(i, i + 3);
        const rx = chunk.reduce((s, p) => s + p.rx, 0) / chunk.length;
        const tx = chunk.reduce((s, p) => s + p.tx, 0) / chunk.length;
        const age = Math.max(0, Math.round((tun[tun.length - 1].ts - chunk[chunk.length - 1].ts)));
        out.push({ label: age === 0 ? "now" : `-${age}s`, value: rx, tip: `↓ ${bitrate(rx)}  ↑ ${bitrate(tx)}` });
      }
      // Always 20 slots, newest at the right, so the first seconds after
      // opening the page don't render as two page-wide bars.
      while (out.length < 20) out.unshift({ label: "", value: 0 });
      return out;
    }
    const samples = past.data ?? [];
    const buckets = 24;
    const span = Number(range) * 3600;
    const start = Math.floor(Date.now() / 1000) - span;
    const size = span / buckets;
    const sums = Array.from({ length: buckets }, () => ({ rx: 0, tx: 0 }));
    for (const s of samples) {
      const i = Math.floor((s.ts - start) / size);
      if (i >= 0 && i < buckets) {
        sums[i].rx += s.tun_rx;
        sums[i].tx += s.tun_tx;
      }
    }
    return sums.map((b, i) => ({
      label: clock(start + i * size),
      value: b.rx,
      tip: `↓ ${bytes(b.rx)}  ↑ ${bytes(b.tx)}`,
    }));
  }, [range, tun, past.data]);

  return (
    <div className="space-y-5">
      {/* Stat row */}
      <div className="grid grid-cols-1 gap-5 sm:grid-cols-2 xl:grid-cols-4">
        <StatCard
          icon={<ShieldCheck className="h-[18px] w-[18px]" />}
          label="Connection"
          badge={
            <Badge tone={connTone(state)} dot>
              {state === "connected" ? "Active" : connLabel(state)}
            </Badge>
          }
          value={connLabel(state)}
          footer={
            <p className="truncate text-[13px] text-muted" title={connDetail(state)}>
              {hops.length > 0 ? hops.map((h) => h.name).join(" → ") : connDetail(state)}
            </p>
          }
        />
        <StatCard
          icon={<Users className="h-[18px] w-[18px]" />}
          label="WiFi clients"
          value={latest?.clients_count ?? clients.data?.length ?? 0}
          footer={<LinkRow onClick={() => navigate("/network")}>View devices</LinkRow>}
        />
        <StatCard
          icon={<ArrowDownUp className="h-[18px] w-[18px]" />}
          label="Tunnel download"
          value={down.value}
          unit={down.unit}
          footer={
            <div>
              <Sparkline values={tun.map((p) => p.rx)} tone="info" />
              <p className="mt-1 text-[13px] text-muted">Upload {bitrate(now?.tx ?? 0)}</p>
            </div>
          }
        />
        <StatCard
          icon={<Cpu className="h-[18px] w-[18px]" />}
          label="Device load"
          badge={m ? <Badge tone={tempTone(m.temp_c)}>{m.temp_c.toFixed(0)}°C</Badge> : undefined}
          value={(m?.cpu_percent ?? 0).toFixed(0)}
          unit="% CPU"
          footer={
            <div>
              <div className="mb-1.5 flex items-center justify-between text-[13px]">
                <span className="font-medium text-fg">Memory</span>
                <span className="text-muted tabular-nums">{(m?.mem_percent ?? 0).toFixed(0)}%</span>
              </div>
              <Progress value={m?.mem_percent ?? 0} tone={loadTone(m?.mem_percent)} />
            </div>
          }
        />
      </div>

      {/* Chart + side column */}
      <div className="grid grid-cols-1 gap-5 xl:grid-cols-3">
        <Card className="xl:col-span-2">
          <CardHeader
            title="Tunnel traffic"
            subtitle={range === "live" ? "Download rate over the last minute" : "Data downloaded through the tunnel"}
            action={
              <Segmented
                value={range}
                onChange={setRange}
                options={[
                  { value: "live", label: "Live" },
                  { value: "1", label: "1 hour" },
                  { value: "24", label: "24 hours" },
                ]}
              />
            }
          />
          <CardBody>
            <HatchBars
              data={bars}
              format={range === "live" ? bitrate : (n) => bytes(n, 0)}
              highlight={range === "live" ? "last" : "max"}
              labelEvery={range === "live" ? 5 : 4}
              height={340}
              empty={range === "live" ? "Waiting for traffic…" : "No traffic recorded in this period"}
            />
          </CardBody>
        </Card>

        <div className="flex flex-col gap-5">
          <Card>
            <CardHeader
              title="Active route"
              action={
                <Badge tone={connTone(state)} dot>
                  {hops.length > 1 ? `${hops.length} hops` : connLabel(state)}
                </Badge>
              }
            />
            <CardBody className="space-y-4">
              {hops.length > 0 ? (
                <div className="space-y-1">
                  {hops.map((h, i) => (
                    <div key={i} className="flex items-center gap-3 rounded-xl px-2 py-2 first:bg-elevated/60">
                      <Initials name={h.name} online={state === "connected"} />
                      <div className="min-w-0 flex-1">
                        <div className="truncate text-sm font-semibold text-fg">{h.name}</div>
                        <div className="truncate text-[13px] text-muted">{h.detail}</div>
                      </div>
                      {h.delay != null && (
                        <Badge tone={delayTone(h.delay)} className="tabular-nums">
                          {h.delay} ms
                        </Badge>
                      )}
                    </div>
                  ))}
                </div>
              ) : (
                <p className="py-2 text-sm text-muted">{connDetail(state)}</p>
              )}
              <div className="flex flex-wrap gap-2">
                <Button variant="secondary" size="sm" onClick={() => navigate("/servers")}>
                  <ArrowLeftRight className="h-4 w-4" /> Switch
                </Button>
                {state === "stopped" ? (
                  <Button size="sm" loading={busy === "start"} onClick={() => run("start", api.connStart, "Engine started")}>
                    <Play className="h-4 w-4" /> Start
                  </Button>
                ) : (
                  <>
                    <Button
                      variant="secondary"
                      size="sm"
                      loading={busy === "restart"}
                      onClick={() => run("restart", api.connRestart, "Engine restarted")}
                    >
                      <RotateCw className="h-4 w-4" /> Restart
                    </Button>
                    <Button variant="ghost" size="sm" loading={busy === "stop"} onClick={() => run("stop", api.connStop, "Engine stopped")}>
                      <Power className="h-4 w-4" /> Stop
                    </Button>
                  </>
                )}
              </div>
            </CardBody>
          </Card>

          <Card className="flex-1">
            <CardHeader title="Server health" subtitle="From the latest delay tests" />
            <CardBody>
              <StackBar segments={health} empty="Add servers to see their health" />
            </CardBody>
          </Card>
        </div>
      </div>

      {/* Activity + devices */}
      <div className="grid grid-cols-1 gap-5 xl:grid-cols-3">
        <Card className="xl:col-span-2">
          <CardHeader
            title="Recent activity"
            action={
              <Button variant="secondary" size="sm" onClick={() => navigate("/logs")}>
                View all
              </Button>
            }
          />
          <CardBody className="pt-4">
            {events.data && events.data.length > 0 ? (
              <Table>
                <thead>
                  <tr>
                    <Th>Action</Th>
                    <Th>By</Th>
                    <Th>When</Th>
                    <Th className="text-right">Result</Th>
                  </tr>
                </thead>
                <tbody>
                  {events.data.map((e) => (
                    <Tr key={e.id}>
                      <Td className="font-medium text-fg">{eventLabel(e)}</Td>
                      <Td className="text-muted">{e.actor}</Td>
                      <Td className="whitespace-nowrap text-muted" title={new Date(e.ts * 1000).toLocaleString()}>
                        {ago(e.ts)}
                      </Td>
                      <Td className="text-right">
                        <Badge tone={e.ok ? "ok" : "danger"} dot>
                          {e.ok ? "Done" : "Failed"}
                        </Badge>
                      </Td>
                    </Tr>
                  ))}
                </tbody>
              </Table>
            ) : (
              <EmptyState title="No activity yet" description="Changes you make in the panel are listed here." />
            )}
          </CardBody>
        </Card>

        <Card>
          <CardHeader
            title="Connected devices"
            action={
              <Badge tone={clients.data?.length ? "ok" : "neutral"} dot>
                {clients.data?.length ?? 0} online
              </Badge>
            }
          />
          <CardBody className="space-y-1">
            {clients.data && clients.data.length > 0 ? (
              clients.data.slice(0, 5).map((c) => (
                <div key={c.mac} className="flex items-center gap-3 rounded-xl px-2 py-2">
                  <Initials name={c.hostname || c.ip || "?"} online />
                  <div className="min-w-0 flex-1">
                    <div className="truncate text-sm font-semibold text-fg">{c.hostname || "Unnamed device"}</div>
                    <div className="truncate font-mono text-xs text-muted">{c.ip || c.mac}</div>
                  </div>
                  <span className="shrink-0 text-xs text-muted tabular-nums">{c.signal_dbm} dBm</span>
                </div>
              ))
            ) : (
              <p className="py-6 text-center text-sm text-muted">No devices on the WiFi right now</p>
            )}
            {m && (
              <p className="border-t border-border px-2 pt-3 text-xs text-muted">
                Up {uptime(m.uptime)} · Disk {bytes(m.disk_used, 0)} of {bytes(m.disk_total, 0)}
              </p>
            )}
          </CardBody>
        </Card>
      </div>
    </div>
  );
}

interface Hop {
  name: string;
  detail: string;
  delay: number | null;
}

function describe(s: Server): string {
  const t = s.profile.transport?.type;
  const parts = [s.profile.protocol.toUpperCase()];
  if (t && t !== "tcp") parts.push(t);
  parts.push(s.resolved_engine === "xray" ? "Xray" : "sing-box");
  return parts.join(" · ");
}

/** The servers traffic passes through for the selected outbound tag. */
function routeHops(tag: string, list: Server[], chain?: { entry_id: string; exit_id: string }): Hop[] {
  const byId = (id?: string) => list.find((s) => s.profile.id === id);
  const hop = (s: Server): Hop => ({ name: s.profile.name, detail: describe(s), delay: s.delay_ms });
  if (tag === "chain") {
    const entry = byId(chain?.entry_id);
    const exit = byId(chain?.exit_id);
    return entry && exit ? [hop(entry), hop(exit)] : [];
  }
  if (tag === "auto") return [{ name: "Auto", detail: "Fastest server by latency", delay: null }];
  if (tag.startsWith("srv-")) {
    const s = byId(tag.slice(4));
    return s ? [hop(s)] : [];
  }
  return [];
}

function serverHealth(list: Server[]) {
  const on = list.filter((s) => s.enabled);
  const fast = on.filter((s) => s.delay_ms != null && s.delay_ms < 400).length;
  const slow = on.filter((s) => s.delay_ms != null && s.delay_ms >= 400).length;
  const untested = on.filter((s) => s.delay_ms == null && !s.tested_at).length;
  const down = on.length - fast - slow - untested;
  return [
    { label: "Fast", value: fast, tone: "ok" as Tone },
    { label: "Slow", value: slow, tone: "accent" as Tone },
    { label: "No answer", value: down, tone: "danger" as Tone },
    { label: "Not tested", value: untested, hatch: true },
  ];
}

function loadTone(v?: number): Tone {
  if (v == null) return "info";
  return v > 90 ? "danger" : v > 75 ? "warn" : "info";
}

function tempTone(v: number): Tone {
  return v > 75 ? "danger" : v > 65 ? "warn" : "ok";
}
