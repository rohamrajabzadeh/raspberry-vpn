package core

import (
	"encoding/json"
	"fmt"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/model"
)

// jsonObj is an ordered-insensitive JSON object. encoding/json marshals map
// keys in sorted order, which keeps golden-file tests deterministic.
type jsonObj = map[string]any

// RenderSingbox builds the sing-box config JSON from render input. Servers
// whose engine is Xray are emitted as `socks` outbounds pointing at the
// localhost bridge that the Xray child exposes.
func RenderSingbox(in *RenderInput) ([]byte, error) {
	if err := in.validate(); err != nil {
		return nil, err
	}
	outbounds, err := renderSingboxOutbounds(in)
	if err != nil {
		return nil, err
	}
	cfg := jsonObj{
		"log": jsonObj{"level": in.logLevel(), "timestamp": true},
		"dns": renderSingboxDNS(in),
		"inbounds": []jsonObj{
			{
				// Gateway model (validated on real hardware):
				// auto_route is OFF so the Pi's own traffic (SSH/panel/apt)
				// stays on eth0. netmgr installs a policy route that sends only
				// forwarded WiFi-client traffic (192.168.50.0/24) into tun0.
				// sing-box NATs tun0 internally (endpoint_independent_nat).
				"type":                     "tun",
				"tag":                      "tun-in",
				"interface_name":           TunInterface,
				"address":                  []string{TunAddress},
				"mtu":                      in.mtu(),
				"stack":                    "system",
				"auto_route":               false,
				"endpoint_independent_nat": true,
			},
			{
				"type":        "direct",
				"tag":         "dns-in",
				"listen":      in.apListen(),
				"listen_port": DNSListenPort,
			},
			{
				"type":        "mixed",
				"tag":         "test-in",
				"listen":      TestInAddress,
				"listen_port": TestInPort,
			},
		},
		"outbounds":    outbounds,
		"route":        renderSingboxRoute(in),
		"experimental": renderExperimental(in),
	}
	return json.MarshalIndent(cfg, "", "  ")
}

func renderSingboxOutbounds(in *RenderInput) ([]jsonObj, error) {
	proxyMembers := []string{AutoTag, DirectTag}
	autoMembers := []string{}
	serverOutbounds := []jsonObj{}

	xrayIndex := 0
	for _, s := range in.Servers {
		tag := s.Tag()
		proxyMembers = append(proxyMembers, tag)
		// SOCKS5 proxies stay out of "auto": they are typically metered
		// (per-GB residential) exits meant for the chain, and urltest would
		// probe every one of them every few minutes.
		if s.Protocol != model.ProtocolSOCKS {
			autoMembers = append(autoMembers, tag)
		}

		if EngineFor(s) == model.EngineXray {
			serverOutbounds = append(serverOutbounds, jsonObj{
				"type":        "socks",
				"tag":         tag,
				"server":      TestInAddress,
				"server_port": bridgePort(xrayIndex),
				"version":     "5",
			})
			xrayIndex++
			continue
		}
		o, err := singboxOutbound(s)
		if err != nil {
			return nil, err
		}
		serverOutbounds = append(serverOutbounds, o)
	}

	out := []jsonObj{
		{
			"type":                        "selector",
			"tag":                         SelectorTag,
			"outbounds":                   proxyMembers,
			"default":                     in.EffectiveSelected(),
			"interrupt_exist_connections": true,
		},
	}
	if len(autoMembers) > 0 {
		out = append(out, jsonObj{
			"type":      "urltest",
			"tag":       AutoTag,
			"outbounds": autoMembers,
			"url":       "https://cp.cloudflare.com/generate_204",
			"interval":  "5m0s",
		})
	} else {
		// selector references "auto"; keep it valid with a direct fallback.
		out = append(out, jsonObj{"type": "selector", "tag": AutoTag, "outbounds": []string{DirectTag}})
	}
	out = append(out, serverOutbounds...)
	// Two-hop chain: a second copy of the exit server's outbound that dials
	// through the entry server instead of directly. Works for an Xray-engine
	// entry too, since that is just the localhost socks bridge.
	if entry, exit, ok := in.ChainServers(); ok {
		chain, err := singboxOutbound(exit)
		if err != nil {
			return nil, err
		}
		chain["tag"] = ChainTag
		chain["detour"] = entry.Tag()
		out = append(out, chain)
		sel := out[0]
		sel["outbounds"] = append(sel["outbounds"].([]string), ChainTag)
	}
	// Only the `direct` outbound is emitted. Blocking is expressed via route/
	// DNS rule actions (reject / predefined), not a legacy `block` special
	// outbound, which sing-box removes in 1.13.
	out = append(out, jsonObj{"type": "direct", "tag": DirectTag})
	return out, nil
}

