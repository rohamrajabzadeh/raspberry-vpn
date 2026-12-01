package api

import (
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"regexp"
	"strings"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/core"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/store"
)

func (s *Server) handleGetDNS(w http.ResponseWriter, _ *http.Request) {
	p := s.currentDNSProfile()
	p.Rules = orEmpty(p.Rules)
	writeJSON(w, http.StatusOK, p)
}

const maxDNSRules = 200

// hostnameRe matches a DNS name: dot-separated labels of letters, digits and
// hyphens. It is also what a rule's domain suffix must look like.
var hostnameRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)*[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// normalizeDNS validates a profile and returns it in canonical form. Every
// value here ends up in the engine config, where one bad entry would fail
// the whole apply.
func normalizeDNS(p core.DNSProfile) (core.DNSProfile, error) {
	p.Upstream = strings.ToLower(strings.TrimSpace(p.Upstream))
	p.Bootstrap = strings.TrimSpace(p.Bootstrap)
	if p.Mode == "" {
		p.Mode = core.DNSModeUDP
	}
	switch p.Mode {
	case core.DNSModeUDP, core.DNSModeDoT, core.DNSModeDoH:
	default:
		return p, errors.New(`mode must be "udp", "tls" or "https"`)
	}
	if p.Upstream == "" {
		return p, errors.New("upstream is required")
	}
	if _, err := netip.ParseAddr(p.Upstream); err != nil {
		if len(p.Upstream) > 253 || !hostnameRe.MatchString(p.Upstream) {
			return p, errors.New("upstream must be an IP address or a host name")
		}
		if p.Mode == core.DNSModeUDP {
			return p, errors.New("plain UDP needs an IP address as upstream")
		}
	}
	if p.Bootstrap == "" {
		p.Bootstrap = "1.1.1.1"
	}
	if a, err := netip.ParseAddr(p.Bootstrap); err != nil || !a.Is4() {
		return p, errors.New("bootstrap resolver must be an IPv4 address")
	}
	if len(p.Rules) > maxDNSRules {
		return p, fmt.Errorf("at most %d rules are supported", maxDNSRules)
	}
	seen := map[string]bool{}
	rules := make([]core.DNSRule, 0, len(p.Rules))
	for _, r := range p.Rules {
		m := strings.Trim(strings.ToLower(strings.TrimSpace(r.Match)), ".")
		if m == "" || len(m) > 253 || !hostnameRe.MatchString(m) {
			return p, fmt.Errorf("rule %q is not a valid domain", r.Match)
		}
		if seen[m] {
			return p, fmt.Errorf("rule for %q appears more than once", m)
		}
		seen[m] = true
		switch r.Action {
		case "upstream", "direct", "block":
		default:
			return p, fmt.Errorf(`rule %q: action must be "upstream", "direct" or "block"`, m)
		}
		rules = append(rules, core.DNSRule{Match: m, Action: r.Action})
	}
	p.Rules = rules
	return p, nil
}

func (s *Server) handlePutDNS(w http.ResponseWriter, r *http.Request) {
	var req core.DNSProfile
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	p, err := normalizeDNS(req)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_dns", err.Error())
		return
	}

	prev, hadPrev, _ := s.store.GetSetting(store.KeyDNSProfile)
	if err := s.store.SetJSON(store.KeyDNSProfile, p); err != nil {
		internalErr(w, "save DNS profile", err)
		return
	}
	if err := s.applyFromStore(s.base); err != nil {
		// Put the working profile back and bring the engines up on it again.
		if hadPrev {
			_ = s.store.SetSetting(store.KeyDNSProfile, prev)
		} else {
			_ = s.store.DeleteSetting(store.KeyDNSProfile)
		}
		_ = s.applyFromStore(s.base)
		s.logEvent(s.actor(r), "dns.update", false, map[string]any{"upstream": p.Upstream, "mode": p.Mode})
		writeErrDetail(w, http.StatusBadGateway, "apply_failed",
			"the DNS change could not be applied and was not saved", err.Error())
		return
	}
	s.logEvent(s.actor(r), "dns.update", true, map[string]any{"upstream": p.Upstream, "mode": p.Mode})
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "profile": p})
}
