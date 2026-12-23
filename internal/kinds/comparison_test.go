package kinds

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// supportItem returns a test item with its own command, so no Requirement of reproEpic names the same test.
func supportItem(name string) evidence.Item {
	item := reproItem(name)
	item.Capture = []string{"make", name}
	item.Tests = []string{name + "_test.go"}
	return item
}

// assignedEpic is a Director's direct assignment of R1. Its task T1 repeats R1 as its primary evidence, then holds a
// supporting test, a repeat of R1's test, a measurement and a repeat of the supporting test.
func assignedEpic() store.ChangeRow {
	epic := reproEpic()
	epic.ID = "epic-1"
	epic.Requirements = epic.Requirements[:1]
	epic.Turns = nil
	task := batchTask(1, []string{"R1"}, nil)
	task.Turn = 0
	task.Evidence = epic.Requirements[0].Item
	repeated := reproItem("the same run, another conclusion")
	measured := evidenceItem("it is quick")
	measured.Capture = []string{"make", "bench"}
	task.AdditionalEvidence = []evidence.Item{supportItem("support"), repeated, measured, supportItem("support")}
	epic.Tasks = []store.ChangeTask{task}
	return epic
}

// assignedChoice is the selection a direct assignment settles to: every gate runs and no reproduction is skipped.
func assignedChoice() string {
	return verifiedOne(SettleAssignment(plannedGates(), VerifyScope{}))
}

// supportRan is the completed reproduction of T1's supporting test for the run at path.
func supportRan(path string) store.NodeCheck {
	check := reproRan("repro T1 evidence 1", "overlay-T1", 1)
	check.Epic, check.Path, check.Argv = "epic-1", path, []string{"make", "support"}
	return check
}

// primaryRan is the completed reproduction of R1 for the run at path.
func primaryRan(path string) store.NodeCheck {
	check := reproRan("repro R1", "overlay-R1", 1)
	check.Epic, check.Path = "epic-1", path
	return check
}

