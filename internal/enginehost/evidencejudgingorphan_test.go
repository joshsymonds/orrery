package enginehost

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// judgingOrphanRuns is how many runs the JudgingOrphan tests leave judging: the nine red runs, R1 to R9, that an epic's
// gatherer captured and that the store held judging with no judge step.
const judgingOrphanRuns = 9

// judgingOrphanSeed stores the epic evidenceRunSeed stores at repo, then nine red runs of it at revision, R1 to R9, each
// judging after a capture that exited 0, with no judge step and no judge counted. It returns the runs' ids in filing order.
// The items differ, so no run takes another's verdict without a judge (see unjudgedVerdict).
func judgingOrphanSeed(t *testing.T, st *store.Store, repo, revision string) []string {
	t.Helper()
	evidenceRunSeed(t, st, repo, evidenceRunItem(), evidenceRunItem())
	ids := make([]string, 0, judgingOrphanRuns)
	for n := 1; n <= judgingOrphanRuns; n++ {
		id := fmt.Sprintf("judging-orphan-%d", n)
		if err := st.AddEvidenceRun(t.Context(), store.EvidenceRun{
			ID: id, Epic: evidenceRunEpic, Item: fmt.Sprintf("R%d", n), Revision: revision, Phase: evidence.PhaseRed,
			Source: evidence.SourceCaptured, Spec: evidenceRunItem(), Created: time.Unix(1700000000+int64(n), 0),
		}); err != nil {
			t.Fatalf("AddEvidenceRun %s: %v", id, err)
		}
		captured := store.EvidenceCapture{At: time.Unix(1700000100, 0)}
		if err := st.RecordEvidenceCapture(t.Context(), id, captured); err != nil {
			t.Fatalf("RecordEvidenceCapture %s: %v", id, err)
		}
		ids = append(ids, id)
	}
	return ids
}

// judgingOrphanFirstJudges returns the derived id of the first judge of each of ids, sorted.
func judgingOrphanFirstJudges(ids []string) []string {
	judges := make([]string, 0, len(ids))
	for _, id := range ids {
		judges = append(judges, evidenceJudgeID(id, 1))
	}
	slices.Sort(judges)
	return judges
}

// judgingOrphanHolds returns n judges that each end done, so each run's conclusion holds.
func judgingOrphanHolds(n int) []evidenceIDJudge {
	judges := make([]evidenceIDJudge, n)
	for i := range judges {
		judges[i] = evidenceIDJudge{end: store.StepRow{End: stepLoopEndDone}}
	}
	return judges
}

// judgingOrphanWantJudged fails the test unless each of ids ended with the verdict holds, judged once by its first judge
// under its derived id.
func judgingOrphanWantJudged(t *testing.T, st *store.Store, ids []string) {
	t.Helper()
	for _, id := range ids {
		run, err := st.EvidenceRun(t.Context(), id)
		if err != nil {
			t.Fatalf("read evidence run %s: %v", id, err)
		}
		if run.State != "ended" || run.Verdict != evidence.VerdictHolds || run.Judges != 1 ||
			run.JudgeStep != evidenceJudgeID(id, 1) {
			t.Errorf("run %s = state %q verdict %q judges %d judge %q, want ended, holds, one judge, its first judge",
				id, run.State, run.Verdict, run.Judges, run.JudgeStep)
		}
	}
}

// judgingOrphanWantStuck fails the test unless each of ids is judging with no judge step and no judge counted, as the
// nine runs of the live epic were.
func judgingOrphanWantStuck(t *testing.T, st *store.Store, ids []string) {
	t.Helper()
	for _, id := range ids {
		run, err := st.EvidenceRun(t.Context(), id)
		if err != nil {
			t.Fatalf("read evidence run %s: %v", id, err)
		}
		if run.State != store.RunJudging || run.JudgeStep != "" || run.Judges != 0 {
			t.Errorf("run %s = state %q judge %q judges %d, want judging with no judge", id, run.State,
				run.JudgeStep, run.Judges)
		}
	}
}

