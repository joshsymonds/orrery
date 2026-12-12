package store

import (
	"context"
	"database/sql"
	"errors"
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

// HostHealthBetween returns the health messages host sent that the controller received in [from, to], oldest first.
// It is not built yet and returns an error saying so.
func (*Store) HostHealthBetween(context.Context, string, time.Time, time.Time) ([]HostHealth, error) {
	return notBuilt[[]HostHealth]("host health between two times")
}

// InstanceRuns returns the process runs on the machine instance that started in [from, to]. It is not built yet and
// returns an error saying so.
func (*Store) InstanceRuns(context.Context, string, time.Time, time.Time) ([]ProcessRun, error) {
	return notBuilt[[]ProcessRun]("process runs on a machine instance")
}

// GrantRun returns the newest process run recorded under grant, and whether one is. Newest is the latest ended, or
// started when it has not ended, with the higher id first when those are equal. It returns false, and no error, for a
// grant no run is recorded under.
func (s *Store) GrantRun(ctx context.Context, grant string) (ProcessRun, bool, error) {
	row, err := sqlcgen.New(s.read).GetGrantRun(ctx, grant)
	if errors.Is(err, sql.ErrNoRows) {
		return ProcessRun{}, false, nil
	}
	if err != nil {
		return ProcessRun{}, false, fmt.Errorf("read process run of grant %s: %w", grant, err)
	}
	run, err := processRunOf(row)
	if err != nil {
		return ProcessRun{}, false, err
	}
	return run, true, nil
}
