package build

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

// orchAgent and plannerAgent are the roles the role files of the orchestrate pass tests define, and the agents their
// steps run under.
const (
	orchAgent    = "orchestrator"
	plannerAgent = "planner"
)

// writeRoles writes the fixture's role file with the implementer and verifier of newStartSetup and the roles named.
func (f *passFixture) writeRoles(names ...string) {
	f.t.Helper()
	writeTestRoles(f.t, f.getenv("XDG_CONFIG_HOME"), names...)
}

// orchID returns the derived id of task 1's orchestrator step at attempt 1, rerun and decisions.
func orchID(rerun, decisions int64) string {
	return StepID(passEpic, 1, StageOrchestrate, 1, rerun, decisions, 0)
}

// returnRequest ends task 1's implementer step at rerun as returned with status, its question or blocker and the
// files declared beyond its owned list, each with a reason, in its implement worktree.
func (f *passFixture) returnRequest(rerun int64, status, detail string, declared ...string) {
	f.t.Helper()
	files := make([]map[string]string, 0, len(declared))
	for _, path := range declared {
		files = append(files, map[string]string{"path": path, "reason": "needed by the request"})
	}
	field := "reason"
	if status == statusNeedsContext {
		field = "question"
	}
	ret, err := json.Marshal(map[string]any{"status": status, field: detail, "declared_files": files})
	if err != nil {
		f.t.Fatal(err)
	}
	id := StepID(passEpic, 1, StageImplement, 1, rerun, 0, 0)
	f.steps.rows[id] = store.StepRow{
		ID: id, End: endReturned, Status: status, Result: string(ret),
		Workspace: ImplementWorktree(f.stateDir, passEpic, store.ChangeTask{Seq: 1}), Schema: ImplementerSchema,
	}
}

// endOrchestrator ends the orchestrator step id done with the return ret.
func (f *passFixture) endOrchestrator(id, ret string) {
	f.steps.rows[id] = store.StepRow{ID: id, End: endDone, Status: statusDone, Result: ret, Schema: OrchestratorSchema}
}

// blockOrchestrator ends the orchestrator step id returned with a blocked return whose evidence is lack, as the engine
// ends a step whose return's status is not its done value.
func (f *passFixture) blockOrchestrator(id, lack string) {
	ret := orchReturn(f.t, map[string]any{"status": "blocked", "evidence": lack})
	f.steps.rows[id] = store.StepRow{
		ID: id, End: endReturned, Status: statusBlocked, Result: ret, Schema: OrchestratorSchema,
	}
}

// commitWork commits content to thing.go in task 1's implement worktree, as an implementer's run does.
func (f *passFixture) commitWork(content string) {
	f.t.Helper()
	worktree := ImplementWorktree(f.stateDir, passEpic, store.ChangeTask{Seq: 1})
	writeFile(f.t, filepath.Join(worktree, "thing.go"), content)
	buildRun(f.t, worktree, "add", "thing.go")
	buildRun(f.t, worktree, "commit", "-q", "-m", "work")
}

// startCount returns how many starts the fixture's steps recorded under id.
func (f *passFixture) startCount(id string) int {
	n := 0
	for _, start := range f.steps.starts {
		if start.ID == id {
			n++
		}
	}
	return n
}

// newRequestFixture returns a fixture whose task 1 has passed red, started its implementer, and returned blocked, with
// a role file naming the orchestrator, after one pass more: the build is at orchestrate and its orchestrator started.
func newRequestFixture(t *testing.T) *passFixture {
	t.Helper()
	f := newPassFixture(t)
	f.writeRoles(orchAgent, plannerAgent, recoveryProfile)
	guardStartImplementer(f)
	f.returnRequest(0, "blocked", "the spec does not say which field")
	f.pass()
	return f
}

