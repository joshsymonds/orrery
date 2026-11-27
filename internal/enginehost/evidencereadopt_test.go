package enginehost

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// evidenceReadoptAdd stores run id of epic evidenceRunEpic in state capturing, at revision and phase, with item as its spec.
func evidenceReadoptAdd(t *testing.T, st *store.Store, id, revision, phase string, item evidence.Item) {
	t.Helper()
	if err := st.AddEvidenceRun(t.Context(), store.EvidenceRun{
		ID: id, Epic: evidenceRunEpic, Item: "R1", Revision: revision, Phase: phase, Source: evidenceRunSource(item),
		Spec: item, Created: time.Unix(1700000000, 0),
	}); err != nil {
		t.Fatalf("AddEvidenceRun %s: %v", id, err)
	}
}

// evidenceReadoptJudging stores run id of epic evidenceRunEpic in phase green, at revision, in state judging after a capture
// that exits 0 and keeps nothing. Its judge step is judge, or none when judge is "".
func evidenceReadoptJudging(t *testing.T, st *store.Store, id, revision string, item evidence.Item, judge string) {
	t.Helper()
	evidenceReadoptAdd(t, st, id, revision, evidence.PhaseGreen, item)
	capture := store.EvidenceCapture{At: time.Unix(1700000001, 0)}
	if err := st.RecordEvidenceCapture(t.Context(), id, capture); err != nil {
		t.Fatalf("RecordEvidenceCapture %s: %v", id, err)
	}
	if judge == "" {
		return
	}
	if err := st.SetEvidenceJudge(t.Context(), id, judge); err != nil {
		t.Fatalf("SetEvidenceJudge %s: %v", id, err)
	}
}

// evidenceReadoptNew returns an Evidence over st and steps with the scratch state evidenceRunNew gives it. Unlike evidenceRunNew
// it registers no cleanup, so the test closes it with evidenceReadoptClose, and a drive it cannot close is not waited for at
// cleanup.
func evidenceReadoptNew(t *testing.T, st *store.Store, steps EvidenceSteps) *Evidence {
	t.Helper()
	return NewEvidence(EvidenceConfig{Store: st, Steps: steps, StateDir: t.TempDir(), Briefs: st})
}

// evidenceReadoptClose closes ev and returns once Close has. A drive Close does not know of would keep it waiting until
// the test binary's timeout.
func evidenceReadoptClose(t *testing.T, ev *Evidence) {
	t.Helper()
	closed := make(chan struct{})
	go func() {
		ev.Close()
		close(closed)
	}()
	<-closed
}

// evidenceReadoptStep stores a judge step with id at repo and revision, with no labels: a restart finds it by its derived id
// alone, whatever labels it carries.
func evidenceReadoptStep(t *testing.T, st *store.Store, step, repo, revision string) {
	t.Helper()
	ops := []store.EngineOp{store.StepAdd{
		ID: step, Prompt: "judge", DoneValue: stepLoopEndDone, Workspace: repo, Revision: revision, ReadOnly: true,
	}}
	if err := st.ApplyEngine(t.Context(), ops, time.Unix(1700000002, 0)); err != nil {
		t.Fatalf("ApplyEngine step %s: %v", step, err)
	}
}

// evidenceIDJudge is a judge evidenceIDSteps starts. It ends with end, the row it stores. A judge whose start fails stores that
// row and returns its id with startErr, as Steps.Start does when a StartStep fails after its row is written.
type evidenceIDJudge struct {
	end      store.StepRow
	startErr error
}

// evidenceIDSteps is an EvidenceSteps that starts each judge under the id its StepStart carries, as Steps.Start does, and
// records each id a start carries. Judges start in the order judges gives. ended holds the rows Subscribe offers, by id, and may
// be set before the test runs.
type evidenceIDSteps struct {
	mu     sync.Mutex
	judges []evidenceIDJudge
	ids    []string
	ended  map[string]store.StepRow
}

