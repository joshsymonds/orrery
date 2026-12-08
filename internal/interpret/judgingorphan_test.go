package interpret

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// judgingOrphanCount is how many runs the JudgingOrphan stall tests leave judging: the nine red runs, R1 to R9, that the
// live epic's gatherer captured and that the store held judging with no judge step.
const judgingOrphanCount = 9

// judgingOrphanJudges is the Judges of the JudgingOrphan stall tests. Judging reports the runs set under way, and
// TakeUpJudging records each call's runs and sets them under way, as the evidence runner's drives hold them.
type judgingOrphanJudges struct {
	mu       sync.Mutex
	underway map[string]bool
	calls    [][]string
}

// newJudgingOrphanJudges returns a judgingOrphanJudges with no judge under way.
func newJudgingOrphanJudges() *judgingOrphanJudges {
	return &judgingOrphanJudges{underway: map[string]bool{}}
}

// Judging reports whether run is set under way.
func (j *judgingOrphanJudges) Judging(run string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.underway[run]
}

// TakeUpJudging records runs and sets each under way, and returns them all as taken up.
func (j *judgingOrphanJudges) TakeUpJudging(_ context.Context, runs []string) ([]string, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.calls = append(j.calls, slices.Clone(runs))
	for _, run := range runs {
		j.underway[run] = true
	}
	return slices.Clone(runs), nil
}

// set sets run under way, or no longer under way, as a drive of it starts or ends.
func (j *judgingOrphanJudges) set(run string, underway bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if underway {
		j.underway[run] = true
		return
	}
	delete(j.underway, run)
}

// takenUp returns the runs of each TakeUpJudging call, in call order.
func (j *judgingOrphanJudges) takenUp() [][]string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return slices.Clone(j.calls)
}

// judgingOrphanAdd stores n red runs of the test epic at its base, R1 to Rn, each judging with no judge step, and returns
// their ids in filing order.
func judgingOrphanAdd(t *testing.T, s *store.Store, n int) []string {
	t.Helper()
	ids := make([]string, 0, n)
	for i := 1; i <= n; i++ {
		id := fmt.Sprintf("judging-orphan-%d", i)
		if err := s.AddEvidenceRun(context.Background(), store.EvidenceRun{
			ID: id, Epic: runEpic, Item: fmt.Sprintf("R%d", i), Revision: runBase, Phase: evidence.PhaseRed,
			Source: evidence.SourceCaptured, State: store.RunJudging, Created: runClock(),
		}); err != nil {
			t.Fatalf("AddEvidenceRun %s: %v", id, err)
		}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// TestJudgingOrphanStallCheckTakesUpNineRuns leaves the test epic otherwise idle with nine runs judging and no judge step,
// and no judge of them under way, as the live epic was. The pass's stall check hands the nine to the Judges to take up
// again, once, and does not stall the epic. The next pass finds the nine under way with their judges and takes up
// nothing more, and still does not stall the epic.
func TestJudgingOrphanStallCheckTakesUpNineRuns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	judges := newJudgingOrphanJudges()
	rig := newStallRig(t, func(cfg *Config) { cfg.Judges = judges })
	rig.wake.edit = stallOpenTask
	ids := judgingOrphanAdd(t, rig.store, judgingOrphanCount)

	rig.runner.Pass(ctx)
	if got := judges.takenUp(); len(got) != 1 || !slices.Equal(got[0], ids) {
		t.Fatalf("runs taken up by the pass = %v, want the nine once: %v", got, ids)
	}
	requireNoMisfire(t, rig.store, 0, "the pass that took up the nine judging runs")

	rig.runner.Pass(ctx)
	if got := judges.takenUp(); len(got) != 1 {
		t.Errorf("take-ups after the next pass = %v, want only the first pass's", got)
	}
	requireNoMisfire(t, rig.store, 0, "the pass after the take-up")
}

// TestJudgingOrphanStallCheckSeesAnOrphanedJudgingRun checks how the stall check counts a judging run with no judge step.
// With no judge of it under way it is not work under way, so it leaves the otherwise idle epic idle, and the check takes
// it up. While its judge's start is in flight, which stores no step, it is under way, so the epic is not idle and nothing
// is taken up. A Runner with no Judges cannot tell the two apart, so it counts the run as under way and takes up nothing.
func TestJudgingOrphanStallCheckSeesAnOrphanedJudgingRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	judges := newJudgingOrphanJudges()
	rig := newStallRig(t, func(cfg *Config) { cfg.Judges = judges })
	rig.wake.edit = stallOpenTask
	id := judgingOrphanAdd(t, rig.store, 1)[0]
	flow, err := rig.wake.EpicFlow(ctx, runEpic)
	if err != nil {
		t.Fatalf("EpicFlow: %v", err)
	}
	want := []store.UnservedRun{{
		ID: id, Item: "R1", Phase: evidence.PhaseRed, Revision: runBase, Judging: true,
	}}
	if len(flow.Underway.Evidence) != 0 || !slices.Equal(flow.Underway.Unserved, want) {
		t.Fatalf("underway evidence %q, unserved %+v; want none under way and %+v unserved", flow.Underway.Evidence,
			flow.Underway.Unserved, want)
	}

	if !stallIdle(flow, false, rig.runner.judgeHeld) {
		t.Error("stallIdle with no judge of the run under way = false, want the orphaned run not counted as work")
	}
	noJudges := &Runner{}
	if stallIdle(flow, false, noJudges.judgeHeld) {
		t.Error("stallIdle under a Runner with no Judges = true, want the judging run counted as its judge's")
	}
	judges.set(id, true)
	if stallIdle(flow, false, rig.runner.judgeHeld) {
		t.Error("stallIdle while the run's judge is starting = true, want the start counted as work under way")
	}
	rig.runner.Pass(ctx)
	if got := judges.takenUp(); len(got) != 0 {
		t.Errorf("runs taken up while the judge is starting = %v, want none", got)
	}
	requireNoMisfire(t, rig.store, 0, "a pass while the judge is starting")

	judges.set(id, false)
	rig.runner.Pass(ctx)
	if got := judges.takenUp(); len(got) != 1 || !slices.Equal(got[0], []string{id}) {
		t.Errorf("runs taken up once the judge is gone = %v, want the run once", got)
	}
	requireNoMisfire(t, rig.store, 0, "the pass that took the run up")
}

