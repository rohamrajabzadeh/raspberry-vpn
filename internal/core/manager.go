package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/model"
)

// Paths locates the engine binaries and where their configs are written.
type Paths struct {
	SingboxBin  string // path to sing-box binary
	XrayBin     string // path to xray binary (may be empty if never needed)
	SingboxConf string // e.g. /var/lib/resberry/sing-box.json
	XrayConf    string // e.g. /var/lib/resberry/xray.json
}

// Manager owns the two engine supervisors and the apply pipeline. One
// lifecycle mutex serializes everything that starts, stops or reconfigures
// the engines, so concurrent panel actions can't wedge them or interleave
// . The apply pipeline is: render → check → atomic write →
// restart → verify → rollback on failure.
type Manager struct {
	paths   Paths
	singbox *Supervisor
	xray    *Supervisor
	clash   *ClashClient

	// lifeMu is held for the whole of Apply, StartAll, Restart and Stop.
	lifeMu sync.Mutex

	// mu guards the fields below. It is separate from lifeMu so Status and
	// Select never wait behind an apply that is busy restarting engines.
	mu      sync.Mutex
	current *RenderInput // private copy of the last successfully applied input
	since   time.Time    // when the current selection took effect
	clock   func() time.Time
}

// ErrRolledBack and ErrRollbackFailed classify a failed Apply (test with
// errors.Is). After ErrRolledBack the engines are running the previous
// config again, or are stopped if there was none. After ErrRollbackFailed
// the previous config could not be brought back either and the engines may
// be down.
var (
	ErrRolledBack     = errors.New("apply failed, rolled back")
	ErrRollbackFailed = errors.New("apply failed and rollback also failed")
)

// NewManager wires up the manager. It does not start any process; call
// Apply (which starts what is needed) or Start.
func NewManager(paths Paths, clashSecret string) *Manager {
	return &Manager{
		paths:   paths,
		singbox: NewSupervisor("sing-box", paths.SingboxBin, []string{"run", "-c", paths.SingboxConf}),
		xray:    NewSupervisor("xray", paths.XrayBin, []string{"run", "-c", paths.XrayConf}),
		clash:   NewClashClient(ClashAddress, clashSecret),
		clock:   time.Now,
	}
}

// Clash exposes the Clash API client (server switching, delay tests).
func (m *Manager) Clash() *ClashClient { return m.clash }

// Singbox / Xray expose the supervisors (state, logs) for the API layer.
func (m *Manager) Singbox() *Supervisor { return m.singbox }
func (m *Manager) Xray() *Supervisor    { return m.xray }

// Apply renders configs from the input, validates them, writes them
// atomically, and (re)starts the engines as needed. It is the single entry
// point for every config change. The input is copied; the caller may reuse
// or modify it afterwards.
func (m *Manager) Apply(ctx context.Context, in *RenderInput) error {
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()
	in = in.clone()

	sbCfg, err := RenderSingbox(in)
	if err != nil {
		return fmt.Errorf("render sing-box: %w", err)
	}
	xrCfg, err := RenderXray(in) // nil when no Xray server
	if err != nil {
		return fmt.Errorf("render xray: %w", err)
	}

	// Validate before touching live files (catches schema drift).
	if err := m.check(ctx, m.paths.SingboxBin, "sing-box", sbCfg); err != nil {
		return err
	}
	if xrCfg != nil {
		if err := m.checkXray(ctx, xrCfg); err != nil {
			return err
		}
	}

	// Snapshot the old pair for rollback. The two files are only meaningful
	// together: sing-box reaches Xray servers through bridge ports assigned
	// by position, so a sing-box config paired with a different Xray config
	// sends traffic out through the wrong server.
	old := m.snapshot()

	if err := atomicWrite(m.paths.SingboxConf, sbCfg); err != nil {
		return err
	}
	if xrCfg != nil {
		if err := atomicWrite(m.paths.XrayConf, xrCfg); err != nil {
			// The engines have not been touched yet; just put sing-box's
			// file back so the pair on disk is consistent again.
			if rerr := m.restoreFiles(old); rerr != nil {
				return fmt.Errorf("%w: %w (restore: %v)", ErrRollbackFailed, err, rerr)
			}
			return fmt.Errorf("%w: %w", ErrRolledBack, err)
		}
	}

	if err := m.startOrRestart(ctx, xrCfg != nil); err != nil {
		return m.rollback(ctx, old, err)
	}
	if xrCfg == nil {
		// Keep "xray.json exists" equivalent to "the applied config needs
		// Xray"; that is what the next snapshot's rollback relies on.
		_ = os.Remove(m.paths.XrayConf)
	}
	m.mu.Lock()
	m.current = in
	m.since = m.clock()
	m.mu.Unlock()
	return nil
}

// configSnapshot is the on-disk config pair as it was before an apply. A nil
// slice means the file did not exist.
type configSnapshot struct {
	singbox, xray []byte
}

