import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { NavLink, useLocation, useNavigate } from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  ChevronsUpDown,
  Gauge,
  Globe,
  LayoutGrid,
  Link2,
  LogOut,
  Menu,
  Moon,
  ScrollText,
  Search,
  Server,
  Settings as Cog,
  ShieldCheck,
  Sun,
  Wifi,
  WifiOff,
  X,
  type LucideIcon,
} from "lucide-react";
import { api } from "@/lib/api";
import { useAuth } from "@/lib/auth";
import { useTheme } from "@/lib/theme";
import { useWebSocket } from "@/lib/ws";
import { useLive } from "@/store/live";
import { useJobs } from "@/store/jobs";
import { cn } from "@/lib/cn";
import { connLabel, connTone } from "@/lib/status";
import { Badge, Dot, Kbd } from "@/ui/kit";
import type { JobProgress, MetricsFrame } from "@/lib/types";

interface NavItem {
  to: string;
  label: string;
  icon: LucideIcon;
  end?: boolean;
  keywords?: string;
}

const groups: { title: string; items: NavItem[] }[] = [
  {
    title: "General",
    items: [
      { to: "/", label: "Dashboard", icon: LayoutGrid, end: true, keywords: "home overview status" },
      { to: "/servers", label: "Servers", icon: Server, keywords: "subscriptions proxies vless vmess socks" },
      { to: "/chain", label: "Double VPN", icon: Link2, keywords: "chain two hop exit entry" },
      { to: "/speedtest", label: "Speed Test", icon: Gauge, keywords: "bandwidth download upload" },
    ],
  },
  {
    title: "Network",
    items: [
      { to: "/network", label: "WiFi", icon: Wifi, keywords: "access point ssid clients hotspot" },
      { to: "/dns", label: "DNS", icon: Globe, keywords: "resolver doh dot rules" },
    ],
  },
  {
    title: "System",
    items: [
      { to: "/logs", label: "Logs", icon: ScrollText, keywords: "events audit sing-box xray" },
      { to: "/settings", label: "Settings", icon: Cog, keywords: "password kill switch theme about" },
    ],
  },
];

const allItems = groups.flatMap((g) => g.items);

export function AppShell({ children }: { children: ReactNode }) {
  const { user, logout } = useAuth();
  const navigate = useNavigate();
  const location = useLocation();
  const push = useLive((s) => s.push);
  const latest = useLive((s) => s.latest);
  const [drawer, setDrawer] = useState(false);

  // One app-wide metrics subscription feeds the live store for every page.
  // Metrics arrive every second, so five quiet seconds means a dead socket.
  const { connected } = useWebSocket<MetricsFrame>("/ws/metrics", push, { staleMs: 5000 });
  useJobFeed();
  const { data: summary } = useQuery({ queryKey: ["summary"], queryFn: api.summary, staleTime: 60_000 });

  useEffect(() => setDrawer(false), [location.pathname]);

  const onLogout = async () => {
    await logout();
    navigate("/login");
  };

  const sidebar = (
    <Sidebar
      hostname={summary?.hostname}
      version={summary?.resberryd}
      state={latest?.state}
      user={user}
      onLogout={onLogout}
    />
  );

  return (
    <div className="flex h-full bg-bg">
      <aside className="hidden w-[264px] shrink-0 lg:block">{sidebar}</aside>

      {drawer && (
        <div className="fixed inset-0 z-40 lg:hidden">
          <div className="absolute inset-0 animate-fade-in bg-black/40" onClick={() => setDrawer(false)} />
          <div className="absolute inset-y-0 left-0 w-[280px] animate-slide-in bg-bg shadow-pop">
            <button
              type="button"
              aria-label="Close menu"
              onClick={() => setDrawer(false)}
              className="absolute right-3 top-4 rounded-lg p-1.5 text-muted hover:bg-elevated hover:text-fg"
            >
              <X className="h-5 w-5" />
            </button>
            {sidebar}
          </div>
        </div>
      )}

      <div className="flex min-w-0 flex-1 flex-col lg:py-3 lg:pr-3">
        <div className="flex min-h-0 flex-1 flex-col overflow-hidden bg-panel lg:rounded-3xl lg:border lg:border-border lg:shadow-card">
          <header className="flex items-center gap-3 border-b border-border px-4 py-3 lg:px-6">
            <button
              type="button"
              aria-label="Open menu"
              onClick={() => setDrawer(true)}
              className="rounded-xl border border-border bg-surface p-2 text-muted shadow-xs hover:text-fg lg:hidden"
            >
              <Menu className="h-5 w-5" />
            </button>

            <QuickJump />

            <div className="ml-auto flex items-center gap-2">
              {!connected && (
                <Badge tone="warn" className="hidden sm:inline-flex">
                  <WifiOff className="h-3 w-3" /> Reconnecting
                </Badge>
              )}
              {latest && (
                <button
                  type="button"
                  onClick={() => navigate("/")}
                  title="Connection status"
                  className="hidden h-10 items-center gap-2 rounded-xl border border-border bg-surface px-3 text-[13px] font-medium text-fg shadow-xs transition hover:bg-elevated sm:flex"
                >
                  <Dot tone={connTone(latest.state)} pulse={latest.state === "connected"} />
                  {connLabel(latest.state)}
                </button>
              )}
              <ThemeToggle />
            </div>
          </header>

          <main className="scroll-thin min-h-0 flex-1 overflow-y-auto">
            <div className="mx-auto w-full max-w-[1400px] p-4 pb-10 lg:p-6">{children}</div>
          </main>
        </div>
      </div>
    </div>
  );
}