func TestOrchestratePassStartsAReadOnlyStepAtTheBaseThatReadsTheWorktree(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	task := f.task()
	if task.Build.Stage != StageOrchestrate || task.Build.Step != passStep(StageImplement, 1, 0) {
		t.Fatalf(
			"build stage %q step %q, want orchestrate on the implementer's step",
			task.Build.Stage,
			task.Build.Step,
		)
	}
	start := f.lastStart()
	if start.ID != orchID(0, 0) || start.Agent != orchAgent || !start.ReadOnly || start.Revision != f.base ||
		start.Workspace != f.repo || start.Schema != OrchestratorSchema || start.ReturnCheck == nil ||
		start.DoneValue != "done" || start.Epic != passEpic || start.Task != "T1" {
		t.Fatalf("start = %+v, want a read-only orchestrator step at the base with its schema and check", start)
	}
	worktree := ImplementWorktree(f.stateDir, passEpic, store.ChangeTask{Seq: 1})
	for _, want := range []string{
		"\n## Writer profiles\n", recoveryProfile + " (chatgpt/astra, medium): whole features",
		"Current writer: implementer (no profile recorded)",
		strings.TrimRight(OrchestratorRole, "\n"), "\n## Contract\n", "\n## Decisions\n", "\n## Task\n",
		`plan_get {"change":"` + start.Epic + `"}`,
		"T1: Build the thing", "\n## Worktree\n", "Path: " + worktree, "Base: " + f.base, "Commits since the base: ", "\n## Tasks\n",
		"\n## Return\n", "Status: blocked", "the spec does not say which field", "\n## Gate\n",
		"Red at the base " + f.base, "\n## History\n", "Attempt 1, rerun 0, decisions 0",
	} {
		if !strings.Contains(start.Prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, start.Prompt)
		}
	}
	if task.Build.Step == "" || f.startCount(orchID(0, 0)) != 1 {
		t.Errorf("orchestrator started %d times, want once", f.startCount(orchID(0, 0)))
	}
}

func TestOrchestratePassFallsBackToThePlannerAgent(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	f.writeRoles(plannerAgent)
	guardStartImplementer(f)
	f.returnRequest(0, "blocked", "stuck")
	f.pass()
	if start := f.lastStart(); start.ID != orchID(0, 0) || start.Agent != plannerAgent {
		t.Fatalf("start %s under %q, want the orchestrator under the planner's agent %q", start.ID, start.Agent,
			plannerAgent)
	}
}

func TestOrchestratePassWithNoAgentParksOnTheRoleError(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	guardStartImplementer(f)
	f.returnRequest(0, "blocked", "stuck")
	f.pass()
	if build := f.task().Build; build.Held != HeldParked || build.Stage != StageOrchestrate {
		t.Fatalf("build held %q at %q, want parked at orchestrate", build.Held, build.Stage)
	}
	epic := f.epic()
	if !strings.Contains(epic.Parked, "no such role \"planner\"") || epic.ParkClass != store.ParkClassOrchestrator {
		t.Errorf("epic parked %q as %q, want the role error as %q", epic.Parked, epic.ParkClass,
			store.ParkClassOrchestrator)
	}
	if park := f.task().Park; park.Reason != "" {
		t.Errorf("task park %q, want none: a role error parks the epic", park.Reason)
	}
}

// TestOrchestratePassAfterARestartFindsTheStepByItsDerivedID: a runner that starts after the orchestrator started
// finds the running step by its derived id and starts nothing, and the step's restored check is the orchestrator's.
func TestOrchestratePassAfterARestartFindsTheStepByItsDerivedID(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	restarted := New(Config{
		Store:    f.store,
		Steps:    f.steps,
		Evidence: f.evidence,
		Checks:   f.checks,
		Getenv:   f.getenv,
		StateDir: f.stateDir,
		Now:      passClock,
	})
	restarted.pass(f.ctx)
	restarted.pass(f.ctx)
	if n := f.startCount(orchID(0, 0)); n != 1 {
		t.Fatalf("orchestrator started %d times across the restart, want once", n)
	}
	check, err := ReadoptCheck(
		f.store,
		nil,
		func() (roles.File, error) { return roles.Read(f.getenv) },
	)(
		f.ctx,
		store.StepRow{
			ID: orchID(0, 0), Schema: OrchestratorSchema, Epic: passEpic, Task: "T1",
		},
	)
	if err != nil || check == nil {
		t.Fatalf("ReadoptCheck nil = %v, error %v, want the orchestrator's check", check == nil, err)
	}
	for profile, wantOK := range map[string]bool{recoveryProfile: true, plannerAgent: false, "absent": false} {
		raw := json.RawMessage(orchReturn(t, map[string]any{"decision": "rerun", "writer": profile}))
		if got := check(t.Context(), raw); (len(got) == 0) != wantOK {
			t.Errorf("restored writer %q: %v", profile, got)
		}
	}
	got := check(t.Context(),
		json.RawMessage(orchReturn(t, map[string]any{"decision": "rerun", "after_tasks": []int64{1}})),
	)
	if want := []string{"after_tasks[0]: T1 is this task"}; !slices.Equal(got, want) {
		t.Errorf("restored check = %q, want %q", got, want)
	}
	if _, err := ReadoptCheck(
		f.store,
		nil,
		func() (roles.File, error) { return roles.Read(f.getenv) },
	)(
		f.ctx,
		store.StepRow{
			ID: "x", Schema: OrchestratorSchema, Epic: passEpic, Task: "T9",
		},
	); err == nil {
		t.Error("ReadoptCheck of a row naming no task = nil error, want one")
	}
}

