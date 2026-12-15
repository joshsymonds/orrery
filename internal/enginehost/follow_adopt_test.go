package enginehost

import (
	"os"
	"path/filepath"
	"slices"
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

// A send can overtake the host's adoption pass after a restart. A launch would
// ask the surviving holder to replay from zero, which it has already discarded.
func TestSayBeforeHostAdoptionAfterSpoolRotation(t *testing.T) {
	t.Parallel()
	rig := newReattachRig(t)
	first := rig.manager(t)
	dir := t.TempDir()
	for _, req := range []StartRequest{
		{ID: stepA, Host: "b", Dir: t.TempDir(), Prompt: nodePrompt},
		{ID: stepB, Host: "b", Dir: dir, Prompt: "ROTATESPOOL"},
	} {
		id, err := first.Start(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		rig.endOnB(t, id)
		requireDoneAfterTurn(t, rig, id)
	}
	pid := fakePID(t, dir)
	spool := holderDir(t, rig.fleet.StateDirs["b"], stepB)
	waittest.Until(t, nil, "holder discards the first segment", func() bool {
		_, err := os.Stat(filepath.Join(spool, "stdout-00000000000000000000"))
		return os.IsNotExist(err)
	})
	first.Close()
	rig.fleet.StopAgent(t, "b")
	rig.fleet.WaitReach(t, "b", false)

	second := rig.manager(t)
	// Hold the first row in ID order while the second receives a message.
	lock := second.lockSession(stepA)
	defer second.unlockSession(stepA, lock)
	if err := second.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	rig.fleet.RestartAgent(t, "b")
	rig.fleet.WaitReach(t, "b", true)
	before := rig.fleet.Deliveries(t, "b", "launch")
	req := SayRequest{ID: stepB, Text: "sent during recovery", PromptID: "same-prompt"}
	for range 2 {
		if err := second.Say(t.Context(), req); err != nil {
			t.Fatal(err)
		}
	}
	// Say can return as soon as its prompt is stored, before the pump starts.
	if ado := second.attachWaitOf(stepB); ado != nil {
		<-ado.left
	}
	if got := rig.fleet.Deliveries(t, "b", "launch"); got != before {
		t.Fatalf("launches increased from %d to %d during recovery", before, got)
	}
	waitHistory(t, engineOf(second), rig.path, stepB, "second turn", func(h store.EngineHistory) bool {
		return h.State == "done" && hasBlock(t, h, "fake reply 2")
	})
	requireProcessRunning(t, pid)
	requireBlocks(t, rig.path, stepB, "fake reply 1", "fake reply 2")
	if got := stdinLinesWith(t, dir, req.Text); got != 1 {
		t.Fatalf("original process received the message %d times, want once", got)
	}
}
