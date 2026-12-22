package proof

import (
	"encoding/json"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

const taskBaseline = "task-baseline"

// LinkedCapture is a completed baseline capture of one Task, taken for one of
// the Requirements the Task links. It carries no verdict.
type LinkedCapture struct {
	RecordedObservation
	Manifest *v1.ProofRecord_Manifest
}

// SharesBaseline reports whether two baseline stages ask for the same capture
// of one Task and differ only in the Requirement that receives it.
func (k StageKey) SharesBaseline(other StageKey) bool {
	a, ok := k.linkedBaseline()
	b, linked := other.linkedBaseline()
	if !ok || !linked || other.Gate != k.Gate || a.Requirement == b.Requirement {
		return false
	}
	// The input digest repeats the Requirement. At a baseline every other
	// field it covers is also in the activation and compared here.
	b.Requirement, b.InputDigest = a.Requirement, a.InputDigest
	left, leftErr := FreezeActivation(a)
	right, rightErr := FreezeActivation(b)
	return leftErr == nil && rightErr == nil && left == right
}

// linkedBaseline decodes a baseline that measures one Task run for a Requirement.
func (k StageKey) linkedBaseline() (ActivationSpec, bool) {
	var spec ActivationSpec
	if k.Stage != taskBaseline || json.Unmarshal([]byte(k.Activation.Identity()), &spec) != nil {
		return spec, false
	}
	return spec, spec.TaskStage == taskBaseline && spec.Task != "" && spec.Requirement != "" &&
		spec.EvidenceRun != "" && spec.EvidenceDigest != "" && spec.InputDigest != ""
}

// Scope returns the proof scope that the activation freezes.
func (s ActivationSpec) Scope() *v1.ProofRecord_Scope {
	revision := func(r AgreementRevision) *v1.ProofRecord_Agreement {
		return &v1.ProofRecord_Agreement{Contract: r.Contract, Version: r.Version, Plan: r.Plan}
	}
	return &v1.ProofRecord_Scope{
		Original:         revision(s.Original),
		Effective:        revision(s.Effective),
		Authorized:       revision(s.Authorized),
		Repository:       s.Repository,
		Change:           s.Change,
		Target:           s.TargetRef,
		Base:             s.AgreementBase,
		Candidate:        s.Candidate,
		Design:           s.Design,
		DeliverySnapshot: s.Snapshot,
	}
}
