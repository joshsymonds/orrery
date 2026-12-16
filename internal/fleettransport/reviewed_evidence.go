package fleettransport

import (
	"encoding/json"

	"google.golang.org/protobuf/proto"
)

// reviewedEvidence is the independently approved metadata of one reviewed
// attempt, as the owner carries it on the private evidence reply. It holds the
// permission and the approved revision only: never recipe or source bytes,
// private output mappings, paths, raw requests or secrets. Digest commits to
// the canonical encoding of both, and the reply's transport checks cover it.
type reviewedEvidence struct {
	Permission ReviewedPermission `json:"permission"`
	Revision   string             `json:"revision"`
	Digest     string             `json:"digest"`
}

// projectReviewed is the controller's projection of approved reviewed metadata
// for one fresh read. Ordinary work has no approved binding and projects
// nothing. Reviewed work projects only when the owner's own admission holds,
// which requires the Site's permission to equal the local one, the binding to
// authorize this grant, fence and permission, and the manifest to reproduce the
// binding's descriptor.
func projectReviewed(in Intent, access Access) (*ReviewedPermission, string, error) {
	binding := access.Policy.Reviewed
	if binding == nil {
		return nil, "", nil
	}
	if !validCommit(binding.Source.Revision) {
		return nil, "", errWorkerAuthority
	}
	if in.Plan.Manifest.GetTool() == nil {
		if !admittedPreparation(in, access) {
			return nil, "", errWorkerAuthority
		}
	} else if !admittedReviewed(in, access) {
		return nil, "", errWorkerAuthority
	}
	permission := *access.Reviewed
	return &permission, binding.Source.Revision, nil
}

// admittedPreparation is the owner's reviewed gate for the cold bootstrap. A
// preparation has no tool and no descriptor yet: the descriptor is derived from
// the transferred tree only in the final plan. Its approval is therefore the
// Site's current permission, the binding's exact grant and attempt, and the
// Site's current build input, which must reproduce this preparation exactly.
// Final stages still need the full descriptor through admittedReviewed.
func admittedPreparation(in Intent, access Access) bool {
	binding, permission := access.Policy.Reviewed, access.Reviewed
	if binding == nil || permission == nil || access.Policy.ReviewedPermission == nil ||
		*permission != *access.Policy.ReviewedPermission || in.Plan.Manifest.GetReviewed() != nil {
		return false
	}
	plan, err := PreparationPlan(in.Grant, access.Policy.BuildInput)
	return err == nil && proto.Equal(plan.Fence, in.Plan.Fence) && proto.Equal(plan.Manifest, in.Plan.Manifest) &&
		binding.Authorize(in.Grant, in.Plan.Fence, permission) == nil
}

// newReviewedEvidence seals the projected metadata with its canonical digest.
func newReviewedEvidence(permission ReviewedPermission, revision string) (*reviewedEvidence, error) {
	evidence := &reviewedEvidence{Permission: permission, Revision: revision}
	digest, err := evidence.digest()
	if err != nil {
		return nil, err
	}
	evidence.Digest = digest
	return evidence, nil
}

// digest is the canonical digest of the permission and revision, excluding the
// digest itself. Its encoding is fixed by the struct order and a version tag.
func (e *reviewedEvidence) digest() (string, error) {
	data, err := json.Marshal([]any{"orrery-reviewed-evidence-v1", e.Permission, e.Revision})
	if err != nil {
		return "", errWorkerAuthority
	}
	return outputSHA(data), nil
}

// complete reports whether every field the owner projects is present.
func (e *reviewedEvidence) complete() bool {
	p := e.Permission
	return validCommit(e.Revision) && validSHA256(e.Digest) &&
		p.Transfer != "" && p.Deployment != "" && p.Candidate != "" && p.Request != "" && p.Attempt != "" &&
		p.Reporter != "" && p.Selection != "" && p.Outputs != "" &&
		p.Tool.Entry != "" && p.Tool.LockSHA256 != "" && p.Tool.ClosureSHA256 != ""
}

// admit is the read side. Ordinary work carries no block at all. Reviewed work
// needs a complete block whose digest verifies and whose request and attempt are
// exactly the intent's, and whose transfer is the descriptor's. A cold
// preparation, which has no tool and no descriptor yet, needs the same block
// without the transfer check. A missing, partial, tampered or
// substituted block is refused, and the destination's own permission match
// still decides the candidate, deployment and outputs.
func (e *reviewedEvidence) admit(in Intent) (*ReviewedPermission, string, error) {
	descriptor := in.Plan.Manifest.GetReviewed()
	if e == nil {
		if descriptor != nil {
			return nil, "", errWorkerAuthority
		}
		return nil, "", nil
	}
	// A cold preparation carries the pair before its descriptor exists. Its
	// binding to the grant, attempt and build input is checked by the owner.
	preparing := in.Plan.Manifest.GetTool() == nil && descriptor == nil
	if (descriptor == nil && !preparing) || !e.complete() {
		return nil, "", errWorkerAuthority
	}
	digest, err := e.digest()
	if err != nil || digest != e.Digest {
		return nil, "", errWorkerAuthority
	}
	fence, p := in.Plan.Fence, e.Permission
	if p.Request != fence.GetRequestId() || p.Attempt != fence.GetAttemptId() ||
		!preparing && p.Transfer != descriptor.GetTransferSha256() {
		return nil, "", errWorkerAuthority
	}
	return &p, e.Revision, nil
}
