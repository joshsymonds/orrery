package kinds

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// reproRan returns the reproduction of the work part of the test run that ran the capture of reproItem at overlay and
// exited exit: one the independent reviewer can judge.
func reproRan(part, overlay string, exit int) store.NodeCheck {
	return store.NodeCheck{
		ID: workID(part), State: store.NodeEnded, Revision: overlay, Argv: []string{"make", "test"}, Limit: 600,
		Exit: exit,
	}
}

// plannedReproLines returns the lines plannedOne's selection gives a run's output.
func plannedReproLines() []string {
	return []string{
		"verification ran Done gate just check: the change is Go",
		"verification ran Done gate just lint: the change is Go",
		"verification requested reproduction R1: show the defect at the base",
	}
}

// TestOrdinaryReproductionBeforeAdvance: the selected test items are reproduced after the Done gates pass and before
// the batch advances, and the run waits while one runs.
func TestOrdinaryReproductionBeforeAdvance(t *testing.T) {
	t.Parallel()
	rows := Rows{Epic: reproEpic(), Checks: gatesPassed()}
	node := batchNode(testRev, plannedOne(), false)
	action := (Integrate{Ordinary: true}).Decide(node, rows)
	if action.Kind != ActRepro || !slices.Equal(action.Items, []string{"R1", "R3"}) {
		t.Fatalf("lost candidate test reproduction before independent review: %s %v", action.Kind, action.Items)
	}
	checked := batchNode(testRev, plannedOne(), true)
	rows.Checks = append(gatesPassed(), runningCheck("repro R1"), reproRan("repro R3", "overlay-R3", 0))
	if action = (Integrate{Ordinary: true}).Decide(checked, rows); action.Kind != ActNone {
		t.Fatalf("a running reproduction gave %+v, want the run to wait", action)
	}
	rows.Checks = append(gatesPassed(), lostCheck("repro R1"), reproRan("repro R3", "overlay-R3", 0))
	want := Action{Kind: ActRepro, IDs: []string{workID("repro R1 rerun")}, Items: []string{"R1"}}
	if action = (Integrate{Ordinary: true}).Decide(checked, rows); !reflect.DeepEqual(action, want) {
		t.Fatalf("a reproduction lost once gave %+v, want its rerun %+v", action, want)
	}
}

// TestOrdinaryReproductionsThatRanAdvance: once every selected reproduction ran, whatever it exited, the batch advances
// with what ran where, then that no Requirement is proven at integration. An exit is the reviewer's to judge, so a
// failing reproduction adds no cause, and no judge starts.
func TestOrdinaryReproductionsThatRanAdvance(t *testing.T) {
	t.Parallel()
	rows := Rows{Epic: reproEpic(), Checks: append(gatesPassed(),
		reproRan("repro R1", "overlay-R1", 1), lostCheck("repro R3"), reproRan("repro R3 rerun", "overlay-R3", 0))}
	output := strings.Join(append([]string{
		"reproduction R1 ran rev-1's test files on the epic's base base-1 (overlay overlay-R1) and exited 1; " +
			"the independent reviewer judges what it shows",
		"reproduction R3 ran rev-1's test files on the epic's base base-1 (overlay overlay-R3) and exited 0; " +
			"the independent reviewer judges what it shows",
		"no Requirement is proven at integration; the release proves R1, R2, R3 on the integrated candidate",
	}, plannedReproLines()...), "\n")
	checkDecisions(t, Integrate{Ordinary: true}, []decideCase{
		{"refs first", batchNode(testRev, plannedOne(), false), rows, Action{Kind: ActRefs}},
		{"advance", batchNode(testRev, plannedOne(), true), rows, Action{Kind: ActAdvance, Output: output}},
	})
}

