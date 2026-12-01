// Package model holds the shared domain types for Resberry VPN.
// internal/subs produces ServerProfile values from share links and
// subscriptions; internal/core consumes them to render engine configs.
package model

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

type Protocol string

const (
	ProtocolVMess       Protocol = "vmess"
	ProtocolVLESS       Protocol = "vless"
	ProtocolTrojan      Protocol = "trojan"
	ProtocolShadowsocks Protocol = "shadowsocks"
	ProtocolHysteria2   Protocol = "hysteria2"
	ProtocolTUIC        Protocol = "tuic"
	ProtocolSOCKS       Protocol = "socks"
)

// Engine selects which core executes a server's outbound. Empty or
// EngineAuto means the capability matrix decides (internal/core).
type Engine string

const (
	EngineAuto    Engine = ""
	EngineSingbox Engine = "sing-box"
	EngineXray    Engine = "xray"
)

// Transport describes the stream transport of a proxy protocol.
type Transport struct {
	// Type is one of "", "tcp", "ws", "grpc", "httpupgrade", "xhttp".
	// Empty means plain TCP.
	Type        string `json:"type,omitempty"`
	Path        string `json:"path,omitempty"`
	Host        string `json:"host,omitempty"`         // Host header for ws/httpupgrade/xhttp
	ServiceName string `json:"service_name,omitempty"` // grpc
	Mode        string `json:"mode,omitempty"`         // xhttp: auto|packet-up|stream-up|stream-one
}

type Reality struct {
	PublicKey string `json:"public_key"` // base64url (unpadded) X25519 key
	ShortID   string `json:"short_id,omitempty"`
	// SpiderX is the link's `spx=` crawl path. Only Xray uses it; it is not
	// part of the endpoint identity (ComputeID).
	SpiderX string `json:"spider_x,omitempty"`
}

type TLSOptions struct {
	Enabled     bool     `json:"enabled,omitempty"`
	SNI         string   `json:"sni,omitempty"`
	ALPN        []string `json:"alpn,omitempty"`
	Insecure    bool     `json:"insecure,omitempty"`
	Fingerprint string   `json:"fingerprint,omitempty"` // uTLS fingerprint, e.g. "chrome"
	Reality     *Reality `json:"reality,omitempty"`

	// PinnedPeerCertSha256 is the SHA-256 certificate pin from a link's `pcs=`
	// parameter, stored as given (hex, possibly comma-separated). Its presence
	// marks a domain-fronted server that advertises a decoy SNI the certificate
	// never covers. The engines here cannot verify by pin alone, so the
	// renderers treat it as "skip hostname verification" and do not emit the
	// pin itself (see render_xray.go for why).
	PinnedPeerCertSha256 string `json:"pinned_peer_cert_sha256,omitempty"`
}

// ServerProfile is the normalized form of one proxy server, regardless of
// which URI scheme or subscription format it came from.
type ServerProfile struct {
	ID             string   `json:"id"`
	SubscriptionID string   `json:"subscription_id,omitempty"`
	Name           string   `json:"name"`
	Protocol       Protocol `json:"protocol"`
	Server         string   `json:"server"`
	Port           int      `json:"port"`

	UUID     string `json:"uuid,omitempty"`     // vmess, vless, tuic
	Username string `json:"username,omitempty"` // socks
	Password string `json:"password,omitempty"` // trojan, ss, hysteria2, tuic, socks
	Method   string `json:"method,omitempty"`   // ss cipher
	Flow     string `json:"flow,omitempty"`     // vless (xtls-rprx-vision)
	AlterID  int    `json:"alter_id,omitempty"` // vmess
	Security string `json:"security,omitempty"` // vmess encryption ("auto", "aes-128-gcm", …)

	Transport Transport  `json:"transport"`
	TLS       TLSOptions `json:"tls"`

	// Hysteria2 obfuscation.
	ObfsType     string `json:"obfs_type,omitempty"`
	ObfsPassword string `json:"obfs_password,omitempty"`

	// TUIC extras.
	CongestionControl string `json:"congestion_control,omitempty"`
	UDPRelayMode      string `json:"udp_relay_mode,omitempty"`

	Engine Engine `json:"engine,omitempty"` // user override; empty = auto
	Raw    string `json:"raw,omitempty"`    // original URI, for re-export/debug
}

// Credential returns the identity secret used for deduplication.
func (p *ServerProfile) Credential() string {
	if p.UUID != "" {
		return p.UUID
	}
	return p.Password
}

// ComputeID derives the stable dedup key. It must hash every field that makes
// two servers a genuinely different endpoint — not just host:port:credential.
// CDN-based subscriptions routinely front many country exits behind ONE
// uuid + host:port, distinguished only by SNI/host/path (e.g. ten servers on
// cdn.example.com:443 differing only by sni=<country>.example.net).
// Hashing just host:port:uuid collapsed all of them to one row. Name and Raw
// are excluded so a rename or query-param reordering doesn't fork identity.
func (p *ServerProfile) ComputeID() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s|%s|%d|%s|%s|%s|%s",
		p.Protocol, p.Server, p.Port, p.Credential(), p.Method, p.Flow, p.Security)
	fmt.Fprintf(&b, "|%s|%s|%s|%s|%s",
		p.Transport.Type, p.Transport.Host, p.Transport.Path, p.Transport.ServiceName, p.Transport.Mode)
	fmt.Fprintf(&b, "|%v|%s|%s|%s",
		p.TLS.Enabled, p.TLS.SNI, p.TLS.Fingerprint, strings.Join(p.TLS.ALPN, ","))
	if p.TLS.Reality != nil {
		fmt.Fprintf(&b, "|%s|%s", p.TLS.Reality.PublicKey, p.TLS.Reality.ShortID)
	}
	// Appended only when set so servers without a pin keep their existing ID
	// (no one-time orphaning on upgrade); a pin genuinely changes the endpoint
	// identity, so pinned CDN fronts don't collapse together.
	if p.TLS.PinnedPeerCertSha256 != "" {
		fmt.Fprintf(&b, "|pcs:%s", p.TLS.PinnedPeerCertSha256)
	}
	if p.Username != "" {
		fmt.Fprintf(&b, "|user:%s", p.Username)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])[:12]
}

// Tag is the outbound tag used across both engines and the Clash API.
func (p *ServerProfile) Tag() string {
	return "srv-" + p.ID
}
