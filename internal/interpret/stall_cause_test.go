package interpret

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/store"
)

// stallStepStore is a Store whose Step answers from steps, and is ErrNoStep for any other id. stallCause reads nothing
// else of the store.
type stallStepStore struct {
	Store
	steps map[string]store.StepRow
}

func (s stallStepStore) Step(_ context.Context, id string) (store.StepRow, error) {
	step, ok := s.steps[id]
	if !ok {
		return store.StepRow{}, store.ErrNoStep
	}
	return step, nil
}

// TestStallCauseSaysWhyEachOpenTaskIsIdle checks that a stall's cause names each open task with why it is idle: its
// stage and rung, its hold and what the hold waits on, its last end and its failure, and that it awaits its change of
// approach when it is on rung 4 with none standing. A task that is not open is left out.
func TestStallCauseSaysWhyEachOpenTaskIsIdle(t *testing.T) {
	t.Parallel()
	ended := time.Date(2026, 11, 27, 9, 30, 0, 0, time.UTC)
	runner := &Runner{store: stallStepStore{steps: map[string]store.StepRow{
		"step-asked": {
			ID: "step-asked", End: "goal_unmet", Reason: "the judge found no test\nof the flag", Ended: ended,
		},
		"step-open": {ID: "step-open"},
	}}}
	flow := store.EpicFlow{
		Epic: store.EpicRow{
			Phase: "accepted",
			Tasks: []store.EpicTask{
				{Seq: 1, Title: "Wait", Status: taskOpen, Build: store.TaskBuild{
					Stage: "implement", Held: build.HeldWaiting, After: "2,5",
				}},
				{Seq: 2, Title: "Ask", Status: taskOpen, Batch: "plan/S1/integrate", Build: store.TaskBuild{
					Stage: "green", Attempt: 2, Held: build.HeldAsked, Question: 3, Step: "step-asked",
					Failure: "green not met: exit 1\nmore lines",
				}},
				{Seq: 3, Title: "Approach", Status: taskOpen, Build: store.TaskBuild{Stage: "implement", Attempt: 4}},
				{Seq: 4, Title: "Running step", Status: taskOpen, Build: store.TaskBuild{
					Stage: "implement", Held: build.HeldParked, Step: "step-open",
				}},
				{Seq: 5, Title: "Done", Status: "done", Build: store.TaskBuild{Stage: "review"}},
				{Seq: 6, Title: "Ran", Status: taskOpen, Build: store.TaskBuild{Stage: "red"}},
			},
			Questions: []store.EpicQuestion{{Seq: 3, State: store.QuestionOpen}},
		},
		Runs: []store.NodeRun{
			{Path: "plan/T6/build", Task: 6, State: store.NodeEnded, Outcome: "failed", Ended: ended},
			{Path: "plan", Kind: kindPlan, State: store.NodeRunning},
		},
	}

	cause, err := runner.stallCause(context.Background(), flow, "no plan run was running")
	if err != nil {
		t.Fatalf("stallCause: %v", err)
	}
	want := strings.Join([]string{
		"no progress since the last pass; phase accepted; running node runs: plan; no plan run was running",
		"open tasks, each with why it is idle:",
		`- T1 "Wait": stage implement on rung 1; held waiting for T2 (open, stage green, plan/S1/integrate), ` +
			`T5 (done, stage review, no batch) to be integrated; last end: none`,
		`- T2 "Ask": stage green on rung 2; held asked: waits on the answer to Q3, which is open; ` +
			`last end: step step-asked ended goal_unmet at 2026-11-27T09:30:00Z (the judge found no test); ` +
			`last failure: green not met: exit 1`,
		`- T3 "Approach": stage implement on rung 4; no hold; last end: none; ` +
			`awaits its change of approach: change_approach or split answers T3-approach`,
		`- T4 "Running step": stage implement on rung 1; held parked: its build parked and waits for the park's answer; ` +
			`last end: step step-open has not ended`,
		`- T6 "Ran": stage red on rung 1; no hold; last end: node run plan/T6/build ended failed at ` +
			`2026-11-27T09:30:00Z`,
	}, "\n")
	if cause != want {
		t.Errorf("stall cause =\n%s\nwant\n%s", cause, want)
	}
}

// TestHoldTextOfAParkedBuildNamesWhoAnswersThePark: a build held parked under a planner-class park of its epic waits
// on the planner, which answers that park, and under any other park on the park's answer.
func TestHoldTextOfAParkedBuildNamesWhoAnswersThePark(t *testing.T) {
	t.Parallel()
	task := store.EpicTask{Seq: 1, Build: store.TaskBuild{Held: build.HeldParked}}
	planner := store.EpicRow{Parked: "the role does not resolve", ParkClass: store.ParkClassTask}
	if got, want := holdText(planner, task), "held parked: its build parked the epic, whose task park the planner "+
		"answers"; got != want {
		t.Errorf("hold under a planner park = %q, want %q", got, want)
	}
	question := store.EpicRow{Parked: "the branch moved", ParkClass: store.ParkClassBranch}
	if got, want := holdText(
		question,
		task,
	), "held parked: its build parked and waits for the park's answer"; got != want {
		t.Errorf("hold under a question park = %q, want %q", got, want)
	}
}

// retryableStore is a Store whose RetryableRuns answers rerun and loops, as the store names what a retry moves.
type retryableStore struct {
	Store
	rerun, loops []string
}

func (s retryableStore) RetryableRuns(context.Context, string) ([]string, []string, error) {
	return s.rerun, s.loops, nil
}

// TestPlanStartTextOffersOnlyTheRetriesTheEngineCarriesOut: with no plan run running, the stall cause names where the
// walk waits, and offers retry_node only for the runs a retry by path reruns, and retry_epic only for parked loops, as
// the store names them; a failed run no retry reruns gets no action.
func TestPlanStartTextOffersOnlyTheRetriesTheEngineCarriesOut(t *testing.T) {
	t.Parallel()
	flow := store.EpicFlow{
		Epic: store.EpicRow{ID: "orrery-0a1b2c3/stalled"},
		Runs: []store.NodeRun{
			{Path: "check", Kind: "gate", State: store.NodeParked},
			{Path: "verify", Kind: "gate", State: store.NodeEnded, Outcome: "failed"},
		},
	}
	runner := &Runner{store: retryableStore{rerun: []string{"check (parked)"}, loops: []string{"fix"}}}
	got, err := runner.planStartText(context.Background(), flow)
	if err != nil {
		t.Fatalf("planStartText: %v", err)
	}
	want := "no plan run is running, and one starts only when the walk reaches a plan node; the walk waits at: " +
		"check (gate, parked), verify (gate, ended failed); retry_node of one of these paths reruns it: " +
		"check (parked); retry_epic grants one more round to the parked loop fix"
	if got != want {
		t.Errorf("plan start text = %q, want %q", got, want)
	}
	runner = &Runner{store: retryableStore{}}
	if got, err = runner.planStartText(context.Background(), flow); err != nil ||
		!strings.HasSuffix(got, "; no run there is one a retry reruns, so no retry moves the walk") {
		t.Errorf("plan start text with nothing to retry = %q, %v, want it to offer no retry", got, err)
	}
}
