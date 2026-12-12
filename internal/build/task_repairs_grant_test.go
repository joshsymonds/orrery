package build

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// declaredFiles returns the declared_files list of an implementer's return that declares each of paths, with a reason
// each, as JSON.
func declaredFiles(paths ...string) string {
	items := make([]string, 0, len(paths))
	for _, path := range paths {
		items = append(items, fmt.Sprintf(`{"path":%q,"reason":"the spec needs it"}`, path))
	}
	return "[" + strings.Join(items, ",") + "]"
}

// repairReturn returns the needs_context return of an implementer that declares the files declared lists, a JSON list
// of declared_files entries.
func repairReturn(declared string) string {
	return `{"status":"needs_context","summary":"the spec is short","declared_files":` + declared + `}`
}

// repairView returns the view of task 3, owning a.go, at orchestrate on an implementer step that ended needs_context
// declaring the files declared lists, with decisions made, whose orchestrator step is step.
func repairView(decisions int64, declared string, step *store.StepRow) View {
	task := store.ChangeTask{Seq: 3, Files: []string{"a.go"}, Status: taskOpen, Build: orchBuild(decisions)}
	return View{
		Epic: decideEpic, Task: task, Step: step, Peers: []Peer{{Task: task, State: Pending}},
		Returned: &store.StepRow{
			ID: orchImplStep, End: endReturned, Status: statusNeedsContext, Result: repairReturn(declared),
		},
	}
}

// TestTaskRepairsGrantLaterDecisionGrantsARefusedFile follows a file through three decisions. An orchestrator rerun
// refuses the file the implementer declared, which is recorded on the decision. The implementer's next return names it
// again, and that return is a request, since the task refused it. An orchestrator grant that adds the file then grants
// it, and the decision refuses nothing.
func TestTaskRepairsGrantLaterDecisionGrantsARefusedFile(t *testing.T) {
	t.Parallel()
	rerun := Decide(repairView(0, declaredFiles("b.go"), orchDone(orchReturn(t, map[string]any{"decision": "rerun"}))))
	if rerun.Kind != ActDecide || !reflect.DeepEqual(rerun.Decision.Refused, []string{"b.go"}) {
		t.Fatalf("rerun = %+v, want a decision refusing b.go", rerun)
	}

	t.Run("a file an orchestrator decision refused is not granted by rule on the next return", func(t *testing.T) {
		t.Parallel()
		next := owning(needsFilesView("needs_context", repairReturn(declaredFiles("b.go"))), "a.go")
		next.Task.Refused = rerun.Decision.Refused
		if got := Decide(next); got.Kind != ActMove {
			t.Errorf("next return of a refused file = %s, want a request to the orchestrator", got.Kind)
		}
	})
	t.Run("a later orchestrator decision that adds the refused file grants it", func(t *testing.T) {
		t.Parallel()
		grant := repairView(1, declaredFiles("b.go"), orchDone(orchReturn(t, map[string]any{
			"decision": "grant", "version": filesVersion("b.go"),
		})))
		grant.Task.Refused = rerun.Decision.Refused
		got := Decide(grant)
		if got.Kind != ActDecide || !reflect.DeepEqual(got.Version.Files, []string{"b.go"}) {
			t.Fatalf("grant = %s with version files %v, want a decision granting b.go", got.Kind, got.Version.Files)
		}
		if len(got.Decision.Refused) != 0 {
			t.Errorf("grant refused %v, want none", got.Decision.Refused)
		}
	})
}

// TestTaskRepairsGrantImplementerMessageNamesOnlyTheGrantedFiles checks the failure an orchestrator's decision on a
// needs_context request leaves the implementer: it names the files the decision's version granted, or says none were,
// and never a file the decision refused. The refused files are the ones the request declares and the version does not
// add.
func TestTaskRepairsGrantImplementerMessageNamesOnlyTheGrantedFiles(t *testing.T) {
	t.Parallel()
	grant := Decide(repairView(0, declaredFiles("b.go", "c.go"), orchDone(orchReturn(t, map[string]any{
		"decision": "grant", "version": filesVersion("b.go"),
	}))))
	if grant.Kind != ActDecide {
		t.Fatalf("grant = %s, want a decision", grant.Kind)
	}
	if want := "returned needs_context: the spec is short; the orchestrator granted b.go"; grant.Next.Failure != want {
		t.Errorf("failure after a grant = %q, want %q", grant.Next.Failure, want)
	}
	if want := []string{"c.go"}; !reflect.DeepEqual(grant.Decision.Refused, want) {
		t.Errorf("refused by a grant = %v, want %v", grant.Decision.Refused, want)
	}

	rerun := Decide(repairView(0, declaredFiles("b.go", "c.go"), orchDone(orchReturn(t, map[string]any{
		"decision": "rerun",
	}))))
	if rerun.Kind != ActDecide {
		t.Fatalf("rerun = %s, want a decision", rerun.Kind)
	}
	if want := "returned needs_context: the spec is short; the orchestrator granted none"; rerun.Next.Failure != want {
		t.Errorf("failure after a rerun = %q, want %q", rerun.Next.Failure, want)
	}
	if want := []string{"b.go", "c.go"}; !reflect.DeepEqual(rerun.Decision.Refused, want) {
		t.Errorf("refused by a rerun = %v, want %v", rerun.Decision.Refused, want)
	}
	if strings.Contains(grant.Next.Failure, "c.go") {
		t.Errorf("failure %q names the refused c.go", grant.Next.Failure)
	}
}
