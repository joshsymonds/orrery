package enginehost

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// probeAccount is the account the probe tests' due rows wait on.
const probeAccount = "acct-probe-invented"

// fixedDueAccounts is the DueAccounts a probe test hands a DuePass: every row waits on account, or on none when account
// is empty.
type fixedDueAccounts struct{ account string }

func (a fixedDueAccounts) DueAccount(context.Context, store.DueResume) (string, bool, error) {
	return a.account, a.account != "", nil
}

// fixedReadings is the LimitProbeReadings a probe test hands a DuePass: it reads readings, as the ledger holds them.
type fixedReadings struct{ readings []ledger.Reading }

func (r *fixedReadings) Readings(context.Context) ([]ledger.Reading, error) {
	return r.readings, nil
}

// addProbeStep stores an open step row of id limited with no known reset, stored at since, so its probe row is due.
func addProbeStep(t *testing.T, st *store.Store, id string, since time.Time) {
	t.Helper()
	if err := st.ApplyEngine(t.Context(), []store.EngineOp{
		store.StepAdd{
			ID: id, Agent: "implementer", Prompt: "synthetic prompt", Schema: "{}", Workspace: duePassRepo,
			ReadOnly: true, DoneValue: "done",
		},
		store.StepLoop{ID: id, Limited: true},
	}, since); err != nil {
		t.Fatalf("add limited step %s: %v", id, err)
	}
}

// probePass returns a DuePass over st and steps whose clock reads *at, whose rows wait on probeAccount and whose
// readings are readings.
func probePass(st *store.Store, steps DueSteps, at *time.Time, readings *fixedReadings) *DuePass {
	return NewDuePass(DuePassConfig{
		Store: st, Steps: steps, Accounts: fixedDueAccounts{account: probeAccount}, Readings: readings,
		Now: func() time.Time { return *at },
	})
}

// reading returns a reading of probeAccount's claim with status, observed at observed, and its reset when reset is not
// zero.
func reading(claim, status string, observed time.Time, reset time.Time) ledger.Reading {
	out := ledger.Reading{Account: probeAccount, Claim: claim, Status: status, Observed: observed.Unix()}
	if !reset.IsZero() {
		unix := reset.Unix()
		out.Reset = &unix
	}
	return out
}

// TestDuePassResumesAProbeRowAfterItsBackoffWhenNoReadingShowsTheAccount: a step a limit with no known reset holds is
// resumed by its probe row once the backoff of its first attempt has passed, when no reading of its account came since
// the limit, and not before.
func TestDuePassResumesAProbeRowAfterItsBackoffWhenNoReadingShowsTheAccount(t *testing.T) {
	t.Parallel()
	st, _ := openStore(t)
	since := time.Unix(duePassStamp, 0)
	addProbeStep(t, st, duePassStep, since)
	steps := &scriptedDueSteps{}
	stale := &fixedReadings{
		readings: []ledger.Reading{reading("five_hour", "allowed", since.Add(-time.Hour), time.Time{})},
	}
	at := since.Add(callRetryWait(1) - time.Second)
	pass := probePass(st, steps, &at, stale)

	pass.Pass(t.Context())
	if len(steps.calls) != 0 {
		t.Fatalf("resumes before the backoff = %+v, want none", steps.calls)
	}
	at = since.Add(callRetryWait(1))
	pass.Pass(t.Context())
	want := dueStepCall{id: duePassStep, resets: since.Unix(), probe: true}
	if len(steps.calls) != 1 || steps.calls[0] != want {
		t.Fatalf("resumes at the backoff = %+v, want one probe resume %+v", steps.calls, want)
	}
}

// TestDuePassBacksOffByTheChainNotTheLifetimeAttempt: a step that met limits with no known reset three times before,
// each cleared by a turn past it, waits only the backoff of a first failure for its fourth: its probe row's attempt is
// 4, but its chain is 1, and the backoff reads the chain.
func TestDuePassBacksOffByTheChainNotTheLifetimeAttempt(t *testing.T) {
	t.Parallel()
	st, _ := openStore(t)
	since := time.Unix(duePassStamp, 0)
	addProbeStep(t, st, duePassStep, since)
	for round := 1; round <= 3; round++ {
		since = since.Add(time.Hour)
		if err := st.ApplyEngine(t.Context(), []store.EngineOp{
			store.StepDueResumesClosed{ID: duePassStep},
			store.StepLoop{ID: duePassStep, Round: round},
			store.StepLoop{ID: duePassStep, Round: round, Limited: true},
		}, since); err != nil {
			t.Fatalf("limit the step again at round %d: %v", round, err)
		}
	}
	rows, err := st.DueResumes(t.Context())
	if err != nil || len(rows) != 1 || rows[0].Attempt != 4 || rows[0].Chain != 1 {
		t.Fatalf("due rows = %+v, %v; want one probe row at attempt 4 and chain 1", rows, err)
	}
	steps := &scriptedDueSteps{}
	at := since.Add(callRetryWait(1))
	probePass(st, steps, &at, &fixedReadings{readings: []ledger.Reading{}}).Pass(t.Context())
	want := dueStepCall{id: duePassStep, resets: since.Unix(), probe: true}
	if len(steps.calls) != 1 || steps.calls[0] != want {
		t.Fatalf("resumes at the first backoff = %+v, want one probe resume %+v", steps.calls, want)
	}
}