/** Keeps the job store in step with the gateway for the whole session. */
function useJobFeed() {
  const qc = useQueryClient();
  const onFrame = useJobs((s) => s.onFrame);
  const adopt = useJobs((s) => s.adopt);
  const sweep = useJobs((s) => s.sweep);

  useWebSocket<JobProgress>("/ws/jobs", (p) => {
    onFrame(p);
    if (p.done) {
      qc.invalidateQueries({ queryKey: p.kind === "speedtest" ? ["speedHistory"] : ["servers"] });
    }
  });

  // Jobs already running when the page loads (or started in another tab).
  useEffect(() => {
    api.activeJobs().then(adopt).catch(() => {});
    const t = window.setInterval(() => sweep(Date.now()), 10_000);
    return () => window.clearInterval(t);
  }, [adopt, sweep]);
}

function Sidebar({
  hostname,
  version,
  state,
  user,
  onLogout,
}: {
  hostname?: string;
  version?: string;
  state?: MetricsFrame["state"];
  user: string | null;
  onLogout: () => void;
}) {
  return (
    <div className="flex h-full flex-col px-4 py-5">
      <div className="flex items-center gap-3 px-2">
        <span className="flex h-10 w-10 shrink-0 items-center justify-center rounded-full bg-accent text-accent-fg shadow-xs">
          <ShieldCheck className="h-5 w-5" />
        </span>
        <div className="min-w-0 flex-1">
          <div className="truncate text-[15px] font-semibold tracking-[-0.01em] text-fg">Resberry VPN</div>
          <div className="truncate text-[13px] text-muted">{hostname ?? "Gateway"}</div>
        </div>
        <ChevronsUpDown className="h-4 w-4 shrink-0 text-subtle" aria-hidden />
      </div>

      <nav className="scroll-thin mt-6 flex-1 space-y-6 overflow-y-auto">
        {groups.map((g) => (
          <div key={g.title} className="border-t border-border pt-5 first:border-t-0 first:pt-0">
            <div className="mb-2 px-3 text-[11.5px] font-medium uppercase tracking-[0.06em] text-muted">{g.title}</div>
            <div className="space-y-1">
              {g.items.map((n) => (
                <NavLink
                  key={n.to}
                  to={n.to}
                  end={n.end}
                  className={({ isActive }) =>
                    cn(
                      "flex items-center gap-3 rounded-xl px-3 py-2.5 text-[15px] transition",
                      isActive
                        ? "bg-surface font-medium text-fg shadow-card ring-1 ring-border"
                        : "text-muted hover:text-fg",
                    )
                  }
                >
                  <n.icon className="h-[18px] w-[18px]" strokeWidth={1.75} />
                  {n.label}
                </NavLink>
              ))}
            </div>
          </div>
        ))}
      </nav>

      <div className="mt-4 space-y-1 border-t border-border pt-4">
        <div className="flex items-center gap-3 px-3 py-2 text-[13px] text-muted">
          <Dot tone={state ? connTone(state) : "neutral"} pulse={state === "connected"} />
          <span className="min-w-0 flex-1 truncate">{state ? connLabel(state) : "Connecting…"}</span>
          {version && <span className="shrink-0 font-mono text-[11px] text-subtle">{version.replace(/^v?/, "v")}</span>}
        </div>
        <button
          type="button"
          onClick={onLogout}
          className="flex w-full items-center gap-3 rounded-xl px-3 py-2.5 text-[15px] text-muted transition hover:text-fg"
        >
          <LogOut className="h-[18px] w-[18px]" strokeWidth={1.75} />
          <span className="min-w-0 flex-1 truncate text-left">Sign out{user ? ` (${user})` : ""}</span>
        </button>
      </div>
    </div>
  );
}

