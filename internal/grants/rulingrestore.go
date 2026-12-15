package grants

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

func entryFor(state store.FleetRestore, id string) store.FleetQueueEntry {
	for _, entry := range state.Queue {
		if entry.Version.RequestID == id {
			return entry
		}
	}
	return store.FleetQueueEntry{}
}
func historyFor(state store.FleetRestore, id string) fleet.History {
	for _, history := range state.Histories {
		if history.Request.RequestId == id {
			return history
		}
	}
	return fleet.History{}
}

// RestoredUse returns the original admission selector, not a new authority.
func RestoredUse(state store.FleetRestore, owner fleet.AttemptFence) fleet.Use {
	return useFor(state, owner)
}

func useFor(state store.FleetRestore, owner fleet.AttemptFence) fleet.Use {
	for _, decision := range state.Decisions {
		if _, ok := decision.Allocations[owner.LeaseID]; !ok {
			continue
		}
		for _, action := range decision.Batch.Actions {
			if action.Kind == fleet.Admit && action.Target != nil && action.Target.RequestID == owner.RequestID &&
				action.Placement != nil {
				return fleet.Use{
					Snapshot:   decision.Batch.Snapshot,
					DecisionID: decision.ID,
					Version:    *action.Target,
					Attempt:    owner,
					Placement:  *action.Placement,
				}
			}
		}
	}
	return fleet.Use{Attempt: owner}
}

// Restore is local only. A disconnected process is neither dead nor a new
// execution opportunity. Pending private bindings must be supplied afresh.
func (b *Broker) restoreRuled(ctx context.Context) error {
	if b.rulings.Journal == nil || b.store == nil {
		return fleet.ErrRulingsUnavailable
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ErrClosed
	}
	if b.ruledReady {
		return fleet.ErrStaleRuling
	}
	state, err := b.readFleet(ctx)
	if err != nil {
		return err
	}
	holds, err := b.nameUnhostedHolds(ctx, state.OperatorHolds)
	if err != nil {
		return err
	}
	for _, hold := range holds {
		b.holds[memberKey{host: hold.Host, name: hold.Member}] = hold.Since
	}
	for _, row := range state.Grants {
		if restoreErr := b.restoreLocked(ctx, row); restoreErr != nil {
			return restoreErr
		}
		if restoreErr := b.restoreStopLocked(ctx, state, row.ID); restoreErr != nil {
			return restoreErr
		}
	}
	if len(state.Grants) > 0 || len(state.Claims) > len(state.Finishes) {
		reason := eventAt(
			b.now(),
			fleet.Distress,
			"reconcile",
			"verify surviving grants and unresolved attempts; do not replay",
		)
		if writeErr := b.commit(ctx, store.FleetCommit{Reasons: []fleet.Reason{reason}}); writeErr != nil {
			return writeErr
		}
	}
	b.fleet.restored = true
	b.ruledReady = true
	return nil
}

func (b *Broker) restoreStopLocked(ctx context.Context, state store.FleetRestore, grantID string) error {
	kept := b.detached[grantID]
	owner := durableOwner(state, grantID)
	kept.clientOwned = clientLease(state, owner.LeaseID).Valid()
	kept.grant.Fleet = &Reservation{Use: useFor(state, owner), Reattached: true}
	if kept.req.Kind == "" && owner.AttemptID != "" {
		kept.grant.Fleet.Route.Argv = slices.Clone(kept.req.Command)
	}
	// A claimed attempt is still charged but can't be stopped again, even
	// after a client reattaches or an operator repeats the hold.
	kept.stopping = slices.ContainsFunc(
		state.Claims,
		func(c fleet.AttemptClaim) bool { return c.Attempt.GrantID == grantID },
	)
	if kept.stopping && kept.clientOwned {
		kept.stopping = false
		b.stopLocked(kept)
	}
	if !kept.stopping && len(b.heldLocked(kept.grant.Members)) > 0 {
		if err := b.claimStopLocked(ctx, kept); err != nil {
			return err
		}
		b.stopLocked(kept)
	}
	if owner.AttemptID != "" {
		kept.id = owner.RequestID
		kept.queuedAt = historyFor(state, owner.RequestID).Request.Arrived.AsTime()
		kept.grant.QueuedAt = kept.queuedAt
	}
	return nil
}

