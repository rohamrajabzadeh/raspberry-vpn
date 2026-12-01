package core

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/model"
)

// fakeEngine stands in for both sing-box and xray. `check` and `run -test`
// accept anything; `run -c <conf>` records the config it loaded and a start
// marker, then stays up.
const fakeEngine = `#!/bin/sh
case "$1" in
check) exit 0 ;;
run)
	[ "$2" = "-test" ] && exit 0
	cp "$3" "$0.loaded"
	echo start >> "$0.starts"
	echo started
	exec sleep 300 ;;
esac
exit 2
`

// managerRig is a Manager wired to fake engines and a fake Clash API. The
// API reports ready only while `healthy` is set and the sing-box config on
// disk is not poisoned (rendered with LogLevel "poison"), which is how tests
// make an apply fail after its files were written.
type managerRig struct {
	t       *testing.T
	m       *Manager
	dir     string
	healthy atomic.Bool
	ctx     context.Context
}

const poison = "poison"

func newManagerRig(t *testing.T) *managerRig {
	t.Helper()
	dir := t.TempDir()
	r := &managerRig{t: t, dir: dir}
	r.healthy.Store(true)
	for _, name := range []string{"sing-box", "xray"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(fakeEngine), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	paths := Paths{
		SingboxBin:  filepath.Join(dir, "sing-box"),
		XrayBin:     filepath.Join(dir, "xray"),
		SingboxConf: filepath.Join(dir, "conf", "sing-box.json"),
		XrayConf:    filepath.Join(dir, "conf", "xray.json"),
	}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPut {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		conf, _ := os.ReadFile(paths.SingboxConf)
		if !r.healthy.Load() || len(conf) == 0 || bytes.Contains(conf, []byte(poison)) {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte(`{"version":"fake"}`))
	}))
	t.Cleanup(api.Close)

	r.m = NewManager(paths, "secret")
	r.m.clash = NewClashClient(strings.TrimPrefix(api.URL, "http://"), "secret")
	// waitReady gives up after 10 s on the manager's clock; make every look
	// at it cost 3 s so a failing apply takes a few polls, not ten seconds.
	var ticks atomic.Int64
	base := time.Now()
	r.m.clock = func() time.Time { return base.Add(time.Duration(ticks.Add(1)) * 3 * time.Second) }

	ctx, cancel := context.WithCancel(context.Background())
	r.ctx = ctx
	t.Cleanup(func() {
		r.m.Stop()
		cancel()
	})
	return r
}

func (r *managerRig) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(r.dir, name))
	return string(b)
}

func (r *managerRig) starts(engine string) int {
	return strings.Count(r.read(engine+".starts"), "start")
}

// loaded waits until the named engine's running process has loaded want.
func (r *managerRig) loaded(engine, want string) {
	r.t.Helper()
	mustWait(r.t, 5*time.Second, engine+" to load the expected config", func() bool {
		return want != "" && r.read(engine+".loaded") == want
	})
}

func rigServers(t *testing.T) (native, xhttpA, xhttpB *model.ServerProfile) {
	native = mustParse(t, "trojan://pw@native.example.com:443#Native")
	xhttpA = mustParse(t, xhttpLink)
	xhttpB = mustParse(t, "vless://"+testUUID+"@other.example.net:443?type=xhttp&security=tls&path=%2Fb#B")
	return
}

func TestManagerRollbackRestoresBothEngines(t *testing.T) {
	r := newManagerRig(t)
	native, xa, xb := rigServers(t)

	good := &RenderInput{Servers: []*model.ServerProfile{xa, native}, Selected: xa.Tag()}
	if err := r.m.Apply(r.ctx, good); err != nil {
		t.Fatalf("first apply: %v", err)
	}
	goodSB, goodXR := r.read("conf/sing-box.json"), r.read("conf/xray.json")
	r.loaded("sing-box", goodSB)
	r.loaded("xray", goodXR)

	// The failing apply swaps the Xray server set: bridge port 24000 now
	// means a different server. Restoring only sing-box would send traffic
	// for xa out through xb.
	bad := &RenderInput{Servers: []*model.ServerProfile{xb, xa, native}, Selected: xb.Tag(), LogLevel: poison}
	err := r.m.Apply(r.ctx, bad)
	if !errors.Is(err, ErrRolledBack) || errors.Is(err, ErrRollbackFailed) {
		t.Fatalf("failing apply: err = %v, want ErrRolledBack", err)
	}
	if got := r.read("conf/sing-box.json"); got != goodSB {
		t.Error("sing-box.json not restored")
	}
	if got := r.read("conf/xray.json"); got != goodXR {
		t.Error("xray.json not restored")
	}
	r.loaded("sing-box", goodSB)
	r.loaded("xray", goodXR) // Xray itself must be back on the old config
	if st := r.m.Status(); st.ActiveTag != xa.Tag() || st.State != ConnConnected {
		t.Errorf("status after rollback = %+v, want the previous selection, connected", st)
	}
}

