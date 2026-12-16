package fleettransport

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// invScopes is the synthetic external edge for Runtime.Inspect. Every other
// Runtime method is unreachable from the inventory and stays nil.
type invScopes struct {
	Runtime
	observed map[string]Observation
	errs     map[string]error
}

func (s *invScopes) Inspect(_ context.Context, scope Scope) (Observation, error) {
	if err := s.errs[scope.ID]; err != nil {
		return Observation{}, err
	}
	obs, ok := s.observed[scope.ID]
	if !ok {
		return Observation{}, errors.New("scope not known to runtime")
	}
	return obs, nil
}

// invWorker is the synthetic external edge for the authenticated worker identity.
type invWorker struct{ id WorkerIdentity }

func (w invWorker) Identify(context.Context) (WorkerIdentity, error) { return w.id, nil }

func (w invWorker) Authorize(context.Context, *wire.Frame) (Policy, error) {
	return Policy{}, errors.New("not used by the inventory")
}

type invRig struct {
	t        *testing.T
	root     string
	now      time.Time
	worker   WorkerIdentity
	scopes   *invScopes
	proofs   map[string]ActivityProof
	proofErr error
}

const invHex = "ab00000000000000000000000000000000000000000000000000000000000000"

func newInvRig(t *testing.T) *invRig {
	t.Helper()
	now := activityNow()
	component := &fleetv1.FleetComponent{Version: "1", Sha256: invHex}
	return &invRig{
		t:    t,
		root: t.TempDir(),
		now:  now,
		worker: WorkerIdentity{
			Observation: fleet.Observation{
				Host:    "instance",
				Machine: &fleetv1.FleetMachine{MachineId: "machine", Incarnation: "incarnation"},
				BootID:  "boot",
				Freshness: fleet.Freshness{
					ObservedAt: now, ValidUntil: now.Add(time.Minute), Authenticated: true,
				},
			},
			Helper: component,
			Runner: component,
			AsOf:   now,
		},
		scopes: &invScopes{observed: map[string]Observation{}, errs: map[string]error{}},
		proofs: map[string]ActivityProof{
			"attempt": {ExerciseID: "exercise", OperationID: "operation"},
			"other":   {ExerciseID: "exercise", OperationID: "other-operation"},
		},
	}
}

// invFence is the complete fence of the exact target identity in activityWant().
func invFence(attempt string) *wire.Fence {
	return &wire.Fence{
		RequestId: "request", BoardId: "board", BoardGeneration: invUint(1), RulingId: "ruling",
		GrantId: "grant", LeaseId: "lease", HolderId: "holder", AttemptId: attempt,
		Machine:        &fleetv1.FleetMachine{MachineId: "machine", Incarnation: "incarnation"},
		ManifestSha256: invHex,
	}
}

func invUint(v uint64) *uint64 { return &v }

// record saves a real ownership record through the production store.
func (r *invRig) record(fence *wire.Fence, phase wire.Phase, cleanup *wire.CleanupReceipt) Scope {
	r.t.Helper()
	scope := Scope{ID: "scope-" + fence.AttemptId, Incarnation: "inc-" + fence.AttemptId}
	_, err := (ownershipFiles{r.root}).Save(r.t.Context(), ownerKey(fence), 0, Ownership{
		Plan:    Plan{Fence: fence, Manifest: &wire.Manifest{Argv: []string{"run"}}},
		Owner:   "owner-" + fence.AttemptId,
		Root:    "root-" + fence.AttemptId,
		Status:  &wire.Status{Phase: phase},
		Scope:   scope,
		Cleanup: cleanup,
	})
	if err != nil {
		r.t.Fatalf("save record: %v", err)
	}
	return scope
}

// live records one occupied scope for fence as the runtime reports it.
func (r *invRig) live(fence *wire.Fence) {
	r.t.Helper()
	scope := r.record(fence, wire.Phase_PHASE_RUNNING, nil)
	r.scopes.observed[scope.ID] = Observation{
		Scope: Scope{ID: scope.ID, Incarnation: scope.Incarnation, Fence: fence},
		State: ScopeLive,
	}
}