func TestOrchestratePassRerunRecordsTheDecisionAndRerunsTheImplementerWithTheNote(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	const deliverable = "Thing holds: thing.go:3 already names the field; use it and return done."
	f.endOrchestrator(orchID(0, 0), orchReturn(t, map[string]any{
		"decision": "rerun", "version": versionWith(map[string]any{
			"changed": []string{"deliverable"}, "deliverable": deliverable,
		}),
	}))
	f.pass()
	build := f.task().Build
	if build.Stage != StageImplement || build.Rerun != 1 || build.Attempt != 1 || build.Decisions != 1 ||
		build.Failure != "returned blocked: the spec does not say which field" {
		t.Fatalf("build = %+v, want implement at attempt 1, rerun 1, one decision, orreryd's failure", build)
	}
	if task := f.task(); task.Deliverable != deliverable || task.Version != 2 {
		t.Errorf("task deliverable %q at version %d, want the version's deliverable at version 2",
			task.Deliverable, task.Version)
	}
	decisions := f.epic().Decisions
	if len(decisions) == 0 || decisions[len(decisions)-1].ID != "T1-request-1" ||
		decisions[len(decisions)-1].Text != "T1 rerun: the code says so" {
		t.Fatalf("epic decisions = %+v, want T1-request-1 recording the rerun", decisions)
	}
	start := f.lastStart()
	if start.ID != passStep(StageImplement, 1, 1) || !strings.Contains(start.Prompt, deliverable) {
		t.Fatalf("start %s, want the implementer at rerun 1 with the version's deliverable in its brief", start.ID)
	}
}

func TestOrchestratePassFailKeepsTheLongerFailureAndRecordsTheDecision(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	worktree := ImplementWorktree(f.stateDir, passEpic, store.ChangeTask{Seq: 1})
	failure := "The task's files cannot hold its deliverable. " + strings.Repeat("evidence ", 600)
	f.endOrchestrator(orchID(0, 0), orchReturn(t, map[string]any{
		"decision": "fail", "failure": failure, "needs_files": []string{"internal/other/a.go"},
	}))
	before := ladderClimbBefore(f, 1)
	f.pass()
	task := f.task()
	if want := store.ClimbCause(failure, true); task.Build.Failure != want || len(want) != store.TaskDecisionMax {
		t.Fatalf("task failure of %d bytes, want the %d bytes of the decided cut, its first line and its end",
			len(task.Build.Failure), store.TaskDecisionMax)
	}
	ladderClimbEndedAt(f, store.RungOf(before))
	if task.Build.Held != HeldParked {
		t.Errorf("build held %q, want parked for the planner", task.Build.Held)
	}
	if want := []string{"internal/other/a.go"}; !reflect.DeepEqual(task.NeedsFiles, want) {
		t.Errorf("NeedsFiles = %v, want %v", task.NeedsFiles, want)
	}
	if got := f.pendingTriggers(); len(got) != 1 || !strings.HasPrefix(got[0], "park:") {
		t.Errorf("pending triggers = %v, want the park's trigger, which wakes the planner", got)
	}
	if d := f.epic().Decisions; len(d) == 0 || d[len(d)-1].Text != "T1 fail: the code says so" ||
		d[len(d)-1].ID != "T1-request-1" {
		t.Errorf("decisions = %+v, want the fail recorded as T1-request-1", d)
	}
	if task.Build.Decisions != before.Decisions+1 {
		t.Errorf("build decisions = %d, want %d: the fail counts as a decision, so the next one takes T1-request-2",
			task.Build.Decisions, before.Decisions+1)
	}
	ladderClimbKeepsWorktrees(f, worktree)
}

