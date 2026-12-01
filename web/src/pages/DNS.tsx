import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Info, ListFilter, Plus, Trash2 } from "lucide-react";
import { api, explain } from "@/lib/api";
import { cn } from "@/lib/cn";
import { LoadError } from "@/components/Fallbacks";
import {
  Badge,
  Button,
  Card,
  CardBody,
  CardHeader,
  EmptyState,
  Field,
  Input,
  Notice,
  PageHeader,
  PageLoader,
  Select,
  SettingRow,
  Switch,
} from "@/ui/kit";
import { useToast } from "@/ui/overlay";
import type { DNSProfile } from "@/lib/types";

type Mode = DNSProfile["mode"];

const PRESETS: { name: string; upstream: string; mode: Mode }[] = [
  { name: "Cloudflare", upstream: "1.1.1.1", mode: "tls" },
  { name: "Google", upstream: "8.8.8.8", mode: "tls" },
  { name: "Quad9", upstream: "9.9.9.9", mode: "tls" },
  { name: "AdGuard", upstream: "94.140.14.14", mode: "tls" },
];

const ACTIONS: { value: string; label: string }[] = [
  { value: "upstream", label: "Use upstream" },
  { value: "direct", label: "Resolve directly" },
  { value: "block", label: "Block" },
];

interface RuleRow {
  /** Local identity so rows keep their input while others are removed. */
  key: number;
  match: string;
  action: string;
}

interface Form {
  upstream: string;
  mode: Mode;
  through_tunnel: boolean;
  bootstrap: string;
  ipv4_only: boolean;
  rules: RuleRow[];
}

