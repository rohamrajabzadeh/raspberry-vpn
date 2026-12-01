package system

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/mem"
	psnet "github.com/shirou/gopsutil/v4/net"
)

// LinuxDriver is the real host driver for the Raspberry Pi. Metrics come
// from gopsutil (portable); service/wifi/firewall control shells out to
// systemctl / iw / nft / the dnsmasq leases file. It compiles on any OS but
// is only selected at runtime on Linux.
type LinuxDriver struct {
	leasesPath string
	diskPath   string
}

func NewLinuxDriver() *LinuxDriver {
	return &LinuxDriver{leasesPath: "/var/lib/misc/dnsmasq.leases", diskPath: "/"}
}

func (d *LinuxDriver) Kind() string { return "linux" }

func (d *LinuxDriver) Metrics() (SysMetrics, error) {
	var out SysMetrics

	if pcts, err := cpu.Percent(0, false); err == nil && len(pcts) > 0 {
		out.CPUPercent = pcts[0]
	}
	if vm, err := mem.VirtualMemory(); err == nil {
		out.MemUsed, out.MemTotal, out.MemPercent = vm.Used, vm.Total, vm.UsedPercent
	}
	if du, err := disk.Usage(d.diskPath); err == nil {
		out.DiskUsed, out.DiskTotal, out.DiskPercent = du.Used, du.Total, du.UsedPercent
	}
	if up, err := host.Uptime(); err == nil {
		out.Uptime = up
	}
	out.TempC = readSoCTemp()

	out.Interfaces = map[string]NetCounters{}
	if counters, err := psnet.IOCounters(true); err == nil {
		for _, c := range counters {
			// Every interface except loopback: the uplink, AP and tunnel
			// names are configurable, so nothing is filtered by name here.
			if c.Name == "lo" {
				continue
			}
			out.Interfaces[c.Name] = NetCounters{RxBytes: c.BytesRecv, TxBytes: c.BytesSent}
		}
	}
	return out, nil
}

// readSoCTemp reads the Pi's thermal zone; returns 0 if unavailable.
func readSoCTemp() float64 {
	b, err := os.ReadFile("/sys/class/thermal/thermal_zone0/temp")
	if err != nil {
		return 0
	}
	milli, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return 0
	}
	return float64(milli) / 1000.0
}

func (d *LinuxDriver) Interfaces() ([]IfaceInfo, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	wireless := wirelessIfaces()
	var out []IfaceInfo
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		info := IfaceInfo{
			Name: ifc.Name,
			MAC:  ifc.HardwareAddr.String(),
			Up:   ifc.Flags&net.FlagUp != 0,
		}
		if wireless[ifc.Name] {
			info.IsWireless = true
			info.SupportsAP = ifaceSupportsAP(ifc.Name)
		}
		if addrs, err := ifc.Addrs(); err == nil {
			for _, a := range addrs {
				info.Addrs = append(info.Addrs, a.String())
			}
		}
		out = append(out, info)
	}
	return out, nil
}

// wirelessIfaces returns the set of interface names that are wireless, by
// checking /sys/class/net/<name>/wireless.
func wirelessIfaces() map[string]bool {
	out := map[string]bool{}
	entries, err := os.ReadDir("/sys/class/net")
	if err != nil {
		return out
	}
	for _, e := range entries {
		if _, err := os.Stat("/sys/class/net/" + e.Name() + "/wireless"); err == nil {
			out[e.Name()] = true
		}
	}
	return out
}

// ifacePhy maps a wireless interface to its phy name ("phy0"), from sysfs
// and, failing that, from `iw dev`.
func ifacePhy(iface string) (string, error) {
	if !ValidIfaceName(iface) {
		return "", fmt.Errorf("invalid interface name %q", iface)
	}
	if b, err := os.ReadFile("/sys/class/net/" + iface + "/phy80211/name"); err == nil {
		if phy := strings.TrimSpace(string(b)); ValidIfaceName(phy) {
			return phy, nil
		}
	}
	out, err := run(2*time.Second, "iw", "dev")
	if err != nil {
		return "", fmt.Errorf("iw dev: %v", err)
	}
	if phy, ok := parseIwDevPhy(out, iface); ok && ValidIfaceName(phy) {
		return phy, nil
	}
	return "", fmt.Errorf("no wireless phy found for %s", iface)
}

// ifaceSupportsAP reports whether the radio behind this particular interface
// lists AP among its supported interface modes.
func ifaceSupportsAP(iface string) bool {
	phy, err := ifacePhy(iface)
	if err != nil {
		return false
	}
	out, err := run(2*time.Second, "iw", "phy", phy, "info")
	if err != nil {
		return false
	}
	return phySupportsAP(out)
}

