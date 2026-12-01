// Typed fetch client for the resberryd API. The session lives in an HttpOnly
// cookie; every mutating call sends the header the backend requires as CSRF
// protection.

import type {
  ActiveJob, ChainState, DNSProfile, EventRow, ImportReport, MetricSample, MetricsFrame, Server,
  Settings, SpeedTest, Status, Subscription, SystemSummary, WiFiCapabilities,
  WiFiClient, WiFiConfig,
} from "./types";

export class ApiError extends Error {
  code: string;
  status: number;
  detail?: string;
  /** Seconds the server asked us to wait (429 responses). */
  retryAfter?: number;
  constructor(status: number, code: string, message: string, detail?: string) {
    super(message);
    this.status = status;
    this.code = code;
    this.detail = detail;
  }
}

/** A message fit for a toast: the server's summary plus a short detail. */
export function explain(e: unknown): string {
  if (e instanceof ApiError) {
    return e.detail && e.detail.length <= 200 && e.detail !== e.message ? `${e.message}: ${e.detail}` : e.message;
  }
  return e instanceof Error ? e.message : String(e);
}

/** True when the request never got an HTTP answer (device unreachable). */
export const isNetworkError = (e: unknown) => e instanceof ApiError && e.status === 0;

let onUnauthorized: (() => void) | null = null;
/** The auth provider registers this so an expired session returns to login. */
export function setUnauthorizedHandler(fn: (() => void) | null) {
  onUnauthorized = fn;
}

interface ReqOpts {
  /** Abort after this many ms. Some calls restart the engine and take a while. */
  timeout?: number;
  /** Don't treat a 401 as "session expired" (login itself, the first /me). */
  quiet401?: boolean;
}

async function req<T>(method: string, path: string, body?: unknown, opts: ReqOpts = {}): Promise<T> {
  const headers: Record<string, string> = { "X-Requested-With": "ResberryVPN" };
  if (body !== undefined) headers["Content-Type"] = "application/json";

  const ctrl = new AbortController();
  const timer = window.setTimeout(() => ctrl.abort(), opts.timeout ?? 30_000);
  let resp: Response;
  try {
    resp = await fetch("/api/v1" + path, {
      method,
      headers,
      body: body !== undefined ? JSON.stringify(body) : undefined,
      credentials: "same-origin",
      signal: ctrl.signal,
    });
  } catch (e) {
    const timedOut = e instanceof DOMException && e.name === "AbortError";
    throw new ApiError(0, timedOut ? "timeout" : "network", timedOut ? "The gateway did not answer in time" : "Can't reach the gateway");
  } finally {
    window.clearTimeout(timer);
  }

  if (resp.status === 204) return undefined as T;
  const text = await resp.text();
  let data: unknown;
  try {
    data = text ? JSON.parse(text) : undefined;
  } catch {
    data = undefined; // a proxy or crash page, not our JSON
  }
  if (!resp.ok) {
    const p = (data ?? {}) as { code?: string; message?: string; detail?: string };
    const err = new ApiError(resp.status, p.code ?? "error", p.message || resp.statusText || "Request failed", p.detail);
    const retry = Number(resp.headers.get("Retry-After"));
    if (retry > 0) err.retryAfter = retry;
    if (resp.status === 401 && !opts.quiet401) onUnauthorized?.();
    throw err;
  }
  return data as T;
}

// Calls that re-render the engine config wait for the engines to come back.
const SLOW = { timeout: 60_000 };

