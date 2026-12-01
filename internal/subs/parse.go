// Package subs parses V2Ray-family share links and subscription payloads
// into normalized model.ServerProfile values.
package subs

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/model"
)

// ParseLink parses a single share link URI. Unknown query parameters are
// ignored; structurally broken links, and links whose fields an engine would
// reject, return an error so callers can skip them with a report instead of
// failing a whole subscription (or, later, a whole engine config).
func ParseLink(raw string) (*model.ServerProfile, error) {
	raw = strings.TrimSpace(raw)
	// The scheme is cut here, once, so every sub-parser sees the same
	// scheme-less remainder however the scheme was capitalised.
	scheme, rest, ok := strings.Cut(raw, "://")
	if !ok {
		return nil, fmt.Errorf("not a share link: no scheme")
	}
	scheme = strings.ToLower(scheme)

	var (
		p   *model.ServerProfile
		err error
	)
	switch scheme {
	case "vmess":
		p, err = parseVMess(rest)
	case "vless":
		p, err = parseVLESS(rest)
	case "trojan":
		p, err = parseTrojan(rest)
	case "ss":
		p, err = parseShadowsocks(rest)
	case "hysteria2", "hy2":
		p, err = parseHysteria2(rest)
	case "tuic":
		p, err = parseTUIC(rest)
	case "socks", "socks5", "socks5h":
		p, err = parseSOCKS(rest)
	default:
		return nil, fmt.Errorf("unsupported scheme %q", truncate(scheme, 16))
	}
	if err == nil {
		err = checkProfile(p)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", scheme, scrubError(err))
	}

	p.Raw = raw
	if p.Name == "" {
		p.Name = fmt.Sprintf("%s:%d", p.Server, p.Port)
	}
	p.ID = p.ComputeID()
	return p, nil
}

func parseVLESS(rest string) (*model.ServerProfile, error) {
	l, err := splitLink(rest, false)
	if err != nil {
		return nil, err
	}
	if l.user == "" {
		return nil, fmt.Errorf("missing uuid")
	}
	p := &model.ServerProfile{
		Protocol: model.ProtocolVLESS,
		Server:   l.host,
		Port:     l.portOr(443),
		UUID:     unescape(l.user),
		Flow:     l.query.Get("flow"),
		Name:     l.name,
	}
	p.Transport, err = transportFromQuery(l.query)
	if err != nil {
		return nil, err
	}
	p.TLS = tlsFromQuery(l.query, l.host)
	return p, nil
}

func parseTrojan(rest string) (*model.ServerProfile, error) {
	l, err := splitLink(rest, false)
	if err != nil {
		return nil, err
	}
	if l.user == "" {
		return nil, fmt.Errorf("missing password")
	}
	p := &model.ServerProfile{
		Protocol: model.ProtocolTrojan,
		Server:   l.host,
		Port:     l.portOr(443),
		Password: unescape(l.user),
		Name:     l.name,
	}
	p.Transport, err = transportFromQuery(l.query)
	if err != nil {
		return nil, err
	}
	p.TLS = tlsFromQuery(l.query, l.host)
	// Trojan is TLS by definition unless the link explicitly disables it.
	if l.query.Get("security") == "" {
		p.TLS.Enabled = true
		if p.TLS.SNI == "" {
			p.TLS.SNI = l.host
		}
	}
	return p, nil
}

func parseHysteria2(rest string) (*model.ServerProfile, error) {
	l, err := splitLink(rest, false)
	if err != nil {
		return nil, err
	}
	p := &model.ServerProfile{
		Protocol:     model.ProtocolHysteria2,
		Server:       l.host,
		Port:         l.portOr(443),
		Password:     unescape(l.user),
		Name:         l.name,
		ObfsType:     strings.ToLower(l.query.Get("obfs")),
		ObfsPassword: l.query.Get("obfs-password"),
	}
	p.TLS = tlsFromQuery(l.query, l.host)
	p.TLS.Enabled = true // QUIC-based: TLS is mandatory
	if p.TLS.SNI == "" {
		p.TLS.SNI = l.host
	}
	return p, nil
}

func parseTUIC(rest string) (*model.ServerProfile, error) {
	l, err := splitLink(rest, false)
	if err != nil {
		return nil, err
	}
	if !l.hasUser {
		return nil, fmt.Errorf("missing uuid:password")
	}
	// Some exporters percent-encode the separator too (uuid%3Apassword).
	uuid, pass, ok := strings.Cut(l.user, ":")
	if !ok {
		uuid, pass, _ = strings.Cut(unescape(l.user), ":")
	} else {
		uuid, pass = unescape(uuid), unescape(pass)
	}
	p := &model.ServerProfile{
		Protocol:          model.ProtocolTUIC,
		Server:            l.host,
		Port:              l.portOr(443),
		UUID:              uuid,
		Password:          pass,
		Name:              l.name,
		CongestionControl: strings.ToLower(l.query.Get("congestion_control")),
		UDPRelayMode:      strings.ToLower(l.query.Get("udp_relay_mode")),
	}
	p.TLS = tlsFromQuery(l.query, l.host)
	p.TLS.Enabled = true // QUIC-based: TLS is mandatory
	if p.TLS.SNI == "" {
		p.TLS.SNI = l.host
	}
	return p, nil
}

