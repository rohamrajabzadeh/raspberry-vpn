// Subscription cards on the Servers page.

import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { RefreshCw, Trash2 } from "lucide-react";
import { api, explain } from "@/lib/api";
import { ago, bytes } from "@/lib/format";
import { cn } from "@/lib/cn";
import { Badge, Button, Card, Progress, Switch, type Tone } from "@/ui/kit";
import { useConfirm, useToast } from "@/ui/overlay";
import { importSummary, SkippedLinesDialog } from "@/components/ServerDialogs";
import type { Subscription } from "@/lib/types";

interface Props {
  subs: Subscription[];
  /** Lines the latest import skipped, by subscription id. */
  skipped: Record<string, string[]>;
  onSkipped: (subId: string, lines: string[]) => void;
}

export function ServerSubscriptions({ subs, skipped, onSkipped }: Props) {
  const [showing, setShowing] = useState<string[] | null>(null);
  return (
    <section className="space-y-3">
      <h2 className="text-[15px] font-semibold tracking-[-0.01em] text-fg">Subscriptions</h2>
      <div className="grid grid-cols-1 gap-5 md:grid-cols-2 xl:grid-cols-3">
        {subs.map((sub) => (
          <SubscriptionCard
            key={sub.id}
            sub={sub}
            skipped={skipped[sub.id] ?? []}
            onSkipped={(lines) => onSkipped(sub.id, lines)}
            onShowSkipped={setShowing}
          />
        ))}
      </div>
      <SkippedLinesDialog lines={showing} onClose={() => setShowing(null)} />
    </section>
  );
}

