package enginehost

import "github.com/joshsymonds/orrery/internal/proof"

// reviewedStamp fills the proof-only identity of the live work onto the observed selector. The live work's stored generation
// must be positive, so a generation that names no live work never becomes a selector's generation.
func reviewedStamp(
	observed ReviewedSelector,
	live proof.RunWork,
	capture, manifest, reviewed string,
) (ReviewedSelector, error) {
	generation, ok := reviewedGeneration(live.Generation)
	if !ok {
		return ReviewedSelector{}, ErrReviewedAuthority
	}
	observed.Identity.Work = live.WorkID
	observed.Identity.Generation = generation
	observed.Identity.Request = live.WardenRequest
	observed.Identity.Capture = capture
	observed.Identity.Manifest = manifest
	observed.Identity.Reviewed = reviewed
	return observed, nil
}

// reviewedGeneration converts a stored work generation to the generation a reviewed selector names. Only a positive stored
// generation identifies live reviewed work: the ledger starts a work at generation one, so zero and every negative value
// name no live work and must never be converted into a selector generation.
func reviewedGeneration(stored int64) (uint64, bool) {
	if stored <= 0 {
		return 0, false
	}
	return uint64(stored), true
}

// reviewedWorkNamed reports whether work is the live generation the identity names.
func reviewedWorkNamed(work proof.RunWork, id ReviewedIdentity) bool {
	gen, ok := reviewedGeneration(work.Generation)
	return ok && work.WorkID == id.Work && gen == id.Generation
}