export const api = {
  // auth
  login: (username: string, password: string) =>
    req<{ username: string }>("POST", "/auth/login", { username, password }, { quiet401: true }),
  logout: () => req<{ status: string }>("POST", "/auth/logout"),
  me: (quiet = false) => req<{ username: string }>("GET", "/auth/me", undefined, { quiet401: quiet }),
  changePassword: (current: string, next: string) =>
    req<{ status: string }>("PUT", "/auth/password", { current, new: next }),

  // system
  summary: () => req<SystemSummary>("GET", "/system/summary"),
  metrics: () => req<MetricsFrame>("GET", "/system/metrics"),
  metricsHistory: (hours: number) => req<MetricSample[]>("GET", `/system/metrics/history?hours=${hours}`),
  reboot: () => req<{ status: string }>("POST", "/system/reboot"),
  shutdown: () => req<{ status: string }>("POST", "/system/shutdown"),

  // subscriptions
  listSubs: () => req<Subscription[]>("GET", "/subs"),
  createSub: (name: string, url: string, fetch_via_tunnel: boolean) =>
    req<{ subscription: Subscription; import: ImportReport }>("POST", "/subs", { name, url, fetch_via_tunnel }, SLOW),
  updateSub: (id: string, patch: { name?: string; fetch_via_tunnel?: boolean }) =>
    req<{ status: string }>("PUT", `/subs/${id}`, patch),
  deleteSub: (id: string) => req<{ status: string }>("DELETE", `/subs/${id}`, undefined, SLOW),
  refreshSub: (id: string) => req<ImportReport>("POST", `/subs/${id}/refresh`, undefined, SLOW),

  // servers
  listServers: () => req<Server[]>("GET", "/servers"),
  addServer: (link: string) => req<Server>("POST", "/servers", { link }, SLOW),
  updateServer: (id: string, patch: { name?: string; enabled?: boolean; engine?: string }) =>
    req<{ status: string }>("PUT", `/servers/${id}`, patch, SLOW),
  deleteServer: (id: string) => req<{ status: string }>("DELETE", `/servers/${id}`, undefined, SLOW),
  testServer: (id: string) =>
    req<{ server_id: string; tcp_ms: number | null; delay_ms: number | null; ok: boolean }>("POST", `/servers/${id}/test`),
  /** already_running: a test was in progress; job_id is that run's id. */
  testAll: () => req<{ job_id: number; count: number; already_running: boolean }>("POST", "/servers/test-all"),

  // background jobs (test-all, speed test)
  activeJobs: () => req<ActiveJob[]>("GET", "/jobs/active"),

  // connection
  connection: () => req<{ status: Status; active_server?: Server }>("GET", "/connection"),
  select: (target: string) =>
    req<{ active_tag: string; status: Status }>("POST", "/connection/select", { target }, SLOW),
  connRestart: () => req<{ status: Status }>("POST", "/connection/restart", undefined, SLOW),
  connStop: () => req<{ status: Status }>("POST", "/connection/stop"),
  connStart: () => req<{ status: Status }>("POST", "/connection/start", undefined, SLOW),

  // chain (two-hop route)
  getChain: () => req<ChainState>("GET", "/chain"),
  putChain: (entry_id: string, exit_id: string, active: boolean) =>
    req<ChainState>("PUT", "/chain", { entry_id, exit_id, active }, SLOW),
  testChain: () => req<{ delay_ms: number }>("POST", "/chain/test"),

  // wifi
  getWiFi: () => req<{ config: WiFiConfig; capabilities: WiFiCapabilities }>("GET", "/wifi"),
  putWiFi: (config: WiFiConfig) => req<{ status: string; config: WiFiConfig }>("PUT", "/wifi", config, SLOW),
  wifiClients: () => req<WiFiClient[]>("GET", "/wifi/clients"),

  // dns
  getDNS: () => req<DNSProfile>("GET", "/dns"),
  putDNS: (p: DNSProfile) => req<{ status: string; profile: DNSProfile }>("PUT", "/dns", p, SLOW),

  // speedtest
  speedtest: (mode: "direct" | "tunnel") => req<{ job_id: number; mode: string }>("POST", "/speedtest", { mode }),
  speedtestHistory: () => req<SpeedTest[]>("GET", "/speedtest/history"),

  // logs / events
  coreLogs: (engine: string, lines = 200) =>
    req<{ engine: string; lines: string[] }>("GET", `/logs/core?engine=${engine}&lines=${lines}`),
  events: (limit = 100) => req<EventRow[]>("GET", `/events?limit=${limit}`),

  // settings
  getSettings: () => req<Settings>("GET", "/settings"),
  putSettings: (patch: Partial<Settings>) => req<Settings>("PUT", "/settings", patch, SLOW),
};
