package fleetctl

import (
	"context"
	"strconv"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// QueueUnwaited queues work in host's inbox with no caller waiting for its Result, and returns the item's id. It wakes the open
// Take of host, as every queueing call does.
func (k *Keeper) QueueUnwaited(ctx context.Context, host string, work *fleetv1.Work) (string, error) {
	kind, body, err := encodeWork(work)
	if err != nil {
		return "", err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	id, err := k.cfg.Store.QueueWork(ctx, host, kind, body, k.cfg.Now())
	if err != nil {
		return "", err
	}
	k.callQueued(host, id)
	k.signalTakeLocked(host)
	return strconv.FormatInt(id, 10), nil
}

// StepTake opens a Take of host whose passes the test runs one at a time. Each call of pass runs one pass, as Take does each
// time it wakes, and returns once the pass has sent all it may. end closes the Take.
func (k *Keeper) StepTake(ctx context.Context, host string) (
	pass func(send func(*fleetv1.TakeResponse) error) error, end func(), err error,
) {
	open, _, err := k.openTake(ctx, host)
	if err != nil {
		return nil, nil, err
	}
	handled := make(map[int64]bool)
	pass = func(send func(*fleetv1.TakeResponse) error) error {
		return k.sendQueued(ctx, host, open, handled, send)
	}
	return pass, func() { k.closeTake(host, open) }, nil
}
