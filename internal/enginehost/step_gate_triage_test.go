package enginehost

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// stepGateTriageEpic is the epic the triage tests start their steps under, so a failed gate's occurrence is recorded
// under one.
const stepGateTriageEpic = "epic-triage"

// stepGateTriageMaxAsks is how many failures the fake answers before it errs. A loop that stops no repeat would ask
// without end, so the fake's error ends such a loop, and the test fails on its count rather than hanging.
const stepGateTriageMaxAsks = 4

// stepGateTriageFake is a StepGateTriage that rules the failures it is asked about with verdicts, in order, the last one
// repeating once they run out, or fails with err when it is set. It keeps each failure it is asked about, oldest first.
type stepGateTriageFake struct {
	verdicts []StepGateVerdict
	err      error

	mu    sync.Mutex
	asked []StepGateFailure
}

// TriageStepGate records failure and returns the fake's ruling for it, or an error once it has been asked
// stepGateTriageMaxAsks times.
func (f *stepGateTriageFake) TriageStepGate(_ context.Context, failure StepGateFailure) (StepGateVerdict, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, failure)
	switch {
	case len(f.asked) > stepGateTriageMaxAsks:
		return StepGateVerdict{}, errors.New("triage asked more often than the test allows")
	case f.err != nil:
		return StepGateVerdict{}, f.err
	}
	return f.verdicts[min(len(f.asked), len(f.verdicts))-1], nil
}

// askedFailures returns the failures the fake was asked about, oldest first.
func (f *stepGateTriageFake) askedFailures() []StepGateFailure {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked)
}

// stepGateTriageLedger is an UpkeepRecorder that keeps each failure record it is given, oldest first.
type stepGateTriageLedger struct {
	mu      sync.Mutex
	records []store.FailureRecord
}

// RecordFailure keeps rec.
func (l *stepGateTriageLedger) RecordFailure(_ context.Context, rec store.FailureRecord, _ time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.records = append(l.records, rec)
	return nil
}

// recorded returns the records the ledger was given, oldest first.
func (l *stepGateTriageLedger) recorded() []store.FailureRecord {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.records)
}

// stepGateTriageRig is a writing step started with a command gate and its first done return handed in: the fixture it
// runs in, the sessions it drives, the triage and ledger it is given, its id, the workspace it runs in, the commit its
// first done return names, and the run that takes its returns.
type stepGateTriageRig struct {
	f        *stepStartFixture
	sessions *stepCommandGateSessions
	triage   *stepGateTriageFake
	ledger   *stepGateTriageLedger
	id       string
	dir      string
	commit   string
	run      *stepRun
}

// stepGateTriageSubmit starts a writing step under stepGateTriageEpic whose gate runs script under sh, with triage as its
// triage and the ledger as its failure ledger. The step is unjudged, so a gate that passes ends it done, and it is started
// with TriageGate set when flag is. It hands the step its first done return, naming a commit that changes the owned path.
func stepGateTriageSubmit(t *testing.T, script string, triage *stepGateTriageFake, flag bool) *stepGateTriageRig {
	t.Helper()
	f := newStepGateFixture(t)
	sessions := &stepCommandGateSessions{stepStartSessions: f.sessions}
	ledger := &stepGateTriageLedger{}
	f.steps.sessions = sessions
	f.steps.pools = &fakeGatePools{}
	f.steps.gateTriage = triage
	f.steps.upkeep = ledger
	shell := stepGateShell(t)
	linked := stepWorktreeTestAddLinked(t, stepGitTestRepo(t))
	gate := stepCommandGateData([]string{shell, "-c", script})
	start := stepCommandGateStart(linked, &gate)
	start.Epic = stepGateTriageEpic
	start.TriageGate = flag
	start.Unjudged = true

	id, err := f.steps.Start(t.Context(), start)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	commit := stepGitTestCommit(t, linked, map[string]string{stepDoneOwned: "owned\n"})
	run, ok := f.sessions.first(t).Observer.(*stepRun)
	if !ok {
		t.Fatalf("StartStep Observer is %T, want *stepRun", f.sessions.first(t).Observer)
	}
	run.Return(stepDoneReturn(commit))
	return &stepGateTriageRig{
		f: f, sessions: sessions, triage: triage, ledger: ledger, id: id, dir: linked, commit: commit, run: run,
	}
}

