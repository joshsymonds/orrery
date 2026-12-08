package holder

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// clearLockHeldFor is how long a test holds the session lock before it releases it, so Clear waits on the lock.
const clearLockHeldFor = 50 * time.Millisecond

// wedgedKillTimeout is the deadline the tests that kill a holder that never answers give Stop and Clear. Their wait for
// the holder's answer runs on a fake clock the test fires, so the deadline only bounds the kill and the wait for the lock
// that follow, which run in real time: a hang guard that no passing run reaches.
const wedgedKillTimeout = time.Hour

// wedgedGiveUpTimeout is the deadline of the test whose Stop gives up on a holder it may not kill. Stop waits it out.
const wedgedGiveUpTimeout = 3 * time.Second

// runWedged runs op, the work of Stop or Clear, on dir, whose holder never answers, under a ctx of wedgedKillTimeout,
// with its wait for the holder's answer on a fake clock. It checks that op armed that wait for the time left before the
// deadline less stopKillReserve, so the kill and the wait for the lock keep that much, fires it, and returns whether
// ctx had ended once op returned, and op's error.
func runWedged(t *testing.T, dir string, op func(context.Context, string, Clock) error) (bool, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), wedgedKillTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	clock := newFakeClock()
	before := time.Now()
	result := make(chan error, 1)
	ended := make(chan struct{})
	go func() {
		result <- op(ctx, dir, clock)
		close(ended)
	}()
	if !clock.waitArmedOr(1, ended) {
		t.Fatalf("returned %v before it armed its wait for the holder's answer", <-result)
	}
	after := time.Now()
	clock.mu.Lock()
	wait := clock.waiters[0].deadline.Sub(clock.now)
	clock.mu.Unlock()
	// The wait was armed between before and after, so the time left then lies between what was left at each.
	low, high := deadline.Sub(after)-stopKillReserve, deadline.Sub(before)-stopKillReserve
	if wait < low || wait > high {
		t.Fatalf("the wait for the holder's answer = %v, want the time left less %v, from %v to %v",
			wait, stopKillReserve, low, high)
	}
	clock.Advance(wait)
	err := <-result
	return ctx.Err() != nil, err
}

func TestAnswerWaitKeepsTheKillReserve(t *testing.T) {
	t.Parallel()
	cases := []struct {
		left, want time.Duration
	}{
		{left: time.Hour, want: time.Hour - stopKillReserve},
		{left: 3 * time.Second, want: 3*time.Second - stopKillReserve},
		{left: 2 * stopKillReserve, want: stopKillReserve},
		{left: stopKillReserve, want: stopKillReserve / stopAnswerDivisor},
		{left: 0, want: 0},
	}
	for _, tc := range cases {
		if got := answerWait(tc.left); got != tc.want {
			t.Errorf("answerWait(%v) = %v, want %v", tc.left, got, tc.want)
		}
	}
}

// requireDirGone fails when dir still exists.
func requireDirGone(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("dir %s: err %v, want it removed", dir, err)
	}
}

func TestClearMissingDirIsNil(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "missing")
	if err := Clear(t.Context(), dir); err != nil {
		t.Fatalf("Clear(missing dir) = %v, want nil", err)
	}
}

func TestClearRemovesLeftoverFilesWhenNoHolderServesDir(t *testing.T) {
	t.Parallel()

	cfg := newHolderConfig(t)
	if err := PrepareDir(cfg.Dir); err != nil {
		t.Fatalf("PrepareDir: %v", err)
	}
	exit := Exit{Reason: ReasonExited, Code: 3, StdoutEnd: int64(len("out\n")), Stderr: "err"}
	if err := WriteExit(filepath.Join(cfg.Dir, ExitName), exit); err != nil {
		t.Fatalf("WriteExit: %v", err)
	}
	if err := os.WriteFile(filepath.Join(cfg.Dir, segmentName(0)), []byte("out\n"), filesTestMode); err != nil {
		t.Fatalf("WriteFile segment: %v", err)
	}
	// A socket file with no listener behind it is what a holder that died left behind.
	if err := os.WriteFile(socketOf(t, cfg.Dir), nil, socketTestMode); err != nil {
		t.Fatalf("WriteFile stale socket: %v", err)
	}

	if err := Clear(t.Context(), cfg.Dir); err != nil {
		t.Fatalf("Clear = %v, want nil", err)
	}
	requireDirGone(t, cfg.Dir)
}

