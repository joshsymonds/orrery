package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"

	"github.com/joshsymonds/orrery/internal/fleet"
)

// RulingJournal is separate from the R1 Journal. The transaction boundary is
// here because only the controller knows GrantRow and operator HoldRow.
// Implementations compare all supplied heads and commit everything or nothing.
type RulingJournal interface {
	CommitFleet(context.Context, FleetCommit) error
	RestoreFleet(context.Context) (FleetRestore, error)
	ReadFleetSnapshot(context.Context, string) (fleet.BoardPage, error)
}

// FleetCommit is a single writer transaction, not a sequence of public
// Journal/AddGrant calls. ExpectedGeneration is required for reservation or
// exclusion changes; nil permits independent inbox appends. Snapshot is the
// complete redacted board, persisted before invoking the judge.
type FleetCommit struct {
	ExpectedGeneration *int64
	Intakes            []fleet.Intake
	Snapshot           *fleet.BoardPage
	Decision           *FleetDecision
	Changes            []FleetChange
	Appends            []fleet.Append
	Reserve            []GrantRow
	Release            []fleet.AttemptFence
	Reasons            []fleet.Reason
	Holds              []fleet.WardenHold
	LiftIDs            []string
	Claims             []fleet.AttemptClaim
	Finishes           []FleetFinish
	Reoffers           []FleetReoffer
}

// FleetChange advances one revision, including for cancellation and reoffer.
// PreviousAttemptID links a new offer to its predecessor without replacing R1.
type FleetChange struct {
	Expected                 fleet.RequestVersion
	State, PreviousAttemptID string
}

// FleetDecision binds the ordered actions and acknowledgements to one board.
// Each affected revision appears once even if multiple actions name it.
type FleetDecision struct {
	ID          string
	Decided     time.Time
	Batch       fleet.Batch
	Targets     []FleetTarget
	Allocations map[string]fleet.Allocation // keyed by lease record ID
	// Presence selects joined transport custody; true also permits a
	// positively interrupted execution to be offered again.
	Managed map[string]bool
	Clients map[string]fleet.ClientLease // lease ID, disjoint from Managed
}

// FleetTarget records the revision the decision saw and the time it spent waiting.
type FleetTarget struct {
	Version  fleet.RequestVersion
	RulingID string // R1 link, absent for diagnostic intake
	Latency  time.Duration
}

// FleetFinish points at a result appended in the same transaction. A claim
// without a result is unresolved, not an invitation to repeat the stop.
type FleetFinish struct {
	AttemptID, ClaimID, ResultID string
}

// FleetReoffer links one completed attempt to its next waiting revision.
type FleetReoffer struct {
	AttemptID, ResultID string
	Revision            int64
}

// FleetRestore is one consistent read, including reservations predating R1.
// No callback, launch, release or notification runs as part of restoration.
type FleetRestore struct {
	Generation    int64
	Queue         []FleetQueueEntry
	Histories     []fleet.History
	Grants        []GrantRow
	OperatorHolds []HoldRow
	Holds         []fleet.WardenHold
	Pending       []fleet.Reason
	Decisions     []FleetDecision
	Claims        []fleet.AttemptClaim
	Finishes      []FleetFinish
	Reoffers      []FleetReoffer
}

// FleetQueueEntry restores a queue revision alongside its R1 history or diagnostic.
type FleetQueueEntry struct {
	Version                  fleet.RequestVersion
	State, PreviousAttemptID string
	Arrived                  time.Time
	Diagnostic               *fleet.DiagnosticIntake
}

var _ RulingJournal = (*Store)(nil)

// Fleet queue states distinguish a committed reservation from its single start.
const (
	FleetWaiting   = "waiting"
	FleetReserved  = "reserved"
	FleetStarted   = "started"
	FleetDeclined  = "declined"
	FleetCancelled = "cancelled"
	FleetFinished  = "finished"
	FleetCleaning  = "cleaning"
	FleetUncertain = "uncertain"
	FleetUnstarted = "unstarted"
	FleetDestroyed = "destroyed"
)

func compared(rows int64, err error) error {
	if err != nil {
		return err
	}
	if rows != 1 {
		return fleet.ErrStaleRuling
	}
	return nil
}

// Independent grant, operator and R1 writes also invalidate outstanding boards.
func bumpFleet(ctx context.Context, queries *sqlcgen.Queries) error {
	generation, err := queries.FleetGeneration(ctx)
	if err != nil {
		return fmt.Errorf("read fleet generation: %w", err)
	}
	return compared(queries.AdvanceFleetGeneration(ctx, generation))
}

