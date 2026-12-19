package interpret

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// ordinaryKinds returns the kinds of the private ordinary delivery's integrate cases: its plan kind, the build kind and
// batch as the integrate kind.
func ordinaryKinds(batch kinds.Kind) map[string]kinds.Kind {
	return map[string]kinds.Kind{"plan": kinds.Plan{Ordinary: true}, "build": kinds.Build{}, "integrate": batch}
}

// plannedBatch returns the result of the batch at batchPath that composed T2 into c1 under the planner's selection of
// its one Done gate.
func plannedBatch(t *testing.T) string {
	t.Helper()
	return plannedBatchOn(t, "main")
}

// plannedBatchOn returns plannedBatch's result composed on base.
func plannedBatchOn(t *testing.T, base string) string {
	t.Helper()
	verified := kinds.SettlePlannedVerification(
		store.EpicTurn{Seq: 1, Step: "turn-1", State: "succeeded"},
		`{"gates":[{"gate":"check","run":true,"reason":"Go changed"}]}`,
		[]kinds.DoneGate{{Name: "check"}},
		kinds.VerifyScope{Items: []string{"R1"}, Floor: []string{"R1"}, Fallback: []string{"R1"}},
	)
	raw, err := json.Marshal(batchResult{
		Base: base, Candidate: "c1", Composed: []batchCommit{{Task: 2, Commit: "c1"}},
		LeftOut: []batchLeftOut{}, Verification: &verified,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// fixForward returns closingBatch's rows with T1, which alone claims R1, composed by a batch at plan/S1/integrate that
// failed at c0, and T2's batch composed on c0: a fix-forward. The failed batch keeps T1 claimed.
func fixForward(t *testing.T) (store.NodeRun, kinds.Rows) {
	t.Helper()
	run, rows := closingBatch(t, "complete")
	run.Result = plannedBatchOn(t, "c0")
	rows.Runs[1] = run
	failed := ended(attempted(startOf("plan/S1/integrate", "integrate", "integrate", 0), 1), "failed")
	failed.Revision = "c0"
	failed.Result = `{"base":"main","candidate":"c0","composed":[{"task":1,"commit":"c0"}],"leftOut":[]}`
	first := claimed(1, "plan/S1/integrate")
	first.Requirements = []string{"R1"}
	rows.Epic.Tasks[0].Requirements = nil
	rows.Epic.Tasks = append([]store.ChangeTask{first}, rows.Epic.Tasks...)
	rows.Epic.Turns = []store.EpicTurn{turnAt(1, "work"), turnAt(2, "complete")}
	rows.Runs = append(rows.Runs, failed)
	return run, rows
}

// TestDecideOrdinaryFixForwardClosesAndEndsBuilt: a passed fix-forward lands the failed batch's T1 beneath it, so its
// advance writes no trigger and the plan then ends built, with no needless send_back or park.
func TestDecideOrdinaryFixForwardClosesAndEndsBuilt(t *testing.T) {
	t.Parallel()
	run, rows := fixForward(t)
	plan := Action{Kind: ActRun, Path: "plan", NodeKind: "plan"}
	done := rows
	done.Runs = slices.Clone(rows.Runs)
	done.Runs[1] = ended(run, "passed")
	decideCases(t, []decideCase{
		{
			name: "the fix-forward advances with no trigger",
			flow: planWithChecks(batchNode()),
			rows: rows,
			reg:  ordinaryKinds(scripted{0: {Kind: kinds.ActAdvance, Output: "advanced"}}),
			want: []Action{plan, {
				Kind: ActWork, Work: kinds.ActAdvance, Output: "advanced", Path: batchPath, NodeKind: "integrate",
				Def: batchNode(), Run: run,
			}},
		},
		{
			name: "the plan ends built on the failed batch's work beneath the fix",
			flow: planWithChecks(batchNode()),
			rows: done,
			reg:  ordinaryKinds(kinds.Integrate{Ordinary: true}),
			want: []Action{{Kind: ActEnd, Ends: []store.NodeEnd{{Path: "plan", Outcome: "complete"}}, Built: true}},
		},
	})
}

// turnSteps is a planner turn's step store for plannedSelection: rows by id, a missing id being store.ErrNoStep, and
// err, when set, returned for every read.
type turnSteps struct {
	rows map[string]store.StepRow
	err  error
}

// Step returns the step row of id.
func (s turnSteps) Step(_ context.Context, id string) (store.StepRow, error) {
	if s.err != nil {
		return store.StepRow{}, s.err
	}
	row, ok := s.rows[id]
	if !ok {
		return store.StepRow{}, fmt.Errorf("step %s: %w", id, store.ErrNoStep)
	}
	return row, nil
}

// selectionReturn returns a planner return whose verification is selection.
func selectionReturn(t *testing.T, selection string) store.StepRow {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"outcome": "complete", "verification": selection})
	if err != nil {
		t.Fatal(err)
	}
	return store.StepRow{Result: string(raw)}
}

// TestPlannedVerificationReadsTheGoverningTurn: the verification records the selection of the turn that governs the
// run: the one its first record read, else the latest succeeded turn with a selection. A turn that cannot be read is
// recorded as unplanned with why, never passed over, and a store error is returned for the next pass.
func TestPlannedVerificationReadsTheGoverningTurn(t *testing.T) {
	t.Parallel()
	selection := func(reason string) string {
		return `{"gates":[{"gate":"check","run":true,"reason":"` + reason + `"}],` +
			`"reproductions":[{"requirement":"R1","run":true,"reason":"show it"}]}`
	}
	turn := func(seq int64, state, step string) store.EpicTurn {
		return store.EpicTurn{Seq: seq, State: state, Step: step}
	}
	steps := map[string]store.StepRow{
		"s1": selectionReturn(t, selection("one")), "s2": selectionReturn(t, ""),
		"s3": selectionReturn(t, selection("three")), "bad": {Result: "{"},
	}
	scope := kinds.VerifyScope{Tests: []string{"R1"}, Items: []string{"R1"}}
	pinnedTo := func(seq int64) string {
		round := kinds.SettlePlannedVerification(turn(seq, "succeeded", "s1"), selection("one"),
			[]kinds.DoneGate{{Name: "check"}}, kinds.VerifyScope{Round: true})
		raw, err := json.Marshal(batchResult{
			Base: "main", Candidate: "c1", Composed: []batchCommit{{Task: 2, Commit: "c1"}},
			RoundVerifications: []kinds.RoundVerification{{Task: 3, Round: 1, Verification: round}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	const unrecorded = `{"base":"main","candidate":"c1","composed":[{"task":2,"commit":"c1"}],"leftOut":[]}`
	cases := []struct {
		name, result, step, gateReason, unplanned string
		turns                                     []store.EpicTurn
	}{
		{
			name: "the latest selection governs", result: unrecorded,
			turns:      []store.EpicTurn{turn(1, "succeeded", "s1"), turn(3, "succeeded", "s3")},
			step:       "planner turn 3 (step s3)",
			gateReason: "three",
		},
		{
			name: "a later turn with no selection leaves the earlier standing", result: unrecorded,
			turns:      []store.EpicTurn{turn(1, "succeeded", "s1"), turn(2, "succeeded", "s2")},
			step:       "planner turn 1 (step s1)",
			gateReason: "one",
		},
		{
			name: "running and failed turns are not read", result: unrecorded,
			turns: []store.EpicTurn{
				turn(1, "succeeded", "s1"), turn(4, "running", "s3"), turn(5, "failed", "bad"),
			},
			step:       "planner turn 1 (step s1)",
			gateReason: "one",
		},
		{
			name: "a turn whose step is missing is unplanned", result: unrecorded,
			turns:     []store.EpicTurn{turn(1, "succeeded", "s1"), turn(2, "succeeded", "gone")},
			step:      "planner turn 2 (step gone)",
			unplanned: "the step gone of planner turn 2 is not stored",
		},
		{
			name: "a turn whose return does not decode is unplanned", result: unrecorded,
			turns:     []store.EpicTurn{turn(1, "succeeded", "s1"), turn(2, "succeeded", "bad")},
			step:      "planner turn 2 (step bad)",
			unplanned: "the return of planner turn 2 does not decode: unexpected end of JSON input",
		},
		{
			name: "no turn selected", result: unrecorded,
			turns:     []store.EpicTurn{turn(2, "succeeded", "s2")},
			step:      "planner",
			unplanned: "no planner turn returned a verification selection",
		},
		{
			name: "the run's first record pins its turn", result: pinnedTo(1),
			turns:      []store.EpicTurn{turn(1, "succeeded", "s1"), turn(3, "succeeded", "s3")},
			step:       "planner turn 1 (step s1)",
			gateReason: "one",
		},
		{
			name: "a pinned turn whose step is missing is unplanned", result: pinnedTo(1),
			turns:     []store.EpicTurn{turn(1, "succeeded", "gone"), turn(3, "succeeded", "s3")},
			step:      "planner turn 1 (step gone)",
			unplanned: "the step gone of planner turn 1 is not stored",
		},
		{
			name: "a pinned turn that is not stored is unplanned", result: pinnedTo(7),
			turns:     []store.EpicTurn{turn(3, "succeeded", "s3")},
			step:      "planner turn 7",
			unplanned: "planner turn 7, whose selection this run's earlier record read, is not stored",
		},
		{
			name: "a pinned turn that now returns no selection is unplanned", result: pinnedTo(2),
			turns:     []store.EpicTurn{turn(2, "succeeded", "s2"), turn(3, "succeeded", "s3")},
			step:      "planner turn 2 (step s2)",
			unplanned: "planner turn 2, whose selection this run's earlier record read, now returns none",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			resolved := 0
			gates := func() []kinds.DoneGate {
				resolved++
				return []kinds.DoneGate{{Name: "check"}}
			}
			got, err := plannedVerification(t.Context(), turnSteps{rows: steps}, tc.turns, tc.result, gates, scope)
			if err != nil {
				t.Fatal(err)
			}
			if got.Step != tc.step || got.Unplanned != tc.unplanned || got.Fallback != "" {
				t.Fatalf("verification %+v, want step %q unplanned %q and no fallback", got, tc.step, tc.unplanned)
			}
			if tc.unplanned != "" {
				if resolved != 0 || len(got.Gates) != 0 {
					t.Errorf("an unplanned verification resolved gates %d times and chose %+v", resolved, got.Gates)
				}
				return
			}
			if len(got.Gates) != 1 || got.Gates[0].Reason != tc.gateReason || len(got.Reproductions) != 1 {
				t.Errorf("verification %+v, want the gate chosen for %q and the reproduction", got, tc.gateReason)
			}
		})
	}
	failing := errors.New("the store is down")
	if _, err := plannedVerification(t.Context(), turnSteps{err: failing},
		[]store.EpicTurn{turn(1, "succeeded", "s1")}, unrecorded,
		func() []kinds.DoneGate { return nil }, scope); !errors.Is(err, failing) {
		t.Errorf("a store error returned %v, want it returned for the next pass", err)
	}
}

// TestPlannedVerificationOfARoundRecordsNoReproduction: a round's record reads the same selection and records its gates,
// with no reproduction and nothing ignored, so the round's output reads no false line to the next round.
func TestPlannedVerificationOfARoundRecordsNoReproduction(t *testing.T) {
	t.Parallel()
	selection := `{"gates":[{"gate":"check","run":true,"reason":"go"}],` +
		`"reproductions":[{"requirement":"R1","run":true,"reason":"show it"}]}`
	steps := turnSteps{rows: map[string]store.StepRow{"s1": selectionReturn(t, selection)}}
	run := batchRun("c1")
	run.Result = `{"base":"main","candidate":"c1","composed":[{"task":2,"commit":"c1"}],"leftOut":[]}`
	epic := store.ChangeRow{
		Requirements: []store.ChangeRequirement{{ID: "R1", Item: evidence.Item{
			Kind: evidence.KindTest, Tests: []string{"a_test.go"}, Capture: []string{"go", "test"}, Conclusion: "ok",
		}}},
	}
	got, err := plannedVerification(t.Context(), steps,
		[]store.EpicTurn{{Seq: 1, State: "succeeded", Step: "s1"}}, run.Result,
		func() []kinds.DoneGate { return []kinds.DoneGate{{Name: "check"}} },
		kinds.VerifyScopeOf(run, kinds.Rows{Epic: epic}, 3))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Reproductions) != 0 || len(got.Ignored) != 0 || len(got.Gates) != 1 || got.Turn != 1 {
		t.Fatalf("round verification %+v, want its gate from turn 1 and no reproduction or ignored entry", got)
	}
	for _, line := range kinds.VerificationLines(got) {
		if strings.Contains(line, "reproduction") {
			t.Errorf("round line %q mentions a reproduction", line)
		}
	}
}

// closingBatch returns the rows of an epic whose planner turn 1 returned complete with T2 claiming R1, whose batch at
// batchPath composed T2 and is running before its advance, with outcome as turn 1's outcome.
func closingBatch(t *testing.T, outcome string) (store.NodeRun, kinds.Rows) {
	t.Helper()
	task := claimed(2, batchPath)
	task.Requirements = []string{"R1"}
	run := batchRun("c1")
	run.Result = plannedBatch(t)
	rows := rowsOf([]store.EpicTurn{turnAt(1, outcome)}, []store.ChangeTask{task}, runningPlan(0), run)
	rows.Epic.Requirements = []store.ChangeRequirement{itemRequirement("R1")}
	return run, rows
}

// TestDecideOrdinaryBatchClosesThePlanWithoutAPlannerTurn: the passed batch of a plan its planner declared complete
// advances with no trigger, so no planner turn is asked for; the legacy plan, and an ordinary plan whose planner
// declared more work, still wake the planner.
func TestDecideOrdinaryBatchClosesThePlanWithoutAPlannerTurn(t *testing.T) {
	t.Parallel()
	batch := batchNode()
	plan := Action{Kind: ActRun, Path: "plan", NodeKind: "plan"}
	advance := scripted{0: {Kind: kinds.ActAdvance, Output: "advanced"}}
	work := func(run store.NodeRun, trigger *store.NodeTrigger) Action {
		return Action{
			Kind: ActWork, Work: kinds.ActAdvance, Output: "advanced", Path: batchPath, NodeKind: "integrate",
			Def: batch, Run: run, Trigger: trigger,
		}
	}
	complete, completeRows := closingBatch(t, "complete")
	working, workingRows := closingBatch(t, "work")
	decideCases(t, []decideCase{
		{
			name: "ordinary plan declared complete closes on its batch",
			flow: planWithChecks(batch),
			rows: completeRows,
			reg:  ordinaryKinds(advance),
			want: []Action{plan, work(complete, nil)},
		},
		{
			name: "legacy plan declared complete still wakes the planner",
			flow: planWithChecks(batch),
			rows: completeRows,
			reg:  integrateKinds(advance),
			want: []Action{plan, work(complete, batchTrigger("passed", "advanced"))},
		},
		{
			name: "ordinary plan that declared more work wakes the planner",
			flow: planWithChecks(batch),
			rows: workingRows,
			reg:  ordinaryKinds(advance),
			want: []Action{plan, work(working, batchTrigger("passed", "advanced"))},
		},
	})
}

// TestDecideOrdinaryPlanEndsBuiltOnIntegratedWork: an ordinary plan ends built on its integrated, claimed work with no
// capture and no recapture, and parks with the planner woken when a Requirement has no integrated claim.
func TestDecideOrdinaryPlanEndsBuiltOnIntegratedWork(t *testing.T) {
	t.Parallel()
	run, rows := closingBatch(t, "complete")
	rows.Runs[1] = ended(run, "passed")
	unclaimed := rows
	unclaimed.Epic.Requirements = append(
		[]store.ChangeRequirement{}, itemRequirement("R1"), itemRequirement("R2"),
	)
	reason := "epic not built: R2 is claimed by no task a passed batch integrated"
	trigger := &store.NodeTrigger{
		ID: "workflow:" + store.NodeRunID(decideEpic, "plan", 0, "unbuilt after turn 1"), Cause: reason,
	}
	decideCases(t, []decideCase{
		{
			name: "integrated claims end the plan built with no capture",
			flow: planWithChecks(batchNode()),
			rows: rows,
			reg:  ordinaryKinds(kinds.Integrate{Ordinary: true}),
			want: []Action{{Kind: ActEnd, Ends: []store.NodeEnd{{Path: "plan", Outcome: "complete"}}, Built: true}},
		},
		{
			name: "an unclaimed Requirement parks the epic with no recapture",
			flow: planWithChecks(batchNode()),
			rows: unclaimed,
			reg:  ordinaryKinds(kinds.Integrate{Ordinary: true}),
			want: []Action{{Kind: ActParkEpic, Reason: reason, Trigger: trigger}},
		},
	})
}
