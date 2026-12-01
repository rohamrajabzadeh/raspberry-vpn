package core

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ProcState is the lifecycle state of a supervised engine process.
type ProcState string

const (
	StateStopped  ProcState = "stopped"
	StateStarting ProcState = "starting"
	StateRunning  ProcState = "running"
	StateBackoff  ProcState = "backoff"
)

const (
	// logLineMax caps one captured log line; the rest of a longer line is
	// dropped, the stream is not.
	logLineMax = 64 * 1024
	// logDrainWait is how long after the process exits its output pipe may
	// stay open (held by a descendant) before capture is cut off.
	logDrainWait = 2 * time.Second
)

// Supervisor runs a single engine child process (sing-box or Xray),
// restarts it with exponential backoff on crash, and captures its output
// into a ring buffer. One Supervisor per engine.
type Supervisor struct {
	name       string // "sing-box" | "xray" — for logs
	binary     string // path to the engine binary
	logs       *ringBuffer
	backoffMax time.Duration

	// opMu serializes Start and Stop, so a Start issued while a Stop is still
	// tearing the previous loop down waits for it instead of being lost (or
	// spawning a second process next to the dying one).
	opMu sync.Mutex

	mu     sync.Mutex
	args   []string          // e.g. ["run", "-c", configPath]
	onLine func(line string) // optional live tap (e.g. WS fan-out)
	// cmd is the current process, published only once it has started.
	cmd *exec.Cmd
	// exited is set as soon as cmd has been waited on. From then on its PID
	// may belong to an unrelated process, so it must never be signalled.
	exited bool
	// spawns counts successful process starts; Restart uses it to tell a new
	// process from the one it replaced.
	spawns   uint64
	state    ProcState
	crashes  int
	lastExit error
	// restarting marks the next exit as requested by Restart, not a crash.
	restarting bool
	// cancel, loopCtx and done belong to the running supervise loop and are
	// all nil when there is none. done is closed when the loop has exited.
	cancel  context.CancelFunc
	loopCtx context.Context
	done    chan struct{}
	// wake interrupts the loop's backoff sleep (see Restart).
	wake chan struct{}
	// clock is injectable for tests.
	clock func() time.Time
	sleep func(context.Context, time.Duration) error
}

// NewSupervisor creates a supervisor for one engine. It does not start the
// process; call Start.
func NewSupervisor(name, binary string, args []string) *Supervisor {
	return &Supervisor{
		name:       name,
		binary:     binary,
		args:       args,
		logs:       newRingBuffer(2000),
		backoffMax: 30 * time.Second,
		state:      StateStopped,
		wake:       make(chan struct{}, 1),
		clock:      time.Now,
		sleep:      sleepCtx,
	}
}

// SetArgs replaces the process arguments (e.g. after a config path change).
// Takes effect on the next (re)start.
func (s *Supervisor) SetArgs(args []string) {
	s.mu.Lock()
	s.args = args
	s.mu.Unlock()
}

// SetOnLine installs a callback invoked for every captured log line.
func (s *Supervisor) SetOnLine(fn func(string)) {
	s.mu.Lock()
	s.onLine = fn
	s.mu.Unlock()
}

// Start launches the supervise loop. It blocks only until the first spawn
// attempt is scheduled; the loop runs in its own goroutine and keeps the
// process alive until Stop or ctx cancellation. Starting a supervisor that
// is already running is a no-op.
func (s *Supervisor) Start(ctx context.Context) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	s.mu.Lock()
	// A loop whose parent context was cancelled is on its way out but may
	// not have cleaned up yet; wait for it rather than mistake it for a
	// running one and drop this Start.
	for s.cancel != nil && s.loopCtx.Err() != nil {
		done := s.done
		s.mu.Unlock()
		<-done
		s.mu.Lock()
	}
	if s.cancel != nil {
		s.mu.Unlock()
		return // already running
	}
	loopCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.cancel, s.loopCtx, s.done = cancel, loopCtx, done
	s.crashes = 0
	s.restarting = false
	// Not Stopped from this point on: callers decide between Start and
	// Restart by asking whether the supervisor is stopped.
	s.state = StateStarting
	s.mu.Unlock()

	go s.superviseLoop(loopCtx, done)
}

