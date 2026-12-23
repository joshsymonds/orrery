package enginehost

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/store"
)

// resumeFrom makes the fixture's run resume from restore when it runs. The run is rebuilt from its configuration, so what
// is set on it first carries over.
func (f *stepLoopFixture) resumeFrom(restore stepRestore) {
	cfg := f.run.stepRunConfig
	cfg.restore = &restore
	f.run = newStepRun(cfg)
}

// commit stores ops on the fixture's step through its writer and returns the step row they leave.
func (f *stepLoopFixture) commit(t *testing.T, ops ...store.EngineOp) store.StepRow {
	t.Helper()
	if err := f.writer.Commit(t.Context(), stepLoopID, ops...); err != nil {
		t.Fatalf("commit ops of step: %v", err)
	}
	return f.row(t)
}

// resumeDoneOutput is the output of a done return of a writing step that names commit.
func resumeDoneOutput(commit string) string {
	return fmt.Sprintf(`{"status":%q,"commit":%q}`, stepLoopDone, commit)
}

func TestStepLoopResumeReturnedFailureGoesBackOnce(t *testing.T) {
	t.Parallel()
	f := newStepLoopFixture(t, nil)
	row := f.commit(t,
		store.StepReturn{ID: stepLoopID, Result: `{"status":1}`, Checks: []store.StepCheck{
			{Round: 1, Name: stepLoopSchemaName, OK: false, Detail: "$.status: want string"},
		}},
		store.StepLoop{ID: stepLoopID, Round: 1},
	)
	f.resumeFrom(stepRestore{Row: row, Turn: store.StepTurnEnd{Seq: 4, Returned: true}, Found: true})
	f.start(t)
	f.loopSettled(t)

	continued := f.sessions.continuedTexts()
	if len(continued) != 1 || !strings.Contains(continued[0], stepLoopSchemaName) {
		t.Fatalf("Continue texts = %q, want one that names the failed schema check", continued)
	}
	row = f.row(t)
	key, _ := f.run.repeatKey(t.Context(), stepLoopRoundChecks(row.Checks, 1))
	if want := []store.StepLoopFailure{{Round: 1, Key: key}}; row.LoopRound != 1 ||
		!reflect.DeepEqual(row.LoopFailures, want) || row.End != "" {
		t.Fatalf("loop round %d rounds sent back %+v end %q, want round 1, %+v and no end",
			row.LoopRound, row.LoopFailures, row.End, want)
	}
}

// TestStepLoopResumeReturnedRepeatEndsChecksFailed resumes a step whose row stores rounds 1 and 2, which the loop sent
// back for two different failures, and whose stored round 3 failed as round 1 did. The restart compares round 3 with
// every stored round, not only the latest, so the step ends checks_failed with nothing sent back, and its reason says
// round 3 repeated round 1.
func TestStepLoopResumeReturnedRepeatEndsChecksFailed(t *testing.T) {
	t.Parallel()
	f := newStepLoopFixture(t, nil)
	failed := func(round int, detail string) store.StepCheck {
		return store.StepCheck{Round: round, Name: stepLoopSchemaName, OK: false, Detail: detail}
	}
	const first, second = "$.status: want string", "$.summary: missing"
	keyOne, _ := f.run.repeatKey(t.Context(), []store.StepCheck{failed(1, first)})
	keyTwo, _ := f.run.repeatKey(t.Context(), []store.StepCheck{failed(2, second)})
	row := f.commit(t,
		store.StepReturn{ID: stepLoopID, Result: `{"status":1}`, Checks: []store.StepCheck{
			failed(1, first), failed(2, second), failed(3, first),
		}},
		store.StepLoop{ID: stepLoopID, Round: 3, Failures: []store.StepLoopFailure{
			{Round: 1, Key: keyOne}, {Round: 2, Key: keyTwo},
		}},
	)
	f.resumeFrom(stepRestore{Row: row, Turn: store.StepTurnEnd{Seq: 4, Returned: true}, Found: true})
	_, done := f.start(t)
	waitRunEnd(t, done)

	if got := f.sessions.continuedTexts(); len(got) != 0 {
		t.Fatalf("Continue texts = %q, want none for a round that repeats one sent back", got)
	}
	row = f.row(t)
	const reason = "round 3 repeated round 1: the same checks failed with the same lines; schema: $.status: want string"
	if row.End != stepLoopEndChecksFailed || row.Reason != reason {
		t.Fatalf("end %q reason %q, want checks_failed with %q", row.End, row.Reason, reason)
	}
}

