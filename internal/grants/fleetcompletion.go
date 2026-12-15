package grants

import (
	"context"
	"crypto/rand"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// FleetSettlement proposes one compare-and-commit, never a second result
// after transport publication. Use carries the queue version and full owner;
// Release carries the current Warden ruling, expected head and new lease
// record ID. Readings and Result carry stable receipt-derived record IDs and
// evidence. Compare any existing records byte-for-byte on recovery.
type FleetSettlement struct {
	Use              fleet.Use
	Claim            fleet.AttemptClaim
	Readings, Result *fleetv1.FleetRecord
	Release          fleettransport.Release
	Disposition      fleettransport.Report
	Receipt          *wire.Receipt
}

// FleetCompletion is the sole end writer for managed attempts. Claim before
// stop/shed; stream loss is not an outcome. SettleFleet joins result, readings,
// release, claim finish, queue revision and grant removal in one store commit.
// Carry outstanding cleanup as a durable charge across release and restart.
// ClearResidue needs verified disposal or independent destruction; it cannot
// write a result or release a lease. No remote work under the broker lock.
// SafePredecessor returns only a proven safe, settled predecessor for a new
// waiting revision, never a grant. Recheck it at enqueue against current state.
type FleetCompletion interface {
	ClaimFleetEnd(context.Context, fleet.AttemptClaim) error
	SettleFleet(context.Context, FleetSettlement) error
	ClearResidue(context.Context, fleet.AttemptFence, fleettransport.Report) error
	SafePredecessor(context.Context, fleet.AttemptFence) (fleet.AttemptFence, error)
}

var (
	_ FleetCompletion           = (*Broker)(nil)
	_ fleettransport.Completion = (*Broker)(nil)
)

// JoinFleet selects broker-owned transport settlement during construction.
// Each new admission persists that choice, including its replay authority.
func (b *Broker) JoinFleet() error {
	if !b.Ruled() || b.rulings.Journal == nil {
		return fleet.ErrRulingsUnavailable
	}
	b.rulings.joined = true
	return nil
}

func managedLease(state store.FleetRestore, lease string) (bool, bool) {
	for _, d := range state.Decisions {
		if restartable, ok := d.Managed[lease]; ok {
			return restartable, true
		}
	}
	return false, false
}

// Unlike CurrentAttempt, restoration and observation must see claimed owners.
func durableOwner(state store.FleetRestore, grant string) fleet.AttemptFence {
	for _, h := range state.Histories {
		if owner, _ := store.FleetOwner(h); owner.GrantID == grant {
			return owner
		}
	}
	return fleet.AttemptFence{}
}

func residueOwner(state store.FleetRestore, h fleet.History) (fleet.AttemptFence, *fleetv1.FleetRecord) {
	entry := entryFor(state, h.Request.RequestId)
	if entry.State == store.FleetCleaning || entry.State == store.FleetUncertain {
		for n, record := range h.Records {
			if record.GetLease().GetReleased() {
				owner, lease := store.FleetOwner(fleet.History{Request: h.Request, Records: h.Records[:n]})
				if owner.AttemptID == entry.PreviousAttemptID {
					return owner, lease
				}
			}
		}
	}
	return fleet.AttemptFence{}, nil
}

func attemptOf(f *wire.Fence) fleet.AttemptFence {
	return fleet.AttemptFence{RequestID: f.GetRequestId(), AttemptID: f.GetAttemptId(), GrantID: f.GetGrantId(),
		LeaseID: f.GetLeaseId(), HolderID: f.GetHolderId(), Machine: f.GetMachine()}
}

func currentTransport(state store.FleetRestore, fence *wire.Fence) (reliefOwner, error) {
	owner := attemptOf(fence)
	live, err := reliefOwnership(state, owner)
	if err != nil {
		return live, err
	}
	_, managed := managedLease(state, owner.LeaseID)
	grant := fleettransport.GrantAt(historyFor(state, owner.RequestID), owner)
	if !managed || live.entry.State != store.FleetStarted || !fleettransport.MatchesGrant(fence, grant) {
		return live, fleet.ErrStaleRuling
	}
	return live, nil
}

// CheckWork is called after blocking probes and before each work effect.
func (b *Broker) CheckWork(ctx context.Context, fence *wire.Fence) error {
	state, err := b.reliefHead(ctx)
	if err != nil {
		return err
	}
	if claimed(state, attemptOf(fence)) {
		return fleet.ErrStaleRuling
	}
	live, err := currentTransport(state, fence)
	if err != nil {
		return err
	}
	use := useFor(state, attemptOf(fence))
	for _, decision := range state.Decisions {
		if decision.ID == use.DecisionID {
			selection := live.selection()
			selection.Target = use.Version
			return selection.checkScopes(state, decision.Batch.Actions)
		}
	}
	return fleet.ErrStaleRuling
}

// CheckCancel never converts somebody else's claim into stop authority.
func (b *Broker) CheckCancel(ctx context.Context, fence *wire.Fence, claim *fleet.AttemptClaim) error {
	state, err := b.reliefHead(ctx)
	if err != nil {
		return err
	}
	if _, err = currentTransport(state, fence); err != nil {
		return err
	}
	owner := attemptOf(fence)
	// A live stream can carry an operator or watchdog stop event. Its
	// in-memory claim is never reconstructed as dispatch authority.
	if claim == nil {
		b.mu.Lock()
		if stream := b.attached[owner.GrantID]; stream != nil {
			claim = stream.stopClaim
		}
		b.mu.Unlock()
	}
	if claim == nil {
		return b.ClaimFleetEnd(
			ctx,
			fleet.AttemptClaim{ID: rand.Text(), Cause: "cancel", Claimed: b.now(), Attempt: owner},
		)
	}
	if !SameFleetAttempt(owner, claim.Attempt) {
		return fleet.ErrStaleRuling
	}
	_, err = unresolvedOwner(state, *claim)
	return err
}

func (b *Broker) endClaim(state store.FleetRestore, owner fleet.AttemptFence) fleet.AttemptClaim {
	for _, claim := range state.Claims {
		if SameFleetAttempt(owner, claim.Attempt) {
			return claim
		}
	}
	return fleet.AttemptClaim{ID: rand.Text(), Cause: "execution result", Claimed: b.now(), Attempt: owner}
}

// A stream is only an observer after BeforeStart. A reserved attempt, in
// contrast, cannot have passed the compare that authorizes any effect.
func (b *Broker) detachFleet(
	ctx context.Context,
	state store.FleetRestore,
	stream *waiter,
	owner fleet.AttemptFence,
) ([]fleet.Reason, error) {
	entry := entryFor(state, owner.RequestID)
	if entry.State == store.FleetReserved {
		tx := b.unstartedChange(state, owner)
		if err := b.commit(ctx, tx); err != nil {
			return nil, err
		}
		delete(b.attached, owner.GrantID)
		b.freeLocked(stream.grant)
		b.forgetLocked()
		return tx.Reasons, nil
	}
	delete(b.attached, owner.GrantID)
	grant := *stream.grant
	grant.Fleet = &Reservation{Use: useFor(state, owner), Route: stream.grant.Fleet.Route, Reattached: true}
	stream.grant = &grant
	b.detached[owner.GrantID] = stream
	reason := eventAt(b.now(), fleet.Distress, "reconcile", "observer disconnected; verify the owned attempt")
	reason.Request = &entry.Version
	reasons := []fleet.Reason{reason}
	return reasons, b.commit(ctx, store.FleetCommit{Reasons: reasons})
}

func (b *Broker) unstartedChange(state store.FleetRestore, owner fleet.AttemptFence) store.FleetCommit {
	claim := b.endClaim(state, owner)
	result := &fleetv1.FleetResult{AttemptId: owner.AttemptID, LeaseId: owner.LeaseID, Machine: owner.Machine,
		Outcome: fleetv1.FleetOutcome_FLEET_OUTCOME_CANCELLED, Explanation: "verified no launch"}
	tx := finishChange(state, claim, result, b.now())
	if !claimed(state, owner) {
		tx.Claims = []fleet.AttemptClaim{claim}
	}
	tx.Changes[0].State = store.FleetUnstarted
	tx.Finishes[0].ResultID = "unstarted/" + owner.AttemptID
	tx.Appends[0].Records[0].RecordId = tx.Finishes[0].ResultID
	return tx
}

// Unstarted accounts for a reservation withdrawn before a private intent
// could exist. An absent intent alone is never proof.
func (b *Broker) Unstarted(ctx context.Context, key fleettransport.Key) bool {
	state, err := b.reliefHead(ctx)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(historyFor(state, key.RequestID).Records, func(r *fleetv1.FleetRecord) bool {
		return r.RecordId == "unstarted/"+key.AttemptID && r.GetResult().GetAttemptId() == key.AttemptID &&
			r.GetResult().Outcome == fleetv1.FleetOutcome_FLEET_OUTCOME_CANCELLED && !r.GetResult().EffectUncertain
	})
}

func (b *Broker) forgetAttemptLocked(owner fleet.AttemptFence) {
	held := b.holderLocked(owner.GrantID)
	if held == nil || held.grant.Fleet == nil || !SameFleetAttempt(held.grant.Fleet.Use.Attempt, owner) {
		return
	}
	delete(b.attached, owner.GrantID)
	delete(b.detached, owner.GrantID)
	b.freeLocked(held.grant)
	b.forgetLocked()
}

func (b *Broker) finishOwned(ctx context.Context, tx store.FleetCommit) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ErrClosed
	}
	if err := b.commit(ctx, tx); err != nil {
		return err
	}
	b.forgetAttemptLocked(tx.Release[0])
	return nil
}

