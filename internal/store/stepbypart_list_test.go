package store

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"
)

// TestStepByPartListCaller stores the steps of two callers' sessions and reads one caller's listing. Caller A starts
// two running steps and twenty-five ended ones. Each ended step started at its index in seconds and ended so that the
// step started first ended last, so the most recently ended steps are the first started. Caller B's steps end after all
// of A's, so a listing that lacked the caller narrowing would take them.
func TestStepByPartListCaller(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	start := engineNowAt()
	end := start.Add(1000 * time.Second)
	apply := func(at time.Time, ops ...EngineOp) {
		t.Helper()
		if err := s.ApplyEngine(ctx, ops, at); err != nil {
			t.Fatalf("ApplyEngine at %d: %v", at.Unix(), err)
		}
	}
	addStep := func(id, session string, at time.Time) {
		step := stepAddOf(id)
		step.Caller = Caller{Session: session}
		apply(at, step)
	}
	endStep := func(id string, at time.Time) {
		apply(at, StepEnd{ID: id, End: "done", Status: "DONE", Reason: "returned"})
	}

	apply(start,
		EngineAdd{ID: "caller-a", Dir: "/work/a", State: "idle"},
		EngineAdd{ID: "caller-b", Dir: "/work/b", State: "idle"},
	)
	for i := range 25 {
		id := fmt.Sprintf("end-%02d", i)
		addStep(id, "caller-a", start.Add(time.Duration(i)*time.Second))
		endStep(id, end.Add(-time.Duration(i)*time.Second))
	}
	addStep("run-a", "caller-a", start.Add(30*time.Second))
	addStep("run-b", "caller-a", start.Add(31*time.Second))
	addStep("b-run", "caller-b", start.Add(40*time.Second))
	for k := range 3 {
		id := fmt.Sprintf("b-end-%d", k)
		addStep(id, "caller-b", start.Add(time.Duration(41+k)*time.Second))
		endStep(id, end.Add(time.Duration(1+k)*time.Second))
	}

	want := make([]string, 0, 22)
	for i := range 20 {
		want = append(want, fmt.Sprintf("end-%02d", i))
	}
	want = append(want, "run-a", "run-b")
	listings, err := s.CallerStepListings(ctx, "caller-a")
	if err != nil {
		t.Fatalf("CallerStepListings: %v", err)
	}
	if got := stepListingIDs(listings); !slices.Equal(got, want) {
		t.Errorf("CallerStepListings = %v, want %v", got, want)
	}
}
