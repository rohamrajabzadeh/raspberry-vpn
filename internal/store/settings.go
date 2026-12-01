package store

import (
	"database/sql"
	"encoding/json"
	"errors"
)

// Settings keys. Values are stored as strings; JSON blobs for
// structured settings.
const (
	KeySelectedServer  = "selected_server"   // outbound tag: srv-<id> | direct | auto
	KeyKillSwitch      = "kill_switch"       // "on" | "off"
	KeyDNSProfile      = "dns_profile"       // JSON core.DNSProfile
	KeyWiFiConfig      = "wifi_config"       // JSON wifi.Config
	KeySubRefreshHours = "sub_refresh_hours" // int
	KeyHealthIntervalM = "health_interval_m" // int (minutes)
	KeyTunMTU          = "tun_mtu"           // int
	KeyMgmtLAN         = "mgmt_lan"          // CIDR
	KeyChain           = "chain"             // JSON core.Chain (two-hop route)
	KeySpeedtestRegion = "speedtest_region"  // "global" | "ir": where the direct speed test downloads from
)

// GetSetting returns the raw string value for key, or ("", false) if unset.
func (s *Store) GetSetting(key string) (string, bool, error) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return v, true, nil
}

// SetSetting upserts a raw string value.
func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(`
		INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// SetSettings upserts several values atomically: either all are stored or
// none is.
func (s *Store) SetSettings(values map[string]string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for k, v := range values {
		if _, err := tx.Exec(`
			INSERT INTO settings (key, value) VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value`, k, v); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DeleteSetting removes a key (so its default applies again).
func (s *Store) DeleteSetting(key string) error {
	_, err := s.db.Exec(`DELETE FROM settings WHERE key = ?`, key)
	return err
}

// GetSettingOr returns the value for key or def when unset.
func (s *Store) GetSettingOr(key, def string) (string, error) {
	v, ok, err := s.GetSetting(key)
	if err != nil {
		return "", err
	}
	if !ok {
		return def, nil
	}
	return v, nil
}

// GetJSON unmarshals a JSON-valued setting into dst. Returns false if unset.
func (s *Store) GetJSON(key string, dst any) (bool, error) {
	v, ok, err := s.GetSetting(key)
	if err != nil || !ok {
		return false, err
	}
	return true, json.Unmarshal([]byte(v), dst)
}

// SetJSON stores a value as JSON.
func (s *Store) SetJSON(key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.SetSetting(key, string(b))
}

// AllSettings returns every setting as a map (for the settings API).
func (s *Store) AllSettings() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT key, value FROM settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}
