package interpret

import (
	"context"

	"github.com/joshsymonds/orrery/internal/store/pgtest"

	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// ownerKeeper is the Keeper of the owner tests, a fake of the controller's. A call stores its host-work item in the
// store, owned by the row its ctx carries (fleetctl.OwnerOf), and waits for the item's Result. answer settles an item
// the way the Keeper does: a Result goes to the call that waits on its item, and one that no call waits on goes to
// owned, with the item's owner. restart is what a restart of orreryd does to the Keeper: the calls that waited are
// gone, and each Result from then on goes to the restarted flow's handler.
type ownerKeeper struct {
	store  *store.Store
	queued chan int64

	mu      sync.Mutex
	waiters map[int64]chan *fleetv1.Result
	owned   func(ctx context.Context, owner fleetctl.Owner, result *fleetv1.Result)
}

// newOwnerKeeper returns an ownerKeeper over s, whose Results that no call waits on go to owned. Each item a call
// queues is sent on queued, by its id.
func newOwnerKeeper(
	s *store.Store, owned func(ctx context.Context, owner fleetctl.Owner, result *fleetv1.Result),
) *ownerKeeper {
	return &ownerKeeper{
		store:   s,
		queued:  make(chan int64, 16),
		waiters: make(map[int64]chan *fleetv1.Result),
		owned:   owned,
	}
}

// call queues a gate launch on the held host, owned by the row ctx carries, and waits until a Result settles the item, or
// until ctx ends, which returns the cause of ctx. The item stores the kind's name as its Work, since the owner tests read
// no Work.
func (k *ownerKeeper) call(ctx context.Context) error {
	owner, _ := fleetctl.OwnerOf(ctx)
	kind := fleetv1.WorkKind_WORK_KIND_GATE_LAUNCH
	k.mu.Lock()
	id, err := k.store.QueueWork(
		ctx, heldHost, kind, store.WorkOwner{Epic: owner.Epic, Seq: owner.Seq}, []byte(kind.String()), runClock(),
	)
	if err != nil {
		k.mu.Unlock()
		return fmt.Errorf("queue %s on %s: %w", kind, heldHost, err)
	}
	waiter := make(chan *fleetv1.Result, 1)
	k.waiters[id] = waiter
	k.mu.Unlock()
	k.queued <- id
	select {
	case <-waiter:
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

// answer settles the unsettled item id of the held host with result. The Result goes to the call that waits on the item,
// or, when no call waits since its process went, to the owned handler with the item's owner. It fails when the held host
// holds no unsettled item id.
func (k *ownerKeeper) answer(ctx context.Context, id int64, result *fleetv1.Result) error {
	host := heldHost
	items, err := k.store.UnsettledWork(ctx, host)
	if err != nil {
		return fmt.Errorf("list work of %s: %w", host, err)
	}
	var item store.InboxItem
	found := false
	for _, unsettled := range items {
		if unsettled.ID == id {
			item, found = unsettled, true
		}
	}
	if !found {
		return fmt.Errorf("item %d of %s is not unsettled", id, host)
	}
	body, err := proto.Marshal(result)
	if err != nil {
		return fmt.Errorf("marshal result %d: %w", id, err)
	}
	settled, err := k.store.SettleWork(ctx, host, id, body, runClock())
	if err != nil {
		return fmt.Errorf("settle work %d of %s: %w", id, host, err)
	}
	if !settled {
		return fmt.Errorf("item %d of %s was settled already", id, host)
	}
	k.mu.Lock()
	waiter, waiting := k.waiters[id]
	delete(k.waiters, id)
	owned := k.owned
	k.mu.Unlock()
	if waiting {
		waiter <- result
		return nil
	}
	owned(ctx, fleetctl.Owner{Epic: item.Owner.Epic, Seq: item.Owner.Seq}, result)
	return nil
}

// restart is what a restart of orreryd does to the Keeper: the calls that waited on its items are gone, and each Result
// from now on goes to owned, the restarted flow's SettleOwned.
func (k *ownerKeeper) restart(owned func(ctx context.Context, owner fleetctl.Owner, result *fleetv1.Result)) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.waiters = make(map[int64]chan *fleetv1.Result)
	k.owned = owned
}

// waiting returns how many calls wait on an item of the keeper.
func (k *ownerKeeper) waiting() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.waiters)
}

// okResult is the Result of a host-work item that succeeded.
func okResult() *fleetv1.Result {
	return &fleetv1.Result{Ok: true}
}

// stopAtCleanup stops r's drives when the test ends, so a call the test left waiting on the keeper ends with it.
func stopAtCleanup(t *testing.T, r *Runner) {
	t.Helper()
	t.Cleanup(r.stopDrives)
}

