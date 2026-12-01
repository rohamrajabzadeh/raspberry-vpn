package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/model"
)

// Server is a stored server: its full parsed profile plus operational state
// (enable flag, health metrics) that the panel manages.
type Server struct {
	Profile     *model.ServerProfile `json:"profile"`
	Enabled     bool                 `json:"enabled"`
	SortOrder   int                  `json:"sort_order"`
	TCPms       *int                 `json:"tcp_ms"`
	ICMPms      *int                 `json:"icmp_ms"`
	Delayms     *int                 `json:"delay_ms"`
	TestedAt    *int64               `json:"tested_at"`
	SuccessRate float64              `json:"success_rate"`
	Stale       bool                 `json:"stale"`
}

// ErrNotFound is returned when a row addressed by ID does not exist.
var ErrNotFound = errors.New("not found")

const upsertServerSQL = `
	INSERT INTO servers (id, subscription_id, name, protocol, address, port,
	                     profile_json, engine, enabled, sort_order, stale)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0)
	ON CONFLICT(id) DO UPDATE SET
	    subscription_id = excluded.subscription_id,
	    name            = excluded.name,
	    protocol        = excluded.protocol,
	    address         = excluded.address,
	    port            = excluded.port,
	    profile_json    = excluded.profile_json,
	    sort_order      = excluded.sort_order,
	    stale           = 0`

// UpsertServer inserts or updates a server, keyed by its stable ID. On update
// the user's choices are preserved: the enabled flag, the engine override,
// the custom name and the health columns are left alone, so a subscription
// refresh never resets them.
func (s *Store) UpsertServer(srv *Server) error {
	return upsertServer(s.db, srv)
}

type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

func upsertServer(db execer, srv *Server) error {
	profileJSON, err := json.Marshal(srv.Profile)
	if err != nil {
		return err
	}
	p := srv.Profile
	_, err = db.Exec(upsertServerSQL,
		p.ID, nullStr(p.SubscriptionID), p.Name, string(p.Protocol), p.Server, p.Port,
		string(profileJSON), string(p.Engine), boolInt(srv.Enabled), srv.SortOrder)
	return err
}

// ReplaceSubscriptionServers makes a subscription's server set match a fresh
// fetch, atomically: servers still present are updated in place (keeping the
// user's enable/engine/name choices and health history), new ones are added
// enabled, and ones that disappeared are deleted — except those in keep
// (the active route's servers, which must not vanish from under the engine).
// It returns how many servers were removed.
func (s *Store) ReplaceSubscriptionServers(subID string, profiles []*model.ServerProfile, keep []string) (removed int, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`UPDATE servers SET stale = 1 WHERE subscription_id = ?`, subID); err != nil {
		return 0, err
	}
	for i, p := range profiles {
		p.SubscriptionID = subID
		if err := upsertServer(tx, &Server{Profile: p, Enabled: true, SortOrder: i}); err != nil {
			return 0, err
		}
	}
	q := `DELETE FROM servers WHERE subscription_id = ? AND stale = 1`
	args := []any{subID}
	for _, id := range keep {
		if id != "" {
			q += ` AND id != ?`
			args = append(args, id)
		}
	}
	res, err := tx.Exec(q, args...)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), tx.Commit()
}