func TestOrchestratePassAskHoldsTheTaskUntilTheOwnerAnswersThenOrchestratesAgain(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	f.endOrchestrator(orchID(0, 0), orchReturn(t, map[string]any{"decision": "ask", "question": askQuestion()}))
	f.pass()
	build := f.task().Build
	questions := f.epic().Questions
	if build.Held != HeldAsked || build.Decisions != 1 || len(questions) == 0 {
		t.Fatalf("build held %q decisions %d, questions %d, want asked after one decision with a question",
			build.Held, build.Decisions, len(questions))
	}
	asked := questions[len(questions)-1]
	if asked.Seq != build.Question || asked.State != store.QuestionOpen || asked.Turn != 0 ||
		asked.Label != "capture-broken" || asked.Text != "T1 (contract-cannot-hold): R1's capture exits 2 as written" {
		t.Fatalf("question = %+v, want the open question the build holds on", asked)
	}
	if tells := f.tells(); !slices.Contains(tells, asked.Text) {
		t.Errorf("tells = %q, want the question's text", tells)
	}
	f.pass()
	if n := f.startCount(orchID(0, 1)); n != 0 {
		t.Fatalf("orchestrator started %d times before the answer, want none", n)
	}
	if _, err := f.store.AnswerQuestion(
		f.ctx,
		passEpic,
		"a1",
		"edit it",
		asked.Seq,
		"edit",
		store.Maker{},
		passClock(),
	); err != nil {
		t.Fatalf("AnswerQuestion: %v", err)
	}
	f.pass()
	if build := f.task().Build; build.Held != "" || build.Question != 0 || f.startCount(orchID(0, 1)) != 1 {
		t.Fatalf("build held %q question %d, orchestrator starts %d, want released and orchestrating again",
			build.Held, build.Question, f.startCount(orchID(0, 1)))
	}
	if !strings.Contains(f.lastStart().Prompt, "edit it") {
		t.Error("the second orchestrator's prompt lacks the owner's answer")
	}
}

// TestOrchestratePassBlockedReturnParksForThePlanner: a blocked return the orchestrator could not decide spends no rung:
// the task parks for the planner with what the orchestrator lacks, and the park holds the task, so the orchestrator
// runs nothing again until the park is released by name.
func TestOrchestratePassBlockedReturnParksForThePlanner(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	f.blockOrchestrator(orchID(0, 0), "which of R1's two fields the owner meant")
	f.pass()
	task := f.task()
	if task.Build.Held != HeldParked || task.Build.Stage != StageOrchestrate || task.Build.Attempt != 1 ||
		len(task.Rungs) != 0 || task.Build.Decisions != 0 {
		t.Fatalf("build = %+v rungs %+v, want parked at orchestrate on attempt 1 with no rung and no decision",
			task.Build, task.Rungs)
	}
	park := f.task().Park
	if park.Class != store.ParkClassTask || !strings.HasPrefix(park.Reason, "T1 orchestrator "+orchID(0, 0)+
		" returned blocked, so the implementer's request is undecided and no try was ended") ||
		!strings.Contains(park.Reason, "It lacks: which of R1's two fields the owner meant. The request: returned "+
			"blocked: the spec does not say which field") {
		t.Fatalf("task park %q as %q, want a task park naming what the orchestrator lacks", park.Reason, park.Class)
	}
	if got := f.epic().Parked; got != "" {
		t.Errorf("epic parked %q, want the epic unparked: a task park is kept on its task", got)
	}
	if got := f.pendingTriggers(); len(got) != 1 || !strings.HasPrefix(got[0], "park:") {
		t.Errorf("pending triggers = %v, want the park's trigger, which wakes the planner", got)
	}
	f.pass()
	if build := f.task().Build; build.Held != HeldParked || f.startCount(orchID(1, 0)) != 0 {
		t.Fatalf("build held %q, orchestrator starts %d, want the task held until its park is released",
			build.Held, f.startCount(orchID(1, 0)))
	}
}

