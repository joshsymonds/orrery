package fleettransport

import (
	"context"
	"fmt"

	"google.golang.org/protobuf/proto"
)

// ActivityProof is the authenticated proof binding of one attempt. The worker
// never derives it from local files; it arrives only through ProofIntent.
type ActivityProof struct {
	ExerciseID, OperationID string
}

// ProofIntent reads the authenticated proof binding for the attempt named by a
// locally observed key. An error refuses the reading.
type ProofIntent func(context.Context, Key) (ActivityProof, error)

// ActivityInventoryReader is the concrete reader NewActivityInventory returns. It
// implements ActivityInventory and is exported so the constructor's result is
// not an interface.
type ActivityInventoryReader struct {
	root    string
	runtime Runtime
	worker  WorkerAuthority
	proof   ProofIntent
}

// NewActivityInventory reads this destination's own activity from the private
// root's ownership records and from the runtime's inspection of each scope.
// Every argument is required. It is meant to run under ActivityOwner's locks.
func NewActivityInventory(
	root string,
	runtime Runtime,
	worker WorkerAuthority,
	proof ProofIntent,
) (*ActivityInventoryReader, error) {
	if root == "" || runtime == nil || worker == nil || proof == nil {
		return nil, ErrActivityRefused
	}
	return &ActivityInventoryReader{root: root, runtime: runtime, worker: worker, proof: proof}, nil
}

// Inventory returns the destination's reading. Freshness is exactly the worker
// identity's authenticated observation. Any failed read returns an error, so
// the owner refuses rather than treating the destination as empty.
func (a *ActivityInventoryReader) Inventory(ctx context.Context) (ActivityView, error) {
	if a == nil || ctx.Err() != nil {
		return ActivityView{}, ErrActivityRefused
	}
	id, err := identifyWorker(ctx, a.worker)
	if err != nil {
		return ActivityView{}, err
	}
	store := ownershipFiles{a.root}
	keys, err := store.List(ctx)
	if err != nil {
		return ActivityView{}, err
	}
	fresh := id.Observation.Freshness
	view := ActivityView{
		Complete: true, CollectionClear: true,
		Authenticated: fresh.Authenticated, ObservedAt: fresh.ObservedAt, ValidUntil: fresh.ValidUntil,
	}
	var recorded Ownership
	for _, key := range keys {
		recorded, _, err = store.Load(ctx, key)
		if err != nil {
			return ActivityView{}, err
		}
		if recorded.Cleanup != nil {
			// Cleaned and collected: nothing is running and nothing is left to collect.
			continue
		}
		err = a.fold(ctx, &view, id, recorded)
		if err != nil {
			return ActivityView{}, err
		}
	}
	return view, nil
}

// fold classifies one unfinished record. Only a live occupied scope on the
// current worker counts as running, and only with its authenticated proof. Any
// other unfinished record is work that is not known to be finished or collected,
// so it clears CollectionClear. An unknown or unmatched scope clears Complete.
func (a *ActivityInventoryReader) fold(
	ctx context.Context,
	view *ActivityView,
	id WorkerIdentity,
	recorded Ownership,
) error {
	scope := recorded.Scope
	if scope.ID == "" {
		view.CollectionClear = false
		return nil
	}
	observed, err := a.runtime.Inspect(ctx, scope)
	if err != nil {
		return fmt.Errorf("inspect scope: %w", err)
	}
	if observed.TimedOut || observed.State == ScopeUnknown || !sameScope(observed.Scope, scope) {
		view.Complete = false
		return nil
	}
	live := observed.State == ScopeLive && !observed.Empty
	if !live {
		view.CollectionClear = false
		return nil
	}
	if !proto.Equal(recorded.Plan.Fence.GetMachine(), id.Observation.Machine) {
		view.CollectionClear = false
		return nil
	}
	identity, err := a.identity(ctx, id, recorded)
	if err != nil {
		return err
	}
	if !identity.Complete() {
		view.Complete = false
		return nil
	}
	view.Running = append(view.Running, identity)
	return nil
}

// identity assembles the exact target identity. The fence supplies the request,
// grant, lease, holder, attempt and machine; the worker supplies the instance,
// which is its name. Exercise and operation come only from the proof intent.
func (a *ActivityInventoryReader) identity(
	ctx context.Context,
	id WorkerIdentity,
	recorded Ownership,
) (ActivityIdentity, error) {
	fence := recorded.Plan.Fence
	proof, err := a.proof(ctx, ownerKey(fence))
	if err != nil {
		return ActivityIdentity{}, err
	}
	return ActivityIdentity{
		ExerciseID:          proof.ExerciseID,
		RequestID:           fence.GetRequestId(),
		GrantID:             fence.GetGrantId(),
		LeaseID:             fence.GetLeaseId(),
		HolderID:            fence.GetHolderId(),
		AttemptID:           fence.GetAttemptId(),
		MachineID:           fence.GetMachine().GetMachineId(),
		ProviderIncarnation: fence.GetMachine().GetIncarnation(),
		InstanceID:          id.Observation.Host,
		OperationID:         proof.OperationID,
	}, nil
}
