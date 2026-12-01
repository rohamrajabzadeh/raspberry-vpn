import { useEffect, useState, type FormEvent, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Info, Power, RotateCw, TriangleAlert } from "lucide-react";
import { api, ApiError, explain } from "@/lib/api";
import { useTheme, type ThemePref } from "@/lib/theme";
import {
  Button,
  Card,
  CardBody,
  CardHeader,
  Field,
  Input,
  Notice,
  PageHeader,
  PageLoader,
  Segmented,
  Select,
  SettingRow,
  Spinner,
  Switch,
} from "@/ui/kit";
import { useConfirm, useToast } from "@/ui/overlay";
import { LoadError } from "@/components/Fallbacks";
import { PasswordInput } from "@/components/LoginPasswordInput";
import type { Settings as SettingsT, SystemSummary } from "@/lib/types";

/** Saves a partial update and resolves with what the server stored. */
type Save = (patch: Partial<SettingsT>) => Promise<SettingsT>;

export default function Settings() {
  const qc = useQueryClient();
  const settings = useQuery({ queryKey: ["settings"], queryFn: api.getSettings });
  const summary = useQuery({ queryKey: ["summary"], queryFn: api.summary });

  if (!settings.data) {
    return settings.isError ? <LoadError error={settings.error} retry={() => settings.refetch()} /> : <PageLoader />;
  }
  const s = settings.data;

  const save: Save = async (patch) => {
    const stored = await api.putSettings(patch);
    // Show what the server stored right away, then confirm with a refetch.
    if (stored && typeof stored === "object") qc.setQueryData(["settings"], stored);
    qc.invalidateQueries({ queryKey: ["settings"] });
    qc.invalidateQueries({ queryKey: ["summary"] });
    return stored && typeof stored === "object" ? stored : { ...s, ...patch };
  };

  return (
    <div className="space-y-5">
      <PageHeader title="Settings" description="How the gateway behaves, who can sign in, and what it is running." />
      {/* Two independent columns, so a tall card does not leave a gap beside a short one. */}
      <div className="grid grid-cols-1 items-start gap-5 xl:grid-cols-2">
        <div className="flex min-w-0 flex-col gap-5">
          <ProtectionCard s={s} save={save} />
          <AutomationCard s={s} save={save} />
          <AdvancedCard s={s} save={save} summary={summary.data} />
        </div>
        <div className="flex min-w-0 flex-col gap-5">
          <AppearanceCard />
          <PasswordCard />
          <DeviceCard />
          <AboutCard
            summary={summary.data}
            loading={summary.isLoading}
            error={summary.isError ? summary.error : null}
            retry={() => summary.refetch()}
          />
        </div>
      </div>
    </div>
  );
}

/* ------------------------------------------------------------ Protection */

function ProtectionCard({ s, save }: { s: SettingsT; save: Save }) {
  const confirm = useConfirm();
  const { toast } = useToast();
  // The value being saved; null means "show what the server has", which is
  // also what the switch falls back to when a save fails.
  const [pending, setPending] = useState<boolean | null>(null);
  const on = pending ?? s.kill_switch === "on";

  const toggle = async (next: boolean) => {
    if (pending !== null) return;
    if (!next) {
      const yes = await confirm({
        title: "Turn off the kill switch?",
        description:
          "If the tunnel drops, devices on the WiFi will keep using your normal connection, and the sites they visit will see your real address.",
        confirmLabel: "Turn off",
        danger: true,
      });
      if (!yes) return;
    }
    setPending(next);
    try {
      await save({ kill_switch: next ? "on" : "off" });
      toast("success", next ? "Kill switch turned on" : "Kill switch turned off");
    } catch (e) {
      toast("error", explain(e));
    } finally {
      setPending(null);
    }
  };

  return (
    <Card>
      <CardHeader title="Protection" />
      <CardBody className="py-2">
        <SettingRow
          title="Kill switch"
          description="When on, devices on the WiFi lose internet if the tunnel drops. When off, they fall back to your normal connection, which exposes your real address."
        >
          <span className="flex items-center gap-2">
            {pending !== null && <Spinner className="h-4 w-4" />}
            <Switch checked={on} onChange={toggle} disabled={pending !== null} label="Kill switch" />
          </span>
        </SettingRow>
      </CardBody>
    </Card>
  );
}

