package build

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// briefHasLine reports whether brief holds line as one of its lines.
func briefHasLine(brief, line string) bool {
	return slices.Contains(strings.Split(brief, "\n"), line)
}

// endFakeStep ends the fixture's fake step row of id as the engine ends an implementer step: with end and reason, at
// at, keeping the workspace its start recorded.
func endFakeStep(f *passFixture, id, end, reason string, at time.Time) {
	f.steps.rows[id] = store.StepRow{
		ID: id, Schema: ImplementerSchema, End: end, Reason: reason, Ended: at, Workspace: f.steps.rows[id].Workspace,
	}
}

// TestPreviousAttemptSummaryAndAnswerInTheBrief: an implementer that returned a blocker, whose orchestrator recorded a
// rerun on it, starts its next implementer with a brief that carries the blocker and the orchestrator's answer, each on
// its own line.
func TestPreviousAttemptSummaryAndAnswerInTheBrief(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	first := passStep(StageImplement, 1, 0)
	row := f.steps.rows[first]
	row.Ended = passClock()
	f.steps.rows[first] = row
	f.endOrchestrator(orchID(0, 0), orchReturn(t, map[string]any{
		"decision": "rerun", "reason": "the code says which field",
	}))
	f.pass()
	next := passStep(StageImplement, 1, 1)
	start := f.lastStart()
	if start.ID != next {
		t.Fatalf("last start %s, want the implementer of rerun 1, %s", start.ID, next)
	}
	if strings.Count(start.Prompt, "the spec does not say which field") != 1 {
		t.Errorf("expected one blocker in %s", start.Prompt)
	}
	for _, want := range []string{
		"From your previous try on this task: returned blocked: the spec does not say which field",
		"The orchestrator answered: T1 rerun: the code says which field",
	} {
		if !briefHasLine(start.Prompt, want) {
			t.Errorf("brief lacks the line %q:\n%s", want, start.Prompt)
		}
	}
}

// TestPreviousAttemptSummaryAbsentOnTheFirstAttempt: the first implementer of a task has no previous attempt, so its
// brief carries neither the previous attempt's summary nor an orchestrator's answer.
func TestPreviousAttemptSummaryAbsentOnTheFirstAttempt(t *testing.T) {
	t.Parallel()
	f := newImplementerFixture(t)
	start := f.lastStart()
	if start.ID != passStep(StageImplement, 1, 0) {
		t.Fatalf("last start %s, want the first implementer %s", start.ID, passStep(StageImplement, 1, 0))
	}
	for _, prefix := range []string{"Your previous attempt returned:", "The orchestrator answered:"} {
		if strings.Contains(start.Prompt, prefix) {
			t.Errorf("first attempt's brief carries %q:\n%s", prefix, start.Prompt)
		}
	}
}

// TestPreviousAttemptSummaryIsEndAndReasonWithoutAnAnswer: an implementer that returned nothing readable, and that the
// engine restarted, is followed by a rerun whose brief names the previous attempt by its end and reason. No
// orchestrator decided on that step, so the brief carries no answer.
func TestPreviousAttemptSummaryIsEndAndReasonWithoutAnAnswer(t *testing.T) {
	t.Parallel()
	f := newImplementerFixture(t)
	first := passStep(StageImplement, 1, 0)
	endFakeStep(f, first, endEngineRestarted, "orreryd restarted while it ran", passClock())
	f.pass()
	next := passStep(StageImplement, 1, 1)
	start := f.lastStart()
	if start.ID != next {
		t.Fatalf("last start %s, want the implementer of rerun 1, %s", start.ID, next)
	}
	want := "Your previous attempt returned: engine_restarted: orreryd restarted while it ran"
	if !briefHasLine(start.Prompt, want) {
		t.Errorf("brief lacks the line %q:\n%s", want, start.Prompt)
	}
	if strings.Contains(start.Prompt, "The orchestrator answered:") {
		t.Errorf("brief carries an answer though no orchestrator decided on the step:\n%s", start.Prompt)
	}
}

