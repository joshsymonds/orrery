package build

import (
	"encoding/json"
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// ladderCannotMeetFailure is the failure the cannot_meet returns of these tests name.
const ladderCannotMeetFailure = "the deliverable adds the field to a.go, but the task's files cannot hold the call"

// ladderCannotMeetReason is the reason the cannot_meet returns of these tests give.
const ladderCannotMeetReason = "the spec's files and deliverable contradict each other"

// ladderCannotMeetView returns the view of task 3 at orchestrate, at attempt, with decisions made, whose orchestrator
// returned cannot_meet with ladderCannotMeetFailure and needs_files b.go.
func ladderCannotMeetView(t *testing.T, attempt, decisions int64) View {
	t.Helper()
	view := orchView(decisions, orchDone(orchReturn(t, map[string]any{
		"decision": "cannot_meet", "failure": ladderCannotMeetFailure, "reason": ladderCannotMeetReason,
		"needs_files": []string{"b.go"},
	})))
	view.Task.Build.Attempt = attempt
	return view
}

// TestTaskLadderCannotMeetShape: a done cannot_meet with a failure passes the orchestrator's check, and one with a
// blank failure, or with a version, after_tasks or question, is refused with its exact line.
func TestTaskLadderCannotMeetShape(t *testing.T) {
	t.Parallel()
	task := store.EpicTask{Seq: 3, Files: []string{"a.go"}, Status: taskOpen}
	check := OrchestratorCheck(task, []Peer{{Task: task}})
	cases := []struct {
		name   string
		fields map[string]any
		want   []string
	}{
		{
			"a cannot_meet with a failure passes",
			map[string]any{"failure": ladderCannotMeetFailure, "needs_files": []string{"b.go"}},
			nil,
		},
		{
			"a cannot_meet with no failure is refused",
			map[string]any{"failure": ""},
			[]string{"failure: empty"},
		},
		{
			"a cannot_meet with a version is refused",
			map[string]any{"failure": ladderCannotMeetFailure, "version": versionWith(map[string]any{
				"changed": []string{"gate"}, "gate": "check",
			})},
			[]string{"version: not empty on cannot_meet"},
		},
		{
			"a cannot_meet with after_tasks is refused",
			map[string]any{"failure": ladderCannotMeetFailure, "after_tasks": []int64{2}},
			[]string{"after_tasks: not empty on cannot_meet"},
		},
		{
			"a cannot_meet with a question is refused",
			map[string]any{"failure": ladderCannotMeetFailure, "question": askQuestion()},
			[]string{"question: not empty on cannot_meet"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			fields := map[string]any{"decision": "cannot_meet"}
			maps.Copy(fields, c.fields)
			if got := check(json.RawMessage(orchReturn(t, fields))); !reflect.DeepEqual(got, c.want) {
				t.Errorf("check = %q, want %q", got, c.want)
			}
		})
	}
}

// TestTaskLadderCannotMeetSkipsToRecarve: a cannot_meet on any try is a fail that ends the try and hands the task to the
// planner, with no approach try to climb to: the action names the cannot_meet move, its failure, its needs files and its
// decision, and parks the task with the cause. A fail decision names fail_decision and parks the same way.
func TestTaskLadderCannotMeetSkipsToRecarve(t *testing.T) {
	t.Parallel()
	got := Decide(ladderCannotMeetView(t, 1, 0))
	if !strings.Contains(got.Park, ladderCannotMeetFailure) {
		t.Fatalf("cannot_meet park = %q, want the failure it names", got.Park)
	}
	got.Park = ""
	want := Action{
		Kind: ActFail, Reason: ladderCannotMeetFailure, NeedsFiles: []string{"b.go"},
		Decision: &store.TaskDecision{ID: "T3-request-1", Text: "T3 cannot_meet: " + ladderCannotMeetReason},
		Move:     store.RungMove{MovedBy: store.MovedByCannotMeet},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("cannot_meet on attempt 1 = %+v, want %+v", got, want)
	}
	for _, attempt := range []int64{2, 3, 4} {
		if move := Decide(ladderCannotMeetView(t, attempt, 0)).Move; !reflect.DeepEqual(move,
			store.RungMove{MovedBy: store.MovedByCannotMeet}) {
			t.Errorf("cannot_meet on attempt %d moves %+v, want cannot_meet", attempt, move)
		}
	}
	fail := orchView(0, orchDone(orchReturn(t, map[string]any{
		"decision": "fail", "failure": ladderCannotMeetFailure,
	})))
	if move := Decide(fail).Move; !reflect.DeepEqual(move, store.RungMove{MovedBy: store.MovedByFailDecision}) {
		t.Errorf("fail decision on attempt 1 moves %+v, want fail_decision", move)
	}
}

// TestTaskLadderCannotMeetPassParksForPlanner: an orchestrator's cannot_meet on task 1 at attempt 1 ends the try, with
// the decision recorded, and parks the task for the planner: the try's row ends failed with the stored failure as its
// reason, no try after it is written, the build holds parked, and the epic parks with the cause.
func TestTaskLadderCannotMeetPassParksForPlanner(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	f.endOrchestrator(orchID(0, 0), orchReturn(t, map[string]any{
		"decision": "cannot_meet", "failure": ladderCannotMeetFailure, "reason": ladderCannotMeetReason,
	}))
	ladderClimbBefore(f, 1)
	f.pass()
	task := f.task()
	if task.Status != taskOpen || task.Build.Attempt != 1 || task.Build.Held != HeldParked {
		t.Fatalf("task status %q build %+v, want open on attempt 1, held parked", task.Status, task.Build)
	}
	want := []store.TaskRung{
		{
			Rung: 1, Kind: store.RungAttempt, Created: passClock(), Outcome: store.RungFailed,
			Reason: ladderCannotMeetFailure, Ended: passClock(),
		},
	}
	if len(task.Rungs) != 1 || task.Rungs[0].Tree == "" {
		t.Fatalf("rungs = %+v, want try 1 with the tree it ended on", task.Rungs)
	}
	want[0].Tree = task.Rungs[0].Tree
	if !reflect.DeepEqual(task.Rungs, want) {
		t.Errorf("rungs:\n got %+v\nwant %+v", task.Rungs, want)
	}
	if park := f.epic(); park.Parked == "" || park.ParkClass != store.ParkClassTask ||
		!strings.Contains(park.Parked, ladderCannotMeetFailure) {
		t.Errorf("epic park = %q class %q, want a task park with the cause", park.Parked, park.ParkClass)
	}
	decisions := f.epic().Decisions
	wantText := "T1 cannot_meet: " + ladderCannotMeetReason
	if n := len(decisions); n == 0 || decisions[n-1].ID != "T1-request-1" || decisions[n-1].Text != wantText {
		t.Errorf("decisions = %+v, want T1-request-1 recording %q last", decisions, wantText)
	}
}
