package enginehost

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/startctx"
	"github.com/joshsymonds/orrery/internal/store"
)

// startSpawnHost is the orrery name of the remote host the start tests drive. Its Keeper is a real fleetctl Keeper, and
// nothing takes its work until a test opens its Take.
const startSpawnHost = "b"

// startSpawnRepo and startSpawnBase are the repository and base of the epics the start tests store. The remote host is
// fake, so nothing reads them on a disk.
const (
	startSpawnRepo = "/work/repo"
	startSpawnBase = "base-1"
)

// startSpawnAnswer is the failed Result the fake host gives each Work the drive sends it. The drive's host call completes with
// this Result, and the drive's error names its detail.
const startSpawnAnswer = "the fake host answered"

// startSpawnAfter is the fake clock of the drives under test: its timers never fire, so a drive waits on its host or on its
// context, never on a wall clock.
func startSpawnAfter(time.Duration) <-chan time.Time {
	return make(chan time.Time)
}

// startSpawnNewTimer is the fake timer of the drives under test, which never fires and whose stop reports it stopped.
func startSpawnNewTimer(time.Duration) (<-chan time.Time, func() bool) {
	return make(chan time.Time), func() bool { return true }
}

// startSpawnClock is the holder.Clock of the remote host, whose waits use the same fake clock as the drives.
type startSpawnClock struct{}

// After returns a channel that never fires, as startSpawnAfter does.
func (startSpawnClock) After(d time.Duration) <-chan time.Time {
	return startSpawnAfter(d)
}

// startSpawnArrival is one host call a drive made on the remote host: its Work, and whether its context was Starting when
// it reached the Keeper.
type startSpawnArrival struct {
	work     *fleetv1.Work
	starting bool
}

// startSpawnOutcome is what the Keeper returned for one host call: the Result it gave, and the error.
type startSpawnOutcome struct {
	result *fleetv1.Result
	err    error
}

// startSpawnEvent is one thing the test observes of the first host call: the Work the remote host took, or the outcome the
// Keeper returned for the call.
type startSpawnEvent struct {
	work    *fleetv1.Work
	outcome *startSpawnOutcome
}

// startSpawnKeeper observes only the first call. The events of that call reach the test on events, unbuffered, in the order
// they are made: the Work when the host takes it, then the outcome once the Keeper returns. Each hand-off waits until the test
// reads it, unless the test has already observed the call and closed observed, when it passes at once. So a later call can
// finish without a reader during cleanup, and no responder is left blocked.
type startSpawnKeeper struct {
	fleethost.Keeper
	called   atomic.Bool
	arrived  chan startSpawnArrival
	events   chan startSpawnEvent
	observed chan struct{}
}

// newStartSpawnObserver returns a startSpawnKeeper with no Keeper, for a test that hands events to it directly.
func newStartSpawnObserver() *startSpawnKeeper {
	return &startSpawnKeeper{events: make(chan startSpawnEvent), observed: make(chan struct{})}
}

// hand passes ev to the test: it waits until the test reads ev, or until the test has observed the first call.
func (k *startSpawnKeeper) hand(ev startSpawnEvent) {
	select {
	case k.events <- ev:
	case <-k.observed:
	}
}

// CallHost reports the first arrival, hands its outcome to the test behind any Work the host takes first, and returns the
// Keeper's outcome. Later calls go straight to the Keeper.
func (k *startSpawnKeeper) CallHost(ctx context.Context, host string, work *fleetv1.Work) (*fleetv1.Result, error) {
	if k.called.Swap(true) {
		return k.Keeper.CallHost(ctx, host, work)
	}
	k.arrived <- startSpawnArrival{work: work, starting: startctx.Starting(ctx)}
	res, err := k.Keeper.CallHost(ctx, host, work)
	k.hand(startSpawnEvent{outcome: &startSpawnOutcome{result: res, err: err}})
	return res, err
}

// startSpawnRefusal is one refusal the Keeper reported: the host and the kind of the await it refused.
type startSpawnRefusal struct {
	host string
	kind string
}

// startSpawnRig is the controller side of a start test: a store, a real fleetctl Keeper over it that reports each await it
// refuses under the start context, and the remote host, a fleethost.Host whose Keeper is a startSpawnKeeper over that Keeper.
// The remote host's Take, once a test opens it, answers every Work it is sent with a failed Result until the rig's cleanup ends
// it, so the drive's later host calls complete too. The cleanup runs after the cleanups the test registers later, which close the
// drives, so a drive still on its host when the test ends is answered as it ends.
type startSpawnRig struct {
	st       *store.Store
	keeper   *fleetctl.Keeper
	refusals chan startSpawnRefusal
	calls    startSpawnKeeper
	remote   *fleethost.Host
	take     context.Context
	stopTake context.CancelFunc
	sent     sync.Once
	taken    chan error
}

