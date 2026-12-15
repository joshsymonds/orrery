package fleettransport

import (
	"context"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// A new lease or attempt does not discharge an older workspace. Account
// for both private tombstones and journal attempts missing private state.
func (x *exchange) predecessors(ctx context.Context) error {
	head, err := x.history(ctx)
	if err != nil {
		return err
	}
	keys, err := x.cfg.State.List(ctx)
	if err != nil {
		return errUnresolvedEffect
	}
	cleared := make(map[string]bool)
	for _, key := range keys {
		if key.RequestID != x.key.RequestID {
			continue
		}
		if key == x.key {
			return errStaleGrant
		}
		prior, loadErr := x.load(ctx, key)
		if loadErr != nil || !prior.cleared() {
			return errUnresolvedEffect
		}
		if _, loadErr = prior.refresh(ctx); loadErr != nil {
			return loadErr
		}
		cleared[key.AttemptID] = true
	}
	for _, attempt := range head.attempts {
		if attempt != x.key.AttemptID && !cleared[attempt] {
			if x.completion != nil && x.completion.Unstarted(ctx, Key{RequestID: x.key.RequestID, AttemptID: attempt}) {
				continue
			}
			return errUnresolvedEffect
		}
	}
	return nil
}

func (x *exchange) cleared() bool {
	if x.Report.Residue {
		return false
	}
	if proof := x.Report.Destroyed; proof != nil {
		// Freshness was checked when recording positive destruction; expiry
		// does not resurrect that incarnation on a later restart.
		return proof.Freshness.Authenticated && proto.Equal(proof.Machine, x.Plan.Fence.Machine) &&
			validJournalEvidence(proof.Evidence)
	}
	if x.Report.Cleanup == nil {
		// Execute may have been fenced before the first dial.
		return x.Report.Status.GetPhase() == wire.Phase_PHASE_NOT_STARTED && !x.Report.EffectUncertain &&
			x.Staged == nil
	}
	return x.cleanupMatches(x.Report.Cleanup)
}

func (x *exchange) acknowledge(ctx context.Context, digest string, discard bool) error {
	if opErr := x.boundary(ctx, BeforeAck); opErr != nil {
		return opErr
	}
	head, err := x.refresh(ctx)
	if err != nil {
		return err
	}
	ack := &wire.CollectionAck{ReceiptSha256: digest}
	if discard {
		if head.active(x.Grant) || head.committed.Result != nil {
			return errStaleGrant
		}
		// Remember the exact discard across a lost Collected reply. Only a
		// previously authenticated receipt can supply this digest.
		x.Report.Status = &wire.Status{Phase: wire.Phase_PHASE_AWAITING_ACK, ReceiptSha256: digest}
		if saveErr := x.save(ctx); saveErr != nil {
			return saveErr
		}
		x.recordWork(x.Intent, WorkEvent{LateDigest: digest})
		ack.Disposition = &wire.CollectionAck_Discard{Discard: &wire.Discard{}}
	} else {
		if head.committed.Result == nil || x.Staged.ReceiptSHA256 != digest {
			return errReturnIntegrity
		}
		x.recordWork(x.Intent, WorkEvent{Result: head.committed.Result})
		ack.Disposition = &wire.CollectionAck_CommittedResultId{CommittedResultId: head.committed.Result.RecordId}
	}
	if opErr := x.send(ctx, &wire.Frame{Operation: &wire.Frame_Acknowledge{Acknowledge: ack}}); opErr != nil {
		return opErr
	}
	frame, err := x.receive(ctx)
	if err != nil {
		return err
	}
	if !proto.Equal(frame.GetCollected(), ack) {
		return errReturnIntegrity
	}
	x.Report.Collection = ack
	if opErr := x.save(ctx); opErr != nil {
		return opErr
	}
	return x.cleanup(ctx)
}

func (x *exchange) cleanup(ctx context.Context) error {
	if opErr := x.boundary(ctx, BeforeCleanup); opErr != nil {
		return opErr
	}
	if opErr := x.send(ctx, &wire.Frame{Operation: &wire.Frame_Cleanup{Cleanup: &wire.Cleanup{}}}); opErr != nil {
		return opErr
	}
	frame, err := x.receive(ctx)
	if err != nil {
		return err
	}
	proof := frame.GetCleaned()
	if !x.cleanupMatches(proof) {
		return errReturnIntegrity
	}
	x.Report.Status = &wire.Status{Phase: wire.Phase_PHASE_CLEANED, ReceiptSha256: proof.Collection.GetReceiptSha256(),
		CancelRequested: x.CancelRequested}
	x.Report.Cleanup = proof
	if x.cfg.Work[x.key.RequestID] != nil {
		head, readErr := x.history(ctx)
		if readErr != nil {
			head.release = nil
		}
		x.recordWork(x.Intent, WorkEvent{Cleanup: proof, Release: head.release})
	}
	// Still residue until the closed session's bootstrap has also gone.
	return x.save(ctx)
}

func (x *exchange) cleanupMatches(proof *wire.CleanupReceipt) bool {
	return x.Report.matchesCleanup(proof) && x.dispositionMatches(proof.Collection)
}

func (r Report) matchesCleanup(proof *wire.CleanupReceipt) bool {
	if strings.TrimSpace(proof.GetCleanupId()) == "" || !proof.Completed.IsValid() || !proof.ScopeEmpty ||
		!proof.WorkspaceRemoved || !proof.SpoolRemoved || !proof.BusyReleased || !proto.Equal(proof.Collection, r.Collection) {
		return false
	}
	return true
}

func (x *exchange) dispositionMatches(ack *wire.CollectionAck) bool {
	if ack == nil {
		return x.Staged == nil && x.Report.ResultID == "" && !x.Report.EffectUncertain
	}
	if ack.GetDiscard() != nil {
		return x.Report.ResultID == "" && validSHA256(ack.ReceiptSha256)
	}
	return x.Staged != nil && ack.GetCommittedResultId() != "" && ack.GetCommittedResultId() == x.Report.ResultID &&
		ack.ReceiptSha256 == x.Staged.ReceiptSHA256
}

func (x *exchange) finishBootstrap(ctx context.Context) error {
	if x.cfg.Links.Cleanup(ctx, x.Grant, x.Route, x.Plan.Fence) != nil {
		return x.disconnected()
	}
	if store, ok := x.cfg.Returns.(privateResults); ok && x.Report.Collection == nil {
		// Even an installation failure can leave an empty progress import.
		if store.reclaimAbsent(ctx, x.Plan.Fence, x.cfg.Journal) != nil {
			return errUnresolvedEffect
		}
	}
	if x.Report.Collection.GetDiscard() != nil {
		// Disposition follows permanent journal displacement. The store
		// additionally excludes committed/in-flight sets under its own lock.
		if x.cfg.Returns.Reclaim(ctx, x.Plan.Fence, x.cfg.Journal) != nil {
			return errUnresolvedEffect
		}
	}
	x.Report.LinkLost, x.Report.Residue = false, false
	return nil
}

func (x *exchange) destroyed(ctx context.Context) bool {
	if x.cfg.Destruction == nil {
		return false
	}
	proof, err := x.cfg.Destruction.VerifyDestroyed(ctx, proto.CloneOf(x.Plan.Fence.Machine))
	now, fresh := x.cfg.Clock.Now(), proof.Freshness
	if err != nil || !proto.Equal(proof.Machine, x.Plan.Fence.Machine) || !validJournalEvidence(proof.Evidence) ||
		!fresh.Authenticated || fresh.ObservedAt.IsZero() || now.Before(fresh.ObservedAt) || !now.Before(fresh.ValidUntil) {
		return false
	}
	// Destruction proves absence of residue, not absence of side effects.
	x.Report.Destroyed, x.Report.Residue = &proof, false
	return true
}

// Settle appends the matching release only after disposal has been proved.
func (c *JournalController) Settle(ctx context.Context, release Release) (Report, error) {
	key := Key{RequestID: release.Fence.GetRequestId(), AttemptID: release.Fence.GetAttemptId()}
	session, err := c.load(ctx, key)
	if err != nil {
		return controllerDenied(err)
	}
	if !proto.Equal(session.Plan.Fence, release.Fence) || strings.TrimSpace(release.LeaseRecordID) == "" {
		return controllerDenied(errStaleGrant)
	}
	if !session.cleared() {
		session.Report.Reason = wire.Reason_REASON_UNRESOLVED
		return session.Report, errUnresolvedEffect
	}
	if err = session.boundary(ctx, BeforeRelease); err != nil {
		return controllerDenied(err)
	}
	head, err := session.refresh(ctx)
	if err != nil {
		return controllerDenied(err)
	}
	if head.release != nil {
		if head.release.RecordId == release.LeaseRecordID && head.release.GetLease().RulingId == release.RulingID {
			return session.Report, nil
		}
		return controllerDenied(errStaleGrant)
	}
	if c.completion != nil || head.sequence != release.ExpectedSequence || !head.owns(session.Grant) ||
		head.Ruling.GetRecordId() != release.RulingID ||
		head.Ruling.GetRuling().GetDecision() != fv.FleetDecision_FLEET_DECISION_RELEASE {
		return controllerDenied(errStaleGrant)
	}
	return session.releaseLease(ctx, release, head.sequence)
}

func (x *exchange) releaseLease(ctx context.Context, release Release, sequence int64) (Report, error) {
	lease := proto.CloneOf(x.Grant.Lease.GetLease())
	lease.RulingId, lease.Released = release.RulingID, true
	record := &fv.FleetRecord{RequestId: x.key.RequestID, RecordId: release.LeaseRecordID,
		Recorded: timestamppb.New(x.cfg.Clock.Now()), SupersedesRecordId: release.Fence.LeaseId,
		Body: &fv.FleetRecord_Lease{Lease: lease}}
	appendErr := x.cfg.Journal.AppendFleetRecords(ctx, fleet.Append{RequestID: x.key.RequestID,
		ExpectedSequence: sequence, Records: []*fv.FleetRecord{record}})
	after, err := x.refresh(ctx)
	if err != nil {
		return controllerDenied(err)
	}
	if !proto.Equal(after.release, record) {
		if appendErr != nil && !after.owns(x.Grant) {
			return controllerDenied(errStaleGrant)
		}
		return controllerDenied(errUnresolvedEffect)
	}
	return x.Report, nil
}

// Disposed checks the durable projection after the private writer has
// removed bootstrap state. A collection alone does not release custody.
func (r Report) Disposed() bool {
	if r.Residue || !completeFence(r.Fence) {
		return false
	}
	if d := r.Destroyed; d != nil {
		return d.Freshness.Authenticated && proto.Equal(d.Machine, r.Fence.Machine) && validJournalEvidence(d.Evidence)
	}
	if r.LinkLost {
		return false
	}
	if r.Cleanup == nil {
		return r.Status.GetPhase() == wire.Phase_PHASE_NOT_STARTED && !r.EffectUncertain && r.ResultID == "" &&
			r.Collection == nil
	}
	if r.Status.GetPhase() != wire.Phase_PHASE_CLEANED || !r.matchesCleanup(r.Cleanup) {
		return false
	}
	return r.collectedResult()
}

func (r Report) collectedResult() bool {
	if r.ResultID == "" {
		return r.Collection == nil && !r.EffectUncertain
	}
	digest, ok := strings.CutPrefix(r.ResultID, "result-")
	return ok && validSHA256(digest) && digest == r.Collection.GetReceiptSha256() &&
		r.ResultID == r.Collection.GetCommittedResultId()
}
