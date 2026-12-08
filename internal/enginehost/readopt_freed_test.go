package enginehost

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"slices"
	"syscall"
	"testing"

	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// freedStepReason is the reason a step is ended with when its holder ended while its re-attach waited, as the step's loop ends
// engine_restarted with it.
const freedStepReason = "its holder ended while its re-attach waited"

// freedEngineReason is the reason an engine row is recorded lost with when its holder ended with no exit record on b.
const freedEngineReason = "its holder ended with no exit record on b"

// endingDeliveries returns how many Works of each kind in withheldKinds have been handed to b, by kind.
func endingDeliveries(t *testing.T, rig unreachableRig) map[string]int {
	t.Helper()
	counts := make(map[string]int, len(withheldKinds()))
	for _, kind := range withheldKinds() {
		counts[kind] = rig.fleet.Deliveries(t, "b", kind)
	}
	return counts
}

// endHolder ends the holder pid on b with a kill, which releases its session lock. It sends nothing to the holder through the
// controller, and it moves no clock.
func endHolder(t *testing.T, pid int) {
	t.Helper()
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatalf("kill the holder %d: %v", pid, err)
	}
}

// awaitFreedSettle waits until the engine row of id has left working and the holder directory of id on b is gone, which is how the
// settle of a holder that ended is seen. No clock moves, so the wait is only for the work that settles the session.
func awaitFreedSettle(t *testing.T, rig unreachableRig, id string) store.EngineRow {
	t.Helper()
	waittest.Until(t, nil, "the settle of session "+id+" on b", func() bool {
		row := engineRowsOf(t, rig.s, id)[id]
		_, err := os.Lstat(holderDir(t, rig.fleet.StateDirs["b"], id))
		return row.State != "working" && errors.Is(err, fs.ErrNotExist)
	})
	return engineRowsOf(t, rig.s, id)[id]
}

// requireFreedEngine checks the settle of the engine session id whose holder ended with no exit record: its row is recorded lost with
// freedEngineReason, its holder directory is gone, it is not live on m, and no stop, kill or clear was handed to b, as endings, which
// was read before the holder ended, still shows.
func requireFreedEngine(t *testing.T, rig unreachableRig, m *Manager, id string, endings map[string]int) {
	t.Helper()
	row := awaitFreedSettle(t, rig, id)
	if row.State != stateLost || row.Reason != freedEngineReason {
		t.Fatalf("row of session %s = state %q reason %q, want lost with %q",
			id, row.State, row.Reason, freedEngineReason)
	}
	if slices.Contains(m.Live(), id) {
		t.Fatalf("session %s is live once its holder ended", id)
	}
	if got := endingDeliveries(t, rig); !maps.Equal(endings, got) {
		t.Fatalf("stop, kill or clear handed to b = %v, want the %v read before the holder ended", got, endings)
	}
}

// checkFreedEngineWaiting checks an engine session whose lock frees while its re-attach waits. The holder is ended while it waits, and
// the session settles as a holder whose lock is already free settles, and a Say afterwards resumes it.
func checkFreedEngineWaiting(t *testing.T) {
	t.Helper()
	rig := newUnreachableRig(t)
	id, dir := stallSession(t, rig, rig.manager(t, nil))
	pid := withholdOnRestart(t, rig, id)
	second := rig.manager(t, nil)
	reconcileUntilWait(t, rig, second)
	requireWaiting(t, second, id, false)

	endings := endingDeliveries(t, rig)
	endHolder(t, pid)
	requireFreedEngine(t, rig, second, id, endings)
	sayAgain(t, rig, second, absenceSession{id: id, dir: dir})
}

// checkFreedEngineAtReconcile checks an engine session whose holder's lock is already free when Reconcile runs. Reconcile settles it as
// a freed holder's lock settles while its re-attach waits (see checkFreedEngineWaiting), and a Say afterwards resumes it.
func checkFreedEngineAtReconcile(t *testing.T) {
	t.Helper()
	rig := newUnreachableRig(t)
	id, dir := stallSession(t, rig, rig.manager(t, nil))
	rig.fleet.AdvanceAttachClock(t, "b", holder.AttachTimeout)
	rig.fleet.StopAgent(t, "b")
	rig.fleet.WaitReach(t, "b", false)
	endings := endingDeliveries(t, rig)
	endHolder(t, holderPids(t, holderDir(t, rig.fleet.StateDirs["b"], id)).Holder)
	rig.fleet.RestartAgent(t, "b")
	second := rig.manager(t, nil)
	if err := second.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of the session whose holder ended: %v", err)
	}
	requireFreedEngine(t, rig, second, id, endings)
	sayAgain(t, rig, second, absenceSession{id: id, dir: dir})
}

