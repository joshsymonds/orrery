package store_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// callerStart is the second the caller event tests start at, and callerLater is a minute after it.
func callerStart() time.Time {
	return time.Unix(1700003000, 0)
}

func callerLater() time.Time {
	return time.Unix(callerStart().Unix()+60, 0)
}

// addCallerEngines adds one idle engine row for each id.
func addCallerEngines(t *testing.T, s *store.Store, ids ...string) {
	t.Helper()
	ops := make([]store.EngineOp, 0, len(ids))
	for _, id := range ids {
		ops = append(ops, store.EngineAdd{ID: id, Dir: "/work/engine", State: "idle"})
	}
	if err := s.ApplyEngine(context.Background(), ops, callerStart()); err != nil {
		t.Fatalf("ApplyEngine add %v: %v", ids, err)
	}
}

// startCallerStep starts the step id under the session caller, at callerStart.
func startCallerStep(t *testing.T, s *store.Store, id string, caller store.Caller) {
	t.Helper()
	add := store.StepAdd{ID: id, Agent: "implementer", Prompt: "do it", Caller: caller}
	if err := s.ApplyEngine(context.Background(), []store.EngineOp{add}, callerStart()); err != nil {
		t.Fatalf("ApplyEngine add step %s: %v", id, err)
	}
}

// endCallerStep ends the step id at at.
func endCallerStep(t *testing.T, s *store.Store, id string, at time.Time) {
	t.Helper()
	end := store.StepEnd{ID: id, End: "done", Status: "passed", Reason: "looks good"}
	if err := s.ApplyEngine(context.Background(), []store.EngineOp{end}, at); err != nil {
		t.Fatalf("ApplyEngine end step %s: %v", id, err)
	}
}

// owedWorkIDs returns the work ids of rows in order.
func owedWorkIDs(rows []store.OwedStepEnd) []string {
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.Step.ID)
	}
	return ids
}

func listOwedWork(t *testing.T, s *store.Store) []store.OwedStepEnd {
	t.Helper()
	rows, err := s.OwedStepEnds(context.Background())
	if err != nil {
		t.Fatalf("OwedStepEnds: %v", err)
	}
	return rows
}

func TestCallerEventStoreOwedWorkListsUnreadStepWithItsCaller(t *testing.T) {
	t.Parallel()
	s, _ := openCallerStore(t)
	addCallerEngines(t, s, "engine-1")
	caller := store.Caller{Session: "engine-1"}
	// step-a ends after step-b, so the listing orders by ended time before id.
	startCallerStep(t, s, "step-a", caller)
	startCallerStep(t, s, "step-b", caller)
	endCallerStep(t, s, "step-b", callerStart().Add(time.Second))
	endCallerStep(t, s, "step-a", callerLater())
	// A step with no caller and a step still running are not listed.
	startCallerStep(t, s, "step-none", store.Caller{})
	endCallerStep(t, s, "step-none", callerLater())
	startCallerStep(t, s, "step-running", caller)

	got := listOwedWork(t, s)
	if ids := owedWorkIDs(got); !reflect.DeepEqual(ids, []string{"step-b", "step-a"}) {
		t.Fatalf("OwedStepEnds = %v, want [step-b step-a]", ids)
	}
	wantCaller := store.CallerSession{ID: "engine-1", Kind: "engine", State: "idle"}
	for _, row := range got {
		if row.Caller != wantCaller {
			t.Errorf("caller of %s = %+v, want %+v", row.Step.ID, row.Caller, wantCaller)
		}
	}
}

func TestCallerEventStoreOwedWorkDropsReadAndMarkedSteps(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openCallerStore(t)
	addCallerEngines(t, s, "engine-1", "engine-2")
	caller := store.Caller{Session: "engine-1"}
	for _, id := range []string{"step-marked", "step-kept"} {
		startCallerStep(t, s, id, caller)
		endCallerStep(t, s, id, callerLater())
	}

	if err := s.MarkCallerEvent(ctx, "step:step-marked", "engine-1", callerLater()); err != nil {
		t.Fatalf("MarkCallerEvent: %v", err)
	}
	// A delivery to another session leaves the caller's own step listed.
	if err := s.MarkCallerEvent(ctx, "step:step-kept", "engine-2", callerLater()); err != nil {
		t.Fatalf("MarkCallerEvent to another session: %v", err)
	}

	if got := owedWorkIDs(listOwedWork(t, s)); !reflect.DeepEqual(got, []string{"step-kept"}) {
		t.Fatalf("OwedStepEnds = %v, want [step-kept]", got)
	}
}

func TestCallerEventStoreMarkCallerEventRepeatsWithoutError(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openCallerStore(t)
	const event, session = "step:step-1", "engine-1"

	if marked, err := s.CallerEventMarked(ctx, event, session); err != nil || marked {
		t.Fatalf("CallerEventMarked before any mark = %v, %v, want false", marked, err)
	}
	for i := range 2 {
		if err := s.MarkCallerEvent(ctx, event, session, callerStart()); err != nil {
			t.Fatalf("MarkCallerEvent %d: %v", i+1, err)
		}
	}
	if marked, err := s.CallerEventMarked(ctx, event, session); err != nil || !marked {
		t.Fatalf("CallerEventMarked after the marks = %v, %v, want true", marked, err)
	}
	if marked, err := s.CallerEventMarked(ctx, event, "engine-2"); err != nil || marked {
		t.Fatalf("CallerEventMarked for another session = %v, %v, want false", marked, err)
	}
}
