package kinds

import (
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// plannedSelection is the verification a planner turn returns for integrateEpic: both Done gates run, and R1 is
// reproduced. It names no Requirement to capture: integration captures none.
const plannedSelection = `{"gates":[{"gate":"just check","run":true,"reason":"the change is Go"},` +
	`{"gate":"just lint","run":true,"reason":"the change is Go"}],` +
	`"reproductions":[{"requirement":"R1","run":true,"reason":"show the defect at the base"}]}`

// plannedTurn returns the planner turn plannedSelection is read from.
func plannedTurn() store.EpicTurn {
	return store.EpicTurn{Seq: 1, Step: "turn-step-1", State: turnSucceeded}
}

// plannedScope is integrateEpic's scope for its batch of T1.
func plannedScope() VerifyScope {
	return VerifyScope{
		Tests: []string{"R1"},
	}
}

// plannedGates are integrateEpic's Done gates, neither declared always and both resolving.
func plannedGates() []DoneGate {
	return []DoneGate{{Name: "just check"}, {Name: "just lint"}}
}

// plannedOne returns unverifiedOne with the planner's selection settled on it.
func plannedOne() string {
	verified := SettlePlannedVerification(plannedTurn(), plannedSelection, plannedGates(), plannedScope())
	return withRecorded(unverifiedOne, &verified, nil)
}

// TestSettlePlannedVerificationRecordsTheSelection: the selection is recorded as the planner wrote it, with its turn,
// and its reproduction requested; nothing is ignored, and the record's lines say what was chosen, not what ran.
func TestSettlePlannedVerificationRecordsTheSelection(t *testing.T) {
	t.Parallel()
	settled := SettlePlannedVerification(plannedTurn(), plannedSelection, plannedGates(), plannedScope())
	want := Verification{
		Step: "planner turn 1 (step turn-step-1)", Turn: 1, Deferred: DeferredToRelease,
		Gates: []GateChoice{
			{Gate: "just check", Run: true, Reason: "the change is Go"},
			{Gate: "just lint", Run: true, Reason: "the change is Go"},
		},
		Reproductions: []ReproductionChoice{{Requirement: "R1", Run: true, Reason: "show the defect at the base"}},
	}
	if !reflect.DeepEqual(settled, want) {
		t.Fatalf("settled %+v, want %+v", settled, want)
	}
	lines := []string{
		"verification ran Done gate just check: the change is Go",
		"verification ran Done gate just lint: the change is Go",
		"verification requested reproduction R1: show the defect at the base",
	}
	if got := VerificationLines(settled); !reflect.DeepEqual(got, lines) {
		t.Fatalf("lines %q, want %q", got, lines)
	}
}

// TestSettlePlannedVerificationIgnoresRequirementCaptures: a stored selection that names a Requirement to capture is
// not recorded as a capture no one reads. Each is ignored with why, so the batch cannot close the plan silently.
func TestSettlePlannedVerificationIgnoresRequirementCaptures(t *testing.T) {
	t.Parallel()
	selection := `{"gates":[{"gate":"just check","run":true,"reason":"go"},{"gate":"just lint","run":true,` +
		`"reason":"go"}],"requirements":[{"requirement":"R1","capture":true,"reason":"T1 claims it"}]}`
	settled := SettlePlannedVerification(plannedTurn(), selection, plannedGates(), plannedScope())
	want := []string{
		"Requirement R1: integration captures no Requirement, and the release proves each on the integrated candidate",
	}
	if !reflect.DeepEqual(settled.Ignored, want) {
		t.Errorf("ignored %q, want %q", settled.Ignored, want)
	}
}

// TestSettlePlannedVerificationForARoundReproducesNothing: a task integrator round's scope has no test items, and a
// round reproduces nothing, so the planner's reproductions are neither recorded nor reported as ignored there.
func TestSettlePlannedVerificationForARoundReproducesNothing(t *testing.T) {
	t.Parallel()
	epic := reproEpic()
	epic.Tasks = append(epic.Tasks, batchTask(2, []string{"R2"}, nil))
	scope := VerifyScopeOf(batchNode(testRev, unverifiedOne, false).Run, Rows{Epic: epic}, 2)
	selection := `{"gates":[{"gate":"just check","run":true,"reason":"go"},{"gate":"just lint","run":true,` +
		`"reason":"go"}],"reproductions":[{"requirement":"R1","run":true,"reason":"x"},` +
		`{"requirement":"R3","run":false,"reason":"y"}]}`
	settled := SettlePlannedVerification(plannedTurn(), selection, plannedGates(), scope)
	if len(settled.Reproductions) != 0 || len(settled.Ignored) != 0 || settled.Unplanned != "" {
		t.Fatalf("round settled %+v, want no reproductions and nothing ignored", settled)
	}
	batch := SettlePlannedVerification(
		plannedTurn(), selection, plannedGates(), VerifyScopeOf(batchNode(testRev, unverifiedOne, false).Run,
			Rows{Epic: epic}, 0),
	)
	if len(batch.Reproductions) != 2 || len(batch.Ignored) != 0 {
		t.Fatalf("batch settled %+v, want both reproductions recorded", batch)
	}
}

// TestPlannedTurn: the first planned record of a run names the turn every later record of the run reads; a run with no
// planned record names none.
func TestPlannedTurn(t *testing.T) {
	t.Parallel()
	conflicted := `{"base":"base-1","candidate":"cand-1","composed":[{"task":1,"commit":"c1"}],"leftOut":[]}`
	later := plannedTurn()
	later.Seq = 4
	round := SettlePlannedVerification(plannedTurn(), plannedSelection, plannedGates(), VerifyScope{Round: true})
	batch := SettlePlannedVerification(later, plannedSelection, plannedGates(), plannedScope())
	for _, tc := range []struct {
		name, result string
		want         int64
	}{
		{"nothing recorded", conflicted, 0},
		{"another settled selection", composedOne(), 1},
		{"the batch's record", withRecorded(conflicted, &batch, nil), 4},
		{
			"the first round's record wins over the batch's",
			withRecorded(conflicted, &batch, []RoundVerification{{Task: 2, Round: 1, Verification: round}}),
			1,
		},
		{"a result that does not decode", "{", 0},
	} {
		if got := GoverningVerification(tc.result).Turn; got != tc.want {
			t.Errorf("%s: PlannedTurn = %d, want %d", tc.name, got, tc.want)
		}
	}
}

// TestOrdinaryIntegrateReadsThePlannersSelection: an ordinary batch with no recorded choice asks the executor to
// record the planner's own selection. No verification step starts, so no model is asked.
func TestOrdinaryIntegrateReadsThePlannersSelection(t *testing.T) {
	t.Parallel()
	node := batchNode(testRev, unverifiedOne, false)
	checkDecisions(t, Integrate{}, []decideCase{{
		"unrecorded selection is read from the planner",
		node,
		Rows{Epic: integrateEpic()},
		Action{Kind: ActVerify},
	}})
}

// TestOrdinaryIntegrateRunsEveryChosenDoneGateAndCapturesNothing: the planner's selection runs both Done gates. Once they
// pass, the batch advances without a capture or a judge, as these items name no tests, and its output asserts no
// Requirement.
func TestOrdinaryIntegrateRunsEveryChosenDoneGateAndCapturesNothing(t *testing.T) {
	t.Parallel()
	epic := integrateEpic()
	gatesOnly := `{"gates":[{"gate":"just check","run":true,"reason":"the change is Go"},` +
		`{"gate":"just lint","run":true,"reason":"the change is Go"}]}`
	verified := SettlePlannedVerification(plannedTurn(), gatesOnly, plannedGates(), plannedScope())
	result := withRecorded(unverifiedOne, &verified, nil)
	output := strings.Join([]string{
		"no Requirement is proven at integration; the release proves R1, R2 on the integrated candidate",
		"verification ran Done gate just check: the change is Go",
		"verification ran Done gate just lint: the change is Go",
	}, "\n")
	checkDecisions(t, Integrate{}, []decideCase{
		{
			"first chosen gate starts",
			batchNode(testRev, result, false),
			Rows{Epic: epic},
			Action{Kind: ActStart, IDs: []string{workID("done 1")}, Items: []string{"just check"}},
		},
		{
			"second chosen gate starts",
			batchNode(testRev, result, false),
			Rows{Epic: epic, Checks: []store.NodeCheck{passedCheck("done 1")}},
			Action{Kind: ActStart, IDs: []string{workID("done 2")}, Items: []string{"just lint"}},
		},
		{
			"passed gates check the refs before anything else",
			batchNode(testRev, result, false),
			Rows{Epic: epic, Checks: gatesPassed()},
			Action{Kind: ActRefs},
		},
		{
			"passed gates advance with no capture",
			batchNode(testRev, result, true),
			Rows{Epic: epic, Checks: gatesPassed()},
			Action{Kind: ActAdvance, Output: output},
		},
	})
}

// TestOrdinaryIntegrateFloorsThePlannersSkip: a gate the planner skips with a reason is skipped, one it does not name
// runs, and one declared always runs whatever the planner chose.
func TestOrdinaryIntegrateFloorsThePlannersSkip(t *testing.T) {
	t.Parallel()
	skipLint := `{"gates":[{"gate":"just lint","run":false,"reason":"no lint config changed"}]}`
	settled := SettlePlannedVerification(plannedTurn(), skipLint, plannedGates(), plannedScope())
	want := []GateChoice{
		{Gate: "just check", Run: true, Floor: FloorUnmentioned},
		{Gate: "just lint", Run: false, Reason: "no lint config changed"},
	}
	if !reflect.DeepEqual(settled.Gates, want) || settled.Unplanned != "" {
		t.Fatalf("settled %+v, want gates %+v with no fallback", settled, want)
	}
	always := SettlePlannedVerification(
		plannedTurn(), skipLint, []DoneGate{{Name: "just check"}, {Name: "just lint", Always: true}}, plannedScope(),
	)
	if !always.Gates[1].Run || always.Gates[1].Floor != FloorAlways {
		t.Fatalf("an always gate was skipped: %+v", always.Gates)
	}
	result := withRecorded(unverifiedOne, &settled, nil)
	checkDecisions(t, Integrate{}, []decideCase{{
		"the skipped gate starts no check",
		batchNode(testRev, result, false),
		Rows{Epic: integrateEpic(), Checks: []store.NodeCheck{passedCheck("done 1")}},
		Action{Kind: ActRefs},
	}})
}

// TestOrdinaryIntegrateNeverFallsBack: a missing or unreadable selection is recorded as unplanned, never as the
// fallback, and the batch fails with why, running no gate, so the planner is woken to choose.
func TestOrdinaryIntegrateNeverFallsBack(t *testing.T) {
	t.Parallel()
	for name, selection := range map[string]string{
		"missing":     "",
		"not json":    "check everything",
		"no gates":    `{"reproductions":[]}`,
		"no reason":   `{"gates":[{"gate":"just check","run":true,"reason":""}]}`,
		"no run flag": `{"gates":[{"gate":"just check","reason":"go"}]}`,
	} {
		settled := SettlePlannedVerification(plannedTurn(), selection, plannedGates(), plannedScope())
		if settled.Unplanned == "" || len(settled.Gates) != 0 {
			t.Errorf("%s: settled %+v, want unplanned with no gate and no fallback", name, settled)
		}
	}
	unplanned := Verification{Step: "planner turn 1", Unplanned: "planner turn 1 returned no verification selection"}
	result := withRecorded(unverifiedOne, &unplanned, nil)
	cause := "the planner chose no verification for the candidate: planner turn 1 returned no verification selection"
	checkDecisions(t, Integrate{}, []decideCase{
		{
			"unplanned checks refs",
			batchNode(testRev, result, false),
			Rows{Epic: integrateEpic()},
			Action{Kind: ActRefs},
		},
		{
			"unplanned fails with why and runs no gate",
			batchNode(testRev, result, true),
			Rows{Epic: integrateEpic()},
			Action{
				Kind:    ActEnd,
				Outcome: outcomeFailed,
				Output:  outputOf([]string{cause}, VerificationLines(unplanned)),
			},
		},
	})
}

// TestOrdinaryIntegrateRoundReadsThePlannersSelection: a conflicting task's merged round reads the planner's selection
// too, and checks its merge with the chosen gates and no capture before it composes.
func TestOrdinaryIntegrateRoundReadsThePlannersSelection(t *testing.T) {
	t.Parallel()
	conflicted := `{"base":"base-1","candidate":"cand-1","composed":[{"task":1,"commit":"c1"}],` +
		`"leftOut":[{"task":2,"reason":"T2 conflicts with T1 at a.go","conflicts":["a.go"]}]}`
	epic := integrateEpic()
	epic.Tasks = append(epic.Tasks, batchTask(2, []string{"R2"}, nil))
	merged := store.IntegrateRound{
		Path: batchPath, Attempt: 1, Task: 2, Round: 1, Step: "round-step", Verdict: RoundMerged, Head: "merge-1",
	}
	node := batchNode(testRev, conflicted, false)
	round := roundRun(node.Run, 2, 1)
	settled := SettlePlannedVerification(
		plannedTurn(), plannedSelection, plannedGates(), VerifyScopeOf(node.Run, Rows{Epic: epic}, 2),
	)
	recorded := withRecorded(conflicted, nil, []RoundVerification{{Task: 2, Round: 1, Verification: settled}})
	mergeChecks := func(parts ...string) []store.NodeCheck {
		checks := make([]store.NodeCheck, 0, len(parts))
		for _, part := range parts {
			check := store.NodeCheck{
				ID:       store.NodeWorkID(round.ID, 1, part),
				State:    store.NodeEnded,
				Revision: "merge-1",
			}
			checks = append(checks, check)
		}
		return checks
	}
	checkDecisions(t, Integrate{}, []decideCase{
		{
			"round selection is read from the planner",
			node,
			Rows{Epic: epic, Rounds: []store.IntegrateRound{merged}},
			Action{
				Kind:  ActVerify,
				Items: []string{"2", "1"}, Revision: "merge-1",
			},
		},
		{
			"round with passed gates composes with no capture",
			batchNode(testRev, recorded, false),
			Rows{Epic: epic, Rounds: []store.IntegrateRound{merged}, Checks: mergeChecks("done 1", "done 2")},
			Action{
				Kind: ActTaskIntegrator, Items: []string{TaskCompose, "1", "merge-1"}, Tasks: []int64{2},
			},
		},
	})
}

// TestPlannedSelectionRefusals: the planner's return is refused a selection the integrate run would not settle as
// chosen, so the planner corrects it in its own turn instead of the run failing or ignoring entries later.
func TestPlannedSelectionRefusals(t *testing.T) {
	t.Parallel()
	requirements := []store.ChangeRequirement{
		{ID: "R1", Item: evidence.Item{Kind: evidence.KindTest, Tests: []string{"a_test.go"}, Conclusion: "a"}},
		{ID: "R2", Item: evidenceItem("lint is clean")},
		{ID: "R3"},
		{ID: "R4", Item: evidence.Item{Capture: []string{"curl"}, Conclusion: "up", AfterRelease: true}},
	}
	gates := []string{"just check", "just lint"}
	for _, tc := range []struct {
		name, selection string
		want            []string
	}{
		{"every gate named once", plannedSelection, nil},
		{"unreadable", "check it", []string{
			"the return does not decode: invalid character 'c' looking for beginning of value",
		}},
		{
			"a gate left out, one foreign, one twice",
			`{"gates":[{"gate":"just check","run":true,"reason":"go"},{"gate":"just check","run":false,"reason":"x"},` +
				`{"gate":"just vet","run":true,"reason":"go"}],"requirements":[]}`,
			[]string{
				"gate just check is named twice", "gate just vet is not a Done gate of the epic",
				"Done gate just lint is not named: say whether it runs and why",
			},
		},
		{
			"an empty requirements list is no choice",
			`{"gates":[{"gate":"just check","run":true,"reason":"go"},{"gate":"just lint","run":true,"reason":"go"}],` +
				`"requirements":[]}`,
			nil,
		},
		{
			"no gates",
			`{"reproductions":[]}`,
			[]string{"the return lacks gates"},
		},
		{
			"a capture is refused, and reproductions outside the epic's test items",
			`{"gates":[{"gate":"just check","run":true,"reason":"go"},{"gate":"just lint","run":true,"reason":"go"}],` +
				`"requirements":[{"requirement":"R2","capture":true,"reason":"x"}],` +
				`"reproductions":[{"requirement":"R2","run":true,"reason":"x"},{"requirement":"R1","run":true,"reason":"x"},` +
				`{"requirement":"R1","run":false,"reason":"y"}]}`,
			[]string{
				"requirement R2 cannot be chosen: integration captures no Requirement, and the release proves each on " +
					"the integrated candidate; leave requirements out",
				"reproduction R2 is not a Requirement of the epic that names a test item",
				"reproduction R1 is named twice",
			},
		},
		{
			// OrdinaryWitness has no output to give the reviewer, so the release review could never start.
			"every test item's reproduction skipped",
			`{"gates":[{"gate":"just check","run":true,"reason":"go"},{"gate":"just lint","run":true,"reason":"go"}],` +
				`"reproductions":[{"requirement":"R1","run":false,"reason":"the test predates the change"}]}`,
			[]string{
				"every test item's reproduction is skipped (R1), and the independent reviewer judges a reproduction's " +
					"output, so the release could never be reviewed: run at least one of them",
			},
		},
	} {
		if got := PlannedSelectionRefusals(tc.selection, gates, requirements); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: refusals %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestVerificationNeedsPlannerTurn(t *testing.T) {
	t.Parallel()
	choice := Verification{Step: "standalone step", Deferred: DeferredToRelease, Gates: []GateChoice{
		{Gate: "just check", Reason: "skip"}, {Gate: "just lint", Reason: "skip"},
	}}
	node := batchNode(testRev, verifiedOne(choice), true)
	if act := (Integrate{}).Decide(
		node,
		Rows{Epic: integrateEpic()},
	); act.Kind != ActEnd || act.Outcome != outcomeFailed ||
		!strings.Contains(act.Output, "planner turn") {
		t.Errorf("batch accepted a selection without a planner turn: %+v", act)
	}
	node.Run.Result = withRecorded(unverifiedOne, nil, []RoundVerification{{Task: 2, Round: 1, Verification: choice}})
	if round, _, ok := roundVerification(node.Run, 2, 1); !ok || round.Unplanned == "" {
		t.Errorf("unbound round: %+v", round)
	}
	run, rows := closingRows()
	run.Result = verifiedOne(choice)
	if ClosesPlan(run, rows) {
		t.Error("closed plan on unbound selection")
	}
	review, _ := ordinaryWitnessRows()
	review.Runs[0].Result = verifiedOne(choice)
	if _, err := OrdinaryWitness(review); err == nil || !strings.Contains(err.Error(), "no current integration") {
		t.Errorf("unbound review witness: %v", err)
	}
}
