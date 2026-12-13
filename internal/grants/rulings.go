package grants

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"time"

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

func (b *Broker) readyLocked() error {
	if b.closed {
		return ErrClosed
	}
	if !b.ruledReady {
		return fleet.ErrRulingsUnavailable
	}
	return nil
}

func (b *Broker) ready() error { b.mu.Lock(); defer b.mu.Unlock(); return b.readyLocked() }

func (b *Broker) readFleet(ctx context.Context) (store.FleetRestore, error) {
	state, err := b.rulings.Journal.RestoreFleet(ctx)
	if err != nil {
		return state, fmt.Errorf("read ruling state: %w", err)
	}
	return state, nil
}

func (b *Broker) commit(ctx context.Context, change store.FleetCommit) error {
	if err := b.rulings.Journal.CommitFleet(ctx, change); err != nil {
		return fmt.Errorf("write ruling state: %w", err)
	}
	return nil
}

func (b *Broker) notify(ctx context.Context, reasons []fleet.Reason) {
	if b.rulings.Notify == nil {
		return
	}
	for _, reason := range reasons {
		b.rulings.Notify(ctx, reason.Lane)
	}
}

func eventAt(now time.Time, lane fleet.Lane, cause, detail string) fleet.Reason {
	id := rand.Text()
	return fleet.Reason{ID: id, IncidentID: id, Lane: lane, Cause: cause, Explanation: detail, Raised: now, Due: now}
}

// Observe durably exposes destination evidence without selecting a response.
func (b *Broker) Observe(ctx context.Context, signal fleet.Signal) error {
	if err := b.ready(); err != nil {
		return err
	}
	if signal.Destination.GetMachineId() == "" || signal.Destination.GetIncarnation() == "" {
		return fleet.ErrStaleRuling
	}
	reason := eventAt(b.now(), fleet.Distress, "observation", "destination observation")
	reason.Signal = &signal
	return b.Raise(ctx, reason)
}

// Raise persists demand before nudging the independent scheduler.
func (b *Broker) Raise(ctx context.Context, reason fleet.Reason) error {
	if err := b.ready(); err != nil {
		return err
	}
	change := store.FleetCommit{Reasons: []fleet.Reason{reason}}
	if writeErr := b.commit(ctx, change); writeErr != nil {
		return writeErr
	}
	b.notify(ctx, change.Reasons)
	return nil
}

// Pending includes absolute future looks on both lanes.
func (b *Broker) Pending(ctx context.Context) ([]fleet.Reason, error) {
	if err := b.ready(); err != nil {
		return nil, err
	}
	state, err := b.readFleet(ctx)
	return state.Pending, err
}

func claimed(state store.FleetRestore, owner fleet.AttemptFence) bool {
	return slices.ContainsFunc(
		state.Claims,
		func(claim fleet.AttemptClaim) bool { return store.SameAttempt(owner, claim.Attempt) },
	)
}

func ownerOf(state store.FleetRestore, grant string) fleet.AttemptFence {
	// A legacy release may have withdrawn the grant independently of R1.
	// Its unreconciled lease still counts for packing, but cannot authorize use.
	if !slices.ContainsFunc(state.Grants, func(row store.GrantRow) bool { return row.ID == grant }) {
		return fleet.AttemptFence{}
	}
	for _, history := range state.Histories {
		owner, _ := store.FleetOwner(history)
		if owner.GrantID == grant && !claimed(state, owner) {
			return owner
		}
	}
	return fleet.AttemptFence{}
}

// CurrentAttempt returns only an unclaimed, still-owned attempt.
func (b *Broker) CurrentAttempt(ctx context.Context, grant string) (fleet.AttemptFence, error) {
	if err := b.ready(); err != nil {
		return fleet.AttemptFence{}, err
	}
	state, err := b.readFleet(ctx)
	if err != nil {
		return fleet.AttemptFence{}, err
	}
	owner := ownerOf(state, grant)
	if owner.AttemptID == "" {
		return owner, ErrNotRunning
	}
	return owner, nil
}

// Handoff records both immediate demand and a separate future recheck. The
// immutable reason keys deduplicate the ruling, even after acknowledgment.
func (b *Broker) Handoff(ctx context.Context, handoff fleet.Handoff) error {
	if err := b.ready(); err != nil {
		return err
	}
	state, err := b.readFleet(ctx)
	if err != nil {
		return err
	}
	attempt := handoff.Process.Attempt
	now := b.now()
	if handoff.RulingID == "" || !handoff.NextLook.After(now) ||
		!store.SameAttempt(ownerOf(state, attempt.GrantID), attempt) {
		return fleet.ErrStaleRuling
	}
	reason := eventAt(now, fleet.Distress, "handoff", handoff.Reason)
	reason.ID = "handoff:" + handoff.RulingID
	reason.IncidentID = reason.ID
	reason.Handoff = &handoff
	look := reason
	look.ID = "look:" + reason.ID
	look.Due = handoff.NextLook
	change := store.FleetCommit{ExpectedGeneration: &state.Generation, Reasons: []fleet.Reason{reason, look}}
	if writeErr := b.commit(ctx, change); writeErr != nil {
		return writeErr
	}
	b.notify(ctx, change.Reasons)
	return nil
}

const changedCode = "changed"

func stale(detail string) (fleet.Effects, error) {
	return changed([]fleet.Diagnostic{{Code: changedCode, Field: "snapshot", Summary: detail}})
}

func changed(findings []fleet.Diagnostic) (fleet.Effects, error) {
	err := fmt.Errorf("%s: %s: %w", findings[0].Field, findings[0].Summary, fleet.ErrStaleRuling)
	return fleet.Effects{Changed: findings}, err
}

func (b *Broker) rejectStart(ctx context.Context, err error) error {
	return errors.Join(
		err,
		b.Raise(
			context.WithoutCancel(ctx),
			eventAt(b.now(), fleet.Arrival, "changed", "start refused; check current eligibility and ownership"),
		),
	)
}
