package api

import (
	"bytes"
	"fmt"
	"log"
	"net/http"
	"sort"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/store"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/wifi"
)

const hostapdConf = "/etc/hostapd/hostapd.conf"

// currentWiFi returns the stored AP settings. The interface always comes
// from the gateway's topology, never from stored or submitted data.
func (s *Server) currentWiFi() wifi.Config {
	c := wifi.Default()
	_, _ = s.store.GetJSON(store.KeyWiFiConfig, &c)
	c.Interface = s.topo.APIface
	return c
}

// allowedChannels asks the radio which channels the regulatory domain
// permits; nil when that is unknown (validation then uses a safe subset).
func (s *Server) allowedChannels() map[string][]int {
	allowed, err := s.driver.AllowedChannels(s.topo.APIface)
	if err != nil {
		return nil
	}
	return allowed
}

// checkWiFi runs every validation a config must pass before it is rendered.
func (s *Server) checkWiFi(cfg wifi.Config) (wifi.Config, error) {
	cfg.Interface = s.topo.APIface
	cfg = cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	if err := cfg.ValidateChannels(s.allowedChannels()); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// ApplyWiFiStartup seeds the WiFi config from install-time settings on first
// run and makes sure the access point is up. hostapd is restarted only when
// its config file actually differs from the stored settings or it is not
// running: bouncing it on every daemon start would disconnect every client
// each time the panel is upgraded or restarted.
func (s *Server) ApplyWiFiStartup() error {
	cfg := s.currentWiFi()
	if _, ok, _ := s.store.GetSetting(store.KeyWiFiConfig); !ok {
		if iw := s.cfg.InitialWiFi; iw != nil {
			if iw.SSID != "" {
				cfg.SSID = iw.SSID
			}
			if iw.Passphrase != "" {
				cfg.Passphrase = iw.Passphrase
			}
			if iw.Country != "" {
				cfg.Country = iw.Country
			}
			if iw.Band != "" {
				cfg.Band = wifi.Band(iw.Band)
			}
			if iw.Channel != 0 {
				cfg.Channel = iw.Channel
			}
		}
		if err := s.store.SetJSON(store.KeyWiFiConfig, cfg); err != nil {
			return fmt.Errorf("store initial WiFi settings: %w", err)
		}
	}
	// Channels are not checked against the radio here: at boot the regulatory
	// domain may not be loaded yet, and these settings already ran before.
	cfg = cfg.Normalize()
	rendered, err := cfg.RenderChecked()
	if err != nil {
		return fmt.Errorf("stored WiFi settings are invalid (fix them on the WiFi page): %w", err)
	}

	current, _ := s.driver.ReadFile(hostapdConf)
	active, _ := s.driver.ServiceActive("hostapd")
	if !bytes.Equal(current, []byte(rendered)) {
		if err := s.driver.WriteFile(hostapdConf, []byte(rendered), 0o600); err != nil {
			return fmt.Errorf("write hostapd config: %w", err)
		}
		active = false
	}
	if !active {
		if err := s.driver.RestartService("hostapd"); err != nil {
			return fmt.Errorf("start hostapd: %w", err)
		}
	}
	if up, _ := s.driver.ServiceActive("dnsmasq"); !up {
		if err := s.driver.RestartService("dnsmasq"); err != nil {
			return fmt.Errorf("start dnsmasq: %w", err)
		}
	}
	return nil
}

func (s *Server) handleGetWiFi(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"config":       s.currentWiFi(),
		"capabilities": wifi.CapsFor([]string{s.topo.APIface}, s.allowedChannels()),
	})
}

// handlePutWiFi applies new AP settings. If hostapd rejects them, the previous
// config file is put back and hostapd restarted on it, so a bad combination
// cannot leave the access point down (and an admin on that WiFi locked out).
// The settings are stored only once the AP is running on them.
func (s *Server) handlePutWiFi(w http.ResponseWriter, r *http.Request) {
	var req wifi.Config
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	cfg, err := s.checkWiFi(req)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_wifi", err.Error())
		return
	}
	rendered, err := cfg.RenderChecked()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_wifi", err.Error())
		return
	}

	previous, _ := s.driver.ReadFile(hostapdConf)
	if err := s.driver.WriteFile(hostapdConf, []byte(rendered), 0o600); err != nil {
		internalErr(w, "write hostapd config", err)
		return
	}
	if err := s.driver.RestartService("hostapd"); err != nil {
		detail := err.Error()
		if len(previous) > 0 {
			if werr := s.driver.WriteFile(hostapdConf, previous, 0o600); werr != nil {
				log.Printf("api: restore hostapd config: %v", werr)
			} else if rerr := s.driver.RestartService("hostapd"); rerr != nil {
				log.Printf("api: restart hostapd on the previous config: %v", rerr)
				detail += "; the previous settings could not be restored either"
			}
		}
		s.logEvent(s.actor(r), "wifi.update", false, map[string]any{"ssid": cfg.SSID, "band": cfg.Band})
		writeErrDetail(w, http.StatusBadGateway, "restart_failed",
			"the access point rejected these settings; the previous ones were kept", detail)
		return
	}
	if err := s.store.SetJSON(store.KeyWiFiConfig, cfg); err != nil {
		internalErr(w, "save WiFi settings", err)
		return
	}
	s.logEvent(s.actor(r), "wifi.update", true, map[string]any{"ssid": cfg.SSID, "band": cfg.Band})
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "config": cfg})
}

// clientRow merges a station dump entry with its DHCP lease.
type clientRow struct {
	MAC        string  `json:"mac"`
	IP         string  `json:"ip"`
	Hostname   string  `json:"hostname"`
	SignalDBm  int     `json:"signal_dbm"`
	RxRateMbps float64 `json:"rx_rate_mbps"`
	TxRateMbps float64 `json:"tx_rate_mbps"`
	ConnectedS int     `json:"connected_s"`
}

func (s *Server) handleWiFiClients(w http.ResponseWriter, _ *http.Request) {
	stations, _ := s.driver.StationDump(s.topo.APIface)
	leases, _ := s.driver.Leases()

	leaseByMAC := map[string]struct {
		ip, host string
	}{}
	for _, l := range leases {
		leaseByMAC[normMAC(l.MAC)] = struct{ ip, host string }{l.IP, l.Hostname}
	}

	rows := make([]clientRow, 0, len(stations))
	for _, st := range stations {
		row := clientRow{
			MAC: st.MAC, SignalDBm: st.SignalDBm,
			RxRateMbps: st.RxRateMbps, TxRateMbps: st.TxRateMbps, ConnectedS: st.ConnectedS,
		}
		if l, ok := leaseByMAC[normMAC(st.MAC)]; ok {
			row.IP, row.Hostname = l.ip, l.host
		}
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].SignalDBm > rows[j].SignalDBm })
	writeJSON(w, http.StatusOK, rows)
}

func normMAC(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		out = append(out, c)
	}
	return string(out)
}
