package enginehost

import (
	"errors"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

func testStepFinalReturnBeforeAutomaticPrompt(t *testing.T, f *stepLoopFixture, commit string) {
	t.Helper()
	f.run.goals = &Goals{DB: f.store, Wake: func() {}}
	steps := &Steps{runs: map[string]*stepRun{stepLoopID: f.run}}
	f.commit(t, store.GoalWrite{ID: stepLoopID, Version: 1, Active: true, Data: []byte(`"unreadable"`)})
	clock := stepReadClock(f)
	_, done := f.start(t)
	ended := stepDoneReturn(commit)
	f.run.Return(ended)
	fire := stepReadRetry(t, f, clock)
	f.commit(t, store.GoalWrite{ID: stepLoopID, Version: 2, Data: []byte(`{}`)})
	for _, id := range []string{"step:child", "wake:timer"} {
		req := DeliverRequest{ID: stepLoopID, PromptID: id, Text: "ready"}
		if err := steps.DeliverChildEnd(t.Context(), req); !errors.Is(err, ErrSessionBusy) {
			t.Fatalf("deliver %s before retry = %v, want busy", id, err)
		}
	}
	fire <- fixedClock()
	waitRunEnd(t, done)
	checkCleanOwnedReturn(t, f, ended)
	clock.noRetryArmed(t)
}
