package enginehost

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestStepsStartStoresModelLimit covers R1: the StartStep limit on model time is accepted and stored, and zero means
// the 60 minute default. Both writing and read-only starts store the resolved limit on their step row.
func TestStepsStartStoresModelLimit(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		limit    time.Duration
		want     time.Duration
		readOnly bool
	}{
		{name: "writing zero is the default", limit: 0, want: 60 * time.Minute},
		{name: "writing 90 seconds is stored", limit: 90 * time.Second, want: 90 * time.Second},
		{name: "read-only zero is the default", limit: 0, want: 60 * time.Minute, readOnly: true},
		{name: "read-only 90 seconds is stored", limit: 90 * time.Second, want: 90 * time.Second, readOnly: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newStepStartFixture(t)
			repo := stepGitTestRepo(t)
			var start StepStart
			if tc.readOnly {
				revision := stepGitTestRun(t, repo, "rev-parse", "HEAD")
				start = stepStartReadOnly(repo, revision)
			} else {
				start = stepStartWriting(stepWorktreeTestAddLinked(t, repo))
			}
			start.ModelLimit = tc.limit

			id, err := f.steps.Start(t.Context(), start)
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			row, err := f.steps.Status(t.Context(), id)
			if err != nil {
				t.Fatalf("Status: %v", err)
			}
			if row.ModelLimit != tc.want {
				t.Fatalf("ModelLimit = %v, want %v", row.ModelLimit, tc.want)
			}
		})
	}
}

// stepLimitSessions is a stepLoopSessions whose Release returns releaseErr.
type stepLimitSessions struct {
	*stepLoopSessions
	releaseErr error
}

func (f stepLimitSessions) Release(context.Context, string) error {
	return f.releaseErr
}

// rateLimitReadFails is a store whose StepRateLimit fails.
type rateLimitReadFails struct{ *store.Store }

func (rateLimitReadFails) StepRateLimit(context.Context, string) (store.RateLimit, bool, error) {
	return store.RateLimit{}, false, errors.New("rate limit table unreadable")
}

// newStepLimitFixture returns a step loop fixture whose run reads its rate limits from the fixture's store and releases
// its session through a stepLimitSessions with no release error. A test that needs another store or sessions sets them
// before it starts the run.
func newStepLimitFixture(t *testing.T) *stepLoopFixture {
	t.Helper()
	f := newStepLoopFixture(t, nil)
	f.run.store = f.store
	f.run.sessions = stepLimitSessions{stepLoopSessions: f.sessions}
	return f
}

// limitTurn hands the run a turn that ended on a usage limit: the API error its assistant message carries, then the turn
// end.
func limitTurn(run *stepRun) {
	run.Event(session.AssistantError{Error: "rate_limit"})
	run.Return(session.TurnEnded{IsError: true})
}

// awaitLimited waits until the fixture's step row is limited, and returns it.
func (f *stepLoopFixture) awaitLimited(t *testing.T) store.StepRow {
	t.Helper()
	var row store.StepRow
	waitUntil(t, engineOf(f.run), "step limited", func() bool {
		row = f.row(t)
		return row.LoopLimited
	})
	return row
}

// awaitEnded waits until the fixture's step row has an end, and returns it.
func (f *stepLoopFixture) awaitEnded(t *testing.T) store.StepRow {
	t.Helper()
	var row store.StepRow
	waitUntil(t, engineOf(f.run), "step ended", func() bool {
		row = f.row(t)
		return row.End != ""
	})
	return row
}

// stepRowOf returns the step row id of steps holds.
func stepRowOf(t *testing.T, steps *Steps, id string) store.StepRow {
	t.Helper()
	row, err := steps.Status(t.Context(), id)
	if err != nil {
		t.Fatalf("Status of step %s: %v", id, err)
	}
	return row
}

// startLimitProbe starts a read-only step of repo at revision whose first prompt is prompt, in rig.
func startLimitProbe(t *testing.T, rig stepsRig, repo, revision, prompt string) string {
	t.Helper()
	start := stepStartReadOnly(repo, revision)
	start.Prompt = prompt
	id, err := rig.steps.Start(t.Context(), start)
	if err != nil {
		t.Fatalf("Start of a %s step: %v", prompt, err)
	}
	return id
}

