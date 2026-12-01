// Dialogs of the Servers page: add a subscription, add one share link, edit
// a server, and the list of lines an import skipped.

import { useState, type FormEvent } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { ApiError, api, explain } from "@/lib/api";
import { Button, Field, Input, Select, SettingRow, Switch, Textarea } from "@/ui/kit";
import { Dialog, useToast } from "@/ui/overlay";
import type { Engine, ImportReport, Server } from "@/lib/types";

/** "Imported 12 of 14 servers", plus the skipped count when there is one. */
export function importSummary(r: ImportReport): string {
  const skipped = r.errors?.length ?? 0;
  const base = `Imported ${r.imported} of ${r.total} servers`;
  return skipped > 0 ? `${base}, ${skipped} ${skipped === 1 ? "line" : "lines"} skipped` : base;
}

export function SkippedLinesDialog({ lines, onClose }: { lines: string[] | null; onClose: () => void }) {
  return (
    <Dialog
      open={lines !== null}
      onClose={onClose}
      title="Skipped lines"
      description="These lines of the subscription could not be read as servers. The rest were imported."
      footer={
        <Button variant="secondary" onClick={onClose}>
          Close
        </Button>
      }
    >
      <ul className="space-y-2">
        {(lines ?? []).map((line, i) => (
          <li key={i} className="break-all rounded-lg bg-elevated px-3 py-2 font-mono text-xs text-muted">
            {line}
          </li>
        ))}
      </ul>
    </Dialog>
  );
}

export function AddSubscriptionDialog({
  open,
  onClose,
  onSkipped,
}: {
  open: boolean;
  onClose: () => void;
  /** Called when the import left some lines out, so the card can offer them. */
  onSkipped: (subId: string, lines: string[]) => void;
}) {
  const qc = useQueryClient();
  const { toast } = useToast();
  const [name, setName] = useState("");
  const [url, setUrl] = useState("");
  const [viaTunnel, setViaTunnel] = useState(false);
  const [urlError, setUrlError] = useState("");
  const [loading, setLoading] = useState(false);

  const close = () => {
    if (!loading) onClose();
  };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (loading) return;
    const target = url.trim();
    const problem = checkSubUrl(target);
    setUrlError(problem);
    if (problem) return;

    setLoading(true);
    try {
      const r = await api.createSub(name.trim() || new URL(target).hostname, target, viaTunnel);
      toast("success", importSummary(r.import));
      qc.invalidateQueries({ queryKey: ["subs"] });
      qc.invalidateQueries({ queryKey: ["servers"] });
      setName("");
      setUrl("");
      setViaTunnel(false);
      onClose();
      if (r.import.errors?.length) onSkipped(r.subscription.id, r.import.errors);
    } catch (err) {
      toast("error", explain(err));
    } finally {
      setLoading(false);
    }
  };

  return (
    <Dialog
      open={open}
      onClose={close}
      title="Add subscription"
      description="The gateway downloads the list of servers from this address and keeps it up to date."
      footer={
        <>
          <Button variant="secondary" onClick={close} disabled={loading}>
            Cancel
          </Button>
          <Button type="submit" form="add-subscription" loading={loading}>
            Add and import
          </Button>
        </>
      }
    >
      <form id="add-subscription" onSubmit={submit} className="space-y-4" noValidate>
        <Field label="Name" hint="Optional. The address's host name is used when this is empty.">
          <Input value={name} onChange={(e) => setName(e.target.value)} placeholder="My provider" maxLength={80} />
        </Field>
        <Field label="Subscription URL" error={urlError}>
          <Input
            value={url}
            onChange={(e) => {
              setUrl(e.target.value);
              setUrlError("");
            }}
            placeholder="https://example.com/sub/…"
            inputMode="url"
            autoCapitalize="none"
            autoCorrect="off"
            spellCheck={false}
            aria-invalid={urlError !== ""}
          />
        </Field>
        <SettingRow
          className="py-0"
          title="Fetch through VPN"
          description="Hides the subscription host from your internet provider. Needs an active VPN route."
        >
          <Switch checked={viaTunnel} onChange={setViaTunnel} label="Fetch through VPN" />
        </SettingRow>
      </form>
    </Dialog>
  );
}

