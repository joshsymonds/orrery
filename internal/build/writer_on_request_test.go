package build

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// writerOnRequestDecide has the orchestrator of task 1's request return rerun with writer, and the pass carries it out.
func writerOnRequestDecide(f *passFixture, writer string) {
	f.t.Helper()
	f.endOrchestrator(orchID(0, 0), orchReturn(f.t, map[string]any{
		"decision": "rerun", "writer": writer, "reason": "the spec is settled and the implementer keeps stopping on it",
	}))
	f.pass()
}

// TestWriterOnRequestOrchestratorStartsAnOrchestratorTry: a rerun on a request whose writer is the orchestrator ends the
// implementer's open try with the request's failure as its cause, moved by unit, and starts the next try as an
// orchestrator's try under the selected writer in the same worktree.
func TestWriterOnRequestOrchestratorStartsAnOrchestratorTry(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	f.writeRoles(recoveryProfile, orchAgent, plannerAgent)
	writerOnRequestDecide(f, recoveryProfile)

	task := f.task()
	if task.Writer != recoveryProfile ||
		task.WriterReason != "the spec is settled and the implementer keeps stopping on it" ||
		task.PlannedWriter != "" {
		t.Fatalf("wrong stored writer %q (%q); planned %q", task.Writer, task.WriterReason, task.PlannedWriter)
	}
	if task.Build.Attempt != 2 {
		t.Fatalf("build on try %d, want try 2 after the request's try ended", task.Build.Attempt)
	}
	cause := "returned blocked: the spec does not say which field"
	if len(task.Rungs) != 2 {
		t.Fatalf("rungs = %+v, want the implementer's try 1 and the orchestrator's try 2", task.Rungs)
	}
	if ended := task.Rungs[0]; ended.Outcome != store.RungFailed || ended.Reason != cause {
		t.Errorf("try 1 = %+v, want the implementer's try ended failed with cause %q", ended, cause)
	}
	if next := task.Rungs[1]; next.Kind != store.RungOrchestrator || next.MovedBy != store.MovedByUnit ||
		next.Cause != cause {
		t.Errorf("try 2 = %+v, want an orchestrator's try moved by unit with cause %q", next, cause)
	}
	start := f.lastStart()
	if start.ID != passStep(StageImplement, 2, 0) || start.Agent != recoveryProfile {
		t.Fatalf("last start %s under %q, want try 2 under the selected writer %q", start.ID, start.Agent,
			recoveryProfile)
	}
	if want := ImplementWorktree(f.stateDir, passEpic, store.ChangeTask{Seq: 1}); start.Workspace != want {
		t.Errorf("start Workspace = %s, want the task's implement worktree %s, its work kept", start.Workspace, want)
	}
}

// TestWriterOnRequestImplementerDecidesAsToday: a rerun on a request whose writer is the implementer keeps the try open
// and reruns the implementer in the same try, as a request's rerun always has.
func TestWriterOnRequestImplementerDecidesAsToday(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	before := len(f.task().Rungs)
	writerOnRequestDecide(f, writerImplementer)

	task := f.task()
	if task.Build.Stage != StageImplement || task.Build.Attempt != 1 || task.Build.Rerun != 1 {
		t.Errorf("build at stage %q, try %d, rerun %d, want implement on try 1 at rerun 1",
			task.Build.Stage, task.Build.Attempt, task.Build.Rerun)
	}
	if got := len(task.Rungs); got != before {
		t.Errorf("rungs = %d, want %d: the request's try stays open", got, before)
	}
	if start := f.lastStart(); start.ID != passStep(StageImplement, 1, 1) || start.Agent != "implementer" {
		t.Errorf("last start %s under %q, want the implementer on try 1 at rerun 1 under its own agent",
			start.ID, start.Agent)
	}
}

// TestWriterOnRequestRoleText: the role text says a request may be handed to an orchestrator-written try, and when that
// fits, and no longer limits a request's writer to the implementer.
func TestWriterOnRequestRoleText(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		"A request may be handed to a different writer profile, which ends the current try.",
		"It fits when the spec is settled and the implementer keeps stopping on the same obstacle, or the change needs " +
			"a stronger writer, and the reason says why.",
	} {
		if !strings.Contains(OrchestratorRole, want) {
			t.Errorf("orchestrator role does not say %q", want)
		}
	}
	const old = "A request's writer is implementer, which is the only writer a request's decision may name"
	if strings.Contains(OrchestratorRole, old) {
		t.Errorf("orchestrator role still limits a request's writer: %q", old)
	}
}
