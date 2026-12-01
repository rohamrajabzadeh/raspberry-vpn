# Architecture

This document describes how Resberry VPN works internally. It is written for
people who want to understand the system or contribute to it. For build and
test instructions see [development.md](development.md); for known failure
modes and how they were diagnosed see [troubleshooting.md](troubleshooting.md).

## Overview

Resberry VPN turns a Raspberry Pi, or any Debian or Ubuntu machine with a
wired uplink and a WiFi card, into a WiFi VPN gateway. The machine broadcasts
an access point, and every device that joins it has its traffic sent through a
VPN tunnel.

One Go binary, `resberryd`, does the work:

- It serves the web panel and the HTTP API.
- It supervises two proxy engines as child processes: **sing-box**, which owns
  the TUN device, client DNS and route selection, and **Xray**, which is
  started only when a server needs the xhttp transport.
- It owns the kernel networking of the gateway: IP forwarding, a policy route,
  and one nftables table that also implements the kill switch.

`hostapd` (the access point) and `dnsmasq` (DHCP only) are ordinary system
services. The daemon writes the hostapd configuration and restarts those
services when needed, but does not supervise them.

### Packet path

```
  WiFi client (192.168.50.x)
        |
        v
  AP interface (wlan0, 192.168.50.1/24)      hostapd + dnsmasq (DHCP only)
        |
        |  ip rule: from 192.168.50.0/24 lookup 100   (priority 100)
        v
  routing table 100
        192.168.50.0/24 dev wlan0            replies to clients stay local
        default dev tun0                     everything else enters the tunnel
        unreachable default (worst metric)   kill switch on: no fall-through
        |
        v
  tun0 (172.19.0.1/30, MTU 1400)             nftables: only AP <-> tun0 forwarded
        |
        v
  sing-box --- route rules ---> selector "PROXY"
        |                          |
        |                          +-- srv-<id>   native sing-box outbound ------+
        |                          +-- srv-<id>   socks 127.0.0.1:2400x          |
        |                          |                  |                          |
        |                          |                  v                          |
        |                          |               Xray (xhttp servers) ---------+
        |                          +-- auto       urltest over the servers       |
        |                          +-- chain      exit server via entry server   |
        |                          +-- direct                                    |
        v                                                                        v
  DNS on 192.168.50.1:53 (answered by sing-box)             uplink (eth0) -> internet

  The gateway's own traffic (SSH, the panel, apt, the engines' connections to
  the VPN servers) never enters table 100 and leaves by the uplink directly.
```

