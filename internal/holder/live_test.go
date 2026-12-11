package holder

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"
)

const (
	// liveTestStdout and liveTestStderr are what the live output test's child prints, each line whole. liveTestKeyLine is
	// the key line among them, a failing test's line on stdout.
	liveTestStdout  = "out one\n--- FAIL: TestKnown (0.01s)\n"
	liveTestStderr  = "err one\n"
	liveTestKeyLine = "--- FAIL: TestKnown (0.01s)"
	// liveTestLimit is the gate limit of the live output test's child. It is longer than liveTestDeadline, so the limit
	// never stops the child while the test ticks.
	liveTestLimit = 2 * time.Hour
	// liveTestDeadline bounds, on the holder's fake clock, how far the live output test ticks while it waits for the
	// child's lines to reach LiveFileName. Ticks take no real time, so the bound is in ticks, generous enough for proc's
	// capture goroutine to append the lines.
	liveTestDeadline = time.Hour
)

// tickHolder advances clock by one second and returns once every timer armed before the tick is armed again. A holder's
// live loop arms its next write only after the write has finished, so the return means the write for this tick is done.
func tickHolder(t *testing.T, clock *fakeClock) {
	t.Helper()
	clock.mu.Lock()
	armed := len(clock.waiters)
	clock.mu.Unlock()
	clock.Advance(time.Second)
	clock.waitArmed(t, armed)
}

// clockNow returns the fake clock's time.
func clockNow(clock *fakeClock) time.Time {
	clock.mu.Lock()
	defer clock.mu.Unlock()
	return clock.now
}

// readLive returns the live output in dir's LiveFileName, and false when the file is not there.
func readLive(t *testing.T, dir string) (LiveOutput, bool) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, LiveFileName))
	if errors.Is(err, fs.ErrNotExist) {
		return LiveOutput{}, false
	}
	if err != nil {
		t.Fatalf("read %s: %v", LiveFileName, err)
	}
	live, err := ParseLive(data)
	if err != nil {
		t.Fatalf("ParseLive: %v", err)
	}
	return live, true
}

// TestExceptionalRunWakesHolderWritesLiveOutput: a gate child that runs past the point a finite run is judged by still
// has its output published by its holder while it runs. The holder writes the child's stdout, stderr and key lines to
// LiveFileName once each second on its clock, so the engine reads them before the child ends. Each tick of the test
// waits for the holder's write to finish, and the test stops ticking once the file holds the child's lines. The child is
// still running then, and it ends with its exit record as usual once it is released.
func TestExceptionalRunWakesHolderWritesLiveOutput(t *testing.T) {
	t.Parallel()

	cfg := newHolderConfig(t)
	clock := newFakeClock()
	cfg.Clock = clock
	// A gate's stdin is closed, so the child is released by a line in a FIFO it reads once it has printed its output.
	release := filepath.Join(t.TempDir(), "release")
	if err := syscall.Mkfifo(release, 0o600); err != nil {
		t.Fatalf("make the release FIFO: %v", err)
	}
	script := `printf 'out one\n--- FAIL: TestKnown (0.01s)\n'; printf 'err one\n' >&2; read _ < "$1"`
	cfg.Child = ChildConfig{
		Path:      shPath(t),
		Args:      []string{"-c", script, "sh", release},
		Dir:       t.TempDir(),
		GateLimit: liveTestLimit,
	}
	run := startHolder(t.Context(), t, cfg)
	// The gate limit, the holder's directory check and its live loop are the three timers armed on the clock.
	if !clock.waitArmedOr(3, run.done) {
		t.Fatalf("holder returned %v before it armed its timers", run.err)
	}

	var live LiveOutput
	for elapsed := time.Duration(0); ; elapsed += time.Second {
		var found bool
		live, found = readLive(t, cfg.Dir)
		if found && live.Stdout == liveTestStdout && live.Stderr == liveTestStderr &&
			slices.Contains(live.KeyLines, liveTestKeyLine) {
			break
		}
		if elapsed == liveTestDeadline {
			t.Fatalf("%s = %+v after %v of ticks, want the child's stdout, stderr and key line",
				LiveFileName, live, elapsed)
		}
		tickHolder(t, clock)
	}
	requireRunning(t, run)
	if want := clockNow(clock); !live.At.Equal(want) {
		t.Errorf("live At = %v, want the write's tick at %v", live.At, want)
	}

	openRelease, err := os.OpenFile(release, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open the release FIFO: %v", err)
	}
	if _, err = openRelease.WriteString("go\n"); err != nil {
		t.Fatalf("release the child: %v", err)
	}
	if err = openRelease.Close(); err != nil {
		t.Fatalf("close the release FIFO: %v", err)
	}
	if err = run.wait(t); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	exit := readExitFile(t, cfg.Dir)
	if exit.Reason != ReasonExited || exit.Code != 0 {
		t.Errorf("exit = %+v, want reason %q and code 0", exit, ReasonExited)
	}
	if exit.Stdout != liveTestStdout || exit.Stderr != liveTestStderr {
		t.Errorf("exit stdout, stderr = %q, %q; want %q, %q", exit.Stdout, exit.Stderr, liveTestStdout, liveTestStderr)
	}
}

// TestExceptionalRunWakesHolderWritesNoLiveOutputForNonGate: a child that is not a gate has no live output, so its
// holder writes no LiveFileName, however long its clock runs, even though the child prints a line before the first
// tick. The test ticks up to the same bound as the live output test, and checks after each tick. A holder that started
// a live loop for a child that is not a gate would arm it at some point in those ticks, and the write it makes would
// show.
func TestExceptionalRunWakesHolderWritesNoLiveOutputForNonGate(t *testing.T) {
	t.Parallel()

	cfg := newHolderConfig(t)
	clock := newFakeClock()
	cfg.Clock = clock
	cfg.Child = ChildConfig{Path: shPath(t), Args: []string{"-c", `printf 'out one\n'; read _`}, Dir: t.TempDir()}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	run := startHolder(ctx, t, cfg)
	// Bash ignores QUIT, so the stop this cancel starts waits on the fake clock for each grace before TERM and KILL.
	t.Cleanup(func() { cancel(); passGraces(clock, run.done) })
	// The directory check is the only timer a child that is not a gate arms.
	if !clock.waitArmedOr(1, run.done) {
		t.Fatalf("holder returned %v before it armed the check of its directory", run.err)
	}

	for elapsed := time.Duration(0); elapsed < liveTestDeadline; elapsed += time.Second {
		tickHolder(t, clock)
		if _, found := readLive(t, cfg.Dir); found {
			t.Fatalf("%s written after %v of ticks for a child that is not a gate, want none",
				LiveFileName, elapsed+time.Second)
		}
	}
	requireRunning(t, run)
}
