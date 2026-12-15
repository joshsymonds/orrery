package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

var _ fleet.Journal = (*Store)(nil)

// SaveFleetRequest binds every occurrence to the same immutable request. A
// duplicate anywhere in the set rolls back the request and all earlier keys.
func (s *Store) SaveFleetRequest(ctx context.Context, request *fleetv1.FleetRequest) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		return saveFleetRequestTx(ctx, queries, request)
	})
}

func saveFleetRequestTx(ctx context.Context, queries *sqlcgen.Queries, request *fleetv1.FleetRequest) error {
	if err := checkFleetRequest(request); err != nil {
		return err
	}
	data, encodeErr := proto.Marshal(request)
	if encodeErr != nil {
		return fmt.Errorf("encode fleet request: %w", encodeErr)
	}
	if err := queries.InsertFleetRequest(ctx, sqlcgen.InsertFleetRequestParams{
		RequestID: request.RequestId, ArrivedUsec: request.Arrived.AsTime().UnixMicro(), RequestPb: data,
	}); err != nil {
		return fmt.Errorf("insert fleet request %q: %w", request.RequestId, err)
	}
	for _, key := range request.Keys {
		if err := queries.InsertFleetWorkPin(ctx, sqlcgen.InsertFleetWorkPinParams{
			Repository: key.Repository, WorkKind: int64(key.Kind), WorkID: key.WorkId, RequestID: request.RequestId,
		}); err != nil {
			return fmt.Errorf("bind fleet work %s: %w", key, err)
		}
	}
	return nil
}

// Resolution and digest verification belong to the binder. The journal needs
// complete identities, not access to the original checkout or private inventory.
func checkFleetRequest(request *fleetv1.FleetRequest) error {
	if request.GetRequestId() == "" || !request.Arrived.IsValid() || len(request.Keys) == 0 {
		return errors.New("fleet request needs an id, arrival and work keys")
	}
	for _, key := range request.Keys {
		if key.GetRepository() == "" || key.WorkId == "" || key.Kind <= 0 || proto.Equal(key, request.Reproduces) {
			return fmt.Errorf("invalid fleet work key %v", key)
		}
		if key.Kind == fleetv1.FleetWorkKind_FLEET_WORK_KIND_REPRODUCTION &&
			(request.Reproduces.GetRepository() == "" || request.Reproduces.WorkId == "" || request.Reproduces.Kind <= 0) {
			return errors.New("fleet reproduction needs its original work key")
		}
	}
	return checkFleetPins(request)
}

func checkFleetPins(request *fleetv1.FleetRequest) error {
	pins := request.Pins
	if pins.GetCodeRevision().GetSha256() == "" || pins.CodeRevision.Commit == "" {
		return errors.New("missing fleet code revision or digest")
	}
	for _, c := range []*fleetv1.FleetComponent{pins.Runner, pins.Capabilities, pins.Policy} {
		if c.GetVersion() == "" || c.Sha256 == "" {
			return errors.New("incomplete fleet runner, capabilities or policy pin")
		}
	}
	if pins.Source == fleetv1.FleetSource_FLEET_SOURCE_LEGACY_ORIGIN_ONLY {
		if !request.OriginOnly || pins.Declaration != nil {
			return errors.New("inconsistent origin-only fleet pins")
		}
		return nil
	}
	return checkDeclarationPin(pins)
}

func checkDeclarationPin(pins *fleetv1.FleetPins) error {
	if pins.Declaration.GetSha256() == "" || pins.Declaration.Commit == "" || pins.Declaration.Blob == "" ||
		pins.Profile == "" || pins.DeclarationVersion == 0 || pins.Source == 0 ||
		(pins.Source == fleetv1.FleetSource_FLEET_SOURCE_INSTALLED && pins.DeclarationRef == "") {
		return errors.New("incomplete fleet declaration pin")
	}
	return nil
}

