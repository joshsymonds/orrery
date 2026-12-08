package enginehost

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// TestAbsenceEndsNothingReconcileOffline restarts the controller of a session while its host b is offline. Reconcile adopts
// the session by its follow without waiting for b, and the row keeps its state: nothing is recorded as lost or interrupted.
// Once b is back, the session's output goes on from its consumed offset.
func TestAbsenceEndsNothingReconcileOffline(t *testing.T) {
	t.Parallel()
	rig := newReattachRig(t)
	first := rig.manager(t)
	dir := t.TempDir()
	id, err := first.Start(t.Context(), StartRequest{Dir: dir, Prompt: nodePrompt, Host: "b"})
	if err != nil {
		t.Fatalf("Start on b: %v", err)
	}
	rig.endOnB(t, id)
	waitHistory(t, engineOf(first), rig.path, id, "the first reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1")
	})
	pid := fakePID(t, dir)
	waitUntil(t, engineOf(first), "the first turn's end stored as the row's done state", func() bool {
		row, err := rig.s.EngineSession(t.Context(), id)
		return err == nil && row.State == "done"
	})
	first.Close()
	requireProcessRunning(t, pid)

	rig.fleet.StopAgent(t, "b")
	rig.fleet.WaitReach(t, "b", false)
	down := rig.manager(t)
	if err := down.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile while b is offline: %v", err)
	}
	// The host watch adopts the session in the background, so it is waited on by its own condition.
	waittest.Until(t, nil, "the session adopted while b is offline", func() bool {
		return slices.Contains(down.Live(), id)
	})
	requireProcessRunning(t, pid)
	requireEngineRows(t, rig.s, map[string]restartRow{id: {state: "done"}})

	// b is back, and the session's next turn is written to its holder through the follow the controller queued.
	rig.fleet.RestartAgent(t, "b")
	if err := down.Say(t.Context(), SayRequest{ID: id, Text: "again"}); err != nil {
		t.Fatalf("Say to the adopted session on b: %v", err)
	}
	waitHistory(t, engineOf(down), rig.path, id, "the second reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 2")
	})
	requireProcessRunning(t, pid)
	requireBlocks(t, rig.path, id, "fake reply 1", "fake reply 2")
	requireDoneAfterTurn(t, rig, id)
}

// TestAbsenceEndsNothingFollowRequeued adopts a session while its host b is away, then cancels its follow by dropping b's Take
// stream once b is back. The follow is queued again at its replay-from, and no session ends: the row keeps its state, and the
// next turn's output is stored once.
func TestAbsenceEndsNothingFollowRequeued(t *testing.T) {
	t.Parallel()
	rig := newReattachRig(t)
	first := rig.manager(t)
	dir := t.TempDir()
	id, err := first.Start(t.Context(), StartRequest{Dir: dir, Prompt: nodePrompt, Host: "b"})
	if err != nil {
		t.Fatalf("Start on b: %v", err)
	}
	rig.endOnB(t, id)
	waitHistory(t, engineOf(first), rig.path, id, "the first reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1")
	})
	pid := fakePID(t, dir)
	waitUntil(t, engineOf(first), "the first turn's end stored as the row's done state", func() bool {
		row, err := rig.s.EngineSession(t.Context(), id)
		return err == nil && row.State == "done"
	})
	first.Close()

	rig.fleet.StopAgent(t, "b")
	rig.fleet.WaitReach(t, "b", false)
	down := rig.manager(t)
	if err := down.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of the new controller while b is away: %v", err)
	}
	waittest.Until(t, nil, "the session adopted while b is away", func() bool {
		return slices.Contains(down.Live(), id)
	})

	// b is back, and its Take takes the adopted follow. Then the Take stream drops, which cancels that follow, so the
	// controller queues it again.
	rig.fleet.RestartAgent(t, "b")
	rig.fleet.WaitReach(t, "b", true)
	rig.fleet.AwaitFollowDeliveries(t, "b", id, 2)
	followed := rig.fleet.Deliveries(t, "b", "follow")
	rig.fleet.DropTake(t, "b")
	rig.fleet.AwaitDeliveries(t, "b", "follow", followed+1)
	requireProcessRunning(t, pid)
	if !slices.Contains(down.Live(), id) {
		t.Fatalf("session %s is not live after its follow was queued again: live %v", id, down.Live())
	}
	requireEngineRows(t, rig.s, map[string]restartRow{id: {state: "done"}})

	if err := down.Say(t.Context(), SayRequest{ID: id, Text: "again"}); err != nil {
		t.Fatalf("Say over the requeued follow to b: %v", err)
	}
	waitHistory(t, engineOf(down), rig.path, id, "the second reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 2")
	})
	requireProcessRunning(t, pid)
	requireBlocks(t, rig.path, id, "fake reply 1", "fake reply 2")
	requireDoneAfterTurn(t, rig, id)
}

