package planner

import (
	"context"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// stopMarkSteps is fakeSteps, which records whether a Stop it is given runs on the pass's context.
type stopMarkSteps struct {
	*fakeSteps
	marked atomic.Bool
}

// Stop records whether ctx is the pass's, then stops the step as fakeSteps does.
func (s *stopMarkSteps) Stop(ctx context.Context, id string) error {
	if hostexec.InPass(ctx) {
		s.marked.Store(true)
	}
	return s.fakeSteps.Stop(ctx, id)
}

// closeActionPlan is a planner return with no task or question that closes its epic as abandoned.
const closeActionPlan = `{"status":"done","decisions":[],"tasks":[],"verification":"","outline":"close the epic","questions":[],` +
	`"actions":[{"kind":"close_epic","args":"{\"close\":\"abandoned\"}",` +
	`"reason":"the epic is no longer wanted"}],"outcome":"complete"}`

// TestOrchestratorActionCheckRefusesAnActionWithoutItsNode checks that Check refuses a retry_node action that names no node,
// with the line naming the node field.
func TestOrchestratorActionCheckRefusesAnActionWithoutItsNode(t *testing.T) {
	t.Parallel()
	ret := Return{Actions: []EngineAction{{Kind: store.ActionRetryNode, Reason: "the node is parked"}}}
	checkLines(t, checkPlan(ret, nil), `actions[0] "retry_node" node: empty`)
}

// TestOrchestratorActionIsCarriedOutByTheNextPass checks that a turn's return stores its action, and that the next
// pass carries the action out: the open task ends as a gap, and the action is recorded as a decision that holds the
// planner's reason.
func TestOrchestratorActionIsCarriedOutByTheNextPass(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	steps := newFakeSteps()
	var reads atomic.Int64
	runner := New(runnerConfig(s, steps, agentReturning(runnerAgent, nil, &reads)))
	t.Cleanup(func() {
		cancel()
		runner.WaitTurns()
	})

	// validPlan with one more field: an action that fails task 1, the task validPlan plans.
	failTaskPlan := strings.Replace(validPlan, `"outcome":"work"}`,
		`"actions":[{"kind":"fail_task","args":"{\"task\":1}",`+
			`"reason":"the build cannot reach the store"}],"outcome":"work"}`, 1)
	turn, err := s.ClaimTurn(ctx, runnerEpicID, claimedAt())
	if err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	if err = runner.complete(ctx, runnerEpicID, turn.Seq, store.StepRow{Result: failTaskPlan}); err != nil {
		t.Fatalf("complete turn 1: %v", err)
	}
	before := epicOf(t, s).Tasks[0].Build
	runner.Pass(ctx)

	epic := epicOf(t, s)
	task := epic.Tasks[0]
	if task.Status != store.TaskGap || task.Build.Attempt != store.RungOf(before) {
		t.Errorf("task 1 after the pass = status %q attempt %d, want gap at attempt %d",
			task.Status, task.Build.Attempt, store.RungOf(before))
	}
	if n := len(task.Rungs); n == 0 || task.Rungs[n-1].Outcome != store.RungGapped {
		t.Errorf("rungs of task 1 after the pass = %+v, want the try it was on ended as a gap", task.Rungs)
	}
	want := []store.EpicDecision{{
		Seq: 1, ID: "action-1-1", Text: "planner fail task 1: the build cannot reach the store", Time: claimedAt(),
		Maker: store.Maker{By: store.MakerOrreryd},
	}}
	if !reflect.DeepEqual(epic.Decisions, want) {
		t.Errorf("decisions after the pass = %+v, want %+v", epic.Decisions, want)
	}
}

// TestOrchestratorActionCloseStopsTheRunningStep checks that a close action the next pass carries out ends the running
// turn, and stops the step that turn runs through Steps.Stop off the pass, so the stop does not run on the pass's
// context.
func TestOrchestratorActionCloseStopsTheRunningStep(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	steps := &stopMarkSteps{fakeSteps: newFakeSteps()}
	var reads atomic.Int64
	runner := New(runnerConfig(s, steps, agentReturning(runnerAgent, nil, &reads)))

	first, err := s.ClaimTurn(ctx, runnerEpicID, claimedAt())
	if err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	if err = runner.complete(ctx, runnerEpicID, first.Seq, store.StepRow{Result: closeActionPlan}); err != nil {
		t.Fatalf("complete turn 1: %v", err)
	}
	// A second trigger lets turn 2 run while the close is still pending, since the pass carries actions out first.
	if err = s.EndNodesWaking(ctx, runnerEpicID, nil,
		store.NodeTrigger{ID: "answer-close", Cause: "a trigger after the close"}, claimedAt()); err != nil {
		t.Fatalf("EndNodesWaking: %v", err)
	}
	second, err := s.ClaimTurn(ctx, runnerEpicID, claimedAt())
	if err != nil {
		t.Fatalf("ClaimTurn of turn 2: %v", err)
	}
	stepID, err := steps.Start(ctx, enginehost.StepStart{Epic: runnerEpicID})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err = s.SetTurnStep(ctx, runnerEpicID, second.Seq, stepID); err != nil {
		t.Fatalf("SetTurnStep: %v", err)
	}

	runner.Pass(hostexec.WithPass(ctx))
	// The stop runs off the pass, so Pass returns before it: WaitTurns waits until the stop has returned.
	runner.WaitTurns()
	if got, want := steps.stopCalls(), []string{stepID}; !reflect.DeepEqual(got, want) {
		t.Errorf("stopped steps = %q, want %q", got, want)
	}
	if steps.marked.Load() {
		t.Errorf("the close's stop ran on the pass's context, want it off the pass")
	}
}
