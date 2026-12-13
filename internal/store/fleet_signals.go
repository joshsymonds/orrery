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

func loadExecution(ctx context.Context, queries *sqlcgen.Queries, id int64, dest **fleetv1.FleetReadings) error {
	data, err := queries.GetProcessExecution(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	readings := new(fleetv1.FleetReadings)
	if err == nil {
		err = proto.Unmarshal(data, readings)
	}
	if err != nil {
		return fmt.Errorf("read execution of run %d: %w", id, err)
	}
	*dest = readings
	return nil
}

func saveExecution(ctx context.Context, queries *sqlcgen.Queries, id int64, run ProcessRun) error {
	readings := run.Execution
	if readings.AttemptId != "" {
		if err := linkExecution(ctx, queries, id, run); err != nil {
			return err
		}
	}
	data, err := proto.Marshal(readings)
	if err == nil {
		err = queries.InsertProcessExecution(ctx, sqlcgen.InsertProcessExecutionParams{Run: id, ReadingsPb: data})
	}
	if err != nil {
		return fmt.Errorf("save execution of run %d: %w", id, err)
	}
	return nil
}

// linkExecution runs under the process insert's writer fence. Only the controller supplies the attempt ID.
func linkExecution(ctx context.Context, queries *sqlcgen.Queries, id int64, run ProcessRun) error {
	readings := run.Execution
	row, err := queries.GetFleetRecord(ctx, readings.AttemptId)
	if err != nil {
		return fmt.Errorf("execution attempt: %w", err)
	}
	req, err := queries.GetFleetRequest(ctx, row.RequestID)
	if err != nil {
		return fmt.Errorf("execution request: %w", err)
	}
	history, err := loadFleetHistory(ctx, queries, req)
	if err != nil {
		return err
	}
	a := history.Records[row.Sequence-1].GetAttempt()
	if a == nil || run.Grant == "" || run.Grant != a.GrantId || !proto.Equal(a.Machine, readings.Machine) ||
		!slices.ContainsFunc(
			history.Request.Keys,
			func(k *fleetv1.FleetWorkKey) bool { return k.Repository == run.Repository },
		) {
		return fmt.Errorf("execution does not own attempt %q", readings.AttemptId)
	}
	at := timestamppb.New(run.Ended)
	reading := &fleetv1.FleetRecord{
		RecordId:  fmt.Sprintf("run:%d:readings", id),
		RequestId: req.RequestID,
		Recorded:  at,
		Body:      &fleetv1.FleetRecord_Readings{Readings: readings},
	}
	pulse := &fleetv1.FleetPulse{
		AttemptId:   readings.AttemptId,
		ReadingsId:  reading.RecordId,
		Observation: "exit",
		Scope:       readings.Scope,
		Progress:    readings.Progress,
		Dumps:       readings.Dumps,
	}
	record := &fleetv1.FleetRecord{
		RecordId:  fmt.Sprintf("run:%d:pulse", id),
		RequestId: req.RequestID,
		Recorded:  at,
		Body:      &fleetv1.FleetRecord_Pulse{Pulse: pulse},
	}
	return appendFleetHistory(
		ctx,
		queries,
		history,
		fleet.Append{
			RequestID:        req.RequestID,
			ExpectedSequence: int64(len(history.Records)),
			Records:          []*fleetv1.FleetRecord{reading, record},
		},
	)
}