func (b *Broker) commitEnd(ctx context.Context, tx store.FleetCommit) error {
	if err := b.finishOwned(ctx, tx); err != nil {
		return err
	}
	b.notify(ctx, tx.Reasons)
	return nil
}

// PublishFleet consumes a verified, durably sealed proposal. An exit that
// raced a stop resolves the winner's claim, not a synthetic stop result.
func (b *Broker) PublishFleet(
	ctx context.Context,
	report fleettransport.Report,
	pair fleettransport.Committed,
	sequence int64,
) error {
	state, err := b.reliefHead(ctx)
	if err != nil {
		return err
	}
	if !proto.Equal(report.Fence, pair.Fence) || pair.Fence == nil {
		return fleet.ErrStaleRuling
	}
	digest := strings.TrimPrefix(pair.Result.GetRecordId(), "result-")
	owner := attemptOf(pair.Fence)
	return b.SettleFleet(ctx, FleetSettlement{Use: useFor(state, owner), Claim: b.endClaim(state, owner),
		Readings: pair.Readings, Result: pair.Result, Disposition: report, Receipt: pair.Receipt,
		Release: fleettransport.Release{
			Fence:            pair.Fence,
			ExpectedSequence: sequence,
			RulingID:         "release/" + owner.AttemptID + "/" + pair.Fence.ManifestSha256,
			LeaseRecordID:    "released/" + digest,
		}})
}

