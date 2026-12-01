import type { EventRow } from "./types";

// Audit events are stored as machine kinds ("connection.select"); the panel
// shows them as sentences.
const labels: Record<string, string> = {
  "auth.login": "Signed in",
  "auth.logout": "Signed out",
  "auth.password_change": "Changed the admin password",
  "connection.select": "Switched route",
  "connection.restart": "Restarted the engine",
  "core.restart": "Engine restarted itself",
  "server.select": "Switched server",
  "connection.stop": "Stopped the engine",
  "connection.start": "Started the engine",
  "chain.update": "Updated Double VPN",
  "server.add": "Added a server",
  "server.update": "Edited a server",
  "server.delete": "Deleted a server",
  "sub.create": "Added a subscription",
  "sub.update": "Edited a subscription",
  "sub.delete": "Deleted a subscription",
  "sub.refresh": "Refreshed a subscription",
  "wifi.update": "Changed WiFi settings",
  "dns.update": "Changed DNS settings",
  "settings.update": "Changed settings",
  speedtest: "Ran a speed test",
  "system.reboot": "Restarted the device",
  "system.shutdown": "Shut down the device",
};

export function eventLabel(e: EventRow): string {
  const base = labels[e.kind] ?? e.kind;
  if (e.kind === "auth.login" && !e.ok) return "Failed sign-in attempt";
  return base;
}