func TestClearStopsRunningHolderThenRemovesDir(t *testing.T) {
	t.Parallel()

	cfg := newHolderConfig(t)
	run := startHolder(t.Context(), t, cfg)
	sock := socketOf(t, cfg.Dir)
	dialHolder(t, run, sock).hello(WireVersion)
	pid := awaitChildPid(t, run, cfg.Child.Dir)

	if err := Clear(t.Context(), cfg.Dir); err != nil {
		t.Fatalf("Clear = %v, want nil", err)
	}
	if err := run.wait(t); err != nil {
		t.Fatalf("holder Run = %v, want nil", err)
	}
	requireChildGroupGone(t, pid)
	requireDirGone(t, cfg.Dir)
}

func TestClearWaitsForHeldLockThenRemovesDir(t *testing.T) {
	t.Parallel()

	cfg := newHolderConfig(t)
	if err := PrepareDir(cfg.Dir); err != nil {
		t.Fatalf("PrepareDir: %v", err)
	}
	held, err := Lock(filepath.Join(cfg.Dir, LockName))
	if err != nil {
		t.Fatalf("Lock: %v", err)
	}
	release := time.AfterFunc(clearLockHeldFor, func() {
		if cerr := held.Close(); cerr != nil {
			t.Errorf("close held lock: %v", cerr)
		}
	})
	defer release.Stop()

	if err := Clear(t.Context(), cfg.Dir); err != nil {
		t.Fatalf("Clear = %v, want nil once the lock is released", err)
	}
	requireDirGone(t, cfg.Dir)
}

func TestClearWithLockHeldAndCancelledContextKeepsDir(t *testing.T) {
	t.Parallel()

	cfg := newHolderConfig(t)
	if err := PrepareDir(cfg.Dir); err != nil {
		t.Fatalf("PrepareDir: %v", err)
	}
	lockForTest(t, filepath.Join(cfg.Dir, LockName))
	if err := writeWire(cfg.Dir, WireVersion); err != nil {
		t.Fatalf("writeWire: %v", err)
	}
	if err := WriteExit(filepath.Join(cfg.Dir, ExitName), Exit{Reason: ReasonExited, Code: 0}); err != nil {
		t.Fatalf("WriteExit: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	err := Clear(ctx, cfg.Dir)
	if !errors.Is(err, ErrLocked) {
		t.Fatalf("Clear = %v, want an error matching ErrLocked", err)
	}
	assertDirNames(t, cfg.Dir, ExitName, LockName, WireName)
}

// startLockHolder starts a sleep that holds the session lock at path, as a holder does while it runs. The sleep inherits
// the locked file descriptor, so the lock stays held after the test closes its own copy. The sleep leads its own process
// group, and the test's cleanup kills it and reaps it. It writes the wire file of WireVersion that a holder writes once it
// holds the lock, so the sleep stands for a holder of this build. It returns the sleep's pid and start time.
func startLockHolder(t *testing.T, path string) (int, string) {
	t.Helper()
	file, err := Lock(path)
	if err != nil {
		t.Fatalf("Lock(%s): %v", path, err)
	}
	if err = writeWire(filepath.Dir(path), WireVersion); err != nil {
		t.Fatalf("writeWire: %v", err)
	}
	cmd := exec.Command(shPath(t), "-c", orphanChildScript)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.ExtraFiles = []*os.File{file}
	startErr := cmd.Start()
	closeErr := file.Close()
	if startErr != nil {
		t.Fatalf("start lock holder: %v", startErr)
	}
	if closeErr != nil {
		t.Fatalf("close the test's copy of the lock: %v", closeErr)
	}
	pid := cmd.Process.Pid
	start := procStartOf(t, pid)
	t.Cleanup(func() {
		killGroupAndAwait(t, pid, start)
		reap(t, cmd)
	})
	return pid, start
}

// listenWedged listens on the socket in dir and never accepts, so a dial connects and its hello is never answered. The
// listener closes when the test ends.
func listenWedged(t *testing.T, dir string) {
	t.Helper()
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socketOf(t, dir), Net: "unix"})
	if err != nil {
		t.Fatalf("listen on %s: %v", socketOf(t, dir), err)
	}
	t.Cleanup(func() {
		if cerr := listener.Close(); cerr != nil {
			t.Errorf("close listener: %v", cerr)
		}
	})
}