func (m *Manager) snapshot() configSnapshot {
	var snap configSnapshot
	snap.singbox, _ = os.ReadFile(m.paths.SingboxConf)
	snap.xray, _ = os.ReadFile(m.paths.XrayConf)
	return snap
}

// restoreFiles puts both config files back to the snapshot, removing a file
// that did not exist before.
func (m *Manager) restoreFiles(snap configSnapshot) error {
	restore := func(path string, data []byte) error {
		if len(data) == 0 {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			return nil
		}
		return atomicWrite(path, data)
	}
	return errors.Join(
		restore(m.paths.SingboxConf, snap.singbox),
		restore(m.paths.XrayConf, snap.xray),
	)
}

// startOrRestart brings both engines onto the configs currently on disk:
// Xray up only if needed, sing-box always up.
func (m *Manager) startOrRestart(ctx context.Context, needXray bool) error {
	// Xray must be running before sing-box connects to its bridge.
	if needXray {
		if err := m.reload(ctx, m.xray); err != nil {
			return fmt.Errorf("xray: %w", err)
		}
	} else {
		m.xray.Stop()
	}
	if err := m.reload(ctx, m.singbox); err != nil {
		return fmt.Errorf("sing-box: %w", err)
	}
	return m.waitReady(ctx, 10*time.Second)
}

// reload makes an engine run with the config on disk: started if it is
// stopped, restarted otherwise. Never both — a Restart issued right after
// Start found no process to replace yet and timed out.
func (m *Manager) reload(ctx context.Context, s *Supervisor) error {
	if s.State() == StateStopped {
		s.Start(ctx)
		return s.waitForState(ctx, StateRunning, 5*time.Second)
	}
	return s.Restart(ctx, 5*time.Second)
}

// waitReady blocks until the Clash API answers (sing-box fully up).
func (m *Manager) waitReady(ctx context.Context, timeout time.Duration) error {
	deadline := m.clock().Add(timeout)
	for m.clock().Before(deadline) {
		cctx, cancel := context.WithTimeout(ctx, time.Second)
		_, err := m.clash.Version(cctx)
		cancel()
		if err == nil {
			return nil
		}
		if err := sleepCtx(ctx, 200*time.Millisecond); err != nil {
			return err
		}
	}
	return errors.New("sing-box did not become ready within timeout")
}

// rollback undoes a failed apply and returns the error to report: cause
// wrapped in ErrRolledBack if the previous state is back in effect, or in
// ErrRollbackFailed if that failed too.
func (m *Manager) rollback(ctx context.Context, old configSnapshot, cause error) error {
	if err := m.restoreFiles(old); err != nil {
		return fmt.Errorf("%w: %w (restore: %v)", ErrRollbackFailed, cause, err)
	}
	if len(old.singbox) == 0 {
		// First apply ever: there is nothing to go back to. The rejected
		// files are gone; stop the engines rather than leave the supervisors
		// crash-looping on a config that no longer exists.
		m.singbox.Stop()
		m.xray.Stop()
		return fmt.Errorf("%w (no previous config; engines stopped): %w", ErrRolledBack, cause)
	}
	// Restart both engines onto the restored pair, not just sing-box: the
	// failed apply may have changed, started or stopped Xray. Whether the old
	// pair needs Xray is read off the snapshot (see Apply).
	if err := m.startOrRestart(ctx, len(old.xray) > 0); err != nil {
		return fmt.Errorf("%w: %w (restart on previous config: %v)", ErrRollbackFailed, cause, err)
	}
	return fmt.Errorf("%w: %w", ErrRolledBack, cause)
}

// Select switches the active server live via the Clash API (no restart).
func (m *Manager) Select(ctx context.Context, tag string) error {
	if err := m.clash.Select(ctx, tag); err != nil {
		return err
	}
	m.mu.Lock()
	if m.current != nil {
		m.current.Selected = tag
	}
	m.since = m.clock()
	m.mu.Unlock()
	return nil
}

// Delay measures usable latency through an outbound tag (Clash API).
func (m *Manager) Delay(ctx context.Context, tag, testURL string, timeout time.Duration) (int, error) {
	return m.clash.Delay(ctx, tag, testURL, timeout)
}

// Logs returns the last n log lines from the named engine ("sing-box"/"xray").
func (m *Manager) Logs(engine string, n int) []string {
	if engine == "xray" {
		return m.xray.Logs(n)
	}
	return m.singbox.Logs(n)
}

// OnLog installs a tap invoked for every new engine log line.
func (m *Manager) OnLog(fn func(engine, line string)) {
	m.singbox.SetOnLine(func(l string) { fn("sing-box", l) })
	m.xray.SetOnLine(func(l string) { fn("xray", l) })
}

// needXray reports whether the currently-applied config uses Xray.
func (m *Manager) needXray() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.current != nil && NeedXray(m.current)
}