func (s *Supervisor) superviseLoop(ctx context.Context, done chan struct{}) {
	// On the way out, whether through Stop or because the parent context
	// ended, release the loop's slot. Without this a supervisor whose context
	// was cancelled looked "already running" forever and could not be started
	// again.
	defer func() {
		s.mu.Lock()
		if s.done == done {
			s.cancel()
			s.cancel, s.loopCtx, s.done = nil, nil, nil
			s.state = StateStopped
			s.restarting = false
		}
		s.mu.Unlock()
		close(done)
	}()

	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		started := s.clock()
		err := s.runOnce(ctx)
		if ctx.Err() != nil {
			return
		}

		// An exit requested by Restart is not a crash: respawn at once and
		// leave the backoff alone. Counting these as crashes doubled the
		// respawn delay on every config apply, so after a few applies the
		// engine came back later than Apply waits and the apply rolled back.
		s.mu.Lock()
		requested := s.restarting
		s.restarting = false
		if !requested {
			s.crashes++
			s.lastExit = err
			s.state = StateBackoff
		}
		s.mu.Unlock()
		if requested {
			backoff = time.Second
			continue
		}
		// A process that stayed up for a while was healthy; start over.
		if s.clock().Sub(started) > time.Minute {
			backoff = time.Second
		}

		// Process exited unexpectedly → back off and retry.
		s.log("[supervisor] " + s.name + " exited: " + errString(err) + "; retrying")

		woken, serr := s.backoffWait(ctx, backoff)
		if serr != nil {
			return
		}
		// Restart cut the wait short, typically because a new config was just
		// written: retry now, and from a clean slate.
		if woken {
			backoff = time.Second
			continue
		}
		if backoff *= 2; backoff > s.backoffMax {
			backoff = s.backoffMax
		}
	}
}

// backoffWait sleeps for d, returning early with woken=true if Restart
// signals the wake channel.
func (s *Supervisor) backoffWait(ctx context.Context, d time.Duration) (woken bool, err error) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case <-s.wake:
		return true, nil
	case <-t.C:
		return false, nil
	}
}

// runOnce spawns the process and blocks until it exits.
func (s *Supervisor) runOnce(ctx context.Context) error {
	// An explicit pipe, rather than cmd.StdoutPipe: Wait closes a StdoutPipe
	// as soon as the process exits, racing the reader, whereas here the read
	// end is ours to drain to EOF.
	pr, pw, err := os.Pipe()
	if err != nil {
		return err
	}

	s.mu.Lock()
	// Own process group so we can kill the engine and any children it
	// spawns in one signal.
	cmd := exec.Command(s.binary, s.args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdout = pw
	cmd.Stderr = pw // fold stderr into the same stream
	s.state = StateStarting
	// This spawn reads the current args and config, so it satisfies any
	// Restart requested before it; such a request must not linger and excuse
	// a later, genuine crash. The lock is held across Start so a Restart
	// either precedes the spawn entirely or sees (and kills) the new process.
	s.restarting = false
	select {
	case <-s.wake:
	default:
	}
	err = cmd.Start()
	if err == nil {
		// Published only now: a cmd that has not started has no process to
		// signal, and Restart would mistake it for one it had killed.
		s.cmd, s.exited = cmd, false
		s.spawns++
		s.state = StateRunning
	}
	s.mu.Unlock()
	// The child holds its own copy of the write end. Ours must go, or the
	// reader would never see EOF.
	pw.Close()
	if err != nil {
		pr.Close()
		return err
	}

	// Reset backoff after a healthy run.
	healthy := time.AfterFunc(5*time.Minute, func() {
		s.mu.Lock()
		s.crashes = 0
		s.mu.Unlock()
	})
	defer healthy.Stop()

	// Capture logs in the background so process exit — not pipe EOF —
	// determines when runOnce returns.
	captureDone := make(chan struct{})
	go func() {
		s.captureLines(pr)
		close(captureDone)
	}()

	// Kill the whole process group when the context is cancelled.
	stopKiller := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			s.kill(cmd)
		case <-stopKiller:
		}
	}()

	err = cmd.Wait()
	// The process is reaped: its PID (and, once the group is empty, its
	// process-group ID) is free for the kernel to hand out again.
	s.mu.Lock()
	s.exited = true
	s.mu.Unlock()
	close(stopKiller)

	// Normally EOF follows the exit immediately. If a descendant inherited
	// the pipe and outlived the engine, stop waiting for it.
	select {
	case <-captureDone:
	case <-time.After(logDrainWait):
	}
	pr.Close()
	<-captureDone
	return err
}

// captureLines copies the process output into the log, one line at a time,
// until EOF. It never stops reading early: an engine whose stdout pipe fills
// up blocks on its next write. A line longer than logLineMax is truncated and
// reading resumes at the next line.
func (s *Supervisor) captureLines(r io.Reader) {
	br := bufio.NewReaderSize(r, logLineMax)
	for {
		line, err := br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			s.log(strings.ToValidUTF8(string(line), "") + " … [line truncated]")
			for errors.Is(err, bufio.ErrBufferFull) {
				_, err = br.ReadSlice('\n')
			}
			if err != nil {
				return
			}
			continue
		}
		if text := strings.TrimRight(string(line), "\r\n"); text != "" || err == nil {
			s.log(text)
		}
		if err != nil {
			return
		}
	}
}

