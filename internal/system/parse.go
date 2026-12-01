package system

import (
	"bufio"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Pure parsing helpers for the command output the Linux driver consumes.
// They hold no state and run no commands, so they are unit-tested on any OS.

var ifaceNameRE = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,15}$`)

// ValidIfaceName reports whether s is a plausible Linux interface name. The
// driver checks it before a name is used in a /sys path or a command line.
func ValidIfaceName(s string) bool {
	return ifaceNameRE.MatchString(s) && s != "." && s != ".."
}

// canonicalCIDR returns the network form of an IPv4 CIDR the way `ip` prints
// it ("192.168.50.7/24" -> "192.168.50.0/24").
func canonicalCIDR(cidr string) (string, bool) {
	ip, n, err := net.ParseCIDR(strings.TrimSpace(cidr))
	if err != nil || ip.To4() == nil {
		return "", false
	}
	return n.String(), true
}

// parsePolicyRules returns the priority of every rule in `ip -4 rule show`
// output that is exactly `from <cidr> lookup <table>`, one entry per rule (so
// duplicates show up as repeated priorities). Rules carrying any other
// selector (fwmark, iif, ...) belong to someone else and are ignored.
func parsePolicyRules(out, cidr string, table int) []int {
	var prios []int
	t := strconv.Itoa(table)
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		// "100:" "from" "192.168.50.0/24" "lookup" "100"
		if len(f) != 5 || !strings.HasSuffix(f[0], ":") {
			continue
		}
		prio, err := strconv.Atoi(strings.TrimSuffix(f[0], ":"))
		if err != nil {
			continue
		}
		if f[1] == "from" && f[2] == cidr && f[3] == "lookup" && f[4] == t {
			prios = append(prios, prio)
		}
	}
	return prios
}

// parseDefaultRoute picks the interface of the lowest-metric default route
// from `ip -4 route show default` output. Routes without a device
// (unreachable/blackhole) are skipped; a missing metric counts as 0; the
// first route wins a tie.
func parseDefaultRoute(out string) (string, bool) {
	best, bestMetric, found := "", uint64(0), false
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 0 || f[0] != "default" {
			continue
		}
		dev, metric := "", uint64(0)
		for i := 1; i+1 < len(f); i++ {
			switch f[i] {
			case "dev":
				dev = f[i+1]
			case "metric":
				if v, err := strconv.ParseUint(f[i+1], 10, 64); err == nil {
					metric = v
				}
			}
		}
		if dev == "" {
			continue
		}
		if !found || metric < bestMetric {
			best, bestMetric, found = dev, metric, true
		}
	}
	return best, found
}

// parseNftTables reports whether `nft list tables` output contains the table.
func parseNftTables(out, family, name string) bool {
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 3 && f[0] == "table" && f[1] == family && f[2] == name {
			return true
		}
	}
	return false
}

// parseIwDevPhy finds the phy ("phy0") that owns an interface in `iw dev`
// output, where each `phy#N` header is followed by its `Interface <name>`
// blocks.
func parseIwDevPhy(out, iface string) (string, bool) {
	phy := ""
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "phy#") {
			phy = "phy" + strings.TrimPrefix(line, "phy#")
			continue
		}
		if f := strings.Fields(line); len(f) == 2 && f[0] == "Interface" && f[1] == iface && phy != "" {
			return phy, true
		}
	}
	return "", false
}

// phySupportsAP reports whether `iw phy <phy> info` lists AP under
// "Supported interface modes". It matches the exact mode "AP": "AP/VLAN"
// alone does not count, and "* AP" elsewhere in the output (interface
// combinations, command lists) is ignored.
func phySupportsAP(info string) bool {
	in := false
	sc := bufio.NewScanner(strings.NewReader(info))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "Supported interface modes") {
			in = true
			continue
		}
		if !in {
			continue
		}
		if !strings.HasPrefix(line, "* ") {
			in = false // end of the modes block
			continue
		}
		if strings.TrimSpace(strings.TrimPrefix(line, "* ")) == "AP" {
			return true
		}
	}
	return false
}

// "* 2412 MHz [1] (20.0 dBm)" / "* 5180.0 MHz [36]" / "* 2484 MHz [14] (disabled)"
var freqLineRE = regexp.MustCompile(`^\*\s+(\d+)(?:\.\d+)?\s+MHz\s+\[(\d+)\](.*)$`)

// parseAllowedChannels extracts the channels usable for an AP from either
// `iw phy <phy> channels` or `iw phy <phy> info` / `iw list` output. Both
// print one "* <freq> MHz [<channel>]" line per channel; restrictions appear
// in parentheses on that line (iw list) or on indented lines below it (iw
// channels). A channel is dropped when it is disabled, marked no-IR (an AP
// may not initiate radiation there), or needs radar detection (DFS). The
// result is keyed "2.4" and "5"; a band with no usable channel has no key.
func parseAllowedChannels(out string) map[string][]int {
	type cand struct {
		freq, ch int
		blocked  bool
	}
	seen := map[string]map[int]bool{}
	var cur *cand
	flush := func() {
		if cur == nil {
			return
		}
		c := *cur
		cur = nil
		if c.blocked {
			return
		}
		band := ""
		switch {
		case c.freq >= 2400 && c.freq <= 2500:
			band = "2.4"
		case c.freq >= 5150 && c.freq <= 5895:
			band = "5"
		default:
			return // 6 GHz, 60 GHz, sub-GHz: not offered
		}
		if seen[band] == nil {
			seen[band] = map[int]bool{}
		}
		seen[band][c.ch] = true
	}
	restricted := func(s string) bool {
		s = strings.ToLower(s)
		return strings.Contains(s, "disabled") || strings.Contains(s, "no ir") ||
			strings.Contains(s, "no-ir") || strings.Contains(s, "passive scan") ||
			strings.Contains(s, "radar")
	}

	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if m := freqLineRE.FindStringSubmatch(line); m != nil {
			flush()
			freq, _ := strconv.Atoi(m[1])
			ch, _ := strconv.Atoi(m[2])
			cur = &cand{freq: freq, ch: ch, blocked: restricted(m[3])}
			continue
		}
		if cur == nil {
			continue
		}
		low := strings.ToLower(line)
		switch {
		case low == "no ir", low == "disabled", strings.HasPrefix(low, "radar detection"):
			cur.blocked = true
		case strings.HasPrefix(low, "maximum tx power"), strings.HasPrefix(low, "channel widths"),
			strings.HasPrefix(low, "dfs "):
			// per-channel detail lines of `iw phy channels`
		default:
			flush() // left the channel list (next band / next section)
		}
	}
	flush()

	res := map[string][]int{}
	for band, set := range seen {
		for ch := range set {
			res[band] = append(res[band], ch)
		}
		sort.Ints(res[band])
	}
	return res
}
