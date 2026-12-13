package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

func loadExecution(ctx context.Context, q *sqlcgen.Queries, id int64) (*fleetv1.FleetReadings, error) {
	data, err := q.GetProcessExecution(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	r := new(fleetv1.FleetReadings)
	if err == nil {
		err = proto.Unmarshal(data, r)
	}
	if err != nil {
		return nil, fmt.Errorf("read execution of run %d: %w", id, err)
	}
	return r, nil
}

func saveExecution(ctx context.Context, q *sqlcgen.Queries, id int64, run ProcessRun) error {
	r := run.Execution
	if r.AttemptId != "" {
		if err := linkExecution(ctx, q, id, run); err != nil {
			return err
		}
	}
	data, err := proto.Marshal(r)
	if err == nil {
		err = q.InsertProcessExecution(ctx, sqlcgen.InsertProcessExecutionParams{Run: id, ReadingsPb: data})
	}
	if err != nil {
		return fmt.Errorf("save execution of run %d: %w", id, err)
	}
	return nil
}

// linkExecution runs under the process insert's writer fence. Only the controller supplies the attempt ID.
func linkExecution(ctx context.Context, q *sqlcgen.Queries, id int64, run ProcessRun) error {
	r := run.Execution
	row, err := q.GetFleetRecord(ctx, r.AttemptId)
	if err != nil {
		return fmt.Errorf("execution attempt: %w", err)
	}
	req, err := q.GetFleetRequest(ctx, row.RequestID)
	if err != nil {
		return fmt.Errorf("execution request: %w", err)
	}
	h, err := loadFleetHistory(ctx, q, req)
	if err != nil {
		return err
	}
	a := h.Records[row.Sequence-1].GetAttempt()
	if a == nil || run.Grant == "" || run.Grant != a.GrantId || !proto.Equal(a.Machine, r.Machine) || !slices.ContainsFunc(h.Request.Keys, func(k *fleetv1.FleetWorkKey) bool { return k.Repository == run.Repository }) {
		return fmt.Errorf("execution does not own attempt %q", r.AttemptId)
	}
	at := timestamppb.New(run.Ended)
	reading := &fleetv1.FleetRecord{RecordId: fmt.Sprintf("run:%d:readings", id), RequestId: req.RequestID, Recorded: at, Body: &fleetv1.FleetRecord_Readings{Readings: r}}
	pulse := &fleetv1.FleetPulse{AttemptId: r.AttemptId, ReadingsId: reading.RecordId, Observation: "exit", Scope: r.Scope, Progress: r.Progress, Dumps: r.Dumps}
	record := &fleetv1.FleetRecord{RecordId: fmt.Sprintf("run:%d:pulse", id), RequestId: req.RequestID, Recorded: at, Body: &fleetv1.FleetRecord_Pulse{Pulse: pulse}}
	return appendFleetHistory(ctx, q, h, fleet.Append{RequestID: req.RequestID, ExpectedSequence: int64(len(h.Records)), Records: []*fleetv1.FleetRecord{reading, record}})
}