// newStartSpawnRig returns a rig over a new store, whose remote host has not taken: no Take of it is open until openTake.
func newStartSpawnRig(t *testing.T) *startSpawnRig {
	t.Helper()
	rig := &startSpawnRig{
		st:       epicTestStore(t),
		refusals: make(chan startSpawnRefusal, 8),
	}
	rig.keeper = fleetctl.New(fleetctl.Config{
		Store:  rig.st,
		Now:    func() time.Time { return time.Unix(1700005000, 0) },
		Logger: slog.New(slog.DiscardHandler),
		StartAwait: func(host, kind string) {
			rig.refusals <- startSpawnRefusal{host: host, kind: kind}
		},
	})
	rig.calls = startSpawnKeeper{
		Keeper:   rig.keeper,
		arrived:  make(chan startSpawnArrival, 1),
		events:   make(chan startSpawnEvent),
		observed: make(chan struct{}),
	}
	rig.remote = fleethost.New(fleethost.Config{
		Name: startSpawnHost, Keeper: &rig.calls, Clock: startSpawnClock{}, Logger: slog.New(slog.DiscardHandler),
	})
	// The Take is not bound to t.Context, which ends before the cleanups run, so the drives a test's cleanups close are still
	// answered. endTake ends it, after those cleanups.
	rig.take, rig.stopTake = context.WithCancel(context.Background())
	t.Cleanup(func() { rig.endTake(t) })
	return rig
}

// endTake ends the Take of the remote host, if one was opened, and checks that it ended without error.
func (rig *startSpawnRig) endTake(t *testing.T) {
	t.Helper()
	rig.stopTake()
	if rig.taken != nil {
		if err := <-rig.taken; err != nil {
			t.Errorf("Take returned %v, want nil", err)
		}
	}
}

// startSpawnEpic stores epic id on the remote host, over startSpawnRepo at startSpawnBase.
func startSpawnEpic(t *testing.T, st *store.Store, id string) {
	t.Helper()
	created := time.Unix(1700000000, 0)
	if err := st.CreateEpic(t.Context(), store.ChangeRow{
		ID: id, Repository: startSpawnRepo, Base: startSpawnBase, Host: startSpawnHost, Title: "Start spawn epic",
		Intent: "Synthetic intent.", Care: "serious", Phase: "accepted", Created: created, Changed: created,
	}); err != nil {
		t.Fatalf("store CreateEpic %s: %v", id, err)
	}
}

// startSpawnKindOf names the kind of work: the kind of the host op the drive makes, as the tests expect them.
func startSpawnKindOf(work *fleetv1.Work) string {
	switch {
	case work.GetGit() != nil:
		return "git"
	case work.GetFile() != nil:
		return "file"
	case work.GetWakePane() != nil:
		return "wake_pane"
	}
	return "other"
}

// awaitArrival waits for the drive's host call to reach the Keeper, and checks that it was not Starting and is a Work of kind
// want. It is the first host call the drive makes once Resume has returned.
func (rig *startSpawnRig) awaitArrival(t *testing.T, want string) {
	t.Helper()
	arrival := <-rig.calls.arrived
	if arrival.starting {
		t.Fatalf("the drive's %s Work reached the Keeper under the start context, want it awaited for its host", want)
	}
	if got := startSpawnKindOf(arrival.work); got != want {
		t.Fatalf("the drive's first host Work is %s, want %s", got, want)
	}
}

// openTake opens the remote host's Take, which answers every Work, including during teardown.
func (rig *startSpawnRig) openTake() {
	rig.taken = make(chan error, 1)
	go func() {
		rig.taken <- rig.keeper.Take(rig.take, startSpawnHost, rig.answer)
	}()
}

// answer hands the first Work to the test before Report can unblock the caller.
func (rig *startSpawnRig) answer(resp *fleetv1.TakeResponse) error {
	work := resp.GetWork()
	rig.sent.Do(func() { rig.calls.hand(startSpawnEvent{work: work}) })
	_, err := rig.keeper.Report(rig.take, startSpawnHost, &fleetv1.ReportRequest{
		Body: &fleetv1.ReportRequest_Result{Result: &fleetv1.Result{
			Id: work.GetId(), Ok: false, Detail: startSpawnAnswer,
		}},
	})
	return err
}

