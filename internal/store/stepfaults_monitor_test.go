package store

import (
	"context"
	"testing"
	"time"
)

// wakeCaller is the engine session the monitor-down wake tests' steps are started by.
const wakeCaller = "engine-wake"

// stepWakeCount returns the rows of step_caller_wakes.
func stepWakeCount(t *testing.T, s *Store) int {
	t.Helper()
	var n int
	query := `SELECT COUNT(*) FROM step_caller_wakes`
	if err := s.db.QueryRowContext(context.Background(), query).Scan(&n); err != nil {
		t.Fatalf("count step caller wakes: %v", err)
	}
	return n
}

// monitorDownWatch stores an overtime trip's failed monitor call on step at at, which wakes under id with cause, as the
// step's watch does.
func monitorDownWatch(t *testing.T, s *Store, step, id, cause string, at time.Time) {
	t.Helper()
	watch := StepWatch{
		ID: step, Verdict: StepVerdict{Kind: "monitor", Trip: "overtime", Error: "monitor call: claude run failed"},
		WakeID: id, Wake: cause,
	}
	if err := s.ApplyEngine(context.Background(), []EngineOp{watch}, at); err != nil {
		t.Fatalf("ApplyEngine watch of step %s: %v", step, err)
	}
}

// TestStepFaultsReachTheCallerMonitorDownStoresEachWakeOnce stores the wakes of an epic-less step whose caller is an
// engine session. A repeat of a wake id adds nothing, and keeps the cause first stored, and a later wake id adds a
// second. CallerWakes lists both in the order they were stored, until a mark holds one of them under the caller.
func TestStepFaultsReachTheCallerMonitorDownStoresEachWakeOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	t0 := engineNowAt()
	add := stepAddOf("s1")
	add.Caller = EpicCaller{Session: wakeCaller}
	if err := s.ApplyEngine(ctx, []EngineOp{
		EngineAdd{ID: wakeCaller, Dir: "/work/caller", State: "working"}, add,
	}, t0); err != nil {
		t.Fatalf("ApplyEngine add caller and step: %v", err)
	}

	first, second := "monitor-down:s1:240", "monitor-down:s1:930"
	monitorDownWatch(t, s, "s1", first, "first cause", t0.Add(time.Minute))
	monitorDownWatch(t, s, "s1", first, "retry cause", t0.Add(2*time.Minute))
	if n := stepWakeCount(t, s); n != 1 {
		t.Fatalf("wakes after a repeat of one id = %d, want 1", n)
	}
	monitorDownWatch(t, s, "s1", second, "later cause", t0.Add(3*time.Minute))

	wakes, err := s.CallerWakes(ctx)
	if err != nil {
		t.Fatalf("CallerWakes: %v", err)
	}
	if len(wakes) != 2 {
		t.Fatalf("CallerWakes = %+v, want two wakes", wakes)
	}
	for i, want := range []struct{ event, cause string }{{first, "first cause"}, {second, "later cause"}} {
		if wakes[i].Event != want.event || wakes[i].Cause != want.cause {
			t.Errorf("wake %d = %q %q, want %q %q", i, wakes[i].Event, wakes[i].Cause, want.event, want.cause)
		}
		if wakes[i].Step.ID != "s1" || wakes[i].Caller.ID != wakeCaller {
			t.Errorf("wake %d names step %q and caller %q, want s1 and %s", i, wakes[i].Step.ID,
				wakes[i].Caller.ID, wakeCaller)
		}
	}

	if err = s.MarkCallerEvent(ctx, first, wakeCaller, t0.Add(4*time.Minute)); err != nil {
		t.Fatalf("MarkCallerEvent: %v", err)
	}
	wakes, err = s.CallerWakes(ctx)
	if err != nil {
		t.Fatalf("CallerWakes after a mark: %v", err)
	}
	if len(wakes) != 1 || wakes[0].Event != second {
		t.Fatalf("CallerWakes after marking %s = %+v, want only %s", first, wakes, second)
	}
}

// TestStepFaultsReachTheCallerMonitorDownStoresNothingWithoutCaller stores the wake of a step with neither an epic nor
// a caller. No wake row is stored, and CallerWakes lists none.
func TestStepFaultsReachTheCallerMonitorDownStoresNothingWithoutCaller(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	t0 := engineNowAt()
	if err := s.ApplyEngine(ctx, []EngineOp{stepAddOf("s2")}, t0); err != nil {
		t.Fatalf("ApplyEngine add step: %v", err)
	}

	monitorDownWatch(t, s, "s2", "monitor-down:s2:240", "a cause", t0.Add(time.Minute))
	if n := stepWakeCount(t, s); n != 0 {
		t.Fatalf("wakes stored for a step with no epic and no caller = %d, want 0", n)
	}
	wakes, err := s.CallerWakes(ctx)
	if err != nil {
		t.Fatalf("CallerWakes: %v", err)
	}
	if len(wakes) != 0 {
		t.Fatalf("CallerWakes = %+v, want none", wakes)
	}
}
