package api

import (
	"context"
	"errors"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/core"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/model"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/store"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/subs"
)

// serverView is the API shape of a server row: profile + engine + health.
type serverView struct {
	*store.Server
	Engine   model.Engine `json:"resolved_engine"`
	IsActive bool         `json:"is_active"`
}

// publicProfile is a profile with its credentials removed. The panel only
// needs to list and pick servers, and its responses travel over the LAN
// (plain HTTP by default), so secrets never leave the device.
func publicProfile(p *model.ServerProfile) *model.ServerProfile {
	c := *p
	c.UUID, c.Username, c.Password, c.ObfsPassword, c.Raw = "", "", "", "", ""
	c.TLS.Reality = nil
	c.TLS.PinnedPeerCertSha256 = ""
	return &c
}

func (s *Server) viewOf(srv *store.Server, activeTag string) serverView {
	pub := *srv
	pub.Profile = publicProfile(srv.Profile)
	return serverView{
		Server:   &pub,
		Engine:   core.EngineFor(srv.Profile),
		IsActive: srv.Profile.Tag() == activeTag,
	}
}

func (s *Server) handleListServers(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListServers()
	if err != nil {
		internalErr(w, "list servers", err)
		return
	}
	activeTag := s.core.Status().ActiveTag
	views := make([]serverView, 0, len(list))
	for _, srv := range list {
		views = append(views, s.viewOf(srv, activeTag))
	}
	if r.URL.Query().Get("sort") == "delay" {
		sortByDelay(views)
	}
	writeJSON(w, http.StatusOK, views)
}

