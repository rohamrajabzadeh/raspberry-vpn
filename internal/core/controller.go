package core

import (
	"context"
	"time"
)

// ConnState is the connection-level state surfaced to the panel dashboard
// (derived from engine process state + selection).
type ConnState string

const (
	ConnConnected ConnState = "connected" // tunnel up, a real server selected
	ConnDirect    ConnState = "direct"    // selector = direct (VPN off by choice)
	ConnDegraded  ConnState = "degraded"  // sing-box up, but the active route needs Xray and Xray is not
	ConnDown      ConnState = "down"      // engine crashed/backing off
	ConnStopped   ConnState = "stopped"   // engine intentionally stopped
)

// Status is a snapshot of the VPN core for the API.
type Status struct {
	State          ConnState `json:"state"`
	ActiveTag      string    `json:"active_tag"`
	SingboxState   ProcState `json:"singbox_state"`
	XrayState      ProcState `json:"xray_state"`
	XrayActive     bool      `json:"xray_active"`
	SingboxCrashes int       `json:"singbox_crashes"`
	SinceUnix      int64     `json:"since_unix"`
}

// Controller is the surface the API layer needs from the VPN core. Both the
// real *Manager (engines on the Pi) and *MockController (dev on macOS)
// implement it, so every endpoint works with or without hardware.
type Controller interface {
	Apply(ctx context.Context, in *RenderInput) error
	Select(ctx context.Context, tag string) error
	Delay(ctx context.Context, tag, testURL string, timeout time.Duration) (int, error)
	Status() Status
	Logs(engine string, n int) []string
	OnLog(fn func(engine, line string))
	StartAll(ctx context.Context) error
	Restart(ctx context.Context) error
	Stop()
}

// Compile-time checks that both controllers satisfy the interface.
var (
	_ Controller = (*Manager)(nil)
	_ Controller = (*MockController)(nil)
)
