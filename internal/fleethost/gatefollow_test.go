package fleethost_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleettest"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// launchFleetGate launches session as a gate on the fleet's host b, under the host's state directory. The child runs gateScript
// in the host's root, which the host's node admits, and the session is cleared when the test ends. It returns the child's Held
// and the session's directory.
func launchFleetGate(t *testing.T, fleet *fleettest.Fleet, session, fifo string) (hostexec.Held, string) {
	t.Helper()
	exec := fleet.Holders["b"].Exec()
	held, err := exec.Launch(t.Context(), hostexec.Launch{
		StateDir: fleet.StateDirs["b"],
		Session:  session,
		Path:     "/bin/sh",
		Args:     []string{"-c", gateScript},
		Dir:      fleet.Roots["b"],
		Env:      []string{"RELEASE=" + fifo},
		Limit:    gateLimit,
	})
	if err != nil {
		t.Fatalf("Launch %s: %v", session, err)
	}
	dir, err := exec.SessionDir(filepath.Join(fleet.StateDirs["b"], "holders"), session)
	if err != nil {
		t.Fatalf("SessionDir %s: %v", session, err)
	}
	t.Cleanup(func() {
		if clearErr := exec.Clear(context.WithoutCancel(t.Context()), dir); clearErr != nil {
			t.Errorf("clear %s: %v", dir, clearErr)
		}
	})
	return held, dir
}

// requireGateEnded fails t unless held's Wait returns the status 3 that gateScript exits with, and its Exit reports the exit
// record the child left: exit 3, with the stdout tail done.
func requireGateEnded(t *testing.T, held hostexec.Held) {
	t.Helper()
	if err := held.Wait(); err == nil || err.Error() != "exit status 3" {
		t.Fatalf("Wait = %v, want exit status 3", err)
	}
	exit, found := held.Exit()
	if !found || exit.Code != 3 || exit.Stdout != "done\n" {
		t.Fatalf("Exit = %+v, %v, want the child's exit 3 with done", exit, found)
	}
}

// TestHolderEndMessageGateFollow checks that a gate's end comes through its follow: the held child's Wait returns once the
// follow has carried the exit record, which holds the child's exit code and stdout tail, and no gate_attach Work is queued.
func TestHolderEndMessageGateFollow(t *testing.T) {
	t.Parallel()
	fleet := fleettest.Start(t, "b")
	fifo := makeFIFO(t)
	held, dir := launchFleetGate(t, fleet, "gate-follow", fifo)
	fleet.AwaitDeliveries(t, "b", "follow", 1)
	release(t, fifo)
	requireGateEnded(t, held)
	requireExit(t, fleet.Holders["b"].Exec(), dir)
	if queued := fleet.Queued(t, "b", fleetv1.WorkKind_WORK_KIND_GATE_ATTACH); len(queued) != 0 {
		t.Fatalf("the gate's end queued %d gate_attach Works: the end travels by the gate's follow", len(queued))
	}
}

// TestHolderEndMessageGateEnded checks that a follow of a gate whose holder has already ended settles at once with the record the
// holder left: the gate ends with its child, and a later follow of the same gate returns that record without any release.
func TestHolderEndMessageGateEnded(t *testing.T) {
	t.Parallel()
	fleet := fleettest.Start(t, "b")
	fifo := makeFIFO(t)
	held, dir := launchFleetGate(t, fleet, "gate-ended", fifo)
	release(t, fifo)
	requireGateEnded(t, held)
	again, err := fleet.Holders["b"].Exec().Reattach(t.Context(), dir, "")
	if err != nil {
		t.Fatalf("Reattach of an ended gate: %v", err)
	}
	fleet.AwaitDeliveries(t, "b", "follow", 2)
	requireGateEnded(t, again)
}

// TestHolderEndMessageGateGone checks that a follow of a gate the host does not have settles GONE, which the held's Wait returns
// as an error matching hostexec.ErrGone.
func TestHolderEndMessageGateGone(t *testing.T) {
	t.Parallel()
	fleet := fleettest.Start(t, "b")
	dir := filepath.Join(fleet.StateDirs["b"], "holders", "nobody")
	held, err := fleet.Holders["b"].Exec().Reattach(t.Context(), dir, "")
	if err != nil {
		t.Fatalf("Reattach: %v", err)
	}
	requireErrIs(t, held.Wait(), hostexec.ErrGone)
	fleet.AwaitDeliveries(t, "b", "follow", 1)
}

// TestHolderEndMessageGateNodeRestart checks that a gate's end is recorded across a restart of its host's node: the gate runs on
// while the agent is stopped and started again, and the follow the restarted agent takes up again still carries the end.
func TestHolderEndMessageGateNodeRestart(t *testing.T) {
	t.Parallel()
	fleet := fleettest.Start(t, "b")
	fifo := makeFIFO(t)
	held, _ := launchFleetGate(t, fleet, "gate-restart", fifo)
	fleet.AwaitDeliveries(t, "b", "follow", 1)
	fleet.StopAgent(t, "b")
	fleet.RestartAgent(t, "b")
	fleet.AwaitDeliveries(t, "b", "follow", 2)
	release(t, fifo)
	requireGateEnded(t, held)
}