// Start starts the next scripted judge under start.ID. A start with no judge left is an error.
func (f *evidenceIDSteps) Start(_ context.Context, start StepStart) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ids = append(f.ids, start.ID)
	if len(f.judges) == 0 {
		return "", errors.New("evidence run test: a judge started with none left")
	}
	judge := f.judges[0]
	f.judges = f.judges[1:]
	if f.ended == nil {
		f.ended = map[string]store.StepRow{}
	}
	judge.end.ID = start.ID
	f.ended[start.ID] = judge.end
	return start.ID, judge.startErr
}

// Subscribe returns a subscription to the judge with id ids[0], offered its row when the judge has ended. A judge with no row
// is offered nothing, so its subscription waits until ctx ends.
func (f *evidenceIDSteps) Subscribe(_ context.Context, ids []string) (*StepSubscription, error) {
	sub := NewStepSubscription(ids)
	f.mu.Lock()
	row, ended := f.ended[ids[0]]
	f.mu.Unlock()
	if ended {
		sub.Offer(row)
	}
	return sub, nil
}

// startIDs returns the id each start carried, in start order.
func (f *evidenceIDSteps) startIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.ids...)
}

// evidenceReadoptLines returns how many lines the file at path holds, and 0 when there is no file.
func evidenceReadoptLines(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return strings.Count(string(data), "\n")
}

// TestEvidenceReadoptJudgingRunWhoseStepEndsHoldsRecordsOnce resumes a judging run whose stored judge step ends holds. The
// verdict is recorded, and a second Resume finds nothing open, so it starts nothing and records nothing more.
func TestEvidenceReadoptJudgingRunWhoseStepEndsHoldsRecordsOnce(t *testing.T) {
	t.Parallel()
	repo, head := evidenceRunRepo(t, "exit 0\n")
	st := epicTestStore(t)
	evidenceRunSeed(t, st, repo, evidenceRunItem(), evidenceRunItem())
	evidenceReadoptJudging(t, st, "judged", head, evidenceRunItem(), "judge-stored")
	steps := &evidenceRunSteps{ended: map[string]store.StepRow{
		"judge-stored": {ID: "judge-stored", End: stepLoopEndDone},
	}}
	ev := evidenceRunNew(t, st, steps)

	if err := ev.Resume(t.Context()); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	got := evidenceRunSettled(t, engineOf(ev), st, "judged")
	if got.Verdict != evidence.VerdictHolds || !got.Passed || got.Judges != 1 || steps.startCount() != 0 {
		t.Fatalf("run = verdict %q passed %t judges %d starts %d, want holds, passed, one judge, no start",
			got.Verdict, got.Passed, got.Judges, steps.startCount())
	}
	if err := ev.Resume(t.Context()); err != nil {
		t.Fatalf("second Resume: %v", err)
	}
	ev.Close()
	again, err := st.EvidenceRun(t.Context(), "judged")
	if err != nil {
		t.Fatalf("read evidence run after the second Resume: %v", err)
	}
	if !reflect.DeepEqual(again, got) || steps.startCount() != 0 {
		t.Fatalf("run after the second Resume = %+v starts %d, want %+v and no start", again, steps.startCount(), got)
	}
}

// TestEvidenceReadoptJudgingRunWithNoStoredStepAdoptsItsDerivedStep resumes a judging run with no judge step stored, whose first
// judge a restart found started under its derived id and never stored. The step is adopted and waited for, and no judge starts.
func TestEvidenceReadoptJudgingRunWithNoStoredStepAdoptsItsDerivedStep(t *testing.T) {
	t.Parallel()
	repo, head := evidenceRunRepo(t, "exit 0\n")
	st := epicTestStore(t)
	evidenceRunSeed(t, st, repo, evidenceRunItem(), evidenceRunItem())
	evidenceReadoptJudging(t, st, "adopt", head, evidenceRunItem(), "")
	const first = "dc467cbb72e3c9f4dcea18893c6bf3bb"
	evidenceReadoptStep(t, st, first, repo, head)
	steps := &evidenceRunSteps{ended: map[string]store.StepRow{
		first: {ID: first, End: stepLoopEndDone},
	}}
	ev := evidenceRunNew(t, st, steps)

	if err := ev.Resume(t.Context()); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	got := evidenceRunSettled(t, engineOf(ev), st, "adopt")
	if got.JudgeStep != first || got.Verdict != evidence.VerdictHolds || !got.Passed || got.Judges != 1 ||
		steps.startCount() != 0 {
		t.Fatalf(
			"run = judge %q verdict %q passed %t judges %d starts %d, want the derived step, holds, passed, one judge, no start",
			got.JudgeStep,
			got.Verdict,
			got.Passed,
			got.Judges,
			steps.startCount(),
		)
	}
}