/* ------------------------------------------------------------ Automation */

const regionOf = (s: SettingsT) => (s.speedtest_region === "ir" ? "ir" : "global");

function AutomationCard({ s, save }: { s: SettingsT; save: Save }) {
  const { toast } = useToast();
  const [hours, setHours] = useState(s.sub_refresh_hours ?? "");
  const [minutes, setMinutes] = useState(s.health_interval_m ?? "");
  const [region, setRegion] = useState(regionOf(s));
  const [saving, setSaving] = useState(false);

  const seed = (v: SettingsT) => {
    setHours(v.sub_refresh_hours ?? "");
    setMinutes(v.health_interval_m ?? "");
    setRegion(regionOf(v));
  };
  // Follow the server whenever its stored values change.
  useEffect(() => seed(s), [s.sub_refresh_hours, s.health_interval_m, s.speedtest_region]);

  const hoursError = intError(hours, 0, 720);
  const minutesError = intError(minutes, 1, 1440);

  const patch: Partial<SettingsT> = {};
  if (!hoursError && normalInt(hours) !== s.sub_refresh_hours) patch.sub_refresh_hours = normalInt(hours);
  if (!minutesError && normalInt(minutes) !== s.health_interval_m) patch.health_interval_m = normalInt(minutes);
  if (region !== s.speedtest_region) patch.speedtest_region = region;
  const invalid = Boolean(hoursError || minutesError);
  const dirty = Object.keys(patch).length > 0;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (saving || invalid || !dirty) return;
    setSaving(true);
    try {
      seed(await save(patch));
      toast("success", "Automation settings saved");
    } catch (err) {
      toast("error", explain(err));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Card>
      <CardHeader title="Automation" subtitle="What the gateway does on its own" />
      <CardBody>
        <form onSubmit={submit} noValidate className="space-y-4">
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <Field
              label="Subscription auto-refresh (hours)"
              hint="A whole number from 0 to 720. 0 turns it off."
              error={hoursError}
            >
              <Input inputMode="numeric" value={hours} onChange={(e) => setHours(e.target.value)} disabled={saving} />
            </Field>
            <Field label="Server health check (minutes)" hint="A whole number from 1 to 1440." error={minutesError}>
              <Input inputMode="numeric" value={minutes} onChange={(e) => setMinutes(e.target.value)} disabled={saving} />
            </Field>
          </div>
          <Field
            label="Direct speed-test server"
            hint="Only affects the direct test. The tunnel test always goes through your VPN server."
          >
            <Select value={region} onChange={(e) => setRegion(e.target.value === "ir" ? "ir" : "global")} disabled={saving}>
              <option value="global">Cloudflare (worldwide)</option>
              <option value="ir">ArvanCloud (Iran)</option>
            </Select>
          </Field>
          <div className="flex justify-end">
            <Button type="submit" loading={saving} disabled={invalid || !dirty}>
              Save
            </Button>
          </div>
        </form>
      </CardBody>
    </Card>
  );
}

/* -------------------------------------------------------------- Advanced */