// CommitFleet compares and applies the whole transition under BEGIN IMMEDIATE.
// Only independent inbox appends and snapshot publication leave the head alone.
func (s *Store) CommitFleet(ctx context.Context, change FleetCommit) error {
	if s == nil || s.read == nil {
		return fleet.ErrRulingsUnavailable
	}
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if f := s.intervention.Load(); f != nil && change.touchesIntervention(f) {
			return fleet.ErrStaleRuling
		}
		if err := change.apply(ctx, queries); err != nil {
			return fmt.Errorf("commit fleet: %w", err)
		}
		return nil
	})
}

func (change FleetCommit) touchesIntervention(fence *interventionFence) bool {
	for _, update := range change.Changes {
		if update.Expected.RequestID == fence.request {
			return true
		}
	}
	for _, batch := range change.Appends {
		if batch.RequestID == fence.request {
			return true
		}
	}
	for _, claim := range change.Claims {
		if claim.Attempt.RequestID == fence.request {
			return true
		}
	}
	for _, release := range change.Release {
		if release.GrantID == fence.grant {
			return true
		}
	}
	return false
}

func (change FleetCommit) apply(ctx context.Context, queries *sqlcgen.Queries) error {
	if change.Snapshot != nil {
		if err := change.snapshot(ctx, queries); err != nil {
			return err
		}
	}
	queue := len(change.Intakes) + len(change.Changes) + len(change.Appends)
	ownership := len(change.Reserve) + len(change.Release)
	ownership += len(change.Claims) + len(change.Finishes) + len(change.Reoffers)
	if change.Decision == nil && queue+ownership+len(change.Holds)+len(change.LiftIDs) == 0 {
		return change.publishEvents(ctx, queries)
	}
	if change.ExpectedGeneration == nil {
		return fleet.ErrStaleRuling
	}
	if compareErr := compared(queries.AdvanceFleetGeneration(ctx, *change.ExpectedGeneration)); compareErr != nil {
		return compareErr
	}
	if err := change.checkHeads(ctx, queries); err != nil {
		return err
	}
	if err := change.advanceQueue(ctx, queries); err != nil {
		return err
	}
	if err := change.decide(ctx, queries); err != nil {
		return err
	}
	if err := change.inbox(ctx, queries); err != nil {
		return err
	}
	if err := change.fences(ctx, queries); err != nil {
		return err
	}
	return change.updateGrants(ctx, queries)
}

func (change FleetCommit) updateGrants(ctx context.Context, queries *sqlcgen.Queries) error {
	for _, release := range change.Release {
		if err := endGrantTx(ctx, queries, release.GrantID); err != nil {
			return err
		}
	}
	for _, row := range change.Reserve {
		if err := addGrantTx(ctx, queries, row); err != nil {
			return err
		}
	}
	return nil
}

func (change FleetCommit) publishEvents(ctx context.Context, queries *sqlcgen.Queries) error {
	if change.ExpectedGeneration != nil {
		head, err := queries.FleetGeneration(ctx)
		if err != nil {
			return fmt.Errorf("read event generation: %w", err)
		}
		if head != *change.ExpectedGeneration {
			return fleet.ErrStaleRuling
		}
	}
	return change.inbox(ctx, queries)
}

func (change FleetCommit) advanceQueue(ctx context.Context, queries *sqlcgen.Queries) error {
	for _, item := range change.Intakes {
		if err := insertIntake(ctx, queries, item); err != nil {
			return err
		}
	}
	for _, batch := range change.Appends {
		if err := appendFleetRecordsTx(ctx, queries, batch); err != nil {
			return err
		}
	}
	for _, entry := range change.Changes {
		if compareErr := compared(
			queries.AdvanceFleetQueueEntry(
				ctx,
				sqlcgen.AdvanceFleetQueueEntryParams{
					State: entry.State,
					PreviousAttempt: sql.NullString{
						String: entry.PreviousAttemptID,
						Valid:  entry.PreviousAttemptID != "",
					},
					RequestID: entry.Expected.RequestID,
					Revision:  entry.Expected.Revision,
				},
			),
		); compareErr != nil {
			return compareErr
		}
	}
	return nil
}

// Controller-only projections are not wire messages. Version their stored
// shape so an incompatible reader cannot silently recover an empty board.
type projection interface {
	fleet.BoardPage | fleet.Reason | fleet.DiagnosticIntake
}

