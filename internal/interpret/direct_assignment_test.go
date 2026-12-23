package interpret

import (
	"encoding/json"
	"testing"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/workflow"
)

// TestDirectAssignmentVerification: an assignment with no planner turn runs everything, a later planner selection
// governs new runs, and a run that began under the assignment keeps it.
func TestDirectAssignmentVerification(t *testing.T) {
	t.Parallel()
	gates := func() []kinds.DoneGate { return []kinds.DoneGate{{Name: "required", Always: true}, {Name: "selected"}} }
	scope := kinds.VerifyScope{Tests: []string{"R1"}, TakeMain: true}
	epic := store.ChangeRow{Tasks: []store.ChangeTask{{Seq: 1, Status: taskOpen}}}
	steps := turnSteps{rows: map[string]store.StepRow{
		"s1": selectionReturn(t, `{"gates":[{"gate":"selected","run":true,"reason":"go"}]}`),
	}}
	settle := func(epic store.ChangeRow, result string) kinds.Verification {
		t.Helper()
		got, err := plannedVerification(t.Context(), steps, epic, result, gates, scope)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	first := settle(epic, "")
	if !first.Assignment || first.Turn != 0 || first.Unplanned != "" || len(first.Gates) != 2 ||
		!first.Gates[0].Run || !first.Gates[1].Run {
		t.Fatalf("assignment verification = %+v", first)
	}
	recorded, err := json.Marshal(map[string]any{"verification": first})
	if err != nil {
		t.Fatal(err)
	}
	epic.Turns = []store.EpicTurn{{Seq: 1, State: turnSucceeded, Step: "s1"}}
	if got := settle(epic, ""); got.Turn != 1 || got.Assignment {
		t.Errorf("a planner selection does not govern a new run: %+v", got)
	}
	if got := settle(epic, string(recorded)); !got.Assignment || got.Turn != 0 {
		t.Errorf("a later turn changed a started run: %+v", got)
	}
	epic.Turns[0].Step = "gone"
	if got := settle(epic, ""); got.Unplanned == "" {
		t.Errorf("the assignment stood in for an unreadable planner return: %+v", got)
	}
	if got := settle(store.ChangeRow{Tasks: []store.ChangeTask{{Seq: 1, Turn: 1}}}, ""); got.Unplanned == "" {
		t.Errorf("an ordinary Change with no planner turn is trusted: %+v", got)
	}
}

// The accepted commission has its own work and candidate checkpoints. It never
// drives the planner, even as a side effect of scheduling the Engineer.
func TestDirectAssignmentStartsWithoutAPlanner(t *testing.T) {
	t.Parallel()
	flow := workflow.Workflow{Nodes: []workflow.Node{{ID: "plan", Kind: kindPlan, Body: []workflow.Node{
		{ID: "build", Kind: kindBuild}, {ID: "integrate", Kind: kindIntegrate},
	}}}}
	reg := integrateKinds(kinds.Integrate{})
	rows := kinds.Rows{
		Epic: store.ChangeRow{ID: runEpic, Base: "main", Tasks: []store.ChangeTask{{Seq: 1, Status: taskOpen}}},
	}
	acts := Decide(flow, rows, reg)
	if len(acts) != 1 || acts[0].Kind != ActStart || acts[0].Trigger != nil || acts[0].Runs[0].Kind != "engineer" ||
		acts[0].Runs[0].Mark != 0 {
		t.Fatalf("first plan = %+v", acts)
	}
	plan := acts[0].Runs[0]
	plan.State = store.NodeRunning
	rows.Runs = []store.NodeRun{plan}
	for _, hold := range []func(*kinds.Rows){
		func(r *kinds.Rows) { r.Pending = 1 },
		func(r *kinds.Rows) { r.Actions = 1 },
		func(r *kinds.Rows) { r.Epic.Turns = []store.EpicTurn{{Seq: 1, State: turnRunning}} },
		func(r *kinds.Rows) { r.Epic.OpenQuestions = 1 },
	} {
		blocked := rows
		hold(&blocked)
		for _, action := range Decide(flow, blocked, reg) {
			if action.Kind == ActStart || action.NodeKind == store.EngineerRun {
				t.Errorf("T1 raced a pending decision: %+v", action)
			}
		}
	}
	acts = Decide(flow, rows, reg)
	if len(acts) != 1 || acts[0].Kind != ActRun || acts[0].NodeKind != store.EngineerRun ||
		acts[0].Task != 1 || acts[0].Path != plan.Path {
		t.Fatalf("engineer dispatch = %+v", acts)
	}
	if turn, work := buildRuns(acts); turn || len(work) != 1 || work[0] != 1 {
		t.Fatalf("commission did not reach execution: turn=%v, work=%v", turn, work)
	}
	for _, amendment := range []string{store.AmendmentChecking, store.AmendmentCapturing} {
		waiting := rows
		waiting.Epic.Amendments = []store.EvidenceAmendment{{State: amendment}}
		if actions := Decide(flow, waiting, reg); len(actions) != 0 {
			t.Errorf("dispatched while evidence was %s: %+v", amendment, actions)
		}
	}
	rows.Epic.Tasks[0].Status = taskDone
	acts = Decide(flow, rows, reg)
	if len(acts) != 1 || acts[0].Kind != ActStart || acts[0].Runs[0].Path != "plan/candidate/integrate" {
		t.Fatalf("checking submitted candidate = %+v", acts)
	}
	rows.Epic.Tasks[0].Status, rows.Epic.Tasks[0].Batch = taskDone, "plan/candidate/integrate"
	rows.Runs = append(rows.Runs, store.NodeRun{
		Path:     "plan/candidate/integrate",
		Kind:     kindIntegrate,
		State:    store.NodeEnded,
		Outcome:  outcomePassed,
		Revision: "c1",
		Result:   `{"base":"main","candidate":"c1","composed":[{"task":1,"commit":"c1"}],"leftOut":[]}`,
	})
	acts = Decide(flow, rows, reg)
	if len(acts) != 1 || acts[0].Kind != ActEnd || !acts[0].Built {
		t.Errorf("landed assignment = %+v, want the plan ended built", acts)
	}
	// A later plan leaves the landed assignment to the plan that built it.
	rows.Runs[0].State = store.NodeEnded
	if mark := kinds.PlanMark(rows); mark != 0 {
		t.Errorf("later mark = %d", mark)
	}
}

// On restart the release must hand control to the correction it recorded.
// An approval of the refused head cannot start publication.
func TestEngineerReturnResumesAtWork(t *testing.T) {
	t.Parallel()
	work := kindNode("work", kindPlan, kindNode("build", kindBuild), kindNode("check", kindIntegrate))
	release := kindNode("release", kindRelease)
	flow := workflow.Workflow{Nodes: []workflow.Node{work, release}}
	reg := integrateKinds(kinds.Integrate{})
	reg[kindRelease] = kinds.Release{}
	rows := kinds.Rows{Epic: store.ChangeRow{ID: runEpic, Phase: ledgerPhase, Base: "base", StoredBase: "candidate",
		Tasks: []store.ChangeTask{{Seq: 1, Status: taskOpen}}}, Runs: []store.NodeRun{
		{Path: "work", Kind: "engineer", State: store.NodeEnded},
		{Path: "release", Kind: kindRelease, State: store.NodeRunning, Attempt: 1},
		{Path: "release/A1/work", Kind: "engineer", State: store.NodeRunning},
	}}
	acts := Decide(flow, rows, reg)
	if len(acts) != 1 || acts[0].Kind != ActRun || acts[0].Path != "release/A1/work" ||
		acts[0].NodeKind != store.EngineerRun {
		t.Fatalf("did not resume correction: %+v", acts)
	}
	rows.Runs[2].State = store.NodeEnded
	rows.Epic.Tasks[0].Status = taskDone
	acts = Decide(flow, rows, reg)
	if len(acts) != 1 || acts[0].Work != kinds.ActResume {
		t.Fatalf("finished correction: %+v", acts)
	}
}

func TestEngineerResubmissionAfterFailedIntegration(t *testing.T) {
	t.Parallel()
	flow := workflow.Workflow{
		Nodes: []workflow.Node{
			kindNode("plan", kindPlan, kindNode("build", kindBuild), kindNode("check", kindIntegrate)),
		},
	}
	rows := kinds.Rows{
		Epic: store.ChangeRow{
			ID:    runEpic,
			Base:  "base",
			Tasks: []store.ChangeTask{{Seq: 1, Status: taskDone, Generation: 1}},
		},
		Runs: []store.NodeRun{
			{Path: "plan", Kind: store.EngineerRun, State: store.NodeRunning},
			{
				Path:     "plan/candidate/check",
				Kind:     kindIntegrate,
				State:    store.NodeEnded,
				Outcome:  "failed",
				Revision: "rejected",
			},
		},
	}
	acts := Decide(flow, rows, integrateKinds(kinds.Integrate{}))
	if len(acts) != 1 || acts[0].Kind != ActStart || acts[0].Runs[0].Kind != kindIntegrate ||
		acts[0].Runs[0].Path == rows.Runs[1].Path {
		t.Fatalf("reused an ended integration: %+v", acts)
	}
}

// A planner can reopen the accepted commission while publication is
// stopped. Resuming that decision must not schedule a child for T1.
func TestReplanResumesReopenedEngineer(t *testing.T) {
	t.Parallel()
	work := kindNode("work", kindPlan, kindNode("build", kindBuild), kindNode("check", kindIntegrate))
	release := kindNode("release", kindRelease)
	flow := workflow.Workflow{Nodes: []workflow.Node{work, release}}
	rows := kinds.Rows{Epic: store.ChangeRow{ID: runEpic, Base: "base",
		Tasks: []store.ChangeTask{{Seq: 1, Status: taskOpen}}}}
	if mark := kinds.PlanMark(rows); mark != 0 {
		t.Errorf("commission created a synthetic turn boundary %d", mark)
	}
	rows.Epic.Tasks[0].Generation = 1
	rows.Epic.StoredBase = "refused"
	rows.Epic.Phase = "stopped"
	run := store.NodeRun{Path: "release", Kind: kindRelease, State: store.NodeRunning, Attempt: 1}
	rows.Runs = []store.NodeRun{{Path: "work", Kind: store.EngineerRun, State: store.NodeEnded}, run}
	act := (pass{rows: rows, flow: flow}).replan(release, run, kinds.Action{Kind: kinds.ActReplan})
	if len(act.Runs) != 1 || act.Runs[0].Kind != store.EngineerRun || act.Trigger == nil {
		t.Fatalf("replan lost the commission or the release trigger: %+v", act)
	}
	rows.Epic.Phase = ledgerPhase
	act.Runs[0].State = store.NodeRunning
	rows.Runs = append(rows.Runs, act.Runs...)
	reg := integrateKinds(kinds.Integrate{})
	reg[kindRelease] = kinds.Release{}
	rows.Pending = 1
	if got := Decide(flow, rows, reg); len(got) != 1 || got[0].NodeKind != kindPlan {
		t.Fatalf("pending judgment: %+v", got)
	}
	rows.Pending = 0
	if got := Decide(flow, rows, reg); len(got) != 1 || got[0].Kind != ActRun || got[0].NodeKind != store.EngineerRun {
		t.Fatalf("after judgment: %+v", got)
	}
}
