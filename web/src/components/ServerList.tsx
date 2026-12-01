// The server list on the Servers page: a table from `md` up, stacked rows on
// phones, so every action is reachable without horizontal scrolling.

import { useEffect, useRef, useState, useSyncExternalStore, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { Gauge, MoreHorizontal, Pencil, Trash2 } from "lucide-react";
import { absTime, ago } from "@/lib/format";
import { delayTone } from "@/lib/status";
import { cn } from "@/lib/cn";
import { Badge, Button, Progress, Spinner, Switch, Table, Td, Th, Tr, type Tone } from "@/ui/kit";
import type { Server } from "@/lib/types";

export type RowAction = "toggle" | "test" | "delete";

interface Props {
  servers: Server[];
  activeTag: string;
  /** The action in flight for a server id, if any. */
  pending: Record<string, RowAction | undefined>;
  /** Route target being switched to (a server id, "auto" or "direct"). */
  selecting: string | null;
  onConnect: (s: Server) => void;
  onToggle: (s: Server, enabled: boolean) => void;
  onTest: (s: Server) => void;
  onEdit: (s: Server) => void;
  onDelete: (s: Server) => void;
}

export function ServerList(props: Props) {
  const wide = useIsWide();
  const { servers, activeTag, pending } = props;

  if (!wide) {
    return (
      <ul className="scroll-thin max-h-[62vh] divide-y divide-border overflow-y-auto">
        {servers.map((s) => {
          const active = activeTag === `srv-${s.profile.id}`;
          return (
            <li key={s.profile.id} className={cn("space-y-2 px-1 py-3.5", active && "rounded-xl bg-accent/5 px-3")}>
              <div className="min-w-0">
                <div className="truncate text-sm font-semibold text-fg" title={s.profile.name}>
                  {s.profile.name}
                </div>
                <ServerBadges s={s} />
              </div>
              <div className="truncate font-mono text-xs text-muted">{address(s)}</div>
              <div className="flex items-center justify-between gap-3 text-[13px]">
                <DelayValue ms={s.delay_ms} />
                <span className="text-muted">Tested {ago(s.tested_at)}</span>
              </div>
              <div className="flex items-center gap-2 pt-0.5">
                <Switch
                  checked={s.enabled}
                  disabled={pending[s.profile.id] !== undefined}
                  onChange={(v) => props.onToggle(s, v)}
                  label={`Use ${s.profile.name}`}
                />
                <span className="text-[13px] text-muted">{s.enabled ? "On" : "Off"}</span>
                <span className="ml-auto flex items-center gap-2">
                  <ConnectButton s={s} active={active} selecting={props.selecting} onConnect={props.onConnect} className="h-9" />
                  <RowMenu s={s} busy={pending[s.profile.id] !== undefined} {...props} />
                </span>
              </div>
            </li>
          );
        })}
      </ul>
    );
  }

  return (
    // Table's wrapper is the scroll container, which keeps the header sticky.
    <Table className="max-h-[62vh] overflow-y-auto">
      <thead>
        <tr>
          <Th>Name</Th>
          <Th className="hidden xl:table-cell">Address</Th>
          <Th>Delay</Th>
          <Th className="hidden lg:table-cell">Tested</Th>
          <Th>On</Th>
          <Th className="text-right">
            <span className="sr-only">Actions</span>
          </Th>
        </tr>
      </thead>
      <tbody>
        {servers.map((s) => {
          const active = activeTag === `srv-${s.profile.id}`;
          return (
            <Tr key={s.profile.id} active={active}>
              {/* w-full + max-w-0 lets this column take the spare width and truncate. */}
              <Td className="w-full max-w-0">
                <div className="truncate font-medium text-fg" title={s.profile.name}>
                  {s.profile.name}
                </div>
                <ServerBadges s={s} />
                <div className="mt-1 truncate font-mono text-xs text-muted xl:hidden">{address(s)}</div>
              </Td>
              <Td className="hidden xl:table-cell">
                <div className="max-w-[15rem] truncate font-mono text-xs text-muted" title={address(s)}>
                  {address(s)}
                </div>
              </Td>
              <Td>
                <div className="w-20">
                  <DelayValue ms={s.delay_ms} />
                  {s.delay_ms != null && <Progress value={delayScore(s.delay_ms)} tone={delayTone(s.delay_ms)} className="mt-1.5 h-1" />}
                </div>
              </Td>
              <Td className="hidden whitespace-nowrap text-[13px] text-muted lg:table-cell" title={absTime(s.tested_at)}>
                {ago(s.tested_at)}
              </Td>
              <Td>
                <Switch
                  checked={s.enabled}
                  disabled={pending[s.profile.id] !== undefined}
                  onChange={(v) => props.onToggle(s, v)}
                  label={`Use ${s.profile.name}`}
                />
              </Td>
              <Td>
                <div className="flex items-center justify-end gap-1.5">
                  <ConnectButton s={s} active={active} selecting={props.selecting} onConnect={props.onConnect} />
                  <RowMenu s={s} busy={pending[s.profile.id] !== undefined} {...props} />
                </div>
              </Td>
            </Tr>
          );
        })}
      </tbody>
    </Table>
  );
}

const address = (s: Server) => `${s.profile.server}:${s.profile.port}`;

/** 0 ms fills the bar, 2000 ms or more empties it. */
const delayScore = (ms: number) => 100 * (1 - Math.min(Math.max(ms, 0), 2000) / 2000);

const textTones: Record<Tone, string> = {
  neutral: "text-muted",
  accent: "text-accent",
  info: "text-info",
  ok: "text-ok",
  warn: "text-warn",
  danger: "text-danger",
};

function DelayValue({ ms }: { ms: number | null }) {
  if (ms == null) return <span className="text-muted">—</span>;
  return <span className={cn("whitespace-nowrap font-medium tabular-nums", textTones[delayTone(ms)])}>{ms} ms</span>;
}

function ServerBadges({ s }: { s: Server }) {
  const transport = s.profile.transport?.type;
  return (
    <div className="mt-1 flex flex-wrap gap-1">
      <Badge>{s.profile.protocol.toUpperCase()}</Badge>
      {transport && transport !== "tcp" && <Badge>{transport}</Badge>}
      {s.resolved_engine === "xray" && <Badge tone="info">Xray</Badge>}
      {s.stale && <Badge tone="danger">Stale</Badge>}
    </div>
  );
}

function ConnectButton({
  s,
  active,
  selecting,
  onConnect,
  className,
}: {
  s: Server;
  active: boolean;
  selecting: string | null;
  onConnect: (s: Server) => void;
  className?: string;
}) {
  if (active) {
    return (
      <Button size="sm" variant="secondary" disabled className={className}>
        Active
      </Button>
    );
  }
  return (
    <Button
      size="sm"
      className={className}
      loading={selecting === s.profile.id}
      disabled={selecting !== null}
      onClick={() => onConnect(s)}
    >
      Connect
    </Button>
  );
}

/**
 * The "more" menu. It is rendered in a portal with fixed coordinates because
 * the list scrolls inside a clipped container, which would cut off a menu
 * positioned next to the last rows.
 */
function RowMenu({
  s,
  busy,
  onTest,
  onEdit,
  onDelete,
}: {
  s: Server;
  busy: boolean;
  onTest: (s: Server) => void;
  onEdit: (s: Server) => void;
  onDelete: (s: Server) => void;
}) {
  const [pos, setPos] = useState<{ top: number; right: number } | null>(null);
  const button = useRef<HTMLButtonElement>(null);
  const menu = useRef<HTMLDivElement>(null);

  const items: { label: string; icon: ReactNode; run: () => void; danger?: boolean }[] = [
    { label: "Test", icon: <Gauge className="h-4 w-4" />, run: () => onTest(s) },
    { label: "Edit", icon: <Pencil className="h-4 w-4" />, run: () => onEdit(s) },
    { label: "Delete", icon: <Trash2 className="h-4 w-4" />, run: () => onDelete(s), danger: true },
  ];
  const height = items.length * 36 + 10;

  const toggle = () => {
    if (pos) return setPos(null);
    const r = button.current?.getBoundingClientRect();
    if (!r) return;
    const below = r.bottom + 6 + height <= window.innerHeight;
    setPos({ top: below ? r.bottom + 6 : Math.max(8, r.top - 6 - height), right: Math.max(8, window.innerWidth - r.right) });
  };

  useEffect(() => {
    if (!pos) return;
    const close = () => setPos(null);
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      close();
      button.current?.focus();
    };
    const onDown = (e: PointerEvent) => {
      const t = e.target as Node;
      if (!menu.current?.contains(t) && !button.current?.contains(t)) close();
    };
    window.addEventListener("keydown", onKey);
    window.addEventListener("resize", close);
    // Capture, so scrolling the list (not just the window) closes the menu.
    window.addEventListener("scroll", close, true);
    document.addEventListener("pointerdown", onDown);
    return () => {
      window.removeEventListener("keydown", onKey);
      window.removeEventListener("resize", close);
      window.removeEventListener("scroll", close, true);
      document.removeEventListener("pointerdown", onDown);
    };
  }, [pos]);

  return (
    <>
      <Button
        ref={button}
        variant="ghost"
        size="icon-sm"
        className="h-9 w-9"
        aria-label={busy ? `Working on ${s.profile.name}` : `More actions for ${s.profile.name}`}
        aria-haspopup="menu"
        aria-expanded={pos !== null}
        disabled={busy}
        onClick={toggle}
      >
        {busy ? <Spinner className="h-4 w-4" /> : <MoreHorizontal className="h-4 w-4" />}
      </Button>
      {pos &&
        createPortal(
          <div
            ref={menu}
            role="menu"
            style={{ top: pos.top, right: pos.right }}
            className="fixed z-40 w-40 animate-fade-in rounded-xl border border-border bg-surface p-1 shadow-pop"
          >
            {items.map((it, i) => (
              <button
                key={it.label}
                type="button"
                role="menuitem"
                autoFocus={i === 0}
                onClick={() => {
                  setPos(null);
                  it.run();
                }}
                className={cn(
                  "flex h-9 w-full items-center gap-2.5 rounded-lg px-2.5 text-left text-[13px] font-medium transition",
                  "focus:outline-none focus-visible:bg-elevated",
                  it.danger ? "text-danger hover:bg-danger/10" : "text-fg hover:bg-elevated",
                )}
              >
                {it.icon}
                {it.label}
              </button>
            ))}
          </div>,
          document.body,
        )}
    </>
  );
}

const WIDE = "(min-width: 768px)"; // Tailwind's md

function useIsWide() {
  return useSyncExternalStore(
    (notify) => {
      const m = window.matchMedia(WIDE);
      m.addEventListener("change", notify);
      return () => m.removeEventListener("change", notify);
    },
    () => window.matchMedia(WIDE).matches,
  );
}