// TestOrdinaryReproductionThatDidNotCompleteFailsTheBatch: a selected reproduction that ended without output the
// reviewer can judge fails the batch with its Requirement and why, so the planner chooses the recovery, instead of the
// batch advancing and closing the plan on a reproduction that never ran.
func TestOrdinaryReproductionThatDidNotCompleteFailsTheBatch(t *testing.T) {
	t.Parallel()
	ran := reproRan("repro R3", "overlay-R3", 1)
	failing := func(checks ...store.NodeCheck) Rows {
		return Rows{Epic: reproEpic(), Checks: append(append(gatesPassed(), checks...), ran)}
	}
	r1 := func(change func(*store.NodeCheck)) store.NodeCheck {
		check := reproRan("repro R1", "overlay-R1", 1)
		change(&check)
		return check
	}
	lostRerun := lostCheck("repro R1 rerun")
	cases := []struct {
		name string
		rows Rows
		why  string
	}{
		{
			"lost at a restart twice in a row",
			failing(lostCheck("repro R1"), lostRerun),
			"it was lost at a restart right after the run before it was, so it was not run again",
		},
		{
			"not run",
			failing(r1(func(c *store.NodeCheck) { c.NotRun = "no grant" })),
			"it did not run: no grant",
		},
		{
			"timed out",
			failing(r1(func(c *store.NodeCheck) { c.TimedOut = true })),
			"it ran past its limit and was killed",
		},
		{
			"stopped by a ruling",
			failing(r1(func(c *store.NodeCheck) { c.Stopped = "the owner stopped it" })),
			"a ruling stopped it: the owner stopped it",
		},
		{
			"environment exit",
			failing(r1(func(c *store.NodeCheck) { c.Exit = store.EnvironmentExit })),
			"it exited 75, which reports a failure of its environment, not of the test",
		},
		{
			"no overlay revision",
			failing(r1(func(c *store.NodeCheck) { c.Revision = "" })),
			"it names no overlay revision it ran at",
		},
		{
			"another argv",
			failing(r1(func(c *store.NodeCheck) { c.Argv = []string{"go", "test"} })),
			`it ran ["go" "test"], and the item captures ["make" "test"]`,
		},
		{
			"another limit",
			failing(r1(func(c *store.NodeCheck) { c.Limit = 30 })),
			"it ran with limit 30, and the item's limit is 600",
		},
	}
	for _, tc := range cases {
		cause := "the reproduction of R1 did not complete, so the independent reviewer has no output of it to judge: " +
			tc.why
		checkDecisions(t, Integrate{Ordinary: true}, []decideCase{{
			tc.name,
			batchNode(testRev, plannedOne(), true),
			tc.rows,
			Action{Kind: ActEnd, Outcome: outcomeFailed, Output: outputOf([]string{cause}, plannedReproLines())},
		}})
	}
}

// TestOrdinaryReproductionSkippedIsNotRequired: a test item the planner skipped with a reason starts no reproduction,
// and its absence fails nothing.
func TestOrdinaryReproductionSkippedIsNotRequired(t *testing.T) {
	t.Parallel()
	skipR3 := `{"gates":[{"gate":"just check","run":true,"reason":"the change is Go"},` +
		`{"gate":"just lint","run":true,"reason":"the change is Go"}],` +
		`"reproductions":[{"requirement":"R3","run":false,"reason":"R3's test predates this change"}]}`
	scope := plannedScope()
	scope.Tests = []string{"R1", "R3"}
	verified := SettlePlannedVerification(plannedTurn(), skipR3, plannedGates(), scope)
	result := withRecorded(unverifiedOne, &verified, nil)
	rows := Rows{Epic: reproEpic(), Checks: append(gatesPassed(), reproRan("repro R1", "overlay-R1", 1))}
	act := (Integrate{Ordinary: true}).Decide(batchNode(testRev, result, true), rows)
	if act.Kind != ActAdvance || !strings.Contains(act.Output, "verification skipped reproduction R3") ||
		strings.Contains(act.Output, "reproduction R3 ran") {
		t.Fatalf("Decide = %+v, want an advance that reports R3 skipped and not run", act)
	}
}

// TestReproductionShortfallAgreesWithTheWitness: the batch fails on exactly the reproductions the reviewer's witness
// refuses (completedReproduction), so a batch that advanced always has a witness to give.
func TestReproductionShortfallAgreesWithTheWitness(t *testing.T) {
	t.Parallel()
	test := store.ChangeRequirement{ID: "R1", Item: reproItem("the suite passes")}
	base := reproRan("repro R1", "overlay-R1", 1)
	changes := map[string]func(*store.NodeCheck){
		"complete":          func(*store.NodeCheck) {},
		"exit 0":            func(c *store.NodeCheck) { c.Exit = 0 },
		"running":           func(c *store.NodeCheck) { c.State = store.NodeRunning },
		"no state":          func(c *store.NodeCheck) { c.State = "" },
		"lost":              func(c *store.NodeCheck) { c.NotRun = store.LostAtRestart },
		"not run":           func(c *store.NodeCheck) { c.NotRun = "no grant" },
		"stopped":           func(c *store.NodeCheck) { c.Stopped = "stop" },
		"timed out":         func(c *store.NodeCheck) { c.TimedOut = true },
		"environment":       func(c *store.NodeCheck) { c.Exit = store.EnvironmentExit },
		"environment timed": func(c *store.NodeCheck) { c.Exit, c.TimedOut = store.EnvironmentExit, true },
		"no revision":       func(c *store.NodeCheck) { c.Revision = "" },
		"argv":              func(c *store.NodeCheck) { c.Argv = []string{"make"} },
		"no argv":           func(c *store.NodeCheck) { c.Argv = nil },
		"limit":             func(c *store.NodeCheck) { c.Limit = 1 },
	}
	for name, change := range changes {
		check := base
		change(&check)
		why := reproductionShortfall(check, test)
		if (why == "") != completedReproduction(check, test) {
			t.Errorf("%s: shortfall %q, witness complete %t", name, why, completedReproduction(check, test))
		}
	}
}
