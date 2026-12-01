import { useEffect, useState, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Eye, EyeOff, Info, Radio, RotateCw, Users, Wifi } from "lucide-react";
import { ApiError, api, explain, isNetworkError } from "@/lib/api";
import { uptime } from "@/lib/format";
import { cn } from "@/lib/cn";
import { useLive } from "@/store/live";
import { LoadError } from "@/components/Fallbacks";
import {
  Badge,
  Button,
  Card,
  CardBody,
  CardHeader,
  EmptyState,
  Field,
  Initials,
  Input,
  Notice,
  PageHeader,
  PageLoader,
  Progress,
  Segmented,
  Select,
  SettingRow,
  Spinner,
  StatCard,
  Switch,
  Table,
  Td,
  Th,
  Tr,
} from "@/ui/kit";
import { useConfirm, useToast } from "@/ui/overlay";
import type { WiFiCapabilities, WiFiClient, WiFiConfig } from "@/lib/types";

type Band = WiFiConfig["band"];

/** The editable fields, with the number inputs kept as typed text. */
interface Form {
  ssid: string;
  passphrase: string;
  band: Band;
  channel: number;
  width: number;
  hidden: boolean;
  country: string;
  maxClients: string;
}

type Errors = Partial<Record<"ssid" | "passphrase" | "channel" | "width" | "country" | "maxClients", string>>;

const MAX_CLIENTS = 2007;