The interface names and the client subnet shown are the defaults. Both are
configurable; see [Configuration file](#configuration-file).

### Why `auto_route` is off

sing-box can install its own routes and capture all traffic on the host
(`auto_route`). Resberry VPN turns that off. The gateway's own traffic must
stay on the uplink so that SSH, the panel and package updates keep working
whatever state the tunnel is in. Only forwarded WiFi-client traffic is sent to
`tun0`, by a policy rule that matches the client subnet as the source address.
sing-box translates the addresses of what arrives on `tun0` itself
(`endpoint_independent_nat`), so no masquerade rule is needed for the tunnel
path.

## Source layout

### `cmd/resberryd`

The single binary. Its subcommands:

| Subcommand | Purpose |
|---|---|
| `serve [--config PATH]` | Run the daemon and panel. |
| `init-config --user NAME ...` | Write the config file. Used by the installer; refuses to overwrite an existing file without `--force`. |
| `reset-password --password-stdin [--config PATH]` | Set a new admin password and sign out all sessions. |
| `add-link <share-link> [--config PATH]` | Add one server to the database. |
| `healthcheck [--config PATH]` | Exit 0 if the local panel answers `/api/v1/healthz`. |
| `parse <share-link>` | Parse one share link and print the profile and the engine it resolves to. |
| `render [--links FILE]` | Render both engine configs from share links (stdin if no file). |
| `version` | Print the version and the engine versions it was built for. |

Secrets are read from the environment (`RESBERRY_ADMIN_PASS`,
`RESBERRY_WIFI_PASS`) or from stdin, never from arguments, because any local
user can read the process list.

### `internal/`

| Package | Responsibility |
|---|---|
| `api` | The HTTP surface: REST under `/api/v1`, three WebSocket channels, and the embedded panel. Also holds the orchestration between store, engines and networking (`service.go`) and the background workers (`workers.go`). |
| `auth` | argon2id password hashing, HS256 session tokens bound to a session epoch, and the login rate limiter. |
| `config` | Loads, validates and atomically saves `/etc/resberry/config.yaml`; generates the self-signed panel certificate; builds the throwaway development config. |
| `core` | Decides the engine for each server, renders the sing-box and Xray configs, supervises the two child processes, runs the apply pipeline with rollback, and talks to sing-box's Clash API for live switching and delay tests. |
| `model` | Shared domain types, mainly `ServerProfile`: the normalized form of one proxy server regardless of the link format it came from. |
| `netmgr` | Kernel networking of the gateway: IP forwarding, the policy route and table 100, the nftables table with the kill switch and the MSS clamp. |
| `speedtest` | Download, upload and latency measurement, either directly or through sing-box's local proxy inbound. |
| `store` | The SQLite database: subscriptions, servers, settings, speed-test history, audit events and per-minute metrics. Migrations are embedded. |
| `subs` | Parses share links (`vmess`, `vless`, `trojan`, `ss`, `hysteria2`/`hy2`, `tuic`, `socks`/`socks5`/`socks5h`) and subscription payloads, validates fields the engines would reject, and provides the guarded HTTP client used to fetch subscriptions. |
| `sysmon` | Samples host metrics once per second, derives per-interface rates, pushes snapshots to subscribers and stores one record per minute. |
| `system` | The `SystemDriver` interface between the daemon and the host (`ip`, `nft`, `iw`, `systemctl`, `sysctl`, the dnsmasq lease file) with two implementations: `LinuxDriver` and `MockDriver`. |
| `version` | Build-time version strings, set with `-ldflags`. |
| `wifi` | Validates access-point settings and renders `hostapd.conf`; reports the channels the radio and regulatory domain allow. |

Two interfaces make the whole daemon runnable without hardware:
`system.SystemDriver` (the mock driver is selected when `RESBERRY_MOCK=1` or
when the OS is not Linux) and `core.Controller` (a `MockController` is used
whenever the driver is the mock). Every API endpoint works against both.

## Dual-engine design

### Why two engines

sing-box provides everything the gateway needs in one process: the TUN
device, a DNS server, a selector that can be switched while running, and
native outbounds for most protocols. It does not implement the xhttp
transport. Xray does. Rather than give up either, Resberry VPN runs sing-box
always and adds Xray only for the servers that need it.

### Choosing the engine

`core.EngineFor` decides per server. The rule is deliberately small:

1. Shadowsocks, Hysteria2, TUIC and SOCKS5 servers always run in sing-box.
   Only the sing-box renderer covers them.
2. A server whose transport is `xhttp` runs in Xray.
3. Otherwise a per-server override of `xray` is honoured (VMess, VLESS and
   Trojan can be rendered by either engine).
4. Everything else runs in sing-box.

An override is ignored where the chosen renderer could not express the
server, so it can never produce a broken config.

### The bridge

For each Xray-engine server, the Xray config contains one SOCKS inbound on
`127.0.0.1` and one outbound, tied together by a routing rule. The sing-box
config represents the same server as a plain `socks` outbound pointing at that
port. To sing-box, an xhttp server is just another outbound it can select,
test and chain through.

Bridge ports are positional: the first Xray-engine server among the enabled
servers gets port 24000, the second 24001, and so on. Both renderers walk the
same server list in the same order, which is what keeps the two files in
agreement. It also means the two files are only meaningful as a pair: a
sing-box config combined with a different Xray config would send traffic out
through the wrong server. The apply pipeline treats them as one unit for that
reason.

### Rendering

Both configs are pure functions of one value, `core.RenderInput`:

| Field | Meaning |
|---|---|
| `Servers` | The enabled servers. |
| `Selected` | The selector's default: `srv-<id>`, `direct`, `auto` or `chain`. |
| `Chain` | The optional two-hop chain (entry and exit server IDs). |
| `DNS` | The DNS profile. |
| `MgmtLAN` | A network kept out of the tunnel; empty means no such rule. |
| `TunMTU` | Tunnel MTU, default 1400. |
| `ClashSecret` | Secret for sing-box's Clash API. |
| `APListen` | The AP address the client DNS inbound binds to. |
| `CachePath` | Path of sing-box's cache file. |

`api.buildRenderInput` is the single place where database state becomes a
`RenderInput`.

`RenderSingbox` (`internal/core/render_singbox.go`) produces:

- Three inbounds: the TUN device `tun0` (`172.19.0.1/30`, `auto_route` off),
  a DNS listener `dns-in` on the AP address port 53, and a local mixed
  HTTP/SOCKS proxy `test-in` on `127.0.0.1:2080` used by the tunnel speed
  test and by subscriptions fetched through the VPN.
- The outbounds: the `PROXY` selector, the `auto` group, one outbound per
  server, the optional `chain` outbound, and `direct`.
- Route rules, in order: DNS arriving on `dns-in` is handed to the DNS
  engine; traffic from `test-in` goes to `PROXY`; the management LAN, if one
  is known, goes `direct`; the VPN servers' own hostnames go `direct` to
  avoid routing loops; everything else goes to `PROXY`.
- The Clash API on `127.0.0.1:9090`, protected by the secret, and the cache
  file.

`RenderXray` (`internal/core/render_xray.go`) returns nothing when no enabled
server needs Xray. Otherwise it produces the inbound, outbound and routing
rule per server described above. A Reality server is always rendered as
Reality: falling back to plain TLS would complete an ordinary handshake with
the decoy site and then send it the proxy request, credentials included.

Blocking is expressed with rule actions (`reject`, `predefined`), not with a
`block` outbound, which sing-box removes in 1.13.

### The apply pipeline

`Manager.Apply` is the single entry point for every config change. One
lifecycle mutex serializes it against start, stop and restart, so concurrent
panel actions cannot interleave.

1. **Render** both configs from a private copy of the input.
2. **Check** them with the engines' own commands before touching any live
   file: `sing-box check -c <file>` and `xray run -test -c <file>`, each on a
   temporary file with a 10 second limit. This catches schema differences
   between engine versions.
3. **Snapshot** the current pair of config files for rollback.
4. **Write atomically**: each file is written to `<path>.new` with mode 0600,
   synced, and renamed over the destination.
5. **Restart**: Xray first when it is needed (it must be listening before
   sing-box connects to the bridge), otherwise Xray is stopped; then
   sing-box. A stopped engine is started, a running one is restarted, with a
   5 second limit for the new process to reach the running state.
6. **Verify**: wait up to 10 seconds for sing-box's Clash API to answer.
7. **Roll back** on failure: restore both files from the snapshot and restart
   both engines on them. If there was no previous config (the first apply
   ever), the engines are stopped instead of being left to crash-loop on a
   config that no longer exists.

The returned error wraps `ErrRolledBack` when the previous state is back in
effect and `ErrRollbackFailed` when that failed too.

`sing-box check` validates the schema but does not start the engine, so some
errors only appear at start time. Step 6 is what catches those on the device,
and the integration tests (see [development.md](development.md)) start a real
sing-box for the same reason.

### Supervision

Each engine runs under a `core.Supervisor`. It captures the process output
into a ring buffer (exposed by the Logs page and the `logs` WebSocket
channel), kills by process group, and respawns the process when it exits
unexpectedly, with an exponential backoff that starts at one second, doubles
on each crash and is capped at 30 seconds. A process that stayed up for more
than a minute resets the backoff.

An exit requested by `Restart` is not a crash: the process is respawned at
once and the backoff is left alone. A `Restart` issued while the supervisor
is asleep in a backoff wakes it, because the caller has usually just written
the config that fixes the crash. The history behind this is in
[troubleshooting.md](troubleshooting.md).

The panel's connection state is derived from the process states and the
selection: `connected`, `direct` (the selector is on `direct`), `degraded`
(sing-box is up but the selected route depends on Xray and Xray is not
running), `down` (sing-box is starting or backing off) and `stopped`.

## Route selection

All client traffic ends in one sing-box selector named `PROXY`. Its members
are:

| Member | Meaning |
|---|---|
| `srv-<id>` | One enabled server. |
| `auto` | A `urltest` group that probes its members every five minutes and uses the fastest. SOCKS5 servers are left out of it: they are typically metered proxies meant for the chain, and probing would spend their traffic. |
| `chain` | The Double VPN route. Present only while a usable chain is configured. |
| `direct` | No VPN. Client traffic still passes through `tun0` and sing-box, and leaves by the uplink. |

The selector is rendered with `interrupt_exist_connections`, so switching
closes existing connections and clients reconnect over the new route.

### Live switch or full apply

Switching between members that already exist in the running config does not
need a restart. `POST /connection/select` stores the choice and then takes the
cheapest path that works:

- If sing-box is running and nothing needs re-rendering, it flips the
  selector through the Clash API (`PUT /proxies/PROXY`).
- If sing-box is stopped, or the chosen server was disabled and had to be
  enabled first, it does a full apply. This is what makes "Connect" work from
  a stopped state.

If the switch fails, the stored selection is put back so that the next
restart does not jump to the route that just failed.

After every full apply the selection is forced through the Clash API as well,
because sing-box's cache file restores the last selector choice on restart
and would otherwise override the rendered default.

A stored selection that no longer exists (a server deleted or dropped by its
subscription) falls back to `direct`, since a selector whose default names a
missing outbound stops sing-box from starting. A selected chain that can no
longer be rendered falls back to its entry server alone, so the user stays
tunnelled.

### Why an unchanged config is not re-applied

A full apply restarts the engines and drops every client connection.
`applyFromStore` in `internal/api/service.go` therefore computes
`configSignature`: a SHA-256 over the `RenderInput` with `Selected` cleared.
If the signature equals the last applied one and the engines are running, no
restart happens; only the selection is switched live if it differs. A
subscription refresh that returned the same servers, or a settings save that
touched nothing engine-related, leaves connections alone.

The selection is excluded from the signature precisely because it can be
changed without a restart.

## Double VPN (chain)

A chain is a two-hop route: client traffic enters the tunnel to the **entry**
server, and from there connects to the **exit** server, which is the address
the internet sees.

It is implemented with one extra outbound. The exit server's outbound is
rendered a second time under the tag `chain`, with `detour` set to the entry
server's tag, and `chain` is added to the selector. The exit server's
ordinary outbound remains available on its own.

- The **exit** must be a server that runs in sing-box, because `detour` only
  works between outbounds of the same process. An Xray-engine (xhttp) server
  cannot be the exit.
- The **entry** can be any enabled server. An Xray-engine entry works because
  to sing-box it is just the localhost SOCKS bridge.
- Entry and exit must be different servers. Saving a chain enables both.
- A server that is the selected route or a hop of the selected chain cannot be
  disabled or deleted, and a subscription refresh will not remove it.

### DNS while a chain is configured

The default DNS profile resolves through the tunnel with DNS-over-TLS, which
uses TCP port 853. A chain's exit hop is typically a commercial SOCKS5 proxy
that passes only web ports and refuses 853, which leaves every client unable
to resolve names. DNS-over-HTTPS uses port 443 and passes.

The renderer therefore switches the upstream from DoT to DoH whenever a
usable chain is configured, the profile resolves through the tunnel and its
mode is DoT. It does so while the chain is *configured*, not only while it is
*selected*, because selecting the chain is a live switch with no re-render.

## Networking and the kill switch

`internal/netmgr` owns this layer and performs every operation through
`system.SystemDriver`. Every interface name and the client subnet are
validated before they reach an `nft` or `ip` command line.

### Topology

- The **AP interface** and the **AP address** (which also defines the client
  subnet) come from the config file.
- The **uplink** is whatever interface carries the IPv4 default route when the
  daemon starts, unless `network.wan_interface` pins it. The daemon refuses to
  start if the uplink and the AP are the same interface.
- The **tunnel interface** is `tun0`.

### Policy routing

One rule sends traffic sourced from the client subnet to table 100:

```
ip -4 rule add from 192.168.50.0/24 lookup 100 priority 100
```

Table 100 holds up to three routes:

```
192.168.50.0/24 dev wlan0
default dev tun0
unreachable default metric 4294967295
```

- **The LAN route** is required because the rule matches by source, and the
  gateway's own address is inside the client subnet. Without it the gateway's
  replies to clients, DNS answers in particular, would be routed into the
  tunnel and lost.
- **The tunnel default** can only be installed while `tun0` exists. A failure
  to add it is treated as "tunnel not up yet", not as an error.
- **The `unreachable` fallback** is present only while the kill switch is on.
  When `tun0` disappears, its default route disappears with it; the fallback
  makes the lookup end in "unreachable" inside table 100 instead of falling
  through to the main table and the uplink. With the kill switch off the
  route is removed, because falling through to the main table is exactly the
  fallback the user asked for.

The routes are installed in that order, followed by the rule, so the fallback
is in place even when the tunnel default cannot be added yet. The rule is
added only when it is absent: a periodic delete-and-re-add would open a
window in which client packets use the main table. Duplicate rules or the
same rule at another priority are removed only after the wanted rule is known
to be present.

### The nftables table

The daemon owns exactly one table, `inet resberry`, and replaces it
atomically (`add table`, `delete table`, `add table`, then the chains, in one
`nft -f -` transaction). It never touches other tables, and it installs no
input hook: SSH and the panel must never be firewalled off by the gateway.

With the kill switch **on** (default interface names, tunnel MTU 1400):

```
add chain inet resberry forward { type filter hook forward priority 0; policy accept; }
add rule inet resberry forward iifname "wlan0" oifname "tun0" tcp flags syn tcp option maxseg size 1361-65535 tcp option maxseg size set 1360
add rule inet resberry forward iifname "tun0" oifname "wlan0" tcp flags syn tcp option maxseg size 1361-65535 tcp option maxseg size set 1360
add rule inet resberry forward iifname "wlan0" oifname "tun0" accept
add rule inet resberry forward iifname "tun0" oifname "wlan0" ct state established,related accept
add rule inet resberry forward iifname "wlan0" drop
add rule inet resberry forward oifname "wlan0" drop
add chain inet resberry postrouting { type nat hook postrouting priority 100; policy accept; }
```

With the kill switch **off**, two forward rules are added before the drops
and one NAT rule is added:

```
add rule inet resberry forward iifname "wlan0" oifname "eth0" accept
add rule inet resberry forward iifname "eth0" oifname "wlan0" ct state established,related accept
add rule inet resberry postrouting oifname "eth0" ip saddr 192.168.50.0/24 masquerade
```

Design points:

- **`policy accept`, rules scoped to the AP interface.** Forwarding that has
  nothing to do with the WiFi clients (Docker, WireGuard, a routed LAN) is
  left alone. For the AP interface the chain is a closed list that ends in
  two drops.
- **No interface-less `established,related` rule.** With one, a flow
  established through the tunnel kept being forwarded after `tun0` vanished:
  its packets then routed through the main table to the uplink and still
  matched "established". Now a client packet is accepted only on a path that
  is named, so with the kill switch on nothing can cross between the AP and
  the uplink, new flow or old.
- **Two layers.** The firewall and the `unreachable` route enforce the kill
  switch independently: one in the filter path, one in the routing decision.
- **Kill switch off** means clients may use the uplink directly while the
  tunnel is down. It does not bypass the tunnel while the tunnel is up.
- Traffic between the gateway itself and the clients (DHCP, DNS, the panel)
  is input and output, not forward, and is not affected.

### The MSS clamp

WiFi clients have a 1500-byte MTU but the tunnel is smaller. A client's
full-size packets do not fit `tun0`, and the ICMP "fragmentation needed"
message that path-MTU discovery relies on is commonly lost over WiFi. The
result is that small requests work while larger transfers hang.

The first two forward rules fix this without depending on ICMP. On SYN and
SYN-ACK segments crossing between the AP and the tunnel, an advertised MSS
larger than `MTU - 40` (20 bytes IP, 20 bytes TCP) is lowered to that value.
The range match (`1361-65535`) is what leaves a smaller advertised MSS
untouched; an unconditional `set` would raise it. Changing the tunnel MTU in
Settings re-renders both the firewall and the engine config.

### The boot-time kill switch

`hostapd` is enabled at boot and can accept clients before `resberryd` is
running. The installer therefore writes a small helper,
`/usr/local/sbin/resberry-net`, and a oneshot unit `resberry-net.service`
that is ordered before `hostapd.service`, `dnsmasq.service` and
`resberryd.service`. On start the helper:

1. Brings the AP interface up and assigns the AP address
   (`ip addr replace`).
2. If the table `inet resberry` does not exist yet, creates it with a forward
   chain that drops everything to and from the AP interface:

```
table inet resberry {
  chain forward {
    type filter hook forward priority 0; policy accept;
    iifname "wlan0" drop
    oifname "wlan0" drop
  }
}
```

The daemon later replaces this table with its full rule set. Until then, and
if the daemon never starts, nothing from a WiFi client is forwarded anywhere.
A drop-in for `hostapd.service` orders it after `resberry-net.service` and
turns radio power saving off after start.

The installer does not enable IP forwarding. The daemon turns it on only
after its firewall is in place.

### Order of operations at daemon start

`cmdServe` in `cmd/resberryd/serve.go`:

1. Load the config, open the database, select the system driver and the
   engine controller.
2. Resolve the uplink interface and build the network manager with the kill
   switch **on**, whatever the stored setting says.
3. `StartNetworking` (`internal/api/workers.go`):
   1. Apply the stored tunnel MTU and the stored kill-switch mode, which
      loads the nftables table and syncs the `unreachable` route.
   2. Only if the firewall was installed: enable IPv4 forwarding and set
      `rp_filter` to loose mode (the client path through `tun0` is
      asymmetric, and strict mode would drop it). If the firewall could not
      be installed, forwarding stays off.
   3. Bring up the access point. `hostapd.conf` is rewritten and hostapd
      restarted only when the rendered config differs from the file on disk
      or hostapd is not running; restarting it on every daemon start would
      disconnect every client each time the daemon is upgraded or restarted.
      dnsmasq is started if it is not active. On the first run the WiFi
      settings are seeded from `initial_wifi` in the config file.
   4. Install the policy routing. The tunnel default fails at this point
      because `tun0` does not exist yet; that is expected.
   5. Start the route reconciler.
4. `ApplyInitial`: render from the database and start the engines. A failure
   is logged but does not stop the daemon, so the panel still comes up and the
   problem can be fixed there.
5. Start the metrics sampler and the background workers, then listen for
   HTTP.

The firewall precedes the engines so that there is no moment at which the
access point forwards traffic unfiltered.

### The reconciler

Every five seconds the reconciler asserts two things:

- **The firewall.** It re-applies the rule set when the table `inet resberry`
  is missing (someone ran `systemctl restart nftables` or
  `nft flush ruleset`, which would silently remove the kill switch) or when
  an earlier apply failed.
- **The tunnel routing.** It re-runs the idempotent routing setup, which
  restores the tunnel default after `tun0` was recreated by an engine
  restart.

It runs whether or not the engines are up, because the firewall and the
`unreachable` route are exactly what protect clients while they are down. A
failure is logged once when it starts and once when it clears.

## DNS

- **sing-box answers client DNS.** dnsmasq hands out the AP address as both
  router and DNS server, and sing-box listens there on port 53. Queries are
  therefore subject to the same DNS profile and routing as the rest of the
  client's traffic.
- **dnsmasq is DHCP-only.** Its DNS function is turned off (`port=0`), and it
  is bound to the AP interface.
- **The upstream** (`remote`) is a UDP, DoT or DoH server. When the profile
  resolves through the tunnel it is reached via `PROXY`; otherwise it is
  dialed directly.
- **The bootstrap resolver** is a plain UDP server dialed directly. It
  resolves the VPN servers' own hostnames, which must work before any tunnel
  exists, and it is sing-box's `default_domain_resolver`. Per-domain rules
  with the action `direct` also use it; rules with `block` answer NXDOMAIN.
- **IPv4-only** (on by default) answers AAAA queries with an empty response
  and sets the DNS strategy to `ipv4_only`. The gateway routes IPv4 only;
  without this option a client could obtain an IPv6 address for a site and
  attempt a path that the tunnel does not cover.

The default profile is `1.1.1.1` over DoT through the tunnel, bootstrap
`1.1.1.1`, IPv4-only.

Two details in the renderer exist because of past failures. The bootstrap
server carries no `detour`, because sing-box 1.12 refuses to start with a DNS
server detoured to `direct`. And there is no route rule sending the resolver
addresses `direct`: the engine's own lookups do not need one, and such a rule
also matched traffic arriving on the TUN inbound, sending every client
connection to that address around the VPN.

## Data

### Configuration file

`/etc/resberry/config.yaml` holds only what must exist before the database is
open. It is written by `resberryd init-config` during installation.

| Field | Meaning |
|---|---|
| `panel_port` | Panel listen port (default 4000). |
| `admin_user` | The single admin username. |
| `admin_pass_argon2` | argon2id hash of the admin password (PHC format). |
| `jwt_secret` | Random key that signs session tokens. |
| `clash_api_secret` | Random secret for sing-box's Clash API. |
| `panel_tls` | Serve the panel over HTTPS with a self-signed certificate. |
| `panel_hosts` | Extra host names the panel may be reached by. |
| `session_epoch` | Embedded in every session token; bumping it revokes all tokens. |
| `network.ap_interface` | Interface that broadcasts the access point (default `wlan0`). |
| `network.ap_address` | Gateway address on the AP with the client subnet's prefix (default `192.168.50.1/24`; IPv4, /16 to /29). |
| `network.wan_interface` | Uplink interface. Empty means "follow the default route". |
| `paths.*` | `singbox_bin`, `xray_bin`, `data_dir`, `singbox_conf`, `xray_conf`, `db_path`. Empty values take the production defaults. |
| `initial_wifi` | SSID, passphrase, country, band and channel chosen at install time. Read once, on the first run; afterwards the database is authoritative. |

The file is saved atomically: a temporary file in the same directory is set
to mode 0600, synced and renamed over the original.

### Database

State lives in SQLite at `/var/lib/resberry/resberry.db` (WAL mode, foreign
keys on, a single connection). Migrations are embedded SQL files applied in
order and tracked with `PRAGMA user_version`.

| Table | Contents |
|---|---|
| `subscriptions` | Name, URL, whether to fetch through the VPN, last fetch time and status, and the usage figures the provider reports. |
| `servers` | One row per server: a stable ID derived from the endpoint and credentials, the owning subscription (null for a manually added link), the full profile as JSON, an engine override, the enabled flag, the last health results, and a user-chosen `custom_name` that a subscription refresh does not reset. |
| `settings` | Key-value store; structured values are JSON. Keys: `selected_server`, `kill_switch`, `dns_profile`, `wifi_config`, `sub_refresh_hours`, `health_interval_m`, `tun_mtu`, `mgmt_lan`, `chain`, `speedtest_region`. |
| `speedtests` | History of speed-test results. |
| `events` | Audit log (actor, kind, detail, success), pruned to the newest 5000. |
| `metrics_minutely` | One row per minute: CPU, memory, temperature and the bytes moved on the uplink and the tunnel. Kept for 48 hours. |

### Where secrets live

| Location | Mode | Secrets it holds |
|---|---|---|
| `/etc/resberry/config.yaml` | 0600 | Admin password hash, session signing key, Clash API secret, the install-time WiFi passphrase. |
| `/var/lib/resberry/` | 0700 (directory) | Everything below. |
| `resberry.db` | protected by the directory | Server credentials (inside the profile JSON), subscription URLs, the WiFi passphrase. |
| `sing-box.json`, `xray.json` | 0600 | Server credentials and the Clash API secret, in rendered form. |
| `panel.key` / `panel.crt` | 0600 / 0644 | The self-signed panel certificate, when `panel_tls` is on. |
| `/etc/hostapd/hostapd.conf` | 0600 | The WiFi passphrase. |

The admin password is stored only as an argon2id hash (64 MiB, 3 passes, 2
threads). The API never returns server credentials: profiles are stripped of
UUIDs, passwords, Reality keys, certificate pins and the original share link
before they leave the device, because by default the panel is served over
plain HTTP on the LAN.

The `resberryd` systemd unit runs as root, since it manages routes, nftables,
a TUN device and two child processes, and is confined with
`ProtectSystem=strict`; its writable paths are `/etc/resberry`,
`/etc/hostapd` and the data directory.

## HTTP API

Everything is under `/api/v1`. Any other path serves the embedded panel,
with unknown paths falling back to `index.html` for client-side routing.
Request and response bodies are JSON. Request bodies are limited to 64 KiB,
and unknown fields are rejected. Errors have the shape
`{"code": "...", "message": "...", "detail": "..."}`.

### Authentication and request checks

- **Session cookie.** `POST /auth/login` verifies the password and sets the
  cookie `resberry_session`: an HS256 token valid for 24 hours, `HttpOnly`,
  `SameSite=Strict`, and `Secure` when the panel uses TLS. The cookie uses
  `Max-Age` rather than an absolute expiry because a Pi has no battery-backed
  clock and may boot with the wrong time.
- **Session epoch.** Every token carries the config's `session_epoch` and is
  accepted only while it equals the current one and names the current admin
  user. Logout, a password change and `reset-password` bump the epoch, which
  revokes every outstanding token at once. There is one admin, so signing out
  means signing out everywhere. A password change issues a fresh cookie to
  the browser that made it.
- **CSRF.** Mutating requests (`POST`, `PUT`, `DELETE`, `PATCH`) must carry
  the header `X-Requested-With: ResberryVPN`. A cross-site page cannot set a
  custom header without a CORS preflight, which the server never approves.
  Together with the `SameSite=Strict` cookie that makes two independent
  barriers.
- **WebSockets** are authenticated by the same cookie and accepted only when
  the `Origin` header's host equals the request's `Host`. Browsers send
  cookies on cross-site WebSocket handshakes, so the origin check is what
  keeps them same-origin.
- **Host allow-list.** A request is refused with status 421 unless its `Host`
  is an IP address, `localhost`, the device's hostname (bare or with the
  suffixes `.local`, `.lan`, `.home`, `.home.arpa`, `.internal`), or a name
  listed in `panel_hosts`. This stops a web page from rebinding its own
  hostname to the gateway's address and scripting the panel from the admin's
  browser as if it were same-origin.
