package build

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// The review gates the finding rung tests run under, in order: the epic's review gates.
const (
	ladderFindingRungsLint     = "lint"
	ladderFindingRungsSecurity = "security"
)

// ladderFindingRungsGates returns the review gates the finding rung tests run under, in order.
func ladderFindingRungsGates() []string {
	return []string{ladderFindingRungsLint, ladderFindingRungsSecurity}
}

// ladderFindingRungsReview returns a failed review at attempt and gate position pos of gate, with one finding F1 whose
// claim is claim and which the verifier confirmed.
func ladderFindingRungsReview(attempt, pos int64, gate, claim string) store.TaskReview {
	return store.TaskReview{
		Attempt: attempt, Position: pos, Gate: gate, Verdict: verdictFails,
		Findings: []store.TaskFinding{{Position: 0, ID: "F1", Claim: claim, Result: resultConfirmed}},
	}
}

// ladderFindingRungsView returns the view of open task 1 of passEpic on build, with the review gates, the green run and
// the step given, for the decisions the orchestrator attempt test makes without a store.
func ladderFindingRungsView(build store.TaskBuild, run *store.EvidenceRun, step *store.StepRow) View {
	return View{
		Epic: passEpic, ReviewGates: ladderFindingRungsGates(), Run: run, Step: step,
		Task: store.ChangeTask{Seq: 1, Status: taskOpen, Build: build},
	}
}

// ladderFindingRungsRow returns the row of rung in rungs, and fails the test when the task holds no row for it.
func ladderFindingRungsRow(t *testing.T, rungs []store.TaskRung, rung int64) store.TaskRung {
	t.Helper()
	for _, row := range rungs {
		if row.Rung == rung {
			return row
		}
	}
	t.Fatalf("rungs = %+v, want a row for rung %d", rungs, rung)
	return store.TaskRung{}
}

// TestTaskLadderFindingRowsEachRung: each try a confirmed finding ends is ended failed, and the orchestrator's rerun starts
// the try after it, moved by the finding at its gate, with the finding's gate recorded on its row. Five tries end so,
// and the fifth ends with the task waiting on the orchestrator, open.
func TestTaskLadderFindingRowsEachRung(t *testing.T) {
	t.Parallel()
	gates := ladderFindingRungsGates()
	f := newPassFixture(t, gates...)
	for r := int64(1); r <= 5; r++ {
		stored := f.task().Build
		f.setBuild(store.TaskBuild{
			Stage: StageVerify, Base: stored.Base, Attempt: r, GatePos: (r - 1) % 2, FindingPos: 1,
			Revision: stored.Revision, Decisions: stored.Decisions,
		})
		gate := gates[(r-1)%2]
		claim := fmt.Sprintf("claim on try %d", r)
		assertion := "F1 " + claim
		task := f.task()
		task.Reviews = []store.TaskReview{ladderFindingRungsReview(r, (r-1)%2, gate, claim)}
		action := Decide(View{Epic: passEpic, ReviewGates: gates, Task: task})
		want := store.RungMove{MovedBy: store.MovedByFinding, Gate: gate, Assertion: assertion}
		if action.Kind != ActFail || !reflect.DeepEqual(action.Move, want) {
			t.Fatalf("try %d decision = %v %+v, want a fail moved %+v", r, action.Kind, action.Move, want)
		}
		ladderClimbExecute(f, action)
		ladderClimbEndedAt(f, r)
		if r == 5 {
			break
		}
		ladderNextTry(f, writerImplementer)
		row := ladderFindingRungsRow(t, f.task().Rungs, r+1)
		if row.MovedBy != store.MovedByFinding || row.Gate != gate || row.Kind != store.RungAttempt {
			t.Errorf("try %d = %+v, want moved by %q at gate %q, of kind %q",
				r+1, row, store.MovedByFinding, gate, store.RungAttempt)
		}
	}
	ladderClimbEndedAt(f, 5)
}