// stepGateTriageSent returns the prompts the step's session was sent, oldest first.
func stepGateTriageSent(sessions *stepCommandGateSessions) []StepPrompt {
	sessions.sendMu.Lock()
	defer sessions.sendMu.Unlock()
	return slices.Clone(sessions.continued)
}

// stepGateTriageFailingScript is a gate script that fails on every run, printing a line that names the failure.
const stepGateTriageFailingScript = "echo gate-broke-here >&2; exit 1"

// stepGateTriageFailsOnceScript returns a gate script that fails the first time it runs, printing a line that names the
// failure and leaving marker behind, and passes every later run.
func stepGateTriageFailsOnceScript(marker string) string {
	return fmt.Sprintf("if [ -e %q ]; then exit 0; fi; touch %q; echo gate-broke-here >&2; exit 1", marker, marker)
}

// stepGateTriageFailsTwiceScript returns a gate script that counts its runs in counter, fails its first two runs, printing
// a line that names the failure, and passes every run after them.
func stepGateTriageFailsTwiceScript(counter string) string {
	return fmt.Sprintf("n=$(cat %q 2>/dev/null || echo 0); n=$((n+1)); echo $n > %q; "+
		"if [ $n -ge 3 ]; then exit 0; fi; echo gate-broke-here >&2; exit 1", counter, counter)
}

// stepGateTriageRerunCase runs a step whose gate fails once and passes on its rerun, with a triage that rules the failure
// verdict. The step is never sent back: the rerun passes and the step ends done, and the failure is recorded once.
func stepGateTriageRerunCase(t *testing.T, verdict string) {
	t.Helper()
	marker := filepath.Join(t.TempDir(), "failed-once")
	triage := &stepGateTriageFake{verdicts: []StepGateVerdict{{Verdict: verdict, Reason: "the box went away", Item: 7}}}
	rig := stepGateTriageSubmit(t, stepGateTriageFailsOnceScript(marker), triage, true)

	stepStartAwait(t, engineOf(rig.f.steps), "step end", func() bool {
		row, err := rig.f.store.Step(t.Context(), rig.id)
		return err == nil && row.End != ""
	})
	row, err := rig.f.store.Step(t.Context(), rig.id)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if row.End != stepLoopEndDone {
		t.Fatalf("end = %q, want the triaged rerun to end done", row.End)
	}
	if gate := stepDoneCheck(t, row.Checks, stepLoopGateName); !gate.OK {
		t.Errorf("gate check = %+v, want the rerun's passing check", gate)
	}
	if sent := stepGateTriageSent(rig.sessions); len(sent) != 0 {
		t.Fatalf("Continue sent %d messages, want none: a triaged failure is rerun, not sent back", len(sent))
	}
	if asked := triage.askedFailures(); len(asked) != 1 {
		t.Fatalf("triage asked %d times, want once", len(asked))
	}
	records := rig.ledger.recorded()
	if len(records) != 1 {
		t.Fatalf("failure records = %d, want one occurrence", len(records))
	}
	got := records[0]
	if got.Epic != stepGateTriageEpic || got.Source != rig.id || got.Commit != rig.commit || got.Ruling != verdict ||
		got.Item != 7 || !strings.Contains(got.KeyLines, "gate-broke-here") {
		t.Errorf(
			"failure record = %+v, want the step's occurrence under %s, ruled %s, with item 7 and the gate's key lines",
			got,
			stepGateTriageEpic,
			verdict,
		)
	}
}

func TestStepGateTriageFlakeReRunsTheGateWithoutASendBack(t *testing.T) {
	t.Parallel()
	stepGateTriageRerunCase(t, kinds.TriageFlake)
}