- **Login rate limiting.** Five attempts per client address per five minutes,
  plus a shared budget of fifty across all addresses so that rotating
  addresses does not help. An attempt is counted when it starts, not when it
  fails, so parallel requests cannot all slip past the check. At most two
  password verifications run at once, since each allocates 64 MiB; the rest
  are shed with status 429. Forwarding headers are ignored when determining
  the client address. A failed login takes the same time whichever part was
  wrong. The password-change endpoint uses the same limits.
- **Response headers.** Every response carries a same-origin Content Security
  Policy, `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`,
  `Referrer-Policy: no-referrer`, and HSTS when TLS is on. API responses are
  `Cache-Control: no-store`.

### Endpoints

All endpoints except `healthz`, `auth/login` and `auth/logout` require a
session.

| Method and path | Purpose |
|---|---|
| **Health and session** | |
| `GET /healthz` | Liveness: `{"status":"ok"}`. Public. |
| `POST /auth/login` | Body `{username, password}`; sets the session cookie. Public. |
| `POST /auth/logout` | Clears the cookie; with a valid session also revokes all sessions. |
| `GET /auth/me` | Returns `{username}`. |
| `PUT /auth/password` | Body `{current, new}`; changes the password and signs out other sessions. |
| **System** | |
| `GET /system/summary` | Hostname, versions, driver, panel port, interfaces, client subnet, management LAN. |
| `GET /system/metrics` | The current live frame: metrics, connection state, active route, client count. |
| `GET /system/metrics/history?hours=N` | Per-minute records for the last N hours (default 24, maximum 48). |
| `POST /system/reboot` | Answers 202, then reboots the device. |
| `POST /system/shutdown` | Answers 202, then powers the device off. |
| **Subscriptions** | |
| `GET /subs` | List subscriptions with server counts and usage figures (the URL itself is not returned, only its host). |
| `POST /subs` | Body `{name, url, fetch_via_tunnel}`; adds and imports a subscription. |
| `PUT /subs/{id}` | Body `{name?, fetch_via_tunnel?}`. |
| `DELETE /subs/{id}` | Removes the subscription and its servers; refused (409) while one is in use. |
| `POST /subs/{id}/refresh` | Re-fetches; returns `{total, imported, removed, errors, status}`. |
| **Servers** | |
| `GET /servers` | List servers without credentials, with the resolved engine and health results. |
| `POST /servers` | Body `{link}`; adds one share link. |
| `PUT /servers/{id}` | Body `{name?, enabled?, engine?}`; refused (409) when disabling a server in use. |
| `DELETE /servers/{id}` | Refused (409) while the server is in use. |
| `POST /servers/{id}/test` | Tests one server; returns `{server_id, tcp_ms, delay_ms, ok}`. |
| `POST /servers/test-all` | Starts the test-all job; answers 202 with `{job_id, count, already_running}`. |
| `GET /jobs/active` | Jobs currently running, for a panel that was just opened. |
| **Connection** | |
| `GET /connection` | Engine status and, when a server or chain is selected, its display info. |
| `POST /connection/select` | Body `{target}`: `direct`, `auto`, `chain`, a server ID or `srv-<id>`. |
| `POST /connection/restart` | Restarts the engines on the current config. |
| `POST /connection/stop` | Stops the engines. |
| `POST /connection/start` | Starts the engines on the current config. |
| **Double VPN** | |
| `GET /chain` | Returns `{entry_id, exit_id, active, valid}`. |
| `PUT /chain` | Body `{entry_id, exit_id, active}`; saves the chain and selects or deselects it. |
| `POST /chain/test` | Measures latency through both hops; returns `{delay_ms}`. |
| **WiFi** | |
| `GET /wifi` | Returns `{config, capabilities}` (allowed bands, channels and widths). |
| `PUT /wifi` | Body: the WiFi config; applied to hostapd, with the previous config restored if hostapd rejects it. |
| `GET /wifi/clients` | Associated stations merged with their DHCP leases. |
| **DNS** | |
| `GET /dns` | The DNS profile. |
| `PUT /dns` | Body: `{upstream, mode, through_tunnel, bootstrap, ipv4_only, rules}`; validated, applied, rolled back on failure. |
| **Speed test** | |
| `POST /speedtest` | Body `{mode}`: `direct` or `tunnel`; answers 202 with `{job_id, mode}`, or 409 if one is running. |
| `GET /speedtest/history` | The last 100 results. |
| **Logs and settings** | |
| `GET /logs/core?engine=E&lines=N` | Recent engine log lines (`sing-box` or `xray`; default 200, maximum 2000). |
| `GET /events?limit=N&offset=M` | The audit log. |
| `GET /settings` | `{kill_switch, sub_refresh_hours, health_interval_m, tun_mtu, mgmt_lan, speedtest_region}`, all strings. |
| `PUT /settings` | Any subset of those keys; validated as a whole, applied, restored on failure. |
| **WebSockets** | |
| `GET /ws/metrics` | A live frame about once per second. |
| `GET /ws/logs` | Engine log lines as they are produced. |
| `GET /ws/jobs` | Job progress events. |