export default function Network() {
  const qc = useQueryClient();
  const { toast } = useToast();
  const confirm = useConfirm();
  const liveCount = useLive((s) => s.latest?.clients_count);

  const wifi = useQuery({ queryKey: ["wifi"], queryFn: api.getWiFi });
  const clients = useQuery({ queryKey: ["wifiClients"], queryFn: api.wifiClients, refetchInterval: 5000 });
  const refetchWifi = wifi.refetch;

  // `base` is what the gateway has stored; `form` is what the user is editing.
  const [base, setBase] = useState<WiFiConfig | null>(null);
  const [form, setForm] = useState<Form | null>(null);
  const [showPass, setShowPass] = useState(false);
  const [saving, setSaving] = useState(false);
  // Set after an apply cut our own connection: the config we sent.
  const [rejoin, setRejoin] = useState<WiFiConfig | null>(null);

  const seed = (cfg: WiFiConfig) => {
    setBase(cfg);
    setForm(toForm(cfg));
  };

  const fetched = wifi.data?.config;
  useEffect(() => {
    if (!fetched) return;
    // A background refetch must not wipe edits in progress.
    if (base && form && !sameConfig(toConfig(form, base.interface), base)) return;
    seed(fetched);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [fetched]);

  // After our own WiFi dropped, wait for the gateway to answer again.
  useEffect(() => {
    if (!rejoin) return;
    let stopped = false;
    let busy = false;
    const tick = async () => {
      if (busy || stopped) return;
      busy = true;
      try {
        try {
          await api.me(true);
        } catch (e) {
          if (isNetworkError(e)) return; // still unreachable
        }
        const r = await refetchWifi();
        if (stopped) return;
        if (r.isError) {
          if (isNetworkError(r.error)) return;
          setRejoin(null);
          toast("error", explain(r.error));
          return;
        }
        if (r.data) {
          seed(r.data.config);
          setRejoin(null);
          if (sameConfig(r.data.config, rejoin)) {
            toast("success", "Reconnected. The new WiFi settings are active.");
          } else {
            toast("info", "Reconnected. The gateway still has the earlier settings, so the change was not applied.");
          }
        }
      } finally {
        busy = false;
      }
    };
    const t = window.setInterval(tick, 3000);
    return () => {
      stopped = true;
      window.clearInterval(t);
    };
  }, [rejoin, refetchWifi, toast]);

  if (wifi.isError && !wifi.data) return <LoadError error={wifi.error} retry={() => wifi.refetch()} />;
  if (!wifi.data || !base || !form) return <PageLoader />;

  const caps = wifi.data.capabilities;
  const channels = channelsFor(caps, form.band);
  const widths = caps.widths_5 ?? [];
  const errors = validate(form, caps);
  const valid = Object.keys(errors).length === 0;
  const dirty = !sameConfig(toConfig(form, base.interface), base);
  const ssidBytes = byteLength(form.ssid);

  const set = <K extends keyof Form>(k: K, v: Form[K]) => setForm({ ...form, [k]: v });

  const changeBand = (band: Band) => {
    if (band === form.band) return;
    const list = channelsFor(caps, band);
    const channel = list.includes(form.channel) || list.length === 0 ? form.channel : list[0];
    const width = band === "5" && widths.length > 0 && !widths.includes(form.width) ? widths[0] : form.width;
    setForm({ ...form, band, channel, width });
  };

  const apply = async () => {
    if (saving || rejoin || !dirty || !valid) return;
    const ok = await confirm({
      title: "Apply WiFi settings?",
      description:
        "Devices on this WiFi will disconnect for a few seconds. If you changed the name or password they must join again.",
      confirmLabel: "Apply",
    });
    if (!ok) return;
    const next = toConfig(form, base.interface);
    setSaving(true);
    try {
      const r = await api.putWiFi(next);
      seed(r?.config ?? next);
      qc.invalidateQueries({ queryKey: ["wifi"] });
      qc.invalidateQueries({ queryKey: ["wifiClients"] });
      toast("success", "WiFi settings applied");
    } catch (e) {
      if (isNetworkError(e)) {
        // The access point restarted under us before the answer arrived.
        setRejoin(next);
      } else if (e instanceof ApiError && e.status === 400) {
        toast("error", `The gateway rejected these settings. ${explain(e)}`);
      } else {
        toast("error", explain(e));
      }
    } finally {
      setSaving(false);
    }
  };

  const count = clients.data?.length ?? liveCount;
  const limit = base.max_clients > 0 ? base.max_clients : 0;

  return (
    <div className="space-y-5">
      <PageHeader
        title="WiFi"
        description="The access point this device broadcasts. Everything that joins it is sent through the VPN tunnel."
      />

      <div className="grid grid-cols-1 gap-5 sm:grid-cols-2 xl:grid-cols-3">
        <StatCard
          icon={<Wifi className="h-[18px] w-[18px]" />}
          label="Network name"
          badge={base.hidden ? <Badge tone="warn">Hidden</Badge> : undefined}
          value={base.ssid || "—"}
          footer={
            <p className="truncate text-[13px] text-muted">
              {base.hidden ? "Not shown in WiFi lists; devices join by typing the name" : "Visible to nearby devices"}
            </p>
          }
        />
        <StatCard
          icon={<Users className="h-[18px] w-[18px]" />}
          label="Connected devices"
          value={count ?? "—"}
          footer={
            limit > 0 ? (
              <div>
                <div className="mb-1.5 flex items-center justify-between text-[13px]">
                  <span className="font-medium text-fg">Device limit</span>
                  <span className="text-muted tabular-nums">
                    {count ?? 0} of {limit}
                  </span>
                </div>
                <Progress value={((count ?? 0) / limit) * 100} />
              </div>
            ) : (
              <p className="text-[13px] text-muted">No device limit</p>
            )
          }
        />
        <StatCard
          className="sm:col-span-2 xl:col-span-1"
          icon={<Radio className="h-[18px] w-[18px]" />}
          label="Radio"
          value={`${base.band} GHz`}
          unit={`· ch ${base.channel}`}
          footer={
            <p className="truncate text-[13px] text-muted">
              {base.band === "5" && base.width > 0 ? `${base.width} MHz wide · ` : ""}
              Country {base.country || "not set"}
            </p>
          }
        />
      </div>

      <Card>
        <CardHeader title="Access point" subtitle="Changes take effect when you apply them." />
        <CardBody className="space-y-5">
          {rejoin && (
            <Notice tone="info" icon={<Info className="h-4 w-4" />}>
              Settings were sent. This device was disconnected while the access point restarted. Rejoin «{rejoin.ssid}» to
              continue.
              <span className="mt-1.5 flex items-center gap-2 text-muted">
                <Spinner className="h-3.5 w-3.5" /> Waiting for the gateway to answer
              </span>
            </Notice>
          )}

          <div className="grid grid-cols-1 gap-x-5 gap-y-4 sm:grid-cols-2">
            <Field
              label="Network name (SSID)"
              error={errors.ssid}
              hint={`${ssidBytes} of 32 bytes used`}
            >
              <Input
                value={form.ssid}
                onChange={(e) => set("ssid", e.target.value)}
                autoComplete="off"
                autoCapitalize="none"
                spellCheck={false}
                aria-invalid={!!errors.ssid}
              />
            </Field>

            <Field label="Password" error={errors.passphrase} hint="8 to 63 characters: English letters, digits and symbols.">
              <span className="relative block">
                <Input
                  type={showPass ? "text" : "password"}
                  value={form.passphrase}
                  onChange={(e) => set("passphrase", e.target.value)}
                  className="pr-11 font-mono"
                  autoComplete="off"
                  autoCapitalize="none"
                  spellCheck={false}
                  aria-invalid={!!errors.passphrase}
                />
                <button
                  type="button"
                  onClick={() => setShowPass((v) => !v)}
                  aria-label={showPass ? "Hide password" : "Show password"}
                  aria-pressed={showPass}
                  className="absolute right-0.5 top-0.5 flex h-9 w-9 items-center justify-center rounded-lg text-muted transition hover:text-fg"
                >
                  {showPass ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
                </button>
              </span>
            </Field>

            <Group label="Band" hint={form.band === "5" ? "Faster, shorter range." : "Slower, longer range, works with older devices."}>
              <Segmented
                value={form.band}
                onChange={changeBand}
                options={[
                  { value: "2.4", label: "2.4 GHz" },
                  { value: "5", label: "5 GHz" },
                ]}
              />
            </Group>

            <Field label="Channel" error={errors.channel}>
              <Select
                value={String(form.channel)}
                onChange={(e) => set("channel", Number(e.target.value))}
                aria-invalid={!!errors.channel}
              >
                {!channels.includes(form.channel) && (
                  <option value={String(form.channel)}>{form.channel} (current, not allowed here)</option>
                )}
                {channels.map((c) => (
                  <option key={c} value={String(c)}>
                    Channel {c}
                  </option>
                ))}
              </Select>
            </Field>

            {form.band === "5" && (
              <Field label="Channel width" error={errors.width} hint={widthHint(form.width)}>
                <Select
                  value={String(form.width)}
                  onChange={(e) => set("width", Number(e.target.value))}
                  aria-invalid={!!errors.width}
                >
                  {!widths.includes(form.width) && (
                    <option value={String(form.width)}>
                      {form.width > 0 ? `${form.width} MHz` : "Not set"} (current, not allowed here)
                    </option>
                  )}
                  {widths.map((w) => (
                    <option key={w} value={String(w)}>
                      {w} MHz
                    </option>
                  ))}
                </Select>
              </Field>
            )}

            <Field label="Country code" error={errors.country} hint="Two letters, for example DE. It decides which channels are legal.">
              <Input
                value={form.country}
                onChange={(e) => set("country", e.target.value.toUpperCase())}
                maxLength={2}
                autoComplete="off"
                autoCapitalize="characters"
                spellCheck={false}
                className="uppercase"
                aria-invalid={!!errors.country}
              />
            </Field>

            <Field label="Maximum devices" error={errors.maxClients} hint="Leave empty for no limit.">
              <Input
                value={form.maxClients}
                onChange={(e) => set("maxClients", e.target.value)}
                inputMode="numeric"
                placeholder="No limit"
                autoComplete="off"
                aria-invalid={!!errors.maxClients}
              />
            </Field>

            <Group label="Broadcast interface" hint="Set by the device; it cannot be changed here.">
              <p className="flex h-10 items-center font-mono text-sm text-fg">{base.interface || "—"}</p>
            </Group>
          </div>

          <SettingRow
            className="border-t border-border pb-0 pt-4"
            title="Hidden network"
            description="The name is not shown in WiFi lists. Devices join by typing it."
          >
            <Switch checked={form.hidden} onChange={(v) => set("hidden", v)} label="Hidden network" />
          </SettingRow>

          <div className="flex flex-wrap items-center justify-between gap-3 border-t border-border pt-4">
            <p className="min-w-0 flex-1 basis-56 text-[13px] text-muted">
              {!valid
                ? "Fix the marked fields to apply."
                : dirty
                  ? "Applying restarts the access point. Devices drop for a few seconds."
                  : "No unsaved changes."}
            </p>
            <div className="flex gap-2">
              {dirty && (
                <Button variant="secondary" disabled={saving || !!rejoin} onClick={() => setForm(toForm(base))}>
                  Discard
                </Button>
              )}
              <Button loading={saving} disabled={!dirty || !valid || !!rejoin} onClick={apply}>
                Apply
              </Button>
            </div>
          </div>
        </CardBody>
      </Card>

      <Card>
        <CardHeader
          title="Connected devices"
          action={
            clients.data ? (
              <Badge tone={clients.data.length > 0 ? "ok" : "neutral"} dot>
                {clients.data.length} online
              </Badge>
            ) : undefined
          }
        />
        <CardBody className="pt-4">
          <Devices
            list={clients.data}
            error={clients.isError ? clients.error : null}
            retrying={clients.isFetching}
            retry={() => clients.refetch()}
          />
        </CardBody>
      </Card>
    </div>
  );
}

function Devices({
  list,
  error,
  retrying,
  retry,
}: {
  list: WiFiClient[] | undefined;
  error: unknown;
  retrying: boolean;
  retry: () => void;
}) {
  if (!list) {
    if (error) {
      return (
        <div className="flex flex-wrap items-center justify-between gap-3">
          <p className="min-w-0 flex-1 basis-56 text-sm text-muted">Couldn't load the device list. {explain(error)}</p>
          <Button variant="secondary" size="sm" className="h-9" loading={retrying} onClick={retry}>
            {!retrying && <RotateCw className="h-4 w-4" />} Try again
          </Button>
        </div>
      );
    }
    return (
      <div className="flex h-24 items-center justify-center">
        <Spinner />
      </div>
    );
  }
  if (list.length === 0) {
    return (
      <EmptyState
        icon={<Users className="h-5 w-5" />}
        title="No devices connected"
        description="Devices that join this WiFi are listed here."
      />
    );
  }
  return (
    <>
      <Table className="hidden md:block">
        <thead>
          <tr>
            <Th>Device</Th>
            <Th>IP</Th>
            <Th>MAC</Th>
            <Th>Signal</Th>
            <Th>Link rate</Th>
            <Th className="text-right">Connected for</Th>
          </tr>
        </thead>
        <tbody>
          {list.map((c) => (
            <Tr key={c.mac}>
              <Td>
                <div className="flex items-center gap-3">
                  <Initials name={c.hostname || "?"} online />
                  <span className="max-w-[16rem] truncate font-medium text-fg">{c.hostname || "Unnamed device"}</span>
                </div>
              </Td>
              <Td className="whitespace-nowrap font-mono text-[13px] text-muted">{c.ip || "—"}</Td>
              <Td className="whitespace-nowrap font-mono text-[13px] text-muted">{c.mac}</Td>
              <Td>
                <Signal dbm={c.signal_dbm} />
              </Td>
              <Td className="whitespace-nowrap text-muted tabular-nums">{linkRate(c)}</Td>
              <Td className="whitespace-nowrap text-right text-muted tabular-nums">{uptime(c.connected_s)}</Td>
            </Tr>
          ))}
        </tbody>
      </Table>

      <ul className="divide-y divide-border md:hidden">
        {list.map((c) => (
          <li key={c.mac} className="py-3 first:pt-0 last:pb-0">
            <div className="flex items-center gap-3">
              <Initials name={c.hostname || "?"} online />
              <div className="min-w-0 flex-1">
                <div className="truncate text-sm font-semibold text-fg">{c.hostname || "Unnamed device"}</div>
                <div className="truncate font-mono text-xs text-muted">{c.ip || "No IP address yet"}</div>
              </div>
              <Signal dbm={c.signal_dbm} />
            </div>
            <dl className="mt-2.5 grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 pl-[52px] text-[13px]">
              <dt className="text-muted">MAC</dt>
              <dd className="truncate text-right font-mono text-xs text-fg">{c.mac}</dd>
              <dt className="text-muted">Link rate</dt>
              <dd className="text-right text-fg tabular-nums">{linkRate(c)}</dd>
              <dt className="text-muted">Connected for</dt>
              <dd className="text-right text-fg tabular-nums">{uptime(c.connected_s)}</dd>
            </dl>
          </li>
        ))}
      </ul>
    </>
  );
}

/** Four-bar strength indicator with the dBm value next to it. */
function Signal({ dbm }: { dbm: number }) {
  const known = Number.isFinite(dbm) && dbm < 0;
  const bars = !known ? 0 : dbm >= -55 ? 4 : dbm >= -65 ? 3 : dbm >= -75 ? 2 : 1;
  const color = bars >= 3 ? "bg-ok" : bars === 2 ? "bg-warn" : "bg-danger";
  return (
    <span className="inline-flex shrink-0 items-center gap-2 whitespace-nowrap">
      <span className="flex h-3.5 items-end gap-[2px]" aria-hidden>
        {[1, 2, 3, 4].map((n) => (
          <span
            key={n}
            className={cn("w-[3px] rounded-[1px]", n <= bars ? color : "bg-border")}
            style={{ height: `${n * 25}%` }}
          />
        ))}
      </span>
      <span className="text-[13px] text-muted tabular-nums">{known ? `${Math.round(dbm)} dBm` : "—"}</span>
    </span>
  );
}

/** Like Field, but for controls that are not a single input (a label element would forward clicks to the first button). */
function Group({ label, hint, children }: { label: string; hint?: ReactNode; children: ReactNode }) {
  return (
    <div role="group" aria-label={label}>
      <span className="mb-1.5 block text-[13px] font-medium text-fg">{label}</span>
      {children}
      {hint && <span className="mt-1.5 block text-xs text-muted">{hint}</span>}
    </div>
  );
}

function linkRate(c: WiFiClient): string {
  const n = (v: number) => (Number.isFinite(v) ? v.toFixed(0) : "—");
  return `↓ ${n(c.rx_rate_mbps)} · ↑ ${n(c.tx_rate_mbps)} Mbps`;
}

function widthHint(w: number): string {
  if (w === 20) return "Most compatible.";
  if (w === 40) return "Faster than 20 MHz.";
  if (w === 80) return "Fastest, but less stable when other networks are nearby.";
  return "Wider channels are faster but less stable.";
}

function channelsFor(caps: WiFiCapabilities, band: Band): number[] {
  return caps.channels?.[band] ?? [];
}

const byteLength = (s: string) => new TextEncoder().encode(s).length;

function toForm(c: WiFiConfig): Form {
  return {
    ssid: c.ssid ?? "",
    passphrase: c.passphrase ?? "",
    band: c.band === "5" ? "5" : "2.4",
    channel: c.channel,
    width: c.width ?? 0,
    hidden: !!c.hidden,
    country: c.country ?? "",
    maxClients: c.max_clients > 0 ? String(c.max_clients) : "",
  };
}

function toConfig(f: Form, iface: string): WiFiConfig {
  const max = f.maxClients.trim();
  return {
    interface: iface,
    ssid: f.ssid,
    passphrase: f.passphrase,
    band: f.band,
    channel: f.channel,
    width: f.width,
    hidden: f.hidden,
    country: f.country,
    max_clients: max === "" ? 0 : Number(max),
  };
}

function sameConfig(a: WiFiConfig, b: WiFiConfig): boolean {
  return (
    a.ssid === b.ssid &&
    a.passphrase === b.passphrase &&
    a.band === b.band &&
    a.channel === b.channel &&
    (a.width ?? 0) === (b.width ?? 0) &&
    !!a.hidden === !!b.hidden &&
    a.country === b.country &&
    (a.max_clients || 0) === (b.max_clients || 0)
  );
}

function validate(f: Form, caps: WiFiCapabilities): Errors {
  const e: Errors = {};

  if (f.ssid === "") e.ssid = "Enter a network name.";
  // eslint-disable-next-line no-control-regex
  else if (/[\u0000-\u001f\u007f]/.test(f.ssid)) e.ssid = "The name cannot contain control characters such as tabs or line breaks.";
  else if (byteLength(f.ssid) > 32)
    e.ssid = `The name is ${byteLength(f.ssid)} bytes; the limit is 32. Accented letters and emoji count as more than one.`;

  if (f.passphrase.length < 8) e.passphrase = "The password needs at least 8 characters.";
  else if (f.passphrase.length > 63) e.passphrase = "The password can be at most 63 characters.";
  else if (!/^[\x20-\x7e]+$/.test(f.passphrase))
    e.passphrase = "Use only English letters, digits, spaces and common symbols.";

  const channels = channelsFor(caps, f.band);
  if (channels.length > 0 && !channels.includes(f.channel)) e.channel = `Channel ${f.channel} is not allowed on ${f.band} GHz. Choose one from the list.`;

  const widths = caps.widths_5 ?? [];
  if (f.band === "5" && widths.length > 0 && !widths.includes(f.width)) e.width = "Choose a channel width from the list.";

  if (!/^[A-Z]{2}$/.test(f.country)) e.country = "Enter the two-letter country code, for example DE.";

  const max = f.maxClients.trim();
  if (max !== "" && (!/^\d+$/.test(max) || Number(max) > MAX_CLIENTS))
    e.maxClients = `Enter a whole number from 1 to ${MAX_CLIENTS}, or leave it empty for no limit.`;

  return e;
}
