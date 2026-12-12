package build

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/store"
)

// escalateReason is the watch evidence an escalated implementer step's reason holds.
const escalateReason = "the owned test asserts the old shape and the spec keeps it"

// escalateAt returns the time, minutes after a fixed day, that a test dates a decision or a try by. No test reads a clock.
func escalateAt(minutes int) time.Time {
	return time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC).Add(time.Duration(minutes) * time.Minute)
}

// escalateTask returns task 3 of decideEpic, open, owning one file, with build as its build.
func escalateTask(build store.TaskBuild) store.ChangeTask {
	return store.ChangeTask{Seq: 3, Status: taskOpen, Files: []string{"internal/build/owned.go"}, Build: build}
}

// escalateEpic returns decideEpic stored with tasks and decisions.
func escalateEpic(decisions []store.EpicDecision, tasks ...store.ChangeTask) store.ChangeRow {
	return store.ChangeRow{ID: decideEpic, Tasks: tasks, Decisions: decisions}
}

// fakeEscalationStore is an EscalationStore that holds one epic and the measured durations of its project, or fails
// every read with err.
type fakeEscalationStore struct {
	epic      store.ChangeRow
	durations []store.MeasuredDuration
	err       error
}

func (s fakeEscalationStore) Epic(_ context.Context, id string) (store.ChangeRow, error) {
	if s.err != nil {
		return store.ChangeRow{}, s.err
	}
	if id != s.epic.ID {
		return store.ChangeRow{}, fmt.Errorf("epic %s: %w", id, store.ErrNoEpic)
	}
	return s.epic, nil
}

func (s fakeEscalationStore) MeasuredDurations(_ context.Context, _ string) ([]store.MeasuredDuration, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.durations, nil
}

// escalateProject names every epic's project as the one project the escalation tests read durations of.
func escalateProject(context.Context, store.ChangeRow) (string, error) {
	return "orrery", nil
}

// TestStepWatchEscalateMovesToOrchestrate checks that an implementer step ending escalated is a request: the build moves
// to orchestrate keeping the step, its try stays open, and the request reads as `escalated: <reason>`.
func TestStepWatchEscalateMovesToOrchestrate(t *testing.T) {
	t.Parallel()
	build := store.TaskBuild{
		Stage: StageImplement, Base: decideBranch, Attempt: 1, Rerun: 1, Step: "impl-step", RedRun: "red-run",
	}
	escalated := &store.StepRow{ID: "impl-step", End: enginehost.EndEscalated, Reason: escalateReason}
	got := Decide(View{Epic: decideEpic, Step: escalated, Task: escalateTask(build)})
	want := build
	want.Stage = StageOrchestrate
	if got.Kind != ActMove || !reflect.DeepEqual(got.Next, want) {
		t.Fatalf("decision = %+v, want a move to orchestrate keeping the try as %+v", got, want)
	}
	request := requestText(View{Epic: decideEpic, Returned: escalated, Task: escalateTask(got.Next)})
	if wantText := "escalated: " + escalateReason; request != wantText {
		t.Errorf("request = %q, want %q", request, wantText)
	}
}

// TestStepWatchEscalateHeldStepIsARequest checks that an implementer step its watch holds on an escalation, with no end
// yet, is a request as an escalated end is: the build moves to orchestrate keeping the step, and the request reads as
// `escalated: <evidence>` from the evidence the hold keeps. A step with no end and no hold keeps running, so the build
// waits on it.
func TestStepWatchEscalateHeldStepIsARequest(t *testing.T) {
	t.Parallel()
	build := store.TaskBuild{
		Stage: StageImplement, Base: decideBranch, Attempt: 1, Rerun: 1, Step: "impl-step", RedRun: "red-run",
	}
	running := &store.StepRow{ID: "impl-step"}
	if got := Decide(View{Epic: decideEpic, Step: running, Task: escalateTask(build)}); got.Kind != ActNone {
		t.Fatalf("running step decision = %+v, want the build to wait", got)
	}
	held := &store.StepRow{ID: "impl-step", LoopEscalated: escalateReason}
	got := Decide(View{Epic: decideEpic, Step: held, Task: escalateTask(build)})
	want := build
	want.Stage = StageOrchestrate
	if got.Kind != ActMove || !reflect.DeepEqual(got.Next, want) {
		t.Fatalf("held step decision = %+v, want a move to orchestrate keeping the try as %+v", got, want)
	}
	request := requestText(View{Epic: decideEpic, Returned: held, Task: escalateTask(got.Next)})
	if wantText := "escalated: " + escalateReason; request != wantText {
		t.Errorf("request = %q, want %q", request, wantText)
	}
}

