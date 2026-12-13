package grants

import (
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/store"
)

// fleetLooks serializes observation edges, journal appends and timer replacement,
// independently of settlement and process deadlines. Only the journal can remove
// work. delivered records the local nudge and whether Pending has drained it.
type fleetLooks struct {
	mu        sync.Mutex
	closed    bool
	arm       *fleetLookArm
	delivered map[string]bool
	signals   map[string]destinationReading
}

type fleetLookArm struct {
	stop func() bool
	due  time.Time
	rows []fleet.Reason
}

func (looks *fleetLooks) close() {
	looks.mu.Lock()
	defer looks.mu.Unlock()
	looks.closed = true
	if looks.arm != nil {
		looks.arm.stop()
		looks.arm = nil
	}
}

// Pending is the driver's drain, on startup, on a nudge and after applying a
// batch. It is not an acknowledgement. New reasons after this cut get their
// own nudge even while the judge is still working on the preceding board.
func (b *Broker) Pending(ctx context.Context) ([]fleet.Reason, error) {
	return b.pending(ctx, true)
}

// DrainFleet arms future deadlines like Pending, but the calling driver
// consumes the ready lanes itself, without a second self-notification.
func (b *Broker) DrainFleet(ctx context.Context) ([]fleet.Reason, error) {
	return b.pending(ctx, false)
}

func (b *Broker) pending(ctx context.Context, notify bool) ([]fleet.Reason, error) {
	b.looks.mu.Lock()
	state, err := b.readLooks(ctx)
	if err != nil {
		b.looks.mu.Unlock()
		return nil, err
	}
	lanes := b.scheduleLooks(ctx, state.Pending, true)
	b.looks.mu.Unlock()
	if notify {
		b.notifyLooks(ctx, lanes)
	}
	return state.Pending, nil
}

func (b *Broker) readLooks(ctx context.Context) (store.FleetRestore, error) {
	if b.looks.closed {
		return store.FleetRestore{}, ErrClosed
	}
	if !b.Ruled() || b.rulings.Journal == nil {
		return store.FleetRestore{}, fleet.ErrRulingsUnavailable
	}
	state, err := b.rulings.Journal.RestoreFleet(ctx)
	if err != nil {
		return store.FleetRestore{}, fmt.Errorf("read fleet incidents: %w", err)
	}
	if b.looks.signals == nil {
		if restoreErr := b.restoreSignals(ctx, state); restoreErr != nil {
			return store.FleetRestore{}, restoreErr
		}
	}
	return state, nil
}

// Raise persists an event or a requested future look. A judge fault with an
// explicit Due is visible immediately in Pending, not a hot retry or a grant.
func (b *Broker) Raise(ctx context.Context, reason fleet.Reason) error {
	b.looks.mu.Lock()
	lanes, err := b.raiseLocked(ctx, reason)
	b.looks.mu.Unlock()
	b.notifyLooks(ctx, lanes)
	return err
}

func (b *Broker) raiseLocked(ctx context.Context, reason fleet.Reason) ([]fleet.Lane, error) {
	state, err := b.readLooks(ctx)
	if err != nil {
		return nil, err
	}
	if reason.Cause == "" || (reason.Lane != fleet.Arrival && reason.Lane != fleet.Distress) {
		return nil, fmt.Errorf("fleet incident needs a lane and cause: %w", fleet.ErrRulingsUnavailable)
	}
	now := b.now()
	if reason.Raised.IsZero() {
		reason.Raised = now
	}
	if reason.Due.IsZero() {
		reason.Due = reason.Raised
	}
	if reason.ID == "" {
		reason.ID = reasonID(reason.Handoff)
	}
	if recordedReason(state, reason.ID) {
		return b.scheduleLooks(ctx, state.Pending, false), nil
	}
	if reason.IncidentID == "" {
		reason.IncidentID = b.looks.group(state.Pending, reason, now)
	}
	rows := []fleet.Reason{reason}
	if h := reason.Handoff; h != nil && h.NextLook.After(reason.Due) {
		look := reason
		look.ID, look.Cause, look.Due = reason.ID+":look", "handoff recheck", h.NextLook
		rows = append(rows, look)
	}
	if err = b.rulings.Journal.CommitFleet(ctx, store.FleetCommit{Reasons: rows}); err != nil {
		return nil, fmt.Errorf("record fleet incident: %w", err)
	}
	return b.scheduleLooks(ctx, append(state.Pending, rows...), false), nil
}