// TestEvidenceReadoptJudgingRunAdoptsANewerJudgeThanItsStoredOne resumes a judging run whose stored judge ended with no
// verdict while a newer judge, started before a kill and never stored, still runs. The newer judge is adopted, waited for
// and counted, and no judge starts beside it.
func TestEvidenceReadoptJudgingRunAdoptsANewerJudgeThanItsStoredOne(t *testing.T) {
	t.Parallel()
	repo, head := evidenceRunRepo(t, "exit 0\n")
	st := epicTestStore(t)
	evidenceRunSeed(t, st, repo, evidenceRunItem(), evidenceRunItem())
	const first = "785122470b5ca51872b9ce3eefbd21e1"
	const second = "da53b42727c0909d009e5828941ba009"
	evidenceReadoptJudging(t, st, "newer", head, evidenceRunItem(), first)
	evidenceReadoptStep(t, st, first, repo, head)
	ended := []store.EngineOp{store.StepEnd{ID: first, End: stepRestartedEnd}}
	if err := st.ApplyEngine(t.Context(), ended, time.Unix(1700000002, 0)); err != nil {
		t.Fatalf("ApplyEngine end of the stored judge: %v", err)
	}
	evidenceReadoptStep(t, st, second, repo, head)
	steps := &evidenceRunSteps{ended: map[string]store.StepRow{
		first:  {ID: first, End: stepRestartedEnd},
		second: {ID: second, End: stepLoopEndDone},
	}}
	ev := evidenceRunNew(t, st, steps)

	if err := ev.Resume(t.Context()); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	got := evidenceRunSettled(t, engineOf(ev), st, "newer")
	if got.JudgeStep != second || got.Verdict != evidence.VerdictHolds || !got.Passed || got.Judges != 2 ||
		steps.startCount() != 0 {
		t.Fatalf(
			"run = judge %q verdict %q passed %t judges %d starts %d, want the newer derived step, holds, passed, two judges, no start",
			got.JudgeStep,
			got.Verdict,
			got.Passed,
			got.Judges,
			steps.startCount(),
		)
	}
}

// TestEvidenceReadoptJudgeStartsCarryTheDerivedIDOfEachJudge resumes a run whose capture ended and which has no judge yet. Its
// first judge ends with no verdict, so its rejudge follows. Each start carries the derived id of its judge number: 1 for the
// first judge and 2 for the rejudge, and the rejudge's verdict is the one recorded.
func TestEvidenceReadoptJudgeStartsCarryTheDerivedIDOfEachJudge(t *testing.T) {
	t.Parallel()
	repo, head := evidenceRunRepo(t, "exit 0\n")
	st := epicTestStore(t)
	evidenceRunSeed(t, st, repo, evidenceRunItem(), evidenceRunItem())
	evidenceReadoptJudging(t, st, "fresh", head, evidenceRunItem(), "")
	steps := &evidenceIDSteps{judges: []evidenceIDJudge{
		{end: store.StepRow{End: stepRestartedEnd}},
		{end: store.StepRow{End: stepLoopEndDone}},
	}}
	ev := evidenceRunNew(t, st, steps)

	if err := ev.Resume(t.Context()); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	got := evidenceRunSettled(t, engineOf(ev), st, "fresh")
	first, second := "61b04f6e1d4b02210ada8ecd11226496", "0580241a3520094d961bf03184e0fcf2"
	if ids := steps.startIDs(); !reflect.DeepEqual(ids, []string{first, second}) {
		t.Fatalf("judge start ids = %q, want the derived ids of judges 1 and 2 %q", ids, []string{first, second})
	}
	if got.JudgeStep != second || got.Verdict != evidence.VerdictHolds || !got.Passed || got.Judges != 2 {
		t.Fatalf("run = judge %q verdict %q passed %t judges %d, want judge 2, holds, passed, two judges",
			got.JudgeStep, got.Verdict, got.Passed, got.Judges)
	}
}

