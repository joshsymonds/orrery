package enginehost

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/startctx"
	"github.com/joshsymonds/orrery/internal/store"
)

// Synthetic names of the start-spawn tests. spawnRemote is the remote host that has not yet taken, and
// spawnController is the controller's own name. The step ids name the rows the tests seed on spawnRemote.
const (
	spawnController = "synthetic-controller"
	spawnRemote     = "synthetic-remote"
	spawnSession    = "spawn-session"
	spawnLoopStep   = "spawn-loop-step"
	spawnDeadStep   = "spawn-dead-step"
	spawnStepSchema = `{"type":"object","properties":{"status":{"type":"string"}}}`
)

// callReturn is what a spawnKeeper's CallHost returned: the Result it gave, or the error it failed with.
type callReturn struct {
	result *fleetv1.Result
	err    error
}

// spawnKeeper is the Keeper a spawn test gives its host: the fleetctl Keeper itself, whose CallHost also reports each
// return on returns, so that a test sees a host-work Work complete.
type spawnKeeper struct {
	*fleetctl.Keeper
	returns chan callReturn
}

// CallHost runs the call on the fleetctl Keeper, and reports its return on returns.
func (k spawnKeeper) CallHost(ctx context.Context, host string, work *fleetv1.Work) (*fleetv1.Result, error) {
	result, err := k.Keeper.CallHost(ctx, host, work)
	k.returns <- callReturn{result: result, err: err}
	return result, err
}

// spawnRig is the controller of a start-spawn test: a store, and a fleetctl Keeper whose refused awaits are sent on
// refusals. Its fleethost Host of spawnRemote has no open Take until the test opens one (see openTake).
type spawnRig struct {
	store    *store.Store
	keeper   *fleetctl.Keeper
	host     *fleethost.Host
	refusals chan string
	returns  chan callReturn
}

// newSpawnRig returns a spawnRig over a new store, which the test's cleanup closes.
func newSpawnRig(t *testing.T) *spawnRig {
	t.Helper()
	s, _ := openStore(t)
	rig := &spawnRig{store: s, refusals: make(chan string, 16), returns: make(chan callReturn, 16)}
	rig.keeper = fleetctl.New(fleetctl.Config{
		Store: s, Hosts: []string{spawnRemote}, Now: fixedClock, After: neverFires,
		StartAwait: func(_, kind string) { rig.refusals <- kind },
	})
	rig.host = fleethost.New(fleethost.Config{
		Name: spawnRemote, Keeper: spawnKeeper{Keeper: rig.keeper, returns: rig.returns},
	})
	return rig
}