func (s *Server) handleAddServer(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Link string `json:"link"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	p, err := subs.ParseLink(req.Link)
	if err != nil {
		writeErrDetail(w, http.StatusBadRequest, "parse_error", "could not read this share link", err.Error())
		return
	}
	existing, _ := s.store.GetServer(p.ID)
	if err := s.store.UpsertServer(&store.Server{Profile: p, Enabled: true}); err != nil {
		internalErr(w, "save server", err)
		return
	}
	if err := s.applyFromStore(s.base); err != nil {
		// The engines refused the config with this server in it. Take it out
		// again so it cannot block every later change.
		if existing == nil {
			_ = s.store.DeleteServer(p.ID)
			_ = s.applyFromStore(s.base)
		}
		s.logEvent(s.actor(r), "server.add", false, map[string]any{"id": p.ID})
		writeErrDetail(w, http.StatusBadGateway, "apply_failed",
			"the engine rejected this server; it was not added", err.Error())
		return
	}
	s.logEvent(s.actor(r), "server.add", true, map[string]any{"id": p.ID, "name": p.Name})
	saved, _ := s.store.GetServer(p.ID)
	if saved == nil {
		saved = &store.Server{Profile: p, Enabled: true}
	}
	writeJSON(w, http.StatusCreated, s.viewOf(saved, s.core.Status().ActiveTag))
}

const maxNameLen = 80

// cleanName trims a user-supplied name and rejects control characters.
func cleanName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > maxNameLen {
		return "", false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "", false
		}
	}
	return name, true
}

func (s *Server) handleUpdateServer(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req struct {
		Name    *string `json:"name"`
		Enabled *bool   `json:"enabled"`
		Engine  *string `json:"engine"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	srv, err := s.store.GetServer(id)
	if err != nil {
		internalErr(w, "read server", err)
		return
	}
	if srv == nil {
		writeErr(w, http.StatusNotFound, "not_found", "server not found")
		return
	}

	// Validate everything before changing anything.
	var name string
	if req.Name != nil {
		var ok bool
		if name, ok = cleanName(*req.Name); !ok {
			writeErr(w, http.StatusBadRequest, "bad_name", "name must be 1 to 80 characters")
			return
		}
	}
	if req.Engine != nil {
		switch model.Engine(*req.Engine) {
		case model.EngineAuto, model.EngineSingbox, model.EngineXray:
		default:
			writeErr(w, http.StatusBadRequest, "bad_engine", `engine must be "", "sing-box" or "xray"`)
			return
		}
	}
	if req.Enabled != nil && !*req.Enabled && srv.Enabled {
		if why := s.routeInUse(id); why != "" {
			writeErr(w, http.StatusConflict, "in_use", why)
			return
		}
	}

	if req.Name != nil {
		if err := s.store.RenameServer(id, name); err != nil {
			internalErr(w, "rename server", err)
			return
		}
	}
	reapply := false
	if req.Engine != nil && model.Engine(*req.Engine) != srv.Profile.Engine {
		if err := s.store.SetServerEngine(id, model.Engine(*req.Engine)); err != nil {
			internalErr(w, "set engine", err)
			return
		}
		reapply = true
	}
	if req.Enabled != nil && *req.Enabled != srv.Enabled {
		if err := s.store.SetServerEnabled(id, *req.Enabled); err != nil {
			internalErr(w, "set enabled", err)
			return
		}
		reapply = true
	}
	if reapply {
		if err := s.applyFromStore(s.base); err != nil {
			// Undo, so the stored state matches what the engines still run.
			_ = s.store.SetServerEngine(id, srv.Profile.Engine)
			_ = s.store.SetServerEnabled(id, srv.Enabled)
			_ = s.applyFromStore(s.base)
			writeErrDetail(w, http.StatusBadGateway, "apply_failed",
				"the engine rejected this change; it was undone", err.Error())
			return
		}
	}
	s.logEvent(s.actor(r), "server.update", true, map[string]any{"id": id})
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleDeleteServer(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if why := s.routeInUse(id); why != "" {
		writeErr(w, http.StatusConflict, "in_use", why)
		return
	}
	if err := s.store.DeleteServer(id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "not_found", "server not found")
			return
		}
		internalErr(w, "delete server", err)
		return
	}
	s.logEvent(s.actor(r), "server.delete", true, map[string]any{"id": id})
	if err := s.applyFromStore(s.base); err != nil {
		writeErrDetail(w, http.StatusBadGateway, "apply_failed",
			"the server was deleted, but the engine did not reload", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleTestServer(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	srv, err := s.store.GetServer(id)
	if err != nil || srv == nil {
		writeErr(w, http.StatusNotFound, "not_found", "server not found")
		return
	}
	writeJSON(w, http.StatusOK, s.testOne(r.Context(), srv))
}

// testResult is one server's health-check outcome.
type testResult struct {
	ServerID string `json:"server_id"`
	TCPms    *int   `json:"tcp_ms"`
	Delayms  *int   `json:"delay_ms"`
	OK       bool   `json:"ok"`
}

// testOne measures a server and stores the result. Two probes:
//   - a TCP connect to the server (skipped for QUIC protocols, which do not
//     listen on TCP and would always read as down);
//   - a real request through the server's outbound, possible only while the
//     server is enabled (i.e. present in the running engine config).
//
// "ok" means the proxy actually carried a request when that could be tested,
// and falls back to TCP reachability when it could not.
func (s *Server) testOne(ctx context.Context, srv *store.Server) testResult {
	res := testResult{ServerID: srv.Profile.ID}
	health := store.ServerHealth{TestedAt: time.Now().Unix()}

	tcpOK := false
	quic := srv.Profile.Protocol == model.ProtocolHysteria2 || srv.Profile.Protocol == model.ProtocolTUIC
	if !quic {
		if tcp := core.TCPCheck(ctx, srv.Profile, 3, 4*time.Second); tcp.OK {
			res.TCPms, health.TCPms = &tcp.RTTms, &tcp.RTTms
			tcpOK = true
		}
	}

	probed := false
	if srv.Enabled {
		dctx, cancel := context.WithTimeout(ctx, 7*time.Second)
		ms, err := s.core.Delay(dctx, srv.Profile.Tag(), "https://cp.cloudflare.com/generate_204", 5*time.Second)
		cancel()
		probed = true
		if err == nil && ms > 0 {
			res.Delayms, health.Delayms = &ms, &ms
		}
	} else {
		// Not in the running config: keep the last known delay rather than
		// overwriting it with "unknown".
		res.Delayms, health.Delayms = srv.Delayms, srv.Delayms
	}

	if probed {
		res.OK = res.Delayms != nil
	} else {
		res.OK = tcpOK
	}
	if res.OK {
		health.SuccessRate = 1
	}
	if err := s.store.UpdateServerHealth(srv.Profile.ID, health); err != nil {
		log.Printf("api: store health for %s: %v", srv.Profile.ID, err)
	}
	return res
}

func (s *Server) handleTestAll(w http.ResponseWriter, _ *http.Request) {
	list, err := s.store.ListServers()
	if err != nil {
		internalErr(w, "list servers", err)
		return
	}
	jobID, started := s.startTestAll(list)
	writeJSON(w, http.StatusAccepted, map[string]any{
		"job_id": jobID, "count": len(list), "already_running": !started,
	})
}

// startTestAll launches a test of the given servers unless one is already
// running, in which case that job's id is returned and started is false.
func (s *Server) startTestAll(list []*store.Server) (jobID int64, started bool) {
	jobID, ok := s.jobs.start("test-all", "")
	if !ok {
		return jobID, false
	}
	// Detached from any request, but tied to the daemon's lifetime.
	go s.runTestAll(s.base, jobID, list)
	return jobID, true
}

// autoTestAll refreshes health after a subscription import. It skips disabled
// servers and SOCKS proxies (typically metered per GB), like the periodic
// health loop.
func (s *Server) autoTestAll() {
	list, err := s.store.EnabledServers()
	if err != nil {
		return
	}
	var keep []*store.Server
	for _, srv := range list {
		if srv.Profile.Protocol != model.ProtocolSOCKS {
			keep = append(keep, srv)
		}
	}
	if len(keep) > 0 {
		s.startTestAll(keep)
	}
}

// runTestAll tests every server with bounded concurrency, streaming progress.
func (s *Server) runTestAll(ctx context.Context, jobID int64, list []*store.Server) {
	total := len(list)
	s.publishJob(jobProgress{JobID: jobID, Kind: "test-all", Step: "starting", Pct: 0})
	// The slot must be released even if a probe panics.
	defer s.publishJob(jobProgress{JobID: jobID, Kind: "test-all", Step: "done", Pct: 100, Done: true})

	const workers = 8
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	var mu sync.Mutex
	done := 0

	for _, srv := range list {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(srv *store.Server) {
			defer wg.Done()
			defer func() { <-sem }()
			defer func() {
				if r := recover(); r != nil {
					log.Printf("api: test of %s panicked: %v", srv.Profile.ID, r)
				}
			}()
			res := s.testOne(ctx, srv)
			mu.Lock()
			done++
			pct := done * 100 / max1(total)
			mu.Unlock()
			s.publishJob(jobProgress{JobID: jobID, Kind: "test-all",
				Step: srv.Profile.Name, Pct: pct, Result: res})
		}(srv)
	}
	wg.Wait()
}

func sortByDelay(views []serverView) {
	sort.SliceStable(views, func(i, j int) bool {
		return delayRank(views[i].Delayms) < delayRank(views[j].Delayms)
	})
}

func delayRank(p *int) int {
	if p == nil {
		return 1 << 30 // untested sinks to the bottom
	}
	return *p
}

func max1(n int) int {
	if n < 1 {
		return 1
	}
	return n
}
