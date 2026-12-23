package enginehost

import (
	"strconv"
	"testing"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// TestAbsenceEndsNothingStopAway stops a session on b while b is away. The stop ends the session's row at once, as a stop of a
// reachable session ends it, and the stop Work stays stored in b's inbox. When b returns, its node takes the stop, and the
// holder's child ends.
func TestAbsenceEndsNothingStopAway(t *testing.T) {
	t.Parallel()
	rig := newUnreachableRig(t)
	m := rig.manager(t, nil)
	dir := t.TempDir()
	id := startReplied(t, rig, m, StartRequest{Dir: dir, Prompt: nodePrompt, Host: "b"})
	pid := fakePID(t, dir)

	rig.fleet.StopAgent(t, "b")
	rig.fleet.WaitReach(t, "b", false)

	if err := m.Stop(t.Context(), id); err != nil {
		t.Fatalf("Stop of the session on b while b is away: %v", err)
	}
	row, err := rig.s.EngineSession(t.Context(), id)
	if err != nil {
		t.Fatalf("engine row %s: %v", id, err)
	}
	if row.State != stateStopped {
		t.Fatalf("state of session %s after its stop = %q, want %q", id, row.State, stateStopped)
	}
	stops := rig.fleet.Queued(t, "b", fleetv1.WorkKind_WORK_KIND_STOP)
	if len(stops) != 1 || !stops[0].Settled.IsZero() {
		t.Fatalf("stop work of b = %+v, want one unsettled stop stored while b is away", stops)
	}
	// b cannot answer a clear, so the stop does not queue one to wait for: the holder's directory is left for Reconcile.
	if clears := rig.fleet.Queued(t, "b", fleetv1.WorkKind_WORK_KIND_CLEAR); len(clears) != 0 {
		t.Fatalf("clear work of b = %+v, want none queued while b is away", clears)
	}

	rig.fleet.RestartAgent(t, "b")
	rig.fleet.AwaitDeliveries(t, "b", "stop", 1)
	rig.fleet.AwaitResult(t, "b", strconv.FormatInt(stops[0].ID, 10))
	gateWaitGone(t, pid)
}

// TestAbsenceStopStaysStoredAcrossRestart stops a session on b while b is away, then starts the controller again as orreryd
// does, which cancels the orphaned items of each inbox. The stop is still stored and unsettled, so it reaches b when b returns.
func TestAbsenceStopStaysStoredAcrossRestart(t *testing.T) {
	t.Parallel()
	rig := newUnreachableRig(t)
	m := rig.manager(t, nil)
	dir := t.TempDir()
	id := startReplied(t, rig, m, StartRequest{Dir: dir, Prompt: nodePrompt, Host: "b"})
	pid := fakePID(t, dir)

	rig.fleet.StopAgent(t, "b")
	rig.fleet.WaitReach(t, "b", false)
	if err := m.Stop(t.Context(), id); err != nil {
		t.Fatalf("Stop of the session on b while b is away: %v", err)
	}
	if err := rig.fleet.Keeper.CancelOrphans(t.Context()); err != nil {
		t.Fatalf("CancelOrphans, as a restarted controller runs it: %v", err)
	}
	stops := rig.fleet.Queued(t, "b", fleetv1.WorkKind_WORK_KIND_STOP)
	if len(stops) != 1 || !stops[0].Settled.IsZero() {
		t.Fatalf("stop work of b after a restart = %+v, want one unsettled stop still stored", stops)
	}

	rig.fleet.RestartAgent(t, "b")
	rig.fleet.AwaitDeliveries(t, "b", "stop", 1)
	rig.fleet.AwaitResult(t, "b", strconv.FormatInt(stops[0].ID, 10))
	gateWaitGone(t, pid)
}

// gateWaitGone blocks until every pid in pids has exited. Each wait is the kernel's signal of the exit (see
// gateWaitPidExit), not a poll.
func gateWaitGone(t *testing.T, pids ...int) {
	t.Helper()
	for _, pid := range pids {
		if err := gateWaitPidExit(pid); err != nil {
			t.Fatalf("wait for process %d to exit: %v", pid, err)
		}
	}
}
