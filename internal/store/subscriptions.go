package store

import (
	"database/sql"
	"time"
)

// Subscription is a stored subscription link and its last-fetch metadata.
type Subscription struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	URL            string `json:"url"`
	FetchViaTunnel bool   `json:"fetch_via_tunnel"`
	LastFetchAt    *int64 `json:"last_fetch_at"`
	LastStatus     string `json:"last_status"`
	Upload         int64  `json:"userinfo_upload"`
	Download       int64  `json:"userinfo_download"`
	Total          int64  `json:"userinfo_total"`
	Expire         int64  `json:"userinfo_expire"`
	CreatedAt      int64  `json:"created_at"`
}

// CreateSubscription inserts a new subscription.
func (s *Store) CreateSubscription(sub *Subscription) error {
	if sub.CreatedAt == 0 {
		sub.CreatedAt = time.Now().Unix()
	}
	_, err := s.db.Exec(`
		INSERT INTO subscriptions (id, name, url, fetch_via_tunnel, created_at)
		VALUES (?, ?, ?, ?, ?)`,
		sub.ID, sub.Name, sub.URL, boolInt(sub.FetchViaTunnel), sub.CreatedAt)
	return err
}

// ListSubscriptions returns all subscriptions, newest first.
func (s *Store) ListSubscriptions() ([]*Subscription, error) {
	rows, err := s.db.Query(`
		SELECT id, name, url, fetch_via_tunnel, last_fetch_at, last_status,
		       userinfo_upload, userinfo_download, userinfo_total, userinfo_expire, created_at
		FROM subscriptions ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSubs(rows)
}

// GetSubscription returns one subscription, or (nil, nil) if absent.
func (s *Store) GetSubscription(id string) (*Subscription, error) {
	rows, err := s.db.Query(`
		SELECT id, name, url, fetch_via_tunnel, last_fetch_at, last_status,
		       userinfo_upload, userinfo_download, userinfo_total, userinfo_expire, created_at
		FROM subscriptions WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list, err := scanSubs(rows)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return list[0], nil
}

// SetSubscriptionError records a failed refresh. last_fetch_at is left alone
// so the auto-refresh loop retries on its next tick instead of waiting a
// whole interval after one transient failure.
func (s *Store) SetSubscriptionError(id, status string) error {
	_, err := s.db.Exec(`UPDATE subscriptions SET last_status = ? WHERE id = ?`, status, id)
	return err
}

// SetSubscriptionName renames a subscription.
func (s *Store) SetSubscriptionName(id, name string) error {
	return s.updateOne(`UPDATE subscriptions SET name = ? WHERE id = ?`, name, id)
}

// UpdateSubscriptionMeta records a successful refresh.
func (s *Store) UpdateSubscriptionMeta(id, status string, ui *SubUserInfo) error {
	now := time.Now().Unix()
	if ui == nil {
		_, err := s.db.Exec(
			`UPDATE subscriptions SET last_fetch_at = ?, last_status = ? WHERE id = ?`,
			now, status, id)
		return err
	}
	_, err := s.db.Exec(`
		UPDATE subscriptions SET last_fetch_at = ?, last_status = ?,
		    userinfo_upload = ?, userinfo_download = ?, userinfo_total = ?, userinfo_expire = ?
		WHERE id = ?`,
		now, status, ui.Upload, ui.Download, ui.Total, ui.Expire, id)
	return err
}

// SubUserInfo mirrors the decoded subscription-userinfo header.
type SubUserInfo struct {
	Upload, Download, Total, Expire int64
}

// SetSubscriptionTunnelFetch toggles the fetch-via-tunnel flag.
func (s *Store) SetSubscriptionTunnelFetch(id string, viaTunnel bool) error {
	return s.updateOne(`UPDATE subscriptions SET fetch_via_tunnel = ? WHERE id = ?`, boolInt(viaTunnel), id)
}

// DeleteSubscription removes a subscription; its servers' subscription_id is
// set NULL by the FK, then we drop the now-orphaned servers.
func (s *Store) DeleteSubscription(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM servers WHERE subscription_id = ?`, id); err != nil {
		return err
	}
	res, err := tx.Exec(`DELETE FROM subscriptions WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

func scanSubs(rows *sql.Rows) ([]*Subscription, error) {
	var out []*Subscription
	for rows.Next() {
		var (
			sub         Subscription
			viaTunnel   int
			lastFetchAt sql.NullInt64
		)
		if err := rows.Scan(&sub.ID, &sub.Name, &sub.URL, &viaTunnel, &lastFetchAt,
			&sub.LastStatus, &sub.Upload, &sub.Download, &sub.Total, &sub.Expire, &sub.CreatedAt); err != nil {
			return nil, err
		}
		sub.FetchViaTunnel = viaTunnel == 1
		sub.LastFetchAt = nullableInt64(lastFetchAt)
		out = append(out, &sub)
	}
	return out, rows.Err()
}