// TestEvidenceReadoptJudgingRunRejudgesUnderTheNextDerivedID resumes a judging run whose stored judge, judge 1, ended with no
// verdict. The rejudge starts under the derived id of judge 2, and its verdict is recorded.
func TestEvidenceReadoptJudgingRunRejudgesUnderTheNextDerivedID(t *testing.T) {
	t.Parallel()
	repo, head := evidenceRunRepo(t, "exit 0\n")
	st := epicTestStore(t)
	evidenceRunSeed(t, st, repo, evidenceRunItem(), evidenceRunItem())
	const first = "5bd81b62ae3a68826ef5872b4d8f41a4"
	const second = "d3ff02b2d6758b2f093c7e67e2be04d2"
	evidenceReadoptJudging(t, st, "rejudged", head, evidenceRunItem(), first)
	steps := &evidenceIDSteps{
		judges: []evidenceIDJudge{{end: store.StepRow{End: stepLoopEndDone}}},
		ended:  map[string]store.StepRow{first: {ID: first, End: stepRestartedEnd}},
	}
	ev := evidenceReadoptNew(t, st, steps)

	if err := ev.Resume(t.Context()); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	got := evidenceRunSettled(t, engineOf(ev), st, "rejudged")
	if ids := steps.startIDs(); !reflect.DeepEqual(ids, []string{second}) {
		t.Fatalf("judge start ids = %q, want the derived id of judge 2 %q", ids, second)
	}
	if got.JudgeStep != second || got.Verdict != evidence.VerdictHolds || !got.Passed || got.Judges != 2 {
		t.Fatalf("run = judge %q verdict %q passed %t judges %d, want judge 2, holds, passed, two judges",
			got.JudgeStep, got.Verdict, got.Passed, got.Judges)
	}
}

// TestEvidenceReadoptFailedJudgeStartIsCountedAndRetriedUnderTheNextID resumes a run whose capture ended and whose first judge's
// start fails after its row is written, as a StartStep failure leaves it: the row ends failed and Start returns its id with the
// error. That judge is counted, so its failure gives no verdict and the rejudge starts under the derived id of judge 2 and holds.
func TestEvidenceReadoptFailedJudgeStartIsCountedAndRetriedUnderTheNextID(t *testing.T) {
	t.Parallel()
	repo, head := evidenceRunRepo(t, "exit 0\n")
	st := epicTestStore(t)
	evidenceRunSeed(t, st, repo, evidenceRunItem(), evidenceRunItem())
	evidenceReadoptJudging(t, st, "failed", head, evidenceRunItem(), "")
	steps := &evidenceIDSteps{judges: []evidenceIDJudge{
		{
			end:      store.StepRow{End: stepLoopEndFailed, Reason: "spawn failed"},
			startErr: errors.New("start step: spawn failed"),
		},
		{end: store.StepRow{End: stepLoopEndDone}},
	}}
	ev := evidenceRunNew(t, st, steps)

	if err := ev.Resume(t.Context()); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	got := evidenceRunSettled(t, engineOf(ev), st, "failed")
	first, second := "216b3db2193649102c12c582b1d0fd61", "1e2d554126c2140aeb63d4b88707e4d5"
	if ids := steps.startIDs(); !reflect.DeepEqual(ids, []string{first, second}) {
		t.Fatalf("judge start ids = %q, want the derived ids of judges 1 and 2 %q", ids, []string{first, second})
	}
	if got.JudgeStep != second || got.Verdict != evidence.VerdictHolds || !got.Passed || got.Judges != 2 {
		t.Fatalf("run = judge %q verdict %q passed %t judges %d, want judge 2, holds, passed, two judges",
			got.JudgeStep, got.Verdict, got.Passed, got.Judges)
	}
}

