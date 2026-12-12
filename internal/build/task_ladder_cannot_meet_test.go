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
	task := store.ChangeTask{Seq: 3, Files: []string{"a.go"}, Status: taskOpen}
	check := OrchestratorCheck(task, []Peer{{Task: task}}, recoveryRoles())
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
			if got := check(t.Context(), json.RawMessage(orchReturn(t, fields))); !reflect.DeepEqual(got, c.want) {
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
