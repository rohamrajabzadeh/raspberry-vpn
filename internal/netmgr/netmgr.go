// Package netmgr owns the gateway's kernel networking: IP forwarding, the
// policy route that sends WiFi-client traffic into the tunnel, and the
// nftables forward/kill-switch chain. The design was validated on real Pi 4
// hardware: auto_route is OFF in sing-box,
// so the Pi's own traffic stays direct and only forwarded client traffic
// (the client CIDR) is policy-routed into tun0. sing-box NATs tun0 itself.
package netmgr

import (
	"errors"
	"fmt"
	"log"
	"net"
	"regexp"
	"strings"
	"sync"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/system"
)

// Defaults matching the rest of the system. These are the only
// places the conventional names appear: everything below works from Config.
const (
	DefaultClientCIDR = "192.168.50.0/24"
	DefaultAP         = "wlan0"
	DefaultWAN        = "eth0"
	DefaultTun        = "tun0"
	DefaultTunMTU     = 1400
	// MinTunMTU and MaxTunMTU bound the accepted tunnel MTU (1280 is the
	// IPv6 minimum; 1500 is Ethernet).
	MinTunMTU = 1280
	MaxTunMTU = 1500
	// TunTable is the policy routing table holding `default dev tun0`.
	TunTable = 100
	// NftFamily and NftTable name the one nftables table this package owns.
	NftFamily = "inet"
	NftTable  = "resberry"
)

// Config describes the gateway topology + kill-switch behavior.
type Config struct {
	ClientCIDR string // WiFi client subnet, e.g. 192.168.50.0/24 (IPv4, /16 to /29)
	APIface    string // access-point interface (default wlan0)
	WANIface   string // uplink interface (default eth0)
	TunIface   string // sing-box TUN interface (default tun0)
	TunMTU     int    // tunnel MTU (for MSS clamping), 1280..1500; defaults to 1400
	KillSwitch bool   // true = block client internet when tunnel is down
}