function AdvancedCard({ s, save, summary }: { s: SettingsT; save: Save; summary?: SystemSummary }) {
  const confirm = useConfirm();
  const { toast } = useToast();
  const [mtu, setMtu] = useState(s.tun_mtu ?? "");
  const [lan, setLan] = useState(s.mgmt_lan ?? "");
  const [saving, setSaving] = useState(false);

  const seed = (v: SettingsT) => {
    setMtu(v.tun_mtu ?? "");
    setLan(v.mgmt_lan ?? "");
  };
  useEffect(() => seed(s), [s.tun_mtu, s.mgmt_lan]);

  const mtuError = intError(mtu, 1280, 1500);
  const lanValue = lan.trim();
  const lanError = cidrError(lanValue);

  const patch: Partial<SettingsT> = {};
  if (!mtuError && normalInt(mtu) !== s.tun_mtu) patch.tun_mtu = normalInt(mtu);
  if (!lanError && lanValue !== (s.mgmt_lan ?? "")) patch.mgmt_lan = lanValue;
  const invalid = Boolean(mtuError || lanError);
  const dirty = Object.keys(patch).length > 0;

  // summary.mgmt_lan is the network in effect, so it only counts as
  // "detected" while no network is stored in the settings.
  let lanHint: string;
  if (lanValue !== "") lanHint = "This network always stays reachable outside the tunnel. Leave empty for automatic.";
  else if ((s.mgmt_lan ?? "") !== "") lanHint = "Empty means the gateway detects the network on its own.";
  else if (!summary) lanHint = "Automatic. The gateway detects the network on its own.";
  else lanHint = summary.mgmt_lan ? `Detected: ${summary.mgmt_lan}` : "Not detected";

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (saving || invalid || !dirty) return;
    const yes = await confirm({
      title: "Save and restart the tunnel?",
      description: "The tunnel restarts to apply these settings. Devices on the WiFi lose internet for a few seconds.",
      confirmLabel: "Save and restart",
    });
    if (!yes) return;
    setSaving(true);
    try {
      seed(await save(patch));
      toast("success", "Advanced settings saved");
    } catch (err) {
      toast("error", explain(err));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Card>
      <CardHeader title="Advanced" subtitle="Leave these alone unless something is not working" />
      <CardBody>
        <form onSubmit={submit} noValidate className="space-y-4">
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <Field label="Tunnel MTU" hint="A whole number from 1280 to 1500." error={mtuError}>
              <Input inputMode="numeric" value={mtu} onChange={(e) => setMtu(e.target.value)} disabled={saving} />
            </Field>
            <Field label="Management network" hint={lanHint} error={lanError}>
              <Input
                value={lan}
                onChange={(e) => setLan(e.target.value)}
                placeholder="192.168.1.0/24"
                inputMode="url"
                autoCapitalize="none"
                autoCorrect="off"
                spellCheck={false}
                className="font-mono"
                disabled={saving}
              />
            </Field>
          </div>
          <Notice tone="warn" icon={<TriangleAlert className="h-4 w-4" />}>
            Saving these restarts the tunnel and briefly interrupts connected devices.
          </Notice>
          <div className="flex justify-end">
            <Button type="submit" loading={saving} disabled={invalid || !dirty}>
              Save
            </Button>
          </div>
        </form>
      </CardBody>
    </Card>
  );
}

/* ------------------------------------------------------------ Appearance */

function AppearanceCard() {
  const { pref, setPref } = useTheme();
  return (
    <Card>
      <CardHeader title="Appearance" />
      <CardBody className="py-2">
        <SettingRow
          title="Theme"
          description="System follows the setting of the device you are viewing this on."
          className="flex-wrap"
        >
          <Segmented<ThemePref>
            value={pref}
            onChange={setPref}
            options={[
              { value: "light", label: "Light" },
              { value: "dark", label: "Dark" },
              { value: "system", label: "System" },
            ]}
          />
        </SettingRow>
      </CardBody>
    </Card>
  );
}

/* -------------------------------------------------------------- Password */

