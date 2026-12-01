package build

import (
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// The invented values the ladder tests use: the deliverable and reason of a change of approach, the file a recarve or a
// re-brief adds, the file a recarve removes, and the failure a re-brief answers.
const (
	ladderRungDeliverable = "The thing holds through b.go."
	ladderRungReason      = "the approach needs the second file"
	ladderRungFile        = "b.go"
	ladderRungRemoved     = "thing.go"
	ladderRungFirst       = "the spec does not say which field"
)

// ladderRungTasks returns a second task of the epic that owns file, as a planner's turn plans it.
func ladderRungTasks(file string) []store.EpicTaskInput {
	return []store.EpicTaskInput{{
		Title: "Build the other thing", Deliverable: "The other thing holds", Files: []string{file},
		Requirements: []string{"R1"}, Gate: "check",
		Evidence: evidence.Item{
			Capture: []string{"scripts/check"}, Limit: 60, Conclusion: "the other holds", Judge: "the judge",
		},
	}}
}

// ladderRungTurn claims a planner turn on the epic of f, and completes it with plan.
func ladderRungTurn(t *testing.T, f *passFixture, plan store.EpicPlan) {
	t.Helper()
	turn, err := f.store.ClaimTurn(f.ctx, passEpic, passClock())
	if err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	if err = f.store.CompleteTurn(f.ctx, passEpic, turn.Seq, plan, passClock()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
}

// ladderRungToRecarve runs task 1 of f through three failed tries: its first attempt, its second, which the orchestrator's
// rerun starts, and its third, which the orchestrator's own attempt writes, so the implementer's agent runs it as the
// role file names no attempt. The orchestrator decides cannot_meet on the third try, which parks the task for the planner:
// the planner's recarve starts try 4 on approach (ladderRungRecarve).
func ladderRungToRecarve(t *testing.T, f *passFixture) {
	t.Helper()
	redRun := passRunID(StageRed, 1)
	f.addRun(redRun, evidence.PhaseRed, f.base, 1, evidence.VerdictFails)
	f.setBuild(store.TaskBuild{Stage: StageImplement, Base: f.base, Attempt: 1, Revision: f.base, RedRun: redRun})
	const first, second, third = "returned blocked: first cause", "returned blocked: second cause", "returned blocked: third cause"
	ladderClimbExecute(f, Action{Kind: ActFail, Reason: first})
	ladderClimbCheckEnded(f, 1, first)
	ladderNextTry(f, writerImplementer)
	ladderClimbExecute(f, Action{Kind: ActFail, Reason: second})
	ladderClimbCheckEnded(f, 2, second)

	ladderNextTry(f, writerOrchestrator)
	// The fixture's role file names the implementer as claude-impl, and no attempt key.
	const implementerAgent = "claude-impl"
	wantID := passStep(StageImplement, 3, 0)
	if got := f.lastStart(); got.ID != wantID || got.Agent != implementerAgent {
		t.Fatalf("last start %s under %q, want the orchestrator's own attempt on try %d under the implementer's %q",
			got.ID, got.Agent, 3, implementerAgent)
	}
	ladderClimbExecute(f, Action{Kind: ActFail, Reason: third})
	ladderClimbEndedAt(f, 3)
	f.pass()
	build := f.task().Build
	id := StepID(passEpic, 1, StageOrchestrate, build.Attempt, build.Rerun, build.Decisions, 0)
	f.endOrchestrator(id, orchReturn(t, map[string]any{
		"decision": "cannot_meet", "failure": "the spec asks for two fields that cannot both hold",
	}))
	f.pass()
	if build := f.task().Build; build.Held != HeldParked {
		t.Fatalf("build = %+v, want held parked for the planner after cannot_meet", build)
	}
}

// ladderRungApproach returns the change_approach action of task 1 that sets the deliverable, adds files and removes
// remove.
func ladderRungApproach(files, remove []string) store.EpicActionInput {
	return store.EpicActionInput{
		Kind: store.ActionChangeApproach, Task: 1, Deliverable: ladderRungDeliverable,
		Files: files, Remove: remove, Reason: ladderRungReason,
	}
}

// ladderRungCarryApproach carries out the pending actions of f's epic, in order, as the engine does after the planner's
// turn that returned them: the change_approach and, where the turn names one, the retry_epic that releases the park.
func ladderRungCarryApproach(t *testing.T, f *passFixture) {
	t.Helper()
	pending, err := f.store.PendingActions(f.ctx)
	if err != nil {
		t.Fatalf("PendingActions: %v", err)
	}
	var carried int
	for _, action := range pending {
		if action.Epic != passEpic {
			continue
		}
		if _, err = f.store.CarryOutAction(f.ctx, action, passClock()); err != nil {
			t.Fatalf("CarryOutAction %s: %v", action.Kind, err)
		}
		carried++
	}
	if carried == 0 {
		t.Fatal("no pending action after the planner's turn")
	}
}

// ladderRungRecarve has the planner return one change_approach for task 1 of f that sets the deliverable, adds files
// and removes remove, and carries that action out. The turn plans no task.
func ladderRungRecarve(t *testing.T, f *passFixture, files, remove []string) {
	t.Helper()
	ladderRungTurn(t, f, store.EpicPlan{
		Outline: "The change of approach", Outcome: "work",
		Actions: []store.EpicActionInput{
			ladderRungApproach(files, remove), {Kind: store.ActionRetryEpic, Reason: ladderRungReason},
		},
	})
	ladderRungCarryApproach(t, f)
}

// ladderRungReBrief returns the orchestrator's return of a re-brief that adds file and removes nothing.
func ladderRungReBrief(t *testing.T, file string) string {
	t.Helper()
	return orchReturn(t, map[string]any{
		"decision": "re_brief", "version": versionWith(map[string]any{
			"changed": []string{"files"}, "files": []string{file},
		}),
	})
}

// TestLadderRungTriesRunUnderTheRecarve: a task fails its three tries, then waits for the planner's recarve, which starts
// try 4 under its version. The orchestrator's rerun starts try 5 once try 4 fails, and try 5's failure waits for the
// orchestrator: the task stays open, with no gap.
func TestLadderRungTriesRunUnderTheRecarve(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	ladderRungToRecarve(t, f)
	ladderRungRecarve(t, f, []string{ladderRungFile}, []string{ladderRungRemoved})

	f.pass()
	if got := f.lastStart().ID; got != passStep(StageImplement, 4, 0) {
		t.Fatalf("last start %s, want the implementer on try %d under the recarve", got, 4)
	}
	if files := f.task().Files; !slices.Equal(files, []string{ladderRungFile}) {
		t.Errorf("task files = %q, want the recarve's file alone", files)
	}

	f.setStep(passStep(StageImplement, 4, 0), endChecksFailed, "")
	f.pass()
	ladderClimbEndedAt(f, 4)
	ladderNextTry(f, writerImplementer)
	if got := f.lastStart().ID; got != passStep(StageImplement, 5, 0) {
		t.Fatalf("last start %s, want try %d under the recarve", got, 5)
	}

	f.setStep(passStep(StageImplement, 5, 0), endChecksFailed, "")
	f.pass()
	ladderClimbEndedAt(f, 5)
	byRung := map[int64]store.TaskRung{}
	for _, rung := range f.task().Rungs {
		byRung[rung.Rung] = rung
	}
	if rung := byRung[4]; rung.Kind != store.RungApproach || rung.Outcome != store.RungFailed {
		t.Errorf("rung %d = %+v, want the recarve's try ended failed", 4, rung)
	}
}

// TestLadderRungReBriefReruns: an orchestrator's re-brief on a request reruns the implementer on the task's rung with
// no attempt spent, and its files join the task's files.
func TestLadderRungReBriefReruns(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	f.endOrchestrator(orchID(0, 0), ladderRungReBrief(t, "c.go"))
	f.pass()
	if build := f.task().Build; build.Stage != StageImplement || build.Rerun != 1 || build.Attempt != 1 {
		t.Fatalf("build = %+v, want implement at attempt 1 and rerun 1, with no attempt spent", build)
	}
	if files := f.task().Files; !slices.Equal(files, []string{"thing.go", "c.go"}) {
		t.Fatalf("task files = %q, want the re-brief's file added", files)
	}
	if got := f.lastStart().ID; got != passStep(StageImplement, 1, 1) {
		t.Errorf("last start %s, want the implementer at rerun 1 of attempt 1", got)
	}
}

// TestLadderRungReBriefOnAFailureAnEarlierReBriefAnsweredIsCarriedOut: a second re-brief on a request whose failure an
// earlier re-brief answered is carried out as the first was, with no attempt spent and its file added.
func TestLadderRungReBriefOnAFailureAnEarlierReBriefAnsweredIsCarriedOut(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	f.endOrchestrator(orchID(0, 0), ladderRungReBrief(t, "c.go"))
	f.pass()
	f.returnRequest(1, "blocked", ladderRungFirst)
	f.pass()
	f.endOrchestrator(orchID(1, 1), ladderRungReBrief(t, "d.go"))
	f.pass()
	build := f.task().Build
	if build.Attempt != 1 || build.Rerun != 2 || build.Stage != StageImplement || build.Decisions != 2 {
		t.Fatalf("build = %+v, want the second re-brief carried out at attempt 1, rerun 2", build)
	}
	if files := f.task().Files; !slices.Equal(files, []string{"thing.go", "c.go", "d.go"}) {
		t.Errorf("task files = %q, want both re-briefs' files added", files)
	}
}

// TestLadderRungCannotMeetParksForPlanner: an orchestrator's cannot_meet on the first try ends that try and parks the task
// for the planner, which writes the recarve: no try after the first is started by the decision.
func TestLadderRungCannotMeetParksForPlanner(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	f.endOrchestrator(orchID(0, 0), orchReturn(t, map[string]any{
		"decision": "cannot_meet", "failure": "the spec asks for two fields that cannot both hold",
	}))
	f.pass()
	build := f.task().Build
	if build.Attempt != 1 || build.Stage != StageOrchestrate || build.Held != HeldParked {
		t.Fatalf("build = %+v, want try 1 ended, held parked for the planner", build)
	}
	if rungs := f.task().Rungs; len(rungs) != 1 || rungs[0].Outcome != store.RungFailed {
		t.Errorf("rungs = %+v, want only try 1, ended failed", rungs)
	}
}

// TestLadderRungRecarveGrantsAHeldFile: a recarve that adds a file an open task owns, or an accepted task has not
// integrated, is granted: the file joins the task's files, no refusal is recorded, and the task stays on its rung. The
// planner's turn plans the holder and the recarve together, so the holder exists when the recarve is carried out.
func TestLadderRungRecarveGrantsAHeldFile(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		accept bool
	}{
		{"an open task owns the file", false},
		{"an accepted task has not integrated the file", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newPassFixture(t)
			ladderRungToRecarve(t, f)
			ladderRungTurn(t, f, store.EpicPlan{
				Tasks: ladderRungTasks(ladderRungFile), Outcome: "work",
				Actions: []store.EpicActionInput{ladderRungApproach([]string{ladderRungFile}, nil)},
			})
			if tc.accept {
				other := f.epic().Tasks[1]
				if err := f.store.AcceptTask(f.ctx, passEpic, other.Seq, other.Build, "reviewed"); err != nil {
					t.Fatalf("AcceptTask: %v", err)
				}
			}
			ladderRungCarryApproach(t, f)
			if files := f.task().Files; !slices.Contains(files, ladderRungFile) {
				t.Errorf("task files = %q, want the held file granted", files)
			}
			for _, decision := range f.epic().Decisions {
				if strings.HasSuffix(decision.ID, "-refused") {
					t.Errorf("decision %+v, want no refusal of the change of approach", decision)
				}
			}
			if build := f.task().Build; build.Attempt != 4 {
				t.Errorf("build attempt = %d, want the task still on rung %d", build.Attempt, 4)
			}
		})
	}
}

