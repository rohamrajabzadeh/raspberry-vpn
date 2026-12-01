import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { Activity, Download, Gauge, Play, Shield, ShieldOff, Timer, Upload } from "lucide-react";
import { ApiError, api, explain } from "@/lib/api";
import { absTime, clock } from "@/lib/format";
import { useJobs } from "@/store/jobs";
import { useLive } from "@/store/live";
import { LoadError } from "@/components/Fallbacks";
import {
  Badge,
  Button,
  Card,
  CardBody,
  CardHeader,
  EmptyState,
  IconChip,
  PageHeader,
  PageLoader,
  Progress,
  Segmented,
  Table,
  Td,
  Th,
  Tr,
} from "@/ui/kit";
import { HatchBars, type BarDatum } from "@/ui/charts";
import { useToast } from "@/ui/overlay";
import type { SpeedTest } from "@/lib/types";

type Mode = "direct" | "tunnel";
type Filter = "all" | Mode;

const CHART_TESTS = 20;

export default function Speedtest() {
  const { toast } = useToast();
  const sp = useJobs((s) => s.speed);
  const liveState = useLive((s) => s.latest?.state);

  const history = useQuery({ queryKey: ["speedHistory"], queryFn: api.speedtestHistory });
  const conn = useQuery({ queryKey: ["connection"], queryFn: api.connection, enabled: liveState === undefined });

  const [starting, setStarting] = useState<Mode | null>(null);
  const [filter, setFilter] = useState<Filter>("all");

  // Announce the end of a run once; a result that was already in the store
  // when the page opened is not news.
  const seen = useRef({ finished: sp.finished, error: sp.error });
  useEffect(() => {
    const prev = seen.current;
    seen.current = { finished: sp.finished, error: sp.error };
    if (sp.error && (sp.error !== prev.error || sp.finished !== prev.finished)) {
      toast("error", `The speed test failed. ${sp.error}`);
    } else if (sp.finished > prev.finished) {
      toast("success", "Speed test finished");
    }
  }, [sp.finished, sp.error, toast]);

  // Newest first, whatever order the gateway sends.
  const all = useMemo(() => [...(history.data ?? [])].sort((a, b) => b.ran_at - a.ran_at), [history.data]);
  const shown = useMemo(() => (filter === "all" ? all : all.filter((t) => t.mode === filter)), [all, filter]);
  const bars: BarDatum[] = useMemo(
    () =>
      shown
        .slice(0, CHART_TESTS)
        .reverse()
        .map((t) => ({
          label: clock(t.ran_at),
          value: Number.isFinite(t.down_mbps) ? t.down_mbps : 0,
          tip: `↓ ${num(t.down_mbps)} · ↑ ${num(t.up_mbps)} Mbps (${t.mode})`,
        })),
    [shown],
  );

  if (history.isError && !history.data) return <LoadError error={history.error} retry={() => history.refetch()} />;
  if (!history.data) return <PageLoader />;

  const running = sp.id !== null;
  const locked = running || starting !== null;
  const state = liveState ?? conn.data?.status.state;
  // Unknown is not "disconnected": only block when we know there is no route.
  const noRoute = state !== undefined && state !== "connected";
  const latest = sp.result ?? all[0] ?? null;

  const start = async (mode: Mode) => {
    if (locked) return;
    setStarting(mode);
    try {
      const r = await api.speedtest(mode);
      useJobs.getState().begin("speedtest", r.job_id, mode);
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) {
        if (e.code === "not_connected") {
          toast("error", "The tunnel test needs an active VPN route. Connect to a server first.");
        } else {
          toast("info", "A speed test is already running. Wait for it to finish.");
          // Pick up the run we did not know about so the page shows it.
          api.activeJobs().then(useJobs.getState().adopt).catch(() => {});
        }
      } else {
        toast("error", explain(e));
      }
    } finally {
      setStarting(null);
    }
  };

  return (
    <div className="space-y-5">
      <PageHeader
        title="Speed test"
        description="Tests download and upload real data. A test through the tunnel counts toward your VPN data allowance."
      />

      {running && sp.mode === null && (
        <Card className="flex items-center gap-4 p-5">
          <IconChip tone="info">
            <Gauge className="h-[18px] w-[18px]" />
          </IconChip>
          <div className="min-w-0 flex-1">
            <RunStatus title="A speed test is running" step={sp.step} pct={sp.pct} />
          </div>
        </Card>
      )}

      <div className="grid grid-cols-1 gap-5 md:grid-cols-2">
        <ModeCard
          icon={<ShieldOff className="h-[18px] w-[18px]" />}
          title="Direct"
          description="Bypasses the VPN and measures the raw internet line."
          running={running && sp.mode === "direct"}
          step={sp.step}
          pct={sp.pct}
          loading={starting === "direct"}
          disabled={locked}
          onStart={() => start("direct")}
        />
        <ModeCard
          icon={<Shield className="h-[18px] w-[18px]" />}
          title="Through the tunnel"
          description={noRoute ? "Connect to a server first" : "Measures the active VPN route."}
          running={running && sp.mode === "tunnel"}
          step={sp.step}
          pct={sp.pct}
          loading={starting === "tunnel"}
          disabled={locked || noRoute}
          onStart={() => start("tunnel")}
        />
      </div>

      {latest && (
        <Card>
          <CardHeader
            title="Latest result"
            subtitle={absTime(latest.ran_at)}
            action={<ModeBadge mode={latest.mode} />}
          />
          <CardBody className="grid grid-cols-2 gap-x-5 gap-y-6 lg:grid-cols-4">
            <Metric icon={<Download className="h-[18px] w-[18px]" />} label="Download" value={num(latest.down_mbps)} unit="Mbps" />
            <Metric icon={<Upload className="h-[18px] w-[18px]" />} label="Upload" value={num(latest.up_mbps)} unit="Mbps" />
            <Metric icon={<Timer className="h-[18px] w-[18px]" />} label="Latency" value={num(latest.latency_ms, 0)} unit="ms" />
            <Metric icon={<Activity className="h-[18px] w-[18px]" />} label="Jitter" value={num(latest.jitter_ms)} unit="ms" />
          </CardBody>
        </Card>
      )}

      <Card>
        <CardHeader
          title="History"
          subtitle={all.length > 0 ? `Download speed of up to ${CHART_TESTS} recent tests, oldest to newest` : undefined}
          action={
            all.length > 0 ? (
              <Segmented
                value={filter}
                onChange={setFilter}
                options={[
                  { value: "all", label: "All" },
                  { value: "direct", label: "Direct" },
                  { value: "tunnel", label: "Tunnel" },
                ]}
              />
            ) : undefined
          }
        />
        <CardBody>
          {all.length === 0 ? (
            <EmptyState
              icon={<Gauge className="h-5 w-5" />}
              title="No tests yet"
              description="Run a test above. Each result is kept here so you can compare the line with the tunnel."
            />
          ) : shown.length === 0 ? (
            <EmptyState
              title={filter === "direct" ? "No direct tests yet" : "No tunnel tests yet"}
              description="Choose All to see the other tests."
            />
          ) : (
            <div className="space-y-5">
              {/* The focused bar's label can hang past the last bar; keep it from widening the page. */}
              <div className="overflow-x-clip">
                <HatchBars
                  data={bars}
                  format={(n) => `${num(n, n >= 10 ? 0 : 1)}`}
                  highlight="last"
                  height={240}
                  labelEvery={Math.max(1, Math.ceil(bars.length / 4))}
                  empty="These tests measured no download speed"
                />
              </div>
              <HistoryList tests={shown} />
            </div>
          )}
        </CardBody>
      </Card>
    </div>
  );
}

