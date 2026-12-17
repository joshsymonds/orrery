package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

var _ fleet.AttemptSink = (*Store)(nil)

// Submit registers an occurrence, never an R1 lease.
func (s *Store) Submit(ctx context.Context, request *fleetv1.FleetRequest) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error { return submitSignal(ctx, queries, request) })
}

func submitSignal(ctx context.Context, queries *sqlcgen.Queries, request *fleetv1.FleetRequest) error {
	provenance := request.GetProvenance()
	if provenance == nil || !request.Arrived.IsValid() || !fleet.ValidSubmission(request.Submitted) {
		return errors.New("invalid signal provenance or estimate")
	}
	retained, err := queries.GetSignalRequest(ctx, request.RequestId)
	if err == nil {
		existing := new(fleetv1.FleetRequest)
		if err = proto.Unmarshal(retained.RequestPb, existing); err != nil || !proto.Equal(existing, request) {
			return errors.New("conflicting signal request")
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("check signal request: %w", err)
	}
	data, err := proto.Marshal(request)
	if err != nil {
		return fmt.Errorf("marshal signal request: %w", err)
	}
	requester := provenance.Session
	if requester == "" {
		requester = "role:" + provenance.Role
	}
	if err = queries.InsertSignalRequest(
		ctx,
		sqlcgen.InsertSignalRequestParams{
			RequestID:   request.RequestId,
			Project:     provenance.Project,
			Requester:   requester,
			Workload:    provenance.Workload,
			Environment: provenance.Environment,
			ArrivedUsec: request.Arrived.AsTime().UnixMicro(),
			RequestPb:   data,
		},
	); err != nil {
		return fmt.Errorf("insert estimate: %w", err)
	}
	for _, key := range request.Keys {
		if err = queries.InsertSignalWorkKey(
			ctx,
			sqlcgen.InsertSignalWorkKeyParams{
				Repository: key.Repository,
				WorkKind:   int64(key.Kind),
				WorkID:     key.WorkId,
				RequestID:  request.RequestId,
			},
		); err != nil {
			return fmt.Errorf("index estimate: %w", err)
		}
	}
	return nil
}

// SignalRequest reads the original submission on requeue and readoption.
func (s *Store) SignalRequest(ctx context.Context, id string) (*fleetv1.FleetRequest, error) {
	row, err := sqlcgen.New(s.read).GetSignalRequest(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, sql.ErrNoRows
	}
	if err != nil {
		return nil, fmt.Errorf("read signal request: %w", err)
	}
	request := new(fleetv1.FleetRequest)
	if err = proto.Unmarshal(row.RequestPb, request); err != nil {
		return nil, fmt.Errorf("decode signal request: %w", err)
	}
	return request, nil
}

// Begin is idempotent for the same occurrence, grant and ordinal.
func (s *Store) Begin(ctx context.Context, key fleet.AttemptKey, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error { return beginSignal(ctx, queries, key, at) })
}

// BeginSized stores the sizing actually granted with the new ordinal. Only the
// current sizing changes: the submitted dimensions and identities are immutable,
// and completed attempts retain their own copy in feedback.
func (s *Store) BeginSized(
	ctx context.Context,
	key fleet.AttemptKey,
	at time.Time,
	granted *fleetv1.FleetProvenance,
) error {
	if granted == nil {
		return s.Begin(ctx, key, at)
	}
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		queries := sqlcgen.New(db)
		row, err := queries.GetSignalRequest(ctx, key.RequestID)
		if err != nil {
			return fmt.Errorf("load granted request: %w", err)
		}
		request := new(fleetv1.FleetRequest)
		if err = proto.Unmarshal(row.RequestPb, request); err != nil {
			return fmt.Errorf("decode granted request: %w", err)
		}
		if !proto.Equal(request.Provenance, granted) {
			if saveErr := saveGrantedSize(ctx, db, request, granted, key); saveErr != nil {
				return saveErr
			}
		}
		return beginSignal(ctx, queries, key, at)
	})
}