func TestStepGateTriageEnvironmentReRunsTheGateWithoutASendBack(t *testing.T) {
	t.Parallel()
	stepGateTriageRerunCase(t, kinds.TriageEnvironment)
}

func TestStepGateTriageChangeSendsBackWithTheTriageReason(t *testing.T) {
	t.Parallel()
	triage := &stepGateTriageFake{verdicts: []StepGateVerdict{
		{Verdict: kinds.TriageChange, Reason: "the test pins the old value"},
	}}
	rig := stepGateTriageSubmit(t, stepGateTriageFailingScript, triage, true)

	stepStartAwait(t, engineOf(rig.f.steps), "return sent back", func() bool {
		return rig.sessions.continuedCount() == 1
	})
	sent := stepGateTriageSent(rig.sessions)
	if !strings.Contains(sent[0].Text, "The triage ruled the gate's failure change: the test pins the old value") {
		t.Errorf("send-back = %q, want the triage's reason in it", sent[0].Text)
	}
	if records := rig.ledger.recorded(); len(records) != 0 {
		t.Errorf("failure records = %d, want none for a change", len(records))
	}
	if asked := triage.askedFailures(); len(asked) != 1 {
		t.Errorf("triage asked %d times, want once", len(asked))
	}
}

func TestStepGateTriageRepeatAtOneCommitIsAChange(t *testing.T) {
	t.Parallel()
	triage := &stepGateTriageFake{verdicts: []StepGateVerdict{{Verdict: kinds.TriageFlake, Reason: "it looks flaky"}}}
	rig := stepGateTriageSubmit(t, stepGateTriageFailingScript, triage, true)

	stepStartAwait(t, engineOf(rig.f.steps), "return sent back", func() bool {
		return rig.sessions.continuedCount() == 1
	})
	asked := triage.askedFailures()
	if len(asked) != 2 {
		t.Fatalf("triage asked %d times, want twice: the failure, then its repeat at the same commit", len(asked))
	}
	if asked[0].Commit != rig.commit || asked[1].Commit != rig.commit || asked[0].Sign != asked[1].Sign {
		t.Fatalf("triage asked about commit %s with signs %s and %s, want the commit %s with one sign",
			asked[0].Commit, asked[0].Sign, asked[1].Sign, rig.commit)
	}
	if records := rig.ledger.recorded(); len(records) != 1 {
		t.Errorf("failure records = %d, want only the first ruling recorded", len(records))
	}
	want := fmt.Sprintf("The gate failed alike at commit %s before and was triaged %s", rig.commit, kinds.TriageFlake)
	sent := stepGateTriageSent(rig.sessions)
	if !strings.Contains(sent[0].Text, want) {
		t.Errorf("send-back = %q, want it to say %q", sent[0].Text, want)
	}
	// The triaged rerun was no sent-back round, so this one is the step's first: its loop state names one sent-back round,
	// and the repeat rule has no earlier round to end the step on, so the step stays open.
	if sent[0].Loop == nil || len(sent[0].Loop.Failures) != 1 {
		t.Errorf("send-back loop state = %+v, want exactly one sent-back round", sent[0].Loop)
	}
	row, err := rig.f.store.Step(t.Context(), rig.id)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if row.End != "" {
		t.Errorf("step end = %q, want it open after the change is sent back", row.End)
	}
}

