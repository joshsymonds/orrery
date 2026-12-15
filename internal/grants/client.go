package grants

import (
	"context"
	"fmt"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"

	"github.com/joshsymonds/orrery/internal/fleet"
)

// ClientGrant pairs restored custody with the complete committed attempt.
// Resolve from the journal, never from a completion message.
type ClientGrant struct {
	Lease fleet.ClientLease
	Use   fleet.Use
}

// ClientState describes the last authenticated process observation.
type ClientState uint8

// ClientUncertain retains custody until positive evidence arrives.
const (
	ClientUncertain ClientState = iota
	ClientRunning
	ClientExited
	ClientStopped
)

// ClientObservation is independently authenticated against the exact grant.
// Only positive terminal evidence permits settlement.
type ClientObservation struct {
	Grant         ClientGrant
	State         ClientState
	ObservationID string
	ExitCode      int
}

// ClientLifecycle binds the negotiated transitions to this broker.
type ClientLifecycle struct {
	Ready             <-chan struct{}
	Register, Confirm func(context.Context, fleet.ClientAdmission, ClientGrant) error
	Acknowledge       func(context.Context, ClientObservation) error
}

// Complete requires all transitions before negotiation.
func (l *ClientLifecycle) Complete() bool {
	return l != nil && l.Register != nil && l.Confirm != nil && l.Acknowledge != nil
}

// ClientCustody observes existing grants only. Terminal consumes a separate
// authenticated event in ctx. Reconcile may run without a live stream.
type ClientCustody struct {
	Lifecycle *ClientLifecycle
	Reclaim   func(context.Context, fleet.ClientAdmission, ClientGrant) error
	Stop      func(context.Context, ClientGrant) (ClientObservation, error)
	Terminal  func(context.Context, ClientGrant) (ClientObservation, error)
	Reconcile func(context.Context, ClientGrant) (ClientObservation, error)
}

// Complete requires every recovery and terminal observer.
func (c ClientCustody) Complete() bool {
	return (c.Lifecycle == nil || c.Lifecycle.Complete()) && c.Reclaim != nil && c.Stop != nil && c.Terminal != nil &&
		c.Reconcile != nil
}

// TerminalFor compares an authenticated observation to independent durable
// custody. The broker must still claim settlement atomically.
func (o ClientObservation) TerminalFor(expected ClientGrant) bool {
	saved, observed := expected.Use, o.Grant.Use
	return o.ObservationID != "" && (o.State == ClientExited || o.State == ClientStopped) &&
		expected.Lease.Valid() && expected.Lease == o.Grant.Lease && expected.localPlacement() &&
		saved.DecisionID != "" && saved.DecisionID == observed.DecisionID &&
		saved.Snapshot.ID != "" && saved.Snapshot == observed.Snapshot &&
		saved.Version.RequestID == saved.Attempt.RequestID && saved.Version == observed.Version &&
		SameFleetAttempt(saved.Attempt, observed.Attempt) && samePlace(saved.Placement, observed.Placement)
}

func (g ClientGrant) localPlacement() bool {
	peer := g.Lease.Process
	attempt, place := g.Use.Attempt, g.Use.Placement
	return attempt.Machine.GetMachineId() == peer.MachineID && attempt.Machine.GetIncarnation() == peer.Incarnation &&
		place.RouteID != "" && place.HolderID == attempt.HolderID && len(place.DeviceIDs) == 0 &&
		place.Destination.GetMachineId() == peer.MachineID && place.Destination.GetIncarnation() == peer.Incarnation
}

type rulingAuthority struct {
	fleet.Binder
	inventory fleet.FreshInventory
}

func (b *Broker) authority(ctx context.Context, req Request) (rulingAuthority, error) {
	rules := b.rulings
	if req.Fleet.Client == nil {
		if rules.Binder == nil {
			return rulingAuthority{}, fleet.ErrRulingsUnavailable
		}
		return rulingAuthority{rules.Binder, rules.Inventory}, nil
	}
	admission := *req.Fleet.Client
	if req.Fleet.Restartable || !rules.ClientAuthority.Complete() || !rules.ClientCustody.Complete() ||
		!admission.Lease.Valid() ||
		admission.Connection == "" ||
		admission.Assertion == "" ||
		!matchesClient(req, admission.Lease) {
		return rulingAuthority{}, fleet.ErrStaleRuling
	}
	binder, err := rules.ClientAuthority.Bind(ctx, admission, *req.Fleet.Binding)
	if err != nil || binder == nil {
		return rulingAuthority{}, fleet.ErrStaleRuling
	}
	inventory := func(ctx context.Context, binding fleet.Binding, now time.Time) (fleet.InventoryVersion, error) {
		return rules.ClientAuthority.Inventory(ctx, admission, binding, now)
	}
	return rulingAuthority{binder, inventory}, nil
}