func TestStepLoopResumeReturnedDoneReturnEndsDone(t *testing.T) {
	t.Parallel()
	f := newStepLoopFixture(t, nil)
	row := f.commit(t,
		store.StepReturn{ID: stepLoopID, Result: `{"status":"DONE"}`, Checks: []store.StepCheck{
			{Round: 1, Name: stepLoopSchemaName, OK: true},
		}},
		store.StepLoop{ID: stepLoopID, Round: 1},
	)
	f.resumeFrom(stepRestore{Row: row, Turn: store.StepTurnEnd{Seq: 4, Returned: true}, Found: true})
	_, done := f.start(t)
	waitRunEnd(t, done)

	row = f.row(t)
	if row.End != stepLoopEndDone || row.Status != stepLoopDone {
		t.Fatalf("end = %q status %q, want done DONE", row.End, row.Status)
	}
	if got := f.sessions.continuedTexts(); len(got) != 0 {
		t.Errorf("Continue called %d times for a done return, want 0", len(got))
	}
}

func TestStepLoopResumeReturnedOtherStatusEndsReturned(t *testing.T) {
	t.Parallel()
	f := newStepLoopFixture(t, nil)
	row := f.commit(t,
		store.StepReturn{ID: stepLoopID, Result: `{"status":"PARTIAL"}`, Checks: []store.StepCheck{
			{Round: 1, Name: stepLoopSchemaName, OK: true},
		}},
		store.StepLoop{ID: stepLoopID, Round: 1},
	)
	f.resumeFrom(stepRestore{Row: row, Turn: store.StepTurnEnd{Seq: 4, Returned: true}, Found: true})
	_, done := f.start(t)
	waitRunEnd(t, done)

	row = f.row(t)
	if row.End != stepLoopEndReturned || row.Status != "PARTIAL" {
		t.Fatalf("end = %q status %q, want returned PARTIAL", row.End, row.Status)
	}
	if got := f.sessions.continuedTexts(); len(got) != 0 {
		t.Errorf("Continue called %d times for a returned end, want 0", len(got))
	}
}

func TestStepLoopResumeFreshDoneTurnIsCheckedOnce(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	f := newStepDoneFixture(t, stepDoneWriting(dir, start))
	row := f.row(t)
	f.resumeFrom(stepRestore{Row: row, Turn: store.StepTurnEnd{Seq: 3, Output: resumeDoneOutput(commit)}, Found: true})
	_, done := f.start(t)
	waitRunEnd(t, done)

	row = f.row(t)
	if row.End != stepLoopEndDone || row.LoopRound != 1 {
		t.Fatalf("end = %q round %d, want done in round 1", row.End, row.LoopRound)
	}
	want := []string{stepLoopSchemaName, stepGitHeadName, stepGitAncestryName, stepGitCleanName, stepGitOwnedName}
	if got := stepDoneNames(row.Checks); !reflect.DeepEqual(got, want) {
		t.Fatalf("checks = %v, want each check of the return once: %v", got, want)
	}
}

func TestStepLoopResumeRestoredOwnerNudgeContinuesTurnEnd(t *testing.T) {
	t.Parallel()
	f := newStepLoopFixture(t, nil)
	const text = "use the parser API instead"
	row := f.commit(t, store.StepLoop{ID: stepLoopID, Round: 1, OwnerNudge: text})
	f.resumeFrom(stepRestore{Row: row, Turn: store.StepTurnEnd{Seq: 6, Output: `{"status":"DONE"}`}, Found: true})
	f.start(t)
	f.loopSettled(t)

	if got := f.sessions.continuedTexts(); len(got) != 1 || got[0] != text {
		t.Fatalf("Continue texts = %q, want the restored owner nudge once", got)
	}
	row = f.row(t)
	if row.LoopOwnerNudge != "" {
		t.Errorf("loop owner nudge = %q after the turn end, want it cleared", row.LoopOwnerNudge)
	}
	if row.LoopRound != 1 {
		t.Errorf("loop round = %d, want 1: an owner nudge's turn end is no round", row.LoopRound)
	}
}