// judgingOrphanSteps is an EvidenceSteps whose judge starts are in flight until the test lets them through, as a judge's
// start on a remote host is for minutes before its step is stored. Each Start sends its id on starting, then waits until
// release closes, when it starts the judge, which ends done, or until its ctx ends first, when it starts nothing and
// returns the ctx's cause, as a start that a stop of orreryd cuts short does.
type judgingOrphanSteps struct {
	starting chan string
	release  chan struct{}

	mu      sync.Mutex
	started []string
	ended   map[string]store.StepRow
}

// newJudgingOrphanSteps returns a judgingOrphanSteps with room on starting for every start of the JudgingOrphan tests.
func newJudgingOrphanSteps() *judgingOrphanSteps {
	return &judgingOrphanSteps{
		starting: make(chan string, 2*judgingOrphanRuns),
		release:  make(chan struct{}),
		ended:    map[string]store.StepRow{},
	}
}

// Start announces start.ID, then starts the judge once release closes, or starts nothing once ctx ends.
func (f *judgingOrphanSteps) Start(ctx context.Context, start StepStart) (string, error) {
	f.starting <- start.ID
	select {
	case <-f.release:
	case <-ctx.Done():
		return "", fmt.Errorf("start judge %s: %w", start.ID, context.Cause(ctx))
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started = append(f.started, start.ID)
	f.ended[start.ID] = store.StepRow{ID: start.ID, End: stepLoopEndDone}
	return start.ID, nil
}

// Subscribe returns a subscription to the judge with id ids[0], offered its row once the judge has started.
func (f *judgingOrphanSteps) Subscribe(_ context.Context, ids []string) (*StepSubscription, error) {
	sub := NewStepSubscription(ids)
	f.mu.Lock()
	row, ended := f.ended[ids[0]]
	f.mu.Unlock()
	if ended {
		sub.Offer(row)
	}
	return sub, nil
}

// startedIDs returns the id of each judge that started, in start order.
func (f *judgingOrphanSteps) startedIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.started)
}

// awaitStarting returns the ids of the next n starts, in the order they announced themselves.
func (f *judgingOrphanSteps) awaitStarting(n int) []string {
	ids := make([]string, 0, n)
	for range n {
		ids = append(ids, <-f.starting)
	}
	return ids
}

// TestEvidenceJudgingOrphanNineRunsAreTakenUp leaves nine runs judging with no judge step and no drive, as the live epic's
// nine red runs were, and hands them to TakeUpJudging, as the stall check does. Each is taken up and judged once, under
// its first derived id, and gets its verdict. Taking them up again once they have ended starts no judge.
func TestEvidenceJudgingOrphanNineRunsAreTakenUp(t *testing.T) {
	t.Parallel()
	repo, head := evidenceRunRepo(t, "exit 0\n")
	st := epicTestStore(t)
	ids := judgingOrphanSeed(t, st, repo, head)
	steps := &evidenceIDSteps{judges: judgingOrphanHolds(judgingOrphanRuns)}
	ev := evidenceReadoptNew(t, st, steps)
	defer evidenceReadoptClose(t, ev)
	for _, id := range ids {
		if ev.Judging(id) {
			t.Fatalf("Judging(%s) before any take-up = true, want no judge under way", id)
		}
	}

	taken, err := ev.TakeUpJudging(t.Context(), ids)
	if err != nil || !slices.Equal(taken, ids) {
		t.Fatalf("TakeUpJudging = %v, %v, want all nine taken up", taken, err)
	}
	ev.drives.Wait()

	judgingOrphanWantJudged(t, st, ids)
	started := steps.startIDs()
	slices.Sort(started)
	if want := judgingOrphanFirstJudges(ids); !slices.Equal(started, want) {
		t.Errorf("judges started = %v, want each run's first judge once: %v", started, want)
	}
	if _, err = ev.TakeUpJudging(t.Context(), ids); err != nil {
		t.Fatalf("TakeUpJudging of the ended runs: %v", err)
	}
	ev.drives.Wait()
	if n := len(steps.startIDs()); n != judgingOrphanRuns {
		t.Errorf("judges started after taking up the ended runs = %d, want still %d", n, judgingOrphanRuns)
	}
}

