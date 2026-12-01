package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func mustWait(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	waitFor(t, timeout, cond)
	if !cond() {
		t.Fatalf("timed out waiting for %s", what)
	}
}

func TestSupervisorRestartInterruptsBackoff(t *testing.T) {
	// The engine crash-loops on a bad config until a "fix" appears. Restart
	// must cut the backoff sleep short instead of timing out behind it.
	fixed := filepath.Join(t.TempDir(), "fixed")
	script := writeScript(t, `[ -f "`+fixed+`" ] || { echo "bad config"; exit 1; }; echo up; exec sleep 30`)
	s := NewSupervisor("crasher", "/bin/sh", []string{script})
	s.backoffMax = time.Hour

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx)
	defer s.Stop()

	// Let it fail a few times so the backoff is well past Restart's timeout.
	mustWait(t, 10*time.Second, "three crashes", func() bool { return s.Crashes() >= 3 })
	mustWait(t, 2*time.Second, "backoff", func() bool { return s.State() == StateBackoff })

	if err := os.WriteFile(fixed, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := s.Restart(ctx, 3*time.Second); err != nil {
		t.Fatalf("Restart during backoff: %v", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("Restart took %v; it waited out the backoff", d)
	}
	if s.State() != StateRunning {
		t.Errorf("state = %s, want running", s.State())
	}
	s.mu.Lock()
	restarting := s.restarting
	s.mu.Unlock()
	if restarting {
		t.Error("restarting still set after the respawn; the next crash would be treated as requested")
	}
}

func TestSupervisorFailedRestartClearsRequest(t *testing.T) {
	// The binary does not exist, so no restart can succeed.
	s := NewSupervisor("missing", filepath.Join(t.TempDir(), "no-such-engine"), nil)
	s.backoffMax = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx)
	defer s.Stop()

	if err := s.Restart(ctx, 300*time.Millisecond); err == nil {
		t.Fatal("Restart of an unstartable engine succeeded")
	}
	s.mu.Lock()
	restarting := s.restarting
	s.mu.Unlock()
	if restarting {
		t.Error("restarting left set after a failed Restart")
	}
	// Failures keep counting as crashes (with backoff), not as requested exits.
	before := s.Crashes()
	mustWait(t, 3*time.Second, "further crashes", func() bool { return s.Crashes() > before })

	if err := NewSupervisor("idle", "/bin/sh", nil).Restart(ctx, time.Second); err == nil {
		t.Error("Restart of a supervisor that was never started succeeded")
	}
}

func TestSupervisorStartThenRestartImmediately(t *testing.T) {
	// Restart right after Start used to sample the process before it was
	// spawned, kill nothing, and time out waiting for a "new" one.
	script := writeScript(t, `echo up; exec sleep 30`)
	for i := 0; i < 25; i++ {
		s := NewSupervisor("racer", "/bin/sh", []string{script})
		ctx, cancel := context.WithCancel(context.Background())
		s.Start(ctx)
		if s.State() == StateStopped {
			t.Fatal("state is stopped right after Start")
		}
		if err := s.Restart(ctx, 3*time.Second); err != nil {
			t.Fatalf("iteration %d: Restart right after Start: %v", i, err)
		}
		s.Stop()
		cancel()
	}
}

func TestSupervisorStartAfterContextCancel(t *testing.T) {
	script := writeScript(t, `echo up; exec sleep 30`)
	s := NewSupervisor("phoenix", "/bin/sh", []string{script})

	ctx, cancel := context.WithCancel(context.Background())
	s.Start(ctx)
	if err := s.waitForState(ctx, StateRunning, 3*time.Second); err != nil {
		t.Fatal(err)
	}
	cancel() // the parent goes away without Stop being called

	// Start immediately, without waiting for the old loop to notice: it must
	// neither be swallowed as "already running" nor run beside the old loop.
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	s.Start(ctx2)
	defer s.Stop()
	if err := s.waitForState(ctx2, StateRunning, 3*time.Second); err != nil {
		t.Fatalf("Start after the parent context was cancelled: %v", err)
	}
	if err := s.Restart(ctx2, 3*time.Second); err != nil {
		t.Errorf("Restart on the new loop: %v", err)
	}
}

