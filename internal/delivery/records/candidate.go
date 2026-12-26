// Package records reads Candidate history shared by the controller, acceptance evidence and shipping selection.
package records

import (
	"slices"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// Applicable reports whether the current agreement covers this submission, directly or by retention.
func Applicable(d *v1.Design, k *v1.Candidate) bool {
	return k != nil && (k.Generation == d.Generation || k.RetainedGeneration == d.Generation)
}

// Change finds a constituent Change by its commission ID.
func Change(d *v1.Design, id string) *v1.Change {
	for _, ch := range d.GetChanges() {
		if ch.GetCommission().GetId() == id {
			return ch
		}
	}
	return nil
}

// Superseded identifies the first Change that no longer points to this Candidate.
// A missing Change or one awaiting resubmission has an empty replacement.
func Superseded(d *v1.Design, k *v1.Candidate) (change, replacement string, ok bool) {
	for _, id := range k.Submission.Changes {
		if current := Change(d, id).GetCandidate(); current != k.Submission.Id {
			return id, current, true
		}
	}
	return "", "", false
}

// LatestReview reads the submission's original generation even after retention under a later agreement.
func LatestReview(d *v1.Design, k *v1.Candidate) *v1.Review {
	for _, r := range slices.Backward(d.Reviews) {
		if r.Candidate == k.Submission.Id && r.Generation == k.Generation {
			return r
		}
	}
	return nil
}
