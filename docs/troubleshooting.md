# Troubleshooting

Problems found while running the gateway on real hardware (a Raspberry Pi 4
with its built-in brcmfmac WiFi radio), each with the symptom, the cause, how
it was diagnosed and the fix. Every fix lives in the code or the installer;
this document records the reasoning, so that the same symptom can be
recognised again and the fixes are not undone by accident.

Examples use the default names: `wlan0` for the access point, `eth0` for the
uplink, `tun0` for the tunnel and `192.168.50.0/24` for the WiFi clients, with
the gateway at `192.168.50.1`. The interface names and the client subnet are
configurable, and the uplink is detected from the default route, so substitute
the values of the installation at hand. `192.168.50.23` stands for a WiFi
client, `192.168.1.0/24` for the wired network the gateway is plugged into,
and `203.0.113.x` for public addresses.

For how the pieces fit together see [architecture.md](architecture.md).

## 1. Clients connect and messaging apps work, but no website loads

**Symptom.** A phone joins the WiFi and gets an address. Apps that connect to
hard-coded IP addresses work, but no website ever loads. DNS appears to
resolve when tested from the gateway itself.

**Tell.** `iw dev wlan0 station dump` showed the client had sent about 51 MB
and received about 1 MB: a retransmission storm, in which the client keeps
sending and gets almost nothing back.

**Cause.** The policy rule that sends client traffic into the tunnel matches
by source address:

```
ip rule add from 192.168.50.0/24 lookup 100
ip route add default dev tun0 table 100      # table 100 held only this
```

The gateway's own AP address, `192.168.50.1`, is inside `192.168.50.0/24`. So
the gateway's replies to clients, in particular DNS answers from the resolver
on `192.168.50.1:53`, also matched the rule, were looked up in table 100, and
left through `tun0` into the tunnel instead of going back to the client over
`wlan0`. Clients never received DNS answers. Apps using fixed addresses kept
working because they need no DNS and their return traffic is not sourced from
`192.168.50.1`.

**Diagnosis.** A capture on the tunnel interface showed DNS responses heading
into the tunnel, addressed to the client:

```
tcpdump -i tun0 -nn host 192.168.50.23
# 192.168.50.1.53 > 192.168.50.23.60294: ... A 203.0.113.10     <- wrong interface
```

`ip route get` confirmed the routing decision:

```
ip route get 192.168.50.23 from 192.168.50.1
# -> dev tun0 table 100     (should be wlan0)
```

**Fix.** Table 100 keeps the client subnet on the AP interface and sends only
the rest to the tunnel:

```
ip route replace 192.168.50.0/24 dev wlan0 table 100   # replies to clients stay local
ip route replace default dev tun0 table 100            # everything else enters the tunnel
```

With that, `ip route get 192.168.50.23 from 192.168.50.1` answers
`dev wlan0`, DNS answers reach the client, and the sent/received ratio
returns to normal.

**Current behaviour.** `netmgr.EnsureTunnelRouting` installs the routes, and
the reconciler re-asserts them every five seconds, so they survive `tun0`
being recreated. Two things were added later:

- While the kill switch is on, table 100 also holds
  `unreachable default metric 4294967295`. When `tun0` and its default route
  disappear, the lookup ends there instead of falling through to the main
  table and the uplink.
- The policy rule is added only when it is absent, at priority 100. An
  earlier version deleted and re-added it on every pass, which opened a short
  window in which client packets used the main table.

Section 7 explains why this bug was hard to reproduce.

## 2. Sites half-load or stall on large transfers

**Symptom.** Small requests work; large TLS or HTTP responses stall. This
overlaps with the symptom of section 1 but is a separate problem, visible
once section 1 is fixed.

**Cause.** WiFi clients have a 1500-byte MTU and `tun0` has 1400. A client's
full-size packet does not fit the tunnel, and the ICMP "fragmentation needed"
message that path-MTU discovery depends on is routinely lost over WiFi. This
is a path-MTU blackhole: oversized packets vanish silently and nothing tells
the client to send smaller ones.