// TestPreviousAttemptSummaryIgnoresAnAnswerToAnEarlierStep: an orchestrator's answer to an implementer step is not the
// answer to the step after it. The rerun that answered the first step is recorded before the second step ends, so the
// third implementer's brief carries the second step's end and reason and no answer.
func TestPreviousAttemptSummaryIgnoresAnAnswerToAnEarlierStep(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	first := passStep(StageImplement, 1, 0)
	row := f.steps.rows[first]
	row.Ended = passClock()
	f.steps.rows[first] = row
	f.endOrchestrator(orchID(0, 0), orchReturn(t, map[string]any{
		"decision": "rerun", "reason": "the code says which field",
	}))
	f.pass()
	second := passStep(StageImplement, 1, 1)
	endFakeStep(f, second, endEngineRestarted, "orreryd restarted while it ran", passClock().Add(time.Minute))
	f.pass()
	third := passStep(StageImplement, 1, 2)
	start := f.lastStart()
	if start.ID != third {
		t.Fatalf("last start %s, want the implementer of rerun 2, %s", start.ID, third)
	}
	want := "Your previous attempt returned: engine_restarted: orreryd restarted while it ran"
	if !briefHasLine(start.Prompt, want) {
		t.Errorf("brief lacks the line %q:\n%s", want, start.Prompt)
	}
	if strings.Contains(start.Prompt, "The orchestrator answered:") {
		t.Errorf("brief carries the answer to an earlier step:\n%s", start.Prompt)
	}
}

// TestPreviousAttemptSummaryFromTheStepThatFailedTheTry: an implementer whose gate failed ends its try, and the next
// try's implementer carries that step's diagnosis and the orchestrator's rerun on the try after it.
func TestPreviousAttemptSummaryFromTheStepThatFailedTheTry(t *testing.T) {
	t.Parallel()
	f := newImplementerFixture(t)
	f.writeRoles(orchAgent, plannerAgent)
	failed := passStep(StageImplement, 1, 0)
	f.steps.rows[failed] = store.StepRow{
		ID: failed, Schema: ImplementerSchema, End: endChecksFailed, Reason: "gate: gate exited 1",
		Result: `{"status":"done"}`, Ended: passClock(),
		Workspace: f.steps.rows[failed].Workspace,
	}
	f.pass()
	ladderNextTry(f, writerImplementer)
	next := passStep(StageImplement, 2, 0)
	start := f.lastStart()
	if start.ID != next {
		t.Fatalf("last start %s, want the implementer of attempt 2, %s", start.ID, next)
	}
	for _, want := range []string{
		"From your previous try on this task: checks_failed: gate: gate exited 1",
		"The orchestrator answered: T1 rerun: the next try runs under the same spec",
	} {
		if !briefHasLine(start.Prompt, want) {
			t.Errorf("brief lacks the line %q:\n%s", want, start.Prompt)
		}
	}
}

func TestPreviousAttemptGateAcrossInterruptions(t *testing.T) {
	t.Parallel()
	f := newImplementerFixture(t)
	task := f.task()
	task.Build.Rerun = 2
	first := passStep(StageImplement, 1, 0)
	endFakeStep(f, first, endStopped, "", passClock())
	row := f.steps.rows[first]
	row.Checks = []store.StepCheck{{Name: gateCheck, Detail: "no result for TestGreeting"}}
	f.steps.rows[first] = row
	endFakeStep(f, passStep(StageImplement, 1, 1), endEngineRestarted, "", passClock())
	before, err := f.runner.previousAttempt(f.ctx, f.epic(), task)
	if err != nil || !strings.Contains(before.Outcome, "no result for TestGreeting") {
		t.Fatalf("lost diagnosis: %+v, %v", before, err)
	}
}
