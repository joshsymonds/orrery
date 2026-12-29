package enginehost

import (
	"errors"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestStepFinalReturnBeforeAutomaticPrompt(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	f := newStepDoneFixture(t, stepDoneWriting(dir, start))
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
	row := f.row(t)
	names := []string{stepLoopSchemaName, stepGitHeadName, stepGitAncestryName, stepGitCleanName, stepGitOwnedName}
	if row.End != stepLoopEndDone || row.Result != string(ended.StructuredOutput) || row.LoopRound != 1 ||
		!slices.Equal(stepDoneNames(row.Checks), names) {
		t.Fatalf("want original return and its checks in round one, got %+v", row)
	}
	if got := f.sessions.continuedTexts(); len(got) != 0 {
		t.Fatalf("unexpected prompts after final return: %q", got)
	}
	for _, check := range row.Checks {
		if check.Round != 1 || !check.OK {
			t.Errorf("want passing round one checks, got %+v", check)
		}
	}
	clock.noRetryArmed(t)
}
