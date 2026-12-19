package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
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

// RecordShipmentStep records the publisher's result and attributes a successful
// effect to each matching contribution. A peer can be on a different attempt
// or already held. A changed contribution cannot erase another's receipt.
func (s *Store) RecordShipmentStep(ctx context.Context, d Shipping, run ReleaseRun) error {
	if d.ID == "" || d.State != ShippingSelected || len(d.Members) < 2 ||
		run.Part != ReleasePartStep || run.Position < 1 || run.Start == "" || run.Head != run.Start {
		return proof.ErrStale
	}
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		rows, err := shippingRowsOf(ctx, db, run.At)
		if err != nil {
			return err
		}
		entries := make(map[string]ShippingEntry, len(rows))
		for _, e := range rows {
			entries[e.ID] = e
		}
		return recordShipmentStep(ctx, sqlcgen.New(db), entries, d, run)
	})
}

func recordShipmentStep(
	ctx context.Context,
	q *sqlcgen.Queries,
	entries map[string]ShippingEntry,
	d Shipping,
	run ReleaseRun,
) error {
	publisher := entries[d.Members[0]]
	if int64(len(publisher.Steps)) < run.Position {
		return proof.ErrStale
	}
	step := publisher.Steps[run.Position-1]
	if step.Kind == "" || step.Step != run.Step {
		return proof.ErrStale
	}
	for _, id := range d.Members {
		attempt, err := shipmentRecipient(ctx, q, entries[id], d, step, run)
		switch {
		case id != publisher.ID && errors.Is(err, proof.ErrStale):
			why := fmt.Sprintf("Shared release step %d at %s could not be attributed to %s. %v",
				run.Position, run.Start, id, err)
			err = insertTellTo(ctx, q, publisher.ID, why, TellSteerer, run.At)
		case err != nil:
			return fmt.Errorf("shipment recipient %s: %w", id, err)
		case id == publisher.ID && run.Attempt != attempt:
			return proof.ErrStale
		case id != publisher.ID && !run.Passed:
			why := fmt.Sprintf("Waiting for %s to recover shared release step %d at %s after its failed attempt.",
				publisher.ID, run.Position, run.Start)
			err = insertTellTo(ctx, q, id, why, TellSteerer, run.At)
		default:
			rec := run
			rec.Attempt = attempt
			err = recordRelease(ctx, q, id, rec)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func shipmentRecipient(
	ctx context.Context,
	q *sqlcgen.Queries,
	e ShippingEntry,
	d Shipping,
	step EpicReleaseStep,
	run ReleaseRun,
) (int64, error) {
	if e.Phase != PhaseReleasing && e.Phase != PhaseStopped || int64(len(e.Steps)) < run.Position ||
		!reflect.DeepEqual(e.Steps[run.Position-1], step) {
		return 0, fmt.Errorf("release or effect changed: %w", proof.ErrStale)
	}
	findNode := runningReleaseRun
	if e.Phase == PhaseStopped {
		findNode = parkedReleaseRun
	}
	node, err := findNode(ctx, q, e.ID)
	if _, refused := errors.AsType[RefusalError](err); refused {
		return 0, fmt.Errorf("release node changed: %w", proof.ErrStale)
	}
	if err != nil {
		return 0, err
	}
	// The original binding includes readiness. Compare the identity at
	// selection with today's tip, agreement and node, ignoring a later hold.
	e.Phase, e.Blocked, e.Path = PhaseReleasing, false, node.Path
	if !e.selectedBy(d) || e.Last.Origin != d.Origin || e.Last.Branch != d.Branch {
		return 0, fmt.Errorf("shipping decision changed: %w", proof.ErrStale)
	}
	runs, err := readReleaseRuns(ctx, q, e.ID)
	if err != nil {
		return 0, err
	}
	if !matchesShipmentProgress(runs, node, e, run) {
		return 0, fmt.Errorf("candidate or step progress changed: %w", proof.ErrStale)
	}
	return node.Attempt, nil
}

func matchesShipmentProgress(runs []ReleaseRun, node NodeRun, e ShippingEntry, run ReleaseRun) bool {
	sel, err := releaseProgress(runs, node.Attempt, node.Revision)
	if err != nil || sel.Tip != e.Tip || sel.Head != run.Start || sel.Next != run.Position ||
		sel.Origin != e.Last.Origin || sel.Target != e.Last.Branch {
		return false
	}
	var prepared struct {
		Shipment string `json:"shipment"`
		Combined string `json:"combined"`
	}
	if json.Unmarshal([]byte(sel.Prepare), &prepared) != nil || prepared.Shipment != e.Last.ID ||
		prepared.Combined != run.Start {
		return false
	}
	// recordRelease ignores a duplicate key, but would still set the tag.
	return !slices.ContainsFunc(runs, func(r ReleaseRun) bool {
		return r.Part == ReleasePartStep && r.Position == run.Position && r.Attempt == node.Attempt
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
