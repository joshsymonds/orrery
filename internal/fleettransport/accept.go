package fleettransport

import (
	"context"
	"io"
	"slices"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// Completion is installed on a managed executor before recovery or use.
// The broker owns the sole compare-and-commit; it cannot acknowledge bytes.
type Completion interface {
	CheckWork(context.Context, *wire.Fence) error
	CheckCancel(context.Context, *wire.Fence, *fleet.AttemptClaim) error
	PublishFleet(context.Context, Report, Committed, int64) error
	ObserveFleet(context.Context, Report) error
	Unstarted(context.Context, Key) bool
}

// BindCompletion is a construction operation. A managed controller never
// falls back to standalone result publication or lease release.
func (c *JournalController) BindCompletion(port Completion) error {
	if c.completion != nil || port == nil {
		return errWorkAuthority
	}
	c.completion = port
	return nil
}

// MatchesGrant includes the immutable admission board and ruling as well as
// the physical owner. The manifest digest comes from private custody.
func MatchesGrant(fence *wire.Fence, grant Grant) bool {
	return completeFence(fence) && proto.Equal(fence, controllerFence(grant, fence.ManifestSha256))
}

// GrantAt returns the immutable admission records for a historical owner.
func GrantAt(h fleet.History, owner fleet.AttemptFence) Grant {
	grant := Grant{Request: h.Request}
	for _, record := range h.Records {
		switch {
		case record.GetBoard() != nil:
			grant.Board = record
		case record.GetRuling() != nil:
			grant.Ruling = record
		case record.RecordId == owner.LeaseID:
			grant.Lease = record
		case record.RecordId == owner.AttemptID:
			grant.Attempt = record
			return grant
		}
	}
	return Grant{}
}

// Reconstruct ownership in append order, not by timestamp or presence of
// an ID somewhere in history. Keep a historical commit readable across
// settlement, but only if the exact grant was current at publication.
type journalHead struct {
	Grant
	sequence  int64
	result    *fv.FleetRecord
	committed Committed
	release   *fv.FleetRecord
	attempts  []string
}

func (h journalHead) owns(grant Grant) bool {
	return h.Lease.GetLease() != nil && !h.Lease.GetLease().Released && h.Attempt.GetAttempt() != nil &&
		proto.Equal(h.Lease, grant.Lease) && proto.Equal(h.Attempt, grant.Attempt) &&
		h.Attempt.GetAttempt().LeaseId == h.Lease.RecordId
}

func (h journalHead) active(grant Grant) bool {
	return h.owns(grant) && h.result == nil && h.Board.GetBoard() != nil &&
		h.Ruling.GetRuling().GetDecision() == fv.FleetDecision_FLEET_DECISION_GRANT &&
		h.Lease.GetLease().RulingId == h.Ruling.RecordId && proto.Equal(h.Ruling, grant.Ruling) && proto.Equal(h.Board, grant.Board)
}

func (x *exchange) history(ctx context.Context) (journalHead, error) {
	history, err := x.cfg.Journal.ReadFleetHistory(ctx, x.key.RequestID)
	if err != nil || history.ValidateLinks() != nil {
		return journalHead{}, errUnresolvedEffect
	}
	if history.Request == nil || !proto.Equal(history.Request, x.Grant.Request) {
		return journalHead{}, errStaleGrant
	}
	head, err := x.scan(history.Records)
	if x.completion != nil && head.committed.Result != nil && head.release == nil {
		return journalHead{}, errUnresolvedEffect
	}
	return head, err
}

func (x *exchange) scan(records []*fv.FleetRecord) (journalHead, error) {
	var head journalHead
	var previous *fv.FleetRecord
	var granted bool
	for _, record := range records {
		switch {
		case record.GetBoard() != nil:
			head.Board, head.Ruling = record, nil
		case record.GetRuling() != nil:
			head.Ruling = record
		case record.GetLease() != nil:
			if record.GetLease().Released && head.owns(x.Grant) {
				head.release = record
			}
			head.Lease = record
		case record.GetAttempt() != nil:
			head.Attempt, head.result = record, nil
			head.attempts = append(head.attempts, record.RecordId)
			if record.RecordId == x.key.AttemptID {
				granted = head.active(x.Grant)
			}
		case record.GetResult() != nil:
			if head.active(x.Grant) && x.matches(previous, record) {
				head.committed = Committed{
					Fence:    x.Plan.Fence,
					Result:   record,
					Readings: previous,
					Receipt:  x.Staged.Receipt,
				}
			}
			head.result = record
		}
		previous = record
	}
	if !granted {
		return journalHead{}, errStaleGrant
	}
	head.sequence = int64(len(records))
	return head, nil
}

func (x *exchange) matches(sample, result *fv.FleetRecord) bool {
	if x.Staged == nil || !sample.GetRecorded().IsValid() || !x.validStage(x.Staged.Receipt) {
		return false
	}
	pair := x.publication(sample.Recorded)
	return proto.Equal(pair[0], sample) && proto.Equal(pair[1], result)
}

// Content-derived record IDs also bind stream hashes, source, tool and
// manifest identity, which are not fields on the R1 process result.
func (x *exchange) publication(at *timestamppb.Timestamp) []*fv.FleetRecord {
	stage := x.Staged
	return []*fv.FleetRecord{
		{RequestId: x.key.RequestID, RecordId: "readings-" + stage.ReceiptSHA256, Recorded: at,
			Body: &fv.FleetRecord_Readings{Readings: stage.Receipt.Readings}},
		{RequestId: x.key.RequestID, RecordId: "result-" + stage.ReceiptSHA256, Recorded: at,
			Evidence: stage.Evidence, Body: &fv.FleetRecord_Result{Result: stage.Receipt.Result}},
	}
}

func (x *exchange) validStage(receipt *wire.Receipt) bool {
	stage := x.Staged
	if stage == nil || !proto.Equal(stage.Fence, x.Plan.Fence) || !proto.Equal(stage.Receipt, receipt) {
		return false
	}
	digest, err := ReceiptSHA256(x.Plan.Fence, receipt)
	if err != nil || digest != stage.ReceiptSHA256 || !x.scoped(receipt) {
		return false
	}
	return matchesEvidence(receipt, stage.Evidence)
}

func matchesEvidence(receipt *wire.Receipt, refs []*fv.FleetEvidence) bool {
	seen := make(map[string]bool)
	for _, evidence := range refs {
		if !validJournalEvidence(evidence) || seen[evidence.ArtifactId] {
			return false
		}
		seen[evidence.ArtifactId] = true
	}
	for _, artifact := range receipt.Artifacts {
		if artifact.GetOutput().GetDelivery() == wire.Delivery_DELIVERY_RETURN &&
			!hasJournalEvidence(refs, artifact.Evidence) {
			return false
		}
	}
	return true
}

// MatchesReceipt checks a sealed proposal against its digest and every
// required returned artifact. It is not proof of a committed publication.
func (pair Committed) MatchesReceipt() bool {
	digest, err := ReceiptSHA256(pair.Fence, pair.Receipt)
	if err != nil || pair.Result.GetRecordId() != "result-"+digest ||
		pair.Readings.GetRecordId() != "readings-"+digest {
		return false
	}
	return proto.Equal(pair.Receipt.GetResult(), pair.Result.GetResult()) &&
		proto.Equal(
			pair.Receipt.GetReadings(),
			pair.Readings.GetReadings(),
		) && matchesEvidence(pair.Receipt, pair.Result.Evidence)
}

func validJournalEvidence(evidence *fv.FleetEvidence) bool {
	return evidence.GetArtifactId() != "" && evidence.SizeBytes >= 0 && validSHA256(evidence.Sha256)
}

func hasJournalEvidence(set []*fv.FleetEvidence, want *fv.FleetEvidence) bool {
	return slices.ContainsFunc(set, func(item *fv.FleetEvidence) bool { return proto.Equal(item, want) })
}

func (x *exchange) scoped(receipt *wire.Receipt) bool {
	manifest, fence := x.Plan.Manifest, x.Plan.Fence
	result, sample := receipt.GetResult(), receipt.GetReadings()
	for _, device := range sample.GetDeviceIds() {
		if !slices.Contains(manifest.DeviceIds, device) {
			return false
		}
	}
	return result.GetAttemptId() == fence.AttemptId && result.LeaseId == fence.LeaseId &&
		proto.Equal(result.Machine, fence.Machine) && sample.GetAttemptId() == fence.AttemptId &&
		proto.Equal(sample.Machine, fence.Machine) && result.Outcome != fv.FleetOutcome_FLEET_OUTCOME_UNSPECIFIED &&
		result.Outcome != fv.FleetOutcome_FLEET_OUTCOME_LOST && receipt.InstalledTreeSha256 == manifest.InstalledTreeSha256 &&
		receipt.ClosureSha256 == manifest.Tool.GetClosureSha256() && proto.Equal(receipt.Base, manifest.Comparison.GetBase())
}

func (x *exchange) accepted(commit Committed) {
	x.Report.ResultID = commit.Result.RecordId
	result := commit.Result.GetResult()
	x.Report.EffectUncertain = result.EffectUncertain || result.Outcome == fv.FleetOutcome_FLEET_OUTCOME_UNCERTAIN
}

func (x *exchange) publish(ctx context.Context) error {
	if opErr := x.boundary(ctx, BeforeCommit); opErr != nil {
		return opErr
	}
	if _, err := x.authorize(ctx); err != nil {
		return err
	}
	head, err := x.history(ctx)
	if err != nil {
		return err
	}
	if !head.active(x.Grant) {
		return errStaleGrant
	}
	if !x.currentRevision(ctx) {
		return errUnresolvedEffect
	}
	batch := fleet.Append{RequestID: x.key.RequestID, ExpectedSequence: head.sequence,
		Records: x.publication(timestamppb.New(x.cfg.Clock.Now()))}
	var appendErr error
	if x.completion == nil {
		appendErr = x.cfg.Journal.AppendFleetRecords(ctx, batch)
	} else {
		pair := Committed{
			Fence:    x.Plan.Fence,
			Readings: batch.Records[0],
			Result:   batch.Records[1],
			Receipt:  x.Staged.Receipt,
		}
		appendErr = x.completion.PublishFleet(ctx, x.Report, pair, head.sequence)
	}
	// Even a successful reply isn't a token. In particular never acknowledge
	// or reclaim on an ambiguous failure until the exact pair can be read.
	after, err := x.history(ctx)
	if err != nil {
		return err
	}
	if after.committed.Result == nil || (x.completion != nil && after.release == nil) {
		if appendErr != nil && !after.active(x.Grant) {
			return errStaleGrant
		}
		return errUnresolvedEffect
	}
	x.Report.Released = after.release != nil
	x.accepted(after.committed)
	return x.save(ctx)
}

// ReadResult reconstructs a committed publication from immutable R1 records.
func (c *JournalController) ReadResult(ctx context.Context, key Key) (Committed, error) {
	session, err := c.load(ctx, key)
	if err != nil {
		return Committed{}, err
	}
	head, err := session.history(ctx)
	if err != nil {
		return Committed{}, err
	}
	if head.committed.Result == nil {
		return Committed{}, errUnresolvedEffect
	}
	return head.committed, nil
}

// OpenResult opens only evidence named by the verified result record.
func (c *JournalController) OpenResult(ctx context.Context, key Key, id string) (io.ReadCloser, error) {
	commit, err := c.ReadResult(ctx, key)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(
		commit.Result.Evidence,
		func(evidence *fv.FleetEvidence) bool { return evidence.ArtifactId == id },
	) {
		return nil, errReturnIntegrity
	}
	reader, err := c.cfg.Returns.Open(ctx, commit, id)
	if err != nil {
		return nil, errReturnIntegrity
	}
	return reader, nil
}

// ReadReceipt projects custody and journal status without exposing staged output.
func (c *JournalController) ReadReceipt(ctx context.Context, key Key) (Report, error) {
	session, err := c.load(ctx, key)
	if err != nil {
		return controllerDenied(err)
	}
	_, err = session.refresh(ctx)
	if err != nil {
		return controllerDenied(err)
	}
	return session.Report, nil
}

func (x *exchange) refresh(ctx context.Context) (journalHead, error) {
	head, err := x.history(ctx)
	if err != nil {
		return journalHead{}, err
	}
	if head.committed.Result != nil {
		x.accepted(head.committed)
	} else if x.Report.ResultID != "" {
		return journalHead{}, errReturnIntegrity
	}
	x.Report.Released = head.release != nil
	return head, nil
}

// ActiveGrant verifies the authenticated journal head without requiring a
// completed tool closure. The caller supplies the durable preparation fence.
func (read OwnerEvidence) ActiveGrant(fence *wire.Fence, route fleet.Route) (Grant, error) {
	in := read.Intent
	if in.CancelRequested || in.Route != route || !proto.Equal(in.Plan.Fence, fence) ||
		!MatchesGrant(fence, in.Grant) || !linkedSourceGrant(in.Grant) || read.History.ValidateLinks() != nil ||
		!proto.Equal(in.Grant.Request, read.History.Request) || len(read.Pins) != len(in.Grant.Request.Keys) {
		return Grant{}, errStaleGrant
	}
	for _, pin := range read.Pins {
		if !proto.Equal(pin, in.Grant.Request.Pins) {
			return Grant{}, errStaleGrant
		}
	}
	session := exchange{key: ownerKey(fence), Intent: Intent{Grant: in.Grant}}
	head, err := session.scan(read.History.Records)
	if err != nil || !head.active(in.Grant) {
		return Grant{}, errStaleGrant
	}
	return in.Grant, nil
}

// BuildEvidence checks the recovered worker, local site, lease and live
// journal before the final closure-bound execution plan can be assembled.
func (a *DestinationAuthority) BuildEvidence(ctx context.Context, key Key) (OwnerEvidence, error) {
	current := a.linkCheck()
	if a.Evidence == nil || current == nil || !current() {
		return OwnerEvidence{}, errWorkerAuthority
	}
	read, err := a.Evidence(ctx, key)
	intent := read.Intent
	if err != nil || !validIntentKey(key, intent) || !linkedSourceGrant(intent.Grant) ||
		!supportedRequest(intent.Grant.Request) {
		return OwnerEvidence{}, errWorkerAuthority
	}
	access, err := a.Site.Current(ctx, intent.Grant, intent.Route)
	if err != nil || !a.matchesEvidence(access, read) {
		return OwnerEvidence{}, errWorkerAuthority
	}
	latest, err := a.recheckEvidence(ctx, access, read, current)
	if err != nil {
		return OwnerEvidence{}, err
	}
	session := exchange{key: key, Intent: intent, JournalController: NewController(ControllerConfig{
		Hooks: Hooks{Clock: a.Clock}, Checker: fleet.Constraints{},
	})}
	head, err := session.scan(latest.History.Records)
	if err != nil || !session.workerLaunch(head, access) || !current() {
		return OwnerEvidence{}, errWorkerAuthority
	}
	return latest, nil
}

// DeliveryFence reopens the promoted, still reserved execution. The worker
// independently checks its bootstrap marker and live journal on every call.
func DeliveryFence(ctx context.Context, root string, grant Grant, route fleet.Route) (*wire.Fence, error) {
	key := Key{RequestID: grant.Request.GetRequestId(), AttemptID: grant.Attempt.GetRecordId()}
	if privateDirectory(root, false) != nil || key.RequestID == "" || key.AttemptID == "" {
		return nil, errStaleGrant
	}
	in, rev, err := (intentFiles{root}).Load(ctx, key)
	if err != nil || rev == 0 || !in.stageable() || !sameGrant(in.Grant, grant) || in.Route != route ||
		in.Plan.Manifest.GetTool() == nil {
		return nil, errStaleGrant
	}
	return in.Plan.Fence, nil
}
