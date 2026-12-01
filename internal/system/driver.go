// Package system abstracts the host operations resberryd performs — service
// control, network/interface management, WiFi station enumeration, and
// metrics — behind SystemDriver. LinuxDriver is the real implementation on
// the Pi; MockDriver lets the entire API and panel run on macOS with no
// hardware. Every API endpoint must work against MockDriver.
package system

// SysMetrics is an instantaneous host metrics snapshot.
type SysMetrics struct {
	CPUPercent  float64                `json:"cpu_percent"`
	MemUsed     uint64                 `json:"mem_used"`
	MemTotal    uint64                 `json:"mem_total"`
	MemPercent  float64                `json:"mem_percent"`
	DiskUsed    uint64                 `json:"disk_used"`
	DiskTotal   uint64                 `json:"disk_total"`
	DiskPercent float64                `json:"disk_percent"`
	TempC       float64                `json:"temp_c"`     // SoC temperature; 0 if unavailable
	Uptime      uint64                 `json:"uptime"`     // seconds
	Interfaces  map[string]NetCounters `json:"interfaces"` // by name: eth0, wlan0, tun0
}

// NetCounters holds cumulative byte/packet counters for one interface.
type NetCounters struct {
	RxBytes uint64 `json:"rx_bytes"`
	TxBytes uint64 `json:"tx_bytes"`
}

// IfaceInfo describes a network interface and, for wireless ones, AP support.
type IfaceInfo struct {
	Name       string   `json:"name"`
	MAC        string   `json:"mac"`
	IsWireless bool     `json:"is_wireless"`
	SupportsAP bool     `json:"supports_ap"`
	Up         bool     `json:"up"`
	Addrs      []string `json:"addrs"`
}

// Station is one connected WiFi client from the AP's station dump.
type Station struct {
	MAC        string  `json:"mac"`
	SignalDBm  int     `json:"signal_dbm"`
	RxRateMbps float64 `json:"rx_rate_mbps"`
	TxRateMbps float64 `json:"tx_rate_mbps"`
	ConnectedS int     `json:"connected_s"`
}

// Lease is one DHCP lease from dnsmasq.
type Lease struct {
	MAC      string `json:"mac"`
	IP       string `json:"ip"`
	Hostname string `json:"hostname"`
	Expires  int64  `json:"expires"`
}

// SystemDriver is the host-operations interface.
type SystemDriver interface {
	// Kind reports "linux" or "mock" for diagnostics.
	Kind() string

	// Metrics returns an instantaneous snapshot.
	Metrics() (SysMetrics, error)

	// Interfaces lists network interfaces with wireless/AP capability.
	Interfaces() ([]IfaceInfo, error)

	// RestartService restarts a managed unit (hostapd, dnsmasq).
	RestartService(name string) error
	// ServiceActive reports whether a unit is active.
	ServiceActive(name string) (bool, error)

	// ApplyNftables loads a full nftables ruleset (atomic replace).
	ApplyNftables(ruleset string) error
	// NftTableExists reports whether the nftables table <family> <name> is
	// currently loaded (the reconciler uses it to notice a flushed ruleset).
	NftTableExists(family, name string) (bool, error)
	// EnsurePolicyRoute makes exactly one `ip rule from <cidr> lookup <table>`
	// present at priority PolicyRulePriority. It only adds when the rule is
	// absent (no delete/re-add window) and collapses duplicates.
	EnsurePolicyRoute(cidr string, table int) error
	// EnsureRoute idempotently sets `<dst> dev <dev>` in <table> (dst is
	// "default" or a CIDR). Used to build the tunnel routing table: the LAN
	// subnet stays on the AP interface, everything else goes to tun0.
	EnsureRoute(dst, dev string, table int) error
	// EnsureUnreachableDefault installs `unreachable default` in <table> at
	// the worst metric, so a lookup that finds no better default in that table
	// fails instead of falling through to the main table (kill-switch backstop
	// while the tunnel interface is gone).
	EnsureUnreachableDefault(table int) error
	// RemoveUnreachableDefault removes that fallback route; absent is not an
	// error. Used when the kill switch is off and falling through to the main
	// table (the raw WAN) is the wanted behaviour.
	RemoveUnreachableDefault(table int) error
	// DefaultRouteInterface returns the interface of the IPv4 default route
	// in the main table (lowest metric wins).
	DefaultRouteInterface() (string, error)
	// InterfaceCIDRs lists the IPv4 addresses with prefix length on an
	// interface, e.g. "192.168.1.23/24".
	InterfaceCIDRs(iface string) ([]string, error)
	// Sysctl sets a kernel sysctl at runtime (e.g. ip_forward).
	Sysctl(key, value string) error

	// StationDump lists connected WiFi clients on an AP interface.
	StationDump(iface string) ([]Station, error)
	// AllowedChannels reports the channels the current regulatory domain
	// allows for AP use on the interface's radio, keyed by band ("2.4", "5").
	// Disabled, no-IR and radar (DFS) channels are left out. A band the radio
	// does not support has no key.
	AllowedChannels(iface string) (map[string][]int, error)
	// Leases lists current DHCP leases.
	Leases() ([]Lease, error)

	// WriteFile writes a managed config file (hostapd.conf etc.) atomically.
	WriteFile(path string, data []byte, perm uint32) error
	// ReadFile reads a managed config file.
	ReadFile(path string) ([]byte, error)

	// Reboot and Poweroff ask the host to restart / shut down. They return
	// once the request is scheduled, so the caller can still answer the HTTP
	// request that triggered it.
	Reboot() error
	Poweroff() error
}

// PolicyRulePriority is the explicit `ip rule` priority of the client-subnet
// policy rule: after the local table (0), ahead of main (32766).
const PolicyRulePriority = 100

// UnreachableMetric is the metric of the fallback `unreachable default`
// route: the worst possible, so any real default in the table wins.
const UnreachableMetric = 4294967295