func TestSupervisorNeverSignalsReapedProcess(t *testing.T) {
	script := writeScript(t, `echo boot; exit 1`)
	s := NewSupervisor("crasher", "/bin/sh", []string{script})
	s.backoffMax = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx)

	mustWait(t, 10*time.Second, "backoff", func() bool { return s.State() == StateBackoff && s.Crashes() >= 3 })
	// During the backoff the last process is long reaped; its PID may be
	// anyone's. Both paths that used to kill -pid here must now do nothing.
	s.mu.Lock()
	cmd, exited := s.cmd, s.exited
	s.mu.Unlock()
	if cmd == nil || !exited {
		t.Fatalf("cmd = %v, exited = %v; want a reaped process on record", cmd, exited)
	}
	if cmd.ProcessState == nil {
		t.Fatal("process on record has not been waited on")
	}
	s.mu.Lock()
	s.killLocked(cmd) // would be syscall.Kill(-pid) on a recycled PID
	s.mu.Unlock()
	s.Stop()
	if s.State() != StateStopped {
		t.Errorf("state after Stop = %s", s.State())
	}
}

func TestSupervisorSurvivesHugeLogLine(t *testing.T) {
	// One 3 MiB line, then normal output. The old scanner gave up at 1 MiB
	// and stopped reading, so the engine blocked on its next write once the
	// pipe filled and never reached "after".
	marker := filepath.Join(t.TempDir(), "done")
	script := writeScript(t, `echo before
head -c 3145728 /dev/zero | tr '\0' x
echo
echo after
i=0; while [ $i -lt 500 ]; do echo "line $i padding padding padding padding padding padding"; i=$((i+1)); done
: > "`+marker+`"
exec sleep 30`)
	s := NewSupervisor("chatty", "/bin/sh", []string{script})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx)
	defer s.Stop()

	mustWait(t, 10*time.Second, "the engine to get past its long line", func() bool {
		_, err := os.Stat(marker)
		return err == nil
	})
	mustWait(t, 3*time.Second, "the tail of the log", func() bool {
		logs := s.Logs(1)
		return len(logs) == 1 && strings.HasPrefix(logs[0], "line 499")
	})
	var truncated, after bool
	for _, l := range s.Logs(0) {
		if strings.HasSuffix(l, "[line truncated]") {
			truncated = true
			if len(l) > logLineMax+64 {
				t.Errorf("truncated line is %d bytes", len(l))
			}
		}
		after = after || l == "after"
	}
	if !truncated || !after {
		t.Errorf("truncated = %v, after = %v; want both", truncated, after)
	}
	if s.State() != StateRunning {
		t.Errorf("state = %s, want running", s.State())
	}
}

func TestSupervisorOrphanHoldingPipeDoesNotBlock(t *testing.T) {
	// A background child inherits stdout and outlives the engine. Log capture
	// must not wait for it forever.
	script := writeScript(t, `sleep 10 & echo boot; exit 1`)
	s := NewSupervisor("forker", "/bin/sh", []string{script})
	s.backoffMax = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx)
	defer s.Stop()
	mustWait(t, 3*logDrainWait+5*time.Second, "a second spawn", func() bool { return s.Crashes() >= 2 })
}

func TestSupervisorConcurrentLifecycle(t *testing.T) {
	// Start, Stop and Restart from many goroutines; run with -race. Whatever
	// the interleaving, the final Stop/Start must leave an exact state.
	script := writeScript(t, `echo up; exec sleep 30`)
	s := NewSupervisor("busy", "/bin/sh", []string{script})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 8; i++ {
				switch (g + i) % 3 {
				case 0:
					s.Start(ctx)
				case 1:
					s.Stop()
				case 2:
					_ = s.Restart(ctx, 200*time.Millisecond)
				}
				_ = s.State()
			}
		}(g)
	}
	wg.Wait()

	s.Stop()
	if s.State() != StateStopped {
		t.Fatalf("state after Stop = %s", s.State())
	}
	for i := 0; i < 20; i++ {
		s.Start(ctx)
		if s.State() == StateStopped {
			t.Fatal("a Stop that already returned overwrote the state of the following Start")
		}
		s.Stop()
		if s.State() != StateStopped {
			t.Fatalf("state after Stop = %s", s.State())
		}
	}
	s.Start(ctx)
	defer s.Stop()
	if err := s.waitForState(ctx, StateRunning, 3*time.Second); err != nil {
		t.Fatalf("start after the storm: %v", err)
	}
}
