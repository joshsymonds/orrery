package kinds

import (
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

var _ Kind = TakeMain{}

// takeNode returns the take main run of the test run at attempt 1, at revision with result.
func takeNode(revision, result string) Node {
	return Node{Run: store.NodeRun{
		ID: testRunID, Path: store.TakeMainPath(1), Kind: kindTakeMain, Attempt: 1, Revision: revision, Result: result,
	}}
}

// The Results a take main run records before it has a merge commit: a merge that conflicts at a.go and b.go, that
// merge once its resolver gave no commit, and a stored base that already holds origin's commit.
const (
	takeConflicted = `{"base":"base-1","branch":"main","origin":"origin-1","conflicts":["a.go","b.go"]}`
	takeUnresolved = `{"base":"base-1","branch":"main","origin":"origin-1","conflicts":["a.go","b.go"],` +
		`"error":"the resolver could not finish the merge: both sides rewrite a.go"}`
	takeContained = `{"base":"base-1","branch":"main","origin":"origin-1","contained":true}`
)

// TestTakeMainDecidesARunWithNoMergeCommit: a run with no result is prepared, waits while its epic is paused, and ends
// failed with the phase's refusal once its epic is in release or a final phase. A result with an error ends the run
// failed with the error and the conflicted paths, one already contained ends it passed, and a merge that conflicts
// starts its resolver step, waits for it while it runs, and records it once it has ended.
func TestTakeMainDecidesARunWithNoMergeCommit(t *testing.T) {
	t.Parallel()
	epic := store.ChangeRow{ID: "epic-take", Phase: "building", StoredBase: "base-1"}
	paused, releasing := epic, epic
	paused.Paused = true
	releasing.Phase = store.PhaseReleasing
	step := TakeMainStepID(takeNode("", takeConflicted).Run)
	cases := []struct {
		name   string
		result string
		rows   Rows
		want   Action
	}{
		{"no result", "", Rows{Epic: epic}, Action{Kind: ActPrepare}},
		{"no result, paused", "", Rows{Epic: paused}, Action{Kind: ActNone}},
		{"no result, releasing", "", Rows{Epic: releasing}, Action{
			Kind: ActEnd, Outcome: outcomeFailed, Output: store.TakeMainRefusal("epic-take", store.PhaseReleasing),
		}},
		{
			"unresolved",
			takeUnresolved,
			Rows{Epic: epic},
			Action{
				Kind:    ActEnd,
				Outcome: outcomeFailed,
				Output:  "the resolver could not finish the merge: both sides rewrite a.go; the merge conflicts at a.go, b.go",
			},
		},
		{
			"contained",
			takeContained,
			Rows{Epic: epic},
			Action{
				Kind:    ActEnd,
				Outcome: outcomePassed,
				Output: "origin's main at origin-1 is already in the stored base base-1, so there was nothing to merge and " +
					"nothing moved",
			},
		},
		{"conflicted", takeConflicted, Rows{Epic: epic}, Action{
			Kind: ActResolve, IDs: []string{step}, Items: []string{ResolveStart},
		}},
		{"conflicted, paused", takeConflicted, Rows{Epic: paused}, Action{Kind: ActNone}},
		{"resolver running", takeConflicted, Rows{Epic: epic, Steps: []store.StepRow{{ID: step}}}, Action{
			Kind: ActNone,
		}},
		{"resolver ended", takeConflicted, Rows{Epic: paused, Steps: []store.StepRow{{ID: step, End: "done"}}}, Action{
			Kind: ActResolve, IDs: []string{step}, Items: []string{ResolveRecord},
		}},
	}
	for _, tc := range cases {
		if got := (TakeMain{}).Decide(takeNode("", tc.result), tc.rows); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: Decide = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

// TestTakingMainReadsARunningTakeMainRun: only a running take main run counts, whatever the epic's other runs are.
func TestTakingMainReadsARunningTakeMainRun(t *testing.T) {
	t.Parallel()
	ended := []store.NodeRun{
		{Path: "plan", Kind: "plan", State: store.NodeRunning},
		{Path: store.TakeMainPath(1), Kind: kindTakeMain, State: store.NodeEnded},
	}
	if TakingMain(ended) {
		t.Errorf("TakingMain = true with the take main run ended")
	}
	running := []store.NodeRun{
		ended[0], ended[1], {Path: store.TakeMainPath(2), Kind: kindTakeMain, State: store.NodeRunning},
	}
	if !TakingMain(running) {
		t.Errorf("TakingMain = false with a take main run running")
	}
}

const takeMerge = `{"base":"base-1","branch":"main","origin":"upstream","merge":"rev-1"}`

func TestTakeMainReproductionRecovery(t *testing.T) {
	t.Parallel()
	node := takeNode(testRev, withPlanner(takeMerge))
	node.Run.RefsChecked = true
	epic := reproEpic()
	epic.Requirements = epic.Requirements[:1]
	r1 := reproRan("repro R1", "overlay", 0)
	broken := func(edit func(*store.NodeCheck)) store.NodeCheck {
		check := r1
		edit(&check)
		return check
	}
	for _, tc := range []struct {
		name   string
		checks []store.NodeCheck
		kind   ActionKind
		text   string
	}{
		{"lost check", []store.NodeCheck{lostCheck("repro R1")}, ActRepro, ""},
		{"running retry", []store.NodeCheck{lostCheck("repro R1"), runningCheck("repro R1 rerun")}, ActNone, ""},
		{"lost twice", []store.NodeCheck{lostCheck("repro R1"), lostCheck("repro R1 rerun")}, ActEnd, "lost at a restart"},
		{"retry completed", []store.NodeCheck{lostCheck("repro R1"), reproRan("repro R1 rerun", "retry", 1)}, ActAdvance, "overlay retry"},
		{"environment exit", []store.NodeCheck{environmentCheck("repro R1", noSlot)}, ActEnd, "environment"},
		{"stopped", []store.NodeCheck{broken(func(c *store.NodeCheck) { c.Stopped = "owner ruling" })}, ActEnd, "owner ruling"},
		{"no capture", []store.NodeCheck{broken(func(c *store.NodeCheck) { c.NotRun = "missing command" })}, ActEnd, "missing command"},
		{"timeout", []store.NodeCheck{broken(func(c *store.NodeCheck) { c.TimedOut = true })}, ActEnd, "past its limit"},
		{"different command", []store.NodeCheck{broken(func(c *store.NodeCheck) { c.Argv = []string{"other"} })}, ActEnd, "other"},
		{"zero exit needs review", []store.NodeCheck{r1}, ActAdvance, "independent reviewer"},
	} {
		rows := Rows{Epic: epic, Checks: append(gatesPassed(), tc.checks...)}
		act := (TakeMain{}).Decide(node, rows)
		if act.Kind != tc.kind || !strings.Contains(act.Output, tc.text) ||
			(tc.kind == ActEnd && (act.Outcome != outcomeFailed || !strings.Contains(act.Output, "R1"))) ||
			(tc.kind == ActRepro && !reflect.DeepEqual(act.IDs, []string{workID("repro R1 rerun")})) {
			t.Errorf("%s: %+v", tc.name, act)
		}
	}
}

func TestTakeMainPlannerSelection(t *testing.T) {
	t.Parallel()
	epic := reproEpic()
	node := takeNode(testRev, takeMerge)
	node.Run.RefsChecked = true
	choice := SettlePlannedVerification(plannedTurn(), `{"gates":[
		{"gate":"just check","run":false,"reason":"local edit"},
		{"gate":"just lint","run":true,"reason":"lint"}],
		"reproductions":[{"requirement":"R3","run":false,"reason":"unchanged test"}]}`,
		plannedGates(), VerifyScopeOf(node.Run, Rows{Epic: epic}, 0))
	if choice.Skips("just check") || choice.Gates[0].Floor == "" {
		t.Errorf("take main must record the floor for changes outside task scope: %+v", choice)
	}
	missing := node
	node.Run.Result = withRecorded(node.Run.Result, &choice, nil)
	decide := func(node Node, rows Rows) Action { return (TakeMain{}).Decide(node, rows) }
	rows := Rows{Epic: epic}
	if act := decide(
		missing,
		rows,
	); act.Kind != ActEnd || act.Outcome != outcomeFailed ||
		!strings.Contains(act.Output, "planner") {
		t.Errorf("unplanned merge = %+v", act)
	}
	if act := decide(node, rows); act.Kind != ActStart || !reflect.DeepEqual(act.Items, []string{"just check"}) {
		t.Fatalf("required gate = %+v", act)
	}
	rows.Checks = gatesPassed()
	if act := decide(node, rows); act.Kind != ActRepro || !reflect.DeepEqual(act.Items, []string{"R1"}) {
		t.Errorf("selected tests = %+v", act)
	}
	rows.Epic.Paused = true
	if act := decide(node, rows); act.Kind != ActNone {
		t.Errorf("paused merge = %+v", act)
	}
	rows.Epic.Paused = false
	rows.Checks = append(rows.Checks, reproRan("repro R1", "overlay", 0))
	if act := decide(node, rows); act.Kind != ActAdvance || !strings.Contains(act.Output, "base upstream") ||
		strings.Contains(act.Output, "not yet green") || !strings.Contains(act.Output, "release proves R1, R2, R3") {
		t.Errorf("advance = %+v", act)
	}
	node.Run.State, node.Run.Outcome = store.NodeEnded, outcomePassed
	rows.Runs = []store.NodeRun{node.Run}
	rows.Epic.Base, rows.Epic.StoredBase = "upstream", testRev
	got, err := OrdinaryWitness(rows)
	facts, skips := got.Output, got.Skips
	want := []PlannedSkip{{Kind: SkippedReproduction, Name: "R3", Reason: "unchanged test", By: choice.Step}}
	if err != nil || !strings.Contains(facts, "Reproduction R1") || !reflect.DeepEqual(skips, want) {
		t.Errorf("review = %q, %+v, %v", facts, skips, err)
	}
	rows.Epic.Base = "different-origin"
	if _, err := OrdinaryWitness(rows); err == nil {
		t.Fatal("review credited a reproduction made on a different origin")
	}
	rows.Epic.Base = "upstream"
	rows.Runs[0].Attempt++
	if _, err := OrdinaryWitness(rows); err == nil {
		t.Fatal("another attempt supplied the reproduction")
	}
}

// A stale selection cannot leave the integrated reviewer with only skips,
// even if the plan once included additional test items.
func TestTakeMainRejectsUnreviewableSelection(t *testing.T) {
	t.Parallel()
	epic := reproEpic()
	epic.Requirements = epic.Requirements[:1]
	node := takeNode(testRev, takeMerge)
	node.Run.RefsChecked = true
	for name, choice := range map[string]Verification{
		"no turn":             {Step: "unknown"},
		"no selection":        UnplannedVerification("planner", "missing selection"),
		"unsettled gate skip": {Turn: 1, Gates: []GateChoice{{Gate: "just check", Reason: "unchanged"}}},
		"only test skipped":   {Turn: 1, Reproductions: []ReproductionChoice{{Requirement: "R1", Reason: "already covered"}}},
	} {
		node.Run.Result = withRecorded(takeMerge, &choice, nil)
		act := (TakeMain{}).Decide(node, Rows{Epic: epic, Checks: gatesPassed()})
		if act.Kind != ActEnd || act.Outcome != outcomeFailed || !strings.Contains(act.Output, "planner") {
			t.Errorf("%s: got %+v, want planner recovery", name, act)
		}
	}
}
