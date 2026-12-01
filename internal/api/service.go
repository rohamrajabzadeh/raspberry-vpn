package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/netip"
	"path/filepath"
	"strconv"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/core"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/store"
)

// logEvent records an audit event. A failure to record is logged, never
// returned: the action itself already happened.
func (s *Server) logEvent(actor, kind string, ok bool, detail map[string]any) {
	if err := s.store.LogEvent(actor, kind, ok, detail); err != nil {
		log.Printf("api: record event %s: %v", kind, err)
	}
}

// wanInterface is the uplink: the configured one, else whatever currently
// carries the default route.
func (s *Server) wanInterface() string {
	if s.topo.WANIface != "" {
		return s.topo.WANIface
	}
	name, err := s.driver.DefaultRouteInterface()
	if err != nil {
		return ""
	}
	return name
}

// mgmtLAN is the network kept out of the tunnel so the panel and SSH stay
// reachable from the wired side: the stored setting when there is one,
// otherwise the uplink interface's own subnet.
func (s *Server) mgmtLAN() string {
	if v, _ := s.store.GetSettingOr(store.KeyMgmtLAN, ""); v != "" {
		if p, err := netip.ParsePrefix(v); err == nil {
			return p.Masked().String()
		}
	}
	wan := s.wanInterface()
	if wan == "" {
		return ""
	}
	cidrs, err := s.driver.InterfaceCIDRs(wan)
	if err != nil {
		return ""
	}
	for _, c := range cidrs {
		if p, err := netip.ParsePrefix(c); err == nil && p.Addr().Is4() {
			return p.Masked().String()
		}
	}
	return ""
}

// buildRenderInput assembles a core.RenderInput from current DB state:
// enabled servers, the selected outbound, DNS profile, and advanced knobs.
// It is the single place store state becomes engine config.
func (s *Server) buildRenderInput() (*core.RenderInput, error) {
	servers, err := s.store.EnabledServers()
	if err != nil {
		return nil, err
	}
	in := &core.RenderInput{
		ClashSecret: s.cfg.ClashSecret,
		APListen:    s.topo.APIP,
		MgmtLAN:     s.mgmtLAN(),
	}
	if s.cfg.Paths.DataDir != "" {
		in.CachePath = filepath.Join(s.cfg.Paths.DataDir, "cache.db")
	}
	for _, srv := range servers {
		in.Servers = append(in.Servers, srv.Profile)
	}

	in.Selected, _ = s.store.GetSettingOr(store.KeySelectedServer, core.DirectTag)
	var chain core.Chain
	if ok, _ := s.store.GetJSON(store.KeyChain, &chain); ok {
		in.Chain = &chain
	}
	// The chain can stop being renderable behind our back (a hop disabled or
	// dropped by its subscription). Fall back to the entry server alone if it
	// survives, so the user stays tunneled.
	if in.Selected == core.ChainTag {
		if _, _, ok := in.ChainServers(); !ok {
			in.Selected = core.DirectTag
			for _, p := range in.Servers {
				if in.Chain != nil && p.ID == in.Chain.EntryID {
					in.Selected = p.Tag()
				}
			}
		}
	}
	// Any other selection that no longer exists falls back to direct.
	in.Selected = in.EffectiveSelected()

	in.DNS = s.currentDNSProfile()
	if mtuStr, ok, _ := s.store.GetSetting(store.KeyTunMTU); ok {
		if mtu, err := strconv.Atoi(mtuStr); err == nil && mtu >= minMTU && mtu <= maxMTU {
			in.TunMTU = mtu
		}
	}
	return in, nil
}

// currentDNSProfile loads the stored DNS profile, or the default.
func (s *Server) currentDNSProfile() core.DNSProfile {
	var p core.DNSProfile
	if ok, _ := s.store.GetJSON(store.KeyDNSProfile, &p); ok {
		return p
	}
	return core.DefaultDNSProfile()
}

// configSignature identifies the engine config a RenderInput produces,
// ignoring the selection (which is switched live, without a restart).
func configSignature(in *core.RenderInput) string {
	c := *in
	c.Selected = ""
	b, err := json.Marshal(&c)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// applyFromStore makes the engines match the DB. It restarts them only when
// the rendered config actually changed: an unchanged subscription refresh or
// a settings save that touched nothing engine-related must not drop every
// client's connections. The engine lifecycle uses the daemon's base context,
// never the caller's request context.
func (s *Server) applyFromStore(_ context.Context) error {
	s.applyMu.Lock()
	defer s.applyMu.Unlock()

	in, err := s.buildRenderInput()
	if err != nil {
		return err
	}
	// Keep the stored selection truthful when it had to fall back.
	if stored, _ := s.store.GetSettingOr(store.KeySelectedServer, core.DirectTag); stored != in.Selected {
		log.Printf("api: selected route %q is no longer available; using %q", stored, in.Selected)
		_ = s.store.SetSetting(store.KeySelectedServer, in.Selected)
	}

	sig := configSignature(in)
	st := s.core.Status()
	running := st.SingboxState == core.StateRunning && (!st.XrayActive || st.XrayState == core.StateRunning)
	if sig != "" && sig == s.lastApplied && running {
		if st.ActiveTag != in.Selected {
			return s.core.Select(s.base, in.Selected)
		}
		return nil
	}

	if err := s.core.Apply(s.base, in); err != nil {
		return err
	}
	s.lastApplied = sig
	// sing-box's cache_file restores the last selector choice on restart,
	// overriding the rendered default, so force the selection to match the DB.
	if err := s.core.Select(s.base, in.Selected); err != nil {
		log.Printf("api: select %q after apply: %v", in.Selected, err)
	}
	if s.net != nil {
		// Fails only while tun0 is not up yet; the reconciler retries.
		_ = s.net.EnsureTunnelRouting()
	}
	return nil
}

// ApplyInitial brings the engines up from stored state at daemon start.
func (s *Server) ApplyInitial() error { return s.applyFromStore(s.base) }

// applyKillSwitch pushes the stored kill-switch mode into the firewall.
func (s *Server) applyKillSwitch() error {
	if s.net == nil {
		return nil
	}
	on, _ := s.store.GetSettingOr(store.KeyKillSwitch, "on")
	return s.net.SetKillSwitch(on != "off")
}

// routeInUse explains why a server cannot be removed or disabled right now:
// it is the selected route, or a hop of the selected Double VPN chain.
// Empty means it is free.
func (s *Server) routeInUse(id string) string {
	selected, _ := s.store.GetSettingOr(store.KeySelectedServer, core.DirectTag)
	if selected == "srv-"+id {
		return "This server is the active route. Switch to another route first."
	}
	if selected == core.ChainTag {
		var c core.Chain
		if ok, _ := s.store.GetJSON(store.KeyChain, &c); ok && (c.EntryID == id || c.ExitID == id) {
			return "This server is part of the active Double VPN route. Turn Double VPN off first."
		}
	}
	return ""
}

// protectedServerIDs are the servers a subscription refresh must not delete
// even if the provider dropped them: removing the engine's active outbound
// would cut the connection.
func (s *Server) protectedServerIDs() []string {
	selected, _ := s.store.GetSettingOr(store.KeySelectedServer, core.DirectTag)
	var ids []string
	if id := keepIDFromTag(selected); id != "" {
		ids = append(ids, id)
	}
	if selected == core.ChainTag {
		var c core.Chain
		if ok, _ := s.store.GetJSON(store.KeyChain, &c); ok {
			ids = append(ids, c.EntryID, c.ExitID)
		}
	}
	return ids
}
