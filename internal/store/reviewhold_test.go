package store

import (
	"context"
	"reflect"
	"testing"
)

// reviewHoldStore returns a store whose integrateEpic has its review frozen at rev-7 by a running review run, so
// EpicReview reads the holds of that review.
func reviewHoldStore(t *testing.T) *Store {
	t.Helper()
	s := openIntegrateStore(t)
	startIntegrateRuns(t, s, NodeRun{Path: "review", ID: "id-review", Node: "review", Kind: "review", Attempt: 1})
	if err := s.FreezeReview(
		context.Background(),
		integrateEpic,
		"review",
		1,
		"rev-7",
		integrateEndedAt(),
	); err != nil {
		t.Fatalf("FreezeReview of epic %s: %v", integrateEpic, err)
	}
	return s
}

// requireReviewStopNotPaused fails unless integrateEpic is not paused: a stopped review step never pauses its epic.
func requireReviewStopNotPaused(t *testing.T, s *Store) {
	t.Helper()
	if got := integrateEpicRow(t, s).Paused; got {
		t.Errorf("epic %s paused = true, want false: a stopped review step does not pause its epic", integrateEpic)
	}
}

// requireReviewHoldTells fails unless the tells of integrateEpic are want, in seq order.
func requireReviewHoldTells(t *testing.T, s *Store, want []string) {
	t.Helper()
	if got := integrateTells(t, s); !reflect.DeepEqual(got, want) {
		t.Errorf("tells of epic %s = %q, want %q", integrateEpic, got, want)
	}
}

// TestReviewStopDoesNotPauseStoresHoldAndTellsOnce checks that TellReviewStop of a stopped review step of an unpaused
// epic holds the step in the review, adds the reason as one tell, and leaves the epic unpaused.
func TestReviewStopDoesNotPauseStoresHoldAndTellsOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := reviewHoldStore(t)

	if err := s.TellReviewStop(ctx, integrateEpic, "id-review", "review stopped", integrateParkedAt()); err != nil {
		t.Fatalf("TellReviewStop: %v", err)
	}
	requireReview(t, s, Review{Frozen: "rev-7", Holds: []string{"id-review"}})
	requireReviewStopNotPaused(t, s)
	requireReviewHoldTells(t, s, []string{"review stopped"})
}

// TestReviewStopDoesNotPauseRepeatChangesNothing checks that a repeat of the stop of a step already held adds no tell
// and no second hold, and leaves the epic unpaused.
func TestReviewStopDoesNotPauseRepeatChangesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := reviewHoldStore(t)
	if err := s.TellReviewStop(ctx, integrateEpic, "id-review", "review stopped", integrateParkedAt()); err != nil {
		t.Fatalf("TellReviewStop: %v", err)
	}

	if err := s.TellReviewStop(ctx, integrateEpic, "id-review", "review stopped again",
		integrateEndedAt()); err != nil {
		t.Fatalf("repeat TellReviewStop: %v", err)
	}
	requireReview(t, s, Review{Frozen: "rev-7", Holds: []string{"id-review"}})
	requireReviewStopNotPaused(t, s)
	requireReviewHoldTells(t, s, []string{"review stopped"})
}

// TestReviewStopDoesNotPauseSecondStepTellsOnce checks that a second stopped review step is held and told once more,
// and that neither stop pauses the epic.
func TestReviewStopDoesNotPauseSecondStepTellsOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := reviewHoldStore(t)
	if err := s.TellReviewStop(ctx, integrateEpic, "id-review", "review stopped", integrateParkedAt()); err != nil {
		t.Fatalf("TellReviewStop: %v", err)
	}

	if err := s.TellReviewStop(ctx, integrateEpic, "id-review-2", "second stopped", integrateEndedAt()); err != nil {
		t.Fatalf("TellReviewStop of a second step: %v", err)
	}
	requireReview(t, s, Review{Frozen: "rev-7", Holds: []string{"id-review", "id-review-2"}})
	requireReviewStopNotPaused(t, s)
	requireReviewHoldTells(t, s, []string{"review stopped", "second stopped"})
}