func decodeFleetRequest(row sqlcgen.FleetRequest) (*fleetv1.FleetRequest, error) {
	request := new(fleetv1.FleetRequest)
	if err := proto.Unmarshal(row.RequestPb, request); err != nil {
		return nil, fmt.Errorf("decode fleet request %q: %w", row.RequestID, err)
	}
	if err := checkFleetRequest(request); err != nil {
		return nil, err
	}
	if request.RequestId != row.RequestID || request.Arrived.AsTime().UnixMicro() != row.ArrivedUsec {
		return nil, fmt.Errorf("fleet request %q does not match its index", row.RequestID)
	}
	return request, nil
}

// ReadFleetPins looks up the original request by repository, kind and occurrence,
// never by argv, a mutable ref or a newer reproduction of that work.
func (s *Store) ReadFleetPins(ctx context.Context, key *fleetv1.FleetWorkKey) (*fleetv1.FleetPins, error) {
	request, err := s.ReadFleetWork(ctx, key)
	if err != nil {
		return nil, err
	}
	return request.Pins, nil
}

// ReadFleetWork resolves the original immutable request, including its ID,
// age and all associated keys, from any one durable work key.
func (s *Store) ReadFleetWork(ctx context.Context, key *fleetv1.FleetWorkKey) (*fleetv1.FleetRequest, error) {
	row, err := sqlcgen.New(s.read).GetFleetPinnedRequest(ctx, sqlcgen.GetFleetPinnedRequestParams{
		Repository: key.GetRepository(), WorkKind: int64(key.GetKind()), WorkID: key.GetWorkId(),
	})
	if err != nil {
		return nil, fmt.Errorf("look up fleet work %v: %w", key, err)
	}
	request, err := decodeFleetRequest(row)
	if err != nil {
		return nil, err
	}
	for _, k := range request.Keys {
		if k.Repository == key.Repository && k.Kind == key.Kind && k.WorkId == key.WorkId {
			return request, nil
		}
	}
	return nil, fmt.Errorf("fleet work %s does not match request %q", key, row.RequestID)
}