// TestStepLimitSevenDayHoldsStepAndEndsItsProcess covers R1 for a seven-day limit: the step stays open and limited with
// the kind and reset the rejected rate limit gave, it spends no round or continue, and its fake claude is gone.
func TestStepLimitSevenDayHoldsStepAndEndsItsProcess(t *testing.T) {
	t.Parallel()
	rig := newStepsRig(t, nil)
	repo := stepGitTestRepo(t)
	revision := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	id := startLimitProbe(t, rig, repo, revision, "LIMIT")
	pid := fakePID(t, filepath.Join(rig.worktrees, id))

	var row store.StepRow
	waitUntil(t, engineOf(rig.manager, rig.steps), "step limited", func() bool {
		row = stepRowOf(t, rig.steps, id)
		return row.LoopLimited
	})
	if row.End != "" {
		t.Fatalf("End = %q, want the step open", row.End)
	}
	if row.LoopLimitKind != "seven_day" {
		t.Fatalf("LoopLimitKind = %q, want seven_day", row.LoopLimitKind)
	}
	if got := row.LoopLimitResets.Unix(); got != 1900000000 {
		t.Fatalf("LoopLimitResets = %d, want 1900000000", got)
	}
	if row.LoopRound != 0 || len(row.LoopFailures) != 0 {
		t.Fatalf("round %d, rounds sent back %+v, want round 0 and none for a limited turn", row.LoopRound,
			row.LoopFailures)
	}
	requireGone(t, pid)
}

// TestStepLimitWithoutResetHoldsStepWithNoKind covers R1 for a limit whose turn carries the error but no rejected rate
// limit: the step is limited with an empty kind and a zero reset.
func TestStepLimitWithoutResetHoldsStepWithNoKind(t *testing.T) {
	t.Parallel()
	rig := newStepsRig(t, nil)
	repo := stepGitTestRepo(t)
	revision := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	id := startLimitProbe(t, rig, repo, revision, "LIMITNORESET")

	var row store.StepRow
	waitUntil(t, engineOf(rig.manager, rig.steps), "step limited", func() bool {
		row = stepRowOf(t, rig.steps, id)
		return row.LoopLimited
	})
	if row.LoopLimitKind != "" {
		t.Fatalf("LoopLimitKind = %q, want empty", row.LoopLimitKind)
	}
	if !row.LoopLimitResets.IsZero() {
		t.Fatalf("LoopLimitResets = %v, want zero", row.LoopLimitResets)
	}
	if row.End != "" {
		t.Fatalf("End = %q, want the step open", row.End)
	}
}

// TestStepErrorWithoutLimitIsNotLimited covers R1 for an error turn that is no limit: the step is not limited or held,
// and ends failed as it does for any exit.
func TestStepErrorWithoutLimitIsNotLimited(t *testing.T) {
	t.Parallel()
	rig := newStepsRig(t, nil)
	repo := stepGitTestRepo(t)
	revision := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	id := startLimitProbe(t, rig, repo, revision, "DIE")

	var row store.StepRow
	waitUntil(t, engineOf(rig.manager, rig.steps), "step ended", func() bool {
		row = stepRowOf(t, rig.steps, id)
		return row.End != ""
	})
	if row.End != stepLoopEndFailed {
		t.Fatalf("End = %q, want %q", row.End, stepLoopEndFailed)
	}
	if row.LoopLimited || row.LoopHeld {
		t.Fatalf("limited %t, held %t, want neither", row.LoopLimited, row.LoopHeld)
	}
}

// TestStepLimitDropsHoldAndNudgesAndSpendsNothing covers R1: a limited turn drops the hold and both nudges pending for
// it, stores that state, and sends no continue, so it spends no round.
func TestStepLimitDropsHoldAndNudgesAndSpendsNothing(t *testing.T) {
	t.Parallel()
	f := newStepLimitFixture(t)
	f.run.held.Store(true)
	f.run.nudge = "watchdog nudge"
	f.run.ownerNudge = "owner nudge"
	f.start(t)

	limitTurn(f.run)
	row := f.awaitLimited(t)
	if row.LoopHeld || row.LoopNudge != "" || row.LoopOwnerNudge != "owner nudge" {
		t.Fatalf("held %t, nudge %q, owner nudge %q, want the hold and the watchdog's nudge dropped and the "+
			"owner's words kept for the resume", row.LoopHeld, row.LoopNudge, row.LoopOwnerNudge)
	}
	if row.LoopRound != 0 || len(row.LoopFailures) != 0 || row.End != "" {
		t.Fatalf(
			"round %d, rounds sent back %+v, end %q, want round 0, none and open",
			row.LoopRound,
			row.LoopFailures,
			row.End,
		)
	}
	f.sessions.mu.Lock()
	continued := len(f.sessions.continued)
	f.sessions.mu.Unlock()
	if continued != 0 {
		t.Fatalf("continues sent = %d, want none for a limited turn", continued)
	}
}