func (d *LinuxDriver) AllowedChannels(iface string) (map[string][]int, error) {
	phy, err := ifacePhy(iface)
	if err != nil {
		return nil, err
	}
	// `iw phy <phy> channels` is the purpose-built listing; older iw builds
	// lack it, so fall back to the Frequencies section of `iw phy <phy> info`.
	if out, err := run(3*time.Second, "iw", "phy", phy, "channels"); err == nil {
		if m := parseAllowedChannels(out); len(m) > 0 {
			return m, nil
		}
	}
	out, err := run(3*time.Second, "iw", "phy", phy, "info")
	if err != nil {
		return nil, fmt.Errorf("iw phy %s info: %v", phy, err)
	}
	return parseAllowedChannels(out), nil
}

func (d *LinuxDriver) RestartService(name string) error {
	_, err := run(20*time.Second, "systemctl", "restart", name)
	return err
}

func (d *LinuxDriver) ServiceActive(name string) (bool, error) {
	out, _ := run(5*time.Second, "systemctl", "is-active", name)
	return strings.TrimSpace(out) == "active", nil
}

func (d *LinuxDriver) ApplyNftables(ruleset string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "nft", "-f", "-")
	cmd.Stdin = strings.NewReader(ruleset)
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return fmt.Errorf("nft apply: timed out: %s", out)
	}
	if err != nil {
		return fmt.Errorf("nft apply: %v: %s", err, out)
	}
	return nil
}

func (d *LinuxDriver) NftTableExists(family, name string) (bool, error) {
	out, err := run(5*time.Second, "nft", "list", "tables")
	if err != nil {
		return false, fmt.Errorf("nft list tables: %v: %s", err, out)
	}
	return parseNftTables(out, family, name), nil
}

// EnsurePolicyRoute adds the rule only when it is absent, so a periodic
// reconcile never opens a window in which client packets use the main table.
// Leftovers (the same rule at another priority, or duplicates) are removed
// only after the wanted rule is known to be in place.
func (d *LinuxDriver) EnsurePolicyRoute(cidr string, table int) error {
	want, ok := canonicalCIDR(cidr)
	if !ok {
		return fmt.Errorf("policy rule: %q is not an IPv4 CIDR", cidr)
	}
	t := strconv.Itoa(table)
	prio := strconv.Itoa(PolicyRulePriority)

	out, err := run(3*time.Second, "ip", "-4", "rule", "show")
	if err != nil {
		return fmt.Errorf("ip rule show: %v: %s", err, out)
	}
	have := 0
	var extra []int // priorities of rules to remove, one entry per rule
	for _, p := range parsePolicyRules(out, want, table) {
		if p == PolicyRulePriority && have == 0 {
			have = 1
			continue
		}
		extra = append(extra, p)
	}
	if have == 0 {
		out, err := run(3*time.Second, "ip", "-4", "rule", "add", "from", want, "lookup", t, "priority", prio)
		// "File exists": the rule is there but printed with a table name we
		// did not recognise; that is the state we want.
		if err != nil && !strings.Contains(out, "File exists") {
			return fmt.Errorf("ip rule add: %v: %s", err, out)
		}
	}
	for _, p := range extra {
		// Each del removes one rule at that priority.
		_, _ = run(3*time.Second, "ip", "-4", "rule", "del", "from", want, "lookup", t, "priority", strconv.Itoa(p))
	}
	return nil
}

func (d *LinuxDriver) EnsureUnreachableDefault(table int) error {
	out, err := run(3*time.Second, "ip", "-4", "route", "replace", "unreachable", "default",
		"table", strconv.Itoa(table), "metric", strconv.FormatUint(UnreachableMetric, 10))
	if err != nil {
		return fmt.Errorf("set unreachable default in table %d: %v: %s", table, err, out)
	}
	return nil
}

func (d *LinuxDriver) RemoveUnreachableDefault(table int) error {
	out, err := run(3*time.Second, "ip", "-4", "route", "del", "unreachable", "default",
		"table", strconv.Itoa(table), "metric", strconv.FormatUint(UnreachableMetric, 10))
	// Absent route ("No such process") or a table that was never created.
	if err != nil && !strings.Contains(out, "No such process") && !strings.Contains(out, "No such file") &&
		!strings.Contains(out, "does not exist") {
		return fmt.Errorf("remove unreachable default from table %d: %v: %s", table, err, out)
	}
	return nil
}

func (d *LinuxDriver) DefaultRouteInterface() (string, error) {
	out, err := run(3*time.Second, "ip", "-4", "route", "show", "default")
	if err != nil {
		return "", fmt.Errorf("ip route show default: %v: %s", err, out)
	}
	dev, ok := parseDefaultRoute(out)
	if !ok {
		return "", errors.New("no IPv4 default route")
	}
	return dev, nil
}