func TestManagerRollbackRestartsStoppedXray(t *testing.T) {
	r := newManagerRig(t)
	native, xa, _ := rigServers(t)

	good := &RenderInput{Servers: []*model.ServerProfile{xa, native}, Selected: xa.Tag()}
	if err := r.m.Apply(r.ctx, good); err != nil {
		t.Fatalf("first apply: %v", err)
	}
	goodXR := r.read("conf/xray.json")

	// The failing apply has no Xray server, so it stops Xray before failing.
	// The restored sing-box config points at the bridge again: Xray must be
	// brought back or those outbounds dial a dead port.
	bad := &RenderInput{Servers: []*model.ServerProfile{native}, Selected: native.Tag(), LogLevel: poison}
	if err := r.m.Apply(r.ctx, bad); !errors.Is(err, ErrRolledBack) {
		t.Fatalf("failing apply: err = %v, want ErrRolledBack", err)
	}
	if got := r.m.Xray().State(); got != StateRunning {
		t.Errorf("xray state after rollback = %s, want running", got)
	}
	r.loaded("xray", goodXR)

	// And the mirror image: the previous config had no Xray, so a failed
	// apply that started it must stop it and remove its config again.
	plain := &RenderInput{Servers: []*model.ServerProfile{native}, Selected: native.Tag()}
	if err := r.m.Apply(r.ctx, plain); err != nil {
		t.Fatalf("apply without xray: %v", err)
	}
	if _, err := os.Stat(filepath.Join(r.dir, "conf/xray.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stale xray.json left after an apply without Xray servers (stat err = %v)", err)
	}
	withXray := &RenderInput{Servers: []*model.ServerProfile{xa, native}, Selected: xa.Tag(), LogLevel: poison}
	if err := r.m.Apply(r.ctx, withXray); !errors.Is(err, ErrRolledBack) {
		t.Fatalf("failing apply: err = %v, want ErrRolledBack", err)
	}
	if got := r.m.Xray().State(); got != StateStopped {
		t.Errorf("xray state = %s, want stopped (the restored config has no Xray server)", got)
	}
	if _, err := os.Stat(filepath.Join(r.dir, "conf/xray.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("rejected xray.json left behind (stat err = %v)", err)
	}
}

func TestManagerRollbackWithoutPreviousConfig(t *testing.T) {
	r := newManagerRig(t)
	_, xa, _ := rigServers(t)

	bad := &RenderInput{Servers: []*model.ServerProfile{xa}, Selected: xa.Tag(), LogLevel: poison}
	err := r.m.Apply(r.ctx, bad)
	if !errors.Is(err, ErrRolledBack) || !strings.Contains(err.Error(), "no previous config") {
		t.Fatalf("err = %v, want ErrRolledBack naming the missing previous config", err)
	}
	for _, f := range []string{"conf/sing-box.json", "conf/xray.json"} {
		if _, serr := os.Stat(filepath.Join(r.dir, f)); !errors.Is(serr, os.ErrNotExist) {
			t.Errorf("rejected %s left on disk (stat err = %v)", f, serr)
		}
	}
	// Nothing to run: the supervisors must be stopped, not crash-looping.
	if sb, xr := r.m.Singbox().State(), r.m.Xray().State(); sb != StateStopped || xr != StateStopped {
		t.Errorf("states = %s/%s, want stopped/stopped", sb, xr)
	}
	if st := r.m.Status(); st.State != ConnStopped || st.ActiveTag != "" {
		t.Errorf("status = %+v", st)
	}
}

func TestManagerXrayWriteFailureRestoresSingbox(t *testing.T) {
	r := newManagerRig(t)
	native, xa, _ := rigServers(t)

	good := &RenderInput{Servers: []*model.ServerProfile{native}, Selected: native.Tag()}
	if err := r.m.Apply(r.ctx, good); err != nil {
		t.Fatalf("first apply: %v", err)
	}
	goodSB := r.read("conf/sing-box.json")
	// The fake Clash API answers before the fake engine has written its start
	// marker, so wait for the engine to be really up before counting starts.
	r.loaded("sing-box", goodSB)
	startsBefore := r.starts("sing-box")

	// Make xray.json unwritable: its temp file's name is taken by a directory.
	if err := os.Mkdir(filepath.Join(r.dir, "conf", "xray.json.new"), 0o755); err != nil {
		t.Fatal(err)
	}
	withXray := &RenderInput{Servers: []*model.ServerProfile{xa, native}, Selected: xa.Tag()}
	err := r.m.Apply(r.ctx, withXray)
	if !errors.Is(err, ErrRolledBack) {
		t.Fatalf("err = %v, want ErrRolledBack", err)
	}
	if got := r.read("conf/sing-box.json"); got != goodSB {
		t.Error("sing-box.json was left replaced after the Xray write failed")
	}
	if r.starts("sing-box") != startsBefore {
		t.Error("sing-box was restarted although nothing changed")
	}
}

func TestManagerRollbackFailureIsReported(t *testing.T) {
	r := newManagerRig(t)
	native, _, _ := rigServers(t)

	good := &RenderInput{Servers: []*model.ServerProfile{native}, Selected: native.Tag()}
	if err := r.m.Apply(r.ctx, good); err != nil {
		t.Fatalf("first apply: %v", err)
	}
	// From here sing-box never becomes ready, on the new config or the old.
	r.healthy.Store(false)
	err := r.m.Apply(r.ctx, &RenderInput{Servers: []*model.ServerProfile{native}, Selected: DirectTag})
	if !errors.Is(err, ErrRollbackFailed) || errors.Is(err, ErrRolledBack) {
		t.Fatalf("err = %v, want ErrRollbackFailed only", err)
	}
	if !strings.Contains(err.Error(), "previous config") {
		t.Errorf("err = %v, want both the apply and the rollback failure", err)
	}
}

func TestManagerStartAllAndRestart(t *testing.T) {
	r := newManagerRig(t)
	native, xa, _ := rigServers(t)
	in := &RenderInput{Servers: []*model.ServerProfile{xa, native}, Selected: xa.Tag()}
	if err := r.m.Apply(r.ctx, in); err != nil {
		t.Fatalf("apply: %v", err)
	}
	// Both fake engines must have written their start markers before counting.
	mustWait(t, 5*time.Second, "both engines to start", func() bool {
		return r.starts("sing-box") >= 1 && r.starts("xray") >= 1
	})
	sb, xr := r.starts("sing-box"), r.starts("xray")

	// Already running: StartAll must leave both processes alone.
	if err := r.m.StartAll(r.ctx); err != nil {
		t.Fatalf("StartAll while running: %v", err)
	}
	if r.starts("sing-box") != sb || r.starts("xray") != xr {
		t.Errorf("StartAll restarted running engines: sing-box %d->%d, xray %d->%d",
			sb, r.starts("sing-box"), xr, r.starts("xray"))
	}

	// Only Xray is down: StartAll starts it and still leaves sing-box alone.
	r.m.Xray().Stop()
	if err := r.m.StartAll(r.ctx); err != nil {
		t.Fatalf("StartAll with xray stopped: %v", err)
	}
	if r.m.Xray().State() != StateRunning || r.starts("sing-box") != sb {
		t.Errorf("xray = %s, sing-box starts %d->%d", r.m.Xray().State(), sb, r.starts("sing-box"))
	}

	// Restart starts a stopped Xray too…
	r.m.Xray().Stop()
	if err := r.m.Restart(r.ctx); err != nil {
		t.Fatalf("Restart with xray stopped: %v", err)
	}
	if r.m.Xray().State() != StateRunning {
		t.Errorf("Restart left xray %s", r.m.Xray().State())
	}
	mustWait(t, 5*time.Second, "sing-box to be restarted", func() bool { return r.starts("sing-box") == sb+1 })

	// …and from a full stop both come back.
	r.m.Stop()
	if st := r.m.Status(); st.State != ConnStopped {
		t.Errorf("status after Stop = %+v", st)
	}
	if err := r.m.Restart(r.ctx); err != nil {
		t.Fatalf("Restart from stopped: %v", err)
	}
	if a, b := r.m.Singbox().State(), r.m.Xray().State(); a != StateRunning || b != StateRunning {
		t.Errorf("states after Restart from stopped = %s/%s", a, b)
	}

	// A failing Xray restart is an error, not a silent success.
	if err := os.Remove(filepath.Join(r.dir, "xray")); err != nil {
		t.Fatal(err)
	}
	r.m.Xray().Stop()
	if err := r.m.Restart(r.ctx); err == nil || !strings.Contains(err.Error(), "xray") {
		t.Errorf("Restart with a broken xray: err = %v, want an xray error", err)
	}
}

func TestManagerStatusDegradedAndSelectIsolation(t *testing.T) {
	r := newManagerRig(t)
	native, xa, _ := rigServers(t)
	in := &RenderInput{Servers: []*model.ServerProfile{xa, native}, Selected: xa.Tag()}
	if err := r.m.Apply(r.ctx, in); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if st := r.m.Status(); st.State != ConnConnected || !st.XrayActive {
		t.Fatalf("status = %+v, want connected", st)
	}

	// Select works on the manager's own copy of the input.
	if err := r.m.Select(r.ctx, native.Tag()); err != nil {
		t.Fatalf("Select: %v", err)
	}
	if in.Selected != xa.Tag() {
		t.Errorf("Select mutated the caller's RenderInput: Selected = %q", in.Selected)
	}
	if got := r.m.Status().ActiveTag; got != native.Tag() {
		t.Errorf("active tag = %q, want %q", got, native.Tag())
	}

	// Take Xray down for good (its binary is gone, so it can never reach
	// Running again) while sing-box stays up.
	if err := os.Remove(filepath.Join(r.dir, "xray")); err != nil {
		t.Fatal(err)
	}
	_ = r.m.Xray().Restart(r.ctx, 300*time.Millisecond)
	mustWait(t, 5*time.Second, "xray backoff", func() bool { return r.m.Xray().State() == StateBackoff })

	// A native server does not care…
	if st := r.m.Status(); st.State != ConnConnected {
		t.Errorf("native server selected, xray down: state = %s, want connected", st.State)
	}
	// …an Xray-engine server does, as does a chain entered through one.
	if err := r.m.Select(r.ctx, xa.Tag()); err != nil {
		t.Fatal(err)
	}
	if st := r.m.Status(); st.State != ConnDegraded || st.XrayState == StateRunning {
		t.Errorf("xray server selected, xray down: status = %+v, want degraded", st)
	}
	if err := r.m.Select(r.ctx, DirectTag); err != nil {
		t.Fatal(err)
	}
	if st := r.m.Status(); st.State != ConnDirect {
		t.Errorf("direct selected: state = %s", st.State)
	}
}

func TestRouteUsesXray(t *testing.T) {
	native, xa, xb := rigServers(t)
	exit := mustParse(t, "socks5://h.example.com:1080#Exit")
	mixed := &RenderInput{Servers: []*model.ServerProfile{xa, native, exit}, Chain: &Chain{EntryID: xa.ID, ExitID: exit.ID}}
	xrayOnly := &RenderInput{Servers: []*model.ServerProfile{xa, xb, exit}, Chain: &Chain{EntryID: exit.ID, ExitID: exit.ID}}
	for _, tc := range []struct {
		name string
		in   *RenderInput
		tag  string
		want bool
	}{
		{"direct", mixed, DirectTag, false},
		{"xray server", mixed, xa.Tag(), true},
		{"native server", mixed, native.Tag(), false},
		{"unknown tag", mixed, "srv-gone", false},
		{"chain through xray entry", mixed, ChainTag, true},
		{"unrenderable chain", xrayOnly, ChainTag, false},
		{"auto with a native candidate", mixed, AutoTag, false},
		{"auto with only xray candidates", xrayOnly, AutoTag, true},
		{"auto with no candidates", &RenderInput{Servers: []*model.ServerProfile{exit}}, AutoTag, false},
	} {
		if got := routeUsesXray(tc.in, tc.tag); got != tc.want {
			t.Errorf("%s: routeUsesXray = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestManagerConcurrentLifecycle(t *testing.T) {
	// Apply, StartAll, Restart, Stop, Select and Status from many goroutines;
	// run with -race. Operations may fail (an engine stopped under a Restart)
	// but must not interleave, and the manager must end up usable.
	r := newManagerRig(t)
	native, xa, _ := rigServers(t)
	inputs := []*RenderInput{
		{Servers: []*model.ServerProfile{xa, native}, Selected: xa.Tag()},
		{Servers: []*model.ServerProfile{native}, Selected: native.Tag()},
	}
	var wg sync.WaitGroup
	for g := 0; g < 5; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 4; i++ {
				switch (g + i) % 5 {
				case 0:
					_ = r.m.Apply(r.ctx, inputs[i%2])
				case 1:
					_ = r.m.StartAll(r.ctx)
				case 2:
					_ = r.m.Restart(r.ctx)
				case 3:
					r.m.Stop()
				case 4:
					_ = r.m.Select(r.ctx, native.Tag())
				}
				_ = r.m.Status()
			}
		}(g)
	}
	wg.Wait()

	if err := r.m.Apply(r.ctx, inputs[0]); err != nil {
		t.Fatalf("apply after the storm: %v", err)
	}
	if st := r.m.Status(); st.State != ConnConnected || st.XrayState != StateRunning {
		t.Errorf("status = %+v", st)
	}
	r.m.Stop()
	if st := r.m.Status(); st.State != ConnStopped || st.XrayState != StateStopped {
		t.Errorf("status after Stop = %+v", st)
	}
}