// startOwnerWork starts the drive of driveHeld's gate call on r, whose work queues an item on keeper and waits for its
// Result, as a work action of the held epic does.
func startOwnerWork(t *testing.T, r *Runner, s *store.Store, keeper *ownerKeeper) {
	t.Helper()
	read, err := s.EpicFlow(t.Context(), driveHeld)
	if err != nil {
		t.Fatalf("EpicFlow: %v", err)
	}
	started, err := r.driveHost(t.Context(), read, "work gate prepare", func(ctx context.Context) error {
		return keeper.call(ctx)
	})
	if err != nil || !started {
		t.Fatalf("driveHost = started %v, err %v, want a drive started", started, err)
	}
}

// restartRig is what a restart of orreryd leaves: a Runner over s whose start has run, as Run runs it, and whose
// keeper's Results settle through its SettleOwned. The test's cleanup stops its drives.
func restartRig(t *testing.T, s *store.Store, keeper *ownerKeeper) *driveRig {
	t.Helper()
	rig := newDriveRig(t, s, nil, nil)
	stopAtCleanup(t, rig.runner)
	rig.runner.endOrphanedCalls(t.Context())
	keeper.restart(func(ctx context.Context, owner fleetctl.Owner, result *fleetv1.Result) {
		rig.runner.SettleOwned(ctx, owner, result)
	})
	return rig
}

// ownedCall is the row of one host call the owner tests read back from the store file: its outcome, its detail and the
// Result it kept.
type ownedCall struct {
	outcome, detail string
	result          []byte
}

// ownedCallRow reads the host call seq of epic from the store file at path, under way or ended.
func ownedCallRow(t *testing.T, path, epic string, seq int64) ownedCall {
	t.Helper()
	db, err := pgtest.Open(t, path)
	if err != nil {
		t.Fatalf("open store file: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Errorf("close store file: %v", err)
		}
	}()
	var call ownedCall
	const query = "SELECT outcome, detail, result FROM epic_host_calls WHERE epic = $1 AND seq = $2"
	row := db.QueryRowContext(t.Context(), query, epic, seq)
	if err = row.Scan(&call.outcome, &call.detail, &call.result); err != nil {
		t.Fatalf("read host call %d of %s: %v", seq, epic, err)
	}
	return call
}

// TestResultWakesOwnerDriveWorkIsOwned: the Work a drive queues is stored owned by the drive's call row, and the drive
// holds no goroutine on the host beyond its own: the one call that waits for the Result is the drive's.
func TestResultWakesOwnerDriveWorkIsOwned(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo, base := nodeRepo(t)
	s, _ := openNodeStore(t)
	createDriveEpic(t, s, driveHeld, heldHost, repo, base)
	rig := newDriveRig(t, s, nil, nil)
	stopAtCleanup(t, rig.runner)
	keeper := newOwnerKeeper(s, func(context.Context, fleetctl.Owner, *fleetv1.Result) {
		t.Error("a Result the drive waits for went to the owned handler, want the drive to take it")
	})
	startOwnerWork(t, rig.runner, s, keeper)

	id := <-keeper.queued
	call, open, err := s.OpenHostCall(ctx, driveHeld)
	if err != nil || !open {
		t.Fatalf("OpenHostCall = open %v, err %v, want the drive's call under way", open, err)
	}
	items, err := s.UnsettledWork(ctx, heldHost)
	if err != nil {
		t.Fatalf("UnsettledWork: %v", err)
	}
	if want := (store.WorkOwner{Epic: driveHeld, Seq: call.Seq}); len(items) != 1 || items[0].ID != id ||
		items[0].Owner != want {
		t.Fatalf("unsettled work = %+v, want the drive's one item owned by call %d", items, call.Seq)
	}
	if n := keeper.waiting(); n != 1 {
		t.Errorf("calls waiting on the host = %d, want the drive's own one", n)
	}
	if err = keeper.answer(ctx, id, okResult()); err != nil {
		t.Fatalf("answer: %v", err)
	}
	waitDrive(rig.runner, driveHeld)
}

// epicHostCallSeqs returns the seqs of every host call row of epic in the store file at path, under way or ended, in
// seq order.
func epicHostCallSeqs(t *testing.T, path, epic string) []int64 {
	t.Helper()
	db, err := pgtest.Open(t, path)
	if err != nil {
		t.Fatalf("open store file: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Errorf("close store file: %v", err)
		}
	}()
	rows, err := db.QueryContext(t.Context(), "SELECT seq FROM epic_host_calls WHERE epic = $1 ORDER BY seq", epic)
	if err != nil {
		t.Fatalf("query host calls of %s: %v", epic, err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			t.Errorf("close rows: %v", err)
		}
	}()
	var seqs []int64
	for rows.Next() {
		var seq int64
		if err = rows.Scan(&seq); err != nil {
			t.Fatalf("scan host call: %v", err)
		}
		seqs = append(seqs, seq)
	}
	if err = rows.Err(); err != nil {
		t.Fatalf("read host calls: %v", err)
	}
	return seqs
}