func matchesClient(req Request, lease fleet.ClientLease) bool {
	peer := lease.Process
	checkout := req.Fleet.Binding.Checkout
	return req.Kind == "" && req.Holder == "" && req.ClientPID == peer.PID && req.ClientHost == peer.Host &&
		checkout.Host == peer.Host && checkout.Start == peer.Start && checkout.PID == peer.PID &&
		checkout.BootID == peer.BootID && checkout.Directory == lease.Directory
}

func clientLease(state store.FleetRestore, id string) fleet.ClientLease {
	for _, d := range state.Decisions {
		if l, ok := d.Clients[id]; ok {
			return l
		}
	}
	return fleet.ClientLease{}
}

func liveClient(state store.FleetRestore, id string) (ClientGrant, bool) {
	owner := durableOwner(state, id)
	grant := ClientGrant{Lease: clientLease(state, owner.LeaseID), Use: useFor(state, owner)}
	if !grant.Lease.Valid() || !grant.localPlacement() || entryFor(state, owner.RequestID).State != store.FleetStarted {
		return ClientGrant{}, false
	}
	for _, row := range state.Grants {
		p := grant.Lease.Process
		if row.ID == id && row.Kind == "" && row.ClientHost == p.Host && row.ClientPID == p.PID &&
			row.ClientStart == p.Start {
			return grant, true
		}
	}
	return ClientGrant{}, false
}

func stoppedClient(state store.FleetRestore, admission fleet.ClientAdmission) (ClientGrant, bool) {
	for _, claim := range state.Claims {
		owner := claim.Attempt
		if owner.GrantID != admission.GrantID || clientLease(state, owner.LeaseID) != admission.Lease {
			continue
		}
		entry := entryFor(state, owner.RequestID)
		if entry.State != store.FleetFinished || entry.PreviousAttemptID != owner.AttemptID {
			break
		}
		for _, record := range historyFor(state, owner.RequestID).Records {
			result := record.GetResult()
			if matchesClaimResult(owner, result) && !result.EffectUncertain &&
				result.Outcome == fleetv1.FleetOutcome_FLEET_OUTCOME_INTERRUPTED {
				return ClientGrant{Lease: admission.Lease, Use: useFor(state, owner)}, true
			}
		}
	}
	return ClientGrant{}, false
}

func (b *Broker) permitsOffer(state store.FleetRestore, occurrence *Occurrence) bool {
	if occurrence.Client == nil {
		return (occurrence.Previous == nil || !clientLease(state, occurrence.Previous.LeaseID).Valid()) &&
			b.allowPrevious(state, occurrence.Previous)
	}
	if !occurrence.Client.AfterStop {
		return occurrence.Client.GrantID == "" && occurrence.Previous == nil
	}
	grant, ok := stoppedClient(state, *occurrence.Client)
	return ok && occurrence.Previous != nil && SameFleetAttempt(*occurrence.Previous, grant.Use.Attempt)
}

// InterruptedClient requires the settled claim for the most recent attempt.
func InterruptedClient(state store.FleetRestore, admission fleet.ClientAdmission) (ClientGrant, error) {
	grant, ok := stoppedClient(state, admission)
	if !admission.AfterStop || !ok {
		return ClientGrant{}, fleet.ErrStaleRuling
	}
	return grant, nil
}

// ClientPrior resolves the immutable occurrence from independent journal custody.
func (b *Broker) ClientPrior(
	ctx context.Context,
	admission fleet.ClientAdmission,
) (fleet.Use, *fleetv1.FleetRequest, error) {
	state, err := b.reliefHead(ctx)
	if err != nil {
		return fleet.Use{}, nil, err
	}
	grant, ok := liveClient(state, admission.GrantID)
	if admission.AfterStop {
		grant, ok = stoppedClient(state, admission)
	}
	if !ok || !admission.Lease.Valid() || admission.Lease != grant.Lease {
		return fleet.Use{}, nil, ErrNoGrant
	}
	return grant.Use, historyFor(state, grant.Use.Attempt.RequestID).Request, nil
}

// Authenticate again at the broker boundary, after resolving the saved
// occurrence and before taking either the reattach or reoffer path.
func (b *Broker) reclaimClient(ctx context.Context, req Request) error {
	occurrence := req.Fleet
	if occurrence == nil || occurrence.Client == nil {
		return nil
	}
	admission := *occurrence.Client
	if admission.GrantID == "" && req.GrantID == "" && !admission.AfterStop {
		return nil
	}
	use, saved, err := b.ClientPrior(ctx, admission)
	if err != nil || saved == nil || !matchesReclaim(req, use) {
		return ErrNoGrant
	}
	binder, err := b.authority(ctx, req)
	if err != nil || binder.Revalidate(ctx, *occurrence.Binding, saved) != nil {
		return ErrNoGrant
	}
	grant := ClientGrant{Lease: admission.Lease, Use: use}
	if reclaimErr := b.rulings.ClientCustody.Reclaim(ctx, admission, grant); reclaimErr != nil {
		return ErrNoGrant
	}
	return nil
}

