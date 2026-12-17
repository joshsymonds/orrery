package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// CommandSelection restricts an accounting read to one caller or an authorized fleet view.
// Physical selects one producer. Otherwise From and To select overlapping attempts in microseconds.
type CommandSelection struct {
	Caller             string
	Fleet              bool
	Physical, From, To int64
}

// CommandCharge is one physical attempt regardless of how many commands subscribe.
type CommandCharge struct {
	ID            string
	Machine       string
	Started       int64
	Completed     *int64
	Feedback      *fleetv1.FleetFeedback
	Subscriptions int64
}

// CommandCharges streams a single read snapshot. A subscription grants no access after withdrawal.
// Only the last placement is present on the command row. Never assign it to a previous attempt.
func (s *Store) CommandCharges(ctx context.Context, sel CommandSelection, visit func(CommandCharge) error) (err error) {
	if !sel.Fleet && sel.Caller == "" {
		return errors.New("command accounting requires a caller")
	}
	const base = `
 SELECT a.attempt_id,a.started_usec,a.completed_usec,a.feedback_pb,
 CASE WHEN c.grant_id=a.grant_id AND a.attempt_no=1 AND NOT EXISTS
 (SELECT 1 FROM signal_attempts b WHERE b.request_id=a.request_id AND b.attempt_no>1)
 THEN c.machine ELSE '' END,
 CASE WHEN ?1 AND c.action<>'' THEN (SELECT count(*) FROM command_runs sub WHERE sub.producer=c.id AND sub.fenced=0)
 ELSE 0 END
 FROM signal_attempts a
 JOIN command_runs c ON c.id=CAST(substr(a.request_id,2) AS INTEGER)
 WHERE a.request_id='c'||c.id AND c.producer IS NULL
 AND EXISTS (SELECT 1 FROM signal_work_keys k WHERE k.request_id=a.request_id
 AND k.work_kind=?2 AND k.work_id=CAST(c.id AS TEXT))
 AND (?1 OR (c.action='' AND c.caller=?3) OR EXISTS
 (SELECT 1 FROM command_runs sub WHERE sub.producer=c.id AND sub.caller=?3 AND sub.fenced=0))
`
	args := []any{sel.Fleet, fleetv1.FleetWorkKind_FLEET_WORK_KIND_COMMAND, sel.Caller}
	query := base + " AND a.started_usec<?5 AND (a.completed_usec IS NULL OR a.completed_usec>?4)"
	if sel.Physical > 0 {
		query = base + " AND a.request_id=?4 ORDER BY a.attempt_no"
		args = append(args, fmt.Sprintf("c%d", sel.Physical))
	} else {
		args = append(args, sel.From, sel.To)
	}
	rows, err := s.read.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("read command charges: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var a CommandCharge
		var completed sql.NullInt64
		var data []byte
		if err = rows.Scan(&a.ID, &a.Started, &completed, &data, &a.Machine, &a.Subscriptions); err != nil {
			return fmt.Errorf("scan charge: %w", err)
		}
		if completed.Valid {
			a.Completed = &completed.Int64
			if decodeErr := a.decode(data); decodeErr != nil {
				return decodeErr
			}
		}
		if visitErr := visit(a); visitErr != nil {
			return visitErr
		}
	}
	return errors.Join(rows.Err())
}

func (a *CommandCharge) decode(data []byte) error {
	a.Feedback = new(fleetv1.FleetFeedback)
	if err := proto.Unmarshal(data, a.Feedback); err != nil {
		return fmt.Errorf("decode charge: %w", err)
	}
	if a.Feedback.AttemptId != a.ID {
		return errors.New("mismatched command attempt")
	}
	if machine := a.Feedback.GetReadings().GetMachine().GetMachineId(); machine != "" {
		a.Machine = machine
	}
	return nil
}
