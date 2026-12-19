package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// SelectedShipping reconstructs only the chosen contributors in publication
// order. New arrivals have no vote in an existing release. Never transfer a
// claim to a different checkout, agreement or integrated tip.
func SelectedShipping(queue []ShippingEntry, d Shipping) ([]ShippingEntry, error) {
	return shippingParticipants(queue, d, false)
}

// ObservedShipping verifies the participants for a push found on the
// destination. It cannot authorize a new launch. A departed peer may
// have left before the receipt was recorded.
func ObservedShipping(queue []ShippingEntry, d Shipping) ([]ShippingEntry, error) {
	return shippingParticipants(queue, d, true)
}

func shippingParticipants(queue []ShippingEntry, d Shipping, observed bool) ([]ShippingEntry, error) {
	if d.ID == "" || d.State != ShippingSelected || len(d.Members) == 0 {
		return nil, proof.ErrStale
	}
	var members []ShippingEntry
	for _, id := range d.Members {
		i := slices.IndexFunc(queue, func(e ShippingEntry) bool { return e.ID == id })
		// Only an observed effect on the original publisher commits the
		// group. A close removes the peer from the queue and a replan
		// clears its selection. Holds retain it and still fence launches.
		// Keep d intact so receipt attribution accounts for every peer.
		if len(members) > 0 && (observed || members[0].Published > 0) && (i < 0 || queue[i].Last.ID != d.ID) {
			continue
		}
		if i < 0 {
			return nil, proof.ErrStale
		}
		e := queue[i]
		if !e.selectedBy(d) {
			return nil, fmt.Errorf("shipping contribution %s changed or held: %w", id, proof.ErrStale)
		}
		members = append(members, e)
	}
	// A waiter may share different resources with two independent
	// groups. Only a conflict with a selected member can displace it.
	if slices.ContainsFunc(queue, func(e ShippingEntry) bool {
		return e.Last.State == ShippingSelected && e.Last.ID != d.ID && slices.ContainsFunc(members, e.Conflicts)
	}) {
		return nil, proof.ErrStale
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
		published, err := request.returnMember(ctx, db, d, d.Members[0], 0)
		if err != nil {
			return err
		}
		for _, id := range d.Members[1:] {
			if _, peerErr := request.returnMember(ctx, db, d, id, published); peerErr != nil {
				return peerErr
			}
		}
		return nil
	})
}