func saveGrantedSize(ctx context.Context, db sqlcgen.DBTX, request *fleetv1.FleetRequest,
	granted *fleetv1.FleetProvenance, key fleet.AttemptKey) error {
	request.Provenance.Sizing, request.Provenance.SizingSources = granted.Sizing, granted.SizingSources
	if !proto.Equal(request.Provenance, granted) || !fleet.ValidSubmission(granted.Sizing) {
		return errors.New("invalid grant sizing or identity")
	}
	data, err := proto.Marshal(request)
	if err != nil {
		return fmt.Errorf("encode granted request: %w", err)
	}
	result, err := db.ExecContext(ctx, `UPDATE signal_requests SET request_pb=$1 WHERE request_id=$2
 AND NOT EXISTS (SELECT 1 FROM signal_attempts WHERE request_id=$3 AND (attempt_no>=$4 OR completed_usec IS NULL))`,
		data, key.RequestID, key.RequestID, key.Ordinal)
	if err != nil {
		return fmt.Errorf("save granted sizing: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil || changed != 1 {
		return errors.Join(errors.New("stale grant sizing"), err)
	}
	return nil
}

func beginSignal(ctx context.Context, queries *sqlcgen.Queries, key fleet.AttemptKey, at time.Time) error {
	row, err := queries.GetSignalAttempt(ctx, key.AttemptID)
	if err == nil {
		if !sameAttempt(row, key) || row.StartedUsec != at.UnixMicro() {
			return errors.New("conflicting attempt start")
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("find attempt: %w", err)
	}
	err = queries.InsertSignalAttempt(
		ctx,
		sqlcgen.InsertSignalAttemptParams{
			RequestID:   key.RequestID,
			AttemptID:   key.AttemptID,
			AttemptNo:   key.Ordinal,
			GrantID:     sql.NullString{String: key.GrantID, Valid: key.GrantID != ""},
			StartedUsec: at.UnixMicro(),
		},
	)
	return errors.Join(err)
}

func sameAttempt(row sqlcgen.SignalAttempt, key fleet.AttemptKey) bool {
	return row.RequestID == key.RequestID && row.GrantID.String == key.GrantID && row.AttemptNo == key.Ordinal &&
		row.AttemptID == key.AttemptID
}

// Complete fences both the grant and attempt. A conflicting replay never replaces a result.
func (s *Store) Complete(ctx context.Context, key fleet.AttemptKey, pair *fleetv1.FleetFeedback) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error { return completeSignal(ctx, queries, key, pair) })
}

func completeSignal(
	ctx context.Context,
	queries *sqlcgen.Queries,
	key fleet.AttemptKey,
	pair *fleetv1.FleetFeedback,
) error {
	row, err := queries.GetSignalAttempt(ctx, key.AttemptID)
	if err != nil {
		return fmt.Errorf("find signal attempt: %w", err)
	}
	if !sameAttempt(row, key) || pair.GetAttemptId() != key.AttemptID || pair.RequestId != key.RequestID ||
		pair.GrantId != key.GrantID ||
		!pair.Completed.IsValid() {
		return errors.New("mismatched attempt feedback")
	}
	data, err := proto.Marshal(pair)
	if err != nil {
		return fmt.Errorf("encode feedback: %w", err)
	}
	changed, err := queries.CompleteSignalAttempt(
		ctx,
		sqlcgen.CompleteSignalAttemptParams{
			RequestID:     key.RequestID,
			AttemptID:     key.AttemptID,
			CompletedUsec: sql.NullInt64{Int64: pair.Completed.AsTime().UnixMicro(), Valid: true},
			FeedbackPb:    data,
		},
	)
	if err != nil {
		return fmt.Errorf("save feedback: %w", err)
	}
	if changed == 0 {
		retained := new(fleetv1.FleetFeedback)
		if err = proto.Unmarshal(row.FeedbackPb, retained); err != nil || !proto.Equal(retained, pair) {
			return errors.New("conflicting attempt feedback")
		}
	}
	return nil
}

// LastAttempt returns the last ordinal even when the holder is still running.
func (s *Store) LastAttempt(ctx context.Context, id string) (fleet.AttemptKey, *fleetv1.FleetFeedback, error) {
	rows, err := sqlcgen.New(s.read).ListSignalAttempts(ctx, id)
	if err != nil {
		return fleet.AttemptKey{}, nil, fmt.Errorf("read attempts: %w", err)
	}
	if len(rows) == 0 {
		return fleet.AttemptKey{}, nil, nil
	}
	last := rows[len(rows)-1]
	key := fleet.AttemptKey{
		RequestID: id,
		AttemptID: last.AttemptID,
		Ordinal:   last.AttemptNo,
		GrantID:   last.GrantID.String,
	}
	if last.FeedbackPb == nil {
		return key, nil, nil
	}
	pair := new(fleetv1.FleetFeedback)
	if err = proto.Unmarshal(last.FeedbackPb, pair); err != nil {
		return key, nil, fmt.Errorf("decode feedback: %w", err)
	}
	return key, pair, nil
}

// EstimateFilter is server scoped. A blank requester needs both comparison identities.
type EstimateFilter struct {
	Project, Requester, Workload, Environment, Request, Grant string
	Through, Completed                                        int64
}