function ThemeToggle() {
  const { dark, setPref } = useTheme();
  return (
    <button
      type="button"
      onClick={() => setPref(dark ? "light" : "dark")}
      aria-label={dark ? "Switch to light theme" : "Switch to dark theme"}
      title={dark ? "Light theme" : "Dark theme"}
      className="flex h-10 w-10 items-center justify-center rounded-xl border border-border bg-surface text-muted shadow-xs transition hover:bg-elevated hover:text-fg"
    >
      {dark ? <Sun className="h-[18px] w-[18px]" /> : <Moon className="h-[18px] w-[18px]" />}
    </button>
  );
}

/** Search box that jumps to a page or a server. "/" focuses it. */
function QuickJump() {
  const navigate = useNavigate();
  const inputRef = useRef<HTMLInputElement>(null);
  const [q, setQ] = useState("");
  const [open, setOpen] = useState(false);
  const [cursor, setCursor] = useState(0);
  const { data: servers } = useQuery({ queryKey: ["servers"], queryFn: () => api.listServers(), enabled: open });

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const el = e.target as HTMLElement | null;
      const typing = el && (el.tagName === "INPUT" || el.tagName === "TEXTAREA" || el.tagName === "SELECT" || el.isContentEditable);
      if (e.key === "/" && !typing && !e.metaKey && !e.ctrlKey) {
        e.preventDefault();
        inputRef.current?.focus();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  const results = useMemo(() => {
    const needle = q.trim().toLowerCase();
    const pages = allItems
      .filter((n) => !needle || `${n.label} ${n.keywords ?? ""}`.toLowerCase().includes(needle))
      .map((n) => ({ key: "p" + n.to, label: n.label, hint: "Page", icon: n.icon, go: () => navigate(n.to) }));
    const srv = needle
      ? (servers ?? [])
          .filter((s) => `${s.profile.name} ${s.profile.server}`.toLowerCase().includes(needle))
          .slice(0, 6)
          .map((s) => ({
            key: "s" + s.profile.id,
            label: s.profile.name,
            hint: s.profile.protocol === "socks" ? "Proxy" : "Server",
            icon: Server,
            go: () => navigate(`/servers?q=${encodeURIComponent(s.profile.name)}`),
          }))
      : [];
    return [...pages, ...srv];
  }, [q, servers, navigate]);

  useEffect(() => setCursor(0), [q]);

  const pick = (i: number) => {
    const r = results[i];
    if (!r) return;
    r.go();
    setQ("");
    setOpen(false);
    inputRef.current?.blur();
  };

  return (
    <div className="relative min-w-0 flex-1 sm:max-w-md">
      <Search className="pointer-events-none absolute left-3.5 top-1/2 h-[18px] w-[18px] -translate-y-1/2 text-subtle" />
      <input
        ref={inputRef}
        value={q}
        onChange={(e) => {
          setQ(e.target.value);
          setOpen(true);
        }}
        onFocus={() => setOpen(true)}
        onBlur={() => window.setTimeout(() => setOpen(false), 120)}
        onKeyDown={(e) => {
          if (e.key === "ArrowDown") {
            e.preventDefault();
            setCursor((c) => Math.min(results.length - 1, c + 1));
          } else if (e.key === "ArrowUp") {
            e.preventDefault();
            setCursor((c) => Math.max(0, c - 1));
          } else if (e.key === "Enter") {
            e.preventDefault();
            pick(cursor);
          } else if (e.key === "Escape") {
            setQ("");
            inputRef.current?.blur();
          }
        }}
        placeholder="Jump to a page or server…"
        aria-label="Search pages and servers"
        className="h-10 w-full rounded-xl border border-border bg-surface pl-10 pr-11 text-sm text-fg shadow-xs transition placeholder:text-subtle focus:border-accent/60 focus:outline-none focus:ring-4 focus:ring-accent/10"
      />
      <span className="pointer-events-none absolute right-2.5 top-1/2 hidden -translate-y-1/2 sm:block">
        <Kbd>/</Kbd>
      </span>

      {open && results.length > 0 && (
        <div className="absolute inset-x-0 top-full z-30 mt-2 max-h-80 animate-fade-in overflow-y-auto rounded-2xl border border-border bg-surface p-1.5 shadow-pop">
          {results.map((r, i) => (
            <button
              key={r.key}
              type="button"
              onMouseDown={(e) => e.preventDefault()}
              onMouseEnter={() => setCursor(i)}
              onClick={() => pick(i)}
              className={cn(
                "flex w-full items-center gap-3 rounded-xl px-3 py-2 text-left text-sm transition",
                i === cursor ? "bg-elevated text-fg" : "text-muted",
              )}
            >
              <r.icon className="h-4 w-4 shrink-0" strokeWidth={1.75} />
              <span className="min-w-0 flex-1 truncate">{r.label}</span>
              <span className="shrink-0 text-xs text-subtle">{r.hint}</span>
            </button>
          ))}
        </div>
      )}
    </div>
  );
}
