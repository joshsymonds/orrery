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

// ladderInfoCheckTries fails the test unless the Tries section of prompt lists tries 1 through n in order, and each
// ended try with the failure that ended it: its gate and step, its cause as its reason, and its tree.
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
		ended := fmt.Sprintf("  ended by unit: gate: %s; step: %s", ladderInfoGate(k),
			passStep(StageImplement, int64(k), 0))
		if !strings.Contains(section, ended) {
			t.Errorf("Tries lacks %q, the failure that ended try %d:\n%s", ended, k, section)
		}
		outcome := fmt.Sprintf("  outcome: failed; reason: %s; tree: %s", ladderInfoCause(k), ladderInfoTree(k))
		if !strings.Contains(section, outcome) {
			t.Errorf("Tries lacks %q, the end of try %d:\n%s", outcome, k, section)
		}
	}
}

// ladderInfoCheckFailure fails the test unless, after failure n, the Tries section of prompt lists tries 1 through n in
// order, each with its cause, gate, step and tree; the task, as state read then, is open and not held; the pending
// triggers, as read then, name no gap; and no try ended as a gap.
func ladderInfoCheckFailure(t *testing.T, n int, prompt string, state store.EpicTask, pending []string) {
	t.Helper()
	ladderInfoCheckTries(t, prompt, n)
	if state.Status != taskOpen || state.Build.Held != "" {
		t.Fatalf("after failure %d the task is %q held %q, want open and not held: no try number ends it",
			n, state.Status, state.Build.Held)
	}
	if slices.Contains(pending, "T1-gap") {
		t.Fatalf("after failure %d the pending triggers %v name a gap, want none", n, pending)
	}
	for _, rung := range state.Rungs {
		if rung.Outcome == store.RungGapped {
			t.Errorf("after failure %d rung %d ended as a gap, want no try ended by a gap", n, rung.Rung)
		}
	}
}

// ladderInfoRunTries runs ten failed tries of task 1 of a fresh fixture, each with its own cause, gate, step and tree,
// and each followed by its orchestrator turn, which decides the next try as an implementer's rerun. After every failure
// the turn's Tries section, the task and the pending triggers are checked. The checks after failures 6, 8 and 10 run as
// named subtests, one per checkpoint. They are not parallel: the subtests share the fixture, which runs in turn.
func ladderInfoRunTries(t *testing.T) {
	t.Helper()
	const failures = 10
	f := newPassFixture(t)
	f.writeRoles("orchestrator = \"" + orchAgent + "\"\nplanner = \"" + plannerAgent + "\"\n")
	f.setBuild(store.TaskBuild{Stage: StageImplement, Base: f.base, Attempt: 1, Revision: f.base})
	for i := 1; i <= failures; i++ {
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
		state, pending := f.task(), f.pendingTriggers()
		check := func(t *testing.T) {
			t.Helper()
			ladderInfoCheckFailure(t, i, prompt, state, pending)
		}
		if slices.Contains([]int{6, 8, 10}, i) {
			t.Run(fmt.Sprintf("after %d failures", i), check)
		} else {
			check(t)
		}
		if i < failures {
			ladderInfoDecide(f, writerImplementer)
			if build := f.task().Build; build.Attempt != int64(i+1) || build.Stage != StageImplement {
				t.Fatalf("after the rerun the build is %+v, want implement on try %d", build, i+1)
			}
		}
	}
}

// TestLadderIsInformationSixEightAndTenFailures: ten failures with different causes each end their try, and each is
// followed by an orchestrator turn whose Tries section lists the earlier tries in order, with their causes, gates,
// steps and trees, while the task stays open and unheld. The checkpoints at six, eight and ten are named subtests. The
// test is not parallel: its subtests share one fixture and run in turn.
func TestLadderIsInformationSixEightAndTenFailures(t *testing.T) {
	ladderInfoRunTries(t)
}

// TestLadderIsInformationFailAndCannotMeetParkForThePlanner: a fail or a cannot_meet decision ends the try with its
// cause, holds the task parked for the planner with that cause as the reason, and starts no try after it. A cannot_meet
// also records its decision, with the reason it gives.
func TestLadderIsInformationFailAndCannotMeetParkForThePlanner(t *testing.T) {
	t.Parallel()
	for _, decision := range []string{"fail", "cannot_meet"} {
		t.Run(decision, func(t *testing.T) {
			t.Parallel()
			f := newRequestFixture(t)
			const cause = "the invented spec asks for two fields that cannot both hold"
			const reason = "the planner decides the task"
			f.endOrchestrator(orchID(0, 0), orchReturn(t, map[string]any{
				"decision": decision, "failure": cause, "reason": reason,
			}))
			f.pass()
			task := f.task()
			if task.Status != taskOpen || task.Build.Attempt != 1 || task.Build.Stage != StageOrchestrate ||
				task.Build.Held != HeldParked || task.Build.Failure != cause {
				t.Errorf("task status %q build = %+v, want open, try 1 ended at orchestrate and held parked "+
					"with the cause", task.Status, task.Build)
			}
			if epic := f.epic(); epic.ParkClass != store.ParkClassTask || !strings.Contains(epic.Parked, cause) {
				t.Errorf("epic park = %q class %q, want a task park with the cause", epic.Parked, epic.ParkClass)
			}
			if len(task.Rungs) != 1 {
				t.Fatalf("rungs = %+v, want only try 1", task.Rungs)
			}
			if rung := task.Rungs[0]; rung.Kind != store.RungAttempt || rung.Outcome != store.RungFailed ||
				rung.Reason != cause || rung.Tree == "" || !rung.Ended.Equal(passClock()) {
				t.Errorf("rung = %+v, want try 1 as an attempt, ended failed with the cause as its reason "+
					"on a tree, ended", rung)
			}
			if decision != "cannot_meet" {
				return
			}
			decisions := f.epic().Decisions
			wantText := "T1 cannot_meet: " + reason
			if n := len(decisions); n == 0 || decisions[n-1].ID != "T1-request-1" || decisions[n-1].Text != wantText {
				t.Errorf("decisions = %+v, want T1-request-1 recording %q last", decisions, wantText)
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
