package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"go.yaml.in/yaml/v3"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

var _ fleet.CapacityJournal = (*Store)(nil)

// Keep the original request ranges in the entry. Redelivery compares even the
// evidence bytes, without copying a second set of R1 results into the snapshot.
type capacityEnvelope struct {
	Version int                 `yaml:"version"`
	Entry   fleet.CapacityEntry `yaml:"entry"`
	Batches []capacityRange     `yaml:"batches"`
}

type capacityRange struct {
	Request string              `yaml:"request"`
	Start   int64               `yaml:"start"`
	Digests [][sha256.Size]byte `yaml:"digests"`
}

func encodeCapacity(commit fleet.CapacityCommit) ([]byte, error) {
	value := capacityEnvelope{Version: 1, Entry: commit.Entry}
	for _, batch := range commit.Requests {
		span := capacityRange{Request: batch.RequestID, Start: batch.ExpectedSequence}
		for _, record := range batch.Records {
			data, err := (proto.MarshalOptions{Deterministic: true}).Marshal(record)
			if err != nil {
				return nil, fmt.Errorf("encode capacity request: %w", err)
			}
			span.Digests = append(span.Digests, sha256.Sum256(data))
		}
		value.Batches = append(value.Batches, span)
	}
	data, err := yaml.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("encode capacity entry: %w", err)
	}
	return data, nil
}

func capacityIndex(entry fleet.CapacityEntry) sqlcgen.InsertFleetCapacityEntryParams {
	index := sqlcgen.InsertFleetCapacityEntryParams{
		Slot: string(entry.After.Slot), ExpectedRevision: entry.After.Revision - 1, EntryID: entry.EntryID,
	}
	if ruling := entry.Ruling; ruling != nil {
		index.RulingID = nullText(ruling.RulingID)
	}
	if op := entry.Intent; op != nil {
		index.IntentID, index.IntentRuling = nullText(op.OperationID), nullText(op.RulingID)
	}
	if receipt := entry.Receipt; receipt != nil {
		index.ReceiptID, index.ReceiptFor = nullText(receipt.ReceiptID), nullText(receipt.OperationID)
	}
	if look := entry.After.NextLook; look != nil {
		index.DueUsec = sql.NullInt64{Int64: look.Due.UnixMicro(), Valid: true}
	}
	return index
}

func decodeCapacity(row sqlcgen.FleetCapacityEntry) (capacityEnvelope, error) {
	var value capacityEnvelope
	decoder := yaml.NewDecoder(bytes.NewReader(row.EntryBlob))
	decoder.KnownFields(true)
	if err := decoder.Decode(&value); err != nil {
		return value, fmt.Errorf("decode capacity entry %q: %w", row.EntryID, err)
	}
	index := capacityIndex(value.Entry)
	if value.Version != 1 || index.Slot != row.Slot || value.Entry.After.Revision != row.Revision ||
		index.EntryID != row.EntryID || index.RulingID != row.RulingID || index.IntentID != row.IntentID ||
		index.IntentRuling != row.IntentRuling || index.ReceiptID != row.ReceiptID || index.ReceiptFor != row.ReceiptFor ||
		index.DueUsec != row.DueUsec {
		return value, fmt.Errorf("invalid capacity version or projections for %q", row.EntryID)
	}
	return value, nil
}

func capacityHeads(ctx context.Context, queries *sqlcgen.Queries) ([]fleet.CapacitySnapshot, error) {
	rows, err := queries.ListFleetCapacityHeads(ctx)
	if err != nil {
		return nil, fmt.Errorf("list capacity heads: %w", err)
	}
	var heads []fleet.CapacitySnapshot
	for _, row := range rows {
		value, decodeErr := decodeCapacity(row)
		if decodeErr != nil {
			return nil, decodeErr
		}
		heads = append(heads, value.Entry.After)
	}
	return heads, nil
}

type interventionFence struct {
	request, grant, operation string
	slot                      fleet.CapacitySlot
}

// WithInterventionFence registers on the single writer, after earlier writes
// drain. Competing commits check on that writer too. Never keep SQLite or
// unrelated requests locked across a provider round trip. After a crash the
// durable closed slot remains, but no process can resume the issue callback.
func (s *Store) WithInterventionFence(
	ctx context.Context,
	slot fleet.CapacitySlot,
	request, grant, operation string,
	run func() error,
) error {
	f := &interventionFence{request, grant, operation, slot}
	defer s.intervention.CompareAndSwap(f, nil)
	if err := s.write(ctx, func(*sqlcgen.Queries) error {
		if !s.intervention.CompareAndSwap(nil, f) {
			return fleet.ErrCapacityUnavailable
		}
		return nil
	}); err != nil {
		return fmt.Errorf("reserve intervention: %w", err)
	}
	return run()
}

