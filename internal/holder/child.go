package holder

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/proc"
	"github.com/joshsymonds/orrery/internal/runinfo"
)

// DefaultGrace is how long a stopped child may run after each signal of its stop before the next: after SIGQUIT before
// SIGTERM, and after SIGTERM before SIGKILL.
const DefaultGrace = 5 * time.Second

// gateTailBytes is the newest stdout and stderr a gate child keeps in its exit record by default.
const gateTailBytes = 8 << 10

// MaxGateTail is the largest GateTail a gate may keep: its tail is held in the holder's memory.
const MaxGateTail = 16 << 20

// ChildConfig describes the child a holder runs.
type ChildConfig struct {
	// CodexMetadata filters native app-server frames before spooling. Nil for every other child.
	CodexMetadata CodexMetadata
	// Path is the absolute path of the binary.
	Path string
	// Args follows the binary's own path as its argument vector.
	Args []string
	// Dir is the working directory, or the holder's when empty.
	Dir string
	// Grace is how long Stop waits after each signal before the next: SIGTERM follows SIGQUIT once Grace has passed, and
	// SIGKILL follows SIGTERM once Grace has passed again. Zero takes DefaultGrace.
	Grace time.Duration
	// GateLimit makes the child a gate when positive: its stdin is closed at start, its stdout and stderr each keep a
	// newest-tail carried in the exit record's Stdout and Stderr, the key lines of both, read from the whole of each
	// stream, are carried in its KeyLines, and nothing is spooled. Once GateLimit has passed on Clock from the child's
	// start, the child is stopped as Stop stops it and ends with ReasonLimit. Zero takes no limit.
	GateLimit time.Duration
	// GateTail is the number of newest bytes a gate keeps of each of its stdout and stderr in its exit record, from 1 to
	// MaxGateTail. Zero takes 8 KiB. It is read only when GateLimit is positive.
	GateTail int
	// StallPoint is the stall point of the gate's command: the stall past which its run is exceptional. Zero for none. It
	// is read only when GateLimit is positive.
	StallPoint time.Duration
	// StallPointRuns is the number of passing runs StallPoint is read from. It is read only when GateLimit is positive.
	StallPointRuns int
	// GateLimitSignal is a test seam that replaces the timer of GateLimit: with it set and GateLimit positive, the limit
	// is reached when a process opens the FIFO at this path for writing, and Clock never times it. Clock still times the
	// grace. A path that cannot be opened stops the child, and the failure is reported in Exit. Empty takes the timer.
	GateLimitSignal string
	// Clock times the grace and the gate limit. Nil takes SystemClock{}.
	Clock Clock
	// kill sends a signal to a process group, and nil takes syscall.Kill. It is a test seam: a test records each signal
	// a stop sends through it.
	kill func(pgid int, sig syscall.Signal) error
}

// Child is the holder's child: a process group whose stdout is spooled and whose stdin the controller writes.
type Child struct {
	proc  *proc.Process
	spool *Spool
	clock Clock
	grace time.Duration
	gate  bool
	done  chan struct{}
	// kill sends each signal of the stop to the child's group, and is syscall.Kill in production.
	kill func(pgid int, sig syscall.Signal) error
	// escalated closes when the stop's escalation returns, so a test can wait for the escalation to end.
	escalated chan struct{}
	// stallPoint and stallPointRuns are the stall point the child was started with and its run count, as its live pulse
	// publishes them.
	stallPoint     time.Duration
	stallPointRuns int
	// pulse tracks the run from its samples. It is nil when the holder has no scope of its own, which publishes no pulse.
	pulse *pulseTracker

	stopOnce   sync.Once
	initialize sync.Once
	codex      *codexOutput

	mu      sync.Mutex
	fault   error // a failure of the holder's own pump or signals, reported in Exit
	limited bool  // the gate limit passed while the child ran, so Exit reports ReasonLimit
}