// TestOrchestratePassCarriesOutAFourthDecision: a task whose implementer keeps returning, with a new commit each time,
// has each of its orchestrator's decisions carried out, the fourth among them, and its implementer runs again at the
// fifth rerun with no rung spent.
// TestOrchestratePassRefusedQuestionRerunsTheOrchestratorThenParks: an ask whose question the store refuses decides
// nothing and climbs no rung: the orchestrator runs again under its next rerun, with no question opened. The same
// question refused alike again is no progress, so the task parks for the planner with the refusal, still on its rung.
func TestOrchestratePassRefusedQuestionRerunsTheOrchestratorThenParks(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	question := askQuestion()
	question["label"] = store.ParkLabel
	ask := orchReturn(t, map[string]any{"decision": "ask", "question": question})
	rerun := f.task().Build.Rerun
	f.endOrchestrator(orchID(rerun, 0), ask)
	f.pass()
	task := f.task()
	if task.Build.Stage != StageOrchestrate || task.Build.Rerun != rerun+1 || task.Build.Held != "" ||
		task.Build.Attempt != 1 || len(task.Rungs) != 0 || len(f.epic().Questions) != 0 {
		t.Fatalf("build %+v rungs %+v questions %+v after a refused question, want the orchestrator run again on "+
			"rung 1 with no question", task.Build, task.Rungs, f.epic().Questions)
	}
	f.endOrchestrator(orchID(rerun+1, 0), ask)
	f.pass()
	task = f.task()
	if task.Build.Held != HeldParked || task.Build.Attempt != 1 || len(task.Rungs) != 0 {
		t.Fatalf("build %+v rungs %+v after the same refusal again, want it parked on rung 1", task.Build, task.Rungs)
	}
	if park := f.task().Park; park.Class != store.ParkClassTask ||
		!strings.Contains(park.Reason, "returned a decision orreryd refused when it carried it out: ") ||
		!strings.Contains(park.Reason, "label: park is reserved for orrery") ||
		!strings.Contains(park.Reason, "as "+orchID(rerun, 0)+" did") {
		t.Errorf("task park %q as %q, want a task park naming the refusal and the orchestrator it repeated",
			park.Reason, park.Class)
	}
}

func TestOrchestratePassCarriesOutAFourthDecision(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	identify(t, f.repo)
	for decision := range int64(4) {
		f.endOrchestrator(orchID(decision, decision), orchReturn(t, map[string]any{"decision": "rerun"}))
		f.pass()
		f.commitWork(fmt.Sprintf("package thing // round %d\n", decision))
		f.returnRequest(decision+1, "blocked", "still stuck")
		f.pass()
	}
	task := f.task()
	if task.Build.Decisions != 4 || task.Build.Attempt != 1 || len(task.Rungs) != 0 || task.Build.Held != "" {
		t.Fatalf("build = %+v rungs %+v, want four decisions on attempt 1 with no rung", task.Build, task.Rungs)
	}
	if n := f.startCount(orchID(4, 4)); n != 1 {
		t.Errorf("a fifth orchestrator started %d times, want once", n)
	}
	if d := f.epic().Decisions; len(d) == 0 || d[len(d)-1].ID != "T1-request-4" {
		t.Errorf("decisions = %+v, want the fourth recorded as T1-request-4", d)
	}
}

// TestOrchestratePassHandsARepeatedDecisionOnTheSameStateToThePlanner: an orchestrator that returns the same rerun again
// after its implementer brought the same request back with no new commit has that rerun not carried out: the task parks
// for the planner with the fact, with no rung spent and no decision counted. Once the planner's retry ends the park, the
// orchestrator's decision is carried out even when it repeats.
func TestOrchestratePassHandsARepeatedDecisionOnTheSameStateToThePlanner(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	tree := buildRun(t, ImplementWorktree(f.stateDir, passEpic, store.ChangeTask{Seq: 1}), "rev-parse", "HEAD^{tree}")
	rerun := orchReturn(t, map[string]any{"decision": "rerun"})
	f.endOrchestrator(orchID(0, 0), rerun)
	f.pass()
	f.returnRequest(1, "blocked", "the spec still does not say which field")
	f.pass()
	f.endOrchestrator(orchID(1, 1), rerun)
	f.pass()
	task := f.task()
	if task.Build.Held != HeldParked || task.Build.Stage != StageOrchestrate || task.Build.Decisions != 1 ||
		task.Build.Attempt != 1 || len(task.Rungs) != 0 {
		t.Fatalf("build = %+v rungs %+v, want parked at orchestrate after one decision, with no rung", task.Build,
			task.Rungs)
	}
	park := f.task().Park
	if park.Class != store.ParkClassTask || !strings.HasPrefix(park.Reason, "T1 orchestrator "+orchID(1, 1)+
		" returned rerun on the same state as T1-request-1, the rerun orreryd carried out since the task last parked, "+
		"so it was not carried out: the implementer would run again under the same spec, at the same tree "+tree+
		", after the same request.") {
		t.Fatalf("task park %q as %q, want a task park stating the repeat", park.Reason, park.Class)
	}
	if n := f.startCount(passStep(StageImplement, 1, 2)); n != 0 {
		t.Errorf("implementer started %d times at rerun 2, want none while the planner decides", n)
	}
	f.pass()
	if build := f.task().Build; build.Held != HeldParked || build.Decisions != 1 ||
		f.startCount(passStep(StageImplement, 1, 2)) != 0 {
		t.Fatalf("build = %+v, want the task held by its park until the planner releases it", build)
	}
}

