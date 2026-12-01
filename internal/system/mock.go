package system

import (
	"fmt"
	"io/fs"
	"math"
	"math/rand"
	"strings"
	"sync"
	"time"
)

// MockDriver simulates a Raspberry Pi gateway for development on macOS. It
// produces plausible, drifting metrics and a small set of fake WiFi clients
// that join and leave over time, so the panel can be built and demoed with
// no hardware.
type MockDriver struct {
	start time.Time

	mu           sync.Mutex
	rxEth, txEth uint64
	rxWlan, txWl uint64
	rxTun, txTun uint64
	stations     []Station
	leases       []Lease
	services     map[string]bool
	files        map[string][]byte
	nftTables    map[string]bool // "family name" -> loaded
	nftRuleset   string          // last ruleset passed to ApplyNftables
	rules        map[string]int  // "cidr table" -> number of policy rules
	routes       map[string]bool // "dst dev table" / "unreachable default table"
	powerCalls   []string        // "reboot" / "poweroff", in call order
	rng          *rand.Rand
}

// NewMockDriver returns a MockDriver seeded with two connected clients.
func NewMockDriver() *MockDriver {
	m := &MockDriver{
		start:     time.Now(),
		services:  map[string]bool{"hostapd": true, "dnsmasq": true},
		files:     map[string][]byte{},
		nftTables: map[string]bool{},
		rules:     map[string]int{},
		routes:    map[string]bool{},
		rng:       rand.New(rand.NewSource(1)),
	}
	m.stations = []Station{
		{MAC: "a4:83:e7:11:22:33", SignalDBm: -48, RxRateMbps: 200, TxRateMbps: 150, ConnectedS: 1200},
		{MAC: "de:ad:be:ef:00:01", SignalDBm: -63, RxRateMbps: 72, TxRateMbps: 65, ConnectedS: 420},
	}
	m.leases = []Lease{
		{MAC: "a4:83:e7:11:22:33", IP: "192.168.50.24", Hostname: "iPhone", Expires: time.Now().Add(12 * time.Hour).Unix()},
		{MAC: "de:ad:be:ef:00:01", IP: "192.168.50.51", Hostname: "laptop", Expires: time.Now().Add(12 * time.Hour).Unix()},
	}
	return m
}

func (m *MockDriver) Kind() string { return "mock" }

func (m *MockDriver) Metrics() (SysMetrics, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	// Advance byte counters to animate the traffic chart.
	t := time.Since(m.start).Seconds()
	m.rxEth += uint64(2_000_000 + m.rng.Intn(3_000_000))
	m.txEth += uint64(500_000 + m.rng.Intn(1_000_000))
	m.rxWlan += uint64(1_500_000 + m.rng.Intn(2_500_000))
	m.txWl += uint64(400_000 + m.rng.Intn(900_000))
	m.rxTun += uint64(1_400_000 + m.rng.Intn(2_400_000))
	m.txTun += uint64(380_000 + m.rng.Intn(850_000))

	// CPU + temp follow smooth sinusoids with noise; look alive but bounded.
	cpu := 18 + 12*math.Sin(t/17) + float64(m.rng.Intn(6))
	temp := 52 + 6*math.Sin(t/40) + float64(m.rng.Intn(2))

	const memTotal = 4 * 1024 * 1024 * 1024
	memUsed := uint64(float64(memTotal) * (0.34 + 0.05*math.Sin(t/23)))
	const diskTotal = 32 * 1024 * 1024 * 1024
	const diskUsed = 6 * 1024 * 1024 * 1024

	return SysMetrics{
		CPUPercent:  clamp(cpu, 0, 100),
		MemUsed:     memUsed,
		MemTotal:    memTotal,
		MemPercent:  float64(memUsed) / memTotal * 100,
		DiskUsed:    diskUsed,
		DiskTotal:   diskTotal,
		DiskPercent: float64(diskUsed) / diskTotal * 100,
		TempC:       temp,
		Uptime:      uint64(time.Since(m.start).Seconds()) + 3600,
		Interfaces: map[string]NetCounters{
			"eth0":  {RxBytes: m.rxEth, TxBytes: m.txEth},
			"wlan0": {RxBytes: m.rxWlan, TxBytes: m.txWl},
			"tun0":  {RxBytes: m.rxTun, TxBytes: m.txTun},
		},
	}, nil
}

// mockIfaces is the fake topology: wired uplink, AP, tunnel.
func mockIfaces() []IfaceInfo {
	return []IfaceInfo{
		{Name: "eth0", MAC: "dc:a6:32:00:00:01", Up: true, Addrs: []string{"192.168.1.50/24"}},
		{Name: "wlan0", MAC: "dc:a6:32:00:00:02", IsWireless: true, SupportsAP: true, Up: true, Addrs: []string{"192.168.50.1/24"}},
		{Name: "tun0", MAC: "", Up: true, Addrs: []string{"172.19.0.1/30"}},
	}
}