func childEnv(dir string, nativeCodex bool) []string {
	if _, set := os.LookupEnv(runinfo.SourceEnv); !set && !nativeCodex {
		return nil
	}
	// Consume holder-only markers, keeping the runner's report paths and exec's PWD adjustment.
	env := (&exec.Cmd{Dir: dir}).Environ()
	return slices.DeleteFunc(env, func(entry string) bool {
		return strings.HasPrefix(entry, runinfo.SourceEnv+"=") ||
			(nativeCodex && strings.HasPrefix(entry, CodexMetadataEnv+"="))
	})
}

// StartChild starts the child in its own process group with its stdout spooled into spool. A positive GateLimit makes
// the child a gate, which spools nothing and keeps its output in the exit record's tails and key lines.
func StartChild(cfg ChildConfig, spool *Spool) (*Child, error) {
	if cfg.Grace == 0 {
		cfg.Grace = DefaultGrace
	}
	if cfg.Clock == nil {
		cfg.Clock = SystemClock{}
	}
	if cfg.kill == nil {
		cfg.kill = syscall.Kill
	}
	gate := cfg.GateLimit > 0
	procCfg := proc.Config{Path: cfg.Path, Args: cfg.Args, Dir: cfg.Dir}
	nativeCodex := !gate && cfg.CodexMetadata != nil
	procCfg.Env = childEnv(cfg.Dir, nativeCodex)
	if gate {
		tail := gateTailBytes
		if cfg.GateTail > 0 {
			tail = cfg.GateTail
		}
		procCfg.StdoutCapacity = tail
		procCfg.StderrCapacity = tail
		procCfg.KeyLines = true
	}
	started, err := proc.Start(procCfg)
	if err != nil {
		return nil, fmt.Errorf("holder: start child: %w", err)
	}
	if gate {
		if closeErr := started.Stdin().Close(); closeErr != nil {
			return nil, errors.Join(fmt.Errorf("holder: close gate stdin: %w", closeErr), started.Stop())
		}
	}
	child := &Child{
		proc:           started,
		spool:          spool,
		clock:          cfg.Clock,
		grace:          cfg.Grace,
		gate:           gate,
		done:           make(chan struct{}),
		kill:           cfg.kill,
		escalated:      make(chan struct{}),
		stallPoint:     cfg.StallPoint,
		stallPointRuns: cfg.StallPointRuns,
	}
	if gate {
		// The limit is armed here, before the child is observed to run, so it counts from the child's start.
		if cfg.GateLimitSignal != "" {
			go child.limitOnOpen(cfg.GateLimitSignal)
		} else {
			go child.limitAfter(cfg.Clock.After(cfg.GateLimit))
		}
	}
	if nativeCodex {
		child.codex = newCodexOutput(cfg.CodexMetadata, started.Stdout(), started.Stdin())
	}
	go child.pump()
	return child, nil
}

// Write writes p to the child's stdin.
func (c *Child) Write(p []byte) error {
	if c.codex != nil {
		c.initialize.Do(func() { p = c.codex.filter.Initialize(p) })
	}
	if _, err := c.proc.Stdin().Write(p); err != nil {
		return fmt.Errorf("holder: write child stdin: %w", err)
	}
	return nil
}

// Pid returns the child's process id, which is also its process group id.
func (c *Child) Pid() int {
	return c.proc.Pid()
}

// Stop sends SIGQUIT to the child's process group and returns at once, so a child that writes a dump on QUIT has it kept.
// Unless the child is reaped first, SIGTERM follows once Grace has passed on the clock, and SIGKILL once Grace has passed
// again. Each signal is skipped once the child is reaped. Stop is idempotent.
func (c *Child) Stop() {
	c.stopOnce.Do(func() {
		if c.reaped() {
			return
		}
		c.signal(syscall.SIGQUIT)
		go c.escalate()
	})
}

// reaped reports whether the child has been reaped.
func (c *Child) reaped() bool {
	select {
	case <-c.proc.Done():
		return true
	default:
		return false
	}
}

