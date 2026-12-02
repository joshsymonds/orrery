package fleetctl

import (
	"context"
	"fmt"
	"time"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// reachWatch is the reach of one host as the Keeper tracks it: when the host was last heard, the channel that closes at
// its next change, and the offline timer of its last report while a caller watches it.
type reachWatch struct {
	heard   time.Time
	changed chan struct{}
	// armed is whether an offline timer runs for the host's last report. gen numbers the timers, so a timer that a later
	// report has replaced does nothing when it fires.
	armed bool
	gen   uint64
}

// turn closes the channel of the host's change and starts the channel of the next one.
func (watch *reachWatch) turn() {
	close(watch.changed)
	watch.changed = make(chan struct{})
}

// watchOf returns the watch of host, starting one for a host the Keeper has not tracked. The caller holds k.reachMu, or
// the Keeper is not yet shared.
func (k *Keeper) watchOf(host string) *reachWatch {
	watch, ok := k.watches[host]
	if !ok {
		watch = &reachWatch{changed: make(chan struct{})}
		k.watches[host] = watch
	}
	return watch
}

// seedHeard starts the watch of each host the store holds a heartbeat of with the time that heartbeat was heard, so a
// Keeper started over a store knows the hosts that reported before it started. A store that cannot be read is logged,
// and its hosts read as unheard until each reports again.
func (k *Keeper) seedHeard() {
	states, err := k.cfg.Store.HostStates(context.Background())
	if err != nil {
		k.cfg.Logger.Warn("fleetctl: read the hosts heard before this start", "error", err)
		return
	}
	for _, state := range states {
		if state.Report != nil {
			k.watchOf(state.Host).heard = state.Report.Heard
		}
	}
}

// Reach reports whether host is reachable now: it was heard within OfflineAfter on the Keeper's clock, as Online decides.
// It also returns a channel that closes at the next change of that. A change is the first report that arrives after a
// silence, or OfflineAfter passing since the host's last report, timed on Config.After. A report that leaves the host
// reachable closes nothing, and pushes the offline deadline forward.
func (k *Keeper) Reach(host string) (bool, <-chan struct{}) {
	now := k.cfg.Now()
	k.reachMu.Lock()
	defer k.reachMu.Unlock()
	watch := k.watchOf(host)
	reachable := Online(watch.heard, now)
	if reachable && !watch.armed {
		k.arm(watch, OfflineAfter-now.Sub(watch.heard))
	}
	return reachable, watch.changed
}

// Heard returns the time host was last heard, or the zero time when it has never been heard.
func (k *Keeper) Heard(host string) time.Time {
	k.reachMu.Lock()
	defer k.reachMu.Unlock()
	if watch, ok := k.watches[host]; ok {
		return watch.heard
	}
	return time.Time{}
}

// Heartbeat returns host's stored heartbeat and the time it was heard, as the store keeps them. A host that has never
// reported has an empty heartbeat and the zero time.
func (k *Keeper) Heartbeat(ctx context.Context, host string) (*fleetv1.Heartbeat, time.Time, error) {
	return k.storedHeartbeat(ctx, host)
}

// Health returns host's newest health message and the time the controller received it. A host that has sent none has an
// empty Health and the zero time.
func (k *Keeper) Health(ctx context.Context, host string) (*fleetv1.Health, time.Time, error) {
	row, ok, err := k.cfg.Store.NewestHostHealth(ctx, host)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("read the health of %s: %w", host, err)
	}
	health := &fleetv1.Health{}
	if !ok {
		return health, time.Time{}, nil
	}
	if err = proto.Unmarshal(row.Health, health); err != nil {
		return nil, time.Time{}, fmt.Errorf("decode the health of %s: %w", host, err)
	}
	return health, row.Received, nil
}

// noteHeard records that host was heard at now, by a report the Keeper has stored. A report after a silence turns the
// host reachable, which closes its change channel. When an offline timer runs for the host, this report replaces it, so
// the deadline moves forward from now.
func (k *Keeper) noteHeard(host string, now time.Time) {
	k.reachMu.Lock()
	defer k.reachMu.Unlock()
	watch := k.watchOf(host)
	if !Online(watch.heard, now) {
		watch.turn()
	}
	watch.heard = now
	if watch.armed {
		k.arm(watch, OfflineAfter)
	}
}

// arm starts the offline timer of watch, which fires after d. k.reachMu is held.
func (k *Keeper) arm(watch *reachWatch, d time.Duration) {
	watch.gen++
	watch.armed = true
	go k.expire(watch, watch.gen, k.cfg.After(d))
}

// expire waits for the offline timer of gen to fire. If no report has replaced that timer, the host has been silent for
// OfflineAfter, so its change channel closes.
func (k *Keeper) expire(watch *reachWatch, gen uint64, fired <-chan time.Time) {
	<-fired
	k.reachMu.Lock()
	defer k.reachMu.Unlock()
	if watch.gen != gen {
		return
	}
	watch.armed = false
	watch.turn()
}