// TestStepLimitedRunTakesOwnerWordsWithItsResume nudges a limited run. Nothing is refused or sent while the limit holds:
// the words are stored, and the resume sends them after its own text, as one owner prompt, and clears them.
func TestStepLimitedRunTakesOwnerWordsWithItsResume(t *testing.T) {
	t.Parallel()
	f := newStepLimitFixture(t)
	f.start(t)
	limitTurn(f.run)
	f.awaitLimited(t)

	if err := f.run.do(t.Context(), func(ctx context.Context) error {
		return f.run.nudgeOwner(ctx, "owner text")
	}); err != nil {
		t.Fatalf("nudge of a limited run: %v", err)
	}
	f.settle(t)
	if row := f.row(t); row.LoopOwnerNudge != "owner text" || !row.LoopLimited {
		t.Fatalf("owner words %q, limited %t, want the words stored and the step still limited",
			row.LoopOwnerNudge, row.LoopLimited)
	}
	if got := f.sessions.continuedTexts(); len(got) != 0 {
		t.Fatalf("Continue texts while limited = %q, want none", got)
	}

	if err := f.run.do(t.Context(), f.run.resumeLimited); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	want := stepResumePrompt + "\nowner text"
	if got := f.sessions.continuedPrompts(); len(got) != 1 || got[0].Text != want ||
		got[0].Sender != store.PromptSenderOwner {
		t.Fatalf("continue prompts = %+v, want the resume prompt with the owner's words, once", got)
	}
	if row := f.row(t); row.LoopOwnerNudge != "" || row.LoopLimited {
		t.Fatalf("owner words %q, limited %t, want both cleared by the resume", row.LoopOwnerNudge, row.LoopLimited)
	}
}

// TestStepLimitedRunIgnoresExit covers R1: a limited run ignores the exit of its released process and stays open.
func TestStepLimitedRunIgnoresExit(t *testing.T) {
	t.Parallel()
	f := newStepLimitFixture(t)
	f.start(t)

	limitTurn(f.run)
	f.awaitLimited(t)
	f.run.Exited("claude died")
	waitUntil(t, engineOf(f.run), "the exit taken", func() bool { return len(f.run.exits) == 0 })
	if err := f.run.do(t.Context(), func(context.Context) error { return nil }); err != nil {
		t.Fatalf("owner action on a limited run after its exit: %v, want the run still running", err)
	}
	if row := f.row(t); row.End != "" {
		t.Fatalf("End = %q after an exit of a limited run, want open", row.End)
	}
}

// TestStepLimitedRunSkipsTicks covers R1: a limited run arms no deadline, so the agent gate's limit, passed by the
// clock's reading, ends nothing.
func TestStepLimitedRunSkipsTicks(t *testing.T) {
	t.Parallel()
	clock := &watchLoopClock{at: watchEpoch()}
	timers := &stepDeadlineTimers{}
	f := newStepLimitFixture(t)
	f.run.newTimer = timers.newTimer
	f.run.now = clock.now
	f.run.started = watchEpoch()
	f.run.agentGate = &gates.Gate{Name: "reviewer", Agent: "reviewer", Limit: time.Minute}
	f.start(t)

	limitTurn(f.run)
	f.awaitLimited(t)
	clock.set(time.Hour)
	if err := f.run.do(t.Context(), func(context.Context) error { return nil }); err != nil {
		t.Fatalf("owner action after the gate limit passed a limited run: %v, want the run still running", err)
	}
	if _, armed := timers.armedDuration(); armed {
		t.Fatal("limited run has a deadline armed, want none")
	}
	if row := f.row(t); row.End != "" {
		t.Fatalf("End = %q after the gate limit passed a limited run, want open", row.End)
	}
}

// TestStepLimitStoreReadErrorEndsFailed covers R1: a store read of the rate limit that fails ends the step failed, and
// names the read.
func TestStepLimitStoreReadErrorEndsFailed(t *testing.T) {
	t.Parallel()
	f := newStepLimitFixture(t)
	f.run.store = rateLimitReadFails{Store: f.store}
	f.start(t)

	f.run.Return(session.TurnEnded{IsError: true})
	row := f.awaitEnded(t)
	if row.End != stepLoopEndFailed || !strings.Contains(row.Reason, "read rate limit") {
		t.Fatalf("End = %q, reason %q, want failed naming the rate limit read", row.End, row.Reason)
	}
}

// TestStepLimitReleaseErrorEndsFailed covers R1: a Release that fails after a limit is committed ends the step failed,
// and names the release.
func TestStepLimitReleaseErrorEndsFailed(t *testing.T) {
	t.Parallel()
	f := newStepLimitFixture(t)
	f.run.sessions = stepLimitSessions{stepLoopSessions: f.sessions, releaseErr: errors.New("release refused")}
	f.start(t)

	limitTurn(f.run)
	row := f.awaitEnded(t)
	if row.End != stepLoopEndFailed || !strings.Contains(row.Reason, "release step") {
		t.Fatalf("End = %q, reason %q, want failed naming the release", row.End, row.Reason)
	}
}