// ReadCapacity reads the ordered journal and current owners at one read point.
func (s *Store) ReadCapacity(ctx context.Context, slot fleet.CapacitySlot) (fleet.CapacityHistory, error) {
	if slot == "" {
		return fleet.CapacityHistory{}, errors.New("missing capacity slot")
	}
	histories, err := s.readCapacity(ctx, slot)
	if err != nil {
		return fleet.CapacityHistory{}, err
	}
	return histories[0], nil
}

// ReclaimCapacity includes an unbound (empty slot) inventory for legacy rows
// with no associated journal. Only private inventory can bind a class to a slot.
func (s *Store) ReclaimCapacity(ctx context.Context) ([]fleet.CapacityHistory, error) {
	return s.readCapacity(ctx, "")
}

func (s *Store) readCapacity(ctx context.Context, slot fleet.CapacitySlot) ([]fleet.CapacityHistory, error) {
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin capacity snapshot: %w", err)
	}
	queries := sqlcgen.New(tx)
	state, err := loadCapacity(ctx, queries)
	if err != nil {
		return nil, errors.Join(err, tx.Rollback())
	}
	var histories []fleet.CapacityHistory
	for _, key := range state.slots(slot) {
		history, readErr := state.history(ctx, queries, key)
		if readErr != nil {
			return nil, errors.Join(readErr, tx.Rollback())
		}
		if key != "" || len(history.Occupancy.Unresolved) != 0 || len(history.Occupancy.Uses) != 0 {
			histories = append(histories, history)
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("end capacity snapshot: %w", err)
	}
	return histories, nil
}

type capacityState struct {
	heads    []fleet.CapacitySnapshot
	hosts    []sqlcgen.FleetHost
	requests []fleet.History
	byID     map[string][]*fleetv1.FleetRecord
}

func loadCapacity(ctx context.Context, queries *sqlcgen.Queries) (capacityState, error) {
	var state capacityState
	var err error
	state.heads, err = capacityHeads(ctx, queries)
	if err != nil {
		return state, err
	}
	state.hosts, err = queries.ListFleetHosts(ctx)
	if err != nil {
		return state, fmt.Errorf("capacity host inventory: %w", err)
	}
	state.requests, err = fleetHistories(ctx, queries)
	if err != nil {
		return state, err
	}
	state.byID = make(map[string][]*fleetv1.FleetRecord, len(state.requests))
	for _, history := range state.requests {
		state.byID[history.Request.RequestId] = history.Records
	}
	return state, nil
}

func (s capacityState) slots(slot fleet.CapacitySlot) []fleet.CapacitySlot {
	if slot != "" {
		return []fleet.CapacitySlot{slot}
	}
	keys := []fleet.CapacitySlot{""}
	for _, head := range s.heads {
		keys = append(keys, head.Slot)
	}
	return keys
}

func (s capacityState) history(
	ctx context.Context,
	queries *sqlcgen.Queries,
	slot fleet.CapacitySlot,
) (fleet.CapacityHistory, error) {
	history := fleet.CapacityHistory{Slot: slot}
	rows, err := queries.ListFleetCapacityHistory(ctx, string(slot))
	if err != nil {
		return history, fmt.Errorf("capacity history %q: %w", slot, err)
	}
	prev := fleet.CapacitySnapshot{Slot: slot}
	for _, row := range rows {
		value, decodeErr := decodeCapacity(row)
		if decodeErr != nil {
			return history, decodeErr
		}
		if err = checkTransition(prev, value.Entry); err != nil {
			return history, fmt.Errorf("capacity entry %q: %w", row.EntryID, err)
		}
		if linkErr := s.checkLinks(ctx, queries, row, value); linkErr != nil {
			return history, linkErr
		}
		history.Entries = append(history.Entries, value.Entry)
		prev = value.Entry.After
	}
	history.Occupancy = s.occupancy(prev)
	return history, nil
}

func (s capacityState) checkLinks(
	ctx context.Context,
	queries *sqlcgen.Queries,
	row sqlcgen.FleetCapacityEntry,
	value capacityEnvelope,
) error {
	commit := fleet.CapacityCommit{Entry: value.Entry}
	for _, span := range value.Batches {
		records, ok := s.byID[span.Request]
		if !ok || span.Start < 0 || span.Start > int64(len(records)-len(span.Digests)) {
			return fmt.Errorf("invalid request range for %q", row.EntryID)
		}
		commit.Requests = append(
			commit.Requests,
			fleet.Append{
				RequestID:        span.Request,
				ExpectedSequence: span.Start,
				Records:          records[span.Start : span.Start+int64(len(span.Digests))],
			},
		)
	}
	data, err := encodeCapacity(commit)
	if err != nil {
		return err
	}
	if !bytes.Equal(row.EntryBlob, data) {
		return fmt.Errorf("invalid capacity data or request links for %q", row.EntryID)
	}
	return checkAccounts(ctx, queries, commit)
}

