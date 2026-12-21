package interpret

import (
	"errors"
	"testing"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestPauseAdmissionKeepsReviewAttempt(t *testing.T) {
	t.Parallel()
	s := openRunStore(t)
	createRunEpic(t, s, store.EpicWorkflow{})
	reviewWorkPassIntegration(t, s, reviewWorkIntegration(t, s, reviewWorkFrozen))
	run := reviewWorkPrepare(t, s)
	steps := &reviewWorkSteps{fakeSteps: fakeSteps{store: s}, refuseFrom: 1, err: store.ErrChangePaused}
	runner := reviewWorkRunner(s, steps, &reviewWorkReviewers{}, reviewWorkGetenv(t))
	unit := kinds.Unit{ID: workID(t, s, "review", "reviewer 1"), Part: "reviewer 1", Reviewer: "security"}
	act := Action{Kind: ActWork, Work: kinds.ActStart, Path: "review", NodeKind: reviewNodeKind, Run: run,
		IDs: []string{unit.ID}, Units: []kinds.Unit{unit}}
	err := runner.work(t.Context(), epicOf(t, s), act, runClock())
	if err != nil && !errors.Is(err, store.ErrChangePaused) {
		t.Fatal(err)
	}
	got := runAt(t, s, run.Path)
	if got.State != run.State || got.Attempt != run.Attempt || got.Result != run.Result || epicOf(t, s).Parked != "" {
		t.Fatalf("pause changed review attempt to %s, park %q", got.State, epicOf(t, s).Parked)
	}
	steps.refuseFrom = 0
	if err := runner.work(t.Context(), epicOf(t, s), act, runClock()); err != nil {
		t.Fatal(err)
	}
	if len(steps.calls) != 2 || steps.calls[1].ID != unit.ID {
		t.Fatalf("expected same review unit on resume, got %v", steps.calls)
	}
}

func TestPauseAdmissionSkipsTriageFailure(t *testing.T) {
	t.Parallel()
	w, steps, _ := noProgressWorld(t, store.ErrChangePaused)
	w.runner.passSettled(t.Context())
	if triageStarts(steps.fakeSteps) != 1 || len(w.runner.startFailed) != 0 {
		t.Fatalf("triage starts = %d, failures = %d", triageStarts(steps.fakeSteps), len(w.runner.startFailed))
	}
}
