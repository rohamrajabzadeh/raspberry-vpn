// Package sysmon samples host metrics on a ticker, derives per-second
// throughput rates from cumulative counters, pushes live snapshots to
// subscribers (the WebSocket hub), and stores one record per minute holding
// the byte totals transferred during that minute.
package sysmon

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/store"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/system"
)

// Snapshot is a live metrics frame with derived per-second rates.
type Snapshot struct {
	CPUPercent  float64 `json:"cpu_percent"`
	MemUsed     uint64  `json:"mem_used"`
	MemTotal    uint64  `json:"mem_total"`
	MemPercent  float64 `json:"mem_percent"`
	DiskUsed    uint64  `json:"disk_used"`
	DiskTotal   uint64  `json:"disk_total"`
	DiskPercent float64 `json:"disk_percent"`
	TempC       float64 `json:"temp_c"`
	Uptime      uint64  `json:"uptime"`

	// Per-second rates (bytes/s) derived from counter deltas.
	Rates map[string]Rate `json:"rates"`
	TS    int64           `json:"ts"`
}

// Rate is per-second throughput for one interface.
type Rate struct {
	RxBps float64 `json:"rx_bps"`
	TxBps float64 `json:"tx_bps"`
}

// Monitor runs the sampling loop.
type Monitor struct {
	drv   system.SystemDriver
	store *store.Store

	mu       sync.RWMutex
	latest   Snapshot
	prev     system.SysMetrics
	prevTime time.Time
	haveprev bool
	subs     map[int]chan Snapshot
	nextSub  int

	// Interfaces whose traffic is persisted, and the bytes they moved since
	// the last persist (reset by takeTotals).
	wanIface, tunIface string
	wanAcc, tunAcc     byteTotals
}

// byteTotals is bytes received/sent over a period.
type byteTotals struct{ rx, tx uint64 }

func (t *byteTotals) add(rx, tx uint64) { t.rx += rx; t.tx += tx }

// Default interface names for the persisted WAN and tunnel totals.
const (
	DefaultWANIface = "eth0"
	DefaultTunIface = "tun0"
)

func New(drv system.SystemDriver, st *store.Store) *Monitor {
	return &Monitor{
		drv: drv, store: st, subs: map[int]chan Snapshot{},
		wanIface: DefaultWANIface, tunIface: DefaultTunIface,
	}
}

// SetInterfaces chooses which interfaces feed the stored per-minute totals:
// wan -> rx_bytes/tx_bytes, tun -> tun_rx/tun_tx. An empty name keeps the
// current one. Changing a name discards that interface's partial total for
// the minute in progress (it belonged to the old interface). Live Rates are
// unaffected: they always cover every interface the driver reports.
func (m *Monitor) SetInterfaces(wan, tun string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if wan != "" && wan != m.wanIface {
		m.wanIface, m.wanAcc = wan, byteTotals{}
	}
	if tun != "" && tun != m.tunIface {
		m.tunIface, m.tunAcc = tun, byteTotals{}
	}
}

// Latest returns the most recent snapshot.
func (m *Monitor) Latest() Snapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.latest
}

// Subscribe returns a channel of snapshots and an unsubscribe func. The
// channel is buffered and drops frames if the consumer is slow.
func (m *Monitor) Subscribe() (<-chan Snapshot, func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := m.nextSub
	m.nextSub++
	ch := make(chan Snapshot, 4)
	m.subs[id] = ch
	return ch, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if c, ok := m.subs[id]; ok {
			close(c)
			delete(m.subs, id)
		}
	}
}

// Run samples every second, publishes snapshots, and at each minute
// boundary stores a record for the minute that just ended; prunes to 48h.
// Blocks until ctx done.
//
// A stored record's TS is the start of the minute it covers, and its byte
// fields are the totals moved during that minute. The first record after
// start covers a partial minute.
func (m *Monitor) Run(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var curMinute int64
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			snap := m.sample(now)
			m.publish(snap)

			minute := now.Unix() / 60 * 60
			if curMinute == 0 {
				curMinute = minute
			}
			if minute != curMinute {
				m.persist(curMinute, snap)
				curMinute = minute
			}
		}
	}
}

