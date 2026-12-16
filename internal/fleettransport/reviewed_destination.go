package fleettransport

// reviewedPairMatches joins the authenticated evidence pair to the Site's
// current local approval. Ordinary work has no binding and must carry no pair.
// Reviewed work needs the Site's exact permission and the binding's exact
// source revision, and the evidence must carry both. The pair is never
// accepted with only one of them, and never without a local binding.
func reviewedPairMatches(access Access, evidence OwnerEvidence) bool {
	binding := access.Policy.Reviewed
	if binding == nil {
		return evidence.Reviewed == nil && evidence.ReviewedRevision == ""
	}
	return access.Reviewed != nil && evidence.Reviewed != nil && *evidence.Reviewed == *access.Reviewed &&
		evidence.ReviewedRevision != "" && evidence.ReviewedRevision == binding.Source.Revision
}

// unchangedReviewedPair reports whether a recheck read carries the same pair as
// the first read, so a grant change cannot swap the approval underneath a session.
func unchangedReviewedPair(first, latest OwnerEvidence) bool {
	if first.ReviewedRevision != latest.ReviewedRevision {
		return false
	}
	if first.Reviewed == nil || latest.Reviewed == nil {
		return first.Reviewed == nil && latest.Reviewed == nil
	}
	return *first.Reviewed == *latest.Reviewed
}
