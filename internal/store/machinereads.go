package store

import (
	"context"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// notBuilt returns the zero value of T and the error the machine reads return until they are built, which says that
// read is not built yet.
func notBuilt[T any](read string) (T, error) {
	var none T
	return none, fmt.Errorf("%s is not built yet", read)
}

// HostHealthBetween returns the health messages host sent that the controller received in [from, to], oldest first. It
// reads on the store's read connection and changes nothing.
func (s *Store) HostHealthBetween(ctx context.Context, host string, from, to time.Time) ([]HostHealth, error) {
	rows, err := sqlcgen.New(s.read).ListHostHealthBetween(ctx, sqlcgen.ListHostHealthBetweenParams{
		Host: host, FromUnix: from.Unix(), ToUnix: to.Unix(),
	})
	if err != nil {
		return nil, fmt.Errorf("list health of %s from %s to %s: %w", host, from, to, err)
	}
	healths := make([]HostHealth, 0, len(rows))
	for _, row := range rows {
		healths = append(healths, hostHealthOf(row))
	}
	return healths, nil
}

// InstanceRuns returns the process runs on the machine instance that started in [from, to], oldest first. Each run
// keeps its grant, argv and the machine's load at its start and its end. It reads on the store's read connection and
// changes nothing.
func (s *Store) InstanceRuns(ctx context.Context, instance string, from, to time.Time) ([]ProcessRun, error) {
	rows, err := sqlcgen.New(s.read).ListInstanceRuns(ctx, sqlcgen.ListInstanceRunsParams{
		Instance: instance, FromMs: unixMilli(from), ToMs: unixMilli(to),
	})
	if err != nil {
		return nil, fmt.Errorf("list runs of instance %s from %s to %s: %w", instance, from, to, err)
	}
	runs := make([]ProcessRun, 0, len(rows))
	for _, row := range rows {
		run, readErr := processRunOf(row)
		if readErr != nil {
			return nil, readErr
		}
		runs = append(runs, run)
	}
	return runs, nil
}

// GrantRun returns the newest process run recorded under grant, and whether one is. It is not built yet and returns an
// error saying so.
func (*Store) GrantRun(context.Context, string) (ProcessRun, bool, error) {
	run, err := notBuilt[ProcessRun]("the process run of a grant")
	return run, false, err
}
