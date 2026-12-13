package grants

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/store"
)

// RulingConfig selects ruled construction even when a dependency is down.
// Config.Clock drives observations and deadlines. Notify is a post-commit
// nudge, not the inbox. No external callback runs under the broker lock.
type RulingConfig struct {
	Journal   store.RulingJournal
	Binder    fleet.Binder
	Inventory fleet.FreshInventory
	Notify    func(context.Context, fleet.Lane)
	Stop      fleet.StopAttempt
	PreStart  func(context.Context, fleet.Use) error
}

// Occurrence accompanies Request through Acquire, including command wrappers.
// Supply Binding or a non-executable Diagnostic. Previous is for a new offer,
// never a same-grant reattachment. The client cannot assert restart authority.
type Occurrence struct {
	Binding     *fleet.Binding
	Diagnostic  *fleet.DiagnosticIntake
	Previous    *fleet.AttemptFence
	Restartable bool
}

// Reservation accompanies Grant. Check must call the broker immediately
// before starting the exact selected route. Reattachment starts nothing.
type Reservation struct {
	Use        fleet.Use
	Route      Route
	Reattached bool
	Check      func(context.Context, fleet.Use) error
}

// BeforeStart fails closed even for an incomplete adapter or a reused grant.
func (r *Reservation) BeforeStart(ctx context.Context) error {
	if r == nil || r.Reattached || r.Check == nil {
		return fleet.ErrRulingsUnavailable
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("check fleet reservation: %w", err)
	}
	return r.Check(ctx, r.Use)
}

// Ruled reports construction, not judge health. This optional capability is
// forwarded by wrappers without extending PoolCommands.
func (b *Broker) Ruled() bool { return b.rulings != nil }

var (
	_ fleet.RulingQueue = (*Broker)(nil)
	_ fleet.Incidents   = (*Broker)(nil)
	_ fleet.Watchdog    = (*Broker)(nil)
)

// Snapshot refuses reads until the authoritative queue is installed.
// In particular a zero board or an empty pending list is not a successful read.
func (*Broker) Snapshot(context.Context, int) (fleet.BoardPage, error) {
	return fleet.BoardPage{}, fleet.ErrRulingsUnavailable
}

// FleetPage reads only from the requested snapshot.
func (*Broker) FleetPage(context.Context, fleet.PageRequest) (fleet.BoardPage, error) {
	return fleet.BoardPage{}, fleet.ErrRulingsUnavailable
}

// Apply must commit the complete batch before returning any reservation.
func (*Broker) Apply(context.Context, fleet.Batch) (fleet.Effects, error) {
	return fleet.Effects{}, fleet.ErrRulingsUnavailable
}

// Cancel withdraws exactly one observed queue revision.
func (*Broker) Cancel(context.Context, fleet.RequestVersion, string) error {
	return fleet.ErrRulingsUnavailable
}

// BeforeStart rechecks a committed use against fresh facts and current ownership.
func (*Broker) BeforeStart(context.Context, fleet.Use) error {
	return fleet.ErrRulingsUnavailable
}

// Observe accepts a destination observation even when no work is queued.
func (*Broker) Observe(context.Context, fleet.Signal) error {
	return fleet.ErrRulingsUnavailable
}

// Raise records a reason before signaling the fleet driver.
func (*Broker) Raise(context.Context, fleet.Reason) error {
	return fleet.ErrRulingsUnavailable
}

// Pending includes future looks and unacknowledged reasons from both lanes.
func (*Broker) Pending(context.Context) ([]fleet.Reason, error) {
	return nil, fleet.ErrRulingsUnavailable
}

// CurrentAttempt resolves a grant for watchdog use, never by process name alone.
func (*Broker) CurrentAttempt(context.Context, string) (fleet.AttemptFence, error) {
	return fleet.AttemptFence{}, fleet.ErrRulingsUnavailable
}

// Handoff records a continuing attempt and its process recheck.
func (*Broker) Handoff(context.Context, fleet.Handoff) error {
	return fleet.ErrRulingsUnavailable
}