type storedProjection[Value projection] struct {
	Version int    `json:"version"`
	Value   *Value `json:"value"`
}

func encodeProjection[Value projection](value *Value) ([]byte, error) {
	data, err := json.Marshal(storedProjection[Value]{Version: 1, Value: value})
	if err != nil {
		return nil, fmt.Errorf("encode fleet projection: %w", err)
	}
	return data, nil
}

func decodeProjection[Value projection](text string, dest *Value) error {
	var data storedProjection[Value]
	if err := json.Unmarshal([]byte(text), &data); err != nil {
		return fmt.Errorf("decode fleet projection: %w", err)
	}
	if data.Version != 1 || data.Value == nil {
		return errors.New("unknown fleet projection")
	}
	*dest = *data.Value
	return nil
}

func insertIntake(ctx context.Context, queries *sqlcgen.Queries, item fleet.Intake) error {
	params := sqlcgen.InsertFleetQueueEntryParams{State: FleetWaiting}
	switch {
	case item.Request != nil && item.Diagnostic == nil:
		if err := saveFleetRequestTx(ctx, queries, item.Request); err != nil {
			return err
		}
		params.RequestID = item.Request.RequestId
		params.BoundID = nullText(params.RequestID)
		params.ArrivedUsec = item.Request.Arrived.AsTime().UnixMicro()
	case item.Diagnostic != nil && item.Request == nil && !item.Diagnostic.Arrived.IsZero():
		raw, err := encodeProjection(item.Diagnostic)
		if err != nil {
			return fmt.Errorf("encode diagnostic: %w", err)
		}
		params.RequestID = item.Diagnostic.RequestID
		params.Diagnostic = nullText(string(raw))
		params.ArrivedUsec = item.Diagnostic.Arrived.UnixMicro()
	default:
		return errors.New("need one fleet intake")
	}
	if err := queries.InsertFleetQueueEntry(ctx, params); err != nil {
		return fmt.Errorf("queue occurrence: %w", err)
	}
	return nil
}

func (change FleetCommit) snapshot(ctx context.Context, queries *sqlcgen.Queries) error {
	page := change.Snapshot
	head, err := queries.FleetGeneration(ctx)
	if err != nil {
		return fmt.Errorf("snapshot generation: %w", err)
	}
	if page.Snapshot.Generation != head || page.Next != "" ||
		change.ExpectedGeneration != nil && *change.ExpectedGeneration != head {
		return fleet.ErrStaleRuling
	}
	raw, err := encodeProjection(page)
	if err != nil {
		return fmt.Errorf("encode board: %w", err)
	}
	if err = queries.InsertFleetSnapshot(
		ctx,
		sqlcgen.InsertFleetSnapshotParams{
			SnapshotID: page.Snapshot.ID,
			Generation: head,
			TakenUsec:  page.AsOf.UnixMicro(),
			Board:      string(raw),
		},
	); err != nil {
		return fmt.Errorf("publish snapshot: %w", err)
	}
	return nil
}

func (change FleetCommit) checkHeads(ctx context.Context, queries *sqlcgen.Queries) error {
	rows, err := queries.ListFleetQueue(ctx)
	if err != nil {
		return fmt.Errorf("queue heads: %w", err)
	}
	heads := make(map[string]fleet.RequestVersion)
	for _, row := range rows {
		heads[row.RequestID] = fleet.RequestVersion{RequestID: row.RequestID, Revision: row.Revision}
	}
	seen := make(map[string]bool)
	for _, entry := range change.Changes {
		id := entry.Expected.RequestID
		head := heads[id]
		records, readErr := queries.ListFleetRecords(ctx, id)
		if readErr != nil {
			return fmt.Errorf("history head: %w", readErr)
		}
		head.Sequence = int64(len(records))
		if head != entry.Expected || seen[id] {
			return fleet.ErrStaleRuling
		}
		seen[id] = true
		heads[id] = head
	}
	if change.Decision != nil {
		for _, target := range change.Decision.Targets {
			if !seen[target.Version.RequestID] || heads[target.Version.RequestID] != target.Version {
				return fleet.ErrStaleRuling
			}
		}
	}
	return change.checkOwnership(ctx, queries)
}

