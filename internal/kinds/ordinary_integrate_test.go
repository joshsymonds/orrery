package kinds

import (
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// plannedSelection is the verification a planner turn returns for integrateEpic: both Done gates run, R1 is captured
// and reproduced.
const plannedSelection = `{"gates":[{"gate":"just check","run":true,"reason":"the change is Go"},` +
	`{"gate":"just lint","run":true,"reason":"the change is Go"}],` +
	`"requirements":[{"requirement":"R1","capture":true,"reason":"T1 claims it"}],` +
	`"reproductions":[{"requirement":"R1","run":true,"reason":"show the defect at the base"}]}`

// plannedScope is integrateEpic's scope for its batch of T1.
func plannedScope() VerifyScope {
	return VerifyScope{
		Tests: []string{"R1"}, Items: []string{"R1", "R2"}, Floor: []string{"R1", "R2"}, Fallback: []string{"R1", "R2"},
	}
}

// plannedGates are integrateEpic's Done gates, neither declared always and both resolving.
func plannedGates() []DoneGate {
	return []DoneGate{{Name: "just check"}, {Name: "just lint"}}
}

// plannedOne returns unverifiedOne with the planner's selection settled on it.
func plannedOne() string {
	verified := SettlePlannedVerification("planner turn 1", plannedSelection, plannedGates(), plannedScope())
	return withRecorded(unverifiedOne, &verified, nil)
}

// TestOrdinaryIntegrateReadsThePlannersSelection: an ordinary batch with no recorded choice asks the executor to
// record the planner's own selection. No verification step starts, so no model is asked.
func TestOrdinaryIntegrateReadsThePlannersSelection(t *testing.T) {
	t.Parallel()
	node := batchNode(testRev, unverifiedOne, false)
	checkDecisions(t, Integrate{Ordinary: true}, []decideCase{{
		"unrecorded selection is read from the planner",
		node,
		Rows{Epic: integrateEpic()},
		Action{Kind: ActVerify, IDs: []string{VerifyID(node.Run, 0, 0)}, Items: []string{VerifyPlanned}},
	}})
}

// TestOrdinaryIntegrateRunsEveryChosenDoneGateAndCapturesNothing: the planner's selection runs both Done gates. Once they
// pass, the batch advances without a capture or a judge, as these items name no tests, and its output asserts no Requirement.
func TestOrdinaryIntegrateRunsEveryChosenDoneGateAndCapturesNothing(t *testing.T) {
	t.Parallel()
	epic := integrateEpic()
	result := plannedOne()
	verified, _ := recordedVerifications(result)
	output := outputOf(
		[]string{"no Requirement is proven at integration; the release proves R1, R2 on the integrated candidate"},
		VerificationLines(*verified),
	)
	checkDecisions(t, Integrate{Ordinary: true}, []decideCase{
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
	skipLint := `{"gates":[{"gate":"just lint","run":false,"reason":"no lint config changed"}],"requirements":[]}`
	settled := SettlePlannedVerification("planner turn 1", skipLint, plannedGates(), plannedScope())
	want := []GateChoice{
		{Gate: "just check", Run: true, Floor: FloorUnmentioned},
		{Gate: "just lint", Run: false, Reason: "no lint config changed"},
	}
	if !reflect.DeepEqual(settled.Gates, want) || settled.Unplanned != "" || settled.Fallback != "" {
		t.Fatalf("settled %+v, want gates %+v with no fallback", settled, want)
	}
	always := SettlePlannedVerification(
		"planner turn 1", skipLint, []DoneGate{{Name: "just check"}, {Name: "just lint", Always: true}}, plannedScope(),
	)
	if !always.Gates[1].Run || always.Gates[1].Floor != FloorAlways {
		t.Fatalf("an always gate was skipped: %+v", always.Gates)
	}
	result := withRecorded(unverifiedOne, &settled, nil)
	checkDecisions(t, Integrate{Ordinary: true}, []decideCase{{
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
		"no gates":    `{"requirements":[]}`,
		"no reason":   `{"gates":[{"gate":"just check","run":true,"reason":""}],"requirements":[]}`,
		"no run flag": `{"gates":[{"gate":"just check","reason":"go"}],"requirements":[]}`,
	} {
		settled := SettlePlannedVerification("planner turn 1", selection, plannedGates(), plannedScope())
		if settled.Unplanned == "" || settled.Fallback != "" || len(settled.Gates) != 0 {
			t.Errorf("%s: settled %+v, want unplanned with no gate and no fallback", name, settled)
		}
	}
	unplanned := Verification{Step: "planner turn 1", Unplanned: "planner turn 1 returned no verification selection"}
	result := withRecorded(unverifiedOne, &unplanned, nil)
	cause := "the planner chose no verification for the candidate: planner turn 1 returned no verification selection"
	checkDecisions(t, Integrate{Ordinary: true}, []decideCase{
		{"unplanned checks refs", batchNode(testRev, result, false), Rows{Epic: integrateEpic()}, Action{Kind: ActRefs}},
		{
			"unplanned fails with why and runs no gate",
			batchNode(testRev, result, true),
			Rows{Epic: integrateEpic()},
			Action{Kind: ActEnd, Outcome: outcomeFailed, Output: outputOf([]string{cause}, VerificationLines(unplanned))},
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
	settled := SettlePlannedVerification("planner turn 1", plannedSelection, plannedGates(), plannedScope())
	recorded := withRecorded(conflicted, nil, []RoundVerification{{Task: 2, Round: 1, Verification: settled}})
	mergeChecks := func(parts ...string) []store.NodeCheck {
		var checks []store.NodeCheck
		for _, part := range parts {
			check := store.NodeCheck{ID: store.NodeWorkID(round.ID, 1, part), State: store.NodeEnded, Revision: "merge-1"}
			checks = append(checks, check)
		}
		return checks
	}
	checkDecisions(t, Integrate{Ordinary: true}, []decideCase{
		{
			"round selection is read from the planner",
			node,
			Rows{Epic: epic, Rounds: []store.IntegrateRound{merged}},
			Action{
				Kind: ActVerify, IDs: []string{VerifyID(node.Run, 2, 1)},
				Items: []string{VerifyPlanned, "2", "1"}, Revision: "merge-1",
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
			"requirements and reproductions outside the epic's items",
			`{"gates":[{"gate":"just check","run":true,"reason":"go"},{"gate":"just lint","run":true,"reason":"go"}],` +
				`"requirements":[{"requirement":"R3","capture":true,"reason":"x"},` +
				`{"requirement":"R4","capture":true,"reason":"x"},{"requirement":"R2","capture":true,"reason":"x"},` +
				`{"requirement":"R2","capture":false,"reason":"x"}],` +
				`"reproductions":[{"requirement":"R2","run":true,"reason":"x"},{"requirement":"R1","run":true,"reason":"x"}]}`,
			[]string{
				"requirement R3 is not a Requirement of the epic with an evidence item read before release",
				"requirement R4 is not a Requirement of the epic with an evidence item read before release",
				"requirement R2 is named twice",
				"reproduction R2 is not a Requirement of the epic that names a test item",
			},
		},
	} {
		if got := PlannedSelectionRefusals(tc.selection, gates, requirements); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: refusals %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestPublicIntegrateStillStartsTheVerificationStep: the public integrate kind is unchanged.
func TestPublicIntegrateStillStartsTheVerificationStep(t *testing.T) {
	t.Parallel()
	node := batchNode(testRev, unverifiedOne, false)
	checkDecisions(t, Integrate{}, []decideCase{{
		"public batch starts its verification step",
		node,
		Rows{Epic: integrateEpic()},
		Action{Kind: ActVerify, IDs: []string{VerifyID(node.Run, 0, 0)}, Items: []string{VerifyStart}},
	}})
}