export default function DNS() {
  const qc = useQueryClient();
  const { toast } = useToast();
  const dns = useQuery({ queryKey: ["dns"], queryFn: api.getDNS });
  const chain = useQuery({ queryKey: ["chain"], queryFn: api.getChain });

  // `base` is what the gateway has stored; `form` is what the user is editing.
  const [base, setBase] = useState<DNSProfile | null>(null);
  const [form, setForm] = useState<Form | null>(null);
  const [saving, setSaving] = useState(false);
  const [focusKey, setFocusKey] = useState<number | null>(null);
  const nextKey = useRef(1);

  const toForm = (p: DNSProfile): Form => ({
    upstream: p.upstream ?? "",
    mode: p.mode,
    through_tunnel: !!p.through_tunnel,
    bootstrap: p.bootstrap ?? "",
    ipv4_only: !!p.ipv4_only,
    rules: (p.rules ?? []).map((r) => ({ key: nextKey.current++, match: r.match ?? "", action: r.action })),
  });

  const seed = (p: DNSProfile) => {
    setBase(p);
    setForm(toForm(p));
    setFocusKey(null);
  };

  const fetched = dns.data;
  useEffect(() => {
    if (!fetched) return;
    // A background refetch must not wipe edits in progress.
    if (base && form && !sameProfile(toProfile(form), base)) return;
    // Nothing new: keep the rows (and the focus) as they are.
    if (base && sameProfile(fetched, base)) return;
    seed(fetched);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [fetched]);

  if (dns.isError && !dns.data) return <LoadError error={dns.error} retry={() => dns.refetch()} />;
  if (!base || !form) return <PageLoader />;

  const set = <K extends keyof Form>(k: K, v: Form[K]) => setForm({ ...form, [k]: v });
  const setRule = (key: number, patch: Partial<RuleRow>) =>
    set("rules", form.rules.map((r) => (r.key === key ? { ...r, ...patch } : r)));

  const addRule = () => {
    const key = nextKey.current++;
    setFocusKey(key);
    set("rules", [...form.rules, { key, match: "", action: "block" }]);
  };

  const upstream = form.upstream.trim();
  const preset = PRESETS.find((p) => p.upstream === upstream);
  const upstreamError = hostError(upstream);
  const bootstrapError = ipError(form.bootstrap.trim());
  const ruleErrors = validateRules(form.rules);
  const valid = !upstreamError && !bootstrapError && ruleErrors.every((e) => !e);
  const dirty = !sameProfile(toProfile(form), base);
  const dotOverridden = chain.data?.valid === true && form.mode === "tls";

  const save = async () => {
    if (saving || !dirty || !valid) return;
    setSaving(true);
    try {
      const sent = toProfile(form);
      const r = await api.putDNS(sent);
      seed(r?.profile ?? sent);
      qc.invalidateQueries({ queryKey: ["dns"] });
      toast("success", "DNS settings applied");
    } catch (e) {
      toast("error", explain(e));
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="space-y-5">
      <PageHeader title="DNS" description="How the gateway looks up names for the devices on its WiFi." />

      <Card>
        <CardHeader title="Resolver" subtitle="Pick a public resolver or enter your own." />
        <CardBody className="space-y-5">
          <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
            {PRESETS.map((p) => {
              const on = p.upstream === upstream;
              return (
                <button
                  key={p.name}
                  type="button"
                  aria-pressed={on}
                  onClick={() => setForm({ ...form, upstream: p.upstream, mode: p.mode })}
                  className={cn(
                    "min-w-0 rounded-xl border px-3.5 py-3 text-left shadow-xs transition",
                    on ? "border-accent/50 bg-accent/5 ring-4 ring-accent/10" : "border-border bg-surface hover:bg-elevated",
                  )}
                >
                  <div className="truncate text-sm font-semibold text-fg">{p.name}</div>
                  <div className="mt-0.5 truncate font-mono text-xs text-muted">{p.upstream}</div>
                  <div className="mt-1.5 truncate text-xs text-muted">DNS-over-TLS</div>
                </button>
              );
            })}
          </div>

          <div className="grid grid-cols-1 gap-x-5 gap-y-4 sm:grid-cols-2">
            <Field
              label={
                <span className="flex items-center gap-2">
                  Upstream
                  {preset ? <Badge>{preset.name}</Badge> : upstream !== "" && <Badge tone="accent">Custom</Badge>}
                </span>
              }
              error={upstreamError}
              hint="An IP address or a hostname, for example 1.1.1.1 or dns.example.com."
            >
              <Input
                value={form.upstream}
                onChange={(e) => set("upstream", e.target.value)}
                placeholder="1.1.1.1"
                className="font-mono"
                autoComplete="off"
                autoCapitalize="none"
                spellCheck={false}
                aria-invalid={!!upstreamError}
              />
            </Field>

            <Field label="Transport" hint={modeHint(form.mode)}>
              <Select value={form.mode} onChange={(e) => set("mode", e.target.value as Mode)}>
                <option value="udp">Plain UDP (port 53)</option>
                <option value="tls">DNS-over-TLS</option>
                <option value="https">DNS-over-HTTPS</option>
              </Select>
            </Field>
          </div>

          {dotOverridden && (
            <Notice tone="info" icon={<Info className="h-4 w-4" />}>
              While Double VPN is configured, queries are sent with DNS-over-HTTPS instead, because exit proxies commonly
              refuse port 853.
            </Notice>
          )}

          <div className="divide-y divide-border border-y border-border">
            <SettingRow
              title="Resolve through the tunnel"
              description="Sends DNS queries through the VPN, which prevents DNS leaks."
            >
              <Switch checked={form.through_tunnel} onChange={(v) => set("through_tunnel", v)} label="Resolve through the tunnel" />
            </SettingRow>
            <SettingRow title="IPv4 only" description="Blocks AAAA answers so IPv6 cannot bypass the tunnel.">
              <Switch checked={form.ipv4_only} onChange={(v) => set("ipv4_only", v)} label="IPv4 only" />
            </SettingRow>
          </div>

          <Field
            label="Bootstrap resolver"
            error={bootstrapError}
            hint="Used directly, before the tunnel is up, to look up the VPN servers' own hostnames."
            className="sm:max-w-sm"
          >
            <Input
              value={form.bootstrap}
              onChange={(e) => set("bootstrap", e.target.value)}
              placeholder="1.1.1.1"
              className="font-mono"
              autoComplete="off"
              autoCapitalize="none"
              spellCheck={false}
              inputMode="decimal"
              aria-invalid={!!bootstrapError}
            />
          </Field>
        </CardBody>
      </Card>

      <Card>
        <CardHeader
          title="Custom rules"
          subtitle="Handle a domain and everything under it differently."
          action={
            <Button variant="secondary" size="sm" className="h-9" onClick={addRule}>
              <Plus className="h-4 w-4" /> Add rule
            </Button>
          }
        />
        <CardBody>
          {form.rules.length === 0 ? (
            <EmptyState
              icon={<ListFilter className="h-5 w-5" />}
              title="No custom rules"
              description="Every name is looked up with the resolver above. Add a rule to block a domain or resolve it directly."
            />
          ) : (
            <ul className="space-y-3">
              {form.rules.map((r, i) => {
                const err = ruleErrors[i];
                const knownAction = ACTIONS.some((a) => a.value === r.action);
                return (
                  <li key={r.key}>
                    <div className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-2 sm:grid-cols-[minmax(0,1fr)_12rem_auto]">
                      <Input
                        value={r.match}
                        onChange={(e) => setRule(r.key, { match: e.target.value })}
                        placeholder="example.com"
                        className="col-span-2 font-mono sm:col-span-1"
                        aria-label={`Rule ${i + 1} domain`}
                        aria-invalid={!!err}
                        autoFocus={r.key === focusKey}
                        autoComplete="off"
                        autoCapitalize="none"
                        spellCheck={false}
                      />
                      <Select
                        value={r.action}
                        onChange={(e) => setRule(r.key, { action: e.target.value })}
                        aria-label={`Rule ${i + 1} action`}
                      >
                        {!knownAction && <option value={r.action}>{r.action || "Not set"} (current)</option>}
                        {ACTIONS.map((a) => (
                          <option key={a.value} value={a.value}>
                            {a.label}
                          </option>
                        ))}
                      </Select>
                      <Button
                        variant="ghost"
                        size="icon"
                        aria-label={`Remove rule ${i + 1}${r.match.trim() ? ` (${r.match.trim()})` : ""}`}
                        onClick={() => set("rules", form.rules.filter((x) => x.key !== r.key))}
                      >
                        <Trash2 className="h-4 w-4" />
                      </Button>
                    </div>
                    {err && <p className="mt-1.5 text-xs text-danger">{err}</p>}
                  </li>
                );
              })}
            </ul>
          )}
          {form.rules.length > 0 && (
            <p className="mt-4 text-xs text-muted">
              A rule matches the domain and its subdomains: example.com also covers www.example.com.
            </p>
          )}
        </CardBody>
      </Card>

      <Card className="sticky bottom-3 z-20 flex flex-wrap items-center justify-between gap-x-4 gap-y-3 px-5 py-3.5 shadow-pop">
        <p className="min-w-0 flex-1 basis-56 text-[13px] text-muted">
          {!valid
            ? "Fix the marked fields to apply."
            : dirty
              ? "Applying restarts the tunnel briefly. Connections may pause for a few seconds."
              : "No unsaved changes. Applying restarts the tunnel briefly."}
        </p>
        <div className="flex flex-wrap gap-2">
          {dirty && (
            <Button variant="secondary" disabled={saving} onClick={() => seed(base)}>
              Discard changes
            </Button>
          )}
          <Button loading={saving} disabled={!dirty || !valid} onClick={save}>
            Apply DNS settings
          </Button>
        </div>
      </Card>
    </div>
  );
}

function modeHint(m: Mode): string {
  if (m === "udp") return "Not encrypted. Anyone on the path can read the queries.";
  if (m === "tls") return "Encrypted, on port 853.";
  return "Encrypted, on port 443 like normal web traffic.";
}

/** A rule's domain as it is stored: trimmed, lower case, no leading or trailing dots. */
function normalizeDomain(s: string): string {
  return s.trim().toLowerCase().replace(/^\.+/, "").replace(/\.+$/, "");
}

function toProfile(f: Form): DNSProfile {
  return {
    upstream: f.upstream.trim(),
    mode: f.mode,
    through_tunnel: f.through_tunnel,
    bootstrap: f.bootstrap.trim(),
    ipv4_only: f.ipv4_only,
    rules: f.rules.map((r) => ({ match: normalizeDomain(r.match), action: r.action as DNSProfile["rules"][number]["action"] })),
  };
}

function sameProfile(a: DNSProfile, b: DNSProfile): boolean {
  const ra = a.rules ?? [];
  const rb = b.rules ?? [];
  return (
    (a.upstream ?? "").trim() === (b.upstream ?? "").trim() &&
    a.mode === b.mode &&
    !!a.through_tunnel === !!b.through_tunnel &&
    (a.bootstrap ?? "").trim() === (b.bootstrap ?? "").trim() &&
    !!a.ipv4_only === !!b.ipv4_only &&
    ra.length === rb.length &&
    ra.every((r, i) => normalizeDomain(r.match ?? "") === normalizeDomain(rb[i].match ?? "") && r.action === rb[i].action)
  );
}

function isIPv4(s: string): boolean {
  const parts = s.split(".");
  return parts.length === 4 && parts.every((p) => /^\d{1,3}$/.test(p) && Number(p) <= 255);
}

function isIPv6(s: string): boolean {
  if (!s.includes(":") || !/^[0-9a-f:.]+$/i.test(s)) return false;
  const halves = s.split("::");
  if (halves.length > 2) return false;
  const groups = halves.flatMap((h) => (h === "" ? [] : h.split(":")));
  // An embedded IPv4 tail (::ffff:1.2.3.4) stands for two groups.
  let count = groups.length;
  const last = groups[groups.length - 1];
  if (last !== undefined && last.includes(".")) {
    if (!isIPv4(last)) return false;
    groups.pop();
    count += 1;
  }
  if (!groups.every((g) => /^[0-9a-f]{1,4}$/i.test(g))) return false;
  return halves.length === 2 ? count <= 7 : count === 8;
}

function isHostname(s: string): boolean {
  if (s.length > 253) return false;
  const labels = s.split(".");
  if (!labels.every((l) => /^[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?$/i.test(l))) return false;
  // All-numeric names are mistyped IP addresses, not hostnames.
  return !/^\d+$/.test(labels[labels.length - 1]);
}

function hostError(s: string): string | undefined {
  if (s === "") return "Enter the resolver's address.";
  if (/\s/.test(s)) return "The address cannot contain spaces.";
  if (/^[a-z][a-z0-9+.-]*:\/\//i.test(s) || s.includes("/"))
    return "Enter only the address or hostname, without https:// or a path.";
  if (isIPv4(s) || isIPv6(s) || isHostname(s)) return undefined;
  return "This is not a valid IP address or hostname.";
}

function ipError(s: string): string | undefined {
  if (s === "") return "Enter an IP address, for example 1.1.1.1.";
  if (isIPv4(s) || isIPv6(s)) return undefined;
  return "This must be an IP address, not a hostname. It is used before any name can be looked up.";
}

/** One message (or undefined) per rule, in order. */
function validateRules(rules: RuleRow[]): (string | undefined)[] {
  const seen = new Set<string>();
  return rules.map((r) => {
    const raw = r.match.trim();
    if (raw === "") return "Enter a domain, or remove this rule.";
    if (/\s/.test(raw)) return "A domain cannot contain spaces.";
    if (/^[a-z][a-z0-9+.-]*:\/\//i.test(raw) || raw.includes("/"))
      return "Enter only the domain, without https:// or a path.";
    const d = normalizeDomain(raw);
    if (d === "" || d.length > 253 || !d.split(".").every((l) => /^[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?$/.test(l)))
      return "Use only letters, digits, hyphens and dots, for example example.com.";
    if (seen.has(d)) return `There is already a rule for ${d}.`;
    seen.add(d);
    if (r.action === "") return "Choose what to do with this domain.";
    return undefined;
  });
}
