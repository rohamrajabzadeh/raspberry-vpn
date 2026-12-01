import { memo, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { Copy, Eraser, ScrollText, Search } from "lucide-react";
import { api } from "@/lib/api";
import { useWebSocket } from "@/lib/ws";
import { absTime, ago } from "@/lib/format";
import { eventLabel } from "@/lib/events";
import { cn } from "@/lib/cn";
import {
  Badge,
  Button,
  Card,
  CardBody,
  CardHeader,
  Dot,
  EmptyState,
  Input,
  PageHeader,
  PageLoader,
  Segmented,
  Select,
  Switch,
  Table,
  Td,
  Th,
  Tr,
} from "@/ui/kit";
import { useToast } from "@/ui/overlay";
import { LoadError } from "@/components/Fallbacks";
import type { EventRow } from "@/lib/types";

type Tab = "activity" | "sing-box" | "xray";
type EngineName = "sing-box" | "xray";

const MAX_LINES = 2000;

export default function Logs() {
  const [tab, setTab] = useState<Tab>("activity");
  return (
    <div className="space-y-5">
      <PageHeader
        title="Logs"
        description={tab === "activity" ? "What was changed in the panel, and by whom." : "Live output of the proxy engine."}
        actions={
          <Segmented
            value={tab}
            onChange={setTab}
            options={[
              { value: "activity", label: "Activity" },
              { value: "sing-box", label: "sing-box" },
              { value: "xray", label: "Xray" },
            ]}
          />
        }
      />
      {/* The key gives each engine its own buffer, filter and scroll state. */}
      {tab === "activity" ? <Activity /> : <EngineLog key={tab} engine={tab} />}
    </div>
  );
}

/* ------------------------------------------------------------ Engine log */

interface Line {
  id: number;
  text: string;
}

function EngineLog({ engine }: { engine: EngineName }) {
  const { toast } = useToast();
  const name = engine === "xray" ? "Xray" : "sing-box";
  const [lines, setLines] = useState<Line[]>([]);
  const [filter, setFilter] = useState("");
  const [follow, setFollow] = useState(true);
  const boxRef = useRef<HTMLDivElement>(null);
  const seq = useRef(0);
  const pending = useRef<string[]>([]);
  const frame = useRef(0);

  // The buffer belongs to this view: never serve it from cache and never
  // refetch behind the user's back (that would undo "Clear view").
  const initial = useQuery({
    queryKey: ["logs", engine],
    queryFn: () => api.coreLogs(engine, 500),
    gcTime: 0,
    staleTime: Infinity,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });

  useEffect(() => {
    if (!initial.data) return;
    pending.current = [];
    setLines((initial.data.lines ?? []).slice(-MAX_LINES).map((text) => ({ id: ++seq.current, text })));
  }, [initial.data]);

  // Both engines share the socket. A busy engine can emit many lines per
  // frame, so collect them and append once per animation frame.
  const { connected } = useWebSocket<{ engine: string; line: string; ts: number }>("/ws/logs", (d) => {
    if (!d || d.engine !== engine || typeof d.line !== "string") return;
    pending.current.push(d.line);
    if (frame.current) return;
    frame.current = requestAnimationFrame(() => {
      frame.current = 0;
      const batch = pending.current;
      pending.current = [];
      if (batch.length === 0) return;
      setLines((prev) => [...prev, ...batch.map((text) => ({ id: ++seq.current, text }))].slice(-MAX_LINES));
    });
  });
  useEffect(() => () => cancelAnimationFrame(frame.current), []);

  // Lines printed while the socket was down are gone from the stream; reload
  // the tail once it is back.
  const { refetch } = initial;
  const wasConnected = useRef(false);
  const dropped = useRef(false);
  useEffect(() => {
    if (!connected) {
      if (wasConnected.current) dropped.current = true;
      return;
    }
    wasConnected.current = true;
    if (dropped.current) {
      dropped.current = false;
      refetch();
    }
  }, [connected, refetch]);

  const visible = useMemo(() => {
    const q = filter.trim().toLowerCase();
    return q ? lines.filter((l) => l.text.toLowerCase().includes(q)) : lines;
  }, [lines, filter]);

  useLayoutEffect(() => {
    const box = boxRef.current;
    if (follow && box) box.scrollTop = box.scrollHeight;
  }, [visible, follow]);

  const onScroll = () => {
    const box = boxRef.current;
    if (!box) return;
    const atBottom = box.scrollHeight - box.scrollTop - box.clientHeight < 24;
    setFollow((f) => (f === atBottom ? f : atBottom));
  };

  const copy = async () => {
    if (visible.length === 0) return;
    const text = visible.map((l) => l.text).join("\n");
    const done = `Copied ${visible.length} ${visible.length === 1 ? "line" : "lines"}`;
    // The async clipboard API only exists on HTTPS or localhost; the panel is
    // often opened over plain HTTP on the LAN.
    try {
      if (navigator.clipboard && window.isSecureContext) {
        await navigator.clipboard.writeText(text);
        toast("success", done);
        return;
      }
    } catch {
      /* fall through to selecting the text */
    }
    const box = boxRef.current;
    const selection = window.getSelection();
    if (!box || !selection) {
      toast("error", "Copying is not available in this browser.");
      return;
    }
    const range = document.createRange();
    range.selectNodeContents(box);
    selection.removeAllRanges();
    selection.addRange(range);
    let ok = false;
    try {
      ok = document.execCommand("copy");
    } catch {
      ok = false;
    }
    if (ok) {
      selection.removeAllRanges();
      toast("success", done);
    } else {
      toast("info", "Copying is not available on this connection. The lines are selected, so you can copy them by hand.");
    }
  };

  if (initial.isError && !initial.data) return <LoadError error={initial.error} retry={() => initial.refetch()} />;

  const filtering = filter.trim() !== "";

  return (
    <Card className="min-w-0">
      <CardHeader
        title={`${name} output`}
        divider={false}
        className="pb-3"
        action={
          connected ? (
            <Badge tone="ok">
              <Dot tone="ok" pulse /> Live
            </Badge>
          ) : (
            <Badge tone="warn" dot>
              Reconnecting
            </Badge>
          )
        }
      />
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2.5 border-b border-border px-5 pb-4">
        <div className="relative min-w-0 flex-1 basis-full sm:basis-56">
          <Search className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-subtle" />
          <Input
            value={filter}
            onChange={(e) => setFilter(e.target.value)}
            placeholder="Filter lines"
            aria-label="Filter lines"
            className="h-9 pl-9"
          />
        </div>
        <span className="text-[13px] text-muted tabular-nums">
          {filtering ? `${visible.length} of ${lines.length} lines` : `${lines.length} ${lines.length === 1 ? "line" : "lines"}`}
        </span>
        <div className="ml-auto flex flex-wrap items-center gap-2">
          <span className="mr-1 flex h-9 items-center gap-2 text-[13px] font-medium text-fg">
            <Switch checked={follow} onChange={setFollow} label="Follow new lines" />
            <span aria-hidden="true">Follow</span>
          </span>
          <Button variant="secondary" size="sm" className="h-9" onClick={copy} disabled={visible.length === 0}>
            <Copy className="h-4 w-4" /> Copy
          </Button>
          <Button
            variant="ghost"
            size="sm"
            className="h-9"
            disabled={lines.length === 0}
            onClick={() => {
              pending.current = [];
              setLines([]);
            }}
          >
            <Eraser className="h-4 w-4" /> Clear view
          </Button>
        </div>
      </div>
      <CardBody>
        <div
          ref={boxRef}
          onScroll={onScroll}
          role="log"
          aria-label={`${name} output`}
          tabIndex={0}
          className="scroll-thin h-[60vh] min-h-[16rem] overflow-auto rounded-xl border border-border bg-elevated p-3 font-mono text-xs leading-relaxed focus:outline-none focus-visible:ring-4 focus-visible:ring-accent/10"
        >
          {initial.isLoading ? (
            <PageLoader />
          ) : lines.length === 0 ? (
            <EmptyState
              className="h-full font-sans"
              icon={<ScrollText className="h-5 w-5" />}
              title="No output yet"
              description={
                engine === "xray"
                  ? "Xray only runs when an xhttp server is enabled. Its output appears here once it starts."
                  : "New lines appear here as the engine prints them."
              }
            />
          ) : visible.length === 0 ? (
            <EmptyState className="h-full font-sans" title="No lines match the filter" description="Try a shorter or different search text." />
          ) : (
            // w-max lets a long line set the scroll width, so every row's hover/selection spans it.
            <div className="w-max min-w-full">
              {visible.map((l) => (
                <LogLine key={l.id} text={l.text} />
              ))}
            </div>
          )}
        </div>
      </CardBody>
    </Card>
  );
}

const LogLine = memo(function LogLine({ text }: { text: string }) {
  return <div className={cn("whitespace-pre", lineTone(text))}>{text || " "}</div>;
});

function lineTone(text: string): string {
  const s = text.toLowerCase();
  if (s.includes("error") || s.includes("fatal") || s.includes("panic")) return "text-danger";
  if (s.includes("warn")) return "text-warn";
  if (s.includes("debug") || s.includes("trace")) return "text-muted";
  return "text-fg";
}

/* -------------------------------------------------------------- Activity */

type Limit = "50" | "200" | "500";

function Activity() {
  const [limit, setLimit] = useState<Limit>("50");
  const n = Number(limit);
  const events = useQuery({
    queryKey: ["events", n],
    queryFn: () => api.events(n),
    refetchInterval: 10_000,
    placeholderData: keepPreviousData, // keep the table (and the limit picker) on screen while a new limit loads
  });
  useTick(10_000); // keeps the relative times moving when a refetch returns identical rows

  if (events.isLoading) return <PageLoader />;
  if (events.isError && !events.data) return <LoadError error={events.error} retry={() => events.refetch()} />;

  const rows = events.data ?? [];

  return (
    <Card className="min-w-0">
      <CardHeader
        title="Activity"
        subtitle="Newest first"
        action={
          <Select
            value={limit}
            onChange={(e) => setLimit(e.target.value as Limit)}
            aria-label="Number of entries to show"
            className="h-9 w-auto text-[13px]"
          >
            <option value="50">Last 50</option>
            <option value="200">Last 200</option>
            <option value="500">Last 500</option>
          </Select>
        }
      />
      <CardBody className="pt-4">
        {rows.length === 0 ? (
          <EmptyState
            icon={<ScrollText className="h-5 w-5" />}
            title="No activity yet"
            description="Sign-ins and changes made in the panel are listed here."
          />
        ) : (
          <>
            <Table className="hidden md:block">
              <thead>
                <tr>
                  <Th>Action</Th>
                  <Th>By</Th>
                  <Th>Details</Th>
                  <Th>When</Th>
                  <Th className="text-right">Result</Th>
                </tr>
              </thead>
              <tbody>
                {rows.map((e) => (
                  <Tr key={e.id}>
                    <Td className="font-medium text-fg">{eventLabel(e)}</Td>
                    <Td className="text-muted">{e.actor || "—"}</Td>
                    <Td className="max-w-[22rem]">
                      <Details event={e} fallback="—" />
                    </Td>
                    <Td className="whitespace-nowrap">
                      <div className="text-fg tabular-nums">{ago(e.ts)}</div>
                      <div className="text-xs text-muted tabular-nums">{absTime(e.ts)}</div>
                    </Td>
                    <Td className="text-right">
                      <ResultBadge ok={e.ok} />
                    </Td>
                  </Tr>
                ))}
              </tbody>
            </Table>

            <ul className="divide-y divide-border md:hidden">
              {rows.map((e) => (
                <li key={e.id} className="space-y-1.5 py-3 first:pt-0 last:pb-0">
                  <div className="flex items-start justify-between gap-3">
                    <span className="min-w-0 text-sm font-medium text-fg">{eventLabel(e)}</span>
                    <ResultBadge ok={e.ok} />
                  </div>
                  <Details event={e} />
                  <p className="text-xs text-muted tabular-nums">
                    {e.actor ? `${e.actor} · ` : ""}
                    {ago(e.ts)} · {absTime(e.ts)}
                  </p>
                </li>
              ))}
            </ul>
          </>
        )}
      </CardBody>
    </Card>
  );
}

function ResultBadge({ ok }: { ok: boolean }) {
  return (
    <Badge tone={ok ? "ok" : "danger"} dot className="shrink-0">
      {ok ? "Done" : "Failed"}
    </Badge>
  );
}

/** `detail` as compact "key value" pairs, e.g. "ip 192.168.50.23". */
function Details({ event, fallback }: { event: EventRow; fallback?: string }) {
  const pairs = detailPairs(event.detail);
  if (pairs.length === 0) return fallback ? <span className="text-muted">{fallback}</span> : null;
  return (
    <div className="flex flex-wrap gap-x-3 gap-y-0.5 text-[13px]">
      {pairs.map(([k, v]) => (
        <span key={k} className="min-w-0 break-all">
          <span className="text-muted">{k}</span> <span className="font-mono text-xs text-fg">{v}</span>
        </span>
      ))}
    </div>
  );
}

function detailPairs(detail: EventRow["detail"] | null | undefined): [string, string][] {
  if (!detail || typeof detail !== "object") return [];
  const out: [string, string][] = [];
  for (const [k, raw] of Object.entries(detail)) {
    if (raw == null || raw === "") continue;
    let v: string;
    if (typeof raw === "object") {
      if (Object.keys(raw).length === 0) continue;
      v = JSON.stringify(raw);
    } else {
      v = String(raw);
    }
    out.push([k.replace(/_/g, " "), v.length > 120 ? `${v.slice(0, 120)}…` : v]);
  }
  return out;
}

function useTick(ms: number) {
  const [, setN] = useState(0);
  useEffect(() => {
    const t = window.setInterval(() => setN((n) => n + 1), ms);
    return () => window.clearInterval(t);
  }, [ms]);
}
