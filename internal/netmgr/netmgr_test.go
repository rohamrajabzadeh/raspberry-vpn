package netmgr

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/system"
)

// recDriver wraps the mock driver, recording routing/firewall calls in order
// and optionally failing some of them.
type recDriver struct {
	*system.MockDriver
	mu         sync.Mutex
	calls      []string
	applies    int
	failTun    bool // EnsureRoute("default", ...) fails (tun0 absent)
	failNft    bool
	failExists bool
}

func newRec() *recDriver { return &recDriver{MockDriver: system.NewMockDriver()} }

func (d *recDriver) rec(s string) {
	d.mu.Lock()
	d.calls = append(d.calls, s)
	d.mu.Unlock()
}

func (d *recDriver) Calls() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.calls...)
}

func (d *recDriver) EnsureRoute(dst, dev string, table int) error {
	d.rec(fmt.Sprintf("route %s dev %s table %d", dst, dev, table))
	if dst == "default" && d.failTun {
		return errors.New("Cannot find device")
	}
	return d.MockDriver.EnsureRoute(dst, dev, table)
}

func (d *recDriver) EnsureUnreachableDefault(table int) error {
	d.rec(fmt.Sprintf("unreachable table %d", table))
	return d.MockDriver.EnsureUnreachableDefault(table)
}

func (d *recDriver) RemoveUnreachableDefault(table int) error {
	d.rec(fmt.Sprintf("remove-unreachable table %d", table))
	return d.MockDriver.RemoveUnreachableDefault(table)
}

func (d *recDriver) EnsurePolicyRoute(cidr string, table int) error {
	d.rec(fmt.Sprintf("rule from %s table %d", cidr, table))
	return d.MockDriver.EnsurePolicyRoute(cidr, table)
}

func (d *recDriver) ApplyNftables(rs string) error {
	d.mu.Lock()
	fail := d.failNft
	if !fail {
		d.applies++
	}
	d.mu.Unlock()
	if fail {
		return errors.New("nft: boom")
	}
	return d.MockDriver.ApplyNftables(rs)
}

func (d *recDriver) NftTableExists(family, name string) (bool, error) {
	if d.failExists {
		return false, errors.New("nft: cannot list")
	}
	return d.MockDriver.NftTableExists(family, name)
}

func (d *recDriver) Applies() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.applies
}

// forwardRules returns the bodies of the rules in the forward chain.
func forwardRules(rs string) []string {
	var out []string
	const p = "add rule inet resberry forward "
	for _, l := range strings.Split(rs, "\n") {
		if strings.HasPrefix(l, p) {
			out = append(out, strings.TrimPrefix(l, p))
		}
	}
	return out
}

func TestRenderKillSwitchOn(t *testing.T) {
	m := New(system.NewMockDriver(), Config{KillSwitch: true})
	rs := m.Nftables()

	want := []string{
		`iifname "wlan0" oifname "tun0" tcp flags syn tcp option maxseg size 1361-65535 tcp option maxseg size set 1360`,
		`iifname "tun0" oifname "wlan0" tcp flags syn tcp option maxseg size 1361-65535 tcp option maxseg size set 1360`,
		`iifname "wlan0" oifname "tun0" accept`,
		`iifname "tun0" oifname "wlan0" ct state established,related accept`,
		`iifname "wlan0" drop`,
		`oifname "wlan0" drop`,
	}
	if got := forwardRules(rs); !reflect.DeepEqual(got, want) {
		t.Errorf("forward chain (kill switch ON):\n got: %q\nwant: %q", got, want)
	}
	// Other forwarding on the host (Docker, WireGuard) must be left alone.
	mustContain(t, rs, "hook forward priority 0; policy accept;")
	if strings.Contains(rs, "policy drop") {
		t.Error("the forward chain must not be policy drop")
	}
	if strings.Contains(rs, "masquerade") {
		t.Error("kill switch ON must not masquerade to WAN")
	}
}

