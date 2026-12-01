package system

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

func TestParsePolicyRules(t *testing.T) {
	out := "0:\tfrom all lookup local\n" +
		"100:\tfrom 192.168.50.0/24 lookup 100\n" +
		"100:\tfrom 192.168.50.0/24 lookup 100\n" +
		"32765:\tfrom 192.168.50.0/24 lookup 100\n" +
		"90:\tfrom 192.168.50.0/24 fwmark 0x1 lookup 100\n" + // someone else's
		"110:\tfrom 192.168.60.0/24 lookup 100\n" +
		"120:\tfrom 192.168.50.0/24 lookup 101\n" +
		"32766:\tfrom all lookup main\n" +
		"32767:\tfrom all lookup default\n"
	got := parsePolicyRules(out, "192.168.50.0/24", 100)
	if want := []int{100, 100, 32765}; !reflect.DeepEqual(got, want) {
		t.Errorf("parsePolicyRules = %v, want %v", got, want)
	}
	if got := parsePolicyRules("0:\tfrom all lookup local\n", "192.168.50.0/24", 100); len(got) != 0 {
		t.Errorf("absent rule reported as present: %v", got)
	}
}

func TestCanonicalCIDR(t *testing.T) {
	if got, ok := canonicalCIDR("192.168.50.7/24"); !ok || got != "192.168.50.0/24" {
		t.Errorf("canonicalCIDR = %q, %v", got, ok)
	}
	for _, bad := range []string{"", "192.168.50.0", "fd00::/64", "x/24"} {
		if _, ok := canonicalCIDR(bad); ok {
			t.Errorf("canonicalCIDR(%q) accepted", bad)
		}
	}
}

func TestParseDefaultRoute(t *testing.T) {
	cases := []struct {
		name, out, dev string
		ok             bool
	}{
		{"single", "default via 192.168.1.1 dev eth0 proto dhcp src 192.168.1.23 metric 100\n", "eth0", true},
		{"lowest metric wins",
			"default via 10.0.0.1 dev wlan1 proto dhcp metric 600\n" +
				"default via 192.168.1.1 dev enx00e04c680001 proto dhcp metric 100\n", "enx00e04c680001", true},
		{"no metric is 0", "default via 10.0.0.1 dev usb0 metric 50\ndefault via 192.168.1.1 dev eth0\n", "eth0", true},
		{"unreachable skipped", "unreachable default metric 4294967295\ndefault dev ppp0 scope link\n", "ppp0", true},
		{"none", "", "", false},
	}
	for _, c := range cases {
		dev, ok := parseDefaultRoute(c.out)
		if dev != c.dev || ok != c.ok {
			t.Errorf("%s: got %q,%v want %q,%v", c.name, dev, ok, c.dev, c.ok)
		}
	}
}

func TestParseNftTables(t *testing.T) {
	out := "table inet filter\ntable ip nat\ntable inet resberry\n"
	if !parseNftTables(out, "inet", "resberry") {
		t.Error("table inet resberry not found")
	}
	if parseNftTables(out, "ip", "resberry") || parseNftTables("table inet resberry2\n", "inet", "resberry") {
		t.Error("matched the wrong table")
	}
}

func TestParseIwDevPhy(t *testing.T) {
	out := `phy#1
	Interface wlan1
		ifindex 4
		wdev 0x100000001
		addr 00:11:22:33:44:55
		type managed
phy#0
	Unnamed/non-netdev interface
		wdev 0x2
		type P2P-device
	Interface wlan0
		ifindex 3
		type AP
`
	if phy, ok := parseIwDevPhy(out, "wlan0"); !ok || phy != "phy0" {
		t.Errorf("wlan0 -> %q,%v", phy, ok)
	}
	if phy, ok := parseIwDevPhy(out, "wlan1"); !ok || phy != "phy1" {
		t.Errorf("wlan1 -> %q,%v", phy, ok)
	}
	if _, ok := parseIwDevPhy(out, "wlan2"); ok {
		t.Error("wlan2 should not resolve")
	}
}