// TestEvidenceJudgingOrphanRestartTakesUpStartsADeployCut replays the live epic. Nine runs move to judging as their
// captures settle, and each judge's start is still in flight, with no step stored, when a deploy closes the evidence
// runner. The starts are cut short and no verdict is recorded, so the runs are left judging with no judge step. The
// restarted runner's Resume takes each up and judges it under its first derived id.
func TestEvidenceJudgingOrphanRestartTakesUpStartsADeployCut(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo, head := evidenceRunRepo(t, "exit 0\n")
	st := epicTestStore(t)
	ids := judgingOrphanSeed(t, st, repo, head)
	runs := make([]store.EvidenceRun, 0, len(ids))
	for _, id := range ids {
		run, err := st.EvidenceRun(ctx, id)
		if err != nil {
			t.Fatalf("read evidence run %s: %v", id, err)
		}
		runs = append(runs, run)
	}

	slow := newJudgingOrphanSteps()
	first := evidenceReadoptNew(t, st, slow)
	if err := first.judgeAttached(ctx, repo, runs); err != nil {
		t.Fatalf("judgeAttached: %v", err)
	}
	starting := slow.awaitStarting(judgingOrphanRuns)
	slices.Sort(starting)
	if want := judgingOrphanFirstJudges(ids); !slices.Equal(starting, want) {
		t.Fatalf("judge starts in flight = %v, want each run's first judge: %v", starting, want)
	}
	for _, id := range ids {
		if !first.Judging(id) {
			t.Errorf("Judging(%s) while its judge's start is in flight = false, want true", id)
		}
	}
	evidenceReadoptClose(t, first)
	if started := slow.startedIDs(); len(started) != 0 {
		t.Fatalf("judges started before the deploy = %v, want none", started)
	}
	judgingOrphanWantStuck(t, st, ids)

	steps := &evidenceIDSteps{judges: judgingOrphanHolds(judgingOrphanRuns)}
	restarted := evidenceReadoptNew(t, st, steps)
	defer evidenceReadoptClose(t, restarted)
	if err := restarted.Resume(ctx); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	restarted.drives.Wait()
	judgingOrphanWantJudged(t, st, ids)
	started := steps.startIDs()
	slices.Sort(started)
	if want := judgingOrphanFirstJudges(ids); !slices.Equal(started, want) {
		t.Errorf("judges started after the restart = %v, want each run's first judge once: %v", started, want)
	}
}

// TestEvidenceJudgingOrphanStartInFlightIsJudging checks that a judge whose start is in flight, with no step stored, holds
// its run: Judging reports it, and neither TakeUpJudging nor a second attach starts another judge beside it. Once the
// start goes through, the run gets its verdict from that one judge, and Judging reports it no more.
func TestEvidenceJudgingOrphanStartInFlightIsJudging(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo, head := evidenceRunRepo(t, "exit 0\n")
	st := epicTestStore(t)
	id := judgingOrphanSeed(t, st, repo, head)[0]
	run, err := st.EvidenceRun(ctx, id)
	if err != nil {
		t.Fatalf("read evidence run %s: %v", id, err)
	}
	slow := newJudgingOrphanSteps()
	ev := evidenceReadoptNew(t, st, slow)
	defer evidenceReadoptClose(t, ev)

	taken, err := ev.TakeUpJudging(ctx, []string{id})
	if err != nil || !slices.Equal(taken, []string{id}) {
		t.Fatalf("TakeUpJudging = %v, %v, want the run taken up", taken, err)
	}
	slow.awaitStarting(1)
	if !ev.Judging(id) {
		t.Fatal("Judging while the judge's start is in flight = false, want true")
	}
	again, err := ev.TakeUpJudging(ctx, []string{id})
	if err != nil || len(again) != 0 {
		t.Fatalf("TakeUpJudging while the start is in flight = %v, %v, want nothing taken up", again, err)
	}
	if err = ev.judgeAttached(ctx, repo, []store.EvidenceRun{run}); err != nil {
		t.Fatalf("judgeAttached while the start is in flight: %v", err)
	}

	close(slow.release)
	ev.drives.Wait()
	judgingOrphanWantJudged(t, st, []string{id})
	if started := slow.startedIDs(); !slices.Equal(started, []string{evidenceJudgeID(id, 1)}) {
		t.Errorf("judges started = %v, want the one first judge", started)
	}
	if ev.Judging(id) {
		t.Error("Judging after the verdict = true, want no judge under way")
	}
}
