package store

import (
	"strings"
	"testing"
)

func TestPlanReviewReachesWorkingDirector(t *testing.T) {
	t.Parallel()
	s := graphStore(t)
	beginGraph(t, s)
	ctx := t.Context()
	const reason = "Extract the accounting repair to unblock the reports."
	a := storeActions(t, s, graphFirstID, EpicActionInput{Kind: "request_plan_review", Reason: reason})[0]
	for range 2 {
		if stop, err := s.CarryOutAction(ctx, a, steerTellAt()); err != nil || len(stop) > 0 {
			t.Fatalf("stopped %v: %v", stop, err)
		}
	}
	read := func(want string) string {
		t.Helper()
		events, err := s.DesignEvents(ctx)
		if err != nil || len(events) != 1 {
			t.Fatalf("want one review, got %v, %v", events, err)
		}
		e := events[0]
		if e.Line.Maker != LogMakerOrreryd || e.Recipient.ID != want || e.Line.Design != graphDesignID ||
			!strings.Contains(e.Line.Words, reason) || !strings.Contains(e.Line.Words, graphFirstID) ||
			!strings.Contains(e.Line.Words, "plan_get") {
			t.Fatalf("misdirected review %+v", e)
		}
		return e.ID
	}
	id := read("writer")
	if err := s.MarkCallerEvent(ctx, id, "writer", steerTellAt()); err != nil {
		t.Fatal(err)
	}
	requireDesignEvents(t, s, nil)
	addDesignSession(t, s, "successor")
	if err := s.ContinueDesign(ctx, graphDesignID, "successor", steerTellAt()); err != nil {
		t.Fatal(err)
	}
	if read("successor") != id {
		t.Fatal("continuation duplicated review")
	}
	executionHead(t, s, graphFirstID, phaseAccepted)
	executionHead(t, s, graphSecondID, PhaseHeld)
}

func TestPlanReviewExpiresOnPlanReplacement(t *testing.T) {
	t.Parallel()
	s := graphStore(t)
	beginGraph(t, s)
	a := storeActions(t, s, graphFirstID, EpicActionInput{Kind: "request_plan_review", Reason: "Examine sequencing."})[0]
	if _, err := s.CarryOutAction(t.Context(), a, steerTellAt()); err != nil {
		t.Fatal(err)
	}
	if events, err := s.DesignEvents(t.Context()); err != nil || len(events) != 1 {
		t.Fatalf("before replacement %v %v", events, err)
	}
	decideGraph(t, s, compactGraphRevision())
	requireDesignEvents(t, s, nil)
}