var ifaceRE = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,15}$`)

// withDefaults fills empty fields with the documented defaults.
func (c Config) withDefaults() Config {
	if c.ClientCIDR == "" {
		c.ClientCIDR = DefaultClientCIDR
	}
	if c.APIface == "" {
		c.APIface = DefaultAP
	}
	if c.WANIface == "" {
		c.WANIface = DefaultWAN
	}
	if c.TunIface == "" {
		c.TunIface = DefaultTun
	}
	if c.TunMTU == 0 {
		c.TunMTU = DefaultTunMTU
	}
	return c
}

// normalizeCIDR validates a client subnet and returns it in network form
// ("192.168.50.1/24" -> "192.168.50.0/24"). Only IPv4 between /16 and /29 is
// accepted: wider is not a home WiFi subnet, narrower leaves no room for the
// AP address plus clients.
func normalizeCIDR(s string) (string, error) {
	ip, n, err := net.ParseCIDR(s)
	if err != nil {
		return "", fmt.Errorf("client CIDR %q: %v", s, err)
	}
	if ip.To4() == nil {
		return "", fmt.Errorf("client CIDR %q: must be IPv4", s)
	}
	if ones, _ := n.Mask.Size(); ones < 16 || ones > 29 {
		return "", fmt.Errorf("client CIDR %q: prefix must be between /16 and /29", s)
	}
	return n.String(), nil
}

func validIface(s string) bool { return ifaceRE.MatchString(s) }

func validMTU(mtu int) error {
	if mtu < MinTunMTU || mtu > MaxTunMTU {
		return fmt.Errorf("tunnel MTU %d: must be between %d and %d", mtu, MinTunMTU, MaxTunMTU)
	}
	return nil
}

// Validate fills defaults for empty fields and checks the rest. It returns
// the normalized config (client CIDR in network form). Every string that ends
// up in the nftables ruleset or on an `ip` command line passes through here,
// so nothing can be injected through an interface name or the CIDR.
func (c Config) Validate() (Config, error) {
	c = c.withDefaults()
	cidr, err := normalizeCIDR(c.ClientCIDR)
	if err != nil {
		return c, err
	}
	c.ClientCIDR = cidr
	for _, f := range []struct{ what, name string }{
		{"AP", c.APIface}, {"WAN", c.WANIface}, {"tunnel", c.TunIface},
	} {
		if !validIface(f.name) {
			return c, fmt.Errorf("%s interface name %q is invalid", f.what, f.name)
		}
	}
	if c.APIface == c.WANIface || c.APIface == c.TunIface || c.WANIface == c.TunIface {
		return c, fmt.Errorf("AP (%s), WAN (%s) and tunnel (%s) interfaces must be distinct",
			c.APIface, c.WANIface, c.TunIface)
	}
	if err := validMTU(c.TunMTU); err != nil {
		return c, err
	}
	return c, nil
}

// Manager applies and maintains the gateway networking via the driver. It is
// safe for concurrent use: HTTP handlers, the reconciler and startup all call
// into it, and mu serializes every config change and every apply.
type Manager struct {
	drv system.SystemDriver

	mu  sync.Mutex
	cfg Config
	// fwDirty is set when the firewall on the host may not match cfg (an
	// apply failed); EnsureFirewall retries until it does.
	fwDirty bool
}

// NewChecked builds a Manager, rejecting an invalid topology. Empty fields
// take the documented defaults.
func NewChecked(drv system.SystemDriver, cfg Config) (*Manager, error) {
	if drv == nil {
		return nil, errors.New("netmgr: nil driver")
	}
	c, err := cfg.Validate()
	if err != nil {
		return nil, fmt.Errorf("netmgr: %w", err)
	}
	return &Manager{drv: drv, cfg: c, fwDirty: true}, nil
}

// New builds a Manager and never fails: any field that is empty OR invalid
// falls back to its documented default (a warning is logged for invalid
// ones). Use NewChecked to surface configuration errors instead.
func New(drv system.SystemDriver, cfg Config) *Manager {
	c := cfg.withDefaults()
	if cidr, err := normalizeCIDR(c.ClientCIDR); err != nil {
		log.Printf("netmgr: %v; using %s", err, DefaultClientCIDR)
		c.ClientCIDR = DefaultClientCIDR
	} else {
		c.ClientCIDR = cidr
	}
	fix := func(name *string, def, what string) {
		if !validIface(*name) {
			log.Printf("netmgr: invalid %s interface name %q; using %s", what, *name, def)
			*name = def
		}
	}
	fix(&c.APIface, DefaultAP, "AP")
	fix(&c.WANIface, DefaultWAN, "WAN")
	fix(&c.TunIface, DefaultTun, "tunnel")
	if c.APIface == c.WANIface || c.APIface == c.TunIface || c.WANIface == c.TunIface {
		log.Printf("netmgr: AP/WAN/tunnel interfaces must be distinct; using %s/%s/%s", DefaultAP, DefaultWAN, DefaultTun)
		c.APIface, c.WANIface, c.TunIface = DefaultAP, DefaultWAN, DefaultTun
	}
	if err := validMTU(c.TunMTU); err != nil {
		log.Printf("netmgr: %v; using %d", err, DefaultTunMTU)
		c.TunMTU = DefaultTunMTU
	}
	return &Manager{drv: drv, cfg: c, fwDirty: true}
}

// Config returns a copy of the effective (normalized) configuration.
func (m *Manager) Config() Config {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg
}

// applyFirewallLocked loads the ruleset for the current config. mu held.
func (m *Manager) applyFirewallLocked() error {
	if err := m.drv.ApplyNftables(renderNftables(m.cfg)); err != nil {
		m.fwDirty = true
		return err
	}
	m.fwDirty = false
	return nil
}

// syncFallbackRouteLocked keeps the `unreachable default` backstop in the
// tunnel table in step with the kill switch. mu held.
//
// Kill switch ON: the route is present, so when tun0 (and with it the
// `default dev tun0` route) disappears, client lookups end in "unreachable"
// inside table 100 instead of falling through to the main table and the WAN.
// Kill switch OFF: the route is removed, because falling through to the main
// table IS the fallback the user asked for.
func (m *Manager) syncFallbackRouteLocked() error {
	if m.cfg.KillSwitch {
		return m.drv.EnsureUnreachableDefault(TunTable)
	}
	return m.drv.RemoveUnreachableDefault(TunTable)
}

// SetKillSwitch updates the kill-switch mode and re-applies the firewall and
// the routing backstop. The new mode is remembered even when applying fails;
// EnsureFirewall / EnsureTunnelRouting (the reconciler) then retry it.
func (m *Manager) SetKillSwitch(on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cfg.KillSwitch = on
	// Turning ON: block in the firewall first, then add the route backstop.
	// Turning OFF: same order is fine, the firewall is what opens the path.
	fwErr := m.applyFirewallLocked()
	rtErr := m.syncFallbackRouteLocked()
	if fwErr != nil {
		return fwErr
	}
	return rtErr
}

// SetTunMTU changes the tunnel MTU used for the MSS clamp (1280..1500) and
// re-applies the firewall.
func (m *Manager) SetTunMTU(mtu int) error {
	if err := validMTU(mtu); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cfg.TunMTU = mtu
	return m.applyFirewallLocked()
}

// EnableForwarding turns on IPv4 forwarding and loose reverse-path filtering
// (the client→tun0 path is asymmetric; strict rp_filter would drop it).
func (m *Manager) EnableForwarding() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.drv.Sysctl("net.ipv4.ip_forward", "1"); err != nil {
		return fmt.Errorf("enable ip_forward: %w", err)
	}
	if err := m.drv.Sysctl("net.ipv4.conf.all.rp_filter", "2"); err != nil {
		return fmt.Errorf("set rp_filter: %w", err)
	}
	return nil
}

// ApplyFirewall (re)installs the nftables forward + NAT chain.
func (m *Manager) ApplyFirewall() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.applyFirewallLocked()
}

// EnsureFirewall is the reconciler's cheap check: it re-applies the ruleset
// when the `inet resberry` table is gone (someone ran `systemctl restart
// nftables` or `nft flush ruleset`, which silently removes the kill switch)
// or when an earlier apply failed. Otherwise it changes nothing.
func (m *Manager) EnsureFirewall() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.fwDirty {
		ok, err := m.drv.NftTableExists(NftFamily, NftTable)
		if err != nil {
			return fmt.Errorf("check nftables table: %w", err)
		}
		if ok {
			return nil
		}
	}
	return m.applyFirewallLocked()
}

