package fleetinstall

import (
	"fmt"

	"github.com/joshsymonds/orrery/internal/fleettransport"
)

// BindFixedReviewed binds the reviewed permission of one fixed final occurrence
// to this SiteWork. It runs after SiteApprovals.Reconstruct, so s.fixed is the
// independently validated command. Ordinary work, with neither reviewed fact in
// the authenticated read, binds nothing. Reviewed work must match every local
// fact of the command, or nothing is bound. Site.Current carries the copy to
// Access.Reviewed, and the destination verifies the transfer commitment itself.
func (s *SiteWork) BindFixedReviewed(read fleettransport.OwnerEvidence, deployment DeploymentID) error {
	s.reviewed = nil
	if read.Reviewed == nil && read.ReviewedRevision == "" {
		return nil
	}
	if !s.fixedReviewedFacts(read, deployment) {
		// Both sentinels: the approval is stale, and the reviewed permission differs from this command.
		return fmt.Errorf("%w: %w: fixed reviewed facts", ErrApprovalStale, fleettransport.ErrReviewedPermission)
	}
	permission := *read.Reviewed
	s.reviewed = &permission
	return nil
}

// fixedReviewedFacts reports whether the authenticated pair names exactly this
// final fixed command, its live grant and the local reviewed ceiling.
func (s SiteWork) fixedReviewedFacts(read fleettransport.OwnerEvidence, deployment DeploymentID) bool {
	cmd := s.fixed
	if cmd == nil || s.spot != nil || s.passive || s.Job.Preparing || read.Reviewed == nil ||
		read.ReviewedRevision == "" || cmd.Pins == nil || cmd.Fence == nil || deployment.Generation == "" {
		return false
	}
	if _, err := read.ActiveGrant(cmd.Fence, cmd.Route); err != nil {
		return false
	}
	perm, pins := *read.Reviewed, cmd.Pins
	commit := pins.GetCodeRevision().GetCommit()
	base := s.Job.Binding.Checkout.Comparison
	revision := read.ReviewedRevision
	if !lowerHex(commit, commitLength) || perm.Candidate != commit ||
		(revision != commit && (!lowerHex(base, commitLength) || revision != base)) {
		return false
	}
	if perm.Deployment != deployment.Generation || perm.Proof == 0 ||
		!lowerHex(perm.Transfer, digestLength) || !lowerHex(perm.Reporter, digestLength) ||
		!lowerHex(perm.Selection, digestLength) {
		return false
	}
	if perm.Request != cmd.Fence.GetRequestId() || perm.Attempt != cmd.Fence.GetAttemptId() {
		return false
	}
	if perm.Tool.Entry == "" || perm.Tool.Entry != pins.GetToolEntry() ||
		!lowerHex(perm.Tool.LockSHA256, digestLength) || perm.Tool.LockSHA256 != pins.GetLockSha256() {
		return false
	}
	// The verified occurrence's closure is the source, as installed policy reads
	// it when no local pin exists. A nonempty local pin must agree, and is never
	// written from the occurrence.
	closure := s.Job.ClosureSHA256
	if !lowerHex(closure, digestLength) || perm.Tool.ClosureSHA256 != closure ||
		(s.Local.Tool.ClosureSHA256 != "" && s.Local.Tool.ClosureSHA256 != closure) {
		return false
	}
	outputs, err := fleettransport.ReviewedOutputsDigest(s.ReviewedOutputs)
	return err == nil && len(s.ReviewedOutputs) != 0 && perm.Outputs == outputs
}