func (b *Broker) survives(ctx context.Context, req Request, kept *waiter) bool {
	held := kept.req
	if req.Project != held.Project || !reclaims(req, held) {
		return false
	}
	if req.Holder != "" && req.Holder == held.Holder {
		if !b.remoteHost(held.Host) {
			return b.holderAlive(held.Holder)
		}
		remote := b.hosts[held.Host]
		if remote == nil {
			return false
		}
		alive, err := remote.HolderAlive(ctx, held.Holder)
		return err == nil && alive
	}
	if kept.clientStart == 0 || req.ClientPID <= 0 || b.hostOr(req.ClientHost) != b.hostOr(held.ClientHost) {
		return false
	}
	if !b.clientRemote(held.ClientHost) {
		return b.alive(held.ClientPID, kept.clientStart)
	}
	remote := b.hosts[held.ClientHost]
	if remote == nil {
		return false
	}
	alive, err := remote.ProcessAlive(ctx, held.ClientPID, kept.clientStart)
	return err == nil && alive
}

func (b *Broker) reattach(ctx context.Context, req Request, send func(Event) error) error {
	b.mu.Lock()
	kept := b.detached[req.GrantID]
	b.mu.Unlock()
	client := req.Fleet != nil && req.Fleet.Client != nil
	if kept == nil || kept.clientOwned != client || (!client && !b.survives(ctx, req, kept)) {
		return ErrNoGrant
	}
	b.mu.Lock()
	if b.closed || ctx.Err() != nil || b.detached[req.GrantID] != kept {
		b.mu.Unlock()
		return ErrNoGrant
	}
	delete(b.detached, req.GrantID)
	b.attached[req.GrantID] = kept
	b.mu.Unlock()
	return b.hold(ctx, context.WithoutCancel(ctx), kept, send)
}

func (b *Broker) acquireRuled(ctx context.Context, req Request, send func(Event) error) error {
	if err := b.ready(); err != nil {
		return err
	}
	if err := b.reclaimClient(ctx, req); err != nil {
		return err
	}
	if req.GrantID != "" && (req.Fleet == nil || req.Fleet.Previous == nil) {
		return b.reattach(ctx, req, send)
	}
	intake, err := b.bindIntake(ctx, req)
	if err != nil {
		return err
	}
	queued, position, reasons, err := b.enqueueRuled(ctx, req, intake)
	if err != nil {
		return err
	}
	b.notify(ctx, reasons)
	return b.await(ctx, context.WithoutCancel(ctx), queued, position, send)
}

func (b *Broker) bindIntake(ctx context.Context, req Request) (fleet.Intake, error) {
	var item fleet.Intake
	if req.Fleet == nil || (req.Fleet.Binding == nil) == (req.Fleet.Diagnostic == nil) {
		return item, fleet.ErrRulingsUnavailable
	}
	if diagnostic := req.Fleet.Diagnostic; diagnostic != nil {
		item.Diagnostic = diagnostic
		return item, nil
	}
	binding := *req.Fleet.Binding
	if (req.Fleet.Client == nil && b.rulings.Binder == nil) || !slices.Equal(binding.Argv, req.Command) {
		return item, fleet.ErrRulingsUnavailable
	}
	request, err := b.bindOccurrence(ctx, req, binding)
	if expected := req.Fleet.Expected; expected != nil && (err != nil || !proto.Equal(request, expected)) {
		return item, fleet.ErrStaleRuling
	}
	if err != nil {
		// Failed bindings remain visible to Warden, without executable pins or raw errors.
		item.Diagnostic = &fleet.DiagnosticIntake{
			RequestID: binding.RequestID,
			Arrived:   binding.Arrived,
			Keys:      binding.Keys,
			Findings:  []fleet.Diagnostic{{Code: "binding", Field: "pins", Summary: "cannot bind this occurrence"}},
		}
		if ctx.Err() != nil {
			return item, errors.Join(ctx.Err(), err)
		}
		return item, nil
	}
	if request.GetRequestId() == "" || request.RequestId != binding.RequestID ||
		!slices.Equal(request.Argv, req.Command) {
		return item, fleet.ErrStaleRuling
	}
	item.Request = request
	return item, nil
}

func (b *Broker) bindOccurrence(
	ctx context.Context,
	req Request,
	binding fleet.Binding,
) (*fleetv1.FleetRequest, error) {
	binder, err := b.authority(ctx, req)
	if err != nil {
		return nil, err
	}
	request, err := binder.Bind(ctx, binding)
	if err != nil {
		return nil, fmt.Errorf("bind fleet occurrence: %w", err)
	}
	return request, nil
}

