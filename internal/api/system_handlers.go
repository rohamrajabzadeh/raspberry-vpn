package api

import (
	"log"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"time"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/version"
)

func (s *Server) handleSystemSummary(w http.ResponseWriter, _ *http.Request) {
	hostname, _ := os.Hostname()
	if s.driver.Kind() == "mock" {
		hostname = "raspberrypi" // the dev machine's own name is nobody's business
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"hostname":         hostname,
		"os":               runtime.GOOS + "/" + runtime.GOARCH,
		"driver":           s.driver.Kind(),
		"resberryd":        version.Version,
		"resberryd_commit": version.Commit,
		"singbox_version":  version.SingboxVersion,
		"xray_version":     version.XrayVersion,
		"panel_port":       s.cfg.PanelPort,
		"panel_tls":        s.cfg.PanelTLS,
		"ap_interface":     s.topo.APIface,
		"wan_interface":    s.wanInterface(),
		"ap_cidr":          s.topo.ClientCIDR,
		"mgmt_lan":         s.mgmtLAN(),
	})
}

func (s *Server) handleSystemMetrics(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.metricsFrame())
}

// metricsFrame combines the sysmon snapshot with connection + client info
// into the dashboard's live frame (also pushed over /ws/metrics).
func (s *Server) metricsFrame() map[string]any {
	snap := s.mon.Latest()
	status := s.core.Status()
	// Count devices actually associated right now; DHCP leases outlive the
	// connection by hours and would overstate it.
	clients := 0
	if stations, err := s.driver.StationDump(s.topo.APIface); err == nil {
		clients = len(stations)
	}
	return map[string]any{
		"metrics":       snap,
		"state":         status.State,
		"active_tag":    status.ActiveTag,
		"xray_active":   status.XrayActive,
		"clients_count": clients,
		"ts":            time.Now().Unix(),
	}
}

func (s *Server) handleMetricsHistory(w http.ResponseWriter, r *http.Request) {
	hours := 24
	if h := r.URL.Query().Get("hours"); h != "" {
		if n, err := strconv.Atoi(h); err == nil && n > 0 && n <= 48 {
			hours = n
		}
	}
	since := time.Now().Add(-time.Duration(hours) * time.Hour).Unix()
	metrics, err := s.store.MetricsSince(since)
	if err != nil {
		internalErr(w, "read metrics history", err)
		return
	}
	writeJSON(w, http.StatusOK, orEmpty(metrics))
}

// handleReboot and handleShutdown answer first and act a moment later, so the
// panel receives the confirmation before the device goes away.
func (s *Server) handleReboot(w http.ResponseWriter, r *http.Request) {
	s.logEvent(s.actor(r), "system.reboot", true, nil)
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "restarting"})
	s.powerSoon("reboot", s.driver.Reboot)
}

func (s *Server) handleShutdown(w http.ResponseWriter, r *http.Request) {
	s.logEvent(s.actor(r), "system.shutdown", true, nil)
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "shutting down"})
	s.powerSoon("shutdown", s.driver.Poweroff)
}

func (s *Server) powerSoon(what string, fn func() error) {
	go func() {
		time.Sleep(1500 * time.Millisecond)
		if err := fn(); err != nil {
			log.Printf("api: %s failed: %v", what, err)
			s.logEvent("system", "system."+what, false, map[string]any{"error": err.Error()})
		}
	}()
}
