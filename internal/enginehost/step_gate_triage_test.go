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
	start.Task = "gate-task"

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
	if run.task != start.Task {
		t.Errorf("re-adopted run task = %q, want the start's task %q", run.task, start.Task)
	}
}