// TestStepGateTriageRerunDoesNotEndTheStepUnderTheRepeatRule shows that a triaged rerun is no sent-back round. The first
// round fails and is sent back as a change. The implementer then amends its commit, which keeps the tree that round was
// sent back for, so a round that failed alike would repeat it and end the step. The gate fails once more, the triage rules
// that flake, and the rerun passes, so the step ends done with no second send-back.
func TestStepGateTriageRerunDoesNotEndTheStepUnderTheRepeatRule(t *testing.T) {
	t.Parallel()
	counter := filepath.Join(t.TempDir(), "runs")
	triage := &stepGateTriageFake{verdicts: []StepGateVerdict{
		{Verdict: kinds.TriageChange, Reason: "the test pins the old value"},
		{Verdict: kinds.TriageFlake, Reason: "the box went away"},
	}}
	rig := stepGateTriageSubmit(t, stepGateTriageFailsTwiceScript(counter), triage, true)

	stepStartAwait(t, engineOf(rig.f.steps), "return sent back", func() bool {
		return rig.sessions.continuedCount() == 1
	})
	stepGitTestRun(t, rig.dir, "commit", "--amend", "-q", "-m", "amended")
	amended := stepGitTestRun(t, rig.dir, "rev-parse", "HEAD")
	rig.run.Return(stepDoneReturn(amended))

	stepStartAwait(t, engineOf(rig.f.steps), "step end", func() bool {
		row, err := rig.f.store.Step(t.Context(), rig.id)
		return err == nil && row.End != ""
	})
	row, err := rig.f.store.Step(t.Context(), rig.id)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if row.End != stepLoopEndDone {
		t.Fatalf("end = %q, want the triaged rerun to pass and the step to end done", row.End)
	}
	if sent := stepGateTriageSent(rig.sessions); len(sent) != 1 {
		t.Fatalf("Continue sent %d messages, want only the first round's send-back", len(sent))
	}
	asked := triage.askedFailures()
	if len(asked) != 2 {
		t.Fatalf("triage asked %d times, want twice: the first round, then the amended commit's rerun", len(asked))
	}
	if asked[1].Commit != amended {
		t.Fatalf("triage's second ask was at commit %s, want the amended commit %s", asked[1].Commit, amended)
	}
	if records := rig.ledger.recorded(); len(records) != 1 || records[0].Commit != amended ||
		records[0].Ruling != kinds.TriageFlake {
		t.Errorf("failure records = %+v, want the flake ruling at the amended commit", records)
	}
}

func TestStepGateTriageErrorSendsBackAsItDoes(t *testing.T) {
	t.Parallel()
	triage := &stepGateTriageFake{err: errors.New("triage unavailable")}
	rig := stepGateTriageSubmit(t, stepGateTriageFailingScript, triage, true)

	stepStartAwait(t, engineOf(rig.f.steps), "return sent back", func() bool {
		return rig.sessions.continuedCount() == 1
	})
	if sent := stepGateTriageSent(rig.sessions); strings.Contains(sent[0].Text, "triage") {
		t.Errorf("send-back = %q, want no triage text when the triage errs", sent[0].Text)
	}
	if records := rig.ledger.recorded(); len(records) != 0 {
		t.Errorf("failure records = %d, want none when the triage errs", len(records))
	}
	if asked := triage.askedFailures(); len(asked) != 1 {
		t.Errorf("triage asked %d times, want once", len(asked))
	}
}

func TestStepGateTriageUnflaggedStepIsNotAsked(t *testing.T) {
	t.Parallel()
	triage := &stepGateTriageFake{verdicts: []StepGateVerdict{{Verdict: kinds.TriageFlake}}}
	rig := stepGateTriageSubmit(t, stepGateTriageFailingScript, triage, false)

	stepStartAwait(t, engineOf(rig.f.steps), "return sent back", func() bool {
		return rig.sessions.continuedCount() == 1
	})
	if asked := triage.askedFailures(); len(asked) != 0 {
		t.Errorf("triage asked %d times, want none for a step without the flag", len(asked))
	}
	if records := rig.ledger.recorded(); len(records) != 0 {
		t.Errorf("failure records = %d, want none for a step without the flag", len(records))
	}
}

