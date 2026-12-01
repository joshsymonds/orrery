package build

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// The tests in this file show that a task's tries are the information its orchestrator decides on, not a count that
// ends it: a task is never set to a gap or held for its try number, and each turn sees every earlier try in order. The
// epic, task, steps and tries they use are invented: each failure has its own cause, gate, step and tree.

// ladderInfoAttemptAgent is the attempt agent the role file of the writer tests names.
const ladderInfoAttemptAgent = "claude-attempt"

// ladderInfoCause returns the cause of failure i of the invented epic's task: each failure has its own.
func ladderInfoCause(i int) string {
	return fmt.Sprintf("returned blocked: invented failure %d names its own cause", i)
}

// ladderInfoTree returns the tree failure i of the invented epic's task ran against.
func ladderInfoTree(i int) string {
	return fmt.Sprintf("tree-%02d", i)
}

// ladderInfoGate returns the gate failure i of the invented epic's task failed at, one of three.
func ladderInfoGate(i int) string {
	return []string{"lint", "security", "tests"}[i%3]
}

// ladderInfoTurn runs the orchestrate turn that follows task 1's failed try: the pass starts the orchestrator, and the
// prompt it is given is returned.
func ladderInfoTurn(f *passFixture) string {
	f.t.Helper()
	before := len(f.steps.starts)
	f.pass()
	if len(f.steps.starts) == before {
		f.t.Fatal("the pass after the failed try started no orchestrator turn")
	}
	return f.lastStart().Prompt
}

// ladderInfoDecide has the orchestrator of the turn return rerun with writer, and the pass starts the try after it.
func ladderInfoDecide(f *passFixture, writer string) {
	f.t.Helper()
	build := f.task().Build
	id := StepID(unitScope(passEpic, f.task()), 1, StageOrchestrate, build.Attempt, build.Rerun, build.Decisions, 0)
	f.endOrchestrator(id, orchReturn(f.t, map[string]any{
		"decision": "rerun", "writer": writer, "reason": "the next try runs under the same spec",
	}))
	f.pass()
}

// ladderInfoTriesSection returns the Tries section of prompt: the lines from its heading to the next section, or to the
// end of the prompt when it is the last section.
func ladderInfoTriesSection(t *testing.T, prompt string) string {
	t.Helper()
	start := strings.Index(prompt, "## Tries\n")
	if start < 0 {
		t.Fatalf("prompt has no Tries section:\n%s", prompt)
	}
	section := prompt[start+len("## Tries\n"):]
	if end := strings.Index(section, "\n## "); end >= 0 {
		section = section[:end]
	}
	return section
}

// ladderInfoCheckTries fails the test unless the Tries section of prompt lists tries 1 through n in order, each of kind
// attempt with the failure that moved the task onto the next try, and each ended try with its reason and tree.
func ladderInfoCheckTries(t *testing.T, prompt string, n int) {
	t.Helper()
	section := ladderInfoTriesSection(t, prompt)
	last := -1
	for k := 1; k <= n; k++ {
		head := fmt.Sprintf("- try %d, kind %s", k, store.RungAttempt)
		at := strings.Index(section, head)
		if at < 0 || at < last {
			t.Fatalf("Tries lists %q at %d after %d, want try %d in order:\n%s", head, at, last, k, section)
		}
		last = at
		if k > 1 {
			moved := fmt.Sprintf("  moved by unit: cause: %s; gate: %s; assertion: ; step: %s",
				ladderInfoCause(k-1), ladderInfoGate(k-1), passStep(StageImplement, int64(k-1), 0))
			if !strings.Contains(section, moved) {
				t.Errorf("Tries lacks %q, the failure that moved the task onto try %d:\n%s", moved, k, section)
			}
		}
		ended := fmt.Sprintf("  outcome: failed; reason: %s; tree: %s", ladderInfoCause(k), ladderInfoTree(k))
		if !strings.Contains(section, ended) {
			t.Errorf("Tries lacks %q, the end of try %d:\n%s", ended, k, section)
		}
	}
}

// ladderInfoRunTries runs n failed tries of task 1 of a fresh fixture, each followed by its orchestrator turn, which
// decides the next try as an implementer's rerun: every turn's prompt lists the tries so far, and the task is never
// gapped or held for its try number.
func ladderInfoRunTries(t *testing.T, n int) {
	t.Helper()
	f := newPassFixture(t)
	f.writeRoles("orchestrator = \"" + orchAgent + "\"\nplanner = \"" + plannerAgent + "\"\n")
	f.setBuild(store.TaskBuild{Stage: StageImplement, Base: f.base, Attempt: 1, Revision: f.base})
	for i := 1; i <= n; i++ {
		stored := f.task().Build
		stored.Step = passStep(StageImplement, int64(i), 0)
		f.setBuild(stored)
		task := f.task()
		action := Action{
			Kind: ActFail, Reason: ladderInfoCause(i),
			Move: store.RungMove{MovedBy: store.MovedByUnit, Gate: ladderInfoGate(i)},
		}
		if !f.runner.execute(f.ctx, f.epic(), View{Epic: passEpic, Task: task, Tree: ladderInfoTree(i)}, action) {
			t.Fatalf("failure %d: the try was not ended", i)
		}
		ladderClimbEndedAt(f, int64(i))
		prompt := ladderInfoTurn(f)
		ladderInfoCheckTries(t, prompt, i)
		if task := f.task(); task.Status != taskOpen || task.Build.Held != "" {
			t.Fatalf("after failure %d the task is %q held %q, want open and not held: no try number ends it",
				i, task.Status, task.Build.Held)
		}
		if got := f.pendingTriggers(); slices.Contains(got, "T1-gap") {
			t.Fatalf("after failure %d the pending triggers %v name a gap, want none", i, got)
		}
		if i < n {
			ladderInfoDecide(f, writerImplementer)
			if build := f.task().Build; build.Attempt != int64(i+1) || build.Stage != StageImplement {
				t.Fatalf("after the rerun the build is %+v, want implement on try %d", build, i+1)
			}
		}
	}
	for _, rung := range f.task().Rungs {
		if rung.Outcome == store.RungGapped {
			t.Errorf("rung %d ended as a gap, want no try ended by a gap", rung.Rung)
		}
	}
}