func (d *LinuxDriver) InterfaceCIDRs(iface string) ([]string, error) {
	ifc, err := net.InterfaceByName(iface)
	if err != nil {
		return nil, err
	}
	addrs, err := ifc.Addrs()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
			ones, _ := n.Mask.Size()
			out = append(out, fmt.Sprintf("%s/%d", n.IP.To4(), ones))
		}
	}
	return out, nil
}

func (d *LinuxDriver) EnsureRoute(dst, dev string, table int) error {
	// `replace` is idempotent: adds or updates the route in the table.
	out, err := run(3*time.Second, "ip", "route", "replace", dst, "dev", dev, "table", strconv.Itoa(table))
	if err != nil {
		return fmt.Errorf("set route %s dev %s (dev missing?): %v: %s", dst, dev, err, out)
	}
	return nil
}

func (d *LinuxDriver) Sysctl(key, value string) error {
	_, err := run(3*time.Second, "sysctl", "-qw", key+"="+value)
	return err
}

func (d *LinuxDriver) StationDump(iface string) ([]Station, error) {
	out, err := run(5*time.Second, "iw", "dev", iface, "station", "dump")
	if err != nil {
		return nil, err
	}
	return parseStationDump(out), nil
}

// parseStationDump parses `iw dev <if> station dump` output.
func parseStationDump(out string) []Station {
	var stations []Station
	var cur *Station
	flush := func() {
		if cur != nil {
			stations = append(stations, *cur)
		}
	}
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "Station ") {
			flush()
			fields := strings.Fields(line)
			cur = &Station{}
			if len(fields) >= 2 {
				cur.MAC = fields[1]
			}
			continue
		}
		if cur == nil {
			continue
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		switch key {
		case "signal":
			cur.SignalDBm = firstIntField(val)
		case "rx bitrate":
			cur.RxRateMbps = firstFloatField(val)
		case "tx bitrate":
			cur.TxRateMbps = firstFloatField(val)
		case "connected time":
			cur.ConnectedS = firstIntField(val)
		}
	}
	flush()
	return stations
}

func (d *LinuxDriver) Leases() ([]Lease, error) {
	f, err := os.Open(d.leasesPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil // no leases yet
		}
		return nil, err
	}
	defer f.Close()

	var leases []Lease
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		// Format: <expiry> <mac> <ip> <hostname> <clientid>
		fields := strings.Fields(sc.Text())
		if len(fields) < 4 {
			continue
		}
		exp, _ := strconv.ParseInt(fields[0], 10, 64)
		host := fields[3]
		if host == "*" {
			host = ""
		}
		leases = append(leases, Lease{Expires: exp, MAC: fields[1], IP: fields[2], Hostname: host})
	}
	return leases, sc.Err()
}

// WriteFile replaces path atomically: the data goes to a temp file in the
// same directory, which is chmod-ed to perm (so the mode is exact whatever
// the umask or a previous file's mode), fsync-ed, then renamed over path.
func (d *LinuxDriver) WriteFile(path string, data []byte, perm uint32) error {
	return writeFileAtomic(path, data, os.FileMode(perm))
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) (err error) {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*.tmp") // created 0600
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(tmp)
		}
	}()
	if err = f.Chmod(perm.Perm()); err != nil {
		return err
	}
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		return err
	}
	// Persist the rename itself; best effort (not every filesystem allows it).
	if dh, derr := os.Open(dir); derr == nil {
		_ = dh.Sync()
		dh.Close()
	}
	return nil
}

func (d *LinuxDriver) ReadFile(path string) ([]byte, error) { return os.ReadFile(path) }

func (d *LinuxDriver) Reboot() error   { return schedulePower("reboot") }
func (d *LinuxDriver) Poweroff() error { return schedulePower("poweroff") }

// schedulePower runs `systemctl <verb>` detached and slightly delayed, so the
// HTTP handler that asked for it can still send its response. --no-block
// makes systemctl queue the job and return instead of waiting for a shutdown
// that kills the caller.
func schedulePower(verb string) error {
	bin, err := exec.LookPath("systemctl")
	if err != nil {
		return fmt.Errorf("%s: %w", verb, err)
	}
	go func() {
		time.Sleep(time.Second)
		if out, err := exec.Command(bin, "--no-block", verb).CombinedOutput(); err != nil {
			log.Printf("system: systemctl %s failed: %v: %s", verb, err, out)
		}
	}()
	return nil
}

// run executes a command with a timeout and returns combined output.
func run(timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return string(out), err
}

func firstIntField(s string) int {
	for _, f := range strings.Fields(s) {
		if n, err := strconv.Atoi(strings.TrimPrefix(f, "-0")); err == nil {
			return n
		}
		if n, err := strconv.Atoi(f); err == nil {
			return n
		}
	}
	return 0
}

func firstFloatField(s string) float64 {
	for _, f := range strings.Fields(s) {
		if v, err := strconv.ParseFloat(f, 64); err == nil {
			return v
		}
	}
	return 0
}
