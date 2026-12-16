package fleettransport

import (
	"context"
	"time"
)

// ActivityApproval is the controller's trusted reading of the identity it
// currently approves for one exact local key. A cancelled or expired approval
// never projects a proof.
type ActivityApproval struct {
	Identity   ActivityIdentity
	ValidUntil time.Time
	Cancelled  bool
}

// ActivityApprovals is the optional trusted lookup in ControllerConfig. ok is
// false when nothing is approved for the key.
type ActivityApprovals func(context.Context, Key) (ActivityApproval, bool, error)

// activityProofReply is the proof projection carried inside the signed spot
// reply. It holds only the two fields the destination's inventory needs.
type activityProofReply struct {
	ExerciseID  string `json:"exerciseId"`
	OperationID string `json:"operationId"`
}

// projectionOf encodes a complete proof for the signed reply. present is false
// when there is no proof to send, and an incomplete proof is never sent.
func projectionOf(p *ActivityProof) (projection activityProofReply, present bool, err error) {
	if p == nil {
		return activityProofReply{}, false, nil
	}
	if p.ExerciseID == "" || p.OperationID == "" {
		return activityProofReply{}, false, errWorkerAuthority
	}
	return activityProofReply{ExerciseID: p.ExerciseID, OperationID: p.OperationID}, true, nil
}

// proof decodes a projection only after the signed reply has verified. present
// is false when the reply carries no projection. A present but incomplete
// projection is refused.
func (p *activityProofReply) proof() (decoded ActivityProof, present bool, err error) {
	if p == nil {
		return ActivityProof{}, false, nil
	}
	if p.ExerciseID == "" || p.OperationID == "" {
		return ActivityProof{}, false, errWorkerAuthority
	}
	return ActivityProof{ExerciseID: p.ExerciseID, OperationID: p.OperationID}, true, nil
}

// bindsActivity reports whether an approved identity names exactly the spot
// intent bound to this connection: the local key, grant, lease, holder,
// attempt, machine, provider incarnation and provider instance.
func (b SpotBinding) bindsActivity(key Key, id ActivityIdentity) bool {
	f := b.Fence
	return id.Complete() && f != nil &&
		key.RequestID == id.RequestID && key.AttemptID == id.AttemptID &&
		id.RequestID == f.GetRequestId() && id.GrantID == f.GetGrantId() &&
		id.LeaseID == f.GetLeaseId() && id.HolderID == f.GetHolderId() &&
		id.AttemptID == f.GetAttemptId() &&
		id.MachineID == f.GetMachine().GetMachineId() &&
		id.ProviderIncarnation == f.GetMachine().GetIncarnation() &&
		id.InstanceID == b.Worker.Name
}

// projectProof returns the proof a trusted, current approval grants this spot
// binding. granted is false for a missing, mismatched, expired or cancelled
// approval, which grants none, and ordinary evidence stays usable. A failed
// trusted lookup fails the read.
func (c *JournalController) projectProof(
	ctx context.Context,
	key Key,
	b SpotBinding,
	in Intent,
	now time.Time,
) (proof ActivityProof, granted bool, err error) {
	if c.cfg.Approvals == nil {
		return ActivityProof{}, false, nil
	}
	approval, ok, err := c.cfg.Approvals(ctx, key)
	if err != nil {
		return ActivityProof{}, false, errWorkerAuthority
	}
	if !ok || approval.Cancelled || in.CancelRequested || !now.Before(approval.ValidUntil) ||
		!b.bindsActivity(key, approval.Identity) {
		return ActivityProof{}, false, nil
	}
	return ActivityProof{
		ExerciseID:  approval.Identity.ExerciseID,
		OperationID: approval.Identity.OperationID,
	}, true, nil
}

// ProofFromEvidence is the destination's ProofIntent. It reads only the
// verified, authenticated evidence source, never the activity caller, and
// refuses any reading that lacks a complete proof.
func ProofFromEvidence(source EvidenceSource) ProofIntent {
	return func(ctx context.Context, key Key) (ActivityProof, error) {
		if source == nil || ctx.Err() != nil {
			return ActivityProof{}, ErrActivityRefused
		}
		read, err := source(ctx, key)
		if err != nil || read.Proof == nil || read.Proof.ExerciseID == "" || read.Proof.OperationID == "" {
			return ActivityProof{}, ErrActivityRefused
		}
		return *read.Proof, nil
	}
}