func (s FleetSettlement) valid(state store.FleetRestore) bool {
	owner := s.Use.Attempt
	exact := useFor(state, owner)
	grant := fleettransport.GrantAt(historyFor(state, owner.RequestID), owner)
	return fleettransport.MatchesGrant(s.Release.Fence, grant) &&
		exact.DecisionID != "" && exact.DecisionID == s.Use.DecisionID &&
		exact.Snapshot == s.Use.Snapshot && exact.Version == s.Use.Version && samePlace(exact.Placement, s.Use.Placement) &&
		SameFleetAttempt(owner, s.Claim.Attempt) && SameFleetAttempt(owner, attemptOf(s.Release.Fence)) &&
		proto.Equal(s.Release.Fence, s.Disposition.Fence) && s.Claim.ID != "" && s.Claim.Cause != "" &&
		!s.Claim.Claimed.IsZero()
}

func (s FleetSettlement) validRecords() bool {
	owner := s.Use.Attempt
	pair := fleettransport.Committed{Fence: s.Release.Fence, Receipt: s.Receipt, Readings: s.Readings, Result: s.Result}
	if !pair.MatchesReceipt() {
		return false
	}
	result := s.Result.GetResult()
	sample := s.Readings.GetReadings()
	digest := strings.TrimPrefix(s.Result.RecordId, "result-")
	return s.Release.LeaseRecordID == "released/"+digest &&
		s.Release.RulingID == "release/"+owner.AttemptID+"/"+s.Release.Fence.ManifestSha256 &&
		sample.GetAttemptId() == owner.AttemptID && result.GetAttemptId() == owner.AttemptID &&
		result.Outcome != fleetv1.FleetOutcome_FLEET_OUTCOME_UNSPECIFIED &&
		result.Outcome != fleetv1.FleetOutcome_FLEET_OUTCOME_LOST && s.Readings.Recorded.IsValid() &&
		proto.Equal(s.Readings.Recorded, s.Result.Recorded)
}

