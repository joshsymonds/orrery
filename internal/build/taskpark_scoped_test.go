package build

import (
	"context"

	"github.com/joshsymonds/orrery/internal/store/pgtest"

	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// scopedRefusal is a passEvidence that refuses to start the runs of task seq, as the engine refuses a run it cannot
// start, and starts the runs of every other task as passEvidence does.
type scopedRefusal struct {
	*passEvidence
	seq int64
}

// RunTask records the attempt, and refuses it when it is a run of the refused task.
func (s scopedRefusal) RunTask(
	ctx context.Context, id, epic string, seq int64, revision, phase string, retried bool,
) (store.EvidenceRun, error) {
	if seq != s.seq {
		return s.passEvidence.RunTask(ctx, id, epic, seq, revision, phase, retried)
	}
	s.passEvidence.runs = append(s.passEvidence.runs, passRun{
		id: id, epic: epic, seq: seq, revision: revision, phase: phase, retried: retried,
	})
	return store.EvidenceRun{}, fmt.Errorf("refused: %w", enginehost.ErrEvidenceRefused)
}

// newScopedFixture returns a two-task fixture like newTwoTaskFixture whose store file is kept on the fixture, so a test
// can release a task's park in it (scopedClearPark). Its epic is planned with passTwoTaskPlan at its base, both open.
func newScopedFixture(t *testing.T) *passFixture {
	t.Helper()
	ctx := context.Background()
	setup := newStartSetup(t, readoptCommandGate("check"), readoptReviewGate())
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	s, err := store.Open(ctx, path, storetest.NoSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	if err = s.CreateEpic(ctx, store.ChangeRow{
		ID: passEpic, Repository: setup.epic.Repository, Base: setup.base, Title: "Build the thing",
		Phase: "accepted", Created: passClock(), Changed: passClock(), Gates: setup.epic.Gates,
	}); err != nil {
		t.Fatalf("CreateEpic: %v", err)
	}
	if _, err = s.ClaimTurn(ctx, passEpic, passClock()); err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	if err = s.CompleteTurn(ctx, passEpic, 1, passTwoTaskPlan(), passClock()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	buildRun(t, setup.epic.Repository, "update-ref", "refs/heads/main", setup.base)
	steps := &passSteps{rows: make(map[string]store.StepRow)}
	fakeEvidence := &passEvidence{store: s}
	checks := &reproChecks{store: s}
	return &passFixture{
		t: t, ctx: ctx, store: s, dbPath: path, repo: setup.epic.Repository, base: setup.base,
		stateDir: setup.stateDir, rolesPath: setup.rolesPath, getenv: setup.getenv, steps: steps,
		evidence: fakeEvidence, checks: checks,
		runner: New(Config{
			Store:    s,
			Steps:    steps,
			Evidence: fakeEvidence,
			Checks:   checks,
			Getenv:   setup.getenv,
			StateDir: setup.stateDir,
			Now:      passClock,
		}),
	}
}

// scopedFreshRed returns a two-task fixture whose tasks both stand at red at the base with no run yet, so the next pass
// starts each red run: a unit start a parked epic must not make.
func scopedFreshRed(t *testing.T) *passFixture {
	t.Helper()
	f := newTwoTaskFixture(t)
	for _, seq := range []int64{1, 2} {
		scopedSetBuild(t, f, seq, store.TaskBuild{Stage: StageRed, Base: f.base})
	}
	return f
}

// scopedRunning returns a two-task fixture whose tasks have both started their red run at the base, each still running.
func scopedRunning(t *testing.T) *passFixture {
	t.Helper()
	f := newTwoTaskFixture(t)
	f.pass()
	return f
}

// scopedImplementing returns a two-task fixture whose tasks both stand at implement on their first attempt, with no
// step yet, so the next pass snapshots their refs and starts their implementers.
func scopedImplementing(t *testing.T) *passFixture {
	t.Helper()
	f := newTwoTaskFixture(t)
	for _, seq := range []int64{1, 2} {
		f.baseline(scopedTask(t, f, seq), f.base)
		scopedSetBuild(t, f, seq, store.TaskBuild{Stage: StageImplement, Base: f.base, Attempt: 1})
	}
	return f
}

// scopedTask returns task seq of the fixture's stored epic, and fails the test when the epic has no such task.
func scopedTask(t *testing.T, f *passFixture, seq int64) store.ChangeTask {
	t.Helper()
	task, found := taskOf(f.epic(), seq)
	if !found {
		t.Fatalf("epic %s has no task %d", passEpic, seq)
	}
	return task
}

// scopedSetBuild moves task seq of the fixture's epic to to, from the build the epic holds for it now.
func scopedSetBuild(t *testing.T, f *passFixture, seq int64, to store.TaskBuild) {
	t.Helper()
	from := scopedTask(t, f, seq).Build
	if err := f.store.SetTaskBuild(f.ctx, passEpic, seq, from, to); err != nil {
		t.Fatalf("SetTaskBuild of task %d: %v", seq, err)
	}
}

// scopedPark parks task seq of the fixture's epic with reason as a park of class, held parked at the build it holds
// now, as the Runner's parks of a task hold it.
func scopedPark(t *testing.T, f *passFixture, seq int64, class store.ParkClass, reason string) {
	t.Helper()
	from := scopedTask(t, f, seq).Build
	to := from
	to.Held = HeldParked
	if err := f.store.ParkTask(f.ctx, passEpic, seq, from, to, class, reason, passClock()); err != nil {
		t.Fatalf("ParkTask of task %d as %s: %v", seq, class, err)
	}
}

// scopedClearPark empties the park of task seq in the store file. The planner's retry_task, which releases a task's park
// by name, is a later control and not in the store yet, so the test releases the park by the columns that release sets.
func scopedClearPark(t *testing.T, f *passFixture, seq int64) {
	t.Helper()
	db, err := pgtest.Open(t, f.dbPath)
	if err != nil {
		t.Fatalf("open store file: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Errorf("close store file: %v", err)
		}
	}()
	if _, err := pgtest.ExecContext(f.ctx, db,
		"UPDATE epic_tasks SET park_class = '', park = '', park_wake = '' WHERE epic = $1 AND seq = $2", passEpic, seq,
	); err != nil {
		t.Fatalf("clear park of task %d: %v", seq, err)
	}
}

// scopedRuns returns how many evidence runs the runner started for task seq.
func scopedRuns(f *passFixture, seq int64) int {
	n := 0
	for _, run := range f.checks.runs {
		if strings.HasPrefix(run.Path, taskLabel(seq)+"/") {
			n++
		}
	}
	return n
}

// scopedAssertOwnPark fails the test unless task 1 holds a task park whose reason starts with prefix, held parked, and
// the epic's park slot is empty while task 2 holds neither a park nor a hold.
func scopedAssertOwnPark(t *testing.T, f *passFixture, prefix string) {
	t.Helper()
	park := scopedTask(t, f, 1).Park
	if park.Class != store.ParkClassTask || !strings.HasPrefix(park.Reason, prefix) {
		t.Errorf("task 1 park %q as %q, want a task park starting %q", park.Reason, park.Class, prefix)
	}
	if held := scopedTask(t, f, 1).Build.Held; held != HeldParked {
		t.Errorf("task 1 held %q, want %q", held, HeldParked)
	}
	if got := f.epic().Parked; got != "" {
		t.Errorf("epic parked %q, want the epic slot empty: a task park is kept on its task", got)
	}
	if other := scopedTask(t, f, 2); other.Park.Reason != "" || other.Build.Held != "" {
		t.Errorf("task 2 park %q held %q, want neither: a sibling's park holds only its task", other.Park.Reason,
			other.Build.Held)
	}
}

// scopedAssertEpicStopped fails the test unless the epic holds a park of class, no task holds a park of its own, no
// step or evidence run started, and task 2's build is still second, as before the pass.
func scopedAssertEpicStopped(t *testing.T, f *passFixture, class store.ParkClass, second store.TaskBuild) {
	t.Helper()
	epic := f.epic()
	if epic.Parked == "" || epic.ParkClass != class {
		t.Errorf("epic parked %q as %q, want a park of class %q", epic.Parked, epic.ParkClass, class)
	}
	for _, task := range epic.Tasks {
		if task.Park.Reason != "" {
			t.Errorf("task %d park %q, want none: an epic park holds the epic", task.Seq, task.Park.Reason)
		}
	}
	if n := len(f.steps.starts); n != 0 {
		t.Errorf("steps started = %d, want none while the epic is parked", n)
	}
	if n := len(f.checks.runs); n != 0 {
		t.Errorf("evidence runs started = %d, want none while the epic is parked", n)
	}
	if got := scopedTask(t, f, 2).Build; got != second {
		t.Errorf("task 2 build = %+v, want it unmoved at %+v", got, second)
	}
}

// TestTaskParkScopedBuildSiblingStartsSamePass: a task whose own park stands holds only itself. In the same pass an
// unrelated sibling, open with no park, starts its next unit, and the epic's park slot stays empty.
func TestTaskParkScopedBuildSiblingStartsSamePass(t *testing.T) {
	t.Parallel()
	f := scopedImplementing(t)
	scopedPark(t, f, 1, store.ParkClassTask, "T1 parks for the planner")
	f.pass()
	if got := f.epic().Parked; got != "" {
		t.Errorf("epic parked %q, want the epic slot empty", got)
	}
	want := StepID(passEpic, 2, StageImplement, 1, 0, 0, 0)
	if len(f.steps.starts) != 1 || f.steps.starts[0].ID != want {
		t.Fatalf("steps started = %d, want only task 2's implementer %s", len(f.steps.starts), want)
	}
	if got := scopedTask(t, f, 2).Build.Step; got != want {
		t.Errorf("task 2 step = %q, want %s recorded in the same pass", got, want)
	}
	if build := scopedTask(t, f, 1).Build; build.Held != HeldParked || build.Step != "" {
		t.Errorf("task 1 build = %+v, want held parked with no step", build)
	}
}

// TestTaskParkScopedBuildStandingParkStopsItsUnit: a task's own park stops its unit by the unit's gate even where the
// build's hold is clear, since the park is what the task holds. Task 1 starts no step while its park stands, and its
// sibling task 2 starts its implementer in the same pass.
func TestTaskParkScopedBuildStandingParkStopsItsUnit(t *testing.T) {
	t.Parallel()
	f := scopedImplementing(t)
	from := scopedTask(t, f, 1).Build
	if err := f.store.ParkTask(
		f.ctx, passEpic, 1, from, from, store.ParkClassTask, "T1 parks for the planner", passClock(),
	); err != nil {
		t.Fatalf("ParkTask of task 1: %v", err)
	}
	f.pass()
	want := StepID(passEpic, 2, StageImplement, 1, 0, 0, 0)
	if len(f.steps.starts) != 1 || f.steps.starts[0].ID != want {
		t.Fatalf("steps started = %d, want only task 2's implementer %s", len(f.steps.starts), want)
	}
	if build := scopedTask(t, f, 1).Build; build.Step != "" || build.Refs != "" {
		t.Errorf("task 1 build = %+v, want it unmoved while its park stands", build)
	}
}

// TestTaskParkScopedBuildDependentWaits: a task whose depends_on names a parked task waits for it as it waits for any
// open task it depends on. The interpret layer (kinds.Build) holds that dependent back and hands the Runner only the
// builds it runs, so the Runner runs the independent sibling and holds the parked task, and never sees the dependent.
func TestTaskParkScopedBuildDependentWaits(t *testing.T) {
	t.Parallel()
	plan := passTwoTaskPlan()
	dependent := plan.Tasks[0]
	dependent.Title = "Build the dependent thing"
	dependent.DependsOn = []string{"Build the thing"}
	plan.Tasks = append(plan.Tasks, dependent)
	f := newPlanFixture(t, plan)
	scopedSetBuild(t, f, 1, store.TaskBuild{Stage: StageImplement, Base: f.base, Attempt: 1})
	f.baseline(scopedTask(t, f, 2), f.base)
	scopedSetBuild(t, f, 2, store.TaskBuild{Stage: StageImplement, Base: f.base, Attempt: 1})
	scopedPark(t, f, 1, store.ParkClassTask, "T1 parks for the planner")

	rows := kinds.Rows{Epic: f.epic()}
	var handed []int64
	for _, task := range rows.Epic.Tasks {
		action := kinds.Build{}.Decide(kinds.Node{Run: store.NodeRun{Task: task.Seq}}, rows)
		if action.Kind == kinds.ActRun {
			handed = append(handed, task.Seq)
		}
	}
	if !slices.Equal(handed, []int64{1, 2}) {
		t.Fatalf(
			"builds the interpret hands the Runner = %v, want [1 2]: task 3 waits on its parked dependency",
			handed,
		)
	}
	f.runner.PassTasks(f.ctx, passEpic, handed)
	if got := f.epic().Parked; got != "" {
		t.Errorf("epic parked %q, want the epic slot empty", got)
	}
	if n := len(f.steps.starts); n != 1 || f.steps.starts[0].ID != StepID(passEpic, 2, StageImplement, 1, 0, 0, 0) {
		t.Errorf("steps started = %d, want only the independent sibling's implementer", n)
	}
	if build := scopedTask(t, f, 1).Build; build.Held != HeldParked || build.Step != "" {
		t.Errorf("task 1 build = %+v, want held parked with no step", build)
	}
	if got := scopedTask(t, f, 3).Build; got != (store.TaskBuild{}) {
		t.Errorf("dependent task 3 build = %+v, want it unmoved", got)
	}
}

// TestTaskParkScopedBuildTaskParkKinds: each way a unit parks its task holds that task alone. Task 1 parks and the epic
// slot stays empty, while sibling task 2 holds neither a park nor a hold.
func TestTaskParkScopedBuildTaskParkKinds(t *testing.T) {
	t.Parallel()
	t.Run("environment_handoff", func(t *testing.T) {
		t.Parallel()
		f := scopedRunning(t)
		f.addEnvironmentCapture(f.checkID(StageRed, 0, 0), evidence.PhaseRed, f.base, envLine("slot"))
		f.pass()
		f.addEnvironmentCapture(f.checkID(StageRed, 0, 1), evidence.PhaseRed, f.base, envLine("slot"))
		f.pass()
		scopedAssertOwnPark(t, f, "T1 red capture")
	})
	t.Run("blocked_orchestrator", func(t *testing.T) {
		t.Parallel()
		f := newTwoTaskFixture(t)
		repeatRoles(f)
		f.pass()
		f.finishCheck(f.checkID(StageRed, 0, 0), store.NodeCheckEnd{Exit: 1})
		f.pass()
		f.returnRequest(0, "blocked", "the spec does not say which field")
		f.pass()
		f.blockOrchestrator(orchID(0, 0), "the spec names no field")
		f.pass()
		scopedAssertOwnPark(t, f, "T1 orchestrator "+orchID(0, 0)+" returned blocked")
		if reason := scopedTask(t, f, 1).Park.Reason; !strings.Contains(reason, "retry_task T1 runs the orchestrator") {
			t.Errorf("task 1 park %q, want it to name retry_task T1", reason)
		}
	})
	t.Run("fault_repeat", func(t *testing.T) {
		t.Parallel()
		plan := passTwoTaskPlan()
		plan.Tasks[0].Evidence = suppliedPlan().Tasks[0].Evidence
		f := newPlanFixture(t, plan)
		f.runner = New(Config{Checks: f.checks,
			Store: f.store, Steps: f.steps, Evidence: scopedRefusal{passEvidence: f.evidence, seq: 1},
			Getenv: f.getenv, StateDir: f.stateDir, Now: passClock,
		})
		clock, _ := faultSeams(f)
		f.pass()
		clock.at = clock.at.Add(faultWait)
		f.pass()
		scopedAssertOwnPark(t, f, "T1 red failed on its free rerun")
		if n := scopedRuns(f, 2); n != 1 {
			t.Errorf("task 2 runs started = %d, want its one red run, untouched by task 1's faults", n)
		}
	})
	t.Run("no_progress_repeat", func(t *testing.T) {
		t.Parallel()
		f := newTwoTaskFixture(t)
		for range 2 {
			f.runner.failed(f.ctx, passEpic, 1, "make reproduction overlay", errStuckOverlay)
			f.runner.afterAction(f.ctx, f.epic(), View{Task: scopedTask(t, f, 1)})
		}
		scopedAssertOwnPark(t, f, "T1 makes no progress: make reproduction overlay failed again")
	})
	t.Run("ladder_repeat_handoff", func(t *testing.T) {
		t.Parallel()
		f := newTwoTaskFixture(t)
		repeatRoles(f)
		f.pass()
		f.finishCheck(f.checkID(StageRed, 0, 0), store.NodeCheckEnd{Exit: 1})
		f.pass()
		repeatTurnStarted(f, repeatFail(f, 1, testOutput("TestInvoiceTotals", "0.03"), "the model wanted more"))
		ladderNextTry(f, writerImplementer)
		before := repeatFail(f, 2, testOutput("TestInvoiceTotals", "7.41"), "the model wrote something else")
		repeatParkedFor(f, 2)
		repeatNoTurn(f, before)
		scopedAssertOwnPark(t, f, "T1 try 2: the failure repeats try 1")
	})
}

// TestTaskParkScopedBuildReleaseRestartsOnlyThatTask: once task 1's park is cleared, its held build releases and its
// unit runs again under its next rerun, while task 2, parked as well, stays held with no run of its own.
func TestTaskParkScopedBuildReleaseRestartsOnlyThatTask(t *testing.T) {
	t.Parallel()
	f := newScopedFixture(t)
	f.pass()
	scopedPark(t, f, 1, store.ParkClassTask, "T1 parks for the planner")
	scopedPark(t, f, 2, store.ParkClassTask, "T2 parks for the planner")
	scopedClearPark(t, f, 1)
	f.pass()
	if task := scopedTask(t, f, 1); task.Park.Reason != "" || task.Build.Held != "" || task.Build.Rerun != 1 {
		t.Errorf("task 1 park %q held %q rerun %d, want released to rerun 1", task.Park.Reason, task.Build.Held,
			task.Build.Rerun)
	}
	if got := f.lastCheck(); got.ID != f.checkID(StageRed, 0, 1) || got.Revision != f.base ||
		got.Path != store.OrdinaryReceiptPath(1, 0, StageRed, 0) {
		t.Fatalf("last check %+v, want task 1's released red", got)
	}
	if task := scopedTask(t, f, 2); task.Park.Reason == "" || task.Build.Held != HeldParked {
		t.Errorf("task 2 park %q held %q, want still parked", task.Park.Reason, task.Build.Held)
	}
	if n := scopedRuns(f, 2); n != 1 {
		t.Errorf("task 2 runs started = %d, want only its first red run", n)
	}
}

// TestTaskParkScopedBuildEpicLevelStopsEveryTask: a park of the epic's slot stops every task, so no task starts a unit,
// whichever epic-level park it is and whether the park is stored before the pass or the pass itself parks the epic.
func TestTaskParkScopedBuildEpicLevelStopsEveryTask(t *testing.T) {
	t.Parallel()
	t.Run("branch_gone", func(t *testing.T) {
		t.Parallel()
		f := scopedFreshRed(t)
		if err := f.store.SetEpicBranch(f.ctx, passEpic, branchCreated); err != nil {
			t.Fatalf("SetEpicBranch: %v", err)
		}
		second := scopedTask(t, f, 2).Build
		f.pass()
		scopedAssertEpicStopped(t, f, store.ParkClassBranch, second)
	})
	t.Run("branch_moved", func(t *testing.T) {
		t.Parallel()
		f := scopedFreshRed(t)
		elsewhere := buildObject(t, f.repo, f.base)
		buildRun(t, f.repo, "update-ref", BranchRef(passEpic), elsewhere)
		second := scopedTask(t, f, 2).Build
		f.pass()
		scopedAssertEpicStopped(t, f, store.ParkClassBranch, second)
	})
	t.Run("ref_move", func(t *testing.T) {
		t.Parallel()
		f := scopedFreshRed(t)
		scopedPark(t, f, 1, store.ParkClassRefMove, "the implementer moved main unexplained")
		second := scopedTask(t, f, 2).Build
		f.pass()
		scopedAssertEpicStopped(t, f, store.ParkClassRefMove, second)
	})
	t.Run("release", func(t *testing.T) {
		t.Parallel()
		f := scopedFreshRed(t)
		if err := f.store.ParkEpic(
			f.ctx, passEpic, store.ParkClassReleaseStep, "the release stopped", passClock(),
		); err != nil {
			t.Fatalf("ParkEpic: %v", err)
		}
		second := scopedTask(t, f, 2).Build
		f.pass()
		scopedAssertEpicStopped(t, f, store.ParkClassReleaseStep, second)
	})
	t.Run("orchestrator", func(t *testing.T) {
		t.Parallel()
		f := scopedFreshRed(t)
		if err := f.store.ParkEpic(f.ctx, passEpic, store.ParkClassOrchestrator, "the orchestrator does not load",
			passClock()); err != nil {
			t.Fatalf("ParkEpic: %v", err)
		}
		second := scopedTask(t, f, 2).Build
		f.pass()
		scopedAssertEpicStopped(t, f, store.ParkClassOrchestrator, second)
	})
	t.Run("stall", func(t *testing.T) {
		t.Parallel()
		f := scopedFreshRed(t)
		if err := f.store.ParkEpic(f.ctx, passEpic, store.ParkClassStall, "nothing moves", passClock()); err != nil {
			t.Fatalf("ParkEpic: %v", err)
		}
		second := scopedTask(t, f, 2).Build
		f.pass()
		scopedAssertEpicStopped(t, f, store.ParkClassStall, second)
	})
	t.Run("role_load_error", func(t *testing.T) {
		t.Parallel()
		f := scopedImplementing(t)
		if err := os.Remove(f.rolesPath); err != nil {
			t.Fatal(err)
		}
		second := scopedTask(t, f, 2).Build
		f.pass()
		if got := f.epic().ParkClass; got != store.ParkClassOrchestrator {
			t.Errorf("epic park class %q, want %q for a role error", got, store.ParkClassOrchestrator)
		}
		scopedAssertEpicStopped(t, f, store.ParkClassOrchestrator, second)
		if build := scopedTask(t, f, 1).Build; build.Held != HeldParked {
			t.Errorf("task 1 build held %q, want %q so it releases once the epic's park is retried", build.Held,
				HeldParked)
		}
	})
}
