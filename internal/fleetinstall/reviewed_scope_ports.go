package fleetinstall

import (
	"bytes"
	"context"
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/fleettransport"
)

// ReviewedScopeProtocol versions the private reviewed approval projection. It
// is a separate capability: an ordinary ScopeProtocol projection never carries it.
const ReviewedScopeProtocol = "orrery-reviewed-scope/1"

// ReviewedScope is the private approval projection of one reviewed occurrence.
// It carries digests, logical identities and approved output paths only. It
// never carries the raw request bytes, local paths, secrets or callbacks.
//
// Command is the ordinary authenticated scope, so every existing scope check
// still applies. Reviewed is the reviewed source revision, Candidate is the
// broker revision that runs it, and Proof and Deployment are separate
// generations. Request is the Warden FleetRequest digest (authority). Recipe is
// the reporter's request blob digest, which the reporter alone reads. Reporter,
// Selection and Mapping are the reporter identity, the selected tree and the
// private output mapping with bounds. Transfer is the ReviewedExchange commitment
// and Occurrence digests the verified TransferOccurrence transcript it was
// selected under.
type ReviewedScope struct {
	Protocol   string            `json:"protocol"`
	Command    CommandProjection `json:"command"`
	Reviewed   string            `json:"reviewed"`
	Candidate  string            `json:"candidate"`
	Source     string            `json:"source"`
	Recipe     string            `json:"recipe"`
	Request    string            `json:"request"`
	Reporter   string            `json:"reporter"`
	Selection  string            `json:"selection"`
	Mapping    string            `json:"mapping"`
	Transfer   string            `json:"transfer"`
	Occurrence string            `json:"occurrence"`
	Outputs    []string          `json:"outputs"`
	Closure    string            `json:"closure"`
	Proof      uint64            `json:"proof"`
	Deployment string            `json:"deployment"`
}

// Canonical refuses any projection not in its single canonical form. The
// candidate must be the command's pinned code revision; the request must be the
// command's exact request digest; approved outputs must equal the scope outputs.
func (r ReviewedScope) Canonical() ([]byte, error) {
	if r.Protocol != ReviewedScopeProtocol {
		return nil, ErrApprovalPeer
	}
	if _, err := r.Command.Canonical(); err != nil {
		return nil, err
	}
	if !r.digestsCanonical() || !r.outputsCanonical() {
		return nil, ErrApprovalStale
	}
	return encodeScope(r)
}

// digestsCanonical requires every commitment and identity of the projection to be
// lower-case hex of its exact length, bound to the command's pinned revision and
// request digest.
func (r ReviewedScope) digestsCanonical() bool {
	return lowerHex(r.Reviewed, commitLength) && lowerHex(r.Candidate, commitLength) &&
		r.Candidate == r.Command.Pins.CodeRevision.Commit && lowerHex(r.Source, digestLength) &&
		lowerHex(r.Recipe, digestLength) && lowerHex(r.Reporter, digestLength) &&
		lowerHex(r.Selection, digestLength) && lowerHex(r.Mapping, digestLength) &&
		r.Request == r.Command.RequestSHA256 && lowerHex(r.Transfer, digestLength) &&
		lowerHex(r.Occurrence, digestLength) && lowerHex(r.Closure, digestLength)
}

// outputsCanonical requires a nonzero proof and a deployment, and approved outputs
// that are distinct logical paths equal to the command's scope outputs.
func (r ReviewedScope) outputsCanonical() bool {
	return r.Proof != 0 && r.Deployment != "" && len(r.Outputs) != 0 &&
		slices.Equal(r.Outputs, r.Command.Scope.Outputs.Paths) && distinctLogicalPaths(r.Outputs)
}

func distinctLogicalPaths(paths []string) bool {
	for i, name := range paths {
		if !logicalPath(name) || slices.Contains(paths[:i], name) {
			return false
		}
	}
	return true
}

// DecodeReviewedScope accepts only the canonical encoding. A successful decode
// confers no authority; Verify is the only route to a verified projection.
func DecodeReviewedScope(data []byte) (ReviewedScope, error) {
	return decodeCanonical[ReviewedScope](data)
}

// VerifiedReviewedScope is an immutable local snapshot of a verified projection.
// Its zero value is unavailable and it is never a serializable grant.
type VerifiedReviewedScope struct{ canonical string }

// Projection returns a fresh decoded copy of the verified snapshot.
func (v VerifiedReviewedScope) Projection() (ReviewedScope, error) {
	if v.canonical == "" {
		return ReviewedScope{}, ErrApprovalAbsent
	}
	return DecodeReviewedScope([]byte(v.canonical))
}

// Permission derives the transport permission from the verified projection and
// the verified transfer transcript. It refuses any transcript other than the one
// this approval names, so the transfer selection is never trusted by name alone.
func (v VerifiedReviewedScope) Permission(transfer VerifiedTransfer) (fleettransport.ReviewedPermission, error) {
	scope, err := v.Projection()
	if err != nil {
		return fleettransport.ReviewedPermission{}, err
	}
	if transfer.canonical == "" {
		return fleettransport.ReviewedPermission{}, ErrApprovalAbsent
	}
	if sum([]byte(transfer.canonical)) != scope.Occurrence {
		return fleettransport.ReviewedPermission{}, ErrApprovalStale
	}
	pins := scope.Command.Pins
	if scope.Command.Fence.GetRequestId() == "" {
		return fleettransport.ReviewedPermission{}, ErrApprovalStale
	}
	return fleettransport.ReviewedPermission{
		Transfer:   scope.Transfer,
		Proof:      scope.Proof,
		Deployment: scope.Deployment,
		Tool: fleettransport.ReviewedTool{
			Entry:         pins.ToolEntry,
			LockSHA256:    pins.LockSha256,
			ClosureSHA256: scope.Closure,
		},
		Candidate: scope.Candidate,
		Request:   scope.Command.Fence.GetRequestId(),
		Attempt:   scope.Command.Fence.GetAttemptId(),
		Reporter:  scope.Reporter,
		Selection: scope.Selection,
		Outputs:   scope.Mapping,
	}, nil
}

// ReviewedScopeVerifier is the destination's independent check. Scope
// authenticates the command against the local installation and the live journal.
// Derived must return the canonical reviewed projection computed from this
// destination's own verified sources. It is never computed from incoming bytes.
type ReviewedScopeVerifier struct {
	Scope   ScopeVerifier
	Derived func(context.Context, fleettransport.Key) ([]byte, error)
}

// Verify accepts only bytes that equal the independently derived projection.
func (s ReviewedScopeVerifier) Verify(ctx context.Context, data []byte) (VerifiedReviewedScope, error) {
	if s.Scope.Installed == nil || s.Scope.Journal == nil || s.Derived == nil {
		return VerifiedReviewedScope{}, ErrApprovalAbsent
	}
	scope, err := DecodeReviewedScope(data)
	if err != nil {
		return VerifiedReviewedScope{}, err
	}
	if _, err = s.Scope.Verify(ctx, scope.Command); err != nil {
		return VerifiedReviewedScope{}, err
	}
	key := fleettransport.Key{
		RequestID: scope.Command.Fence.GetRequestId(),
		AttemptID: scope.Command.Fence.GetAttemptId(),
	}
	derived, err := s.Derived(ctx, key)
	if err != nil {
		return VerifiedReviewedScope{}, fmt.Errorf("derive reviewed scope: %w", err)
	}
	if ctx.Err() != nil || !bytes.Equal(derived, data) {
		return VerifiedReviewedScope{}, ErrApprovalStale
	}
	return VerifiedReviewedScope{canonical: string(data)}, nil
}