// TestDuePassResumesAProbeRowOnTheFirstReadingThatShowsTheAccountUsable: a reading of the step's account observed after
// the limit, with no claim rejected, resumes the step at once, long before its backoff, and a pass before any such
// reading resumes nothing.
func TestDuePassResumesAProbeRowOnTheFirstReadingThatShowsTheAccountUsable(t *testing.T) {
	t.Parallel()
	st, _ := openStore(t)
	since := time.Unix(duePassStamp, 0)
	addProbeStep(t, st, duePassStep, since)
	steps := &scriptedDueSteps{}
	readings := &fixedReadings{readings: []ledger.Reading{
		reading("five_hour", "rejected", since, time.Time{}),
	}}
	at := since.Add(time.Second)
	pass := probePass(st, steps, &at, readings)

	pass.Pass(t.Context())
	if len(steps.calls) != 0 {
		t.Fatalf("resumes with no reading since the limit = %+v, want none", steps.calls)
	}
	readings.readings = []ledger.Reading{reading("five_hour", "allowed", since.Add(time.Second), time.Time{})}
	pass.Pass(t.Context())
	if len(steps.calls) != 1 || !steps.calls[0].probe {
		t.Fatalf("resumes after a usable reading = %+v, want one probe resume", steps.calls)
	}
}

// TestDuePassWaitsForTheResetAFreshRejectedReadingNames: a reading observed after the limit that still rejects the
// account and names its reset holds the probe row past its backoff, until that reset plus the grace; a stale rejection
// whose reset has passed holds nothing.
func TestDuePassWaitsForTheResetAFreshRejectedReadingNames(t *testing.T) {
	t.Parallel()
	st, _ := openStore(t)
	since := time.Unix(duePassStamp, 0)
	addProbeStep(t, st, duePassStep, since)
	steps := &scriptedDueSteps{}
	reset := since.Add(3 * time.Hour)
	readings := &fixedReadings{readings: []ledger.Reading{
		reading("seven_day", "rejected", since.Add(time.Minute), reset),
		reading("five_hour", "rejected", since.Add(-24*time.Hour), since.Add(-time.Hour)),
	}}
	at := since.Add(time.Hour)
	pass := probePass(st, steps, &at, readings)

	pass.Pass(t.Context())
	if len(steps.calls) != 0 {
		t.Fatalf("resumes past the backoff with the account still rejected = %+v, want none", steps.calls)
	}
	at = reset.Add(dueGrace)
	pass.Pass(t.Context())
	if len(steps.calls) != 1 || !steps.calls[0].probe {
		t.Fatalf("resumes at the named reset plus grace = %+v, want one probe resume", steps.calls)
	}
}

// TestDuePassResumesAStepLimitedWithNoResetThroughItsProbeRow covers the whole path: a step whose turn ends on a limit
// with no rate limit event, so no reset, stores its probe row, and the due pass resumes it on a reading that shows its
// account usable, under a resume prompt sent once. The resume closes the row.
func TestDuePassResumesAStepLimitedWithNoResetThroughItsProbeRow(t *testing.T) {
	t.Parallel()
	rig := newStepsRig(t)
	repo := stepGitTestRepo(t)
	revision := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	id := startLimitProbe(t, rig, repo, revision, "LIMITNORESET")
	dir := filepath.Join(rig.worktrees, id)
	pid := fakePID(t, dir)
	waitUntil(t, engineOf(rig.manager, rig.steps), "step limited", func() bool {
		return stepRowOf(t, rig.steps, id).LoopLimited
	})
	requireGone(t, pid)
	rows := dueResumesOf(t, rig, id)
	if len(rows) != 1 || !rows[0].Probe || rows[0].Attempt != 1 || !rows[0].Resets.IsZero() {
		t.Fatalf("due rows of a limit with no reset = %+v, want one probe row at attempt 1", rows)
	}
	writeResumeNext(t, dir)
	since := rows[0].Since
	at := since.Add(time.Second)
	readings := &fixedReadings{readings: []ledger.Reading{reading("five_hour", "allowed", at, time.Time{})}}

	probePass(rig.store, rig.steps, &at, readings).Pass(t.Context())

	if got := dueResumesOf(t, rig, id); len(got) != 0 {
		t.Fatalf("due rows after the probe resume = %+v, want none", got)
	}
	requireResumedStart(t, dir)
	waittest.Until(t, nil, "resume prompt delivered once", func() bool { return resumePromptsLogged(t, dir) == 1 })
	if got := resumePromptEventsOf(t, rig, id); len(got) != 1 {
		t.Fatalf("resume prompts stored = %d, want one", len(got))
	}
	releaseResumedTurn(t, dir)
	waitUntil(t, engineOf(rig.manager, rig.steps), "resumed step done", func() bool {
		return stepRowOf(t, rig.steps, id).End != ""
	})
}

