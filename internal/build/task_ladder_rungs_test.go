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

// ladderRungToRecarve climbs task 1 of f from its first attempt through its second and the orchestrator's own attempt
// on rung 3, and fails that attempt onto rung 4, the change of approach. The orchestrator's attempt runs the
// implementer's agent, as the role file names no attempt. Rung 4 starts no step until the planner's change of approach
// is stored.
func ladderRungToRecarve(t *testing.T, f *passFixture) {
	t.Helper()
	redRun := passRunID(StageRed, 1)
	f.addRun(redRun, evidence.PhaseRed, f.base, 1, evidence.VerdictFails)
	f.setBuild(store.TaskBuild{Stage: StageImplement, Base: f.base, Attempt: 1, Revision: f.base, RedRun: redRun})
	ladderClimbExecute(f, Action{Kind: ActFail, Reason: "returned blocked: first cause"})
	ladderClimbCheck(f, 1, store.MovedByUnit)
	ladderClimbExecute(f, Action{Kind: ActFail, Reason: "returned blocked: second cause"})
	ladderClimbCheck(f, 2, store.MovedByUnit)

	f.writeRoles("orchestrator = \"" + orchAgent + "\"\nplanner = \"" + plannerAgent + "\"\n")
	f.pass()
	// The fixture's role file names the implementer as claude-impl, and no attempt key.
	const implementerAgent = "claude-impl"
	wantID := passStep(StageImplement, store.OrchestratorRung, 0)
	if got := f.lastStart(); got.ID != wantID || got.Agent != implementerAgent {
		t.Fatalf("last start %s under %q, want the orchestrator's own attempt on rung %d under the implementer's %q",
			got.ID, got.Agent, store.OrchestratorRung, implementerAgent)
	}
	ladderClimbExecute(f, Action{Kind: ActFail, Reason: "returned blocked: third cause"})
	ladderClimbCheck(f, store.OrchestratorRung, store.MovedByUnit)

	started := len(f.steps.starts)
	f.pass()
	if got := len(f.steps.starts); got != started {
		t.Fatalf("steps started = %d while awaiting the change of approach, want none", got-started)
	}
	if build := f.task().Build; build.Attempt != store.ApproachRung || build.Step != "" {
		t.Fatalf("build %+v, want rung %d with no step, awaiting the planner", build, store.ApproachRung)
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

// ladderRungCarryApproach carries out the pending change_approach action of f's epic, as the engine does after the
// planner's turn that returned it.
func ladderRungCarryApproach(t *testing.T, f *passFixture) {
	t.Helper()
	pending, err := f.store.PendingActions(f.ctx)
	if err != nil {
		t.Fatalf("PendingActions: %v", err)
	}
	var action *store.PlannerAction
	for i := range pending {
		if pending[i].Epic == passEpic && pending[i].Kind == store.ActionChangeApproach {
			action = &pending[i]
		}
	}
	if action == nil {
		t.Fatal("no pending change_approach action after the planner's turn")
	}
	if _, err = f.store.CarryOutAction(f.ctx, *action, passClock()); err != nil {
		t.Fatalf("CarryOutAction: %v", err)
	}
}

// ladderRungRecarve has the planner return one change_approach for task 1 of f that sets the deliverable, adds files
// and removes remove, and carries that action out. The turn plans no task.
func ladderRungRecarve(t *testing.T, f *passFixture, files, remove []string) {
	t.Helper()
	ladderRungTurn(t, f, store.EpicPlan{
		Outline: "The change of approach", Outcome: "work",
		Actions: []store.EpicActionInput{ladderRungApproach(files, remove)},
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

// TestLadderRungClimbsThroughRecarveToGap: a task fails its two attempts, its orchestrator's own attempt on rung 3, then
// waits for the planner's recarve on rung 4. The recarve adds a file and removes one, and the task runs two attempts under
// it, on rungs 4 and 5, before a failure on rung 5 ends it as a gap.
func TestLadderRungClimbsThroughRecarveToGap(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	ladderRungToRecarve(t, f)
	ladderRungRecarve(t, f, []string{ladderRungFile}, []string{ladderRungRemoved})

	f.pass()
	if got := f.lastStart().ID; got != passStep(StageImplement, store.ApproachRung, 0) {
		t.Fatalf("last start %s, want the implementer on rung %d under the recarve", got, store.ApproachRung)
	}
	if files := f.task().Files; !slices.Equal(files, []string{ladderRungFile}) {
		t.Errorf("task files = %q, want the recarve's file alone", files)
	}

	f.setStep(passStep(StageImplement, store.ApproachRung, 0), endChecksFailed, "")
	f.pass()
	ladderClimbCheck(f, store.ApproachRung, store.MovedByUnit)
	f.pass()
	if got := f.lastStart().ID; got != passStep(StageImplement, store.LastRung, 0) {
		t.Fatalf("last start %s, want the second attempt of the recarve on rung %d", got, store.LastRung)
	}

	f.setStep(passStep(StageImplement, store.LastRung, 0), endChecksFailed, "")
	f.pass()
	if status := f.task().Status; status != store.TaskGap {
		t.Fatalf("task status = %q, want %q", status, store.TaskGap)
	}
	byRung := map[int64]store.TaskRung{}
	for _, rung := range f.task().Rungs {
		byRung[rung.Rung] = rung
	}
	if rung := byRung[store.GapRung]; rung.Kind != store.RungGap || rung.Outcome != store.RungGapped {
		t.Errorf("rung %d = %+v, want a gap rung that ended gapped", store.GapRung, rung)
	}
	if rung := byRung[store.ApproachRung]; rung.Kind != store.RungApproach || rung.MovedBy != store.MovedByUnit {
		t.Errorf("rung %d = %+v, want the recarve rung moved by the unit", store.ApproachRung, rung)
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

// TestLadderRungCannotMeetGoesToRecarve: an orchestrator's cannot_meet on rung 1 climbs the task straight to rung 4, the
// recarve, moved by cannot_meet, and starts no step there until the planner's change of approach is stored.
func TestLadderRungCannotMeetGoesToRecarve(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	f.endOrchestrator(orchID(0, 0), orchReturn(t, map[string]any{
		"decision": "cannot_meet", "failure": "the spec asks for two fields that cannot both hold",
	}))
	f.pass()
	build := f.task().Build
	if build.Attempt != store.ApproachRung || build.Stage != StageImplement || build.Step != "" {
		t.Fatalf("build = %+v, want rung %d at implement with no step, awaiting the recarve", build, store.ApproachRung)
	}
	var moved bool
	for _, rung := range f.task().Rungs {
		moved = moved || rung.Rung == store.ApproachRung && rung.Kind == store.RungApproach &&
			rung.MovedBy == store.MovedByCannotMeet
	}
	if !moved {
		t.Errorf("rungs = %+v, want rung %d an approach rung moved by cannot_meet", f.task().Rungs, store.ApproachRung)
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
			if build := f.task().Build; build.Attempt != store.ApproachRung {
				t.Errorf("build attempt = %d, want the task still on rung %d", build.Attempt, store.ApproachRung)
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
