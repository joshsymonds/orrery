package fleettransport

import (
	"bytes"
	"encoding/json"
	"slices"

	"google.golang.org/protobuf/proto"
)

// verifiedReviewedInstall is the private, in-memory input Authorize captures
// after every gate of the approved grant has passed: the grant snapshot the
// rechecked evidence verified, and the approved revision it carried. Install
// rebuilds the binding from it and the verified blobs.
type verifiedReviewedInstall struct {
	grant    Grant
	revision string
}

// verifiedInstallOf snapshots the grant and approved revision, so later changes
// to the caller's grant cannot alter what Install rebuilds.
func verifiedInstallOf(grant Grant, revision string) *verifiedReviewedInstall {
	return &verifiedReviewedInstall{grant: cloneGrant(grant), revision: revision}
}

func cloneGrant(g Grant) Grant {
	return Grant{
		Request: proto.CloneOf(g.Request),
		Board:   proto.CloneOf(g.Board),
		Ruling:  proto.CloneOf(g.Ruling),
		Lease:   proto.CloneOf(g.Lease),
		Attempt: proto.CloneOf(g.Attempt),
	}
}

// installedBinding is the approved binding the installed workspace carries. With
// no preloaded binding it is rebuilt from the verified input. With one, the
// rebuilt binding must agree exactly and the preloaded binding is kept; a
// mismatch is refused, never replaced.
func installedBinding(ws Workspace, material reviewedMaterial) (*ReviewedBinding, error) {
	in := ws.Policy.reviewedInstall
	rebuilt, err := rebuildReviewedBinding(ws, material, in.grant, in.revision)
	if err != nil {
		return nil, err
	}
	if ws.Policy.Reviewed == nil {
		return rebuilt, nil
	}
	if !reviewedBindingEqual(ws.Policy.Reviewed, rebuilt) {
		return nil, ErrReviewed
	}
	return ws.Policy.Reviewed, nil
}

// reviewedBindingEqual reports whether two approved bindings agree on every
// field, including the private encoding that the reporter and the manifest see.
func reviewedBindingEqual(a, b *ReviewedBinding) bool {
	if a == nil || b == nil {
		return a == b
	}
	return sameEncoding(a, b) && sameDescription(a, b) && sameRequest(a, b)
}

// sameEncoding compares the exchange and every private blob the binding encodes.
func sameEncoding(a, b *ReviewedBinding) bool {
	exchangeA, blobsA, errA := a.Encoded()
	exchangeB, blobsB, errB := b.Encoded()
	if errA != nil || errB != nil || !proto.Equal(exchangeA, exchangeB) || len(blobsA) != len(blobsB) {
		return false
	}
	for digest, data := range blobsA {
		other, ok := blobsB[digest]
		if !ok || !bytes.Equal(data, other) {
			return false
		}
	}
	return true
}

// sameDescription compares the version, source revision, and the permission facts.
func sameDescription(a, b *ReviewedBinding) bool {
	return a.Version == b.Version && a.Source.Revision == b.Source.Revision &&
		a.Candidate == b.Candidate && a.Proof == b.Proof && a.Deployment == b.Deployment &&
		a.Reporter == b.Reporter && a.Selection == b.Selection && a.Tool == b.Tool
}

// sameRequest compares the approved request identity, its message and the outputs.
func sameRequest(a, b *ReviewedBinding) bool {
	return a.Request.RequestID == b.Request.RequestID && a.Request.AttemptID == b.Request.AttemptID &&
		proto.Equal(a.Request.Message, b.Request.Message) && slices.Equal(a.Outputs, b.Outputs)
}

// reconstructReviewedBinding rebuilds the complete approved binding on the
// destination after receipt. It is built from verified material and authority
// the destination already holds: the independently derived permission, the
// locally released output mapping, the grant's request and the approved source
// revision. No private binding bytes are received or preloaded. The rebuilt
// binding must pass Authorize and reproduce the manifest descriptor exactly.
func reconstructReviewedBinding(
	ws Workspace, blobs sourceBlobs, grant Grant, revision string,
) (*ReviewedBinding, error) {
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
	return rebuildReviewedBinding(ws, material, grant, revision)
}

// rebuildReviewedBinding is reconstructReviewedBinding over material that is
// already verified, so each blob is checked and read once per install.
func rebuildReviewedBinding(
	ws Workspace, material reviewedMaterial, grant Grant, revision string,
) (*ReviewedBinding, error) {
	if ws.Reviewed == nil {
		return nil, ErrReviewedPermission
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
	err = binding.Authorize(grant, ws.Plan.Fence, ws.Reviewed)
	if err != nil {
		return nil, err
	}
	exchange, _, err := binding.Encoded()
	if err != nil || !proto.Equal(exchange, ws.Plan.Manifest.GetReviewed()) {
		return nil, ErrReviewed
	}
	return binding, nil
}
