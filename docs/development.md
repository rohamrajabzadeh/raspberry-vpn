# Development

How to build, run and test Resberry VPN. For how the system is put together
see [architecture.md](architecture.md).

## Prerequisites

| Tool | Version | Needed for |
|---|---|---|
| Go | 1.25.5 or newer (the version in `go.mod`) | Everything. |
| Node.js and npm | 20 or newer (CI uses 22) | Changing the panel. Not needed to build the Go binary. |
| `make`, `git`, `curl`, `unzip`, `tar` | any recent | The Makefile targets and `tools/fetch-engines.sh`. |

Development works on macOS and Linux. No Raspberry Pi is needed for most
work: the daemon runs against a mock device, and only the networking layer
(`internal/netmgr`, `internal/system/linux.go`, `install.sh`) has to be
verified on real hardware.

## Repository layout

```
cmd/resberryd/      the binary: daemon and CLI subcommands
internal/           Go packages (see architecture.md)
internal/api/dist/  the built panel, committed and embedded into the binary
web/                the panel source (React, TypeScript, Vite, Tailwind)
tools/              development helpers
install.sh          the installer and upgrader for devices
docs/               this documentation
.github/workflows/  CI and release automation
```

## Running locally

```
make dev
```

This builds the binary and runs it in mock mode:

```
RESBERRY_MOCK=1 ./bin/resberryd serve --config /nonexistent
```

`RESBERRY_MOCK=1` selects the mock system driver and the mock engine
controller, so nothing on the machine is changed: no firewall rules, no
routes, no child processes. The mock is also selected automatically on any OS
other than Linux. Because the config path does not exist, the daemon
synthesizes a development config (`config.Dev`):

- The panel listens on `http://127.0.0.1:4000`. The development fallback
  never binds to other addresses, because its credentials are throwaway.
- State is kept in `./.dev/` (ignored by git). Delete the directory to start
  from scratch.
- The username is `admin`. The password is the constant `devPassword` in
  `cmd/resberryd/serve.go`; the daemon prints both in its startup log line
  (`dev mode: state in ..., sign in with ...`), so read it from there.
- The session signing key is regenerated on every start, so you are signed
  out whenever the daemon restarts.

The mock controller accepts every engine operation, which makes the whole API
and panel usable without sing-box or Xray.

Setting `RESBERRY_MOCK=1` on a Linux machine that has a real config file also
selects the mock driver. The daemon logs a warning in that case, since no
firewall, routing or kill switch is applied.

## Working on the panel

```
make web-install    # once: npm ci in web/
make dev            # terminal 1: the backend on 127.0.0.1:4000
make web-dev        # terminal 2: Vite with hot reload on http://localhost:5173
```

Open `http://localhost:5173`. The Vite dev server proxies `/api`, including
WebSockets, to `http://localhost:4000` (see `web/vite.config.ts`). The backend
accepts only same-origin WebSockets, so the proxy rewrites the `Origin` header
of WebSocket handshakes to the backend's own origin.

### The committed panel build

`web/vite.config.ts` writes the production build to `internal/api/dist`, and
`internal/api/spa.go` embeds that directory into the binary with `go:embed`.
The build output **is committed**. This is deliberate: `go build`, `go test`
and `go install` work on a fresh clone without Node, and a Go-only
contributor never has to touch the frontend toolchain.

The consequence for panel changes:

- `make web-build` (also run by `make build`) rebuilds the panel when
  `web/node_modules` exists. Without it, the target prints a notice and keeps
  the committed build.
- Vite emits content-hashed asset names, so a rebuild replaces files under
  `internal/api/dist/assets`. Commit the regenerated `internal/api/dist`
  together with the source change that produced it.

### Frontend layout

```
web/src/
  main.tsx, App.tsx   entry point and routes
  index.css           Tailwind layers, the bundled font, and the color tokens
  ui/                 the UI kit
    kit.tsx             Card, Button, Badge, Input, Select, Switch, Table, ...
    overlay.tsx         Dialog, confirmation and toast providers
    charts.tsx          bar chart, stacked bar, sparkline
  pages/              one file per route: Dashboard, Servers, Chain, Network,
                      DNS, Speedtest, Logs, Settings, Login
  components/         larger pieces shared by pages (AppShell, server list,
                      server dialogs, subscriptions)
  lib/                non-visual code: api.ts (typed API client), auth.tsx,
                      ws.ts (WebSocket hook), theme.ts, types.ts, format.ts,
                      status.ts, events.ts, cn.ts
  store/              zustand stores for live data: live.ts (metrics frames),
                      jobs.ts (job progress)
web/public/theme.js   applies the stored theme before first paint
```

