package enginehost

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/store"
)

// errorTurnDetail is the detail of the turn check the fake claude's APIERROR turn fails with: its terminal reason, then
// its result text.
const errorTurnDetail = "api_error: API Error: APIERROR fake overloaded"

// startErrorTurnStep starts a read-only step in rig whose first prompt is prompt, and returns its id.
func startErrorTurnStep(t *testing.T, rig stepsRig, prompt string) string {
	t.Helper()
	repo := stepGitTestRepo(t)
	revision := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	start := stepStartReadOnly(repo, revision)
	start.Prompt = prompt
	id, err := rig.steps.Start(t.Context(), start)
	if err != nil {
		t.Fatalf("Start of a %s step: %v", prompt, err)
	}
	return id
}

// awaitStepEnded waits until the step id has an end, and returns its row.
func awaitStepEnded(t *testing.T, rig stepsRig, id string) store.StepRow {
	t.Helper()
	waitUntil(t, engineOf(rig.manager, rig.steps), "step ended", func() bool {
		return stepRowOf(t, rig.steps, id).End != ""
	})
	return stepRowOf(t, rig.steps, id)
}

// TestErrorTurnCheckFailsTurnWithItsReasonAndResult covers R2: a turn that ended in error with no structured return fails
// the turn check, whose detail is its terminal reason and result text, and the round's schema check is not written for it.
func TestErrorTurnCheckFailsTurnWithItsReasonAndResult(t *testing.T) {
	t.Parallel()
	rig := newStepsRig(t, nil)
	row := awaitStepEnded(t, rig, startErrorTurnStep(t, rig, "APIERROR"))

	round := stepLoopRoundChecks(row.Checks, 1)
	if len(round) != 1 || round[0].Name != stepLoopTurnName || round[0].OK || round[0].Detail != errorTurnDetail {
		t.Fatalf("round 1 checks = %+v, want one failing %s check with detail %q", round, stepLoopTurnName,
			errorTurnDetail)
	}
	for _, check := range row.Checks {
		if check.Name == stepLoopSchemaName || strings.Contains(check.Detail, "missing return value") {
			t.Fatalf("checks = %+v, want no schema check that says missing return value", row.Checks)
		}
	}
}

// TestErrorTurnCheckRepeatEndsChecksFailedNamingTurn covers R2: the round the turn check fails is sent back once, and the
// return that repeats it, with the same terminal reason, ends the step checks_failed, with a reason that names the turn
// check.
func TestErrorTurnCheckRepeatEndsChecksFailedNamingTurn(t *testing.T) {
	t.Parallel()
	rig := newStepsRig(t, nil)
	row := awaitStepEnded(t, rig, startErrorTurnStep(t, rig, "APIERROR"))

	if row.End != stepLoopEndChecksFailed {
		t.Fatalf("end = %q reason %q, want %s", row.End, row.Reason, stepLoopEndChecksFailed)
	}
	const reason = "round 2 repeated round 1: the same checks failed with the same lines; turn: " + errorTurnDetail
	if row.Reason != reason {
		t.Fatalf("reason = %q, want %q", row.Reason, reason)
	}
	if len(row.Checks) != 2 || len(stepLoopRoundChecks(row.Checks, 1)) != 1 ||
		len(stepLoopRoundChecks(row.Checks, 2)) != 1 {
		t.Fatalf("checks = %+v, want one turn check in each of the two rounds, the first sent back", row.Checks)
	}
}

// TestErrorTurnCheckJudgesErrorTurnWithAValidReturn covers R2: a turn that ended in error but carries a valid return is
// judged on that return, so the step ends done with its schema check passing and no turn check.
func TestErrorTurnCheckJudgesErrorTurnWithAValidReturn(t *testing.T) {
	t.Parallel()
	rig := newStepsRig(t, nil)
	row := awaitStepEnded(t, rig, startErrorTurnStep(t, rig, "ERRORRETURN"))

	if row.End != stepLoopEndDone {
		t.Fatalf("end = %q reason %q, want %s", row.End, row.Reason, stepLoopEndDone)
	}
	for _, check := range row.Checks {
		if check.Name == stepLoopTurnName {
			t.Fatalf("checks = %+v, want no turn check for a turn that carries a return", row.Checks)
		}
	}
	if round := stepLoopRoundChecks(row.Checks, 1); len(round) != 1 || round[0].Name != stepLoopSchemaName || !round[0].OK {
		t.Fatalf("round 1 checks = %+v, want one passing schema check", round)
	}
}