func TestPhySupportsAP(t *testing.T) {
	ap := `Wiphy phy0
	Supported interface modes:
		 * IBSS
		 * managed
		 * AP
		 * P2P-client
	Band 1:
`
	// A client-only dongle: AP appears only outside the modes block.
	noAP := `Wiphy phy1
	Supported interface modes:
		 * managed
		 * monitor
	software interface modes (can always be added):
		 * AP/VLAN
	valid interface combinations:
		 * #{ managed } <= 1, #{ AP } <= 1,
`
	vlanOnly := "Supported interface modes:\n\t * managed\n\t * AP/VLAN\n"
	if !phySupportsAP(ap) {
		t.Error("phy with AP mode reported as unsupported")
	}
	if phySupportsAP(noAP) {
		t.Error("client-only phy reported as AP-capable")
	}
	if phySupportsAP(vlanOnly) {
		t.Error("AP/VLAN alone must not count as AP")
	}
}

// Shape of `iw phy phy0 channels` on a Pi 4 (brcmfmac) with country US.
const iwChannelsSample = `Band 1:
	* 2412 MHz [1] 
	  Maximum TX power: 20.0 dBm
	  Channel widths: 20MHz HT40+
	* 2437 MHz [6] 
	  Maximum TX power: 20.0 dBm
	  Channel widths: 20MHz HT40- HT40+
	* 2462 MHz [11] 
	  Maximum TX power: 20.0 dBm
	  Channel widths: 20MHz HT40-
	* 2467 MHz [12] (disabled)
	* 2472 MHz [13] (disabled)
	* 2484 MHz [14] (disabled)
Band 2:
	* 5180 MHz [36] 
	  Maximum TX power: 20.0 dBm
	  Channel widths: 20MHz HT40+ VHT80
	* 5200 MHz [40] 
	  Maximum TX power: 20.0 dBm
	  Channel widths: 20MHz HT40- VHT80
	* 5260 MHz [52] 
	  Maximum TX power: 20.0 dBm
	  No IR
	  Radar detection
	  Channel widths: 20MHz HT40+ VHT80
	  DFS state: usable (for 1234 sec)
	  DFS CAC time: 60000 ms
	* 5500 MHz [100] 
	  Maximum TX power: 20.0 dBm
	  Radar detection
	  Channel widths: 20MHz HT40+ VHT80
	  DFS state: usable (for 1234 sec)
	  DFS CAC time: 60000 ms
	* 5745 MHz [149] 
	  Maximum TX power: 20.0 dBm
	  Channel widths: 20MHz HT40+ VHT80
	* 5825 MHz [165] 
	  Maximum TX power: 20.0 dBm
	  No IR
	  Channel widths: 20MHz
`

// Shape of the Frequencies sections of `iw list` / `iw phy phy0 info`.
const iwListSample = `Wiphy phy0
	max # scan SSIDs: 10
	Supported interface modes:
		 * IBSS
		 * managed
		 * AP
	Band 1:
		Capabilities: 0x1062
		Bitrates (non-HT):
			* 1.0 Mbps
			* 54.0 Mbps
		Frequencies:
			* 2412 MHz [1] (20.0 dBm)
			* 2417.0 MHz [2] (20.0 dBm)
			* 2467 MHz [12] (20.0 dBm) (no IR)
			* 2484 MHz [14] (disabled)
	Band 2:
		Capabilities: 0x1062
		Frequencies:
			* 5180 MHz [36] (20.0 dBm)
			* 5260 MHz [52] (20.0 dBm) (no IR, radar detection)
			* 5500 MHz [100] (20.0 dBm) (radar detection)
			* 5745 MHz [149] (20.0 dBm)
			* 5955 MHz [1] (disabled)
	Band 4:
		Frequencies:
			* 5975 MHz [5] (12.0 dBm)
	Supported commands:
		 * new_interface
`

func TestParseAllowedChannels(t *testing.T) {
	got := parseAllowedChannels(iwChannelsSample)
	want := map[string][]int{"2.4": {1, 6, 11}, "5": {36, 40, 149}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("iw phy channels: got %v, want %v", got, want)
	}

	got = parseAllowedChannels(iwListSample)
	want = map[string][]int{"2.4": {1, 2}, "5": {36, 149}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("iw list: got %v, want %v", got, want)
	}

	// A 2.4 GHz-only radio has no "5" key; garbage yields an empty map.
	got = parseAllowedChannels("Band 1:\n\t* 2412 MHz [1] \n\t  Maximum TX power: 20.0 dBm\n")
	if _, has5 := got["5"]; has5 || !reflect.DeepEqual(got["2.4"], []int{1}) {
		t.Errorf("2.4-only radio: got %v", got)
	}
	if got := parseAllowedChannels("command failed: No such device (-19)\n"); len(got) != 0 {
		t.Errorf("garbage parsed as channels: %v", got)
	}
}