func TestOrchestratePassGrantsAFreeFile(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	f.endOrchestrator(orchID(0, 0), orchReturn(t, map[string]any{
		"decision": "grant", "version": filesVersion("internal/b.go"),
	}))
	f.pass()
	task := f.task()
	if want := []string{"thing.go", "internal/b.go"}; !reflect.DeepEqual(task.Files, want) {
		t.Fatalf("Files = %v, want %v", task.Files, want)
	}
	if start := f.lastStart(); start.ID != passStep(StageImplement, 1, 1) ||
		!slices.Contains(start.Owned, "internal/b.go") {
		t.Errorf("start %s owning %v, want the implementer at rerun 1 owning the grant", start.ID, start.Owned)
	}
}

// waitFile is the file task 2 of the wait fixture owns, which task 1's implementer declares.
const waitFile = "internal/other/a.go"

// newWaitFixture returns a fixture whose task 2 owns waitFile, and whose task 1 declared it and a path the planner
// refuses. A request goes to the orchestrator whatever it declares, so task 1 is at orchestrate with its orchestrator
// started.
func newWaitFixture(t *testing.T) *passFixture {
	t.Helper()
	const file = waitFile
	f := newOwnerFixture(t, file)
	f.writeRoles(orchAgent)
	first := []int64{1}
	f.runner.PassTasks(f.ctx, passEpic, first)
	f.finishCheck(f.checkID(StageRed, 0, 0), store.NodeCheckEnd{Exit: 1})
	f.runner.PassTasks(f.ctx, passEpic, first)
	f.returnRequest(0, "needs_context", "needs the other file", file, ".git/config")
	f.runner.PassTasks(f.ctx, passEpic, first)
	if f.task().Build.Stage != StageOrchestrate {
		t.Fatalf("build at %q, want orchestrate after the request declared its files", f.task().Build.Stage)
	}
	return f
}

func TestOrchestratePassGrantsAnOwnedFileBehindItsOwnerAndWaits(t *testing.T) {
	t.Parallel()
	const file = waitFile
	f := newWaitFixture(t)
	start := f.lastStart()
	if start.ID != orchID(0, 0) || !strings.Contains(start.Prompt, "- T2 [open, not started]") ||
		!strings.Contains(start.Prompt, "  files: 1; change_get part task, task T2") ||
		strings.Contains(start.Prompt, "  files: "+file) || !slices.Contains(f.epic().Tasks[1].Files, file) {
		t.Fatalf("start %s, want the orchestrator with the file's owner T2 in Tasks:\n%s", start.ID, start.Prompt)
	}
	f.endOrchestrator(orchID(0, 0), orchReturn(t, map[string]any{
		"decision": "grant", "version": filesVersion(file),
		"after_tasks": []int64{2},
	}))
	f.runner.PassTasks(f.ctx, passEpic, []int64{1})
	task := f.task()
	if task.Build.Held != HeldWaiting || task.Build.After != "2" || !slices.Contains(task.Files, file) {
		t.Fatalf("build held %q after %q files %v, want waiting on T2 with the file granted", task.Build.Held,
			task.Build.After, task.Files)
	}
	if d := f.epic().Decisions; len(d) == 0 || d[len(d)-1].Text != "T1 grant "+file+" after T2: the code says so" {
		t.Errorf("decisions = %+v, want the grant behind T2 recorded", d)
	}
	if n := f.startCount(passStep(StageImplement, 1, 1)); n != 0 {
		t.Errorf("implementer started %d times while waiting, want none", n)
	}
}