// FleetOwner finds the current unreleased lease and exact owning attempt.
func FleetOwner(history fleet.History) (fleet.AttemptFence, *fleetv1.FleetRecord) {
	var lease, attempt *fleetv1.FleetRecord
	for _, record := range history.Records {
		if record.GetLease() != nil {
			lease = record
			attempt = nil
		}
		if record.GetAttempt() != nil {
			attempt = record
		}
	}
	if lease == nil || lease.GetLease().Released {
		return fleet.AttemptFence{}, nil
	}
	body := lease.GetLease()
	return fleet.AttemptFence{
		RequestID: history.Request.RequestId,
		AttemptID: attempt.GetRecordId(),
		LeaseID:   lease.RecordId,
		GrantID:   body.GrantId,
		HolderID:  body.HolderId,
		Machine:   body.Machine,
	}, lease
}

// SameAttempt compares even the authenticated machine incarnation.
func SameAttempt(left, right fleet.AttemptFence) bool {
	return left.AttemptID != "" && left.AttemptID == right.AttemptID && left.LeaseID == right.LeaseID &&
		left.RequestID == right.RequestID &&
		left.GrantID == right.GrantID &&
		left.HolderID == right.HolderID &&
		proto.Equal(left.Machine, right.Machine)
}

func (change FleetCommit) checkOwnership(ctx context.Context, queries *sqlcgen.Queries) error {
	if err := change.checkEnds(); err != nil {
		return err
	}
	owners := slices.Clone(change.Release)
	for _, claim := range change.Claims {
		owners = append(owners, claim.Attempt)
	}
	if len(owners) != 0 {
		grants, err := queries.ListGrants(ctx)
		if err != nil {
			return fmt.Errorf("check owned grants: %w", err)
		}
		for _, owner := range owners {
			if !slices.ContainsFunc(grants, func(row sqlcgen.Grant) bool { return row.ID == owner.GrantID }) {
				return fleet.ErrStaleRuling
			}
		}
	}
	for _, owner := range owners {
		row, err := queries.GetFleetRequest(ctx, owner.RequestID)
		if err != nil {
			return fmt.Errorf("claim request: %w", err)
		}
		history, err := loadFleetHistory(ctx, queries, row)
		if err != nil {
			return err
		}
		live, _ := FleetOwner(history)
		if !SameAttempt(live, owner) {
			return fleet.ErrStaleRuling
		}
	}
	return change.checkReservations(ctx, queries)
}

// A claim may stand alone. Neither half of a finish may: the exact result,
// release ruling, superseding lease and queue successor must travel together.
func (change FleetCommit) checkEnds() error {
	results, releases, rulings := 0, 0, 0
	for _, batch := range change.Appends {
		for _, record := range batch.Records {
			if record.GetRuling().GetDecision() == fleetv1.FleetDecision_FLEET_DECISION_RELEASE {
				rulings++
			}
			if record.GetResult() != nil {
				results++
			}
			if record.GetLease().GetReleased() {
				releases++
			}
		}
	}
	if rulings != releases || results != len(change.Finishes) || releases != len(change.Release) ||
		results != releases {
		return fleet.ErrStaleRuling
	}
	for _, owner := range change.Release {
		if !change.joined(owner) {
			return fleet.ErrStaleRuling
		}
	}
	return nil
}

func (change FleetCommit) joined(owner fleet.AttemptFence) bool {
	id := owner.RequestID
	index := slices.IndexFunc(change.Finishes, func(f FleetFinish) bool { return f.AttemptID == owner.AttemptID })
	if index < 0 {
		return false
	}
	resultID := change.Finishes[index].ResultID
	return slices.ContainsFunc(change.Changes, func(entry FleetChange) bool {
		return entry.Expected.RequestID == id && entry.PreviousAttemptID == owner.AttemptID &&
			(entry.State == FleetFinished || entry.State == FleetCleaning || entry.State == FleetUnstarted ||
				entry.State == FleetUncertain || entry.State == FleetWaiting)
	}) && change.hasRecord(id, func(record *fleetv1.FleetRecord) bool {
		return record.GetRecordId() == resultID && record.GetResult().GetAttemptId() == owner.AttemptID
	}) && change.hasRecord(id, func(record *fleetv1.FleetRecord) bool {
		lease := record.GetLease()
		return lease.GetReleased() && record.SupersedesRecordId == owner.LeaseID &&
			change.hasRecord(id, func(link *fleetv1.FleetRecord) bool {
				return link.RecordId == lease.RulingId &&
					link.GetRuling().GetDecision() == fleetv1.FleetDecision_FLEET_DECISION_RELEASE
			})
	})
}

func (change FleetCommit) hasRecord(id string, match func(*fleetv1.FleetRecord) bool) bool {
	for _, batch := range change.Appends {
		if (id == "" || id == batch.RequestID) && slices.ContainsFunc(batch.Records, match) {
			return true
		}
	}
	return false
}

