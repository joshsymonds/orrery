package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// SignalWork keeps the two kinds of history distinct. Legacy attempts have no journal lease.
type SignalWork struct {
	fleet.History
	Attempts []SignalAttempt
}

// SignalAttempt is one retained legacy execution, possibly not yet complete.
type SignalAttempt struct {
	Key      fleet.AttemptKey
	Feedback *fleetv1.FleetFeedback
}

// SignalWorkload reads both journals at the same SQLite snapshot, including pending work.
func (s *Store) SignalWorkload(ctx context.Context) ([]SignalWork, error) {
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin signal read: %w", err)
	}
	work, err := signalWorkload(ctx, tx)
	if err != nil {
		return nil, errors.Join(err, tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("finish signal read: %w", err)
	}
	return work, nil
}

func signalWorkload(ctx context.Context, tx *sql.Tx) (result []SignalWork, retErr error) {
	queries := sqlcgen.New(tx)
	rows, err := queries.ListFleetRequestsForReclaim(ctx)
	if err != nil {
		return nil, fmt.Errorf("list journal: %w", err)
	}
	var work []SignalWork
	for _, row := range rows {
		h, readErr := readFleetHistory(ctx, queries, row)
		if readErr != nil {
			return nil, readErr
		}
		work = append(work, SignalWork{History: h})
	}
	// Journal feedback is also indexed for comparisons, not a second legacy execution.
	ids, err := tx.QueryContext(ctx, `SELECT request_id FROM signal_requests
 WHERE request_id NOT IN (SELECT request_id FROM fleet_requests) ORDER BY arrived_usec, request_id`)
	if err != nil {
		return nil, fmt.Errorf("list signal requests: %w", err)
	}
	defer func() { retErr = errors.Join(retErr, ids.Close()) }()
	for ids.Next() {
		var id string
		if err = ids.Scan(&id); err != nil {
			return nil, fmt.Errorf("signal id: %w", err)
		}
		row, readErr := legacyWork(ctx, queries, id)
		if readErr != nil {
			return nil, readErr
		}
		work = append(work, row)
	}
	if err = ids.Err(); err != nil {
		return nil, fmt.Errorf("signal ids: %w", err)
	}
	return work, nil
}

var errSignalIdentity = errors.New("inconsistent signal identity")

func legacyWork(ctx context.Context, queries *sqlcgen.Queries, id string) (SignalWork, error) {
	row, err := queries.GetSignalRequest(ctx, id)
	if err != nil {
		return SignalWork{}, fmt.Errorf("read signal request: %w", err)
	}
	req := new(fleetv1.FleetRequest)
	if err = proto.Unmarshal(row.RequestPb, req); err != nil {
		return SignalWork{}, fmt.Errorf("decode request: %w", err)
	}
	if !validSignalRequest(row, req) {
		return SignalWork{}, errSignalIdentity
	}
	work := SignalWork{History: fleet.History{Request: req}}
	attempts, err := queries.ListSignalAttempts(ctx, id)
	if err != nil {
		return SignalWork{}, fmt.Errorf("list attempts: %w", err)
	}
	for _, record := range attempts {
		attempt := SignalAttempt{
			Key: fleet.AttemptKey{
				RequestID: id,
				GrantID:   record.GrantID.String,
				AttemptID: record.AttemptID,
				Ordinal:   record.AttemptNo,
			},
		}
		if len(record.FeedbackPb) != 0 {
			feedback := new(fleetv1.FleetFeedback)
			if err = proto.Unmarshal(record.FeedbackPb, feedback); err != nil {
				return SignalWork{}, fmt.Errorf("decode feedback: %w", err)
			}
			if feedback.GetAttemptId() != record.AttemptID || feedback.GetGrantId() != record.GrantID.String ||
				feedback.GetRequestId() != id {
				return SignalWork{}, errSignalIdentity
			}
			attempt.Feedback = feedback
		}
		work.Attempts = append(work.Attempts, attempt)
	}
	return work, nil
}

// SignalWindow requires an authority-selected incarnation. Neither a name nor an address alone is a key.
func (s *Store) SignalWindow(
	ctx context.Context,
	machine *fleetv1.FleetMachine,
	from, to time.Time,
) ([]*fleetv1.FleetSample, error) {
	if machine.GetMachineId() == "" || machine.GetIncarnation() == "" {
		return nil, errSignalIdentity
	}
	rows, err := sqlcgen.New(s.read).
		ListSignalWindow(ctx, sqlcgen.ListSignalWindowParams{MachineID: machine.GetMachineId(), Incarnation: machine.GetIncarnation(), ReceivedUsec: from.UnixMicro(), ReceivedUsec_2: to.UnixMicro()})
	if err != nil {
		return nil, fmt.Errorf("signal window: %w", err)
	}
	var samples []*fleetv1.FleetSample
	for _, row := range rows {
		sample := new(fleetv1.FleetSample)
		if row.HealthID.Valid {
			health := new(fleetv1.Health)
			if err = proto.Unmarshal(row.Health, health); err != nil {
				return nil, fmt.Errorf("decode health: %w", err)
			}
			sample = health.GetReadings().GetSample()
		} else if err = proto.Unmarshal(row.SamplePb, sample); err != nil {
			return nil, fmt.Errorf("decode sample: %w", err)
		}
		if !proto.Equal(sample.GetMachine(), machine) || sample.GetSampleId() != row.SampleID ||
			sample.GetSource() != row.Source ||
			sample.GetBootId() != row.BootID.String ||
			sample.GetReceived().AsTime().UnixMicro() != row.ReceivedUsec {
			return nil, errSignalIdentity
		}
		samples = append(samples, sample)
	}
	return samples, nil
}

// SignalSession reads current state for a resolved session, including a pane.
func (s *Store) SignalSession(ctx context.Context, id string) (EngineRow, error) {
	row, err := sqlcgen.New(s.read).GetSession(ctx, id)
	if err != nil {
		return EngineRow{}, fmt.Errorf("signal session: %w", err)
	}
	return EngineRow{ID: row.ID, Kind: row.Kind, State: row.State, Held: row.Held, Dir: row.Dir}, nil
}

func validSignalRequest(row sqlcgen.SignalRequest, req *fleetv1.FleetRequest) bool {
	prov := req.GetProvenance()
	requester := prov.GetSession()
	if requester == "" {
		requester = "role:" + prov.GetRole()
	}
	return req.GetRequestId() == row.RequestID && prov.GetProject() == row.Project &&
		requester == row.Requester &&
		prov.GetWorkload() == row.Workload &&
		prov.GetEnvironment() == row.Environment &&
		req.GetArrived().AsTime().UnixMicro() == row.ArrivedUsec
}