// Restart stops the current process (if any) so the supervise loop respawns
// it immediately with the latest args. Returns once the new process reaches
// Running or the timeout elapses.
func (s *Supervisor) Restart(ctx context.Context, timeout time.Duration) error {
	s.mu.Lock()
	if s.cancel == nil {
		s.mu.Unlock()
		return errors.New("supervisor not started")
	}
	done, spawns := s.done, s.spawns
	s.restarting = true
	s.killLocked(s.cmd) // supervise loop respawns immediately (see superviseLoop)
	s.mu.Unlock()
	// If the engine is crash-looping there is no process to kill and the loop
	// is asleep in its backoff, for up to backoffMax. Wake it: the caller has
	// usually just written the config that fixes the crash.
	select {
	case s.wake <- struct{}{}:
	default:
	}

	err := s.awaitRespawn(ctx, done, spawns, timeout)
	if err != nil {
		// The request was not honoured; left set, it would make the next real
		// crash look requested and skip its backoff.
		s.mu.Lock()
		s.restarting = false
		s.mu.Unlock()
	}
	return err
}

// awaitRespawn waits for a *new* process: right after the kill the state
// still reads Running for the old one, and returning then lets callers talk
// to an engine that is about to disappear.
func (s *Supervisor) awaitRespawn(ctx context.Context, done chan struct{}, spawns uint64, timeout time.Duration) error {
	deadline := s.clock().Add(timeout)
	for {
		s.mu.Lock()
		stopped := s.done != done
		fresh := s.spawns != spawns && s.state == StateRunning
		s.mu.Unlock()
		if stopped {
			return errors.New(s.name + ": stopped while restarting")
		}
		if fresh {
			return nil
		}
		if s.clock().After(deadline) {
			return errors.New(s.name + ": timed out waiting for restart")
		}
		if err := s.sleep(ctx, 50*time.Millisecond); err != nil {
			return err
		}
	}
}

// Stop terminates the process and ends the supervise loop. It returns once
// the loop has exited; the loop itself records the Stopped state, so a Start
// that follows cannot have its state overwritten by this Stop.
func (s *Supervisor) Stop() {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	s.mu.Lock()
	cancel, done := s.cancel, s.done
	s.killLocked(s.cmd)
	s.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	<-done
}

func (s *Supervisor) waitForState(ctx context.Context, want ProcState, timeout time.Duration) error {
	deadline := s.clock().Add(timeout)
	for {
		if s.State() == want {
			return nil
		}
		if s.clock().After(deadline) {
			return errors.New(s.name + ": timed out waiting for " + string(want))
		}
		if err := s.sleep(ctx, 50*time.Millisecond); err != nil {
			return err
		}
	}
}

// State returns the current process state.
func (s *Supervisor) State() ProcState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// Crashes returns the crash count since the last healthy streak.
func (s *Supervisor) Crashes() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.crashes
}

// Logs returns up to the last n captured lines.
func (s *Supervisor) Logs(n int) []string { return s.logs.snapshot(n) }

func (s *Supervisor) log(line string) {
	s.logs.add(line)
	s.mu.Lock()
	fn := s.onLine
	s.mu.Unlock()
	if fn != nil {
		fn(line)
	}
}

func (s *Supervisor) kill(cmd *exec.Cmd) {
	s.mu.Lock()
	s.killLocked(cmd)
	s.mu.Unlock()
}

// killLocked sends SIGKILL to the process group led by cmd, if cmd is the
// current process and has not been reaped. The daemon runs as root, and a
// reaped child's PID can be reassigned: signalling -pid then (as the old code
// did after Wait, and up to a full backoff later from Restart and Stop) could
// kill an unrelated process group. Caller holds s.mu, which is also what
// orders this against runOnce marking the process exited.
func (s *Supervisor) killLocked(cmd *exec.Cmd) {
	if cmd == nil || cmd != s.cmd || s.exited || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	// Negative pid targets the whole process group (Setpgid gave the child
	// its own group with pgid == pid).
	if err := syscall.Kill(-pid, syscall.SIGKILL); err != nil {
		_ = cmd.Process.Kill()
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func errString(err error) string {
	if err == nil {
		return "clean exit"
	}
	return err.Error()
}
