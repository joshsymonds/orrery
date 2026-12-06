package build

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestReturnQuestionStartsTheOrchestrator: an implementer return that asks a question is a request whatever its
// status. A done return is not guarded, and a needs_context return that names a file the task does not own is not
// granted it. Each moves the build to orchestrate on its implementer's step, and the orchestrator it starts is given
// the question on a line of its own.
func TestReturnQuestionStartsTheOrchestrator(t *testing.T) {
	t.Parallel()
	const question = "should the wake keep its order, or may the order change?"
	for _, tc := range []struct {
		name, end, status, result string
	}{
		{
			name: "done", end: endDone, status: "done",
			result: `{"status":"done","summary":"stopped to ask","question":"` + question + `"}`,
		},
		{
			name: "needs_context", end: endReturned, status: statusNeedsContext,
			result: `{"status":"needs_context","summary":"stopped to ask",` +
				`"needs_files":["internal/other/a.go"],"question":"` + question + `"}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newPassFixture(t)
			f.writeRoles("orchestrator = \"" + orchAgent + "\"\nplanner = \"" + plannerAgent + "\"\n")
			guardStartImplementer(f)
			step := passStep(StageImplement, 1, 0)
			f.steps.rows[step] = store.StepRow{
				ID: step, End: tc.end, Status: tc.status, Result: tc.result,
				Workspace: ImplementWorktree(f.stateDir, passEpic, store.EpicTask{Seq: 1}), Schema: ImplementerSchema,
			}
			f.pass()
			build := f.task().Build
			if build.Stage != StageOrchestrate || build.Step != step {
				t.Fatalf("build stage %q step %q, want orchestrate on %s", build.Stage, build.Step, step)
			}
			start := f.lastStart()
			if start.ID != orchID(0, 0) {
				t.Fatalf("last start %s, want the orchestrator %s", start.ID, orchID(0, 0))
			}
			if want := "\nQuestion: " + question + "\n"; !strings.Contains(start.Prompt, want) {
				t.Errorf("orchestrator prompt lacks the question on a line of its own, %q:\n%s", want, start.Prompt)
			}
		})
	}
}

// TestReturnQuestionAbsentDecidesNothingNew: a done return with no question is guarded as it is today. Its commit
// passes the guard, the build moves to green at it, and no orchestrator step starts.
func TestReturnQuestionAbsentDecidesNothingNew(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	f.writeRoles("orchestrator = \"" + orchAgent + "\"\nplanner = \"" + plannerAgent + "\"\n")
	guardStartImplementer(f)
	worktree := f.addTaskWorktree(passStep(StageImplement, 1, 0))
	commit := guardCommitFiles(t, worktree, map[string]string{"thing.go": "package thing\n"})
	step := passStep(StageImplement, 1, 0)
	result := `{"status":"done","summary":"done","commit":"` + commit + `"}`
	f.steps.rows[step] = store.StepRow{
		ID: step, End: endDone, Status: "done", Result: result,
		Workspace: f.steps.rows[step].Workspace, Schema: ImplementerSchema,
	}
	f.pass()
	f.expectGreenAt(commit)
	for _, start := range f.steps.starts {
		if start.Schema == OrchestratorSchema {
			t.Errorf("orchestrator step %s started for a done return with no question", start.ID)
		}
	}
}
