package enginehost

import (
	"slices"
	"testing"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// startOutcome is the answer of a Manager.Start that a test runs on its own goroutine.
type startOutcome struct {
	id  string
	err error
}

// callOutcome is the answer of a Keeper.CallHost that a test runs on its own goroutine.
type callOutcome struct {
	res *fleetv1.Result
	err error
}

// TestNodeAnswersOnceReplay20261201 replays the node restart of 2026-12-01 on a fake node. Two sessions run on b with
// their follows open. A launch of a third session is in flight on b, and a step's Work is answered there too: the
// controller refuses both Results, so the node records each Result before it sends it, and the Take drops with both
// still unstored. Restarting b keeps every session: none is recorded failed or interrupted, each follow is handed to
// the new Take and waits there, and each holder's exit reaches the controller once the holder ends. The node carries the
// launch out once and sends its recorded Result before it opens the new Take, so the controller hands the launch to b
// once and its holder starts once. The step's Result, recorded before the restart, reaches the controller after it.
func TestNodeAnswersOnceReplay20261201(t *testing.T) {
	t.Parallel()
	rig := newReattachRig(t)
	m := rig.manager(t)
	fleet := rig.fleet

	sessions, dirs := make([]string, 0, 2), make([]string, 0, 2)
	for range 2 {
		dir := t.TempDir()
		id, err := m.Start(t.Context(), StartRequest{Dir: dir, Prompt: nodePrompt, Host: "b"})
		if err != nil {
			t.Fatalf("Start on b: %v", err)
		}
		rig.endOnB(t, id)
		waitHistory(t, engineOf(m), rig.path, id, "the first reply block", func(h store.EngineHistory) bool {
			return hasBlock(t, h, "fake reply 1")
		})
		sessions = append(sessions, id)
		dirs = append(dirs, dir)
	}
	for _, id := range sessions {
		fleet.AwaitFollowDeliveries(t, "b", id, 1)
	}
	// The launches of the sessions above are final, so the launch in flight is the difference from their counts.
	launchesCarried, launchesHanded := fleet.CarryOuts(t, "b", "launch"), fleet.Deliveries(t, "b", "launch")

	fleet.HoldResults(t, "b")
	launchDir := t.TempDir()
	launched := make(chan startOutcome, 1)
	go func() {
		id, err := m.Start(t.Context(), StartRequest{Dir: launchDir, Prompt: nodePrompt, Host: "b"})
		launched <- startOutcome{id: id, err: err}
	}()
	stepped := make(chan callOutcome, 1)
	go func() {
		res, err := fleet.Keeper.CallHost(t.Context(), "b", &fleetv1.Work{Kind: &fleetv1.Work_Sessions{
			Sessions: &fleetv1.Sessions{},
		}})
		stepped <- callOutcome{res: res, err: err}
	}()
	// Both Results are refused once the node has recorded them, so the restart finds each one on its disk. The cursors of the
	// sessions' follows are answered too, so only the Results of the step and of the launch are waited for.
	fleet.AwaitRefusedKind(t, "b", "sessions", 1)
	fleet.AwaitRefusedKind(t, "b", "launch", 1)

	fleet.StopAgent(t, "b")
	fleet.ReleaseResults(t, "b")
	fleet.RestartAgent(t, "b")

	// The step's Result was refused before the restart, so it is stored only now, after the node sends it from its disk.
	step := <-stepped
	if step.err != nil {
		t.Fatalf("the step's Work on b: %v", step.err)
	}
	if !step.res.GetOk() {
		t.Fatalf("the step's Work answered %v, want ok", step.res)
	}
	listed := step.res.GetSessions().GetSessions()
	for _, id := range sessions {
		if !slices.Contains(listed, id) {
			t.Errorf("the step's Result lists %q, want the sessions %q", listed, sessions)
		}
	}
	if n := fleet.CarryOuts(t, "b", "sessions"); n != 1 {
		t.Errorf("the step's Work was carried out %d times, want once", n)
	}

	launch := <-launched
	if launch.err != nil {
		t.Fatalf("Start of the launch in flight on b: %v", launch.err)
	}
	rig.endOnB(t, launch.id)
	if n := fleet.CarryOuts(t, "b", "launch") - launchesCarried; n != 1 {
		t.Errorf("the launch in flight was carried out %d times on b, want once", n)
	}
	// The node sends the launch's recorded Result before it opens the new Take, so the controller never hands it again.
	if n := fleet.Deliveries(t, "b", "launch") - launchesHanded; n != 1 {
		t.Errorf("the launch in flight was handed to b %d times, want once", n)
	}
	// No holder has ended, so each follow of a session on b is handed to the new Take again, and the node waits on it.
	for _, id := range sessions {
		fleet.AwaitFollowDeliveries(t, "b", id, 2)
	}

	all := append(slices.Clone(sessions), launch.id)
	waitHistory(
		t, engineOf(m), rig.path, launch.id, "the launched session's first reply block",
		func(h store.EngineHistory) bool { return hasBlock(t, h, "fake reply 1") },
	)
	for _, id := range all {
		waitUntil(t, engineOf(m), "session "+id+" done", func() bool {
			row, err := rig.s.EngineSession(t.Context(), id)
			return err == nil && row.State == "done"
		})
		if !slices.Contains(m.Live(), id) {
			t.Fatalf("session %s is not live after the restart: live %v", id, m.Live())
		}
	}
	requireEngineRows(t, rig.s, map[string]restartRow{
		sessions[0]: {state: "done"},
		sessions[1]: {state: "done"},
		launch.id:   {state: "done"},
	})
	// No session was recorded failed or interrupted at any point of its history.
	for _, id := range all {
		for _, fields := range changedFields(t, historyOf(t, rig.path, id)) {
			if state := fields["state"]; state == "failed" || state == "interrupted" {
				t.Errorf("session %s recorded state %q, want none failed or interrupted", id, state)
			}
		}
	}
	for _, dir := range append(slices.Clone(dirs), launchDir) {
		requireProcessRunning(t, fakePID(t, dir))
	}

	// Each holder ends now, and its follow reports the exit, so the controller drops the session from its live set.
	for _, id := range all {
		if err := rig.fleet.Holders["b"].Stop(t.Context(), id); err != nil {
			t.Fatalf("Stop of session %s on b: %v", id, err)
		}
		waitUntil(t, engineOf(m), "session "+id+" to leave the live set once its holder ends", func() bool {
			return !slices.Contains(m.Live(), id)
		})
	}
}