func TestValidIfaceName(t *testing.T) {
	for _, ok := range []string{"wlan0", "eth0", "enx00e04c680001", "br-lan", "wlan0.10", "tun_vpn"} {
		if !ValidIfaceName(ok) {
			t.Errorf("%q rejected", ok)
		}
	}
	for _, bad := range []string{"", "..", ".", "wlan0/../x", "a b", "wlan0\n", "sixteen-chars-xx", "wlan0;reboot", `w"`} {
		if ValidIfaceName(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestWriteFileAtomicSetsModeAndContent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "hostapd.conf")
	// Pre-existing world-readable file: the new mode must still be exact.
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	d := NewLinuxDriver()
	if err := d.WriteFile(path, []byte("new contents"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("mode = %o, want 600", st.Mode().Perm())
	}
	if b, _ := d.ReadFile(path); string(b) != "new contents" {
		t.Errorf("content = %q", b)
	}
	// Widening works too, and no temp files are left behind.
	if err := d.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o644 {
		t.Errorf("mode = %o, want 644", st.Mode().Perm())
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("leftover files in dir: %v", entries)
	}
	// A failed write (missing directory) reports an error.
	if err := d.WriteFile(filepath.Join(dir, "missing", "f"), []byte("x"), 0o600); err == nil {
		t.Error("write into a missing directory must fail")
	}
}

func TestMockDriverNewMethods(t *testing.T) {
	var drv SystemDriver = NewMockDriver() // also asserts the interface is satisfied
	var _ SystemDriver = NewLinuxDriver()
	m := drv.(*MockDriver)

	if dev, err := drv.DefaultRouteInterface(); err != nil || dev != "eth0" {
		t.Errorf("DefaultRouteInterface = %q, %v", dev, err)
	}
	if cidrs, err := drv.InterfaceCIDRs("eth0"); err != nil || !reflect.DeepEqual(cidrs, []string{"192.168.1.50/24"}) {
		t.Errorf("InterfaceCIDRs(eth0) = %v, %v", cidrs, err)
	}
	if cidrs, _ := drv.InterfaceCIDRs("wlan0"); !reflect.DeepEqual(cidrs, []string{"192.168.50.1/24"}) {
		t.Errorf("InterfaceCIDRs(wlan0) = %v", cidrs)
	}
	if _, err := drv.InterfaceCIDRs("nope0"); err == nil {
		t.Error("unknown interface must error")
	}
	ch, err := drv.AllowedChannels("wlan0")
	if err != nil || len(ch["2.4"]) == 0 || len(ch["5"]) == 0 {
		t.Errorf("AllowedChannels = %v, %v", ch, err)
	}

	if _, err := drv.ReadFile("/etc/hostapd/hostapd.conf"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("ReadFile of unknown path: %v, want ErrNotExist", err)
	}
	_ = drv.WriteFile("/etc/hostapd/hostapd.conf", []byte("ssid=x\n"), 0o600)
	if b, err := drv.ReadFile("/etc/hostapd/hostapd.conf"); err != nil || string(b) != "ssid=x\n" {
		t.Errorf("ReadFile = %q, %v", b, err)
	}

	if ok, _ := drv.NftTableExists("inet", "resberry"); ok {
		t.Error("table present before any apply")
	}
	_ = drv.ApplyNftables("add table inet resberry\ndelete table inet resberry\nadd table inet resberry\n")
	if ok, _ := drv.NftTableExists("inet", "resberry"); !ok {
		t.Error("table missing after apply")
	}
	m.FlushNftables()
	if ok, _ := drv.NftTableExists("inet", "resberry"); ok {
		t.Error("table present after flush")
	}

	_ = drv.EnsureUnreachableDefault(100)
	if !m.HasRoute("unreachable default table 100") {
		t.Error("unreachable default not recorded")
	}
	_ = drv.RemoveUnreachableDefault(100)
	if m.HasRoute("unreachable default table 100") {
		t.Error("unreachable default not removed")
	}

	if err := drv.Reboot(); err != nil {
		t.Error(err)
	}
	if err := drv.Poweroff(); err != nil {
		t.Error(err)
	}
	if got := m.PowerCalls(); !reflect.DeepEqual(got, []string{"reboot", "poweroff"}) {
		t.Errorf("PowerCalls = %v", got)
	}
}
