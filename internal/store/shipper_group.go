package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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
	e.Prepared, e.Published = false, 0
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
	return s.returnShipment(ctx, d, shipmentReturn{head: head, reason: reason, at: at})
}

// ReturnDisplacedPush is for the publisher after it verified that the
// observed destination does not contain the candidate. Bind that read to
// the failed check or the first retry following a lost response.
func (s *Store) ReturnDisplacedPush(ctx context.Context, d Shipping, head, work, reason string, at time.Time) error {
	if head == "" || work == "" {
		return proof.ErrStale
	}
	return s.returnShipment(ctx, d, shipmentReturn{head: head, work: work, reason: reason, at: at})
}

type shipmentReturn struct {
	head, work, reason string
	at                 time.Time
}

func (s *Store) returnShipment(ctx context.Context, d Shipping, request shipmentReturn) error {
	if d.ID == "" || d.State != ShippingSelected || len(d.Members) == 0 {
		return proof.ErrStale
	}
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		q := sqlcgen.New(db)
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
			if returnErr := request.returnContribution(ctx, db, id, runs, last); returnErr != nil {
				return returnErr
			}
		}
		return nil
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

func (request shipmentReturn) returnContribution(
	ctx context.Context,
	db sqlcgen.DBTX,
	id string,
	runs []ReleaseRun,
	d Shipping,
) error {
	q := sqlcgen.New(db)
	n, err := shipmentNode(ctx, q, id)
	if err != nil {
		return err
	}
	since := LastReplan(runs)
	if slices.ContainsFunc(
		runs,
		func(r ReleaseRun) bool { return r.Part == ReleasePartStep && r.Passed && r.Attempt > since },
	) {
		return suspendPublication(ctx, db, id, n, runs, d, request.at)
	}
	for _, r := range slices.Backward(runs) {
		if r.Part != ReleasePartCandidate || !r.Passed || r.Attempt <= since {
			continue
		}
		if request.head != "" && r.Head != request.head {
			return proof.ErrStale
		}
		request.head = r.Head
		if checkErr := request.unpublished(ctx, q, n, runs, r.Attempt, 1); checkErr != nil {
			return checkErr
		}
		break
	}
	if clearErr := withdrawCandidate(ctx, q, id, n, request.head, request.reason, request.at); clearErr != nil {
		return clearErr
	}
	d.State, d.Reason = ShippingReturned, request.reason
	return recordShipping(ctx, q, id, n.Attempt, d, request.at)
}

// A stopped or invalidated solo publisher can yield its turn without
// giving up its receipts. A published group retains the selection for
// attribution. Only the same candidate can continue after re-selection.
func suspendPublication(
	ctx context.Context, db sqlcgen.DBTX, id string, n NodeRun, runs []ReleaseRun, d Shipping, at time.Time,
) error {
	if len(d.Members) != 1 {
		return proof.ErrCheckRunning
	}
	queue, err := shippingQueue(ctx, db, id, at)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(queue, func(e ShippingEntry) bool { return e.ID == id })
	if i < 0 || n.State != NodeParked && (!queue[i].Ready() || queue[i].selectedBy(d)) {
		return proof.ErrCheckRunning
	}
	q := sqlcgen.New(db)
	next := unfinishedReleaseStep(runs, len(queue[i].Steps))
	if next != 0 && !releaseStepRun(runs, next, false, n.Attempt-1) {
		if checkErr := (shipmentReturn{}).unpublished(ctx, q, n, runs, n.Attempt, next); checkErr != nil {
			return checkErr
		}
	}
	d.State = ShippingWaiting
	d.Reason = "Publication steps complete. Awaiting resumption of verification."
	if next != 0 {
		d.Reason = fmt.Sprintf(
			"Awaiting exclusive selection to continue the published candidate at step %d.",
			next,
		)
	}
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

// A command can have published before its receipt reaches the release
// journal. A definite pre-launch refusal is safe. A lost or failed push
// requires the publisher's fresh negative observation for that work.
func (request shipmentReturn) unpublished(
	ctx context.Context,
	q *sqlcgen.Queries,
	n NodeRun,
	runs []ReleaseRun,
	from, position int64,
) error {
	for ; n.Attempt >= from; n.Attempt-- {
		id := ReleaseStepWorkID(n, runs, position)
		if _, err := q.GetStep(ctx, id); err == nil {
			return proof.ErrCheckRunning
		} else if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("read publication step: %w", err)
		}
		if err := request.checkPublication(ctx, q, n, runs, position); err != nil {
			return err
		}
	}
	return nil
}

func (request shipmentReturn) checkPublication(
	ctx context.Context,
	q *sqlcgen.Queries,
	n NodeRun,
	runs []ReleaseRun,
	position int64,
) error {
	for k := 0; ; k++ {
		id := ReleaseStepRunID(n, runs, position, k)
		c, err := q.GetEpicNodeCheck(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			if k != 0 && request.work != id {
				return proof.ErrCheckRunning
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("read publication check: %w", err)
		}
		switch {
		case c.State != NodeEnded:
			return proof.ErrCheckRunning
		case c.NotRun == LostAtRestart:
			if request.work == "" || request.head != c.Revision {
				return proof.ErrCheckRunning
			}
		case c.NotRun != "":
			return nil
		case id == request.work && c.Revision == request.head && (c.Exit != 0 || c.TimedOut != 0):
			return nil
		default:
			return proof.ErrCheckRunning
		}
	}
}

func withdrawCandidate(
	ctx context.Context,
	q *sqlcgen.Queries,
	id string,
	n NodeRun,
	head, reason string,
	at time.Time,
) error {
	if n.Result == "" && n.Revision == "" && head == "" {
		// Composition failed before the first gate or candidate existed.
		return nil
	}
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

func shipmentNode(ctx context.Context, q *sqlcgen.Queries, id string) (NodeRun, error) {
	nodes, err := readNodeRuns(ctx, q, id)
	if err != nil {
		return NodeRun{}, err
	}
	index := slices.IndexFunc(nodes, func(n NodeRun) bool {
		return n.Kind == releaseKind && (n.State == NodeRunning || n.State == NodeParked)
	})
	if index < 0 {
		return NodeRun{}, proof.ErrStale
	}
	return nodes[index], nil
}

// An upgrade may find a release past prepare without any selection.
// It can continue alone. Combining it would replace its admitted head.
func (e ShippingEntry) canSelect(d Shipping) bool {
	return e.Ready() && e.Repository == d.Target && e.Last.Destination == d.Destination &&
		(len(d.Members) == 1 || !e.Prepared && e.Published == 0)
}