// EstimateCut fences new attempts from a continuation, even at the same clock tick.
func (s *Store) EstimateCut(ctx context.Context) (int64, error) {
	var cut int64
	err := s.read.QueryRowContext(ctx, "SELECT coalesce(max(source_ordinal),0) FROM signal_attempts").Scan(&cut)
	return cut, errors.Join(err)
}

// EstimateRows orders attempts within requests and requests by arrival, not by completion.
func (s *Store) EstimateRows(
	ctx context.Context,
	filter EstimateFilter,
	offset, limit int64,
) (out []*fleetv1.FleetFeedback, total int64, err error) {
	if filter.Project == "" || (filter.Requester == "" && (filter.Workload == "" || filter.Environment == "")) {
		return nil, 0, errors.New("missing estimate scope")
	}
	rows, err := s.read.QueryContext(
		ctx,
		`SELECT a.feedback_pb,count(*) OVER () FROM signal_requests r JOIN signal_attempts a USING(request_id)
 WHERE r.project=$1 AND ($2='' OR r.requester=$2) AND ($3='' OR r.workload=$3) AND ($4='' OR r.environment=$4)
 AND ($5='' OR r.request_id=$5) AND ($6='' OR a.grant_id=$6) AND a.source_ordinal<=$7 AND a.completed_usec<=$8
 ORDER BY r.arrived_usec DESC,r.request_id DESC,a.attempt_no DESC LIMIT $9 OFFSET $10`,
		filter.Project,
		filter.Requester,
		filter.Workload,
		filter.Environment,
		filter.Request,
		filter.Grant,
		filter.Through,
		filter.Completed,
		limit,
		offset,
	)
	if err != nil {
		return nil, 0, fmt.Errorf("query estimates: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var data []byte
		if err = rows.Scan(&data, &total); err != nil {
			return nil, 0, fmt.Errorf("scan estimate: %w", err)
		}
		pair := new(fleetv1.FleetFeedback)
		if err = proto.Unmarshal(data, pair); err != nil {
			return nil, 0, fmt.Errorf("decode estimate: %w", err)
		}
		out = append(out, pair)
	}
	return out, total, errors.Join(rows.Err())
}

// PriorEstimates skips failed and stopped attempts without letting them crowd out comparable work.
func (s *Store) PriorEstimates(
	ctx context.Context,
	provenance *fleetv1.FleetProvenance,
) ([]*fleetv1.FleetFeedback, error) {
	const preview, chunk = 2, 16
	filter := EstimateFilter{
		Project:     provenance.Project,
		Workload:    provenance.Workload,
		Environment: provenance.Environment,
		Through:     math.MaxInt64,
		Completed:   math.MaxInt64,
	}
	var prior []*fleetv1.FleetFeedback
	for offset := int64(0); ; offset += chunk {
		rows, total, err := s.EstimateRows(ctx, filter, offset, chunk)
		if err != nil {
			return nil, err
		}
		for _, pair := range rows {
			if fleet.Comparable(provenance, pair) {
				prior = append(prior, fleet.PublicPair(pair, false))
				if len(prior) == preview {
					return prior, nil
				}
			}
		}
		if offset+chunk >= total {
			return prior, nil
		}
	}
}

// Index only validated journal links inside the same head-fenced write as the feedback.
func indexFleetFeedback(
	ctx context.Context,
	queries *sqlcgen.Queries,
	history fleet.History,
	record *fleetv1.FleetRecord,
) error {
	linked := record.GetFeedback()
	key := fleet.AttemptKey{RequestID: history.Request.RequestId, AttemptID: linked.AttemptId}
	comparison := fleet.Comparison{Request: history.Request}
	var started time.Time
	var ordinal int64
	for _, entry := range history.Records {
		if entry.GetAttempt() != nil {
			ordinal++
		}
		switch entry.RecordId {
		case linked.AttemptId:
			attempt := entry.GetAttempt()
			key.Ordinal, key.LeaseID, key.GrantID = ordinal, attempt.LeaseId, attempt.GrantId
			started = entry.Recorded.AsTime()
		case linked.ReadingsId:
			comparison.Readings = entry.GetReadings()
		case linked.ResultId:
			comparison.Result = entry.GetResult()
		}
	}
	comparison.Key = key
	pair, err := (fleet.Comparisons{}).Compare(comparison)
	if err != nil {
		return fmt.Errorf("compare journal result: %w", err)
	}
	pair.ReadingsId, pair.ResultId, pair.Completed = linked.ReadingsId, linked.ResultId, record.Recorded
	if submitErr := submitSignal(ctx, queries, history.Request); submitErr != nil {
		return submitErr
	}
	if beginErr := beginSignal(ctx, queries, key, started); beginErr != nil {
		return beginErr
	}
	return completeSignal(ctx, queries, key, pair)
}
