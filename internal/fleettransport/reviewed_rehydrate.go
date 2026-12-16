package fleettransport

import (
	"encoding/json"
	"slices"

	"google.golang.org/protobuf/proto"
)

// reconstructReviewedBinding rebuilds the complete approved binding on the
// destination after receipt. It is built from verified material and authority
// the destination already holds: the independently derived permission, the
// locally released output mapping, the grant's request and the approved source
// revision. No private binding bytes are received or preloaded. The rebuilt
// binding must pass Authorize and reproduce the manifest descriptor exactly.
func reconstructReviewedBinding(ws Workspace, blobs sourceBlobs, grant Grant, revision string) (*ReviewedBinding, error) {
	if ws.Reviewed == nil {
		return nil, ErrReviewedPermission
	}
	material, reviewed, err := verifyReviewedMaterial(ws, blobs)
	if err != nil {
		return nil, err
	}
	if !reviewed {
		return nil, ErrReviewed
	}
	var named ReviewedSource
	if json.Unmarshal(material.source, &named) != nil || named.Revision != revision {
		return nil, ErrReviewedSubstitution
	}
	source, err := authenticReviewedSource(ws.Plan.Manifest, revision)
	if err != nil {
		return nil, err
	}
	if len(ws.Policy.ReviewedOutputs) == 0 {
		return nil, ErrReviewedPermission
	}
	outputs, err := ReviewedOutputsDigest(ws.Policy.ReviewedOutputs)
	if err != nil || outputs != ws.Reviewed.Outputs {
		return nil, ErrReviewedPermission
	}
	if grant.Request == nil {
		return nil, ErrReviewedSubstitution
	}
	binding := &ReviewedBinding{
		Version:    ReviewedVersion,
		Source:     source,
		Candidate:  ws.Reviewed.Candidate,
		Proof:      ws.Reviewed.Proof,
		Deployment: ws.Reviewed.Deployment,
		Reporter:   ws.Reviewed.Reporter,
		Selection:  ws.Reviewed.Selection,
		Request: ReviewedRequest{
			RequestID: ws.Plan.Fence.GetRequestId(),
			AttemptID: ws.Plan.Fence.GetAttemptId(),
			Message:   proto.CloneOf(grant.Request),
			Recipe:    slices.Clone(material.request),
		},
		Tool:    ws.Reviewed.Tool,
		Outputs: slices.Clone(ws.Policy.ReviewedOutputs),
	}
	if err := binding.Authorize(grant, ws.Plan.Fence, ws.Reviewed); err != nil {
		return nil, err
	}
	exchange, _, err := binding.Encoded()
	if err != nil || !proto.Equal(exchange, ws.Plan.Manifest.GetReviewed()) {
		return nil, ErrReviewed
	}
	return binding, nil
}