func TestStepLoopResumeRestoredHeldTurnEndWaitsForOwnerNudge(t *testing.T) {
	t.Parallel()
	f := newStepLoopFixture(t, nil)
	row := f.commit(t, store.StepLoop{ID: stepLoopID, Round: 1, Held: true})
	f.resumeFrom(stepRestore{Row: row, Turn: store.StepTurnEnd{Seq: 6, Output: `{"status":"DONE"}`}, Found: true})
	f.start(t)
	f.loopSettled(t)

	row = f.row(t)
	if row.End != "" || !row.LoopHeld || row.LoopRound != 1 {
		t.Fatalf("end %q held %v round %d, want no end, still held and no round for the held turn end",
			row.End, row.LoopHeld, row.LoopRound)
	}
	if got := f.sessions.continuedTexts(); len(got) != 0 {
		t.Fatalf("Continue texts = %q before any owner nudge, want none", got)
	}

	const text = "resume with the parser API"
	if err := f.run.do(t.Context(), func(ctx context.Context) error {
		return f.run.nudgeOwner(ctx, text)
	}); err != nil {
		t.Fatalf("owner nudge of the restored held step: %v", err)
	}
	f.settle(t)
	if got := f.sessions.continuedTexts(); len(got) != 1 || got[0] != text {
		t.Fatalf("Continue texts = %q, want the owner nudge once", got)
	}
	if row := f.row(t); row.LoopHeld {
		t.Error("loop held = true after the owner nudge was sent, want false")
	}
}

func TestStepLoopResumeWithoutTurnEndLeavesTurnRunning(t *testing.T) {
	t.Parallel()
	f := newStepLoopFixture(t, nil)
	row := f.row(t)
	f.resumeFrom(stepRestore{Row: row, Found: false})
	f.start(t)
	f.loopSettled(t)

	if !f.run.turning.Load() {
		t.Fatal("no turn is running after a restart that found no turn end, want the last prompt's turn running")
	}
}

func TestStepLoopResumeTurnEndLeavesNoTurnRunning(t *testing.T) {
	t.Parallel()
	f := newStepLoopFixture(t, nil)
	row := f.row(t)
	f.resumeFrom(stepRestore{Row: row, Turn: store.StepTurnEnd{Seq: 6, Output: `{"status":"PARTIAL"}`}, Found: true})
	_, done := f.start(t)
	waitRunEnd(t, done)

	if f.run.turning.Load() {
		t.Fatal("a turn is running after a turn end was found, want none")
	}
}

// A turn that ended while a background task that runs a model is listed, with a return that is not done, has ended: the
// restored step waits for the turn claude starts once the task ends, as a live step does, with no turn running meanwhile. The
// unread return is no round, and the next turn's return is.
func TestStepLoopResumeBackgroundTurnEndWaitsWithNoTurnRunning(t *testing.T) {
	t.Parallel()
	f := newStepLoopFixture(t, nil)
	row := f.row(t)
	f.resumeFrom(stepRestore{
		Row: row, Turn: store.StepTurnEnd{Seq: 6, Output: `{"status":"BLOCKED"}`, Awaited: true}, Found: true,
	})
	_, done := f.start(t)
	f.loopSettled(t)

	if f.run.turning.Load() {
		t.Fatal("a turn is running while the step waits on its background task, want none")
	}
	row = f.row(t)
	if row.End != "" || row.LoopRound != 0 || row.Result != "" {
		t.Fatalf("end %q round %d result %q, want the step open with its not-done return unread",
			row.End, row.LoopRound, row.Result)
	}
	if got := f.sessions.continuedTexts(); len(got) != 0 {
		t.Fatalf("Continue texts = %q, want none for an unread return", got)
	}

	f.run.Event(session.Started{})
	if !f.run.turning.Load() {
		t.Fatal("no turn is running once claude started the next one")
	}
	const next = `{"status":"PARTIAL","note":"after the task"}`
	f.run.Event(session.TurnEnded{StructuredOutput: json.RawMessage(next)})
	f.run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(next)})
	waitRunEnd(t, done)

	row = f.row(t)
	if row.End != stepLoopEndReturned || row.Result != next || row.LoopRound != 1 {
		t.Fatalf("end %q result %q round %d, want returned with the next turn's return as round 1",
			row.End, row.Result, row.LoopRound)
	}
}

// A turn that ended while a background task that runs a model is listed with a done return is a return, as a live step
// hands it, so the restored step takes it up.
func TestStepLoopResumeBackgroundDoneTurnEndIsTaken(t *testing.T) {
	t.Parallel()
	f := newStepLoopFixture(t, nil)
	row := f.row(t)
	f.resumeFrom(stepRestore{
		Row: row, Turn: store.StepTurnEnd{Seq: 6, Output: `{"status":"DONE"}`, Awaited: true}, Found: true,
	})
	_, done := f.start(t)
	waitRunEnd(t, done)

	row = f.row(t)
	if row.End != stepLoopEndDone || row.Status != stepLoopDone || row.LoopRound != 1 {
		t.Fatalf("end %q status %q round %d, want done %q in round 1", row.End, row.Status, row.LoopRound, stepLoopDone)
	}
}