// stagedAt pins policy on epic with a declaration of one obligation that covers its phase.
func stagedAt(t *testing.T, epic store.ChangeRow, policy string) store.ChangeRow {
	t.Helper()
	epic.Repository, epic.Host = "repo", "host"
	pin, err := proof.Resolve(t.Context(), declarationBlob{}, proof.ResolveRequest{
		Repository: epic.Repository, Host: epic.Host, Base: epic.Base, Authority: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	stages, err := proof.PinStages(pin, "object", []byte(policy))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = stages.Policy(pin); err != nil {
		t.Fatalf("the fixture's policy does not hold: %v", err)
	}
	epic.ProofPin, epic.ProofStages = pin, stages
	return epic
}

type declarationBlob struct{}

func (declarationBlob) ReadProofBlob(_ context.Context, _, _, _, _ string) (string, []byte, bool, error) {
	return "object", []byte(`version = 1
[[recipes]]
id = "suite"
argv = ["make", "test"]
members = [{id = "all", selector = "all"}]
[[obligations]]
id = "suite"
recipe = "suite"
scope = {required = true, phases = ["claim"]}
witnesses = [{id = "all", member = "all", assertion = "passes"}]
`), true, nil
}

// boundStage is a stage policy that binds one stage.
func boundStage(stage string) string {
	return "version = 1\n[[bindings]]\nstage = \"" + stage + "\"\nscope = {required = true, phases = [\"claim\"]}\n"
}

func TestComparisonTasksAreDeliveredDirectAssignments(t *testing.T) {
	t.Parallel()
	upgraded := func(stage string) func(*store.ChangeRow) {
		return func(e *store.ChangeRow) {
			staged := stagedAt(t, *e, boundStage(stage))
			staged.WriterUpgrade = &store.WriterUpgrade{Policy: *staged.ProofStages}
			staged.ProofStages = nil
			*e = staged
		}
	}
	for name, tc := range map[string]struct {
		edit func(*store.ChangeRow)
		want bool
	}{
		"assigned":  {func(*store.ChangeRow) {}, true},
		"recovered": {func(e *store.ChangeRow) { e.Turns = []store.EpicTurn{plannedTurn()} }, true},
		"planned": {func(e *store.ChangeRow) {
			e.Turns, e.Tasks[0].Turn = []store.EpicTurn{plannedTurn()}, 1
		}, false},
		"planned with no step": {func(e *store.ChangeRow) {
			e.Turns, e.Tasks[0].Turn = []store.EpicTurn{{Seq: 1, State: turnSucceeded, Outcome: "assigned"}}, 1
		}, false},
		"no turn":            {func(e *store.ChangeRow) { e.Tasks[0].Turn = 1 }, false},
		"open task":          {func(e *store.ChangeRow) { e.Tasks[0].Status = "open" }, false},
		"primary only":       {func(e *store.ChangeRow) { e.Tasks[0].AdditionalEvidence = nil }, false},
		"gathered evidence":  {func(e *store.ChangeRow) { e.Tasks[0].AdditionalEvidence[0].Capture = nil }, false},
		"release policy":     {func(e *store.ChangeRow) { *e = stagedAt(t, *e, boundStage("release")) }, true},
		"task baseline":      {func(e *store.ChangeRow) { *e = stagedAt(t, *e, boundStage("task-baseline")) }, false},
		"task witness":       {func(e *store.ChangeRow) { *e = stagedAt(t, *e, boundStage("task-witness")) }, false},
		"task candidate":     {func(e *store.ChangeRow) { *e = stagedAt(t, *e, boundStage("task-candidate")) }, false},
		"writer gate policy": {upgraded("release"), true},
		"writer assessments": {upgraded("task-candidate"), false},
		"unreadable policy": {func(e *store.ChangeRow) {
			*e = stagedAt(t, *e, boundStage("release"))
			e.ProofStages.SHA256 = "changed"
		}, false},
	} {
		epic := assignedEpic()
		tc.edit(&epic)
		got := Comparisons(epic).Tasks
		if tc.want && !reflect.DeepEqual(got, epic.Tasks) || !tc.want && got != nil {
			t.Errorf("%s: ComparisonTasks = %+v, want eligible %t", name, got, tc.want)
		}
	}
}

func TestPlainAssignmentIsTheAcceptedTask(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		seq, turn int64
		want      bool
	}{{1, 0, true}, {1, 1, false}, {2, 1, false}, {2, 0, false}} {
		epic := assignedEpic()
		task := epic.Tasks[0]
		task.Seq, task.Turn, task.AdditionalEvidence = tc.seq, tc.turn, nil
		task.Evidence.Judge = "verifier"
		if got := PlainAssignment(epic.Requirements, task); got != tc.want {
			t.Errorf("T%d of turn %d: plain assignment = %t, want %t", tc.seq, tc.turn, got, tc.want)
		}
	}
}

// Each distinct test runs once in the overlay beside the Requirement's own reproduction, for a batch and a merge alike.
func TestSupplementaryTestsAreReproduced(t *testing.T) {
	t.Parallel()
	integrated := batchNode(testRev, assignedChoice(), true)
	passed := integrated.Run
	passed.State, passed.Outcome = store.NodeEnded, outcomePassed
	merge := takeNode(testRev, withPlanner(takeMerge))
	merge.Run.RefsChecked = true
	for name, tc := range map[string]struct {
		decide func(Node, Rows) Action
		node   Node
		runs   []store.NodeRun
	}{
		"integrate": {Integrate{}.Decide, integrated, nil},
		"take main": {TakeMain{}.Decide, merge, []store.NodeRun{passed}},
	} {
		rows := Rows{Epic: assignedEpic(), Runs: tc.runs, Checks: gatesPassed()}
		support := store.NodeWorkID(tc.node.Run.ID, 1, "repro T1 evidence 1")
		want := Action{
			Kind: ActRepro, IDs: []string{store.NodeWorkID(tc.node.Run.ID, 1, "repro R1"), support},
			Items: []string{"R1", "T1 evidence 1"},
		}
		if act := tc.decide(tc.node, rows); !reflect.DeepEqual(act, want) {
			t.Errorf("%s: Decide = %+v, want %+v", name, act, want)
		}
		rows.Checks = append(gatesPassed(), primaryRan(tc.node.Run.Path), supportRan(tc.node.Run.Path))
		if act := tc.decide(tc.node, rows); act.Kind != ActAdvance ||
			!strings.Contains(act.Output, "reproduction T1 evidence 1 ran") {
			t.Errorf("%s: completed reproductions gave %+v, want an advance that names both", name, act)
		}
		rows.Checks[len(rows.Checks)-1].TimedOut = true
		if act := tc.decide(tc.node, rows); act.Kind != ActEnd || act.Outcome != outcomeFailed ||
			!strings.Contains(act.Output, "T1 evidence 1") {
			t.Errorf("%s: a killed supporting test gave %+v, want a failed end", name, act)
		}
	}
}

// Only work this candidate holds is compared, and a planned skip covers every item that repeats the skipped test.
func TestSupplementaryTestsKeepTheSelection(t *testing.T) {
	t.Parallel()
	epic := assignedEpic()
	epic.Requirements = append(epic.Requirements, store.ChangeRequirement{ID: "R2", Item: supportItem("support")})
	epic.Turns = []store.EpicTurn{plannedTurn()}
	node := batchNode(testRev, verifiedOne(Verification{
		Step: PlannedSource(plannedTurn()), Turn: 1, Deferred: DeferredToRelease,
		Gates:         []GateChoice{{Gate: "just check", Run: true}, {Gate: "just lint", Run: true}},
		Reproductions: []ReproductionChoice{{Requirement: "R2", Reason: "unchanged test"}},
	}), true)
	rows := Rows{Epic: epic, Checks: gatesPassed()}
	if act := (Integrate{}).Decide(node, rows); act.Kind != ActRepro || !slices.Equal(act.Items, []string{"R1"}) {
		t.Errorf("skipped test = %+v, want only R1 reproduced", act)
	}
	node.Run.State, node.Run.Outcome = store.NodeEnded, outcomePassed
	rows.Runs, rows.Epic.StoredBase = []store.NodeRun{node.Run}, testRev
	rows.Checks = append(rows.Checks, primaryRan(node.Run.Path))
	witness, err := OrdinaryWitness(rows)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := witness.ComparisonWitness(epic.Tasks[0], 1); !errors.Is(err, ErrComparisonSkipped) {
		t.Errorf("skipped comparison error = %v, want ErrComparisonSkipped", err)
	}

	later := assignedEpic()
	later.Tasks[0].Batch = ""
	act := (Integrate{}).Decide(batchNode(testRev, assignedChoice(), true), Rows{Epic: later, Checks: gatesPassed()})
	if act.Kind != ActRepro || !slices.Equal(act.Items, []string{"R1"}) {
		t.Errorf("unintegrated task = %+v, want only R1 reproduced", act)
	}
}

func TestComparisonWitness(t *testing.T) {
	t.Parallel()
	witnessRows := func() Rows {
		run := batchNode(testRev, assignedChoice(), true).Run
		run.State, run.Outcome = store.NodeEnded, outcomePassed
		epic := assignedEpic()
		epic.StoredBase = testRev
		return Rows{Epic: epic, Runs: []store.NodeRun{run}, Checks: []store.NodeCheck{
			primaryRan(run.Path), supportRan(run.Path),
		}}
	}
	rows := witnessRows()
	task := rows.Epic.Tasks[0]
	witness, err := OrdinaryWitness(rows)
	if err != nil {
		t.Fatal(err)
	}
	for pos, want := range []store.NodeCheck{rows.Checks[0], rows.Checks[1], rows.Checks[0], {}, rows.Checks[1]} {
		got, err := witness.ComparisonWitness(task, pos)
		if !reflect.DeepEqual(got, want) || (err != nil) != (want.ID == "") {
			t.Errorf("position %d = %+v, %v; want %+v", pos, got, err, want)
		}
	}
	for name, edit := range map[string]func(*Rows, *store.ChangeTask, *int){
		"before the primary": func(_ *Rows, _ *store.ChangeTask, pos *int) { *pos = -1 },
		"past the evidence":  func(_ *Rows, _ *store.ChangeTask, pos *int) { *pos = 5 },
		"unknown task":       func(_ *Rows, task *store.ChangeTask, _ *int) { task.Seq = 2 },
		"earlier generation": func(r *Rows, _ *store.ChangeTask, _ *int) { r.Epic.Tasks[0].Generation++ },
		"replaced item": func(r *Rows, _ *store.ChangeTask, _ *int) {
			r.Epic.Tasks[0].AdditionalEvidence = []evidence.Item{supportItem("other")}
		},
		"ineligible":         func(r *Rows, _ *store.ChangeTask, _ *int) { r.Epic.Tasks[0].Turn = 1 },
		"unintegrated":       func(r *Rows, _ *store.ChangeTask, _ *int) { r.Epic.Tasks[0].Batch = "" },
		"failed integration": func(r *Rows, _ *store.ChangeTask, _ *int) { r.Runs[0].Outcome = outcomeFailed },
		"old candidate":      func(r *Rows, _ *store.ChangeTask, _ *int) { r.Epic.StoredBase = "newer" },
		"another attempt":    func(r *Rows, _ *store.ChangeTask, _ *int) { r.Runs[0].Attempt++ },
		"no check":           func(r *Rows, _ *store.ChangeTask, _ *int) { r.Checks = r.Checks[:1] },
		"running":            func(r *Rows, _ *store.ChangeTask, _ *int) { r.Checks[1].State = store.NodeRunning },
		"another path":       func(r *Rows, _ *store.ChangeTask, _ *int) { r.Checks[1].Path = "other" },
		"another change":     func(r *Rows, _ *store.ChangeTask, _ *int) { r.Checks[1].Epic = "other" },
		"another command":    func(r *Rows, _ *store.ChangeTask, _ *int) { r.Checks[1].Argv = []string{"other"} },
		"no overlay":         func(r *Rows, _ *store.ChangeTask, _ *int) { r.Checks[1].Revision = "" },
	} {
		rows, pos := witnessRows(), 1
		task := assignedEpic().Tasks[0]
		edit(&rows, &task, &pos)
		witness, err := OrdinaryWitness(rows)
		if err != nil {
			continue
		}
		if got, err := witness.ComparisonWitness(task, pos); err == nil || !reflect.DeepEqual(got, store.NodeCheck{}) {
			t.Errorf("%s: ComparisonWitness = %+v, %v; want a refusal", name, got, err)
		}
	}
}

func TestReproductionItem(t *testing.T) {
	t.Parallel()
	epic := assignedEpic()
	for ref, want := range map[string]evidence.Item{
		"R1": epic.Requirements[0].Item, "T1 evidence 0": epic.Tasks[0].Evidence, "T1 evidence 1": supportItem("support"),
	} {
		if got, err := ReproductionItem(epic, ref); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %+v, %v; want %+v", ref, got, err, want)
		}
	}
	for _, ref := range []string{"R9", "T1 evidence 5", "T2 evidence 1", ""} {
		if _, err := ReproductionItem(epic, ref); err == nil {
			t.Errorf("%q names a stored item, want a refusal", ref)
		}
	}
}

func TestMandatoryComparisonSurvivesRequirementSkip(t *testing.T) {
	t.Parallel()
	epic := assignedEpic()
	task := epic.Tasks[0]
	task.AdditionalEvidence = nil
	// An optional skip applies only to the requirement. When a policy
	// delegated the same test to integration its receipt is mandatory.
	plan := ComparisonPlan{Tasks: []store.ChangeTask{task}, Required: true}
	if got := plan.tests(nil, epic.Requirements); len(got) != 1 || got[0].ref != ComparisonRef(task.Seq, 0) {
		t.Fatalf("lost the only comparison: %+v", got)
	}
	selected := []reproduction{{"R1", task.Evidence}}
	if got := plan.tests(selected, epic.Requirements); len(got) != 1 || got[0].ref != "R1" {
		t.Fatalf("did not share the selected test: %+v", got)
	}
	plan.Required = false
	if got := plan.tests(nil, epic.Requirements); len(got) != 0 {
		t.Fatalf("overrode a discretionary skip: %+v", got)
	}
}