// TestStepWatchEscalateRerunRuling checks that an orchestrator's rerun carried out on an escalated request starts a new
// implementer step, and that WatchEscalation tells that step the decision and its reason.
func TestStepWatchEscalateRerunRuling(t *testing.T) {
	t.Parallel()
	build := store.TaskBuild{
		Stage: StageImplement, Base: decideBranch, Attempt: 1, Rerun: 1, Step: "impl-step", RedRun: "red-run",
	}
	escalated := &store.StepRow{ID: "impl-step", End: enginehost.EndEscalated, Reason: escalateReason}
	requesting := Decide(View{Epic: decideEpic, Step: escalated, Task: escalateTask(build)}).Next
	const reason = "the spec keeps the old shape, so the test stays and the work is kept"
	orchestrator := &store.StepRow{
		ID: "orch-step", End: endDone, Status: statusDone,
		Result: `{"status":"done","decision":"rerun","reason":"` + reason + `"}`,
	}
	decided := Decide(View{
		Epic: decideEpic, Step: orchestrator, Returned: escalated, Task: escalateTask(requesting),
	})
	if decided.Kind != ActDecide || decided.Decision == nil {
		t.Fatalf("orchestrator rerun = %+v, want a carried-out decision", decided)
	}
	rerun := decided.Next
	if rerun.Stage != StageImplement || rerun.Rerun != 2 || rerun.Step != "" {
		t.Fatalf("rerun build = %+v, want implement at rerun 2 with no step", rerun)
	}
	// The pass snapshots the refs of the task's worktree before it starts the rerun's implementer.
	rerun.Refs = refsSnapshot
	stepID := StepID(decideEpic, 3, StageImplement, 1, 2, 0, 0)
	if start := Decide(View{Epic: decideEpic, Task: escalateTask(rerun)}); start.Kind != ActStartStep ||
		start.ID != stepID {
		t.Fatalf("rerun decision = %+v, want the implementer started as %s", start, stepID)
	}
	rerun.Step = stepID
	epic := escalateEpic(
		[]store.EpicDecision{{Seq: 1, ID: decided.Decision.ID, Text: decided.Decision.Text, Time: escalateAt(1)}},
		escalateTask(rerun),
	)
	got, err := WatchEscalation(fakeEscalationStore{epic: epic}, escalateProject)(
		context.Background(), decideEpic, "T3", stepID,
	)
	if err != nil {
		t.Fatalf("WatchEscalation: %v", err)
	}
	want := enginehost.StepEscalation{Offered: true, Rulings: []string{"T3 rerun (escalated): " + reason}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("escalation = %+v, want %+v", got, want)
	}
}

