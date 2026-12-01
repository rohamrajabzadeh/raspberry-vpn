package subs

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/model"
)

// The engines validate a config as a whole: one outbound with a value they
// do not know (a cipher, a flow, a malformed key) makes `sing-box check` or
// `xray -test` reject the entire file, taking every other server down with
// it. checkProfile therefore refuses such links at import time. The accepted
// sets below are what sing-box 1.12 / Xray 24.12 accept, verified with the
// real binaries.

var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$|^[0-9a-fA-F]{32}$`)

var (
	shadowsocksMethods = set(
		"none",
		"aes-128-gcm", "aes-192-gcm", "aes-256-gcm",
		"chacha20-ietf-poly1305", "xchacha20-ietf-poly1305",
		"2022-blake3-aes-128-gcm", "2022-blake3-aes-256-gcm", "2022-blake3-chacha20-poly1305",
		"aes-128-ctr", "aes-192-ctr", "aes-256-ctr",
		"aes-128-cfb", "aes-192-cfb", "aes-256-cfb",
		"rc4-md5", "chacha20-ietf", "xchacha20",
	)
	// Key size in bytes of each SS2022 method's base64 pre-shared key.
	shadowsocks2022KeyLen = map[string]int{
		"2022-blake3-aes-128-gcm":       16,
		"2022-blake3-aes-256-gcm":       32,
		"2022-blake3-chacha20-poly1305": 32,
	}
	vmessSecurities   = set("auto", "none", "zero", "aes-128-gcm", "chacha20-poly1305", "aes-128-cfb")
	tuicCongestion    = set("", "cubic", "new_reno", "bbr")
	tuicUDPRelayModes = set("", "native", "quic")
	xhttpModes        = set("auto", "packet-up", "stream-up", "stream-one")
	// uTLS fingerprints known to both engines.
	fingerprints = set("", "chrome", "firefox", "edge", "safari", "360", "qq", "ios", "android", "random", "randomized")
)

func set(values ...string) map[string]bool {
	m := make(map[string]bool, len(values))
	for _, v := range values {
		m[v] = true
	}
	return m
}

// checkProfile validates the enumerated and structured fields of a freshly
// parsed profile, normalizing the few with more than one accepted spelling.
// Error messages never echo credentials.
func checkProfile(p *model.ServerProfile) error {
	if p.Server == "" {
		return fmt.Errorf("missing host")
	}
	if p.Port < 1 || p.Port > 65535 {
		return fmt.Errorf("invalid port %d", p.Port)
	}

	switch p.Protocol {
	case model.ProtocolVMess:
		if !uuidRE.MatchString(p.UUID) {
			return fmt.Errorf("id is not a UUID")
		}
		if !vmessSecurities[p.Security] {
			return fmt.Errorf("unsupported vmess security %q", truncate(p.Security, 24))
		}
		if p.AlterID < 0 || p.AlterID > 65535 {
			return fmt.Errorf("invalid alterId %d", p.AlterID)
		}
	case model.ProtocolVLESS:
		if !uuidRE.MatchString(p.UUID) {
			return fmt.Errorf("id is not a UUID")
		}
		if p.Flow != "" && p.Flow != "xtls-rprx-vision" {
			return fmt.Errorf("unsupported flow %q", truncate(p.Flow, 32))
		}
	case model.ProtocolTrojan:
		if p.Password == "" {
			return fmt.Errorf("missing password")
		}
	case model.ProtocolShadowsocks:
		if err := checkShadowsocks(p); err != nil {
			return err
		}
	case model.ProtocolHysteria2:
		switch p.ObfsType {
		case "":
		case "salamander":
			if p.ObfsPassword == "" {
				return fmt.Errorf("salamander obfs needs obfs-password")
			}
		default:
			return fmt.Errorf("unsupported obfs %q", truncate(p.ObfsType, 24))
		}
	case model.ProtocolTUIC:
		if !uuidRE.MatchString(p.UUID) {
			return fmt.Errorf("id is not a UUID")
		}
		if !tuicCongestion[p.CongestionControl] {
			return fmt.Errorf("unsupported congestion_control %q", truncate(p.CongestionControl, 24))
		}
		if !tuicUDPRelayModes[p.UDPRelayMode] {
			return fmt.Errorf("unsupported udp_relay_mode %q", truncate(p.UDPRelayMode, 24))
		}
	}

	if p.Transport.Type == "xhttp" && !xhttpModes[p.Transport.Mode] {
		return fmt.Errorf("unsupported xhttp mode %q", truncate(p.Transport.Mode, 24))
	}
	if !fingerprints[p.TLS.Fingerprint] {
		return fmt.Errorf("unsupported fingerprint %q", truncate(p.TLS.Fingerprint, 24))
	}
	if p.TLS.Reality != nil {
		return checkReality(p.TLS.Reality)
	}
	return nil
}

func checkShadowsocks(p *model.ServerProfile) error {
	if !shadowsocksMethods[p.Method] {
		return fmt.Errorf("unsupported method %q", truncate(p.Method, 32))
	}
	if p.Password == "" && p.Method != "none" {
		return fmt.Errorf("missing password")
	}
	if want, ok := shadowsocks2022KeyLen[p.Method]; ok {
		// One key, or "serverKey:userKey" for multi-user servers.
		for _, key := range strings.Split(p.Password, ":") {
			raw, err := base64.StdEncoding.DecodeString(key)
			if err != nil || len(raw) != want {
				return fmt.Errorf("%s key must be base64 of %d bytes", p.Method, want)
			}
		}
	}
	return nil
}

// checkReality requires a 32-byte X25519 public key and a hex short id of at
// most 8 bytes. The key is stored unpadded base64url, the only spelling both
// engines take.
func checkReality(r *model.Reality) error {
	if r.PublicKey == "" {
		return fmt.Errorf("reality: missing public key (pbk)")
	}
	key, err := decodeBase64Loose(r.PublicKey)
	if err != nil || len(key) != 32 {
		return fmt.Errorf("reality: public key (pbk) must be base64url of 32 bytes")
	}
	r.PublicKey = base64.RawURLEncoding.EncodeToString(key)

	// An odd-length or over-long short id is fatal to both engines.
	if _, err := hex.DecodeString(r.ShortID); err != nil || len(r.ShortID) > 16 {
		return fmt.Errorf("reality: short id (sid) must be up to 16 hex characters")
	}
	return nil
}
