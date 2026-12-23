package store

import (
	"context"
	"testing"
	"time"
)

// pendingWorkOpen returns the work PendingSteps lists for session, failing the test on an error.
func pendingWorkOpen(t *testing.T, s *Store, session string) []PendingStep {
	t.Helper()
	open, err := s.PendingSteps(context.Background(), session)
	if err != nil {
		t.Fatalf("PendingSteps %s: %v", session, err)
	}
	return open
}

// pendingWorkWorks returns the works of rows, in order.
func pendingWorkWorks(rows []PendingStep) []string {
	works := make([]string, 0, len(rows))
	for _, row := range rows {
		works = append(works, row.ID)
	}
	return works
}

func TestRunningChildIsListedByPendingSteps(t *testing.T) {
	s, _ := openPendingStore(t)
	addPendingEngines(t, s, "eng-begin")

	startPendingStep(t, s, "work-begin", "eng-begin")

	open := pendingWorkOpen(t, s, "eng-begin")
	if len(open) != 1 {
		t.Fatalf("PendingSteps listed %d rows, want the begun row alone: %v", len(open), pendingWorkWorks(open))
	}
	row := open[0]
	if row.Caller != "eng-begin" || row.ID != "work-begin" || row.Event != "step:work-begin" {
		t.Errorf("PendingSteps row = %+v, want work-begin under eng-begin", row)
	}
	if !row.Started.Equal(pendingAt()) {
		t.Errorf("Started = %v, want %v", row.Started, pendingAt())
	}
	if !row.Ended.IsZero() {
		t.Errorf("Ended = %v for running work, want zero", row.Ended)
	}
}

func TestRepeatedStepEndKeepsFirstTimestamp(t *testing.T) {
	s, _ := openPendingStore(t)
	addPendingEngines(t, s, "eng-once")
	startPendingStep(t, s, "work-once", "eng-once")

	first := pendingAt().Add(30 * time.Second)
	endPendingStep(t, s, "work-once", "result", first)
	endPendingStep(t, s, "work-once", "result", first.Add(time.Minute))

	// The ended row is owed to its caller and unmarked, so PendingSteps lists it with the end it was given.
	open := pendingWorkOpen(t, s, "eng-once")
	if len(open) != 1 {
		t.Fatalf("PendingSteps listed %d rows, want the ended row alone: %v", len(open), pendingWorkWorks(open))
	}
	if !open[0].Ended.Equal(first) {
		t.Errorf("Ended = %v, want the first end %v: a later end must leave it", open[0].Ended, first)
	}
}

func TestPendingStepsDropsEndedRowOnceMarked(t *testing.T) {
	ctx := context.Background()
	s, _ := openPendingStore(t)
	addPendingEngines(t, s, "eng-marked")
	startPendingStep(t, s, "work-done", "eng-marked")
	startPendingStep(t, s, "work-running", "eng-marked")
	endPendingStep(t, s, "work-done", "result", pendingAt())
	if got := pendingWorkWorks(pendingWorkOpen(t, s, "eng-marked")); len(got) != 2 {
		t.Fatalf("PendingSteps before the mark = %v, want the ended row and the running row", got)
	}

	if err := s.MarkCallerEvent(ctx, "step:work-done", "eng-marked", pendingAt()); err != nil {
		t.Fatalf("MarkCallerEvent: %v", err)
	}

	got := pendingWorkWorks(pendingWorkOpen(t, s, "eng-marked"))
	if len(got) != 1 || got[0] != "work-running" {
		t.Errorf("PendingSteps after the mark = %v, want the running row alone", got)
	}
}

func TestOwedStepEndsListsEndedUnmarkedRowsWithCaller(t *testing.T) {
	ctx := context.Background()
	s, _ := openPendingStore(t)
	addPendingEngines(t, s, "eng-owed", "eng-marked-owed")
	startPendingStep(t, s, "work-owed", "eng-owed")
	startPendingStep(t, s, "work-still-running", "eng-owed")
	startPendingStep(t, s, "work-marked", "eng-marked-owed")
	endPendingStep(t, s, "work-owed", "result", pendingAt())
	endPendingStep(t, s, "work-marked", "result", pendingAt())
	if err := s.MarkCallerEvent(ctx, "step:work-marked", "eng-marked-owed", pendingAt()); err != nil {
		t.Fatalf("MarkCallerEvent: %v", err)
	}

	owed, err := s.OwedStepEnds(ctx)
	if err != nil {
		t.Fatalf("OwedStepEnds: %v", err)
	}
	if len(owed) != 1 {
		t.Fatalf("OwedStepEnds listed %d rows, want the ended unmarked row alone", len(owed))
	}
	row := owed[0]
	if row.Step.ID != "work-owed" || row.Step.Event != "step:work-owed" || !row.Step.Ended.Equal(pendingAt()) {
		t.Errorf("OwedStepEnds work = %+v, want work-owed ended at %v", row.Step, pendingAt())
	}
	want := CallerSession{ID: "eng-owed", Kind: KindEngine, State: "idle"}
	if row.Caller != want {
		t.Errorf("OwedStepEnds caller = %+v, want %+v", row.Caller, want)
	}
}
