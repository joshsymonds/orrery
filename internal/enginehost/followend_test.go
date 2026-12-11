package enginehost

import (
	"slices"
	"testing"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestHolderEndMessageEndedReadsNoSpool re-adopts a session on b over its follow, then ends the holder while the follow is
// attached. The follow pushes every line the holder spooled before it settles with the holder's end, so the session is settled
// from the lines its pump recorded: its row is done, its reply block is stored once, and the session is not live. The drain's
// clear of the holder directory is the signal that the settle has run.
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
	if stop := rig.fleet.Queued(t, "b", fleetv1.WorkKind_WORK_KIND_STOP_ORPHAN); len(stop) != 0 {
		t.Fatalf("%d stop_orphan Works are queued for the ended session on b, want none", len(stop))
	}
}