// openTake opens a Take of spawnRemote, which sends each Work of its inbox on the returned channel. The Take lasts until
// the test ends, and each Work is sent once it is queued while the Take is open.
func (r *spawnRig) openTake(t *testing.T) <-chan *fleetv1.Work {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	works := make(chan *fleetv1.Work)
	takeErr := make(chan error, 1)
	go func() {
		takeErr <- r.keeper.Take(ctx, spawnRemote, func(resp *fleetv1.TakeResponse) error {
			select {
			case works <- resp.GetWork():
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-takeErr; err != nil {
			t.Errorf("Take of %s: %v", spawnRemote, err)
		}
	})
	return works
}

// waitWork returns the first Work that the open Take sends and that match accepts. It fails the test when the controller
// refuses an await instead: a Work that the call under test queues for the host is sent to the host's Take, and a refused
// one never is.
func (r *spawnRig) waitWork(t *testing.T, works <-chan *fleetv1.Work, match func(*fleetv1.Work) bool) *fleetv1.Work {
	t.Helper()
	for {
		select {
		case work := <-works:
			if match(work) {
				return work
			}
		case kind := <-r.refusals:
			t.Fatalf("an await of %s work for %s was refused under the start context, want it queued for the host",
				kind, spawnRemote)
		}
	}
}

// answer reports the Result of work, which is ok, as the host answers it. It fails the test when the Keeper refuses
// the report.
func (r *spawnRig) answer(t *testing.T, work *fleetv1.Work) {
	t.Helper()
	res := &fleetv1.Result{Id: work.GetId(), Ok: true}
	req := &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Result{Result: res}}
	if _, err := r.keeper.Report(t.Context(), spawnRemote, req); err != nil {
		t.Fatalf("Report of %s: %v", spawnRemote, err)
	}
}

// requireReturned waits until the call of the Work whose id is id returns, and fails the test when it returns an error,
// which a call the host answered does not.
func (r *spawnRig) requireReturned(t *testing.T, id string) {
	t.Helper()
	for {
		ret := <-r.returns
		if ret.result.GetId() != id {
			continue
		}
		if ret.err != nil {
			t.Fatalf("the call of work %s returned %v after the host answered it, want its Result", id, ret.err)
		}
		return
	}
}

// requireQueued checks that the inbox of spawnRemote holds an unsettled item of kind, which no Result has settled.
func (r *spawnRig) requireQueued(t *testing.T, kind fleetv1.WorkKind) {
	t.Helper()
	items, err := r.store.UnsettledWork(t.Context(), spawnRemote)
	if err != nil {
		t.Fatalf("UnsettledWork %s: %v", spawnRemote, err)
	}
	for _, item := range items {
		if item.Kind == kind {
			return
		}
	}
	t.Fatalf("inbox of %s holds no unsettled %v work, want it queued for the host", spawnRemote, kind)
}

// anyWork matches every Work, for a call whose kind the test does not need to tell apart.
func anyWork(*fleetv1.Work) bool {
	return true
}

// TestStartSpawnReachesHostAdoption runs a Manager's Reconcile under the start context over a remote host that has not yet
// taken, with a tracked session row on it. Reconcile returns without waiting on the host. The watch that the pass starts
// adopts the row by its follow, which is queued for the host. Once the host is heard and takes work, the watch asks the host
// for its holders: that Sessions Work is queued and sent over the host's Take, and it completes when the host answers.
func TestStartSpawnReachesHostAdoption(t *testing.T) {
	t.Parallel()
	rig := newSpawnRig(t)
	writer := NewWriter(WriterConfig{Applier: rig.store})
	startRun(t, writer)
	if err := rig.store.ApplyEngine(t.Context(), []store.EngineOp{
		store.EngineAdd{ID: spawnSession, Dir: t.TempDir(), State: "working", Host: spawnRemote},
		store.EngineLaunch{ID: spawnSession},
	}, fixedClock()); err != nil {
		t.Fatalf("seed session row: %v", err)
	}
	m := newHostedManager(t, Config{
		StateDir: holderRoot(t), HostName: spawnController, Hosts: map[string]holderhost.Host{spawnRemote: rig.host},
		Writer: writer, Now: fixedClock, Store: rig.store,
	})
	t.Cleanup(m.Close)

	ctx, _ := startctx.Begin(t.Context())
	if err := m.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}

	// The host is heard, so it reads reachable, and then it takes work: its holders are asked once it is ready.
	heartbeat := &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Heartbeat{
		Heartbeat: &fleetv1.Heartbeat{Protocol: fleetctl.ProtocolVersion},
	}}
	if _, err := rig.keeper.Report(t.Context(), spawnRemote, heartbeat); err != nil {
		t.Fatalf("Report heartbeat of %s: %v", spawnRemote, err)
	}
	works := rig.openTake(t)
	sessions := rig.waitWork(t, works, func(work *fleetv1.Work) bool { return work.GetSessions() != nil })
	// The adoption's follow was queued before the holders were asked: the watch adopts the row first, and asks the
	// host only once the host is ready.
	rig.requireQueued(t, fleetv1.WorkKind_WORK_KIND_FOLLOW)
	rig.answer(t, sessions)
	rig.requireReturned(t, sessions.GetId())
}