func TestStepGateTriageFlagIsStoredAndReadoptedWithTheStep(t *testing.T) {
	t.Parallel()
	f := newStepGateFixture(t)
	f.steps.gateTriage = &stepGateTriageFake{}
	shell := stepGateShell(t)
	linked := stepWorktreeTestAddLinked(t, stepGitTestRepo(t))
	gate := stepCommandGateData([]string{shell, "-c", "exit 0"})
	start := stepCommandGateStart(linked, &gate)
	start.TriageGate = true

	id, err := f.steps.Start(t.Context(), start)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	row, err := f.store.Step(t.Context(), id)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if !row.TriageGate {
		t.Fatalf("stored row TriageGate = false, want the start's flag kept")
	}
	run, err := f.steps.readoptRun(t.Context(), row)
	if err != nil {
		t.Fatalf("readoptRun: %v", err)
	}
	if run.triage == nil {
		t.Errorf("re-adopted step has no triage, want the Steps' GateTriage for a flagged row")
	}
}

// triageEpic is the epic the triage tests' steps name, whose ledger their occurrences are recorded under.
const triageEpic = "triage-epic"

// fakeGateTriage is a StepGateTriage that keeps each failure it is asked about. It answers with verdicts in turn, and the
// call after the last verdict gets the last. It answers with err instead when err is set.
type fakeGateTriage struct {
	verdicts []StepGateVerdict
	err      error
	failures []StepGateFailure
}

func (f *fakeGateTriage) TriageStepGate(_ context.Context, failure StepGateFailure) (StepGateVerdict, error) {
	f.failures = append(f.failures, failure)
	if f.err != nil {
		return StepGateVerdict{}, f.err
	}
	return f.verdicts[min(len(f.failures), len(f.verdicts))-1], nil
}

// triageGateScript returns a gate script that fails the same test on each run before run passFrom, and passes from that
// run on. It keeps its run count in a file under t.TempDir(), and its failing output is the same on every run.
func triageGateScript(t *testing.T, passFrom int) string {
	t.Helper()
	count := filepath.Join(t.TempDir(), "runs")
	return stepDoneScript(t, fmt.Sprintf(`n=$(cat %[1]q 2>/dev/null || echo 0); n=$((n + 1)); echo $n > %[1]q
if [ "$n" -ge %[2]d ]; then echo green; exit 0; fi
echo "--- FAIL: TestSame (0.01s)"
exit 1`, count, passFrom))
}

// newTriageFixture returns a writing step fixture of dir at start whose gate is gate, with its step flagged for triage by
// judge, a nil judge meaning the Steps has none, and its occurrences recorded through recorder under triageEpic.
func newTriageFixture(
	t *testing.T, dir, start, gate string, judge StepGateTriage, recorder UpkeepRecorder,
) *stepLoopFixture {
	t.Helper()
	return newStepDoneFixture(t, func(cfg *stepRunConfig) {
		stepDoneWriting(dir, start, []string{gate}, time.Minute, &fakeGatePools{})(cfg)
		cfg.epic = triageEpic
		cfg.upkeep = recorder
		cfg.triageFlag = true
		cfg.triage = judge
	})
}

// triageSentSessions is a stepSessions that sends on sent once each Continue of the step has returned, so a test can
// move the step's HEAD while its loop waits for the next return.
type triageSentSessions struct {
	stepSessions
	sent chan struct{}
}

func (s triageSentSessions) Continue(ctx context.Context, id string, prompt StepPrompt) error {
	err := s.stepSessions.Continue(ctx, id, prompt)
	s.sent <- struct{}{}
	return err
}