func (m *Monitor) sample(now time.Time) Snapshot {
	cur, err := m.drv.Metrics()
	if err != nil {
		return m.Latest()
	}
	snap := Snapshot{
		CPUPercent:  cur.CPUPercent,
		MemUsed:     cur.MemUsed,
		MemTotal:    cur.MemTotal,
		MemPercent:  cur.MemPercent,
		DiskUsed:    cur.DiskUsed,
		DiskTotal:   cur.DiskTotal,
		DiskPercent: cur.DiskPercent,
		TempC:       cur.TempC,
		Uptime:      cur.Uptime,
		Rates:       map[string]Rate{},
		TS:          now.Unix(),
	}

	m.mu.Lock()
	if m.haveprev {
		dt := now.Sub(m.prevTime).Seconds()
		if dt > 0 {
			for name, c := range cur.Interfaces {
				p, ok := m.prev.Interfaces[name]
				if !ok {
					continue
				}
				snap.Rates[name] = Rate{
					RxBps: rateOf(c.RxBytes, p.RxBytes, dt),
					TxBps: rateOf(c.TxBytes, p.TxBytes, dt),
				}
			}
		}
	}
	if m.haveprev {
		// Byte totals for the persisted record. Independent of dt: these are
		// counter deltas, not rates.
		m.wanAcc.add(deltaOf(cur.Interfaces, m.prev.Interfaces, m.wanIface))
		m.tunAcc.add(deltaOf(cur.Interfaces, m.prev.Interfaces, m.tunIface))
	}
	m.prev = cur
	m.prevTime = now
	m.haveprev = true
	m.latest = snap
	m.mu.Unlock()
	return snap
}

func (m *Monitor) publish(snap Snapshot) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ch := range m.subs {
		select {
		case ch <- snap:
		default: // drop if subscriber is slow
		}
	}
}

// takeTotals returns the bytes accumulated since the previous call and
// starts a new period.
func (m *Monitor) takeTotals() (wan, tun byteTotals) {
	m.mu.Lock()
	defer m.mu.Unlock()
	wan, tun = m.wanAcc, m.tunAcc
	m.wanAcc, m.tunAcc = byteTotals{}, byteTotals{}
	return wan, tun
}

// persist stores the record for the minute starting at `minute`: the byte
// totals accumulated since the previous persist, plus the CPU/memory/
// temperature reading at the end of the minute. Store errors are logged; the
// totals of a failed write are not carried over (the record is lost, the
// next minute is still correct).
func (m *Monitor) persist(minute int64, snap Snapshot) {
	wan, tun := m.takeTotals() // always reset, so periods stay one minute long
	if m.store == nil {
		return
	}
	rec := &store.Metric{
		TS: minute, CPU: snap.CPUPercent, Mem: snap.MemPercent, Temp: snap.TempC,
		RxBytes: clampInt64(wan.rx), TxBytes: clampInt64(wan.tx),
		TunRx: clampInt64(tun.rx), TunTx: clampInt64(tun.tx),
	}
	if err := m.store.InsertMetric(rec); err != nil {
		log.Printf("sysmon: store minute metrics (ts=%d): %v", minute, err)
	}
	if err := m.store.PruneMetrics(minute - 48*3600); err != nil {
		log.Printf("sysmon: prune metrics: %v", err)
	}
}

// deltaOf returns the bytes an interface moved between two counter readings.
//
//   - Absent now (interface gone, e.g. tun0 during an engine restart): 0.
//   - Present now but not before: the interface was just (re)created, its
//     counters started at zero, so the current values are the bytes moved.
//   - Counter went backwards (interface re-created between two samples, or
//     a counter reset): same reasoning, count the current value.
//
// rx and tx are handled independently.
func deltaOf(cur, prev map[string]system.NetCounters, name string) (rx, tx uint64) {
	c, ok := cur[name]
	if !ok {
		return 0, 0
	}
	p := prev[name] // zero value when absent
	return counterDelta(c.RxBytes, p.RxBytes), counterDelta(c.TxBytes, p.TxBytes)
}

func counterDelta(cur, prev uint64) uint64 {
	if cur < prev {
		return cur
	}
	return cur - prev
}

func clampInt64(v uint64) int64 {
	const max = 1<<63 - 1
	if v > max {
		return max
	}
	return int64(v)
}

// rateOf returns the per-second rate, guarding against counter resets.
func rateOf(cur, prev uint64, dt float64) float64 {
	if cur < prev { // counter reset (iface bounced)
		return 0
	}
	return float64(cur-prev) / dt
}
