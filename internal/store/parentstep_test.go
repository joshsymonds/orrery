package store

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// startStepAt starts step id under session at at.
func startStepAt(t *testing.T, s *Store, id, session string, at time.Time) {
	t.Helper()
	add := StepAdd{ID: id, Agent: "implementer", Prompt: "do it", Caller: Caller{Session: session}}
	if err := s.ApplyEngine(context.Background(), []EngineOp{add}, at); err != nil {
		t.Fatalf("ApplyEngine add step %s: %v", id, err)
	}
}

// TestParentStepStorePendingSteps lists the work engine-1 waits on in start order: the running steps of engine-1, and the ended
// step whose end is owed to it, until the end is marked. It leaves out the marked end and the step of another caller.
// step-a starts after step-b, so the order is by start and not by id.
func TestParentStepStorePendingSteps(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openPendingStore(t)
	addPendingEngines(t, s, "engine-1", "engine-2")
	at := pendingAt()
	startStepAt(t, s, "step-a", "engine-1", at.Add(20*time.Second))
	startStepAt(t, s, "step-b", "engine-1", at.Add(10*time.Second))
	startStepAt(t, s, "step-c", "engine-1", at.Add(5*time.Second))
	endPendingStep(t, s, "step-c", "C", at.Add(15*time.Second))
	startStepAt(t, s, "step-d", "engine-2", at.Add(10*time.Second))

	ids := openWorkIDs(t, s, "engine-1")
	if want := []string{"step-c", "step-b", "step-a"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("PendingSteps(engine-1) = %v, want %v with the ended step's end still owed", ids, want)
	}

	if err := s.MarkCallerEvent(ctx, stepEventPrefix+"step-c", "engine-1", at.Add(16*time.Second)); err != nil {
		t.Fatalf("MarkCallerEvent of the end of step-c: %v", err)
	}
	if ids = openWorkIDs(t, s, "engine-1"); !reflect.DeepEqual(ids, []string{"step-b", "step-a"}) {
		t.Fatalf("PendingSteps(engine-1) after the mark = %v, want [step-b step-a]", ids)
	}
}

// openWorkIDs returns the work ids PendingSteps lists for session, in the order it lists them, failing the test on an error.
func openWorkIDs(t *testing.T, s *Store, session string) []string {
	t.Helper()
	open, err := s.PendingSteps(context.Background(), session)
	if err != nil {
		t.Fatalf("PendingSteps(%s): %v", session, err)
	}
	ids := make([]string, 0, len(open))
	for _, work := range open {
		ids = append(ids, work.ID)
	}
	return ids
}