// TestTaskLadderOrchestratorAttemptReviewed: the orchestrator's own attempt, on rung 3, runs under the task's review
// gates as any attempt does. Its green run moves it to the first gate, the gates' reviews start and move it through
// them, and a confirmed finding of its verify climbs it to rung 4 moved by the finding.
func TestTaskLadderOrchestratorAttemptReviewed(t *testing.T) {
	t.Parallel()
	gates := ladderFindingRungsGates()
	const attempt = 3
	reviewStep := StepID(passEpic, 1, StageReview, attempt, 0, 0, 0)
	greenRun := RunID(passEpic, store.ChangeTask{Seq: 1}, StageGreen, attempt, 0)

	t.Run("a passed green run moves to the first review gate", func(t *testing.T) {
		t.Parallel()
		green := store.TaskBuild{Stage: StageGreen, Base: "base", Attempt: attempt, Revision: "rev"}
		run := &store.EvidenceRun{ID: greenRun, Ended: passClock(), Verdict: evidence.VerdictHolds, Passed: true}
		got := Decide(ladderFindingRungsView(green, run, nil))
		want := Action{Kind: ActMove, Next: store.TaskBuild{
			Stage: StageReview, Base: "base", Attempt: attempt, Revision: "rev", GreenRun: greenRun,
		}}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("green run at attempt %d = %+v, want %+v", attempt, got, want)
		}
	})

	t.Run("the first review gate starts under its derived id", func(t *testing.T) {
		t.Parallel()
		review := store.TaskBuild{
			Stage: StageReview, Base: "base", Attempt: attempt, Revision: "rev", GreenRun: greenRun,
		}
		got := Decide(ladderFindingRungsView(review, nil, nil))
		want := Action{Kind: ActStartStep, Unit: StageReview, ID: reviewStep}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("review with no step = %+v, want %+v", got, want)
		}
	})

	t.Run("a lint review that ends done moves to the security gate", func(t *testing.T) {
		t.Parallel()
		review := store.TaskBuild{
			Stage: StageReview, Base: "base", Attempt: attempt, Revision: "rev", GreenRun: greenRun,
		}
		step := &store.StepRow{ID: reviewStep, End: endDone}
		got := Decide(ladderFindingRungsView(review, nil, step))
		if got.Kind != ActReview || got.Review.Attempt != attempt || got.Review.Gate != ladderFindingRungsLint ||
			got.Next.GatePos != 1 {
			t.Errorf("review done = %+v, want a review of attempt %d at gate %s moving to gate 1",
				got, attempt, ladderFindingRungsLint)
		}
	})

	t.Run("the review starts over the store and a confirmed verify finding ends its try", func(t *testing.T) {
		t.Parallel()
		f := newPassFixture(t, gates...)
		f.setGreen(attempt, evidence.VerdictHolds)
		f.setBuild(store.TaskBuild{
			Stage: StageReview, Base: f.base, Attempt: attempt, Revision: f.base,
			GreenRun: f.runID(StageGreen, attempt, 0),
		})
		f.pass()
		if got := f.lastStart().ID; got != reviewStep {
			t.Errorf("review start ID = %s, want the review step %s", got, reviewStep)
		}
		// The verify of the same attempt follows the review on the stored build, so the climb starts from it.
		f.setBuild(store.TaskBuild{
			Stage: StageVerify, Base: f.base, Attempt: attempt, Revision: f.base, FindingPos: 1,
		})
		ladderClimbBefore(f, attempt)
		const claim = "claim on attempt 4"
		task := f.task()
		task.Reviews = []store.TaskReview{ladderFindingRungsReview(attempt, 0, ladderFindingRungsLint, claim)}
		action := Decide(View{Epic: passEpic, ReviewGates: gates, Task: task})
		want := store.RungMove{MovedBy: store.MovedByFinding, Gate: ladderFindingRungsLint, Assertion: "F1 " + claim}
		if action.Kind != ActFail || !reflect.DeepEqual(action.Move, want) {
			t.Fatalf("verify at attempt %d decision = %v %+v, want a fail moved %+v",
				attempt, action.Kind, action.Move, want)
		}
		ladderClimbExecute(f, action)
		ladderClimbEndedAt(f, attempt)
		ladderNextTry(f, writerImplementer)
		ladderClimbCheck(f, attempt, store.MovedByFinding)
	})
}