// startWedged makes the parts of a holder that never answers in a new session dir: a listener on the socket that never
// accepts, a sleep that holds the session lock as the holder does, and a sleep as the holder's child. It returns the dir
// and the pids record of the two processes, which the caller writes.
func startWedged(t *testing.T) (string, Pids) {
	t.Helper()
	dir := sessionDir(t)
	listenWedged(t, dir)
	holder, holderStart := startLockHolder(t, filepath.Join(dir, LockName))
	child, childStart := startSleeper(t)
	return dir, Pids{Holder: holder, HolderStart: holderStart, Child: child, ChildStart: childStart}
}

// TestKillEndsWedgedHolderAndChildWithoutAsking kills a holder that never answers, under a context with no deadline.
// Stop would wait for the answer without end there; Kill asks nothing, so it returns once the holder and its child are
// killed and the lock is free.
func TestKillEndsWedgedHolderAndChildWithoutAsking(t *testing.T) {
	t.Parallel()

	dir, pids := startWedged(t)
	writeRecord(t, dir, pids)
	if err := Kill(context.Background(), dir); err != nil {
		t.Fatalf("Kill = %v, want nil", err)
	}
	if procRunning(t, pids.Holder, pids.HolderStart) {
		t.Errorf("holder %d still runs after Kill", pids.Holder)
	}
	if procRunning(t, pids.Child, pids.ChildStart) {
		t.Errorf("child %d still runs after Kill", pids.Child)
	}
	awaitLockFree(t, dir)
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("Stat(dir) = %v, want the dir kept", err)
	}
}

func TestKillMissingDirIsNil(t *testing.T) {
	t.Parallel()

	if err := Kill(t.Context(), filepath.Join(t.TempDir(), "missing")); err != nil {
		t.Fatalf("Kill(missing dir) = %v, want nil", err)
	}
}

// TestKillWithEndedContextSignalsNothing checks that a Kill whose context has ended returns its error and leaves the
// holder and its child running, as a stop asked to give up does.
func TestKillWithEndedContextSignalsNothing(t *testing.T) {
	t.Parallel()

	dir, pids := startWedged(t)
	writeRecord(t, dir, pids)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Kill(ctx, dir); !errors.Is(err, context.Canceled) {
		t.Fatalf("Kill with an ended context = %v, want context.Canceled", err)
	}
	if !procRunning(t, pids.Holder, pids.HolderStart) {
		t.Errorf("holder %d was killed though Kill's context had ended", pids.Holder)
	}
	if !procRunning(t, pids.Child, pids.ChildStart) {
		t.Errorf("child %d was killed though Kill's context had ended", pids.Child)
	}
}

func TestStopMissingDirIsNil(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "missing")
	if err := Stop(t.Context(), dir); err != nil {
		t.Fatalf("Stop(missing dir) = %v, want nil", err)
	}
}

// TestStopCreatesNoLockRemovedWhileItWaits checks that Stop, waiting on a held session lock, returns nil once a Clear
// running beside it removes the lock file and releases it, and leaves no lock file in the dir. A node carries out a
// queued stop while the controller may clear the same dir, and a lock file the stop made again in the dir that Clear was
// removing failed that Clear with "directory not empty".
func TestStopCreatesNoLockRemovedWhileItWaits(t *testing.T) {
	t.Parallel()
	requireNoLockAfterRemovalInWait(t, stopWith)
}

// TestKillCreatesNoLockRemovedWhileItWaits checks that Kill, waiting on a held session lock, returns nil once a Clear
// running beside it removes the lock file and releases it, and leaves no lock file in the dir, as Stop does.
func TestKillCreatesNoLockRemovedWhileItWaits(t *testing.T) {
	t.Parallel()
	requireNoLockAfterRemovalInWait(t, killWith)
}