func matchesReclaim(req Request, use fleet.Use) bool {
	occurrence := req.Fleet
	if occurrence.Binding == nil || occurrence.Binding.RequestID != use.Attempt.RequestID {
		return false
	}
	if occurrence.Client.AfterStop {
		return req.GrantID == "" && occurrence.Previous != nil && SameFleetAttempt(*occurrence.Previous, use.Attempt)
	}
	return req.GrantID == occurrence.Client.GrantID && occurrence.Previous == nil
}

// ClientTerminal redeems a separate authenticated observation. The selector
// alone confers no authority, even on a previously authenticated stream.
func (b *Broker) ClientTerminal(ctx context.Context, id string) error {
	if !b.Ruled() {
		return fleet.ErrRulingsUnavailable
	}
	return b.observeClient(ctx, id, b.rulings.ClientCustody.Terminal)
}

type clientObserver func(context.Context, ClientGrant) (ClientObservation, error)

func (b *Broker) observeClient(ctx context.Context, id string, observe clientObserver) error {
	state, err := b.reliefHead(ctx)
	if err != nil {
		return err
	}
	expected, ok := liveClient(state, id)
	if !ok || observe == nil {
		return fleet.ErrStaleRuling
	}
	report, err := observe(ctx, expected)
	if err != nil {
		return fmt.Errorf("observe client: %w", err)
	}
	if !report.TerminalFor(expected) {
		return fleet.ErrStaleRuling
	}
	// Serialize the last read and commit with detach and operator stop.
	b.mu.Lock()
	tx, err := b.clientEndLocked(ctx, id, report)
	b.mu.Unlock()
	if err != nil {
		return err
	}
	b.notify(ctx, tx.Reasons)
	if lifecycle := b.rulings.ClientCustody.Lifecycle; lifecycle != nil {
		if ackErr := lifecycle.Acknowledge(ctx, report); ackErr != nil {
			b.logger.WarnContext(ctx, "settled client acknowledgement failed", "grant", id, "err", ackErr)
		}
	}
	return nil
}

func (b *Broker) clientEndLocked(ctx context.Context, id string, report ClientObservation) (store.FleetCommit, error) {
	var empty store.FleetCommit
	state, err := b.reliefHead(ctx)
	if err != nil {
		return empty, err
	}
	current, ok := liveClient(state, id)
	if !ok || !report.TerminalFor(current) {
		return empty, fleet.ErrStaleRuling
	}
	owner := current.Use.Attempt
	claim := b.endClaim(state, owner)
	result := &fleetv1.FleetResult{AttemptId: owner.AttemptID, LeaseId: owner.LeaseID, Machine: owner.Machine,
		Outcome: fleetv1.FleetOutcome_FLEET_OUTCOME_SUCCEEDED, Explanation: "authenticated client exit"}
	if report.State == ClientStopped {
		if !claimed(state, owner) {
			return empty, fleet.ErrStaleRuling
		}
		result.Outcome = fleetv1.FleetOutcome_FLEET_OUTCOME_INTERRUPTED
		result.Explanation = "verified client stop"
	} else {
		if report.ExitCode < 0 || report.ExitCode > 255 {
			return empty, fleet.ErrStaleRuling
		}
		result.ExitStatus = new(int32(report.ExitCode))
		if report.ExitCode != 0 {
			result.Outcome = fleetv1.FleetOutcome_FLEET_OUTCOME_FAILED
		}
	}
	tx := finishChange(state, claim, result, b.now())
	if !claimed(state, owner) {
		tx.Claims = []fleet.AttemptClaim{claim}
	}
	if writeErr := b.commit(ctx, tx); writeErr != nil {
		return empty, writeErr
	}
	b.forgetAttemptLocked(owner)
	return tx, nil
}

// ReconcileClients inspects surviving clients without replaying an effect.
// Missing observations leave the restored charge and reconciliation wake.
func (b *Broker) ReconcileClients(ctx context.Context) error {
	state, err := b.reliefHead(ctx)
	if err != nil {
		return err
	}
	return b.inspectClients(ctx, state)
}

