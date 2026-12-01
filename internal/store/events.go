package store

import (
	"encoding/json"
	"time"
)

// Event is an audit-trail entry.
type Event struct {
	ID     int64          `json:"id"`
	TS     int64          `json:"ts"`
	Actor  string         `json:"actor"`
	Kind   string         `json:"kind"`
	Detail map[string]any `json:"detail"`
	OK     bool           `json:"ok"`
}

const maxActorLen = 64

// LogEvent records an audit event. Detail may be nil.
func (s *Store) LogEvent(actor, kind string, ok bool, detail map[string]any) error {
	if detail == nil {
		detail = map[string]any{}
	}
	// The actor can come from an unauthenticated request; never store more
	// than a name's worth of it.
	if len(actor) > maxActorLen {
		actor = actor[:maxActorLen]
	}
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO events (ts, actor, kind, detail_json, ok) VALUES (?, ?, ?, ?, ?)`,
		time.Now().Unix(), actor, kind, string(b), boolInt(ok))
	return err
}

// ListEvents returns events newest-first, paginated.
func (s *Store) ListEvents(limit, offset int) ([]*Event, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.Query(`
		SELECT id, ts, actor, kind, detail_json, ok
		FROM events ORDER BY id DESC LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*Event
	for rows.Next() {
		var (
			e      Event
			detail string
			ok     int
		)
		if err := rows.Scan(&e.ID, &e.TS, &e.Actor, &e.Kind, &detail, &ok); err != nil {
			return nil, err
		}
		e.OK = ok == 1
		_ = json.Unmarshal([]byte(detail), &e.Detail)
		out = append(out, &e)
	}
	return out, rows.Err()
}

// PruneEvents keeps only the most recent `keep` events.
func (s *Store) PruneEvents(keep int) error {
	_, err := s.db.Exec(`
		DELETE FROM events WHERE id NOT IN (
			SELECT id FROM events ORDER BY id DESC LIMIT ?
		)`, keep)
	return err
}