// TestErrorTurnCheckJudgesErrorTurnOnItsReturnWhenItFails covers R2 for an error turn whose return is present and fails
// the schema: the round is judged on that return, so the schema check fails and no turn check is written.
func TestErrorTurnCheckJudgesErrorTurnOnItsReturnWhenItFails(t *testing.T) {
	t.Parallel()
	f := newStepLoopFixture(t, nil)
	f.start(t)

	f.run.Return(session.TurnEnded{
		IsError: true, TerminalReason: "max_turns", Result: "fake",
		StructuredOutput: json.RawMessage(`{"status":1}`),
	})
	f.loopSettled(t)

	round := stepLoopRoundChecks(f.row(t).Checks, 1)
	if len(round) != 1 || round[0].Name != stepLoopSchemaName || round[0].OK {
		t.Fatalf("round 1 checks = %+v, want one failing schema check", round)
	}
	continued := f.sessions.continuedTexts()
	if len(continued) != 1 || !strings.Contains(continued[0], stepLoopSchemaName) ||
		strings.Contains(continued[0], stepLoopTurnName+": ") {
		t.Fatalf("Continue texts = %q, want one send-back that names the schema check only", continued)
	}
}

// TestErrorTurnCheckHeldErrorTurnIsNotChecked covers R2 for a held step: its error turn end is no round, so it stores no
// check, spends no round and sends nothing, and the step stays open and held.
func TestErrorTurnCheckHeldErrorTurnIsNotChecked(t *testing.T) {
	t.Parallel()
	f := newStepLoopFixture(t, nil)
	f.run.held.Store(true)
	f.start(t)

	f.run.Return(session.TurnEnded{IsError: true, TerminalReason: "api_error", Result: "API Error: fake overloaded"})
	f.loopSettled(t)

	row := f.row(t)
	if len(row.Checks) != 0 || row.LoopRound != 0 || row.End != "" {
		t.Fatalf("checks %+v, round %d, end %q, want no check, round 0 and the step open", row.Checks, row.LoopRound,
			row.End)
	}
	if got := f.sessions.continuedTexts(); len(got) != 0 {
		t.Fatalf("Continue texts = %q, want none for a held step", got)
	}
	if !f.run.held.Load() {
		t.Fatal("the step is no longer held after its error turn, want it held still")
	}
}

// TestErrorTurnCheckNudgedErrorTurnContinuesWithTheNudge covers R2 for a watchdog nudge: an error turn that answers the
// nudge's interrupt continues the step with the nudge's text, as it does today, and stores no check.
func TestErrorTurnCheckNudgedErrorTurnContinuesWithTheNudge(t *testing.T) {
	t.Parallel()
	f := newStepLoopFixture(t, nil)
	const nudge = "The watchdog interrupted your turn. Continue the step where it stopped."
	f.run.nudge = nudge
	f.start(t)

	f.run.Return(session.TurnEnded{IsError: true, TerminalReason: "api_error", Result: "API Error: fake overloaded"})
	f.loopSettled(t)

	if got := f.sessions.continuedTexts(); len(got) != 1 || got[0] != nudge {
		t.Fatalf("Continue texts = %q, want the nudge once", got)
	}
	row := f.row(t)
	if len(row.Checks) != 0 || row.LoopRound != 0 || row.End != "" {
		t.Fatalf("checks %+v, round %d, end %q, want no check, round 0 and the step open", row.Checks, row.LoopRound,
			row.End)
	}
}

// TestErrorTurnCheckRestoredErrorTurnFailsTurnCheck covers R2 for a re-adopted step: the turn end the store holds for an
// error turn with no return, read back as the re-adoption reads it, fails the turn check with its terminal reason and
// result text, as the same turn end would when a live run takes it.
func TestErrorTurnCheckRestoredErrorTurnFailsTurnCheck(t *testing.T) {
	t.Parallel()
	f := newStepLoopFixture(t, nil)
	row := f.commit(t, store.EngineTurnEnded{
		ID: stepLoopID, Subtype: "error_during_execution", IsError: true,
		TerminalReason: "api_error", Result: "API Error: fake overloaded",
	})
	turn, found, err := f.store.StepTurn(t.Context(), stepLoopID)
	if err != nil || !found {
		t.Fatalf("StepTurn = %+v, %t, %v, want the stored turn end", turn, found, err)
	}
	f.resumeFrom(stepRestore{Row: row, Turn: turn, Found: found})
	f.start(t)
	f.loopSettled(t)

	const detail = "api_error: API Error: fake overloaded"
	round := stepLoopRoundChecks(f.row(t).Checks, 1)
	if len(round) != 1 || round[0].Name != stepLoopTurnName || round[0].OK || round[0].Detail != detail {
		t.Fatalf("round 1 checks = %+v, want one failing %s check with detail %q", round, stepLoopTurnName, detail)
	}
	if continued := f.sessions.continuedTexts(); len(continued) != 1 || !strings.Contains(continued[0], detail) {
		t.Fatalf("Continue texts = %q, want one send-back that names the turn check", continued)
	}
}
