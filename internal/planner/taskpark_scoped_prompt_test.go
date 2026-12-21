package planner

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// twoParkedTasksEpic is syntheticEpic with two more tasks, T2 and T3, each parked as a task park: T2 by a gate's failure
// and T3 by its guard. Each reason runs to a second line that the Tasks section does not show, and each wake is a trigger
// of its own.
func twoParkedTasksEpic() store.ChangeRow {
	epic := syntheticEpic()
	epic.Tasks = append(epic.Tasks,
		store.ChangeTask{
			Seq: 2, Turn: 1, Title: "parse the trigger", Status: "open",
			Park: store.TaskPark{
				Class:  store.ParkClassTask,
				Reason: "the build parked on its gate: exit 1\nthe check output follows",
				Wake:   "park4",
			},
		},
		store.ChangeTask{
			Seq: 3, Turn: 1, Title: "render the chain", Status: "open",
			Park: store.TaskPark{
				Class:  store.ParkClassTask,
				Reason: "the build parked on its guard\nthe refused file follows",
				Wake:   "park5",
			},
		},
	)
	return epic
}

// TestTaskParkScopedPromptTellsTwoParkedTasksApart checks that the Tasks section gives each parked task its own line,
// which says it is parked, its class, its wake trigger and the first line of its reason, and that a task with no park
// keeps its plain head line.
func TestTaskParkScopedPromptTellsTwoParkedTasksApart(t *testing.T) {
	t.Parallel()
	prompt, err := Prompt(
		twoParkedTasksEpic(), 2, syntheticTriggers(), nil, nil, Held{At: claimedAt()}, store.ParkHistory{},
	)
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	inOrder(t, prompt,
		"## Tasks\n",
		"- T1 [open] a task\n",
		"- T2 [open] parse the trigger parked (class task, wake park4): the build parked on its gate: exit 1\n",
		"- T3 [open] render the chain parked (class task, wake park5): the build parked on its guard\n",
		"## Unclaimed requirements\n",
	)
}

// TestTaskParkScopedPromptChainPerTask checks that a turn whose epic holds two task parks has a Park chain section for
// each parked task, headed with its T<n>, and that the section holds the chain of that task's own park row. Task T1 is
// parked twice, so its chain lists its first park, and T2's park starts its own chain. The epic holds no planner park, so
// the epic's own Park chain section is absent.
func TestTaskParkScopedPromptChainPerTask(t *testing.T) {
	t.Parallel()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	planTwoTasks(t, s)
	parkTask(t, s, 1, "first park reason", claimedAt().Add(time.Minute))
	parkTask(t, s, 1, "second park reason", claimedAt().Add(2*time.Minute))
	parkTask(t, s, 2, "the render parked", claimedAt().Add(3*time.Minute))

	prompt := plannerPrompt(t, s)
	inOrder(t, prompt,
		"## Triggers\n",
		"## Park chain T1\nPark: second park reason\nClass: task\n"+
			"Earlier parks on this chain:\n- first park reason\n",
		"## Park chain T2\nPark: the render parked\nClass: task\nThis park starts its chain.\n",
		"## Spent lines\n",
	)
	if strings.Contains(prompt, "## Park chain\n") {
		t.Errorf("prompt of an epic with no planner park has the epic's Park chain section:\n%s", prompt)
	}
}

// TestTaskParkScopedPromptRoleNamesRetryTask checks that the role text every planner prompt opens with names retry_task
// and its args, and says what retry_task does with them: it releases the park of that task and no other.
func TestTaskParkScopedPromptRoleNamesRetryTask(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	const description = `retry_task {"task": <number>} releases the park of the task it names and no other`
	if !strings.Contains(role, description) {
		t.Errorf("role text does not say %q", description)
	}
	prompt := promptOf(t, syntheticEpic(), 2, syntheticTriggers())
	if !strings.HasPrefix(prompt, strings.TrimRight(brief, "\n")) {
		t.Errorf("prompt does not open with the role text that says %q", description)
	}
}

// retryTaskAction returns a retry_task action that releases the park of task seq.
func retryTaskAction(seq int) string {
	return fmt.Sprintf(`{"kind":"retry_task","args":"{\"task\":%d}","reason":"the build's cause is gone"}`, seq)
}