func (s FleetSettlement) replay(state store.FleetRestore) bool {
	owner := s.Use.Attempt
	records := historyFor(state, owner.RequestID).Records
	at := s.Release.ExpectedSequence
	if at < 0 || at > int64(len(records))-4 {
		return false
	}
	batch := records[at : at+4]
	return proto.Equal(batch[0], s.Readings) && proto.Equal(batch[1], s.Result) &&
		batch[2].RecordId == s.Release.RulingID &&
		batch[3].RecordId == s.Release.LeaseRecordID &&
		batch[3].GetLease().GetReleased() &&
		slices.Contains(
			state.Finishes,
			store.FleetFinish{AttemptID: owner.AttemptID, ClaimID: s.Claim.ID, ResultID: s.Result.RecordId},
		)
}

// SettleFleet is the single managed end writer. Until cleanup is durable the
// queue keeps the original physical allocation even after the grant is gone.
func (b *Broker) SettleFleet(ctx context.Context, end FleetSettlement) error {
	state, err := b.reliefHead(ctx)
	if err != nil {
		return err
	}
	if !end.valid(state) || !end.validRecords() {
		return fleet.ErrStaleRuling
	}
	if end.replay(state) {
		return nil
	}
	live, err := currentTransport(state, end.Release.Fence)
	if err != nil {
		return err
	}
	if live.entry.Version.Sequence != end.Release.ExpectedSequence ||
		live.entry.Version.Revision != end.Use.Version.Revision+2 {
		return fleet.ErrStaleRuling
	}
	now := b.now()
	tx := live.finish(end.Claim, fleet.StopOutcome{Result: end.Result.GetResult()}, now)
	if claimed(state, end.Use.Attempt) {
		if _, err = unresolvedOwner(state, end.Claim); err != nil {
			return err
		}
	} else {
		tx.Claims = []fleet.AttemptClaim{end.Claim}
	}
	tx.ExpectedGeneration = &state.Generation
	records := tx.Appends[0].Records
	records[1].RecordId = end.Release.RulingID
	records[2].RecordId = end.Release.LeaseRecordID
	records[2].GetLease().RulingId = end.Release.RulingID
	tx.Appends[0].Records = []*fleetv1.FleetRecord{end.Readings, end.Result, records[1], records[2]}
	tx.Finishes[0].ResultID = end.Result.RecordId
	tx.Changes[0].State = store.FleetCleaning
	result := end.Result.GetResult()
	if result.EffectUncertain || result.Outcome == fleetv1.FleetOutcome_FLEET_OUTCOME_UNCERTAIN {
		tx.Changes[0].State = store.FleetUncertain
	}
	reason := eventAt(now, fleet.Distress, "reconcile", "exit recorded; verify disposal and effects")
	reason.Request = &live.entry.Version
	tx.Reasons = []fleet.Reason{reason}
	return b.commitEnd(ctx, tx)
}

// ObserveFleet is also used at startup for a tombstone saved just before a
// crash. The only result-free positive disposition is verified no launch.
func (b *Broker) ObserveFleet(ctx context.Context, report fleettransport.Report) error {
	owner := attemptOf(report.Fence)
	if !report.Disposed() {
		if !report.LinkLost && !report.EffectUncertain {
			return nil
		}
		reason := eventAt(
			b.now(),
			fleet.Distress,
			"reconcile",
			"lost link or unknown effect; retain attempt and custody",
		)
		reason.IncidentID = owner.AttemptID
		return b.Raise(ctx, reason)
	}
	if report.ResultID != "" {
		return b.ClearResidue(ctx, owner, report)
	}
	if report.Released || report.Destroyed != nil || report.Collection != nil || report.EffectUncertain {
		return nil
	}
	state, err := b.reliefHead(ctx)
	if err != nil {
		return err
	}
	if entry := entryFor(
		state,
		owner.RequestID,
	); entry.State == store.FleetUnstarted &&
		entry.PreviousAttemptID == owner.AttemptID {
		return nil
	}
	if _, err = currentTransport(state, report.Fence); err != nil {
		return err
	}
	return b.commitEnd(ctx, b.unstartedChange(state, owner))
}

