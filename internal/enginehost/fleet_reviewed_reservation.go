package enginehost

import (
	"context"
	"fmt"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/proof"
)

// ReviewedProducer is the reservation-side producer of ReviewedPorts.Reopen for a managed projectExchange proof. It reopens
// the reservation the proof ledger holds for the selector's work under the independently provided RunAuthority, and it
// returns the occurrence it rebuilt, never the selector it was given. It prepares no files and starts nothing.
type ReviewedProducer struct {
	Physical *ProofPhysical
	Run      proof.RunAuthority
	Origins  FleetOrigins
}

// Reopen is ReviewedPorts.Reopen for the producer. Each identity field must match the reserved work, its live owner, its
// capture, its manifest, the reviewed pin base, and the approved argv. Any difference is ErrReviewedSubstitution.
func (p ReviewedProducer) Reopen(ctx context.Context, sel ReviewedSelector) (ReviewedReservation, error) {
	if p.Physical == nil || p.Physical.Store == nil || p.Physical.Captures == nil || p.Origins == nil ||
		p.Run.Isolation == "" {
		return ReviewedReservation{}, ErrReviewedAuthority
	}
	work, err := p.reserved(ctx, sel.Identity)
	if err != nil {
		return ReviewedReservation{}, err
	}
	check, err := p.Physical.resolve(ctx, p.Run, work)
	if err != nil {
		return ReviewedReservation{}, fmt.Errorf("resolve reserved proof: %w", err)
	}
	observed, err := p.selection(ctx, check)
	if err != nil {
		return ReviewedReservation{}, err
	}
	if observed.Identity != sel.Identity || !sameLaunch(observed.Launch, sel.Launch) {
		return ReviewedReservation{}, ErrReviewedSubstitution
	}
	outputs, err := p.outputs(ctx, check)
	if err != nil {
		return ReviewedReservation{}, err
	}
	if check.spec.exchange == nil {
		return ReviewedReservation{}, ErrReviewedAuthority
	}
	live, _, err := p.occurrence(ctx, check)
	if err != nil {
		return ReviewedReservation{}, err
	}
	return ReviewedReservation{
		Selector:   observed,
		Source:     observed.Identity.Reviewed,
		Outputs:    outputs,
		exchange:   *check.spec.exchange,
		occurrence: &live,
	}, nil
}

// reserved finds the live work the selector names. Its generation must be the one the ledger currently holds, so a stale
// generation finds no work at all.
func (p ReviewedProducer) reserved(ctx context.Context, id ReviewedIdentity) (proof.RunWork, error) {
	works, err := p.Physical.Store.Recoverable(ctx, p.Run)
	if err != nil {
		return proof.RunWork{}, fmt.Errorf("recover reserved proof: %w", err)
	}
	for _, work := range works {
		if reviewedWorkNamed(work, id) {
			return work, nil
		}
	}
	return proof.RunWork{}, ErrReviewedSubstitution
}

// reviewedOwned reports whether the work's receiver is among its live owners, the attached receivers the ledger lists.
func reviewedOwned(work proof.RunWork) bool {
	for _, owner := range work.Owners {
		if proto.Equal(owner.Receiver, work.Source.Inputs.Receiver) {
			return true
		}
	}
	return false
}