// Done returns a channel that closes once the child is reaped and every stdout byte it wrote is spooled.
func (c *Child) Done() <-chan struct{} {
	return c.done
}

// Exit returns the child's exit record. It waits for Done. Code is the exit status, or -1 when a signal ended the
// child, with Signal the signal's name. A child that passed its gate limit while it ran has ReasonLimit whatever
// reason is given. A wait error with no exit status, or a fault of the holder, is the last line of Stderr. A gate's
// KeyLines are the key lines of its stdout and stderr, and a child that is no gate has none.
func (c *Child) Exit(reason string) Exit {
	<-c.done
	exit := Exit{Reason: reason, StdoutEnd: c.spool.End()}
	waitErr := c.proc.Wait()
	var exitErr *exec.ExitError
	switch {
	case errors.As(waitErr, &exitErr):
		exit.Code, exit.Signal = exitStatus(exitErr)
		waitErr = nil
	case waitErr != nil:
		exit.Code = -1
	}
	c.mu.Lock()
	faults := errors.Join(waitErr, c.fault)
	if c.limited {
		exit.Reason = ReasonLimit
	}
	c.mu.Unlock()
	stdout, stdoutBytes := c.proc.StdoutTailCounted()
	stderr, stderrBytes := c.proc.StderrCounted()
	if c.codex != nil {
		// Diagnostics are unframed and may echo a failed private response.
		stderr = ""
	}
	exit.Stdout, exit.StdoutBytes = stdout, stdoutBytes
	exit.Stderr, exit.StderrBytes = stderrWith(stderr, faults), stderrBytes
	exit.KeyLines = c.proc.KeyLines()
	return exit
}

// live returns the output a gate child has written so far, stamped at, as LiveFileName holds it: the newest liveTailBytes
// of its stdout and of its stderr, the total bytes each stream has carried, and the key lines of both so far. A child
// whose holder has a scope carries the pulse its samples give, which holds the stall point and its run count as the child
// was started with them. A child with no scope carries no pulse.
func (c *Child) live(at time.Time) LiveOutput {
	stdout, stdoutBytes := c.proc.StdoutTailCounted()
	stderr, stderrBytes := c.proc.StderrCounted()
	if c.codex != nil {
		stderr = ""
	}
	live := LiveOutput{
		Stdout:      newestBytes(stdout, liveTailBytes),
		StdoutBytes: stdoutBytes,
		Stderr:      newestBytes(stderr, liveTailBytes),
		StderrBytes: stderrBytes,
		KeyLines:    c.proc.KeyLines(),
		At:          at,
	}
	if c.pulse != nil {
		pulse := c.pulse.snapshot()
		pulse.StallPointUsec = c.stallPoint.Microseconds()
		pulse.StallPointRuns = c.stallPointRuns
		live.Pulse = &pulse
	}
	return live
}

// limitAfter stops the child once limit fires, unless the child is reaped first. A child that is stopped this way
// is marked limited before the stop, so Exit reports ReasonLimit.
func (c *Child) limitAfter(limit <-chan time.Time) {
	select {
	case <-limit:
	case <-c.proc.Done():
		return
	}
	c.reachLimit()
}

// limitOnOpen stops the child once the open of the FIFO at path for reading returns, which happens when a process opens
// the FIFO for writing. The open cannot be cancelled, so it may outlast the child; the holder's exit ends it. A path
// that cannot be opened is a fault: the child is stopped and Exit reports the fault.
func (c *Child) limitOnOpen(path string) {
	signal, err := os.Open(filepath.Clean(path))
	if err != nil {
		c.fail(fmt.Errorf("holder: open gate limit signal %s: %w", path, err))
		c.Stop()
		return
	}
	if closeErr := signal.Close(); closeErr != nil {
		c.fail(fmt.Errorf("holder: close gate limit signal %s: %w", path, closeErr))
	}
	c.reachLimit()
}

