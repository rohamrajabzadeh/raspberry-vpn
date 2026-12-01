// Package api is the resberryd HTTP surface: REST under /api/v1, WebSockets
// under /api/v1/ws, and the embedded React panel for everything else
// .
package api

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/auth"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/config"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/core"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/netmgr"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/store"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/sysmon"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/system"
)

// Topology is the gateway's interface layout, resolved once at startup.
type Topology struct {
	APIface    string // access point interface, e.g. wlan0
	WANIface   string // wired uplink, e.g. eth0 ("" if unknown)
	APIP       string // gateway address on the AP; client DNS is served here
	ClientCIDR string // WiFi client subnet
}

// Server holds the API dependencies and orchestrates store + core + driver.
type Server struct {
	cfg     *config.Config
	store   *store.Store
	core    core.Controller
	mon     *sysmon.Monitor
	driver  system.SystemDriver
	net     *netmgr.Manager
	tokens  *auth.TokenManager
	limiter *auth.RateLimiter
	hub     *hub
	jobs    *jobManager
	topo    Topology

	// authMu guards the admin credential fields of cfg (password hash and
	// session epoch), which login reads while password change/logout write.
	authMu sync.RWMutex
	// verifySem bounds concurrent argon2 verifications. Each one allocates
	// 64 MiB, so unbounded parallel logins could exhaust a Pi's memory.
	verifySem chan struct{}

	// applyMu serializes "render from the store and apply": two overlapping
	// applies would race each other's restarts and rollbacks.
	applyMu     sync.Mutex
	lastApplied string // signature of the config the engines are running
	// refreshMu serializes subscription refreshes (manual and automatic).
	refreshMu sync.Mutex
	// subClient, when set, replaces the HTTP client used to fetch
	// subscriptions. Tests use it to reach a local server, which the real
	// client refuses to connect to.
	subClient func(*store.Subscription) (*http.Client, error)

	// base is the daemon's long-lived context. Engine-lifecycle operations
	// (Apply, StartAll, Restart) MUST use it, not a request context — a child
	// engine started under an HTTP request's context would be killed the
	// moment that request completes. Set by StartWorkers.
	base context.Context
}

// New builds the API server. The caller wires the concrete core.Controller
// (real Manager on the Pi, MockController in dev), driver, and netmgr.
func New(cfg *config.Config, st *store.Store, ctrl core.Controller, mon *sysmon.Monitor, drv system.SystemDriver, net *netmgr.Manager) *Server {
	s := &Server{
		cfg:       cfg,
		store:     st,
		core:      ctrl,
		mon:       mon,
		driver:    drv,
		net:       net,
		tokens:    auth.NewTokenManager(cfg.JWTSecret),
		limiter:   auth.NewRateLimiter(5, 5*time.Minute),
		hub:       newHub(),
		jobs:      newJobManager(),
		verifySem: make(chan struct{}, 2),
		base:      context.Background(),
		topo: Topology{
			APIface:    cfg.Network.APInterface,
			WANIface:   cfg.Network.WANInterface,
			APIP:       cfg.APIP(),
			ClientCIDR: cfg.ClientCIDR(),
		},
	}
	// Fan engine logs into the WS hub.
	ctrl.OnLog(func(engine, line string) {
		s.hub.broadcast(wsMsg{Channel: "logs", Data: logLine{Engine: engine, Line: line, TS: time.Now().Unix()}})
	})
	return s
}

// SetWANInterface records the uplink interface once it has been detected.
func (s *Server) SetWANInterface(name string) { s.topo.WANIface = name }

// Router builds the HTTP handler tree.
func (s *Server) Router() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	r.Use(s.hostGuard)
	r.Use(s.securityHeaders)

	r.Route("/api/v1", func(r chi.Router) {
		r.Use(noStore)
		r.Get("/healthz", s.handleHealthz)

		// Public auth endpoints.
		r.Post("/auth/login", s.handleLogin)
		r.Post("/auth/logout", s.handleLogout)

		// Protected endpoints.
		r.Group(func(r chi.Router) {
			r.Use(s.requireAuth)
			r.Use(s.requireCSRFHeader)

			r.Get("/auth/me", s.handleMe)
			r.Put("/auth/password", s.handleChangePassword)

			r.Get("/system/summary", s.handleSystemSummary)
			r.Get("/system/metrics", s.handleSystemMetrics)
			r.Get("/system/metrics/history", s.handleMetricsHistory)
			r.Post("/system/reboot", s.handleReboot)
			r.Post("/system/shutdown", s.handleShutdown)

			r.Get("/subs", s.handleListSubs)
			r.Post("/subs", s.handleCreateSub)
			r.Put("/subs/{id}", s.handleUpdateSub)
			r.Delete("/subs/{id}", s.handleDeleteSub)
			r.Post("/subs/{id}/refresh", s.handleRefreshSub)

			r.Get("/servers", s.handleListServers)
			r.Post("/servers", s.handleAddServer)
			r.Put("/servers/{id}", s.handleUpdateServer)
			r.Delete("/servers/{id}", s.handleDeleteServer)
			r.Post("/servers/{id}/test", s.handleTestServer)
			r.Post("/servers/test-all", s.handleTestAll)

			r.Get("/jobs/active", s.handleActiveJobs)

			r.Get("/connection", s.handleConnection)
			r.Post("/connection/select", s.handleSelect)
			r.Post("/connection/restart", s.handleConnRestart)
			r.Post("/connection/stop", s.handleConnStop)
			r.Post("/connection/start", s.handleConnStart)

			r.Get("/chain", s.handleGetChain)
			r.Put("/chain", s.handlePutChain)
			r.Post("/chain/test", s.handleTestChain)

			r.Get("/wifi", s.handleGetWiFi)
			r.Put("/wifi", s.handlePutWiFi)
			r.Get("/wifi/clients", s.handleWiFiClients)

			r.Get("/dns", s.handleGetDNS)
			r.Put("/dns", s.handlePutDNS)

			r.Post("/speedtest", s.handleSpeedtest)
			r.Get("/speedtest/history", s.handleSpeedtestHistory)

			r.Get("/logs/core", s.handleCoreLogs)
			r.Get("/events", s.handleEvents)

			r.Get("/settings", s.handleGetSettings)
			r.Put("/settings", s.handlePutSettings)
		})

		// WebSocket channels (auth and origin checked at upgrade).
		r.Get("/ws/metrics", s.handleWSMetrics)
		r.Get("/ws/logs", s.handleWSLogs)
		r.Get("/ws/jobs", s.handleWSJobs)
	})

	// Embedded SPA for everything else.
	r.NotFound(s.spaHandler())
	return r
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// actor extracts the authenticated username for audit logging.
func (s *Server) actor(r *http.Request) string {
	if u, ok := r.Context().Value(ctxUser).(string); ok {
		return u
	}
	return "system"
}
