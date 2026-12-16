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
	manifest, fence, grant := in.Plan.Manifest, in.Plan.Fence, in.Grant
	permission := access.Reviewed
	if manifest == nil || manifest.GetTool() == nil || manifest.GetReviewed() == nil || permission == nil ||
		access.Policy.Reviewed != nil || len(access.Policy.ReviewedOutputs) == 0 ||
		(access.Policy.ReviewedPermission != nil && *access.Policy.ReviewedPermission != *permission) {
		return "", false
	}
	tool := access.Policy.Tool
	outputs, err := ReviewedOutputsDigest(access.Policy.ReviewedOutputs)
	if err != nil || outputs != permission.Outputs ||
		!reviewedOutputsAttested(manifest.GetReviewed().GetOutputs(), access.Policy.ReviewedOutputs) ||
		permission.Tool != (ReviewedTool{Entry: tool.Entry, LockSHA256: tool.LockSHA256, ClosureSHA256: tool.ClosureSHA256}) ||
		grant.Request == nil || grant.Attempt == nil ||
		permission.Request != grant.Request.GetRequestId() || permission.Attempt != grant.Attempt.GetRecordId() ||
		fence.GetRequestId() != permission.Request || fence.GetAttemptId() != permission.Attempt ||
		attestReviewed(manifest, permission) != nil {
		return "", false
	}
	return preinstallSourceRevision(manifest)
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

// reviewedBound is the controller gate of boundPlan. A session with a preloaded
// binding keeps reviewedAccess exactly. Without one, reviewed work passes only
// when the pre-install approval holds for this intent and the Site's access.
func (x *exchange) reviewedBound(access Access) bool {
	if x.reviewed == nil && access.Reviewed != nil {
		_, ok := preinstallApproval(x.Intent, access)
		return ok
	}
	return x.reviewedAccess(access) == nil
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
