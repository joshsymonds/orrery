package enginehost

import (
	"context"
	"fmt"
	"sync"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

// FleetCompletionFactory supplies FleetFactories.Completion. Construction selects the
// settlement authority but does not inspect or contact a worker.
func FleetCompletionFactory() func(context.Context, FleetAdapters, *grants.Broker) (FleetRecovery, error) {
	return func(_ context.Context, ports FleetAdapters, broker *grants.Broker) (FleetRecovery, error) {
		if ports.Store == nil || broker == nil {
			return nil, fleet.ErrRulingsUnavailable
		}
		if err := broker.JoinFleet(); err != nil {
			return nil, fmt.Errorf("join broker: %w", err)
		}
		return &fleetRecovery{Broker: broker, db: ports.Store}, nil
	}
}

type fleetRecovery struct {
	*grants.Broker
	db       *store.Store
	cancel   context.CancelFunc
	watchers sync.WaitGroup
}

// CloseRecovery drains only local subscriptions. Cancel is never sent as
// part of shutting down the controller.
func (r *fleetRecovery) CloseRecovery() {
	if r.cancel != nil {
		r.cancel()
	}
	r.watchers.Wait()
}

// Restore inventories private custody *including tombstones* before allowing
// any network work. A granted attempt missing private state stays charged;
// neither that absence nor a failed connection proves it never ran.
func (r *fleetRecovery) Restore(ctx context.Context, controller fleettransport.RecoverableController) error {
	if r.cancel != nil || missingFleetPort(controller) {
		return fleet.ErrRulingsUnavailable
	}
	executor, ok := controller.(interface {
		BindCompletion(fleettransport.Completion) error
	})
	if !ok {
		return fleet.ErrRulingsUnavailable
	}
	if err := executor.BindCompletion(r.Broker); err != nil {
		return fmt.Errorf("join executor: %w", err)
	}
	keys, err := controller.Pending(ctx)
	if err != nil {
		return fmt.Errorf("list private attempts: %w", err)
	}
	state, err := r.db.RestoreFleet(ctx)
	if err != nil {
		return fmt.Errorf("read durable owners: %w", err)
	}
	if err = r.ReconcileClients(ctx); err != nil {
		return fmt.Errorf("restore client grants: %w", err)
	}
	var pending []fleettransport.Key
	for _, key := range keys {
		report, readErr := controller.ReadReceipt(ctx, key)
		if readErr != nil {
			return fmt.Errorf("recover attempt custody: %w", readErr)
		}
		if !knownIntent(state, key, report) {
			return fleet.ErrStaleRuling
		}
		if report.Disposed() {
			if observeErr := r.ObserveFleet(ctx, report); observeErr != nil {
				return fmt.Errorf("restore fleet disposition: %w", observeErr)
			}
		} else {
			pending = append(pending, key)
		}
	}
	watch, cancel := context.WithCancel(ctx)
	r.cancel = cancel
	for _, key := range pending {
		r.watchers.Go(func() { r.watch(watch, controller, key) })
	}
	return nil
}

func knownIntent(state store.FleetRestore, key fleettransport.Key, report fleettransport.Report) bool {
	fence := report.Fence
	if key.RequestID != fence.GetRequestId() || key.AttemptID != fence.GetAttemptId() {
		return false
	}
	for _, history := range state.Histories {
		if history.Request.RequestId == key.RequestID {
			owner := fleet.AttemptFence{LeaseID: fence.LeaseId, AttemptID: key.AttemptID}
			return fleettransport.MatchesGrant(fence, fleettransport.GrantAt(history, owner)) &&
				(report.Disposed() || chargedIntent(state, history, key))
		}
	}
	return false
}

func chargedIntent(state store.FleetRestore, h fleet.History, key fleettransport.Key) bool {
	if owner, _ := store.FleetOwner(h); owner.AttemptID == key.AttemptID {
		return true
	}
	for _, entry := range state.Queue {
		if entry.Version.RequestID == key.RequestID && entry.PreviousAttemptID == key.AttemptID {
			return entry.State == store.FleetCleaning || entry.State == store.FleetUncertain
		}
	}
	return false
}

func (r *fleetRecovery) watch(ctx context.Context, c fleettransport.RecoverableController, key fleettransport.Key) {
	report, err := c.Reconcile(ctx, key, nil)
	if ctx.Err() != nil {
		return
	}
	if err == nil {
		err = r.ObserveFleet(ctx, report)
	}
	if err != nil {
		r.ReconcileFailure(ctx, key)
	}
}

// Reoffer resolves only an exact request/grant pair. Never infer permission
// from a cause, a change of host, a missing process, or a missing intent.
func (r *fleetRecovery) Reoffer(ctx context.Context, retry FleetRetry) (fleet.AttemptFence, error) {
	state, err := r.db.RestoreFleet(ctx)
	if err != nil {
		return fleet.AttemptFence{}, fmt.Errorf("read predecessor: %w", err)
	}
	for _, claim := range state.Claims {
		owner := claim.Attempt
		if owner.RequestID != retry.RequestID || owner.GrantID != retry.GrantID {
			continue
		}
		if retry.Attempt != (fleet.AttemptFence{}) && !grants.SameFleetAttempt(retry.Attempt, owner) {
			break
		}
		previous, checkErr := r.SafePredecessor(ctx, owner)
		if checkErr != nil {
			return fleet.AttemptFence{}, fmt.Errorf("verify predecessor: %w", checkErr)
		}
		return previous, nil
	}
	return fleet.AttemptFence{}, fleet.ErrStaleRuling
}
