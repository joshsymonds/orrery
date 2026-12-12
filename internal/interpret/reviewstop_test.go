package interpret

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// reviewStopTell is the tell a runner carries for a stop of runnerHeldStep: the step, the part trying again, and
// change_pause as the owner's way to stop it. It is the output kinds gives such a stop.
const reviewStopTell = "reviewer 1 step " + runnerHeldStep + " stopped: " + runnerHoldReason +
	"; the part tries again on the next pass. To stop it trying, pause the epic with change_pause."

// TestReviewStopDoesNotPauseRunnerTellsOnce checks that a runner which carries a stop holds the step, tells the owner
// once and leaves the epic unpaused, and that a repeat of the stop, while the step is still stopped, adds no tell.
func TestReviewStopDoesNotPauseRunnerTellsOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunStore(t)
	createRunEpic(t, s, store.EpicWorkflow{})
	runner := runnerReviewRunner(s, runnerReviewers{}, &recordingEnding{})
	runner.kinds[reviewNodeKind] = runnerKindFunc(func(_ kinds.Node, rows kinds.Rows) kinds.Action {
		if rows.Review.Frozen == "" {
			return kinds.Action{Kind: kinds.ActNone}
		}
		return kinds.Action{Kind: kinds.ActStopTry, IDs: []string{runnerHeldStep}, Output: reviewStopTell}
	})
	flow := runnerFlow(reviewNodeKind)
	runner.passFlow(ctx, store.ChangeRow{ID: runEpic}, flow)
	runnerFreezeReview(t, s)
	runner.passFlow(ctx, store.ChangeRow{ID: runEpic}, flow)

	if epicOf(t, s).Paused {
		t.Error("epic is paused, want it unpaused: a stopped review step does not pause its epic")
	}
	tells := epicTellTexts(t, s)
	if !slices.Equal(tells, []string{reviewStopTell}) {
		t.Fatalf("tells after the stop = %q, want one tell %q", tells, reviewStopTell)
	}
	for _, want := range []string{runnerHeldStep, "tries again", "change_pause"} {
		if !strings.Contains(tells[0], want) {
			t.Errorf("tell %q does not contain %q", tells[0], want)
		}
	}
	review, err := s.EpicReview(ctx, runEpic)
	if err != nil {
		t.Fatalf("EpicReview: %v", err)
	}
	if !slices.Equal(review.Holds, []string{runnerHeldStep}) {
		t.Errorf("review holds = %v, want [%s]", review.Holds, runnerHeldStep)
	}

	runner.passFlow(ctx, store.ChangeRow{ID: runEpic}, flow)
	if got := epicTellTexts(t, s); !slices.Equal(got, []string{reviewStopTell}) {
		t.Errorf("tells after a repeat of the stop = %q, want still one tell %q", got, reviewStopTell)
	}
	if epicOf(t, s).Paused {
		t.Error("epic is paused after a repeat of the stop, want it unpaused")
	}
}