func TestOrchestratePassGrantOfAHeldFileIsStoredWhenItsHolderReopens(t *testing.T) {
	t.Parallel()
	const file = waitFile
	f := newWaitFixture(t)
	// The step's check saw T2 as accepted and pending, and T2 opened again before the decision was carried out: the
	// store grants the file anyway, since tasks may share a file.
	peers := []Peer{{Task: f.task()}}
	ret := orchReturn(t, map[string]any{"decision": "grant", "version": filesVersion("internal/c.go", file)})
	if got := OrchestratorCheck(f.task(), peers, recoveryRoles())(t.Context(), json.RawMessage(ret)); len(got) != 0 {
		t.Fatalf("check with T2 unseen = %q, want none", got)
	}
	view := View{Epic: passEpic, Task: f.task(), Returned: &store.StepRow{
		ID: passStep(StageImplement, 1, 0), End: endReturned, Status: "needs_context",
		Result: `{"status":"needs_context","summary":"needs the other file","declared_files":[{"path":"` + file +
			`","reason":"the spec needs it"}]}`,
	}, Step: orchDone(ret), Peers: peers}
	ladderClimbBefore(f, 1)
	if !f.runner.execute(f.ctx, f.epic(), view, Decide(view)) {
		t.Fatal("execute changed nothing, want the grant carried out")
	}
	task := f.task()
	if task.Build.Stage != StageImplement || !slices.Contains(task.Files, "internal/c.go") ||
		!slices.Contains(task.Files, file) {
		t.Errorf("build stage %q files %v, want implement with the granted files including %s", task.Build.Stage,
			task.Files, file)
	}
	if strings.Contains(task.Build.Failure, "refused") {
		t.Errorf("task failure %q, want no refusal of the grant", task.Build.Failure)
	}
}

// integrateTask accepts open task seq of the fixture's epic and ends a passed integrate batch that composed it as
// commit, which becomes the epic's stored base.
func (f *passFixture) integrateTask(seq int64, commit string) {
	f.t.Helper()
	f.composeSibling(seq, commit, store.BatchEnd{Outcome: "passed", Over: commit})
}

func (f *passFixture) composeSibling(seq int64, commit string, end store.BatchEnd) {
	f.t.Helper()
	var from store.TaskBuild
	for _, task := range f.epic().Tasks {
		if task.Seq == seq {
			from = task.Build
		}
	}
	if err := f.store.AcceptTask(f.ctx, passEpic, seq, from, ReviewUnreviewed); err != nil {
		f.t.Fatalf("AcceptTask: %v", err)
	}
	path := "plan/S" + decimal(seq) + "/integrate"
	if err := f.store.StartNodes(f.ctx, passEpic, []store.NodeRun{{
		Path: path, ID: "run-" + decimal(seq), Node: "integrate", Kind: "integrate",
	}}, nil, passClock()); err != nil {
		f.t.Fatalf("StartNodes: %v", err)
	}
	runs, err := f.store.NodeRuns(f.ctx, passEpic)
	if err != nil {
		f.t.Fatalf("NodeRuns: %v", err)
	}
	attempt := runs[slices.IndexFunc(runs, func(run store.NodeRun) bool { return run.Path == path })].Attempt
	result := `{"base":"","candidate":"` + commit + `","composed":[{"task":` + decimal(seq) + `,"commit":"` + commit +
		`"}],"leftOut":[]}`
	if err := f.store.ClaimBatch(f.ctx, passEpic, path, attempt, commit, "", result, []int64{seq}); err != nil {
		f.t.Fatalf("ClaimBatch: %v", err)
	}
	end.Path, end.Attempt = path, attempt
	if err := f.store.EndBatch(f.ctx, passEpic, end, nil, passClock()); err != nil {
		f.t.Fatalf("EndBatch: %v", err)
	}
}

// commitOff makes a commit on base that writes content to path, without moving any ref, and returns its id.
func commitOff(t *testing.T, repo, base, path, content string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "scratch")
	buildRun(t, repo, "worktree", "add", "-q", "--detach", dir, base)
	writeFile(t, filepath.Join(dir, path), content)
	buildRun(t, dir, "add", "--all")
	buildRun(t, dir, "commit", "-q", "-m", "write "+path)
	commit := buildHead(t, dir)
	buildRun(t, repo, "worktree", "remove", "--force", dir)
	return commit
}