func checkAccounts(ctx context.Context, queries *sqlcgen.Queries, commit fleet.CapacityCommit) error {
	accounts, err := queries.ListFleetCapacityAccounts(ctx, commit.Entry.EntryID)
	if err != nil {
		return fmt.Errorf("capacity accounts: %w", err)
	}
	if len(accounts) != len(commit.Entry.Accounts) {
		return fmt.Errorf("account count mismatch for %q", commit.Entry.EntryID)
	}
	for _, use := range commit.Entry.Accounts {
		if !slices.ContainsFunc(accounts, func(a sqlcgen.FleetCapacityAccount) bool {
			return a.AttemptID == use.AttemptID && a.RequestID == use.RequestID && a.ResultID == use.ResultID &&
				a.WakeID == use.WakeID
		}) || !linkedOutcome(commit, use) {
			return fmt.Errorf("invalid account for %q", use.AttemptID)
		}
	}
	return nil
}

// CommitCapacity serializes R1 heads and the slot head. Never return dispatch
// rights on any error, including a failure to commit the SQLite transaction.
func (s *Store) CommitCapacity(ctx context.Context, commit fleet.CapacityCommit) (fleet.CapacityCommitResult, error) {
	var result fleet.CapacityCommitResult
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		var err error
		if f := s.intervention.Load(); f != nil && commit.Entry.After.Slot == f.slot &&
			commit.Entry.EntryID != f.operation {
			return fleet.ErrCapacityUnavailable
		}
		result, err = commitCapacity(ctx, queries, commit)
		return err
	})
	if err != nil {
		return fleet.CapacityCommitResult{}, err
	}
	return result, nil
}

func commitCapacity(
	ctx context.Context,
	queries *sqlcgen.Queries,
	commit fleet.CapacityCommit,
) (fleet.CapacityCommitResult, error) {
	var result fleet.CapacityCommitResult
	entry := commit.Entry
	if entry.After.Slot == "" || entry.EntryID == "" || commit.ExpectedRevision < 0 ||
		entry.After.Revision != commit.ExpectedRevision+1 {
		return result, errors.New("invalid capacity successor")
	}
	state, err := loadCapacity(ctx, queries)
	if err != nil {
		return result, err
	}
	prev := fleet.CapacitySnapshot{Slot: entry.After.Slot}
	for _, head := range state.heads {
		if head.Slot == prev.Slot {
			prev = head
		}
	}
	data, err := encodeCapacity(commit)
	if err != nil {
		return result, err
	}
	if commit.ExpectedRevision != prev.Revision {
		return capacityRedelivery(ctx, queries, commit, prev.Revision, data)
	}
	if checkErr := checkCapacityCommit(prev, commit, state.occupancy(prev)); checkErr != nil {
		return result, checkErr
	}
	state.heads = append(state.heads, entry.After)
	if writeErr := state.storeCapacity(ctx, queries, commit, data); writeErr != nil {
		return result, writeErr
	}
	return fleet.CapacityCommitResult{Inserted: true, Snapshot: entry.After}, nil
}

func checkCapacityCommit(
	prev fleet.CapacitySnapshot,
	commit fleet.CapacityCommit,
	inventory fleet.CapacityOccupancy,
) error {
	if err := checkTransition(prev, commit.Entry); err != nil {
		return err
	}
	if !sameOccupancy(commit.Occupancy, inventory) {
		return errors.New("incomplete or stale capacity occupancy")
	}
	if commit.Entry.Intent != nil {
		if err := checkReservation(prev, commit); err != nil {
			return err
		}
	}
	return checkLoss(prev, commit)
}

func capacityRedelivery(
	ctx context.Context,
	queries *sqlcgen.Queries,
	commit fleet.CapacityCommit,
	revision int64,
	data []byte,
) (fleet.CapacityCommitResult, error) {
	var result fleet.CapacityCommitResult
	row, err := queries.GetFleetCapacityEntry(ctx, commit.Entry.EntryID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return result, fmt.Errorf("look up capacity delivery: %w", err)
	}
	if !bytes.Equal(data, row.EntryBlob) {
		return result, fmt.Errorf(
			"stale or conflicting capacity delivery %q at revision %d",
			commit.Entry.EntryID,
			revision,
		)
	}
	value, decodeErr := decodeCapacity(row)
	if decodeErr != nil {
		return result, decodeErr
	}
	result.Snapshot = value.Entry.After
	return result, nil
}