// requireNoLockAfterRemovalInWait runs op on a holder dir of this wire whose session lock the test holds, with no socket
// and no pids record, so op has no holder to ask or to signal and waits on the lock. Once op has armed its retry on the
// fake clock, the lock is held and op is inside its wait: the test then removes the lock file and releases the lock, as a
// Clear running beside op does, and fires the retry. op must return nil and leave no lock file in dir.
func requireNoLockAfterRemovalInWait(t *testing.T, op func(context.Context, string, Clock) error) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "session")
	if err := PrepareDir(dir); err != nil {
		t.Fatalf("PrepareDir(%s): %v", dir, err)
	}
	if err := writeWire(dir, WireVersion); err != nil {
		t.Fatalf("writeWire(%s): %v", dir, err)
	}
	path := filepath.Join(dir, LockName)
	lock, err := Lock(path)
	if err != nil {
		t.Fatalf("Lock(%s): %v", path, err)
	}
	clock := newFakeClock()
	result := make(chan error, 1)
	returned := make(chan struct{})
	go func() {
		result <- op(t.Context(), dir, clock)
		close(returned)
	}()
	if !clock.waitArmedOr(1, returned) {
		t.Fatalf("op returned %v before it waited on the held lock", <-result)
	}
	if err = os.Remove(path); err != nil {
		t.Fatalf("remove lock %s: %v", path, err)
	}
	if err = lock.Close(); err != nil {
		t.Fatalf("release lock %s: %v", path, err)
	}
	clock.Advance(clearLockRetry)
	if err = <-result; err != nil {
		t.Fatalf("op of a lock removed while it waited = %v, want nil", err)
	}
	if _, err = os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("lock %s: err %v, want it not to exist after op", path, err)
	}
}

func TestStopStopsRunningHolderAndKeepsDir(t *testing.T) {
	t.Parallel()

	cfg := newHolderConfig(t)
	run := startHolder(t.Context(), t, cfg)
	dialHolder(t, run, socketOf(t, cfg.Dir)).hello(WireVersion)
	pid := awaitChildPid(t, run, cfg.Child.Dir)

	if err := Stop(t.Context(), cfg.Dir); err != nil {
		t.Fatalf("Stop = %v, want nil", err)
	}
	if err := run.wait(t); err != nil {
		t.Fatalf("holder Run = %v, want nil", err)
	}
	requireChildGroupGone(t, pid)
	if got := readExitFile(t, cfg.Dir).Reason; got != ReasonStopped {
		t.Errorf("exit reason = %q, want %q", got, ReasonStopped)
	}
	if _, err := os.Stat(cfg.Dir); err != nil {
		t.Fatalf("Stat(dir) = %v, want the dir kept", err)
	}
}

func TestStopOnWedgedHolderKillsItAndItsChildWithinDeadline(t *testing.T) {
	t.Parallel()

	dir, pids := startWedged(t)
	writeRecord(t, dir, pids)

	ctxEnded, err := runWedged(t, dir, stopWith)
	if err != nil {
		t.Fatalf("Stop = %v, want nil", err)
	}
	if ctxEnded {
		t.Fatal("Stop returned after its context ended")
	}
	if procRunning(t, pids.Holder, pids.HolderStart) {
		t.Errorf("holder %d still runs after Stop", pids.Holder)
	}
	if procRunning(t, pids.Child, pids.ChildStart) {
		t.Errorf("child %d still runs after Stop", pids.Child)
	}
	awaitLockFree(t, dir)
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("Stat(dir) = %v, want the dir kept", err)
	}
}

func TestStopDoesNotSignalHolderWhoseRecordedStartDiffers(t *testing.T) {
	t.Parallel()

	dir, pids := startWedged(t)
	holderStart := pids.HolderStart
	pids.HolderStart += "1"
	writeRecord(t, dir, pids)
	ctx, cancel := context.WithTimeout(t.Context(), wedgedGiveUpTimeout)
	defer cancel()

	if err := Stop(ctx, dir); !errors.Is(err, ErrLocked) {
		t.Fatalf("Stop = %v, want an error matching ErrLocked", err)
	}
	if ctx.Err() == nil {
		t.Errorf("Stop returned before its context ended")
	}
	if !procRunning(t, pids.Holder, holderStart) {
		t.Errorf("holder %d was signaled though its recorded start %s does not match", pids.Holder, pids.HolderStart)
	}
	if !procRunning(t, pids.Child, pids.ChildStart) {
		t.Errorf("child %d was stopped though its holder was not", pids.Child)
	}
}

func TestClearStopsWedgedHolderThenRemovesDir(t *testing.T) {
	t.Parallel()

	dir, pids := startWedged(t)
	writeRecord(t, dir, pids)

	if _, err := runWedged(t, dir, clearWith); err != nil {
		t.Fatalf("Clear = %v, want nil", err)
	}
	requireDirGone(t, dir)
	if procRunning(t, pids.Holder, pids.HolderStart) {
		t.Errorf("holder %d still runs after Clear", pids.Holder)
	}
	if procRunning(t, pids.Child, pids.ChildStart) {
		t.Errorf("child %d still runs after Clear", pids.Child)
	}
}