**Diagnosis.** `ping -M do -s <size>` through the tunnel passed for sizes up
to 1360 and was dropped from 1400, confirming the effective MTU and that no
ICMP error came back.

**Fix.** Clamp the TCP MSS on forwarded SYN and SYN-ACK segments, so that
both ends agree on a segment size that always fits, without relying on ICMP.

**Current behaviour.** The first version clamped every forwarded SYN
unconditionally. The current rules are narrower in two ways: they apply only
between the AP interface and the tunnel, and they lower the MSS only when the
advertised value is larger than the tunnel MTU minus 40. An unconditional
`set` would raise a smaller MSS that a client or server had advertised for a
good reason.

```
iifname "wlan0" oifname "tun0" tcp flags syn tcp option maxseg size 1361-65535 tcp option maxseg size set 1360
iifname "tun0" oifname "wlan0" tcp flags syn tcp option maxseg size 1361-65535 tcp option maxseg size set 1360
```

`1360` is the default tunnel MTU of 1400 minus 40 (20 bytes IP, 20 bytes
TCP). The value follows the tunnel MTU setting. The rule text is produced by
`mssClampRule` in `internal/netmgr/netmgr.go`.

To verify, look at SYNs on the tunnel; they should carry `mss 1360` or less:

```
tcpdump -i tun0 -nn 'tcp[tcpflags] & tcp-syn != 0'
```

## 3. A WiFi client associates, then is dropped every few seconds

**Symptom.** The client connects, hostapd disassociates it about four seconds
later, and the cycle repeats. It never stays connected.

**Cause.** The Pi's brcmfmac radio enables power saving on the AP interface.
The kernel log shows `brcmf_cfg80211_set_power_mgmt: power save enabled`.
With power saving on, the access point misses client acknowledgements, and
hostapd's low-ACK detection then disconnects the client.

**Diagnosis.** `iw dev wlan0 get power_save` printed `Power save: on`, and
the hostapd log showed the associate and disassociate cycle at a fixed
interval of a few seconds.

**Fix.** Two measures, both still in place:

- A drop-in for `hostapd.service`, written by the installer as
  `/etc/systemd/system/hostapd.service.d/10-resberry.conf`, turns power
  saving off every time hostapd starts:

```
ExecStartPost=-/usr/sbin/iw dev wlan0 set power_save off
```

- The rendered `hostapd.conf` (`internal/wifi`) contains
  `disassoc_low_ack=0`, `ap_max_inactivity=3600` and
  `skip_inactivity_poll=1`, so a missed acknowledgement or a quiet client does
  not lead to a disconnect.

**Current behaviour.** The same drop-in orders hostapd after
`resberry-net.service`, which assigns the AP address and installs a boot-time
kill switch before any client can associate. The AP address is no longer
configured through systemd-networkd. The daemon also no longer restarts
hostapd every time it starts: it rewrites `hostapd.conf` and restarts hostapd
only when the rendered config differs from the file or hostapd is not
running. Restarting `resberryd`, or upgrading it, therefore does not
disconnect WiFi clients.

## 4. sing-box passes `check` but exits at start

**Symptom.** `sing-box check -c config.json` passes, yet the engine does not
come up:

```
FATAL start service: start dns/udp[bootstrap]: detour to an empty direct outbound makes no sense
```

**Cause.** sing-box 1.12 rejects a DNS server with `detour: "direct"` when it
starts. `sing-box check` validates the schema only, not start-up, so the
automated checks passed while the device was broken.

**Fix.** The bootstrap resolver has no `detour` at all. A DNS server without
one is dialed directly and does not pass through the route rules. Only an
upstream that resolves through the tunnel gets `detour: PROXY`. The
integration test `TestIntegrationSingboxStarts` now starts a real sing-box and
waits for its Clash API, which catches this whole class of start-time errors.

**Current behaviour.** The original fix also added a route rule that sent the
resolver's IP address to the `direct` outbound, to keep bootstrap lookups off
the tunnel. That rule has been removed. The engine's own lookups never needed
it, and it had a side effect: it also matched traffic arriving on the TUN
inbound, so every client connection to that address (`1.1.1.1` by default)
went around the VPN. If a client reaches the DNS resolver's address directly
while everything else is tunnelled, look for a rule of this kind.