// firstAnswer reads the first call's events in the order they were made: the Work the host took, then the call's outcome, or
// only the outcome when the call returned before any Work. Then it closes observed, so later hand-offs pass at once. It returns
// nil Work if the call returned before delivery.
func (k *startSpawnKeeper) firstAnswer() (*fleetv1.Work, *startSpawnOutcome) {
	defer close(k.observed)
	first := <-k.events
	if first.outcome != nil {
		return nil, first.outcome
	}
	return first.work, (<-k.events).outcome
}

// TestStartSpawnAnswerOrder checks the order the test observes the first host call's Work and outcome in, under synctest, so
// each hand-off is observed as blocked or finished by the bubble rather than by a wall clock.
func TestStartSpawnAnswerOrder(t *testing.T) {
	t.Parallel()
	t.Run("both-ready", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			k := newStartSpawnObserver()
			work := &fleetv1.Work{Id: "first"}
			answer := &startSpawnOutcome{result: &fleetv1.Result{Id: work.GetId(), Detail: startSpawnAnswer}}
			// Both hand-offs are pending before the test reads: the Work first, then the outcome.
			go k.hand(startSpawnEvent{work: work})
			synctest.Wait()
			go k.hand(startSpawnEvent{outcome: answer})
			synctest.Wait()
			got, outcome := k.firstAnswer()
			if got != work || outcome != answer {
				t.Fatalf("got (%v, %v), want delivered Work and its answer", got, outcome)
			}
			t.Logf("both-ready: observed Work %s, then its answer %s", got.GetId(), outcome.result.GetDetail())
		})
	})
	t.Run("premature-return", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			k := newStartSpawnObserver()
			work := &fleetv1.Work{Id: "late"}
			refusal := &startSpawnOutcome{err: context.Canceled}
			// The call returns before any Work: its refusal is the first event observed.
			go k.hand(startSpawnEvent{outcome: refusal})
			synctest.Wait()
			got, outcome := k.firstAnswer()
			if got != nil || outcome != refusal {
				t.Fatalf("got (%v, %v), want refusal despite later delivery", got, outcome)
			}
			// After the refusal and the observer's teardown, a later delivery passes at once: nothing waits for a reader.
			delivered := make(chan struct{})
			go func() {
				k.hand(startSpawnEvent{work: work})
				close(delivered)
			}()
			synctest.Wait()
			select {
			case <-delivered:
			default:
				t.Fatalf("a delivery after the refusal blocked with no reader")
			}
			t.Logf("premature-return: observed refusal %v, then a later delivery passed without a reader", outcome.err)
		})
	})
	t.Run("delayed-observer", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			k := newStartSpawnObserver()
			work := &fleetv1.Work{Id: "delayed"}
			result := &fleetv1.Result{Id: work.GetId(), Detail: startSpawnAnswer}
			var handed atomic.Bool
			// The responder hands its Work, then its outcome, and the observer has not read anything yet.
			go func() {
				k.hand(startSpawnEvent{work: work})
				handed.Store(true)
				k.hand(startSpawnEvent{outcome: &startSpawnOutcome{result: result}})
			}()
			synctest.Wait()
			if handed.Load() {
				t.Fatalf("the Work was handed before the observer read it")
			}
			got, outcome := k.firstAnswer()
			if got != work || outcome.result != result || outcome.err != nil {
				t.Fatalf("got (%v, %v), want the delayed Work and its answer", got, outcome)
			}
			t.Logf("delayed-observer: Work %s was held until observed, then answered %s",
				got.GetId(), outcome.result.GetDetail())
		})
	})
}

// answerFirst opens the remote host's Take, and checks that the drive's first Work is sent to the host, and that its host call
// completes with the host's answer and that no await was refused.
func (rig *startSpawnRig) answerFirst(t *testing.T) {
	t.Helper()
	rig.openTake()
	work, outcome := rig.calls.firstAnswer()
	if work == nil {
		t.Fatalf("the drive's host call returned %v before the host took it, want it awaited: it was refused", outcome)
	}
	if outcome.err != nil {
		t.Fatalf("the drive's host call failed with %v, want the host's Result", outcome.err)
	}
	if outcome.result.GetId() != work.GetId() || outcome.result.GetDetail() != startSpawnAnswer {
		t.Fatalf("the drive's host call got %v, want the host's answer to Work %s", outcome.result, work.GetId())
	}
	select {
	case refusal := <-rig.refusals:
		t.Fatalf("the Keeper refused an await %v under the start context, want none", refusal)
	default:
	}
}