func (r *invRig) proof(_ context.Context, key Key) (ActivityProof, error) {
	if r.proofErr != nil {
		return ActivityProof{}, r.proofErr
	}
	return r.proofs[key.AttemptID], nil
}

func (r *invRig) inventory(t *testing.T) ActivityInventory {
	t.Helper()
	inv, err := NewActivityInventory(r.root, r.scopes, invWorker{r.worker}, r.proof)
	if err != nil {
		t.Fatalf("constructor: %v", err)
	}
	return inv
}

func (r *invRig) owner(t *testing.T, inv ActivityInventory) *ActivityOwner {
	t.Helper()
	owner, err := NewActivityOwner(r.root, "boot", 7, inv, func() time.Time { return r.now })
	if err != nil {
		t.Fatal(err)
	}
	return owner
}

func TestActivityInventoryReadsExactLiveTargetFromRealRecords(t *testing.T) {
	ctx := t.Context()
	r := newInvRig(t)
	r.live(invFence("attempt"))
	inv := r.inventory(t)

	view, err := inv.Inventory(ctx)
	if err != nil {
		t.Fatalf("inventory: %v", err)
	}
	if !view.Authenticated || !view.Complete || !view.CollectionClear ||
		!view.ObservedAt.Equal(r.now) || !view.ValidUntil.Equal(r.now.Add(time.Minute)) {
		t.Fatalf("view = %+v; want authenticated, complete, clear, with worker freshness", view)
	}
	if len(view.Running) != 1 || view.Running[0] != activityWant() {
		t.Fatalf("running = %+v; want exactly the target identity %+v", view.Running, activityWant())
	}
	lease, err := r.owner(t, inv).Acquire(ctx, activityWant())
	if err != nil || lease.Identity != activityWant() {
		t.Fatalf("acquire through real inventory = %+v, %v", lease, err)
	}
}

func TestActivityInventoryRefusesWhenTargetIsNotTheSoleCleanOccupant(t *testing.T) {
	cases := map[string]func(*invRig){
		"second live occupant": func(r *invRig) {
			r.live(invFence("other"))
		},
		"uncollected other work": func(r *invRig) {
			fence := invFence("other")
			scope := r.record(fence, wire.Phase_PHASE_AWAITING_ACK, nil)
			r.scopes.observed[scope.ID] = Observation{
				Scope: Scope{ID: scope.ID, Incarnation: scope.Incarnation, Fence: fence},
				State: ScopeExited,
				Empty: true,
			}
		},
		"target scope unknown": func(r *invRig) {
			r.live(invFence("attempt"))
			r.scopes.observed["scope-attempt"] = Observation{
				Scope: Scope{ID: "scope-attempt", Incarnation: "inc-attempt", Fence: invFence("attempt")},
				State: ScopeUnknown,
			}
		},
		"target scope not started": func(r *invRig) {
			fence := invFence("attempt")
			scope := r.record(fence, wire.Phase_PHASE_NOT_STARTED, nil)
			r.scopes.observed[scope.ID] = Observation{
				Scope: Scope{ID: scope.ID, Incarnation: scope.Incarnation, Fence: fence},
				State: ScopeNotStarted,
			}
		},
		"runtime inspect fails": func(r *invRig) {
			r.live(invFence("attempt"))
			r.scopes.errs["scope-attempt"] = errors.New("inspect unavailable")
		},
		"runtime reports another scope": func(r *invRig) {
			r.live(invFence("attempt"))
			r.scopes.observed["scope-attempt"] = Observation{
				Scope: Scope{ID: "scope-x", Incarnation: "inc-attempt", Fence: invFence("attempt")},
				State: ScopeLive,
			}
		},
		"live scope on another machine": func(r *invRig) {
			fence := invFence("attempt")
			fence.Machine = &fleetv1.FleetMachine{MachineId: "elsewhere", Incarnation: "incarnation"}
			scope := r.record(fence, wire.Phase_PHASE_RUNNING, nil)
			r.scopes.observed[scope.ID] = Observation{
				Scope: Scope{ID: scope.ID, Incarnation: scope.Incarnation, Fence: fence},
				State: ScopeLive,
			}
		},
		"proof read fails": func(r *invRig) {
			r.live(invFence("attempt"))
			r.proofErr = errors.New("signed lookup unavailable")
		},
		"proof names no operation": func(r *invRig) {
			r.live(invFence("attempt"))
			r.proofs["attempt"] = ActivityProof{ExerciseID: "exercise"}
		},
		"unauthenticated worker": func(r *invRig) {
			r.live(invFence("attempt"))
			r.worker.Observation.Freshness.Authenticated = false
		},
		"stale worker reading": func(r *invRig) {
			r.live(invFence("attempt"))
			r.worker.Observation.Freshness.ValidUntil = r.now.Add(-time.Second)
		},
		"unreadable ownership record": func(r *invRig) {
			r.live(invFence("attempt"))
			if err := os.WriteFile(filepath.Join(r.root, "ownership-garbage"), []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			r := newInvRig(t)
			setup(r)
			inv := r.inventory(t)
			if _, err := r.owner(t, inv).Acquire(ctx, activityWant()); !errors.Is(err, ErrActivityRefused) {
				t.Fatalf("acquire = %v; want refused", err)
			}
		})
	}
}