func (change FleetCommit) checkReservations(ctx context.Context, queries *sqlcgen.Queries) error {
	// A replacement lease would silently displace an unfinished owner.
	// Only a reservation for a waiting revision can introduce one.
	for _, batch := range change.Appends {
		if !change.reservesOwnership(batch) {
			return fleet.ErrStaleRuling
		}
	}
	if len(change.Reserve) == 0 {
		return nil
	}
	if change.Decision == nil {
		return fleet.ErrStaleRuling
	}
	holds, err := holdsTx(ctx, queries)
	if err != nil {
		return err
	}
	for _, row := range change.Reserve {
		if !change.authorized(row) {
			return fleet.ErrStaleRuling
		}
		for _, member := range row.Members {
			if slices.ContainsFunc(holds, func(hold HoldRow) bool {
				return hold.Member == member.Member && (hold.Host == "" || hold.Host == member.Host)
			}) {
				return fleet.ErrStaleRuling
			}
		}
	}
	return nil
}

func (change FleetCommit) reservesOwnership(batch fleet.Append) bool {
	for _, record := range batch.Records {
		grant := record.GetAttempt().GetGrantId()
		if lease := record.GetLease(); lease != nil && !lease.Released {
			grant = lease.GrantId
		}
		if grant != "" && !slices.ContainsFunc(change.Reserve, func(row GrantRow) bool { return row.ID == grant }) {
			return false
		}
	}
	return true
}

func selectedMember(held GrantMember, selected fleet.Member) bool {
	return held.Host == selected.Host && held.Pool == selected.Pool && held.Member == selected.Name
}

func (change FleetCommit) authorized(row GrantRow) bool {
	for _, action := range change.Decision.Batch.Actions {
		place := action.Placement
		if action.Kind != fleet.Admit || action.Target == nil || place == nil {
			continue
		}
		if !slices.EqualFunc(row.Members, place.Members, selectedMember) {
			continue
		}
		id := action.Target.RequestID
		if change.hasRecord(id, func(record *fleetv1.FleetRecord) bool {
			attempt := record.GetAttempt()
			if attempt == nil || attempt.GrantId != row.ID || attempt.HolderId != place.HolderID ||
				!proto.Equal(attempt.Machine, place.Destination) {
				return false
			}
			_, charged := change.Decision.Allocations[attempt.LeaseId]
			return charged && change.hasRecord(id, func(link *fleetv1.FleetRecord) bool {
				return link.RecordId == attempt.LeaseId && link.GetLease() != nil &&
					slices.Equal(link.GetLease().DeviceIds, place.DeviceIDs)
			})
		}) {
			return true
		}
	}
	return false
}

// Keep the ordered batch readable as a Batch, with physical charges beside it.
type storedDecision struct {
	fleet.Batch
	Allocations map[string]fleet.Allocation  `json:"allocations,omitempty"`
	Managed     map[string]bool              `json:"managed,omitempty"`
	Clients     map[string]fleet.ClientLease `json:"clients,omitempty"`
}

func (d storedDecision) validateCustody() error {
	for id, lease := range d.Clients {
		_, managed := d.Managed[id]
		_, charged := d.Allocations[id]
		if id == "" || managed || !charged || !lease.Valid() {
			return fleet.ErrStaleRuling
		}
	}
	return nil
}

func (d FleetDecision) encodeActions() ([]byte, error) {
	data := storedDecision{d.Batch, d.Allocations, d.Managed, d.Clients}
	if err := data.validateCustody(); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("encode actions: %w", err)
	}
	return raw, nil
}

func decodeActions(raw []byte) (FleetDecision, error) {
	var data storedDecision
	if err := json.Unmarshal(raw, &data); err != nil {
		return FleetDecision{}, fmt.Errorf("decode actions: %w", err)
	}
	if err := data.validateCustody(); err != nil {
		return FleetDecision{}, err
	}
	return FleetDecision{
		Batch:       data.Batch,
		Allocations: data.Allocations,
		Managed:     data.Managed,
		Clients:     data.Clients,
	}, nil
}