func (b *Broker) enqueueRuled(
	ctx context.Context,
	req Request,
	item fleet.Intake,
) (*waiter, int, []fleet.Reason, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.readyLocked(); err != nil {
		return nil, 0, nil, err
	}
	state, err := b.readFleet(ctx)
	if err != nil {
		return nil, 0, nil, err
	}
	needed := req.Pools
	if len(req.Needs) > 0 {
		needed, req.Needs, err = b.checkLocked(req)
		if err != nil {
			return nil, 0, nil, err
		}
	}
	encoded, err := encodePools(needed)
	if err != nil {
		return nil, 0, nil, err
	}
	id, arrival := item.Request.GetRequestId(), item.Request.GetArrived().AsTime()
	if item.Diagnostic != nil {
		id = item.Diagnostic.RequestID
		arrival = item.Diagnostic.Arrived
	}
	if id == "" || slices.ContainsFunc(b.waiting, func(entry *waiter) bool { return entry.id == id }) {
		return nil, 0, nil, fleet.ErrStaleRuling
	}
	if !b.permitsOffer(state, req.Fleet) {
		return nil, 0, nil, fleet.ErrStaleRuling
	}
	change, err := intakeChange(state, item, id, req.Fleet.Previous, b.now())
	if err != nil {
		return nil, 0, nil, err
	}
	if writeErr := b.commit(ctx, change); writeErr != nil {
		return nil, 0, nil, writeErr
	}
	for _, def := range needed {
		b.useLocked(def)
	}
	b.seq++
	queued := &waiter{
		id:        id,
		seq:       b.seq,
		req:       req,
		poolsJSON: encoded,
		queuedAt:  arrival,
		withdrawn: ctx.Done(),
		decided:   make(chan struct{}),
	}
	b.insertWaitingLocked(queued)
	return queued, slices.Index(b.waiting, queued) + 1, change.Reasons, nil
}

func intakeChange(
	state store.FleetRestore,
	item fleet.Intake,
	id string,
	previous *fleet.AttemptFence,
	now time.Time,
) (store.FleetCommit, error) {
	change := store.FleetCommit{ExpectedGeneration: &state.Generation}
	entry := entryFor(state, id)
	version := entry.Version
	switch {
	case version.Revision == 0 && previous == nil:
		change.Intakes = []fleet.Intake{item}
		version = fleet.RequestVersion{RequestID: id, Revision: 1}
	case item.Request != nil && proto.Equal(historyFor(state, id).Request, item.Request):
		if !resumeIntake(&change, state, entry, previous) {
			return change, fleet.ErrStaleRuling
		}
		change.Changes = []store.FleetChange{
			{Expected: version, State: store.FleetWaiting, PreviousAttemptID: entry.PreviousAttemptID},
		}
		version.Revision++
	default:
		return change, fleet.ErrStaleRuling
	}
	reason := eventAt(now, fleet.Arrival, "arrival", "waiting for Warden")
	reason.Request = &version
	change.Reasons = []fleet.Reason{reason}
	return change, nil
}

// Only trusted reoffer adapters supply Previous after verifying a terminal
// exit and replay authority. Match the exact attempt and link its result
// once, unless a shed already made this occurrence waiting.
func resumeIntake(
	change *store.FleetCommit,
	state store.FleetRestore,
	entry store.FleetQueueEntry,
	previous *fleet.AttemptFence,
) bool {
	if previous == nil {
		return entry.State == store.FleetWaiting
	}
	if entry.PreviousAttemptID != previous.AttemptID || !claimed(state, *previous) {
		return false
	}
	if entry.State == store.FleetWaiting {
		return true
	}
	if entry.State != store.FleetFinished && entry.State != store.FleetUnstarted {
		return false
	}
	for _, finish := range state.Finishes {
		if finish.AttemptID == previous.AttemptID {
			change.Reoffers = []store.FleetReoffer{
				{AttemptID: finish.AttemptID, ResultID: finish.ResultID, Revision: entry.Version.Revision + 1},
			}
			return true
		}
	}
	return false
}

// Cancel fences a waiting revision even when its submitting stream is gone.
func (b *Broker) Cancel(ctx context.Context, version fleet.RequestVersion, why string) error {
	b.mu.Lock()
	reasons, err := b.cancelLocked(ctx, version, why)
	b.mu.Unlock()
	if err == nil {
		b.notify(ctx, reasons)
	}
	return err
}

