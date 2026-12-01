package sysmon

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/store"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/system"
)

func TestSampleDerivesRates(t *testing.T) {
	drv := system.NewMockDriver()
	m := New(drv, nil)

	t0 := time.Unix(1000, 0)
	m.sample(t0) // primes counters, no rates yet
	snap := m.sample(t0.Add(time.Second))

	if len(snap.Rates) == 0 {
		t.Fatal("expected derived rates on second sample")
	}
	r, ok := snap.Rates["eth0"]
	if !ok || r.RxBps <= 0 {
		t.Errorf("eth0 rate = %+v, want positive RxBps", r)
	}
	if snap.MemTotal == 0 || snap.CPUPercent < 0 {
		t.Errorf("snapshot fields bad: mem=%d cpu=%v", snap.MemTotal, snap.CPUPercent)
	}
}

func TestSubscribePublish(t *testing.T) {
	drv := system.NewMockDriver()
	m := New(drv, nil)
	ch, unsub := m.Subscribe()
	defer unsub()

	m.publish(Snapshot{CPUPercent: 42})
	select {
	case snap := <-ch:
		if snap.CPUPercent != 42 {
			t.Errorf("got %v", snap.CPUPercent)
		}
	case <-time.After(time.Second):
		t.Fatal("no snapshot received")
	}
}

func TestRateOfCounterReset(t *testing.T) {
	if got := rateOf(5, 100, 1); got != 0 {
		t.Errorf("counter reset should yield 0, got %v", got)
	}
	if got := rateOf(300, 100, 2); got != 100 {
		t.Errorf("rate = %v, want 100", got)
	}
}

// scriptDriver returns scripted interface counters, one map per Metrics call.
type scriptDriver struct {
	*system.MockDriver
	steps []map[string]system.NetCounters
	i     int
}

func (d *scriptDriver) Metrics() (system.SysMetrics, error) {
	s := d.steps[d.i]
	if d.i < len(d.steps)-1 {
		d.i++
	}
	return system.SysMetrics{CPUPercent: 7, MemPercent: 33, TempC: 48, Interfaces: s}, nil
}

func nc(rx, tx uint64) system.NetCounters { return system.NetCounters{RxBytes: rx, TxBytes: tx} }

func script(steps ...map[string]system.NetCounters) *scriptDriver {
	return &scriptDriver{MockDriver: system.NewMockDriver(), steps: steps}
}

func runSteps(m *Monitor, n int) {
	t0 := time.Unix(60_000, 0)
	for i := 0; i < n; i++ {
		m.sample(t0.Add(time.Duration(i) * time.Second))
	}
}

func TestMinuteTotalsAreByteSums(t *testing.T) {
	type ifs = map[string]system.NetCounters
	drv := script(
		ifs{"eth0": nc(1_000_000, 500_000), "tun0": nc(100, 50)}, // baseline: absolute counters are not counted
		ifs{"eth0": nc(1_000_300, 500_100), "tun0": nc(400, 150)},
		ifs{"eth0": nc(1_001_000, 500_100), "tun0": nc(1_400, 150)},
		ifs{"eth0": nc(1_001_000, 500_600), "tun0": nc(1_400, 950)},
	)
	m := New(drv, nil)
	runSteps(m, 4)
	wan, tun := m.takeTotals()
	if wan != (byteTotals{rx: 1000, tx: 600}) {
		t.Errorf("wan totals = %+v, want rx=1000 tx=600", wan)
	}
	if tun != (byteTotals{rx: 1300, tx: 900}) {
		t.Errorf("tun totals = %+v, want rx=1300 tx=900", tun)
	}
	// takeTotals starts a new period.
	if wan, tun := m.takeTotals(); wan != (byteTotals{}) || tun != (byteTotals{}) {
		t.Errorf("totals not reset: %+v %+v", wan, tun)
	}
}