func (b *Broker) inspectClients(ctx context.Context, state store.FleetRestore) error {
	var err error
	for _, row := range state.Grants {
		owner := durableOwner(state, row.ID)
		if !clientLease(state, owner.LeaseID).Valid() {
			continue
		}
		if entryFor(state, owner.RequestID).State == store.FleetReserved {
			// A live stream may still be preparing its first use.
			b.mu.Lock()
			held := b.detached[row.ID]
			restored := held != nil && held.restored
			b.mu.Unlock()
			if !restored {
				continue
			}
			if writeErr := b.commitEnd(ctx, b.unstartedChange(state, owner)); writeErr != nil {
				return writeErr
			}
		} else if observeErr := b.observeClient(ctx, row.ID, b.rulings.ClientCustody.Reconcile); observeErr != nil {
			b.logger.WarnContext(ctx, "client remains charged pending evidence", "grant", row.ID, "err", observeErr)
		}
		state, err = b.reliefHead(ctx)
		if err != nil {
			return err
		}
	}
	return nil
}

func (b *Broker) requestClientStop(ctx context.Context, id string) {
	if id == "" {
		return
	}
	if b.rulings.ClientCustody.Lifecycle != nil {
		b.clientTask(ctx, func(work context.Context) { b.stopClient(work, id) })
		return
	}
	b.stopClient(ctx, id)
}

func (b *Broker) stopClient(ctx context.Context, id string) {
	if err := b.observeClient(ctx, id, b.rulings.ClientCustody.Stop); err != nil {
		b.logger.WarnContext(ctx, "stop awaits verified client result", "grant", id, "err", err)
	}
}

// CommittedClient resolves the exact reservation or started client from a
// fresh journal read. A reservation is useful only for inert registration.
func CommittedClient(state store.FleetRestore, id string) (grant ClientGrant, started bool, err error) {
	owner := ownerOf(state, id)
	if id == "" || owner.GrantID != id {
		return ClientGrant{}, false, fleet.ErrStaleRuling
	}
	if live, ok := liveClient(state, id); ok && SameFleetAttempt(owner, live.Use.Attempt) {
		return live, true, nil
	}
	reserved := ClientGrant{Lease: clientLease(state, owner.LeaseID), Use: useFor(state, owner)}
	if !reserved.Lease.Valid() || !reserved.localPlacement() ||
		entryFor(state, owner.RequestID).State != store.FleetReserved {
		return ClientGrant{}, false, fleet.ErrStaleRuling
	}
	return reserved, false, nil
}

// RecoverClients schedules inspection without waiting on an external observer.
func (b *Broker) RecoverClients(ctx context.Context) error {
	lifecycle := b.rulings.ClientCustody.Lifecycle
	if lifecycle == nil || lifecycle.Ready == nil {
		return b.ReconcileClients(ctx)
	}
	state, err := b.reliefHead(ctx)
	if err != nil {
		return err
	}
	b.clientTask(ctx, func(work context.Context) {
		if inspectErr := b.inspectClients(work, state); inspectErr != nil {
			b.logger.WarnContext(work, "inspect restored clients", "err", inspectErr)
		}
		for {
			select {
			case <-work.Done():
				return
			case _, ok := <-lifecycle.Ready:
				if !ok {
					return
				}
			}
			if readErr := b.ReconcileClients(work); readErr != nil {
				b.logger.WarnContext(work, "inspect retained clients", "err", readErr)
			}
		}
	})
	return nil
}

// Join the broker's shutdown barrier and cancel in-flight relay calls on close.
func (b *Broker) clientTask(ctx context.Context, run func(context.Context)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	work, cancel := context.WithCancel(context.WithoutCancel(ctx))
	b.seq++
	id := b.seq
	b.cancels[id] = cancel
	b.commands.Go(func() {
		defer cancel()
		run(work)
		b.mu.Lock()
		delete(b.cancels, id)
		b.mu.Unlock()
	})
}

// CheckClientHolds checks the actual admission target, including an initial
// request with no history records yet (sequence zero). Keep the original
// target for exception matching even after the reservation appended records.
func (s FleetSelection) CheckClientHolds(
	state store.FleetRestore,
	use fleet.Use,
	charge fleet.Allocation,
	reclaim bool,
) error {
	grant, started, err := CommittedClient(state, use.Attempt.GrantID)
	if err != nil || started != reclaim || !s.Hard.Satisfied || s.Target != grant.Use.Version ||
		!samePlace(s.Placement, grant.Use.Placement) ||
		!SameFleetAttempt(use.Attempt, grant.Use.Attempt) ||
		use.DecisionID != grant.Use.DecisionID {
		return fleet.ErrStaleRuling
	}
	for _, decision := range state.Decisions {
		if decision.ID == use.DecisionID {
			saved, ok := decision.Allocations[use.Attempt.LeaseID]
			if !ok || saved.Devices != 0 || len(saved.Heaps) != 0 || !sameCharge(saved, charge) {
				return fleet.ErrStaleRuling
			}
			return s.checkScopes(state, decision.Batch.Actions)
		}
	}
	return fleet.ErrStaleRuling
}