// With the kill switch on, no rule may be able to forward between the AP and
// the WAN, in either direction, for new or established flows.
func TestKillSwitchOnNoAPWANPath(t *testing.T) {
	for _, cfg := range []Config{
		{KillSwitch: true},
		{KillSwitch: true, APIface: "wlx0013ef000001", WANIface: "enp1s0", TunIface: "sb-tun", ClientCIDR: "10.20.0.0/22"},
	} {
		m, err := NewChecked(system.NewMockDriver(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		c := m.Config()
		rs := m.Nftables()
		if strings.Contains(rs, `"`+c.WANIface+`"`) {
			t.Errorf("kill switch ON ruleset mentions the WAN interface %s:\n%s", c.WANIface, rs)
		}
		for _, r := range forwardRules(rs) {
			if !strings.HasSuffix(r, " accept") {
				continue
			}
			// Every accept names both interfaces, and they are exactly the
			// AP/tunnel pair: nothing else can carry client traffic.
			apTun := strings.HasPrefix(r, fmt.Sprintf("iifname %q oifname %q ", c.APIface, c.TunIface))
			tunAP := strings.HasPrefix(r, fmt.Sprintf("iifname %q oifname %q ", c.TunIface, c.APIface))
			if !apTun && !tunAP {
				t.Errorf("accept rule not bound to the AP<->tunnel pair: %s", r)
			}
			if tunAP && !strings.Contains(r, "ct state established,related") {
				t.Errorf("tunnel->AP must only accept established/related: %s", r)
			}
		}
		// The chain ends by dropping everything else to or from the AP.
		rules := forwardRules(rs)
		tail := rules[len(rules)-2:]
		if tail[0] != fmt.Sprintf("iifname %q drop", c.APIface) || tail[1] != fmt.Sprintf("oifname %q drop", c.APIface) {
			t.Errorf("chain must end with the AP drops, got %q", tail)
		}
	}
}

// No accept rule may lack an interface match (the old interface-less
// `ct state established,related accept` is what leaked established flows).
func TestNoInterfacelessAccept(t *testing.T) {
	for _, ks := range []bool{true, false} {
		rs := New(system.NewMockDriver(), Config{KillSwitch: ks}).Nftables()
		for _, r := range forwardRules(rs) {
			if strings.HasSuffix(r, " accept") && !(strings.HasPrefix(r, "iifname ") && strings.Contains(r, " oifname ")) {
				t.Errorf("kill switch %v: accept without iifname+oifname: %s", ks, r)
			}
			if strings.HasPrefix(r, "ct state") {
				t.Errorf("kill switch %v: interface-less conntrack rule: %s", ks, r)
			}
		}
	}
}

func TestRenderKillSwitchOff(t *testing.T) {
	m := New(system.NewMockDriver(), Config{KillSwitch: false})
	rs := m.Nftables()

	want := []string{
		`iifname "wlan0" oifname "tun0" tcp flags syn tcp option maxseg size 1361-65535 tcp option maxseg size set 1360`,
		`iifname "tun0" oifname "wlan0" tcp flags syn tcp option maxseg size 1361-65535 tcp option maxseg size set 1360`,
		`iifname "wlan0" oifname "tun0" accept`,
		`iifname "tun0" oifname "wlan0" ct state established,related accept`,
		`iifname "wlan0" oifname "eth0" accept`,
		`iifname "eth0" oifname "wlan0" ct state established,related accept`,
		`iifname "wlan0" drop`,
		`oifname "wlan0" drop`,
	}
	if got := forwardRules(rs); !reflect.DeepEqual(got, want) {
		t.Errorf("forward chain (kill switch OFF):\n got: %q\nwant: %q", got, want)
	}
	mustContain(t, rs, `add rule inet resberry postrouting oifname "eth0" ip saddr 192.168.50.0/24 masquerade`)
}

func TestMSSClampFollowsMTUAndNeverRaises(t *testing.T) {
	m := New(system.NewMockDriver(), Config{TunMTU: 1380})
	rs := m.Nftables()
	// Only SYNs advertising more than MTU-40 are rewritten, and only on the
	// AP<->tunnel pair.
	mustContain(t, rs, `iifname "wlan0" oifname "tun0" tcp flags syn tcp option maxseg size 1341-65535 tcp option maxseg size set 1340`)
	mustContain(t, rs, `iifname "tun0" oifname "wlan0" tcp flags syn tcp option maxseg size 1341-65535 tcp option maxseg size set 1340`)
	for _, r := range forwardRules(rs) {
		if strings.Contains(r, "maxseg size set") && !strings.Contains(r, "maxseg size 1341-65535") {
			t.Errorf("unconditional MSS rewrite (would raise a smaller MSS): %s", r)
		}
	}
	if n := strings.Count(rs, "maxseg size set"); n != 2 {
		t.Errorf("want exactly 2 clamp rules, got %d", n)
	}
}

func TestSetTunMTU(t *testing.T) {
	drv := newRec()
	m := New(drv, Config{})
	for _, bad := range []int{0, 576, 1279, 1501, 9000, -1} {
		if err := m.SetTunMTU(bad); err == nil {
			t.Errorf("SetTunMTU(%d) accepted", bad)
		}
	}
	if drv.Applies() != 0 || m.Config().TunMTU != DefaultTunMTU {
		t.Error("a rejected MTU must not change or apply anything")
	}
	if err := m.SetTunMTU(1280); err != nil {
		t.Fatal(err)
	}
	if drv.Applies() != 1 {
		t.Errorf("SetTunMTU must re-apply the firewall, applies=%d", drv.Applies())
	}
	mustContain(t, drv.LastNftables(), "maxseg size 1241-65535 tcp option maxseg size set 1240")
	if err := m.SetTunMTU(1500); err != nil {
		t.Fatal(err)
	}
	mustContain(t, m.Nftables(), "maxseg size set 1460")
}

func TestNoInputHook(t *testing.T) {
	// Anti-lockout: we must never install an input hook that could firewall
	// off SSH or the panel.
	for _, ks := range []bool{true, false} {
		rs := New(system.NewMockDriver(), Config{KillSwitch: ks}).Nftables()
		if strings.Contains(rs, "hook input") || strings.Contains(rs, "hook output") || strings.Contains(rs, "hook prerouting") {
			t.Error("netmgr must only hook forward and postrouting (lockout risk)")
		}
	}
}

func TestAtomicTableReset(t *testing.T) {
	// The add/delete/add pattern makes re-apply idempotent without flushing
	// other tables.
	rs := New(system.NewMockDriver(), Config{}).Nftables()
	if !strings.HasPrefix(rs, "add table inet resberry\ndelete table inet resberry\nadd table inet resberry\n") {
		t.Errorf("ruleset must start with idempotent table reset, got:\n%s", rs)
	}
	if strings.Contains(rs, "flush ruleset") {
		t.Error("must not flush the whole ruleset (would clobber other firewalls)")
	}
}

func TestApplyAllAgainstMock(t *testing.T) {
	// The full bring-up must succeed against the mock driver (no hardware).
	m := New(system.NewMockDriver(), Config{})
	if err := m.ApplyAll(); err != nil {
		t.Fatalf("ApplyAll on mock: %v", err)
	}
	if err := m.SetKillSwitch(false); err != nil {
		t.Fatalf("SetKillSwitch: %v", err)
	}
}

func TestTunnelRoutingOrderKillSwitchOn(t *testing.T) {
	drv := newRec()
	m := New(drv, Config{KillSwitch: true})
	if err := m.EnsureTunnelRouting(); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"route 192.168.50.0/24 dev wlan0 table 100", // LAN stays on the AP (troubleshooting §1)
		"unreachable table 100",                     // backstop before the tunnel default
		"route default dev tun0 table 100",
		"rule from 192.168.50.0/24 table 100",
	}
	if got := drv.Calls(); !reflect.DeepEqual(got, want) {
		t.Errorf("call order:\n got %q\nwant %q", got, want)
	}
}

// While tun0 is absent the tunnel default fails; the LAN route, the backstop
// and the policy rule must be in place anyway, and the error is reported.
func TestTunnelRoutingWithoutTun(t *testing.T) {
	drv := newRec()
	drv.failTun = true
	m := New(drv, Config{KillSwitch: true})
	if err := m.EnsureTunnelRouting(); err == nil {
		t.Fatal("expected the tunnel-default error to be returned")
	}
	if !drv.HasRoute("192.168.50.0/24 dev wlan0 table 100") {
		t.Error("LAN route missing")
	}
	if !drv.HasRoute("unreachable default table 100") {
		t.Error("unreachable backstop missing while tun0 is absent")
	}
	calls := drv.Calls()
	if calls[len(calls)-1] != "rule from 192.168.50.0/24 table 100" {
		t.Errorf("policy rule must still be ensured, calls=%q", calls)
	}
}

// Kill switch OFF means "fall back to the raw WAN when the tunnel is down":
// the backstop would defeat that, so it is removed.
func TestFallbackRouteFollowsKillSwitch(t *testing.T) {
	drv := newRec()
	m := New(drv, Config{KillSwitch: true})
	_ = m.EnsureTunnelRouting()
	if !drv.HasRoute("unreachable default table 100") {
		t.Fatal("backstop missing with kill switch ON")
	}
	if err := m.SetKillSwitch(false); err != nil {
		t.Fatal(err)
	}
	if drv.HasRoute("unreachable default table 100") {
		t.Error("backstop must be removed when the kill switch is turned OFF")
	}
	_ = m.EnsureTunnelRouting()
	if drv.HasRoute("unreachable default table 100") {
		t.Error("reconcile must not re-add the backstop with the kill switch OFF")
	}
	if err := m.SetKillSwitch(true); err != nil {
		t.Fatal(err)
	}
	if !drv.HasRoute("unreachable default table 100") {
		t.Error("backstop must return when the kill switch is turned ON")
	}
	if strings.Contains(drv.LastNftables(), "eth0") {
		t.Error("firewall not re-applied for kill switch ON")
	}
}

func TestEnsureFirewall(t *testing.T) {
	drv := newRec()
	m := New(drv, Config{KillSwitch: true})

	// First call installs the table.
	if err := m.EnsureFirewall(); err != nil {
		t.Fatal(err)
	}
	if drv.Applies() != 1 {
		t.Fatalf("applies=%d, want 1", drv.Applies())
	}
	// Table present: nothing to do.
	for i := 0; i < 3; i++ {
		if err := m.EnsureFirewall(); err != nil {
			t.Fatal(err)
		}
	}
	if drv.Applies() != 1 {
		t.Errorf("EnsureFirewall re-applied a healthy table, applies=%d", drv.Applies())
	}
	// Someone flushed the ruleset: it comes back, kill switch included.
	drv.FlushNftables()
	if err := m.EnsureFirewall(); err != nil {
		t.Fatal(err)
	}
	if ok, _ := drv.NftTableExists("inet", "resberry"); !ok || drv.Applies() != 2 {
		t.Errorf("table not restored after flush (applies=%d)", drv.Applies())
	}
	if strings.Contains(drv.LastNftables(), "masquerade") {
		t.Error("restored ruleset lost the kill switch")
	}

	// A failed apply is retried by the next EnsureFirewall even though the
	// (old) table still exists.
	drv.failNft = true
	if err := m.SetKillSwitch(false); err == nil {
		t.Fatal("expected apply error")
	}
	drv.failNft = false
	if err := m.EnsureFirewall(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(drv.LastNftables(), "masquerade") {
		t.Error("EnsureFirewall did not retry the failed apply")
	}

	// A failing existence check is reported, not papered over.
	drv.failExists = true
	if err := m.EnsureFirewall(); err == nil {
		t.Error("expected error from NftTableExists")
	}
}

func TestNewCheckedValidation(t *testing.T) {
	drv := system.NewMockDriver()
	bad := []Config{
		{ClientCIDR: "192.168.50.0"},
		{ClientCIDR: "192.168.50.0/30"},
		{ClientCIDR: "10.0.0.0/8"},
		{ClientCIDR: "fd00::/64"},
		{ClientCIDR: "192.168.50.0/24; flush ruleset"},
		{ClientCIDR: "192.168.50.0/24\nadd rule inet resberry forward accept"},
		{APIface: "wlan0\" accept\n"},
		{APIface: "sixteen-chars-xx"},
		{WANIface: "eth0 accept"},
		{TunIface: "tun0;"},
		{TunIface: "tun/0"},
		{APIface: "wlan0", WANIface: "wlan0"},
		{TunMTU: 1200},
		{TunMTU: 1501},
	}
	for _, c := range bad {
		if _, err := NewChecked(drv, c); err == nil {
			t.Errorf("NewChecked accepted %+v", c)
		}
		// New never fails and never lets the bad value through.
		got := New(drv, c).Config()
		if _, err := got.Validate(); err != nil {
			t.Errorf("New(%+v) kept an invalid config: %v", c, err)
		}
		if rs := New(drv, c).Nftables(); strings.Contains(rs, "flush") || strings.Count(rs, "\n") > 16 {
			t.Errorf("New(%+v) rendered an injected ruleset:\n%s", c, rs)
		}
	}
	if _, err := NewChecked(nil, Config{}); err == nil {
		t.Error("nil driver accepted")
	}

	// Defaults, and normalization of a host-form CIDR.
	m, err := NewChecked(drv, Config{ClientCIDR: "10.10.5.1/16"})
	if err != nil {
		t.Fatal(err)
	}
	want := Config{ClientCIDR: "10.10.0.0/16", APIface: "wlan0", WANIface: "eth0", TunIface: "tun0", TunMTU: 1400}
	if got := m.Config(); got != want {
		t.Errorf("config = %+v, want %+v", got, want)
	}
	for _, cidr := range []string{"192.168.50.0/24", "172.16.0.0/16", "192.168.7.8/29"} {
		if _, err := NewChecked(drv, Config{ClientCIDR: cidr}); err != nil {
			t.Errorf("NewChecked rejected %s: %v", cidr, err)
		}
	}
}

// Nothing may assume the conventional names: a fully custom topology must
// not render or route through wlan0/eth0/tun0 anywhere.
func TestCustomTopology(t *testing.T) {
	drv := newRec()
	m, err := NewChecked(drv, Config{
		ClientCIDR: "10.42.0.0/24", APIface: "wlan1", WANIface: "enp1s0", TunIface: "sbtun",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.ApplyAll(); err != nil {
		t.Fatal(err)
	}
	all := m.Nftables() + strings.Join(drv.Calls(), "\n")
	for _, def := range []string{"wlan0", "eth0", "tun0", "192.168.50."} {
		if strings.Contains(all, def) {
			t.Errorf("custom topology still references default %q:\n%s", def, all)
		}
	}
	mustContain(t, m.Nftables(), `oifname "enp1s0" ip saddr 10.42.0.0/24 masquerade`)
	mustContain(t, strings.Join(drv.Calls(), "\n"), "route 10.42.0.0/24 dev wlan1 table 100")
}

// Run with -race: handlers, the reconciler and startup hit the Manager at once.
func TestConcurrentUse(t *testing.T) {
	m := New(system.NewMockDriver(), Config{})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				_ = m.SetKillSwitch((i+j)%2 == 0)
				_ = m.SetTunMTU(1300 + j)
				_ = m.EnsureFirewall()
				_ = m.EnsureTunnelRouting()
				_ = m.ApplyFirewall()
				_ = m.Nftables()
				_ = m.Config()
			}
		}(i)
	}
	wg.Wait()
}

func mustContain(t *testing.T, haystack, needle string) {
	t.Helper()
	if !strings.Contains(haystack, needle) {
		t.Errorf("expected ruleset to contain %q\n---\n%s", needle, haystack)
	}
}
