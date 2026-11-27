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

func TestNeedsFilesSchemaAcceptsNeedsFiles(t *testing.T) {
	t.Parallel()
	ret := `{"status":"needs_context","summary":"stuck","needs_files":["internal/other/a.go","internal/other/b.go"]}`
	if err := implementerReturnError(t, ret); err != nil {
		t.Fatalf("schema refused a return with needs_files: %v", err)
	}
}

func TestNeedsFilesSchemaRefusesUnknownKeysAndNonStringPaths(t *testing.T) {
	t.Parallel()
	for _, ret := range []string{
		`{"status":"done","summary":"built it","extra":true}`,
		`{"status":"needs_context","summary":"stuck","needs_file":["a.go"]}`,
		`{"status":"needs_context","summary":"stuck","needs_files":[7]}`,
		`{"status":"needs_context","summary":"stuck","needs_files":"a.go"}`,
	} {
		if err := implementerReturnError(t, ret); err == nil {
			t.Errorf("schema accepted %s, want a refusal", ret)
		}
	}
}

func TestNeedsFilesSchemaAcceptsReturnWithoutNeedsFiles(t *testing.T) {
	t.Parallel()
	ret := `{"status":"needs_context","summary":"stuck"}`
	if err := implementerReturnError(t, ret); err != nil {
		t.Fatalf("schema refused a return without needs_files: %v", err)
	}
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

// atRerun returns view with its build at rerun.
func atRerun(view View, rerun int64) View {
	view.Task.Build.Rerun = rerun
	return view
}

// owning returns view with its task owning files.
func owning(view View, files ...string) View {
	view.Task.Files = files
	return view
}

func TestNeedsFilesDecideGrantsOrRequests(t *testing.T) {
	t.Parallel()
	// orchestrating returns the build of view moved to orchestrate on its implementer's step.
	orchestrating := func(view View) Action {
		next := view.Task.Build
		next.Stage, next.NoVerdicts = StageOrchestrate, ""
		return Action{Kind: ActMove, Next: next}
	}
	fourth := atRerun(needsFilesView(
		"needs_context", `{"status":"needs_context","summary":"the spec is short","needs_files":["a.go","b/c.go"]}`,
	), 3)
	git := needsFilesView(
		"needs_context",
		`{"status":"needs_context","summary":"the spec is short","needs_files":["a.go",".git/config"]}`,
	)
	owned := owning(needsFilesView(
		"needs_context", `{"status":"needs_context","summary":"the spec is short","needs_files":["a.go"]}`,
	), "a.go")
	bare := needsFilesView("needs_context", `{"status":"needs_context","summary":"the spec is short"}`)
	blocked := needsFilesView(
		"blocked", `{"status":"blocked","summary":"the gate is broken","needs_files":["a.go"]}`,
	)
	runDecideCases(t, Decide, []decideCase{
		{
			name: "needs_context at rerun 3, after three grants, is granted a fourth time",
			view: fourth,
			want: Action{
				Kind: ActGrant, Reason: "returned needs_context: the spec is short",
				NeedsFiles: []string{"a.go", "b/c.go"},
				Next: store.TaskBuild{
					Stage: StageImplement, Base: decideBranch, Attempt: 1, Rerun: 4, RedRun: "red-run",
					Failure: "you returned needs_context for files outside your list, and these are now yours: " +
						"a.go, b/c.go. Your earlier work is in this worktree; continue from it.",
				},
			},
		},
		{
			name: "needs_context naming a path inside .git is a request for the orchestrator",
			view: git, want: orchestrating(git),
		},
		{
			name: "needs_context naming only files the task owns is a request for the orchestrator",
			view: owned, want: orchestrating(owned),
		},
		{
			name: "needs_context naming files the task does not own grants the new ones and reruns the implementer",
			view: owning(needsFilesView(
				"needs_context",
				`{"status":"needs_context","summary":"the spec is short","needs_files":["a.go","b/c.go","b/c.go"]}`,
			), "a.go"),
			want: Action{
				Kind: ActGrant, Reason: "returned needs_context: the spec is short", NeedsFiles: []string{"b/c.go"},
				Next: store.TaskBuild{
					Stage: StageImplement, Base: decideBranch, Attempt: 1, Rerun: 2, RedRun: "red-run",
					Failure: "you returned needs_context for files outside your list, and these are now yours: " +
						"b/c.go. Your earlier work is in this worktree; continue from it.",
				},
			},
		},
		{
			name: "needs_context without needs_files is a request for the orchestrator",
			view: bare, want: orchestrating(bare),
		},
		{
			name: "blocked is a request for the orchestrator even when its return names files",
			view: blocked, want: orchestrating(blocked),
		},
	})
}

// TestNeedsFilesRequestFallbackCarriesThePathsOfANeedsContextReturn: the request's fallback, taken when its
// orchestrator's step ends with no return to act on, climbs with the paths a needs_context return names, and with none
// for a blocked return, even when it names some.
func TestNeedsFilesRequestFallbackCarriesThePathsOfANeedsContextReturn(t *testing.T) {
	t.Parallel()
	// failedOrchestrator returns the view of task 3 at orchestrate on the implementer step that ended returned with
	// status and result, whose orchestrator's step failed.
	failedOrchestrator := func(status, result string) View {
		view := needsFilesView(status, result)
		view.Returned = view.Step
		view.Task.Build.Stage = StageOrchestrate
		view.Step = &store.StepRow{ID: "orch-step", End: "failed", Reason: "claude exited"}
		return view
	}
	runDecideCases(t, Decide, []decideCase{
		{
			name: "needs_context climbs carrying the paths it names",
			view: failedOrchestrator(
				"needs_context",
				`{"status":"needs_context","summary":"the spec is short","needs_files":["a.go",".git/config"]}`,
			),
			want: Action{
				Kind: ActFail, Reason: "returned needs_context: the spec is short",
				NeedsFiles: []string{"a.go", ".git/config"},
			},
		},
		{
			name: "needs_context without needs_files climbs carrying none",
			view: failedOrchestrator("needs_context", `{"status":"needs_context","summary":"the spec is short"}`),
			want: Action{Kind: ActFail, Reason: "returned needs_context: the spec is short"},
		},
		{
			name: "blocked climbs carrying no paths even when its return names some",
			view: failedOrchestrator(
				"blocked", `{"status":"blocked","summary":"the gate is broken","needs_files":["a.go"]}`,
			),
			want: Action{Kind: ActFail, Reason: "returned blocked: the gate is broken"},
		},
	})
}

func TestNeedsFilesMalformedListGivesNoVerdictLikeAnyUnreadableReturn(t *testing.T) {
	t.Parallel()
	view := needsFilesView("needs_context", `{"status":"needs_context","summary":"stuck","needs_files":"a.go"}`)
	view.Task.Build.Rerun = 0
	view.Task.Build.NoVerdicts = ""
	runDecideCases(t, Decide, []decideCase{
		{
			name: "needs_context whose needs_files is not a list gives no verdict and reruns the implementer",
			view: view,
			want: Action{Kind: ActMove, Next: store.TaskBuild{
				Stage: StageImplement, Base: decideBranch, Attempt: 1, Rerun: 1, Step: "impl-step",
				RedRun: "red-run", NoVerdicts: withSeen("", "impl-step", implementerNoVerdictKey(view)),
			}},
		},
	})
}

func TestNeedsFilesBriefEndsByAskingForThem(t *testing.T) {
	t.Parallel()
	const sentence = "When the work needs files beyond the owned list, return needs_context and name each one in " +
		"needs_files."
	got := Brief(briefEpic(), briefTask(), briefGate(), store.EvidenceRun{}, nil, nil, "")
	if !strings.HasSuffix(got, sentence) {
		t.Fatalf("brief does not end with the needs_files request; brief:\n%s", got)
	}
}

// newOwnerFixture returns a fixture whose epic has task 1 as newPassFixture plans it and an open task 2 that owns file.
func newOwnerFixture(t *testing.T, file string) *passFixture {
	t.Helper()
	plan := passTwoTaskPlan()
	plan.Tasks[1].Files = []string{file}
	return newPlanFixture(t, plan)
}

// failOrchestrator ends task 1's orchestrator step id failed, with no return to act on.
func (f *passFixture) failOrchestrator(id string) {
	f.steps.rows[id] = store.StepRow{ID: id, End: "failed", Reason: "claude exited", Schema: OrchestratorSchema}
}

// TestNeedsFilesPassStoresThePathsWithTheClimb covers R3: an implementer that returns needs_context with needs_files
// that cannot be granted, since the planner refuses one, is a request; when its orchestrator's step fails, the request's
// fallback climbs the task with the paths stored under it.
func TestNeedsFilesPassStoresThePathsWithTheClimb(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	f.writeRoles("orchestrator = \"" + orchAgent + "\"\n")
	first := []int64{1}
	f.runner.PassTasks(f.ctx, passEpic, first)
	f.addRun(RunID(passEpic, 1, StageRed, 0, 0), evidence.PhaseRed, f.base, 1, evidence.VerdictFails)
	f.runner.PassTasks(f.ctx, passEpic, first)
	f.steps.rows[passStep(StageImplement, 1, 0)] = store.StepRow{
		ID: passStep(StageImplement, 1, 0), End: "returned", Status: "needs_context",
		Result: `{"status":"needs_context","summary":"stuck","needs_files":[".git/config"]}`,
	}
	f.runner.PassTasks(f.ctx, passEpic, first)
	if stage := f.task().Build.Stage; stage != StageOrchestrate {
		t.Fatalf("build at %q, want orchestrate for the request", stage)
	}
	f.failOrchestrator(orchID(0, 0))
	before := ladderClimbBefore(f, 1)
	f.runner.PassTasks(f.ctx, passEpic, first)
	task := f.task()
	want := "returned needs_context: stuck"
	if task.Build.Failure != want {
		t.Errorf("task failure %q, want %q", task.Build.Failure, want)
	}
	ladderClimbCheck(f, store.RungOf(before), store.MovedByUnit)
	if want := []string{".git/config"}; !reflect.DeepEqual(task.NeedsFiles, want) {
		t.Errorf("NeedsFiles = %v, want %v", task.NeedsFiles, want)
	}
}

// TestNeedsFilesPassStoresNoPathsForABlockedReturn covers R3: a blocked return whose orchestrator's step fails climbs
// the task through the request's fallback with no paths, even when it names some.
func TestNeedsFilesPassStoresNoPathsForABlockedReturn(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	f.writeRoles("orchestrator = \"" + orchAgent + "\"\n")
	guardStartImplementer(f)
	f.steps.rows[passStep(StageImplement, 1, 0)] = store.StepRow{
		ID: passStep(StageImplement, 1, 0), End: "returned", Status: "blocked",
		Result: `{"status":"blocked","summary":"the gate is broken","needs_files":["internal/other/a.go"]}`,
	}
	f.pass()
	f.failOrchestrator(orchID(0, 0))
	before := ladderClimbBefore(f, 1)
	f.pass()
	ladderClimbCheck(f, store.RungOf(before), store.MovedByUnit)
	if task := f.task(); len(task.NeedsFiles) != 0 {
		t.Errorf("NeedsFiles = %v, want none", task.NeedsFiles)
	}
}

func TestNeedsFilesPassGrantsFreeFilesAndRerunsTheImplementerInTheSameWorktree(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	guardStartImplementer(f)
	worktree := ImplementWorktree(f.stateDir, passEpic, store.EpicTask{Seq: 1})
	if err := os.WriteFile(filepath.Join(worktree, "thing.go"), []byte("package thing\n"), 0o600); err != nil {
		t.Fatalf("write earlier work: %v", err)
	}
	f.steps.rows[passStep(StageImplement, 1, 0)] = store.StepRow{
		ID: passStep(StageImplement, 1, 0), End: "returned", Status: "needs_context",
		Result: `{"status":"needs_context","summary":"stuck","needs_files":["internal/other/a.go"]}`,
	}
	f.pass()
	task := f.task()
	if task.Status != "open" || task.Build.Rerun != 1 || task.Build.Attempt != 1 {
		t.Fatalf("task status %q attempt %d rerun %d, want open at attempt 1, rerun 1",
			task.Status, task.Build.Attempt, task.Build.Rerun)
	}
	if want := []string{"thing.go", "internal/other/a.go"}; !reflect.DeepEqual(task.Files, want) {
		t.Fatalf("Files = %v, want %v", task.Files, want)
	}
	f.pass()
	start := f.lastStart()
	if start.ID != passStep(StageImplement, 1, 1) || start.Workspace != worktree {
		t.Fatalf("start %s in %s, want %s in %s", start.ID, start.Workspace, passStep(StageImplement, 1, 1), worktree)
	}
	if !slices.Contains(start.Owned, "internal/other/a.go") {
		t.Errorf("Owned = %v, want it to hold the granted file", start.Owned)
	}
	if !strings.Contains(start.Prompt, "these are now yours: internal/other/a.go") {
		t.Errorf("prompt does not name the granted file:\n%s", start.Prompt)
	}
	if data, err := os.ReadFile(filepath.Join(worktree, "thing.go")); err != nil || string(data) != "package thing\n" {
		t.Errorf("earlier work = %q, %v, want it kept in the worktree", data, err)
	}
}

// TestNeedsFilesPassGrantsEveryRequestThatNamesANewFile: an implementer that asks for one more file on each of four
// reruns is granted each one, the fourth among them, and runs again at its next rerun owning every file granted so
// far.
func TestNeedsFilesPassGrantsEveryRequestThatNamesANewFile(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	guardStartImplementer(f)
	const grants = 4
	files := make([]string, 0, grants+1)
	files = append(files, "thing.go")
	for rerun := range int64(grants) {
		file := fmt.Sprintf("internal/other/f%d.go", rerun)
		id := passStep(StageImplement, 1, rerun)
		f.steps.rows[id] = store.StepRow{
			ID: id, End: "returned", Status: "needs_context",
			Result: `{"status":"needs_context","summary":"stuck","needs_files":["` + file + `"]}`,
		}
		f.pass()
		files = append(files, file)
		task := f.task()
		if !reflect.DeepEqual(task.Files, files) || task.Build.Stage != StageImplement || task.Build.Attempt != 1 {
			t.Fatalf("grant %d: files %v at %q attempt %d, want %v at implement on attempt 1", rerun+1, task.Files,
				task.Build.Stage, task.Build.Attempt, files)
		}
		start := f.lastStart()
		if start.ID != passStep(StageImplement, 1, rerun+1) || !slices.Contains(start.Owned, file) {
			t.Fatalf("grant %d: start %s owning %v, want the implementer at rerun %d owning %s", rerun+1, start.ID,
				start.Owned, rerun+1, file)
		}
	}
}