func (change FleetCommit) decide(ctx context.Context, queries *sqlcgen.Queries) error {
	decision := change.Decision
	if decision == nil {
		if len(change.Holds)+len(change.LiftIDs) != 0 {
			return fleet.ErrStaleRuling
		}
		return nil
	}
	ref := decision.Batch.Snapshot
	page, err := readRulingSnapshot(ctx, queries, ref.ID)
	if err != nil {
		return err
	}
	if page.Snapshot != ref || ref.Generation != *change.ExpectedGeneration {
		return fleet.ErrStaleRuling
	}
	raw, err := decision.encodeActions()
	if err != nil {
		return err
	}
	if err = queries.InsertFleetDecision(
		ctx,
		sqlcgen.InsertFleetDecisionParams{
			DecisionID:  decision.ID,
			SnapshotID:  ref.ID,
			DecidedUsec: decision.Decided.UnixMicro(),
			Actions:     string(raw),
		},
	); err != nil {
		return fmt.Errorf("record decision: %w", err)
	}
	for _, target := range decision.Targets {
		version := target.Version
		if !slices.ContainsFunc(page.Waiting, func(item fleet.WaitingRequest) bool { return item.Version == version }) {
			return fleet.ErrStaleRuling
		}
		if err = queries.InsertFleetDecisionTarget(
			ctx,
			sqlcgen.InsertFleetDecisionTargetParams{
				DecisionID:  decision.ID,
				RequestID:   version.RequestID,
				Revision:    version.Revision,
				Sequence:    version.Sequence,
				LatencyUsec: target.Latency.Microseconds(),
				RulingID:    sql.NullString{String: target.RulingID, Valid: target.RulingID != ""},
			},
		); err != nil {
			return fmt.Errorf("record target: %w", err)
		}
	}
	for _, id := range decision.Batch.Ack {
		if !slices.ContainsFunc(
			page.Reasons,
			func(reason fleet.Reason) bool { return reason.ID == id && !reason.Due.After(decision.Decided) },
		) {
			return fleet.ErrStaleRuling
		}
		if compareErr := compared(
			queries.AckFleetReason(
				ctx,
				sqlcgen.AckFleetReasonParams{AcknowledgedBy: nullText(decision.ID), ReasonID: id},
			),
		); compareErr != nil {
			return compareErr
		}
	}
	return nil
}

func (change FleetCommit) inbox(ctx context.Context, queries *sqlcgen.Queries) error {
	for _, reason := range change.Reasons {
		raw, err := encodeProjection(&reason)
		if err != nil {
			return fmt.Errorf("encode event: %w", err)
		}
		if err = queries.InsertFleetReason(
			ctx,
			sqlcgen.InsertFleetReasonParams{
				ReasonID:   reason.ID,
				IncidentID: reason.IncidentID,
				Lane:       string(reason.Lane),
				RaisedUsec: reason.Raised.UnixMicro(),
				DueUsec:    reason.Due.UnixMicro(),
				Detail:     string(raw),
			},
		); err != nil {
			return fmt.Errorf("raise event: %w", err)
		}
	}
	for _, hold := range change.Holds {
		if hold.DecisionID != change.Decision.ID {
			return fleet.ErrStaleRuling
		}
		raw, err := json.Marshal(hold.Scope)
		if err != nil {
			return fmt.Errorf("encode hold: %w", err)
		}
		if err = queries.InsertFleetWardenHold(
			ctx,
			sqlcgen.InsertFleetWardenHoldParams{
				HoldID:     hold.ID,
				DecisionID: hold.DecisionID,
				Reason:     hold.Reason,
				Scope:      string(raw),
				LookID:     hold.LookID,
			},
		); err != nil {
			return fmt.Errorf("hold: %w", err)
		}
	}
	for _, id := range change.LiftIDs {
		if compareErr := compared(
			queries.LiftFleetWardenHold(
				ctx,
				sqlcgen.LiftFleetWardenHoldParams{LiftedBy: nullText(change.Decision.ID), HoldID: id},
			),
		); compareErr != nil {
			return compareErr
		}
	}
	return nil
}

