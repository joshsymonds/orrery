package interpret

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// verifyGates are the gates of the verification tests' epic: lint, a command gate with a note, and check, a command
// gate declared always, which the Done gates run in that order.
func verifyGates() []store.EpicGate {
	return []store.EpicGate{
		{
			Name:  "lint",
			Argv:  []string{"./bin/lint"},
			Limit: 60,
			Needs: []store.EpicGateNeed{{Pool: "lint", Count: 2}},
			Note:  "lints every Go package",
		},
		{Name: "check", Argv: []string{"./bin/check", "--all"}, Limit: 1800, Always: true, Note: "the full suite"},
	}
}

// recordedVerification returns the batch verification the result of the run at path records, which must be recorded.
func recordedVerification(t *testing.T, w *integrateWorld, path string) kinds.Verification {
	t.Helper()
	var batch batchResult
	if err := json.Unmarshal([]byte(runAt(t, w.s, path).Result), &batch); err != nil {
		t.Fatalf("decode result of %s: %v", path, err)
	}
	if batch.Verification == nil {
		t.Fatalf("result of %s records no verification: %s", path, runAt(t, w.s, path).Result)
	}
	return *batch.Verification
}

// checkStarted reports whether a check whose id is id was started.
func checkStarted(w *integrateWorld, id string) bool {
	return slices.ContainsFunc(w.fakes.checks.calls, func(check store.NodeCheck) bool { return check.ID == id })
}

func TestVerifyChoiceSkipsAGateAndKeepsTheFloors(t *testing.T) {
	t.Parallel()
	w := newIntegrateWorld(t, gatedBy(verifyGates(), "lint", "check"))
	first := w.commit(w.base, "a.go", "first")
	second := w.commit(w.base, "b.go", "second")
	w.pass()
	completeWithSelection(
		t,
		w.s,
		runPlan("complete"),
		`{"gates":[{"gate":"lint","run":false,"reason":"check runs the same lint on this candidate"},{"gate":"check","run":false,"reason":"only docs changed"}]}`,
	)
	w.pass()
	w.accept(1, w.base, first)
	w.accept(2, w.base, second)
	w.pass()
	chosen := recordedVerification(t, w, integrateBatch)
	if chosen.Step != "planner turn 1 (step planner-step-1)" || chosen.Turn != 1 || !chosen.Skips("lint") ||
		chosen.Skips("check") || len(chosen.Gates) != 2 || chosen.Gates[1].Floor != kinds.FloorAlways {
		t.Fatalf("recorded selection: %+v", chosen)
	}
	if len(w.fakes.steps.calls) != 0 || len(w.fakes.evidence.calls) != 0 {
		t.Fatal("unexpected verification step or capture")
	}
	if checkStarted(w, workID(t, w.s, integrateBatch, "done 1")) {
		t.Errorf("checks = %+v, want no check for the skipped lint", w.fakes.checks.calls)
	}
	nodeEndCheck(t, w.s, workID(t, w.s, integrateBatch, "done 2"), 0, "")
	w.pass()

	ended := runAt(t, w.s, integrateBatch)
	if ended.State != store.NodeEnded || ended.Outcome != "passed" {
		t.Fatalf("batch = %+v, want ended passed", ended)
	}
	for _, want := range []string{
		"verification skipped Done gate lint: check runs the same lint on this candidate",
		"verification ran Done gate check: it is declared always; the step said: only docs changed",
		"no Requirement is proven at integration; the release proves R1 on the integrated candidate",
	} {
		if !strings.Contains(ended.Output, want) {
			t.Errorf("output %q lacks %q", ended.Output, want)
		}
	}
	checks, _, err := w.runner.doneGateChecks(t.Context(), runEpic, ended.Revision)
	if err != nil {
		t.Fatalf("doneGateChecks: %v", err)
	}
	ids := make([]string, 0, len(checks))
	for _, check := range checks {
		ids = append(ids, check.ID)
	}
	if want := []string{workID(t, w.s, integrateBatch, "done 2")}; !slices.Equal(ids, want) {
		t.Errorf("Done gate checks at the candidate = %v, want only check's %v", ids, want)
	}
}

func TestMissingPlannerSelectionFailsBeforeGate(t *testing.T) {
	t.Parallel()
	w := newIntegrateWorld(t)
	first := w.commit(w.base, "a.go", "first")
	second := w.commit(w.base, "b.go", "second")
	w.pass()
	completeWithSelection(t, w.s, runPlan("complete"), "")
	w.pass()
	w.accept(1, w.base, first)
	w.accept(2, w.base, second)
	w.pass()
	run := runAt(t, w.s, integrateBatch)
	if run.Outcome != "failed" || !strings.Contains(run.Output, "no planner turn returned a verification selection") ||
		w.pending() != 1 ||
		len(w.fakes.checks.calls) != 0 ||
		len(w.fakes.steps.calls) != 0 {
		t.Fatalf("unexpected batch with no selection: %+v", run)
	}
}

// TestWithVerificationKeepsTheBatch: recording a batch's verification and then a round's keeps every field the batch
// result held, and composedRound keeps both when it moves the round's task to the composed tasks.
func TestWithVerificationKeepsTheBatch(t *testing.T) {
	t.Parallel()
	result := `{"base":"b","candidate":"c","composed":[{"task":1,"commit":"c1"}],` +
		`"leftOut":[{"task":2,"reason":"conflict","conflicts":["b.go"]}],"migrations":{"dir":"m"}}`
	batch := kinds.Verification{Step: "planner turn 1", Turn: 1, Gates: []kinds.GateChoice{{Gate: "lint", Reason: "x"}}}
	round := kinds.Verification{Step: batch.Step, Turn: 1, Deferred: kinds.DeferredToRelease}
	withBatch, err := withVerification(result, verifyTarget{}, batch)
	if err != nil {
		t.Fatalf("withVerification batch: %v", err)
	}
	withRound, err := withVerification(withBatch, verifyTarget{seq: 2, round: 1}, round)
	if err != nil {
		t.Fatalf("withVerification round: %v", err)
	}
	composed, err := composedRound(withRound, 2, "m1")
	if err != nil {
		t.Fatalf("composedRound: %v", err)
	}
	var got batchResult
	if err = json.Unmarshal([]byte(composed), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Base != "b" || got.Migrations == nil || got.Migrations.Dir != "m" || len(got.Composed) != 2 ||
		len(got.LeftOut) != 0 {
		t.Errorf("result = %+v, want the batch kept with T2 composed", got)
	}
	if got.Verification == nil || got.Verification.Step != batch.Step || got.Verification.Turn != batch.Turn ||
		!got.Verification.Skips("lint") {
		t.Errorf("verification = %+v, want the batch's kept", got.Verification)
	}
	if want := []kinds.RoundVerification{{Task: 2, Round: 1, Verification: round}}; len(got.RoundVerifications) != 1 ||
		got.RoundVerifications[0].Task != want[0].Task || got.RoundVerifications[0].Turn != round.Turn {
		t.Errorf("round verifications = %+v, want %+v", got.RoundVerifications, want)
	}
}