func (s capacityState) storeCapacity(
	ctx context.Context,
	queries *sqlcgen.Queries,
	commit fleet.CapacityCommit,
	data []byte,
) error {
	entry := commit.Entry
	if len(commit.Requests) != 0 {
		if err := bumpFleet(ctx, queries); err != nil {
			return err
		}
	}
	for _, batch := range commit.Requests {
		if err := independentAppend(ctx, queries, batch); err != nil {
			return err
		}
		if err := appendFleetRecords(ctx, queries, batch, s.heads); err != nil {
			return err
		}
		s.byID[batch.RequestID] = append(s.byID[batch.RequestID], batch.Records...)
	}
	if err := s.checkUseUpdates(entry.After); err != nil {
		return err
	}
	index := capacityIndex(entry)
	index.EntryBlob = data
	if err := queries.InsertFleetCapacityEntry(ctx, index); err != nil {
		return fmt.Errorf("reserve capacity entry %q: %w", entry.EntryID, err)
	}
	for _, use := range entry.Accounts {
		if err := queries.InsertFleetCapacityAccount(ctx, sqlcgen.InsertFleetCapacityAccountParams{
			EntryID:   entry.EntryID,
			RequestID: use.RequestID,
			AttemptID: use.AttemptID,
			ResultID:  use.ResultID,
			WakeID:    use.WakeID,
		}); err != nil {
			return fmt.Errorf("account capacity attempt %q: %w", use.AttemptID, err)
		}
	}
	return nil
}

// The same checks run during replay. Only the controller supplies observations;
// neither a receipt nor a later wall time discharges a reservation.
func checkTransition(prev fleet.CapacitySnapshot, entry fleet.CapacityEntry) error {
	next := entry.After
	if entry.Recorded.IsZero() || next.Slot != prev.Slot || next.Revision != prev.Revision+1 ||
		(prev.Class != "" && next.Class != prev.Class) || (prev.Launcher != "" && next.Launcher != prev.Launcher) {
		return errors.New("invalid capacity revision or binding")
	}
	if obs := next.Observation; obs != nil && obs.Slot != next.Slot {
		return errors.New("observation crosses capacity slots")
	}
	if err := checkIntervention(prev, entry); err != nil {
		return err
	}
	if err := checkDecision(prev, entry); err != nil {
		return err
	}
	if err := checkOperation(prev, entry); err != nil {
		return err
	}
	if err := checkIdentity(prev, entry); err != nil {
		return err
	}
	return checkUses(prev, next)
}

// An intervention never becomes an ordinary pending retirement. The same
// loss transition that fences the old boot releases its reservation.
func checkIntervention(prev fleet.CapacitySnapshot, entry fleet.CapacityEntry) error {
	next := entry.After
	if next.Intervention != "" && (next.PlacementOpen || next.Pending != nil || !sameTarget(prev.Target, next.Target)) {
		return errors.New("occupied intervention target changed")
	}
	if entry.InterventionDigest != "" {
		if prev.Intervention != "" || next.Intervention != entry.EntryID || !prev.PlacementOpen ||
			!verifiedPresent(entry) || next.Observation.ThroughRevision != prev.Revision {
			return errors.New("invalid intervention reservation")
		}
	} else if next.Intervention != prev.Intervention && (next.Intervention != "" || !fenced(next, prev.Target)) {
		return errors.New("unresolved intervention")
	}
	return nil
}

func checkDecision(prev fleet.CapacitySnapshot, entry fleet.CapacityEntry) error {
	next, ruling := entry.After, entry.Ruling
	if next.BoardGeneration < prev.BoardGeneration {
		return errors.New("stale capacity board")
	}
	if ruling == nil {
		if next.RulingID != prev.RulingID || next.Action != prev.Action {
			return errors.New("missing capacity ruling")
		}
		if !sameLook(prev.NextLook, next.NextLook) && !consumedLook(prev.NextLook, next) {
			return errors.New("lost or changed Warden due time")
		}
	} else {
		if err := checkRuling(prev, entry); err != nil {
			return err
		}
	}
	if look := next.NextLook; look != nil &&
		(look.LookID == "" || look.RulingID != next.RulingID || look.Due.IsZero()) {
		return errors.New("invalid capacity look")
	}
	return checkWakes(prev.Wakes, next.Wakes, ruling)
}

func validBoard(prev, next fleet.CapacitySnapshot, board fleet.CapacityBoard) bool {
	return board.Slot == prev.Slot && board.Revision == prev.Revision && board.BoardID != "" && board.Generation > 0 &&
		board.Generation == next.BoardGeneration &&
		board.BoardID == next.BoardID &&
		(board.Generation > prev.BoardGeneration || board.BoardID == prev.BoardID)
}

