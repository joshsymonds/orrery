package interpret

import (
	"context"
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// Every effect, including a recovered holder, needs the exclusive current
// selection. A peer's authorization is never inferred from the publisher's.
func (r *Runner) shippingOwners(ctx context.Context, id string) ([]store.ShippingEntry, error) {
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
	members, err := store.SelectedShipping(queue, d)
	if err != nil {
		return nil, fmt.Errorf("publication ownership: %w", err)
	}
	if members[0].ID != id || len(members) > 1 && !compatibleShipping(members) {
		return nil, proof.ErrStale
	}
	if shippingMandate(members, d.Members) != d.Mandate {
		return nil, errShippingDirection
	}
	return members, nil
}

func (r *Runner) shipmentPeers(
	ctx context.Context,
	epic store.ChangeRow,
	position int64,
	start string,
	drive bool,
) error {
	owners, err := r.shippingOwners(ctx, epic.ID)
	if err != nil {
		return err
	}
	if !sameReleaseSteps(owners[0].Steps, epic.ReleaseSteps) {
		return proof.ErrStale
	}
	for _, peer := range owners[1:] {
		if err = r.checkPeer(ctx, peer, position, start, drive); err != nil {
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
	if a.Run.Revision == "" || position == 1 && !kinds.ReleaseReviewsHeld(a.Run, a.Epic, a.Releases, start) {
		return proof.ErrCheckRunning
	}
	sel, err := a.ReleaseSelection(peer.Path, a.Run.Attempt, a.Run.Round, a.Run.Mark)
	if err != nil || sel.Candidate != start || sel.Origin != peer.Last.Origin || sel.Target != peer.Last.Branch {
		return proof.ErrStale
	}
	step, err := releaseStepAt(a.Epic, position)
	if err != nil {
		return err
	}
	_, err = r.proveReleaseFrom(ctx, a, a.Run, position, start, step.Params.Branch, a.Epic.ProofStages.Original, drive)
	return err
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

func (r *Runner) currentPublisher(ctx context.Context, epic store.ChangeRow, position int64) error {
	owners, err := r.shippingOwners(ctx, epic.ID)
	if err != nil {
		return err
	}
	return r.checkShippingDestination(ctx, epic, position, owners[0].Last)
}
