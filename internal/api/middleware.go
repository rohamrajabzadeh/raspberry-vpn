package api

import (
	"context"
	"net"
	"net/http"
	"os"
	"strings"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/auth"
)

type ctxKey string

const ctxUser ctxKey = "user"

// requireAuth validates the session JWT from the HttpOnly cookie and injects
// the username into the request context.
func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, ok := s.authUser(r)
		if !ok {
			writeErr(w, http.StatusUnauthorized, "unauthorized", "authentication required")
			return
		}
		ctx := context.WithValue(r.Context(), ctxUser, user)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// authUser returns the authenticated username from the session cookie. A
// token is accepted only for the current admin user and the current session
// epoch, so logging out or changing the password revokes it.
func (s *Server) authUser(r *http.Request) (string, bool) {
	c, err := r.Cookie(auth.CookieName)
	if err != nil {
		return "", false
	}
	user, epoch, err := s.tokens.Verify(c.Value)
	if err != nil {
		return "", false
	}
	s.authMu.RLock()
	current, admin := s.cfg.SessionEpoch, s.cfg.AdminUser
	s.authMu.RUnlock()
	if epoch != current || user != admin {
		return "", false
	}
	return user, true
}

// securityHeaders sets conservative response headers on every request: block
// MIME sniffing, deny framing, limit referrer leakage, and a same-origin CSP
// for a self-contained SPA (inline styles are needed for chart geometry).
func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Content-Security-Policy",
			"default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; "+
				"font-src 'self'; connect-src 'self'; object-src 'none'; form-action 'self'; "+
				"frame-ancestors 'none'; base-uri 'self'")
		if s.cfg.PanelTLS {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

// noStore keeps API responses (server lists, the WiFi passphrase) out of
// browser and intermediary caches.
func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// hostGuard rejects requests whose Host header is not a name this device
// answers to. Without it a web page can rebind its own hostname to the
// gateway's address and script the panel's login endpoint from the admin's
// browser as if it were same-origin.
func (s *Server) hostGuard(next http.Handler) http.Handler {
	hostname, _ := os.Hostname()
	hostname = strings.ToLower(hostname)
	allowed := map[string]bool{"localhost": true}
	if hostname != "" {
		for _, suffix := range []string{"", ".local", ".lan", ".home", ".home.arpa", ".internal"} {
			allowed[hostname+suffix] = true
		}
	}
	for _, h := range s.cfg.PanelHosts {
		allowed[strings.ToLower(strings.TrimSpace(h))] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		host = strings.ToLower(strings.Trim(host, "[]"))
		if net.ParseIP(host) == nil && !allowed[host] {
			writeErr(w, http.StatusMisdirectedRequest, "bad_host",
				"this panel is not served under that host name; open it by IP address, or add the name to panel_hosts in config.yaml")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// requireCSRFHeader enforces a custom header on mutating requests. A
// cross-site page cannot set it without a CORS preflight, which this server
// never approves; with SameSite=Strict cookies that is two independent
// barriers against cross-site requests.
func (s *Server) requireCSRFHeader(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch:
			if r.Header.Get("X-Requested-With") != "ResberryVPN" {
				writeErr(w, http.StatusForbidden, "csrf", "missing X-Requested-With header")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// clientIP is the address the TCP connection came from. Forwarding headers
// are deliberately ignored: the panel has no reverse proxy in front of it,
// so those headers are only ever attacker-supplied.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