// reachLimit marks the child limited and stops it, unless the child is reaped first.
func (c *Child) reachLimit() {
	c.mu.Lock()
	select {
	case <-c.proc.Done():
		c.mu.Unlock()
		return
	default:
	}
	c.limited = true
	c.mu.Unlock()
	c.Stop()
}

// escalate sends SIGTERM to the child's group once Grace has passed on the clock, then SIGKILL once Grace has passed
// again. Each signal is skipped, and nothing further is sent, once the child is reaped.
func (c *Child) escalate() {
	defer close(c.escalated)
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		select {
		case <-c.clock.After(c.grace):
		case <-c.proc.Done():
			return
		}
		if c.reaped() {
			return
		}
		c.signal(sig)
	}
}

// pump copies the child's stdout into the spool, then closes the child's pipes once it is reaped and closes Done. A
// gate's stdin was closed at start, so only its stdout is closed here. A failure stops the child and is reported in
// Exit.
func (c *Child) pump() {
	reaped := c.proc.Done()
	if err := c.copyStdout(reaped); err != nil {
		c.fail(err)
		c.Stop()
	}
	<-reaped
	closeErr := c.proc.Stdout().Close()
	if !c.gate {
		closeErr = errors.Join(closeErr, c.proc.Stdin().Close())
	}
	if closeErr != nil {
		c.fail(fmt.Errorf("holder: close child pipes: %w", closeErr))
	}
	if c.codex != nil {
		close(c.codex.requests)
		<-c.codex.finished
	}
	close(c.done)
}

// copyStdout copies the child's stdout into the spool until EOF. While reaped is open it reads no further than the
// spool's room, so the spool never refuses an append. Once reaped closes it seals the spool and reads on, so the bytes
// the child left in its pipe are spooled.
func (c *Child) copyStdout(reaped <-chan struct{}) error {
	var stdout io.Reader = c.proc.Stdout()
	if c.codex != nil {
		stdout = c.codex
	}
	buf := make([]byte, ChunkBytes)
	sealed := false
	for {
		size := int64(ChunkBytes)
		if !sealed {
			// Changed is taken before Room, so an Ack between the two is never missed.
			changed := c.spool.Changed()
			size = min(c.spool.Room(), ChunkBytes)
			if size == 0 {
				select {
				case <-changed:
				case <-reaped:
					c.spool.Seal()
					sealed = true
				}
				continue
			}
		}
		n, err := stdout.Read(buf[:size])
		if n > 0 {
			if appendErr := c.spool.Append(buf[:n]); appendErr != nil {
				return fmt.Errorf("holder: spool child stdout: %w", appendErr)
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("holder: read child stdout: %w", err)
		}
	}
}

// signal sends sig to the child's process group. A group that is already gone is not an error.
func (c *Child) signal(sig syscall.Signal) {
	if err := c.kill(-c.Pid(), sig); err != nil && !errors.Is(err, syscall.ESRCH) {
		c.fail(fmt.Errorf("holder: signal child group %d with %v: %w", c.Pid(), sig, err))
	}
}

// fail records err as a fault of the holder, reported in Exit.
func (c *Child) fail(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fault = errors.Join(c.fault, err)
}

// exitStatus returns the exit code of an exited child, or -1 and the name of the signal that ended it.
func exitStatus(exitErr *exec.ExitError) (int, string) {
	if status, ok := exitErr.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return -1, status.Signal().String()
	}
	return exitErr.ExitCode(), ""
}

// stderrWith returns the stderr tail as the child wrote it. With err, the tail is followed by a newline unless it is
// empty or already ends in one, and then by err as the last line.
func stderrWith(tail string, err error) string {
	if err == nil {
		return tail
	}
	if tail != "" && !strings.HasSuffix(tail, "\n") {
		tail += "\n"
	}
	return tail + err.Error()
}

// newestBytes returns the last n bytes of s, or all of s when it is shorter.
func newestBytes(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}