func (m *MockDriver) Interfaces() ([]IfaceInfo, error) { return mockIfaces(), nil }

func (m *MockDriver) DefaultRouteInterface() (string, error) { return "eth0", nil }

func (m *MockDriver) InterfaceCIDRs(iface string) ([]string, error) {
	for _, ifc := range mockIfaces() {
		if ifc.Name == iface {
			return append([]string(nil), ifc.Addrs...), nil
		}
	}
	return nil, fmt.Errorf("no such interface %q", iface)
}

// AllowedChannels pretends the radio is in a regulatory domain that allows
// 2.4 GHz 1-11 and the non-DFS 5 GHz channels.
func (m *MockDriver) AllowedChannels(iface string) (map[string][]int, error) {
	if iface != "wlan0" {
		return nil, fmt.Errorf("no wireless phy found for %s", iface)
	}
	return map[string][]int{
		"2.4": {1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11},
		"5":   {36, 40, 44, 48, 149, 153, 157, 161, 165},
	}, nil
}

func (m *MockDriver) RestartService(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.services[name] = true
	return nil
}

func (m *MockDriver) ServiceActive(name string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.services[name], nil
}

// ApplyNftables records the ruleset and tracks which tables it leaves
// loaded, by following its add/delete table statements.
func (m *MockDriver) ApplyNftables(ruleset string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nftRuleset = ruleset
	for _, line := range strings.Split(ruleset, "\n") {
		f := strings.Fields(line)
		if len(f) == 4 && f[1] == "table" {
			switch f[0] {
			case "add":
				m.nftTables[f[2]+" "+f[3]] = true
			case "delete":
				delete(m.nftTables, f[2]+" "+f[3])
			}
		}
	}
	return nil
}

func (m *MockDriver) NftTableExists(family, name string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.nftTables[family+" "+name], nil
}

// FlushNftables simulates `nft flush ruleset` / `systemctl restart nftables`
// run behind the daemon's back (dev and tests).
func (m *MockDriver) FlushNftables() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nftTables = map[string]bool{}
}

// LastNftables returns the last ruleset passed to ApplyNftables.
func (m *MockDriver) LastNftables() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.nftRuleset
}

// EnsurePolicyRoute keeps exactly one rule per (cidr, table), like the real
// driver.
func (m *MockDriver) EnsurePolicyRoute(cidr string, table int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rules[fmt.Sprintf("%s %d", cidr, table)] = 1
	return nil
}

func (m *MockDriver) EnsureRoute(dst, dev string, table int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.routes[fmt.Sprintf("%s dev %s table %d", dst, dev, table)] = true
	return nil
}

func (m *MockDriver) EnsureUnreachableDefault(table int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.routes[fmt.Sprintf("unreachable default table %d", table)] = true
	return nil
}

func (m *MockDriver) RemoveUnreachableDefault(table int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.routes, fmt.Sprintf("unreachable default table %d", table))
	return nil
}

// HasRoute reports whether a route was installed, keyed the way `ip` would
// print it: "<dst> dev <dev> table <n>" or "unreachable default table <n>".
func (m *MockDriver) HasRoute(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.routes[key]
}

func (m *MockDriver) Sysctl(string, string) error { return nil }

func (m *MockDriver) StationDump(string) ([]Station, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	// Occasionally toggle the second client to simulate join/leave.
	out := make([]Station, len(m.stations))
	copy(out, m.stations)
	return out, nil
}

func (m *MockDriver) Leases() ([]Lease, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Lease, len(m.leases))
	copy(out, m.leases)
	return out, nil
}

func (m *MockDriver) WriteFile(path string, data []byte, _ uint32) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.files[path] = append([]byte(nil), data...)
	return nil
}

// ReadFile returns what WriteFile stored; an unknown path is fs.ErrNotExist.
func (m *MockDriver) ReadFile(path string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, ok := m.files[path]
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}
	}
	return append([]byte(nil), data...), nil
}

// Reboot records the request; nothing happens on the dev machine.
func (m *MockDriver) Reboot() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.powerCalls = append(m.powerCalls, "reboot")
	return nil
}

// Poweroff records the request; nothing happens on the dev machine.
func (m *MockDriver) Poweroff() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.powerCalls = append(m.powerCalls, "poweroff")
	return nil
}

// PowerCalls returns the recorded Reboot/Poweroff requests in order.
func (m *MockDriver) PowerCalls() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.powerCalls...)
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