function PasswordCard() {
  const { toast } = useToast();
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  const [again, setAgain] = useState("");
  const [wrongCurrent, setWrongCurrent] = useState(false);
  const [saving, setSaving] = useState(false);

  let nextError: string | undefined;
  if (next !== "" && next.length < 10) nextError = "Use at least 10 characters.";
  else if (next !== "" && next === current) nextError = "The new password must be different from the current one.";
  const againError = again !== "" && again !== next ? "The two new passwords do not match." : undefined;
  const ready = current !== "" && next !== "" && again !== "" && !nextError && !againError;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (saving || !ready) return;
    setSaving(true);
    try {
      await api.changePassword(current, next);
      toast("success", "Password changed. Other sessions were signed out.");
      setCurrent("");
      setNext("");
      setAgain("");
      setWrongCurrent(false);
    } catch (err) {
      if (err instanceof ApiError && err.status === 403) setWrongCurrent(true);
      else toast("error", explain(err));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Card>
      <CardHeader title="Password" subtitle="For the admin account that signs in to this panel" />
      <CardBody>
        <form onSubmit={submit} noValidate className="space-y-4">
          <Field label="Current password" error={wrongCurrent ? "The current password is wrong." : undefined}>
            <PasswordInput
              autoComplete="current-password"
              value={current}
              onChange={(e) => {
                setCurrent(e.target.value);
                setWrongCurrent(false);
              }}
              disabled={saving}
            />
          </Field>
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <Field label="New password" hint="At least 10 characters." error={nextError}>
              <PasswordInput autoComplete="new-password" value={next} onChange={(e) => setNext(e.target.value)} disabled={saving} />
            </Field>
            <Field label="Confirm new password" hint="Type the new password again." error={againError}>
              <PasswordInput autoComplete="new-password" value={again} onChange={(e) => setAgain(e.target.value)} disabled={saving} />
            </Field>
          </div>
          <div className="flex justify-end">
            <Button type="submit" loading={saving} disabled={!ready}>
              Change password
            </Button>
          </div>
        </form>
      </CardBody>
    </Card>
  );
}

/* ---------------------------------------------------------------- Device */

function DeviceCard() {
  const confirm = useConfirm();
  const { toast } = useToast();
  const [busy, setBusy] = useState<"" | "reboot" | "shutdown">("");
  const [done, setDone] = useState<"" | "reboot" | "shutdown">("");
  const locked = busy !== "" || done !== "";

  const run = async (kind: "reboot" | "shutdown") => {
    if (locked) return;
    const yes = await confirm(
      kind === "reboot"
        ? {
            title: "Restart the device?",
            description:
              "The WiFi network and the VPN go down while it restarts, usually for about a minute. Connected devices lose internet until it is back.",
            confirmLabel: "Restart",
          }
        : {
            title: "Shut down the device?",
            description:
              "The WiFi network and the VPN go down and stay down. To turn the device on again, someone has to unplug it and plug it back in.",
            confirmLabel: "Shut down",
            danger: true,
          },
    );
    if (!yes) return;
    setBusy(kind);
    try {
      await (kind === "reboot" ? api.reboot() : api.shutdown());
      setDone(kind);
    } catch (e) {
      toast("error", explain(e));
    } finally {
      setBusy("");
    }
  };

  return (
    <Card>
      <CardHeader title="Device" />
      <CardBody className="py-2">
        <div className="divide-y divide-border">
          <SettingRow title="Restart device" description="The WiFi and the VPN go down for about a minute.">
            <Button variant="secondary" size="sm" className="h-9" loading={busy === "reboot"} disabled={locked} onClick={() => run("reboot")}>
              {busy !== "reboot" && <RotateCw className="h-4 w-4" />} Restart
            </Button>
          </SettingRow>
          <SettingRow title="Shut down" description="You need physical access to the device to power it back on.">
            <Button variant="danger" size="sm" className="h-9" loading={busy === "shutdown"} disabled={locked} onClick={() => run("shutdown")}>
              {busy !== "shutdown" && <Power className="h-4 w-4" />} Shut down
            </Button>
          </SettingRow>
        </div>
        {done !== "" && (
          <div className="pb-3 pt-1" role="status">
            <Notice tone="info" icon={<Info className="h-4 w-4" />}>
              {done === "reboot"
                ? "The device is restarting. This page will reconnect when it is back."
                : "The device is shutting down."}
            </Notice>
          </div>
        )}
      </CardBody>
    </Card>
  );
}