Server state is fetched with `@tanstack/react-query`; live data arrives over
the three WebSocket channels and is kept in the zustand stores.

### Frontend conventions

- **Semantic color tokens, both themes.** Every color is a CSS variable
  defined twice in `web/src/index.css`: once under `:root` (light) and once
  under `.dark`. `web/tailwind.config.js` exposes them as the classes `bg`,
  `panel`, `surface`, `elevated`, `border`, `fg`, `muted`, `subtle`,
  `accent`, `accent-fg`, `info`, `ok`, `warn` and `danger`. Use these
  (`bg-surface`, `text-muted`, `border-border`) and never a fixed palette
  class or a hex value, so that a component works in both themes without
  theme-specific classes. Check every change in light and dark.
- **Tones.** Status color is expressed with the `Tone` type from `ui/kit.tsx`
  (`neutral`, `accent`, `info`, `ok`, `warn`, `danger`), which the kit
  components accept as a prop.
- **Build pages from the kit.** Add a primitive to `ui/kit.tsx` rather than
  restyling raw elements inside a page.
- **No chart library.** Charts are drawn with plain elements in
  `ui/charts.tsx`. The panel ships inside one small binary, and a chart
  dependency would dominate its size.
- **Nothing loaded from other origins.** The Inter font is bundled, and the
  panel's Content Security Policy is same-origin. A gateway's clients may have
  no route to a CDN, and the policy would block the request anyway. Inline
  scripts are forbidden by the same policy, which is why the theme bootstrap
  is a separate file.
- **API calls go through `lib/api.ts`.** It adds the
  `X-Requested-With: ResberryVPN` header that the server requires on mutating
  requests, and handles the signed-out case in one place.

## Checks and tests

```
make check
```

This is the local gate. It runs:

1. `gofmt -l cmd internal` (fails if any file needs formatting),
2. `go vet ./...`,
3. `go test ./...`,
4. `npx tsc --noEmit -p .` in `web/` (requires `make web-install`).

CI (`.github/workflows/ci.yml`) runs the same steps on every pull request and
on pushes to `main`, with three differences: tests run with the race detector
(`go test -race ./...`), the panel is built as well as type-checked, and the
shell scripts are checked with `bash -n` and
`shellcheck -S warning install.sh tools/fetch-engines.sh`. Running
`shellcheck` locally before changing either script saves a round trip.

The unit tests run everywhere. Code that would touch the host is tested
through the mock driver and by asserting on rendered text (the nftables rule
set, hostapd config, engine configs).

### Integration tests with the real engines

Rendered configs are only known to be valid once the real engines accept
them. Two targets cover that:

```
make tools              # fetch the pinned sing-box and Xray for this machine into .tools/
make test-integration   # run the tests tagged "integration" against them
```

`make test-integration` runs:

```
RESBERRY_TOOLS=<repo>/.tools go test -tags=integration ./internal/core/ -run Integration -v
```

These tests pass rendered configs for every supported protocol to
`sing-box check` and `xray run -test`, and one of them starts sing-box and
waits for its Clash API, which catches errors that `check` accepts but that
fail at start time. They need no root: the TUN and DNS inbounds are removed
from the config before sing-box is started.

CI does not run the integration tests. Run them locally after any change to
`internal/core/render_*.go`, to `internal/subs` validation, or to the pinned
engine versions.

`tools/fetch-engines.sh` is a development helper only. It downloads the
engines for the machine it runs on (macOS or Linux, arm64 or amd64) and
checks the Xray archive against the digest published next to it. Devices get
their engines from `install.sh`, which verifies pinned checksums.

## Building

```
make build          # bin/resberryd for this machine
make build-linux    # bin/resberryd-linux-arm64 and bin/resberryd-linux-amd64
make release        # dist/: both Linux binaries plus SHA256SUMS
```

All builds use `-trimpath` and set four version strings with `-ldflags`:
the daemon version (`git describe`, or `VERSION=...`), the commit, and the two
pinned engine versions. The Linux builds set `CGO_ENABLED=0`; the SQLite
driver is pure Go, so the binaries are static and cross-compile from any
host.

`resberryd version` prints what a binary was built with.

## Cutting a release

A release is cut by pushing a tag that starts with `v`:

```
git tag v1.2.3
git push origin v1.2.3
```

`.github/workflows/release.yml` then builds the panel, runs the tests, runs
`make release VERSION=<tag>`, and creates the GitHub release (or updates it
if it already exists) with exactly three files:

```
resberryd-linux-arm64
resberryd-linux-amd64
SHA256SUMS
```

These are exactly what `install.sh` downloads. The installer fetches
`resberryd-linux-<arch>` and `SHA256SUMS` from the latest release, or from the
release named by `--version`, and refuses to install a binary whose checksum
does not match. The asset names are therefore an interface between the
workflow and the installer; change them in both places or not at all.

The engines are not part of a release. `install.sh` downloads sing-box and
Xray from their own projects' releases and verifies them against SHA-256
values pinned in the script.

Before tagging:

- `make check` and `make test-integration` pass.
- `internal/api/dist` is up to date with `web/src`.
- If networking, the installer or the engine versions changed, the build has
  been through an on-device test (next section).

## Trying a local build on a device

`install.sh` can install from a directory instead of downloading:

```
sudo ./install.sh --local-dir <dir>
```

The directory must contain three files with exactly these names:
`resberryd`, `sing-box` and `xray`, all built for the device's architecture.
One way to prepare it for a 64-bit Raspberry Pi:

```
# on the development machine
make build-linux
ssh <user>@<device> mkdir -p build
scp bin/resberryd-linux-arm64 <user>@<device>:build/resberryd
scp install.sh tools/fetch-engines.sh <user>@<device>:

# on the device
./fetch-engines.sh 1.12.9 24.12.31 build    # the versions pinned in the Makefile
sudo ./install.sh --local-dir build
```

`fetch-engines.sh` fetches for the machine it runs on, so running it on the
device yields the right Linux binaries. With `--local-dir` the installer does
not verify checksums: the files are taken as given.

Running the installer on a device that already has Resberry VPN is an
upgrade: the config, servers and password are kept, the binaries and system
files are replaced, and the services are restarted. `sudo resberry-uninstall`
removes the installation and restores what the installer changed.

An on-device pass should cover at least:

- A phone joins the WiFi, gets an address, resolves names and loads
  websites through a selected server.
- A large download completes (the MSS clamp).
- Stopping the engines from the panel cuts client internet with the kill
  switch on, and falls back to the uplink with it off.
- A reboot comes back with the access point up and the tunnel connected.
- `nft -c -f` accepts the rule set the daemon renders. The clamp rule cannot
  be syntax-checked on a development machine.
- The checks in the "Collecting diagnostics" section of
  [troubleshooting.md](troubleshooting.md) look right.

## Bumping the engine versions

The engine versions are pinned, never "latest": config schemas change between
releases, and a rendered config accepted by one version can be rejected by
the next. A bump touches two files that must agree.

1. **`Makefile`**: `SINGBOX_VER` and `XRAY_VER`. These feed `make tools`, the
   integration tests and the version strings compiled into the binary.
2. **`install.sh`**: `SINGBOX_VERSION` and `XRAY_VERSION`, plus the four
   checksums `SINGBOX_SHA256_arm64`, `SINGBOX_SHA256_amd64`,
   `XRAY_SHA256_arm64` and `XRAY_SHA256_amd64`. They are the SHA-256 of the
   release archives the installer downloads:

```
sing-box-<version>-linux-arm64.tar.gz
sing-box-<version>-linux-amd64.tar.gz
Xray-linux-arm64-v8a.zip
Xray-linux-64.zip
```

   Compute them from the upstream release assets, and compare with the
   digests the upstream projects publish where available:

```
sha256sum sing-box-<version>-linux-arm64.tar.gz
```

Then:

3. Run `make tools` and `make test-integration`. A schema change shows up
   here as a rejected config.
4. Review `internal/subs/validate.go`. The sets of values it accepts
   (ciphers, flows, transports) are the ones the pinned versions accept, and
   a link carrying a value the engine rejects would fail the whole config.
5. Read the upstream release notes for deprecations. The renderers contain
   comments about fields that later sing-box versions remove.
6. **Run an on-device test pass.** Some failures appear only when an engine
   actually starts with a TUN device on real hardware; `check` and the
   integration tests cannot see them. Do not ship an engine bump that has not
   run on a device.

Because the versions are also compiled into `resberryd` and enforced by the
installer's checksums, a bump takes effect for users only through a new
release.