// ladderRungReBriefFiles returns the orchestrator's return of a re-brief whose version adds add and removes remove.
func ladderRungReBriefFiles(t *testing.T, add, remove []string) string {
	t.Helper()
	return orchReturn(t, map[string]any{
		"decision": "re_brief", "version": versionWith(map[string]any{
			"changed": []string{"files"}, "files": add, "remove": remove,
		}),
	})
}

// TestLadderRungReBriefRemovesFiles: a re-brief drops a file the task owns and adds another, and reruns the implementer
// on the same rung with no attempt spent, the task then holding the files its version leaves it.
func TestLadderRungReBriefRemovesFiles(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	f.endOrchestrator(orchID(0, 0), ladderRungReBriefFiles(t, []string{"c.go"}, []string{"thing.go"}))
	f.pass()
	if build := f.task().Build; build.Stage != StageImplement || build.Rerun != 1 || build.Attempt != 1 {
		t.Fatalf("build = %+v, want implement at attempt 1 and rerun 1, with no attempt spent", build)
	}
	if files := f.task().Files; !slices.Equal(files, []string{"c.go"}) {
		t.Errorf("task files = %q, want the re-brief's file alone", files)
	}
}

// TestLadderRungReBriefRefusesAnUnownedOrLastFileRemoval: a re-brief that removes a file the task does not own, or
// that would leave the task no files, is refused when it is carried out. The refusal decides nothing and climbs no
// rung: the orchestrator runs again on the state as it is. The same re-brief refused alike again is no progress, so the
// task parks for the planner with the refusal, still on its rung. The task's files do not change.
func TestLadderRungReBriefRefusesAnUnownedOrLastFileRemoval(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		add    []string
		remove []string
		refuse string
	}{
		{"a file the task does not own", nil, []string{"nope.go"}, "version.remove[0]: not one of the task's files"},
		{"the last file of the task", nil, []string{"thing.go"}, "version.remove: the task would be left no files"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newRequestFixture(t)
			rerun := f.task().Build.Rerun
			f.endOrchestrator(orchID(rerun, 0), ladderRungReBriefFiles(t, tc.add, tc.remove))
			f.pass()
			build := f.task().Build
			if build.Attempt != 1 || build.Stage != StageOrchestrate || build.Rerun != rerun+1 || build.Held != "" {
				t.Fatalf("build = %+v, want the orchestrator run again on rung 1 after the refused re-brief", build)
			}
			f.endOrchestrator(orchID(rerun+1, 0), ladderRungReBriefFiles(t, tc.add, tc.remove))
			f.pass()
			build = f.task().Build
			if build.Attempt != 1 || build.Held != HeldParked {
				t.Fatalf("build = %+v, want the task parked on rung 1 after the same refusal again", build)
			}
			if parked := f.epic().Parked; !strings.Contains(parked, "orreryd refused when it carried it out: "+
				tc.refuse) || !strings.Contains(parked, "as "+orchID(rerun, 0)+" did") {
				t.Errorf("park reason %q, want the refusal %q and the orchestrator it repeated", parked, tc.refuse)
			}
			if files := f.task().Files; !slices.Equal(files, []string{"thing.go"}) {
				t.Errorf("task files = %q, want them unchanged", files)
			}
		})
	}
}

// TestLadderRungReBriefChangingTheEvidenceRunsRed: a re-brief that changes the evidence stores its version checking and
// moves the build to red, as a rerun that changes the evidence does, keeping its attempt.
func TestLadderRungReBriefChangingTheEvidenceRunsRed(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	f.endOrchestrator(orchID(0, 0), orchReturn(t, map[string]any{
		"decision": "re_brief", "version": versionWith(map[string]any{
			"changed": []string{"evidence"}, "evidence": redCheckItem(),
		}),
	}))
	f.pass()
	task := f.task()
	if task.Build.Stage != StageRed || task.Build.Attempt != 1 || task.Build.Rerun != 1 {
		t.Fatalf("build stage %q attempt %d rerun %d, want red at attempt 1 and rerun 1",
			task.Build.Stage, task.Build.Attempt, task.Build.Rerun)
	}
	if _, ok := task.Checking(); !ok {
		t.Errorf("Checking() = false, want the re-brief's version checking")
	}
}