// parseSOCKS handles SOCKS5 proxy links. Auth is optional and appears either
// as plain userinfo (socks://user:pass@host:port) or, as most clients export
// it, as one base64 blob (socks://base64(user:pass)@host:port).
func parseSOCKS(rest string) (*model.ServerProfile, error) {
	l, err := splitLink(rest, false)
	if err != nil {
		return nil, err
	}
	p := &model.ServerProfile{
		Protocol:  model.ProtocolSOCKS,
		Server:    l.host,
		Port:      l.portOr(1080),
		Name:      l.name,
		Transport: model.Transport{Type: "tcp"},
	}
	if user, pass, ok := strings.Cut(l.user, ":"); ok {
		p.Username, p.Password = unescape(user), unescape(pass)
	} else if l.user != "" {
		p.Username = unescape(l.user)
		if decoded, err := decodeBase64Loose(p.Username); err == nil {
			if user, pass, ok := strings.Cut(string(decoded), ":"); ok {
				p.Username, p.Password = user, pass
			}
		}
	}
	return p, nil
}

// link is a share URI taken apart by hand. net/url is deliberately not used
// for the authority: base64 userinfo legitimately contains '/', '+' and '=',
// which url.Parse reads as the start of the path (silently yielding the
// wrong host), and a literal '%' in the display name makes it fail outright.
type link struct {
	user    string // raw userinfo, still percent-encoded
	hasUser bool
	host    string // IPv6 literals without brackets
	port    int    // 0 when the link has none
	query   url.Values
	name    string // decoded fragment
}

func (l *link) portOr(def int) int {
	if l.port != 0 {
		return l.port
	}
	return def
}

// splitLink splits the part of a share link after "scheme://" into
// userinfo, host, port, query and name. lastAt selects the final '@' as the
// userinfo separator, for inputs known to carry no query (decoded legacy
// shadowsocks); otherwise the first '@' followed by something shaped like
// host[:port] wins, so an '@' inside a query value is not mistaken for it.
func splitLink(rest string, lastAt bool) (*link, error) {
	l := &link{}
	rest, l.name = cutFragment(rest)

	at := -1
	if lastAt {
		at = strings.LastIndexByte(rest, '@')
	} else {
		for i := 0; i < len(rest); i++ {
			if rest[i] == '@' && looksLikeHostPort(authorityOf(rest[i+1:])) {
				at = i
				break
			}
		}
		// No well-formed candidate: only treat the link as having userinfo if
		// an '@' precedes any path or query, and let host parsing report why.
		if at < 0 {
			if i := strings.LastIndexByte(authorityOf(rest), '@'); i >= 0 {
				at = i
			}
		}
	}
	if at >= 0 {
		l.user, l.hasUser = rest[:at], true
		rest = rest[at+1:]
	}

	authority := authorityOf(rest)
	var err error
	if l.host, l.port, err = parseHostPort(authority); err != nil {
		return nil, err
	}
	if _, query, ok := strings.Cut(rest[len(authority):], "?"); ok {
		// Malformed pairs are dropped, as url.URL.Query does.
		l.query, _ = url.ParseQuery(query)
	}
	if l.query == nil {
		l.query = url.Values{}
	}
	return l, nil
}

// cutFragment removes the trailing "#name" and decodes it leniently: names
// are free text and routinely contain a bare '%' ("Sale 50% off").
func cutFragment(s string) (rest, name string) {
	i := strings.LastIndexByte(s, '#')
	if i < 0 {
		return s, ""
	}
	return s[:i], unescape(s[i+1:])
}

// authorityOf returns s up to the first path or query delimiter.
func authorityOf(s string) string {
	if i := strings.IndexAny(s, "/?"); i >= 0 {
		return s[:i]
	}
	return s
}

func looksLikeHostPort(s string) bool {
	host, port, ok := cutHostPort(s)
	if !ok || host == "" {
		return false
	}
	for i := 0; i < len(port); i++ {
		if port[i] < '0' || port[i] > '9' {
			return false
		}
	}
	return true
}

