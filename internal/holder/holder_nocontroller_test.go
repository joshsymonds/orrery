package holder

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"
)

// newWatchedConfig returns a holder config whose timers run on fake clocks the test advances: the holder's own, which
// times only the check of its directory, and the child's, which times its stop's grace.
func newWatchedConfig(t *testing.T) (Config, *fakeClock, *fakeClock) {
	t.Helper()
	cfg := newHolderConfig(t)
	clock, childClock := newFakeClock(), newFakeClock()
	cfg.Clock = clock
	cfg.Child.Clock = childClock
	return cfg, clock, childClock
}

// passDirCheck advances clock, the holder's own, by d once the holder's next check of its directory is armed, and
// returns once the holder has armed the check after it, which it does when it found its directory its own. It fails
// when the holder returns first, as it does once a check has stopped its child.
func passDirCheck(t *testing.T, clock *fakeClock, run *running, d time.Duration) {
	t.Helper()
	if !clock.waitArmedOr(1, run.done) {
		t.Fatalf("holder returned %v before it armed the check of its directory", run.err)
	}
	clock.Advance(d)
	if !clock.waitArmedOr(1, run.done) {
		t.Fatalf("holder returned %v at a check of its directory, want it to keep its child", run.err)
	}
}

// passChildGrace advances childClock, the child's, past the grace of the stop the holder has begun, once that grace is
// armed. The fake claude ignores QUIT, so the stop's SIGTERM follows the QUIT once the grace has passed and ends it. It
// fails when the holder returns first.
func passChildGrace(t *testing.T, childClock *fakeClock, run *running) {
	t.Helper()
	if !childClock.waitArmedOr(1, run.done) {
		t.Fatalf("holder returned %v before its child's grace", run.err)
	}
	childClock.Advance(DefaultGrace)
}

// removeDir removes the holder directory dir, with everything in it, while its holder runs.
func removeDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.RemoveAll(dir); err != nil {
		t.Fatalf("remove the holder directory %s: %v", dir, err)
	}
}

// requireRunning fails when Run has returned.
func requireRunning(t *testing.T, run *running) {
	t.Helper()
	select {
	case <-run.done:
		t.Fatalf("holder returned %v, want it running", run.err)
	default:
	}
}

// TestHolderKeepsItsChildWithNoControllerAttached: a holder keeps its child running while no controller is attached,
// at its start, past a connection that only says hello, and after its controller detaches, however far its clock runs,
// while its directory is its own: a controller that is gone may be an orreryd that an upgrade or an OOM is restarting,
// whose next start re-adopts the holder. Each check of the directory finds it and arms the next, and the child still
// answers a prompt a year on. A stop still ends the child, with reason stopped. The holder used to stop its child once
// no controller had been attached for ten minutes.
func TestHolderKeepsItsChildWithNoControllerAttached(t *testing.T) {
	t.Parallel()

	cfg, clock, _ := newWatchedConfig(t)
	run := startHolder(t.Context(), t, cfg)
	pid := awaitChildPid(t, run, cfg.Child.Dir)
	sock := socketOf(t, cfg.Dir)
	// A connection that only says hello is not a controller.
	dialHolder(t, run, sock).hello(WireVersion)
	controller := dialHolder(t, run, sock)
	controller.hello(WireVersion)
	controller.attachAt(0)
	controller.detach()

	for range 3 {
		passDirCheck(t, clock, run, 365*24*time.Hour)
	}
	requireChildGroupAlive(t, pid)

	// A child the holder had stopped could not answer, so the answer shows it was never stopped.
	next := dialHolder(t, run, sock)
	next.hello(WireVersion)
	next.attachAt(0)
	next.sendWrite("p1", userLine("hello"))
	var seen streamSeen
	next.readUntil(&seen, func() bool { return seen.answered("p1", false) && seen.turns() >= 1 })

	stopper := dialHolder(t, run, sock)
	stopper.hello(WireVersion)
	stopper.send(Frame{Type: TypeStop})
	// The stopped frame comes once the child has ended, which the stop's QUIT does at once: the fake claude ends on QUIT
	// with status 0, so no grace is passed and the exit shows no signal.
	if got := stopper.read(); got.Type != TypeStopped {
		t.Fatalf("answer to stop = %+v, want a stopped frame", got)
	}
	exit := readExitFile(t, cfg.Dir)
	if err := run.wait(t); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if exit.Reason != ReasonStopped || exit.Code != 0 || exit.Signal != "" {
		t.Errorf("exit = %+v, want reason %q, code 0 and no signal", exit, ReasonStopped)
	}
	requireChildGroupGone(t, pid)
}