func checkRuling(prev fleet.CapacitySnapshot, entry fleet.CapacityEntry) error {
	next, ruling := entry.After, entry.Ruling
	if !validBoard(prev, next, ruling.Board) ||
		ruling.RulingID != next.RulingID || ruling.Action != next.Action || !sameLook(ruling.NextLook, next.NextLook) {
		return errors.New("capacity ruling does not match board, action or due time")
	}
	if !sameTarget(ruling.Target, prev.Target) &&
		(entry.Intent == nil || !sameTarget(ruling.Target, entry.Intent.Target)) {
		return errors.New("stale capacity ruling target")
	}
	if prev.NextLook != nil && next.NextLook != nil && prev.NextLook.LookID == next.NextLook.LookID {
		return errors.New("new ruling reused a capacity look identity")
	}
	return checkAction(prev, entry)
}

func checkAction(prev fleet.CapacitySnapshot, entry fleet.CapacityEntry) error {
	next := entry.After
	switch next.Action {
	case fleet.CapacityWait:
		if next.NextLook == nil {
			return errors.New("capacity wait needs a next look")
		}
	case fleet.CapacityDrain:
		if !validDrain(prev, entry) {
			return errors.New("drain must close placement and drain or fence its target")
		}
	case fleet.CapacityLaunch,
		fleet.CapacityReplace,
		fleet.CapacityRetire,
		fleet.CapacityReuse,
		fleet.CapacityReconcile:
		// A ruling alone does not imply dispatch or placement.
	default:
		return errors.New("missing or unknown capacity action")
	}
	return nil
}

func validDrain(prev fleet.CapacitySnapshot, entry fleet.CapacityEntry) bool {
	next := entry.After
	if next.PlacementOpen || entry.Intent != nil {
		return false
	}
	if len(next.Fenced) == len(prev.Fenced) {
		return next.Draining && sameTarget(prev.Target, next.Target)
	}
	// Loss overtook the ruling. checkIdentity requires the added fence to
	// match this exact target and a covered absence, on commit and replay.
	return identifiedTarget(prev.Target) && next.Target == (fleet.CapacityIdentity{}) &&
		!next.Draining && next.Pending == nil
}

func sameLook(a, b *fleet.CapacityLook) bool {
	return a == b ||
		(a != nil && b != nil && a.LookID == b.LookID && a.RulingID == b.RulingID && a.Reason == b.Reason && a.Due.Equal(b.Due))
}

func consumedLook(look *fleet.CapacityLook, next fleet.CapacitySnapshot) bool {
	return look != nil && next.NextLook == nil &&
		slices.ContainsFunc(next.Wakes, func(wake fleet.CapacityWake) bool { return wake.LookID == look.LookID })
}

func checkWakes(prior, next []fleet.CapacityWake, ruling *fleet.CapacityRuling) error {
	pending := make(map[string]fleet.CapacityWake, len(prior))
	for _, wake := range prior {
		pending[wake.WakeID] = wake
	}
	if ruling != nil {
		for _, id := range ruling.WakeIDs {
			if _, ok := pending[id]; !ok {
				return fmt.Errorf("unknown capacity wake %q", id)
			}
			delete(pending, id)
		}
	}
	seen := make(map[string]bool)
	for _, wake := range next {
		if wake.WakeID == "" || wake.At.IsZero() || seen[wake.WakeID] ||
			(ruling != nil && slices.Contains(ruling.WakeIDs, wake.WakeID)) {
			return errors.New("invalid or repeated capacity wake")
		}
		seen[wake.WakeID] = true
		if before, ok := pending[wake.WakeID]; ok &&
			!sameWake(before, wake) {
			return errors.New("capacity wake changed")
		}
		delete(pending, wake.WakeID)
	}
	if len(pending) != 0 {
		return errors.New("capacity wake lost without ruling")
	}
	return nil
}

func sameWake(before, wake fleet.CapacityWake) bool {
	return before.At.Equal(wake.At) && before.Reason == wake.Reason && before.LookID == wake.LookID &&
		before.OperationID == wake.OperationID
}

func sameOperation(before, after *fleet.CapacityOperation) bool {
	if before == nil || after == nil {
		return before == after
	}
	left, right := *before, *after
	left.Target, right.Target = fleet.CapacityIdentity{}, fleet.CapacityIdentity{}
	return left == right && sameTarget(before.Target, after.Target)
}

func checkOperation(prev fleet.CapacitySnapshot, entry fleet.CapacityEntry) error {
	next, op := entry.After, entry.Intent
	if op != nil {
		if !validIntent(prev, next, op) {
			return errors.New("incomplete or conflicting capacity intent")
		}
	} else if !sameOperation(prev.Pending, next.Pending) {
		if next.Pending != nil || !covered(prev, entry) {
			return errors.New("unresolved capacity operation")
		}
	}
	if receipt := entry.Receipt; receipt != nil {
		if prev.Pending == nil || receipt.OperationID != prev.Pending.OperationID || receipt.At.IsZero() ||
			!extendsTarget(prev.Pending.Target, receipt.Target) {
			return errors.New("receipt does not identify pending operation")
		}
	}
	return nil
}

