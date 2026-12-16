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

// fixedReviewedScope reports whether this SiteWork is a fixed final command with
// its pins and fence present, for this deployment, and whether the authenticated
// read holds a live grant for that command's fence and route.
func (s *SiteWork) fixedReviewedScope(read fleettransport.OwnerEvidence, deployment DeploymentID) bool {
	cmd := s.fixed
	if cmd == nil || s.spot != nil || s.passive || s.Job.Preparing || read.Reviewed == nil ||
		read.ReviewedRevision == "" || cmd.Pins == nil || cmd.Fence == nil || deployment.Generation == "" {
		return false
	}
	_, err := read.ActiveGrant(cmd.Fence, cmd.Route)
	return err == nil
}

// fixedReviewedFacts reports whether the authenticated pair names exactly this
// final fixed command, its live grant and the local reviewed ceiling.
func (s *SiteWork) fixedReviewedFacts(read fleettransport.OwnerEvidence, deployment DeploymentID) bool {
	if !s.fixedReviewedScope(read, deployment) {
		return false
	}
	cmd, perm := s.fixed, *read.Reviewed
	commit := cmd.Pins.GetCodeRevision().GetCommit()
	return fixedReviewedSource(perm, read.ReviewedRevision, commit, s.Job.Binding.Checkout.Comparison) &&
		fixedReviewedIdentity(perm, cmd, deployment) &&
		fixedReviewedTool(perm, cmd) &&
		fixedReviewedClosure(perm, s.Job.ClosureSHA256, s.Local.Tool.ClosureSHA256) &&
		fixedReviewedOutputs(perm, s.ReviewedOutputs)
}

// fixedReviewedSource checks the approved revision against the command's code
// commit. The revision is either that commit or the checkout's comparison base.
func fixedReviewedSource(perm fleettransport.ReviewedPermission, revision, commit, base string) bool {
	if !lowerHex(commit, commitLength) || perm.Candidate != commit {
		return false
	}
	return revision == commit || (lowerHex(base, commitLength) && revision == base)
}

// fixedReviewedIdentity checks the permission's deployment, proof, digests and
// request and attempt against the command's fence and this deployment.
func fixedReviewedIdentity(
	perm fleettransport.ReviewedPermission, cmd *CommandProjection, deployment DeploymentID,
) bool {
	return perm.Deployment == deployment.Generation && perm.Proof != 0 &&
		lowerHex(perm.Transfer, digestLength) && lowerHex(perm.Reporter, digestLength) &&
		lowerHex(perm.Selection, digestLength) &&
		perm.Request == cmd.Fence.GetRequestId() && perm.Attempt == cmd.Fence.GetAttemptId()
}

// fixedReviewedTool checks the permission's tool entry and lock digest against the
// command's pins.
func fixedReviewedTool(perm fleettransport.ReviewedPermission, cmd *CommandProjection) bool {
	return perm.Tool.Entry != "" && perm.Tool.Entry == cmd.Pins.GetToolEntry() &&
		lowerHex(perm.Tool.LockSHA256, digestLength) && perm.Tool.LockSHA256 == cmd.Pins.GetLockSha256()
}

// fixedReviewedClosure checks the permission's closure against the verified
// occurrence's closure, which is the source, as installed policy reads it when no
// local pin exists. A nonempty local pin must agree, and is never written from the
// occurrence.
func fixedReviewedClosure(perm fleettransport.ReviewedPermission, closure, local string) bool {
	return lowerHex(closure, digestLength) && perm.Tool.ClosureSHA256 == closure &&
		(local == "" || local == closure)
}

// fixedReviewedOutputs checks the permission's outputs digest against the local
// reviewed ceiling, which must be nonempty.
func fixedReviewedOutputs(perm fleettransport.ReviewedPermission, ceiling []fleettransport.ReviewedOutput) bool {
	outputs, err := fleettransport.ReviewedOutputsDigest(ceiling)
	return err == nil && len(ceiling) != 0 && perm.Outputs == outputs
}