// TestResultWakesOwnerDriveRowSurvivesRestart: a call that owns an unsettled Work stays under way across a restart, and
// so stands for its epic's drive: the restarted Runner's held pass and driveHost start no second drive for the held
// epic.
func TestResultWakesOwnerDriveRowSurvivesRestart(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, path := openNodeStore(t)
	heldStartWorld(t, s, heldStartPredecessor)
	heldStartRelease(t, s, heldStartPredecessor)
	// A previous orreryd started the held start's call and queued its Work, whose Result has not come.
	seq, err := s.StartHostCall(ctx, store.HostCall{Epic: heldStartEpic, Call: "held start"}, runClock())
	if err != nil {
		t.Fatalf("StartHostCall: %v", err)
	}
	if _, err = s.QueueWork(
		ctx, "", fleetv1.WorkKind_WORK_KIND_GATE_LAUNCH, store.WorkOwner{Epic: heldStartEpic, Seq: seq},
		[]byte("held start"), runClock(),
	); err != nil {
		t.Fatalf("QueueWork: %v", err)
	}

	// orreryd restarts: a new Runner starts over the same store, and its start ends the calls that own no Work.
	origin := &heldOrigin{commit: heldStartCommit}
	restarted := New(Config{
		Store: s, Planner: &fakePlanner{}, Builder: &fakeBuilder{}, Now: runClock, OriginHead: origin.OriginHead,
	})
	t.Cleanup(func() {
		restarted.stopDrives()
		waitDrives(restarted)
	})
	restarted.endOrphanedCalls(ctx)
	if call := ownedCallRow(t, path, heldStartEpic, seq); call.outcome != "" {
		t.Fatalf("held start's call after the restart = outcome %q, want it under way", call.outcome)
	}

	// The held pass starts the held epic only through its drive, which the call under way stands for.
	restarted.passDrives(ctx)
	if got := epicHostCallSeqs(t, path, heldStartEpic); !slices.Equal(got, []int64{seq}) {
		t.Errorf("host calls of the held epic after the held pass = %v, want the held start's call %d alone", got, seq)
	}

	// The flow walk's drive, driveHost, is refused the same way: it starts nothing and stores no row.
	flow, err := s.EpicFlow(ctx, heldStartEpic)
	if err != nil {
		t.Fatalf("EpicFlow: %v", err)
	}
	started, err := restarted.driveHost(ctx, flow, "work gate prepare", func(context.Context) error { return nil })
	if err != nil || started {
		t.Errorf("driveHost = started %v, err %v, want not started while the held start's call is under way",
			started, err)
	}
	if got := epicHostCallSeqs(t, path, heldStartEpic); !slices.Equal(got, []int64{seq}) {
		t.Errorf("host calls of the held epic after driveHost = %v, want the held start's call %d alone", got, seq)
	}
}

// TestResultWakesOwnerResultAfterRestartEndsRow: a Result that settles a Work whose drive went with a restart ends the
// Work's call, done with the Result when it is ok and failed with its detail otherwise, and wakes the epic.
func TestResultWakesOwnerResultAfterRestartEndsRow(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		result  *fleetv1.Result
		outcome string
		detail  string
	}{
		{name: "ok", result: okResult(), outcome: store.HostCallDone},
		{
			name:    "failed",
			result:  &fleetv1.Result{Detail: "the gate refused"},
			outcome: store.HostCallFailed,
			detail:  "the gate refused",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			repo, base := nodeRepo(t)
			s, path := openNodeStore(t)
			createDriveEpic(t, s, driveHeld, heldHost, repo, base)
			keeper := newOwnerKeeper(s, nil)
			first := newDriveRig(t, s, nil, nil)
			stopAtCleanup(t, first.runner)
			startOwnerWork(t, first.runner, s, keeper)
			id := <-keeper.queued

			restarted := restartRig(t, s, keeper)
			if err := keeper.answer(ctx, id, tc.result); err != nil {
				t.Fatalf("answer: %v", err)
			}

			call := ownedCallRow(t, path, driveHeld, 1)
			if call.outcome != tc.outcome || call.detail != tc.detail {
				t.Errorf("host call = outcome %q detail %q, want outcome %q detail %q",
					call.outcome, call.detail, tc.outcome, tc.detail)
			}
			kept := &fleetv1.Result{}
			if err := proto.Unmarshal(call.result, kept); err != nil || !proto.Equal(kept, tc.result) {
				t.Errorf("host call kept result %v (err %v), want %v", kept, err, tc.result)
			}
			if woken := restarted.runner.takeWoken(); !slices.Contains(woken, driveHeld) {
				t.Errorf("woken after the Result = %v, want the epic woken", woken)
			}
			if restarted.runner.busy(ctx, driveHeld) {
				t.Error("the epic has a call under way after its Result ended the call")
			}
		})
	}
}