// checkFreedStepWaiting checks a step whose lock frees while its re-attach waits. The holder is ended while it waits, and the step's
// observer is told once, with freedStepReason, which ends the step's loop engine_restarted, and the step's holder directory is gone.
func checkFreedStepWaiting(t *testing.T) {
	t.Helper()
	rig := newUnreachableRig(t)
	stallStep(t, rig, rig.manager(t, nil))
	pid := withholdOnRestart(t, rig, stepA)
	second := rig.manager(t, nil)
	obs := &stepObserver{}
	second.ExpectStep(stepA, obs)
	reconcileUntilWait(t, rig, second)
	requireWaiting(t, second, stepA, true)

	endings := endingDeliveries(t, rig)
	endHolder(t, pid)
	waittest.Until(t, nil, "the step's exit once its holder ended", func() bool {
		_, err := os.Lstat(holderDir(t, rig.fleet.StateDirs["b"], stepA))
		return len(obs.exited()) > 0 && !second.StepLive(stepA) && errors.Is(err, fs.ErrNotExist)
	})
	if got := obs.exited(); !slices.Equal(got, []string{freedStepReason}) {
		t.Fatalf("exits handed to the step's observer = %q, want [%q]", got, freedStepReason)
	}
	// The settle of a listed step clears its holder's directory once, before its observer is told, as the holder's settle does. No
	// stop or kill is handed to b, and no other clear is.
	got := endingDeliveries(t, rig)
	if got["stop"] != endings["stop"] || got["kill"] != endings["kill"] || got["clear"] != endings["clear"]+1 {
		t.Fatalf("stop, kill or clear handed to b = %v, want the %v read before the holder ended, "+
			"and one clear by the settle", got, endings)
	}
}

// TestReadoptClearsFreedHolder checks that a holder whose lock frees while its re-attach waits is settled at once, as a holder whose
// lock is already free at Reconcile is. Its engine session is recorded lost with its holder directory cleared, and a Say afterwards
// resumes it. Its step ends through its loop, engine_restarted, with the reason that its holder ended while its re-attach waited. No
// clock moves, and nothing stops, kills or clears a holder before the settle.
func TestReadoptClearsFreedHolder(t *testing.T) {
	t.Parallel()
	t.Run("engine session whose lock frees while its re-attach waits", func(t *testing.T) {
		t.Parallel()
		checkFreedEngineWaiting(t)
	})
	t.Run("engine session whose lock is free at Reconcile", func(t *testing.T) {
		t.Parallel()
		checkFreedEngineAtReconcile(t)
	})
	t.Run("step whose lock frees while its re-attach waits", func(t *testing.T) {
		t.Parallel()
		checkFreedStepWaiting(t)
	})
}

// TestReadoptClearsFreedHolderStepLoopEndsRestarted checks that the loop of a step whose holder ended while its re-attach waited ends
// the step engine_restarted with that reason, and not failed as a step whose process exits on its own ends. The step's observer is
// its real loop, told by the manager as a re-adoption that ended it tells it.
func TestReadoptClearsFreedHolderStepLoopEndsRestarted(t *testing.T) {
	t.Parallel()
	f := newStepLoopFixture(t, nil)
	_, done := f.start(t)
	m := newReconcileManager(t, f.store, f.writer, nil)
	m.ExpectStep(stepLoopID, f.run)

	m.exitObserver(stepLoopID, freedStepReason, true)
	waitRunEnd(t, done)

	row := f.row(t)
	if row.End != stepRestartedEnd || row.Reason != freedStepReason {
		t.Fatalf("end = %q reason %q, want %q with %q", row.End, row.Reason, stepRestartedEnd, freedStepReason)
	}
}