// TestStartSpawnReachesHostEvidenceResume resumes a supplied evidence run whose epic lives on the remote host. Its drive reads
// the files of the run at its revision on that host, so the first host call is a git read: it reaches the Keeper, is awaited
// and not refused, and completes when the host answers.
func TestStartSpawnReachesHostEvidenceResume(t *testing.T) {
	t.Parallel()
	rig := newStartSpawnRig(t)
	startSpawnEpic(t, rig.st, evidenceRunEpic)
	item := evidence.Item{Supplied: []string{"report.txt"}, Conclusion: "the report is kept", Judge: "reviewer"}
	evidenceReadoptAdd(t, rig.st, "supplied-run", "rev-1", evidence.PhaseGreen, item)
	ev := NewEvidence(EvidenceConfig{
		Store:    rig.st,
		Steps:    &gathererTestSteps{},
		Hosts:    hostexec.Map{startSpawnHost: rig.remote.Exec()},
		StateDir: t.TempDir(),
		After:    startSpawnAfter,
		Briefs:   rig.st,
	})
	t.Cleanup(ev.Close)

	ctx, _ := startctx.Begin(t.Context())
	if err := ev.Resume(ctx); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	rig.awaitArrival(t, "git")
	rig.answerFirst(t)
}

// TestStartSpawnReachesHostGathererResume wakes an epic with a brief waiting, whose gatherer's loop reads the runners of the
// epic's base on the remote host before it starts its step. The first host call is that git read: it reaches the Keeper, is
// awaited and not refused, and completes when the host answers.
func TestStartSpawnReachesHostGathererResume(t *testing.T) {
	t.Parallel()
	rig := newStartSpawnRig(t)
	startSpawnEpic(t, rig.st, gathererTestEpic)
	gathererTestAddBrief(t, rig.st, "brief-1", startSpawnBase, []string{"/bin/sh", "-c", "cat marker"})
	g := NewGatherers(GatherersConfig{
		Store:    rig.st,
		Steps:    &gathererTestSteps{},
		Deliver:  func(context.Context, DeliverRequest) error { return nil },
		Hosts:    hostexec.Map{startSpawnHost: rig.remote.Exec()},
		Getenv:   gathererTestGetenv(t, gathererTestRoles),
		Logger:   slog.New(slog.DiscardHandler),
		After:    startSpawnAfter,
		NewTimer: startSpawnNewTimer,
	})
	t.Cleanup(g.Close)

	ctx, _ := startctx.Begin(t.Context())
	if err := g.Resume(ctx); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	rig.awaitArrival(t, "git")
	rig.answerFirst(t)
}

// TestStartSpawnReachesHostCaptureResume resumes a running capture whose epic lives on the remote host and whose runner is the
// local one. Its drive first clears the worktree the capture left under its id, which begins by inspecting that path on the
// host without following a link (ClearWorktreeLeftover), so the first host call is a file call: it reaches the Keeper, is
// awaited and not refused, and completes when the host answers.
func TestStartSpawnReachesHostCaptureResume(t *testing.T) {
	t.Parallel()
	rig := newStartSpawnRig(t)
	startSpawnEpic(t, rig.st, captureTestEpic)
	resumeTestRow(t, captureTestStore{Store: rig.st}, "capture-1", startSpawnRepo, "commit-1", resumeTestAt(1),
		[]string{"/bin/sh", "-c", "true"}, nil)
	c := NewCaptures(CapturesConfig{
		Store:        captureTestStore{Store: rig.st},
		Steps:        captureTestSteps{},
		Hosts:        hostexec.Map{startSpawnHost: rig.remote.Exec()},
		Pools:        &fakeGatePools{},
		StateDir:     t.TempDir(),
		GateStateDir: gateShortStateDir(t),
		Now:          func() time.Time { return resumeTestAt(0) },
		NewTimer:     startSpawnNewTimer,
	})
	t.Cleanup(c.Close)

	ctx, _ := startctx.Begin(t.Context())
	if err := c.Resume(ctx); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	rig.awaitArrival(t, "file")
	rig.answerFirst(t)
}

