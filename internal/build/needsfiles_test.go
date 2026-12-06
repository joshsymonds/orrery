package build

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// implementerReturnError returns what ImplementerSchema says of the return ret: nil when it accepts it.
func implementerReturnError(t *testing.T, ret string) error {
	t.Helper()
	var schema jsonschema.Schema
	if err := json.Unmarshal([]byte(ImplementerSchema), &schema); err != nil {
		t.Fatalf("ImplementerSchema is not a schema: %v", err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatalf("resolve ImplementerSchema: %v", err)
	}
	var instance any
	if err := json.Unmarshal([]byte(ret), &instance); err != nil {
		t.Fatalf("return %s is not JSON: %v", ret, err)
	}
	return resolved.Validate(instance)
}

// needsFilesView is the view of task 3 whose implementer step ended returned, with status and kept result.
func needsFilesView(status, result string) View {
	build := store.TaskBuild{
		Stage: StageImplement, Base: decideBranch, Attempt: 1, Rerun: 1, Step: "impl-step",
		RedRun: "red-run", NoVerdicts: withSeen("", "impl-step-0", "earlier-key"),
	}
	return View{
		Epic: decideEpic,
		Step: &store.StepRow{ID: "impl-step", End: endReturned, Status: status, Result: result},
		Task: store.EpicTask{Seq: 3, Build: build},
	}
}

// owning returns view with its task owning files.
func owning(view View, files ...string) View {
	view.Task.Files = files
	return view
}

// TestNeedsFilesRequestFallbackCarriesThePathsOfANeedsContextReturn: the request's fallback, which names the request in
// a decision's record and in a park, carries no paths: an implementer's return declares none into it, a needs_context
// return included, and a blocked return carries none either.
func TestNeedsFilesRequestFallbackCarriesThePathsOfANeedsContextReturn(t *testing.T) {
	t.Parallel()
	// requested returns the view of task 3 at orchestrate on the implementer step that ended returned with status and
	// result.
	requested := func(status, result string) View {
		view := needsFilesView(status, result)
		view.Returned = view.Step
		view.Task.Build.Stage = StageOrchestrate
		view.Step = &store.StepRow{ID: "orch-step"}
		return view
	}
	for _, tc := range []struct {
		name string
		view View
		want Action
	}{
		{
			name: "needs_context declaring paths carries none of them",
			view: requested(
				"needs_context",
				`{"status":"needs_context","summary":"the spec is short","declared_files":[`+
					`{"path":"a.go","reason":"the spec needs it"},{"path":".git/config","reason":"the spec needs it"}]}`,
			),
			want: Action{Kind: ActFail, Reason: "returned needs_context: the spec is short"},
		},
		{
			name: "needs_context without declared files carries none",
			view: requested("needs_context", `{"status":"needs_context","summary":"the spec is short"}`),
			want: Action{Kind: ActFail, Reason: "returned needs_context: the spec is short"},
		},
		{
			name: "blocked carries no paths even when its return declares some",
			view: requested(
				"blocked",
				`{"status":"blocked","summary":"the gate is broken","declared_files":[`+
					`{"path":"a.go","reason":"the spec needs it"}]}`,
			),
			want: Action{Kind: ActFail, Reason: "returned blocked: the gate is broken"},
		},
	} {
		if got := requestFallback(tc.view); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: requestFallback = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

// TestNeedsFilesBriefEndsByAskingForThem: the brief ends by telling the implementer what happens to a file beyond the
// owned list, that it is declared in declared_files with its reason and that an undeclared one is sent back.
func TestNeedsFilesBriefEndsByAskingForThem(t *testing.T) {
	t.Parallel()
	const sentence = "A commit that changes a file outside the owned files and not declared in declared_files is sent " +
		"back: take that file out of the commit, or declare it in declared_files with its reason."
	got := Brief(briefEpic(), briefTask(), briefGate(), store.EvidenceRun{}, nil, nil, "")
	if !strings.HasSuffix(got, sentence) {
		t.Fatalf("brief does not end with the declared_files request; brief:\n%s", got)
	}
}

// newOwnerFixture returns a fixture whose epic has task 1 as newPassFixture plans it and an open task 2 that owns file.
func newOwnerFixture(t *testing.T, file string) *passFixture {
	t.Helper()
	plan := passTwoTaskPlan()
	plan.Tasks[1].Files = []string{file}
	return newPlanFixture(t, plan)
}

// failOrchestrator ends task 1's orchestrator step id end, with no return to act on and reason as its reason.
func (f *passFixture) failOrchestrator(id, end, reason string) {
	f.steps.rows[id] = store.StepRow{ID: id, End: end, Reason: reason, Schema: OrchestratorSchema}
}

// TestNeedsFilesPassOrchestratorThatEndsSilentRerunsThenParks: an implementer that returns needs_context is a request.
// An orchestrator step that ends silent decides nothing and climbs no rung: the orchestrator runs again under its next
// rerun, with no paths stored. A second that ends silent on the same request and state, with the watchdog's reason
// worded otherwise, parks the task for the planner with that fact, and still climbs no rung.
func TestNeedsFilesPassOrchestratorThatEndsSilentRerunsThenParks(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	f.writeRoles("orchestrator = \"" + orchAgent + "\"\n")
	first := []int64{1}
	f.runner.PassTasks(f.ctx, passEpic, first)
	f.addRun(RunID(passEpic, 1, StageRed, 0, 0), evidence.PhaseRed, f.base, 1, evidence.VerdictFails)
	f.runner.PassTasks(f.ctx, passEpic, first)
	f.steps.rows[passStep(StageImplement, 1, 0)] = store.StepRow{
		ID: passStep(StageImplement, 1, 0), End: "returned", Status: "needs_context",
		Result: `{"status":"needs_context","summary":"stuck"}`,
	}
	f.runner.PassTasks(f.ctx, passEpic, first)
	if stage := f.task().Build.Stage; stage != StageOrchestrate {
		t.Fatalf("build at %q, want orchestrate for the request", stage)
	}
	before, rungs := f.task().Build, len(f.task().Rungs)
	f.failOrchestrator(orchID(before.Rerun, 0), "silent", "silent trip: the model is reading files")
	f.runner.PassTasks(f.ctx, passEpic, first)
	task := f.task()
	if task.Build.Stage != StageOrchestrate || task.Build.Rerun != before.Rerun+1 ||
		task.Build.Attempt != before.Attempt || len(task.Rungs) != rungs || len(task.NeedsFiles) != 0 {
		t.Fatalf("build %+v rungs %+v needs files %v after a silent orchestrator, want orchestrate at the next rerun "+
			"on the same rung with no paths", task.Build, task.Rungs, task.NeedsFiles)
	}
	if start := f.lastStart(); start.ID != orchID(before.Rerun+1, 0) {
		t.Fatalf("last start %s, want the orchestrator at its next rerun", start.ID)
	}
	f.failOrchestrator(orchID(before.Rerun+1, 0), "silent", "silent trip: the model is waiting on a command")
	f.runner.PassTasks(f.ctx, passEpic, first)
	task = f.task()
	if task.Build.Held != HeldParked || task.Build.Attempt != before.Attempt || len(task.Rungs) != rungs ||
		len(task.NeedsFiles) != 0 {
		t.Fatalf("build %+v needs files %v after a second silent orchestrator, want it parked on the same rung",
			task.Build, task.NeedsFiles)
	}
	want := "T1 orchestrator " + orchID(before.Rerun+1, 0) + " ended silent with no decision to carry out " +
		"(silent trip: the model is waiting on a command), as " + orchID(before.Rerun, 0) + " did on the same " +
		"request and state"
	if park := f.task().Park; park.Class != store.ParkClassTask || !strings.HasPrefix(park.Reason, want) {
		t.Errorf("task parked %q as %q, want a task park that opens %q", park.Reason, park.Class, want)
	}
}

// TestNeedsFilesPassOrchestratorThatEndsOtherwiseRunsAgain: a blocked implementer return whose orchestrator step fails,
// and whose next orchestrator step then ends overtime, runs the orchestrator a third time: each ended otherwise on
// the request, so none repeats an earlier one, and no rung is climbed and no path is stored.
func TestNeedsFilesPassOrchestratorThatEndsOtherwiseRunsAgain(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	f.writeRoles("orchestrator = \"" + orchAgent + "\"\n")
	guardStartImplementer(f)
	f.steps.rows[passStep(StageImplement, 1, 0)] = store.StepRow{
		ID: passStep(StageImplement, 1, 0), End: "returned", Status: "blocked",
		Result: `{"status":"blocked","summary":"the gate is broken"}`,
	}
	f.pass()
	before := f.task().Build
	f.failOrchestrator(orchID(before.Rerun, 0), "failed", "claude exited")
	f.pass()
	f.failOrchestrator(orchID(before.Rerun+1, 0), "overtime", "overtime trip: past the model limit")
	f.pass()
	task := f.task()
	if task.Build.Stage != StageOrchestrate || task.Build.Rerun != before.Rerun+2 || task.Build.Held != "" ||
		task.Build.Attempt != before.Attempt || len(task.NeedsFiles) != 0 {
		t.Fatalf("build %+v needs files %v, want orchestrate at rerun %d on the same rung with no paths", task.Build,
			task.NeedsFiles, before.Rerun+2)
	}
	if start := f.lastStart(); start.ID != orchID(before.Rerun+2, 0) {
		t.Errorf("last start %s, want the orchestrator at rerun %d", start.ID, before.Rerun+2)
	}
}
