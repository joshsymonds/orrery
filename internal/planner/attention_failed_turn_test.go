package planner

import (
	"context"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestAttentionFailedTurnTellGoesToTheSteererWhenOneHearsTheEpic: a failed planner turn's tell is for the steerer.
// While a steering session hears the epic, the owner gets no notice for it and the tell is marked told; with no
// steerer, the owner gets the notice, whose body is the failure.
func TestAttentionFailedTurnTellGoesToTheSteererWhenOneHearsTheEpic(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		heard   bool
		notices int
	}{
		{name: "heard", heard: true, notices: 0},
		{name: "not heard", heard: false, notices: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			s := openRunnerStore(t)
			createRunnerEpic(t, s)
			if tc.heard {
				steerRunner(t, s, "working")
			}
			turn := claimAttentionTurn(t, s)
			if err := s.FailTurn(ctx, runnerEpicID, turn, "checks_failed: tasks[0] wrong", claimedAt()); err != nil {
				t.Fatalf("FailTurn: %v", err)
			}
			tells := tellsOfRunner(t, s)
			if len(tells) != 1 || tells[0].Audience != store.TellSteerer {
				t.Fatalf("tells after FailTurn = %+v, want the failure as one tell for the steerer", tells)
			}

			router := attendRunner(s)

			if len(router.notices) != tc.notices {
				t.Fatalf("owner notices for the failed turn = %d, want %d", len(router.notices), tc.notices)
			}
			if tc.notices == 1 {
				want := "planner turn 1 failed: checks_failed: tasks[0] wrong"
				if got := shownOf(t, router.notices[0]).push.Summary; got != want {
					t.Errorf("notice summary = %q, want %q", got, want)
				}
			}
			if left := untoldTellsOfRunner(t, s); len(left) != 0 {
				t.Errorf("untold tells after the pass = %+v, want the failure marked told", left)
			}
		})
	}
}