// TestEvidenceReadoptJudgingRunWhoseStepEndedEngineRestartedIsRejudged resumes a judging run whose judge step ended
// engine_restarted, which gives no verdict. A new judge starts on the same kept output and its verdict is recorded.
func TestEvidenceReadoptJudgingRunWhoseStepEndedEngineRestartedIsRejudged(t *testing.T) {
	t.Parallel()
	repo, head := evidenceRunRepo(t, "exit 0\n")
	st := epicTestStore(t)
	evidenceRunSeed(t, st, repo, evidenceRunItem(), evidenceRunItem())
	evidenceReadoptJudging(t, st, "restarted", head, evidenceRunItem(), "judge-old")
	steps := &evidenceRunSteps{
		judges: []evidenceRunJudge{evidenceRunHolds()},
		ended:  map[string]store.StepRow{"judge-old": {ID: "judge-old", End: stepRestartedEnd}},
	}
	ev := evidenceRunNew(t, st, steps)

	if err := ev.Resume(t.Context()); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	got := evidenceRunSettled(t, engineOf(ev), st, "restarted")
	if got.Verdict != evidence.VerdictHolds || !got.Passed || got.Judges != 2 || steps.startCount() != 1 {
		t.Fatalf("run = verdict %q passed %t judges %d starts %d, want holds, passed, two judges, one start",
			got.Verdict, got.Passed, got.Judges, steps.startCount())
	}
}

// TestEvidenceReadoptResumeDrivesARunOnce resumes a judging run twice while its judge hangs. The second Resume finds the run
// already under way and starts nothing. Close cancels the drive and waits for it, and the run keeps its judge and no verdict.
func TestEvidenceReadoptResumeDrivesARunOnce(t *testing.T) {
	t.Parallel()
	repo, head := evidenceRunRepo(t, "exit 0\n")
	st := epicTestStore(t)
	evidenceRunSeed(t, st, repo, evidenceRunItem(), evidenceRunItem())
	evidenceReadoptJudging(t, st, "driven", head, evidenceRunItem(), "")
	steps := &evidenceRunSteps{judges: []evidenceRunJudge{{hang: true}}}
	ev := evidenceReadoptNew(t, st, steps)

	if err := ev.Resume(t.Context()); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	evidenceRunEventually(t, engineOf(ev), "the judge step is recorded", func() bool {
		run, err := st.EvidenceRun(t.Context(), "driven")
		if err != nil {
			t.Fatalf("read evidence run: %v", err)
		}
		return run.JudgeStep != ""
	})
	if err := ev.Resume(t.Context()); err != nil {
		t.Fatalf("second Resume: %v", err)
	}
	evidenceReadoptClose(t, ev)
	got, err := st.EvidenceRun(t.Context(), "driven")
	if err != nil {
		t.Fatalf("read evidence run after Close: %v", err)
	}
	if got.State != "judging" || got.Verdict != "" || got.Judges != 1 || steps.startCount() != 1 {
		t.Fatalf(
			"run after Close = state %q verdict %q judges %d starts %d, want judging, no verdict, one judge, one start",
			got.State,
			got.Verdict,
			got.Judges,
			steps.startCount(),
		)
	}
}

