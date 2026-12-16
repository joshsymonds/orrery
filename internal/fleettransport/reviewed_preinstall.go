package fleettransport

import (
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// Pre-install admission of reviewed work. The destination holds no private
// binding: it has only its own released output ceiling and its independent
// permission. Every other fact comes from the transferred manifest, the grant
// and the fence, and is checked here before Install may rebuild the binding.
// Nothing is trusted from the evidence beyond the controller's pair, which must
// equal the revision this destination derives from the manifest.

// preinstallApproval reports the approved source revision of a full reviewed
// plan admitted without a preloaded binding. It requires the Site's permission,
// the released output ceiling, the manifest descriptor that the permission's
// transfer commitment attests, and the grant, attempt and tool the permission
// names. The revision is the one whose canonical source encoding has exactly the
// descriptor's source digest and size. Ordinary, preloaded and cold work refuse.
func preinstallApproval(in Intent, access Access) (string, bool) {
	manifest := in.Plan.Manifest
	if manifest == nil || manifest.GetTool() == nil || manifest.GetReviewed() == nil || access.Reviewed == nil ||
		access.Policy.Reviewed != nil || len(access.Policy.ReviewedOutputs) == 0 ||
		(access.Policy.ReviewedPermission != nil && *access.Policy.ReviewedPermission != *access.Reviewed) {
		return "", false
	}
	if !preinstallCeiling(manifest, access) || !preinstallRequest(in, access.Reviewed) ||
		attestReviewed(manifest, access.Reviewed) != nil {
		return "", false
	}
	return preinstallSourceRevision(manifest)
}

// preinstallCeiling requires the Site's permission to name exactly the released
// output ceiling and this destination's own tool, in the descriptor's order.
func preinstallCeiling(manifest *wire.Manifest, access Access) bool {
	permission, tool := access.Reviewed, access.Policy.Tool
	outputs, err := ReviewedOutputsDigest(access.Policy.ReviewedOutputs)
	return err == nil && outputs == permission.Outputs &&
		reviewedOutputsAttested(manifest.GetReviewed().GetOutputs(), access.Policy.ReviewedOutputs) &&
		permission.Tool == (ReviewedTool{Entry: tool.Entry, LockSHA256: tool.LockSHA256, ClosureSHA256: tool.ClosureSHA256})
}

// preinstallRequest requires the permission to name this fence's request and
// attempt, and the grant to name the same ones.
func preinstallRequest(in Intent, permission *ReviewedPermission) bool {
	fence, grant := in.Plan.Fence, in.Grant
	return grant.Request != nil && grant.Attempt != nil &&
		permission.Request == grant.Request.GetRequestId() && permission.Attempt == grant.Attempt.GetRecordId() &&
		fence.GetRequestId() == permission.Request && fence.GetAttemptId() == permission.Attempt
}

// preinstallSourceRevision names the authenticated revision whose canonical source
// is the descriptor's source blob. Only the code tree and the comparison base can
// qualify; the digest and size pin the exact tree, so no revision is taken on trust.
func preinstallSourceRevision(manifest *wire.Manifest) (string, bool) {
	descriptor := manifest.GetReviewed().GetSource()
	candidates := []string{manifest.GetPins().GetCodeRevision().GetCommit()}
	if cmp := manifest.GetComparison(); cmp != nil {
		candidates = append(candidates, cmp.GetBase().GetCommit())
	}
	for _, revision := range candidates {
		source, err := authenticReviewedSource(manifest, revision)
		if err != nil {
			continue
		}
		data, err := source.Encode()
		if err != nil {
			continue
		}
		blob := blobFor(data)
		if blob.GetSha256() == descriptor.GetSha256() && blob.GetSizeBytes() == descriptor.GetSizeBytes() {
			return revision, true
		}
	}
	return "", false
}

// reviewedOutputsAttested requires the descriptor's outputs to be exactly the
// released ceiling, in order, with the same path, requirement and delivery.
func reviewedOutputsAttested(outputs []*wire.Output, released []ReviewedOutput) bool {
	if len(outputs) != len(released) {
		return false
	}
	for i, out := range released {
		if outputs[i].GetPath() != out.Path || outputs[i].GetRequired() != out.Required ||
			outputs[i].GetDelivery() != out.Delivery {
			return false
		}
	}
	return true
}

// workerBoundPlan is the destination worker's private gate of boundPlan, used
// only by workerGrant. Reviewed work without a preloaded binding passes when the
// pre-install approval holds for this intent and the Site's access, and then the
// same fence and manifest checks as boundPlan apply. Every other case is boundPlan.
// The controller never uses it, so it can never bind pre-install work.
func (x *exchange) workerBoundPlan(access Access) bool {
	if x.reviewed != nil || access.Reviewed == nil {
		return x.boundPlan(access)
	}
	if _, ok := preinstallApproval(x.Intent, access); !ok {
		return false
	}
	return x.boundFence() && x.boundManifest(access, x.Plan.Manifest)
}

// workerReviewed is the destination worker's reviewed gate for one frame. Work
// without a preloaded binding is admitted only by its pre-install approval; all
// other work keeps admittedReviewed exactly.
func workerReviewed(in Intent, access Access) bool {
	if access.Policy.Reviewed == nil && access.Reviewed != nil {
		_, ok := preinstallApproval(in, access)
		return ok
	}
	return admittedReviewed(in, access)
}

// preinstallLive is the destination's live gate for pre-install work. It needs
// the actual Evidence source, a captured Continuity that holds now, and a fixed
// worker (no LaunchedClass) pinned by both boot and mapping. Spot workers are
// never admitted for pre-install work. Ordinary and preloaded work are unaffected.
func (a *DestinationAuthority) preinstallLive(access Access, current func() bool) bool {
	if access.Policy.Reviewed != nil || access.Reviewed == nil {
		return true
	}
	worker := access.Endpoint.Worker
	return worker.LaunchedClass == "" && a.Evidence != nil && current != nil && current() &&
		worker.BootID != "" && worker.Mapping != ""
}

// approvedPairMatches joins the authenticated evidence pair to the Site's current
// approval. A preloaded binding keeps the existing join. Without one, the pair
// must equal the Site's permission and the revision derived from this manifest.
func approvedPairMatches(in Intent, access Access, evidence OwnerEvidence) bool {
	if access.Policy.Reviewed != nil || access.Reviewed == nil {
		return reviewedPairMatches(access, evidence)
	}
	revision, ok := preinstallApproval(in, access)
	return ok && evidence.Reviewed != nil && *evidence.Reviewed == *access.Reviewed &&
		evidence.ReviewedRevision == revision
}