func TestActivityInventoryTerminalRecordsDoNotBlockTheTarget(t *testing.T) {
	ctx := t.Context()
	r := newInvRig(t)
	r.live(invFence("attempt"))
	cleaned := &wire.CleanupReceipt{
		CleanupId: "owner-other", ScopeEmpty: true, WorkspaceRemoved: true,
		SpoolRemoved: true, BusyReleased: true, Completed: timestamppb.New(r.now.Add(-time.Hour)),
	}
	r.record(invFence("other"), wire.Phase_PHASE_CLEANED, cleaned)

	view, err := r.inventory(t).Inventory(ctx)
	if err != nil || !view.CollectionClear || len(view.Running) != 1 || view.Running[0] != activityWant() {
		t.Fatalf("view = %+v, %v; want the finished record ignored", view, err)
	}
}

func TestActivityInventoryConstructorRequiresEveryEdge(t *testing.T) {
	r := newInvRig(t)
	worker := invWorker{r.worker}
	if _, err := NewActivityInventory("", r.scopes, worker, r.proof); err == nil {
		t.Fatal("empty root accepted")
	}
	if _, err := NewActivityInventory(r.root, nil, worker, r.proof); err == nil {
		t.Fatal("nil runtime accepted")
	}
	if _, err := NewActivityInventory(r.root, r.scopes, nil, r.proof); err == nil {
		t.Fatal("nil worker authority accepted")
	}
	if _, err := NewActivityInventory(r.root, r.scopes, worker, nil); err == nil {
		t.Fatal("nil proof intent accepted")
	}
}

func TestActivityInventoryConcurrentAcquireYieldsOneLease(t *testing.T) {
	ctx := t.Context()
	r := newInvRig(t)
	r.live(invFence("attempt"))
	inv := r.inventory(t)
	const racers = 4
	var wg sync.WaitGroup
	var mu sync.Mutex
	granted := 0
	owners := make([]*ActivityOwner, racers)
	for i := range owners {
		owners[i] = r.owner(t, inv)
	}
	for _, owner := range owners {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := owner.Acquire(ctx, activityWant()); err == nil {
				mu.Lock()
				granted++
				mu.Unlock()
			} else if !errors.Is(err, ErrActivityRefused) {
				t.Errorf("racing acquire = %v; want refused or granted", err)
			}
		}()
	}
	wg.Wait()
	if granted != 1 {
		t.Fatalf("granted %d leases for one exact target; want exactly 1", granted)
	}
}
