package api

import (
	"context"
	"log"
	"strconv"
	"time"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/model"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/store"
)

// keepEvents is how many audit events are retained.
const keepEvents = 5000

// StartWorkers launches the background loops: the health-check scheduler,
// subscription auto-refresh and housekeeping. All exit on ctx cancel.
func (s *Server) StartWorkers(ctx context.Context) {
	// Adopt the daemon's long-lived context for engine-lifecycle operations
	// invoked from request handlers (see Server.base).
	s.base = ctx
	go s.healthLoop(ctx)
	go s.subRefreshLoop(ctx)
	go s.housekeepingLoop(ctx)
}

// SetBaseContext sets the daemon's long-lived context before any worker or
// apply runs (ApplyInitial needs it earlier than StartWorkers).
func (s *Server) SetBaseContext(ctx context.Context) { s.base = ctx }

// StartNetworking brings up the gateway data plane. Order matters for leaks:
// the firewall (with the kill switch) goes in before forwarding is enabled
// and before the access point accepts clients, so there is no moment where a
// client's packets could be forwarded unfiltered. If the firewall cannot be
// installed, forwarding stays off.
func (s *Server) StartNetworking(ctx context.Context) {
	if s.net != nil {
		if mtuStr, ok, _ := s.store.GetSetting(store.KeyTunMTU); ok {
			if mtu, err := strconv.Atoi(mtuStr); err == nil {
				if err := s.net.SetTunMTU(mtu); err != nil {
					log.Printf("net: tunnel MTU %d not applied: %v", mtu, err)
				}
			}
		}
		if err := s.applyKillSwitch(); err != nil {
			log.Printf("net: FIREWALL NOT INSTALLED (%v); leaving IP forwarding off so WiFi clients cannot bypass the tunnel", err)
		} else if err := s.net.EnableForwarding(); err != nil {
			log.Printf("net: enable forwarding: %v", err)
		}
	}
	if err := s.ApplyWiFiStartup(); err != nil {
		log.Printf("wifi: access point not started: %v", err)
	}
	if s.net == nil {
		return
	}
	if err := s.net.EnsureTunnelRouting(); err != nil {
		// Expected while tun0 is still coming up; the reconciler retries.
		log.Printf("net: tunnel routing not ready yet: %v", err)
	}
	go s.routeReconciler(ctx)
}

// routeReconciler keeps the firewall and the tunnel routing asserted. It
// runs whether or not the engine is up: the routing table's "unreachable"
// fallback and the firewall are exactly what protect clients while it is
// down, and someone restarting nftables must not silently remove them.
func (s *Server) routeReconciler(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	var lastFW, lastRoute string
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		// Log a failure once when it starts and once when it clears, not
		// every five seconds.
		lastFW = logTransition("net: firewall", lastFW, s.net.EnsureFirewall())
		lastRoute = logTransition("net: tunnel routing", lastRoute, s.net.EnsureTunnelRouting())
	}
}

func logTransition(what, last string, err error) string {
	cur := ""
	if err != nil {
		cur = err.Error()
	}
	if cur != last {
		if cur == "" {
			log.Printf("%s: recovered", what)
		} else {
			log.Printf("%s: %s", what, cur)
		}
	}
	return cur
}

// healthLoop periodically tests enabled servers so the panel's delay columns
// stay fresh without a manual "Test all".
func (s *Server) healthLoop(ctx context.Context) {
	// Small initial delay so startup isn't hammered.
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if servers, err := s.store.EnabledServers(); err == nil {
			for _, srv := range servers {
				if ctx.Err() != nil {
					return
				}
				// Don't spend a metered SOCKS5 proxy's traffic on background
				// probes; those are tested on demand (Test / Test all).
				if srv.Profile.Protocol == model.ProtocolSOCKS {
					continue
				}
				s.testOne(ctx, srv)
			}
		}
		timer.Reset(time.Duration(s.settingInt(store.KeyHealthIntervalM, defaultHealthMin, minHealthMin, maxHealthMin)) * time.Minute)
	}
}

// subRefreshLoop re-fetches subscriptions on their configured interval. A
// subscription whose last fetch failed is retried every tick, since a failed
// fetch does not advance last_fetch_at.
func (s *Server) subRefreshLoop(ctx context.Context) {
	// The first check comes soon after start, not an hour in: a gateway that
	// was powered off for days holds servers its provider has since rotated
	// away, and should not serve a dead list for another hour.
	timer := time.NewTimer(2 * time.Minute)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		timer.Reset(time.Hour)
		hours := s.settingInt(store.KeySubRefreshHours, defaultRefreshHours, 0, maxRefreshHours)
		if hours <= 0 {
			continue // auto-refresh disabled
		}
		list, err := s.store.ListSubscriptions()
		if err != nil {
			continue
		}
		cutoff := time.Now().Add(-time.Duration(hours) * time.Hour).Unix()
		for _, sub := range list {
			if ctx.Err() != nil {
				return
			}
			if sub.LastFetchAt == nil || *sub.LastFetchAt <= cutoff {
				if _, err := s.refreshSubscription(ctx, sub); err != nil {
					log.Printf("subs: auto-refresh of %q failed: %v", sub.Name, err)
				}
			}
		}
	}
}

// housekeepingLoop bounds the audit log.
func (s *Server) housekeepingLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		if err := s.store.PruneEvents(keepEvents); err != nil {
			log.Printf("store: prune events: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// settingInt reads an integer setting, falling back to def when it is unset,
// unparsable or outside [lo, hi]. Values are validated when written; this is
// the guard for a database edited by hand.
func (s *Server) settingInt(key string, def, lo, hi int) int {
	v, ok, _ := s.store.GetSetting(key)
	if !ok {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < lo || n > hi {
		return def
	}
	return n
}
