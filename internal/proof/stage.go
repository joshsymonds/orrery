package proof

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// AgreementRevision identifies a Contract and Plan together.
type AgreementRevision struct {
	Contract string `json:"contract"`
	Version  int64  `json:"version"`
	Plan     int64  `json:"plan"`
}

// DeliveryMember identifies one contribution to the combined candidate.
type DeliveryMember struct {
	Change     string            `json:"change"`
	Repository string            `json:"repository"`
	TargetRef  string            `json:"targetRef"`
	Base       string            `json:"base"`
	Candidate  string            `json:"candidate"`
	Resolution string            `json:"resolution"`
	Inputs     string            `json:"inputs"`
	Authorized AgreementRevision `json:"authorized"`
}

// ActivationSpec comes from the lifecycle owner. Digest fields identify complete
// reviewed or resolved inputs, including ordering in the delivery vector.
type ActivationSpec struct {
	Actor             string            `json:"actor"`
	Authority         string            `json:"authority"`
	Host              string            `json:"host"`
	Repository        string            `json:"repository"`
	Design            string            `json:"design"`
	Change            string            `json:"change"`
	Original          AgreementRevision `json:"original"`
	Effective         AgreementRevision `json:"effective"`
	Authorized        AgreementRevision `json:"authorized"`
	Snapshot          string            `json:"snapshot"`
	AgreementBase     string            `json:"agreementBase"`
	ExecutionBase     string            `json:"executionBase"`
	TargetRef         string            `json:"targetRef"`
	Candidate         string            `json:"candidate"`
	DeclarationDigest string            `json:"declarationDigest"`
	PolicyDigest      string            `json:"policyDigest"`
	ResolutionDigest  string            `json:"resolutionDigest"`
	InputDigest       string            `json:"inputDigest"`
	Delivery          []DeliveryMember  `json:"delivery"`
	Provisional       bool              `json:"provisional"`
	Task              string            `json:"task"`
	TaskVersion       int64             `json:"taskVersion"`
	Try               int64             `json:"try"`
	Slot              *uint32           `json:"slot"`
	Node              string            `json:"node"`
	Attempt           int64             `json:"attempt"`
	Round             int64             `json:"round"`
	Generation        int64             `json:"generation"`
}

// Activation freezes the full identity before it crosses an asynchronous boundary.
type Activation struct{ encoded string }

// FreezeActivation takes a value snapshot including the primary slot and delivery vector.
func FreezeActivation(spec ActivationSpec) (Activation, error) {
	if spec.Actor == "" || spec.Authority == "" || spec.Change == "" || spec.Candidate == "" {
		return Activation{}, ErrInvalid
	}
	if (spec.Task == "") == (spec.Node == "") || (spec.Task != "") != (spec.Slot != nil) {
		return Activation{}, ErrInvalid
	}
	data, err := json.Marshal(spec)
	if err != nil {
		return Activation{}, fmt.Errorf("freeze activation: %w", err)
	}
	return Activation{encoded: string(data)}, nil
}

// Identity returns the exact JSON stored with the activation.
func (a Activation) Identity() string { return a.encoded }

// Key returns a stable digest or an empty string for an absent identity.
func (a Activation) Key() string {
	if a.encoded == "" {
		return ""
	}
	return fmt.Sprintf("activation-v1-%x", sha256.Sum256([]byte(a.encoded)))
}

// StageKey separates lifecycle stages and project gates sharing an activation.
type StageKey struct {
	Activation  Activation
	Stage, Gate string
}

// Key returns a stable digest or an empty string for an absent identity.
func (k StageKey) Key() string {
	if k.Stage == "" || k.Activation.Key() == "" {
		return ""
	}
	data := fmt.Sprintf("%s:%d:%s%s", k.Activation.Key(), len(k.Stage), k.Stage, k.Gate)
	return fmt.Sprintf("stage-v1-%x", sha256.Sum256([]byte(data)))
}

