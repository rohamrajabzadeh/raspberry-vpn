package api

import (
	"errors"
	"net/http"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/core"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/store"
)

func (s *Server) handleConnection(w http.ResponseWriter, _ *http.Request) {
	status := s.core.Status()
	resp := map[string]any{
		"status": status,
	}
	// Attach the active server's display info when a real server is selected.
	if keep := keepIDFromTag(status.ActiveTag); keep != "" {
		if srv, _ := s.store.GetServer(keep); srv != nil {
			resp["active_server"] = s.viewOf(srv, status.ActiveTag)
		}
	}
	if status.ActiveTag == core.ChainTag {
		if entry, exit := s.chainServers(); entry != nil && exit != nil {
			// Present the chain as one "server" so existing views show it.
			v := s.viewOf(exit, "")
			v.Profile.Name = entry.Profile.Name + " → " + exit.Profile.Name
			v.IsActive = true
			resp["active_server"] = v
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleSelect(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Target string `json:"target"` // "direct" | "auto" | server ID | srv-<id>
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}

	tag, needApply, err := s.resolveSelectTag(req.Target)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_target", err.Error())
		return
	}
	// Persist the choice first so a full apply renders it as the selector
	// default; restored below if the switch fails.
	previous, _ := s.store.GetSettingOr(store.KeySelectedServer, core.DirectTag)
	if err := s.store.SetSetting(store.KeySelectedServer, tag); err != nil {
		internalErr(w, "save selection", err)
		return
	}

	// Pick the cheapest path that actually works. A live Clash-API hot-switch
	// only works when sing-box is already running and nothing needs
	// re-rendering; otherwise (engine stopped, or a just-enabled server) do a
	// full apply, which starts/reloads the engine with the new selection. This
	// is what makes "Connect" work from a Stopped state instead of failing
	// with "connection refused" on the (down) Clash API.
	running := s.core.Status().SingboxState == core.StateRunning
	var opErr error
	if running && !needApply {
		if opErr = s.core.Select(s.base, tag); opErr != nil {
			opErr = s.applyFromStore(s.base) // engine may have died mid-flight
		}
	} else {
		opErr = s.applyFromStore(s.base)
	}
	if opErr != nil {
		// The engine is still on the previous route; keep the DB in step so
		// the next restart does not jump to the one that just failed.
		_ = s.store.SetSetting(store.KeySelectedServer, previous)
		s.logEvent(s.actor(r), "connection.select", false, map[string]any{"tag": tag})
		writeErrDetail(w, http.StatusBadGateway, "select_failed", "could not switch route", opErr.Error())
		return
	}
	if s.net != nil {
		_ = s.net.EnsureTunnelRouting()
	}
	s.logEvent(s.actor(r), "connection.select", true, map[string]any{"tag": tag})
	writeJSON(w, http.StatusOK, map[string]any{"active_tag": tag, "status": s.core.Status()})
}

// resolveSelectTag maps the request target to an outbound tag, enabling a
// disabled server if one is picked. It returns needApply=true when the config
// changed (a server was just enabled), so the caller does a full re-apply
// rather than a Clash hot-switch.
func (s *Server) resolveSelectTag(target string) (tag string, needApply bool, err error) {
	switch target {
	case core.DirectTag, "":
		return core.DirectTag, false, nil
	case core.AutoTag:
		return core.AutoTag, false, nil
	case core.ChainTag:
		in, err := s.buildRenderInput()
		if err != nil {
			return "", false, err
		}
		if _, _, ok := in.ChainServers(); !ok {
			return "", false, errors.New("no usable chain is configured")
		}
		return core.ChainTag, false, nil
	}
	id := keepIDFromTag(target) // accept both "srv-<id>" and "<id>"
	if id == "" {
		id = target
	}
	srv, err := s.store.GetServer(id)
	if err != nil || srv == nil {
		return "", false, errNotFound
	}
	if !srv.Enabled {
		if err := s.store.SetServerEnabled(id, true); err != nil {
			return "", false, err
		}
		return srv.Profile.Tag(), true, nil // enabling changes the rendered config
	}
	return srv.Profile.Tag(), false, nil
}

func (s *Server) handleConnRestart(w http.ResponseWriter, r *http.Request) {
	// s.base (not the request context) so the engine keeps running after the
	// HTTP request completes.
	if err := s.core.Restart(s.base); err != nil {
		writeErrDetail(w, http.StatusBadGateway, "restart_failed", "could not restart core", err.Error())
		return
	}
	s.logEvent(s.actor(r), "connection.restart", true, nil)
	writeJSON(w, http.StatusOK, map[string]any{"status": s.core.Status()})
}

func (s *Server) handleConnStop(w http.ResponseWriter, r *http.Request) {
	s.core.Stop()
	s.logEvent(s.actor(r), "connection.stop", true, nil)
	writeJSON(w, http.StatusOK, map[string]any{"status": s.core.Status()})
}

func (s *Server) handleConnStart(w http.ResponseWriter, r *http.Request) {
	if err := s.core.StartAll(s.base); err != nil {
		writeErrDetail(w, http.StatusBadGateway, "start_failed", "could not start core", err.Error())
		return
	}
	if s.net != nil {
		_ = s.net.EnsureTunnelRouting()
	}
	s.logEvent(s.actor(r), "connection.start", true, nil)
	writeJSON(w, http.StatusOK, map[string]any{"status": s.core.Status()})
}