// TestStartSpawnReachesHostStepLoop runs a Steps' Readopt and Reconcile under the start context over a remote host that has
// not yet taken, with an open step row whose gate the host grants. Reconcile starts the step's loop, which rebuilds the
// gate's grant from the host before it first checks a return. The test ends a turn with a return, so the loop asks for the
// grant: the grant is queued for the host, not refused, and it completes when the host answers.
func TestStartSpawnReachesHostStepLoop(t *testing.T) {
	t.Parallel()
	rig := newSpawnRig(t)
	writer := NewWriter(WriterConfig{Applier: rig.store})
	startRun(t, writer)
	row := store.StepAdd{
		ID: spawnLoopStep, Agent: "implementer", Prompt: "build it", Schema: spawnStepSchema, Workspace: "/work/repo",
		Owned: []string{"x"}, Gate: []string{"/bin/true"}, GateName: "unit", GateSource: "/work/repo/gates.toml",
		GateLimit: time.Minute, Host: spawnRemote,
	}
	if err := rig.store.ApplyEngine(t.Context(), []store.EngineOp{row}, fixedClock()); err != nil {
		t.Fatalf("store step %s: %v", row.ID, err)
	}
	steps := newSpawnSteps(t, rig, writer)
	adopter := &liveAdopter{live: map[string]bool{spawnLoopStep: true}, expected: map[string]StepObserver{}}
	if err := steps.Readopt(t.Context(), adopter); err != nil {
		t.Fatalf("Readopt: %v", err)
	}

	ctx, _ := startctx.Begin(t.Context())
	if err := steps.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	// The turn ends with its return, which the loop checks: the first check rebuilds the grant from the host.
	turn := session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":"done"}`)}
	adopter.observer(spawnLoopStep).Return(turn)
	works := rig.openTake(t)
	grant := rig.waitWork(t, works, anyWork)
	rig.answer(t, grant)
	rig.requireReturned(t, grant.GetId())
}

// TestStartSpawnReachesHostRestartedStepCleanup runs a Steps' Readopt and Reconcile under the start context over a remote
// host that has not yet taken, with an open read-only step row whose holder is gone. Reconcile ends the row as restarted,
// and its worktree is removed on the host after Reconcile returns. That removal is queued for the host, not refused, and
// it completes when the host answers.
func TestStartSpawnReachesHostRestartedStepCleanup(t *testing.T) {
	t.Parallel()
	rig := newSpawnRig(t)
	writer := NewWriter(WriterConfig{Applier: rig.store})
	startRun(t, writer)
	row := store.StepAdd{
		ID: spawnDeadStep, Agent: "reviewer", Prompt: "review it", Schema: spawnStepSchema, Workspace: "/work/repo",
		ReadOnly: true, Worktree: "/work/dead", Host: spawnRemote,
	}
	if err := rig.store.ApplyEngine(t.Context(), []store.EngineOp{row}, fixedClock()); err != nil {
		t.Fatalf("store step %s: %v", row.ID, err)
	}
	steps := newSpawnSteps(t, rig, writer)
	adopter := &liveAdopter{live: map[string]bool{}, expected: map[string]StepObserver{}}
	if err := steps.Readopt(t.Context(), adopter); err != nil {
		t.Fatalf("Readopt: %v", err)
	}

	ctx, _ := startctx.Begin(t.Context())
	if err := steps.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	works := rig.openTake(t)
	removal := rig.waitWork(t, works, anyWork)
	rig.answer(t, removal)
	rig.requireReturned(t, removal.GetId())
}

// newSpawnSteps returns the Steps of a start-spawn test, whose host is spawnRemote's Exec. Close ends the Steps at the
// test's end.
func newSpawnSteps(t *testing.T, rig *spawnRig, writer *Writer) *Steps {
	t.Helper()
	steps := NewSteps(StepsConfig{
		Sessions:     &stepCtlSessions{stepStartSessions: &stepStartSessions{writer: writer}},
		Store:        rig.store,
		Writer:       writer,
		Worktrees:    t.TempDir(),
		Logger:       slog.New(slog.DiscardHandler),
		GateStateDir: gateShortStateDir(t),
		Host:         spawnController,
		Hosts:        hostexec.Map{spawnRemote: rig.host.Exec()},
	})
	t.Cleanup(steps.Close)
	return steps
}
