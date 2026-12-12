package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// RunRuling is one ruling made on a grant's run: what was chosen, who chose it, and the line that woke the ruling.
type RunRuling struct {
	// ID is the ruling's id, set by AddRunRuling.
	ID int64
	// Grant is the id of the grant the ruling was made on.
	Grant string
	// Epic and Task name the work the ruling was for; each is empty when it was for none.
	Epic string
	Task string
	// At is when the ruling was made.
	At time.Time
	// Who is who made the ruling, and Woke the line that woke it; Woke is empty when none did.
	Who  string
	Woke string
	// Choice is what the ruling chose and Reason why it chose it; Reason is empty when none was given.
	Choice string
	Reason string
	// NextLook is when the grant's run is next to be looked at; zero for none.
	NextLook time.Time
}

// AddRunRuling records one ruling and returns its id. Its time is kept in unix milliseconds, and a zero NextLook is kept
// as NULL.
func (s *Store) AddRunRuling(ctx context.Context, ruling RunRuling) (int64, error) {
	var id int64
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		var insertErr error
		id, insertErr = queries.InsertRunRuling(ctx, sqlcgen.InsertRunRulingParams{
			Grant: ruling.Grant, Epic: ruling.Epic, Task: ruling.Task, At: ruling.At.UnixMilli(), Who: ruling.Who,
			Woke: ruling.Woke, Choice: ruling.Choice, Reason: ruling.Reason, NextLook: unixMilli(ruling.NextLook),
		})
		if insertErr != nil {
			return fmt.Errorf("insert ruling on grant %s: %w", ruling.Grant, insertErr)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

// RunRulings returns the rulings made on a grant, newest first. It returns no rulings for a grant with none.
func (s *Store) RunRulings(ctx context.Context, grant string) ([]RunRuling, error) {
	rows, err := sqlcgen.New(s.read).ListRunRulings(ctx, grant)
	if err != nil {
		return nil, fmt.Errorf("list rulings of grant %s: %w", grant, err)
	}
	rulings := make([]RunRuling, 0, len(rows))
	for _, row := range rows {
		rulings = append(rulings, runRulingOf(row))
	}
	return rulings, nil
}

// lastRunRulingOf returns the last ruling made on run's grant while run ran: the newest of its grant's rulings whose time
// lies within run's Started and Ended. The bool is false when run has no grant, or when no ruling of its grant lies within
// it.
func lastRunRulingOf(ctx context.Context, queries *sqlcgen.Queries, run ProcessRun) (RunRuling, bool, error) {
	if run.Grant == "" {
		return RunRuling{}, false, nil
	}
	row, err := queries.LastRunRuling(ctx, sqlcgen.LastRunRulingParams{
		Grant: run.Grant, Earliest: run.Started.UnixMilli(), Latest: run.Ended.UnixMilli(),
	})
	if errors.Is(err, sql.ErrNoRows) {
		return RunRuling{}, false, nil
	}
	if err != nil {
		return RunRuling{}, false, fmt.Errorf("last ruling of grant %s for process run %d: %w", run.Grant, run.ID, err)
	}
	return runRulingOf(row), true, nil
}

// runRulingOf reads a run_rulings row as a RunRuling: its times from unix milliseconds, and a NULL next look as zero.
func runRulingOf(row sqlcgen.RunRuling) RunRuling {
	return RunRuling{
		ID: row.ID, Grant: row.Grant, Epic: row.Epic, Task: row.Task, At: time.UnixMilli(row.At), Who: row.Who,
		Woke: row.Woke, Choice: row.Choice, Reason: row.Reason, NextLook: timeOfMilli(row.NextLook),
	}
}