WebSocket messages have the shape `{"channel": "...", "data": ...}`. The
server only sends; a slow client drops messages rather than blocking the
sender. Each channel accepts at most 48 concurrent sockets.

Handlers that change engine state follow one pattern: store the new value,
call `applyFromStore`, and on failure restore the previous value and apply
again, so a change that the engines reject is never left behind to break the
next apply or the next boot.

## Background work

### Workers

All workers run under the daemon's long-lived context and stop on shutdown.
Engine lifecycle operations use that context too, never a request's: a child
process started under an HTTP request's context would be killed when the
request completes.

| Worker | Schedule | What it does |
|---|---|---|
| Health loop | First run 30 seconds after start, then every `health_interval_m` minutes (default 10, range 1 to 1440) | Tests each enabled server and stores the result. SOCKS5 servers are skipped so that background probes do not spend a metered proxy's traffic. |
| Subscription refresh | Checked hourly | Re-fetches subscriptions older than `sub_refresh_hours` (default 12; 0 disables). A failed fetch does not advance the timestamp, so it is retried on the next check. |
| Housekeeping | Hourly | Prunes the audit log to 5000 events. |
| Route reconciler | Every 5 seconds | Re-asserts the firewall and the tunnel routing; see [The reconciler](#the-reconciler). |
| Metrics sampler | Every second | Publishes a live snapshot; at each minute boundary stores one record and prunes records older than 48 hours. |

A server test consists of two probes: a TCP connect to the server (skipped
for the QUIC protocols, which do not listen on TCP), and, for an enabled
server, a real HTTP request through its outbound using the Clash API's delay
test. "OK" means the proxy actually carried a request when that could be
tested.

### Jobs

Two operations run longer than a request should: testing all servers and the
speed test. Each is a **job**.

- The starting request returns status 202 with a `job_id` immediately.
- Progress events `{job_id, kind, step, pct, done, result, error}` are
  published on the `/ws/jobs` channel.
- `GET /jobs/active` reports running jobs, so a panel opened in the middle of
  one can show it.
- Jobs are **single-flight per kind**. A second speed test would share the
  line with the first and halve both results, so it is refused with 409. A
  second test-all would only multiply probe traffic, so the request returns
  the running job's ID with `already_running: true`.
- Test-all probes eight servers concurrently. The speed test has a 60 second
  limit. The job slot is released even if the work panics.

A direct speed test uses the gateway's own path, which is not tunnelled. A
tunnel speed test goes through sing-box's `test-in` inbound and therefore
through the selected route; it requires the state `connected`.
