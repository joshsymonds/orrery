package holder

import (
	"testing"
	"time"
)

// TestHolderKeepsItsChildWithNoControllerAttached: a holder keeps its child running while no controller is attached,
// at its start, past a connection that only says hello, and after its controller detaches, however far its clock runs,
// and it arms no timer that could stop the child: a controller that is gone may be an orreryd that an upgrade or an
// OOM is restarting, whose next start re-adopts the holder. A stop still ends the child, with reason stopped. The
// holder used to stop its child once no controller had been attached for ten minutes.
func TestHolderKeepsItsChildWithNoControllerAttached(t *testing.T) {
	t.Parallel()

	cfg := newHolderConfig(t)
	clock := newFakeClock()
	cfg.Clock = clock
	run := startHolder(t.Context(), t, cfg)
	pid := awaitChildPid(t, run, cfg.Child.Dir)
	sock := socketOf(t, cfg.Dir)
	// A connection that only says hello is not a controller.
	dialHolder(t, run, sock).hello(WireVersion)
	controller := dialHolder(t, run, sock)
	controller.hello(WireVersion)
	controller.attachAt(0)
	controller.detach()

	clock.Advance(365 * 24 * time.Hour)
	if n := clock.armCount(); n != 0 {
		t.Errorf("the holder armed %d timers with no controller attached, want none", n)
	}
	requireChildGroupAlive(t, pid)

	stopper := dialHolder(t, run, sock)
	stopper.hello(WireVersion)
	stopper.send(Frame{Type: TypeStop})
	if got := stopper.read(); got.Type != TypeStopped {
		t.Fatalf("answer to stop = %+v, want a stopped frame", got)
	}
	exit := readExitFile(t, cfg.Dir)
	if err := run.wait(t); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if exit.Reason != ReasonStopped || exit.Signal != childSignalTerm {
		t.Errorf("exit = %+v, want reason %q by %s", exit, ReasonStopped, childSignalTerm)
	}
	requireChildGroupGone(t, pid)
}
