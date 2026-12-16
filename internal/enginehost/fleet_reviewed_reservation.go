package enginehost

import (
	"context"
	"fmt"
	"slices"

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
	live := check.work
	exchange := check.spec.exchange
	if exchange == nil || check.capture.row == nil || exchange.req.Pin.Validate() != nil {
		return ReviewedReservation{}, ErrReviewedAuthority
	}
	if !reviewedOwned(live) {
		return ReviewedReservation{}, ErrReviewedAuthority
	}
	capture := check.capture.row.ID
	if capture != reviewedCapture(p.Run, check) ||
		!slices.Equal(exchange.req.Manifest.GetArgv(), live.Source.Inputs.Actual.GetArgv()) {
		return ReviewedReservation{}, ErrReviewedSubstitution
	}
	manifest, err := reviewedManifest(live)
	if err != nil {
		return ReviewedReservation{}, err
	}
	observed, err := p.observe(ctx, check)
	if err != nil {
		return ReviewedReservation{}, err
	}
	observed.Identity.Work = live.WorkID
	observed.Identity.Generation = uint64(live.Generation)
	observed.Identity.Request = live.WardenRequest
	observed.Identity.Capture = capture
	observed.Identity.Manifest = manifest
	observed.Identity.Reviewed = exchange.req.Pin.Base
	if observed.Identity != sel.Identity || !sameLaunch(observed.Launch, sel.Launch) {
		return ReviewedReservation{}, ErrReviewedSubstitution
	}
	return ReviewedReservation{Selector: observed, Source: exchange.req.Pin.Base}, nil
}

// reserved finds the live work the selector names. Its generation must be the one the ledger currently holds, so a stale
// generation finds no work at all.
func (p ReviewedProducer) reserved(ctx context.Context, id ReviewedIdentity) (proof.RunWork, error) {
	works, err := p.Physical.Store.Recoverable(ctx, p.Run)
	if err != nil {
		return proof.RunWork{}, fmt.Errorf("recover reserved proof: %w", err)
	}
	for _, work := range works {
		if work.WorkID == id.Work && uint64(work.Generation) == id.Generation {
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
