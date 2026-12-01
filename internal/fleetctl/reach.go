package fleetctl

import (
	"context"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// Reach reports whether host is reachable now: it has an open Take, or it was heard within OfflineAfter. It also returns a
// channel that closes at the next change in that. It is a stub that has no error to return: it reports host unreachable,
// with a nil channel that never closes.
func (k *Keeper) Reach(_ string) (bool, <-chan struct{}) {
	return false, nil
}

// Heard returns the time host was last heard from, or the zero time when it has never been heard. It is a stub that
// returns the zero time.
func (k *Keeper) Heard(_ string) time.Time {
	return time.Time{}
}

// Heartbeat returns host's stored heartbeat and the time it was heard. It is a stub: it fails with an error that wraps
// errors.ErrUnsupported.
func (k *Keeper) Heartbeat(_ context.Context, _ string) (*fleetv1.Heartbeat, time.Time, error) {
	return nil, time.Time{}, unsupported("Heartbeat")
}