// TestEvidenceReadoptGateRebuildsTheJudgeGateOfAJudgeRow asks EvidenceReadoptGate for the gate of a judge row, which is the
// judge gate of the run's stored item, for a planner row, which has none, and for a judge row whose run is not stored.
func TestEvidenceReadoptGateRebuildsTheJudgeGateOfAJudgeRow(t *testing.T) {
	t.Parallel()
	repo, head := evidenceRunRepo(t, "exit 0\n")
	st := epicTestStore(t)
	spec := evidenceRunItem("small.txt")
	evidenceRunSeed(t, st, repo, spec, spec)
	evidenceReadoptAdd(t, st, "gated", head, evidence.PhaseGreen, spec)
	readopt := EvidenceReadoptGate(st)

	judge := store.StepRow{ID: "judge-1", GateName: evidenceJudgeGate, Task: "evidence-gated"}
	got, err := readopt(t.Context(), judge)
	if err != nil || got == nil {
		t.Fatalf("judge row gate = %v, error %v, want the judge gate", got, err)
	}
	if want := judgeGate(spec); !reflect.DeepEqual(*got, want) {
		t.Fatalf("judge row gate = %+v, want %+v", *got, want)
	}

	for _, row := range []store.StepRow{
		{ID: "plan-1", Task: "T1"},
		{ID: "check-1", GateName: "check", Task: "evidence-gated"},
	} {
		gate, rowErr := readopt(t.Context(), row)
		if rowErr != nil || gate != nil {
			t.Fatalf("step %s gate = %v, error %v, want no gate and no error", row.ID, gate, rowErr)
		}
	}

	missing := store.StepRow{ID: "judge-2", GateName: evidenceJudgeGate, Task: "evidence-no-such-run"}
	if _, err = readopt(t.Context(), missing); !errors.Is(err, store.ErrNoEvidenceRun) {
		t.Fatalf("judge row of a run not stored = %v, want an error matching ErrNoEvidenceRun", err)
	}
}

// TestEvidenceReadoptJudgeEndingAsAnEarlierOneRecordsNoVerdict resumes a judging run whose last judge, the one it
// holds, ended failed, as an earlier judge had: the one before it, or one before that after a judge that ended another
// way. The comparison reads the earlier judges' ends from the store under their derived ids, so the held judge made no
// progress: the run records no verdict with that fact, and no further judge starts.
func TestEvidenceReadoptJudgeEndingAsAnEarlierOneRecordsNoVerdict(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		earlier []string
	}{
		{"the judge before it", []string{stepLoopEndFailed}},
		{"a judge before the one before it", []string{stepLoopEndFailed, "overtime"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo, head := evidenceRunRepo(t, "exit 0\n")
			st := epicTestStore(t)
			evidenceRunSeed(t, st, repo, evidenceRunItem(), evidenceRunItem())
			const id = "repeated"
			evidenceReadoptJudging(t, st, id, head, evidenceRunItem(), "")
			for n, end := range tc.earlier {
				judge := evidenceJudgeID(id, n+1)
				if err := st.SetEvidenceJudge(t.Context(), id, judge); err != nil {
					t.Fatalf("SetEvidenceJudge %s: %v", judge, err)
				}
				evidenceReadoptStep(t, st, judge, repo, head)
				ended := []store.EngineOp{store.StepEnd{ID: judge, End: end}}
				if err := st.ApplyEngine(t.Context(), ended, time.Unix(1700000002, 0)); err != nil {
					t.Fatalf("ApplyEngine end of judge %d: %v", n+1, err)
				}
			}
			held := evidenceJudgeID(id, len(tc.earlier)+1)
			if err := st.SetEvidenceJudge(t.Context(), id, held); err != nil {
				t.Fatalf("SetEvidenceJudge %s: %v", held, err)
			}
			steps := &evidenceIDSteps{
				judges: []evidenceIDJudge{{end: store.StepRow{End: stepLoopEndDone}}},
				ended:  map[string]store.StepRow{held: {ID: held, End: stepLoopEndFailed, Reason: "claude exited 1"}},
			}
			ev := evidenceRunNew(t, st, steps)

			if err := ev.Resume(t.Context()); err != nil {
				t.Fatalf("Resume: %v", err)
			}
			got := evidenceRunSettled(t, engineOf(ev), st, id)
			const wantReason = "failed: claude exited 1; an earlier judge ended failed too, on the same kept output, " +
				"so orrery judged it no further"
			want := len(tc.earlier) + 1
			if got.Verdict != "" || got.JudgeReason != wantReason || got.Judges != want || len(steps.startIDs()) != 0 {
				t.Fatalf("run = verdict %q reason %q judges %d starts %q, want no verdict, reason %q, %d judges, no "+
					"start", got.Verdict, got.JudgeReason, got.Judges, steps.startIDs(), wantReason, want)
			}
		})
	}
}