// Only a departed publisher can leave receipts for surviving members to
// reconcile. No member may give up a newer selection on an old return.
func (request shipmentReturn) returnMember(
	ctx context.Context, db sqlcgen.DBTX, d Shipping, id string, published int64,
) (int64, error) {
	q := sqlcgen.New(db)
	runs, err := readReleaseRuns(ctx, q, id)
	if err != nil {
		return 0, err
	}
	last, err := LastShipping(runs)
	if err != nil {
		return 0, err
	}
	owns := last.ID == d.ID && last.State == ShippingSelected
	publisher := len(d.Members) > 1 && id == d.Members[0]
	if !owns && !publisher {
		return 0, nil
	}
	if owns && !slices.Equal(last.Members, d.Members) {
		return 0, proof.ErrStale
	}
	n, live, err := shipmentNode(ctx, q, id)
	if err != nil {
		return 0, err
	}
	if owns && live {
		return 0, request.returnContribution(ctx, db, id, n, runs, last, published)
	}
	if publisher {
		return departedPublication(ctx, q, n, runs, d.ID)
	}
	return 0, nil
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

// A close ends the node and a replan hides the decision. Neither settles
// an in-flight effect. Read only this group's attempts, through the attempt
// that replanned it, without touching the publisher's later authority.
func departedPublication(
	ctx context.Context,
	q *sqlcgen.Queries,
	n NodeRun,
	runs []ReleaseRun,
	id string,
) (int64, error) {
	i := slices.IndexFunc(runs, func(r ReleaseRun) bool {
		return r.Part == ReleasePartShipping && r.Step == id && r.End == ShippingSelected
	})
	if i < 0 || n.ID == "" {
		return 0, nil
	}
	from := runs[i].Attempt
	var published int64
	for _, r := range runs {
		if r.Attempt < from || r.Attempt > n.Attempt {
			continue
		}
		if r.Part == ReleasePartReplan {
			n.Attempt = r.Attempt
		}
		if r.Part == ReleasePartStep && r.Passed {
			published = max(published, r.Position)
		}
	}
	// Resuming can advance the node before the last command settles.
	if published == 0 {
		return 0, (shipmentReturn{}).unpublished(ctx, q, n, runs, from, 1)
	}
	for ; n.Attempt >= from; n.Attempt-- {
		if err := checkPendingEffect(ctx, q, n, runs, published+1); err != nil {
			return 0, err
		}
	}
	return published, nil
}

func (request shipmentReturn) returnContribution(
	ctx context.Context,
	db sqlcgen.DBTX,
	id string,
	n NodeRun,
	runs []ReleaseRun,
	d Shipping,
	published int64,
) error {
	q := sqlcgen.New(db)
	since := LastReplan(runs)
	if published > 0 || slices.ContainsFunc(
		runs,
		func(r ReleaseRun) bool { return r.Part == ReleasePartStep && r.Passed && r.Attempt > since },
	) {
		return suspendPublication(ctx, db, id, n, runs, d, published, request.at)
	}
	if candidate, found := shipmentCandidate(runs, since); found {
		// A failed destination check may already have cleared this
		// generation. Retire that binding without a second withdrawal.
		if alreadyWithdrawn(n, runs, candidate) {
			return recordShipping(ctx, q, id, n.Attempt, retiredSelection(d, request.reason), request.at)
		}
		if request.head != "" && candidate.Head != request.head {
			return proof.ErrStale
		}
		request.head = candidate.Head
		if checkErr := request.unpublished(ctx, q, n, runs, candidate.Attempt, 1); checkErr != nil {
			return checkErr
		}
	}
	if clearErr := withdrawCandidate(ctx, q, id, n, request.head, request.reason, request.at); clearErr != nil {
		return clearErr
	}
	d.State, d.Reason = ShippingReturned, request.reason
	return recordShipping(ctx, q, id, n.Attempt, d, request.at)
}

func shipmentCandidate(runs []ReleaseRun, since int64) (ReleaseRun, bool) {
	for _, r := range slices.Backward(runs) {
		if r.Part == ReleasePartCandidate && r.Passed && r.Attempt > since {
			return r, true
		}
	}
	return ReleaseRun{}, false
}

func retiredSelection(d Shipping, reason string) Shipping {
	if len(d.Members) == 1 && d.Origin == "" {
		return Shipping{ID: d.ID, Target: d.Target, Destination: d.Destination, State: ShippingReady, Reason: reason}
	}
	d.State, d.Reason = ShippingReturned, reason
	return d
}

func alreadyWithdrawn(n NodeRun, runs []ReleaseRun, candidate ReleaseRun) bool {
	if n.Result != "" || n.Revision != "" || candidate.Attempt != n.Attempt {
		return false
	}
	generation, _, ok := strings.Cut(candidate.Evidence, " ")
	current := ReleaseGeneration(runs, candidate.Attempt)
	head, replaced := ReplacedCandidate(runs, candidate.Attempt, current)
	return ok && replaced && head == candidate.Head && generation == strconv.FormatInt(current-1, 10)
}

// The publisher is visited first. While it owns a published group, even
// a park must preserve the selection for attribution. Once it leaves,
// each survivor needs a fresh solo decision for the same candidate.
func suspendPublication(
	ctx context.Context,
	db sqlcgen.DBTX,
	id string,
	n NodeRun,
	runs []ReleaseRun,
	d Shipping,
	published int64,
	at time.Time,
) error {
	group := len(d.Members) > 1
	if group && id == d.Members[0] {
		return proof.ErrCheckRunning
	}
	queue, err := shippingQueue(ctx, db, id, at)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(queue, func(e ShippingEntry) bool { return e.ID == id })
	if i < 0 || !group && n.State != NodeParked && (!queue[i].Ready() || queue[i].selectedBy(d)) {
		return proof.ErrCheckRunning
	}
	q := sqlcgen.New(db)
	next := unfinishedReleaseStep(runs, len(queue[i].Steps))
	if checkErr := checkPendingEffect(ctx, q, n, runs, next); checkErr != nil {
		return checkErr
	}
	if group && queue[i].Ready() && !canContinuePublication(queue[i], n, runs, next, published) {
		return stopShipmentSurvivor(ctx, q, id, n, d, next, at)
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

// Never repeat an effect the publisher recorded but this Change missed,
// or prepare a replacement candidate under the original push receipt.
func canContinuePublication(e ShippingEntry, n NodeRun, runs []ReleaseRun, next, published int64) bool {
	if next == 0 {
		return true
	}
	sel, err := releaseProgress(runs, n.Attempt, n.Revision)
	return err == nil && sel.Tip == e.Tip && sel.Next == next && next == published+1
}

func checkPendingEffect(ctx context.Context, q *sqlcgen.Queries, n NodeRun, runs []ReleaseRun, next int64) error {
	if next == 0 || slices.ContainsFunc(runs, func(r ReleaseRun) bool {
		return r.Part == ReleasePartStep && r.Attempt == n.Attempt && r.Position == next && !r.Passed
	}) {
		return nil
	}
	return (shipmentReturn{}).unpublished(ctx, q, n, runs, n.Attempt, next)
}

func stopShipmentSurvivor(
	ctx context.Context, q *sqlcgen.Queries, id string, n NodeRun, d Shipping, next int64, at time.Time,
) error {
	d.State = ShippingReturned
	d.Reason = fmt.Sprintf(
		"Publisher %s left the group. Reconcile step %d before continuing. The shared effect or candidate could not be verified for this Change.",
		d.Members[0],
		next,
	)
	parked, err := parkRunningRun(ctx, q, id, n.Path, n.Attempt, releaseStopOutcome, d.Reason)
	if err != nil || !parked {
		return err
	}
	if stopErr := stopEpicRelease(ctx, q, id, ParkClassReleaseStep, d.Reason, at); stopErr != nil {
		return stopErr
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

func shipmentNode(ctx context.Context, q *sqlcgen.Queries, id string) (NodeRun, bool, error) {
	nodes, err := readNodeRuns(ctx, q, id)
	if err != nil {
		return NodeRun{}, false, err
	}
	var ended NodeRun
	for _, n := range nodes {
		if n.Kind != releaseKind {
			continue
		}
		switch n.State {
		case NodeRunning:
			return n, true, nil
		case NodeParked:
			// Closing an already parked release leaves the node parked.
			head, readErr := epicHead(ctx, q, id)
			return n, !IsClosedPhase(head.Phase), readErr
		default:
			ended = n
		}
	}
	return ended, false, nil
}

// An upgrade may find a release past prepare without any selection.
// It can continue alone. Combining it would replace its admitted head.
func (e ShippingEntry) canSelect(d Shipping) bool {
	return e.Ready() && e.Repository == d.Target && e.Last.Destination == d.Destination &&
		(len(d.Members) == 1 || e.CanGroup())
}

// CanGroup reports whether a new composition can still choose this contribution's candidate.
func (e ShippingEntry) CanGroup() bool {
	return e.Ready() && !e.Prepared && e.Published == 0
}