// cutHostPort splits "host", "host:port" or "[v6]:port" without validating
// the port. ok is false when s cannot be an authority at all.
func cutHostPort(s string) (host, port string, ok bool) {
	if strings.HasPrefix(s, "[") {
		end := strings.IndexByte(s, ']')
		if end < 0 {
			return "", "", false
		}
		host, s = s[1:end], s[end+1:]
		if s != "" && s[0] != ':' {
			return "", "", false
		}
		return host, strings.TrimPrefix(s, ":"), !strings.ContainsAny(host, "@/?#[] \t")
	}
	host, port, _ = strings.Cut(s, ":")
	if strings.ContainsAny(host, "@/?#[] \t") || strings.Contains(port, ":") {
		return "", "", false
	}
	return host, port, true
}

func parseHostPort(s string) (string, int, error) {
	host, portStr, ok := cutHostPort(s)
	if !ok || host == "" {
		return "", 0, fmt.Errorf("missing or malformed host")
	}
	if portStr == "" {
		return host, 0, nil
	}
	port, err := parsePort(portStr)
	if err != nil {
		return "", 0, err
	}
	return host, port, nil
}

// parsePort accepts only a plain decimal in 1..65535. strconv (not Sscanf)
// so "443abc" and "-5" are errors rather than 443 and -5.
func parsePort(s string) (int, error) {
	port, err := strconv.Atoi(s)
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("invalid port %q", truncate(s, 16))
	}
	return port, nil
}

// transportFromQuery maps the common `type=` family of query params used by
// vless/trojan links, including xhttp.
func transportFromQuery(q url.Values) (model.Transport, error) {
	t := model.Transport{Type: strings.ToLower(q.Get("type"))}
	switch t.Type {
	case "", "tcp", "raw":
		// Neither renderer emits the HTTP header camouflage; rendering it as
		// plain TCP would produce a server that never connects.
		if strings.EqualFold(q.Get("headerType"), "http") {
			return t, fmt.Errorf("unsupported transport: tcp+http obfuscation")
		}
		t.Type = "tcp"
	case "ws", "httpupgrade":
		t.Path = q.Get("path")
		t.Host = q.Get("host")
	case "grpc":
		t.ServiceName = firstNonEmpty(q.Get("serviceName"), q.Get("path"))
	case "xhttp", "splithttp":
		t.Type = "xhttp"
		t.Path = q.Get("path")
		t.Host = q.Get("host")
		t.Mode = strings.ToLower(firstNonEmpty(q.Get("mode"), "auto"))
	default:
		return t, fmt.Errorf("unsupported transport %q", truncate(t.Type, 16))
	}
	return t, nil
}

func tlsFromQuery(q url.Values, defaultSNI string) model.TLSOptions {
	security := strings.ToLower(q.Get("security"))
	// "xtls" is the pre-Vision name; such links still mean a TLS server.
	if security == "xtls" {
		security = "tls"
	}
	tls := model.TLSOptions{
		Enabled:     security == "tls" || security == "reality",
		SNI:         firstNonEmpty(q.Get("sni"), q.Get("peer")),
		Fingerprint: strings.ToLower(q.Get("fp")),
		Insecure: isTruthy(q.Get("insecure")) || isTruthy(q.Get("allowInsecure")) ||
			isTruthy(q.Get("allow_insecure")),
		PinnedPeerCertSha256: firstNonEmpty(q.Get("pcs"), q.Get("pinnedPeerCertSha256")),
	}
	if alpn := q.Get("alpn"); alpn != "" {
		tls.ALPN = strings.Split(alpn, ",")
	}
	if security == "reality" {
		tls.Reality = &model.Reality{
			PublicKey: q.Get("pbk"),
			ShortID:   q.Get("sid"),
			SpiderX:   q.Get("spx"),
		}
	}
	if tls.Enabled && tls.SNI == "" {
		tls.SNI = defaultSNI
	}
	return tls
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func isTruthy(s string) bool {
	return s == "1" || strings.EqualFold(s, "true")
}

// unescape percent-decodes s, returning it unchanged when it is not valid
// percent-encoding ('+' is kept literal, unlike in a query).
func unescape(s string) string {
	if decoded, err := url.PathUnescape(s); err == nil {
		return decoded
	}
	return s
}

// decodeBase64Loose decodes base64 that may use either alphabet, arbitrary
// line breaks, and missing padding — all common in the wild.
func decodeBase64Loose(s string) ([]byte, error) {
	s = strings.Map(func(r rune) rune {
		switch r {
		case '\n', '\r', ' ', '\t':
			return -1
		}
		return r
	}, s)
	s = strings.TrimRight(s, "=")
	for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			return b, nil
		}
	}
	return nil, fmt.Errorf("invalid base64")
}

// scrubError strips the URL from a *url.Error. net/url and net/http embed the
// full URL in their errors, and for a share link or a subscription address
// that URL is the credential.
func scrubError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// truncate shortens s to at most n runes, never splitting one.
func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	i := 0
	for ; n > 0; n-- {
		_, size := utf8.DecodeRuneInString(s[i:])
		i += size
	}
	return s[:i] + "…"
}