func validIntent(prev, next fleet.CapacitySnapshot, op *fleet.CapacityOperation) bool {
	return prev.Pending == nil && op.Revision == next.Revision && op.Slot == next.Slot && op.Action == next.Action &&
		op.RulingID == next.RulingID &&
		op.Class != "" &&
		op.Class == next.Class &&
		op.Launcher != "" &&
		op.Launcher == next.Launcher &&
		op.HolderID != "" &&
		op.SessionID != "" &&
		sameTarget(op.Target, next.Target) &&
		sameOperation(op, next.Pending)
}

func extendsTarget(prior, next fleet.CapacityIdentity) bool {
	return prior.Generation == next.Generation && prior.LaunchID == next.LaunchID &&
		(prior.Region == "" || prior.Region == next.Region) &&
		(prior.ProviderID == "" || prior.ProviderID == next.ProviderID) &&
		(prior.Machine == nil || proto.Equal(prior.Machine, next.Machine))
}

func corroborated(entry fleet.CapacityEntry) bool {
	next := entry.After
	obs := next.Observation
	if obs == nil {
		return false
	}
	p := obs.Provider
	f := p.Freshness
	return p.Class == next.Class && p.Launcher == next.Launcher && !p.ListFailed && !p.Uncertain && f.Authenticated &&
		!f.ObservedAt.IsZero() && !entry.Recorded.Before(f.ObservedAt) && entry.Recorded.Before(f.ValidUntil)
}

func identifiedTarget(target fleet.CapacityIdentity) bool {
	return target.Generation > 0 && target.LaunchID != "" && target.ProviderID != "" &&
		target.Machine.GetMachineId() != "" && target.Machine.GetIncarnation() != ""
}

func verifiedPresent(entry fleet.CapacityEntry) bool {
	target, obs := entry.After.Target, entry.After.Observation
	if !corroborated(entry) || obs.Presence != fleet.CapacityPresent || !obs.OwnershipVerified ||
		!sameTarget(target, obs.Target) || len(obs.Provider.Instances) != 1 {
		return false
	}
	if !identifiedTarget(target) {
		return false
	}
	instance := obs.Provider.Instances[0]
	return instance.ID == target.ProviderID && proto.Equal(instance.Machine, target.Machine) && !instance.Pending &&
		!instance.Uncertain &&
		instance.Spot
}

func covered(prev fleet.CapacitySnapshot, entry fleet.CapacityEntry) bool {
	obs := entry.After.Observation
	if !corroborated(entry) || obs.ThroughRevision < prev.Revision ||
		(prev.Pending != nil && obs.CoveredOperation != prev.Pending.OperationID) {
		return false
	}
	if obs.Presence == fleet.CapacityAbsent {
		return sameTarget(prev.Target, obs.Target) &&
			!slices.ContainsFunc(obs.Provider.Instances, func(i fleet.Instance) bool {
				return i.Uncertain || i.Pending || i.ID == prev.Target.ProviderID ||
					(i.Machine != nil && proto.Equal(i.Machine, prev.Target.Machine))
			})
	}
	return verifiedPresent(entry) && extendsTarget(prev.Target, obs.Target)
}

func fenced(head fleet.CapacitySnapshot, target fleet.CapacityIdentity) bool {
	return slices.ContainsFunc(head.Fenced, func(t fleet.CapacityIdentity) bool { return sameTarget(t, target) })
}

func checkIdentity(prev fleet.CapacitySnapshot, entry fleet.CapacityEntry) error {
	next := entry.After
	added := len(next.Fenced) - len(prev.Fenced)
	if added < 0 || added > 1 || !slices.EqualFunc(prev.Fenced, next.Fenced[:len(prev.Fenced)], sameTarget) {
		return errors.New("changed capacity fence history")
	}
	confirmed := prev.Target.Generation > 0 && !fenced(prev, prev.Target) && covered(prev, entry) &&
		next.Observation.Presence == fleet.CapacityAbsent
	if confirmed && added == 0 && resolvedEmptyLaunch(prev, next) {
		return checkOpening(prev, entry)
	}
	if confirmed != (added == 1) || (confirmed && !fenced(next, prev.Target)) {
		return errors.New("loss and exact covered absence must commit together")
	}
	return checkPlacement(prev, entry)
}

// An affirmatively empty launch has no incarnation to fence. The operation
// and its resolution remain in history. A reservation that obtained any
// provider identity still needs the normal fence.
func resolvedEmptyLaunch(prev, next fleet.CapacitySnapshot) bool {
	return prev.Target.Machine == nil && prev.Target.ProviderID == "" && prev.Pending != nil &&
		prev.Pending.Action != fleet.CapacityRetire && next.Pending == nil && !next.EffectUncertain &&
		sameTarget(next.Target, fleet.CapacityIdentity{}) && len(next.Observation.Provider.Instances) == 0
}

