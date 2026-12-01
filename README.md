# Resberry VPN

Turn a Raspberry Pi into a WiFi access point that sends everything through a
VPN. Join its network from a phone, a TV or a console that cannot run a VPN
app itself, and the device is behind your VPN server — managed from a web
panel in your browser.

**English** · [فارسی](README.fa.md)

![Dashboard](docs/screenshots/dashboard-light.png)

## What it does

- **A VPN for devices that cannot run one.** Anything that joins the gateway's
  WiFi is tunnelled: smart TVs, consoles, e-readers, guests' phones.
- **Works with the links you already have.** Paste a subscription URL or a
  single share link: VLESS, VMess, Trojan, Shadowsocks, Hysteria2, TUIC and
  SOCKS5, over TCP, WebSocket, gRPC, HTTPUpgrade or XHTTP, with TLS or REALITY.
- **Switch servers without dropping the WiFi.** Pick a server, or let *Auto*
  follow the fastest one. Delay tests show which servers are worth using.
- **Double VPN.** Chain two servers: traffic enters through one and leaves the
  internet from another (for example a VPN server, then a SOCKS5 proxy).
- **A kill switch that is on from boot.** WiFi clients can only reach the
  internet through the tunnel. If the tunnel drops, their traffic is dropped
  with it instead of leaking through your normal connection.
- **No DNS leaks.** The gateway answers DNS itself and resolves through the
  tunnel (DNS-over-TLS or DNS-over-HTTPS), with optional per-domain rules.
- **A panel you can use from the couch.** Live traffic, connected devices,
  speed tests, WiFi settings, logs. Light and dark themes, phone-friendly.
- **Yours alone.** One binary on your own device. No account, no cloud, no
  telemetry.

## Install

You need:

- A Raspberry Pi 3B+, 4 or 5 (or any 64-bit PC with a WiFi card that supports
  access-point mode) running **Raspberry Pi OS 64-bit, Ubuntu Server or
  Debian**.
- An **Ethernet cable** to your router. The WiFi radio becomes the access
  point, so the uplink must be wired.
- A VPN subscription or server link to put in afterwards.

Then, on the device:

```bash
curl -fsSL https://raw.githubusercontent.com/rohamrajabzadeh/raspberry-vpn/main/install.sh | sudo bash
```

The installer asks for a WiFi name and a panel username (press Enter for the
defaults), generates strong passwords, and prints everything you need at the
end:

```text
 Resberry VPN is installed

  Panel            http://192.168.1.50:4000
  From the WiFi    http://192.168.50.1:4000
  Username         admin
  Password         kQ7mXw3RtnYp9CdHvLeA

  WiFi network     ResberryVPN
  WiFi password    Hc4tRnW9eKqY7mXa
```

Open the panel, add a subscription or a link on the **Servers** page, press
**Connect**, and join the WiFi.

### Options

Pass options after `bash -s --`:

```bash
curl -fsSL https://raw.githubusercontent.com/rohamrajabzadeh/raspberry-vpn/main/install.sh \
  | sudo bash -s -- --yes --ssid "Living room" --country DE --band 5 --tls
```

| Option | Meaning | Default |
| --- | --- | --- |
| `--yes` | Ask nothing; use defaults and generate passwords | ask |
| `--ssid NAME` | WiFi network name | `ResberryVPN` |
| `--country CC` | Two-letter country code for the radio (decides which channels are legal) | from the radio, else `US` |
| `--band 2.4` or `5` | WiFi band | `2.4` |
| `--channel N` | WiFi channel | `6` / `36` |
| `--admin-user NAME` | Panel username | `admin` |
| `--port N` | Panel port | `4000` |
| `--tls` | Serve the panel over HTTPS (self-signed certificate) | off |
| `--ap-interface IF` | Wireless interface to broadcast on | detected |
| `--ap-address A.B.C.D/24` | Gateway address and subnet for WiFi clients | first free of `192.168.50.1/24`, … |
| `--version TAG` | Install a specific release | latest |
| `--reconfigure` | Recreate the config of an existing installation | off |

To choose your own passwords, set them in the environment (they are never
taken from the command line, where other users could read them):

```bash
curl -fsSL https://raw.githubusercontent.com/rohamrajabzadeh/raspberry-vpn/main/install.sh \
  | sudo RESBERRY_ADMIN_PASS='a long panel password' RESBERRY_WIFI_PASS='a long wifi password' bash -s -- --yes
```

### What the installer changes

It is worth knowing what a script run as root does to your machine:

- installs the packages `hostapd`, `dnsmasq`, `nftables` and `iw`;
- downloads `resberryd` from this repository's release, and
  [sing-box](https://github.com/SagerNet/sing-box) and
  [Xray](https://github.com/XTLS/Xray-core) from their own releases, and
  **verifies the SHA-256 of each** before installing them to `/usr/local/bin`;
- takes over the WiFi interface for the access point (and tells
  NetworkManager, `wpa_supplicant` or `dhcpcd` to leave it alone);
- picks a private subnet for WiFi clients that does not collide with your
  network;
- adds the systemd units `resberryd` and `resberry-net`, a `dnsmasq` snippet
  (DHCP only) and a `hostapd` drop-in;
- records what it changed in `/var/lib/resberry/install-state`, so that
  uninstalling can put it back.

It refuses to continue, before changing anything, when the machine reaches the
internet over WiFi, when your SSH session arrives over the interface it would
take over, or when no radio supports access-point mode.

### Upgrade, reset, remove

```bash
# Upgrade: run the installer again. Settings, servers and passwords are kept.
curl -fsSL https://raw.githubusercontent.com/rohamrajabzadeh/raspberry-vpn/main/install.sh | sudo bash

# Forgot the panel password (it is read from the terminal, then restart):
sudo resberryd reset-password --password-stdin && sudo systemctl restart resberryd

# Remove, restoring what the installer changed (add --purge to delete data):
sudo resberry-uninstall
```

## A look around

| | |
| --- | --- |
| ![Servers](docs/screenshots/servers.png) **Servers** — subscriptions, delay tests, one-click connect | ![Double VPN](docs/screenshots/double-vpn.png) **Double VPN** — entry server, then exit server |
| ![Speed test](docs/screenshots/speed-test.png) **Speed test** — your raw line against the tunnel | ![WiFi](docs/screenshots/wifi.png) **WiFi** — access point settings and connected devices |
| ![DNS](docs/screenshots/dns.png) **DNS** — resolver, transport and per-domain rules | ![Settings](docs/screenshots/settings.png) **Settings** — kill switch, automation, password, device |

Dark theme and phone layout:

<p>
  <img src="docs/screenshots/dashboard-dark.png" alt="Dashboard, dark theme" width="68%">
  <img src="docs/screenshots/phone-servers.png" alt="Servers on a phone" width="22%">
</p>

## How it works

```text
  phone / TV / console
          │  WiFi
          ▼
   ┌──────────────┐   policy route    ┌─────────┐   selected route   ┌────────────┐
   │ access point │ ────────────────▶ │  tun0   │ ─────────────────▶ │ VPN server │ ──▶ internet
   │   (wlan0)    │   (clients only)  │ sing-box│   direct, or via   └────────────┘
   └──────────────┘                   └─────────┘   an Xray bridge
          ▲
          │ DHCP (dnsmasq) · DNS (sing-box, through the tunnel)
          │
   ┌──────────────┐
   │  resberryd   │  web panel :4000 · renders engine configs · supervises engines
   └──────────────┘  · firewall, routing and kill switch (nftables)
          │
     Ethernet uplink ── the gateway's own traffic (panel, SSH, updates) stays direct
```

One Go binary, `resberryd`, serves the panel and supervises two proxy engines:
**sing-box** provides the TUN device, DNS and route selection, and **Xray**
runs the servers that use the XHTTP transport, which sing-box does not
support. Only traffic from WiFi clients is routed into the tunnel; the device's
own traffic is not, so the panel and SSH stay reachable whatever the VPN does.

More detail: [architecture](docs/architecture.md) ·
[troubleshooting](docs/troubleshooting.md) ·
[development](docs/development.md).

## Security

The panel has one administrator account. Sessions are HttpOnly cookies that
are revoked on sign-out and password change; logins are rate-limited; requests
from other sites and other host names are refused; server credentials never
leave the device through the API. The full threat model and its limits are in
[SECURITY.md](SECURITY.md). Two things to decide for yourself:

- The panel is plain HTTP unless you install with `--tls`. On a network shared
  with people you do not trust, use `--tls`.
- Anyone who has the WiFi password can reach the panel's login page. Use a
  long WiFi passphrase.

## Good to know

- **Speed.** Everything is encrypted and relayed on a small computer. A Pi 4
  measured about 100 Mbit/s through a tunnel here; the Pi's built-in
  WiFi is usually the tighter limit.
- **Double VPN costs speed**, and commercial proxy providers often block
  banking and payment sites at the exit. That is their policy, not a fault of
  the chain.
- **The engines are pinned** to the versions this project is tested with
  (sing-box 1.12.9, Xray 24.12.31), not the newest.
- **IPv6 is not tunnelled.** The gateway hands out IPv4 only and drops
  forwarded IPv6, so nothing can leak around the tunnel that way.
- **Tested on** a Raspberry Pi 4 with Ubuntu Server 22.04. The installer also
  handles Raspberry Pi OS and Debian setups (NetworkManager, `dhcpcd`), and
  builds exist for amd64; those paths have had less real-world use. Reports
  are welcome.

## Development

```bash
make dev          # the whole gateway against a fake device: http://127.0.0.1:4000
make check        # gofmt, vet, tests, panel type-check
make build-linux  # bin/resberryd-linux-arm64 and -amd64
```

The panel (React, TypeScript, Tailwind) lives in `web/`; its build is
committed under `internal/api/dist` and embedded in the binary, so the Go code
builds without Node. See [docs/development.md](docs/development.md).

## License and credits

Resberry VPN is released under the [MIT License](LICENSE).

It stands on [sing-box](https://github.com/SagerNet/sing-box) (GPL-3.0) and
[Xray-core](https://github.com/XTLS/Xray-core) (MPL-2.0), which the installer
downloads from their own projects; they are not part of this repository and
keep their own licenses.

Use it in line with the laws that apply to you and the terms of your VPN
provider.