// ClearResidue discharges only the exact pending disposal; the result is immutable.
func (b *Broker) ClearResidue(ctx context.Context, owner fleet.AttemptFence, report fleettransport.Report) error {
	if !report.Disposed() || !report.Released || !SameFleetAttempt(owner, attemptOf(report.Fence)) {
		return fleet.ErrStaleRuling
	}
	state, err := b.reliefHead(ctx)
	if err != nil {
		return err
	}
	history := historyFor(state, owner.RequestID)
	if !fleettransport.MatchesGrant(report.Fence, fleettransport.GrantAt(history, owner)) ||
		!slices.ContainsFunc(state.Finishes, func(f store.FleetFinish) bool {
			return f.AttemptID == owner.AttemptID && f.ResultID == report.ResultID
		}) {
		return fleet.ErrStaleRuling
	}
	ruling := "release/" + owner.AttemptID + "/" + report.Fence.ManifestSha256
	if !slices.ContainsFunc(history.Records, func(r *fleetv1.FleetRecord) bool {
		return r.GetLease().GetReleased() && r.SupersedesRecordId == owner.LeaseID && r.GetLease().RulingId == ruling
	}) {
		return fleet.ErrStaleRuling
	}
	entry := entryFor(state, owner.RequestID)
	if entry.State != store.FleetCleaning || entry.PreviousAttemptID != owner.AttemptID {
		return nil
	}
	next := store.FleetFinished
	if report.Destroyed != nil {
		next = store.FleetDestroyed
	}
	reason := eventAt(b.now(), fleet.Arrival, "release", "verified disposal")
	reason.Request = &entry.Version
	tx := store.FleetCommit{ExpectedGeneration: &state.Generation, Reasons: []fleet.Reason{reason},
		Changes: []store.FleetChange{{Expected: entry.Version, State: next, PreviousAttemptID: owner.AttemptID}}}
	if commitErr := b.commit(ctx, tx); commitErr != nil {
		return commitErr
	}
	b.notify(ctx, tx.Reasons)
	return nil
}

// Recheck under the same generation compare as enqueue. A restarted
// broker must also respect the original admission's private custody.
func (b *Broker) allowPrevious(state store.FleetRestore, previous *fleet.AttemptFence) bool {
	if previous == nil {
		return true
	}
	_, managed := managedLease(state, previous.LeaseID)
	return (!b.rulings.joined && !managed) || safePredecessor(state, *previous)
}

func safePredecessor(state store.FleetRestore, owner fleet.AttemptFence) bool {
	entry := entryFor(state, owner.RequestID)
	if entry.PreviousAttemptID != owner.AttemptID || !claimed(state, owner) {
		return false
	}
	if entry.State != store.FleetFinished && entry.State != store.FleetUnstarted && entry.State != store.FleetWaiting {
		return false
	}
	restartable, managed := managedLease(state, owner.LeaseID)
	if !managed {
		return false
	}
	h := historyFor(state, owner.RequestID)
	if _, lease := store.FleetOwner(h); lease != nil {
		return false
	}
	return replayEvidence(state, h, owner, restartable)
}

func replayEvidence(state store.FleetRestore, history fleet.History, owner fleet.AttemptFence, restartable bool) bool {
	for _, record := range history.Records {
		result := record.GetResult()
		if result.GetAttemptId() != owner.AttemptID || result.EffectUncertain {
			continue
		}
		if !slices.ContainsFunc(state.Finishes, func(f store.FleetFinish) bool {
			return f.ResultID == record.RecordId && f.AttemptID == owner.AttemptID
		}) {
			return false
		}
		if record.RecordId == "unstarted/"+owner.AttemptID {
			return result.Outcome == fleetv1.FleetOutcome_FLEET_OUTCOME_CANCELLED
		}
		return restartable && result.Outcome == fleetv1.FleetOutcome_FLEET_OUTCOME_INTERRUPTED &&
			strings.HasPrefix(record.RecordId, "result-") && result.ExitStatus == nil
	}
	return false
}

// SafePredecessor verifies a settled attempt, without authorizing execution.
func (b *Broker) SafePredecessor(ctx context.Context, owner fleet.AttemptFence) (fleet.AttemptFence, error) {
	state, err := b.reliefHead(ctx)
	if err != nil {
		return fleet.AttemptFence{}, err
	}
	if !safePredecessor(state, owner) || entryFor(state, owner.RequestID).State == store.FleetWaiting {
		return fleet.AttemptFence{}, fleet.ErrStaleRuling
	}
	return owner, nil
}

// ReconcileFailure wakes the judge for an unresolved subscription without
// leaking transport diagnostics or treating the interruption as an exit.
func (b *Broker) ReconcileFailure(ctx context.Context, key fleettransport.Key) {
	reason := fleet.Reason{
		Lane:        fleet.Distress,
		IncidentID:  key.AttemptID,
		Cause:       "reconcile",
		Explanation: "attempt still needs verified outcome or disposal",
	}
	if err := b.Raise(ctx, reason); err != nil && ctx.Err() == nil {
		b.logger.ErrorContext(ctx, "record fleet reconciliation incident", "error", err)
	}
}