/* ----------------------------------------------------------------- About */

function AboutCard({
  summary,
  loading,
  error,
  retry,
}: {
  summary?: SystemSummary;
  loading: boolean;
  error: unknown;
  retry: () => void;
}) {
  let body: ReactNode;
  if (summary) {
    const commit = summary.resberryd_commit ? ` (${summary.resberryd_commit.slice(0, 7)})` : "";
    const panel = `${summary.panel_tls ? "HTTPS" : "HTTP"}${summary.panel_port ? `, port ${summary.panel_port}` : ""}`;
    body = (
      <dl className="divide-y divide-border">
        <AboutRow label="Hostname" value={summary.hostname} />
        <AboutRow label="Platform" value={summary.os} />
        <AboutRow label="resberryd" value={summary.resberryd ? `${summary.resberryd}${commit}` : ""} />
        <AboutRow label="sing-box" value={summary.singbox_version} />
        <AboutRow label="Xray" value={summary.xray_version} />
        <AboutRow label="Access point interface" value={summary.ap_interface} />
        <AboutRow label="Uplink interface" value={summary.wan_interface} />
        <AboutRow label="WiFi subnet" value={summary.ap_cidr} />
        <AboutRow label="Panel" value={panel} />
      </dl>
    );
  } else if (loading) {
    body = (
      <div className="flex h-32 items-center justify-center">
        <Spinner />
      </div>
    );
  } else {
    body = (
      <div className="space-y-3 py-3">
        <Notice tone="danger" icon={<TriangleAlert className="h-4 w-4" />}>
          Couldn't load the device details. {error ? explain(error) : ""}
        </Notice>
        <Button variant="secondary" size="sm" className="h-9" onClick={retry}>
          <RotateCw className="h-4 w-4" /> Try again
        </Button>
      </div>
    );
  }

  return (
    <Card>
      <CardHeader title="About" />
      <CardBody className="py-2">{body}</CardBody>
    </Card>
  );
}

function AboutRow({ label, value }: { label: string; value?: string | null }) {
  return (
    <div className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-0.5 py-2.5">
      <dt className="text-[13px] text-muted">{label}</dt>
      <dd className="min-w-0 break-all text-right font-mono text-[13px] text-fg">{value || "—"}</dd>
    </div>
  );
}

/* ------------------------------------------------------------ Validation */

/** Whole numbers only: no empty value, sign, decimal point or exponent. */
function intError(value: string, min: number, max: number): string | undefined {
  const t = (value ?? "").trim();
  if (!/^\d+$/.test(t)) return `Enter a whole number from ${min} to ${max}.`;
  const n = Number(t);
  if (n < min || n > max) return `Enter a whole number from ${min} to ${max}. ${n} is out of range.`;
  return undefined;
}

/** "007" → "7", so the comparison with the stored value and the request agree. */
const normalInt = (value: string) => String(Number(value.trim()));

/** Empty is allowed (automatic); otherwise IPv4 a.b.c.d/n with n from 8 to 30. */
function cidrError(value: string): string | undefined {
  if (value === "") return undefined;
  const rule = "Enter a network like 192.168.1.0/24, or leave it empty for automatic.";
  const m = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\/(\d{1,2})$/.exec(value);
  if (!m) return rule;
  if (m.slice(1, 5).some((o) => Number(o) > 255)) return "Each of the four numbers must be between 0 and 255.";
  const bits = Number(m[5]);
  if (bits < 8 || bits > 30) return "The part after the slash must be between 8 and 30.";
  return undefined;
}
