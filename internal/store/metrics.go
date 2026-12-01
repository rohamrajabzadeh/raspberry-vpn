package store

import "time"

// SpeedTest is a stored speed-test result.
type SpeedTest struct {
	ID        int64   `json:"id"`
	Mode      string  `json:"mode"` // direct | tunnel
	ServerID  string  `json:"server_id"`
	DownMbps  float64 `json:"down_mbps"`
	UpMbps    float64 `json:"up_mbps"`
	LatencyMs int     `json:"latency_ms"`
	JitterMs  int     `json:"jitter_ms"`
	RanAt     int64   `json:"ran_at"`
}

func (s *Store) InsertSpeedTest(st *SpeedTest) error {
	if st.RanAt == 0 {
		st.RanAt = time.Now().Unix()
	}
	res, err := s.db.Exec(`
		INSERT INTO speedtests (mode, server_id, down_mbps, up_mbps, latency_ms, jitter_ms, ran_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		st.Mode, nullStr(st.ServerID), st.DownMbps, st.UpMbps, st.LatencyMs, st.JitterMs, st.RanAt)
	if err != nil {
		return err
	}
	st.ID, _ = res.LastInsertId()
	return nil
}

func (s *Store) ListSpeedTests(limit int) ([]*SpeedTest, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.Query(`
		SELECT id, mode, COALESCE(server_id, ''), down_mbps, up_mbps, latency_ms, jitter_ms, ran_at
		FROM speedtests ORDER BY ran_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*SpeedTest
	for rows.Next() {
		var st SpeedTest
		if err := rows.Scan(&st.ID, &st.Mode, &st.ServerID, &st.DownMbps, &st.UpMbps,
			&st.LatencyMs, &st.JitterMs, &st.RanAt); err != nil {
			return nil, err
		}
		out = append(out, &st)
	}
	return out, rows.Err()
}

// Metric is one minute-aligned system metrics sample.
type Metric struct {
	TS      int64   `json:"ts"`
	CPU     float64 `json:"cpu"`
	Mem     float64 `json:"mem"`
	Temp    float64 `json:"temp"`
	RxBytes int64   `json:"rx_bytes"`
	TxBytes int64   `json:"tx_bytes"`
	TunRx   int64   `json:"tun_rx"`
	TunTx   int64   `json:"tun_tx"`
}

// InsertMetric upserts a minute sample (PK on ts makes re-writes idempotent).
func (s *Store) InsertMetric(m *Metric) error {
	_, err := s.db.Exec(`
		INSERT INTO metrics_minutely (ts, cpu, mem, temp, rx_bytes, tx_bytes, tun_rx, tun_tx)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(ts) DO UPDATE SET
		    cpu=excluded.cpu, mem=excluded.mem, temp=excluded.temp,
		    rx_bytes=excluded.rx_bytes, tx_bytes=excluded.tx_bytes,
		    tun_rx=excluded.tun_rx, tun_tx=excluded.tun_tx`,
		m.TS, m.CPU, m.Mem, m.Temp, m.RxBytes, m.TxBytes, m.TunRx, m.TunTx)
	return err
}

// MetricsSince returns samples with ts >= since, oldest-first.
func (s *Store) MetricsSince(since int64) ([]*Metric, error) {
	rows, err := s.db.Query(`
		SELECT ts, cpu, mem, temp, rx_bytes, tx_bytes, tun_rx, tun_tx
		FROM metrics_minutely WHERE ts >= ? ORDER BY ts`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Metric
	for rows.Next() {
		var m Metric
		if err := rows.Scan(&m.TS, &m.CPU, &m.Mem, &m.Temp,
			&m.RxBytes, &m.TxBytes, &m.TunRx, &m.TunTx); err != nil {
			return nil, err
		}
		out = append(out, &m)
	}
	return out, rows.Err()
}

// PruneMetrics deletes samples older than `before` (48h retention).
func (s *Store) PruneMetrics(before int64) error {
	_, err := s.db.Exec(`DELETE FROM metrics_minutely WHERE ts < ?`, before)
	return err
}