// TestLadderIsInformationSixEightAndTenFailures: six, eight and ten failures with different causes each end their try,
// and each is followed by an orchestrator turn whose Tries section lists the earlier tries in order, with their causes,
// gates, steps and trees, while the task stays open and unheld.
func TestLadderIsInformationSixEightAndTenFailures(t *testing.T) {
	t.Parallel()
	for _, n := range []int{6, 8, 10} {
		t.Run(fmt.Sprintf("%d failures", n), func(t *testing.T) {
			t.Parallel()
			ladderInfoRunTries(t, n)
		})
	}
}

// TestLadderIsInformationFailAndCannotMeetParkForThePlanner: a fail or a cannot_meet decision ends the try with its cause,
// holds the task parked for the planner with that cause as the reason, and starts no try after it.
func TestLadderIsInformationFailAndCannotMeetParkForThePlanner(t *testing.T) {
	t.Parallel()
	for _, decision := range []string{"fail", "cannot_meet"} {
		t.Run(decision, func(t *testing.T) {
			t.Parallel()
			f := newRequestFixture(t)
			const cause = "the invented spec asks for two fields that cannot both hold"
			f.endOrchestrator(orchID(0, 0), orchReturn(t, map[string]any{
				"decision": decision, "failure": cause, "reason": "the planner decides the task",
			}))
			f.pass()
			task := f.task()
			if task.Build.Attempt != 1 || task.Build.Held != HeldParked || task.Build.Failure != cause {
				t.Errorf("build = %+v, want try 1 ended and held parked with the cause", task.Build)
			}
			if epic := f.epic(); epic.ParkClass != store.ParkClassTask || !strings.Contains(epic.Parked, cause) {
				t.Errorf("epic park = %q class %q, want a task park with the cause", epic.Parked, epic.ParkClass)
			}
			if len(task.Rungs) != 1 || task.Rungs[0].Outcome != store.RungFailed {
				t.Errorf("rungs = %+v, want only try 1, ended failed", task.Rungs)
			}
		})
	}
}

// TestLadderIsInformationWriterOrchestratorRunsAttemptAgent: a rerun the orchestrator writes starts the next try as an
// orchestrator's try, which the attempt agent runs, while a rerun the implementer writes runs the implementer's agent.
func TestLadderIsInformationWriterOrchestratorRunsAttemptAgent(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	f.writeRoles("attempt = \"" + ladderInfoAttemptAgent + "\"\norchestrator = \"" + orchAgent + "\"\nplanner = \"" +
		plannerAgent + "\"\n")
	f.setBuild(store.TaskBuild{Stage: StageImplement, Base: f.base, Attempt: 1, Revision: f.base})
	ladderClimbExecute(f, Action{Kind: ActFail, Reason: ladderInfoCause(1)})
	ladderInfoTurn(f)
	ladderInfoDecide(f, writerOrchestrator)
	if got := f.lastStart(); got.ID != passStep(StageImplement, 2, 0) || got.Agent != ladderInfoAttemptAgent {
		t.Fatalf("last start %s under %q, want try 2 under the attempt agent %q", got.ID, got.Agent,
			ladderInfoAttemptAgent)
	}
	if rungs := f.task().Rungs; len(rungs) != 2 || rungs[1].Kind != store.RungOrchestrator {
		t.Errorf("rungs = %+v, want try 2 stored as an orchestrator's try", rungs)
	}
}

// TestLadderIsInformationSourceDeclaresNoRungConstants: the store's task ladder declares no OrchestratorRung,
// ApproachRung, LastRung or GapRung: no fixed try number decides a failing task.
func TestLadderIsInformationSourceDeclaresNoRungConstants(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "../store/taskladder.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse taskladder.go: %v", err)
	}
	banned := []string{"OrchestratorRung", "ApproachRung", "LastRung", "GapRung"}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range gen.Specs {
			value, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for _, name := range value.Names {
				if slices.Contains(banned, name.Name) {
					t.Errorf("taskladder.go declares %s at %s, want no fixed rung",
						name.Name, fset.Position(name.Pos()))
				}
			}
		}
	}
}