// EnsureTunnelRouting installs the policy routing that sends client traffic
// into the tunnel. Call after sing-box (re)starts and tun0 exists; it is
// idempotent and safe to re-run. When tun0 is absent the default-route add
// fails — callers treat that as "tunnel not up yet", not fatal — but the LAN
// route, the kill-switch backstop and the policy rule are installed anyway.
//
// Table layout matters (this was a real bug): the policy rule matches by
// SOURCE `from <clientCIDR>`, which also matches the Pi's OWN replies to
// clients (the AP IP is inside the client subnet). If the table held only
// `default dev tun0`, those replies — DNS answers especially — would be
// routed into the tunnel and lost, so clients couldn't resolve anything and
// websites never loaded (while hardcoded-IP apps like Telegram still worked).
// Keeping the LAN subnet on the AP interface makes intra-LAN traffic stay
// local; only traffic to the wider internet takes the tunnel default.
//
// Order: (1) LAN route, (2) unreachable-default backstop (kill switch ON
// only, see syncFallbackRouteLocked), (3) tunnel default, (4) policy rule.
// The backstop goes in before the tunnel default so it is in place even when
// step 3 fails because tun0 does not exist yet.
func (m *Manager) EnsureTunnelRouting() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	// LAN subnet stays on the AP interface (fixes misrouted Pi→client replies).
	if err := m.drv.EnsureRoute(m.cfg.ClientCIDR, m.cfg.APIface, TunTable); err != nil {
		return err
	}
	if err := m.syncFallbackRouteLocked(); err != nil {
		return err
	}
	// Everything else → the tunnel. Fails until tun0 exists.
	tunErr := m.drv.EnsureRoute("default", m.cfg.TunIface, TunTable)
	// The rule goes in regardless: with it, table 100 always answers for the
	// client subnet (LAN route + backstop), tunnel or no tunnel.
	if err := m.drv.EnsurePolicyRoute(m.cfg.ClientCIDR, TunTable); err != nil {
		return err
	}
	return tunErr
}

// ApplyAll is the full bring-up: forwarding + firewall + routing. Routing may
// fail if tun0 isn't up yet; that error is returned but forwarding/firewall
// still applied (so the kill switch is already enforcing).
func (m *Manager) ApplyAll() error {
	if err := m.EnableForwarding(); err != nil {
		return err
	}
	if err := m.ApplyFirewall(); err != nil {
		return err
	}
	return m.EnsureTunnelRouting()
}