// judgingOrphanLog is a log the late-result test reads. Its writes are locked, since a drive's goroutine may log too.
type judgingOrphanLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

// Write appends p under the lock.
func (l *judgingOrphanLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n, err := l.buf.Write(p)
	if err != nil {
		return n, fmt.Errorf("write log: %w", err)
	}
	return n, nil
}

// String returns what was logged.
func (l *judgingOrphanLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// TestJudgingOrphanLateHostResultWakesItsEpic: a drive's work starts work of its own that outlives the drive under the
// drive's context, as the live epic's evidence start did with its gatherer, so its Work is owned by the drive's call. The
// drive ends done, then that work's caller stops waiting, and the Work's Result comes with no caller, for a call that has
// ended. The Result is not applied to the ended call, which keeps its outcome, and is not lost: the epic is woken to be
// decided again, and the Result, its call and why are logged.
func TestJudgingOrphanLateHostResultWakesItsEpic(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo, base := nodeRepo(t)
	s, path := openNodeStore(t)
	createDriveEpic(t, s, driveHeld, heldHost, repo, base)
	rig := newDriveRig(t, s, nil, nil)
	stopAtCleanup(t, rig.runner)
	logs := &judgingOrphanLog{}
	rig.runner.logger = slog.New(slog.NewTextHandler(logs, nil))
	keeper := newOwnerKeeper(s, func(context.Context, fleetctl.Owner, *fleetv1.Result) {
		t.Error("a Result went to the owned handler while its caller waited")
	})

	read, err := s.EpicFlow(ctx, driveHeld)
	if err != nil {
		t.Fatalf("EpicFlow: %v", err)
	}
	stops := make(chan context.CancelFunc, 1)
	stepDone := make(chan error, 1)
	started, err := rig.runner.driveHost(ctx, read, "work evidence start", func(ctx context.Context) error {
		stepCtx, stop := context.WithCancel(context.WithoutCancel(ctx))
		stops <- stop
		go func() { stepDone <- keeper.call(stepCtx) }()
		return nil
	})
	if err != nil || !started {
		t.Fatalf("driveHost = started %v, err %v, want a drive started", started, err)
	}
	id := <-keeper.queued
	waitDrive(rig.runner, driveHeld)
	if call := ownedCallRow(t, path, driveHeld, 1); call.outcome != store.HostCallDone {
		t.Fatalf("drive's call = outcome %q, want done", call.outcome)
	}
	rig.runner.takeWoken()

	// The step's caller stops waiting for its Work, so the Work's Result reaches no caller and goes to the owned handler,
	// this Runner's SettleOwned: keeper.restart forgets the caller, as the Keeper does once a caller has gone.
	stop := <-stops
	stop()
	<-stepDone
	keeper.restart(func(ctx context.Context, owner fleetctl.Owner, result *fleetv1.Result) {
		rig.runner.SettleOwned(ctx, owner, result)
	})
	if err = keeper.answer(ctx, id, okResult()); err != nil {
		t.Fatalf("answer: %v", err)
	}

	if woken := rig.runner.takeWoken(); !slices.Equal(woken, []string{driveHeld}) {
		t.Errorf("woken after the late Result = %v, want the epic woken", woken)
	}
	if call := ownedCallRow(t, path, driveHeld, 1); call.outcome != store.HostCallDone || call.detail != "" {
		t.Errorf("drive's call after the late Result = outcome %q detail %q, want it done as it ended",
			call.outcome, call.detail)
	}
	if rig.runner.busy(ctx, driveHeld) {
		t.Error("the epic has a call under way after the late Result")
	}
	logged := logs.String()
	for _, want := range []string{
		"result for a host call that had ended; its epic is decided again", "seq=1", `call="work evidence start"`,
		"outcome=done", lateResultReason,
	} {
		if !strings.Contains(logged, want) {
			t.Errorf("log = %q, want it to hold %q", logged, want)
		}
	}
}
