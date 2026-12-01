package api

import (
	"context"
	"net/http"
	"time"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/core"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/store"
)

// chainView is the chain state the panel shows.
type chainView struct {
	EntryID string `json:"entry_id"`
	ExitID  string `json:"exit_id"`
	Active  bool   `json:"active"` // the chain is the selected route
	Valid   bool   `json:"valid"`  // both hops exist, are enabled, and can be rendered
}

// chainServers returns the stored chain's two hops (nil when unset/missing).
func (s *Server) chainServers() (entry, exit *store.Server) {
	var c core.Chain
	if ok, _ := s.store.GetJSON(store.KeyChain, &c); !ok {
		return nil, nil
	}
	entry, _ = s.store.GetServer(c.EntryID)
	exit, _ = s.store.GetServer(c.ExitID)
	return entry, exit
}

func (s *Server) chainState() chainView {
	var c core.Chain
	_, _ = s.store.GetJSON(store.KeyChain, &c)
	v := chainView{EntryID: c.EntryID, ExitID: c.ExitID}
	if in, err := s.buildRenderInput(); err == nil {
		_, _, v.Valid = in.ChainServers()
	}
	// Active reflects the engine, not the stored wish: a failed apply must
	// not show as connected.
	v.Active = v.Valid && s.core.Status().ActiveTag == core.ChainTag
	return v
}

func (s *Server) handleGetChain(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.chainState())
}

// handlePutChain saves the two hops and turns the chain on or off. Turning it
// off while it is the active route falls back to the entry server alone.
func (s *Server) handlePutChain(w http.ResponseWriter, r *http.Request) {
	var req struct {
		EntryID string `json:"entry_id"`
		ExitID  string `json:"exit_id"`
		Active  bool   `json:"active"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	if req.EntryID == "" || req.ExitID == "" {
		writeErr(w, http.StatusBadRequest, "bad_chain", "choose both an entry and an exit server")
		return
	}
	if req.EntryID == req.ExitID {
		writeErr(w, http.StatusBadRequest, "bad_chain", "entry and exit must be different servers")
		return
	}
	entry, _ := s.store.GetServer(req.EntryID)
	exit, _ := s.store.GetServer(req.ExitID)
	if entry == nil || exit == nil {
		writeErr(w, http.StatusBadRequest, "bad_chain", "server not found")
		return
	}
	if !core.ChainExitSupported(exit.Profile) {
		writeErr(w, http.StatusBadRequest, "bad_chain", "this server can't be the exit hop (xhttp/Xray servers can only be the entry)")
		return
	}
	for _, srv := range []*store.Server{entry, exit} {
		if !srv.Enabled {
			if err := s.store.SetServerEnabled(srv.Profile.ID, true); err != nil {
				internalErr(w, "enable server", err)
				return
			}
		}
	}
	var previous core.Chain
	hadPrevious, _ := s.store.GetJSON(store.KeyChain, &previous)
	if err := s.store.SetJSON(store.KeyChain, core.Chain{EntryID: req.EntryID, ExitID: req.ExitID}); err != nil {
		internalErr(w, "save chain", err)
		return
	}

	selected, _ := s.store.GetSettingOr(store.KeySelectedServer, core.DirectTag)
	switch {
	case req.Active:
		_ = s.store.SetSetting(store.KeySelectedServer, core.ChainTag)
	case selected == core.ChainTag:
		_ = s.store.SetSetting(store.KeySelectedServer, entry.Profile.Tag())
	}
	if err := s.applyFromStore(s.base); err != nil {
		// The engine rolled back to its previous config; keep the stored
		// selection in step with it.
		_ = s.store.SetSetting(store.KeySelectedServer, selected)
		if hadPrevious {
			_ = s.store.SetJSON(store.KeyChain, previous)
		} else {
			_ = s.store.DeleteSetting(store.KeyChain)
		}
		_ = s.applyFromStore(s.base)
		writeErrDetail(w, http.StatusBadGateway, "apply_failed", "could not apply the chain", err.Error())
		return
	}
	s.logEvent(s.actor(r), "chain.update", true,
		map[string]any{"entry": req.EntryID, "exit": req.ExitID, "active": req.Active})
	writeJSON(w, http.StatusOK, s.chainState())
}

// handleTestChain measures end-to-end latency through both hops.
func (s *Server) handleTestChain(w http.ResponseWriter, r *http.Request) {
	if !s.chainState().Valid {
		writeErr(w, http.StatusBadRequest, "bad_chain", "no usable chain is configured")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	ms, err := s.core.Delay(ctx, core.ChainTag, "https://cp.cloudflare.com/generate_204", 10*time.Second)
	if err != nil || ms <= 0 {
		detail := "no response through the chain"
		if err != nil {
			detail = err.Error()
		}
		writeErrDetail(w, http.StatusBadGateway, "chain_unreachable", "chain test failed", detail)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"delay_ms": ms})
}