// requireDoneAfterTurn waits until the row of id is done, once the turn that answers the last prompt has ended. The pump
// stores the turn's end after its block, so the row is read until it says done.
func requireDoneAfterTurn(t *testing.T, rig reattachRig, id string) {
	t.Helper()
	waittest.Until(t, nil, "the row of session "+id+" done after its turn", func() bool {
		row, err := rig.s.EngineSession(t.Context(), id)
		return err == nil && row.State == "done"
	})
}

// TestHolderEndMessageGoneLost ends a session's holder on b and clears its directory, so b reports no holder for the session.
// The controller's follow of the session settles GONE, and the session is recorded lost, with a reason that says its host
// reported no holder. It is not interrupted.
func TestHolderEndMessageGoneLost(t *testing.T) {
	t.Parallel()
	rig := newReattachRig(t)
	first := rig.manager(t)
	dir := t.TempDir()
	id, err := first.Start(t.Context(), StartRequest{Dir: dir, Prompt: nodePrompt, Host: "b"})
	if err != nil {
		t.Fatalf("Start on b: %v", err)
	}
	rig.endOnB(t, id)
	waitHistory(t, engineOf(first), rig.path, id, "the first reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1")
	})
	pid := fakePID(t, dir)
	waitUntil(t, engineOf(first), "the first turn's end stored as the row's done state", func() bool {
		row, err := rig.s.EngineSession(t.Context(), id)
		return err == nil && row.State == "done"
	})
	first.Close()
	requireProcessRunning(t, pid)

	holders := rig.fleet.Holders["b"]
	if err := holders.Stop(t.Context(), id); err != nil {
		t.Fatalf("Stop of the session on b: %v", err)
	}
	requireGone(t, pid)
	if err := holders.Clear(t.Context(), id); err != nil {
		t.Fatalf("Clear of the session on b: %v", err)
	}
	requireDirGone(t, holderDir(t, rig.fleet.StateDirs["b"], id))

	second := rig.manager(t)
	if err := second.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of the new controller: %v", err)
	}
	waittest.Until(t, nil, "the session recorded lost", func() bool {
		row, err := rig.s.EngineSession(t.Context(), id)
		return err == nil && row.State == stateLost
	})
	row, err := rig.s.EngineSession(t.Context(), id)
	if err != nil {
		t.Fatalf("read session %s: %v", id, err)
	}
	if !strings.Contains(row.Reason, "reported no holder") {
		t.Fatalf("reason of lost session %s = %q, want it to say its host reported no holder", id, row.Reason)
	}
	waittest.Until(t, nil, "the lost session no longer live", func() bool {
		return !slices.Contains(second.Live(), id)
	})
}

// TestHolderEndMessageUnattachableStops takes a session's holder on b out of reach of its attach: the holder keeps its lock,
// but its wire file names another version. The controller's follow of the session settles UNATTACHABLE without attaching, so the
// holder is stopped through b, as stopThenDrain stops an unattachable holder, and the session ends with no failure recorded.
func TestHolderEndMessageUnattachableStops(t *testing.T) {
	t.Parallel()
	rig := newReattachRig(t)
	first := rig.manager(t)
	dir := t.TempDir()
	id, err := first.Start(t.Context(), StartRequest{Dir: dir, Prompt: nodePrompt, Host: "b"})
	if err != nil {
		t.Fatalf("Start on b: %v", err)
	}
	rig.endOnB(t, id)
	waitHistory(t, engineOf(first), rig.path, id, "the first reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1")
	})
	waitUntil(t, engineOf(first), "the first turn's end stored as the row's done state", func() bool {
		row, err := rig.s.EngineSession(t.Context(), id)
		return err == nil && row.State == "done"
	})
	dirB := holderDir(t, rig.fleet.StateDirs["b"], id)
	pids := holderPids(t, dirB)
	first.Close()

	// b's agent restarts, so no tender of it stays attached to the holder. The holder then keeps its lock, and its wire file
	// names another version, so an attach to it is refused without a retry. A holder that holds its lock and does not answer
	// is attached again, so another wire is what settles the attach UNATTACHABLE.
	rig.fleet.StopAgent(t, "b")
	rig.fleet.WaitReach(t, "b", false)
	wire := filepath.Join(dirB, holder.WireName)
	if err := os.WriteFile(wire, []byte("1"), 0o600); err != nil {
		t.Fatalf("name another wire version for the holder of %s: %v", id, err)
	}
	rig.fleet.RestartAgent(t, "b")
	rig.fleet.WaitReach(t, "b", true)

	second := rig.manager(t)
	if err := second.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of the new controller: %v", err)
	}
	waitHolderEnded(t, pids)
	waittest.Until(t, nil, "the session no longer live", func() bool {
		return !slices.Contains(second.Live(), id)
	})
	requireEngineRows(t, rig.s, map[string]restartRow{id: {state: "done"}})
}