func (change FleetCommit) fences(ctx context.Context, queries *sqlcgen.Queries) error {
	for _, claim := range change.Claims {
		if err := queries.ClaimFleetAttempt(
			ctx,
			sqlcgen.ClaimFleetAttemptParams{
				AttemptID:   claim.Attempt.AttemptID,
				RequestID:   claim.Attempt.RequestID,
				ClaimID:     claim.ID,
				Cause:       claim.Cause,
				ClaimedUsec: claim.Claimed.UnixMicro(),
			},
		); err != nil {
			return fmt.Errorf("claim: %w", err)
		}
	}
	for _, finish := range change.Finishes {
		if !change.hasRecord("", func(record *fleetv1.FleetRecord) bool {
			return record.GetRecordId() == finish.ResultID && record.GetResult().GetAttemptId() == finish.AttemptID
		}) {
			return fleet.ErrStaleRuling
		}
		if compareErr := compared(
			queries.FinishFleetAttempt(
				ctx,
				sqlcgen.FinishFleetAttemptParams{
					AttemptID: finish.AttemptID,
					ClaimID:   finish.ClaimID,
					ResultID:  nullText(finish.ResultID),
				},
			),
		); compareErr != nil {
			return compareErr
		}
	}
	for _, offer := range change.Reoffers {
		if !slices.ContainsFunc(change.Changes, func(entry FleetChange) bool {
			return entry.PreviousAttemptID == offer.AttemptID && entry.Expected.Revision+1 == offer.Revision &&
				entry.State == FleetWaiting
		}) {
			return fleet.ErrStaleRuling
		}
		if compareErr := compared(
			queries.ReofferFleetAttempt(
				ctx,
				sqlcgen.ReofferFleetAttemptParams{
					AttemptID:         offer.AttemptID,
					ResultID:          nullText(offer.ResultID),
					ReofferedRevision: sql.NullInt64{Int64: offer.Revision, Valid: true},
				},
			),
		); compareErr != nil {
			return compareErr
		}
	}
	return nil
}

// ReadFleetSnapshot reads only the immutable board named by id.
func (s *Store) ReadFleetSnapshot(ctx context.Context, id string) (fleet.BoardPage, error) {
	if s == nil || s.read == nil {
		return fleet.BoardPage{}, fleet.ErrRulingsUnavailable
	}
	return readRulingSnapshot(ctx, sqlcgen.New(s.read), id)
}

func readRulingSnapshot(ctx context.Context, queries *sqlcgen.Queries, id string) (fleet.BoardPage, error) {
	var page fleet.BoardPage
	row, err := queries.GetFleetSnapshot(ctx, id)
	if err != nil {
		return page, fmt.Errorf("read board: %w", err)
	}
	if err = decodeProjection(row.Board, &page); err != nil {
		return fleet.BoardPage{}, fmt.Errorf("decode board: %w", err)
	}
	if page.Snapshot.ID != id || page.Snapshot.Generation != row.Generation {
		return fleet.BoardPage{}, fleet.ErrStaleRuling
	}
	return page, nil
}

// RestoreFleet reads all ownership and scheduling facts from one SQLite snapshot.
func (s *Store) RestoreFleet(ctx context.Context) (FleetRestore, error) {
	var state FleetRestore
	if s == nil || s.read == nil {
		return state, fleet.ErrRulingsUnavailable
	}
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return state, fmt.Errorf("begin fleet restore: %w", err)
	}
	queries := sqlcgen.New(tx)
	for _, read := range []func(context.Context, *sqlcgen.Queries) error{state.readOwners, state.readQueue, state.readInbox, state.readFences} {
		if err = read(ctx, queries); err != nil {
			return FleetRestore{}, errors.Join(err, tx.Rollback())
		}
	}
	if err = tx.Commit(); err != nil {
		return FleetRestore{}, fmt.Errorf("end fleet restore: %w", err)
	}
	return state, nil
}

func (state *FleetRestore) readOwners(ctx context.Context, queries *sqlcgen.Queries) error {
	var err error
	if state.Generation, err = queries.FleetGeneration(ctx); err != nil {
		return fmt.Errorf("fleet head: %w", err)
	}
	if state.Grants, err = grantsTx(ctx, queries); err != nil {
		return err
	}
	if state.OperatorHolds, err = holdsTx(ctx, queries); err != nil {
		return err
	}
	rows, err := queries.ListFleetRequestsForReclaim(ctx)
	if err != nil {
		return fmt.Errorf("read fleet requests: %w", err)
	}
	for _, row := range rows {
		history, readErr := readFleetHistory(ctx, queries, row)
		if readErr != nil {
			return readErr
		}
		state.Histories = append(state.Histories, history)
	}
	return nil
}