// TestHolderStopsItsChildOnceItsDirectoryIsRemoved: a holder with no controller whose directory is removed, as a test's
// state directory is at its end or an owner's when the owner deletes it, stops its child at its next check of the
// directory and returns. Nothing stops it before that check. It writes no exit file, which no controller could read,
// and recreates nothing where the directory was. Run returns the record, reason stopped, with the line that says why.
func TestHolderStopsItsChildOnceItsDirectoryIsRemoved(t *testing.T) {
	t.Parallel()

	cfg, clock, _ := newWatchedConfig(t)
	run := startHolder(t.Context(), t, cfg)
	pid := awaitChildPid(t, run, cfg.Child.Dir)
	dialHolder(t, run, socketOf(t, cfg.Dir)).hello(WireVersion)
	if !clock.waitArmedOr(1, run.done) {
		t.Fatalf("holder returned %v before it armed the check of its directory", run.err)
	}

	removeDir(t, cfg.Dir)
	clock.Advance(dirCheckEvery - time.Nanosecond)
	requireRunning(t, run)
	requireChildGroupAlive(t, pid)

	// The check that finds the directory gone stops the child. The fake claude ends on the stop's QUIT with status 0, so
	// the child's clock is not advanced: a grace would race the child's own end.
	clock.Advance(time.Nanosecond)
	if err := run.wait(t); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if run.exit.Reason != ReasonStopped || run.exit.Code != 0 || run.exit.Signal != "" {
		t.Errorf("exit = %+v, want reason %q, code 0 and no signal", run.exit, ReasonStopped)
	}
	if want := dirGoneLine(cfg.Dir); !strings.HasSuffix(run.exit.Stderr, want) {
		t.Errorf("exit stderr = %q, want it to end with %q", run.exit.Stderr, want)
	}
	requireChildGroupGone(t, pid)
	if _, err := os.Lstat(cfg.Dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the removed holder directory %s: err %v, want it still absent", cfg.Dir, err)
	}
}

// TestHolderWhoseDirectoryIsReplacedLeavesTheNewHolder: once a holder's directory is removed and a new holder serves a
// new directory at the same path, the first holder's check finds a lock file that is not its own, so it stops its child
// and returns. It writes no exit file there and leaves the socket path alone, since both are the new holder's, which
// still serves, and ends with its own exit file when it is stopped.
func TestHolderWhoseDirectoryIsReplacedLeavesTheNewHolder(t *testing.T) {
	t.Parallel()

	cfg, clock, _ := newWatchedConfig(t)
	run := startHolder(t.Context(), t, cfg)
	pid := awaitChildPid(t, run, cfg.Child.Dir)
	sock := socketOf(t, cfg.Dir)
	dialHolder(t, run, sock).hello(WireVersion)
	if !clock.waitArmedOr(1, run.done) {
		t.Fatalf("holder returned %v before it armed the check of its directory", run.err)
	}

	removeDir(t, cfg.Dir)
	next, _, nextChildClock := newWatchedConfig(t)
	next.Dir = cfg.Dir
	// The ordinary fake exits on QUIT. Only the replacement must wait
	// for the stop grace, even if it runs before escalation is armed.
	next.Child.Path = shPath(t)
	next.Child.Args = []string{"-c", `trap '' QUIT; exec "$0"`, fakeClaudePath(t)}
	nextRun := startHolder(t.Context(), t, next)
	nextPid := awaitChildPid(t, nextRun, next.Child.Dir)
	dialHolder(t, nextRun, sock).hello(WireVersion)

	// The first holder's check stops its child, which ends on the stop's QUIT with status 0, so no grace is passed.
	clock.Advance(dirCheckEvery)
	if err := run.wait(t); err != nil {
		t.Fatalf("first Run = %v, want nil", err)
	}
	if run.exit.Reason != ReasonStopped || run.exit.Code != 0 || run.exit.Signal != "" {
		t.Errorf("first exit = %+v, want reason %q, code 0 and no signal", run.exit, ReasonStopped)
	}
	requireChildGroupGone(t, pid)
	assertDirNames(t, cfg.Dir, PidsName, LockName, SocketName, segmentName(0), WireName)

	stopper := dialHolder(t, nextRun, sock)
	stopper.hello(WireVersion)
	stopper.send(Frame{Type: TypeStop})
	passChildGrace(t, nextChildClock, nextRun)
	if got := stopper.read(); got.Type != TypeStopped {
		t.Fatalf("the new holder's answer to stop = %+v, want a stopped frame", got)
	}
	if err := nextRun.wait(t); err != nil {
		t.Fatalf("second Run = %v, want nil", err)
	}
	exit := readExitFile(t, cfg.Dir)
	if exit.Signal != childSignalTerm {
		t.Errorf("replacement exited on %q, want %q after grace", exit.Signal, childSignalTerm)
	}
	if exit.Reason != ReasonStopped || strings.Contains(exit.Stderr, dirGoneLine(cfg.Dir)) {
		t.Errorf("exit file = %+v, want the new holder's stop, reason %q", exit, ReasonStopped)
	}
	requireChildGroupGone(t, nextPid)
}