// TestTaskParkScopedPromptTurnMustAnswerWokenTaskPark checks the return check of a turn that a task park's wake trigger
// woke: a return with no action is refused, naming the woken task, and so is one whose action names another task. A
// return whose retry_task names the woken task is not refused, nor is a return with a question.
func TestTaskParkScopedPromptTurnMustAnswerWokenTaskPark(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	planTwoTasks(t, s)
	parkTask(t, s, 1, "the build parked on its gate\nthe check output follows", claimedAt().Add(time.Minute))
	steps := parkSteps{fakeSteps: newFakeSteps(), result: parkReturn("", retryAction)}
	var reads atomic.Int64
	runner := New(runnerConfig(s, steps, agentReturning(runnerAgent, nil, &reads)))

	runner.Pass(ctx)
	runner.WaitTurns()
	starts := steps.started()
	if len(starts) != 1 {
		t.Fatalf("steps started = %d, want 1", len(starts))
	}
	check := starts[0].ReturnCheck
	const want = "actions: task T1 is parked (task: the build parked on its gate); return retry_task, fail_task, " +
		"send_back, change_approach or split for T1, a wait, or a catastrophe question"
	if got := check(t.Context(), json.RawMessage(waitReturn(""))); !slices.Equal(got, []string{want}) {
		t.Errorf("return check of a return with no action = %q, want %q", got, []string{want})
	}
	if got := check(t.Context(), json.RawMessage(waitReturn(retryTaskAction(2)))); !slices.Equal(got, []string{want}) {
		t.Errorf("return check of a return whose retry_task names T2 = %q, want %q", got, []string{want})
	}
	if got := check(t.Context(), json.RawMessage(waitReturn(retryTaskAction(1)))); len(got) != 0 {
		t.Errorf("return check of a return whose retry_task names T1 = %q, want none", got)
	}
	if got := check(t.Context(), json.RawMessage(parkReturn(storeQuestion, ""))); len(got) != 0 {
		t.Errorf("return check of a return with a question = %q, want none", got)
	}
}

// TestTaskParkScopedPromptReadoptRefusesUnansweredTaskPark checks that the return check a re-adopted step of a turn a task
// park's wake trigger woke is restored with keeps the task refusal: a return with no action is refused naming the parked
// task, and a return whose retry_task names it is not.
func TestTaskParkScopedPromptReadoptRefusesUnansweredTaskPark(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	planTwoTasks(t, s)
	parkTask(t, s, 1, "the build parked on its gate\nthe check output follows", claimedAt().Add(time.Minute))
	turn, err := s.ClaimTurn(ctx, runnerEpicID, claimedAt())
	if err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	if err = s.SetTurnStep(ctx, runnerEpicID, turn.Seq, "step-1"); err != nil {
		t.Fatalf("SetTurnStep: %v", err)
	}

	check, err := ReadoptCheck(s, testResolver{})(ctx, store.StepRow{ID: "step-1"})
	if err != nil {
		t.Fatalf("ReadoptCheck: %v", err)
	}
	if check == nil {
		t.Fatal("ReadoptCheck of the woken turn's step = nil, want the plan check")
	}
	const want = "actions: task T1 is parked (task: the build parked on its gate); return retry_task, fail_task, " +
		"send_back, change_approach or split for T1, a wait, or a catastrophe question"
	if got := check(t.Context(), json.RawMessage(waitReturn(""))); !slices.Equal(got, []string{want}) {
		t.Errorf("re-adopted check of a return with no action = %q, want %q", got, []string{want})
	}
	if got := check(t.Context(), json.RawMessage(waitReturn(retryTaskAction(1)))); len(got) != 0 {
		t.Errorf("re-adopted check of a return whose retry_task names T1 = %q, want none", got)
	}
}

// planTwoTasks claims turn 1 of the runner epic and completes it with two open tasks, T1 and T2, on Requirements R1 and
// R2. Each task's build is unset, so a park of it holds the build as it is.
func planTwoTasks(t *testing.T, s *store.Store) {
	t.Helper()
	ctx := context.Background()
	turn, err := s.ClaimTurn(ctx, runnerEpicID, claimedAt())
	if err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	task := func(title, requirement string) store.EpicTaskInput {
		return store.EpicTaskInput{
			Title: title, Deliverable: "The " + title + " holds", Files: []string{title + ".go"},
			Requirements: []string{requirement}, Gate: "check",
			Evidence: evidence.Item{Capture: []string{"scripts/check"}, Limit: 60, Conclusion: "it holds", Judge: "j"},
		}
	}
	plan := store.PlannerTurnResult{
		Tasks:   []store.EpicTaskInput{task("parse", "R1"), task("render", "R2")},
		Outline: "two tasks", Outcome: "work",
	}
	if err = s.CompleteTurn(ctx, runnerEpicID, turn.Seq, plan, claimedAt()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
}

// parkTask parks task seq of the runner epic as a task park with reason at at. The task's build is unset before and
// after, so the park leaves it as it is.
func parkTask(t *testing.T, s *store.Store, seq int64, reason string, at time.Time) {
	t.Helper()
	if err := s.ParkTask(
		context.Background(), runnerEpicID, seq, store.TaskBuild{}, store.TaskBuild{}, store.ParkClassTask, reason, at,
	); err != nil {
		t.Fatalf("ParkTask of T%d: %v", seq, err)
	}
}