// writeFile writes content to path, making its directory.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// identify gives repo the committer identity the engine's commits use.
func identify(t *testing.T, repo string) {
	t.Helper()
	buildRun(t, repo, "config", "user.name", "Test")
	buildRun(t, repo, "config", "user.email", "test@example.invalid")
	buildRun(t, repo, "config", "commit.gpgsign", "false")
}

// TestOrchestratePassWaitingTaskMovesOntoTheNewBaseOnceItsTaskIsIntegrated: a build waiting on T2 waits while T2 is
// open, and once a batch integrates T2 its worktree moves onto the stored base, on the task's next branch, with the
// uncommitted work kept, its base moves with it, and its implementer starts there.
func TestOrchestratePassWaitingTaskMovesOntoTheNewBaseOnceItsTaskIsIntegrated(t *testing.T) {
	t.Parallel()
	const file = waitFile
	f := newWaitFixture(t)
	identify(t, f.repo)
	worktree := ImplementWorktree(f.stateDir, passEpic, store.ChangeTask{Seq: 1})
	writeFile(t, filepath.Join(worktree, "thing.go"), "package thing // kept\n")
	f.endOrchestrator(orchID(0, 0), orchReturn(t, map[string]any{
		"decision": "rerun", "after_tasks": []int64{2},
	}))
	first := []int64{1}
	f.runner.PassTasks(f.ctx, passEpic, first)
	f.runner.PassTasks(f.ctx, passEpic, first)
	if build := f.task().Build; build.Held != HeldWaiting || build.Base != f.base {
		t.Fatalf("build held %q at %s, want waiting at the old base", build.Held, build.Base)
	}
	newBase := commitOff(t, f.repo, f.base, file, "package other\n")
	f.integrateTask(2, newBase)
	f.runner.PassTasks(f.ctx, passEpic, first)
	if check := f.lastCheck(); check.Revision != newBase || f.task().Build.Stage != StageRed {
		t.Fatalf("expected a fresh baseline before resuming: %+v", check)
	}
	f.finishCheck(f.lastCheck().ID, store.NodeCheckEnd{Exit: 1})
	f.runner.PassTasks(f.ctx, passEpic, []int64{1})
	build := f.task().Build
	if build.Held != "" || build.Base != newBase || build.After != "2" {
		t.Fatalf("build held %q base %s after %q, want resumed at %s keeping After", build.Held, build.Base,
			build.After, newBase)
	}
	if parent := buildRun(t, worktree, "rev-parse", "HEAD^1"); parent != newBase {
		t.Errorf("worktree HEAD^1 %s, want the new base %s", parent, newBase)
	}
	if data, err := os.ReadFile(
		filepath.Join(worktree, "thing.go"),
	); err != nil ||
		string(data) != "package thing // kept\n" {
		t.Errorf("uncommitted work = %q, %v, want it kept", data, err)
	}
	start := f.lastStart()
	if start.ID != passStep(StageImplement, 1, 1) || start.Revision != newBase {
		t.Errorf("start %s at %s, want the implementer at rerun 1 on %s", start.ID, start.Revision, newBase)
	}
}

// TestOrchestratePassWaitingTaskWhoseMoveFailsClimbsWithTheReason: a waiting build whose worktree git cannot move
// onto its new base climbs the task, with the move's failure naming the base as its failure.
func TestOrchestratePassWaitingTaskWhoseMoveFailsClimbsWithTheReason(t *testing.T) {
	t.Parallel()
	const file = waitFile
	f := newWaitFixture(t)
	identify(t, f.repo)
	worktree := ImplementWorktree(f.stateDir, passEpic, store.ChangeTask{Seq: 1})
	writeFile(t, filepath.Join(worktree, file), "package mine\n")
	buildRun(t, worktree, "add", file)
	f.endOrchestrator(orchID(0, 0), orchReturn(t, map[string]any{
		"decision": "rerun", "after_tasks": []int64{2},
	}))
	f.runner.PassTasks(f.ctx, passEpic, []int64{1})
	newBase := commitOff(t, f.repo, f.base, file, "package other\n")
	f.integrateTask(2, newBase)
	before := ladderClimbBefore(f, 1)
	f.runner.PassTasks(f.ctx, passEpic, []int64{1})
	task := f.task()
	if !strings.HasPrefix(task.Build.Failure, "T1 could not move onto the new base "+newBase+": ") {
		t.Fatalf("task failure %q, want the move's failure naming the base", task.Build.Failure)
	}
	ladderClimbEndedAt(f, store.RungOf(before))
}