func (state *FleetRestore) readQueue(ctx context.Context, queries *sqlcgen.Queries) error {
	decisions, err := queries.ListFleetDecisions(ctx)
	if err != nil {
		return fmt.Errorf("read decisions: %w", err)
	}
	index := make(map[string]int)
	for _, row := range decisions {
		decision, decodeErr := decodeActions([]byte(row.Actions))
		if decodeErr != nil {
			return decodeErr
		}
		decision.ID = row.DecisionID
		decision.Decided = time.UnixMicro(row.DecidedUsec)
		index[row.DecisionID] = len(state.Decisions)
		state.Decisions = append(state.Decisions, decision)
	}
	rows, err := queries.ListFleetQueue(ctx)
	if err != nil {
		return fmt.Errorf("read queue: %w", err)
	}
	histories := make(map[string]fleet.History)
	for _, history := range state.Histories {
		histories[history.Request.RequestId] = history
	}
	for _, row := range rows {
		history := histories[row.RequestID]
		entry := FleetQueueEntry{
			Version: fleet.RequestVersion{
				RequestID: row.RequestID,
				Revision:  row.Revision,
				Sequence:  int64(len(history.Records)),
			},
			State:             row.State,
			PreviousAttemptID: row.PreviousAttempt.String,
		}
		if row.Diagnostic.Valid {
			entry.Diagnostic = new(fleet.DiagnosticIntake)
			if err = decodeProjection(row.Diagnostic.String, entry.Diagnostic); err != nil {
				return fmt.Errorf("decode diagnostic: %w", err)
			}
			entry.Arrived = entry.Diagnostic.Arrived
		} else {
			entry.Arrived = history.Request.Arrived.AsTime()
		}
		state.Queue = append(state.Queue, entry)
		targets, readErr := queries.ListFleetDecisionTargets(ctx, row.RequestID)
		if readErr != nil {
			return fmt.Errorf("read targets: %w", readErr)
		}
		for _, target := range targets {
			decision := &state.Decisions[index[target.DecisionID]]
			decision.Targets = append(
				decision.Targets,
				FleetTarget{
					Version: fleet.RequestVersion{
						RequestID: row.RequestID,
						Revision:  target.Revision,
						Sequence:  target.Sequence,
					},
					Latency:  time.Duration(target.LatencyUsec) * time.Microsecond,
					RulingID: target.RulingID.String,
				},
			)
		}
	}
	return nil
}

func (state *FleetRestore) readInbox(ctx context.Context, queries *sqlcgen.Queries) error {
	reasons, err := queries.PendingFleetReasons(ctx)
	if err != nil {
		return fmt.Errorf("read reasons: %w", err)
	}
	for _, row := range reasons {
		var reason fleet.Reason
		if err = decodeProjection(row.Detail, &reason); err != nil {
			return fmt.Errorf("decode reason: %w", err)
		}
		state.Pending = append(state.Pending, reason)
	}
	holds, err := queries.ActiveFleetWardenHolds(ctx)
	if err != nil {
		return fmt.Errorf("read holds: %w", err)
	}
	for _, row := range holds {
		hold := fleet.WardenHold{ID: row.HoldID, DecisionID: row.DecisionID, Reason: row.Reason, LookID: row.LookID}
		if err = json.Unmarshal([]byte(row.Scope), &hold.Scope); err != nil {
			return fmt.Errorf("decode scope: %w", err)
		}
		state.Holds = append(state.Holds, hold)
	}
	return nil
}

func (state *FleetRestore) readFences(ctx context.Context, queries *sqlcgen.Queries) error {
	rows, err := queries.ListFleetAttemptFences(ctx)
	if err != nil {
		return fmt.Errorf("read fences: %w", err)
	}
	attempts := make(map[string]fleet.AttemptFence)
	for _, history := range state.Histories {
		for _, record := range history.Records {
			if body := record.GetAttempt(); body != nil {
				attempts[record.RecordId] = fleet.AttemptFence{
					RequestID: record.RequestId,
					AttemptID: record.RecordId,
					GrantID:   body.GrantId,
					LeaseID:   body.LeaseId,
					HolderID:  body.HolderId,
					Machine:   body.Machine,
				}
			}
		}
	}
	for _, row := range rows {
		state.Claims = append(
			state.Claims,
			fleet.AttemptClaim{
				ID:      row.ClaimID,
				Cause:   row.Cause,
				Claimed: time.UnixMicro(row.ClaimedUsec),
				Attempt: attempts[row.AttemptID],
			},
		)
		if row.ResultID.Valid {
			state.Finishes = append(
				state.Finishes,
				FleetFinish{AttemptID: row.AttemptID, ClaimID: row.ClaimID, ResultID: row.ResultID.String},
			)
		}
		if row.ReofferedRevision.Valid {
			state.Reoffers = append(
				state.Reoffers,
				FleetReoffer{
					AttemptID: row.AttemptID,
					ResultID:  row.ResultID.String,
					Revision:  row.ReofferedRevision.Int64,
				},
			)
		}
	}
	return nil
}
