package core

import (
	"encoding/json"
	"fmt"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/model"
)

// XrayServers returns the enabled servers that run on the Xray engine, in
// stable order. The index of a server in this slice determines its bridge
// SOCKS port (bridgePort), and that same order must be used by the sing-box
// renderer — both iterate in.Servers in order, so they stay in sync.
func XrayServers(in *RenderInput) []*model.ServerProfile {
	var out []*model.ServerProfile
	for _, s := range in.Servers {
		if EngineFor(s) == model.EngineXray {
			out = append(out, s)
		}
	}
	return out
}

// NeedXray reports whether any enabled server requires the Xray child.
func NeedXray(in *RenderInput) bool {
	return len(XrayServers(in)) > 0
}

// RenderXray builds the Xray config: one localhost SOCKS inbound per
// Xray-engine server, each routed 1:1 to that server's outbound. Returns
// (nil, nil) when no server needs Xray.
func RenderXray(in *RenderInput) ([]byte, error) {
	servers := XrayServers(in)
	if len(servers) == 0 {
		return nil, nil
	}
	if err := in.validate(); err != nil {
		return nil, err
	}

	var inbounds, outbounds []jsonObj
	var routingRules []jsonObj

	for i, s := range servers {
		inTag := "in-" + s.ID
		outTag := "out-" + s.ID
		inbounds = append(inbounds, jsonObj{
			"tag":      inTag,
			"listen":   TestInAddress,
			"port":     bridgePort(i),
			"protocol": "socks",
			"settings": jsonObj{"udp": true, "auth": "noauth"},
		})
		o, err := xrayOutbound(s, outTag)
		if err != nil {
			return nil, err
		}
		outbounds = append(outbounds, o)
		routingRules = append(routingRules, jsonObj{
			"type":        "field",
			"inboundTag":  []string{inTag},
			"outboundTag": outTag,
		})
	}

	cfg := jsonObj{
		"log":       jsonObj{"loglevel": firstNonEmptyStr(in.LogLevel, "warning")},
		"inbounds":  inbounds,
		"outbounds": outbounds,
		"routing":   jsonObj{"rules": routingRules},
	}
	return json.MarshalIndent(cfg, "", "  ")
}

// xrayOutbound builds an Xray outbound. Only the protocols/transports we
// route through Xray need full coverage here; today that is vless/vmess/
// trojan over xhttp, but the builder handles the common
// stream settings generally. Anything else is an error: EngineFor never
// sends it here, and an outbound without settings fails the whole config.
func xrayOutbound(s *model.ServerProfile, tag string) (jsonObj, error) {
	o := jsonObj{"tag": tag, "protocol": string(s.Protocol)}

	switch s.Protocol {
	case model.ProtocolVLESS:
		user := jsonObj{"id": s.UUID, "encryption": "none"}
		if s.Flow != "" {
			user["flow"] = s.Flow
		}
		o["settings"] = jsonObj{"vnext": []jsonObj{{
			"address": s.Server, "port": s.Port, "users": []jsonObj{user},
		}}}
	case model.ProtocolVMess:
		o["settings"] = jsonObj{"vnext": []jsonObj{{
			"address": s.Server, "port": s.Port,
			"users": []jsonObj{{"id": s.UUID, "alterId": s.AlterID, "security": firstNonEmptyStr(s.Security, "auto")}},
		}}}
	case model.ProtocolTrojan:
		o["settings"] = jsonObj{"servers": []jsonObj{{
			"address": s.Server, "port": s.Port, "password": s.Password,
		}}}
	default:
		return nil, fmt.Errorf("server %q: Xray cannot run protocol %q", s.Name, s.Protocol)
	}

	stream, err := xrayStream(s)
	if err != nil {
		return nil, err
	}
	o["streamSettings"] = stream
	return o, nil
}

func xrayStream(s *model.ServerProfile) (jsonObj, error) {
	network := firstNonEmptyStr(s.Transport.Type, "tcp")
	stream := jsonObj{"network": network}

	switch network {
	case "tcp":
	case "xhttp":
		xh := jsonObj{"mode": firstNonEmptyStr(s.Transport.Mode, "auto")}
		if s.Transport.Path != "" {
			xh["path"] = s.Transport.Path
		}
		if s.Transport.Host != "" {
			xh["host"] = s.Transport.Host
		}
		stream["xhttpSettings"] = xh
	case "ws":
		ws := jsonObj{}
		if s.Transport.Path != "" {
			ws["path"] = s.Transport.Path
		}
		if s.Transport.Host != "" {
			ws["headers"] = jsonObj{"Host": s.Transport.Host}
		}
		stream["wsSettings"] = ws
	case "grpc":
		stream["grpcSettings"] = jsonObj{"serviceName": s.Transport.ServiceName}
	case "httpupgrade":
		hu := jsonObj{}
		if s.Transport.Path != "" {
			hu["path"] = s.Transport.Path
		}
		if s.Transport.Host != "" {
			hu["host"] = s.Transport.Host
		}
		stream["httpupgradeSettings"] = hu
	default:
		return nil, fmt.Errorf("server %q: Xray cannot run transport %q", s.Name, network)
	}

	switch {
	case s.TLS.Enabled && s.TLS.Reality != nil:
		// Reality must be rendered as Reality. Falling through to plain TLS
		// performs an ordinary handshake with the decoy site named by the SNI
		// and then sends it the proxy request, UUID included.
		reality := jsonObj{
			"fingerprint": firstNonEmptyStr(s.TLS.Fingerprint, "chrome"),
			"publicKey":   s.TLS.Reality.PublicKey,
			"shortId":     s.TLS.Reality.ShortID,
		}
		if s.TLS.SNI != "" {
			reality["serverName"] = s.TLS.SNI
		}
		if s.TLS.Reality.SpiderX != "" {
			reality["spiderX"] = s.TLS.Reality.SpiderX
		}
		stream["security"] = "reality"
		stream["realitySettings"] = reality
	case s.TLS.Enabled:
		stream["security"] = "tls"
		tls := jsonObj{}
		if s.TLS.SNI != "" {
			tls["serverName"] = s.TLS.SNI
		}
		if len(s.TLS.ALPN) > 0 {
			tls["alpn"] = s.TLS.ALPN
		}
		if s.TLS.Fingerprint != "" {
			tls["fingerprint"] = s.TLS.Fingerprint
		}
		// A `pcs=` pin marks a domain-fronted server: it connects to a real CDN
		// edge but advertises a decoy SNI (some other well-known public CDN
		// name) that the presented certificate's SAN never covers, so standard
		// hostname verification always fails. The link relies on the pin to
		// verify instead — but Xray 24.12.31 cannot do pin-only verification
		// here: it checks hostname *before* the pin (so insecure=0 fails on the
		// SAN mismatch), and the decoy-SNI edge load-balances between an RSA and
		// an ECDSA certificate, so a single pin matches only ~half the dials
		// (verified on-device: link pin = the RSA cert, but a chrome-fingerprint
		// dial usually gets the ECDSA one). The only reliable connect is to skip
		// hostname verification; the pin is recorded on the profile but not
		// emitted, since sending it would reject the mismatching dials.
		if s.TLS.Insecure || s.TLS.PinnedPeerCertSha256 != "" {
			tls["allowInsecure"] = true
		}
		stream["tlsSettings"] = tls
	}
	return stream, nil
}