function checkSubUrl(value: string): string {
  if (!value) return "Enter the subscription URL.";
  if (!/^https?:\/\//i.test(value)) return "The URL must start with http:// or https://.";
  try {
    if (!new URL(value).hostname) throw new Error("no host");
  } catch {
    return "This is not a complete URL. Check it and try again.";
  }
  return "";
}

const LINK_SCHEMES = ["vmess://", "vless://", "trojan://", "ss://", "hysteria2://", "tuic://", "socks://", "socks5://"];

export function AddLinkDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  const qc = useQueryClient();
  const { toast } = useToast();
  const [link, setLink] = useState("");
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);

  const close = () => {
    if (loading) return;
    setError("");
    onClose();
  };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (loading) return;
    const value = link.trim();
    const problem = checkLink(value);
    setError(problem);
    if (problem) return;

    setLoading(true);
    try {
      const s = await api.addServer(value);
      toast("success", `Added ${s.profile.name}`);
      qc.invalidateQueries({ queryKey: ["servers"] });
      setLink("");
      onClose();
    } catch (err) {
      // A 400 carries the reason the link could not be parsed; keep the
      // dialog open so it can be corrected.
      if (err instanceof ApiError && err.status === 400) setError(err.detail || err.message);
      else toast("error", explain(err));
    } finally {
      setLoading(false);
    }
  };

  return (
    <Dialog
      open={open}
      onClose={close}
      title="Add link"
      description="Paste one share link for a VPN server or a SOCKS5 proxy."
      footer={
        <>
          <Button variant="secondary" onClick={close} disabled={loading}>
            Cancel
          </Button>
          <Button type="submit" form="add-link" loading={loading}>
            Add server
          </Button>
        </>
      }
    >
      <form id="add-link" onSubmit={submit} noValidate>
        <Field label="Share link" error={error} hint={`Starts with ${LINK_SCHEMES.join(", ")}`}>
          <Textarea
            value={link}
            onChange={(e) => {
              setLink(e.target.value);
              setError("");
            }}
            rows={5}
            placeholder="vless://…"
            className="break-all font-mono text-xs"
            autoCapitalize="none"
            autoCorrect="off"
            spellCheck={false}
            aria-invalid={error !== ""}
          />
        </Field>
      </form>
    </Dialog>
  );
}

function checkLink(value: string): string {
  if (!value) return "Paste a share link.";
  if (/\s/.test(value)) return "Paste one link only, without spaces or line breaks.";
  const lower = value.toLowerCase();
  if (!LINK_SCHEMES.some((p) => lower.startsWith(p))) return `The link must start with one of: ${LINK_SCHEMES.join(", ")}`;
  return "";
}

/** Why the engine cannot be chosen for this server, or "" when it can. */
function fixedEngineReason(s: Server): string {
  if (s.profile.transport?.type === "xhttp") return "Servers that use the xhttp transport always run on Xray.";
  if (["shadowsocks", "hysteria2", "tuic", "socks"].includes(s.profile.protocol)) {
    return "The engine is fixed for this protocol and cannot be changed.";
  }
  return "";
}

/** Mount this only while a server is being edited (key it by server id). */
export function EditServerDialog({ server, onClose }: { server: Server; onClose: () => void }) {
  const qc = useQueryClient();
  const { toast } = useToast();
  const storedEngine: Engine = server.profile.engine ?? "";
  const [name, setName] = useState(server.profile.name);
  const [engine, setEngine] = useState<Engine>(storedEngine);
  const [nameError, setNameError] = useState("");
  const [loading, setLoading] = useState(false);
  const fixed = fixedEngineReason(server);

  const close = () => {
    if (!loading) onClose();
  };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (loading) return;
    const trimmed = name.trim();
    if (trimmed.length < 1 || trimmed.length > 80) {
      setNameError("The name must be between 1 and 80 characters.");
      return;
    }
    const patch: { name?: string; engine?: string } = {};
    if (trimmed !== server.profile.name) patch.name = trimmed;
    if (!fixed && engine !== storedEngine) patch.engine = engine;
    if (Object.keys(patch).length === 0) return onClose();

    setLoading(true);
    try {
      await api.updateServer(server.profile.id, patch);
      toast("success", "Server updated");
      qc.invalidateQueries({ queryKey: ["servers"] });
      qc.invalidateQueries({ queryKey: ["connection"] });
      onClose();
    } catch (err) {
      toast("error", explain(err));
    } finally {
      setLoading(false);
    }
  };

  return (
    <Dialog
      open
      onClose={close}
      title="Edit server"
      description={`${server.profile.server}:${server.profile.port}`}
      footer={
        <>
          <Button variant="secondary" onClick={close} disabled={loading}>
            Cancel
          </Button>
          <Button type="submit" form="edit-server" loading={loading}>
            Save
          </Button>
        </>
      }
    >
      <form id="edit-server" onSubmit={submit} className="space-y-4" noValidate>
        <Field label="Name" error={nameError}>
          <Input
            value={name}
            onChange={(e) => {
              setName(e.target.value);
              setNameError("");
            }}
            maxLength={80}
            aria-invalid={nameError !== ""}
          />
        </Field>
        <Field
          label="Engine"
          hint={fixed || "Automatic picks the engine that supports this server. Change it only if the server does not connect."}
        >
          {fixed ? (
            <Select value={server.resolved_engine} disabled onChange={() => {}}>
              <option value={server.resolved_engine}>{server.resolved_engine === "xray" ? "Xray" : "sing-box"}</option>
            </Select>
          ) : (
            <Select value={engine} onChange={(e) => setEngine(e.target.value as Engine)}>
              <option value="">Automatic</option>
              <option value="sing-box">sing-box</option>
              <option value="xray">Xray</option>
            </Select>
          )}
        </Field>
      </form>
    </Dialog>
  );
}