func TestMinuteTotalsCounterResetAndDisappearance(t *testing.T) {
	type ifs = map[string]system.NetCounters
	drv := script(
		ifs{"eth0": nc(5000, 5000), "tun0": nc(1000, 1000)},
		ifs{"eth0": nc(5100, 5050), "tun0": nc(1500, 1200)}, // tun +500/+200
		ifs{"eth0": nc(5200, 5100)},                         // tun0 gone (engine restart): nothing counted
		ifs{"eth0": nc(5300, 5150)},                         // still gone
		ifs{"eth0": nc(5400, 5200), "tun0": nc(70, 30)},     // re-created, counters from zero: +70/+30
		ifs{"eth0": nc(5500, 5250), "tun0": nc(170, 60)},    // +100/+30
		ifs{"eth0": nc(40, 5300), "tun0": nc(20, 90)},       // rx counters reset between samples: +40 / +20
	)
	m := New(drv, nil)
	runSteps(m, 7)
	wan, tun := m.takeTotals()
	if want := (byteTotals{rx: 500 + 40, tx: 300}); wan != want {
		t.Errorf("wan totals = %+v, want %+v", wan, want)
	}
	if want := (byteTotals{rx: 500 + 70 + 100 + 20, tx: 200 + 30 + 30 + 30}); tun != want {
		t.Errorf("tun totals = %+v, want %+v", tun, want)
	}
}

func TestSetInterfaces(t *testing.T) {
	type ifs = map[string]system.NetCounters
	drv := script(
		ifs{"eth0": nc(10, 10), "tun0": nc(10, 10), "enp1s0": nc(1000, 2000), "sbtun": nc(300, 400)},
		ifs{"eth0": nc(99, 99), "tun0": nc(99, 99), "enp1s0": nc(1500, 2100), "sbtun": nc(350, 800)},
	)
	m := New(drv, nil)
	if m.wanIface != "eth0" || m.tunIface != "tun0" {
		t.Fatalf("defaults changed: %s %s", m.wanIface, m.tunIface)
	}
	m.SetInterfaces("enp1s0", "sbtun")
	runSteps(m, 2)
	wan, tun := m.takeTotals()
	if wan != (byteTotals{rx: 500, tx: 100}) || tun != (byteTotals{rx: 50, tx: 400}) {
		t.Errorf("totals = %+v %+v", wan, tun)
	}
	// Empty names keep the current choice.
	m.SetInterfaces("", "")
	if m.wanIface != "enp1s0" || m.tunIface != "sbtun" {
		t.Errorf("empty names changed the interfaces: %s %s", m.wanIface, m.tunIface)
	}
}

func TestPersistStoresTotalsAndLogsErrors(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	type ifs = map[string]system.NetCounters
	drv := script(
		ifs{"eth0": nc(0, 0), "tun0": nc(0, 0)},
		ifs{"eth0": nc(120_000, 30_000), "tun0": nc(90_000, 20_000)},
		ifs{"eth0": nc(240_000, 60_000), "tun0": nc(180_000, 40_000)},
	)
	m := New(drv, st)
	runSteps(m, 3)
	minute := time.Now().Unix() / 60 * 60
	m.persist(minute, m.Latest())

	ms, err := st.MetricsSince(0)
	if err != nil || len(ms) != 1 {
		t.Fatalf("MetricsSince: %v, %d rows", err, len(ms))
	}
	got := ms[0]
	if got.TS != minute || got.RxBytes != 240_000 || got.TxBytes != 60_000 || got.TunRx != 180_000 || got.TunTx != 40_000 {
		t.Errorf("stored %+v, want byte totals 240000/60000/180000/40000 (not a 1 s rate)", got)
	}
	if got.CPU != 7 || got.Mem != 33 || got.Temp != 48 {
		t.Errorf("stored gauges %+v", got)
	}

	// A store failure is logged, not swallowed.
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	st.Close()
	m.persist(minute+60, m.Latest())
	if !strings.Contains(buf.String(), "sysmon: store minute metrics") {
		t.Errorf("store error not logged; log output: %q", buf.String())
	}
}