## 5. A config accepted by one engine release is rejected by another

**Symptom.** A rendered config that one sing-box release accepts fails on
another: `unknown DNS rule action: predefined`.

**Cause.** The DNS rule action `predefined` exists from sing-box 1.12, not in
1.11. Config schemas change between minor releases.

**Fix.** The engine versions are pinned and never "latest": sing-box 1.12.9
and Xray 24.12.31. The versions are recorded in the `Makefile` and, together
with SHA-256 checksums of the release archives, in `install.sh`. The
integration tests run rendered configs through the pinned binaries. Changing
a version is a deliberate step, described in
[development.md](development.md).

## 6. The speed test reports almost no download speed

**Symptom.** The download measurement returned about 0.1 Mbps, while `curl`
on the same machine reached tens of Mbps.

**Cause.** The download endpoint, `speed.cloudflare.com/__down?bytes=N`,
answers HTTP 403 for a large `N` (100 MB was rejected; 50 MB was fine). The
code requested 300 MB, read the one-byte error body, and computed a speed
from it.

**Fix.** The download runs in 25 MB requests over a time budget, and the HTTP
status is checked. Upload is a fixed 12 MB timed POST. One warm-up sample is
discarded from the latency measurement.

## 7. Why a network-namespace test could not reproduce section 1

Throughout the investigation of section 1, a network-namespace "client" on a
test machine passed while a real phone failed. There were two reasons.

1. **The bug depends on the subnet.** It only occurs when the source address
   of the gateway's reply falls inside the subnet the policy rule matches.
   The namespace client was on `192.168.60.0/24`; the gateway replied from
   `192.168.60.1`, which the rule `from 192.168.50.0/24` never matched, so
   nothing was misrouted. Only the real client subnet, where the AP address
   is the source of the reply, reproduces it. A test on a different subnet
   tests a different routing decision.

2. **Path-MTU discovery works locally.** A namespace client is on the same
   host, so the ICMP "fragmentation needed" message is delivered at once and
   path-MTU discovery works. That hides the blackhole of section 2, which
   only appears when the ICMP message has to cross a real WiFi link.

What solved both was capturing on the live interfaces while a real client
generated traffic (`tun0` for DNS answers on the wrong interface, `wlan0` for
the sent/received ratio and MSS values), together with
`ip route get <destination> from <source>` to see the kernel's decision for
one exact pair of addresses. With source-based policy routing, reason about
the source address, not only the destination.

## 8. A domain-fronted xhttp server with a certificate pin never connects

**Symptom.** A VLESS server using the xhttp transport imported without
errors but never connected. Its share link had three properties: it connected
to a CDN edge, it advertised a decoy SNI (some other well-known public
hostname, here `decoy.example.net`), and it carried a certificate pin
(`pcs=`) with `insecure=0`.

**Cause.** Two independent problems.

1. *Order of verification.* Such a link relies on the pin, not the hostname,
   to authenticate the peer: the certificate presented for the decoy SNI does
   not list the name the link expects, so ordinary hostname verification
   always fails. Xray 24.12.31 checks the hostname before it considers the
   pin. With `allowInsecure` off, the handshake fails on the name mismatch and
   the pin is never consulted. Pin-only verification is not available in that
   version.

2. *Two certificates.* The CDN edge served two different certificates for the
   decoy SNI, one with an RSA key and one with an ECDSA key, depending on the
   handshake. A single pin matches one of them. The pin in the link was that
   of the RSA certificate, while a handshake with a browser-like fingerprint
   was usually given the ECDSA one. Emitting the pin therefore rejected a
   large share of the connection attempts even with hostname verification
   out of the way.

**Diagnosis.** Running Xray by hand with one outbound and `loglevel: debug`
showed the handshake failing on the name, not the pin:

```
tls: failed to verify certificate: x509: certificate is valid for
<the CDN's own names>, not decoy.example.net
```