// singboxOutbound builds a native sing-box outbound for a server.
func singboxOutbound(s *model.ServerProfile) (jsonObj, error) {
	o := jsonObj{"tag": s.Tag(), "server": s.Server, "server_port": s.Port}
	switch s.Protocol {
	case model.ProtocolVMess:
		o["type"] = "vmess"
		o["uuid"] = s.UUID
		o["security"] = firstNonEmptyStr(s.Security, "auto")
		o["alter_id"] = s.AlterID
	case model.ProtocolVLESS:
		o["type"] = "vless"
		o["uuid"] = s.UUID
		if s.Flow != "" {
			o["flow"] = s.Flow
		}
	case model.ProtocolTrojan:
		o["type"] = "trojan"
		o["password"] = s.Password
	case model.ProtocolShadowsocks:
		o["type"] = "shadowsocks"
		o["method"] = s.Method
		o["password"] = s.Password
	case model.ProtocolHysteria2:
		o["type"] = "hysteria2"
		o["password"] = s.Password
		if s.ObfsType != "" {
			o["obfs"] = jsonObj{"type": s.ObfsType, "password": s.ObfsPassword}
		}
	case model.ProtocolSOCKS:
		o["type"] = "socks"
		o["version"] = "5"
		if s.Username != "" {
			o["username"] = s.Username
			o["password"] = s.Password
		}
	case model.ProtocolTUIC:
		o["type"] = "tuic"
		o["uuid"] = s.UUID
		o["password"] = s.Password
		if s.CongestionControl != "" {
			o["congestion_control"] = s.CongestionControl
		}
		if s.UDPRelayMode != "" {
			o["udp_relay_mode"] = s.UDPRelayMode
		}
	default:
		return nil, fmt.Errorf("server %q: sing-box cannot run protocol %q", s.Name, s.Protocol)
	}
	if tp := singboxTransport(s.Transport); tp != nil {
		o["transport"] = tp
	}
	if tls := singboxTLS(s); tls != nil {
		o["tls"] = tls
	}
	return o, nil
}

func singboxTransport(t model.Transport) jsonObj {
	switch t.Type {
	case "ws":
		tp := jsonObj{"type": "ws"}
		if t.Path != "" {
			tp["path"] = t.Path
		}
		if t.Host != "" {
			tp["headers"] = jsonObj{"Host": t.Host}
		}
		return tp
	case "grpc":
		return jsonObj{"type": "grpc", "service_name": t.ServiceName}
	case "httpupgrade":
		tp := jsonObj{"type": "httpupgrade"}
		if t.Path != "" {
			tp["path"] = t.Path
		}
		if t.Host != "" {
			tp["host"] = t.Host
		}
		return tp
	default: // tcp / xhttp(handled by Xray) — no transport block
		return nil
	}
}

func singboxTLS(s *model.ServerProfile) jsonObj {
	t := s.TLS
	if !t.Enabled {
		return nil
	}
	tls := jsonObj{"enabled": true}
	if t.SNI != "" {
		tls["server_name"] = t.SNI
	}
	// A pin (pcs=) marks a decoy-SNI front whose hostname never verifies; skip
	// verification so it connects (see render_xray.go for the full rationale).
	if t.Insecure || t.PinnedPeerCertSha256 != "" {
		tls["insecure"] = true
	}
	if len(t.ALPN) > 0 {
		tls["alpn"] = t.ALPN
	}
	// uTLS imitates a browser's TCP ClientHello. The QUIC protocols have no
	// use for it, and Reality cannot work without it — sing-box refuses a
	// reality outbound that lacks utls, so a link with no `fp=` gets the same
	// default every other client applies.
	fingerprint := t.Fingerprint
	if fingerprint == "" && t.Reality != nil {
		fingerprint = "chrome"
	}
	quic := s.Protocol == model.ProtocolHysteria2 || s.Protocol == model.ProtocolTUIC
	if fingerprint != "" && !quic {
		tls["utls"] = jsonObj{"enabled": true, "fingerprint": fingerprint}
	}
	if t.Reality != nil {
		tls["reality"] = jsonObj{"enabled": true, "public_key": t.Reality.PublicKey, "short_id": t.Reality.ShortID}
	}
	return tls
}