// TestStartSpawnReachesHostNodeCheckResume resumes a running check with no grant whose epic lives on the remote host. Its
// drive clears the worktree the check left under its id, which begins by inspecting that path on the host without following a
// link (ClearWorktreeLeftover), so the first host call is a file call: it reaches the Keeper, is awaited and not refused, and
// completes when the host answers.
func TestStartSpawnReachesHostNodeCheckResume(t *testing.T) {
	t.Parallel()
	rig := newStartSpawnRig(t)
	startSpawnEpic(t, rig.st, nodeCheckEpic)
	check := nodeCheckOf("rev-1", 60, "/bin/sh", "-c", "true")
	if err := rig.st.AddNodeCheck(t.Context(), check, time.Unix(1700000000, 0)); err != nil {
		t.Fatalf("store AddNodeCheck: %v", err)
	}
	checks := NewNodeChecks(NodeChecksConfig{
		Store:        rig.st,
		Hosts:        hostexec.Map{startSpawnHost: rig.remote.Exec()},
		Pools:        &fakeGatePools{},
		StateDir:     t.TempDir(),
		GateStateDir: gateShortStateDir(t),
		After:        startSpawnAfter,
	})
	t.Cleanup(checks.Close)

	ctx, _ := startctx.Begin(t.Context())
	if err := checks.Resume(ctx); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	rig.awaitArrival(t, "file")
	rig.answerFirst(t)
}

// startSpawnWardenStore is the WardenStore of the start test: its open steps are the rows it holds, and it has no command
// runs and no failure ledger.
type startSpawnWardenStore struct {
	wardenNoLedger

	steps []store.StepRow
}

// OpenSteps returns the open steps the store holds.
func (s startSpawnWardenStore) OpenSteps(context.Context) ([]store.StepRow, error) {
	return s.steps, nil
}

// CommandRuns returns no runs.
func (s startSpawnWardenStore) CommandRuns(context.Context, string, string, int) ([]store.ProcessRun, error) {
	return nil, nil
}

// AddRunRuling records no ruling, and returns no id.
func (startSpawnWardenStore) AddRunRuling(context.Context, store.RunRuling) (int64, error) {
	return 0, nil
}

// RunRulings returns no rulings.
func (startSpawnWardenStore) RunRulings(context.Context, string) ([]store.RunRuling, error) {
	return nil, nil
}

// KnownHangs returns no hang items.
func (startSpawnWardenStore) KnownHangs(context.Context, string, int) (store.HangSlice, error) {
	return store.HangSlice{}, nil
}

// startSpawnWardenOwner is the WardenOwner of the start test. Telling the owner of a host writes to the host's pane through the
// remote host, and the error the host's answer gives is sent on told.
type startSpawnWardenOwner struct {
	remote *fleethost.Host
	told   chan error
}

// Told returns no standing notice.
func (startSpawnWardenOwner) Told(context.Context, string) (WardenTold, bool) {
	return WardenTold{}, false
}

// Tell wakes the owner's pane on the remote host with text, and sends the error that the host's answer gives on told.
func (o startSpawnWardenOwner) Tell(ctx context.Context, _, _, text string) bool {
	_, err := o.remote.WakePane(ctx, "orrery", "%1", text)
	o.told <- err
	return true
}

// Clear clears nothing, since no notice stands.
func (startSpawnWardenOwner) Clear(context.Context, string, string) bool {
	return false
}

// TestStartSpawnReachesHostWardenResume resumes a warden step the store holds open for the remote host. Its drive waits for the
// step to end, and when the step returns a choice that tells the owner, the owner's pane write is the drive's first host call.
// That call reaches the Keeper, is awaited and not refused, and completes when the host answers.
func TestStartSpawnReachesHostWardenResume(t *testing.T) {
	t.Parallel()
	rig := newStartSpawnRig(t)
	steps := newWardenFakeSteps()
	owner := startSpawnWardenOwner{remote: rig.remote, told: make(chan error, 1)}
	w := NewWarden(WardenConfig{
		Broker:    &wardenFakeBroker{},
		Captures:  &wardenFakeCaptures{},
		Gatherers: &wardenFakeGatherers{},
		Owner:     owner,
		Steps:     steps,
		Store: startSpawnWardenStore{steps: []store.StepRow{
			{ID: "warden-step", Task: wardenTaskPrefix + startSpawnHost},
		}},
		HostLoad: func(context.Context, string) (node.Load, error) { return node.Load{}, nil },
		Now:      func() time.Time { return time.Unix(1700000000, 0) },
		After:    startSpawnAfter,
		Logger:   slog.New(slog.DiscardHandler),
	})
	t.Cleanup(w.Close)

	ctx, _ := startctx.Begin(t.Context())
	if err := w.Resume(ctx); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	steps.end("warden-step", wardenDoneRow(
		`{"status":"done","choice":"tell","reason":"the owner should look","cause":"queue","words":"look at the queue"}`,
	))
	rig.awaitArrival(t, "wake_pane")
	rig.answerFirst(t)
	if err := <-owner.told; err == nil || !strings.Contains(err.Error(), startSpawnAnswer) {
		t.Fatalf("the owner's pane write ended with %v, want the host's answer %q", err, startSpawnAnswer)
	}
}
