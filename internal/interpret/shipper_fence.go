package interpret

import (
	"context"
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

type shipmentCheck int

const (
	authorizeShipment shipmentCheck = iota
	launchShipment
	observedShipment
)

// Every effect, including a recovered holder, needs the exclusive current
// selection. A peer's authorization is never inferred from the publisher's.
func (r *Runner) shippingOwners(ctx context.Context, id string, mode shipmentCheck) ([]store.ShippingEntry, error) {
	queue, err := r.store.ShippingQueue(ctx, id, r.now())
	if err != nil {
		return nil, fmt.Errorf("read publication owners: %w", err)
	}
	r.watchShipping(id, queue)
	i := slices.IndexFunc(queue, func(e store.ShippingEntry) bool { return e.ID == id })
	if i < 0 {
		return nil, proof.ErrStale
	}
	d := queue[i].Last
	participants := store.SelectedShipping
	if mode == observedShipment {
		participants = store.ObservedShipping
	}
	members, err := participants(queue, d)
	if err != nil {
		return nil, fmt.Errorf("publication ownership: %w", err)
	}
	if members[0].ID != id || len(members) > 1 && !compatibleShipping(members) {
		return nil, proof.ErrStale
	}
	// A priority instruction is consumed by publication. Its expiry
	// cannot withdraw an effect that has already landed.
	if mode != observedShipment && members[0].Published == 0 && shippingMandate(members, d.Members) != d.Mandate {
		return nil, errShippingDirection
	}
	return members, nil
}

func (r *Runner) shipmentPeers(
	ctx context.Context,
	epic store.ChangeRow,
	position int64,
	start string,
	mode shipmentCheck,
) error {
	owners, err := r.shippingOwners(ctx, epic.ID, mode)
	if err != nil {
		return err
	}
	if !sameReleaseSteps(owners[0].Steps, epic.ReleaseSteps) {
		return proof.ErrStale
	}
	for _, peer := range owners[1:] {
		if err = r.checkPeer(ctx, peer, position, start, mode != launchShipment); err != nil {
			return fmt.Errorf("contribution %s: %w", peer.ID, err)
		}
	}
	return nil
}

func (r *Runner) checkPeer(
	ctx context.Context,
	peer store.ShippingEntry,
	position int64,
	start string,
	drive bool,
) error {
	a, err := r.store.ReleaseAuthority(ctx, peer.ID, peer.Path, true)
	if err != nil {
		return fmt.Errorf("read release authority: %w", err)
	}
	if a.Epic.ProofStages == nil || !sameReleaseSteps(peer.Steps, a.Epic.ReleaseSteps) || !releaseActive(a.Epic) {
		return proof.ErrStale
	}
	// A failed gate or refused review may be recorded before the peer
	// parks its node. Let that stop settle so the queue can isolate it
	// instead of stopping the publisher on the same refusal.
	if position == 1 && peerReleaseAction(a).Kind == kinds.ActStop {
		return proof.ErrCheckRunning
	}
	if candidateErr := checkPeerCandidate(a, peer, position, start); candidateErr != nil {
		return candidateErr
	}
	if position == 1 && !kinds.ReleaseReviewsHeld(a.Run, a.Epic, a.Releases, start) {
		act := peerReleaseAction(a)
		if act.Kind == kinds.ActStep && act.Items[0] == store.ReleasePartReview {
			return proof.ErrCheckRunning
		}
		return fmt.Errorf("release review did not approve %s: %w", start, proof.ErrStale)
	}
	step, err := releaseStepAt(a.Epic, position)
	if err != nil {
		return err
	}
	_, err = r.proveReleaseFrom(ctx, a, a.Run, position, start, step.Params.Branch, a.Epic.ProofStages.Original, drive)
	return err
}

func checkPeerCandidate(a store.ReleaseAuthority, peer store.ShippingEntry, position int64, start string) error {
	sel, err := a.ReleaseSelection(peer.Path, a.Run.Attempt, a.Run.Round, a.Run.Mark)
	if err != nil {
		if position == 1 && peerPreparing(a, peer.Last, start) {
			return proof.ErrCheckRunning
		}
		return fmt.Errorf("release selection: %w", err)
	}
	_, result, ok := kinds.IntegratorPrepare(a.Run, sel)
	if !ok || result.Shipment != peer.Last.ID || result.Combined != start || sel.Candidate != start ||
		sel.Tip != peer.Tip || sel.Origin != peer.Last.Origin || sel.Target != peer.Last.Branch {
		return fmt.Errorf("group candidate changed: %w", proof.ErrStale)
	}
	return nil
}

// A peer may still be checking the combined merge or recording its result.
// A resume also clears Revision, but keeps its candidate in the journal.
func peerPreparing(a store.ReleaseAuthority, d store.Shipping, start string) bool {
	result, err := kinds.ParseReleaseResult(a.Run.Result)
	if err != nil || result.Shipment != d.ID || result.Combined != start {
		return false
	}
	act := peerReleaseAction(a)
	return act.Kind == kinds.ActRecord &&
		(act.Items[0] == store.ReleasePartIntegrator || act.Items[0] == store.ReleasePartCandidate)
}

// Without worker rows the kind names the next outstanding obligation,
// including a review that has started but has no recorded verdict yet.
func peerReleaseAction(a store.ReleaseAuthority) kinds.Action {
	return kinds.Release{}.Decide(kinds.Node{Run: a.Run}, kinds.Rows{Epic: a.Epic, Releases: a.Releases})
}

func (r *Runner) recordPublication(ctx context.Context, id string, run store.ReleaseRun) error {
	d, err := r.store.Shipping(ctx, id)
	if err != nil {
		return fmt.Errorf("read release group: %w", err)
	}
	if len(d.Members) > 1 {
		if d.Members[0] != id {
			return proof.ErrStale
		}
		if err = r.store.RecordShipmentStep(ctx, d, run); err != nil {
			return fmt.Errorf("attribute shared publication: %w", err)
		}
		r.Wake(d.Members)
		return nil
	}
	if err = r.store.RecordRelease(ctx, id, run); err != nil {
		return fmt.Errorf("record publication: %w", err)
	}
	return nil
}

var errShippingDirection = fmt.Errorf("release instructions changed: %w", proof.ErrStale)

func (r *Runner) currentPublisher(ctx context.Context, epic store.ChangeRow, position int64, mode shipmentCheck) error {
	owners, err := r.shippingOwners(ctx, epic.ID, mode)
	if err != nil {
		return err
	}
	return r.checkShippingDestination(ctx, epic, position, owners[0].Last)
}