// TestStepGateTriageRerunsFlakeAndEnvironmentWithoutSendBack fails the first run of a writing step's gate and has its
// triage judge the failure flake, then environment: the gate runs again in the same round and passes, so the session is
// never continued, the round stores the passing gate, the failure is recorded once under its ruling, and the step ends
// done.
func TestStepGateTriageRerunsFlakeAndEnvironmentWithoutSendBack(t *testing.T) {
	t.Parallel()
	for _, verdict := range []string{kinds.TriageFlake, kinds.TriageEnvironment} {
		t.Run(verdict, func(t *testing.T) {
			t.Parallel()
			dir, start := stepDoneRepo(t)
			commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
			judge := &fakeGateTriage{verdicts: []StepGateVerdict{{Verdict: verdict, Reason: "its box went away"}}}
			recorder := &recordingUpkeep{}
			f := newTriageFixture(t, dir, start, triageGateScript(t, 2), judge, recorder)
			_, done := f.start(t)

			f.run.Return(stepDoneReturn(commit))
			waitRunEnd(t, done)

			if got := f.sessions.continuedTexts(); len(got) != 0 {
				t.Errorf("Continue called with %q, want no send-back for a triaged %s", got, verdict)
			}
			row := f.row(t)
			if row.End != stepLoopEndDone {
				t.Fatalf("end = %q, want done", row.End)
			}
			if gate := stepDoneCheck(t, stepDoneRoundChecks(row.Checks, 1), stepLoopGateName); !gate.OK {
				t.Errorf("round 1 gate check = %+v, want the passing rerun", gate)
			}
			if len(judge.failures) != 1 {
				t.Fatalf("triage asked %d times, want 1", len(judge.failures))
			}
			if got := judge.failures[0]; got.Step != stepLoopID || got.Epic != triageEpic || got.Commit != commit ||
				got.Check.Name != stepLoopGateName || got.Check.OK || got.Sign == "" {
				t.Errorf("triage was asked %+v, want the failed gate of step %s on %s", got, stepLoopID, commit)
			}
			if len(recorder.records) != 1 {
				t.Fatalf("recorded %d occurrences, want 1", len(recorder.records))
			}
			rec := recorder.records[0]
			if rec.Epic != triageEpic || rec.Source != stepLoopID || rec.Commit != commit || rec.Ruling != verdict ||
				!strings.Contains(rec.KeyLines, "--- FAIL: TestSame") {
				t.Errorf("occurrence = %+v, want one of epic %s from step %s on %s ruled %s with its failure lines",
					rec, triageEpic, stepLoopID, commit, verdict)
			}
		})
	}
}

// TestStepGateTriageChangeSendsBackWithItsReason fails a writing step's gate and has its triage judge the failure the
// change's: the round is sent back with the triage's reason, nothing is recorded, and the next round, whose gate passes,
// ends the step done.
func TestStepGateTriageChangeSendsBackWithItsReason(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	const reason = "TestSame asserts 3 where this change returns 4"
	judge := &fakeGateTriage{verdicts: []StepGateVerdict{{Verdict: kinds.TriageChange, Reason: reason}}}
	recorder := &recordingUpkeep{}
	f := newTriageFixture(t, dir, start, triageGateScript(t, 2), judge, recorder)
	_, done := f.start(t)

	f.run.Return(stepDoneReturn(commit))
	f.run.Return(stepDoneReturn(commit))
	waitRunEnd(t, done)

	continued := f.sessions.continuedTexts()
	if len(continued) != 1 {
		t.Fatalf("Continue called %d times, want 1", len(continued))
	}
	if !strings.Contains(continued[0], reason) {
		t.Errorf("Continue text %q does not carry the triage's reason %q", continued[0], reason)
	}
	if len(recorder.records) != 0 {
		t.Errorf("recorded %d occurrences for a change, want none", len(recorder.records))
	}
	if row := f.row(t); row.End != stepLoopEndDone {
		t.Errorf("end = %q, want done", row.End)
	}
}