function ModeCard({
  icon,
  title,
  description,
  running,
  step,
  pct,
  loading,
  disabled,
  onStart,
}: {
  icon: ReactNode;
  title: string;
  description: string;
  running: boolean;
  step: string;
  pct: number;
  loading: boolean;
  disabled: boolean;
  onStart: () => void;
}) {
  return (
    <Card className="flex flex-col gap-4 p-5">
      <div className="flex items-start gap-3">
        <IconChip tone={running ? "info" : "neutral"}>{icon}</IconChip>
        <div className="min-w-0">
          <h3 className="text-[15px] font-semibold tracking-[-0.01em] text-fg">{title}</h3>
          <p className="mt-0.5 text-[13px] text-muted">{description}</p>
        </div>
      </div>
      <div className="mt-auto">
        {running ? (
          <div className="flex min-h-10 flex-col justify-center">
            <RunStatus step={step} pct={pct} />
          </div>
        ) : (
          <Button className="w-full" loading={loading} disabled={disabled} onClick={onStart}>
            {!loading && <Play className="h-4 w-4" />} Start test
          </Button>
        )}
      </div>
    </Card>
  );
}

function RunStatus({ title, step, pct }: { title?: string; step: string; pct: number }) {
  const value = Math.max(0, Math.min(100, Number.isFinite(pct) ? pct : 0));
  return (
    <div aria-live="polite">
      <div className="mb-1.5 flex items-center justify-between gap-3 text-[13px]">
        <span className="min-w-0 truncate font-medium text-fg">
          {title ? `${title} · ${stepLabel(step)}` : stepLabel(step)}
        </span>
        <span className="shrink-0 text-muted tabular-nums">{value.toFixed(0)}%</span>
      </div>
      <Progress value={value} />
    </div>
  );
}