func renderSingboxRoute(in *RenderInput) jsonObj {
	rules := []jsonObj{
		{"inbound": "dns-in", "action": "hijack-dns"},
		{"inbound": "test-in", "outbound": SelectorTag},
	}
	// Keep the management LAN reachable outside the tunnel. There is no rule
	// when none is configured: every network's LAN is different, and a
	// guessed subnet would send some unrelated range around the VPN.
	if in.MgmtLAN != "" {
		rules = append(rules, jsonObj{"ip_cidr": []string{in.MgmtLAN}, "outbound": DirectTag})
	}
	// There is deliberately no rule sending the DNS resolver IPs direct. The
	// engine's own lookups do not need one (a DNS server without `detour` is
	// dialed directly and never consults these rules), and such a rule also
	// matched the TUN inbound, leaking every client connection to that IP —
	// 1.1.1.1 by default — around the VPN.
	// Never tunnel the proxy servers' own hostnames (avoids routing loops).
	if hosts := serverHosts(in.Servers); len(hosts) > 0 {
		rules = append(rules, jsonObj{"domain": hosts, "outbound": DirectTag})
	}
	return jsonObj{
		"auto_detect_interface": true,
		// Resolve outbound server hostnames via the direct bootstrap resolver
		// (before the tunnel exists). Required since sing-box 1.12; its
		// absence is deprecated and removed in 1.14.
		"default_domain_resolver": jsonObj{"server": "bootstrap"},
		"rules":                   rules,
		"final":                   SelectorTag,
	}
}

func renderExperimental(in *RenderInput) jsonObj {
	return jsonObj{
		"clash_api": jsonObj{
			"external_controller": ClashAddress,
			"secret":              in.ClashSecret,
		},
		"cache_file": jsonObj{"enabled": true, "path": in.cachePath()},
	}
}

func renderSingboxDNS(in *RenderInput) jsonObj {
	dns := in.DNS
	if dns.Upstream == "" {
		dns = DefaultDNSProfile()
	}
	bootstrap := firstNonEmptyStr(dns.Bootstrap, "1.1.1.1")

	// sing-box 1.12 rejects `detour: "direct"` on a DNS server ("detour to an
	// empty direct outbound makes no sense"). So: never detour to direct —
	// omit detour, which makes sing-box dial the server directly without
	// passing it through the route rules. Only a through-tunnel upstream gets
	// detour: PROXY.
	remote := jsonObj{"tag": "remote"}
	if dns.ThroughTunnel {
		remote["detour"] = SelectorTag
	}
	mode := dns.Mode
	// A chain's exit hop is typically a commercial SOCKS5 proxy that only
	// passes web ports: DoT (853) through it is refused, which leaves every
	// client unable to resolve (seen on-device). DoH rides 443, so use it
	// whenever a chain is rendered — not only while it is selected, because
	// selecting the chain is a live switch with no re-render.
	if _, _, ok := in.ChainServers(); ok && dns.ThroughTunnel && mode == DNSModeDoT {
		mode = DNSModeDoH
	}
	applyDNSServer(remote, dns.Upstream, mode)

	servers := []jsonObj{
		{"tag": "bootstrap", "type": "udp", "server": bootstrap}, // no detour → dialed directly
		remote,
	}

	rules := []jsonObj{}
	if hosts := serverHosts(in.Servers); len(hosts) > 0 {
		rules = append(rules, jsonObj{"domain": hosts, "server": "bootstrap"})
	}
	for _, r := range dns.Rules {
		switch r.Action {
		case "direct":
			rules = append(rules, jsonObj{"domain_suffix": r.Match, "server": "bootstrap"})
		case "block":
			rules = append(rules, jsonObj{"domain_suffix": r.Match, "action": "predefined", "rcode": "NXDOMAIN"})
		default:
			rules = append(rules, jsonObj{"domain_suffix": r.Match, "server": "remote"})
		}
	}
	if dns.IPv4Only {
		rules = append(rules, jsonObj{"query_type": []string{"AAAA"}, "action": "predefined", "rcode": "NOERROR"})
	}

	out := jsonObj{
		"servers": servers,
		"final":   "remote",
	}
	if len(rules) > 0 {
		out["rules"] = rules
	}
	if dns.IPv4Only {
		out["strategy"] = "ipv4_only"
	}
	return out
}

// applyDNSServer fills a sing-box 1.12 DNS server object for the given
// upstream + transport mode.
func applyDNSServer(server jsonObj, upstream string, mode DNSMode) {
	switch mode {
	case DNSModeDoT:
		server["type"] = "tls"
		server["server"] = upstream
	case DNSModeDoH:
		server["type"] = "https"
		server["server"] = upstream
	default:
		server["type"] = "udp"
		server["server"] = upstream
	}
}

func serverHosts(servers []*model.ServerProfile) []string {
	seen := map[string]bool{}
	var hosts []string
	for _, s := range servers {
		if s.Server != "" && !seen[s.Server] {
			seen[s.Server] = true
			hosts = append(hosts, s.Server)
		}
	}
	return hosts
}

func firstNonEmptyStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
