package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeScript creates an executable shell script and returns its path.
func writeScript(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "fake-engine.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSupervisorRunsAndCapturesLogs(t *testing.T) {
	script := writeScript(t, `echo "engine started"; echo "listening"; sleep 30`)
	s := NewSupervisor("fake", "/bin/sh", []string{script})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx)
	defer s.Stop()

	if err := s.waitForState(ctx, StateRunning, 3*time.Second); err != nil {
		t.Fatalf("never reached running: %v", err)
	}
	// Give the script a moment to emit its lines.
	waitFor(t, 2*time.Second, func() bool {
		lines := s.Logs(0)
		return len(lines) >= 2
	})
	logs := s.Logs(0)
	if len(logs) < 2 || logs[0] != "engine started" {
		t.Errorf("logs = %v", logs)
	}
}

func TestSupervisorRestartsOnCrash(t *testing.T) {
	// Script exits immediately → supervisor must back off and respawn.
	script := writeScript(t, `echo "boot"; exit 1`)
	s := NewSupervisor("crasher", "/bin/sh", []string{script})
	// Shrink backoff so the test is fast.
	s.backoffMax = 50 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx)
	defer s.Stop()

	waitFor(t, 3*time.Second, func() bool { return s.Crashes() >= 2 })
	if s.Crashes() < 2 {
		t.Errorf("expected >=2 crashes, got %d", s.Crashes())
	}
}

func TestSupervisorRestartReloads(t *testing.T) {
	// A long-lived process; Restart should kill and respawn it, returning
	// once it's running again.
	script := writeScript(t, `echo "up"; sleep 30`)
	s := NewSupervisor("reloader", "/bin/sh", []string{script})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx)
	defer s.Stop()

	if err := s.waitForState(ctx, StateRunning, 3*time.Second); err != nil {
		t.Fatalf("initial start: %v", err)
	}
	if err := s.Restart(ctx, 3*time.Second); err != nil {
		t.Fatalf("restart: %v", err)
	}
	if s.State() != StateRunning {
		t.Errorf("state after restart = %s", s.State())
	}
}

func TestSupervisorStop(t *testing.T) {
	script := writeScript(t, `echo up; sleep 30`)
	s := NewSupervisor("stopper", "/bin/sh", []string{script})
	ctx := context.Background()
	s.Start(ctx)
	if err := s.waitForState(ctx, StateRunning, 3*time.Second); err != nil {
		t.Fatalf("start: %v", err)
	}
	s.Stop()
	if s.State() != StateStopped {
		t.Errorf("state after stop = %s", s.State())
	}
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestSupervisorRepeatedRestartsDontBackOff(t *testing.T) {
	// Every config apply restarts the engine. Those requested exits must not
	// grow the crash backoff, or the Nth apply waits longer than its timeout
	// and gets rolled back.
	script := writeScript(t, `echo "up"; sleep 30`)
	s := NewSupervisor("reloader", "/bin/sh", []string{script})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx)
	defer s.Stop()
	if err := s.waitForState(ctx, StateRunning, 3*time.Second); err != nil {
		t.Fatalf("initial start: %v", err)
	}
	for i := 1; i <= 6; i++ {
		start := time.Now()
		if err := s.Restart(ctx, 2*time.Second); err != nil {
			t.Fatalf("restart %d: %v", i, err)
		}
		if d := time.Since(start); d > time.Second {
			t.Fatalf("restart %d took %v; requested restarts must respawn immediately", i, d)
		}
	}
	if c := s.Crashes(); c != 0 {
		t.Errorf("crashes = %d after requested restarts, want 0", c)
	}
}
