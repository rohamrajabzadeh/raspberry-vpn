// Types mirror the resberryd API JSON shapes (internal/api, internal/store).

export type ConnState = "connected" | "direct" | "degraded" | "down" | "stopped";
export type Engine = "" | "sing-box" | "xray";
export type Protocol = "vmess" | "vless" | "trojan" | "shadowsocks" | "hysteria2" | "tuic" | "socks";

export interface Transport {
  type?: string;
  path?: string;
  host?: string;
  service_name?: string;
  mode?: string;
}

/**
 * A server as the list endpoints return it. Credentials (uuid, password,
 * username, the original link) are never sent to the browser.
 */
export interface ServerProfile {
  id: string;
  subscription_id?: string;
  name: string;
  protocol: Protocol;
  server: string;
  port: number;
  flow?: string;
  transport: Transport;
  tls: { enabled?: boolean; sni?: string; alpn?: string[]; fingerprint?: string; insecure?: boolean };
  /** User override; empty means the engine is chosen automatically. */
  engine?: Engine;
}

export interface Server {
  profile: ServerProfile;
  enabled: boolean;
  sort_order: number;
  tcp_ms: number | null;
  icmp_ms: number | null;
  delay_ms: number | null;
  tested_at: number | null;
  success_rate: number;
  stale: boolean;
  resolved_engine: Engine;
  is_active: boolean;
}

export interface ChainState {
  entry_id: string;
  exit_id: string;
  active: boolean;
  valid: boolean;
}

export interface Subscription {
  id: string;
  name: string;
  /** Hostname of the subscription URL (the full URL holds a token and is not returned). */
  host: string;
  server_count: number;
  fetch_via_tunnel: boolean;
  last_fetch_at: number | null;
  last_status: string;
  userinfo_upload: number;
  userinfo_download: number;
  userinfo_total: number;
  userinfo_expire: number;
  created_at: number;
}

export interface Status {
  state: ConnState;
  active_tag: string;
  singbox_state: string;
  xray_state: string;
  xray_active: boolean;
  singbox_crashes: number;
  since_unix: number;
}

export interface SysMetrics {
  cpu_percent: number;
  mem_used: number;
  mem_total: number;
  mem_percent: number;
  disk_used: number;
  disk_total: number;
  disk_percent: number;
  temp_c: number;
  uptime: number;
  /** Bytes per second by interface; null until two samples exist. */
  rates?: Record<string, { rx_bps: number; tx_bps: number }> | null;
}

export interface MetricsFrame {
  metrics: SysMetrics;
  state: ConnState;
  active_tag: string;
  xray_active: boolean;
  clients_count: number;
  ts: number;
}

export interface WiFiConfig {
  interface: string;
  ssid: string;
  passphrase: string;
  band: "2.4" | "5";
  channel: number;
  width: number;
  hidden: boolean;
  country: string;
  max_clients: number;
}

export interface WiFiCapabilities {
  interfaces: string[];
  channels: Record<string, number[]>;
  widths_5: number[];
}

export interface WiFiClient {
  mac: string;
  ip: string;
  hostname: string;
  signal_dbm: number;
  rx_rate_mbps: number;
  tx_rate_mbps: number;
  connected_s: number;
}

export interface DNSProfile {
  upstream: string;
  mode: "udp" | "tls" | "https";
  through_tunnel: boolean;
  bootstrap: string;
  ipv4_only: boolean;
  rules: { match: string; action: "upstream" | "direct" | "block" }[];
}

export interface SpeedTest {
  id: number;
  mode: "direct" | "tunnel";
  server_id: string;
  down_mbps: number;
  up_mbps: number;
  latency_ms: number;
  jitter_ms: number;
  ran_at: number;
}

export interface EventRow {
  id: number;
  ts: number;
  actor: string;
  kind: string;
  detail: Record<string, unknown>;
  ok: boolean;
}

export interface MetricSample {
  ts: number;
  cpu: number;
  mem: number;
  temp: number;
  rx_bytes: number;
  tx_bytes: number;
  /** Bytes through the tunnel during that minute. */
  tun_rx: number;
  tun_tx: number;
}

/** All values travel as strings. */
export interface Settings {
  /** "on" | "off" */
  kill_switch: string;
  /** 0..720; 0 disables auto-refresh */
  sub_refresh_hours: string;
  /** 1..1440 */
  health_interval_m: string;
  /** 1280..1500 */
  tun_mtu: string;
  /** CIDR kept out of the tunnel; "" = detect from the wired interface */
  mgmt_lan: string;
  /** "global" (Cloudflare) | "ir" (ArvanCloud) — where the direct speed test downloads from */
  speedtest_region: string;
}

export interface SystemSummary {
  hostname: string;
  os: string;
  driver: string;
  resberryd: string;
  resberryd_commit: string;
  singbox_version: string;
  xray_version: string;
  panel_port: number;
  panel_tls: boolean;
  /** Interface broadcasting the access point, e.g. "wlan0". */
  ap_interface: string;
  /** Wired uplink interface, e.g. "eth0". */
  wan_interface: string;
  /** WiFi client subnet, e.g. "192.168.50.0/24". */
  ap_cidr: string;
  /** Management LAN in effect (setting or auto-detected); "" if unknown. */
  mgmt_lan: string;
}

export interface ImportReport {
  total: number;
  imported: number;
  removed: number;
  errors: string[] | null;
  status: string;
}

/** A job still running on the gateway (GET /jobs/active). */
export interface ActiveJob {
  job_id: number;
  kind: "test-all" | "speedtest";
  step: string;
  pct: number;
  /** Speed tests only. */
  mode?: "direct" | "tunnel";
}

export interface JobProgress {
  job_id: number;
  kind: string;
  step: string;
  pct: number;
  done: boolean;
  result?: unknown;
  error?: string;
}