// Disposition records progress independently of the verdict outcome.
type Disposition string

// Progress dispositions describe one obligation for one receiver.
const (
	Requested    Disposition = "requested"
	Outstanding  Disposition = "outstanding"
	Inapplicable Disposition = "inapplicable"
	Superseded   Disposition = "superseded"
	Settled      Disposition = "settled"
)

// StageProgress links to immutable v1 records. Settlement can include a negative verdict.
type StageProgress struct {
	// Verdicts is hydrated from VerdictID for this receiver.
	Verdicts                                                        *v1.ProofRecord_Verdicts
	Key                                                             StageKey
	Obligation                                                      string
	Revision                                                        int64
	Disposition                                                     Disposition
	Explanation                                                     string
	RequestID, DecisionID, ApplicationID, VerdictID, RevalidationID string
}

// Resolved reports structural completion only. Inspection must still check
// authority, record kinds, independent verdict and applicability to this receiver.
func (p StageProgress) Resolved() bool {
	if p.Key.Key() == "" || p.Obligation == "" || p.Revision <= 0 {
		return false
	}
	switch p.Disposition {
	case Inapplicable:
		return p.DecisionID != "" && strings.TrimSpace(p.Explanation) != ""
	case Settled:
		return p.RequestID != "" && p.ApplicationID != "" && p.VerdictID != "" &&
			p.Verdicts.GetExecution().GetOutcome() != v1.ProofRecord_OUTCOME_UNSPECIFIED &&
			p.Verdicts.GetAssertion().GetOutcome() != v1.ProofRecord_OUTCOME_UNSPECIFIED
	default:
		return false
	}
}

// StagePreparation checks live authority and freezes a receiver.
type StagePreparation interface {
	PrepareStage(context.Context, RunAuthority, ActivationSpec, StageBinding) (StageKey, error)
}

// StageCompletion records a result or explicitly revisits it for another receiver.
type StageCompletion interface {
	CompleteStage(context.Context, RunAuthority, StageProgress) error
	RevalidateStage(context.Context, RunAuthority, StageProgress, StageKey) (StageProgress, error)
}

// StageInvalidation retires an activation and its outstanding work.
type StageInvalidation interface {
	InvalidateStage(context.Context, RunAuthority, Activation, string) error
}

// DeliveryInspection loads progress for the exact delivery vector.
type DeliveryInspection interface {
	InspectDelivery(context.Context, RunAuthority, Activation) ([]StageProgress, error)
}

// StageService groups the private lifecycle ports.
type StageService interface {
	StagePreparation
	StageCompletion
	StageInvalidation
	DeliveryInspection
	StageDiscovery
	RecipeMaterializer
	StageDecisions
	StageScheduling
}

// UnavailableStages fails closed until the host installs a service.
type UnavailableStages struct{}

// PrepareStage returns ErrUnavailable without granting progress.
func (UnavailableStages) PrepareStage(context.Context, RunAuthority, ActivationSpec, StageBinding) (StageKey, error) {
	return StageKey{}, ErrUnavailable
}

// CompleteStage returns ErrUnavailable without granting progress.
func (UnavailableStages) CompleteStage(context.Context, RunAuthority, StageProgress) error {
	return ErrUnavailable
}

// RevalidateStage returns ErrUnavailable without granting progress.
func (UnavailableStages) RevalidateStage(
	context.Context,
	RunAuthority,
	StageProgress,
	StageKey,
) (StageProgress, error) {
	return StageProgress{}, ErrUnavailable
}

// InvalidateStage returns ErrUnavailable without granting progress.
func (UnavailableStages) InvalidateStage(context.Context, RunAuthority, Activation, string) error {
	return ErrUnavailable
}

// InspectDelivery returns ErrUnavailable without granting progress.
func (UnavailableStages) InspectDelivery(context.Context, RunAuthority, Activation) ([]StageProgress, error) {
	return nil, ErrUnavailable
}
