package core

import (
	"fmt"
	"net/netip"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/model"
)

// Fixed addresses and ports shared across renderers.
const (
	TunInterface  = "tun0"
	TunAddress    = "172.19.0.1/30"
	APAddress     = "192.168.50.1"
	DNSListenPort = 53
	TestInAddress = "127.0.0.1"
	TestInPort    = 2080
	ClashAddress  = "127.0.0.1:9090"

	// SelectorTag is the sing-box selector every route funnels into; the
	// Clash API flips its selected outbound to switch servers live.
	SelectorTag = "PROXY"
	AutoTag     = "auto"
	DirectTag   = "direct"
	// ChainTag is the two-hop outbound: the exit server dialed through the
	// entry server (see RenderInput.Chain).
	ChainTag = "chain"

	// xrayBridgeBasePort is the first localhost SOCKS port handed to an
	// Xray-engine server; ports are assigned deterministically per server.
	xrayBridgeBasePort = 24000
)

// DNSMode selects how a DNS upstream is reached.
type DNSMode string

const (
	DNSModeUDP DNSMode = "udp"
	DNSModeDoT DNSMode = "tls"
	DNSModeDoH DNSMode = "https"
)

// DNSProfile is the DNS state the panel edits.
type DNSProfile struct {
	Upstream      string    `json:"upstream"`       // e.g. "1.1.1.1" or "dns.google"
	Mode          DNSMode   `json:"mode"`           // udp | tls | https
	ThroughTunnel bool      `json:"through_tunnel"` // resolve via PROXY vs direct
	Bootstrap     string    `json:"bootstrap"`      // direct UDP resolver for server/DoH hostnames
	IPv4Only      bool      `json:"ipv4_only"`      // block AAAA to prevent v6 leaks
	Rules         []DNSRule `json:"rules"`
}

// DNSRule maps a domain matcher to an action.
type DNSRule struct {
	// Match is a domain suffix (e.g. "ads.example.com").
	Match  string `json:"match"`
	Action string `json:"action"` // "upstream" | "direct" | "block"
}

// DefaultDNSProfile is the install-time default: Cloudflare DoT through the
// tunnel, IPv4-only, direct bootstrap.
func DefaultDNSProfile() DNSProfile {
	return DNSProfile{
		Upstream:      "1.1.1.1",
		Mode:          DNSModeDoT,
		ThroughTunnel: true,
		Bootstrap:     "1.1.1.1",
		IPv4Only:      true,
	}
}

// RenderInput is the full state a render pass needs. It is
// assembled from the DB (settings + enabled servers + DNS profile).
type RenderInput struct {
	Servers     []*model.ServerProfile // enabled servers only
	Selected    string                 // outbound tag: server Tag(), "direct", "auto", or "chain"
	Chain       *Chain                 // optional two-hop chain; nil = none
	DNS         DNSProfile
	MgmtLAN     string // CIDR kept off the tunnel; empty = no such rule (there is no universal default)
	TunMTU      int    // defaults to 1400
	LogLevel    string // defaults to "info"
	ClashSecret string // Clash API secret
	APListen    string // AP IP the client DNS inbound binds to; defaults to APAddress
	CachePath   string // sing-box cache_file path; defaults to DefaultCachePath
}

// DefaultCachePath is the production sing-box cache-file location.
const DefaultCachePath = "/var/lib/resberry/cache.db"

func (in *RenderInput) cachePath() string {
	if in.CachePath != "" {
		return in.CachePath
	}
	return DefaultCachePath
}

func (in *RenderInput) mtu() int {
	if in.TunMTU > 0 {
		return in.TunMTU
	}
	return 1400
}

func (in *RenderInput) logLevel() string {
	if in.LogLevel != "" {
		return in.LogLevel
	}
	return "info"
}

func (in *RenderInput) apListen() string {
	if in.APListen != "" {
		return in.APListen
	}
	return APAddress
}

// EffectiveSelected returns the outbound tag the rendered selector defaults
// to. It is Selected when that names something the render will contain —
// "direct", "auto", a renderable chain, or an enabled server — and "direct"
// otherwise: a selector whose default names a missing outbound (a server
// deleted or disabled since it was selected) stops sing-box from starting.
func (in *RenderInput) EffectiveSelected() string {
	switch in.Selected {
	case DirectTag, AutoTag:
		return in.Selected
	case ChainTag:
		if _, _, ok := in.ChainServers(); ok {
			return ChainTag
		}
		return DirectTag
	}
	for _, s := range in.Servers {
		if s.Tag() == in.Selected {
			return in.Selected
		}
	}
	return DirectTag
}

// validate rejects input the renderers cannot turn into a config an engine
// would accept. The parsers already enforce these per link; this is the
// backstop for profiles that reach the store some other way.
func (in *RenderInput) validate() error {
	if in.MgmtLAN != "" {
		if _, err := netip.ParsePrefix(in.MgmtLAN); err != nil {
			return fmt.Errorf("management LAN %q is not a CIDR", in.MgmtLAN)
		}
	}
	for _, s := range in.Servers {
		if s.Port < 1 || s.Port > 65535 {
			return fmt.Errorf("server %q: port %d out of range", s.Name, s.Port)
		}
	}
	return nil
}

// clone returns a copy that shares no mutable state with the caller's input,
// so a controller can keep it after Apply returns.
func (in *RenderInput) clone() *RenderInput {
	out := *in
	out.Servers = make([]*model.ServerProfile, len(in.Servers))
	for i, s := range in.Servers {
		c := *s
		out.Servers[i] = &c
	}
	if in.Chain != nil {
		c := *in.Chain
		out.Chain = &c
	}
	out.DNS.Rules = append([]DNSRule(nil), in.DNS.Rules...)
	return &out
}

// Chain describes a two-hop route: client traffic enters the tunnel to the
// entry server, and from there connects to the exit server, which is what
// the internet sees.
type Chain struct {
	EntryID string `json:"entry_id"`
	ExitID  string `json:"exit_id"`
}

// ChainExitSupported reports whether a server can be the exit hop. The exit
// outbound must live in sing-box so it can be dialed through the entry
// (`detour`); Xray-engine servers dial from a separate process and can't.
func ChainExitSupported(p *model.ServerProfile) bool {
	return EngineFor(p) == model.EngineSingbox
}

// ChainServers resolves the chain's two hops among the enabled servers. ok is
// false when no chain is configured or it can't be rendered.
func (in *RenderInput) ChainServers() (entry, exit *model.ServerProfile, ok bool) {
	if in.Chain == nil || in.Chain.EntryID == "" || in.Chain.EntryID == in.Chain.ExitID {
		return nil, nil, false
	}
	for _, s := range in.Servers {
		switch s.ID {
		case in.Chain.EntryID:
			entry = s
		case in.Chain.ExitID:
			exit = s
		}
	}
	if entry == nil || exit == nil || !ChainExitSupported(exit) {
		return nil, nil, false
	}
	return entry, exit, true
}

// bridgePort returns the deterministic localhost SOCKS port for an
// Xray-engine server, based on its position among Xray servers.
func bridgePort(index int) int { return xrayBridgeBasePort + index }