func checkPlacement(prev fleet.CapacitySnapshot, entry fleet.CapacityEntry) error {
	next := entry.After
	if entry.Intent == nil && !sameTarget(prev.Target, next.Target) {
		cleared := sameTarget(next.Target, fleet.CapacityIdentity{}) && fenced(next, prev.Target)
		if !cleared &&
			(!verifiedPresent(entry) || (prev.Target.Generation != 0 && !extendsTarget(prev.Target, next.Target))) {
			return errors.New("capacity identity changed without ownership")
		}
	}
	return checkOpening(prev, entry)
}

func checkOpening(prev fleet.CapacitySnapshot, entry fleet.CapacityEntry) error {
	next := entry.After
	if next.PlacementOpen {
		if slices.ContainsFunc(
			next.Fenced,
			func(id fleet.CapacityIdentity) bool { return proto.Equal(id.Machine, next.Target.Machine) },
		) {
			return errors.New("machine incarnation already fenced")
		}
		if next.Draining || next.Pending != nil || next.EffectUncertain || fenced(next, next.Target) ||
			!verifiedPresent(entry) || next.Observation.SafetyShutdown ||
			(!prev.PlacementOpen && (entry.Ruling == nil || next.Action != fleet.CapacityReuse)) {
			return errors.New("placement needs verified current reuse")
		}
	}
	return nil
}

func checkReservation(prev fleet.CapacitySnapshot, commit fleet.CapacityCommit) error {
	barrier, entry := commit.Barrier, commit.Entry
	if barrier == nil || !barrier.Closed || !barrier.Occupancy.Complete || barrier.Slot != prev.Slot ||
		barrier.Revision != prev.Revision ||
		!sameTarget(barrier.Target, prev.Target) {
		return errors.New("missing current closed capacity barrier")
	}
	if !idle(barrier.Occupancy, prev) || !idle(commit.Occupancy, prev) || !idleUses(entry.After.Uses, prev) {
		return errors.New("capacity still in use")
	}
	return checkEffect(prev, entry)
}

func checkEffect(prev fleet.CapacitySnapshot, entry fleet.CapacityEntry) error {
	op := entry.Intent
	obs := entry.After.Observation
	if obs == nil || obs.Permission != fleet.CapacityAuthorized || !obs.SerializedGuard || obs.SafetyShutdown ||
		!slices.Contains(obs.AuthorizedActions, op.Action) {
		return errors.New("no serialized provider permission for capacity intent")
	}
	switch op.Action {
	case fleet.CapacityRetire:
		if !sameTarget(op.Target, prev.Target) || fenced(prev, op.Target) || !verifiedPresent(entry) {
			return errors.New("retirement needs exact owned generation")
		}
	case fleet.CapacityLaunch, fleet.CapacityReplace:
		return checkLaunch(prev, entry)
	default:
		return errors.New("non-effect ruling cannot reserve a command")
	}
	return nil
}

func checkLaunch(prev fleet.CapacitySnapshot, entry fleet.CapacityEntry) error {
	op, obs := entry.Intent, entry.After.Observation
	if !covered(prev, entry) || obs.Presence != fleet.CapacityAbsent || len(obs.Provider.Instances) != 0 ||
		op.Target.LaunchID != op.OperationID ||
		op.Target.Generation <= 0 {
		return errors.New("launch needs proven vacancy and new identity")
	}
	if prev.Target.Generation != 0 && !fenced(prev, prev.Target) {
		return errors.New("previous generation is not fenced")
	}
	for _, prior := range prev.Fenced {
		if prior.Generation >= op.Target.Generation || prior.LaunchID == op.OperationID {
			return errors.New("reused launch generation")
		}
	}
	return nil
}

func sameOwner(a, b fleet.CapacityUse) bool {
	return sameTarget(a.Target, b.Target) && a.RequestID == b.RequestID && a.LeaseID == b.LeaseID &&
		a.GrantID == b.GrantID &&
		a.HolderID == b.HolderID &&
		a.AttemptID == b.AttemptID
}

func checkUses(prev, next fleet.CapacitySnapshot) error {
	for n, use := range next.Uses {
		if slices.ContainsFunc(next.Uses[:n], func(other fleet.CapacityUse) bool { return sameOwner(use, other) }) {
			return errors.New("duplicate capacity use")
		}
		if use.Collection == fleet.CollectionComplete && use.ResultID == "" {
			return errors.New("cannot collect missing result")
		}
	}
	for _, before := range prev.Uses {
		if !slices.ContainsFunc(next.Uses, func(use fleet.CapacityUse) bool {
			if before.AttemptID == "" {
				use.AttemptID = ""
			}
			return sameOwner(use, before) && (before.SessionID == "" || before.SessionID == use.SessionID) &&
				(before.ResultID == "" || (before.ResultID == use.ResultID && before.EffectUncertain == use.EffectUncertain)) &&
				(before.Collection != fleet.CollectionComplete || use.Collection == fleet.CollectionComplete)
		}) {
			return errors.New("lost capacity ownership or collection history")
		}
	}
	return nil
}