// SubscriptionServerCounts returns how many servers each subscription owns.
func (s *Store) SubscriptionServerCounts() (map[string]int, error) {
	rows, err := s.db.Query(`SELECT subscription_id, COUNT(*) FROM servers WHERE subscription_id IS NOT NULL GROUP BY subscription_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// SubscriptionServerIDs returns the IDs of a subscription's servers.
func (s *Store) SubscriptionServerIDs(subID string) ([]string, error) {
	rows, err := s.db.Query(`SELECT id FROM servers WHERE subscription_id = ?`, subID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ListServers returns all servers ordered by sort_order then name.
func (s *Store) ListServers() ([]*Server, error) {
	rows, err := s.db.Query(`
		SELECT profile_json, engine, custom_name, enabled, sort_order,
		       last_tcp_ms, last_icmp_ms, last_delay_ms, last_tested_at,
		       success_rate, stale
		FROM servers ORDER BY sort_order, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanServers(rows)
}

// EnabledServers returns only enabled, non-stale servers — the set that gets
// rendered into engine configs.
func (s *Store) EnabledServers() ([]*Server, error) {
	rows, err := s.db.Query(`
		SELECT profile_json, engine, custom_name, enabled, sort_order,
		       last_tcp_ms, last_icmp_ms, last_delay_ms, last_tested_at,
		       success_rate, stale
		FROM servers WHERE enabled = 1 ORDER BY sort_order, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanServers(rows)
}

// GetServer returns one server by ID, or (nil, nil) if not found.
func (s *Store) GetServer(id string) (*Server, error) {
	rows, err := s.db.Query(`
		SELECT profile_json, engine, custom_name, enabled, sort_order,
		       last_tcp_ms, last_icmp_ms, last_delay_ms, last_tested_at,
		       success_rate, stale
		FROM servers WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list, err := scanServers(rows)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return list[0], nil
}

// SetServerEnabled toggles a server's enabled flag.
func (s *Store) SetServerEnabled(id string, enabled bool) error {
	return s.updateOne(`UPDATE servers SET enabled = ? WHERE id = ?`, boolInt(enabled), id)
}

// RenameServer sets the user's name for a server; "" restores the name from
// its share link.
func (s *Store) RenameServer(id, name string) error {
	return s.updateOne(`UPDATE servers SET custom_name = ? WHERE id = ?`, name, id)
}

// SetServerEngine sets the per-server engine override ("", "sing-box", "xray").
func (s *Store) SetServerEngine(id string, engine model.Engine) error {
	return s.updateOne(`UPDATE servers SET engine = ? WHERE id = ?`, string(engine), id)
}

// DeleteServer removes a server.
func (s *Store) DeleteServer(id string) error {
	return s.updateOne(`DELETE FROM servers WHERE id = ?`, id)
}

// updateOne runs a statement that must affect exactly one row addressed by
// ID, returning ErrNotFound when it matched none.
func (s *Store) updateOne(query string, args ...any) error {
	res, err := s.db.Exec(query, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ServerHealth updates test-result columns after a health check.
type ServerHealth struct {
	TCPms       *int
	ICMPms      *int
	Delayms     *int
	TestedAt    int64
	SuccessRate float64
}

func (s *Store) UpdateServerHealth(id string, h ServerHealth) error {
	_, err := s.db.Exec(`
		UPDATE servers SET last_tcp_ms = ?, last_icmp_ms = ?, last_delay_ms = ?,
		       last_tested_at = ?, success_rate = ? WHERE id = ?`,
		nullInt(h.TCPms), nullInt(h.ICMPms), nullInt(h.Delayms), h.TestedAt, h.SuccessRate, id)
	return err
}

func scanServers(rows *sql.Rows) ([]*Server, error) {
	var out []*Server
	for rows.Next() {
		var (
			profileJSON      string
			engine           string
			customName       string
			enabled          int
			sortOrder        int
			tcp, icmp, delay sql.NullInt64
			testedAt         sql.NullInt64
			successRate      float64
			stale            int
		)
		if err := rows.Scan(&profileJSON, &engine, &customName, &enabled, &sortOrder,
			&tcp, &icmp, &delay, &testedAt, &successRate, &stale); err != nil {
			return nil, err
		}
		var p model.ServerProfile
		if err := json.Unmarshal([]byte(profileJSON), &p); err != nil {
			return nil, fmt.Errorf("decode profile: %w", err)
		}
		// The override columns win over what the link said.
		p.Engine = model.Engine(engine)
		if customName != "" {
			p.Name = customName
		}
		out = append(out, &Server{
			Profile:     &p,
			Enabled:     enabled == 1,
			SortOrder:   sortOrder,
			TCPms:       nullableInt(tcp),
			ICMPms:      nullableInt(icmp),
			Delayms:     nullableInt(delay),
			TestedAt:    nullableInt64(testedAt),
			SuccessRate: successRate,
			Stale:       stale == 1,
		})
	}
	return out, rows.Err()
}