function Metric({ icon, label, value, unit }: { icon: ReactNode; label: string; value: string; unit: string }) {
  return (
    <div className="min-w-0">
      <div className="flex items-center gap-3">
        <IconChip>{icon}</IconChip>
        <span className="min-w-0 truncate text-sm font-medium text-muted">{label}</span>
      </div>
      <div className="mt-3.5 flex min-w-0 items-baseline gap-1.5">
        <span className="truncate text-[1.75rem] font-semibold leading-none tracking-[-0.03em] text-fg tabular-nums">{value}</span>
        <span className="shrink-0 text-sm font-medium text-muted">{unit}</span>
      </div>
    </div>
  );
}

function ModeBadge({ mode }: { mode: SpeedTest["mode"] }) {
  return mode === "tunnel" ? <Badge tone="accent">Tunnel</Badge> : <Badge>Direct</Badge>;
}

function HistoryList({ tests }: { tests: SpeedTest[] }) {
  return (
    <>
      <Table className="hidden max-h-[26rem] overflow-y-auto md:block">
        <thead>
          <tr>
            <Th>When</Th>
            <Th>Mode</Th>
            <Th className="text-right">Download</Th>
            <Th className="text-right">Upload</Th>
            <Th className="text-right">Latency</Th>
            <Th className="text-right">Jitter</Th>
          </tr>
        </thead>
        <tbody>
          {tests.map((t) => (
            <Tr key={t.id}>
              <Td className="whitespace-nowrap text-muted tabular-nums">{absTime(t.ran_at)}</Td>
              <Td>
                <ModeBadge mode={t.mode} />
              </Td>
              <Td className="whitespace-nowrap text-right font-medium text-fg tabular-nums">{num(t.down_mbps)} Mbps</Td>
              <Td className="whitespace-nowrap text-right text-fg tabular-nums">{num(t.up_mbps)} Mbps</Td>
              <Td className="whitespace-nowrap text-right text-muted tabular-nums">{num(t.latency_ms, 0)} ms</Td>
              <Td className="whitespace-nowrap text-right text-muted tabular-nums">{num(t.jitter_ms)} ms</Td>
            </Tr>
          ))}
        </tbody>
      </Table>

      <ul className="divide-y divide-border md:hidden">
        {tests.map((t) => (
          <li key={t.id} className="py-3 first:pt-0 last:pb-0">
            <div className="flex items-center justify-between gap-3">
              <span className="min-w-0 truncate text-[13px] text-muted tabular-nums">{absTime(t.ran_at)}</span>
              <ModeBadge mode={t.mode} />
            </div>
            <div className="mt-1.5 flex flex-wrap items-baseline gap-x-4 gap-y-0.5 text-sm tabular-nums">
              <span className="font-semibold text-fg">↓ {num(t.down_mbps)} Mbps</span>
              <span className="text-fg">↑ {num(t.up_mbps)} Mbps</span>
            </div>
            <div className="mt-0.5 text-[13px] text-muted tabular-nums">
              Latency {num(t.latency_ms, 0)} ms · Jitter {num(t.jitter_ms)} ms
            </div>
          </li>
        ))}
      </ul>
    </>
  );
}

function stepLabel(step: string): string {
  if (step === "latency") return "Measuring latency";
  if (step === "download") return "Measuring download";
  if (step === "upload") return "Measuring upload";
  return "Working";
}

function num(v: number | null | undefined, digits = 1): string {
  return typeof v === "number" && Number.isFinite(v) ? v.toFixed(digits) : "—";
}
