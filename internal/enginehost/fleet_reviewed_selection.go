package enginehost

import (
	"context"
	"slices"
)

// selection is the reviewed selector of a resolved managed projectExchange check. Every proof-only fact comes from the check
// and its live work: the ledger's work and generation, its WardenRequest, the proof capture, the manifest digest, and the
// checked pin's base as the reviewed source. Every observed fact comes from the trusted origin and the live workspace, through
// observe. The derivation reads no caller's selector, so a reopened reservation and the run's selector agree by construction.
func (p ReviewedProducer) selection(ctx context.Context, check *physicalCheck) (ReviewedSelector, error) {
	if p.Physical == nil || p.Physical.Store == nil || p.Physical.Captures == nil || p.Origins == nil ||
		p.Run.Isolation == "" || check == nil {
		return ReviewedSelector{}, ErrReviewedAuthority
	}
	live := check.work
	exchange := check.spec.exchange
	if exchange == nil || check.capture.row == nil || exchange.req.Pin.Validate() != nil {
		return ReviewedSelector{}, ErrReviewedAuthority
	}
	if !reviewedOwned(live) {
		return ReviewedSelector{}, ErrReviewedAuthority
	}
	capture := check.capture.row.ID
	if capture != reviewedCapture(p.Run, check) ||
		!slices.Equal(exchange.req.Manifest.GetArgv(), live.Source.Inputs.Actual.GetArgv()) {
		return ReviewedSelector{}, ErrReviewedSubstitution
	}
	manifest, err := reviewedWorkManifestDigest(live)
	if err != nil {
		return ReviewedSelector{}, err
	}
	observed, err := p.observe(ctx, check)
	if err != nil {
		return ReviewedSelector{}, err
	}
	return reviewedStamp(observed, live, capture, manifest, exchange.req.Pin.Base)
}