function SubscriptionCard({
  sub,
  skipped,
  onSkipped,
  onShowSkipped,
}: {
  sub: Subscription;
  skipped: string[];
  onSkipped: (lines: string[]) => void;
  onShowSkipped: (lines: string[]) => void;
}) {
  const qc = useQueryClient();
  const { toast } = useToast();
  const confirm = useConfirm();
  const [busy, setBusy] = useState<"" | "refresh" | "delete" | "tunnel">("");

  const invalidate = () => {
    qc.invalidateQueries({ queryKey: ["subs"] });
    qc.invalidateQueries({ queryKey: ["servers"] });
  };

  const refresh = async () => {
    if (busy) return;
    setBusy("refresh");
    try {
      const r = await api.refreshSub(sub.id);
      toast("success", importSummary(r));
      onSkipped(r.errors ?? []);
    } catch (e) {
      toast("error", explain(e));
    } finally {
      // Also after a failure: the server records the failed fetch on the subscription.
      invalidate();
      setBusy("");
    }
  };

  const remove = async () => {
    if (busy) return;
    const ok = await confirm({
      title: `Delete ${sub.name || "this subscription"}?`,
      description:
        sub.server_count > 0
          ? `Its ${sub.server_count} ${sub.server_count === 1 ? "server is" : "servers are"} removed from the gateway too. This cannot be undone.`
          : "This cannot be undone.",
      confirmLabel: "Delete",
      danger: true,
    });
    if (!ok) return;
    setBusy("delete");
    try {
      await api.deleteSub(sub.id);
      toast("success", "Subscription deleted");
      invalidate();
    } catch (e) {
      // 409: one of its servers is the active route; the server says which.
      toast("error", explain(e));
    } finally {
      setBusy("");
    }
  };

  const setTunnel = async (on: boolean) => {
    if (busy) return;
    setBusy("tunnel");
    try {
      await api.updateSub(sub.id, { fetch_via_tunnel: on });
      toast("success", on ? "Subscription set to fetch through the VPN" : "Subscription set to fetch directly");
      await qc.invalidateQueries({ queryKey: ["subs"] });
    } catch (e) {
      toast("error", explain(e));
    } finally {
      setBusy("");
    }
  };

  const used = sub.userinfo_upload + sub.userinfo_download;
  const usedPct = sub.userinfo_total > 0 ? (used / sub.userinfo_total) * 100 : 0;
  const expiry = sub.userinfo_expire > 0 ? expiryInfo(sub.userinfo_expire) : null;
  const ok = sub.last_status === "ok";
  const neverFetched = !sub.last_fetch_at && !sub.last_status;

  return (
    <Card className="flex flex-col gap-4 p-5">
      <div className="flex items-start gap-3">
        <div className="min-w-0 flex-1">
          <div className="truncate text-sm font-semibold text-fg" title={sub.name}>
            {sub.name || sub.host}
          </div>
          <div className="truncate text-[13px] text-muted">{sub.host}</div>
        </div>
        {neverFetched ? (
          <Badge>Not fetched yet</Badge>
        ) : (
          <Badge tone={ok ? "ok" : "danger"} dot>
            {ok ? "Up to date" : "Fetch failed"}
          </Badge>
        )}
      </div>

      {!ok && !neverFetched && sub.last_status && <p className="break-words text-xs leading-snug text-danger">{sub.last_status}</p>}

      <p className="text-[13px] text-muted">
        <span className="font-medium text-fg tabular-nums">{sub.server_count}</span> {sub.server_count === 1 ? "server" : "servers"} ·
        fetched {ago(sub.last_fetch_at)}
      </p>

      {sub.userinfo_total > 0 && (
        <div>
          <div className="mb-1.5 flex items-center justify-between gap-3 text-[13px]">
            <span className="font-medium text-fg">Data used</span>
            <span className="text-muted tabular-nums">
              {bytes(used)} / {bytes(sub.userinfo_total)}
            </span>
          </div>
          <Progress value={usedPct} tone={usedPct > 90 ? "danger" : usedPct > 75 ? "warn" : "info"} />
        </div>
      )}

      {expiry && <p className={cn("text-[13px]", expiryText[expiry.tone])}>{expiry.label}</p>}

      {skipped.length > 0 && (
        <button
          type="button"
          onClick={() => onShowSkipped(skipped)}
          className="-my-1 self-start py-1 text-[13px] font-medium text-accent underline-offset-2 hover:underline"
        >
          View {skipped.length} skipped {skipped.length === 1 ? "line" : "lines"}
        </button>
      )}

      <div className="mt-auto flex items-center gap-2 border-t border-border pt-4">
        <Switch checked={sub.fetch_via_tunnel} onChange={setTunnel} disabled={busy !== ""} label="Fetch through VPN" />
        <span className="min-w-0 flex-1 truncate text-[13px] text-muted">Fetch through VPN</span>
        <Button
          variant="ghost"
          size="icon-sm"
          className="h-9 w-9"
          aria-label={`Refresh ${sub.name || sub.host}`}
          disabled={busy !== ""}
          onClick={refresh}
        >
          <RefreshCw className={cn("h-4 w-4", busy === "refresh" && "animate-spin")} />
        </Button>
        <Button
          variant="ghost"
          size="icon-sm"
          className="h-9 w-9"
          aria-label={`Delete ${sub.name || sub.host}`}
          loading={busy === "delete"}
          disabled={busy !== ""}
          onClick={remove}
        >
          {busy !== "delete" && <Trash2 className="h-4 w-4" />}
        </Button>
      </div>
    </Card>
  );
}

const expiryText: Record<Tone, string> = {
  neutral: "text-muted",
  accent: "text-accent",
  info: "text-info",
  ok: "text-ok",
  warn: "text-warn",
  danger: "text-danger",
};

function expiryInfo(unix: number): { label: string; tone: Tone } {
  const date = new Date(unix * 1000).toLocaleDateString(undefined, { year: "numeric", month: "short", day: "numeric" });
  const days = (unix - Date.now() / 1000) / 86_400;
  if (days < 0) return { label: `Expired on ${date}`, tone: "danger" };
  if (days < 7) {
    const left = Math.floor(days);
    return { label: `Expires on ${date} (${left < 1 ? "less than a day" : left === 1 ? "1 day" : `${left} days`} left)`, tone: "warn" };
  }
  return { label: `Expires on ${date}`, tone: "neutral" };
}
