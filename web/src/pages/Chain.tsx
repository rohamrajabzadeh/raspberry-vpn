import { useEffect, useRef, useState, type ReactNode } from "react";
import { useNavigate } from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowRight, Globe, Info, LogIn, LogOut, MonitorSmartphone, Waypoints } from "lucide-react";
import { api, explain } from "@/lib/api";
import { cn } from "@/lib/cn";
import { Badge, Button, Card, CardBody, CardHeader, EmptyState, Field, IconChip, Notice, PageHeader, PageLoader, Select } from "@/ui/kit";
import { useToast } from "@/ui/overlay";
import { LoadError } from "@/components/Fallbacks";
import type { ChainState, Server } from "@/lib/types";

const isProxy = (s: Server) => s.profile.protocol === "socks";

const optionLabel = (s: Server) =>
  `${s.profile.name} · ${s.profile.protocol.toUpperCase()}${s.delay_ms != null ? ` · ${s.delay_ms} ms` : ""}`;

export default function Chain() {
  const qc = useQueryClient();
  const navigate = useNavigate();
  const { toast } = useToast();
  const chain = useQuery({ queryKey: ["chain"], queryFn: api.getChain });
  const servers = useQuery({ queryKey: ["servers"], queryFn: () => api.listServers(), refetchInterval: 30_000 });

  const [entry, setEntry] = useState("");
  const [exit, setExit] = useState("");
  const [busy, setBusy] = useState<"" | "on" | "off" | "test">("");
  const [result, setResult] = useState<{ ok: boolean; text: string } | null>(null);
  const seeded = useRef(false);

  // Seed the selects once from the stored chain; later background refetches
  // must not overwrite a choice that is being made.
  useEffect(() => {
    if (seeded.current || !chain.data || !servers.data) return;
    seeded.current = true;
    const kept = usableIds(chain.data, servers.data);
    setEntry(kept.entry);
    setExit(kept.exit);
  }, [chain.data, servers.data]);

  if (chain.isPending || servers.isPending) return <PageLoader />;
  if (chain.isError) return <LoadError error={chain.error} retry={() => chain.refetch()} />;
  if (servers.isError) return <LoadError error={servers.error} retry={() => servers.refetch()} />;

  const list = servers.data;
  const stored = chain.data;
  // The exit hop is dialled through the entry by sing-box, so servers that
  // run on Xray (xhttp) cannot be the exit.
  const exits = list.filter((s) => s.resolved_engine !== "xray");
  const byId = (id: string) => list.find((s) => s.profile.id === id);
  const entryServer = byId(entry);
  const exitServer = byId(exit);

  const active = stored.active;
  const saved = usableIds(stored, list);
  const dirty = entry !== saved.entry || exit !== saved.exit;
  const ready = entryServer !== undefined && exitServer !== undefined && entry !== exit;
  const possible = list.length >= 2 && exits.length >= 1;

  const header = (
    <PageHeader
      title={
        <span className="flex items-center gap-2.5">
          Double VPN
          <Badge tone={active ? "ok" : "neutral"} dot>
            {active ? "Active" : "Off"}
          </Badge>
        </span>
      }
      description="Traffic goes to the entry server first and leaves to the internet from the exit server."
    />
  );

  if (!possible && !active) {
    return (
      <div className="space-y-5">
        {header}
        <Card>
          <EmptyState
            icon={<Waypoints className="h-5 w-5" />}
            title="Not enough servers for a chain"
            description="A chain needs two servers: an entry server, and an exit server that does not use the xhttp transport. Add another server or proxy first."
            action={<Button onClick={() => navigate("/servers")}>Go to servers</Button>}
          />
        </Card>
      </div>
    );
  }

  const apply = async (on: boolean) => {
    if (busy) return;
    setBusy(on ? "on" : "off");
    setResult(null);
    try {
      // Turning off keeps the stored pair; an unsaved selection is not written by it.
      const next = on ? await api.putChain(entry, exit, true) : await api.putChain(stored.entry_id, stored.exit_id, false);
      qc.setQueryData(["chain"], next);
      const kept = usableIds(next, list);
      setEntry(kept.entry);
      setExit(kept.exit);
      toast("success", on ? "Connected through the chain" : "Double VPN turned off");
      qc.invalidateQueries({ queryKey: ["chain"] });
      qc.invalidateQueries({ queryKey: ["connection"] });
      qc.invalidateQueries({ queryKey: ["servers"] });
    } catch (e) {
      toast("error", explain(e));
    } finally {
      setBusy("");
    }
  };

  const test = async () => {
    if (busy) return;
    setBusy("test");
    setResult(null);
    try {
      const r = await api.testChain();
      setResult({ ok: true, text: `Both hops answered in ${r.delay_ms} ms` });
    } catch (e) {
      setResult({ ok: false, text: explain(e) });
    } finally {
      setBusy("");
    }
  };

  const pick = (which: "entry" | "exit", id: string) => {
    setResult(null);
    if (which === "entry") setEntry(id);
    else setExit(id);
  };

  const entryOptions = list.filter((s) => s.profile.id !== exit);
  const exitOptions = exits.filter((s) => s.profile.id !== entry);
  const testHint = !stored.valid
    ? "Connect through the chain once to save it, then you can test it."
    : dirty
      ? "Apply the new route before testing; the test uses the saved chain."
      : "";

  return (
    <div className="space-y-5">
      {header}

      <Card>
        <CardHeader title="Route" subtitle="Websites see the exit server's address, not the entry server's or yours." />
        <CardBody className="space-y-5">
          <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
            <Hop icon={<MonitorSmartphone className="h-[18px] w-[18px]" />} title="Your devices" detail="WiFi clients" />
            <HopArrow />
            <Hop
              icon={<LogIn className="h-[18px] w-[18px]" />}
              title={entryServer?.profile.name ?? "Entry server"}
              detail={entryServer ? "Entry" : "Not chosen"}
              highlight={active}
            />
            <HopArrow />
            <Hop
              icon={<LogOut className="h-[18px] w-[18px]" />}
              title={exitServer?.profile.name ?? "Exit server"}
              detail={exitServer ? "Exit" : "Not chosen"}
              highlight={active}
            />
            <HopArrow />
            <Hop icon={<Globe className="h-[18px] w-[18px]" />} title="Internet" detail="Sees the exit server" />
          </div>

          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <Field label="Entry server" hint="Any server. This is the connection your internet provider sees.">
              <Select value={entry} onChange={(e) => pick("entry", e.target.value)} disabled={busy !== ""}>
                <option value="">Choose a server</option>
                <ServerGroup label="VPN servers" servers={entryOptions.filter((s) => !isProxy(s))} />
                <ServerGroup label="SOCKS5 proxies" servers={entryOptions.filter(isProxy)} />
              </Select>
            </Field>
            <Field label="Exit server" hint="This is the address websites see. Servers that use xhttp can only be the entry.">
              <Select value={exit} onChange={(e) => pick("exit", e.target.value)} disabled={busy !== ""}>
                <option value="">Choose a server</option>
                <ServerGroup label="SOCKS5 proxies" servers={exitOptions.filter(isProxy)} />
                <ServerGroup label="VPN servers" servers={exitOptions.filter((s) => !isProxy(s))} />
              </Select>
            </Field>
          </div>

          <div className="space-y-2">
            <div className="flex flex-wrap items-center gap-2">
              <Button onClick={() => apply(true)} loading={busy === "on"} disabled={!ready || busy !== "" || (active && !dirty)}>
                {active ? (dirty ? "Apply new route" : "Connected") : "Connect through chain"}
              </Button>
              {active && (
                <Button variant="secondary" onClick={() => apply(false)} loading={busy === "off"} disabled={busy !== ""}>
                  Turn off
                </Button>
              )}
              <Button variant="secondary" onClick={test} loading={busy === "test"} disabled={!stored.valid || dirty || busy !== ""}>
                Test chain
              </Button>
            </div>
            {active && (
              <p className="text-xs text-muted">
                Turning Double VPN off keeps you connected through the entry server alone. Picking a route on the Servers page also turns it off.
              </p>
            )}
            {testHint && <p className="text-xs text-muted">{testHint}</p>}
          </div>

          {result && (
            <div role="status">
              <Notice tone={result.ok ? "ok" : "danger"}>{result.ok ? result.text : `The chain test failed: ${result.text}`}</Notice>
            </div>
          )}
        </CardBody>
      </Card>

      <Notice icon={<Info className="h-4 w-4" />}>
        <p className="font-medium text-fg">What to expect</p>
        <ul className="mt-1.5 list-disc space-y-1 pl-4 text-muted">
          <li>It is slower than a single server, because every connection passes through two hops.</li>
          <li>Many commercial proxy providers block some sites at the exit, such as banks and payment services.</li>
          <li>
            DNS automatically uses DNS-over-HTTPS while a chain is configured, because exit proxies often refuse port 853 (DNS-over-TLS).
          </li>
        </ul>
      </Notice>
    </div>
  );
}

