package enginehost

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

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
		cfg.triage = newStepTriage(judge)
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

// TestStepGateTriageRerunDoesNotEndTheStepUnderTheRepeatRule sends back a writing step's first round, whose gate fails
// and whose triage judges that failure the change's. The second round is an empty commit on the same tree, so its gate
// fails with the same lines as the round sent back: by the repeat rule that ends the step checks_failed. Its triage
// judges the failure flake, which is not the change's at a new commit, so the gate is rerun in that round and passes, and
// the step ends done. A triaged rerun is not a round sent back, so it does not end the step.
func TestStepGateTriageRerunDoesNotEndTheStepUnderTheRepeatRule(t *testing.T) {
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
		cfg.triage = newStepTriage(judge)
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
		cfg.triage = newStepTriage(judge)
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
	if !run.triaging() || run.triage.judge != judge {
		t.Error("re-adopted run is not triaged by the Steps' triage, want it triaged")
	}
	if run.task != "gate-task" {
		t.Errorf("re-adopted run task = %q, want the row's task", run.task)
	}
}
