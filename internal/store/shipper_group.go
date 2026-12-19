package store

import (
	"context"
	"database/sql"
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
		if e.Last.State == ShippingSelected && e.Last.ID != d.ID {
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
	e.Published = 0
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

// ReturnShipment withdraws only rows that still belong to this selection.
// The invalidation itself may have parked, held or replanned a member. It
// cannot require the old authority that would permit a publication.
func (s *Store) ReturnShipment(ctx context.Context, d Shipping, head, reason string, at time.Time) error {
	if d.ID == "" || d.State != ShippingSelected || len(d.Members) == 0 {
		return proof.ErrStale
	}
	return s.write(ctx, func(q *sqlcgen.Queries) error {
		for _, id := range d.Members {
			runs, err := readReleaseRuns(ctx, q, id)
			if err != nil {
				return err
			}
			last, err := LastShipping(runs)
			if err != nil {
				return err
			}
			if last.ID != d.ID || last.State != ShippingSelected {
				continue
			}
			if !slices.Equal(last.Members, d.Members) {
				return proof.ErrStale
			}
			if err = returnContribution(ctx, q, id, runs, last, head, reason, at); err != nil {
				return err
			}
		}
		return nil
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

func returnContribution(
	ctx context.Context,
	q *sqlcgen.Queries,
	id string,
	runs []ReleaseRun,
	d Shipping,
	head, reason string,
	at time.Time,
) error {
	nodes, err := readNodeRuns(ctx, q, id)
	if err != nil {
		return err
	}
	index := slices.IndexFunc(nodes, func(n NodeRun) bool {
		return n.Kind == releaseKind && (n.State == NodeRunning || n.State == NodeParked)
	})
	if index < 0 {
		return proof.ErrStale
	}
	n := nodes[index]
	since := LastReplan(runs)
	if releaseStepRun(runs, 1, true, since) {
		// A stopped solo publisher can give up its turn, never its receipts.
		// A published group must retain its membership for attribution.
		if len(d.Members) != 1 || n.State != NodeParked {
			return proof.ErrCheckRunning
		}
		steps, readErr := releaseStepsOf(ctx, q, id)
		if readErr != nil {
			return readErr
		}
		next := unfinishedReleaseStep(runs, len(steps))
		if next != 0 && !releaseStepRun(runs, next, false, n.Attempt-1) {
			if err = unpublished(ctx, q, n, runs, n.Attempt, next); err != nil {
				return err
			}
		}
		d.State = ShippingWaiting
		d.Reason = fmt.Sprintf(
			"Stopped after publication. Wait for resume and exclusive selection to continue at step %d.",
			next,
		)
		return recordShipping(ctx, q, id, n.Attempt, d, at)
	}
	for _, r := range slices.Backward(runs) {
		if r.Part != ReleasePartCandidate || !r.Passed || r.Attempt <= since {
			continue
		}
		if head != "" && r.Head != head {
			return proof.ErrStale
		}
		head = r.Head
		if err = unpublished(ctx, q, n, runs, r.Attempt, 1); err != nil {
			return err
		}
		break
	}
	if n.Result != "" || n.Revision != "" || head != "" {
		if err = withdrawCandidate(ctx, q, id, n, head, reason, at); err != nil {
			return err
		}
	}
	d.State, d.Reason = ShippingReturned, reason
	return recordShipping(ctx, q, id, n.Attempt, d, at)
}

func recordShipping(ctx context.Context, q *sqlcgen.Queries, id string, attempt int64, d Shipping, at time.Time) error {
	data, err := json.Marshal(d)
	if err != nil {
		return fmt.Errorf("encode shipment: %w", err)
	}
	return appendRelease(
		ctx,
		q,
		id,
		ReleaseRun{
			Part:     ReleasePartShipping,
			Step:     d.ID,
			End:      d.State,
			Reason:   d.Reason,
			Evidence: string(data),
			Attempt:  attempt,
			At:       at,
		},
	)
}

// A command can have published even if no release receipt exists yet.
// Follow the same retry IDs as the launch fence. Only a definite refusal
// before launch makes it safe for another Change to withdraw this work.
func unpublished(ctx context.Context, q *sqlcgen.Queries, n NodeRun, runs []ReleaseRun, from, position int64) error {
	for ; n.Attempt >= from; n.Attempt-- {
		id := ReleaseStepWorkID(n, runs, position)
		if _, err := q.GetStep(ctx, id); err == nil {
			return proof.ErrCheckRunning
		} else if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("read publication step: %w", err)
		}
		c, err := q.GetEpicNodeCheck(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read publication check: %w", err)
		}
		if c.State != NodeEnded || c.NotRun == "" || c.NotRun == LostAtRestart {
			return proof.ErrCheckRunning
		}
	}
	return nil
}

func withdrawCandidate(
	ctx context.Context,
	q *sqlcgen.Queries,
	id string,
	n NodeRun,
	head, reason string,
	at time.Time,
) error {
	if n.State == NodeRunning {
		cleared, err := q.ClearEpicNodeRevision(
			ctx,
			sqlcgen.ClearEpicNodeRevisionParams{Epic: id, Path: n.Path, Attempt: n.Attempt},
		)
		if err != nil {
			return fmt.Errorf("withdraw release: %w", err)
		}
		if cleared != 1 {
			return proof.ErrStale
		}
	}
	return appendRelease(
		ctx,
		q,
		id,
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
