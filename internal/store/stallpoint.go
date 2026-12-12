package store

import (
	"context"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// stallPointRuns is how many of the newest passing runs of a command CommandStallPoint takes its stall point from.
const stallPointRuns = 10

// CommandStallPoint returns the largest longest_stall_usec among the newest 10 passing runs (exit 0, not killed) of
// commandKey in repository, on any machine, that recorded one, and how many runs that is. It returns zero and zero when
// no such run recorded one.
func (s *Store) CommandStallPoint(
	ctx context.Context, repository, commandKey string,
) (point time.Duration, runs int, err error) {
	stalls, err := sqlcgen.New(s.read).NewestPassingStalls(ctx, sqlcgen.NewestPassingStallsParams{
		Repository: repository, CommandKey: commandKey, Count: stallPointRuns,
	})
	if err != nil {
		return 0, 0, fmt.Errorf("passing stalls of %q in %s: %w", commandKey, repository, err)
	}
	if len(stalls) == 0 {
		return 0, 0, nil
	}
	// The query selects only runs whose stall is recorded, so every stall here is valid.
	largest := stalls[0].Int64
	for _, stall := range stalls[1:] {
		largest = max(largest, stall.Int64)
	}
	return time.Duration(largest) * time.Microsecond, len(stalls), nil
}
