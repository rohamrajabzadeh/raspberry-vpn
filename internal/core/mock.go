package core

import (
	"context"
	"fmt"
	"math/rand"
	"sync"
	"time"
)

// MockController implements Controller without spawning any engine. It
// records the applied config and selection so the API and panel behave
// realistically on macOS, where sing-box's TUN inbound can't come up (plan
// 03 §2). It also produces synthetic logs and delay measurements.
type MockController struct {
	mu       sync.Mutex
	current  *RenderInput
	selected string
	stopped  bool
	since    time.Time
	logs     []string
	onLog    func(engine, line string)
	rng      *rand.Rand
}

func NewMockController() *MockController {
	return &MockController{
		selected: DirectTag,
		since:    time.Now(),
		rng:      rand.New(rand.NewSource(2)),
	}
}

func (c *MockController) Apply(_ context.Context, in *RenderInput) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.current = in.clone()
	c.selected = in.EffectiveSelected()
	c.stopped = false
	c.since = time.Now()
	c.appendLog("sing-box", fmt.Sprintf("[mock] applied config: %d server(s), selected=%s",
		len(in.Servers), c.selected))
	if NeedXray(in) {
		c.appendLog("xray", fmt.Sprintf("[mock] xray up for %d server(s)", len(XrayServers(in))))
	}
	return nil
}

func (c *MockController) Select(_ context.Context, tag string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.selected = tag
	c.since = time.Now()
	c.appendLog("sing-box", "[mock] selector switched to "+tag)
	return nil
}

func (c *MockController) Delay(_ context.Context, tag, _ string, _ time.Duration) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if tag == DirectTag {
		return 5 + c.rng.Intn(15), nil
	}
	// Plausible proxy latency with occasional failures.
	if c.rng.Intn(10) == 0 {
		return 0, fmt.Errorf("mock timeout")
	}
	return 40 + c.rng.Intn(260), nil
}

func (c *MockController) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := Status{
		ActiveTag:    c.selected,
		SingboxState: StateRunning,
		XrayState:    StateStopped,
		SinceUnix:    c.since.Unix(),
	}
	if c.current != nil && NeedXray(c.current) {
		st.XrayState = StateRunning
		st.XrayActive = true
	}
	switch {
	case c.stopped:
		st.State = ConnStopped
		st.SingboxState = StateStopped
	case c.selected == DirectTag || c.selected == "":
		st.State = ConnDirect
	default:
		st.State = ConnConnected
	}
	return st
}

func (c *MockController) Logs(_ string, n int) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n > 0 && len(c.logs) > n {
		return append([]string(nil), c.logs[len(c.logs)-n:]...)
	}
	return append([]string(nil), c.logs...)
}

func (c *MockController) OnLog(fn func(engine, line string)) {
	c.mu.Lock()
	c.onLog = fn
	c.mu.Unlock()
}

func (c *MockController) StartAll(_ context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopped = false
	c.since = time.Now()
	c.appendLog("sing-box", "[mock] engines started")
	return nil
}

func (c *MockController) Restart(_ context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopped = false // restart also recovers from a stopped state
	c.since = time.Now()
	c.appendLog("sing-box", "[mock] restarted")
	return nil
}

func (c *MockController) Stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopped = true
	c.appendLog("sing-box", "[mock] stopped")
}

// appendLog records a line and taps it out. Caller holds the lock.
func (c *MockController) appendLog(engine, line string) {
	c.logs = append(c.logs, line)
	if len(c.logs) > 500 {
		c.logs = c.logs[len(c.logs)-500:]
	}
	if c.onLog != nil {
		c.onLog(engine, line)
	}
}
