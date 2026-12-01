package api

import (
	"fmt"
	"net/http"
	"net/netip"
	"sort"
	"strconv"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/store"
)

func (s *Server) handleCoreLogs(w http.ResponseWriter, r *http.Request) {
	engine := r.URL.Query().Get("engine")
	if engine != "xray" {
		engine = "sing-box"
	}
	n := 200
	if l := r.URL.Query().Get("lines"); l != "" {
		if v, err := strconv.Atoi(l); err == nil && v > 0 && v <= 2000 {
			n = v
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"engine": engine,
		"lines":  orEmpty(s.core.Logs(engine, n)),
	})
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	limit, offset := 100, 0
	if l := r.URL.Query().Get("limit"); l != "" {
		if v, err := strconv.Atoi(l); err == nil {
			limit = v
		}
	}
	if o := r.URL.Query().Get("offset"); o != "" {
		if v, err := strconv.Atoi(o); err == nil && v >= 0 {
			offset = v
		}
	}
	events, err := s.store.ListEvents(limit, offset)
	if err != nil {
		internalErr(w, "list events", err)
		return
	}
	writeJSON(w, http.StatusOK, orEmpty(events))
}

// Bounds for the numeric settings. The same limits are enforced by the panel.
const (
	minMTU, maxMTU               = 1280, 1500
	maxRefreshHours              = 720
	minHealthMin, maxHealthMin   = 1, 1440
	defaultMTU, defaultHealthMin = 1400, 10
	defaultRefreshHours          = 12
)

// settingsView is the set of settings the panel edits. All values are
// strings on the wire.
type settingsView struct {
	KillSwitch      string `json:"kill_switch"`
	SubRefreshHrs   string `json:"sub_refresh_hours"`
	HealthInterval  string `json:"health_interval_m"`
	TunMTU          string `json:"tun_mtu"`
	MgmtLAN         string `json:"mgmt_lan"` // "" = detect from the uplink
	SpeedtestRegion string `json:"speedtest_region"`
}

func (s *Server) settings() (settingsView, error) {
	all, err := s.store.AllSettings()
	if err != nil {
		return settingsView{}, err
	}
	return settingsView{
		KillSwitch:      orDefault(all[store.KeyKillSwitch], "on"),
		SubRefreshHrs:   orDefault(all[store.KeySubRefreshHours], strconv.Itoa(defaultRefreshHours)),
		HealthInterval:  orDefault(all[store.KeyHealthIntervalM], strconv.Itoa(defaultHealthMin)),
		TunMTU:          orDefault(all[store.KeyTunMTU], strconv.Itoa(defaultMTU)),
		MgmtLAN:         all[store.KeyMgmtLAN],
		SpeedtestRegion: orDefault(all[store.KeySpeedtestRegion], "global"),
	}, nil
}

func (s *Server) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	v, err := s.settings()
	if err != nil {
		internalErr(w, "read settings", err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// validateSetting checks one setting and returns its canonical stored form.
func validateSetting(key, value string) (string, error) {
	intIn := func(lo, hi int) (string, error) {
		n, err := strconv.Atoi(value)
		if err != nil || n < lo || n > hi {
			return "", fmt.Errorf("%s must be a whole number from %d to %d", key, lo, hi)
		}
		return strconv.Itoa(n), nil
	}
	switch key {
	case store.KeyKillSwitch:
		if value != "on" && value != "off" {
			return "", fmt.Errorf(`kill_switch must be "on" or "off"`)
		}
		return value, nil
	case store.KeySubRefreshHours:
		return intIn(0, maxRefreshHours)
	case store.KeyHealthIntervalM:
		return intIn(minHealthMin, maxHealthMin)
	case store.KeyTunMTU:
		return intIn(minMTU, maxMTU)
	case store.KeyMgmtLAN:
		if value == "" {
			return "", nil // automatic
		}
		p, err := netip.ParsePrefix(value)
		if err != nil || !p.Addr().Is4() || p.Bits() < 8 || p.Bits() > 30 {
			return "", fmt.Errorf("mgmt_lan must be an IPv4 network like 192.168.1.0/24, or empty for automatic")
		}
		return p.Masked().String(), nil
	case store.KeySpeedtestRegion:
		if value != "global" && value != "ir" {
			return "", fmt.Errorf(`speedtest_region must be "global" or "ir"`)
		}
		return value, nil
	}
	return "", fmt.Errorf("unknown setting: %s", key)
}

// handlePutSettings validates the whole request before storing any of it,
// then applies the side effects. If the firewall or the engines reject the
// change, the previous values are restored: a setting that breaks the apply
// must not be left behind to break every later apply and the next boot.
func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var req map[string]string
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid body: every value must be a string")
		return
	}
	next := map[string]string{}
	for k, v := range req {
		canon, err := validateSetting(k, v)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "invalid_setting", err.Error())
			return
		}
		next[k] = canon
	}

	// Snapshot what is about to change, to restore on failure.
	prev := map[string]*string{}
	changed := map[string]string{}
	for k, v := range next {
		old, had, err := s.store.GetSetting(k)
		if err != nil {
			internalErr(w, "read settings", err)
			return
		}
		if had && old == v {
			continue
		}
		if had {
			o := old
			prev[k] = &o
		} else {
			prev[k] = nil
		}
		changed[k] = v
	}
	if len(changed) == 0 {
		s.handleGetSettings(w, r)
		return
	}
	if err := s.store.SetSettings(changed); err != nil {
		internalErr(w, "save settings", err)
		return
	}

	if err := s.applySettings(changed); err != nil {
		s.restoreSettings(prev)
		if rerr := s.applySettings(changed); rerr != nil { // re-apply the old values
			_ = rerr // already degraded; the first error is the one to report
		}
		keys := make([]string, 0, len(changed))
		for k := range changed {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		s.logEvent(s.actor(r), "settings.update", false, map[string]any{"keys": keys})
		writeErrDetail(w, http.StatusBadGateway, "apply_failed",
			"the change could not be applied and was not saved", err.Error())
		return
	}

	keys := make([]string, 0, len(changed))
	for k := range changed {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	s.logEvent(s.actor(r), "settings.update", true, map[string]any{"keys": keys})
	s.handleGetSettings(w, r)
}

// applySettings carries out the side effects of the given keys using the
// values currently in the store.
func (s *Server) applySettings(keys map[string]string) error {
	if _, ok := keys[store.KeyKillSwitch]; ok {
		if err := s.applyKillSwitch(); err != nil {
			return fmt.Errorf("firewall: %w", err)
		}
	}
	_, mtu := keys[store.KeyTunMTU]
	_, lan := keys[store.KeyMgmtLAN]
	if mtu && s.net != nil {
		v, _ := s.store.GetSettingOr(store.KeyTunMTU, strconv.Itoa(defaultMTU))
		n, _ := strconv.Atoi(v)
		if err := s.net.SetTunMTU(n); err != nil {
			return fmt.Errorf("firewall: %w", err)
		}
	}
	if mtu || lan {
		if err := s.applyFromStore(s.base); err != nil {
			return fmt.Errorf("engine: %w", err)
		}
	}
	return nil
}

func (s *Server) restoreSettings(prev map[string]*string) {
	restore := map[string]string{}
	for k, v := range prev {
		if v == nil {
			_ = s.store.DeleteSetting(k)
			continue
		}
		restore[k] = *v
	}
	if len(restore) > 0 {
		_ = s.store.SetSettings(restore)
	}
}