func reasonID(handoff *fleet.Handoff) string {
	if handoff != nil && handoff.RulingID != "" {
		return "handoff:" + handoff.RulingID
	}
	return rand.Text()
}

func recordedReason(state store.FleetRestore, id string) bool {
	for _, row := range state.Pending {
		if row.ID == id {
			return true
		}
	}
	for _, decision := range state.Decisions {
		if slices.Contains(decision.Batch.Ack, id) {
			return true
		}
	}
	return false
}

func (looks *fleetLooks) group(rows []fleet.Reason, reason fleet.Reason, now time.Time) string {
	for _, row := range rows {
		if row.Lane != reason.Lane || looks.delivered[row.ID] {
			continue
		}
		if row.Due.Equal(reason.Due) || (!row.Due.After(now) && !reason.Due.After(now)) {
			return row.IncidentID
		}
	}
	return reason.ID
}

// One unread nudge per lane covers all its ready rows. Rebuild from the
// journal rather than clearing a lane on ack: another producer may have
// committed between the snapshot and the decision. Future rows never count
// as delivered just because they appeared on an earlier board.
func (b *Broker) scheduleLooks(ctx context.Context, rows []fleet.Reason, drain bool) []fleet.Lane {
	looks := &b.looks
	now := b.now()
	var due time.Time
	var fresh, unread []fleet.Lane
	delivered := make(map[string]bool)
	for _, row := range rows {
		if row.Due.After(now) {
			due = soonest(due, row.Due)
			continue
		}
		read, sent := looks.delivered[row.ID]
		delivered[row.ID] = read || drain
		switch {
		case !sent && !slices.Contains(fresh, row.Lane):
			fresh = append(fresh, row.Lane)
		case sent && !read:
			unread = append(unread, row.Lane)
		}
	}
	looks.delivered = delivered
	b.armLook(ctx, due, rows)
	return slices.DeleteFunc(fresh, func(lane fleet.Lane) bool { return slices.Contains(unread, lane) })
}

func (b *Broker) armLook(ctx context.Context, due time.Time, rows []fleet.Reason) {
	looks := &b.looks
	if looks.arm != nil {
		if looks.arm.due.Equal(due) {
			looks.arm.rows = slices.Clone(rows)
			return
		}
		looks.arm.stop()
		looks.arm = nil
	}
	if !due.IsZero() {
		arm := &fleetLookArm{due: due, rows: slices.Clone(rows)}
		arm.stop = b.afterFunc(due.Sub(b.now()), func() { b.fireLook(context.WithoutCancel(ctx), arm) })
		looks.arm = arm
	}
}

func (b *Broker) fireLook(ctx context.Context, arm *fleetLookArm) {
	b.looks.mu.Lock()
	if b.looks.arm != arm {
		b.looks.mu.Unlock()
		return
	}
	b.looks.arm = nil
	state, err := b.readLooks(ctx)
	if err != nil {
		// Still nudge the driver for known committed work. It must read a
		// current board, never act on this timer's copy.
		state.Pending = arm.rows
	}
	lanes := b.scheduleLooks(ctx, state.Pending, false)
	b.looks.mu.Unlock()
	if err != nil {
		b.logger.ErrorContext(ctx, "refresh due fleet looks", "err", err)
	}
	b.notifyLooks(ctx, lanes)
}

func (b *Broker) notifyLooks(ctx context.Context, lanes []fleet.Lane) {
	if len(lanes) == 0 || b.rulings.Notify == nil {
		return
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.commands.Add(1)
	b.mu.Unlock()
	defer b.commands.Done()
	for _, lane := range lanes {
		b.rulings.Notify(context.WithoutCancel(ctx), lane)
	}
}