func (b *Broker) cancelLocked(ctx context.Context, version fleet.RequestVersion, why string) ([]fleet.Reason, error) {
	if err := b.readyLocked(); err != nil {
		return nil, err
	}
	state, err := b.readFleet(ctx)
	if err != nil {
		return nil, err
	}
	entry := entryFor(state, version.RequestID)
	if entry.State != store.FleetWaiting || entry.Version != version {
		return nil, fleet.ErrStaleRuling
	}
	reason := eventAt(b.now(), fleet.Arrival, store.FleetCancelled, why)
	reason.Request = &version
	change := store.FleetCommit{
		ExpectedGeneration: &state.Generation,
		Changes: []store.FleetChange{
			{Expected: version, State: store.FleetCancelled, PreviousAttemptID: entry.PreviousAttemptID},
		},
		Reasons: []fleet.Reason{reason},
	}
	if writeErr := b.commit(ctx, change); writeErr != nil {
		return nil, writeErr
	}
	for _, entry := range b.waiting {
		if entry.id == version.RequestID {
			b.failLocked(ctx, entry, context.Canceled)
			break
		}
	}
	b.forgetLocked()
	return change.Reasons, nil
}

// Serialize owner/watchdog stop with shed and completion, before sending
// the event. An unresolved claim found on restart is never dispatched again.
func (b *Broker) claimStopLocked(ctx context.Context, held *waiter) error {
	if held.stopping || held.grant.Fleet == nil || held.grant.Fleet.Use.Attempt.AttemptID == "" {
		return nil
	}
	claim := fleet.AttemptClaim{
		ID:      rand.Text(),
		Attempt: held.grant.Fleet.Use.Attempt,
		Claimed: b.now(),
		Cause:   "process stop",
	}
	if err := b.ClaimFleetEnd(ctx, claim); err != nil {
		return err
	}
	held.stopClaim = &claim
	return nil
}

func (b *Broker) endStreamLocked(ctx context.Context, queued *waiter) ([]fleet.Reason, error) {
	state, err := b.readFleet(ctx)
	if err != nil {
		return nil, err
	}
	if queued.grant == nil {
		if !slices.Contains(b.waiting, queued) {
			return nil, nil
		}
		return b.cancelLocked(ctx, entryFor(state, queued.id).Version, "acquire withdrawn")
	}
	grant := queued.grant
	if b.attached[grant.ID] != queued {
		return nil, nil
	}
	owner := durableOwner(state, grant.ID)
	if owner.GrantID == "" && (grant.Fleet == nil || grant.Fleet.Use.Attempt.GrantID == "") {
		return nil, b.releaseLocked(ctx, grant)
	}
	if grant.Fleet == nil || !SameFleetAttempt(owner, grant.Fleet.Use.Attempt) {
		return nil, fleet.ErrStaleRuling
	}
	_, managed := managedLease(state, owner.LeaseID)
	if managed || b.rulings.joined || clientLease(state, owner.LeaseID).Valid() {
		return b.detachFleet(ctx, state, queued, owner)
	}
	return b.finishStreamLocked(ctx, state, queued, owner)
}

// Only the historical stream-owned adapter can still end here.
func (b *Broker) finishStreamLocked(
	ctx context.Context,
	state store.FleetRestore,
	queued *waiter,
	owner fleet.AttemptFence,
) ([]fleet.Reason, error) {
	grant := queued.grant
	if claimed(state, owner) && queued.stopClaim == nil {
		return nil, fleet.ErrStaleRuling
	}
	now := b.now()
	claim := fleet.AttemptClaim{ID: rand.Text(), Attempt: owner, Claimed: now, Cause: "stream ended"}
	result := &fleetv1.FleetResult{
		AttemptId:       owner.AttemptID,
		LeaseId:         owner.LeaseID,
		Machine:         owner.Machine,
		Outcome:         fleetv1.FleetOutcome_FLEET_OUTCOME_UNCERTAIN,
		EffectUncertain: true,
		Explanation:     "stream closed without execution result",
	}
	entry := entryFor(state, owner.RequestID)
	if entry.State == store.FleetReserved {
		result.Outcome = fleetv1.FleetOutcome_FLEET_OUTCOME_CANCELLED
		result.EffectUncertain = false
		result.Explanation = "withdrawn before start"
	}
	change := finishChange(state, claim, result, now)
	if queued.stopClaim != nil {
		change.Finishes[0].ClaimID = queued.stopClaim.ID
	} else {
		change.Claims = []fleet.AttemptClaim{claim}
	}
	if writeErr := b.commit(ctx, change); writeErr != nil {
		return nil, writeErr
	}
	delete(b.attached, grant.ID)
	b.freeLocked(grant)
	b.forgetLocked()
	return change.Reasons, nil
}