With `allowInsecure` turned on and the pin still set, the error changed to
`peer cert is unrecognized: <hash>`, and that hash was not the pin from the
link. Fetching the certificate with OpenSSL and hashing it gave a third piece
of evidence: OpenSSL was consistently served a certificate whose hash *did*
equal the pin.

```
openssl s_client -connect 203.0.113.20:443 -servername decoy.example.net </dev/null 2>/dev/null \
  | openssl x509 -outform der | sha256sum
```

So the edge hands out different certificates to different handshakes, and the
pin covers only one of them. The last test settled the fix: with
`allowInsecure` on and no pin, five requests in a row succeeded.

**Fix.** A pin is treated as "skip hostname verification", and the pin itself
is not emitted. For a server with a pin, the Xray renderer sets
`allowInsecure: true` and omits the pinned-certificate setting; the sing-box
renderer sets `insecure: true` in the same case. The pin stays on the stored
profile. The comment in `xrayStream` in `internal/core/render_xray.go` gives
the reasoning.

**Trade-off.** For these servers the TLS layer no longer authenticates the
peer. The proxy protocol's own credential (the UUID) is still required, but
it is sent to whatever endpoint answers. This is the only configuration that
connects reliably with the pinned engine version; revisit it when the Xray
version is bumped.

## 9. Double VPN passes its test, but phones cannot open anything

**Symptom.** With a chain configured (an entry server, and a commercial
SOCKS5 proxy as the exit), the chain test in the panel succeeded and reported
a normal latency. Phones on the WiFi could not open any site.

**Cause.** Client DNS. With the default DNS profile, queries are resolved
through the tunnel using DNS-over-TLS, which is TCP port 853. Through the
chain, that connection leaves from the exit proxy, and the commercial SOCKS5
exit only passed web ports and refused port 853. Every client query failed,
so no name resolved and nothing loaded.

The test did not see this because it bypasses DNS. The chain test asks
sing-box to fetch a URL through the `chain` outbound; sing-box hands the
hostname to the SOCKS5 proxy, and the proxy resolves it on its side. The
gateway's DNS path through the chain was never exercised.

**Diagnosis.** Clients had addresses and could reach the gateway, so WiFi and
DHCP were fine. A query sent to the gateway's resolver timed out while the
chain was selected:

```
dig +short @192.168.50.1 example.com        # timed out
```

Then the two ports were tried through the chain by address, using sing-box's
local test inbound: port 853 on the resolver was refused by the proxy, port
443 on the same address answered.

```
curl -x socks5h://127.0.0.1:2080 https://1.1.1.1:853/   # "Can't complete SOCKS5 connection"
curl -x socks5h://127.0.0.1:2080 https://1.1.1.1/       # HTTP 301
```

A test that hands the proxy a hostname proves the proxy can resolve names,
not that the gateway can. To test what clients experience, resolve through
the gateway's own resolver.

**Fix.** DNS-over-HTTPS uses port 443, which such proxies pass. Whenever a
usable chain is configured, the profile resolves through the tunnel and its
mode is DoT, the renderer uses DoH for the upstream instead
(`renderSingboxDNS` in `internal/core/render_singbox.go`). The switch depends
on the chain being *configured*, not *selected*, because selecting the chain
is a live switch that does not re-render the config. The stored DNS profile
is not changed, and removing the chain restores DoT.

A profile set to plain UDP is not rewritten. If the exit proxy does not carry
UDP, choose DoH for the upstream on the DNS page.

## 10. After several changes, new settings stop taking effect

**Symptom.** After a number of settings changes in one session (a DNS edit,
enabling a server, an MTU change), further changes had no effect on the
running engines, although the panel showed them as applied.

**Cause.** Every apply restarts the engines. The supervisor treated every
exit of an engine process as a crash, including the exits it had just
requested, and doubled its respawn delay each time: 1, 2, 4, 8, 16 seconds.
The apply pipeline waits a limited time for the restarted engine (5 seconds
for the new process, then 10 seconds for the Clash API). After a few applies
the engine came back later than the apply was prepared to wait, the apply was
judged to have failed, and the previous config was restored. The engine was
healthy the whole time; it was simply being restarted more and more slowly.

