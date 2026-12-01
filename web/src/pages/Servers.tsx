import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowDownNarrowWide, Globe, Link2, Plus, Search, SearchX, Server as ServerIcon, Waypoints, Zap } from "lucide-react";
import { api, explain } from "@/lib/api";
import { cn } from "@/lib/cn";
import { useJobs } from "@/store/jobs";
import {
  Badge,
  Button,
  Card,
  CardBody,
  CardHeader,
  EmptyState,
  IconChip,
  Input,
  Notice,
  PageHeader,
  PageLoader,
  Progress,
  Segmented,
  Select,
  Spinner,
} from "@/ui/kit";
import { useConfirm, useToast } from "@/ui/overlay";
import { LoadError } from "@/components/Fallbacks";
import { AddLinkDialog, AddSubscriptionDialog, EditServerDialog } from "@/components/ServerDialogs";
import { ServerList, type RowAction } from "@/components/ServerList";
import { ServerSubscriptions } from "@/components/ServerSubscriptions";
import type { Server } from "@/lib/types";

type Group = "vpn" | "proxy";

const isProxy = (s: Server) => s.profile.protocol === "socks";

const matches = (s: Server, query: string) => {
  const q = query.trim().toLowerCase();
  return !q || s.profile.name.toLowerCase().includes(q) || `${s.profile.server}:${s.profile.port}`.toLowerCase().includes(q);
};

