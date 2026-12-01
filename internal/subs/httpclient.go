package subs

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// A subscription URL is user-supplied and its server is a third party, yet
// the fetch runs inside the gateway: with root, next to the panel, the Clash
// API and the management LAN. The guards below stop a subscription (or a
// redirect it answers with) from being used to reach those.

// NewHTTPClient returns a client for fetching subscriptions. With a nil
// proxyURL it connects directly and refuses, at dial time and so after DNS
// resolution, any loopback, link-local or unspecified address. With a
// proxyURL (the local tunnel's HTTP proxy) every request goes through that
// proxy; the dial-time check cannot apply, since the only thing dialed is the
// proxy itself on loopback, so requests naming such an address literally are
// refused before they are handed to the proxy.
func NewHTTPClient(proxyURL *url.URL) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	tr := &http.Transport{
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
		ForceAttemptHTTP2:     true,
		// One request per refresh, minutes apart: nothing to keep alive.
		DisableKeepAlives: true,
	}
	if proxyURL == nil {
		dialer.Control = refuseLocalDial
	} else {
		tr.Proxy = func(req *http.Request) (*url.URL, error) {
			if isLocalHost(req.URL.Hostname()) {
				return nil, errLocalDestination
			}
			return proxyURL, nil
		}
	}
	tr.DialContext = dialer.DialContext
	return &http.Client{Transport: tr, Timeout: 30 * time.Second}
}

var errLocalDestination = errors.New("refusing to connect to a loopback or link-local address")

// refuseLocalDial is a net.Dialer Control hook. It sees the address actually
// being connected to, so it also covers hostnames that resolve to one.
func refuseLocalDial(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		host = address
	}
	if ip := parseIP(host); ip != nil && isLocalIP(ip) {
		return errLocalDestination
	}
	return nil
}

// redirectPolicy caps the redirect chain and refuses to follow a redirect
// from a public origin into loopback, link-local, unspecified or private
// address space. A subscription the user deliberately hosts on such an
// address (originInternal) may redirect within it. resolve says whether
// hostnames can be resolved locally; through a proxy they cannot (the proxy
// resolves them, and local DNS may be poisoned), so only literals are judged.
func redirectPolicy(originInternal, resolve bool) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) > maxRedirects {
			return errors.New("too many redirects")
		}
		if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
			return errors.New("redirect to a non-http URL refused")
		}
		if !originInternal && isInternalHost(req.Context(), req.URL.Hostname(), resolve) {
			return errors.New("redirect to a private address refused")
		}
		return nil
	}
}

// usesProxy reports whether the client would send req through a proxy.
func usesProxy(client *http.Client, req *http.Request) bool {
	rt := client.Transport
	if rt == nil {
		rt = http.DefaultTransport
	}
	tr, ok := rt.(*http.Transport)
	if !ok || tr.Proxy == nil {
		return false
	}
	proxy, err := tr.Proxy(req)
	return err == nil && proxy != nil
}

// lookupIP is swapped out in tests.
var lookupIP = func(ctx context.Context, host string) ([]net.IPAddr, error) {
	return net.DefaultResolver.LookupIPAddr(ctx, host)
}

// isInternalHost reports whether host is, or (when resolve is set) resolves
// to, a loopback, link-local, unspecified or private address. A name that
// does not resolve is not internal: the request will simply fail.
func isInternalHost(ctx context.Context, host string, resolve bool) bool {
	if isLocalHost(host) {
		return true
	}
	if ip := parseIP(host); ip != nil {
		return ip.IsPrivate()
	}
	if !resolve {
		return false
	}
	addrs, err := lookupIP(ctx, host)
	if err != nil {
		return false
	}
	for _, a := range addrs {
		if isLocalIP(a.IP) || a.IP.IsPrivate() {
			return true
		}
	}
	return false
}

// isLocalHost judges a host by its spelling alone: a literal loopback,
// link-local or unspecified address, or a localhost name.
func isLocalHost(host string) bool {
	if ip := parseIP(host); ip != nil {
		return isLocalIP(ip)
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	return host == "localhost" || strings.HasSuffix(host, ".localhost")
}

func isLocalIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsUnspecified() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast()
}

// parseIP parses an IP literal, tolerating an IPv6 zone ("fe80::1%eth0").
func parseIP(host string) net.IP {
	host, _, _ = strings.Cut(host, "%")
	return net.ParseIP(host)
}
