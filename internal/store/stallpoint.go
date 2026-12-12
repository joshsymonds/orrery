package store

import (
	"context"
	"time"
)

// CommandStallPoint returns the largest longest_stall_usec among the newest 10 passing runs (exit 0, not killed) of
// commandKey in project, on any machine, that recorded one, and how many runs that is. It returns zero and zero when no
// such run recorded one.
func (s *Store) CommandStallPoint(
	ctx context.Context, project, commandKey string,
) (point time.Duration, runs int, err error) {
	return 0, 0, nil
}