export default function Servers() {
  const qc = useQueryClient();
  const navigate = useNavigate();
  const { toast } = useToast();
  const confirm = useConfirm();
  const [params, setParams] = useSearchParams();

  const [group, setGroup] = useState<Group>("vpn");
  const [proto, setProto] = useState("");
  const [sortDelay, setSortDelay] = useState(false);
  const [addSubOpen, setAddSubOpen] = useState(false);
  const [addLinkOpen, setAddLinkOpen] = useState(false);
  const [editing, setEditing] = useState<Server | null>(null);
  const [skipped, setSkipped] = useState<Record<string, string[]>>({});
  const [selecting, setSelecting] = useState<string | null>(null);
  const [pending, setPending] = useState<Record<string, RowAction | undefined>>({});
  const pendingRef = useRef(pending);
  const [starting, setStarting] = useState(false);

  const subs = useQuery({ queryKey: ["subs"], queryFn: api.listSubs });
  const servers = useQuery({ queryKey: ["servers"], queryFn: () => api.listServers(), refetchInterval: 30_000 });
  const conn = useQuery({ queryKey: ["connection"], queryFn: api.connection, refetchInterval: 5000 });
  const chain = useQuery({ queryKey: ["chain"], queryFn: api.getChain });

  const activeTag = conn.data?.status.active_tag ?? "";
  const all = useMemo(() => servers.data ?? [], [servers.data]);

  // The search text lives in the URL (?q=), which the shell's quick-jump sets.
  const search = params.get("q") ?? "";
  const handledQuery = useRef<string | null>(null);
  const setSearch = (value: string) => {
    handledQuery.current = value;
    setParams(
      (prev) => {
        const next = new URLSearchParams(prev);
        if (value) next.set("q", value);
        else next.delete("q");
        return next;
      },
      { replace: true },
    );
  };

  // A query that arrived with the link (not typed here) may name a proxy:
  // open the tab that actually has the match.
  useEffect(() => {
    if (!servers.data || handledQuery.current === search) return;
    handledQuery.current = search;
    if (!search) return;
    const hit = (proxy: boolean) => servers.data.some((s) => isProxy(s) === proxy && matches(s, search));
    setGroup((g) => (hit(g === "proxy") ? g : hit(g !== "proxy") ? (g === "proxy" ? "vpn" : "proxy") : g));
  }, [search, servers.data]);

  // Test-all runs as a background job; the shell feeds the store.
  const t = useJobs((s) => s.testAll);
  const lastJob = useRef({ id: t.id, finished: t.finished });
  useEffect(() => {
    const prev = lastJob.current;
    lastJob.current = { id: t.id, finished: t.finished };
    if (prev.id === null || t.id !== null) return;
    qc.invalidateQueries({ queryKey: ["servers"] });
    if (t.error) toast("error", t.error);
    else if (t.finished !== prev.finished) toast("success", "Finished testing servers");
  }, [t.id, t.finished, t.error, qc, toast]);

  const list = useMemo(() => {
    let l = all.filter((s) => isProxy(s) === (group === "proxy") && matches(s, search));
    if (group === "vpn" && proto) l = l.filter((s) => s.profile.protocol === proto);
    if (sortDelay) l = [...l].sort((a, b) => (a.delay_ms ?? Infinity) - (b.delay_ms ?? Infinity));
    return l;
  }, [all, group, search, proto, sortDelay]);

  if (servers.isPending) return <PageLoader />;
  if (servers.isError) return <LoadError error={servers.error} retry={() => servers.refetch()} />;

  const proxyCount = all.filter(isProxy).length;
  const vpnCount = all.length - proxyCount;
  const groupCount = group === "proxy" ? proxyCount : vpnCount;
  const filtered = search.trim() !== "" || (group === "vpn" && proto !== "");
  const testing = t.id !== null;

  const mark = (id: string, action?: RowAction) => {
    const next = { ...pendingRef.current, [id]: action };
    pendingRef.current = next;
    setPending(next);
  };

  /** Runs one action on a row; a row takes one action at a time. */
  const onRow = async (s: Server, action: RowAction, fn: () => Promise<void>) => {
    const id = s.profile.id;
    if (pendingRef.current[id]) return;
    mark(id, action);
    try {
      await fn();
    } catch (e) {
      // Includes the 409 the gateway answers when the server is the active
      // route or part of the active Double VPN.
      toast("error", explain(e));
    } finally {
      mark(id);
    }
  };

  const select = async (target: string) => {
    if (selecting !== null) return;
    if (target === "direct") {
      const ok = await confirm({
        title: "Switch to Direct?",
        description: "WiFi devices will use your normal internet connection without the VPN until you pick a server again.",
        confirmLabel: "Use Direct",
      });
      if (!ok) return;
    }
    setSelecting(target);
    try {
      await api.select(target);
      toast("success", "Route switched");
      await qc.invalidateQueries({ queryKey: ["connection"] });
      qc.invalidateQueries({ queryKey: ["chain"] });
      qc.invalidateQueries({ queryKey: ["servers"] });
    } catch (e) {
      toast("error", explain(e));
    } finally {
      setSelecting(null);
    }
  };

  const toggle = (s: Server, enabled: boolean) =>
    onRow(s, "toggle", async () => {
      await api.updateServer(s.profile.id, { enabled });
      toast("success", enabled ? "Server turned on" : "Server turned off");
      await qc.invalidateQueries({ queryKey: ["servers"] });
    });

  const test = (s: Server) =>
    onRow(s, "test", async () => {
      const r = await api.testServer(s.profile.id);
      if (r.ok && r.delay_ms != null) toast("success", `Delay ${r.delay_ms} ms`);
      else toast("info", "No answer");
      await qc.invalidateQueries({ queryKey: ["servers"] });
    });

  const remove = async (s: Server) => {
    if (pendingRef.current[s.profile.id]) return;
    const ok = await confirm({
      title: `Delete ${s.profile.name}?`,
      description: s.profile.subscription_id
        ? "The server is removed from the gateway. It may come back the next time its subscription is refreshed."
        : "The server is removed from the gateway. This cannot be undone.",
      confirmLabel: "Delete",
      danger: true,
    });
    if (!ok) return;
    onRow(s, "delete", async () => {
      await api.deleteServer(s.profile.id);
      toast("success", "Server deleted");
      qc.invalidateQueries({ queryKey: ["subs"] });
      qc.invalidateQueries({ queryKey: ["chain"] });
      await qc.invalidateQueries({ queryKey: ["servers"] });
    });
  };

  const startTestAll = async () => {
    if (starting || testing) return;
    setStarting(true);
    try {
      const r = await api.testAll();
      useJobs.getState().begin("test-all", r.job_id);
    } catch (e) {
      toast("error", explain(e));
    } finally {
      setStarting(false);
    }
  };

  const clearFilters = () => {
    setSearch("");
    setProto("");
  };

  const nameOf = (id?: string) => all.find((s) => s.profile.id === id)?.profile.name;

  return (
    <div className="space-y-5">
      <PageHeader
        title="Servers"
        description="The VPN servers and proxies this gateway can route WiFi traffic through."
        actions={
          <>
            <Button variant="secondary" onClick={() => setAddLinkOpen(true)}>
              <Link2 className="h-4 w-4" /> Add link
            </Button>
            <Button onClick={() => setAddSubOpen(true)}>
              <Plus className="h-4 w-4" /> Add subscription
            </Button>
          </>
        }
      />

      {subs.isError ? (
        <Notice tone="danger">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span>Couldn't load subscriptions: {explain(subs.error)}</span>
            <Button variant="secondary" size="sm" onClick={() => subs.refetch()}>
              Try again
            </Button>
          </div>
        </Notice>
      ) : (
        subs.data &&
        subs.data.length > 0 && (
          <ServerSubscriptions
            subs={subs.data}
            skipped={skipped}
            onSkipped={(id, lines) => setSkipped((m) => ({ ...m, [id]: lines }))}
          />
        )
      )}

      {activeTag === "chain" && (
        <Notice tone="accent" icon={<Waypoints className="h-4 w-4" />}>
          <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
            <span>
              Double VPN is active
              {chain.data && (
                <>
                  : traffic enters through{" "}
                  <span className="font-medium text-fg">{nameOf(chain.data.entry_id) ?? "the entry server"}</span> and leaves through{" "}
                  <span className="font-medium text-fg">{nameOf(chain.data.exit_id) ?? "the exit server"}</span>
                </>
              )}
              . Picking a route here turns it off.
            </span>
            <Button variant="secondary" size="sm" className="h-9" onClick={() => navigate("/chain")}>
              Open Double VPN
            </Button>
          </div>
        </Notice>
      )}

      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
        <RouteTile
          icon={<Zap className="h-[18px] w-[18px]" />}
          title="Auto"
          detail="Fastest server"
          active={activeTag === "auto"}
          loading={selecting === "auto"}
          disabled={selecting !== null}
          onClick={() => select("auto")}
        />
        <RouteTile
          icon={<Globe className="h-[18px] w-[18px]" />}
          title="Direct"
          detail="No VPN"
          active={activeTag === "direct"}
          loading={selecting === "direct"}
          disabled={selecting !== null}
          onClick={() => select("direct")}
        />
      </div>

      <Card>
        <CardHeader
          title="Server list"
          subtitle={filtered ? `Showing ${list.length} of ${groupCount}` : undefined}
          action={
            <Button variant="secondary" size="sm" className="h-9" loading={starting} disabled={testing || all.length === 0} onClick={startTestAll}>
              {!starting && <Zap className="h-4 w-4" />} Test all
            </Button>
          }
        />
        <CardBody className="space-y-4">
          {testing && (
            <div>
              <div className="mb-1.5 flex items-center justify-between gap-3 text-[13px]">
                <span className="min-w-0 truncate">
                  <span className="font-medium text-fg">{t.mine ? "Testing servers" : "Background test running"}</span>
                  {t.step && <span className="text-muted"> · {t.step}</span>}
                </span>
                <span className="shrink-0 text-muted tabular-nums">{Math.round(t.pct)}%</span>
              </div>
              <Progress value={t.pct} />
            </div>
          )}

          <div className="flex flex-col gap-3 xl:flex-row xl:items-center">
            <Segmented
              value={group}
              onChange={setGroup}
              className="self-start"
              options={[
                { value: "vpn", label: `VPN servers (${vpnCount})` },
                { value: "proxy", label: `SOCKS5 proxies (${proxyCount})` },
              ]}
            />
            <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2">
              <div className="relative min-w-[11rem] flex-1">
                <Search className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-subtle" />
                <Input
                  type="search"
                  value={search}
                  onChange={(e) => setSearch(e.target.value)}
                  placeholder="Search by name or address"
                  aria-label="Search servers"
                  className="pl-9"
                />
              </div>
              {group === "vpn" && (
                <Select value={proto} onChange={(e) => setProto(e.target.value)} aria-label="Protocol" className="w-auto min-w-[9.5rem] flex-1 sm:flex-none">
                  <option value="">All protocols</option>
                  <option value="vless">VLESS</option>
                  <option value="vmess">VMess</option>
                  <option value="trojan">Trojan</option>
                  <option value="shadowsocks">Shadowsocks</option>
                  <option value="hysteria2">Hysteria2</option>
                  <option value="tuic">TUIC</option>
                </Select>
              )}
              <Button
                variant="secondary"
                aria-pressed={sortDelay}
                className={cn(sortDelay && "border-accent/40 bg-accent/10 text-accent hover:bg-accent/15")}
                onClick={() => setSortDelay((v) => !v)}
              >
                <ArrowDownNarrowWide className="h-4 w-4" /> Sort by delay
              </Button>
            </div>
          </div>

          {all.length === 0 ? (
            <EmptyState
              icon={<ServerIcon className="h-5 w-5" />}
              title="No servers yet"
              description="Add a subscription from your VPN provider, or paste a single share link."
              action={
                <div className="flex flex-wrap justify-center gap-2">
                  <Button variant="secondary" onClick={() => setAddLinkOpen(true)}>
                    <Link2 className="h-4 w-4" /> Add link
                  </Button>
                  <Button onClick={() => setAddSubOpen(true)}>
                    <Plus className="h-4 w-4" /> Add subscription
                  </Button>
                </div>
              }
            />
          ) : list.length === 0 ? (
            filtered ? (
              <EmptyState
                icon={<SearchX className="h-5 w-5" />}
                title="No matches"
                description={`No ${group === "proxy" ? "SOCKS5 proxy" : "VPN server"} matches the search or filter.`}
                action={
                  <Button variant="secondary" onClick={clearFilters}>
                    Clear filters
                  </Button>
                }
              />
            ) : (
              <EmptyState
                icon={<ServerIcon className="h-5 w-5" />}
                title={group === "proxy" ? "No SOCKS5 proxies" : "No VPN servers"}
                description={
                  group === "proxy"
                    ? "Paste a socks:// or socks5:// link to add a proxy."
                    : "Add a subscription or paste a share link to add a VPN server."
                }
                action={
                  <Button variant="secondary" onClick={() => setAddLinkOpen(true)}>
                    <Link2 className="h-4 w-4" /> Add link
                  </Button>
                }
              />
            )
          ) : (
            <ServerList
              servers={list}
              activeTag={activeTag}
              pending={pending}
              selecting={selecting}
              onConnect={(s) => select(s.profile.id)}
              onToggle={toggle}
              onTest={test}
              onEdit={setEditing}
              onDelete={remove}
            />
          )}
        </CardBody>
      </Card>

      <AddSubscriptionDialog
        open={addSubOpen}
        onClose={() => setAddSubOpen(false)}
        onSkipped={(id, lines) => setSkipped((m) => ({ ...m, [id]: lines }))}
      />
      <AddLinkDialog open={addLinkOpen} onClose={() => setAddLinkOpen(false)} />
      {editing && <EditServerDialog key={editing.profile.id} server={editing} onClose={() => setEditing(null)} />}
    </div>
  );
}

function RouteTile({
  icon,
  title,
  detail,
  active,
  loading,
  disabled,
  onClick,
}: {
  icon: ReactNode;
  title: string;
  detail: string;
  active: boolean;
  loading: boolean;
  disabled: boolean;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      aria-pressed={active}
      disabled={disabled || active}
      onClick={onClick}
      className={cn(
        "flex items-center gap-3 rounded-2xl border px-4 py-3 text-left shadow-card transition",
        active ? "border-accent/40 bg-accent/5" : "border-border bg-surface hover:bg-elevated disabled:opacity-60",
      )}
    >
      <IconChip tone={active ? "accent" : "neutral"}>{icon}</IconChip>
      <span className="min-w-0 flex-1">
        <span className="block truncate text-sm font-semibold text-fg">{title}</span>
        <span className="block truncate text-[13px] text-muted">{detail}</span>
      </span>
      {loading ? <Spinner className="h-4 w-4" /> : active && <Badge tone="accent">Active</Badge>}
    </button>
  );
}
