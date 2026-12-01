# Security

## Reporting a vulnerability

Please report security problems privately through GitHub's
[private vulnerability reporting](https://github.com/rohamrajabzadeh/raspberry-vpn/security/advisories/new)
rather than a public issue. Include the version (`resberryd version`), what you
did, and what happened. You will get an answer as soon as the report has been
looked at; there is no fixed response time for this volunteer project.

## What the gateway protects against

Resberry VPN is built for a home or small-office network. Its design assumes
three kinds of attacker:

- **Someone on the same network as the panel**, including a device that has
  joined the gateway's own WiFi. They can reach the panel's login page.
- **A web page open in the administrator's browser** that tries to drive the
  panel behind their back.
- **A hostile subscription server**, which controls the text the gateway
  imports as servers.

Root on the device and physical access are out of scope: whoever has those
owns the gateway.

## How it defends itself

| Area | Measure |
| --- | --- |
| Login | argon2id password hash; five attempts per address and fifty in total per five minutes; attempts are counted before the hash is computed; at most two hashes run at once |
| Sessions | HttpOnly, SameSite=Strict cookie (Secure when the panel uses HTTPS); signing out or changing the password revokes every issued session |
| Cross-site requests | every changing request needs a custom header that a foreign page cannot send; WebSockets are same-origin only; requests whose `Host` is not the device's address or name are refused (DNS rebinding) |
| Data in responses | server credentials, share links and subscription URLs never leave the device through the API |
| Input | WiFi settings are validated before they reach `hostapd.conf`; settings and DNS rules are validated before they are stored; a change the engines reject is rolled back |
| Subscriptions | only `http`/`https`; redirects are limited and may not lead to loopback or private addresses; size, line and server counts are capped |
| Kill switch | client traffic can only be forwarded into the tunnel; with the tunnel down it is dropped, and a boot-time rule set covers the window before the daemon starts |
| Files | `/etc/resberry/config.yaml`, the database and `hostapd.conf` are readable by root only |
| Downloads | the installer verifies the SHA-256 of every binary before installing it |

## Things to know

- **The panel is plain HTTP by default.** On a network you do not fully trust,
  install with `--tls`: the panel then uses a self-signed certificate and the
  session cookie is marked Secure. Anyone who can sniff a plain-HTTP session
  can copy its cookie until you sign out.
- **The WiFi password is the perimeter.** Anyone who can join the access point
  can reach the panel's login page. Use a long passphrase.
- **Servers with a certificate pin (`pcs=`) are not verified by TLS.** These
  are domain-fronted servers that present a decoy hostname. The engines in use
  cannot verify them by pin alone, so the gateway connects without hostname
  verification. The proxy protocol inside still authenticates with its own
  credentials. See `docs/troubleshooting.md` for the full story.
- **The daemon runs as root.** It manages routes, nftables, a TUN device and
  two child processes. The systemd unit restricts the file system
  (`ProtectSystem=strict`) and privilege escalation, but a bug in the daemon is
  still a bug in a root process.
- **Engine versions are pinned.** sing-box and Xray are installed at the
  versions the project is tested with, not the newest. Watch this repository's
  releases for updates.