// TestHolderWhoseDirectoryIsRemovedGivesItsChildTheGrace: the stop a removed directory brings is a controller's stop.
// A child that ignores QUIT and SIGTERM runs on until each grace has passed on the clock, then is killed, and a controller
// still attached reads the end in its exit frame, with the line that says why.
func TestHolderWhoseDirectoryIsRemovedGivesItsChildTheGrace(t *testing.T) {
	t.Parallel()

	cfg, clock, childClock := newWatchedConfig(t)
	cfg.Child.Grace = childTestGrace
	// The child ignores QUIT as well as SIGTERM, so each grace of the stop is the one the test advances past.
	cfg.Child.Path = shPath(t)
	cfg.Child.Args = []string{"-c", `trap '' QUIT; exec "$0"`, fakeClaudePath(t)}
	run := startHolder(t.Context(), t, cfg)
	// Cleanups run in reverse order, so this runs before startHolder waits for the holder. It ends a child that ignores
	// SIGTERM once each grace passes. A test that fails before the stop would otherwise wait out the graces forever.
	t.Cleanup(func() { passGraces(childClock, run.done) })
	pid := awaitChildPid(t, run, cfg.Child.Dir)
	conn := dialHolder(t, run, socketOf(t, cfg.Dir))
	conn.hello(WireVersion)
	conn.attachAt(0)
	conn.sendWrite("p1", userLine("TERMPROOF"))
	// The stalling line is the last the child writes, so once it is read whole the stream holds every spooled byte, and
	// none is left to read from the segments the removal takes.
	var seen streamSeen
	conn.readUntil(&seen, func() bool {
		return bytes.Contains(seen.out, []byte(childStallingOne)) && bytes.HasSuffix(seen.out, []byte("\n"))
	})
	if !clock.waitArmedOr(1, run.done) {
		t.Fatalf("holder returned %v before it armed the check of its directory", run.err)
	}

	removeDir(t, cfg.Dir)
	clock.Advance(dirCheckEvery)
	// The check stops the child, which arms the stop's first grace on the child's clock.
	if !childClock.waitArmedOr(1, run.done) {
		t.Fatalf("holder returned %v before its child's grace", run.err)
	}
	childClock.Advance(childTestGrace - time.Nanosecond)
	requireRunning(t, run)
	requireChildGroupAlive(t, pid)

	// SIGTERM follows once the first grace has passed, and the child ignores it, so the second grace is armed for SIGKILL.
	childClock.Advance(time.Nanosecond)
	if !childClock.waitArmedOr(1, run.done) {
		t.Fatalf("holder returned %v before its child's second grace", run.err)
	}
	childClock.Advance(childTestGrace - time.Nanosecond)
	requireRunning(t, run)
	requireChildGroupAlive(t, pid)

	childClock.Advance(time.Nanosecond)
	conn.readUntil(&seen, func() bool { return seen.exit != nil })
	if err := run.wait(t); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if seen.exit.Reason != ReasonStopped || seen.exit.Signal != childSignalKill {
		t.Errorf("exit frame = %+v, want reason %q by %s", seen.exit, ReasonStopped, childSignalKill)
	}
	if want := dirGoneLine(cfg.Dir); !strings.HasSuffix(seen.exit.Stderr, want) {
		t.Errorf("exit frame stderr = %q, want it to end with %q", seen.exit.Stderr, want)
	}
	requireChildGroupGone(t, pid)
}