/** The stored pair, minus ids that no longer name a usable server. */
function usableIds(c: ChainState, list: Server[]): { entry: string; exit: string } {
  const entry = list.some((s) => s.profile.id === c.entry_id) ? c.entry_id : "";
  const exit = list.some((s) => s.profile.id === c.exit_id && s.resolved_engine !== "xray") ? c.exit_id : "";
  return { entry, exit };
}

function ServerGroup({ label, servers }: { label: string; servers: Server[] }) {
  if (servers.length === 0) return null;
  return (
    <optgroup label={label}>
      {servers.map((s) => (
        <option key={s.profile.id} value={s.profile.id}>
          {optionLabel(s)}
        </option>
      ))}
    </optgroup>
  );
}

function Hop({ icon, title, detail, highlight }: { icon: ReactNode; title: string; detail: string; highlight?: boolean }) {
  return (
    <div
      className={cn(
        "flex min-w-0 items-center gap-3 rounded-xl border px-3 py-2.5 sm:flex-1",
        highlight ? "border-accent/40 bg-accent/5" : "border-border bg-elevated/50",
      )}
    >
      <IconChip tone={highlight ? "accent" : "neutral"}>{icon}</IconChip>
      <div className="min-w-0">
        <div className="truncate text-sm font-semibold text-fg" title={title}>
          {title}
        </div>
        <div className="truncate text-[13px] text-muted">{detail}</div>
      </div>
    </div>
  );
}

function HopArrow() {
  return <ArrowRight aria-hidden className="h-4 w-4 shrink-0 rotate-90 self-center text-subtle sm:rotate-0" />;
}