func recordFor(id string, now time.Time) *fleetv1.FleetRecord {
	return &fleetv1.FleetRecord{RecordId: rand.Text(), RequestId: id, Recorded: timestamppb.New(now)}
}

func finishChange(
	state store.FleetRestore,
	claim fleet.AttemptClaim,
	result *fleetv1.FleetResult,
	now time.Time,
) store.FleetCommit {
	owner := claim.Attempt
	id := owner.RequestID
	entry := entryFor(state, id)
	end := recordFor(id, now)
	end.Body = &fleetv1.FleetRecord_Result{Result: result}
	var board string
	var generation uint64
	for _, record := range historyFor(state, id).Records {
		if record.GetBoard() != nil {
			board = record.RecordId
			generation = record.GetBoard().Generation
		}
	}
	ruling := recordFor(id, now)
	ruling.Body = &fleetv1.FleetRecord_Ruling{
		Ruling: &fleetv1.FleetRuling{
			BoardId:         board,
			BoardGeneration: generation,
			Decision:        fleetv1.FleetDecision_FLEET_DECISION_RELEASE,
			Explanation:     claim.Cause,
		},
	}
	release := recordFor(id, now)
	release.SupersedesRecordId = owner.LeaseID
	release.Body = &fleetv1.FleetRecord_Lease{
		Lease: &fleetv1.FleetLease{
			Released: true,
			RulingId: ruling.RecordId,
			GrantId:  owner.GrantID,
			HolderId: owner.HolderID,
			Machine:  owner.Machine,
		},
	}
	reason := eventAt(now, fleet.Arrival, "release", result.Explanation)
	reason.Request = &entry.Version
	return store.FleetCommit{
		ExpectedGeneration: &state.Generation,
		Changes: []store.FleetChange{
			{Expected: entry.Version, State: store.FleetFinished, PreviousAttemptID: owner.AttemptID},
		},
		Release: []fleet.AttemptFence{owner},
		Finishes: []store.FleetFinish{
			{AttemptID: owner.AttemptID, ClaimID: claim.ID, ResultID: end.RecordId},
		},
		Appends: []fleet.Append{
			{
				RequestID:        id,
				ExpectedSequence: entry.Version.Sequence,
				Records:          []*fleetv1.FleetRecord{end, ruling, release},
			},
		},
		Reasons: []fleet.Reason{reason},
	}
}

// RestoreShell returns the live kindless grant and the exact decision which
// owns it. A missing grant, claimed attempt or another process is not a retry.
func RestoreShell(
	state store.FleetRestore,
	id, host string,
	pid int,
	start int64,
) (Request, fleet.Use, *fleetv1.FleetRequest, error) {
	owner := ownerOf(state, id)
	if owner.AttemptID == "" || start <= 0 {
		return Request{}, fleet.Use{}, nil, ErrNoGrant
	}
	for _, row := range state.Grants {
		if row.ID != id || row.Kind != "" || row.Holder != "" || row.ClientHost != host || row.ClientPID != pid ||
			row.ClientStart != start {
			continue
		}
		use := useFor(state, owner)
		saved := historyFor(state, owner.RequestID).Request
		if use.DecisionID == "" || saved == nil || !slices.Equal(saved.Argv, row.Command) {
			break
		}
		defs, err := decodePools(row.Pools)
		if err != nil {
			return Request{}, fleet.Use{}, nil, err
		}
		return Request{
			ClientHost: host,
			ClientPID:  pid,
			GrantID:    id,
			Project:    row.Project,
			Command:    row.Command,
			Pools:      defs,
			Needs:      shellNeeds(use.Placement.Members),
		}, use, saved, nil
	}
	return Request{}, fleet.Use{}, nil, ErrNoGrant
}

func shellNeeds(selected []fleet.Member) []Need {
	members := make([]Member, len(selected))
	for i, m := range selected {
		members[i] = Member(m)
	}
	needs := needsOf(members)
	for i := range needs {
		needs[i].Host = ""
	}
	return needs
}