// TestDuePassWaitsForTheResetAStaleRefusingReadingNames: a reading observed before the limit that still refuses the
// account and names a reset to come holds the probe row until that reset plus the grace, rather than resuming it after
// its backoff to meet the same limit again.
func TestDuePassWaitsForTheResetAStaleRefusingReadingNames(t *testing.T) {
	t.Parallel()
	st, _ := openStore(t)
	since := time.Unix(duePassStamp, 0)
	addProbeStep(t, st, duePassStep, since)
	steps := &scriptedDueSteps{}
	reset := since.Add(2 * time.Hour)
	readings := &fixedReadings{readings: []ledger.Reading{
		reading("seven_day", "rejected", since.Add(-time.Hour), reset),
	}}
	at := since.Add(time.Hour)
	pass := probePass(st, steps, &at, readings)

	pass.Pass(t.Context())
	if len(steps.calls) != 0 {
		t.Fatalf("resumes past the backoff before the stale reading's reset = %+v, want none", steps.calls)
	}
	at = reset.Add(dueGrace)
	pass.Pass(t.Context())
	if len(steps.calls) != 1 || !steps.calls[0].probe {
		t.Fatalf("resumes at the stale reading's reset plus grace = %+v, want one probe resume", steps.calls)
	}
	if rows := allDueRows(t, st); len(rows) != 1 {
		t.Fatalf("due rows after a named reset = %+v, want one", rows)
	}
	if err := st.ApplyEngine(t.Context(), []store.EngineOp{
		store.StepDueResumesClosed{ID: duePassStep}, store.StepLoop{ID: duePassStep},
		store.StepLoop{ID: duePassStep, Limited: true},
	}, at); err != nil {
		t.Fatalf("limit step after named reset: %v", err)
	}
	if rows := allDueRows(t, st); len(rows) != 1 || rows[0].Attempt != 2 || rows[0].Chain != 1 {
		t.Errorf("probe after a named reset = %+v, want a fresh chain at attempt 2", rows)
	}
}

// A retry without a usable reading must extend the next probe's backoff.
func TestDuePassMarksABackoffResumeBlind(t *testing.T) {
	t.Parallel()
	st, _ := openStore(t)
	since := time.Unix(duePassStamp, 0)
	addProbeStep(t, st, duePassStep, since)
	steps := &scriptedDueSteps{}
	at := since.Add(callRetryWait(1))

	probePass(st, steps, &at, &fixedReadings{readings: []ledger.Reading{}}).Pass(t.Context())

	if len(steps.calls) != 1 {
		t.Fatalf("resumes at the backoff = %+v, want one", steps.calls)
	}
	if err := st.ApplyEngine(t.Context(), []store.EngineOp{
		store.StepDueResumesClosed{ID: duePassStep}, store.StepLoop{ID: duePassStep},
	}, since.Add(time.Minute)); err != nil {
		t.Fatalf("resume step: %v", err)
	}
	addProbeStep(t, st, duePassStep+"-again", since)
	if err := st.ApplyEngine(t.Context(), []store.EngineOp{
		store.StepLoop{ID: duePassStep, Limited: true},
	}, since.Add(2*time.Minute)); err != nil {
		t.Fatalf("limit step again: %v", err)
	}
	var again store.DueResume
	for _, row := range allDueRows(t, st) {
		if row.Target == duePassStep {
			again = row
		}
	}
	if !again.Probe || again.Chain != 2 || again.Attempt != 2 {
		t.Errorf("the limit after a blind resume = %+v, want a probe at attempt 2 and chain 2", again)
	}
}