// TestStepGateTriageRepeatAtOneCommitIsTheChange has a triage judge every failure flake, and the gate fail twice on one
// commit with the same output before it passes. The first run is triaged flake and rerun. The rerun fails alike at that
// commit, so it is the change's: the round is sent back saying the gate failed alike at that commit before and was
// triaged flake, and nothing more is recorded.
func TestStepGateTriageRepeatAtOneCommitIsTheChange(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	judge := &fakeGateTriage{verdicts: []StepGateVerdict{{Verdict: kinds.TriageFlake, Reason: "a box flake"}}}
	recorder := &recordingUpkeep{}
	f := newTriageFixture(t, dir, start, triageGateScript(t, 3), judge, recorder)
	_, done := f.start(t)

	f.run.Return(stepDoneReturn(commit))
	f.run.Return(stepDoneReturn(commit))
	waitRunEnd(t, done)

	continued := f.sessions.continuedTexts()
	if len(continued) != 1 {
		t.Fatalf("Continue called %d times, want 1", len(continued))
	}
	want := fmt.Sprintf("The gate failed alike at commit %s before and was triaged %s", commit, kinds.TriageFlake)
	if !strings.Contains(continued[0], want) {
		t.Errorf("Continue text %q does not say %q", continued[0], want)
	}
	if len(judge.failures) != 2 {
		t.Errorf("triage asked %d times, want 2: the first run and its rerun", len(judge.failures))
	}
	if len(recorder.records) != 1 {
		t.Errorf("recorded %d occurrences, want 1: the first run's flake", len(recorder.records))
	}
	if row := f.row(t); row.End != stepLoopEndDone {
		t.Errorf("end = %q, want done", row.End)
	}
}

// TestStepGateTriageRerunOnAnEmptyCommitDoesNotEndTheStepUnderTheRepeatRule sends back a writing step's first round,
// whose gate fails and whose triage judges that failure the change's. The second round is an empty commit on the same
// tree, so its gate fails with the same lines as the round sent back: by the repeat rule that ends the step
// checks_failed. Its triage judges the failure flake, which is not the change's at a new commit, so the gate is rerun in
// that round and passes, and the step ends done. A triaged rerun is not a round sent back, so it does not end the step.
func TestStepGateTriageRerunOnAnEmptyCommitDoesNotEndTheStepUnderTheRepeatRule(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	first := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	judge := &fakeGateTriage{verdicts: []StepGateVerdict{
		{Verdict: kinds.TriageChange, Reason: "the change fails TestSame"},
		{Verdict: kinds.TriageFlake, Reason: "a box flake"},
	}}
	recorder := &recordingUpkeep{}
	sent := make(chan struct{}, 1)
	f := newStepDoneFixture(t, func(cfg *stepRunConfig) {
		stepDoneWriting(dir, start, []string{triageGateScript(t, 3)}, time.Minute, &fakeGatePools{})(cfg)
		cfg.sessions = triageSentSessions{stepSessions: cfg.sessions, sent: sent}
		cfg.epic = triageEpic
		cfg.upkeep = recorder
		cfg.triageFlag = true
		cfg.triage = judge
	})
	_, done := f.start(t)

	f.run.Return(stepDoneReturn(first))
	<-sent
	stepGitTestRun(t, dir, "commit", "-q", "--allow-empty", "-m", "again")
	second := stepGitTestRun(t, dir, "rev-parse", "HEAD")
	f.run.Return(stepDoneReturn(second))
	waitRunEnd(t, done)

	row := f.row(t)
	if row.End != stepLoopEndDone {
		t.Fatalf("end = %q (%s), want done: the triaged rerun ended the step", row.End, row.Reason)
	}
	if got := len(f.sessions.continuedTexts()); got != 1 {
		t.Errorf("Continue called %d times, want 1: only the first round is sent back", got)
	}
	if len(recorder.records) != 1 || recorder.records[0].Commit != second ||
		recorder.records[0].Ruling != kinds.TriageFlake {
		t.Errorf("recorded %+v, want one flake occurrence on %s", recorder.records, second)
	}
}