// TestStepWatchEscalateRulingsSinceTry checks that the rulings a step is told are the decisions carried out on every
// escalated request of the epic, oldest first, of every try and every task: not those on a plain request.
func TestStepWatchEscalateRulingsSinceTry(t *testing.T) {
	t.Parallel()
	task := escalateTask(store.TaskBuild{
		Stage: StageImplement, Base: decideBranch, Attempt: 2, Step: "impl-step-2", RedRun: "red-run",
	})
	task.Rungs = []store.TaskRung{
		{Rung: 1, Kind: store.RungAttempt, Outcome: store.RungFailed, Ended: escalateAt(5)},
		{Rung: 2, Kind: store.RungAttempt, Created: escalateAt(10)},
	}
	decisions := []store.EpicDecision{
		{Seq: 1, ID: "T3-request-1", Text: "T3 rerun (escalated): in try one", Time: escalateAt(4)},
		{Seq: 2, ID: "T3-request-2", Text: "T3 fail (escalated): ended try one", Time: escalateAt(5)},
		{Seq: 3, ID: "T3-request-3", Text: "T3 rerun (escalated): first of try two", Time: escalateAt(11)},
		{Seq: 4, ID: "T3-request-4", Text: "T3 rerun: a plain request", Time: escalateAt(12)},
		{Seq: 5, ID: "T4-request-1", Text: "T4 rerun (escalated): another task", Time: escalateAt(12)},
		{Seq: 6, ID: "T3-request-5", Text: "T3 re_brief (escalated): second of try two", Time: escalateAt(13)},
	}
	got, err := WatchEscalation(fakeEscalationStore{epic: escalateEpic(decisions, task)}, escalateProject)(
		context.Background(), decideEpic, "T3", "impl-step-2",
	)
	if err != nil {
		t.Fatalf("WatchEscalation: %v", err)
	}
	want := enginehost.StepEscalation{Offered: true, Rulings: []string{
		"T3 rerun (escalated): in try one",
		"T3 fail (escalated): ended try one",
		"T3 rerun (escalated): first of try two",
		"T4 rerun (escalated): another task",
		"T3 re_brief (escalated): second of try two",
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("escalation = %+v, want %+v", got, want)
	}
}

// TestStepWatchEscalateOffered checks that only the current implementer step of an open task in stage implement is
// offered the escalate verdict: no other step of the epic, no step with no epic or task, and no step of a closed task.
func TestStepWatchEscalateOffered(t *testing.T) {
	t.Parallel()
	implement := store.TaskBuild{Stage: StageImplement, Base: decideBranch, Attempt: 1, Step: "impl-step"}
	cases := []struct {
		name  string
		epic  string
		label string
		step  string
		task  store.ChangeTask
		offer bool
	}{
		{
			name: "implement", epic: decideEpic, label: "T3", step: "impl-step",
			task: escalateTask(implement), offer: true,
		},
		{
			name: "planner turn", epic: decideEpic, label: "", step: "planner-step",
			task: escalateTask(implement),
		},
		{
			name: "orchestrator", epic: decideEpic, label: "T3", step: "orch-step",
			task: escalateTask(store.TaskBuild{Stage: StageOrchestrate, Base: decideBranch, Step: "impl-step"}),
		},
		{
			name: "reviewer", epic: decideEpic, label: "T3", step: "review-step",
			task: escalateTask(store.TaskBuild{Stage: StageReview, Base: decideBranch, Step: "review-step"}),
		},
		{
			name: "verifier", epic: decideEpic, label: "T3", step: "verify-step",
			task: escalateTask(store.TaskBuild{Stage: StageVerify, Base: decideBranch, Step: "verify-step"}),
		},
		{
			name: "judge", epic: decideEpic, label: "T3", step: "judge-step",
			task: escalateTask(store.TaskBuild{Stage: StageDesign, Base: decideBranch, Step: "judge-step"}),
		},
		{
			name: "agent gate", epic: decideEpic, label: "T3", step: "gate-step",
			task: escalateTask(implement),
		},
		{
			name: "earlier implementer", epic: decideEpic, label: "T3", step: "earlier-impl-step",
			task: escalateTask(implement),
		},
		{
			name: "closed task", epic: decideEpic, label: "T3", step: "impl-step",
			task: store.ChangeTask{Seq: 3, Status: taskDone, Build: implement},
		},
		{
			name: "unlabelled step", epic: decideEpic, label: "", step: "impl-step",
			task: escalateTask(implement),
		},
		{
			name: "no epic", epic: "", label: "T3", step: "impl-step",
			task: escalateTask(implement),
		},
		{
			name: "unstored epic", epic: "other/epic", label: "T3", step: "impl-step",
			task: escalateTask(implement),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := fakeEscalationStore{epic: escalateEpic(nil, tc.task)}
			got, err := WatchEscalation(fake, escalateProject)(context.Background(), tc.epic, tc.label, tc.step)
			if err != nil {
				t.Fatalf("WatchEscalation: %v", err)
			}
			if want := (enginehost.StepEscalation{Offered: tc.offer}); !reflect.DeepEqual(got, want) {
				t.Errorf("escalation = %+v, want %+v", got, want)
			}
		})
	}
}

// TestStepWatchEscalateStoreError checks that a read of the epic that fails fails the escalation with that error.
func TestStepWatchEscalateStoreError(t *testing.T) {
	t.Parallel()
	failed := errors.New("epic store closed")
	_, err := WatchEscalation(fakeEscalationStore{err: failed}, escalateProject)(
		context.Background(), decideEpic, "T3", "impl-step",
	)
	if !errors.Is(err, failed) {
		t.Errorf("escalation error = %v, want %v", err, failed)
	}
}