// Collection can advance only for the exact result already held by R1. In
// particular an acknowledgement may not pre-authorize a future result ID.
func (s capacityState) checkUseUpdates(head fleet.CapacitySnapshot) error {
	for _, use := range head.Uses {
		if use.LeaseID == "" && use.AttemptID == "" {
			continue
		} // holder-only inventory
		records := s.byID[use.RequestID]
		owners := requestUses(fleet.History{Records: records}, head)
		if !slices.ContainsFunc(owners, func(owner fleet.CapacityUse) bool {
			return sameOwner(owner, use) && owner.ResultID == use.ResultID &&
				owner.EffectUncertain == use.EffectUncertain &&
				owner.Released == use.Released
		}) {
			return fmt.Errorf("stale capacity use for lease %q attempt %q", use.LeaseID, use.AttemptID)
		}
	}
	return nil
}

func checkLoss(prev fleet.CapacitySnapshot, commit fleet.CapacityCommit) error {
	entry := commit.Entry
	if len(entry.After.Fenced) == len(prev.Fenced) {
		if len(entry.Accounts) != 0 {
			return errors.New("capacity accounts require new loss fence")
		}
		return nil
	}
	outstanding := make(map[string]fleet.CapacityUse)
	for _, use := range commit.Occupancy.Uses {
		if sameTarget(prev.Target, use.Target) && use.AttemptID != "" && use.ResultID == "" {
			outstanding[use.AttemptID] = use
		}
	}
	for _, account := range entry.Accounts {
		owner, ok := outstanding[account.AttemptID]
		if !ok || !sameOwner(owner, account) || account.Released != owner.Released || !linkedOutcome(commit, account) {
			return fmt.Errorf("invalid loss account for %q", account.AttemptID)
		}
		delete(outstanding, account.AttemptID)
	}
	if len(outstanding) != 0 {
		return errors.New("unaccounted capacity attempts")
	}
	return checkLossRecords(commit)
}

func checkLossRecords(commit fleet.CapacityCommit) error {
	entry := commit.Entry
	for _, batch := range commit.Requests {
		for _, record := range batch.Records {
			if record.GetResult() == nil && record.GetWake() == nil {
				return errors.New("loss may only close attempts and wake Warden")
			}
			if !slices.ContainsFunc(
				entry.Accounts,
				func(a fleet.CapacityUse) bool { return a.ResultID == record.RecordId || a.WakeID == record.RecordId },
			) {
				return errors.New("unlinked loss result or wake")
			}
		}
	}
	return nil
}

func linkedOutcome(commit fleet.CapacityCommit, use fleet.CapacityUse) bool {
	var result *fleetv1.FleetResult
	var wake *fleetv1.FleetWake
	for _, batch := range commit.Requests {
		if batch.RequestID != use.RequestID {
			continue
		}
		for _, record := range batch.Records {
			if record.GetRecordId() == use.ResultID {
				result = record.GetResult()
			}
			if record.GetRecordId() == use.WakeID {
				wake = record.GetWake()
			}
		}
	}
	return wake != nil && result != nil && result.AttemptId == use.AttemptID && result.LeaseId == use.LeaseID &&
		proto.Equal(result.Machine, use.Target.Machine) && result.EffectUncertain == use.EffectUncertain &&
		result.Outcome != fleetv1.FleetOutcome_FLEET_OUTCOME_SUCCEEDED && result.Outcome != fleetv1.FleetOutcome_FLEET_OUTCOME_UNSPECIFIED &&
		slices.ContainsFunc(
			commit.Entry.After.Wakes,
			func(wake fleet.CapacityWake) bool { return wake.WakeID == use.WakeID },
		)
}

func idle(occupancy fleet.CapacityOccupancy, head fleet.CapacitySnapshot) bool {
	if len(occupancy.Unresolved) != 0 {
		return false
	}
	return idleUses(occupancy.Uses, head)
}

func idleUses(uses []fleet.CapacityUse, head fleet.CapacitySnapshot) bool {
	for _, use := range uses {
		if fenced(head, use.Target) {
			continue
		}
		if !sameTarget(use.Target, head.Target) || !use.Released || !use.HolderResolved ||
			(use.AttemptID != "" && (use.ResultID == "" || use.Collection != fleet.CollectionComplete)) {
			return false
		}
	}
	return true
}