// TestStepGateTriageErrorSendsBackAsToday has a triage that errors on a writing step's first failed gate. The round is
// sent back with no triage note and nothing is recorded, and the next round, whose gate passes, ends the step done.
func TestStepGateTriageErrorSendsBackAsToday(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	judge := &fakeGateTriage{err: errors.New("triage unavailable")}
	recorder := &recordingUpkeep{}
	f := newTriageFixture(t, dir, start, triageGateScript(t, 2), judge, recorder)
	_, done := f.start(t)

	f.run.Return(stepDoneReturn(commit))
	f.run.Return(stepDoneReturn(commit))
	waitRunEnd(t, done)

	continued := f.sessions.continuedTexts()
	if len(continued) != 1 {
		t.Fatalf("Continue called %d times, want 1", len(continued))
	}
	if strings.Contains(continued[0], "triage") {
		t.Errorf("Continue text %q names a triage that gave no verdict", continued[0])
	}
	if len(recorder.records) != 0 {
		t.Errorf("recorded %d occurrences for a triage that errored, want none", len(recorder.records))
	}
	if row := f.row(t); row.End != stepLoopEndDone {
		t.Errorf("end = %q, want done", row.End)
	}
}

// TestStepGateTriageUnflaggedStepSendsBackAsToday has a step that was not started with TriageGate, whose Steps has a
// triage. Its first failed gate is sent back, its triage is never asked, and nothing is recorded.
func TestStepGateTriageUnflaggedStepSendsBackAsToday(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	judge := &fakeGateTriage{verdicts: []StepGateVerdict{{Verdict: kinds.TriageFlake}}}
	recorder := &recordingUpkeep{}
	f := newStepDoneFixture(t, func(cfg *stepRunConfig) {
		stepDoneWriting(dir, start, []string{triageGateScript(t, 2)}, time.Minute, &fakeGatePools{})(cfg)
		cfg.epic = triageEpic
		cfg.upkeep = recorder
		cfg.triage = judge
	})
	_, done := f.start(t)

	f.run.Return(stepDoneReturn(commit))
	f.run.Return(stepDoneReturn(commit))
	waitRunEnd(t, done)

	if len(judge.failures) != 0 {
		t.Errorf("triage asked %d times for a step without the flag, want none", len(judge.failures))
	}
	if len(recorder.records) != 0 {
		t.Errorf("recorded %d occurrences for a step without the flag, want none", len(recorder.records))
	}
	if got := len(f.sessions.continuedTexts()); got != 1 {
		t.Errorf("Continue called %d times, want 1", got)
	}
	if row := f.row(t); row.End != stepLoopEndDone {
		t.Errorf("end = %q, want done", row.End)
	}
}

// TestStepGateTriageFlagIsStoredAndReadoptedWithItsTask stores a step started with TriageGate and its task, reads the row
// back, and re-adopts the step from it: the row keeps the flag, and the re-adopted run is triaged under the row's task
// by the Steps' triage.
func TestStepGateTriageFlagIsStoredAndReadoptedWithItsTask(t *testing.T) {
	t.Parallel()
	at := time.Unix(1_700_000_000, 0)
	s, _ := openStore(t)
	if err := s.ApplyEngine(t.Context(), []store.EngineOp{
		store.EngineAdd{ID: stepLoopID, Dir: "/work", State: "working", Kind: store.KindStep},
		store.StepAdd{
			ID: stepLoopID, Agent: "implementer", Prompt: "do it", Schema: stepLoopSchema, Workspace: "/ws",
			Revision: "abc123", DoneValue: stepLoopDone, Owned: []string{"a.go"}, Epic: triageEpic, Task: "gate-task",
			TriageGate: true,
		},
	}, at); err != nil {
		t.Fatalf("store the step: %v", err)
	}
	row, err := s.Step(t.Context(), stepLoopID)
	if err != nil {
		t.Fatalf("read step row: %v", err)
	}
	if !row.TriageGate {
		t.Fatal("step row does not keep TriageGate")
	}
	judge := &fakeGateTriage{}
	steps := &Steps{store: s, now: func() time.Time { return at }, gateTriage: judge}

	run, err := steps.readoptRun(t.Context(), row)
	if err != nil {
		t.Fatalf("readoptRun: %v", err)
	}
	if !run.triageFlag || run.triage != StepGateTriage(judge) {
		t.Error("re-adopted run is not triaged by the Steps' triage, want it triaged")
	}
	if run.task != "gate-task" {
		t.Errorf("re-adopted run task = %q, want the row's task", run.task)
	}
}
