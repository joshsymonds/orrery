package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/fleet"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
)

// pairDigest is a non-authorizing comparison digest of the controller's
// journal pair: the selection and approval digest, plus the exact reviewed
// permission and its revision. Live observation freshness is excluded because
// it is not approval identity. The digest only detects a changed or missing
// pair. Authority still comes from the live reconstruction checks.
func pairDigest(read ft.OwnerEvidence) (string, error) {
	if read.Selection == nil || read.ApprovalDigest == "" || reviewedPartial(read) {
		return "", errors.New("journal pair absent")
	}
	selection := *read.Selection
	selection.Freshness = fleet.Freshness{}
	data, err := json.Marshal(struct {
		Selection        ft.FixedSelection
		ApprovalDigest   string
		Reviewed         *ft.ReviewedPermission
		ReviewedRevision string
	}{selection, read.ApprovalDigest, read.Reviewed, read.ReviewedRevision})
	if err != nil {
		return "", fmt.Errorf("encode journal pair: %w", err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

// reviewedPartial reports a permission without its revision, or the reverse.
// Projection always sets both or neither, so a partial pair is never authority.
func reviewedPartial(read ft.OwnerEvidence) bool {
	return (read.Reviewed == nil) != (read.ReviewedRevision == "")
}

// reviewedFinal reports a reviewed final plan: a tool-bearing plan with an
// approved permission. A cold preparation has no tool, and ordinary work has no
// permission. Neither carries a comparison.
func reviewedFinal(read ft.OwnerEvidence) bool {
	return read.Reviewed != nil && read.Intent.Plan.Manifest.GetTool() != nil
}

// bound records the journal pair at the initial accept of a reviewed final plan
// and afterward requires the live pair to match that record exactly. Ordinary
// and cold preparation receipts keep their existing checks. A receipt with a
// saved comparison was reviewed, so a live read that is no longer a reviewed
// final plan is a downgrade and does not match.
func (saved *siteReceipt) bound(read ft.OwnerEvidence, initial bool) bool {
	if reviewedPartial(read) {
		return false
	}
	if !reviewedFinal(read) {
		return saved.Comparison == ""
	}
	digest, err := pairDigest(read)
	if err != nil {
		return false
	}
	if initial {
		if saved.Comparison != "" {
			return false
		}
		saved.Comparison = digest
		return true
	}
	return saved.Comparison != "" && saved.Comparison == digest
}