// StartAll ensures the engines are running for the currently-applied config.
// An engine that is already up is left alone.
func (m *Manager) StartAll(ctx context.Context) error {
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()
	return m.startStopped(ctx)
}

func (m *Manager) startStopped(ctx context.Context) error {
	if !m.needXray() {
		m.xray.Stop()
	} else if m.xray.State() == StateStopped {
		m.xray.Start(ctx)
		if err := m.xray.waitForState(ctx, StateRunning, 5*time.Second); err != nil {
			return fmt.Errorf("xray: %w", err)
		}
	}
	if m.singbox.State() == StateStopped {
		m.singbox.Start(ctx)
	}
	return m.waitReady(ctx, 10*time.Second)
}

// Restart restarts sing-box (and Xray if needed) onto the current config. If
// the engine was stopped (no supervise loop running), it starts fresh instead
// of erroring — so "Restart" works from a stopped state too.
func (m *Manager) Restart(ctx context.Context) error {
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()
	if m.singbox.State() == StateStopped {
		return m.startStopped(ctx)
	}
	if !m.needXray() {
		m.xray.Stop()
	} else if err := m.reload(ctx, m.xray); err != nil {
		return fmt.Errorf("xray: %w", err)
	}
	return m.singbox.Restart(ctx, 5*time.Second)
}

// Status derives the connection-level state from engine process states and
// the active selection.
func (m *Manager) Status() Status {
	m.mu.Lock()
	var activeTag string
	var needXray, routeNeedsXray bool
	if m.current != nil {
		activeTag = m.current.Selected
		needXray = NeedXray(m.current)
		routeNeedsXray = routeUsesXray(m.current, activeTag)
	}
	since := m.since
	m.mu.Unlock()

	sb, xr := m.singbox.State(), m.xray.State()
	st := Status{
		ActiveTag:      activeTag,
		SingboxState:   sb,
		XrayState:      xr,
		XrayActive:     needXray,
		SingboxCrashes: m.singbox.Crashes(),
		SinceUnix:      since.Unix(),
	}
	switch {
	case sb == StateStopped:
		st.State = ConnStopped
	case sb == StateBackoff || sb == StateStarting:
		st.State = ConnDown
	case activeTag == DirectTag || activeTag == "":
		st.State = ConnDirect
	case routeNeedsXray && xr != StateRunning:
		// sing-box is up, but the selected route's traffic is handed to the
		// Xray bridge and nothing is listening there.
		st.State = ConnDegraded
	default:
		st.State = ConnConnected
	}
	return st
}

// routeUsesXray reports whether traffic through the given selector choice
// depends on the Xray child: an Xray-engine server, a chain entered through
// one, or "auto" when every candidate is an Xray-engine server.
func routeUsesXray(in *RenderInput, tag string) bool {
	switch tag {
	case DirectTag, "":
		return false
	case ChainTag:
		entry, _, ok := in.ChainServers()
		return ok && EngineFor(entry) == model.EngineXray
	case AutoTag:
		members := 0
		for _, s := range in.Servers {
			if s.Protocol == model.ProtocolSOCKS {
				continue // not in the auto group
			}
			if EngineFor(s) != model.EngineXray {
				return false
			}
			members++
		}
		return members > 0
	}
	for _, s := range in.Servers {
		if s.Tag() == tag {
			return EngineFor(s) == model.EngineXray
		}
	}
	return false
}

// Stop tears down both engines.
func (m *Manager) Stop() {
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()
	m.singbox.Stop()
	m.xray.Stop()
}

// check validates a rendered config with `<engine> check -c <file>`.
func (m *Manager) check(ctx context.Context, bin, engine string, cfg []byte) error {
	if bin == "" {
		return fmt.Errorf("%s binary path not configured", engine)
	}
	tmp, err := writeTemp(cfg)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, bin, "check", "-c", tmp).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s check failed: %v: %s", engine, err, out)
	}
	return nil
}

// checkXray validates an Xray config with `xray run -test -c <file>`.
func (m *Manager) checkXray(ctx context.Context, cfg []byte) error {
	if m.paths.XrayBin == "" {
		return errors.New("xray binary path not configured but an Xray server is enabled")
	}
	tmp, err := writeTemp(cfg)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, m.paths.XrayBin, "run", "-test", "-c", tmp).CombinedOutput()
	if err != nil {
		return fmt.Errorf("xray check failed: %v: %s", err, out)
	}
	return nil
}

// atomicWrite writes data to a temp file in the target dir and renames it
// over the destination (atomic on the same filesystem).
func atomicWrite(path string, data []byte) error {
	if path == "" {
		return errors.New("empty config path")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".new"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func writeTemp(data []byte) (string, error) {
	f, err := os.CreateTemp("", "resberry-check-*.json")
	if err != nil {
		return "", err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return "", err
	}
	return f.Name(), f.Close()
}