// TestResultWakesOwnerReadRowAfterRestartReadsAgain: a Result that settles a read's Work after a restart ends the
// read's call failed, since the read's answer was lost, and the next read of the key starts the read again.
func TestResultWakesOwnerReadRowAfterRestartReadsAgain(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo, base := nodeRepo(t)
	s, path := openNodeStore(t)
	createDriveEpic(t, s, driveHeld, heldHost, repo, base)
	epic, err := s.Epic(ctx, driveHeld)
	if err != nil {
		t.Fatalf("Epic: %v", err)
	}
	const (
		call = "stranded tasks"
		key  = "stranded tasks"
	)
	keeper := newOwnerKeeper(s, nil)
	read := func(ctx context.Context, _ hostexec.Host) ([]byte, error) {
		if err := keeper.call(ctx); err != nil {
			return nil, err
		}
		return []byte("read answer"), nil
	}
	first := newDriveRig(t, s, nil, nil)
	stopAtCleanup(t, first.runner)
	if _, ready, err := first.runner.hostRead(ctx, epic, call, key, read); err != nil || ready {
		t.Fatalf("hostRead = ready %v, err %v, want the read started and not ready", ready, err)
	}
	id := <-keeper.queued

	restarted := restartRig(t, s, keeper)
	if err = keeper.answer(ctx, id, okResult()); err != nil {
		t.Fatalf("answer: %v", err)
	}
	lost := ownedCallRow(t, path, driveHeld, 1)
	if lost.outcome != store.HostCallFailed || lost.detail != readAnswerLostDetail {
		t.Errorf("read call = outcome %q detail %q, want failed with %q",
			lost.outcome, lost.detail, readAnswerLostDetail)
	}
	if _, ready, err := restarted.runner.hostRead(ctx, epic, call, key, read); err != nil || ready {
		t.Fatalf("hostRead after the lost answer = ready %v, err %v, want the read started again", ready, err)
	}
	id = <-keeper.queued
	if err = keeper.answer(ctx, id, okResult()); err != nil {
		t.Fatalf("answer of the new read: %v", err)
	}
	waitDrive(restarted.runner, driveHeld)
	result, ready, err := restarted.runner.hostRead(ctx, epic, call, key, read)
	if err != nil || !ready || string(result) != "read answer" {
		t.Errorf("hostRead after the new read = %q ready %v, err %v, want the new read's answer", result, ready, err)
	}
}

// TestResultWakesOwnerOffPassOwnerTakesResult: a gate's host call whose drive is off the pass waits for its Result
// without holding another epic's pass, and the drive takes the Result itself, so nothing reaches the owned handler.
func TestResultWakesOwnerOffPassOwnerTakesResult(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo, base := nodeRepo(t)
	s, path := openNodeStore(t)
	createDriveEpic(t, s, driveHeld, heldHost, repo, base)
	createDriveEpic(t, s, driveFlowB, "", repo, base)
	var ownedCalls atomic.Int32
	keeper := newOwnerKeeper(s, func(context.Context, fleetctl.Owner, *fleetv1.Result) {
		ownedCalls.Add(1)
	})
	rig := newDriveRig(t, s, nil, nil)
	stopAtCleanup(t, rig.runner)
	startOwnerWork(t, rig.runner, s, keeper)
	id := <-keeper.queued

	// The held epic's call waits on its Result, and the passes go on to the other epic: its flow starts its check.
	rig.pass(ctx, driveFlowB)
	rig.pass(ctx, driveFlowB)
	if checks := rig.checks.checksOf(driveFlowB); len(checks) != 1 || checks[0].Path != "lint" {
		t.Errorf("checks of the other epic = %+v, want the lint check its flow starts while the held call waits",
			checks)
	}
	if n := keeper.waiting(); n != 1 {
		t.Errorf("calls waiting on the host = %d, want the held epic's one", n)
	}

	if err := keeper.answer(ctx, id, okResult()); err != nil {
		t.Fatalf("answer: %v", err)
	}
	waitDrive(rig.runner, driveHeld)
	if n := ownedCalls.Load(); n != 0 {
		t.Errorf("Results to the owned handler = %d, want none: the drive takes its own", n)
	}
	if call := ownedCallRow(t, path, driveHeld, 1); call.outcome != store.HostCallDone {
		t.Errorf("held epic's call = outcome %q, want done with the drive's Result", call.outcome)
	}
}