// TestEvidenceReadoptStoppedJudgeIsNotCompared resumes a judging run whose earlier judge was stopped, as a pause of its
// epic stops it, and whose held judge ended stopped too. A stop is never the judge's doing, so re-adoption reads the
// stored ends as the live run does: neither stop is compared, the next judge starts, and its verdict is recorded.
func TestEvidenceReadoptStoppedJudgeIsNotCompared(t *testing.T) {
	t.Parallel()
	repo, head := evidenceRunRepo(t, "exit 0\n")
	st := epicTestStore(t)
	evidenceRunSeed(t, st, repo, evidenceRunItem(), evidenceRunItem())
	const id = "stopped"
	evidenceReadoptJudging(t, st, id, head, evidenceRunItem(), "")
	first := evidenceJudgeID(id, 1)
	if err := st.SetEvidenceJudge(t.Context(), id, first); err != nil {
		t.Fatalf("SetEvidenceJudge %s: %v", first, err)
	}
	evidenceReadoptStep(t, st, first, repo, head)
	ended := []store.EngineOp{store.StepEnd{ID: first, End: stepStoppedEnd}}
	if err := st.ApplyEngine(t.Context(), ended, time.Unix(1700000002, 0)); err != nil {
		t.Fatalf("ApplyEngine end of judge 1: %v", err)
	}
	held := evidenceJudgeID(id, 2)
	if err := st.SetEvidenceJudge(t.Context(), id, held); err != nil {
		t.Fatalf("SetEvidenceJudge %s: %v", held, err)
	}
	steps := &evidenceIDSteps{
		judges: []evidenceIDJudge{{end: store.StepRow{End: stepLoopEndDone}}},
		ended:  map[string]store.StepRow{held: {ID: held, End: stepStoppedEnd}},
	}
	ev := evidenceRunNew(t, st, steps)

	if err := ev.Resume(t.Context()); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	got := evidenceRunSettled(t, engineOf(ev), st, id)
	if got.Verdict != evidence.VerdictHolds || got.Judges != 3 || len(steps.startIDs()) != 1 {
		t.Fatalf("run = verdict %q judges %d starts %q, want holds after a third judge", got.Verdict, got.Judges,
			steps.startIDs())
	}
}

// TestJudgeNextReadsOnlyTheStoredEnd: a stop and a restart's end are never compared or kept, whatever the epic's
// state, and any other end is compared with every earlier end.
func TestJudgeNextReadsOnlyTheStoredEnd(t *testing.T) {
	t.Parallel()
	seen := []string{stepLoopEndFailed}
	for _, end := range []string{stepStoppedEnd, stepRestartedEnd} {
		next := judgeNext(store.StepRow{End: end}, seen)
		if !next.again || !slices.Equal(next.seen, seen) {
			t.Errorf("judgeNext(%s) = %+v, want another judge with seen unchanged", end, next)
		}
	}
	if next := judgeNext(store.StepRow{End: stepLoopEndFailed}, seen); next.again {
		t.Errorf("judgeNext(failed) after a failed judge = %+v, want no further judge", next)
	}
	if next := judgeNext(store.StepRow{End: "overtime"}, seen); !next.again || len(next.seen) != 2 {
		t.Errorf("judgeNext(overtime) after a failed judge = %+v, want another judge with overtime kept", next)
	}
}