// AppendFleetRecords compares the head and checks the whole proposed chain
// under the store's write lock. No partial batch or second owner can commit.
func (s *Store) AppendFleetRecords(ctx context.Context, batch fleet.Append) error {
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		if f := s.intervention.Load(); f != nil && batch.RequestID == f.request {
			return fleet.ErrStaleRuling
		}
		// The independent R1 journal also runs on migration 239 during upgrade.
		var ruled, capacity bool
		if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='fleet_ruling_head'),
 EXISTS(SELECT 1 FROM sqlite_schema WHERE name='fleet_capacity_entries')`).Scan(&ruled, &capacity); err != nil {
			return fmt.Errorf("check ruling schema: %w", err)
		}
		queries := sqlcgen.New(db)
		if ruled {
			if err := independentAppend(ctx, queries, batch); err != nil {
				return err
			}
			if err := bumpFleet(ctx, queries); err != nil {
				return err
			}
		}
		if !capacity {
			return appendFleetRecords(ctx, queries, batch, nil)
		}
		return appendFleetRecordsTx(ctx, queries, batch)
	})
}

// A queue-owned request has exactly one ownership writer. Independent R1
// users (including slot accounting) can still append observations.
func independentAppend(ctx context.Context, queries *sqlcgen.Queries, batch fleet.Append) error {
	if !slices.ContainsFunc(batch.Records, func(r *fleetv1.FleetRecord) bool {
		return r.GetLease() != nil || r.GetAttempt() != nil || r.GetResult() != nil || r.GetRuling() != nil ||
			r.GetBoard() != nil
	}) {
		return nil
	}
	rows, err := queries.ListFleetQueue(ctx)
	if err != nil {
		return fmt.Errorf("check ruled request: %w", err)
	}
	for _, row := range rows {
		if row.RequestID == batch.RequestID {
			return fleet.ErrStaleRuling
		}
	}
	return nil
}

func appendFleetRecordsTx(ctx context.Context, queries *sqlcgen.Queries, batch fleet.Append) error {
	heads, err := capacityHeads(ctx, queries)
	if err != nil {
		return err
	}
	return appendFleetRecords(ctx, queries, batch, heads)
}

func appendFleetRecords(
	ctx context.Context,
	queries *sqlcgen.Queries,
	batch fleet.Append,
	heads []fleet.CapacitySnapshot,
) error {
	row, err := queries.GetFleetRequest(ctx, batch.RequestID)
	if err != nil {
		return fmt.Errorf("append to fleet request %q: %w", batch.RequestID, err)
	}
	history, err := loadFleetHistory(ctx, queries, row)
	if err != nil {
		return err
	}
	return appendFleetHistory(ctx, queries, history, batch, heads)
}

func appendFleetHistory(
	ctx context.Context,
	queries *sqlcgen.Queries,
	history fleet.History,
	batch fleet.Append,
	heads []fleet.CapacitySnapshot,
) error {
	seq := int64(len(history.Records))
	if batch.ExpectedSequence != seq {
		return fmt.Errorf("stale fleet head %q: expected %d, have %d", batch.RequestID, batch.ExpectedSequence, seq)
	}
	history.Records = append(history.Records, batch.Records...)
	if err := history.ValidateLinks(); err != nil {
		return fmt.Errorf("append fleet records: %w", err)
	}
	if fenceErr := checkManagedRecords(heads, history.Records, seq); fenceErr != nil {
		return fenceErr
	}
	return appendValidatedRecords(ctx, queries, history, batch, seq)
}

// appendValidatedRecords keeps the feedback index and its journal records in the same head-fenced transaction.
func appendValidatedRecords(
	ctx context.Context,
	queries *sqlcgen.Queries,
	history fleet.History,
	batch fleet.Append,
	seq int64,
) error {
	for _, record := range batch.Records {
		if record.GetFeedback() != nil && history.Request.Provenance != nil {
			if indexErr := indexFleetFeedback(ctx, queries, history, record); indexErr != nil {
				return indexErr
			}
		}
		data, encodeErr := proto.Marshal(record)
		if encodeErr != nil {
			return fmt.Errorf("encode fleet record %q: %w", record.RecordId, encodeErr)
		}
		seq++
		if err := queries.InsertFleetRecord(ctx, sqlcgen.InsertFleetRecordParams{
			RecordID:  record.RecordId,
			RequestID: batch.RequestID,
			Sequence:  seq,
			BodyTag:   fleet.BodyTag(record),
			Supersedes: sql.NullString{
				String: record.SupersedesRecordId,
				Valid:  record.SupersedesRecordId != "",
			},
			RecordPb: data,
		}); err != nil {
			return fmt.Errorf("insert fleet record %q: %w", record.RecordId, err)
		}
	}
	return nil
}

// R1 has no slot key. Route hints can close a path, but only an exact machine
// of an open generation can authorize one. A lease change must not strand an
// outstanding attempt that a subsequent loss would be unable to close.
func checkManagedRecords(heads []fleet.CapacitySnapshot, records []*fleetv1.FleetRecord, start int64) error {
	if len(heads) == 0 {
		return nil
	}
	var running *fleetv1.FleetAttempt
	for n, record := range records {
		lease, attempt := record.GetLease(), record.GetAttempt()
		if int64(n) >= start && (lease != nil || attempt != nil) {
			if err := checkPlacementRecord(heads, running, record); err != nil {
				return err
			}
		}
		if attempt != nil || record.GetResult() != nil {
			running = attempt
		}
	}
	return nil
}

func checkPlacementRecord(
	heads []fleet.CapacitySnapshot,
	running *fleetv1.FleetAttempt,
	record *fleetv1.FleetRecord,
) error {
	lease, attempt := record.GetLease(), record.GetAttempt()
	for _, head := range heads {
		if running != nil && managedMachine(head, running.Machine) {
			return fmt.Errorf("cannot supersede outstanding managed attempt on %q", running.LeaseId)
		}
		machine := attempt.GetMachine()
		if lease != nil && !lease.Released {
			machine = lease.Machine
		}
		if managedMachine(head, machine) &&
			(!head.PlacementOpen || !proto.Equal(machine, head.Target.Machine)) {
			return fmt.Errorf("fleet placement closed for %q at revision %d", record.RecordId, head.Revision)
		}
	}
	return nil
}

func loadFleetHistory(ctx context.Context, queries *sqlcgen.Queries, row sqlcgen.FleetRequest) (fleet.History, error) {
	request, err := decodeFleetRequest(row)
	if err != nil {
		return fleet.History{}, err
	}
	rows, err := queries.ListFleetRecords(ctx, row.RequestID)
	if err != nil {
		return fleet.History{}, fmt.Errorf("list records of %q: %w", row.RequestID, err)
	}
	history := fleet.History{Request: request}
	for n, entry := range rows {
		record := new(fleetv1.FleetRecord)
		if err = proto.Unmarshal(entry.RecordPb, record); err != nil {
			return fleet.History{}, fmt.Errorf("decode fleet record %q: %w", entry.RecordID, err)
		}
		if entry.Sequence != int64(n+1) || record.RecordId != entry.RecordID || record.RequestId != row.RequestID ||
			fleet.BodyTag(record) != entry.BodyTag || record.SupersedesRecordId != entry.Supersedes.String {
			return fleet.History{}, fmt.Errorf("fleet record %q does not match its index", entry.RecordID)
		}
		history.Records = append(history.Records, record)
	}
	return history, nil
}

// ReadFleetHistory reads an immutable request, then its append-only records in
// one ordered query. No subsequent append can alter that prefix.
func (s *Store) ReadFleetHistory(ctx context.Context, id string) (fleet.History, error) {
	queries := sqlcgen.New(s.read)
	row, err := queries.GetFleetRequest(ctx, id)
	if err != nil {
		return fleet.History{}, fmt.Errorf("read fleet request %q: %w", id, err)
	}
	return readFleetHistory(ctx, queries, row)
}

func readFleetHistory(ctx context.Context, queries *sqlcgen.Queries, row sqlcgen.FleetRequest) (fleet.History, error) {
	history, err := loadFleetHistory(ctx, queries, row)
	if err != nil {
		return fleet.History{}, err
	}
	if err = history.ValidateLinks(); err != nil {
		return fleet.History{}, fmt.Errorf("read fleet history: %w", err)
	}
	return history, nil
}

// ReclaimFleet returns one read-only snapshot, including unfinished histories.
// It neither touches legacy grants nor infers effects from elapsed time.
func (s *Store) ReclaimFleet(ctx context.Context) ([]fleet.History, error) {
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin fleet reclaim: %w", err)
	}
	histories, err := fleetHistories(ctx, sqlcgen.New(tx))
	if err != nil {
		return nil, errors.Join(err, tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("end fleet reclaim: %w", err)
	}
	return histories, nil
}

func fleetHistories(ctx context.Context, queries *sqlcgen.Queries) ([]fleet.History, error) {
	rows, err := queries.ListFleetRequestsForReclaim(ctx)
	if err != nil {
		return nil, fmt.Errorf("list fleet requests: %w", err)
	}
	histories := make([]fleet.History, 0, len(rows))
	for _, row := range rows {
		history, readErr := readFleetHistory(ctx, queries, row)
		if readErr != nil {
			return nil, readErr
		}
		histories = append(histories, history)
	}
	// The SQL index has microsecond resolution. Preserve finer arrival times
	// too, keeping request-id order for exact ties.
	slices.SortStableFunc(histories, func(a, b fleet.History) int {
		return a.Request.Arrived.AsTime().Compare(b.Request.Arrived.AsTime())
	})
	return histories, nil
}
