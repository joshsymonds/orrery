package enginehost

import (
	"slices"
	"strings"
	"testing"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestHolderEndMessageEndedReadsNoSpool re-adopts a session on b over its follow, then ends the holder while the follow is
// attached. The follow pushes every line the holder spooled before it settles with the holder's end, so the session is settled
// from the lines its pump recorded: its row is done, its reply block is stored once, the session is not live, and no gone Work
// is queued for it, since the controller reads no spool over the holder link. The drain's clear of the holder directory is the
// signal that the settle has run.
func TestHolderEndMessageEndedReadsNoSpool(t *testing.T) {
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
	first.Close()

	second := rig.manager(t)
	if err := second.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of the new controller: %v", err)
	}
	if !slices.Contains(second.Live(), id) {
		t.Fatalf("session %s is not live after Reconcile: live %v", id, second.Live())
	}

	cleared := rig.fleet.Deliveries(t, "b", "clear")
	if err := rig.fleet.Holders["b"].Stop(t.Context(), id); err != nil {
		t.Fatalf("Stop of the session on b: %v", err)
	}
	rig.fleet.AwaitDeliveries(t, "b", "clear", cleared+1)
	rig.fleet.AwaitResult(t, "b", rig.fleet.LastDelivered(t, "b", "clear").GetId())

	requireDirGone(t, holderDir(t, rig.fleet.StateDirs["b"], id))
	requireEngineRows(t, rig.s, map[string]restartRow{id: {state: "done"}})
	requireBlocks(t, rig.path, id, "fake reply 1")
	if slices.Contains(second.Live(), id) {
		t.Fatalf("session %s is live after its holder ended: live %v", id, second.Live())
	}
	if gone := rig.fleet.Queued(t, "b", fleetv1.WorkKind_WORK_KIND_GONE); len(gone) != 0 {
		t.Fatalf("%d gone Works are queued for the ended session on b, want none: "+
			"the controller reads no spool over a holder link", len(gone))
	}
	if stop := rig.fleet.Queued(t, "b", fleetv1.WorkKind_WORK_KIND_STOP_ORPHAN); len(stop) != 0 {
		t.Fatalf("%d stop_orphan Works are queued for the ended session on b, want none", len(stop))
	}
}

// TestHolderEndMessageGoneReadoptLost settles the adoption of a session whose host b reports no holder. b's holder directory is
// cleared, so the follow of the session settles GONE, and the adoption carries that word as holder.ErrGone (see readoptHolder).
// The session is recorded lost, with a reason that says its host reported no holder, and not settled done: nothing is read
// over the holder link to tell an ended holder from a gone one.
func TestHolderEndMessageGoneReadoptLost(t *testing.T) {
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
	row, err := rig.s.EngineSession(t.Context(), id)
	if err != nil {
		t.Fatalf("read session %s: %v", id, err)
	}
	if !second.drainOrLose(t.Context(), row, holder.ErrGone) {
		t.Fatalf("adoption of session %s with its holder gone settled nothing, want the row recorded lost", id)
	}
	row, err = rig.s.EngineSession(t.Context(), id)
	if err != nil {
		t.Fatalf("read session %s: %v", id, err)
	}
	if row.State != stateLost {
		t.Fatalf("state of session %s = %q, want %q", id, row.State, stateLost)
	}
	if !strings.Contains(row.Reason, "reported no holder") {
		t.Fatalf("reason of lost session %s = %q, want it to say its host reported no holder", id, row.Reason)
	}
}