// mssClampRule returns the one rule body that clamps TCP MSS on SYNs going
// from iif to oif. THIS IS THE ONLY PLACE THE CLAMP SYNTAX LIVES.
//
// NOTE: this text cannot be syntax-checked on the development machine. Before
// a release, dump Manager.Nftables() and run `nft -c -f <file>` on the device.
//
// Why: WiFi clients have a 1500-byte MTU but the tunnel is smaller (TunMTU).
// A client's full-size packets do not fit tun0, and the ICMP "fragmentation
// needed" that PMTUD relies on is commonly lost over WiFi (a PMTUD
// blackhole), so small apps work while websites hang. Lowering the MSS on
// the SYN and SYN-ACK to TunMTU-40 (20 IP + 20 TCP) makes both ends pick a
// segment size that fits.
//
// Shape of the rule:
//
//	tcp flags syn                     SYN and SYN-ACK (bitmask test, as before)
//	tcp option maxseg size N+1-65535  only when the advertised MSS is too big
//	tcp option maxseg size set N      lower it to N
//
// The range match is what keeps a smaller advertised MSS untouched (an
// unconditional `set` would RAISE it), and it also skips SYNs without an MSS
// option. The inclusive range form is the long-established spelling of this
// match (`tcp option maxseg size 1-500` is the form used in the SACK-panic
// mitigations); it is equivalent to `tcp option maxseg size > N`.
func mssClampRule(iif, oif string, mss int) string {
	return fmt.Sprintf("iifname %q oifname %q tcp flags syn tcp option maxseg size %d-65535 tcp option maxseg size set %d",
		iif, oif, mss+1, mss)
}

// renderNftables builds the atomic ruleset for a validated config. It touches
// only the `inet resberry` table (add/delete/add pattern) so it never disturbs
// other firewall rules, and it deliberately installs NO input hook — SSH and
// the panel must never be firewalled off by us (anti-lockout).
//
// The forward chain is `policy accept` and every rule is scoped to the AP
// interface, so forwarding that has nothing to do with the WiFi clients
// (Docker, WireGuard, a routed LAN) is left alone. For the AP it is a closed
// list ending in two drops:
//
//	AP  -> tun   accept (after the MSS clamp)
//	tun -> AP    accept established/related only
//	AP  -> WAN   accept                           } kill switch OFF only
//	WAN -> AP    accept established/related only  }
//	from AP      drop
//	to AP        drop
//
// There is no interface-less `ct state established,related accept`: with one,
// a flow established through the tunnel kept being forwarded after tun0
// vanished, because its packets then routed via the main table to the WAN and
// still matched "established". Now a client packet is accepted only on a path
// named above, so with the kill switch ON nothing can cross AP<->WAN, new flow
// or old. The Pi's own traffic to and from clients (DHCP, DNS, the panel) is
// input/output, not forward, and is not affected.
func renderNftables(c Config) string {
	ap, wan, tun := c.APIface, c.WANIface, c.TunIface
	mss := c.TunMTU - 40
	t := NftFamily + " " + NftTable

	var b strings.Builder
	rule := func(chain, body string) { fmt.Fprintf(&b, "add rule %s %s %s\n", t, chain, body) }

	fmt.Fprintf(&b, "add table %s\ndelete table %s\nadd table %s\n", t, t, t)
	fmt.Fprintf(&b, "add chain %s forward { type filter hook forward priority 0; policy accept; }\n", t)
	rule("forward", mssClampRule(ap, tun, mss))
	rule("forward", mssClampRule(tun, ap, mss))
	rule("forward", fmt.Sprintf("iifname %q oifname %q accept", ap, tun))
	rule("forward", fmt.Sprintf("iifname %q oifname %q ct state established,related accept", tun, ap))
	if !c.KillSwitch {
		// Fallback mode: clients may use the raw WAN when the tunnel is down.
		rule("forward", fmt.Sprintf("iifname %q oifname %q accept", ap, wan))
		rule("forward", fmt.Sprintf("iifname %q oifname %q ct state established,related accept", wan, ap))
	}
	rule("forward", fmt.Sprintf("iifname %q drop", ap))
	rule("forward", fmt.Sprintf("oifname %q drop", ap))
	fmt.Fprintf(&b, "add chain %s postrouting { type nat hook postrouting priority 100; policy accept; }\n", t)
	if !c.KillSwitch {
		rule("postrouting", fmt.Sprintf("oifname %q ip saddr %s masquerade", wan, c.ClientCIDR))
	}
	return b.String()
}

// Nftables returns the current ruleset text (for diagnostics/tests).
func (m *Manager) Nftables() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return renderNftables(m.cfg)
}
