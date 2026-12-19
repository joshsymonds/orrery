package store

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// SelectedShipping reconstructs only the chosen contributors in publication
// order. New arrivals have no vote in an existing release. Never transfer a
// claim to a different checkout, agreement or integrated tip.
func SelectedShipping(queue []ShippingEntry, d Shipping) ([]ShippingEntry, error) {
	if d.ID == "" || d.State != ShippingSelected || len(d.Members) == 0 {
		return nil, proof.ErrStale
	}
	var members []ShippingEntry
	for _, e := range queue {
		if e.Phase == PhaseReleasing && e.Last.State == ShippingSelected && e.Last.ID != d.ID {
			return nil, proof.ErrStale
		}
	}
	for _, id := range d.Members {
		i := slices.IndexFunc(queue, func(e ShippingEntry) bool { return e.ID == id })
		if i < 0 {
			return nil, proof.ErrStale
		}
		e := queue[i]
		if !e.selectedBy(d) {
			return nil, fmt.Errorf("shipping contribution %s changed or held: %w", id, proof.ErrStale)
		}
		members = append(members, e)
	}
	return members, nil
}

func (e ShippingEntry) binding() string {
	// A retried release can reuse the exact same candidate. Its node attempt
	// and progress are checked separately at every effect.
	e.Attempt, e.Mark, e.Since = 0, 0, 0
	e.Steps = nil
	e.Decisions = 0
	// Guidance can be withdrawn separately from checkout and agreement ownership.
	e.Direction = ShippingDirection{}
	e.DirectionAt, e.DirectionBy = 0, ""
	return ShippingInput([]ShippingEntry{e})
}

// PrepareShipment commits the one actual merge to all participating nodes
// together. A crash before commit leaves no partially prepared group.
func (s *Store) PrepareShipment(ctx context.Context, d Shipping, results map[string]string, at time.Time) error {
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		queue, err := shippingQueue(ctx, db, d.Members[0], at)
		if err != nil {
			return err
		}
		members, err := SelectedShipping(queue, d)
		if err != nil {
			return err
		}
		q := sqlcgen.New(db)
		for _, e := range members {
			n, readErr := runningReleaseRun(ctx, q, e.ID)
			if readErr != nil {
				return readErr
			}
			if n.Path != e.Path || n.Attempt != e.Attempt || n.Result != "" || n.Revision != "" || results[e.ID] == "" {
				return proof.ErrStale
			}
			if err = q.RecordEpicNodeResult(ctx, sqlcgen.RecordEpicNodeResultParams{
				Epic: e.ID, Path: e.Path, Attempt: e.Attempt, Result: results[e.ID],
			}); err != nil {
				return fmt.Errorf("prepare group member %s: %w", e.ID, err)
			}
		}
		return nil
	})
}

// ReturnShipment reopens the decision after a failed composition. No
// publication is permitted before all the member preparations exist.
func (s *Store) ReturnShipment(ctx context.Context, d Shipping, head, reason string, at time.Time) error {
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		queue, err := shippingQueue(ctx, db, d.Members[0], at)
		if err != nil {
			return err
		}
		members, err := SelectedShipping(queue, d)
		if err != nil {
			return err
		}
		q := sqlcgen.New(db)
		for _, e := range members {
			n, readErr := runningReleaseRun(ctx, q, e.ID)
			if readErr != nil {
				return readErr
			}
			if head == "" {
				if n.Result != "" || n.Revision != "" {
					return proof.ErrStale
				}
				continue
			}
			if clearErr := withdrawCandidate(ctx, q, e, n, head, reason, at); clearErr != nil {
				return clearErr
			}
		}
		d.State, d.Reason = ShippingReturned, reason
		return writeShipping(ctx, q, members, d, at)
	})
}

// RecordShipmentStep attributes a single observed effect to each receiver
// in the same transaction. Each keeps its own attempt, selection, proof and
// ending. A hold after launch must not erase an effect already observed.
func (s *Store) RecordShipmentStep(ctx context.Context, d Shipping, run ReleaseRun) error {
	return s.write(ctx, func(q *sqlcgen.Queries) error {
		for _, id := range d.Members {
			n, err := runningReleaseRun(ctx, q, id)
			if err != nil {
				return err
			}
			runs, err := readReleaseRuns(ctx, q, id)
			if err != nil {
				return err
			}
			current, err := LastShipping(runs)
			if err != nil {
				return err
			}
			sel, err := ReleaseProofSelection(runs, n.Attempt, n.Revision)
			if err != nil || sel.Head != run.Start || sel.Next != run.Position || current.ID != d.ID ||
				current.State != ShippingSelected || !slices.Equal(d.Members, current.Members) {
				return proof.ErrStale
			}
			rec := run
			rec.Attempt = n.Attempt
			if recordErr := recordRelease(ctx, q, id, rec); recordErr != nil {
				return recordErr
			}
		}
		return nil
	})
}

// A preparation can be withdrawn only before any successful publication.
// Clear all selections and advance every generation in one write, so a late
// review or grant for the old group cannot be used by the new one.
func withdrawCandidate(
	ctx context.Context,
	q *sqlcgen.Queries,
	e ShippingEntry,
	n NodeRun,
	head, reason string,
	at time.Time,
) error {
	runs, err := readReleaseRuns(ctx, q, e.ID)
	if err != nil {
		return err
	}
	sel, err := ReleaseProofSelection(runs, n.Attempt, n.Revision)
	if err != nil || sel.Next != 1 || sel.Head != head {
		return proof.ErrStale
	}
	cleared, err := q.ClearEpicNodeRevision(
		ctx,
		sqlcgen.ClearEpicNodeRevisionParams{Epic: e.ID, Path: n.Path, Attempt: n.Attempt},
	)
	if err != nil {
		return fmt.Errorf("withdraw release: %w", err)
	}
	if cleared != 1 {
		return proof.ErrStale
	}
	return appendRelease(
		ctx,
		q,
		e.ID,
		ReleaseRun{Part: ReleasePartVerify, Attempt: n.Attempt, Head: head, Reason: reason, At: at},
	)
}

func (e ShippingEntry) selectedBy(d Shipping) bool {
	return e.Ready() && e.Repository == d.Target && e.Last.ID == d.ID && e.Last.State == ShippingSelected &&
		slices.Equal(
			e.Last.Members,
			d.Members,
		) && d.Destination == e.Last.Destination && d.Bindings[e.ID] == e.binding()
}
