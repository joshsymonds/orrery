package planner

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestPauseAdmissionReturnsPlannerTriggers(t *testing.T) {
	t.Parallel()
	for _, launched := range []bool{false, true} {
		s := openRunnerStore(t)
		createRunnerEpic(t, s)
		ctx := t.Context()
		runner := New(runnerConfig(s, newFakeSteps(), nil))
		turn, ok := runner.claim(ctx, runnerEpicID)
		if !ok {
			t.Fatal("expected a claimed turn")
		}
		maker := store.Maker{By: store.MakerOwner}
		if err := s.PauseEpic(ctx, runnerEpicID, maker, claimedAt()); err != nil {
			t.Fatal(err)
		}
		if err := s.ResumeEpic(ctx, runnerEpicID, maker, claimedAt()); err != nil {
			t.Fatal(err)
		}
		if launched {
			end := store.StepRow{End: stepStopped, Reason: store.ChangePauseReason}
			if err := runner.settle(ctx, runnerEpicID, turn.Seq, "planner", end); err != nil {
				t.Fatal(err)
			}
		} else {
			runner.refuse(ctx, runnerEpicID, turn.Seq, store.ErrChangePaused)
		}
		row := epicOf(t, s)
		if row.Paused || row.Parked != "" || row.Turns[0].State != "free" {
			t.Errorf("launched=%t paused=%t park=%q turn=%s", launched, row.Paused, row.Parked, row.Turns[0].State)
		}
		if _, ok := runner.claim(ctx, runnerEpicID); !ok {
			t.Errorf("launched=%t did not reclaim work", launched)
		}
	}
}