**Diagnosis.** The stored selection and the engine disagreed: the database
said the chain was selected, the rendered config on disk was an older one, and
the engine's live selector pointed at a third route. No event had been logged
for the last change, which meant the apply had returned an error and rolled
back. Restarting the daemon made the same change apply at once, which pointed
at state accumulated in the running process rather than at a bad config.
Timing a supervised process through five restarts in a test showed the cause
directly: the process came back after 1, 2, 4, 8 and 16 seconds.

**Fix.** In `internal/core/supervisor.go`, an exit requested by `Restart` is
marked as such. The loop respawns the process at once, does not count a
crash, and resets the delay to one second. In addition, a `Restart` issued
while the supervisor is asleep in a backoff wakes it, since the caller has
usually just written the config that fixes a real crash loop. A real crash
still backs off exponentially, up to 30 seconds, and a process that stayed up
for more than a minute resets the delay.

If the symptom returns, compare the time between an apply and the next engine
start in the log with the limits above.

## Quick checks

```bash
# Is a reply to a client routed back over the AP? (should say dev wlan0)
ip route get 192.168.50.23 from 192.168.50.1

# Effective tunnel path MTU: the largest unfragmented ping that passes
ping -M do -s 1360 -c1 203.0.113.1

# Is the MSS clamped on forwarded SYNs? (expect mss 1360 or less)
tcpdump -i tun0 -nn 'tcp[tcpflags] & tcp-syn != 0'

# WiFi power saving (expect off) and the disconnect pattern
iw dev wlan0 get power_save
journalctl -u hostapd | grep -E 'assoc|disassoc'

# Client traffic ratio: for browsing, received should exceed sent
iw dev wlan0 station dump | grep -E 'rx bytes|tx bytes'

# Does the gateway's resolver answer?
dig +short @192.168.50.1 example.com
```

For the ping test, use any address that answers ICMP through the tunnel.

## Collecting diagnostics

When reporting a problem, or before changing anything, collect the
following. Remove server addresses, credentials and the WiFi passphrase from
anything that is shared.

**Service logs.** Four units are involved:

```bash
journalctl -u resberryd -u hostapd -u dnsmasq -u resberry-net --no-pager -n 200
```

| Unit | What its log shows |
|---|---|
| `resberryd` | Daemon start-up, firewall and routing state (lines starting with `net:`), access-point start (`wifi:`), apply failures (`engine:`, `api:`). |
| `hostapd` | Client association and disassociation, and rejected radio settings. |
| `dnsmasq` | DHCP leases handed to clients. |
| `resberry-net` | Assignment of the AP address and the boot-time kill switch. |

**Firewall.** The gateway's table, with the kill switch and the MSS clamp:

```bash
nft list table inet resberry
```

With the kill switch on, the forward chain must contain no rule that names
the uplink interface, and must end with the two drop rules for the AP
interface. If the table is missing, the daemon restores it within five
seconds; if it stays missing, read the `net: firewall` lines in the
`resberryd` log.

**Routing.** The policy rule and the tunnel table:

```bash
ip rule
ip route show table 100
```

Expect one rule `from 192.168.50.0/24 lookup 100` at priority 100. Table 100
should hold the client subnet on the AP interface, `default dev tun0` while
the engines run, and `unreachable default` while the kill switch is on. A
missing `default dev tun0` means `tun0` does not exist: sing-box is not
running.

**WiFi clients.** Signal, rates and byte counters per associated station:

```bash
iw dev wlan0 station dump
```

**Engine logs.** The panel's Logs page shows the live output of sing-box and
Xray, including the supervisor's own lines, and the audit log of actions
taken in the panel. Engine output is kept in memory, not in the journal, so
read it before restarting the daemon.

**Panel health.** Whether the local daemon answers:

```bash
sudo resberryd healthcheck
```

It prints `ok` and exits 0 when the panel responds. `sudo` is needed because
the command reads the config file, which only root can read.

**Versions.**

```bash
resberryd version
```
